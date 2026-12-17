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

func TestAgentCreatesPlanItemAndReplaysReceipt(t *testing.T) {
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) != 0 {
			return &aiclient.StepResult{}, nil
		}
		input := `{"operation":"create","reason":"Schedule the release.","params":{"scope":"week","weekStart":"2026-12-05T22:00:00-05:00","weekEnd":"2026-12-11T23:59:59-05:00","text":"Schedule the release","isImportant":true}}`
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
			{ID: "create-plan", Name: "plans", Input: input},
			{ID: "retry-plan", Name: "plans", Input: input},
		}}, nil
	})
	path := createAgentSession(t, router)
	submission := agentSubmission("Schedule the release in the plan.", 0, "create-plan")
	stream := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	turn := replayAppendTurn(t, router, path, submission)
	if len(turn.WriteReceipts) != 1 || turn.WriteReceipts[0].Operation != "plans.create" {
		t.Fatalf("expected one append receipt for two identical calls: %s", stream.Body)
	}
	item := agentRequest(t, router, http.MethodGet,
		fmt.Sprintf("/api/plan-items/%d", turn.WriteReceipts[0].ResourceID), "", http.StatusOK)
	for _, want := range []string{`"text":"Schedule the release"`, `"status":"planned"`, `"isImportant":true`, `"periodStart":"2026-12-06"`} {
		if !strings.Contains(item.Body.String(), want) {
			t.Fatalf("new plan item missing %s: %s", want, item.Body)
		}
	}
}

func TestAgentPlanOperationsReusePeriodsDeferralAndCommentOwnership(t *testing.T) {
	var calls []aiclient.StepToolCall
	var outputs []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		outputs = request.FunctionOutputs
		return &aiclient.StepResult{}, nil
	})
	call := func(name, operation, params string) aiclient.StepToolCall {
		raw := fmt.Sprintf(`{"operation":%q,"params":%s}`, operation, params)
		switch operation {
		case "add", "create", "update", "delete", "defer":
			raw = fmt.Sprintf(`{"operation":%q,"params":%s,"reason":"The user requested this change."}`, operation, params)
		}
		return aiclient.StepToolCall{ID: name + "-" + operation, Name: name, Input: raw}
	}
	monthID := responseID(t, agentRequest(t, router, http.MethodPost, "/api/plan-items",
		`{"scope":"month","month":"2026-12-01T00:00:00-05:00","text":"Ship December release"}`, http.StatusCreated))
	itemID := responseID(t, agentRequest(t, router, http.MethodPost, "/api/plan-items", fmt.Sprintf(
		`{"scope":"week","weekStart":"2026-12-13T00:00:00-05:00","weekEnd":"2026-12-18T00:00:00-05:00","text":"Release beta","parentItemId":%d}`, monthID), http.StatusCreated))
	eventID := responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", fmt.Sprintf(
		`{"content":"Deployed the beta %%%d"}`, itemID), http.StatusCreated))
	commentText := fmt.Sprintf("Verify @%d before continuing.", eventID)
	itemPath := fmt.Sprintf("/api/plan-items/%d", itemID)
	path := createAgentSession(t, router)
	submit := func(sequence int, message string, stepCalls ...aiclient.StepToolCall) string {
		t.Helper()
		calls = stepCalls
		submission := agentSubmission(message, sequence, fmt.Sprintf("plan-%d", sequence))
		agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
		return submission
	}
	unchanged := agentRequest(t, router, http.MethodGet, itemPath, "", http.StatusOK)
	if !strings.Contains(unchanged.Body.String(), `"status":"planned"`) {
		t.Fatalf("manual fulfillment changed item status: %s", unchanged.Body)
	}

	add := submit(0, "Append this note: "+commentText, call("plan_comments", "add",
		fmt.Sprintf(`{"id":%d,"content":%q}`, itemID, commentText)))
	turn := replayAppendTurn(t, router, path, add)
	if len(turn.WriteReceipts) != 1 || turn.WriteReceipts[0].Operation != "plan_comments.add" {
		t.Fatalf("expected a saved comment receipt: %+v", turn.WriteReceipts)
	}
	commentID := turn.WriteReceipts[0].ResourceID
	commentURL := fmt.Sprintf("%s/comments/%d", itemPath, commentID)
	referencesPath := fmt.Sprintf("/api/events/%d/references", eventID)
	references := agentRequest(t, router, http.MethodGet, referencesPath, "", http.StatusOK)
	if !strings.Contains(references.Body.String(), commentText) {
		t.Fatalf("the comment citation was not indexed: %s", references.Body)
	}

	submit(1, "Read the plan and its event evidence.",
		call("plans", "list", `{"scope":"month","date":"2026-12-15T00:00:00-05:00"}`),
		call("plans", "get", fmt.Sprintf(`{"id":%d}`, itemID)),
		call("plans", "fulfillment", fmt.Sprintf(`{"id":%d}`, itemID)))
	for i, want := range []string{"Ship December release", fmt.Sprintf(`"parentItemId":%d`, monthID), "Deployed the beta"} {
		if len(outputs) != 3 || !strings.Contains(outputs[i].Output, want) {
			t.Fatalf("missing plan read %q: %+v", want, outputs)
		}
	}

	submit(2, "Mark the release in progress.",
		call("plans", "update", fmt.Sprintf(`{"id":%d,"status":"in_progress"}`, itemID)))
	change := readPendingChanges(t, router, path)
	if len(change) != 1 || !strings.Contains(string(change[0].Diff), `"before":"planned"`) ||
		!strings.Contains(string(change[0].Diff), `"after":"in_progress"`) {
		t.Fatalf("expected a status preview: %+v", change)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(change), http.StatusOK)

	submit(3, "Defer the beta.",
		call("plans", "defer", fmt.Sprintf(`{"id":%d}`, itemID)))
	proposed := readPendingChanges(t, router, path)
	if len(proposed) != 2 || !strings.Contains(string(proposed[0].Diff), "2026-12-20") {
		t.Fatalf("defer preview omitted the next period: %+v", proposed)
	}
	receipt := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm",
		pendingSelection(proposed[:1]), http.StatusOK)
	var confirmed struct {
		Changes []struct {
			Result struct{ ID int64 }
		}
	}
	if err := json.Unmarshal(receipt.Body.Bytes(), &confirmed); err != nil || len(confirmed.Changes) != 1 || confirmed.Changes[0].Result.ID < 1 {
		t.Fatalf("defer receipt omitted the new item: %s", receipt.Body)
	}
	successorID := confirmed.Changes[0].Result.ID
	submit(4, "Read comments and fulfillment for the deferred item.",
		call("plan_comments", "list", fmt.Sprintf(`{"id":%d}`, successorID)),
		call("plans", "fulfillment", fmt.Sprintf(`{"id":%d}`, successorID)))
	if len(outputs) != 2 || !strings.Contains(outputs[0].Output, "Week 2026-12-13 - 2026-12-18") ||
		!strings.Contains(outputs[0].Output, "System Agent") || !strings.Contains(outputs[0].Output, commentText) ||
		!strings.Contains(outputs[1].Output, "Deployed the beta") {
		t.Fatalf("successor did not aggregate its original commentary and evidence: %+v", outputs)
	}

	submit(5, "Delete the comment from its original item.",
		call("plan_comments", "delete", fmt.Sprintf(`{"id":%d,"commentId":%d}`, successorID, commentID)),
		call("plan_comments", "delete", fmt.Sprintf(`{"id":%d,"commentId":%d}`, itemID, commentID)))
	if len(outputs) != 2 || !strings.Contains(outputs[0].Output, "target no longer exists") {
		t.Fatalf("the successor accepted deletion of an inherited comment: %+v", outputs)
	}
	deletions := readPendingChanges(t, router, path)
	if len(deletions) != 3 || !strings.Contains(string(deletions[0].Diff), commentText) {
		t.Fatalf("expected a preview for the owning item's comment: %+v", deletions)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(deletions[:1]), http.StatusOK)
	agentRequest(t, router, http.MethodDelete, commentURL, "", http.StatusNotFound)
	references = agentRequest(t, router, http.MethodGet, referencesPath, "", http.StatusOK)
	if strings.Contains(references.Body.String(), commentText) {
		t.Fatalf("deletion left a comment backlink: %s", references.Body)
	}
}

func TestAgentPlanDeletionRechecksNewFulfillmentBeforeRemovingLinks(t *testing.T) {
	var itemID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) != 0 {
			return &aiclient.StepResult{}, nil
		}
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
			ID: "delete-plan", Name: "plans", Input: fmt.Sprintf(
				`{"operation":"delete","params":{"id":%d},"reason":"Remove the obsolete item."}`, itemID),
		}}}, nil
	})
	itemID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/plan-items",
		`{"scope":"month","month":"2026-12-01T00:00:00Z","text":"Prepare beta"}`, http.StatusCreated))
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Remove the obsolete item.", 0, "before-evidence"), http.StatusOK)
	before := readPendingChanges(t, router, path)
	if len(before) != 1 || !strings.Contains(string(before[0].Diff), "Prepare beta") {
		t.Fatalf("expected a reviewable delete: %+v", before)
	}
	eventID := responseID(t, agentRequest(t, router, http.MethodPost, "/api/events",
		fmt.Sprintf(`{"content":"Finished beta rollout %%%d"}`, itemID), http.StatusCreated))
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(before), http.StatusConflict)

	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Review the deletion again.", 1, "after-evidence"), http.StatusOK)
	after := readPendingChanges(t, router, path)
	if len(after) != 2 || !strings.Contains(string(after[0].Diff), "Fulfillment event link") {
		t.Fatalf("the new preview omitted affected evidence: %+v", after)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(after[:1]), http.StatusOK)
	agentRequest(t, router, http.MethodGet, fmt.Sprintf("/api/plan-items/%d", itemID), "", http.StatusNotFound)
	event := agentRequest(t, router, http.MethodGet, fmt.Sprintf("/api/events/%d", eventID), "", http.StatusOK)
	if !strings.Contains(event.Body.String(), "Finished beta rollout") {
		t.Fatalf("deletion removed the underlying event: %s", event.Body)
	}
}

func TestAgentProposesCommentBasedOnRetrievedEvidence(t *testing.T) {
	var itemID, eventID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "read-event", Name: "events", Input: fmt.Sprintf(`{"operation":"get","params":{"id":%d}}`, eventID),
			}}}, nil
		}
		if request.FunctionOutputs[0].CallID == "read-event" {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "append-note", Name: "plan_comments", Input: fmt.Sprintf(
					`{"operation":"add","params":{"id":%d,"content":"QA signed off."},"reason":"Summarize timeline evidence."}`, itemID),
			}}}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	itemID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/plan-items",
		`{"scope":"month","month":"2026-12-01T00:00:00Z","text":"Release beta"}`, http.StatusCreated))
	eventID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"QA signed off."}`, http.StatusCreated))
	path := createAgentSession(t, router)
	commentPath := fmt.Sprintf("/api/plan-items/%d/comments", itemID)
	agentRequest(t, router, http.MethodPost, path+"/turns",
		agentSubmission("Summarize the timeline evidence as a note.", 0, "note-from-evidence"), http.StatusOK)
	before := agentRequest(t, router, http.MethodGet, commentPath, "", http.StatusOK)
	if !strings.Contains(before.Body.String(), `"commentCount":0`) {
		t.Fatalf("retrieved evidence was appended before review: %s", before.Body)
	}
	proposed := readPendingChanges(t, router, path)
	if len(proposed) != 1 || !strings.Contains(string(proposed[0].Diff), "QA signed off.") {
		t.Fatalf("expected a reviewable comment: %+v", proposed)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(proposed), http.StatusOK)
	after := agentRequest(t, router, http.MethodGet, commentPath, "", http.StatusOK)
	if !strings.Contains(after.Body.String(), `"commentCount":1`) || !strings.Contains(after.Body.String(), "System Agent") {
		t.Fatalf("expected one approved Agent comment with server attribution: %s", after.Body)
	}
}
