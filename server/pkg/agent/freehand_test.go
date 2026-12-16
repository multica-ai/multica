package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFreehandACPScript impersonates `freehand acp` for unit tests. Unlike a
// generic ACP fake, this one reproduces the frames the FreeHand 0.1.4 source
// (src/freehand/acp.py) actually sends, because the backend is shaped around
// that runtime's exact departures from vanilla ACP:
//
//   - initialize answers agentCapabilities {loadSession: true,
//     mcpCapabilities: {http: true, sse: false}} and an empty authMethods,
//     and carries no model id anywhere.
//   - session/new answers exactly {sessionId} — no catalog, no currentModelId.
//   - session/load replays the saved transcript as session/update
//     notifications BEFORE answering the request with a bare {}, and a missing
//     session is -32602 "Session not found." (the wording
//     isACPSessionNotFound has to recognise).
//   - session/prompt resolves asynchronously with {stopReason} only — no
//     content and no usage — and a credentials problem is -32000, a failed
//     turn / usage limit -32603.
//
// FREEHAND_RECORD_REQUESTS appends every request line to the file named by
// the variable so tests can assert the wire params (mcpServers, prompt text).
func fakeFreehandACPScript() string {
	return `#!/bin/sh
while IFS= read -r line; do
  if [ -n "$FREEHAND_RECORD_REQUESTS" ]; then
    printf '%s\n' "$line" >> "$FREEHAND_RECORD_REQUESTS"
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"freehand","version":"0.1.4"},"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true,"embeddedContext":true},"mcpCapabilities":{"http":true,"sse":false}},"authMethods":[]}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"20261209-120000-fh0001"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$FREEHAND_SESSION_NOT_FOUND" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Session not found."}}\n' "$id"
        exit 0
      fi
      if [ -n "$FREEHAND_CWD_MISMATCH" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"cwd does not match the saved session directory."}}\n' "$id"
        exit 0
      fi
      if [ -n "$FREEHAND_STALE_REPLAY" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_existing","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"STALE PRIOR ANSWER"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_existing","update":{"sessionUpdate":"tool_call","toolCallId":"tool_replay","title":"bash","kind":"execute","status":"completed","rawInput":{}}}}\n'
      fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      if [ -n "$FREEHAND_AUTH_ERROR" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"Authentication required. Run freehand login in a terminal first."}}\n' "$id"
        exit 0
      fi
      if [ -n "$FREEHAND_TURN_FAILED" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"The Freehand turn failed or reached a usage limit."}}\n' "$id"
        exit 0
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_existing","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"CURRENT ANSWER"}}}}\n'
      if [ -n "$FREEHAND_CANCELLED" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      fi
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}\n' "$id"
      ;;
  esac
done
`
}

func writeFakeFreehandScript(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "freehand")
	writeTestExecutable(t, bin, []byte(script))
	return bin
}

func newFreehandTestBackend(t *testing.T, bin string) Backend {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	b, err := New("freehand", Config{ExecutablePath: bin, Logger: logger})
	if err != nil {
		t.Fatalf("New(freehand) error: %v", err)
	}
	return b
}

// TestFreehandSessionNew covers the fresh-session happy path: initialize,
// session/new, session/prompt, and a completed result carrying the new
// session id.
func TestFreehandSessionNew(t *testing.T) {
	t.Parallel()
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	session, err := b.Execute(context.Background(), "test prompt", ExecOptions{
		Cwd: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	for range session.Messages {
	}

	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}
	if result.SessionID != "20261209-120000-fh0001" {
		t.Fatalf("expected sessionID 20261209-120000-fh0001, got %q", result.SessionID)
	}
	if result.Output != "CURRENT ANSWER" {
		t.Fatalf("expected output %q, got %q", "CURRENT ANSWER", result.Output)
	}
	if len(result.Usage) != 0 {
		t.Fatalf("expected no usage (freehand reports none over ACP), got %+v", result.Usage)
	}
}

// TestFreehandSessionNewForwardsMCP proves client-supplied MCP servers reach
// the wire — FreeHand binds them per session, unlike ZeroClaw which discards
// them — and that a session/prompt answer with no model id and no usage
// keeps the result un-attributed.
func TestFreehandSessionNewForwardsMCP(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	reqFile := filepath.Join(t.TempDir(), "requests.jsonl")
	t.Setenv("FREEHAND_RECORD_REQUESTS", reqFile)

	mcpConfig := json.RawMessage(`{"mcpServers":{"fs":{"command":"npx","args":["-y","@modelcontextprotocol/server-filesystem","/tmp"]},"web":{"type":"http","url":"http://127.0.0.1:8080/mcp","headers":{"X-Test":"1"}}}}`)
	session, err := b.Execute(context.Background(), "test prompt", ExecOptions{
		Cwd:       t.TempDir(),
		McpConfig: mcpConfig,
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}

	raw, err := os.ReadFile(reqFile)
	if err != nil {
		t.Fatalf("read recorded requests: %v", err)
	}
	var sawNew bool
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if !strings.Contains(line, `"method":"session/new"`) {
			continue
		}
		sawNew = true
		var req struct {
			Params struct {
				McpServers []struct {
					Name    string            `json:"name"`
					Command string            `json:"command"`
					Args    []string          `json:"args"`
					Type    string            `json:"type"`
					URL     string            `json:"url"`
					Headers []map[string]string `json:"headers"`
				} `json:"mcpServers"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatalf("unmarshal recorded session/new: %v", err)
		}
		if len(req.Params.McpServers) != 2 {
			t.Fatalf("expected 2 mcpServers on the wire, got %+v", req.Params.McpServers)
		}
		byName := map[string]struct{ Command, Type, URL string }{}
		for _, s := range req.Params.McpServers {
			byName[s.Name] = struct{ Command, Type, URL string }{s.Command, s.Type, s.URL}
		}
		if byName["fs"].Command != "npx" {
			t.Fatalf("stdio server lost its command: %+v", byName["fs"])
		}
		if byName["web"].Type != "http" || byName["web"].URL != "http://127.0.0.1:8080/mcp" {
			t.Fatalf("http server lost its transport: %+v", byName["web"])
		}
	}
	if !sawNew {
		t.Fatal("no session/new request recorded")
	}
}

// TestFreehandSystemPromptPrepended proves the runtime brief is prepended to
// the prompt text — FreeHand reads no system prompt over ACP and skips an
// untrusted workdir's AGENTS.md, so this is the one brief channel that
// always lands.
func TestFreehandSystemPromptPrepended(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	reqFile := filepath.Join(t.TempDir(), "requests.jsonl")
	t.Setenv("FREEHAND_RECORD_REQUESTS", reqFile)

	session, err := b.Execute(context.Background(), "do the thing", ExecOptions{
		Cwd:         t.TempDir(),
		SystemPrompt: "RUNTIME BRIEF",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}

	raw, err := os.ReadFile(reqFile)
	if err != nil {
		t.Fatalf("read recorded requests: %v", err)
	}
	var sawPrompt bool
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if !strings.Contains(line, `"method":"session/prompt"`) {
			continue
		}
		sawPrompt = true
		var req struct {
			Params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatalf("unmarshal recorded session/prompt: %v", err)
		}
		if len(req.Params.Prompt) != 1 {
			t.Fatalf("expected 1 text block, got %+v", req.Params.Prompt)
		}
		text := req.Params.Prompt[0].Text
		if !strings.HasPrefix(text, "RUNTIME BRIEF\n\n---\n\n") {
			t.Fatalf("expected system prompt prepended to user text, got %q", text)
		}
		if !strings.Contains(text, "do the thing") {
			t.Fatalf("user prompt missing after system prompt: %q", text)
		}
	}
	if !sawPrompt {
		t.Fatal("no session/prompt request recorded")
	}
}

// TestFreehandSessionLoadDropsReplay covers the resume path: session/load
// replays the saved transcript before answering, and the turn gate must drop
// the replay so only the current turn's answer reaches the deliverable.
func TestFreehandSessionLoadDropsReplay(t *testing.T) {
	script := fakeFreehandACPScript()
	if !strings.Contains(script, "FREEHAND_STALE_REPLAY") {
		t.Fatal("fake script lost its replay toggle")
	}
	bin := writeFakeFreehandScript(t, script)
	b := newFreehandTestBackend(t, bin)

	reqFile := filepath.Join(t.TempDir(), "requests.jsonl")
	t.Setenv("FREEHAND_RECORD_REQUESTS", reqFile)
	t.Setenv("FREEHAND_STALE_REPLAY", "1")

	cwd := t.TempDir()
	session, err := b.Execute(context.Background(), "follow-up task", ExecOptions{
		Cwd:             cwd,
		ResumeSessionID: "20261209-120000-fh0001",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	var sawReplay bool
	for msg := range session.Messages {
		if msg.Type == MessageText && strings.Contains(msg.Content, "STALE PRIOR ANSWER") {
			sawReplay = true
		}
	}
	if sawReplay {
		t.Fatal("session/load replay leaked into the message stream")
	}

	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}
	if result.SessionID != "20261209-120000-fh0001" {
		t.Fatalf("expected the loaded session id kept, got %q", result.SessionID)
	}
	if result.Output != "CURRENT ANSWER" {
		t.Fatalf("expected output %q, got %q", "CURRENT ANSWER", result.Output)
	}
	if result.ResumeRejected {
		t.Fatal("a successful load must not mark the resume rejected")
	}

	raw, err := os.ReadFile(reqFile)
	if err != nil {
		t.Fatalf("read recorded requests: %v", err)
	}
	var sawLoad bool
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if !strings.Contains(line, `"method":"session/load"`) {
			continue
		}
		sawLoad = true
		if !strings.Contains(line, `"sessionId":"20261209-120000-fh0001"`) {
			t.Fatalf("session/load did not carry the requested id: %s", line)
		}
	}
	if !sawLoad {
		t.Fatal("no session/load request recorded")
	}
}

// TestFreehandSessionLoadNotFound proves a missing session is reported as
// ResumeRejected so the daemon retries from a fresh session, unlike a cwd
// mismatch which is a genuine failure.
func TestFreehandSessionLoadNotFound(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	t.Setenv("FREEHAND_SESSION_NOT_FOUND", "1")

	session, err := b.Execute(context.Background(), "follow-up", ExecOptions{
		Cwd:             t.TempDir(),
		ResumeSessionID: "ses_gone",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}

	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("expected failed, got status=%q", result.Status)
	}
	if !result.ResumeRejected {
		t.Fatal("expected ResumeRejected for a session/load 'Session not found.' error")
	}
}

// TestFreehandSessionLoadCwdMismatchIsNotRejection proves the other -32602
// load failure — a workdir that does not match the saved session — is NOT
// curable by starting fresh, so it must not set ResumeRejected.
func TestFreehandSessionLoadCwdMismatchIsNotRejection(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	t.Setenv("FREEHAND_CWD_MISMATCH", "1")

	session, err := b.Execute(context.Background(), "follow-up", ExecOptions{
		Cwd:             t.TempDir(),
		ResumeSessionID: "ses_existing",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}

	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("expected failed, got status=%q", result.Status)
	}
	if result.ResumeRejected {
		t.Fatal("cwd mismatch is a genuine failure, not a resume rejection")
	}
	if !strings.Contains(result.Error, "cwd does not match") {
		t.Fatalf("expected the load error surfaced, got %q", result.Error)
	}
}

// TestFreehandPromptAuthError surfaces FreeHand's -32000 credentials error
// verbatim so a task pinned to an unauthenticated machine shows the remedy
// instead of an empty output.
func TestFreehandPromptAuthError(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	t.Setenv("FREEHAND_AUTH_ERROR", "1")

	session, err := b.Execute(context.Background(), "test prompt", ExecOptions{
		Cwd: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}

	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("expected failed, got status=%q", result.Status)
	}
	if !strings.Contains(result.Error, "freehand login") {
		t.Fatalf("expected the login remedy in the error, got %q", result.Error)
	}
}

// TestFreehandPromptCancelled maps FreeHand's stopReason=cancelled to an
// aborted result.
func TestFreehandPromptCancelled(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	t.Setenv("FREEHAND_CANCELLED", "1")

	session, err := b.Execute(context.Background(), "test prompt", ExecOptions{
		Cwd: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}

	result := <-session.Result
	if result.Status != "aborted" {
		t.Fatalf("expected aborted, got status=%q error=%q", result.Status, result.Error)
	}
}

// TestFreehandTurnFailed maps FreeHand's -32603 (failed turn / usage limit)
// to a failed result.
func TestFreehandTurnFailed(t *testing.T) {
	bin := writeFakeFreehandScript(t, fakeFreehandACPScript())
	b := newFreehandTestBackend(t, bin)

	t.Setenv("FREEHAND_TURN_FAILED", "1")

	session, err := b.Execute(context.Background(), "test prompt", ExecOptions{
		Cwd: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	for range session.Messages {
	}

	result := <-session.Result
	if result.Status != "failed" {
		t.Fatalf("expected failed, got status=%q", result.Status)
	}
}

// TestFreehandCustomArgsBlockedArgs guards the launch contract: protocol and
// mode-switching flags are managed by Multica or belong to `freehand login`,
// and must be rejected by ValidateCustomArgs before they can reach argv.
func TestFreehandCustomArgsBlockedArgs(t *testing.T) {
	t.Parallel()
	blocked := [][]string{
		{"acp"},
		{"-p", "task"},
		{"--print=task"},
		{"-c"},
		{"--resume", "ses_1"},
		{"login"},
		{"web"},
		{"mcp"},
		{"--provider", "anthropic"},
		{"--model", "gpt-5"},
		{"--api-base", "http://localhost:8000/v1"},
		{"--api-key-env", "OPENAI_API_KEY"},
	}
	for _, args := range blocked {
		if err := ValidateCustomArgs("freehand", args); err == nil {
			t.Errorf("ValidateCustomArgs(freehand, %v) = nil, want blocked", args)
		}
	}
	if err := ValidateCustomArgs("freehand", []string{"--effort", "high"}); err != nil {
		t.Errorf("ValidateCustomArgs(freehand, [--effort high]) = %v, want allowed", err)
	}
}

// TestFreehandModelSelectionUnsupported pins the model-less contract:
// `freehand acp` exposes no model selector, so the UI must render the
// disabled picker and ListModels must return the empty catalog.
func TestFreehandModelSelectionUnsupported(t *testing.T) {
	t.Parallel()
	if ModelSelectionSupported("freehand") {
		t.Fatal("freehand must report model selection unsupported")
	}
	catalog, err := ListModels(context.Background(), "freehand", Command{})
	if err != nil {
		t.Fatalf("ListModels(freehand) error: %v", err)
	}
	if len(catalog.Models) != 0 {
		t.Fatalf("expected empty catalog, got %+v", catalog.Models)
	}
}
