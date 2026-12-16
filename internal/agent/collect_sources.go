package agent

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api/collect"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

const syncOperation = "collect_sources.sync"

var collectSourcesTool = aiclient.Tool{
	Name:        "collect_sources",
	Description: "Read redacted collection sources or propose a standalone sync of explicitly identified sources for browser approval.",
	Parameters: json.RawMessage(`{
	  "type":"object","required":["operation","params"],"additionalProperties":false,
	  "properties":{
	    "operation":{"type":"string","enum":["list","get","sync"]},
	    "reason":{"type":"string","description":"Required for sync. Explain why the user wants to sync."},
	    "params":{"type":"object","additionalProperties":false,"properties":{
	      "id":{"type":"integer","minimum":1,"description":"Source ID for get."},
	      "type":{"type":"string","description":"Optional source type filter for list."},
	      "status":{"type":"string","enum":["enabled","disabled","unavailable"],"description":"Optional status filter for list."},
	      "after":{"type":"integer","minimum":1,"description":"Continue listing from nextAfter."},
	      "limit":{"type":"integer","minimum":1,"maximum":25,"description":"List page size, default 10."},
	      "sources":{"type":"array","minItems":1,"items":{
	        "type":"object","required":["sourceId"],"additionalProperties":false,"properties":{
	          "sourceId":{"type":"integer","minimum":1},
	          "branches":{"type":"array","minItems":1,"uniqueItems":true,"items":{"type":"string"},
	            "description":"Named branches within this source's configured scope. Omit to review its full configured scope."}
	        }
	      }}
	    }}
	  }
	}`),
}

func (s *Service) readCollectSources(ctx context.Context, operation string, raw json.RawMessage) (any, error) {
	if operation == "collect_sources.get" {
		var input struct {
			ID int64 `json:"id"`
		}
		if err := decodeObject(string(raw), &input); err != nil || input.ID < 1 {
			return nil, readInputError("collect_sources.get requires a positive id")
		}
		return collect.GetConfiguredSource(ctx, s.queries, input.ID)
	}
	input := struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		After  int64  `json:"after"`
		Limit  int    `json:"limit"`
	}{Limit: 10}
	if err := decodeObject(string(raw), &input); err != nil || input.After < 0 ||
		input.Limit < 1 || input.Limit > 25 ||
		!slices.Contains([]string{"", "enabled", "disabled", "unavailable"}, input.Status) {
		return nil, readInputError("collect_sources.list accepts type, status, a nonnegative after cursor and limit between 1 and 25")
	}
	return collect.ListConfiguredSources(ctx, s.queries, input.Type, input.Status, input.After, input.Limit)
}

type syncParams struct {
	Sources []collect.ApprovedSource `json:"sources"`
}

func (s *Service) proposeSync(ctx context.Context, prepared PreparedTurn, turn *Turn, record *ToolRecord, input toolInput,
	evidence *ChangeEvidence, save func(*db.Queries) error) error {
	if reason := strings.TrimSpace(input.Reason); reason == "" || len(reason) > 2000 {
		record.Error = "A write reason of 1–2000 bytes is required."
		return nil
	}
	type sourceSelection struct {
		SourceID int64           `json:"sourceId"`
		Branches json.RawMessage `json:"branches"`
	}
	var request struct {
		Sources []sourceSelection `json:"sources"`
	}
	if err := decodeObject(string(input.Params), &request); err != nil || len(request.Sources) == 0 {
		record.Error = "collect_sources.sync requires a sources array with explicit source IDs."
		return nil
	}
	slices.SortFunc(request.Sources, func(a, b sourceSelection) int { return cmp.Compare(a.SourceID, b.SourceID) })

	params := syncParams{Sources: make([]collect.ApprovedSource, 0, len(request.Sources))}
	for i, selection := range request.Sources {
		if selection.SourceID < 1 || i > 0 && request.Sources[i-1].SourceID == selection.SourceID {
			record.Error = "collect_sources.sync requires distinct positive source IDs."
			return nil
		}
		var branches []string
		if selection.Branches != nil {
			if err := json.Unmarshal(selection.Branches, &branches); err != nil || len(branches) == 0 {
				record.Error = "Branch selections must contain one or more named branches."
				return nil
			}
			slices.Sort(branches)
			if len(slices.Compact(branches)) != len(branches) || slices.Contains(branches, "") {
				record.Error = "Branch selections must contain distinct, nonempty names."
				return nil
			}
		}
		resolveCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		scope, err := collect.ResolveSyncScope(resolveCtx, s.queries, selection.SourceID, branches)
		cancel()
		switch {
		case errors.Is(err, sql.ErrNoRows):
			record.Error = fmt.Sprintf("Collection source #%d was not found.", selection.SourceID)
			return nil
		case errors.Is(err, collect.ErrSyncScope):
			record.Error = err.Error()
			return nil
		case err != nil:
			return err
		}
		params.Sources = append(params.Sources, scope)
	}
	return s.proposeChange(ctx, prepared.sessionID, turn, record, syncOperation, params, input.Reason, evidence, save)
}

type syncPreviewBefore struct {
	Scope     syncParams
	Snapshots []collect.SyncSnapshot
}

func previewSync(ctx context.Context, tx *db.Queries, raw json.RawMessage) (pendingPreview, error) {
	var params syncParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return pendingPreview{}, err
	}
	preview := pendingPreview{Target: "Collection source sync", Diff: []ChangeDiff{}}
	snapshots := make([]collect.SyncSnapshot, 0, len(params.Sources))
	for _, source := range params.Sources {
		snapshot, err := collect.SnapshotSyncScope(ctx, tx, source)
		if errors.Is(err, collect.ErrSyncScope) {
			return pendingPreview{}, fmt.Errorf("%w: %s", errPendingTarget, err)
		}
		if err != nil {
			return pendingPreview{}, err
		}

		names := make([]string, 0, len(source.Branches))
		for _, branch := range source.Branches {
			names = append(names, branch.Name)
		}
		preview.Diff = append(preview.Diff, ChangeDiff{
			Target: fmt.Sprintf("%s (#%d)", snapshot.Source.Name, source.SourceID), Field: "Branches", After: names,
		})
		snapshots = append(snapshots, snapshot)
	}
	preview.Before = syncPreviewBefore{Scope: params, Snapshots: snapshots}
	return preview, nil
}
