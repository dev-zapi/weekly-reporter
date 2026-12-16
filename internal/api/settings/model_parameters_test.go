package settings_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSharedModelParametersFollowSelectedModel(t *testing.T) {
	h := newHarness(t)
	save := func(body string) {
		t.Helper()
		rec := h.do(http.MethodPut, "/api/settings/ai", body, testPassword)
		if rec.Code != http.StatusOK {
			t.Fatalf("save status %d: %s", rec.Code, rec.Body.String())
		}
	}
	current := func() map[string]any {
		t.Helper()
		rec := h.do(http.MethodGet, "/api/settings/ai/model-parameters", "", testPassword)
		if rec.Code != http.StatusOK {
			t.Fatalf("parameters status %d: %s", rec.Code, rec.Body.String())
		}
		return decodeObject(t, rec)["current"].(map[string]any)
	}

	save(`{"protocol":"openai-compatible","apiUrl":"https://api.example.com/v1","apiKey":"secret","model":"first","temperature":0}`)
	if got := current(); got["model"] != "first" || got["temperature"] != float64(0) {
		t.Fatalf("first model parameters = %v", got)
	}
	save(`{"protocol":"openai-compatible","apiUrl":"https://api.example.com/v1","model":"second"}`)
	if got := current(); got["model"] != "second" || got["temperature"] != nil {
		t.Fatalf("second model parameters = %v", got)
	}
	save(`{"protocol":"openai-compatible","apiUrl":"https://api.example.com/v1","model":"first"}`)
	if got := current(); got["temperature"] != float64(0) {
		t.Fatalf("restored first model parameters = %v", got)
	}
	save(`{"protocol":"openai-compatible","apiUrl":"https://api.example.com/v1","model":"first","temperature":null}`)
	if got := current(); got["temperature"] != nil {
		t.Fatalf("temperature after clearing = %v", got)
	}
}

func TestSettingsEnablesOnlyEffortVerifiedOnTheConfiguredEndpoint(t *testing.T) {
	h := newHarness(t)
	h.seedAIConfig("openai-compatible", h.provider.URL, "private-token", "reasoner", nil, nil, 1, 2)

	save := `{"protocol":"openai-compatible","apiUrl":"` + h.provider.URL + `","model":"reasoner","enabledEfforts":["medium"]}`
	rec := h.do(http.MethodPut, "/api/settings/ai", save, testPassword)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unverified level save status = %d", rec.Code)
	}

	respondWithText := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n"))
	}
	h.setProvider(func(w http.ResponseWriter, r *http.Request) { respondWithText(w) })
	verify := func() *httptest.ResponseRecorder {
		return h.do(http.MethodPost, "/api/settings/ai/model-parameters/verify",
			`{"protocol":"openai-compatible","apiUrl":"`+h.provider.URL+`","model":"reasoner","reasoningEffort":"medium"}`,
			testPassword)
	}
	if rec := verify(); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ignored probe status = %d, response = %s", rec.Code, rec.Body.String())
	}

	h.setProvider(func(w http.ResponseWriter, r *http.Request) {
		requests := h.providerRequests()
		if strings.Contains(requests[len(requests)-1].Body, `"reasoning_effort":"medium"`) {
			respondWithText(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid reasoning_effort"}}`))
	})
	if rec := verify(); rec.Code != http.StatusOK {
		t.Fatalf("verification status = %d, response = %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPut, "/api/settings/ai", save, testPassword); rec.Code != http.StatusOK {
		t.Fatalf("verified level save status = %d, response = %s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodGet, "/api/settings/ai/model-parameters", "", testPassword)
	current := decodeObject(t, rec)["current"].(map[string]any)
	if !jsonEqual(current, map[string]any{
		"model": "reasoner", "temperatureLimit": 2, "verifiedEfforts": []string{"medium"}, "enabledEfforts": []string{"medium"},
	}) {
		t.Fatalf("model capabilities = %v", current)
	}
}
