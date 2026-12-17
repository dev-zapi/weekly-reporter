package aiclient_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/aiclient"
)

func TestStepSamplingAndReasoningParameters(t *testing.T) {
	cases := []struct {
		protocol string
		response string
		wanted   map[string]any
	}{
		{aiclient.ProtocolOpenAI, sseLines([][2]string{responsesCreated("resp_1"), responsesCompleted("resp_1", "")}),
			map[string]any{"reasoning": map[string]any{"effort": "medium"}}},
		{aiclient.ProtocolOpenAICompatible, sseLines([][2]string{compatDone()}),
			map[string]any{"reasoning_effort": "medium"}},
		{aiclient.ProtocolAnthropic, sseLines([][2]string{
			{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"mock-model","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}), map[string]any{"output_config": map[string]any{"effort": "medium"}, "thinking": map[string]any{"type": "adaptive"}}},
	}
	for _, test := range cases {
		t.Run(test.protocol, func(t *testing.T) {
			fixture := newStepFixtureServer(t, test.response)
			for _, req := range []struct {
				request aiclient.StepRequest
				check   func(map[string]any)
			}{
				{aiclient.StepRequest{OmitTemperature: true}, func(body map[string]any) {
					if _, present := body["temperature"]; present {
						t.Fatalf("automatic temperature should be omitted: %v", body)
					}
					for key := range test.wanted {
						if _, present := body[key]; present {
							t.Fatalf("automatic reasoning should be omitted: %v", body)
						}
					}
				}},
				{aiclient.StepRequest{Temperature: 0}, func(body map[string]any) {
					if body["temperature"] != float64(0) {
						t.Fatalf("temperature should retain explicit zero: %v", body)
					}
				}},
				{aiclient.StepRequest{OmitTemperature: true, ReasoningEffort: "medium"}, func(body map[string]any) {
					for key, value := range test.wanted {
						if !reflect.DeepEqual(body[key], value) {
							t.Fatalf("%s = %v, want %v", key, body[key], value)
						}
					}
				}},
			} {
				request := req.request
				request.Messages = []aiclient.TranscriptMessage{{Role: "user", Text: "Hello"}}
				provider := aiclient.NewStepProvider(aiclient.Config{
					Protocol: test.protocol, BaseURL: fixture.server.URL, Model: "mock-model", APIKey: "test",
				}, nil)
				if _, err := provider.RunStep(context.Background(), request, func(aiclient.Event) error { return nil }); err != nil {
					t.Fatal(err)
				}
				req.check(fixture.bodies[len(fixture.bodies)-1])
			}
			if test.protocol == aiclient.ProtocolAnthropic && fixture.headers[0].Get("anthropic-version") != "2023-06-01" {
				t.Fatalf("Anthropic version = %s", fixture.headers[0].Get("anthropic-version"))
			}
		})
	}
}
