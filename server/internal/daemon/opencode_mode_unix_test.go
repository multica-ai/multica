//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunTaskOpencodeUsesCurrentRuntimeMode(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_OPENCODE_TRANSPORT", "")
	dir := t.TempDir()
	bin, logPath := filepath.Join(dir, "opencode"), filepath.Join(dir, "requests.jsonl")
	script := `#!/bin/sh
case "$1" in
export|session)
  printf '%s' '{"info":{"id":"session-mode","time":{"updated":1}},"messages":[]}'
  exit 0;;
models) exit 0;;
esac
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$MODE_REQUESTS"
  id=$(printf '%s' "$line" | sed -n 's/^{"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true}}}}\n' "$id" ;;
    *'"method":"session/new"'*|*'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"session-mode","configOptions":[{"id":"mode","type":"select","currentValue":"build","options":[{"value":"build"},{"value":"plan"},{"value":"reviewer"}]}]}}\n' "$id" ;;
    *'"method":"session/set_config_option"'*'"configId":"mode"'*)
      mode=$(printf '%s' "$line" | sed -n 's/.*"value":"\([^"]*\)".*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"mode","type":"select","currentValue":"%s"}]}}\n' "$id" "$mode" ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-mode","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"synthetic answer"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id" ;;
  esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"running"}`))
	}))
	defer srv.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger,
		workspaces:     make(map[string]*workspaceState),
		runtimeIndex:   map[string]Runtime{"runtime-mode": {ID: "runtime-mode", Provider: "opencode"}},
		activeEnvRoots: make(map[string]int), agentVersions: make(map[string]string),
		cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL, Agents: map[string]AgentEntry{"opencode": {Path: bin}}},
	}
	d.setAgentVersion("opencode", "2.2.0")
	task := Task{
		ID: "task-mode", WorkspaceID: "workspace-mode", RuntimeID: "runtime-mode", IssueID: "issue-mode", AgentID: "agent-mode", AuthToken: "mat_synthetic",
		Agent: &AgentData{ID: "agent-mode", Name: "Mode test", RuntimeConfig: json.RawMessage(`{"mode":"plan"}`), CustomEnv: map[string]string{"MODE_REQUESTS": logPath}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first, err := d.runTask(ctx, task, "opencode", 0, logger)
	if err != nil || first.Status != "completed" {
		t.Fatalf("first task = %+v, %v", first, err)
	}
	task.ID = "resumed-mode"
	task.PriorSessionID, task.PriorWorkDir = first.SessionID, first.WorkDir
	task.Agent.RuntimeConfig = json.RawMessage(`{"mode":"reviewer"}`)
	second, err := d.runTask(ctx, task, "opencode", 0, logger)
	if err != nil || second.Status != "completed" {
		t.Fatalf("resumed task = %+v, %v", second, err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var modes []string
	loaded := false
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var request struct {
			Method string `json:"method"`
			Params struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		loaded = loaded || request.Method == "session/load"
		if request.Method == "session/set_config_option" && request.Params.ConfigID == "mode" {
			modes = append(modes, request.Params.Value)
		}
	}
	if !loaded || strings.Join(modes, ",") != "plan,reviewer" {
		t.Fatalf("current per-agent mode did not reach new/load: loaded=%v modes=%v", loaded, modes)
	}
	task.Agent.RuntimeConfig = json.RawMessage(`{"mode":true}`)
	if _, err := d.runTask(ctx, task, "opencode", 0, logger); err == nil || !strings.Contains(err.Error(), "runtime_config.mode") {
		t.Fatalf("invalid configured mode must fail before execution: %v", err)
	}
	after, err := os.ReadFile(logPath)
	if err != nil || string(after) != string(data) {
		t.Fatalf("invalid configured mode started the runtime: %v", err)
	}
}
