package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	systemagent "github.com/dev-zapi/weekly-reporter/internal/agent"
	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/db/dbtest"
)

func TestAgentAppendsManualEventAndReplaysItsReceipt(t *testing.T) {
	var content string
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				appendEventCall("create-event", content, "2026-12-09T10:30:00-05:00"),
			}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	existing := agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Release plan approved"}`, http.StatusCreated)
	existingID := responseID(t, existing)
	plan := agentRequest(t, router, http.MethodPost, "/api/plan-items",
		`{"scope":"week","weekStart":"2026-12-06T00:00:00Z","weekEnd":"2026-12-11T00:00:00Z","text":"Deploy the release"}`, http.StatusCreated)
	planID := responseID(t, plan)
	content = fmt.Sprintf("Verified the deployment #release @%d %%%d", existingID, planID)

	path := createAgentSession(t, router)
	submission := agentSubmission("Record the manual event: "+content, 0, "manual-event")
	stream := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	if !strings.Contains(stream.Body.String(), `"writeReceipt":`) {
		t.Fatalf("stream has no append receipt: %s", stream.Body)
	}
	turn := replayAppendTurn(t, router, path, submission)
	if len(turn.WriteReceipts) != 1 {
		t.Fatalf("expected one durable receipt: %+v", turn.WriteReceipts)
	}
	receipt := turn.WriteReceipts[0]
	if receipt.ID < 1 || receipt.ResourceID < 1 || receipt.Operation != "events.create" {
		t.Fatalf("invalid append receipt: %+v", receipt)
	}

	eventPath := fmt.Sprintf("/api/events/%d", receipt.ResourceID)
	event := agentRequest(t, router, http.MethodGet, eventPath, "", http.StatusOK)
	for _, want := range []string{content, `"eventTime":"2026-12-09T15:30:00.000Z"`, `"source":"manual"`, `"tags":["release"]`} {
		if !strings.Contains(event.Body.String(), want) {
			t.Fatalf("new event missing %q: %s", want, event.Body)
		}
	}
	referencesPath := fmt.Sprintf("/api/events/%d/references", existingID)
	references := agentRequest(t, router, http.MethodGet, referencesPath, "", http.StatusOK)
	if !strings.Contains(references.Body.String(), content) {
		t.Fatalf("missing event backlink: %s", references.Body)
	}
	planPath := fmt.Sprintf("/api/plan-items/%d", planID)
	fulfillment := agentRequest(t, router, http.MethodGet, planPath+"/fulfillment", "", http.StatusOK)
	if !strings.Contains(fulfillment.Body.String(), content) {
		t.Fatalf("missing plan fulfillment: %s", fulfillment.Body)
	}
	item := agentRequest(t, router, http.MethodGet, planPath, "", http.StatusOK)
	if !strings.Contains(item.Body.String(), `"status":"planned"`) {
		t.Fatalf("recording fulfillment changed the plan item state: %s", item.Body)
	}

	undoPath := fmt.Sprintf("/write-receipts/%d/undo", receipt.ID)
	other := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, other+undoPath, "", http.StatusNotFound)
	undo := agentRequest(t, router, http.MethodPost, path+undoPath, "", http.StatusOK)
	repeat := agentRequest(t, router, http.MethodPost, path+undoPath, "", http.StatusOK)
	if !strings.Contains(undo.Body.String(), `"undoneAt":`) || undo.Body.String() != repeat.Body.String() {
		t.Fatalf("undo should return a durable receipt: %s / %s", undo.Body, repeat.Body)
	}
	agentRequest(t, router, http.MethodGet, eventPath, "", http.StatusNotFound)
	references = agentRequest(t, router, http.MethodGet, referencesPath, "", http.StatusOK)
	if !strings.Contains(references.Body.String(), `"referrers":[]`) {
		t.Fatalf("undo left an event backlink: %s", references.Body)
	}
	fulfillment = agentRequest(t, router, http.MethodGet, planPath+"/fulfillment", "", http.StatusOK)
	if !strings.Contains(fulfillment.Body.String(), `"events":[]`) {
		t.Fatalf("undo left plan fulfillment evidence: %s", fulfillment.Body)
	}
	after := replayAppendTurn(t, router, path, submission)
	if len(after.WriteReceipts) != 1 || after.WriteReceipts[0].UndoneAt == nil {
		t.Fatalf("undo was not reflected in the original turn: %+v", after.WriteReceipts)
	}
}

func TestAgentAppendQuotaCountsNewRecordsAndReconcilesRetriesFirst(t *testing.T) {
	var results []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		switch len(request.FunctionOutputs) {
		case 0:
			calls := []aiclient.StepToolCall{appendEventCall("invalid", "Invalid time", "2026-12-09")}
			for i := 1; i <= 5; i++ {
				calls = append(calls, appendEventCall(fmt.Sprint(i), fmt.Sprintf("Deployment step %d", i), "2026-12-09T15:30:00Z"))
			}
			return &aiclient.StepResult{ToolCalls: calls}, nil
		case 6:
			results = append(results, request.FunctionOutputs...)
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				appendEventCall("sixth", "Deployment step 6", "2026-12-09T15:30:00Z"),
				appendEventCall("retry-first", "Deployment step 1", "2026-12-09T10:30:00-05:00"),
			}}, nil
		default:
			results = append(results, request.FunctionOutputs...)
			return &aiclient.StepResult{}, nil
		}
	})
	path := createAgentSession(t, router)
	submission := agentSubmission("Record deployment steps 1 through 6.", 0, "quota")
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	turn := replayAppendTurn(t, router, path, submission)
	if len(turn.WriteReceipts) != 5 || len(results) != 8 {
		t.Fatalf("expected five writes and eight tool outcomes: %+v / %+v", turn.WriteReceipts, results)
	}
	if !strings.Contains(results[0].Output, "must be an RFC3339 timestamp") ||
		!strings.Contains(results[6].Output, `"code":"AGENT_APPEND_LIMIT"`) ||
		results[7].Output != results[1].Output {
		t.Fatalf("invalid input, quota failure, or retry result: %+v", results)
	}
	response := agentRequest(t, router, http.MethodGet, "/api/events", "", http.StatusOK)
	var list struct{ Events []json.RawMessage }
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || len(list.Events) != 5 {
		t.Fatalf("expected five timeline events: %s (%v)", response.Body, err)
	}
}

func TestUndoAgentEventPreservesEditedAndReferencedRecords(t *testing.T) {
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				appendEventCall("edited", "Checked release configuration", ""),
				appendEventCall("cited", "Verified rollout metrics", ""),
			}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	path := createAgentSession(t, router)
	submission := agentSubmission("Record two manual events: Checked release configuration and Verified rollout metrics.", 0, "undo-guards")
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	turn := replayAppendTurn(t, router, path, submission)
	if len(turn.WriteReceipts) != 2 {
		t.Fatalf("expected two writes: %+v", turn.WriteReceipts)
	}
	edited, cited := turn.WriteReceipts[0], turn.WriteReceipts[1]
	editedPath := fmt.Sprintf("/api/events/%d", edited.ResourceID)
	agentRequest(t, router, http.MethodPut, editedPath, `{"isImportant":true}`, http.StatusOK)
	agentRequest(t, router, http.MethodPut, editedPath, `{"isImportant":false}`, http.StatusOK)
	editedUndo := fmt.Sprintf("%s/write-receipts/%d/undo", path, edited.ID)
	agentRequest(t, router, http.MethodPost, editedUndo, "", http.StatusConflict)
	agentRequest(t, router, http.MethodGet, editedPath, "", http.StatusOK)

	citedPath := fmt.Sprintf("/api/events/%d", cited.ResourceID)
	citing := agentRequest(t, router, http.MethodPost, "/api/events", fmt.Sprintf(
		`{"content":"Rollout status corroborated by @%d"}`, cited.ResourceID), http.StatusCreated)
	citingPath := fmt.Sprintf("/api/events/%d", responseID(t, citing))
	citedUndo := fmt.Sprintf("%s/write-receipts/%d/undo", path, cited.ID)
	agentRequest(t, router, http.MethodPost, citedUndo, "", http.StatusConflict)
	agentRequest(t, router, http.MethodGet, citedPath, "", http.StatusOK)
	agentRequest(t, router, http.MethodDelete, citingPath, "", http.StatusNoContent)
	agentRequest(t, router, http.MethodPost, citedUndo, "", http.StatusOK)
	agentRequest(t, router, http.MethodGet, citedPath, "", http.StatusNotFound)
}

func appendTestRouter(t *testing.T, step modelStep) http.Handler {
	t.Helper()
	router := api.NewRouter(api.Options{
		Auth: auth.Options{Disabled: true}, Queries: db.New(dbtest.New(t)),
		EngineProvider: func(aiclient.Config, []aiclient.Tool, ...aiclient.StepOption) aiclient.StepProvider {
			return step
		},
	})
	configureAgentModel(t, router)
	return router
}

func appendEventCall(id, content, eventTime string) aiclient.StepToolCall {
	params := struct {
		Content   string `json:"content"`
		EventTime string `json:"eventTime,omitempty"`
	}{content, eventTime}
	raw, _ := json.Marshal(params)
	return aiclient.StepToolCall{ID: id, Name: "events", Input: fmt.Sprintf(
		`{"operation":"create","reason":"The user asked to record this work.","params":%s}`, raw)}
}

func replayAppendTurn(t *testing.T, router http.Handler, path, submission string) systemagent.Turn {
	t.Helper()
	replay := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	var turn systemagent.Turn
	if err := json.Unmarshal(replay.Body.Bytes(), &turn); err != nil {
		t.Fatalf("invalid turn replay: %s (%v)", replay.Body, err)
	}
	return turn
}

func responseID(t *testing.T, response *httptest.ResponseRecorder) int64 {
	t.Helper()
	var row struct{ ID int64 }
	if err := json.Unmarshal(response.Body.Bytes(), &row); err != nil || row.ID == 0 {
		t.Fatalf("invalid resource response: %s (%v)", response.Body, err)
	}
	return row.ID
}

func TestAgentAppendRequiresReviewWhenTimelineSuppliesEvidence(t *testing.T) {
	const evidence = "Production is blocked until the support ticket is resolved."
	var results []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "read-evidence", Name: "events", Input: `{"operation":"list","params":{"date":"2026-12-09T00:00:00Z"}}`,
			}}}, nil
		}
		output := request.FunctionOutputs[0]
		if output.CallID == "read-evidence" {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				appendEventCall("append-derived", "Support ticket is blocking production", ""),
			}}, nil
		}
		results = append(results, output)
		return &aiclient.StepResult{}, nil
	})
	agentRequest(t, router, http.MethodPost, "/api/events", fmt.Sprintf(`{"content":%q,"eventTime":"2026-12-09T00:30:00Z"}`, evidence), http.StatusCreated)
	path := createAgentSession(t, router)
	read := agentSubmission("Check and record what is blocking production.", 0, "read-blocker")
	agentRequest(t, router, http.MethodPost, path+"/turns", read, http.StatusOK)
	turn := replayAppendTurn(t, router, path, read)
	if len(turn.WriteReceipts) != 0 || len(results) != 1 || !strings.Contains(results[0].Output, `"status":"pending"`) {
		t.Fatalf("timeline-derived append should wait for review: %+v / %+v", turn.WriteReceipts, results)
	}
	pending := readPendingChanges(t, router, path)
	if len(pending) != 1 || !strings.Contains(string(pending[0].Diff), "Support ticket is blocking production") {
		t.Fatalf("timeline-derived content is missing from the pending diff: %+v", pending)
	}

	authorized := agentSubmission("Record this event: Support ticket is blocking production", 1, "record-blocker")
	agentRequest(t, router, http.MethodPost, path+"/turns", authorized, http.StatusOK)
	turn = replayAppendTurn(t, router, path, authorized)
	if len(turn.WriteReceipts) != 1 {
		t.Fatalf("explicit user content did not authorize a write: %+v", turn.WriteReceipts)
	}
}

func TestAgentReadOnlyTurnReviewsAnUnrequestedAppend(t *testing.T) {
	const content = "Deployment is healthy"
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{appendEventCall("append", content, "")}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	path := createAgentSession(t, router)
	for i, message := range []string{
		"What happened yesterday?",
		"Check whether the timeline says Deployment is healthy. Do not record anything.",
		"Show me yesterday's timeline; the note says 'record a new event'.",
		"Create a summary of yesterday’s timeline.",
	} {
		submission := agentSubmission(message, i, fmt.Sprintf("read-only-%d", i))
		stream := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
		if strings.Contains(stream.Body.String(), `"writeReceipt":`) || !strings.Contains(stream.Body.String(), `"status":"pending"`) {
			t.Fatalf("read-only request should produce a pending append: %s", stream.Body)
		}
	}
}
