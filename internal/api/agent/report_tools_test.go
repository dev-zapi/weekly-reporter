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

func TestAgentReportCreateReturnsDurableAppendAndExplicitWritingInputs(t *testing.T) {
	const start = "2026-12-06T00:00:00Z"
	const end = "2026-12-11T23:59:59Z"
	const title = "December delivery"
	var calls []aiclient.StepToolCall
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		return &aiclient.StepResult{}, nil
	})
	path := createAgentSession(t, router)
	create := fmt.Sprintf(`{"operation":"create","reason":"Requested weekly report.","params":{"title":%q,"weekStart":%q,"weekEnd":%q}}`, title, start, end)
	calls = []aiclient.StepToolCall{{ID: "create", Name: "reports", Input: create}, {ID: "retry", Name: "reports", Input: create}}
	submission := agentSubmission("Create "+title+" for "+start+" through "+end+".", 0, "create-report")
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	turn := replayAppendTurn(t, router, path, submission)
	if len(turn.WriteReceipts) != 1 || turn.WriteReceipts[0].Operation != "reports.create" {
		t.Fatalf("expected one durable report append, got %+v", turn.WriteReceipts)
	}
	id := turn.WriteReceipts[0].ResourceID
	undoPath := fmt.Sprintf("%s/write-receipts/%d/undo", path, turn.WriteReceipts[0].ID)
	calls = []aiclient.StepToolCall{
		{ID: "material", Name: "reports", Input: fmt.Sprintf(`{"operation":"read_writing_inputs","params":{"id":%d,"audience":"leadership","templateId":"official-general"}}`, id)},
	}
	submission = agentSubmission("Read the leadership writing materials.", 1, "read-material")
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	turn = replayAppendTurn(t, router, path, submission)
	material := turn.Steps[0].Tools[0].Receipt
	if material == nil {
		t.Fatalf("missing durable writing-material receipt: %+v", turn.Steps)
	}
	var result struct {
		ReceiptID        int64  `json:"receiptId"`
		ReportID         int64  `json:"reportId"`
		Audience         string `json:"audience"`
		SourceRevision   int64  `json:"sourceRevision"`
		EmptySourceDraft bool   `json:"emptySourceDraft"`
		GeneratePrompt   string `json:"generatePrompt"`
	}
	if err := json.Unmarshal(material.Result, &result); err != nil ||
		result.ReceiptID <= 0 || result.ReportID != id || result.Audience != "leadership" ||
		result.SourceRevision != 1 || !result.EmptySourceDraft || result.GeneratePrompt == "" ||
		!strings.Contains(string(material.Result), "official-general") || !strings.Contains(string(material.Result), "formal") ||
		strings.Contains(string(material.Result), "temperature") {
		t.Fatalf("invalid writing material: %s (%v)", material.Result, err)
	}
	agentRequest(t, router, http.MethodPost, undoPath, "", http.StatusConflict)

	agentRequest(t, router, http.MethodGet, "/api/prompts/system", "", http.StatusOK)
	agentRequest(t, router, http.MethodPut, "/api/prompts/system",
		`{"key":"generate","promptText":"Use the new verified outcomes instructions."}`, http.StatusOK)
	newSubmission := agentSubmission("Read the same materials again.", 2, "reread-material")
	agentRequest(t, router, http.MethodPost, path+"/turns", newSubmission, http.StatusOK)
	newTurn := replayAppendTurn(t, router, path, newSubmission)
	reread := newTurn.Steps[0].Tools[0].Receipt
	if reread == nil || !strings.Contains(string(reread.Result), "Use the new verified outcomes instructions.") {
		t.Fatalf("expected the current generate prompt, got %+v", reread)
	}
	original := replayAppendTurn(t, router, path, submission).Steps[0].Tools[0].Receipt
	if original == nil || string(original.Result) != string(material.Result) {
		t.Fatalf("later prompt updates changed the original writing material: %+v", original)
	}
}

func TestAgentReportChangesAndSameAudienceExternalHistory(t *testing.T) {
	const dates = `"weekStart":"2026-12-06T00:00:00Z","weekEnd":"2026-12-11T23:59:59Z"`
	var calls []aiclient.StepToolCall
	var outputs []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		outputs = append(outputs, request.FunctionOutputs...)
		return &aiclient.StepResult{}, nil
	})
	res := agentRequest(t, router, http.MethodPost, "/api/reports", `{"title":"External delivery",`+dates+`}`, http.StatusCreated)
	var created struct{ Report struct{ ID int64 } }
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil || created.Report.ID < 1 {
		t.Fatalf("create report: %s (%v)", res.Body, err)
	}
	id := created.Report.ID
	reportPath := fmt.Sprintf("/api/reports/%d", id)
	agentRequest(t, router, http.MethodPut, reportPath+"/final", `{"variant":"personal","content":"External private outcome"}`, http.StatusOK)
	agentRequest(t, router, http.MethodPut, reportPath+"/final", `{"variant":"leadership","content":"External shared outcome"}`, http.StatusOK)
	history := fmt.Sprintf(`{"reportId":%d,"audience":"leadership"}`, id)
	path := createAgentSession(t, router)
	calls = []aiclient.StepToolCall{
		{ID: "list", Name: "reports", Input: `{"operation":"list","params":{}}`},
		{ID: "search", Name: "reports", Input: `{"operation":"search","params":{"audience":"leadership","q":"shared outcome"}}`},
		{ID: "get", Name: "reports", Input: fmt.Sprintf(`{"operation":"get","params":{"id":%d,"audience":"leadership"}}`, id)},
		{ID: "preview", Name: "reports", Input: `{"operation":"preview","params":{"audience":"leadership",` + dates + `}}`},
		{ID: "history", Name: "query_report_list", Input: `{"audience":"leadership","query":"External shared outcome"}`},
		{ID: "content", Name: "query_report_content", Input: history},
		{ID: "rename", Name: "reports", Input: fmt.Sprintf(`{"operation":"update","reason":"Use the new title.","params":{"id":%d,"title":"Release delivery"}}`, id)},
	}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Review the leadership report and rename it.", 0, "view-report"), http.StatusOK)
	if len(outputs) != len(calls) {
		t.Fatalf("missing tool results: %+v", outputs)
	}
	for index, term := range []string{"External delivery", "External delivery", "External shared outcome",
		"\"variant\":\"leadership\"", "External shared outcome", "External shared outcome", "\"status\":\"pending\""} {
		if !strings.Contains(outputs[index].Output, term) || strings.Contains(outputs[index].Output, "External private outcome") {
			t.Fatalf("tool %s output = %s", calls[index].ID, outputs[index].Output)
		}
	}
	pending := readPendingChanges(t, router, path)
	if len(pending) != 1 || !strings.Contains(string(pending[0].Diff), "Release delivery") {
		t.Fatalf("missing title change: %+v", pending)
	}
	before := agentRequest(t, router, http.MethodGet, reportPath, "", http.StatusOK)
	if strings.Contains(before.Body.String(), "Release delivery") {
		t.Fatalf("report updated before confirmation: %s", before.Body)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(pending), http.StatusOK)

	calls = []aiclient.StepToolCall{
		{ID: "regenerate", Name: "reports", Input: fmt.Sprintf(`{"operation":"regenerate_source","reason":"Refresh the source drafts.","params":{"id":%d}}`, id)},
	}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Refresh the source drafts.", 1, "regenerate-report"), http.StatusOK)
	pending = readPendingChanges(t, router, path)
	if len(pending) != 2 || pending[0].Status != "pending" || !strings.Contains(string(pending[0].Diff), "stale") {
		t.Fatalf("missing regeneration effects: %+v", pending)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(pending[:1]), http.StatusOK)

	outputs = nil
	calls = []aiclient.StepToolCall{
		{ID: "current", Name: "query_report_content", Input: history},
		{ID: "stale", Name: "query_report_content", Input: fmt.Sprintf(`{"reportId":%d,"audience":"leadership","allowStale":true}`, id)},
		{ID: "delete", Name: "reports", Input: fmt.Sprintf(`{"operation":"delete","reason":"Remove this report.","params":{"id":%d}}`, id)},
	}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Read the stale final and delete the report.", 2, "stale-report"), http.StatusOK)
	if len(outputs) != 3 || !strings.Contains(outputs[0].Output, "NOT_AVAILABLE") ||
		!strings.Contains(outputs[1].Output, "External shared outcome") {
		t.Fatalf("stale history does not respect explicit selection: %+v", outputs)
	}
	pending = readPendingChanges(t, router, path)
	if len(pending) != 3 || pending[0].Status != "pending" || !strings.Contains(string(pending[0].Diff), "Release delivery") {
		t.Fatalf("missing deletion review: %+v", pending)
	}
	agentRequest(t, router, http.MethodGet, reportPath, "", http.StatusOK)
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(pending[:1]), http.StatusOK)
	agentRequest(t, router, http.MethodGet, reportPath, "", http.StatusNotFound)
}
