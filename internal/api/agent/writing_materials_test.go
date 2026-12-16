package agent_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
)

func TestAgentClonesOfficialTemplateAfterConfirmation(t *testing.T) {
	var outputs []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: []aiclient.StepToolCall{
				{ID: "official", Name: "templates", Input: `{"operation":"get","params":{"id":"official-general"}}`},
				{ID: "clone", Name: "templates", Input: `{"operation":"clone","reason":"Make a reusable team copy.","params":{"sourceId":"official-general","name":"Team summary","content":""}}`},
				{ID: "remove", Name: "templates", Input: `{"operation":"delete","reason":"Remove the original.","params":{"id":"official-general"}}`},
			}}, nil
		}
		outputs = append(outputs, request.FunctionOutputs...)
		return &aiclient.StepResult{}, nil
	})

	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Clone the general template as Team summary.", 0, "clone-template"), http.StatusOK)
	if len(outputs) != 3 || !strings.Contains(outputs[0].Output, "official-general") ||
		!strings.Contains(outputs[2].Output, "official templates") {
		t.Fatalf("expected a readable and protected official template: %+v", outputs)
	}
	pending := readPendingChanges(t, router, path)
	if len(pending) != 1 || !strings.Contains(string(pending[0].Diff), "Team summary") ||
		!strings.Contains(string(pending[0].Diff), "official-general") {
		t.Fatalf("expected a reviewable template clone: %+v", pending)
	}

	list := agentRequest(t, router, http.MethodGet, "/api/templates", "", http.StatusOK)
	if strings.Contains(list.Body.String(), "Team summary") {
		t.Fatalf("template was written before confirmation: %s", list.Body)
	}
	selection := pendingSelection(pending)
	first := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", selection, http.StatusOK)
	retry := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", selection, http.StatusOK)
	for _, want := range []string{`"name":"Team summary"`, `"sourceTemplateId":"official-general"`, `"description":null`} {
		if !strings.Contains(first.Body.String(), want) {
			t.Fatalf("template receipt omitted %q: %s", want, first.Body)
		}
	}
	if first.Body.String() != retry.Body.String() {
		t.Fatalf("confirm retry returned a different template receipt: %s", retry.Body)
	}
	list = agentRequest(t, router, http.MethodGet, "/api/templates", "", http.StatusOK)
	if strings.Count(list.Body.String(), "Team summary") != 1 {
		t.Fatalf("expected exactly one clone: %s", list.Body)
	}
}

func TestAgentStyleCreationReviewsDefaultTransfer(t *testing.T) {
	var calls []aiclient.StepToolCall
	var outputs []aiclient.FunctionOutputItem
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		outputs = append(outputs, request.FunctionOutputs...)
		return &aiclient.StepResult{}, nil
	})
	path := createAgentSession(t, router)
	calls = []aiclient.StepToolCall{
		{ID: "initial", Name: "ai_styles", Input: `{"operation":"get","params":{"key":"formal"}}`},
		{ID: "create", Name: "ai_styles", Input: `{"operation":"create","reason":"Make the team requirements the default.","params":{"key":"team","label":"Team","systemPrompt":"Lead with verified outcomes.","isDefault":true}}`},
		{ID: "duplicate", Name: "ai_styles", Input: `{"operation":"create","reason":"Try an existing style key.","params":{"key":"formal","label":"Duplicate","systemPrompt":"Duplicate"}}`},
		{ID: "delete-default", Name: "ai_styles", Input: `{"operation":"delete","reason":"Remove the default.","params":{"key":"formal"}}`},
	}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Prepare a team writing style.", 0, "team-style"), http.StatusOK)
	if len(outputs) != 4 || !strings.Contains(outputs[0].Output, `"isDefault":true`) ||
		!strings.Contains(outputs[2].Output, "already exists") || !strings.Contains(outputs[3].Output, "默认风格不能删除") {
		t.Fatalf("expected seeded style material and style guards: %+v", outputs)
	}
	pending := readPendingChanges(t, router, path)
	if len(pending) != 1 || !strings.Contains(string(pending[0].Diff), "Lead with verified outcomes.") ||
		!strings.Contains(string(pending[0].Diff), "formal") {
		t.Fatalf("expected a reviewable default transfer: %+v", pending)
	}
	before := agentRequest(t, router, http.MethodGet, "/api/prompts/styles", "", http.StatusOK)
	if strings.Contains(before.Body.String(), `"key":"team"`) {
		t.Fatalf("style was written before confirmation: %s", before.Body)
	}
	confirmed := agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(pending), http.StatusOK)
	if !strings.Contains(confirmed.Body.String(), `"key":"team"`) || !strings.Contains(confirmed.Body.String(), `"isDefault":true`) {
		t.Fatalf("missing confirmed style: %s", confirmed.Body)
	}

	calls = []aiclient.StepToolCall{
		{ID: "new-default", Name: "ai_styles", Input: `{"operation":"list","params":{"isDefault":true}}`},
		{ID: "new-material", Name: "ai_styles", Input: `{"operation":"get","params":{"key":"team"}}`},
	}
	outputs = nil
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Read the new default and requirements.", 1, "read-team-style"), http.StatusOK)
	if len(outputs) != 2 || strings.Count(outputs[0].Output, `"key":`) != 1 ||
		!strings.Contains(outputs[0].Output, `"key":"team"`) || !strings.Contains(outputs[1].Output, "Lead with verified outcomes.") {
		t.Fatalf("Agent could not reread the new default and material: %+v", outputs)
	}
}

func TestAgentStyleDeletionRechecksTemplateReferences(t *testing.T) {
	var calls []aiclient.StepToolCall
	router := appendTestRouter(t, func(_ context.Context, request aiclient.StepRequest, _ func(aiclient.Event) error) (*aiclient.StepResult, error) {
		if len(request.FunctionOutputs) == 0 {
			return &aiclient.StepResult{ToolCalls: calls}, nil
		}
		return &aiclient.StepResult{}, nil
	})

	stylePath := "/api/prompts/styles"
	agentRequest(t, router, http.MethodPost, stylePath, `{"key":"release","label":"Release","systemPrompt":"Lead with outcomes."}`, http.StatusCreated)
	const remove = `{"operation":"delete","reason":"Retire the release style.","params":{"key":"release"}}`
	calls = []aiclient.StepToolCall{{ID: "remove-1", Name: "ai_styles", Input: remove}}
	path := createAgentSession(t, router)
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Retire the release style.", 0, "retire-release"), http.StatusOK)
	pending := readPendingChanges(t, router, path)
	if len(pending) != 1 {
		t.Fatalf("expected a deletion proposal: %+v", pending)
	}

	agentRequest(t, router, http.MethodPost, "/api/templates", `{"name":"Release notes","content":"Outcomes","aiStyle":"release"}`, http.StatusCreated)
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(pending), http.StatusConflict)
	list := agentRequest(t, router, http.MethodGet, "/api/templates", "", http.StatusOK)
	if !strings.Contains(list.Body.String(), `"aiStyle":"release"`) {
		t.Fatalf("stale confirmation changed the template: %s", list.Body)
	}

	calls = []aiclient.StepToolCall{{ID: "remove-2", Name: "ai_styles", Input: remove}}
	agentRequest(t, router, http.MethodPost, path+"/turns", agentSubmission("Recheck the retirement.", 1, "retire-release-again"), http.StatusOK)
	pending = readPendingChanges(t, router, path)
	if len(pending) != 2 || !strings.Contains(string(pending[0].Diff), "Release notes") || !strings.Contains(string(pending[0].Diff), "formal") {
		t.Fatalf("new preview omitted the affected template: %+v", pending)
	}
	agentRequest(t, router, http.MethodPost, path+"/pending-changes/confirm", pendingSelection(pending[:1]), http.StatusOK)
	list = agentRequest(t, router, http.MethodGet, "/api/templates", "", http.StatusOK)
	if !strings.Contains(list.Body.String(), `"name":"Release notes","content":"Outcomes"`) ||
		!strings.Contains(list.Body.String(), `"aiStyle":"formal"`) {
		t.Fatalf("confirmed deletion did not reset the template style: %s", list.Body)
	}
	styles := agentRequest(t, router, http.MethodGet, stylePath, "", http.StatusOK)
	if strings.Contains(styles.Body.String(), `"key":"release"`) {
		t.Fatalf("confirmed deletion did not remove the style: %s", styles.Body)
	}
}
