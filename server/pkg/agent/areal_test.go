package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeArealScript(t *testing.T, path, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	writeTestExecutable(t, path, []byte("#!/bin/sh\n"+script))
}

func TestArealRequiresTaskPaths(t *testing.T) {
	for _, env := range []map[string]string{
		{"MULTICA_CLI_PATH": "multica", "MULTICA_TASK_CONFIG_ROOT": t.TempDir()},
		{"MULTICA_CLI_PATH": filepath.Join(t.TempDir(), "multica")},
	} {
		b, err := New("areal", Config{ExecutablePath: filepath.Join(t.TempDir(), "missing"), Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Execute(t.Context(), "test", ExecOptions{}); err == nil || !strings.Contains(err.Error(), "MULTICA_CLI_PATH") {
			t.Fatalf("expected invalid task paths, got %v", err)
		}
	}
}

func TestArealEarlyExitUnblocksPendingRequest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	bin := filepath.Join(dir, "areal-harness")
	writeArealScript(t, bin, "read -r request\nexit 1\n")
	backend, err := New("areal", Config{Env: map[string]string{
		"MULTICA_CLI_PATH": filepath.Join(dir, "multica"), "MULTICA_TASK_CONFIG_ROOT": dir,
	}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(t.Context(), "test", ExecOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-session.Result; result.Status != "failed" || !strings.Contains(result.Error, "initialize") || session.TerminalObserved() {
		t.Fatalf("expected startup failure, got %+v", result)
	}
}

func TestArealDiscovery(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	binary := filepath.Join(dir, "areal-harness")
	writeArealScript(t, binary, `
[ "$*" = "models --json" ] || exit 1
echo '{"defaultModel":"alpha:pro","models":[{"id":"alpha:pro","providerId":"alpha","name":"pro","available":true,"reasoningEfforts":["default","high"]},{"id":"beta:pro","name":"pro","available":false}]}'
`)
	catalog, err := discoverArealModels(t.Context(), Command{})
	if err != nil || len(catalog.Models) != 1 || len(catalog.Unavailable) != 1 || catalog.Unavailable[0].ID != "beta:pro" {
		t.Fatalf("catalog = %+v, err = %v", catalog, err)
	}
	model := catalog.Models[0]
	if model.ID != "alpha:pro" || model.Provider != "alpha" || !model.Default || model.Thinking == nil || model.Thinking.DefaultLevel != "default" || len(model.Thinking.SupportedLevels) != 2 || model.Thinking.SupportedLevels[1].Value != "high" {
		t.Fatalf("unexpected model: %+v", model)
	}
	if levels := model.Thinking.SupportedLevels; levels[0].Label != "Default" || levels[1].Label != "High" {
		t.Fatalf("unexpected reasoning labels: %+v", levels)
	}
}

func TestArealSession(t *testing.T) {
	for _, tc := range []struct {
		name, resume, model, status string
		rejected                    bool
	}{
		{"new", "", "alpha:pro", "completed", false},
		{"resume", "prior", "alpha:pro", "completed", false},
		{"missing", "missing", "", "failed", true},
		{"moved", "moved", "", "failed", true},
		{"unavailable", "unavailable", "", "failed", false},
		{"model mismatch", "", "unknown", "failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin, cli := filepath.Join(dir, "areal-harness"), filepath.Join(dir, "task cli")
			writeArealScript(t, bin, `
printf '%s\n' "$@" > "$LOG/args"
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$LOG/requests"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) reply='"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":false,"mcpCapabilities":{"http":true,"sse":false}}}' ;;
    *'"method":"session/new"'*) reply='"result":{"sessionId":"fresh"}' ;;
    *'"method":"session/resume"'*)
      case "$line" in
        *'"sessionId":"missing"'*) reply='"error":{"code":-32002,"message":"Session not found"}' ;;
        *'"sessionId":"moved"'*) reply='"error":{"code":-32002,"message":"Session belongs to another workspace","data":{"code":"session_in_other_folder"}}' ;;
        *'"sessionId":"unavailable"'*) reply='"error":{"code":-32000,"message":"authentication required"}' ;;
        *) reply='"result":{}' ;;
      esac ;;
    *'"method":"session/set_config_option"'*) reply='"result":{"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"alpha:pro"},{"id":"reasoning_effort","category":"thought_level","type":"select","options":[{"value":"high","name":"High"}]}]}' ;;
    *'"method":"session/prompt"'*) reply='"result":{"stopReason":"end_turn","_meta":{"modelId":"alpha:billed"},"usage":{"inputTokens":41,"outputTokens":7,"totalTokens":48}}' ;;
    *) exit 1 ;;
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$reply"
done
touch "$LOG/drained"
`)
			backend, err := New("areal", Config{ExecutablePath: bin, Env: map[string]string{
				"LOG": dir, "MULTICA_TASK_CONFIG_ROOT": dir, "MULTICA_CLI_PATH": cli, "MULTICA_TOKEN": "fixture-only",
			}})
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(t.Context(), "test", ExecOptions{
				Cwd: t.TempDir(), Timeout: 15 * time.Second, ResumeSessionID: tc.resume, Model: tc.model, ThinkingLevel: "high",
				EnableTaskSupplement: true, ExtraArgs: []string{"--task-credential-command", "other"},
				CustomArgs: []string{"--data-dir=elsewhere", "--setup", "--version", "-V"},
				McpConfig:  json.RawMessage(`{"mcpServers":{"remote":{"type":"http","url":"https://example.com/mcp"},"events":{"type":"sse","url":"https://example.com/events"}}}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			result := <-session.Result
			if result.Status != tc.status || result.ResumeRejected != tc.rejected || session.Supplement != nil || !session.CleanupRequired {
				t.Fatalf("result: %+v", result)
			}
			if _, err := os.Stat(filepath.Join(dir, "drained")); err != nil {
				t.Fatal("returned before stdin EOF and process exit")
			}
			args, err := os.ReadFile(filepath.Join(dir, "args"))
			want := []string{"acp", "--data-dir", filepath.Join(dir, "areal"), "--task-credential-command", cli, "--no-session-name"}
			if err != nil || !slices.Equal(strings.Split(strings.TrimSuffix(string(args), "\n"), "\n"), want) {
				t.Fatalf("unexpected arguments: %q (%v)", args, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "requests"))
			requests := string(raw)
			if err != nil || strings.Contains(requests, "fixture-only") || !strings.Contains(requests, "example.com/mcp") || strings.Contains(requests, "example.com/events") {
				t.Fatalf("unexpected MCP or task credential forwarding: %v", err)
			}
			if tc.status == "failed" {
				if msg, ok := <-session.Messages; ok {
					t.Fatalf("unexpected message during setup: %+v", msg)
				}
				if result.SessionID != "" || strings.Contains(requests, "session/prompt") {
					t.Fatalf("published a session or sent a prompt after setup failure: %+v", result)
				}
				return
			}
			wantID := "fresh"
			if tc.resume != "" {
				wantID = tc.resume
			}
			if msg := <-session.Messages; msg.Type != MessageStatus || msg.Status != "running" || msg.SessionID != wantID {
				t.Fatalf("missing running session: %+v", msg)
			}
			usage := result.Usage["alpha:billed"]
			if result.SessionID != wantID || usage.InputTokens != 41 || usage.OutputTokens != 7 || !strings.Contains(requests, `"configId":"reasoning_effort"`) || !strings.Contains(requests, "task cli") {
				t.Fatalf("result: %+v, requests: %s", result, requests)
			}
		})
	}
}

func startArealTurn(t *testing.T, ctx context.Context, dir, script string, opts ExecOptions, logger *slog.Logger) *Session {
	t.Helper()
	binary := filepath.Join(dir, "areal-harness")
	writeArealScript(t, binary, `
receive() {
  read -r request || exit 1
  id=$(printf '%s' "$request" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
}
respond() {
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$1"
}
reply() {
  receive
  respond "$1"
}
reply '{"protocolVersion":1}'
`+script)
	backend, err := New("areal", Config{ExecutablePath: binary, Logger: logger, Env: map[string]string{
		"MULTICA_CLI_PATH": filepath.Join(dir, "multica"), "MULTICA_TASK_CONFIG_ROOT": dir,
	}})
	if err != nil {
		t.Fatal(err)
	}
	opts.Cwd = dir
	opts.Timeout = testFallbackTimeout
	session, err := backend.Execute(ctx, "test", opts)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func TestArealTerminalResultSurvivesSlowShutdown(t *testing.T) {
	dir := t.TempDir()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	session := startArealTurn(t, t.Context(), dir, `
reply '{"sessionId":"fresh"}'
reply '{"stopReason":"end_turn","usage":{"inputTokens":41,"outputTokens":7}}'
read -r unexpected && exit 1
sleep 6
echo "host release diagnostic" >&2
touch released
exit 3
`, ExecOptions{}, logger)
	result := <-session.Result
	if !session.TerminalObserved() || result.Status != "completed" || result.Error != "" {
		t.Errorf("shutdown changed the terminal result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "released")); err != nil {
		t.Error("host was killed before it could release the lock")
	}
	if !strings.Contains(logs.String(), "[areal:stderr] host release diagnostic") {
		t.Error("host diagnostic missing from daemon logs")
	}
	if usage := result.Usage["unknown"]; usage.InputTokens != 41 || usage.OutputTokens != 7 {
		t.Errorf("missing model fallback: %+v", result.Usage)
	}
}

func TestArealPinsSessionBeforePromptCompletes(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session := startArealTurn(t, ctx, dir, `
reply '{"sessionId":"fresh"}'
read -r prompt
touch prompted
read -r cancel
`, ExecOptions{}, nil)
	waitForTestFile(t, filepath.Join(dir, "prompted"))
	select {
	case msg := <-session.Messages:
		if msg.Type != MessageStatus || msg.Status != "running" || msg.SessionID != "fresh" {
			t.Errorf("unexpected status: %+v", msg)
		}
	default:
		t.Error("prompt started without publishing the session")
	}
	cancel()
	result := <-session.Result
	if result.Status != "aborted" || result.SessionID != "fresh" {
		t.Fatalf("cancelled prompt: %+v", result)
	}
}

func TestArealFinalUsageUpdatesTheLiveModel(t *testing.T) {
	var live map[string]TokenUsage
	session := startArealTurn(t, t.Context(), t.TempDir(), `
reply '{"sessionId":"fresh","configOptions":[{"id":"model","currentValue":"alpha:pro"}]}'
receive
printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fresh","update":{"sessionUpdate":"usage_update","usage":{"inputTokens":21}}}}'
respond '{"stopReason":"end_turn","_meta":{"modelId":"alpha:billed"},"usage":{"inputTokens":41,"outputTokens":7}}'
`, ExecOptions{OnUsage: func(usage map[string]TokenUsage) { live = usage }}, nil)
	result := <-session.Result
	if result.Status != "completed" || live["alpha:pro"].InputTokens != 21 || len(result.Usage) != 1 || result.Usage["alpha:pro"].InputTokens != 41 {
		t.Fatalf("live usage = %+v, result = %+v", live, result)
	}
}

func TestArealCancelDuringEffortSetup(t *testing.T) {
	for _, resume := range []string{"", "prior"} {
		t.Run("resume="+resume, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			session := startArealTurn(t, ctx, dir, `
reply '{"sessionId":"prior","configOptions":[{"id":"reasoning_effort","category":"thought_level","options":[{"value":"high"}]}]}'
read -r request
case "$request" in *'"configId":"reasoning_effort"'*) touch setting ;; esac
read -r unexpected && touch prompted
`, ExecOptions{ResumeSessionID: resume, ThinkingLevel: "high"}, nil)
			waitForTestFile(t, filepath.Join(dir, "setting"))
			cancel()
			result := <-session.Result
			if result.Status != "aborted" || result.SessionID != resume {
				t.Fatalf("cancelled setup: %+v", result)
			}
			if _, ok := <-session.Messages; ok {
				t.Error("published a running session during setup")
			}
			if _, err := os.Stat(filepath.Join(dir, "prompted")); !os.IsNotExist(err) {
				t.Error("sent prompt after setup cancellation")
			}
		})
	}
}
