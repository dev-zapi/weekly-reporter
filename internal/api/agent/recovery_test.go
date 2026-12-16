package agent_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	systemagent "github.com/dev-zapi/weekly-reporter/internal/agent"
	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/db/dbtest"
)

type modelStep func(context.Context, aiclient.StepRequest, func(aiclient.Event) error) (*aiclient.StepResult, error)

func (step modelStep) RunStep(ctx context.Context, request aiclient.StepRequest, emit func(aiclient.Event) error) (*aiclient.StepResult, error) {
	return step(ctx, request, emit)
}

func TestAgentDisconnectPreservesReceiptsAndAllowsContinuation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	queries := db.New(dbtest.New(t))
	router := api.NewRouter(api.Options{
		Auth: auth.Options{Disabled: true}, Queries: queries,
		EngineProvider: func(aiclient.Config, []aiclient.Tool, ...aiclient.StepOption) aiclient.StepProvider {
			return modelStep(func(ctx context.Context, request aiclient.StepRequest, emit func(aiclient.Event) error) (*aiclient.StepResult, error) {
				if len(request.Messages) > 0 && request.Messages[len(request.Messages)-1].Text == "Continue the session" {
					return &aiclient.StepResult{}, emit(aiclient.Event{Kind: aiclient.EventTextDelta, Text: "Session resumed."})
				}
				if len(request.FunctionOutputs) == 0 {
					return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
						ID: "read", Name: "events", Input: `{"operation":"list","params":{"relativeRange":"today"}}`,
					}}}, nil
				}
				if err := emit(aiclient.Event{Kind: aiclient.EventTextDelta, Text: "Saved progress before disconnect."}); err != nil {
					return nil, err
				}
				<-ctx.Done()
				return nil, ctx.Err()
			})
		},
	})
	app := httptest.NewServer(router)
	defer app.Close()
	configureAgentModel(t, router)
	sessionPath := createAgentSession(t, router)
	submission := agentSubmission("Read existing events", 0, "disconnect")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, app.URL+sessionPath+"/turns", strings.NewReader(submission))
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() && !strings.Contains(lines.Text(), "Saved progress before disconnect.") {
	}
	if err := lines.Err(); err != nil || !strings.Contains(lines.Text(), "Saved progress before disconnect.") {
		t.Fatalf("disconnected before receiving progress: %v", err)
	}
	_ = res.Body.Close()

	var saved systemagent.Turn
	for saved.Status != "aborted" && ctx.Err() == nil {
		page := agentRequest(t, router, http.MethodPost, sessionPath+"/turns", submission, http.StatusOK)
		if err := json.Unmarshal(page.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Status == "running" {
			time.Sleep(10 * time.Millisecond)
		} else {
			break
		}
	}
	turnPath := fmt.Sprintf("%s/turns/%d", sessionPath, saved.ID)
	recovered := agentRequest(t, router, http.MethodGet, turnPath, "", http.StatusOK)
	for _, want := range []string{`"status":"aborted"`, "Saved progress before disconnect.", `"operation":"events.list"`, "connection closed"} {
		if !strings.Contains(recovered.Body.String(), want) {
			t.Fatalf("recovered turn missing %q: %s", want, recovered.Body)
		}
	}
	continued := agentRequest(t, router, http.MethodPost, sessionPath+"/turns", agentSubmission("Continue the session", 1, "continue"), http.StatusOK)
	if !strings.Contains(continued.Body.String(), "Session resumed.") {
		t.Fatalf("continue after disconnect: %s", continued.Body)
	}
}

func agentRequest(t *testing.T, router http.Handler, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, status, rec.Body)
	}
	return rec
}

func configureAgentModel(t *testing.T, router http.Handler) {
	t.Helper()
	agentRequest(t, router, http.MethodPut, "/api/settings/ai", `{"model":"scripted","protocol":"openai-compatible","apiUrl":"http://127.0.0.1/v1","apiKey":"scripted"}`, http.StatusOK)
}

func createAgentSession(t *testing.T, router http.Handler) string {
	t.Helper()
	response := agentRequest(t, router, http.MethodPost, "/api/agent/sessions", "", http.StatusCreated)
	var session systemagent.Session
	if err := json.Unmarshal(response.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("/api/agent/sessions/%d", session.ID)
}

func agentSubmission(message string, version int, id string) string {
	return fmt.Sprintf(`{"message":%q,"timeZone":"UTC","expectedSessionVersion":%d,"clientSubmissionId":%q}`, message, version, id)
}
