package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
)

func TestAgentSyncApprovesExplicitBranchesAndRetriesOnlyTheRemainingScope(t *testing.T) {
	const secret = "repository-credential"
	var mu sync.Mutex
	var fetched []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		branch := r.URL.Query().Get("sha")
		fetched = append(fetched, branch)
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("upstream did not receive the stored credential")
		}
		switch {
		case branch == "main":
			// A successful branch with no commits still needs a durable receipt.
			fmt.Fprint(w, "[]")
		case branch == "release" && len(fetched) == 2:
			http.Error(w, secret, http.StatusBadGateway)
		case branch == "release":
			fmt.Fprint(w, `[{"sha":"test-release","commit":{"message":"release shipped","author":{"date":"2026-01-01T00:00:00Z","email":"tracked@example.test"},"committer":{"date":"2026-01-01T00:00:00Z"}}}]`)
		default:
			t.Errorf("fetched an unapproved branch %q", branch)
			http.Error(w, "unapproved branch", http.StatusBadRequest)
		}
	}))
	defer upstream.Close()

	var toolResults []aiclient.FunctionOutputItem
	var sourceID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) != 0 {
			toolResults = request.FunctionOutputs
			return &aiclient.StepResult{}, nil
		}
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
			{ID: "list-sources", Name: "collect_sources", Input: `{"operation":"list","params":{}}`},
			{ID: "get-source", Name: "collect_sources", Input: fmt.Sprintf(`{"operation":"get","params":{"id":%d}}`, sourceID)},
			{ID: "sync-sources", Name: "collect_sources", Input: fmt.Sprintf(`{"operation":"sync","reason":"Refresh the release history.","params":{"sources":[{"sourceId":%d,"branches":["main","release"]}]}}`, sourceID)},
		}}, nil
	})
	source := agentRequest(t, router, http.MethodPost, "/api/collect/sources", fmt.Sprintf(
		`{"type":"git-remote-github","name":"Release repository","projectScope":"work","config":{"baseUrl":%q,"owner":"acme","repo":"app","token":%q,"authorEmails":["tracked@example.test"],"branches":["main","release","unselected"]}}`,
		upstream.URL, secret), http.StatusCreated)
	sourceID = responseID(t, source)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Sync main and release", 0, "sync-request"), http.StatusOK)

	for i := range 2 {
		output := toolResults[i].Output
		if !strings.Contains(output, "Release repository") || strings.Contains(output, secret) ||
			strings.Contains(output, upstream.URL) || strings.Contains(output, "tracked@example.test") {
			t.Fatalf("unsafe or incomplete source read: %s", output)
		}
	}

	preview, selection := readSyncSelection(t, router, path)
	for _, want := range []string{"collect_sources.sync", "Release repository", `["main","release"]`} {
		if !strings.Contains(preview, want) {
			t.Fatalf("missing %q from explicit preview: %s", want, preview)
		}
	}
	if strings.Contains(preview, "unselected") || strings.Contains(preview, secret) {
		t.Fatalf("preview exposed unapproved scope or a credential: %s", preview)
	}
	confirmPath := path + "/pending-changes/confirm"
	agentRequest(t, router, http.MethodPost, confirmPath, `{"changes":[`+selection+`,{"id":999,"expectedVersion":"other"}]}`, http.StatusConflict)
	mu.Lock()
	if len(fetched) != 0 {
		t.Errorf("sync began without standalone confirmation: %v", fetched)
	}
	mu.Unlock()

	confirmation := `{"changes":[` + selection + `]}`
	stream := agentRequest(t, router, http.MethodPost, confirmPath, confirmation, http.StatusOK)
	for _, want := range []string{`"type":"start"`, `"type":"sync-progress"`, `"status":"partial"`, `"eventsCount":0`, `"name":"release","status":"failed"`} {
		if !strings.Contains(stream.Body.String(), want) {
			t.Fatalf("missing %q from execution: %s", want, stream.Body)
		}
	}
	if strings.Contains(stream.Body.String(), secret) {
		t.Fatalf("upstream error leaked the source credential: %s", stream.Body)
	}
	replayed := agentRequest(t, router, http.MethodPost, confirmPath, confirmation, http.StatusOK)
	turnID := responseID(t, replayed)
	history := agentRequest(t, router, http.MethodGet, fmt.Sprintf("%s/turns/%d", path, turnID), "", http.StatusOK)
	if !strings.Contains(history.Body.String(), `"status":"partial"`) {
		t.Fatalf("partial result missing from the original session: %s", history.Body)
	}
	retry := fmt.Sprintf(`{"changes":[%s],"retryTurnId":%d}`, selection, turnID)
	resumed := agentRequest(t, router, http.MethodPost, confirmPath, retry, http.StatusOK)
	if !strings.Contains(resumed.Body.String(), `"status":"completed"`) || !strings.Contains(resumed.Body.String(), `"eventsCount":1`) {
		t.Fatalf("remaining branch did not complete: %s", resumed.Body)
	}
	agentRequest(t, router, http.MethodPost, confirmPath, retry, http.StatusOK)
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(fetched, ","); got != "main,release,release" {
		t.Fatalf("synced the wrong scope: %s", got)
	}
}

func TestAgentSyncStopKeepsCompletedResultsAndResumesInTheSameSession(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("sha") == "release" {
			select {
			case <-started:
			default:
				close(started)
				<-r.Context().Done()
				return
			}
		}
		fmt.Fprint(w, "[]")
	}))
	defer server.Close()

	var sourceID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) > 0 {
			return &aiclient.StepResult{}, nil
		}
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
			ID: "sync-sources", Name: "collect_sources", Input: fmt.Sprintf(
				`{"operation":"sync","reason":"Refresh the release history.","params":{"sources":[{"sourceId":%d}]}}`, sourceID),
		}}}, nil
	})
	source := agentRequest(t, router, http.MethodPost, "/api/collect/sources", fmt.Sprintf(
		`{"type":"git-remote-github","name":"Release repository","projectScope":"work","config":{"baseUrl":%q,"owner":"acme","repo":"app","token":"secret","authorEmails":["tracked@example.test"],"branches":["main","release"]}}`,
		server.URL), http.StatusCreated)
	sourceID = responseID(t, source)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Sync this repository", 0, "sync-request"), http.StatusOK)

	_, selection := readSyncSelection(t, router, path)
	confirmPath := path + "/pending-changes/confirm"
	confirmation := `{"changes":[` + selection + `]}`

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, confirmPath, strings.NewReader(confirmation))
		stream := httptest.NewRecorder()
		router.ServeHTTP(stream, request)
		done <- stream
	}()
	select {
	case stream := <-done:
		t.Fatalf("execution finished before the second branch began: %d %s", stream.Code, stream.Body)
	case <-started:
	case <-ctx.Done():
		t.Fatal("execution never reached the second branch")
	}

	execution := agentRequest(t, router, http.MethodPost, confirmPath, confirmation, http.StatusOK)
	turnID := responseID(t, execution)
	if !strings.Contains(execution.Body.String(), `"name":"main","status":"success"`) ||
		!strings.Contains(execution.Body.String(), `"name":"release","status":"pending"`) {
		t.Fatalf("in-flight receipt missing the saved branch: %s", execution.Body)
	}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Run another turn", 2, "concurrent"), http.StatusConflict)
	agentRequest(t, router, http.MethodPost, fmt.Sprintf("%s/turns/%d/stop", path, turnID), "", http.StatusOK)

	select {
	case stream := <-done:
		if stream.Code != http.StatusOK || !strings.Contains(stream.Body.String(), `"status":"stopped"`) {
			t.Fatalf("stop did not retain the partial sync: %d %s", stream.Code, stream.Body)
		}
	case <-ctx.Done():
		t.Fatal("execution did not stop")
	}
	resumed := agentRequest(t, router, http.MethodPost, confirmPath,
		fmt.Sprintf(`{"changes":[%s],"retryTurnId":%d}`, selection, turnID), http.StatusOK)
	if !strings.Contains(resumed.Body.String(), `"status":"completed"`) ||
		strings.Contains(resumed.Body.String(), `"label":"Syncing Release repository · main"`) {
		t.Fatalf("retry executed a branch already saved before stop: %s", resumed.Body)
	}
}

func TestAgentSyncLocalScopeKeepsUnselectedCheckpoints(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, output, err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.email", "tracked@example.test")
	git("config", "user.name", "Tracked Author")
	git("commit", "--allow-empty", "-m", "Shared commit")
	git("branch", "release")

	var sourceID int64
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) > 0 {
			return &aiclient.StepResult{}, nil
		}
		return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{{
			ID: "sync", Name: "collect_sources", Input: fmt.Sprintf(
				`{"operation":"sync","reason":"Collect release history.","params":{"sources":[{"sourceId":%d,"branches":["release"]}]}}`, sourceID),
		}}}, nil
	})
	source := agentRequest(t, router, http.MethodPost, "/api/collect/sources", fmt.Sprintf(
		`{"type":"git-local","name":"Local repository","projectScope":"work","config":{"owner":%q,"authorEmails":["tracked@example.test"],"branchCursors":[{"name":"main","lastCommitTime":"2025-01-01T00:00:00.000Z"}]}}`,
		repo), http.StatusCreated)
	sourceID = responseID(t, source)
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Sync only release", 0, "sync-release"), http.StatusOK)
	pending, selection := readSyncSelection(t, router, path)
	if !strings.Contains(pending, `["release"]`) || strings.Contains(pending, `"main"`) || strings.Contains(pending, repo) {
		t.Fatalf("local preview showed unintended data: %s", pending)
	}
	git("branch", "new-after-preview")
	stream := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", `{"changes":[`+selection+`]}`, http.StatusOK)
	if !strings.Contains(stream.Body.String(), `"name":"release","status":"success","commitsCount":1,"eventsCount":1`) {
		t.Fatalf("local branch did not sync: %s", stream.Body)
	}
	saved := agentRequest(t, router, http.MethodGet, fmt.Sprintf("/api/collect/sources/%d", sourceID), "", http.StatusOK)
	if !strings.Contains(saved.Body.String(), `"name":"main","lastCommitTime":"2025-01-01T00:00:00.000Z"`) ||
		!strings.Contains(saved.Body.String(), `"name":"release","lastCommitTime":`) ||
		strings.Contains(saved.Body.String(), "new-after-preview") {
		t.Fatalf("scoped sync corrupted the unselected checkpoints: %s", saved.Body)
	}
}

func readSyncSelection(t *testing.T, router http.Handler, path string) (string, string) {
	t.Helper()
	response := agentRequest(t, router, http.MethodGet, path+"/pending-changes?status=pending", "", http.StatusOK)
	var page struct {
		Changes []struct {
			ID      int64
			Version string
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Changes) != 1 {
		t.Fatalf("expected one pending sync: %s (%v)", response.Body, err)
	}
	return response.Body.String(), fmt.Sprintf(`{"id":%d,"expectedVersion":%q}`, page.Changes[0].ID, page.Changes[0].Version)
}
