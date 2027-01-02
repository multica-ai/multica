package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeFakeMcodeACP(t *testing.T, loadSession bool) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcode")
	requests := filepath.Join(dir, "requests.jsonl")
	args := filepath.Join(dir, "args.txt")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" > %q
while IFS= read -r line; do
  printf '%%s\n' "$line" >> %q
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":%t,"mcpCapabilities":{"http":true,"sse":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"sessionId":"mcode-session-new"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"configOptions":[]}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      sleep 0.05
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"mcode-session-new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"MCode completed the task"}}}}\n'
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`, args, requests, loadSession)
	writeTestExecutable(t, bin, []byte(script))
	return bin, requests, args
}

func writeFakeMcodeACPReadyAfterInitialize(t *testing.T, readyAfter time.Duration) (string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcode")
	requests := filepath.Join(dir, "requests.jsonl")
	ready := filepath.Join(dir, "ready")
	script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  printf '%%s\n' "$line" >> %q
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ( sleep %.3f; : > %q ) &
      ;;
    *'"method":"session/new"'*)
      if [ ! -f %q ]; then
        exit 42
      fi
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"sessionId":"mcode-ready-session","configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"}]}]}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"mcode-ready-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ready"}}}}\n'
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`, requests, readyAfter.Seconds(), ready, ready)
	writeTestExecutable(t, bin, []byte(script))
	return bin, requests
}

func writeFakeMcodeACPExitsOnSessionNew(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcode")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf 'mcode exited while starting a session\n' >&2
      exit 42
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
	writeTestExecutable(t, bin, []byte(script))
	return bin
}

func TestMcodeModelSelectionIsSupported(t *testing.T) {
	t.Parallel()
	if !ModelSelectionSupported("mcode") {
		t.Fatal("MCode applies a picked model through the session `model` config option")
	}
}

func TestMcodeAppliesModelThroughConfigOption(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		model  string
		resume string
	}{
		{"m:minimax:MiniMax-M4:v:thinking", ""},
		{"m:minimax:MiniMax-M4:u", "s"},
		{"example", "s"},
		{"minimax/MiniMax-M4", ""},
		{"custom_provider:example/group~leader", "mcode-session-new"},
		{"custom_provider:example/org/model#thinking", ""},
	} {
		t.Run(tc.model, func(t *testing.T) {
			t.Parallel()
			bin, requestsFile, _ := writeFakeMcodeACP(t, true)
			backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(t.Context(), "ship it", ExecOptions{
				Cwd: t.TempDir(), Model: tc.model, ResumeSessionID: tc.resume,
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			if result := <-session.Result; result.Status != "completed" {
				t.Fatalf("result = %+v", result)
			}
			requests, err := os.ReadFile(requestsFile)
			if err != nil {
				t.Fatal(err)
			}
			setup, _, ok := strings.Cut(string(requests), `"method":"session/prompt"`)
			if !ok || !strings.Contains(setup, `"method":"session/set_config_option"`) ||
				!strings.Contains(setup, `"configId":"model"`) || !strings.Contains(setup, `"value":"`+tc.model+`"`) {
				t.Fatalf("expected the full model ID before the prompt:\n%s", requests)
			}
		})
	}
}

func writeFakeMcodeACPRejectingModel(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcode")
	requests := filepath.Join(dir, "requests.jsonl")
	script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  printf '%%s\n' "$line" >> %q
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"sessionId":"mcode-session-new"}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32602,"message":"Invalid params: Invalid model config value: bogus"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"mcode-session-new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`, requests)
	writeTestExecutable(t, bin, []byte(script))
	return bin, requests
}

func TestMcodeRejectedModelStopsBeforePrompt(t *testing.T) {
	t.Parallel()
	bin, requestsFile := writeFakeMcodeACPRejectingModel(t)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{
		Cwd:   t.TempDir(),
		Model: "m:minimax:MiniMax-M4:v:bogus",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for msg := range session.Messages {
		if msg.Type == MessageStatus && msg.SessionID != "" {
			t.Errorf("reported session %q for a session that was never prompted", msg.SessionID)
		}
	}
	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("result = %+v, want failed", result)
	}
	for _, want := range []string{"m:minimax:MiniMax-M4:v:bogus", "Invalid model config value", "pick another model or clear it"} {
		if !strings.Contains(result.Error, want) {
			t.Fatalf("error = %q, want it to name the model, carry the runtime's rejection and say how to recover (%q missing)", result.Error, want)
		}
	}
	if result.SessionID != "" {
		t.Fatalf("session id = %q, want empty for a session that was never prompted", result.SessionID)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	if strings.Contains(string(requests), `"method":"session/prompt"`) {
		t.Fatalf("a rejected model must not prompt:\n%s", requests)
	}
}

func TestMcodeRejectedBareNameKeepsSessionModel(t *testing.T) {
	t.Parallel()
	bin, requestsFile := writeFakeMcodeACPRejectingModel(t)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(t.Context(), "test", ExecOptions{Cwd: t.TempDir(), Model: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	if result := <-session.Result; result.Status != "completed" {
		t.Fatalf("rejected unverified name blocked the prompt: %+v", result)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatal(err)
	}
	setup, _, prompted := strings.Cut(string(requests), `"method":"session/prompt"`)
	if !prompted || !strings.Contains(setup, `"value":"auto"`) {
		t.Fatalf("expected a model attempt followed by a prompt:\n%s", requests)
	}
}

func TestMcodeDiscoversModelsFromConfigOption(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "mcode")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"s","configOptions":[{"type":"select","id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"},{"value":"minimax/MiniMax-M3.1-Flash","name":"M3.1-Flash"},{"value":"custom_provider:example/org/model#fast","name":"Custom"}]}]}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
  esac
done
`
	writeTestExecutable(t, bin, []byte(script))
	models, err := discoverMcodeModels(context.Background(), Command{Path: bin})
	if err != nil {
		t.Fatalf("discoverMcodeModels: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v, want all advertised entries", models)
	}
	if models[0].ID != "m:minimax:MiniMax-M4:v:thinking" || !models[0].Default {
		t.Fatalf("first model = %+v, want the advertised current value marked default", models[0])
	}
	for _, m := range models {
		if m.Provider != "" {
			t.Fatalf("model %q grouped under provider %q, want ungrouped", m.ID, m.Provider)
		}
	}
}

func TestMcodeFreshSessionUsesACPAndForwardsMCP(t *testing.T) {
	t.Parallel()
	bin, requestsFile, argsFile := writeFakeMcodeACP(t, false)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{
		Cwd:       t.TempDir(),
		McpConfig: json.RawMessage(`{"mcpServers":{"docs":{"command":"docs-server","args":["--stdio"]},"remote":{"type":"http","url":"https://example.test/mcp"},"events":{"type":"sse","url":"https://example.test/events"}}}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var text strings.Builder
	for message := range session.Messages {
		if message.Type == MessageText {
			text.WriteString(message.Content)
		}
	}
	result := <-session.Result
	if result.Status != "completed" || result.SessionID != "mcode-session-new" {
		t.Fatalf("result = %+v", result)
	}
	if result.Output != "MCode completed the task" {
		t.Fatalf("result output = %q, want final MCode message", result.Output)
	}
	if !strings.Contains(text.String(), "MCode completed the task") {
		t.Fatalf("streamed text = %q", text.String())
	}

	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if strings.TrimSpace(string(args)) != "acp" {
		t.Fatalf("mcode args = %q, want %q", strings.TrimSpace(string(args)), "acp")
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	raw := string(requests)
	for _, want := range []string{`"method":"session/new"`, `"mcpServers"`, `"docs-server"`, `"https://example.test/mcp"`, `"https://example.test/events"`, `"type":"sse"`, `"method":"session/prompt"`, `"text":"ship it"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("requests missing %s:\n%s", want, raw)
		}
	}
	if strings.Contains(raw, `"method":"session/set_config_option"`) {
		t.Fatalf("no model was picked, so no config option may be sent:\n%s", raw)
	}
}

func TestMcodeWaitsForSessionNewReadinessAfterInitialize(t *testing.T) {
	t.Parallel()
	bin, requestsFile := writeFakeMcodeACPReadyAfterInitialize(t, 50*time.Millisecond)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.SessionID != "mcode-ready-session" {
		t.Fatalf("result = %+v", result)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	if !strings.Contains(string(requests), `"method":"session/new"`) {
		t.Fatalf("session/new was not sent:\n%s", requests)
	}
}

func TestMcodeSessionNewExitAfterInitializeReportsStartupFailure(t *testing.T) {
	t.Parallel()
	bin := writeFakeMcodeACPExitsOnSessionNew(t)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("result = %+v, want failed", result)
	}
	if !strings.Contains(result.Error, "session/new failed after initialize") {
		t.Fatalf("error = %q, want session/new startup failure", result.Error)
	}
	if strings.Contains(result.Error, "initialize failed") {
		t.Fatalf("error = %q, must not blame initialize", result.Error)
	}
}

func TestMcodeUnsupportedResumeRequestsFreshRetry(t *testing.T) {
	t.Parallel()
	bin, requestsFile, _ := writeFakeMcodeACP(t, false)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "continue", ExecOptions{
		Cwd:             t.TempDir(),
		ResumeSessionID: "old-mcode-session",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || !result.ResumeRejected {
		t.Fatalf("result = %+v, want failed ResumeRejected", result)
	}
	if !strings.Contains(result.Error, "does not support session loading") {
		t.Fatalf("error = %q", result.Error)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	raw := string(requests)
	if strings.Contains(raw, `"method":"session/load"`) || strings.Contains(raw, `"method":"session/prompt"`) {
		t.Fatalf("unsupported resume must stop after initialize:\n%s", raw)
	}
}

func TestMcodeLoadSessionWhenCapabilityAppears(t *testing.T) {
	t.Parallel()
	bin, requestsFile, _ := writeFakeMcodeACP(t, true)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "continue", ExecOptions{
		Cwd:             t.TempDir(),
		ResumeSessionID: "old-mcode-session",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.SessionID != "old-mcode-session" {
		t.Fatalf("result = %+v", result)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	if !strings.Contains(string(requests), `"method":"session/load"`) {
		t.Fatalf("loadSession capability was not honored:\n%s", requests)
	}
}

// A still-running MCode reports session/new failures as a JSON-RPC error, and
// session/new is the call that launches mcpServers. Only transport-level exit
// signals may be reported as "MiniMax Code ACP exited" — anything else must
// reach the member with its root cause intact.
func TestMcodeSessionStartupExitedOnlyTrustsTransportSignals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		operation string
		err       error
		want      bool
	}{
		{
			name:      "reader saw the process exit",
			operation: "session/new",
			err:       errMcodeProcessExited,
			want:      true,
		},
		{
			name:      "stdin write raced the exit",
			operation: "session/new",
			err:       fmt.Errorf("write session/new: %w", syscall.EPIPE),
			want:      true,
		},
		{
			name:      "closed pipe",
			operation: "session/new",
			err:       fmt.Errorf("write session/new: %w", io.ErrClosedPipe),
			want:      true,
		},
		{
			name:      "live mcode reporting a failed MCP server is not an mcode exit",
			operation: "session/new",
			err:       &acpRPCError{Method: "session/new", Code: -32603, Message: "Internal error", Data: `failed to start MCP server "filesystem": process exited with code 1`},
			want:      false,
		},
		{
			name:      "live mcode reporting a broken pipe to an MCP child is not an mcode exit",
			operation: "session/new",
			err:       &acpRPCError{Method: "session/new", Code: -32603, Message: "Internal error", Data: "write to mcp stdio: broken pipe"},
			want:      false,
		},
		{
			name:      "unrelated live error",
			operation: "session/new",
			err:       &acpRPCError{Method: "session/new", Code: -32602, Message: "Invalid params", Data: "cwd must be absolute"},
			want:      false,
		},
		{
			name:      "wrong operation does not match",
			operation: "session/load",
			err:       errMcodeProcessExited,
			want:      false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mcodeSessionStartupExited(tt.operation, tt.err); got != tt.want {
				t.Fatalf("mcodeSessionStartupExited(%q, %v) = %v, want %v", tt.operation, tt.err, got, tt.want)
			}
		})
	}
}

// The rewritten startup message carries no %v, so a false positive would not
// just mislabel the failure — it would drop the original error entirely.
func TestMcodeRequestFailureKeepsLiveSessionErrorRootCause(t *testing.T) {
	t.Parallel()

	err := &acpRPCError{Method: "session/new", Code: -32603, Message: "Internal error", Data: `failed to start MCP server "filesystem": process exited with code 1`}
	status, msg := mcodeRequestFailure(context.Background(), 0, "session/new", err)
	if status != "failed" {
		t.Fatalf("status = %q, want failed", status)
	}
	if !strings.Contains(msg, "failed to start MCP server") {
		t.Fatalf("error = %q, want the original MCP failure preserved", msg)
	}
	if strings.Contains(msg, "MiniMax Code ACP exited") {
		t.Fatalf("error = %q, must not blame an mcode exit while mcode is still running", msg)
	}
}

func TestMcodeThinkingControlIsSupported(t *testing.T) {
	t.Parallel()
	if !ThinkingControlSupported("mcode") || !UsesACPCatalogThinking("mcode") {
		t.Fatal("MCode advertises thinkingEffort and applies it through session/set_config_option")
	}
}

// The fake echoes the session's config options: a model switch rewrites the
// model currentValue, an effort change rewrites the effort currentValue.
func writeFakeMcodeACPWithEffort(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcode")
	requests := filepath.Join(dir, "requests.jsonl")
	script := "#!/bin/sh\n" + fmt.Sprintf("REQ=%q\n", requests) + `while IFS= read -r line; do
  printf '%s\n' "$line" >> "$REQ"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"mcode-session-new","configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"}]},{"id":"thinkingEffort","category":"thought_level","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"max","name":"Max"}]}]}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      cid=$(printf '%s' "$line" | sed -n 's/.*"configId":"\([^"]*\)".*/\1/p')
      val=$(printf '%s' "$line" | sed -n 's/.*"value":"\([^"]*\)".*/\1/p')
      model_cur="m:minimax:MiniMax-M4:v:thinking"
      eff_cur="high"
      [ "$cid" = "model" ] && model_cur="$val"
      [ "$cid" = "thinkingEffort" ] && eff_cur="$val"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","category":"model","currentValue":"%s","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"}]},{"id":"thinkingEffort","category":"thought_level","currentValue":"%s","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"max","name":"Max"}]}]}}\n' "$id" "$model_cur" "$eff_cur"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"mcode-session-new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}\n'
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
	writeTestExecutable(t, bin, []byte(script))
	return bin, requests
}

func TestMcodeAppliesThinkingEffortAfterModel(t *testing.T) {
	t.Parallel()
	bin, requestsFile := writeFakeMcodeACPWithEffort(t)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{
		Cwd:           t.TempDir(),
		Model:         "m:minimax:MiniMax-M4:v:thinking",
		ThinkingLevel: "low",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	if result := <-session.Result; result.Status != "completed" {
		t.Fatalf("result = %+v", result)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	raw := string(requests)
	modelAt := strings.Index(raw, `"configId":"model"`)
	effortAt := strings.Index(raw, `"configId":"thinkingEffort"`)
	promptAt := strings.Index(raw, `"method":"session/prompt"`)
	if modelAt < 0 || effortAt < 0 || promptAt < 0 {
		t.Fatalf("expected a model switch, an effort change and a prompt:\n%s", raw)
	}
	if modelAt > effortAt || effortAt > promptAt {
		t.Fatalf("effort must follow the model switch and precede the prompt:\n%s", raw)
	}
	if !strings.Contains(raw, `"configId":"thinkingEffort","sessionId":"mcode-session-new","value":"low"`) {
		t.Fatalf("effort was not sent verbatim:\n%s", raw)
	}
}

func TestMcodeOmitsEffortWithoutThinkingLevel(t *testing.T) {
	t.Parallel()
	bin, requestsFile := writeFakeMcodeACPWithEffort(t)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{
		Cwd:   t.TempDir(),
		Model: "m:minimax:MiniMax-M4:v:thinking",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	if result := <-session.Result; result.Status != "completed" {
		t.Fatalf("result = %+v", result)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	if strings.Contains(string(requests), `"configId":"thinkingEffort"`) {
		t.Fatalf("no thinking level was picked, so no effort may be sent:\n%s", requests)
	}
}

func TestMcodeDiscoversPerModelThinking(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "mcode")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"s","configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4 · thinking"},{"value":"m:minimax:MiniMax-M4:v:","name":"M4"},{"value":"m:minimax:MiniMax-M3:v:thinking","name":"M3 · thinking"},{"value":"m:custom:MiniMax-M3.1-Flash:v:","name":"M3.1-Flash"}]},{"id":"thinkingEffort","category":"thought_level","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"max","name":"Max"}]}]}}\n' "$id"
      ;;
    *'"method":"session/set_model"'*)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      case "$line" in
        *'MiniMax-M4:v:"'*)
          printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"Internal error","data":{"details":"Invalid model reasoning"}}}\n' "$id"
          ;;
        *'MiniMax-M3:v:thinking'*)
          printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M3:v:thinking","options":[]}]}}\n' "$id"
          ;;
        *'m:custom:MiniMax-M3.1-Flash:v:'*)
          printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","category":"model","currentValue":"m:custom:MiniMax-M3.1-Flash:v:","options":[]}]}}\n' "$id"
          ;;
        *)
          printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
          ;;
      esac
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
  esac
done
`
	writeTestExecutable(t, bin, []byte(script))
	models, err := discoverMcodeModels(context.Background(), Command{Path: bin})
	if err != nil {
		t.Fatalf("discoverMcodeModels: %v, want a complete catalog once every rejected variant is dropped", err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v, want every variant the runtime accepts and none it refuses", models)
	}
	byID := map[string]Model{}
	for _, m := range models {
		byID[m.ID] = m
		if m.Provider != "" {
			t.Fatalf("model %q grouped under provider %q, want ungrouped", m.ID, m.Provider)
		}
	}
	if _, ok := byID["m:minimax:MiniMax-M4:v:"]; ok {
		t.Fatal("a variant the runtime refuses must not be offered")
	}
	current := byID["m:minimax:MiniMax-M4:v:thinking"]
	if !current.Default || current.Thinking == nil || current.Thinking.DefaultLevel != "high" || len(current.Thinking.SupportedLevels) != 3 {
		t.Fatalf("session model = %+v, want the advertised effort catalog", current)
	}
	for _, id := range []string{"m:minimax:MiniMax-M3:v:thinking", "m:custom:MiniMax-M3.1-Flash:v:"} {
		if m, ok := byID[id]; !ok {
			t.Fatalf("accepted variant %q is missing from the catalog", id)
		} else if m.Thinking != nil {
			t.Fatalf("model %q advertises no effort option and must keep a nil catalog, got %+v", id, m.Thinking)
		}
	}
	for id, want := range map[string]string{
		"m:minimax:MiniMax-M4:v:thinking": "M4 · thinking",
		"m:minimax:MiniMax-M3:v:thinking": "M3 · thinking",
		"m:custom:MiniMax-M3.1-Flash:v:":  "M3.1-Flash",
	} {
		if got := byID[id].Label; got != want {
			t.Errorf("label for %s = %q, want the advertised name %q", id, got, want)
		}
	}
}

// A switch that fails without a JSON-RPC answer — a dead process, a timeout —
// says nothing about the model, so the catalog must stay usable but flagged
// incomplete rather than drop the entry.
func TestMcodeDiscoveryKeepsCatalogIncompleteOnSwitchFailure(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "mcode")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"s","configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"},{"value":"m:minimax:MiniMax-M3:v:thinking","name":"M3"}]}]}}\n' "$id"
      ;;
    *'"method":"session/set_model"'*)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      exit 0
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
  esac
done
`
	writeTestExecutable(t, bin, []byte(script))
	models, err := discoverMcodeModels(context.Background(), Command{Path: bin})
	if !errors.Is(err, errACPEffortDiscoveryIncomplete) {
		t.Fatalf("err = %v, want errACPEffortDiscoveryIncomplete", err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %+v, want both advertised entries kept", models)
	}
}

func TestMcodeDiscoveryWaitsForSessionStartup(t *testing.T) {
	t.Parallel()
	bin, _ := writeFakeMcodeACPReadyAfterInitialize(t, 50*time.Millisecond)
	models, err := discoverMcodeModels(context.Background(), Command{Path: bin})
	if err != nil {
		t.Fatalf("discoverMcodeModels: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("models = %+v, want discovery to wait for the session startup the execution path waits for", models)
	}
}

// A model id from another runtime was never a choice for MCode — an agent moved
// here, or a stale manual entry — so the run continues on the CLI default
// instead of failing on a value the member cannot have meant.
func TestMcodeForeignModelUsesCLIDefault(t *testing.T) {
	t.Parallel()
	bin, requestsFile, _ := writeFakeMcodeACP(t, false)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "ship it", ExecOptions{
		Cwd:   t.TempDir(),
		Model: "claude-opus-5",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	if result := <-session.Result; result.Status != "completed" {
		t.Fatalf("result = %+v, want the run to continue on the CLI default", result)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	if strings.Contains(string(requests), `"method":"session/set_config_option"`) {
		t.Fatalf("a foreign model id must not be sent to MCode:\n%s", requests)
	}
}

func TestMcodeSessionCatalog(t *testing.T) {
	t.Parallel()
	session := json.RawMessage(`{"models":{
        "currentModelId":"minimax/MiniMax-M4",
        "availableModels":[
            {"modelId":"minimax/MiniMax-M4"},
            {"modelId":"custom_provider:example/MiniMax-M4"},
            {"modelId":"minimax/MiniMax-M3#none-thinking"},
            {"modelId":"minimax/MiniMax-M3#thinking"},
            {"modelId":"minimax/single"},
            {"modelId":"custom_provider:one/shared#fast"},
            {"modelId":"custom_provider:two/shared#slow"},
            {"modelId":"m:minimax:legacy:v:thinking"},
            {"modelId":"m:custom_provider%3Agw:org%2Flegacy:u"},
            {"modelId":"custom_provider:example/minimax/X#fast"},
            {"modelId":"custom_provider:example/gateway/org/model#fast"},
            {"modelId":"gateway/org/model#fast"}
        ]
    }}`)
	if got := mcodeSessionModel(session); got != "minimax/MiniMax-M4" {
		t.Fatalf("current model = %q", got)
	}
	for pick, want := range map[string]string{
		"gateway/org/model#fast":   "gateway/org/model#fast",
		"org/model#fast":           "gateway/org/model#fast",
		"MiniMax-M3":               "minimax/MiniMax-M3",
		"MiniMax-M3#thinking":      "minimax/MiniMax-M3#thinking",
		"MiniMax-M3#invalid":       "minimax/MiniMax-M3#invalid",
		"single#thinking":          "minimax/single#thinking",
		"shared#fast":              "",
		"legacy":                   "m:minimax:legacy:v:thinking",
		"org/legacy":               "m:custom_provider%3Agw:org%2Flegacy:u",
		"minimax/X#fast":           "minimax/X#fast",
		"m:minimax:MiniMax-M4:u":   "m:minimax:MiniMax-M4:u",
		"MiniMax-M4":               "",
		"unrelated/org/model#fast": "",
	} {
		if got, _ := resolveMcodeModel(session, pick); got != want {
			t.Errorf("resolveMcodeModel(%q) = %q, want %q", pick, got, want)
		}
	}
}

func TestLooksLikeMcodeModelID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"m:minimax:MiniMax-M4:v:thinking", true},
		{"m:minimax:MiniMax-M4:v:", true},
		{"m:custom_provider%3Aminimax-coding:MiniMax-M3:v:thinking", true},
		{"minimax/MiniMax-M4", true},
		{"minimax_api/MiniMax-M3#none-thinking", true},
		{"custom_provider:example/group~worker", true},
		{"custom_provider:example/org/model#thinking", true},
		{"custom_provider:/model", false},
		{"minimax/", false},
		{"minimax/#thinking", false},
		{"minimax/MiniMax-M4#", false},
		{"claude-opus-5", false},
		{"gpt-5.6-sol", false},
		{"multica-anthropic/claude/claude-opus-5", false},
	} {
		if got := looksLikeMcodeModelID(tc.id); got != tc.want {
			t.Errorf("looksLikeMcodeModelID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

// writeFakeMcodeACPWithSteer answers mcode/session/steer while session/prompt is
// in flight. MCODE_STEER picks the reply: the default is a steered turn,
// "error" is the -32602 MCode answers when no admitted turn can take the
// message, and "queued" is a reply that does not steer the running turn.
func writeFakeMcodeACPWithSteer(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mcode")
	requests := filepath.Join(dir, "requests.jsonl")
	script := "#!/bin/sh\n" + fmt.Sprintf("REQ=%q\n", requests) + `[ -n "$MCODE_STEER" ] || MCODE_STEER=steered
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$REQ"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"mcode-session-new"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      prompt_id=$id
      while IFS= read -r followup; do
        printf '%s\n' "$followup" >> "$REQ"
        followup_id=$(printf '%s' "$followup" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
        case "$followup" in
          *'"method":"mcode/session/steer"'*)
            case "$MCODE_STEER" in
              error)
                printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Invalid params: Steering requires an admitted, active ACP prompt Turn for this Session."}}\n' "$followup_id"
                ;;
              queued)
                printf '{"jsonrpc":"2.0","id":%s,"result":{"turnId":"t1","mode":"queued"}}\n' "$followup_id"
                ;;
              *)
                printf '{"jsonrpc":"2.0","id":%s,"result":{"turnId":"t1","mode":"steered"}}\n' "$followup_id"
                ;;
            esac
            ;;
          *)
            printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$followup_id"
            ;;
        esac
        break
      done
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"mcode-session-new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$prompt_id"
      exit 0
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
	writeTestExecutable(t, bin, []byte(script))
	return bin, requests
}

func TestMcodeSupplementTargetsActivePrompt(t *testing.T) {
	t.Parallel()
	bin, requestsFile := writeFakeMcodeACPWithSteer(t)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "keep going", ExecOptions{
		Cwd:                  t.TempDir(),
		Timeout:              10 * time.Second,
		EnableTaskSupplement: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if session.Supplement == nil || session.SupplementReady == nil {
		t.Fatal("negotiated mcode session did not expose supplement callbacks")
	}
	if session.SupplementReady() {
		t.Fatal("supplement became ready before session/prompt started")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !session.SupplementReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !session.SupplementReady() {
		t.Fatal("supplement never became ready during the active prompt")
	}
	if err := session.Supplement(ctx, "also say ORCHID-19"); err != nil {
		t.Fatalf("supplement was not delivered: %v", err)
	}
	for range session.Messages {
	}
	if result := <-session.Result; result.Status != "completed" {
		t.Fatalf("result = %+v", result)
	}
	if session.SupplementReady() {
		t.Fatal("supplement stayed ready after the turn ended")
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	raw := string(requests)
	for _, want := range []string{`"method":"mcode/session/steer"`, `"sessionId":"mcode-session-new"`, `"text":"also say ORCHID-19"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("requests missing %s:\n%s", want, raw)
		}
	}
}

func TestMcodeSupplementReportsTurnEndedWhenMcodeRefuses(t *testing.T) {
	t.Parallel()
	bin, _ := writeFakeMcodeACPWithSteer(t)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
		Env:            map[string]string{"MCODE_STEER": "error"},
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "keep going", ExecOptions{
		Cwd:                  t.TempDir(),
		Timeout:              10 * time.Second,
		EnableTaskSupplement: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !session.SupplementReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	err = session.Supplement(ctx, "note")
	if !errors.Is(err, ErrSupplementTurnEnded) {
		t.Fatalf("supplement error = %v, want ErrSupplementTurnEnded", err)
	}
	for range session.Messages {
	}
	<-session.Result
}

func TestMcodeSupplementRequiresSteeredMode(t *testing.T) {
	t.Parallel()
	bin, _ := writeFakeMcodeACPWithSteer(t)
	backend, err := New("mcode", Config{
		ExecutablePath: bin,
		Logger:         slog.Default(),
		Env:            map[string]string{"MCODE_STEER": "queued"},
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "keep going", ExecOptions{
		Cwd:                  t.TempDir(),
		Timeout:              10 * time.Second,
		EnableTaskSupplement: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !session.SupplementReady() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	err = session.Supplement(ctx, "note")
	if err == nil || errors.Is(err, ErrSupplementTurnEnded) {
		t.Fatalf("supplement error = %v, want a refusal that is not turn-ended", err)
	}
	for range session.Messages {
	}
	<-session.Result
}

func TestMcodeWithoutNegotiatedSupplementExposesNoCallbacks(t *testing.T) {
	t.Parallel()
	bin, _, _ := writeFakeMcodeACP(t, false)
	backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
	}
	session, err := backend.Execute(context.Background(), "keep going", ExecOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if session.Supplement != nil || session.SupplementReady != nil {
		t.Fatal("a run without the negotiated capability must not expose supplement callbacks")
	}
	for range session.Messages {
	}
	<-session.Result
}

// writeFakeMcodeACPWithUsage reports token usage on session/prompt. newModel is
// the model session/new reports ("" reports none); switchedModel is the model a
// switch echoes back. turnModel optionally overrides the session model for usage.
func writeFakeMcodeACPWithUsage(t *testing.T, newModel, switchedModel, turnModel string) string {
	t.Helper()
	newOptions := ""
	if newModel != "" {
		newOptions = fmt.Sprintf(`,"configOptions":[{"id":"model","category":"model","currentValue":"%s","options":[]}]`, newModel)
	}
	switched := `{}`
	if switchedModel != "" {
		switched = fmt.Sprintf(`{"configOptions":[{"id":"model","category":"model","currentValue":"%s","options":[]}]}`, switchedModel)
	}
	meta := ""
	if turnModel != "" {
		meta = fmt.Sprintf(`,"_meta":{"minimax-code/turn":{"model":{"providerId":"minimax","modelId":"%s"}}}`, turnModel)
	}
	bin := filepath.Join(t.TempDir(), "mcode")
	script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"sessionId":"s"%s}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":%s}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":30}%s}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`, newOptions, switched, meta)
	writeTestExecutable(t, bin, []byte(script))
	return bin
}

// MCode usage must carry the model the session confirmed so the price tables
// can estimate it; a run whose model cannot be identified stays "unknown".
func TestMcodeUsageRecordsConfirmedModel(t *testing.T) {
	t.Parallel()
	const m4 = "m:minimax:MiniMax-M4:v:thinking"
	const m3 = "m:minimax:MiniMax-M3:v:thinking"
	for _, tc := range []struct {
		name          string
		newModel      string
		switchedModel string
		turnModel     string
		pick          string
		want          string
	}{
		{name: "turn reports replacement", newModel: "minimax/MiniMax-M4", turnModel: "MiniMax-M3", want: "MiniMax-M3"},
		{name: "canonical default", newModel: "minimax/MiniMax-M4", want: "MiniMax-M4"},
		{name: "canonical custom switch", newModel: "minimax/MiniMax-M4", pick: "custom_provider:example/group~leader", switchedModel: "custom_provider:example/group~leader", want: "group~leader"},
		{name: "cli default reported by session", newModel: m4, want: "MiniMax-M4"},
		{name: "switch confirmed by echoed config", newModel: m4, switchedModel: m3, pick: m3, want: "MiniMax-M3"},
		{name: "switch accepted without echo", pick: m3, want: "MiniMax-M3"},
		{name: "foreign model ignored, session reports default", newModel: m4, pick: "claude-opus-5", want: "MiniMax-M4"},
		{name: "foreign model ignored, no model reported", pick: "claude-opus-5", want: "unknown"},
		{name: "no model reported", want: "unknown"},
		{name: "unrecognized model value", newModel: "mystery", want: "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bin := writeFakeMcodeACPWithUsage(t, tc.newModel, tc.switchedModel, tc.turnModel)
			backend, err := New("mcode", Config{ExecutablePath: bin, Logger: slog.Default()})
			if err != nil {
				t.Fatalf("New(mcode): %v", err)
			}
			session, err := backend.Execute(context.Background(), "ship it", ExecOptions{
				Cwd:   t.TempDir(),
				Model: tc.pick,
			})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "completed" {
				t.Fatalf("result = %+v", result)
			}
			if len(result.Usage) != 1 {
				t.Fatalf("usage = %+v, want one model entry", result.Usage)
			}
			got, ok := result.Usage[tc.want]
			if !ok {
				t.Fatalf("usage = %+v, want it keyed by %q", result.Usage, tc.want)
			}
			if got.InputTokens != 100 || got.OutputTokens != 30 {
				t.Fatalf("usage[%q] = %+v, want the reported tokens", tc.want, got)
			}
		})
	}
}

func TestMcodeUsageModel(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"minimax/MiniMax-M4":                     "MiniMax-M4",
		"minimax/MiniMax-M3#none-thinking":       "MiniMax-M3",
		"custom_provider:example/group~leader":   "group~leader",
		"custom_provider:example/org/model#fast": "org/model",
		"minimax/":                               "unknown",
		"minimax/#thinking":                      "unknown",
		"m:minimax:MiniMax-M4:v:thinking":        "MiniMax-M4",
		"m:minimax:MiniMax-M4:v:":                "MiniMax-M4",
		"m:minimax:MiniMax-M4:u":                 "MiniMax-M4",
		"m:custom_provider%3Agw:org%2Fmodel:u":   "org/model",
		"m:custom:MiniMax-M3.1-Flash:v:":         "MiniMax-M3.1-Flash",
		"m:minimax::v:thinking":                  "unknown",
		"m:minimax:MiniMax-M4":                   "unknown",
		"MiniMax-M4":                             "unknown",
		"":                                       "unknown",
	} {
		if got := mcodeUsageModel(in); got != want {
			t.Errorf("mcodeUsageModel(%q) = %q, want %q", in, got, want)
		}
	}
}
