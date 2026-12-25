package agent

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestOpenclawGatewayTerminalOutput(t *testing.T) {
	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	raw, _ := json.Marshal(map[string]any{
		"runId": "run-test", "status": "ok", "summary": "completed",
		"result": map[string]any{
			"payloads": []any{map[string]any{"text": "The report is complete."}},
			"meta": map[string]any{"durationMs": 100, "agentMeta": map[string]any{
				"sessionId": "gateway-session", "model": "test-model", "usage": map[string]int{"input": 123, "output": 45},
				"systemPromptReport": strings.Repeat("transport metadata", 16000),
			}},
		},
	})
	ch := make(chan Message, 10)
	got := b.processOutput(strings.NewReader(string(raw)), ch)
	if got.status != "completed" || got.output != "The report is complete." || got.sessionID != "gateway-session" || got.usage.OutputTokens != 45 {
		t.Fatalf("Gateway result was not normalized: status=%s output bytes=%d session=%s usage=%+v", got.status, len(got.output), got.sessionID, got.usage)
	}
}
