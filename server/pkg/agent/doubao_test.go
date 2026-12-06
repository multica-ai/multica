package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDoubaoACPScript impersonates `doubao acp serve` for unit tests. The wire
// format mirrors the other Multica ACP fakes: session/update notifications with
// a sessionUpdate discriminator, session/new returning sessionId + models, and
// session/prompt returning stopReason=end_turn. It also records argv and every
// request line so tests can assert the launch contract.
func fakeDoubaoACPScript() string {
	return `#!/bin/sh
if [ -n "$DOUBAO_ARGS_FILE" ]; then
  printf '%s\n' "$@" > "$DOUBAO_ARGS_FILE"
fi
while IFS= read -r line; do
  if [ -n "$DOUBAO_REQUESTS_FILE" ]; then
    printf '%s\n' "$line" >> "$DOUBAO_REQUESTS_FILE"
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"doubao","version":"2.38.2"},"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"list":{}},"promptCapabilities":{},"mcpCapabilities":{}},"authMethods":[]}}\n' "$id"
      ;;
    *'"method":"authenticate"'*)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_doubao","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"history replay ignored"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_doubao","models":{"availableModels":[{"modelId":"doubao-seed-code","name":"Doubao Seed Code"}],"currentModelId":"doubao-seed-code"}}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_loaded","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"history replay ignored"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_doubao","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}}}\n'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_doubao","update":{"sessionUpdate":"tool_call","toolCallId":"tc-1","name":"Shell","status":"pending","parameters":{"command":"echo hi"}}}}\n'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_doubao","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","name":"Shell","output":"hi\\n"}}}\n'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_doubao","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pong"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      exit 0
      ;;
  esac
done
`
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestDoubaoBackendLaunchesACPAndCompletes(t *testing.T) {
	t.Parallel()
	fakePath := filepath.Join(t.TempDir(), "doubao")
	writeTestExecutable(t, fakePath, []byte(fakeDoubaoACPScript()))
	argsPath := filepath.Join(t.TempDir(), "args")
	requestsPath := filepath.Join(t.TempDir(), "requests")

	backend, err := New("doubao", Config{
		ExecutablePath: fakePath,
		Logger:         slog.Default(),
		Env: map[string]string{
			"DOUBAO_ARGS_FILE":     argsPath,
			"DOUBAO_REQUESTS_FILE": requestsPath,
		},
	})
	if err != nil {
		t.Fatalf("new doubao backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()

	session, err := backend.Execute(ctx, "say pong", ExecOptions{
		Timeout:       testFallbackTimeout,
		Model:         "doubao-seed-code",
		ThinkingLevel: "high",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var messages []Message
	go func() {
		for m := range session.Messages {
			messages = append(messages, m)
		}
	}()
	result := <-session.Result

	if result.Status != "completed" {
		t.Fatalf("status=%q error=%q", result.Status, result.Error)
	}
	if !strings.Contains(result.Output, "pong") {
		t.Fatalf("output=%q, want the assistant text 'pong'", result.Output)
	}
	if result.SessionID != "ses_doubao" {
		t.Fatalf("session id=%q, want ses_doubao", result.SessionID)
	}

	args := strings.Join(readLines(t, argsPath), " ")
	for _, want := range []string{"acp serve", "--permission-mode bypass_permissions", "--effort high", "--model doubao-seed-code"} {
		if !strings.Contains(args, want) {
			t.Errorf("launch args %q missing %q", args, want)
		}
	}

	requests := strings.Join(readLines(t, requestsPath), "\n")
	if !strings.Contains(requests, `"method":"session/new"`) {
		t.Error("expected a session/new request")
	}
	if strings.Contains(requests, `"method":"authenticate"`) {
		t.Error("doubao advertises authMethods: [] and must not be authenticated")
	}
}

func TestDoubaoUsesSessionLoadForResume(t *testing.T) {
	t.Parallel()
	fakePath := filepath.Join(t.TempDir(), "doubao")
	writeTestExecutable(t, fakePath, []byte(fakeDoubaoACPScript()))
	requestsPath := filepath.Join(t.TempDir(), "requests")

	backend, err := New("doubao", Config{
		ExecutablePath: fakePath,
		Logger:         slog.Default(),
		Env:            map[string]string{"DOUBAO_REQUESTS_FILE": requestsPath},
	})
	if err != nil {
		t.Fatalf("new doubao backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()

	session, err := backend.Execute(ctx, "continue", ExecOptions{
		Timeout:         testFallbackTimeout,
		ResumeSessionID: "ses_previous",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	result := <-session.Result

	if result.Status != "completed" {
		t.Fatalf("status=%q error=%q", result.Status, result.Error)
	}
	if result.SessionID != "ses_previous" {
		t.Fatalf("session id=%q, want the requested ses_previous", result.SessionID)
	}
	requests := strings.Join(readLines(t, requestsPath), "\n")
	if !strings.Contains(requests, `"method":"session/load"`) {
		t.Error("expected resume to use session/load")
	}
	if strings.Contains(requests, `"method":"session/resume"`) {
		t.Error("doubao advertises loadSession:true; session/resume must not be used")
	}
}

func TestDoubaoBlockedArgsFiltering(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"acp", "serve", "--acp", "--permission-mode", "--effort", "--model", "-C"} {
		if err := ValidateCustomArgs("doubao", []string{arg}); err == nil {
			t.Errorf("ValidateCustomArgs(doubao, %q) = nil, want a managed-arg error", arg)
		}
	}
	if err := ValidateCustomArgs("doubao", []string{"--foo"}); err != nil {
		t.Errorf("ValidateCustomArgs(doubao, --foo) = %v, want nil", err)
	}
}

// doubaoSessionFailureScript answers `initialize` and then fails the named
// session RPC with the supplied JSON-RPC error object. It lets the tests pin
// the resume/auth failure contract without a full fake conversation.
func doubaoSessionFailureScript(failingMethod, errorObject string) string {
	return fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{}},"authMethods":[]}}\n' "$id"
      ;;
    *'"method":"%s"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"error":%s}\n' "$id"
      ;;
  esac
done
`, failingMethod, errorObject)
}

func runDoubaoBackend(t *testing.T, script string, opts ExecOptions) Result {
	t.Helper()
	fakePath := filepath.Join(t.TempDir(), "doubao")
	writeTestExecutable(t, fakePath, []byte(script))
	backend, err := New("doubao", Config{ExecutablePath: fakePath, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("new doubao backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()
	opts.Timeout = testFallbackTimeout
	session, err := backend.Execute(ctx, "continue", opts)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	return <-session.Result
}

// TestDoubaoResumeRejectionIsReportedForFreshRetry pins the fallback contract
// for the known `session/load` weakness: a rejected session id is reported as
// ResumeRejected, which is exactly what makes the daemon's
// shouldRetryWithFreshSession start a cold session, log the reason and inject
// the "context is unavailable" notice. Silently swallowing the failure here
// would replay the dead pointer on every later turn.
func TestDoubaoResumeRejectionIsReportedForFreshRetry(t *testing.T) {
	t.Parallel()
	result := runDoubaoBackend(t, doubaoSessionFailureScript("session/load", `{"code":-32602,"message":"session not found"}`), ExecOptions{
		ResumeSessionID: "ses_dead",
	})
	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed", result.Status)
	}
	if !result.ResumeRejected {
		t.Fatal("ResumeRejected=false; the daemon would keep replaying the rejected session instead of retrying fresh")
	}
	if !strings.Contains(result.Error, "session/load") {
		t.Errorf("error=%q, want it to name session/load so the reason is visible", result.Error)
	}
}

// TestDoubaoDoesNotFlagNonRejectionLoadFailure is the other half of the same
// contract: an infrastructure failure while loading must NOT drop the recorded
// conversation, because a fresh session cannot cure a network or internal
// error and would discard a recoverable pointer.
func TestDoubaoDoesNotFlagNonRejectionLoadFailure(t *testing.T) {
	t.Parallel()
	result := runDoubaoBackend(t, doubaoSessionFailureScript("session/load", `{"code":-32000,"message":"internal error while loading session"}`), ExecOptions{
		ResumeSessionID: "ses_live",
	})
	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed", result.Status)
	}
	if result.ResumeRejected {
		t.Fatal("ResumeRejected=true for an internal error; the daemon would discard a recoverable session")
	}
}

// TestDoubaoAuthFailurePointsAtLogin covers the out-of-band login contract:
// Doubao advertises authMethods: [] and never authenticates over ACP, so a
// missing `doubao login` can only be fixed by running it. The failure text
// must say so instead of leaving a bare RPC error.
func TestDoubaoAuthFailurePointsAtLogin(t *testing.T) {
	t.Parallel()
	result := runDoubaoBackend(t, doubaoSessionFailureScript("session/new", `{"code":-32001,"message":"unauthorized: not logged in"}`), ExecOptions{})
	if result.Status != "failed" {
		t.Fatalf("status=%q, want failed", result.Status)
	}
	if !strings.Contains(result.Error, "doubao login") {
		t.Errorf("error=%q, want a `doubao login` remedy", result.Error)
	}
}

// TestDoubaoFiltersRemoteMCPWithoutCapability pins the honest MCP degradation:
// doubao 2.39.2 advertises `mcpCapabilities: {}`, so only stdio servers may be
// forwarded. Passing http/sse entries would fail the whole session/new call.
func TestDoubaoFiltersRemoteMCPWithoutCapability(t *testing.T) {
	t.Parallel()
	fakePath := filepath.Join(t.TempDir(), "doubao")
	writeTestExecutable(t, fakePath, []byte(fakeDoubaoACPScript()))
	requestsPath := filepath.Join(t.TempDir(), "requests")
	backend, err := New("doubao", Config{
		ExecutablePath: fakePath,
		Logger:         slog.Default(),
		Env:            map[string]string{"DOUBAO_REQUESTS_FILE": requestsPath},
	})
	if err != nil {
		t.Fatalf("new doubao backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()
	session, err := backend.Execute(ctx, "task", ExecOptions{
		Timeout: testFallbackTimeout,
		McpConfig: json.RawMessage(`{"mcpServers":{
			"local":{"command":"echo","args":["hi"]},
			"remote":{"type":"http","url":"https://example.com/mcp"}}}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	if result := <-session.Result; result.Status != "completed" {
		t.Fatalf("status=%q error=%q", result.Status, result.Error)
	}

	var sessionNew map[string]any
	for _, line := range readLines(t, requestsPath) {
		if strings.Contains(line, `"method":"session/new"`) {
			if err := json.Unmarshal([]byte(line), &sessionNew); err != nil {
				t.Fatalf("parse session/new request: %v", err)
			}
		}
	}
	if sessionNew == nil {
		t.Fatal("no session/new request recorded")
	}
	params, _ := sessionNew["params"].(map[string]any)
	servers, _ := params["mcpServers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("session/new carried %d MCP servers, want only the stdio one: %v", len(servers), servers)
	}
	entry, _ := servers[0].(map[string]any)
	if entry["name"] != "local" {
		t.Errorf("forwarded MCP server %v, want only the stdio server 'local'", entry)
	}
}

// doubaoModelListFixture is a trimmed copy of the real
// `doubao model list --output-format json` output (CLI 2.39.2), including the
// `[cli-chat]` log lines the parser must skip.
const doubaoModelListFixture = `[cli-chat] {"level":"info","eventName":"cli_task_started"}
[cli-chat] {"level":"info","eventName":"cli_device_ready"}
{"type":"result","subtype":"success","is_error":false,"result":{"type":"model_list","models":[{"id":"9","name":"Auto","is_default":false,"efforts":["low","medium","high"],"default_effort":"medium"},{"id":"5","name":"Doubao 2.1 Pro","is_default":false,"efforts":["low","medium","high"],"default_effort":"high"},{"id":"9249040386","name":"GPT 6.2 Sol","is_default":true,"efforts":["low","medium","high","xhigh","max"],"default_effort":"high"}]}}
[cli-chat] {"level":"info","eventName":"cli_task_finished","meta":{"code":"ok"}}
`

func TestParseDoubaoModelList(t *testing.T) {
	t.Parallel()
	models, err := parseDoubaoModelList([]byte(doubaoModelListFixture))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("got %d models, want 3", len(models))
	}
	if models[0].ID != "9" || models[0].Label != "Auto" || models[0].Provider != "doubao" {
		t.Errorf("first model = %+v, want Auto/9 under provider doubao", models[0])
	}
	if models[2].ID != "9249040386" || !models[2].Default {
		t.Errorf("default model = %+v, want GPT 6.2 Sol flagged as default", models[2])
	}
	thinking := models[2].Thinking
	if thinking == nil || thinking.DefaultLevel != "high" {
		t.Fatalf("thinking = %+v, want effort catalog with default high", thinking)
	}
	if len(thinking.SupportedLevels) != 5 {
		t.Errorf("efforts = %v, want 5 levels", thinking.SupportedLevels)
	}
}

// TestDoubaoModelListEffortValidation proves the CLI fallback catalog is
// verified enough for the daemon's pre-launch guard to reject an effort the
// selected model does not advertise and fall back to the CLI default.
func TestDoubaoModelListEffortValidation(t *testing.T) {
	t.Parallel()
	models, err := parseDoubaoModelList([]byte(doubaoModelListFixture))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	catalog := Catalog{Models: models}
	load := func() (Catalog, error) { return catalog, nil }
	cases := []struct {
		model, level string
		want         bool
	}{
		{"9", "high", true},
		{"9", "max", false},
		{"9249040386", "max", true},
	}
	for _, tc := range cases {
		got, err := ValidateThinkingLevelWith(load, "doubao", tc.model, tc.level)
		if err != nil {
			t.Errorf("ValidateThinkingLevelWith(%q, %q): %v", tc.model, tc.level, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ValidateThinkingLevelWith(%q, %q) = %v, want %v", tc.model, tc.level, got, tc.want)
		}
	}
}

// doubaoDualChannelScript handles both discovery channels. In `acp` mode it
// answers session/new with a model that carries no effort metadata (the shape
// that needs enrichment); in `model` mode it prints the CLI catalog.
const doubaoDualChannelScript = `#!/bin/sh
case "$1" in
  model)
    printf '%s' '` + doubaoModelListFixture + `'
    exit 0
    ;;
  acp)
    while IFS= read -r line; do
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      case "$line" in
        *'"method":"initialize"'*)
          printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{}},"authMethods":[]}}\n' "$id"
          ;;
        *'"method":"session/new"'*)
          printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_discovery","models":{"availableModels":[{"modelId":"9","name":"Auto"},{"modelId":"9249040386","name":"GPT 6.2 Sol"}],"currentModelId":"9249040386"}}}\n' "$id"
          ;;
      esac
    done
    ;;
esac
`

func TestDiscoverDoubaoModelsEnrichesACPEffortsFromCLI(t *testing.T) {
	t.Parallel()
	fakePath := filepath.Join(t.TempDir(), "doubao")
	writeTestExecutable(t, fakePath, []byte(doubaoDualChannelScript))
	models, err := discoverDoubaoModels(context.Background(), Command{Path: fakePath})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("got %d models, want the 2 ACP-advertised models", len(models))
	}
	for _, model := range models {
		if model.Thinking == nil {
			t.Errorf("model %q has no effort catalog; the CLI channel should have filled it", model.ID)
		}
	}
}

// TestDiscoverDoubaoModelsFallsBackToCLI covers the second discovery channel:
// when the ACP handshake yields no catalog, `doubao model list` must still
// produce one instead of degrading to manual entry.
func TestDiscoverDoubaoModelsFallsBackToCLI(t *testing.T) {
	t.Parallel()
	fakePath := filepath.Join(t.TempDir(), "doubao")
	writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
case "$1" in
  model)
    printf '%s' '`+doubaoModelListFixture+`'
    exit 0
    ;;
esac
exit 1
`))
	models, err := discoverDoubaoModels(context.Background(), Command{Path: fakePath})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("got %d models, want the 3 from `doubao model list`", len(models))
	}
}
