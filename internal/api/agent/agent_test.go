package agent_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
	"github.com/dev-zapi/weekly-reporter/internal/api"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/db"
	"github.com/dev-zapi/weekly-reporter/internal/db/dbtest"
)

type waitingModel struct{ started chan<- aiclient.StepRequest }

func (model waitingModel) RunStep(ctx context.Context, request aiclient.StepRequest, emit func(aiclient.Event) error) (*aiclient.StepResult, error) {
	if err := emit(aiclient.Event{Kind: aiclient.EventTextDelta, Text: "Partial response."}); err != nil {
		return nil, err
	}
	model.started <- request
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestAgentTurnAdmissionReplayAndStop(t *testing.T) {
	started := make(chan aiclient.StepRequest, 1)
	router := api.NewRouter(api.Options{
		Auth: auth.Options{Disabled: true}, Queries: db.New(dbtest.New(t)),
		EngineProvider: func(aiclient.Config, []aiclient.Tool, ...aiclient.StepOption) aiclient.StepProvider {
			return waitingModel{started: started}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	config := request(http.MethodPut, "/api/settings/ai", `{"model":"scripted","protocol":"openai-compatible","apiUrl":"http://127.0.0.1/v1","apiKey":"scripted","temperature":0}`)
	if config.Code != http.StatusOK {
		t.Fatalf("configure model: %d %s", config.Code, config.Body)
	}
	created := request(http.MethodPost, "/api/agent/sessions", "")
	var session struct {
		ID      int64 `json:"id"`
		Version int64 `json:"version"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil || created.Code != http.StatusCreated || session.ID < 1 || session.Version != 0 {
		t.Fatalf("create session: %d %s, %v", created.Code, created.Body, err)
	}
	sessionPath := "/api/agent/sessions/" + strconv.FormatInt(session.ID, 10)
	turnsPath := sessionPath + "/turns"
	submission := `{"message":"Yesterday’s work","timeZone":"America/New_York","expectedSessionVersion":0,"clientSubmissionId":"first","reasoningEffort":"medium","pageContext":{"page":"timeline","eventId":27}}`

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- request(http.MethodPost, turnsPath, submission) }()
	select {
	case modelRequest := <-started:
		if !strings.Contains(modelRequest.System, `Current page hints (this turn only): {"page":"timeline","eventId":27}`) {
			t.Fatalf("model did not receive the active page: %s", modelRequest.System)
		}
		if modelRequest.OmitTemperature || modelRequest.Temperature != 0 {
			t.Fatalf("actual model sampling = %+v", modelRequest)
		}
	case res := <-first:
		t.Fatalf("turn exited before the model started: %d %s", res.Code, res.Body)
	case <-ctx.Done():
		t.Fatal("turn did not start")
	}

	replayed := request(http.MethodPost, turnsPath, submission)
	var turn struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(replayed.Body.Bytes(), &turn); err != nil || replayed.Code != http.StatusOK || turn.ID < 1 || turn.Status != "running" {
		t.Fatalf("replay while running: %d %s, %v", replayed.Code, replayed.Body, err)
	}
	changed := request(http.MethodPost, turnsPath, strings.Replace(submission, "Yesterday’s work", "Different message", 1))
	if changed.Code != http.StatusConflict {
		t.Fatalf("changed replay: %d %s", changed.Code, changed.Body)
	}
	changedEffort := request(http.MethodPost, turnsPath, strings.Replace(submission, "medium", "high", 1))
	if changedEffort.Code != http.StatusConflict {
		t.Fatalf("changed reasoning effort replay: %d %s", changedEffort.Code, changedEffort.Body)
	}
	changedPage := request(http.MethodPost, turnsPath, strings.Replace(submission, `"eventId":27`, `"eventId":28`, 1))
	if changedPage.Code != http.StatusConflict {
		t.Fatalf("changed page context replay: %d %s", changedPage.Code, changedPage.Body)
	}
	invalidPage := request(http.MethodPost, turnsPath, strings.Replace(submission, `"page":"timeline"`, `"page":"plans"`, 1))
	if invalidPage.Code != http.StatusBadRequest {
		t.Fatalf("invalid page context: %d %s", invalidPage.Code, invalidPage.Body)
	}
	another := request(http.MethodPost, turnsPath, `{"message":"A second turn","timeZone":"America/New_York","expectedSessionVersion":1,"clientSubmissionId":"second"}`)
	if another.Code != http.StatusConflict {
		t.Fatalf("parallel submission: %d %s", another.Code, another.Body)
	}
	archiveWhileRunning := request(http.MethodPatch, sessionPath, `{"archived":true,"expectedSessionVersion":1}`)
	if archiveWhileRunning.Code != http.StatusConflict {
		t.Fatalf("archive during active turn: %d %s", archiveWhileRunning.Code, archiveWhileRunning.Body)
	}
	deleteWhileRunning := request(http.MethodDelete, sessionPath, "")
	if deleteWhileRunning.Code != http.StatusConflict {
		t.Fatalf("delete during active turn: %d %s", deleteWhileRunning.Code, deleteWhileRunning.Body)
	}
	renamed := request(http.MethodPatch, sessionPath, `{"title":"Renamed in another window","expectedSessionVersion":1}`)
	if renamed.Code != http.StatusOK {
		t.Fatalf("rename during active turn: %d %s", renamed.Code, renamed.Body)
	}
	staleReplay := request(http.MethodPost, turnsPath, strings.Replace(submission, `"expectedSessionVersion":0`, `"expectedSessionVersion":2`, 1))
	if staleReplay.Code != http.StatusConflict {
		t.Fatalf("changed version for replay: %d %s", staleReplay.Code, staleReplay.Body)
	}

	turnPath := turnsPath + "/" + strconv.FormatInt(turn.ID, 10)
	stopped := request(http.MethodPost, turnPath+"/stop", "")
	if stopped.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", stopped.Code, stopped.Body)
	}
	select {
	case res := <-first:
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"status":"aborted"`) {
			t.Fatalf("finish: %d %s", res.Code, res.Body)
		}
	case <-ctx.Done():
		t.Fatal("turn did not stop")
	}
	persisted := request(http.MethodGet, turnPath, "")
	if persisted.Code != http.StatusOK || !strings.Contains(persisted.Body.String(), "Partial response.") ||
		!strings.Contains(persisted.Body.String(), `"status":"aborted"`) ||
		!strings.Contains(persisted.Body.String(), `"pageContext":{"page":"timeline","eventId":27}`) ||
		!strings.Contains(persisted.Body.String(), `"requestedReasoningEffort":"medium"`) ||
		!strings.Contains(persisted.Body.String(), `"effortFallback":true`) ||
		!strings.Contains(persisted.Body.String(), `"temperature":0`) {
		t.Fatalf("load stopped turn: %d %s", persisted.Code, persisted.Body)
	}
	retry := request(http.MethodPost, turnsPath, submission)
	if retry.Code != http.StatusOK || retry.Body.String() != persisted.Body.String() {
		t.Fatalf("retry of stopped turn after session rename: %d %s", retry.Code, retry.Body)
	}
	stoppedAgain := request(http.MethodPost, turnPath+"/stop", "")
	if stoppedAgain.Code != http.StatusOK || stoppedAgain.Body.String() != persisted.Body.String() {
		t.Fatalf("repeat stop: %d %s", stoppedAgain.Code, stoppedAgain.Body)
	}
	deleted := request(http.MethodDelete, sessionPath, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete after stop: %d %s", deleted.Code, deleted.Body)
	}
	afterDelete := request(http.MethodGet, turnPath, "")
	if afterDelete.Code != http.StatusNotFound {
		t.Fatalf("turn after session deletion: %d %s", afterDelete.Code, afterDelete.Body)
	}
}

func TestAgentSessionLifecycle(t *testing.T) {
	router := api.NewRouter(api.Options{
		Auth: auth.Options{Disabled: true}, Queries: db.New(dbtest.New(t)),
	})
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/agent/sessions"+path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, status, rec.Body)
		}
		return rec
	}
	created := request(http.MethodPost, "", "", http.StatusCreated)
	var session struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	path := "/" + strconv.FormatInt(session.ID, 10)
	renamed := request(http.MethodPatch, path, `{"title":"Project notes","expectedSessionVersion":0}`, http.StatusOK)
	if !strings.Contains(renamed.Body.String(), `"title":"Project notes","version":1`) {
		t.Fatalf("rename: %s", renamed.Body)
	}
	request(http.MethodPatch, path, `{"archived":true,"expectedSessionVersion":0}`, http.StatusConflict)
	archived := request(http.MethodPatch, path, `{"archived":true,"expectedSessionVersion":1}`, http.StatusOK)
	if !strings.Contains(archived.Body.String(), `"archived":true`) {
		t.Fatalf("archive: %s", archived.Body)
	}
	active := request(http.MethodGet, "?archived=false", "", http.StatusOK)
	if strings.Contains(active.Body.String(), "Project notes") {
		t.Fatalf("active sessions: %s", active.Body)
	}
	archive := request(http.MethodGet, "?archived=true", "", http.StatusOK)
	if !strings.Contains(archive.Body.String(), "Project notes") {
		t.Fatalf("archived sessions: %s", archive.Body)
	}
	request(http.MethodPost, path+"/turns", `{"message":"Write notes","timeZone":"UTC","expectedSessionVersion":2,"clientSubmissionId":"first"}`, http.StatusConflict)
	request(http.MethodGet, path, "", http.StatusOK)
	request(http.MethodPatch, path, `{"archived":false,"expectedSessionVersion":2}`, http.StatusOK)
	request(http.MethodDelete, path, "", http.StatusNoContent)
	request(http.MethodGet, path, "", http.StatusNotFound)
}

func TestAgentSessionToolsExposeHeadersWithoutCrossSessionHistory(t *testing.T) {
	var submitted []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "list", Name: "agent_sessions", Input: `{"operation":"list","params":{}}`},
				{ID: "current", Name: "agent_sessions", Input: `{"operation":"get","params":{}}`},
				{ID: "other", Name: "agent_sessions", Input: `{"operation":"get","params":{"id":1}}`},
			}}, nil
		}
		submitted = request.FunctionOutputs
		return &aiclient.StepResult{}, nil
	})
	other := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPatch, other, `{"title":"Another session","expectedSessionVersion":0}`, http.StatusOK)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("List my workspace sessions.", 0, "list-sessions"), http.StatusOK)
	if len(submitted) != 3 || !strings.Contains(submitted[0].Output, `"title":"Another session"`) ||
		!strings.Contains(submitted[1].Output, `"id":2`) || !strings.Contains(submitted[2].Output, "record was not found") {
		t.Fatalf("unexpected session tool results: %+v", submitted)
	}
	for _, output := range submitted {
		if strings.Contains(output.Output, `"instructions":`) || strings.Contains(output.Output, `"turns":`) {
			t.Fatalf("session tool exposed hidden session state: %+v", output)
		}
	}
}
