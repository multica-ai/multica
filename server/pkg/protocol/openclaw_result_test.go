package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenclawTerminalFormats(t *testing.T) {
	for _, size := range []int{0, 1, 1800, 8000, 65536, 200000, 1048576} {
		text := strings.Repeat("界", size)
		payload := map[string]any{"payloads": []any{map[string]any{"text": text}}, "meta": map[string]any{
			"durationMs": 42, "agentMeta": map[string]any{"sessionId": "session-test", "model": "test-model"},
		}}
		for _, gateway := range []bool{false, true} {
			var data any = payload
			if gateway {
				data = map[string]any{"runId": "run-test", "status": "ok", "summary": "completed", "result": payload}
			}
			raw, _ := json.Marshal(data)
			got, ok := ParseOpenclawResult(raw)
			if !ok || got.Failure != "" {
				t.Fatalf("size=%d gateway=%t: result not parsed", size, gateway)
			}
			body, err := got.Text()
			if err != nil || body != text || got.Meta.AgentMeta["sessionId"] != "session-test" {
				t.Fatalf("size=%d gateway=%t: lost result or session", size, gateway)
			}
		}
	}
}

func TestOpenclawGatewayFailureAndMedia(t *testing.T) {
	for _, raw := range []string{
		`{"runId":"r","status":"error","result":{}}`,
		`{"runId":"r","status":"accepted"}`,
		`{"runId":"r","status":"ok","result":{}}`,
	} {
		parsed, ok := ParseOpenclawResult([]byte(raw))
		if !ok || parsed.Failure == "" {
			t.Fatalf("invalid terminal envelope accepted as success: %s", raw)
		}
	}
	aborted, ok := ParseOpenclawResult([]byte(`{"runId":"r","status":"ok","result":{"payloads":[{"text":"x"}],"meta":{"aborted":true}}}`))
	if !ok || !aborted.Meta.Aborted || aborted.Failure != "" {
		t.Fatalf("aborted gateway result not marked aborted: %+v ok=%t", aborted, ok)
	}
	for _, raw := range []string{`{"result":{"message":"user data"}}`, `{"status":"ok","result":{}}`, `not json`} {
		if _, ok := ParseOpenclawResult([]byte(raw)); ok {
			t.Fatalf("non-protocol content accepted: %s", raw)
		}
	}
	for _, media := range []string{"file:///private/report.md", "/private/report.md", "javascript:alert(1)", "https://user:pass@example.test/report"} {
		_, err := (OpenclawResult{Payloads: []OpenclawPayload{{MediaURL: media}}}).Text()
		if err == nil {
			t.Fatalf("unshareable media silently accepted: %s", media)
		}
	}
	body, err := (OpenclawResult{Payloads: []OpenclawPayload{{MediaURL: "https://files.example.test/report.md"}}}).Text()
	if err != nil || !strings.Contains(body, "https://files.example.test/report.md") {
		t.Fatal("shareable media reference lost")
	}
}
