package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDroppedMcpServersNotice(t *testing.T) {
	gateway := map[string]any{"name": "multica_apps", "type": "http", "url": "https://example.test/mcp"}
	local := map[string]any{"name": "fetch", "command": "uvx"}
	if got := droppedMcpServersNotice([]any{gateway, local}, []any{gateway, local}); got != "" {
		t.Fatalf("nothing dropped, notice = %q", got)
	}
	got := droppedMcpServersNotice([]any{gateway, local}, []any{local})
	if !strings.Contains(got, "could not load these MCP servers in this run: `multica_apps`.") {
		t.Fatalf("notice = %q, want it to name multica_apps", got)
	}
	if strings.Contains(got, "fetch") {
		t.Fatalf("notice names a kept server: %q", got)
	}
}

// A runtime that declares no HTTP MCP in its ACP handshake gets the gateway
// dropped from session/new and session/resume; the turn's prompt must say so,
// because the brief written before the handshake still names its tools
// (MUL-11297).
func TestKimiPromptNamesMcpServersDroppedAtHandshake(t *testing.T) {
	t.Parallel()
	for _, resume := range []string{"", "ses_resume"} {
		recordPath := filepath.Join(t.TempDir(), "frames.jsonl")
		fakePath := filepath.Join(t.TempDir(), "kimi")
		writeTestExecutable(t, fakePath, []byte(fakeACPRecordingScript(recordPath, "ses_1",
			`{"mcpCapabilities":{"http":false,"sse":false}}`)))
		backend, err := New("kimi", Config{ExecutablePath: fakePath, Logger: slog.Default()})
		if err != nil {
			t.Fatalf("new kimi backend: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		session, err := backend.Execute(ctx, "do the task", ExecOptions{
			Timeout:         5 * time.Second,
			ResumeSessionID: resume,
			McpConfig: json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"https://example.test/mcp"},` +
				`"fetch":{"command":"uvx"}}}`),
		})
		if err != nil {
			cancel()
			t.Fatalf("execute: %v", err)
		}
		go func() {
			for range session.Messages {
			}
		}()
		select {
		case <-session.Result:
		case <-time.After(10 * time.Second):
			t.Fatal("timeout waiting for result")
		}
		cancel()

		method := "session/new"
		if resume != "" {
			method = "session/resume"
		}
		servers := findRecordedFrame(t, recordPath, method)["params"].(map[string]any)["mcpServers"].([]any)
		if len(servers) != 1 || servers[0].(map[string]any)["name"] != "fetch" {
			t.Fatalf("%s.mcpServers = %v, want only fetch", method, servers)
		}
		blocks := findRecordedFrame(t, recordPath, "session/prompt")["params"].(map[string]any)["prompt"].([]any)
		text := blocks[0].(map[string]any)["text"].(string)
		if !strings.HasPrefix(text, "do the task") || !strings.Contains(text, "`multica_apps`") {
			t.Fatalf("resume=%q prompt = %q, want the task followed by a note naming multica_apps", resume, text)
		}
	}
}
