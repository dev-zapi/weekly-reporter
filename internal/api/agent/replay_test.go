package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/db/dbtest"
)

func TestAgentReplaysAndCompactsPersistedToolReads(t *testing.T) {
	// Keep the large read below the active turn budget as tool schemas grow.
	const firstQuery = `{"operation":"list","params":{"date":"2026-12-09T00:00:00Z","limit":12}}`
	const secondQuery = `{"operation":"list","params":{"date":"2026-12-09T00:00:00Z","limit":1}}`
	const original = "Keep using the original date and order."
	const decision = "Use newest-first order for follow-up."
	longEvidence := strings.Repeat("Exact original timeline evidence. ", 22)
	var full, compact, again []aiclient.TranscriptMessage
	router := api.NewRouter(api.Options{
		Auth: auth.Options{Disabled: true}, Queries: db.New(dbtest.New(t)),
		EngineProvider: func(aiclient.Config, []aiclient.Tool, ...aiclient.StepOption) aiclient.StepProvider {
			return modelStep(func(_ context.Context, request aiclient.StepRequest, emit func(aiclient.Event) error) (*aiclient.StepResult, error) {
				if len(request.FunctionOutputs) > 0 {
					return &aiclient.StepResult{}, emit(aiclient.Event{Kind: aiclient.EventTextDelta, Text: decision})
				}
				switch request.Messages[len(request.Messages)-1].Text {
				case original:
					return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
						{ID: "first-read", Name: "events", Input: firstQuery},
						{ID: "second-read", Name: "events", Input: secondQuery},
					}}, nil
				case "Verify the full read.":
					full = request.Messages
				case "Verify the compacted read.":
					compact = request.Messages
				case "Verify the compacted read again.":
					again = request.Messages
				}
				return &aiclient.StepResult{}, nil
			})
		},
	})
	configureAgentModel(t, router)
	var newestID int64
	for i := 0; i < 13; i++ {
		event := agentRequest(t, router, http.MethodPost, "/api/events", fmt.Sprintf(
			`{"content":%q,"eventTime":"2026-12-09T10:%02d:00Z"}`, longEvidence, i,
		), http.StatusCreated)
		var created struct{ ID int64 }
		if err := json.Unmarshal(event.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		newestID = created.ID
	}
	path := createAgentSession(t, router)
	for i, message := range []string{original, "Verify the full read.", "Verify the compacted read.", "Verify the compacted read again."} {
		response := agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission(message, i, fmt.Sprint(i)), http.StatusOK)
		if !strings.Contains(response.Body.String(), `"status":"completed"`) {
			t.Fatalf("turn %d did not finish: %s", i, response.Body)
		}
	}
	if len(full) != 4 || full[0].Text != original || full[2].Text != decision || len(full[1].ToolCalls) != 2 || len(full[1].FunctionOutputs) != 2 {
		t.Fatalf("replay lost the original user message, decision, or paired tools: %#v", full)
	}
	for i, input := range []string{firstQuery, secondQuery} {
		call, result := full[1].ToolCalls[i], full[1].FunctionOutputs[i]
		if call.Input != input || call.ID != result.CallID || !strings.Contains(result.Output, longEvidence) {
			t.Fatalf("replay misplaced call or result %d: %v / %s", i, call, result.Output)
		}
	}
	if len(compact) < 2 || len(again) < 2 || compact[0].Text != original || compact[1].Text != again[1].Text {
		t.Fatalf("older transcript was not compacted consistently")
	}
	summary := compact[1].Text
	for _, want := range []string{decision, "first-read", "second-read", `"startDate":"2026-12-09"`, `"nextCursor":`, fmt.Sprintf(`"id":%d`, newestID)} {
		if !strings.Contains(summary, want) {
			t.Fatalf("compacted history lost %q: %s", want, summary)
		}
	}
	if strings.Index(summary, "first-read") > strings.Index(summary, "second-read") || strings.Contains(summary, longEvidence) {
		t.Fatalf("compacted history must preserve original tool order and omit event bodies")
	}
	history := agentRequest(t, router, http.MethodGet, path, "", http.StatusOK)
	if !strings.Contains(history.Body.String(), longEvidence) {
		t.Fatalf("compaction changed the persisted history")
	}
}

func TestAgentStopsAfterTwelveModelRequests(t *testing.T) {
	requests := 0
	router := api.NewRouter(api.Options{
		Auth: auth.Options{Disabled: true}, Queries: db.New(dbtest.New(t)),
		EngineProvider: func(aiclient.Config, []aiclient.Tool, ...aiclient.StepOption) aiclient.StepProvider {
			return modelStep(func(_ context.Context, _ aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
				requests++
				return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
					ID: fmt.Sprint(requests), Name: "events", Input: `{"operation":"list","params":{"date":"2026-12-09T00:00:00Z"}}`,
				}}}, nil
			})
		},
	})
	configureAgentModel(t, router)
	path := createAgentSession(t, router)
	submission := agentSubmission("Read the timeline.", 0, "maximum-steps")
	agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	replay := agentRequest(t, router, http.MethodPost, path+"/turns", submission, http.StatusOK)
	if requests != 12 || strings.Count(replay.Body.String(), `"operation":"events.list"`) != 12 ||
		!strings.Contains(replay.Body.String(), "model step limit") {
		t.Fatalf("expected twelve model requests and saved receipts, got %d requests: %s", requests, replay.Body)
	}
}
