package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	systemagent "github.com/dev-zapi/weekly-reporter/internal/agent"
	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
)

func TestAgentWritesAnAudienceProposalFromAnIsolatedRequest(t *testing.T) {
	const candidate = "# Delivery\n\nPublished the approved release."
	var reportID, planID int64
	var requests []aiclient.StepRequest
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		requests = append(requests, request)
		switch len(requests) {
		case 1:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "plans", Name: "plan_comments", Input: fmt.Sprintf(`{"operation":"list","params":{"id":%d}}`, planID)},
				{ID: "private", Name: "query_report_content", Input: fmt.Sprintf(`{"reportId":%d,"audience":"personal"}`, reportID)},
			}}, nil
		case 2:
			for index, want := range []string{"PLAN-COMMENT", "personal FINAL SECRET"} {
				if len(request.FunctionOutputs) != 2 || !strings.Contains(request.FunctionOutputs[index].Output, want) {
					t.Fatalf("general request omitted fixture %q: %+v", want, request.FunctionOutputs)
				}
			}
			return &aiclient.StepResult{}, nil
		case 3:
			return &aiclient.StepResult{ResponseID: "general-provider-state", ToolCalls: []aiclient.StepToolCall{
				{ID: "live", Name: "events", Input: `{"operation":"list","params":{"date":"2026-12-09T00:00:00Z","limit":5}}`},
				writingInputsCall(reportID, "personal"),
				writingInputsCall(reportID, "leadership"),
			}}, nil
		case 4:
			serialized, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			received := string(serialized)
			for _, value := range []string{"personal FINAL SECRET", "general-provider-state", "UNFROZEN-EVENT", "PLAN-COMMENT"} {
				if strings.Contains(received, value) {
					t.Errorf("writing request contained %q: %s", value, received)
				}
			}
			if !strings.Contains(received, "Approved frozen evidence") || !strings.Contains(received, "leadership") {
				t.Errorf("writing request did not contain the selected source draft: %s", received)
			}
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "propose", Name: "propose_final_report", Input: fmt.Sprintf(`{"reportId":%d,"audience":"leadership","receiptId":2,"content":%q,"summary":["Lead with delivery"]}`, reportID, candidate)},
				{ID: "duplicate", Name: "propose_final_report", Input: fmt.Sprintf(`{"reportId":%d,"audience":"leadership","receiptId":2,"content":"Duplicate candidate","summary":[]}`, reportID)},
			}}, nil
		default:
			return &aiclient.StepResult{}, nil
		}
	})
	reportID = createProposalReport(t, router)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"personal","content":"personal FINAL SECRET"}`, http.StatusOK)
	agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"UNFROZEN-EVENT","eventTime":"2026-12-09T13:00:00Z"}`, http.StatusCreated)
	planID = responseID(t, agentRequest(t, router, http.MethodPost, "/api/plan-items",
		`{"scope":"week","weekStart":"2026-12-06T00:00:00Z","weekEnd":"2026-12-11T00:00:00Z","text":"Deploy the release"}`, http.StatusCreated))
	agentRequest(t, router, http.MethodPost, fmt.Sprintf("/api/plan-items/%d/comments", planID), `{"content":"PLAN-COMMENT"}`, http.StatusCreated)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Read the plan comments and personal final.", 0, "general"), http.StatusOK)
	response := agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Draft the leadership final.", 1, "leadership-proposal"), http.StatusOK)
	if !strings.Contains(response.Body.String(), `"proposal":`) || !strings.Contains(response.Body.String(), `"errorCode":"PROPOSAL_LIMIT"`) ||
		!strings.Contains(response.Body.String(), "UNFROZEN-EVENT") {
		t.Fatalf("expected one proposal and a repeat-call rejection: %s", response.Body)
	}
	reviewPath := path + "/proposals/1"
	review := agentRequest(t, router, http.MethodGet, reviewPath, "", http.StatusOK)
	for _, value := range []string{"Published the approved release.", `"finalRevision":0`, `"baselineContent":""`, `"status":"pending"`} {
		if !strings.Contains(review.Body.String(), value) {
			t.Errorf("review omitted %q: %s", value, review.Body)
		}
	}
	agentRequest(t, router, http.MethodGet, createAgentSession(t, router)+"/proposals/1", "", http.StatusNotFound)
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"leadership","content":"A concurrent edit","expectedFinalRevision":0}`, http.StatusOK)
	agentRequest(t, router, http.MethodPost, reviewPath+"/accept", `{"expectedFinalRevision":0}`, http.StatusConflict)
	review = agentRequest(t, router, http.MethodGet, reviewPath, "", http.StatusOK)
	if !strings.Contains(review.Body.String(), `"baselineContent":"A concurrent edit"`) || !strings.Contains(review.Body.String(), `"finalRevision":1`) {
		t.Fatalf("review did not refresh the baseline: %s", review.Body)
	}
	accepted := agentRequest(t, router, http.MethodPost, reviewPath+"/accept", `{"expectedFinalRevision":1}`, http.StatusOK)
	if !strings.Contains(accepted.Body.String(), `"finalRevision":2`) || !strings.Contains(accepted.Body.String(), `"agentProposalId":1`) {
		t.Fatalf("expected adopted source and one revision increment: %s", accepted.Body)
	}
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"leadership","content":"Direct edit","expectedFinalRevision":2}`, http.StatusOK)
	receiptAfterEdit := agentRequest(t, router, http.MethodPost, reviewPath+"/accept", `{"expectedFinalRevision":1}`, http.StatusOK)
	if receiptAfterEdit.Body.String() != accepted.Body.String() {
		t.Fatalf("adoption retry returned a different receipt: %s", receiptAfterEdit.Body)
	}
	adoptedReview := agentRequest(t, router, http.MethodGet, reviewPath, "", http.StatusOK)
	if !strings.Contains(adoptedReview.Body.String(), `"baselineContent":"A concurrent edit"`) ||
		!strings.Contains(adoptedReview.Body.String(), `"directEdits":[{"finalRevision":3,`) {
		t.Fatalf("adopted source lost its baseline or direct edit history: %s", adoptedReview.Body)
	}
	agentRequest(t, router, http.MethodPost, reviewPath+"/reject", "", http.StatusConflict)
	agentRequest(t, router, http.MethodDelete, path, "", http.StatusConflict)
	agentRequest(t, router, http.MethodDelete, report, "", http.StatusConflict)

	var replay systemagent.Turn
	response = agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Draft the leadership final.", 1, "leadership-proposal"), http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &replay); err != nil || len(replay.Steps) < 2 ||
		!strings.Contains(response.Body.String(), `"proposal":`) {
		t.Fatalf("proposal was not retained in turn replay: %s (%v)", response.Body, err)
	}
}

func writingInputsCall(reportID int64, audience string) aiclient.StepToolCall {
	return aiclient.StepToolCall{ID: "writing-" + audience, Name: "reports",
		Input: fmt.Sprintf(`{"operation":"read_writing_inputs","params":{"id":%d,"audience":%q}}`, reportID, audience)}
}

func createProposalReport(t *testing.T, router http.Handler) int64 {
	t.Helper()
	agentRequest(t, router, http.MethodPost, "/api/events", `{"content":"Approved frozen evidence","eventTime":"2026-12-09T12:00:00Z"}`, http.StatusCreated)
	response := agentRequest(t, router, http.MethodPost, "/api/reports",
		`{"title":"Release","weekStart":"2026-12-06T00:00:00Z","weekEnd":"2026-12-11T23:59:59Z"}`, http.StatusCreated)
	var payload struct{ Report struct{ ID int64 } }
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Report.ID <= 0 {
		t.Fatalf("report was not created: %s (%v)", response.Body, err)
	}
	return payload.Report.ID
}
