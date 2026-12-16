package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
)

func TestAgentEventChangeRequiresConfirmationAndReplaysReceipt(t *testing.T) {
	var eventID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "correct-event", Name: "events",
				Input: fmt.Sprintf(`{"operation":"update","reason":"Correct the recorded release status.","params":{"id":%d,"content":"Verified deployment #release"}}`, eventID),
			}}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	created := agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Started the deployment #rollout"}`, http.StatusCreated)
	eventID = responseID(t, created)
	eventPath := fmt.Sprintf("/api/events/%d", eventID)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Correct the deployment event.", 0, "correct-event"), http.StatusOK)

	pending := readPendingChanges(t, router, path)
	if len(pending) != 1 || pending[0].Version == "" || pending[0].Status != "pending" ||
		!strings.Contains(string(pending[0].Diff), "Started the deployment #rollout") ||
		!strings.Contains(string(pending[0].Diff), "Verified deployment #release") {
		t.Fatalf("expected reviewable event change, got %+v", pending)
	}
	before := agentRequest(t, router, http.MethodGet, eventPath, "", http.StatusOK)
	if !strings.Contains(before.Body.String(), "Started the deployment #rollout") {
		t.Fatalf("proposal changed the event: %s", before.Body)
	}

	confirm := pendingSelection(pending)
	res := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", confirm, http.StatusOK)
	retry := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", confirm, http.StatusOK)
	if res.Body.String() != retry.Body.String() || !strings.Contains(res.Body.String(), `"status":"confirmed"`) {
		t.Fatalf("confirmation should replay its durable receipt: %s / %s", res.Body, retry.Body)
	}
	after := agentRequest(t, router, http.MethodGet, eventPath, "", http.StatusOK)
	if !strings.Contains(after.Body.String(), "Verified deployment #release") || !strings.Contains(after.Body.String(), `"tags":["release"]`) {
		t.Fatalf("confirmed edit did not update event and tag index: %s", after.Body)
	}
}

type pendingView struct {
	ID      int64
	Version string
	Status  string
	Diff    json.RawMessage
}

func readPendingChanges(t *testing.T, router http.Handler, path string) []pendingView {
	t.Helper()
	response := agentRequest(t, router, http.MethodGet, path+"/pending-changes", "", http.StatusOK)
	var page struct{ Changes []pendingView }
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("invalid pending changes response: %s (%v)", response.Body, err)
	}
	return page.Changes
}

func pendingSelection(changes []pendingView) string {
	type selection struct {
		ID              int64  `json:"id"`
		ExpectedVersion string `json:"expectedVersion"`
	}
	items := make([]selection, 0, len(changes))
	for _, change := range changes {
		items = append(items, selection{ID: change.ID, ExpectedVersion: change.Version})
	}
	body, _ := json.Marshal(struct {
		Changes []selection `json:"changes"`
	}{items})
	return string(body)
}

func TestAgentBatchConflictRollsBackEarlierChangesAndAllowsDiscard(t *testing.T) {
	var eventID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "event-update", Name: "events", Input: fmt.Sprintf(
					`{"operation":"update","reason":"Mark the release important.","params":{"id":%d,"isImportant":true}}`, eventID)},
				{ID: "tag-rename", Name: "tags", Input: `{"operation":"rename","reason":"Use the new label.","params":{"from":"rollout","to":"release"}}`},
			}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	eventID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Primary deployment #rollout"}`, http.StatusCreated))
	eventPath := fmt.Sprintf("/api/events/%d", eventID)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Mark the event important and rename the tag.", 0, "batch"), http.StatusOK)
	proposed := readPendingChanges(t, router, path)
	if len(proposed) != 2 || !strings.Contains(string(proposed[0].Diff), "Primary deployment #release") {
		t.Fatalf("expected an event edit and tag preview: %+v", proposed)
	}

	t.Run("overlapping changes use preview order", func(t *testing.T) {
		// The first displayed operation renames the tag. That invalidates
		// the event edit's preview. The reverse order would succeed because
		// the tag preview tracks event content, not its importance flag.
		agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(proposed), http.StatusConflict)
		event := agentRequest(t, router, http.MethodGet, eventPath, "", http.StatusOK)
		if !strings.Contains(event.Body.String(), `"tags":["rollout"]`) ||
			!strings.Contains(event.Body.String(), `"isImportant":false`) {
			t.Fatalf("overlapping batch did not roll back: %s", event.Body)
		}
	})

	agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"A newly tagged event #rollout"}`, http.StatusCreated)
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(proposed), http.StatusConflict)
	event := agentRequest(t, router, http.MethodGet, eventPath, "", http.StatusOK)
	if !strings.Contains(event.Body.String(), `"isImportant":false`) {
		t.Fatalf("earlier event edit survived a stale batch: %s", event.Body)
	}
	for _, change := range readPendingChanges(t, router, path) {
		if change.Status != "pending" {
			t.Fatalf("failed batch resolved change %+v", change)
		}
	}
	other := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, other+"/pending-changes/confirm", pendingSelection(proposed), http.StatusNotFound)
	discard := fmt.Sprintf("/pending-changes/%d/discard", proposed[0].ID)
	agentRequest(t, router, http.MethodPost, other+discard, "", http.StatusNotFound)
	abandoned := agentRequest(t, router, http.MethodPost, path+discard, "", http.StatusOK)
	retry := agentRequest(t, router, http.MethodPost, path+discard, "", http.StatusOK)
	if abandoned.Body.String() != retry.Body.String() || !strings.Contains(retry.Body.String(), `"status":"discarded"`) {
		t.Fatalf("discard should replay its durable receipt: %s / %s", abandoned.Body, retry.Body)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(proposed[:1]), http.StatusConflict)
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(proposed[1:]), http.StatusOK)
}

func TestAgentPendingQuotaCapsNewProposalsAndPreservesRetries(t *testing.T) {
	var eventID int64
	var results []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			calls := make([]aiclient.StepToolCall, 0, 22)
			for i := 0; i < 22; i++ {
				calls = append(calls, aiclient.StepToolCall{ID: fmt.Sprint(i), Name: "events", Input: fmt.Sprintf(
					`{"operation":"update","reason":"Review candidate","params":{"id":%d,"content":"Candidate %d"}}`, eventID, i%21)})
			}
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		results = append(results, request.FunctionOutputs...)
		return &aiclient.StepResult{}, nil
	})
	eventID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Original event"}`, http.StatusCreated))
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Prepare event edit candidates.", 0, "quota"), http.StatusOK)
	changes := readPendingChanges(t, router, path)
	if len(changes) != 20 || len(results) != 22 || !strings.Contains(results[20].Output, "AGENT_PENDING_LIMIT") ||
		results[0].Output != results[21].Output {
		t.Fatalf("expected 20 saved proposals, a quota error and a replayed proposal: %d changes; %+v", len(changes), results)
	}
	tooMany := append(changes, pendingView{ID: 999, Version: "future"})
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(tooMany), http.StatusBadRequest)
}

func TestAgentReadsEventDetailsHeatmapReferencesAndTags(t *testing.T) {
	var eventID int64
	var outputs []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "detail", Name: "events", Input: fmt.Sprintf(`{"operation":"get","params":{"id":%d}}`, eventID)},
				{ID: "heatmap", Name: "events", Input: `{"operation":"heatmap","params":{"days":2}}`},
				{ID: "references", Name: "events", Input: fmt.Sprintf(`{"operation":"references","params":{"id":%d,"limit":1}}`, eventID)},
				{ID: "tags", Name: "tags", Input: `{"operation":"list","params":{"limit":1}}`},
				{ID: "invalid", Name: "events", Input: fmt.Sprintf(`{"operation":"get","params":{"id":%d,"content":"overwrite"}}`, eventID)},
			}}, nil
		}
		outputs = append(outputs, request.FunctionOutputs...)
		return &aiclient.StepResult{}, nil
	})
	eventID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Verified deployment #release"}`, http.StatusCreated))
	for _, text := range []string{"Confirmed the report", "Shared the changes"} {
		agentRequest(t, router, http.MethodPost, "/api/events", fmt.Sprintf(`{"content":%q}`, fmt.Sprintf("%s @%d", text, eventID)), http.StatusCreated)
	}
	path := createAgentSession(t, router)
	submission := strings.Replace(agentSubmission("Check the timeline evidence.", 0, "direct-reads"), `"timeZone":"UTC"`, `"timeZone":"America/New_York"`, 1)
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	if len(outputs) != 5 {
		t.Fatalf("expected five tool responses, got %+v", outputs)
	}
	for i, want := range []string{"Verified deployment #release", `"timeZone":"America/New_York"`, `"nextOffset":1`, `"tags":[{"name":"release","count":1}]`, `"error":`} {
		if !strings.Contains(outputs[i].Output, want) {
			t.Fatalf("result for %s omitted %q: %s", outputs[i].CallID, want, outputs[i].Output)
		}
	}
}

func TestAgentConfirmedRemovalFollowsEventAndTagDomainRules(t *testing.T) {
	var eventID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "delete-event", Name: "events", Input: fmt.Sprintf(
					`{"operation":"delete","reason":"Remove the completed event.","params":{"id":%d}}`, eventID)},
				{ID: "delete-tag", Name: "tags", Input: `{"operation":"delete","reason":"Remove the old classification.","params":{"name":"obsolete"}}`},
			}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	eventID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Old timeline event"}`, http.StatusCreated))
	refText := fmt.Sprintf("Cross-check @%d", eventID)
	refID := responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", fmt.Sprintf(
		`{"content":%q}`, "Cross-check #obsolete @"+fmt.Sprint(eventID)), http.StatusCreated))
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Remove the event and clear the old tag.", 0, "remove"), http.StatusOK)
	proposed := readPendingChanges(t, router, path)
	if len(proposed) != 2 || !strings.Contains(string(proposed[1].Diff), "Referring events") {
		t.Fatalf("deletion preview omitted backlink impact: %+v", proposed)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(proposed), http.StatusOK)
	agentRequest(t, router, http.MethodGet, fmt.Sprintf("/api/events/%d", eventID), "", http.StatusNotFound)
	ref := agentRequest(t, router, http.MethodGet, fmt.Sprintf("/api/events/%d", refID), "", http.StatusOK)
	if !strings.Contains(ref.Body.String(), refText) || !strings.Contains(ref.Body.String(), `"tags":[]`) {
		t.Fatalf("confirmed removal changed citation text or left the tag index: %s", ref.Body)
	}
}

func TestAgentDiscardsPendingBatchAtomicallyInReviewOrder(t *testing.T) {
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) != 0 {
			return &aiclient.StepResult{}, nil
		}
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
			appendEventCall("first", "First proposed event", ""),
			appendEventCall("second", "Second proposed event", ""),
		}}, nil
	})
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Show the timeline.", 0, "review-only"), http.StatusOK)
	changes := readPendingChanges(t, router, path)
	if len(changes) != 2 {
		t.Fatalf("expected two pending appends, got %+v", changes)
	}
	discard := path + "/pending-changes/discard"
	stale := changes[1]
	stale.Version = "stale"
	agentRequest(t, router, http.MethodPost, discard, pendingSelection([]pendingView{changes[0], stale}), http.StatusConflict)
	pending := readPendingChanges(t, router, path)
	if pending[0].Status != "pending" || pending[1].Status != "pending" {
		t.Fatalf("failed batch partially discarded changes: %+v", pending)
	}
	first := agentRequest(t, router, http.MethodPost, discard, pendingSelection([]pendingView{changes[1], changes[0]}), http.StatusOK)
	retry := agentRequest(t, router, http.MethodPost, discard, pendingSelection(changes), http.StatusOK)
	if first.Body.String() != retry.Body.String() {
		t.Fatalf("batch discard did not replay its receipts: %s / %s", first.Body, retry.Body)
	}
	var result struct{ Changes []pendingView }
	if err := json.Unmarshal(first.Body.Bytes(), &result); err != nil || len(result.Changes) != 2 ||
		result.Changes[0].ID != changes[0].ID || result.Changes[0].Status != "discarded" || result.Changes[1].Status != "discarded" {
		t.Fatalf("expected discarded receipts in review order: %s (%v)", first.Body, err)
	}
}
