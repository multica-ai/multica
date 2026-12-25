package agent

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func gatewayEnvelope(t *testing.T, text string, pad int, status string) string {
	t.Helper()
	payload := map[string]any{
		"payloads": []any{map[string]any{"text": text}},
		"meta": map[string]any{
			"durationMs": 60954,
			"agentMeta": map[string]any{
				"sessionId":          "gateway-session",
				"model":              "test-model",
				"usage":              map[string]int{"input": 123, "output": 45},
				"systemPromptReport": strings.Repeat("transport metadata", pad),
			},
		},
	}
	envelope := map[string]any{"runId": "run-test", "status": status, "summary": "completed", "result": payload}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOpenClawGatewayOutputSizesAndMissingOutput(t *testing.T) {
	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	for name, text := range map[string]string{
		"small":    "Small answer.",
		"oversize": strings.Repeat("界", 200000),
	} {
		t.Run(name, func(t *testing.T) {
			ch := make(chan Message, 1024)
			got := b.processOutput(strings.NewReader(gatewayEnvelope(t, text, 16000, "ok")), ch)
			if got.status != "completed" {
				t.Fatalf("status = %q, err = %q", got.status, got.errMsg)
			}
			if got.output != text {
				t.Fatalf("output bytes = %d, want exactly the payload text (%d bytes)", len(got.output), len(text))
			}
			if strings.Contains(got.output, "transport metadata") {
				t.Fatal("transport metadata was delivered as the answer")
			}
			if got.sessionID != "gateway-session" || got.usage.OutputTokens != 45 {
				t.Fatalf("gateway metadata not parsed: session=%q usage=%+v", got.sessionID, got.usage)
			}
		})
	}
	for name, raw := range map[string]string{
		"gateway error":          gatewayEnvelope(t, "must not be delivered", 10, "error"),
		"gateway accepted":       `{"runId":"r","status":"accepted"}`,
		"gateway missing result": `{"runId":"r","status":"ok","result":{}}`,
		"empty stdout":           "",
	} {
		t.Run("missing/"+name, func(t *testing.T) {
			ch := make(chan Message, 1024)
			got := b.processOutput(strings.NewReader(raw), ch)
			if got.status == "completed" {
				t.Fatalf("missing or failed output was reported as completed: output bytes=%d", len(got.output))
			}
		})
	}
}

func TestOpenCodeOutputSizesAndMissingOutput(t *testing.T) {
	b := &opencodeBackend{cfg: Config{Logger: slog.Default()}}
	stream := func(text string) string {
		lines := []string{
			`{"type":"step_start","timestamp":1,"sessionID":"ses_test","part":{"type":"step-start"}}`,
		}
		if text != "" {
			part, _ := json.Marshal(map[string]any{"type": "text", "text": text})
			lines = append(lines, `{"type":"text","timestamp":2,"sessionID":"ses_test","part":`+string(part)+`}`)
		}
		lines = append(lines, `{"type":"step_finish","timestamp":3,"sessionID":"ses_test","part":{"type":"step-finish","reason":"stop","tokens":{"input":10,"output":5,"cache":{"write":0,"read":0}}}}`)
		return strings.Join(lines, "\n")
	}
	for name, text := range map[string]string{
		"small":    "Small answer.",
		"oversize": strings.Repeat("界", 200000),
	} {
		t.Run(name, func(t *testing.T) {
			ch := make(chan Message, 1024)
			got := b.processEvents(strings.NewReader(stream(text)), ch)
			if got.status != "completed" {
				t.Fatalf("status = %q, err = %q", got.status, got.errMsg)
			}
			if got.output != text {
				t.Fatalf("output bytes = %d, want exactly %d bytes", len(got.output), len(text))
			}
			if got.usage.InputTokens != 10 || got.usage.OutputTokens != 5 {
				t.Fatalf("usage = %+v", got.usage)
			}
		})
	}
	for name, raw := range map[string]string{
		"empty final step": `{"type":"step_start","timestamp":1,"sessionID":"ses_test","part":{"type":"step-start"}}` + "\n" +
			`{"type":"step_finish","timestamp":2,"sessionID":"ses_test","part":{"type":"step-finish","reason":"unknown","tokens":{"input":0,"output":0,"cache":{"write":0,"read":0}},"cost":0}}`,
		"stream ended mid-step": `{"type":"step_start","timestamp":1,"sessionID":"ses_test","part":{"type":"step-start"}}`,
	} {
		t.Run("missing/"+name, func(t *testing.T) {
			ch := make(chan Message, 1024)
			got := b.processEvents(strings.NewReader(raw), ch)
			if got.status == "completed" {
				t.Fatalf("missing output was reported as completed: output=%q", got.output)
			}
			if got.output != "" || !got.noTerminalSignal {
				t.Fatalf("missing output result = status %q output %q noTerminalSignal=%t", got.status, got.output, got.noTerminalSignal)
			}
		})
	}
}
