package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
)

func TestAgentProposalAdoptsAnnotationHandlingAtomically(t *testing.T) {
	const candidate = "# New delivery\n\nReplacement release text."
	const baseline = "# Original delivery\n\nOriginal release text.\n\nUnaddressed evidence."
	var reportID, firstID, secondID int64
	var step, receiptID int
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		step++
		switch step % 4 {
		case 1:
			receiptID++
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{writingInputsCall(reportID, "leadership")}}, nil
		case 2:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{annotationCall("ledger", "list", fmt.Sprintf(`{"reportId":%d,"audience":"leadership"}`, reportID))}}, nil
		case 3:
			if len(request.FunctionOutputs) != 1 || !strings.Contains(request.FunctionOutputs[0].Output, "Rewrite the release") {
				t.Fatalf("requested annotations missing from writing context: %+v", request.FunctionOutputs)
			}
			secondRevision := 1
			if receiptID > 1 {
				secondRevision = 2
			}
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "propose", Name: "propose_final_report",
				Input: fmt.Sprintf(`{"reportId":%d,"audience":"leadership","receiptId":%d,"content":%q,"summary":[],"annotationHandling":[
					{"annotationId":%d,"expectedRevision":1,"action":"resolve_and_reanchor","anchor":{"exact":"Replacement release"},"reply":"Updated the delivery."},
					{"annotationId":%d,"expectedRevision":%d,"action":"resolve"}]}`, reportID, receiptID, candidate, firstID, secondID, secondRevision),
			}}}, nil
		default:
			return &aiclient.StepResult{}, nil
		}
	})
	reportID = createProposalReport(t, router)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	base := report + "/variants/leadership/annotations"
	agentRequest(t, router, http.MethodPut, report+"/final", fmt.Sprintf(`{"variant":"leadership","content":%q}`, baseline), http.StatusOK)
	firstID = responseID(t, agentRequest(t, router, http.MethodPost, base, `{"body":"Rewrite the release","anchor":{"exact":"Original release"}}`, http.StatusCreated))
	secondID = responseID(t, agentRequest(t, router, http.MethodPost, base, `{"body":"Review delivery","anchor":{"blockIndex":0}}`, http.StatusCreated))
	agentRequest(t, router, http.MethodPost, base, `{"body":"Leave open","anchor":{"blockIndex":2}}`, http.StatusCreated)
	path := createAgentSession(t, router)
	submit := func(version int) string {
		t.Helper()
		result := agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Revise the leadership final and address its annotations.", version, fmt.Sprintf("draft-%d", version)), http.StatusOK)
		if !strings.Contains(result.Body.String(), `"proposal":`) {
			t.Fatalf("proposal was not created: %s", result.Body)
		}
		return fmt.Sprintf("%s/proposals/%d", path, version+1)
	}
	review := func(proposal string, expected ...string) string {
		t.Helper()
		response := agentRequest(t, router, http.MethodGet, proposal, "", http.StatusOK)
		for _, value := range expected {
			if !strings.Contains(response.Body.String(), value) {
				t.Errorf("proposal review missing %q: %s", value, response.Body)
			}
		}
		var result struct {
			AnnotationReviewVersion string
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.AnnotationReviewVersion == "" {
			t.Fatalf("review has no annotation version: %s (%v)", response.Body, err)
		}
		return fmt.Sprintf(`{"expectedFinalRevision":1,"expectedAnnotationReviewVersion":%q}`, result.AnnotationReviewVersion)
	}
	proposal := submit(0)
	expected := review(proposal, "Original release", "Replacement release", `"action":"resolve_and_reanchor"`, `"number":"A3"`)
	agentRequest(t, router, http.MethodPost, base+"/A2/replies", `{"body":"Concurrent reply"}`, http.StatusCreated)
	agentRequest(t, router, http.MethodPost, proposal+"/accept", expected, http.StatusConflict)
	refreshed := review(proposal, "The annotation changed. Reload it and try again")
	agentRequest(t, router, http.MethodPost, proposal+"/accept", refreshed, http.StatusConflict)
	thread := agentRequest(t, router, http.MethodGet, base+"/A1", "", http.StatusOK)
	if strings.Contains(thread.Body.String(), "Updated the delivery") || !strings.Contains(thread.Body.String(), `"revision":1`) {
		t.Fatalf("failed adoption changed the first annotation: %s", thread.Body)
	}
	bundle := agentRequest(t, router, http.MethodGet, report, "", http.StatusOK)
	if strings.Contains(bundle.Body.String(), "Replacement release text") {
		t.Fatalf("failed adoption changed the final: %s", bundle.Body)
	}
	agentRequest(t, router, http.MethodPost, proposal+"/reject", "", http.StatusOK)
	thread = agentRequest(t, router, http.MethodGet, base+"/A1", "", http.StatusOK)
	if !strings.Contains(thread.Body.String(), `"status":"open"`) || !strings.Contains(thread.Body.String(), `"replies":[]`) {
		t.Fatalf("rejection had annotation side effects: %s", thread.Body)
	}
	proposal = submit(1)
	expected = review(proposal, `"action":"resolve_and_reanchor"`)
	accepted := agentRequest(t, router, http.MethodPost, proposal+"/accept", expected, http.StatusOK)
	for _, value := range []string{`"finalRevision":2`, `"annotationImpact"`, `"number":"A3"`, `"kind":"reanchored"`, `"kind":"resolved"`, `"kind":"system-agent"`, `"sessionId":1`, `"turnId":2`, "Updated the delivery."} {
		if !strings.Contains(accepted.Body.String(), value) {
			t.Errorf("adoption receipt missing %q: %s", value, accepted.Body)
		}
	}
	thread = agentRequest(t, router, http.MethodGet, base+"/A3", "", http.StatusOK)
	if !strings.Contains(thread.Body.String(), `"status":"open"`) || !strings.Contains(thread.Body.String(), `"revision":1`) {
		t.Fatalf("adoption changed the undeclared annotation: %s", thread.Body)
	}
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"leadership","content":"Competing edit","expectedFinalRevision":1}`, http.StatusConflict)
	retry := agentRequest(t, router, http.MethodPost, proposal+"/accept", expected, http.StatusOK)
	if retry.Body.String() != accepted.Body.String() {
		t.Fatalf("repeating adoption changed the receipt: %s", retry.Body)
	}
}

func annotationCall(id, operation, params string) aiclient.StepToolCall {
	return aiclient.StepToolCall{ID: id, Name: "report_annotations",
		Input: fmt.Sprintf(`{"operation":%q,"params":%s}`, operation, params)}
}

func TestAgentAnnotationReadsRequireUserScopeAndRespectBudgets(t *testing.T) {
	var reportID int64
	var step int
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		step++
		withParams := func(id, operation, audience, more string) aiclient.StepToolCall {
			return annotationCall(id, operation, fmt.Sprintf(`{"reportId":%d,"audience":%q%s}`, reportID, audience, more))
		}
		switch step {
		case 1:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{withParams("unrequested", "list", "leadership", "")}}, nil
		case 2:
			if len(request.FunctionOutputs) != 1 || !strings.Contains(request.FunctionOutputs[0].Output, "ANNOTATION_REQUEST_REQUIRED") {
				t.Fatalf("annotation read was not blocked: %+v", request.FunctionOutputs)
			}
		case 3:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				withParams("wrong-audience", "list", "personal", ""),
				withParams("large-page", "list", "leadership", `,"limit":50`),
				withParams("resolved", "list", "leadership", `,"status":"resolved","anchorState":"active"`),
				withParams("detail", "get", "leadership", `,"number":"A2"`),
				withParams("fourth", "list", "leadership", ""),
			}}, nil
		case 4:
			if len(request.FunctionOutputs) != 5 {
				t.Fatalf("missing annotation tool results: %+v", request.FunctionOutputs)
			}
			for i, want := range []string{"ANNOTATION_SCOPE_MISMATCH", `"nextOffset":`, "Resolved item", "HEAVY-REPLY", "ANNOTATION_READ_LIMIT"} {
				output := request.FunctionOutputs[i].Output
				if !strings.Contains(output, want) || len(output) > 4000 || strings.Contains(output, "PERSONAL SECRET") {
					t.Errorf("unexpected result %d (want %s under budget): %s", i, want, output)
				}
			}
			if strings.Contains(request.FunctionOutputs[1].Output, "Resolved item") {
				t.Error("default annotation page included a resolved item")
			}
		}
		return &aiclient.StepResult{}, nil
	})
	reportID = createProposalReport(t, router)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	leadership := report + "/variants/leadership/annotations"
	personal := report + "/variants/personal/annotations"
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"leadership","content":"# Published"}`, http.StatusOK)
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"personal","content":"# Personal"}`, http.StatusOK)
	agentRequest(t, router, http.MethodPost, personal, `{"body":"PERSONAL SECRET","anchor":{"blockIndex":0}}`, http.StatusCreated)
	agentRequest(t, router, http.MethodPost, leadership, `{"body":"Resolved item","anchor":{"blockIndex":0}}`, http.StatusCreated)
	agentRequest(t, router, http.MethodPost, leadership+"/A1/resolve", `{"expectedRevision":1}`, http.StatusOK)
	for range 22 {
		agentRequest(t, router, http.MethodPost, leadership, fmt.Sprintf(`{"body":%q,"anchor":{"blockIndex":0}}`, strings.Repeat("本期发布", 100)), http.StatusCreated)
	}
	agentRequest(t, router, http.MethodPost, leadership+"/A2/replies", fmt.Sprintf(`{"body":%q}`, "HEAVY-REPLY "+strings.Repeat("🥇", 1000)), http.StatusCreated)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Give me the status without reading any annotations.", 0, "unrequested-read"), http.StatusOK)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Show the leadership final annotations and the thread for A2.", 1, "annotation-read"), http.StatusOK)
}

func TestAgentAnnotationReplyReusesAppendReceiptAndQuota(t *testing.T) {
	var reportID int64
	var step int
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		step++
		if step == 1 {
			var calls []aiclient.StepToolCall
			for i, body := range []string{"First", "First", "Second", "Third", "Fourth", "Fifth", "Sixth"} {
				calls = append(calls, aiclient.StepToolCall{ID: fmt.Sprint(i), Name: "report_annotations",
					Input: fmt.Sprintf(`{"operation":"reply","reason":"Requested by the user","params":{"reportId":%d,"audience":"leadership","number":"A1","body":%q}}`, reportID, body)})
			}
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		if len(request.FunctionOutputs) != 7 || request.FunctionOutputs[0].Output != request.FunctionOutputs[1].Output ||
			!strings.Contains(request.FunctionOutputs[6].Output, "AGENT_APPEND_LIMIT") {
			t.Fatalf("append retry or quota failed: %+v", request.FunctionOutputs)
		}
		return &aiclient.StepResult{}, nil
	})
	reportID = createProposalReport(t, router)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	ledger := report + "/variants/leadership/annotations"
	agentRequest(t, router, http.MethodPut, report+"/final", `{"variant":"leadership","content":"# Published"}`, http.StatusOK)
	agentRequest(t, router, http.MethodPost, ledger, `{"body":"Check delivery","anchor":{"blockIndex":0}}`, http.StatusCreated)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Reply to leadership annotation A1 with First, Second, Third, Fourth, Fifth and Sixth as separate replies.", 0, "add-replies"), http.StatusOK)
	thread := agentRequest(t, router, http.MethodGet, ledger+"/A1", "", http.StatusOK)
	got := thread.Body.String()
	if strings.Count(got, `"kind":"reply"`) != 5 || strings.Count(got, `"author":{"kind":"system-agent","sessionId":1,"turnId":1}`) != 5 ||
		strings.Count(got, `"body":"First"`) != 1 || strings.Contains(got, "Sixth") {
		t.Fatalf("unexpected saved thread: %s", got)
	}
	agentRequest(t, router, http.MethodPost, path+"/write-receipts/1/undo", "", http.StatusConflict)
	agentRequest(t, router, http.MethodPost, path+"/write-receipts/5/undo", "", http.StatusOK)
	thread = agentRequest(t, router, http.MethodGet, ledger+"/A1", "", http.StatusOK)
	if strings.Contains(thread.Body.String(), "Fifth") {
		t.Fatalf("undo retained the most recent reply: %s", thread.Body)
	}
}

func TestAgentContinuesInterruptedWritingWithScopedAnnotationReceipt(t *testing.T) {
	var reportID, annotationID int64
	var step int
	const requestedEdit = "Check the leadership release wording"
	const otherAudience = "PERSONAL ANNOTATION CONTENT"
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		step++
		annotation := func(audience string) aiclient.StepToolCall {
			return annotationCall("annotations", "get", fmt.Sprintf(`{"reportId":%d,"audience":%q,"number":"A1"}`, reportID, audience))
		}
		switch step {
		case 1, 4:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{writingInputsCall(reportID, "leadership")}}, nil
		case 2:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{annotation("leadership")}}, nil
		case 3:
			return nil, fmt.Errorf("connection closed after reading the annotation")
		case 5:
			raw, _ := json.Marshal(request.Messages)
			if !strings.Contains(string(raw), requestedEdit) || strings.Contains(string(raw), otherAudience) {
				t.Errorf("continued writing context missing scoped annotation: %s", raw)
			}
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "propose", Name: "propose_final_report",
				Input: fmt.Sprintf(`{"reportId":%d,"audience":"leadership","receiptId":1,"content":"Revised release","summary":[],"annotationHandling":[{"annotationId":%d,"expectedRevision":1,"action":"resolve"}]}`, reportID, annotationID),
			}}}, nil
		case 7:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{writingInputsCall(reportID, "personal")}}, nil
		case 8:
			raw, _ := json.Marshal(request.Messages)
			if strings.Contains(string(raw), requestedEdit) {
				t.Errorf("continued writing leaked the earlier audience's annotation: %s", raw)
			}
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{annotation("personal")}}, nil
		default:
			return &aiclient.StepResult{}, nil
		}
	})
	reportID = createProposalReport(t, router)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	for _, audience := range []string{"leadership", "personal"} {
		agentRequest(t, router, http.MethodPut, report+"/final", fmt.Sprintf(`{"variant":%q,"content":"Original final"}`, audience), http.StatusOK)
		body := requestedEdit
		if audience == "personal" {
			body = otherAudience
		}
		res := agentRequest(t, router, http.MethodPost, report+"/variants/"+audience+"/annotations", fmt.Sprintf(`{"body":%q,"anchor":{"blockIndex":0}}`, body), http.StatusCreated)
		if audience == "leadership" {
			annotationID = responseID(t, res)
		}
	}
	path := createAgentSession(t, router)
	first := agentSubmission("Use Weekly report writing for the leadership final and address annotation A1.", 0, "write")
	agentRequest(t, router, http.MethodPost, path+"/turns", first, http.StatusOK)
	resume := func(message string, version int, id string) *httptest.ResponseRecorder {
		submission := strings.TrimSuffix(agentSubmission(message, version, id), "}") + `,"resumeTurnId":1}`
		return agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	}
	continued := resume("Continue writing.", 1, "continue-writing")
	if !strings.Contains(continued.Body.String(), `"proposal":`) {
		t.Errorf("continued proposal did not use the saved annotation permission: %s", continued.Body)
	}
	switched := resume("Continue writing the personal final.", 2, "switch-audience")
	if !strings.Contains(switched.Body.String(), "ANNOTATION_REQUEST_REQUIRED") || strings.Contains(switched.Body.String(), otherAudience) {
		t.Errorf("switching audiences inherited annotation access: %s", switched.Body)
	}
}
