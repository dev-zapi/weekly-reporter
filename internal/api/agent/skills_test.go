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

func TestAgentLoadsNamedSkillBeforeFirstRequest(t *testing.T) {
	var system string
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		system = request.System
		return &aiclient.StepResult{}, nil
	})
	catalog := agentRequest(t, router, http.MethodGet, "/api/agent/skills", "", http.StatusOK)
	for _, id := range []string{"timeline-plan-review", "weekly-report-writing"} {
		if !strings.Contains(catalog.Body.String(), id) {
			t.Fatalf("missing skill %s in %s", id, catalog.Body)
		}
	}
	path := createAgentSession(t, router)
	submission := agentSubmission("Use Timeline and plan review for last week's work.", 0, "select")
	start := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	turn := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	var saved struct {
		Skill struct {
			ID, Version, Mode, Source, Instructions string
		}
	}
	if err := json.Unmarshal(turn.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Skill.ID != "timeline-plan-review" || saved.Skill.Mode != "selected" ||
		saved.Skill.Source != "application" || !strings.HasPrefix(saved.Skill.Version, "sha256:") ||
		saved.Skill.Instructions == "" || !strings.Contains(system, saved.Skill.Instructions) {
		t.Fatalf("named skill did not reach the first model request: %+v\n%s\n%s", saved.Skill, start.Body, system)
	}
	different := strings.TrimSuffix(submission, "}") + fmt.Sprintf(",%q:%q}", "skillId", "weekly-report-writing")
	agentRequest(t, router, http.MethodPost, path+"/turns", different, http.StatusConflict)
}

func TestAgentContinuesLoadedSkillWithSavedEffects(t *testing.T) {
	var systems []string
	var calls []aiclient.StepToolCall
	failAfterWrite := true
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		systems = append(systems, request.System)
		if len(calls) == 0 {
			if failAfterWrite {
				return nil, fmt.Errorf("provider disconnected after saving the event")
			}
			return &aiclient.StepResult{}, nil
		}
		call := calls[0]
		calls = calls[1:]
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{call}}, nil
	})
	path := createAgentSession(t, router)
	load := aiclient.StepToolCall{ID: "load", Name: "skills", Input: `{"operation":"load","params":{"id":"timeline-plan-review"}}`}
	event := aiclient.StepToolCall{ID: "append", Name: "events", Input: `{"operation":"create","params":{"content":"Shipped the candidate.","eventTime":"2026-12-16T12:00:00Z"},"reason":"Record what shipped."}`}
	calls = []aiclient.StepToolCall{load, event}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Record Shipped the candidate.", 0, "load"), http.StatusOK)

	type skillTurn struct {
		ID     int64
		Status string
		Skill  struct {
			Mode, Version, Instructions, ToolCallID string
		}
		Steps []struct {
			Tools []struct {
				WriteReceiptID int64
			}
		}
	}
	replayed := func(submission string) skillTurn {
		t.Helper()
		result := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
		var turn skillTurn
		if err := json.Unmarshal(result.Body.Bytes(), &turn); err != nil {
			t.Fatal(err)
		}
		return turn
	}
	original := replayed(agentSubmission("Record Shipped the candidate.", 0, "load"))
	if original.Status != "failed" || original.Skill.Mode != "loaded" || original.Skill.ToolCallID != "load" || len(systems) != 3 ||
		strings.Contains(systems[0], original.Skill.Instructions) || !strings.Contains(systems[1], original.Skill.Instructions) {
		t.Fatalf("unexpected load: %+v", original)
	}
	receiptID := original.Steps[1].Tools[0].WriteReceiptID
	if receiptID < 1 {
		t.Fatalf("missing original write receipt: %+v", original)
	}

	// The model resends the completed append with an equivalent explicit time.
	event.Input = strings.Replace(event.Input, "2026-12-16T12:00:00Z", "2026-12-16T07:00:00-05:00", 1)
	failAfterWrite = false
	resume := aiclient.StepToolCall{ID: "resume", Name: "skills", Input: fmt.Sprintf(
		`{"operation":"load","params":{"resumeTurnId":%d}}`, original.ID)}
	calls = []aiclient.StepToolCall{resume, event}
	submission := agentSubmission("Continue the review.", 1, "resume")
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	resumed := replayed(submission)
	if resumed.Skill.Mode != "resumed" || resumed.Skill.Version != original.Skill.Version ||
		resumed.Skill.Instructions != original.Skill.Instructions || resumed.Skill.ToolCallID != "resume" {
		t.Fatalf("unexpected continued skill: %+v", resumed)
	}
	if got := resumed.Steps[1].Tools[0].WriteReceiptID; got != receiptID {
		t.Fatalf("continued write receipt = %d, want original %d", got, receiptID)
	}
}

func TestAgentContinuesWritingWithOriginalMaterialsAndProposal(t *testing.T) {
	var reportID int64
	var step int
	const candidate = "# Verified release\n\nApproved frozen evidence."
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		step++
		switch step {
		case 1, 4:
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{writingInputsCall(reportID, "leadership")}}, nil
		case 2, 5:
			if len(request.Messages) < 1 || !strings.Contains(request.Messages[0].Text, `"receiptId":1`) ||
				!strings.Contains(request.System, "Active built-in skill: Weekly report writing") {
				t.Fatalf("writing request did not use the original scoped receipt: %+v", request)
			}
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
				ID: "propose", Name: "propose_final_report", Input: fmt.Sprintf(
					`{"reportId":%d,"audience":"leadership","receiptId":1,"content":%q,"summary":[]}`, reportID, candidate),
			}}}, nil
		default:
			return &aiclient.StepResult{}, nil
		}
	})
	reportID = createProposalReport(t, router)
	path := createAgentSession(t, router)
	submission := agentSubmission("Use Weekly report writing for the leadership final.", 0, "write")
	first := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	if !strings.Contains(first.Body.String(), `"id":1,"sessionId":1,"turnId":1`) {
		t.Fatalf("original proposal receipt is missing: %s", first.Body)
	}
	agentRequest(t, router, http.MethodPost, path+"/proposals/1/accept", `{"expectedFinalRevision":0}`, http.StatusOK)

	resume := strings.TrimSuffix(agentSubmission("Continue the leadership writing workflow.", 1, "continue-writing"), "}") +
		`,"resumeTurnId":1}`
	continued := agentRequest(t, router, http.MethodPost, path+"/turns", resume, http.StatusOK)
	if !strings.Contains(continued.Body.String(), `"proposal":{"id":1,"sessionId":1,"turnId":1`) ||
		!strings.Contains(continued.Body.String(), `"status":"accepted"`) {
		t.Fatalf("continued proposal did not reuse the adoption receipt: %s", continued.Body)
	}
	agentRequest(t, router, http.MethodGet, path+"/proposals/2", "", http.StatusNotFound)
}
