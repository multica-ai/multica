package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeAntigravityWarmScript is a minimal `agy` fake: the `acp --add-dir <cwd>`
// invocation speaks the slice of ACP the warm transport drives (initialize →
// session/new|session/load → set_config_option → session/prompt). Each prompt
// reads the per-turn credentials from MULTICA_TASK_ENV_FILE and echoes them
// into the answer text. The prompt result's usage frame is per-turn (input
// 50 per turn, output 5 per turn) — NOT cumulative — so the tests can pin
// that each turn bills its own frame with no settle.
//
// Failure modes are armed through flag files inside ANTIGRAVITY_FLAGS_DIR
// (read on every request), because a parked process keeps executing the
// script it started with.
func fakeAntigravityWarmScript(spawnLog, turnFile, cwd string) string {
	return `#!/bin/sh
flags="${ANTIGRAVITY_FLAGS_DIR:-/nonexistent}"
if [ "$#" -eq 5 ] && [ "$1" = acp ] && [ "$2" = --add-dir ] && [ "$3" = "` + cwd + `" ] && [ "$4" = --log-file ] && [ -n "$5" ]; then
  log_file="$5"
else
  printf "invalid agy argv: $*\n" >&2
  exit 11
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
if [ -f "$flags/startup-log-error" ]; then
  printf 'E1214 12:00:00.000000 1000 log.go:1] agent executor error: stale startup error\n' >> "$log_file"
fi
turn=0
while IFS= read -r line; do
  if [ -n "$ANTIGRAVITY_REQUESTS_FILE" ]; then
    case "$line" in
      *'"method":"initialize"'*) printf 'initialize\n' >> "$ANTIGRAVITY_REQUESTS_FILE";;
      *'"method":"session/load"'*) printf 'session/load\n' >> "$ANTIGRAVITY_REQUESTS_FILE";;
      *'"method":"session/new"'*) printf 'session/new\n' >> "$ANTIGRAVITY_REQUESTS_FILE";;
      *'"method":"session/set_config_option"'*) printf 'set_config_option\n' >> "$ANTIGRAVITY_REQUESTS_FILE";;
      *'"method":"session/prompt"'*) printf 'session/prompt\n' >> "$ANTIGRAVITY_REQUESTS_FILE";;
    esac
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -f "$flags/load-fail" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"ACP session not found"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1"}}\n' "$id"
      fi
      ;;
    *'"method":"session/new"'*)
      if [ -f "$flags/no-model-option" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1","models":{"currentModelId":"gemini-4-neon"}}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1","models":{"currentModelId":"gemini-4-neon"},"configOptions":[{"id":"model","currentValue":"gemini-4-neon"}]}}\n' "$id"
      fi
      ;;
    *'"method":"session/set_config_option"'*)
      if [ -f "$flags/set-model-fail" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"model unavailable"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","currentValue":"gemini-4-neon[fast=true]"}]}}\n' "$id"
      fi
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '%s' "$turn" > "` + turnFile + `"
      tok=$(sed -n 's/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      tid=$(sed -n 's/.*"MULTICA_TASK_ID":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      static_tok="${MULTICA_TOKEN:-EMPTY}"
      static_task="${MULTICA_TASK_ID:-EMPTY}"
      if [ -f "$flags/prompt-fail" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"prompt failed"}}\n' "$id"
        continue
      fi
      if [ -f "$flags/stderr-transient" ]; then
        printf '⚠️ API call failed (attempt 1/3): HTTP 429\nError: transient rate limit\n' >&2
      fi
      if [ -f "$flags/stderr-terminal" ]; then
        printf '❌ API call failed after 3 retries: HTTP 429\nError: rate limit exceeded\n' >&2
      fi
      if [ -f "$flags/log-404" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-1","kind":"read","title":"read: issue.json","status":"pending","rawInput":{"path":"issue.json"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"ok"}}]}}}}\n'
        printf 'E1214 12:23:34.638000 66201 log.go:92] agent executor error: generating and executing: transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found.\n' >> "$log_file"
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\\n⚠ NOT_FOUND (code 404): Requested entity was not found.\\n"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":3613,"outputTokens":521}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/benign-log" ]; then
        printf 'I1214 12:23:35.000000 66201 acp.go:10] turn %s completed normally\n' "$turn" >> "$log_file"
      fi
      if [ -f "$flags/multiline-warning" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Investigation report:\\nLog entry ⚠ NOT_FOUND (code 404): Requested entity was not found. was a transient upstream blip.\\nAnalysis complete."}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":20}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/standalone-warning" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\\n⚠ NOT_FOUND (code 404): Requested entity was not found.\\n"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":10}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/tool-only-empty-text" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-2","kind":"read","title":"read: a.txt","status":"pending","rawInput":{"path":"a.txt"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-2","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}]}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":5}}}\n' "$id"
        continue
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s token=%s task=%s static=%s/%s"}}}}\n' "$turn" "$tok" "$tid" "$static_tok" "$static_task"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":%d,"outputTokens":%d}}}\n' "$id" $((50 * turn)) $((5 * turn))
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
}

func newAntigravityWarmTestEnv(t *testing.T) (dir, spawnLog string, pool *WarmSessionPool) {
	t.Helper()
	dir = t.TempDir()
	spawnLog = filepath.Join(dir, "spawns.log")
	flags := filepath.Join(dir, "flags")
	if err := os.MkdirAll(flags, 0o700); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(dir, "work")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeCLI, []byte(fakeAntigravityWarmScript(spawnLog, filepath.Join(dir, "turns.txt"), cwd)))
	pool = newCursorWarmTestPool(t)
	return dir, spawnLog, pool
}

func newAntigravityWarmBackend(t *testing.T, pool *WarmSessionPool, extraEnv map[string]string, taskID, token string) Backend {
	t.Helper()
	env := map[string]string{
		"MULTICA_TOKEN":        token,
		"MULTICA_TASK_ID":      taskID,
		"MULTICA_AGENT_ID":     "agent-1",
		"MULTICA_WORKSPACE_ID": "ws-1",
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	b, err := New("antigravity", Config{
		ExecutablePath: fakeAntigravityPath(t),
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         taskID,
		BuiltinRuntime: true,
		CLIVersion:     "1.5.5",
		WarmPool:       pool,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("New(antigravity): %v", err)
	}
	return b
}

var antigravityFakePath string

func fakeAntigravityPath(t *testing.T) string {
	t.Helper()
	if antigravityFakePath == "" {
		t.Fatal("antigravity fake CLI not staged for this test")
	}
	return antigravityFakePath
}

func runAntigravityWarmTurn(t *testing.T, b Backend, cwd, taskID, resumeID, briefHash, model string) Result {
	t.Helper()
	sess, err := b.Execute(context.Background(), "hello", ExecOptions{
		Cwd:               cwd,
		ResumeSessionID:   resumeID,
		WarmPoolBriefHash: briefHash,
		Model:             model,
		Timeout:           10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute(%s): %v", taskID, err)
	}
	for range sess.Messages {
	}
	return <-sess.Result
}

func TestAntigravityWarmPoolReuseAndTokenIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	flags := filepath.Join(dir, "flags")
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	runTurn := func(taskID, token, resumeID, briefHash, model string) Result {
		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, taskID, token)
		return runAntigravityWarmTurn(t, b, cwd, taskID, resumeID, briefHash, model)
	}

	// Turn 1 with a model: cold spawn, the model rides the session's
	// set_config_option, the per-turn usage frame bills in full.
	r1 := runTurn("task-1", "mat_t1", "", "brief-v1", "gemini-4-neon[fast=true]")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if !strings.Contains(r1.Output, "turn=1 token=mat_t1 task=task-1 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 1 output = %q (expected overlay delivery and stripped static env)", r1.Output)
	}
	if u := r1.Usage["gemini-4-neon[fast=true]"]; u.InputTokens != 50 || u.OutputTokens != 5 {
		t.Fatalf("Turn 1 usage = %+v, want input=50 output=5 keyed by the selected model", u)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// The idle overlay holds no live token while parked.
	pool.mu.Lock()
	parked := pool.entries[warmPoolKey{provider: "antigravity", sessionID: "ses-warm-1"}].proc.(*antigravityWarmProcess)
	envFilePath := parked.taskEnvFile
	pool.mu.Unlock()
	idleData, err := os.ReadFile(envFilePath)
	if err != nil {
		t.Fatalf("read idle task-env.json: %v", err)
	}
	if strings.Contains(string(idleData), "mat_t1") {
		t.Fatalf("idle task-env.json leaked Turn 1 token: %s", string(idleData))
	}

	// Turn 2: warm hit on the SAME process with Turn 2's fresh overlay token.
	// The per-turn frame bills in full again (100/10) — no cumulative settle
	// against Turn 1's frame. The model travels with the claim: keeping it
	// identical is what lets the fingerprint match.
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1", "brief-v1", "gemini-4-neon[fast=true]")
	if r2.Status != "completed" || r2.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	if !strings.Contains(r2.Output, "turn=2 token=mat_t2 task=task-2 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 2 output = %q (expected same process turn=2 with fresh token)", r2.Output)
	}
	if u := r2.Usage["gemini-4-neon[fast=true]"]; u.InputTokens != 100 || u.OutputTokens != 10 {
		t.Fatalf("Turn 2 usage = %+v, want this turn's own frame input=100 output=10", u)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 agy spawn across Turn 1 & 2, got %d", n)
	}

	// Turn 3: a different brief hash evicts the parked process and spawns a
	// fresh one; the turn counter restarts at 1.
	r3 := runTurn("task-3", "mat_t3", "ses-warm-1", "brief-v2", "")
	if r3.Status != "completed" {
		t.Fatalf("Turn 3 result = %+v", r3)
	}
	if !strings.Contains(r3.Output, "turn=1 token=mat_t3 task=task-3") {
		t.Fatalf("Turn 3 output = %q (expected a fresh process restarting at turn=1)", r3.Output)
	}
	if n := countFileLines(t, spawnLog); n != 2 {
		t.Fatalf("expected 2 agy spawns after the fingerprint change, got %d", n)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 3 = %d, want 1 (the new process)", pool.Len())
	}

	if !pool.Close() {
		t.Fatal("pool.Close() returned false")
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after Close = %d, want 0", pool.Len())
	}
}

func TestAntigravityWarmModelSelectionRunsOncePerProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	requests := filepath.Join(dir, "requests.log")
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	runTurn := func(taskID, token, resumeID string) Result {
		b := newAntigravityWarmBackend(t, pool, map[string]string{
			"ANTIGRAVITY_FLAGS_DIR":     flagsPath(t, dir),
			"ANTIGRAVITY_REQUESTS_FILE": requests,
		}, taskID, token)
		return runAntigravityWarmTurn(t, b, cwd, taskID, resumeID, "brief-v1", "gemini-4-neon[fast=true]")
	}

	r1 := runTurn("task-1", "mat_t1", "")
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1")
	if r1.Status != "completed" || r2.Status != "completed" {
		t.Fatalf("results = %+v / %+v, want both completed", r1, r2)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 spawn, got %d", n)
	}
	selections := 0
	data, err := os.ReadFile(requests)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "set_config_option" {
			selections++
		}
	}
	if selections != 1 {
		t.Fatalf("model selection ran %d times across two turns on one process, want 1", selections)
	}
}

func TestAntigravityWarmFailedTurnNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	flags := filepath.Join(dir, "flags")
	if err := os.WriteFile(filepath.Join(flags, "prompt-fail"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
	res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
	if res.Status != "failed" || !strings.Contains(res.Error, "prompt failed") {
		t.Fatalf("failed-turn result = %+v, want failed with the prompt error", res)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after a failed turn = %d, want 0 (a failed turn is never parked)", pool.Len())
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 spawn, got %d", n)
	}
}

func TestAntigravityWarmSessionLoadRejectedFallsBackCold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	flags := filepath.Join(dir, "flags")
	if err := os.WriteFile(filepath.Join(flags, "load-fail"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
	res := runAntigravityWarmTurn(t, b, cwd, "task-1", "ses-gone", "brief-v1", "")
	if res.Status != "failed" || !res.ResumeRejected || !strings.Contains(strings.ToLower(res.Error), "session not found") {
		t.Fatalf("rejected-resume result = %+v, want failed + ResumeRejected", res)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after a rejected resume = %d, want 0", pool.Len())
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 spawn, got %d", n)
	}
}

func TestAntigravityWarmModelOptionMissingFailsTheTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, _, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	flags := filepath.Join(dir, "flags")
	if err := os.WriteFile(filepath.Join(flags, "no-model-option"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
	res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "gemini-4-neon[fast=true]")
	if res.Status != "failed" || !strings.Contains(res.Error, "did not advertise the requested model option") {
		t.Fatalf("result = %+v, want failed with the missing model option", res)
	}
	// A fresh session without a prompt has no transcript: the id is withheld
	// so the daemon's cold retry opens a new session instead of resuming a
	// half-configured one.
	if res.SessionID != "" {
		t.Fatalf("session id = %q, want it withheld after a half-configured setup", res.SessionID)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() = %d, want 0", pool.Len())
	}
}

// TestAntigravityWarmEligible pins the warm gate: built-in agy 1.5.5+ claims
// (including steering-enabled managed runs) take the warm transport, while
// skill invocations and custom args stay on one-shot.
func TestAntigravityWarmEligible(t *testing.T) {
	base := Config{BuiltinRuntime: true, CLIVersion: "1.5.5"}
	if !antigravityWarmEligible(base, ExecOptions{Cwd: "/tmp/w"}) {
		t.Fatal("a built-in agy 1.5.5 plain claim is warm-eligible")
	}
	if !antigravityWarmEligible(base, ExecOptions{Cwd: "/tmp/w", ResumeSessionID: "ses-1", WarmPoolBriefHash: "h", Model: "gemini-4-neon", Timeout: time.Minute}) {
		t.Fatal("turn-scoped claim fields must not gate the warm path")
	}
	if !antigravityWarmEligible(base, ExecOptions{Cwd: "/tmp/w", EnableTaskSupplement: true, SupplementHookCommand: []string{"multica", AntigravityHookHelperArg}}) {
		t.Fatal("steering-enabled built-in agy 1.5.5 claim must be warm-eligible")
	}

	notEligible := []struct {
		name string
		cfg  Config
		opts ExecOptions
	}{
		{"custom profile", Config{BuiltinRuntime: false, CLIVersion: "1.5.5"}, ExecOptions{}},
		{"launch prefix", Config{BuiltinRuntime: true, CLIVersion: "1.5.5", LaunchPrefix: []string{"ccms", "start"}}, ExecOptions{}},
		{"older CLI", Config{BuiltinRuntime: true, CLIVersion: "1.5.4"}, ExecOptions{}},
		{"unknown version", Config{BuiltinRuntime: true, CLIVersion: ""}, ExecOptions{}},
		{"garbage version", Config{BuiltinRuntime: true, CLIVersion: "latest"}, ExecOptions{}},
		{"skill invocation", base, ExecOptions{SkillInvocation: &SkillInvocation{Prompt: "review this"}}},
		{"custom args", base, ExecOptions{CustomArgs: []string{"--flag"}}},
		{"extra args", base, ExecOptions{ExtraArgs: []string{"--flag"}}},
	}
	for _, tc := range notEligible {
		if antigravityWarmEligible(tc.cfg, tc.opts) {
			t.Errorf("%s: antigravityWarmEligible = true, want false (the claim stays on the one-shot path)", tc.name)
		}
	}
}

func TestAntigravityACPSelectModel(t *testing.T) {
	cases := []struct {
		name      string
		requested string
		response  string
		wantErr   string
	}{
		{
			name:      "split base and thought_level matches",
			requested: "gemini-4-hydrogen-low",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-4-hydrogen"},{"id":"thought_level","currentValue":"low"}]}`,
		},
		{
			name:      "claude split base and thought_level matches",
			requested: "claude-opus-5-5-high",
			response:  `{"configOptions":[{"id":"model","currentValue":"claude-opus-5-5"},{"id":"thought_level","currentValue":"high"}]}`,
		},
		{
			name:      "non-effort model exact match",
			requested: "gemini-pro-orchestrator",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-pro-orchestrator"}]}`,
		},
		{
			name:      "non-effort variant exact match",
			requested: "gemini-pro-orchestrator-neon",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-pro-orchestrator-neon"}]}`,
		},
		{
			name:      "wrong base model rejected",
			requested: "gemini-4-hydrogen-low",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-4-neon"},{"id":"thought_level","currentValue":"low"}]}`,
			wantErr:   `antigravity kept the session on "gemini-4-neon" (thought_level "low")`,
		},
		{
			name:      "wrong thought_level rejected",
			requested: "gemini-4-hydrogen-low",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-4-hydrogen"},{"id":"thought_level","currentValue":"high"}]}`,
			wantErr:   `antigravity kept the session on "gemini-4-hydrogen" (thought_level "high")`,
		},
		{
			name:      "missing thought_level for combined id rejected",
			requested: "gemini-4-hydrogen-low",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-4-hydrogen"}]}`,
			wantErr:   `antigravity kept the session on "gemini-4-hydrogen"`,
		},
		{
			name:      "wrong non-effort model rejected",
			requested: "gemini-pro-orchestrator-argon",
			response:  `{"configOptions":[{"id":"model","currentValue":"gemini-pro-orchestrator"}]}`,
			wantErr:   `antigravity kept the session on "gemini-pro-orchestrator"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqFn := func(_ context.Context, method string, params any) (json.RawMessage, error) {
				if method != "session/set_config_option" {
					t.Fatalf("method = %q, want session/set_config_option", method)
				}
				return json.RawMessage(tc.response), nil
			}
			_, err := antigravityACPSelectModel(context.Background(), reqFn, "ses-1", tc.requested, nil)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
			if strings.Contains(strings.ToLower(err.Error()), "opencode") {
				t.Fatalf("error leaked OpenCode wording: %q", err.Error())
			}
		})
	}
}

func TestAntigravityWarmSteeringReuseAndReceipt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	cwd := filepath.Join(dir, "work")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	spawnLog := filepath.Join(dir, "spawns.log")
	hookEnvFile := filepath.Join(dir, "hook-env.txt")
	emitDir := filepath.Join(dir, "emit")
	if err := os.MkdirAll(emitDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Fake agy acp: dumps the static hook relay URL/token at startup, accepts
	// split model+thought_level selection, waits per turn for the test to place
	// either an injected user_message_chunk line or a finish sentinel, then
	// emits clean agent_message_chunk output and end_turn.
	script := `#!/bin/sh
if [ "$1" != acp ]; then
  exit 11
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
printf '%s\n%s\n' "$MULTICA_ANTIGRAVITY_HOOK_URL" "$MULTICA_ANTIGRAVITY_HOOK_TOKEN" > '` + hookEnvFile + `'
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-steer","models":{"currentModelId":"gemini-4-neon-high"},"configOptions":[{"id":"model","currentValue":"gemini-4-neon"},{"id":"thought_level","currentValue":"high"}]}}\n' "$id"
      ;;
    *'"method":"session/set_config_option"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","currentValue":"gemini-4-hydrogen"},{"id":"thought_level","currentValue":"low"}]}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      while [ ! -f "` + emitDir + `/finish-$turn" ]; do
        if [ -f "` + emitDir + `/notify-$turn" ]; then
          cat "` + emitDir + `/notify-$turn"
          rm -f "` + emitDir + `/notify-$turn"
        fi
        sleep 0.02
      done
      if [ -f "` + emitDir + `/notify-$turn" ]; then
        cat "` + emitDir + `/notify-$turn"
        rm -f "` + emitDir + `/notify-$turn"
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-steer","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"clean-reply-turn-%s"}}}}\n' "$turn"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":40,"outputTokens":8}}}\n' "$id"
      ;;
  esac
done
`
	fakeCLI := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeCLI, []byte(script))
	pool := newCursorWarmTestPool(t)
	antigravityFakePath = fakeCLI
	t.Cleanup(func() { antigravityFakePath = "" })

	startTurn := func(taskID, token, resumeID string) *Session {
		t.Helper()
		b := newAntigravityWarmBackend(t, pool, nil, taskID, token)
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:                   cwd,
			ResumeSessionID:       resumeID,
			WarmPoolBriefHash:     "brief-v1",
			Model:                 "gemini-4-hydrogen-low",
			Timeout:               15 * time.Second,
			EnableTaskSupplement:  true,
			SupplementHookCommand: []string{"/usr/local/bin/multica", AntigravityHookHelperArg},
		})
		if err != nil {
			t.Fatalf("Execute(%s): %v", taskID, err)
		}
		if sess.Supplement == nil || sess.SupplementReady == nil {
			t.Fatalf("%s: warm session missing Supplement hooks", taskID)
		}
		return sess
	}

	readHookEnv := func() func(string) string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			data, _ := os.ReadFile(hookEnvFile)
			lines := strings.Fields(string(data))
			if len(lines) >= 2 {
				return func(k string) string {
					switch k {
					case antigravityHookURLEnv:
						return lines[0]
					case antigravityHookTokenEnv:
						return lines[1]
					}
					return ""
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("warm agy did not receive hook relay env vars")
		return nil
	}

	// --- Turn 1: cold spawn + split model + live steering receipt ---
	s1 := startTurn("task-1", "mat_t1", "")
	go func() {
		for range s1.Messages {
		}
	}()
	if !s1.SupplementReady() {
		t.Fatal("Turn 1 SupplementReady = false, want true")
	}
	hooksPath := filepath.Join(cwd, ".agents", "hooks.json")
	if _, err := os.Stat(hooksPath); err != nil {
		t.Fatalf("Turn 1 hooks.json missing: %v", err)
	}
	getenv := readHookEnv()

	done1 := make(chan error, 1)
	go func() { done1 <- s1.Supplement(context.Background(), "Steer turn 1") }()

	// Poll the real process-level loopback relay as agy's PreInvocation hook would.
	var injectedRaw string
	deadline := time.Now().Add(5 * time.Second)
	for injectedRaw == "" && time.Now().Before(deadline) {
		out := antigravityHookRelay(strings.NewReader(`{"conversationId":"ses-warm-steer"}`), getenv)
		var parsed struct {
			InjectSteps []struct {
				UserMessage string `json:"userMessage"`
			} `json:"injectSteps"`
		}
		if json.Unmarshal([]byte(out), &parsed) == nil && len(parsed.InjectSteps) == 1 {
			injectedRaw = parsed.InjectSteps[0].UserMessage
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(injectedRaw, "Steer turn 1") {
		t.Fatalf("Turn 1 hook reply = %q, want guidance", injectedRaw)
	}

	// Must NOT settle until agy emits the matching user_message_chunk.
	select {
	case err := <-done1:
		t.Fatalf("Turn 1 supplement settled before ACP user_message_chunk receipt: %v", err)
	case <-time.After(60 * time.Millisecond):
	}

	// A foreign session's user_message_chunk must NOT settle our turn's receipt.
	foreignFrame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "subagent-other",
			"update": map[string]any{
				"sessionUpdate": "user_message_chunk",
				"content":       map[string]any{"type": "text", "text": injectedRaw},
			},
		},
	})
	if err := os.WriteFile(filepath.Join(emitDir, "notify-1"), append(foreignFrame, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done1:
		t.Fatalf("foreign session user_message_chunk settled parent receipt: %v", err)
	case <-time.After(80 * time.Millisecond):
	}

	// Emit the real matching user_message_chunk receipt.
	receiptFrame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "ses-warm-steer",
			"update": map[string]any{
				"sessionUpdate": "user_message_chunk",
				"content":       map[string]any{"type": "text", "text": injectedRaw},
			},
		},
	})
	if err := os.WriteFile(filepath.Join(emitDir, "notify-1"), append(receiptFrame, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("Turn 1 supplement failed after receipt: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Turn 1 supplement did not settle after user_message_chunk receipt")
	}

	if err := os.WriteFile(filepath.Join(emitDir, "finish-1"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	r1 := <-s1.Result
	if r1.Status != "completed" || r1.SessionID != "ses-warm-steer" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if r1.Output != "clean-reply-turn-1" {
		t.Fatalf("Turn 1 output = %q (user_message_chunk must not pollute output)", r1.Output)
	}
	if u := r1.Usage["gemini-4-hydrogen-low"]; u.InputTokens != 40 || u.OutputTokens != 8 {
		t.Fatalf("Turn 1 usage = %+v, want billed under full requested id gemini-4-hydrogen-low", r1.Usage)
	}
	if _, err := os.Stat(hooksPath); !os.IsNotExist(err) {
		t.Fatalf("Turn 1 left .agents/hooks.json behind after parking: err=%v", err)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// Parked process relay answers "{}" cleanly.
	if idleReply := antigravityHookRelay(strings.NewReader(`{"conversationId":"ses-warm-steer"}`), getenv); idleReply != "{}" {
		t.Fatalf("parked hook relay reply = %q, want {}", idleReply)
	}

	// --- Turn 2: warm hit on SAME process + unconfirmed supplement settles Canceled ---
	s2 := startTurn("task-2", "mat_t2", "ses-warm-steer")
	go func() {
		for range s2.Messages {
		}
	}()
	if _, err := os.Stat(hooksPath); err != nil {
		t.Fatalf("Turn 2 hooks.json missing: %v", err)
	}
	done2 := make(chan error, 1)
	go func() { done2 <- s2.Supplement(context.Background(), "Unconfirmed steer turn 2") }()

	// Claim over HTTP hook, but do NOT emit user_message_chunk before finishing.
	claimedTurn2 := false
	deadline = time.Now().Add(5 * time.Second)
	for !claimedTurn2 && time.Now().Before(deadline) {
		out := antigravityHookRelay(strings.NewReader(`{"conversationId":"ses-warm-steer"}`), getenv)
		if strings.Contains(out, "Unconfirmed steer turn 2") {
			claimedTurn2 = true
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !claimedTurn2 {
		t.Fatal("Turn 2 hook never claimed pending supplement on warm process")
	}
	if err := os.WriteFile(filepath.Join(emitDir, "finish-2"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	r2 := <-s2.Result
	if r2.Status != "completed" || r2.Output != "clean-reply-turn-2" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	select {
	case err := <-done2:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unconfirmed Turn 2 supplement err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unconfirmed Turn 2 supplement did not settle on turn end")
	}
	if _, err := os.Stat(hooksPath); !os.IsNotExist(err) {
		t.Fatalf("Turn 2 left .agents/hooks.json behind: err=%v", err)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 agy spawn across Turn 1 & 2, got %d", n)
	}
}

func TestAntigravityWarmSteeringUnmanagedHooksAndFingerprint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	// Turn 1 without steering parks a process without hook relay.
	b1 := newAntigravityWarmBackend(t, pool, nil, "task-1", "mat_t1")
	r1 := runAntigravityWarmTurn(t, b1, cwd, "task-1", "", "brief-v1", "")
	if r1.Status != "completed" || countFileLines(t, spawnLog) != 1 {
		t.Fatalf("Turn 1 result=%+v spawns=%d", r1, countFileLines(t, spawnLog))
	}

	// Place an unmanaged .agents/hooks.json and enable steering on Turn 2:
	// fingerprint must evict Turn 1's process (different EnableTaskSupplement),
	// unmanaged hooks file must remain untouched, and Supplement must return
	// an actionable unavailable error instead of blocking.
	hooksPath := filepath.Join(cwd, ".agents", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		t.Fatal(err)
	}
	customContent := []byte(`{"user-hook":{"PreInvocation":[]}}` + "\n")
	if err := os.WriteFile(hooksPath, customContent, 0o600); err != nil {
		t.Fatal(err)
	}

	b2 := newAntigravityWarmBackend(t, pool, nil, "task-2", "mat_t2")
	sess, err := b2.Execute(context.Background(), "hello", ExecOptions{
		Cwd:                   cwd,
		ResumeSessionID:       "ses-warm-1",
		WarmPoolBriefHash:     "brief-v1",
		Timeout:               10 * time.Second,
		EnableTaskSupplement:  true,
		SupplementHookCommand: []string{"/usr/local/bin/multica", AntigravityHookHelperArg},
	})
	if err != nil {
		t.Fatalf("Turn 2 Execute: %v", err)
	}
	if sess.Supplement == nil {
		t.Fatal("Turn 2 expected fallback Supplement error function")
	}
	if supErr := sess.Supplement(context.Background(), "ignored"); supErr == nil || !strings.Contains(supErr.Error(), "agy hooks unavailable") {
		t.Fatalf("Turn 2 Supplement err = %v, want agy hooks unavailable", supErr)
	}
	for range sess.Messages {
	}
	r2 := <-sess.Result
	if r2.Status != "completed" {
		t.Fatalf("Turn 2 result = %+v, want completed", r2)
	}
	if n := countFileLines(t, spawnLog); n != 2 {
		t.Fatalf("switching EnableTaskSupplement false->true spawned %d processes, want 2", n)
	}
	gotHooks, err := os.ReadFile(hooksPath)
	if err != nil || string(gotHooks) != string(customContent) {
		t.Fatalf("unmanaged hooks.json modified: err=%v content=%q", err, string(gotHooks))
	}
}

func TestAntigravityWarmSteeringRelayStartFailureNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	origRelay := newAntigravityWarmHookRelay
	t.Cleanup(func() { newAntigravityWarmHookRelay = origRelay })

	failRelay := true
	newAntigravityWarmHookRelay = func(logger *slog.Logger) (*antigravityWarmHookRelay, error) {
		if failRelay {
			return nil, errors.New("simulated loopback bind failure")
		}
		return origRelay(logger)
	}

	// Turn 1: relay fails to bind -> turn still finishes, reports unavailable
	// steering, and MUST NOT park the degraded process.
	b1 := newAntigravityWarmBackend(t, pool, nil, "task-1", "mat_t1")
	s1, err := b1.Execute(context.Background(), "hello", ExecOptions{
		Cwd:                   cwd,
		WarmPoolBriefHash:     "brief-v1",
		Timeout:               10 * time.Second,
		EnableTaskSupplement:  true,
		SupplementHookCommand: []string{"/usr/local/bin/multica", AntigravityHookHelperArg},
	})
	if err != nil {
		t.Fatalf("Turn 1 Execute: %v", err)
	}
	if s1.Supplement == nil {
		t.Fatal("Turn 1 expected fallback Supplement error function")
	}
	if supErr := s1.Supplement(context.Background(), "steer-1"); supErr == nil || !strings.Contains(supErr.Error(), "simulated loopback bind failure") {
		t.Fatalf("Turn 1 Supplement err = %v, want simulated loopback bind failure", supErr)
	}
	for range s1.Messages {
	}
	r1 := <-s1.Result
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v, want completed with ses-warm-1", r1)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after degraded Turn 1 = %d, want 0 (process without hook relay must never park)", pool.Len())
	}

	// Turn 2: transient failure clears -> cold-starts a fresh healthy process
	// with a working hook relay and parks it.
	failRelay = false
	b2 := newAntigravityWarmBackend(t, pool, nil, "task-2", "mat_t2")
	s2, err := b2.Execute(context.Background(), "hello", ExecOptions{
		Cwd:                   cwd,
		ResumeSessionID:       r1.SessionID,
		WarmPoolBriefHash:     "brief-v1",
		Timeout:               10 * time.Second,
		EnableTaskSupplement:  true,
		SupplementHookCommand: []string{"/usr/local/bin/multica", AntigravityHookHelperArg},
	})
	if err != nil {
		t.Fatalf("Turn 2 Execute: %v", err)
	}
	if s2.SupplementReady == nil || !s2.SupplementReady() {
		t.Fatal("Turn 2 SupplementReady = false, want true on recovered process")
	}
	for range s2.Messages {
	}
	r2 := <-s2.Result
	if r2.Status != "completed" {
		t.Fatalf("Turn 2 result = %+v, want completed", r2)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after healthy Turn 2 = %d, want 1", pool.Len())
	}
	if n := countFileLines(t, spawnLog); n != 2 {
		t.Fatalf("expected 2 spawns (degraded Turn 1 evicted, healthy Turn 2 respawned), got %d", n)
	}
}

func TestAntigravityWarmSteeringSplitChunkReceipt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	supplements := &antigravitySupplementSession{
		ctx:            ctx,
		conversationID: "ses-split",
		active:         true,
	}
	p := &antigravityWarmProcess{
		sessionID:         "ses-split",
		bridgeSupplements: supplements,
	}

	done := make(chan error, 1)
	go func() { done <- supplements.supplement(ctx, "Split chunk steering") }()

	deadline := time.Now().Add(2 * time.Second)
	var injected string
	for injected == "" && time.Now().Before(deadline) {
		_, reply := supplements.prepareHook(antigravityHookRequest{ConversationID: "ses-split"})
		if steps, ok := reply["injectSteps"].([]map[string]string); ok && len(steps) == 1 {
			injected = steps[0]["userMessage"]
		}
		time.Sleep(5 * time.Millisecond)
	}
	if injected == "" {
		t.Fatal("supplement was never claimed by prepareHook")
	}

	// Split the 41-byte `[MULTICA-GUIDANCE nonce=<16hex>]` marker across two
	// consecutive user_message_chunk notifications to exercise tail stitching.
	const splitAt = 20
	chunk1, _ := json.Marshal(map[string]any{
		"sessionId": "ses-split",
		"update": map[string]any{
			"sessionUpdate": "user_message_chunk",
			"content":       map[string]any{"type": "text", "text": injected[:splitAt]},
		},
	})
	chunk2, _ := json.Marshal(map[string]any{
		"sessionId": "ses-split",
		"update": map[string]any{
			"sessionUpdate": "user_message_chunk",
			"content":       map[string]any{"type": "text", "text": injected[splitAt:]},
		},
	})

	p.observeSupplementReceipt(chunk1)
	select {
	case err := <-done:
		t.Fatalf("receipt settled prematurely on partial marker chunk: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	p.observeSupplementReceipt(chunk2)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("receipt failed after completing split marker: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("receipt did not settle after split user_message_chunk completed the marker")
	}
}

func flagsPath(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(dir, "flags")
}

func TestAntigravityWarmProviderErrorFromLogFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
	cwd := filepath.Join(dir, "work")
	flags := filepath.Join(dir, "flags")
	if err := os.WriteFile(filepath.Join(flags, "log-404"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	antigravityFakePath = filepath.Join(dir, "agy")
	t.Cleanup(func() { antigravityFakePath = "" })

	b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
	res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "gemini-4-neon[fast=true]")

	if res.Status != "failed" {
		t.Fatalf("Status = %q, want failed (result=%+v)", res.Status, res)
	}
	if !strings.Contains(res.Error, "agy provider error: ") ||
		!strings.Contains(res.Error, "transport error (NotFound, HTTP 404): Requested entity was not found.") {
		t.Fatalf("Error = %q, want agy provider error with 404 transport detail", res.Error)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() = %d, want 0 (failed turn must not park)", pool.Len())
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("spawns = %d, want 1", n)
	}
}

func TestAntigravityWarmLogFileOffsetAndFingerprintIsolation(t *testing.T) {
	t.Run("antigravityWarmArgs and fingerprint remain deterministic", func(t *testing.T) {
		args := antigravityWarmArgs("/tmp/ws-test")
		for _, a := range args {
			if strings.Contains(a, "log-file") {
				t.Fatalf("antigravityWarmArgs must not include --log-file: %v", args)
			}
		}
		opts := ExecOptions{Cwd: "/tmp/ws-test", Model: "gemini-4-neon", WarmPoolBriefHash: "brief-1"}
		env := map[string]string{"HOME": "/tmp/home"}
		fp1 := antigravityWarmFingerprint("/usr/local/bin/agy", opts, env)
		fp2 := antigravityWarmFingerprint("/usr/local/bin/agy", opts, env)
		if fp1 == "" || fp1 != fp2 {
			t.Fatalf("fingerprint unstable: %q vs %q", fp1, fp2)
		}
	})

	t.Run("antigravityProviderErrorSince respects offset, bounds, sanitization, and truncation", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "agy.log")

		initial := "E1214 12:00:00.000000 1 log.go:1] agent executor error: old turn error\n"
		if err := os.WriteFile(logPath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		off := antigravityLogFileSize(logPath)
		if off != int64(len(initial)) {
			t.Fatalf("initial offset = %d, want %d", off, len(initial))
		}
		if got := antigravityProviderErrorSince(logPath, off); got != "" {
			t.Fatalf("delta with no new bytes = %q, want empty", got)
		}

		// Appending only benign lines leaves the earlier error ignored.
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("I1214 12:01:00.000000 1 acp.go:2] ok\n"); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		if got := antigravityProviderErrorSince(logPath, off); got != "" {
			t.Fatalf("benign lines after old error = %q, want empty", got)
		}

		// Appending an error with ANSI, invalid UTF-8, and Authorization secret sanitizes it cleanly.
		off2 := antigravityLogFileSize(logPath)
		f, err = os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		secret := "ghp_" + "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn"
		line := append([]byte("E1214 12:02:00.000000 1 log.go:3] agent executor error: \x1b[31mBearer "+secret+" failed\x1b[0m "), 0xff)
		line = append(line, '\n')
		if _, err := f.Write(line); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		got := antigravityProviderErrorSince(logPath, off2)
		if got == "" || strings.Contains(got, secret) || strings.Contains(got, "\x1b[") {
			t.Fatalf("sanitized error unexpected: %q", got)
		}
		if !strings.Contains(got, "[REDACTED") || !strings.Contains(got, "failed") {
			t.Fatalf("expected sanitized Bearer detail, got %q", got)
		}

		// Delta larger than antigravityWarmLogReadLimit reads the tail so late errors are still found.
		bigLog := filepath.Join(dir, "big.log")
		padding := strings.Repeat("I1214 12:00:00 1 info.go:1] benign filler line\n", (antigravityWarmLogReadLimit/40)+100)
		tailErr := "E1214 12:03:00 1 log.go:9] agent executor error: tail overflow error\n"
		if err := os.WriteFile(bigLog, []byte(padding+tailErr), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := antigravityProviderErrorSince(bigLog, 0); got != "tail overflow error" {
			t.Fatalf("oversized delta error = %q, want %q", got, "tail overflow error")
		}

		// Missing, empty, and shrunken files are handled safely.
		if got := antigravityProviderErrorSince("", 0); got != "" {
			t.Fatalf("empty path = %q, want empty", got)
		}
		if got := antigravityProviderErrorSince(filepath.Join(dir, "missing.log"), 0); got != "" {
			t.Fatalf("missing path = %q, want empty", got)
		}
		if err := os.WriteFile(logPath, []byte("E1214 12:04:00 1 log.go:1] agent executor error: recreated error\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := antigravityProviderErrorSince(logPath, 999999); got != "recreated error" {
			t.Fatalf("shrunken log error = %q, want recreated error", got)
		}
	})

	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("multi-turn warm reuse reads log incrementally without cross-turn leakage", func(t *testing.T) {
		dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := filepath.Join(dir, "flags")
		if err := os.WriteFile(filepath.Join(flags, "startup-log-error"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "benign-log"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		// Turn 1: pre-existing startup log error before prompt offset must NOT fail Turn 1; process parks.
		b1 := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		r1 := runAntigravityWarmTurn(t, b1, cwd, "task-1", "", "brief-v1", "gemini-4-neon[fast=true]")
		if r1.Status != "completed" || pool.Len() != 1 {
			t.Fatalf("Turn 1 = %+v, pool.Len=%d, want completed and parked", r1, pool.Len())
		}

		// Turn 2: reuse the SAME parked process and append a new agent executor error.
		if err := os.WriteFile(filepath.Join(flags, "log-404"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		b2 := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-2", "mat_t2")
		r2 := runAntigravityWarmTurn(t, b2, cwd, "task-2", r1.SessionID, "brief-v1", "gemini-4-neon[fast=true]")
		if r2.Status != "failed" || !strings.Contains(r2.Error, "NOT_FOUND (code 404)") {
			t.Fatalf("Turn 2 = %+v, want failed with 404 log error", r2)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() after Turn 2 failure = %d, want 0", pool.Len())
		}
		if n := countFileLines(t, spawnLog); n != 1 {
			t.Fatalf("spawns = %d, want 1 (Turn 2 reused Turn 1 parked process)", n)
		}
	})
}

func TestAntigravityWarmSyntheticWarningFallbackAndNoFalsePositive(t *testing.T) {
	t.Run("antigravitySyntheticWarningError unit matrix", func(t *testing.T) {
		matches := []string{
			"⚠ NOT_FOUND (code 404): Requested entity was not found.",
			"\n  ⚠ NOT_FOUND (code 404): Requested entity was not found. \n",
			"⚠️ INTERNAL (code 500): upstream overloaded",
		}
		for _, in := range matches {
			if got := antigravitySyntheticWarningError(in); got == "" {
				t.Errorf("antigravitySyntheticWarningError(%q) = empty, want match", in)
			}
		}

		noMatch := []string{
			"",
			"   \n  ",
			"Investigation result:\n⚠ NOT_FOUND (code 404): Requested entity was not found.\nDone.",
			"⚠ NOT_FOUND (code 404): Requested entity was not found.\nAdditional note",
			"Quoted warning: ⚠ NOT_FOUND (code 404): Requested entity was not found.",
			"`⚠ NOT_FOUND (code 404): Requested entity was not found.`",
			"Normal answer without any warning.",
		}
		for _, in := range noMatch {
			if got := antigravitySyntheticWarningError(in); got != "" {
				t.Errorf("antigravitySyntheticWarningError(%q) = %q, want empty (no false positive)", in, got)
			}
		}
	})

	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("multiline reply mentioning warning stays completed and parks", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := filepath.Join(dir, "flags")
		if err := os.WriteFile(filepath.Join(flags, "multiline-warning"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "completed" {
			t.Fatalf("multiline reply Status = %q (err=%q), want completed", res.Status, res.Error)
		}
		if !strings.Contains(res.Output, "⚠ NOT_FOUND (code 404): Requested entity was not found.") {
			t.Fatalf("multiline reply Output = %q, want warning text preserved", res.Output)
		}
		if pool.Len() != 1 {
			t.Fatalf("pool.Len() = %d, want 1", pool.Len())
		}
	})

	t.Run("standalone warning without log entry promotes to failed and does not park", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := filepath.Join(dir, "flags")
		if err := os.WriteFile(filepath.Join(flags, "standalone-warning"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("standalone warning Status = %q, want failed", res.Status)
		}
		wantErr := "agy provider error: ⚠ NOT_FOUND (code 404): Requested entity was not found."
		if res.Error != wantErr {
			t.Fatalf("Error = %q, want %q", res.Error, wantErr)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})
}

func TestAntigravityWarmStderrProviderErrorAndTurnReset(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("transient turn-1 stderr warning does not poison turn-2 tool-only turn", func(t *testing.T) {
		dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := filepath.Join(dir, "flags")
		if err := os.WriteFile(filepath.Join(flags, "stderr-transient"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b1 := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		r1 := runAntigravityWarmTurn(t, b1, cwd, "task-1", "", "brief-v1", "")
		if r1.Status != "completed" || pool.Len() != 1 {
			t.Fatalf("Turn 1 = %+v, pool.Len=%d, want completed and parked", r1, pool.Len())
		}

		// Turn 2: same process, no stderr, tool call with empty text output.
		// Without p.providerErr.Reset(), Turn 1's transient warning + empty finalOutput would falsely fail Turn 2.
		_ = os.Remove(filepath.Join(flags, "stderr-transient"))
		if err := os.WriteFile(filepath.Join(flags, "tool-only-empty-text"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		b2 := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-2", "mat_t2")
		r2 := runAntigravityWarmTurn(t, b2, cwd, "task-2", r1.SessionID, "brief-v1", "")
		if r2.Status != "completed" {
			t.Fatalf("Turn 2 = %+v, want completed (Turn 1 stderr must not leak)", r2)
		}
		if n := countFileLines(t, spawnLog); n != 1 {
			t.Fatalf("spawns = %d, want 1", n)
		}
	})

	t.Run("terminal stderr provider error promotes to failed and closes process", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := filepath.Join(dir, "flags")
		if err := os.WriteFile(filepath.Join(flags, "stderr-terminal"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed (result=%+v)", res.Status, res)
		}
		if !strings.Contains(res.Error, "antigravity provider error:") || !strings.Contains(res.Error, "rate limit exceeded") {
			t.Fatalf("Error = %q, want antigravity provider error with rate limit detail", res.Error)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})
}
