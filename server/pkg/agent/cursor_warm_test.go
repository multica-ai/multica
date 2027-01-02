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
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeCursorWarmScript is a minimal `cursor-agent` fake: the `acp` subcommand
// speaks the slice of ACP the warm transport drives (initialize →
// session/new|session/load → set_model → session/prompt). Each prompt reads
// the per-turn credentials from MULTICA_TASK_ENV_FILE and echoes them into the
// answer text, so tests can assert the overlay plumbing: the static
// environment must carry no token at all (static=EMPTY). The prompt result's
// usage is session-cumulative (input 100 + 20 per prior turn), so the tests
// can pin the delta settle.
//
// Failure modes are armed through flag files inside CURSOR_FLAGS_DIR (read on
// every prompt), because a parked process keeps executing the script it
// started with: rewriting the file on disk cannot reach it.
func fakeCursorWarmScript(spawnLog, turnFile string) string {
	return `#!/bin/sh
flags="${CURSOR_FLAGS_DIR:-/nonexistent}"
if [ -n "$CURSOR_ARGS_FILE" ]; then
  for arg in "$@"; do
    printf '%s\n' "$arg" >> "$CURSOR_ARGS_FILE"
  done
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
turn=0
while IFS= read -r line; do
  if [ -n "$CURSOR_REQUESTS_FILE" ]; then
    case "$line" in
      *'"method":"initialize"'*) printf 'initialize\n' >> "$CURSOR_REQUESTS_FILE";;
      *'"method":"session/load"'*) printf 'session/load\n' >> "$CURSOR_REQUESTS_FILE";;
      *'"method":"session/new"'*) printf 'session/new\n' >> "$CURSOR_REQUESTS_FILE";;
      *'"method":"session/set_model"'*) printf 'session/set_model\n' >> "$CURSOR_REQUESTS_FILE";;
      *'"method":"session/prompt"'*) printf 'session/prompt\n' >> "$CURSOR_REQUESTS_FILE";;
    esac
  fi
  if [ -n "$CURSOR_PROMPTS_FILE" ]; then
    case "$line" in
      *'"method":"session/prompt"'*)
        # json.Marshal orders map keys alphabetically: text before type.
        printf '%s\n' "$line" | sed -n 's/.*"prompt":\[{"text":"\([^"]*\)","type":"text".*/\1/p' >> "$CURSOR_PROMPTS_FILE"
        ;;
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
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1","models":{"currentModelId":"composer-2.5"}}}\n' "$id"
      ;;
    *'"method":"session/set_model"'*)
      if [ -f "$flags/set-model-fail" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"model unavailable"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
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
      if [ -f "$flags/prompt-not-found" ]; then
        # The runtime echoed the requested id from session/load but the
        # session is gone by prompt time — the cold path's resume-rejection
        # shape, surfaced late.
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"ACP session not found"}}\n' "$id"
        continue
      fi
      if [ -f "$flags/stderr-transient" ]; then
        printf '⚠️ API call failed (attempt 1/3): HTTP 429\nError: transient warning\n' >&2
      fi
      if [ -f "$flags/stderr-terminal" ]; then
        printf '❌ API call failed after 3 retries: HTTP 429\nError: rate limit exceeded\n' >&2
      fi
      if [ -f "$flags/pretool-giveup" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"API call failed after 3 retries: HTTP 429"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-1","kind":"read","title":"read: a.txt","status":"pending","rawInput":{"path":"a.txt"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}]}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"post-tool summary"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":10}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/tool-only-empty-text" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-2","kind":"read","title":"read: b.txt","status":"pending","rawInput":{"path":"b.txt"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-2","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}]}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":120,"outputTokens":12}}}\n' "$id"
        continue
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s token=%s task=%s static=%s/%s"}}}}\n' "$turn" "$tok" "$tid" "$static_tok" "$static_task"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":%d,"outputTokens":%d,"cacheReadTokens":20,"cacheWriteTokens":5},"_meta":{"modelId":"composer-2.5"}}}\n' "$id" $((100 + 20 * (turn - 1))) $((10 + turn))
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
}

func newCursorWarmTestPool(t *testing.T) *WarmSessionPool {
	t.Helper()
	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })
	return pool
}

func newCursorWarmBackend(t *testing.T, fakeCLI string, pool *WarmSessionPool, extraEnv map[string]string, taskID, token string) Backend {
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
	b, err := New("cursor", Config{
		ExecutablePath: fakeCLI,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         taskID,
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env:            env,
	})
	if err != nil {
		t.Fatalf("New(cursor): %v", err)
	}
	return b
}

func runCursorWarmTurn(t *testing.T, b Backend, dir, taskID, resumeID, briefHash, model string) Result {
	t.Helper()
	sess, err := b.Execute(context.Background(), "hello", ExecOptions{
		Cwd:               dir,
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

func countFileLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

func TestCursorWarmPoolReuseAndTokenIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	flags := filepath.Join(dir, "flags")
	if err := os.MkdirAll(flags, 0o700); err != nil {
		t.Fatal(err)
	}

	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))

	pool := newCursorWarmTestPool(t)

	runTurn := func(taskID, token, resumeID, briefHash string) Result {
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, taskID, token)
		return runCursorWarmTurn(t, b, dir, taskID, resumeID, briefHash, "")
	}

	// Turn 1: cold spawn, gets parked. The prompt result's cumulative usage
	// (100/11) is billed in full — a fresh session has no prior baseline.
	r1 := runTurn("task-1", "mat_t1", "", "brief-v1")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if !strings.Contains(r1.Output, "turn=1 token=mat_t1 task=task-1 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 1 output = %q (expected overlay delivery and stripped static env)", r1.Output)
	}
	if u := r1.Usage["composer-2.5"]; u.InputTokens != 100 || u.OutputTokens != 11 {
		t.Fatalf("Turn 1 usage = %+v, want input=100 output=11 keyed by the billed model", u)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// Verify the idle overlay holds NO live token while parked.
	pool.mu.Lock()
	parked := pool.entries[warmPoolKey{provider: "cursor", sessionID: "ses-warm-1"}].proc.(*cursorWarmProcess)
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
	// The cumulative snapshot (120/12) settles as a delta against Turn 1's
	// (100/11): the daemon bills 20/1, not the whole session again.
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1", "brief-v1")
	if r2.Status != "completed" || r2.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	if !strings.Contains(r2.Output, "turn=2 token=mat_t2 task=task-2 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 2 output = %q (expected same process turn=2 with fresh token)", r2.Output)
	}
	if u := r2.Usage["composer-2.5"]; u.InputTokens != 20 || u.OutputTokens != 1 {
		t.Fatalf("Turn 2 usage = %+v, want input=20 output=1 (the cumulative snapshot must settle as a delta)", u)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 cursor spawn across Turn 1 & 2, got %d", n)
	}

	// Turn 3: changing the brief hash must evict the parked process and spawn
	// a fresh one; the turn counter restarts.
	r3 := runTurn("task-3", "mat_t3", "ses-warm-1", "brief-v2")
	if r3.Status != "completed" {
		t.Fatalf("Turn 3 result = %+v", r3)
	}
	if !strings.Contains(r3.Output, "turn=1 token=mat_t3 task=task-3") {
		t.Fatalf("Turn 3 output = %q (expected a fresh process restarting at turn=1)", r3.Output)
	}
	if n := countFileLines(t, spawnLog); n != 2 {
		t.Fatalf("expected 2 cursor spawns after the fingerprint change, got %d", n)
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

func TestCursorWarmFailedTurnNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	flags := filepath.Join(dir, "flags")
	if err := os.MkdirAll(flags, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flags, "prompt-fail"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))

	pool := newCursorWarmTestPool(t)

	b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-1", "mat_t1")
	res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", "")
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

func TestCursorWarmPromptTimeSessionNotFoundRetiresPointer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	flags := filepath.Join(dir, "flags")
	if err := os.MkdirAll(flags, 0o700); err != nil {
		t.Fatal(err)
	}

	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))

	pool := newCursorWarmTestPool(t)

	runTurn := func(taskID, token, resumeID string) Result {
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, taskID, token)
		return runCursorWarmTurn(t, b, dir, taskID, resumeID, "brief-v1", "")
	}

	r1 := runTurn("task-1", "mat_t1", "")
	if r1.Status != "completed" || pool.Len() != 1 {
		t.Fatalf("Turn 1 result = %+v, pool = %d; want a parked process", r1, pool.Len())
	}

	// Arm the not-found answer for the warm hit's prompt: the parked process
	// reads the flag file on every prompt, so the rewrite reaches it.
	if err := os.WriteFile(filepath.Join(flags, "prompt-not-found"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1")
	// The prompt was already sent, so no transport switch can save the turn
	// — the daemon's fresh-session retry (tools == 0) is the only route
	// left, and it fires only on ResumeRejected with no session id. Keeping
	// the dead pointer here is what made the failure permanent. The agent
	// layer must not retry either: the prompt was delivered once and the
	// rerun decision belongs to the daemon's tools gate.
	if !r2.ResumeRejected || r2.SessionID != "" {
		t.Fatalf("Turn 2 result = %+v, want ResumeRejected with an empty id so the daemon retries fresh", r2)
	}
	if r2.Status != "failed" || !strings.Contains(strings.ToLower(r2.Error), "session not found") {
		t.Fatalf("Turn 2 result = %+v, want failed with the resume rejection", r2)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after the rejection = %d, want 0 (the process closed)", pool.Len())
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("prompt-time rejection spawned %d processes, want 1 (no agent-layer replay of a delivered prompt)", n)
	}
}

// TestCursorWarmPoolHitAcrossPerTaskEnvPaths pins the per-task env exclusion
// in the warm fingerprint: the daemon rebuilds the child env for every run,
// and CURSOR_DATA_DIR is a per-task path by construction — the managed-mcp
// auth copy under the task env root. Hashed, it makes the pool miss every
// Cursor turn, and every follow-up message falls back to a cold session/load.
// The second turn must hit the parked process, and the overlay must still
// deliver the current run's volatile credentials while the static env stays
// stripped of them.
func TestCursorWarmPoolHitAcrossPerTaskEnvPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))

	pool := newCursorWarmTestPool(t)

	// Each run gets fresh per-task paths, exactly as the daemon's per-run
	// environment rebuild produces them.
	runTurn := func(taskID, token, cursorDataDir string) Result {
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_DATA_DIR": cursorDataDir,
		}, taskID, token)
		return runCursorWarmTurn(t, b, dir, taskID, "ses-warm-1", "brief-v1", "")
	}

	// Turn 1: cold spawn, parked under its session id.
	r1 := runTurn("task-1", "mat_t1", "/task-1/env/cursor-data")
	if r1.Status != "completed" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 spawn after Turn 1, got %d", n)
	}

	// Turn 2: the per-task path moved; the fingerprint must not notice. The
	// overlay hands the parked process the new run's credentials, while its
	// static env stays stripped of every volatile key.
	r2 := runTurn("task-2", "mat_t2", "/task-2/env/cursor-data")
	if r2.Status != "completed" || r2.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	if !strings.Contains(r2.Output, "turn=2 token=mat_t2 task=task-2") {
		t.Fatalf("Turn 2 output = %q (expected the parked process serving turn 2)", r2.Output)
	}
	if !strings.Contains(r2.Output, "static=EMPTY/EMPTY") {
		t.Fatalf("Turn 2 output = %q (static env must stay stripped of per-task paths)", r2.Output)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("per-task env paths leaked into the fingerprint: %d spawns across two turns", n)
	}
}

// TestCursorWarmResumeUnrecoverableFallsBackToFreshSession drives the resume
// routing over Cursor's real refusal frame (invalid_params, the id inside
// escaped quotes in a JSON data object):
//
//   - an id with no transport record falls through to the print resume after
//     the ACP refusal — the id may live in a print store the ACP load cannot
//     see (verified against the real CLI: such restores are real), and the
//     continuity check makes the CLI's silent rebuild disclosable by the
//     agent;
//   - an id recorded as ACP-owned is rebuilt for real, with the caller's
//     continuity notice, because its ACP refusal is final.
func TestCursorWarmResumeUnrecoverableFallsBackToFreshSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	coldFixture := `
if [ "$1" != acp ]; then
  args_line=$(printf '%s\n' "$@")
  printf -- '--CALL--\n' >> "$COLD_ARGS"
  printf '%s\n' "$args_line" >> "$COLD_ARGS"
  cat >> "$COLD_PROMPTS"
  printf '%s\n' '{"type":"system","subtype":"init","session_id":"ses-warm-1"}'
  printf '%s\n' '{"type":"result","subtype":"success","result":"restored history","session_id":"ses-warm-1"}'
  exit 0
fi
`

	t.Run("unknown id resumes via print after the refusal", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		turnFile := filepath.Join(dir, "turns.txt")
		coldArgs := filepath.Join(dir, "cold-args")
		coldPrompts := filepath.Join(dir, "cold-prompts")
		requests := filepath.Join(dir, "requests")
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "load-fail"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}

		fakeCursor := filepath.Join(dir, "cursor-agent")
		script := fakeCursorWarmScript(spawnLog, turnFile)
		script = strings.Replace(script,
			`"code":-32002,"message":"ACP session not found"`,
			`"code":-32602,"message":"Invalid params","data":{"message":"Session \\"ses-warm-1\\" not found"}`, 1)
		script = strings.Replace(script, "#!/bin/sh\n", "#!/bin/sh\n"+coldFixture, 1)
		writeTestExecutable(t, fakeCursor, []byte(script))

		pool := newCursorWarmTestPool(t)
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_FLAGS_DIR": flags, "CURSOR_REQUESTS_FILE": requests,
			"COLD_ARGS": coldArgs, "COLD_PROMPTS": coldPrompts,
		}, "task-1", "mat_t1")

		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:               dir,
			ResumeSessionID:   "ses-warm-1",
			WarmPoolBriefHash: "brief-v1",
			Timeout:           15 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result

		if res.Status != "completed" || res.SessionID != "ses-warm-1" {
			t.Fatalf("result = %+v, want the print resume completing on the recorded id", res)
		}
		rpcs, err := os.ReadFile(requests)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(rpcs), "session/load"); got != 1 {
			t.Fatalf("session/load ran %d times, want 1 (one ACP attempt, then the print route)", got)
		}
		if strings.Contains(string(rpcs), "session/prompt") {
			t.Fatal("the turn must move to print after the refusal, never prompt the refused ACP session")
		}
		args, err := os.ReadFile(coldArgs)
		if err != nil {
			t.Fatalf("no print resume attempt: %v", err)
		}
		if !strings.Contains(string(args), "--resume\nses-warm-1\n") {
			t.Fatalf("print resume must carry the recorded id: %s", args)
		}
		delivered, _ := os.ReadFile(coldPrompts)
		// The print prompt travels as raw stdin text: the check's newlines
		// stay real newlines.
		if got := strings.TrimSpace(string(delivered)); got != cursorResumeContinuityCheck+"\n\nhello" {
			t.Fatalf("print resume prompt = %q, want the continuity check in front of the original prompt", got)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0 (the refused process closed; print sessions do not park)", pool.Len())
		}
	})

	t.Run("an ACP-owned id is rebuilt with the caller's notice", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		turnFile := filepath.Join(dir, "turns.txt")
		prompts := filepath.Join(dir, "prompts")
		requests := filepath.Join(dir, "requests")
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}

		fakeCursor := filepath.Join(dir, "cursor-agent")
		script := fakeCursorWarmScript(spawnLog, turnFile)
		script = strings.Replace(script,
			`"code":-32002,"message":"ACP session not found"`,
			`"code":-32602,"message":"Invalid params","data":{"message":"Session \\"ses-warm-1\\" not found"}`, 1)
		writeTestExecutable(t, fakeCursor, []byte(script))

		pool := newCursorWarmTestPool(t)
		runTurn := func(taskID, token, resumeID string) Result {
			b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
				"CURSOR_FLAGS_DIR": flags, "CURSOR_REQUESTS_FILE": requests, "CURSOR_PROMPTS_FILE": prompts,
			}, taskID, token)
			return runCursorWarmTurn(t, b, dir, taskID, resumeID, "brief-v1", "")
		}

		// Warm-up turn records the id as ACP-owned (session/new succeeded).
		r1 := runTurn("task-1", "mat_t1", "")
		if r1.Status != "completed" {
			t.Fatalf("warm-up turn = %+v", r1)
		}
		if got := readCursorSessionTransport(dir, "ses-warm-1"); got != cursorTransportACP {
			t.Fatalf("transport record = %q, want %q after an ACP session/new", got, cursorTransportACP)
		}

		// The recorded id is now refused: the ACP verdict is final for an
		// ACP-owned id, so the chain rebuilds instead of attempting a print
		// resume that would silently start an empty session. Evict the
		// parked process first (simulating it dying between turns): a live
		// parked process would take the turn directly without a load.
		pool.Evict("cursor", "ses-warm-1")
		if err := os.WriteFile(filepath.Join(flags, "load-fail"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		b2 := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_FLAGS_DIR": flags, "CURSOR_REQUESTS_FILE": requests, "CURSOR_PROMPTS_FILE": prompts,
		}, "task-2", "mat_t2")
		sess, err := b2.Execute(context.Background(), "hello", ExecOptions{
			Cwd:                    dir,
			ResumeSessionID:        "ses-warm-1",
			WarmPoolBriefHash:      "brief-v1",
			Timeout:                15 * time.Second,
			ResumeContinuityNotice: "[continuity notice]",
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result

		if res.Status != "completed" || res.SessionID != "ses-warm-1" {
			t.Fatalf("result = %+v, want the rebuild completing on the fresh session", res)
		}
		delivered, err := os.ReadFile(prompts)
		if err != nil {
			t.Fatal(err)
		}
		// Two prompts in the file: the warm-up turn's bare "hello" and the
		// rebuild's — the latter carries the caller's notice with its
		// newlines JSON-escaped. The refused attempt never prompted.
		lines := strings.Split(strings.TrimSpace(string(delivered)), "\n")
		if len(lines) != 2 {
			t.Fatalf("prompts delivered = %q, want the warm-up turn and the rebuild", delivered)
		}
		if lines[0] != "hello" {
			t.Fatalf("warm-up prompt = %q, want the bare prompt", lines[0])
		}
		if !strings.HasPrefix(lines[1], "[continuity notice]") || !strings.HasSuffix(lines[1], "hello") {
			t.Fatalf("rebuilt prompt = %q, want the caller's continuity notice in front of the original prompt", lines[1])
		}
		if n := countFileLines(t, spawnLog); n != 3 {
			t.Fatalf("spawned %d processes, want 3 (the warm-up, the refused attempt, and the rebuild's fresh process)", n)
		}
		if pool.Len() != 1 {
			t.Fatalf("pool.Len() = %d, want 1 (the rebuilt session parks for later turns)", pool.Len())
		}
	})
}

func TestCursorWarmSetModelRunsOncePerProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requests := filepath.Join(dir, "requests.log")

	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))

	pool := newCursorWarmTestPool(t)

	runTurn := func(taskID, token, resumeID string) Result {
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_REQUESTS_FILE": requests}, taskID, token)
		return runCursorWarmTurn(t, b, dir, taskID, resumeID, "brief-v1", "composer-2.5[fast=true]")
	}

	r1 := runTurn("task-1", "mat_t1", "")
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1")
	if r1.Status != "completed" || r2.Status != "completed" {
		t.Fatalf("results = %+v / %+v, want both completed", r1, r2)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("expected 1 spawn, got %d", n)
	}
	setModelCalls := 0
	data, err := os.ReadFile(requests)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "session/set_model" {
			setModelCalls++
		}
	}
	if setModelCalls != 1 {
		t.Fatalf("session/set_model ran %d times across two turns on one process, want 1", setModelCalls)
	}
	// Usage keys off the billed model the prompt result reported, and the
	// second turn bills only its own delta.
	if u := r2.Usage["composer-2.5"]; u.InputTokens != 20 {
		t.Fatalf("Turn 2 usage = %+v, want the delta keyed by the billed model", u)
	}
}

// TestCursorWarmEligible pins the warm gate: per-task claims the ACP launch
// cannot carry stay on the one-shot path; turn-scoped claim fields (timeout,
// resume pointer, brief hash, thinking level, model) never gate it.
func TestCursorWarmEligible(t *testing.T) {
	plain := []ExecOptions{
		{},
		{Cwd: "/tmp/w", ResumeSessionID: "ses-1", WarmPoolBriefHash: "h", ThinkingLevel: "high", Model: "composer-2.5", Timeout: time.Minute},
	}
	for _, opts := range plain {
		if !cursorWarmEligible(opts) {
			t.Errorf("cursorWarmEligible(%+v) = false, want true", opts)
		}
	}
	perTask := []struct {
		name string
		opts ExecOptions
	}{
		{"skill invocation", ExecOptions{SkillInvocation: &SkillInvocation{Prompt: "review this"}}},
		{"steering supplement", ExecOptions{EnableTaskSupplement: true}},
		{"custom args", ExecOptions{CustomArgs: []string{"--flag"}}},
		{"extra args", ExecOptions{ExtraArgs: []string{"--flag"}}},
	}
	for _, tc := range perTask {
		if cursorWarmEligible(tc.opts) {
			t.Errorf("%s: cursorWarmEligible = true, want false (the claim stays on the one-shot path)", tc.name)
		}
	}
}

func TestCursorWarmProviderErrorPromotionAndTurnReset(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("terminal stderr provider error promotes to failed and does not park", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		turnFile := filepath.Join(dir, "turns.txt")
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "stderr-terminal"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))
		pool := newCursorWarmTestPool(t)

		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed (result=%+v)", res.Status, res)
		}
		if !strings.Contains(res.Error, "cursor provider error:") || !strings.Contains(res.Error, "rate limit exceeded") {
			t.Fatalf("Error = %q, want cursor provider error with rate limit detail", res.Error)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("pre-tool synthetic retry exhaustion fails via full transcript", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		turnFile := filepath.Join(dir, "turns.txt")
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "pretool-giveup"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))
		pool := newCursorWarmTestPool(t)

		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed (result=%+v)", res.Status, res)
		}
		if !strings.Contains(res.Error, "API call failed after 3 retries") {
			t.Fatalf("Error = %q, want retry exhaustion text", res.Error)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("transient turn-1 stderr warning does not poison turn-2 tool-only turn", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		turnFile := filepath.Join(dir, "turns.txt")
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "stderr-transient"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, turnFile)))
		pool := newCursorWarmTestPool(t)

		b1 := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-1", "mat_t1")
		r1 := runCursorWarmTurn(t, b1, dir, "task-1", "", "brief-v1", "")
		if r1.Status != "completed" || pool.Len() != 1 {
			t.Fatalf("Turn 1 = %+v, pool.Len=%d, want completed and parked", r1, pool.Len())
		}

		_ = os.Remove(filepath.Join(flags, "stderr-transient"))
		if err := os.WriteFile(filepath.Join(flags, "tool-only-empty-text"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		b2 := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-2", "mat_t2")
		r2 := runCursorWarmTurn(t, b2, dir, "task-2", r1.SessionID, "brief-v1", "")
		if r2.Status != "completed" {
			t.Fatalf("Turn 2 = %+v, want completed (Turn 1 stderr must not leak)", r2)
		}
		if n := countFileLines(t, spawnLog); n != 1 {
			t.Fatalf("spawns = %d, want 1", n)
		}
	})
}

// The CLI's flat model aliases and print-mode sessions are not ACP IDs.
// Exercise the public backend boundary so a transport switch cannot change
// the requested model, discard history, or send the prompt twice.
// FIXME(test-integration): exercises Cursor warm/print model and resume transport compatibility against a fake cursor-agent subprocess and temp files.
func TestCursorWarmTransportCompatibility(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	for _, tc := range []struct {
		name, model, resume, mode string
		wantCold, wantSuccess     bool
	}{
		{"direct print", "auto", "", "direct", true, true},
		{"auto alias", "auto", "", "", true, true},
		{"flat reasoning alias", "deepseek-v41-flash-1017-medium", "", "", true, true},
		{"unsupported model", "unsupported", "", "", true, false},
		{"exact ACP model", "auto-smart[optimize_for=balanced]", "", "", false, true},
		{"provider default", "", "", "", false, true},
		// An ACP-refused resume of an id with no transport record falls
		// through to the print resume (the id may live in a print store from
		// before the record existed — verified against the real
		// CLI). Both inputs below land there, carrying the continuity check
		// and the recorded id.
		{"refused unknown id resumes via print", "auto", "print-session", "missing", true, true},
		{"refused dead id resumes via print with the check", "auto", "gone-session", "missing", true, true},
		{"ACP session model mismatch", "auto", "ses-warm-1", "", false, false},
		{"resume auth failure", "auto", "ses-warm-1", "auth", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			requests := filepath.Join(dir, "requests")
			coldArgs := filepath.Join(dir, "cold-args")
			coldPrompts := filepath.Join(dir, "cold-prompts")
			fake := filepath.Join(dir, "cursor-agent")
			script := fakeCursorWarmScript(filepath.Join(dir, "spawns"), filepath.Join(dir, "turns"))
			catalog := `"models":{"currentModelId":"auto-smart[optimize_for=balanced]","availableModels":[{"modelId":"auto-smart[optimize_for=balanced]","name":"Auto Balance"},{"modelId":"deepseek-v41-flash-1017[reasoning_effort=high]","name":"DeepSeek High"}]}`
			script = strings.ReplaceAll(script, `"models":{"currentModelId":"composer-2.5"}`, catalog)
			script = strings.ReplaceAll(script, `"result":{"sessionId":"ses-warm-1"}`, `"result":{"sessionId":"ses-warm-1",`+catalog+`}`)
			script = strings.Replace(script, `if [ -f "$flags/set-model-fail" ]; then`, `if [ "$TEST_MODEL" != 'auto-smart[optimize_for=balanced]' ]; then`, 1)
			script = strings.Replace(script, `"code":-32603,"message":"model unavailable"`, `"code":-32602,"message":"Invalid params","data":{"message":"Invalid model value"}`, 1)
			if tc.mode != "" && tc.mode != "direct" {
				message := `Session print-session not found`
				if tc.mode == "auth" {
					message = "Authentication required"
				}
				script = strings.Replace(script, `if [ -f "$flags/load-fail" ]; then`, `if true; then`, 1)
				script = strings.Replace(script, `"code":-32002,"message":"ACP session not found"`, `"code":-32602,"message":"Invalid params","data":{"message":"`+message+`"}`, 1)
			}
			cold := `
if [ "$1" != acp ]; then
  printf '%s\n' "$@" > "$COLD_ARGS"
  cat >> "$COLD_PROMPTS"
  # The real CLI accepts ANY --resume id and completes, so a
  # routed print resume succeeds here regardless of the id; only the bogus
  # model fails.
  if [ "$TEST_MODEL" = unsupported ]; then
    printf '%s\n' '{"type":"result","is_error":true,"error":"requested model unavailable"}'
    exit 1
  fi
  printf '%s\n' '{"type":"system","subtype":"init","session_id":"print-session"}'
  printf '%s\n' '{"type":"result","subtype":"success","result":"preserved history","session_id":"print-session"}'
  exit 0
fi
`
			script = strings.Replace(script, "#!/bin/sh\n", "#!/bin/sh\n"+cold, 1)
			writeTestExecutable(t, fake, []byte(script))
			pool := newCursorWarmTestPool(t)
			if tc.mode == "direct" {
				pool = nil
			}
			b := newCursorWarmBackend(t, fake, pool, map[string]string{
				"CURSOR_REQUESTS_FILE": requests, "COLD_ARGS": coldArgs, "COLD_PROMPTS": coldPrompts,
				"TEST_MODEL": tc.model, "TEST_RESUME": tc.resume,
			}, "task-1", "mat_t1")
			session, err := b.Execute(context.Background(), "hello", ExecOptions{
				Cwd: dir, ResumeSessionID: tc.resume, WarmPoolBriefHash: "brief", Model: tc.model, Timeout: 10 * time.Second,
				ResumeContinuityNotice: "[continuity notice]",
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			res := <-session.Result
			if got := res.Status == "completed"; got != tc.wantSuccess {
				t.Fatalf("result = %+v, want success=%v", res, tc.wantSuccess)
			}
			args, err := os.ReadFile(coldArgs)
			if got := err == nil; got != tc.wantCold {
				t.Fatalf("cold=%v, want %v; result=%+v", got, tc.wantCold, res)
			}
			if tc.wantCold {
				if session.ToolActivity == nil || session.InterruptBackgroundTools == nil || session.TerminalObserved == nil {
					t.Fatalf("print transport lost lifecycle callbacks: activity=%v interrupt=%v terminal=%v", session.ToolActivity != nil, session.InterruptBackgroundTools != nil, session.TerminalObserved != nil)
				}
				if !session.TerminalObserved() {
					t.Fatal("print result must retain terminal protection")
				}
				if active, _ := session.ToolActivity(); active != 0 {
					t.Fatalf("completed print fixture has %d active tools", active)
				}
				if session.InterruptBackgroundTools() {
					t.Fatal("completed print fixture has no tools to interrupt")
				}
				if tc.model != "" && !strings.Contains(string(args), "--model\n"+tc.model+"\n") {
					t.Fatalf("model changed: %s", args)
				}
				// A print attempt carries a resume id exactly when it IS a
				// resume (the routed print-store restore, or the unknown-id
				// attempt after the ACP refusal). It never carries one as a
				// "restore of a rebuilt conversation" — those have no resume
				// id to carry.
				hasResumeArg := strings.Contains(string(args), "--resume")
				if tc.resume != "" && tc.mode == "" {
					t.Fatalf("a load-compatible resume must stay on the ACP transport, not print: %+v", res)
				}
				if tc.resume == "" && hasResumeArg {
					t.Fatalf("a new conversation must not carry a resume id: %s", args)
				}
				if tc.resume != "" && !hasResumeArg {
					t.Fatalf("the routed print resume must carry the recorded id: %s", args)
				}
				prompt, _ := os.ReadFile(coldPrompts)
				wantPrompt := "hello"
				if tc.resume != "" {
					// The print resume carries the continuity check: the CLI
					// reports the same id whether the history returned or was
					// silently rebuilt, so the agent owns the disclosure.
					wantPrompt = cursorResumeContinuityCheck + "\n\nhello"
				}
				if string(prompt) != wantPrompt {
					t.Fatalf("prompt deliveries = %q, want %q", prompt, wantPrompt)
				}
				rpcs, _ := os.ReadFile(requests)
				if strings.Contains(string(rpcs), "session/prompt") {
					t.Fatalf("prompt already sent to ACP: %s", rpcs)
				}
				if pool != nil && pool.Len() != 0 {
					t.Fatal("incompatible ACP process parked")
				}
			}
			if tc.resume != "" && !tc.wantSuccess && (res.SessionID != tc.resume || res.ResumeRejected) {
				t.Fatalf("failed resume must preserve the pointer without a fresh retry: %+v", res)
			}
		})
	}
}

func fakeCursorParameterizedWarmScript(spawnLog string) string {
	return `#!/bin/sh
if [ "$1" != "acp" ]; then
  if [ -n "$COLD_ARGS" ]; then
    printf '%s\n' "$@" > "$COLD_ARGS"
  fi
  cat >/dev/null
  printf '%s\n' '{"type":"system","subtype":"init","session_id":"print-param-1"}'
  printf '%s\n' '{"type":"result","subtype":"success","result":"cold print fallback","session_id":"print-param-1"}'
  exit 0
fi

flags="${CURSOR_FLAGS_DIR:-/nonexistent}"
printf '%s\n' "$$" >> '` + spawnLog + `'

cur_model="grok-4.7"
cur_context="256k"
cur_reasoning_effort="high"
cur_reasoning="high"
cur_effort="high"
cur_thinking="true"
cur_fast="true"

model_options='[{"value":"default","name":"Auto"},{"value":"gpt-6.3-astra","name":"GPT-6.3 Astra"},{"value":"claude-opus-5","name":"Claude Opus 5"},{"value":"grok-4.7","name":"Grok 4.7"}]'

emit_config_options() {
  mode_opt='{"id":"mode","name":"Mode","category":"mode","type":"select","currentValue":"agent","options":[{"value":"agent","name":"Agent"}]}'
  if [ -f "$flags/omit-model-current" ] && [ "$1" = "after-set" ]; then
    model_opt='{"id":"model","name":"Model","category":"model","type":"select","options":'"$model_options"'}'
  else
    model_opt='{"id":"model","name":"Model","category":"model","type":"select","currentValue":"'"$cur_model"'","options":'"$model_options"'}'
  fi
  case "$cur_model" in
    gpt-6.3-astra)
      printf '[%s,%s,{"id":"context","category":"model_config","currentValue":"%s","options":[{"value":"272k"},{"value":"1m"}]},{"id":"reasoning","category":"thought_level","currentValue":"%s","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"},{"value":"max"}]},{"id":"fast","category":"model_config","currentValue":"%s","options":[{"value":"false"},{"value":"true"}]}]' \
        "$mode_opt" "$model_opt" "$cur_context" "$cur_reasoning" "$cur_fast"
      ;;
    claude-opus-5)
      printf '[%s,%s,{"id":"thinking","category":"thought_level","currentValue":"%s","options":[{"value":"false"},{"value":"true"}]},{"id":"context","category":"model_config","currentValue":"%s","options":[{"value":"300k"},{"value":"1m"}]},{"id":"effort","category":"thought_level","currentValue":"%s","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"},{"value":"max"}]},{"id":"fast","category":"model_config","currentValue":"%s","options":[{"value":"false"},{"value":"true"}]}]' \
        "$mode_opt" "$model_opt" "$cur_thinking" "$cur_context" "$cur_effort" "$cur_fast"
      ;;
    grok-4.7)
      printf '[%s,%s,{"id":"context","category":"model_config","currentValue":"%s","options":[{"value":"256k"},{"value":"500k"}]},{"id":"reasoning_effort","category":"thought_level","currentValue":"%s","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"}]},{"id":"fast","category":"model_config","currentValue":"%s","options":[{"value":"false"},{"value":"true"}]}]' \
        "$mode_opt" "$model_opt" "$cur_context" "$cur_reasoning_effort" "$cur_fast"
      ;;
    *)
      printf '[%s,%s]' "$mode_opt" "$model_opt"
      ;;
  esac
}

while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      case "$line" in
        *'"parameterizedModelPicker":true'*)
          if [ -n "$CURSOR_REQUESTS_FILE" ]; then
            printf 'initialize:parameterized\n' >> "$CURSOR_REQUESTS_FILE"
          fi
          ;;
        *)
          printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"missing parameterizedModelPicker"}}\n' "$id"
          continue
          ;;
      esac
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      [ -n "$CURSOR_REQUESTS_FILE" ] && printf 'session/new\n' >> "$CURSOR_REQUESTS_FILE"
      opts_json=$(emit_config_options)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-param-1","models":{"currentModelId":"%s"},"configOptions":%s}}\n' "$id" "$cur_model" "$opts_json"
      ;;
    *'"method":"session/load"'*)
      [ -n "$CURSOR_REQUESTS_FILE" ] && printf 'session/load\n' >> "$CURSOR_REQUESTS_FILE"
      opts_json=$(emit_config_options)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-param-1","models":{"currentModelId":"%s"},"configOptions":%s}}\n' "$id" "$cur_model" "$opts_json"
      ;;
    *'"method":"session/set_config_option"'*)
      cid=$(printf '%s' "$line" | sed -n 's/.*"configId":"\([^"]*\)".*/\1/p')
      val=$(printf '%s' "$line" | sed -n 's/.*"value":"\([^"]*\)".*/\1/p')
      [ -n "$CURSOR_REQUESTS_FILE" ] && printf 'set_config_option:%s=%s\n' "$cid" "$val" >> "$CURSOR_REQUESTS_FILE"
      case "$cid" in
        model)
          cur_model="$val"
          case "$val" in
            gpt-6.3-astra) cur_context="272k"; cur_reasoning="high"; cur_fast="false" ;;
            claude-opus-5) cur_thinking="true"; cur_context="300k"; cur_effort="high"; cur_fast="false" ;;
            grok-4.7) cur_context="256k"; cur_reasoning_effort="high"; cur_fast="true" ;;
          esac
          ;;
        reasoning)
          if [ ! -f "$flags/reject-reasoning" ]; then
            cur_reasoning="$val"
          fi
          ;;
        reasoning_effort) cur_reasoning_effort="$val" ;;
        effort) cur_effort="$val" ;;
        thinking) cur_thinking="$val" ;;
        fast)
          cur_fast="$val"
          if [ -f "$flags/fast-reverts-reasoning" ]; then
            cur_reasoning="high"
          fi
          ;;
        context) cur_context="$val" ;;
      esac
      opts_json=$(emit_config_options after-set)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s}}\n' "$id" "$opts_json"
      ;;
    *'"method":"session/prompt"'*)
      [ -n "$CURSOR_REQUESTS_FILE" ] && printf 'session/prompt\n' >> "$CURSOR_REQUESTS_FILE"
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-param-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"model=%s reasoning=%s effort=%s reasoning_effort=%s thinking=%s fast=%s"}}}}\n' \
        "$cur_model" "$cur_reasoning" "$cur_effort" "$cur_reasoning_effort" "$cur_thinking" "$cur_fast"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":10},"_meta":{"modelId":"%s"}}}\n' "$id" "$cur_model"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
}

// FIXME(test-integration): exercises warm Cursor parameterized ACP model and reasoning selection against a fake cursor-agent subprocess and temp files.
func TestCursorWarmParameterizedModelAndReasoning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("fresh gpt-6.3-astra-low uses parameterized ACP and reuses warm process", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		requests := filepath.Join(dir, "requests.log")
		coldArgs := filepath.Join(dir, "cold-args")
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

		pool := newCursorWarmTestPool(t)
		runTurn := func(taskID, resumeID string) Result {
			b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
				"CURSOR_REQUESTS_FILE": requests,
				"COLD_ARGS":            coldArgs,
			}, taskID, "mat_t1")
			return runCursorWarmTurn(t, b, dir, taskID, resumeID, "brief-v1", "gpt-6.3-astra-low")
		}

		r1 := runTurn("task-1", "")
		if r1.Status != "completed" || r1.SessionID != "ses-param-1" {
			t.Fatalf("Turn 1 = %+v, want completed on ACP", r1)
		}
		if !strings.Contains(r1.Output, "model=gpt-6.3-astra reasoning=low") || !strings.Contains(r1.Output, "fast=false") {
			t.Fatalf("Turn 1 output = %q, want gpt-6.3-astra with reasoning=low and fast=false", r1.Output)
		}
		if _, err := os.Stat(coldArgs); err == nil {
			t.Fatal("fresh gpt-6.3-astra-low fell back to print instead of using parameterized ACP")
		}
		if pool.Len() != 1 {
			t.Fatalf("pool.Len() = %d, want 1", pool.Len())
		}

		r2 := runTurn("task-2", r1.SessionID)
		if r2.Status != "completed" || r2.SessionID != "ses-param-1" {
			t.Fatalf("Turn 2 = %+v, want warm reuse", r2)
		}
		if n := countFileLines(t, spawnLog); n != 1 {
			t.Fatalf("spawns = %d, want 1 across warm turns", n)
		}
		reqData, err := os.ReadFile(requests)
		if err != nil {
			t.Fatal(err)
		}
		reqStr := string(reqData)
		wantReqs := "initialize:parameterized\nsession/new\nset_config_option:model=gpt-6.3-astra\nset_config_option:reasoning=low\nsession/prompt\nsession/prompt\n"
		if reqStr != wantReqs {
			t.Fatalf("requests = %q, want %q", reqStr, wantReqs)
		}
	})

	t.Run("resumed ACP session switches to gpt-6.3-astra-low", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		requests := filepath.Join(dir, "requests.log")
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

		pool := newCursorWarmTestPool(t)
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_REQUESTS_FILE": requests,
		}, "task-1", "mat_t1")
		res := runCursorWarmTurn(t, b, dir, "task-1", "ses-param-1", "brief-v1", "gpt-6.3-astra-low")
		if res.Status != "completed" {
			t.Fatalf("resumed ACP session failed: %+v", res)
		}
		if !strings.Contains(res.Output, "model=gpt-6.3-astra reasoning=low") {
			t.Fatalf("output = %q, want model=gpt-6.3-astra reasoning=low", res.Output)
		}
		reqData, _ := os.ReadFile(requests)
		if !strings.Contains(string(reqData), "session/load\nset_config_option:model=gpt-6.3-astra\nset_config_option:reasoning=low\nsession/prompt") {
			t.Fatalf("requests = %q, want session/load -> model -> reasoning -> prompt", string(reqData))
		}
	})

	t.Run("claude-opus-5-thinking-low-fast and claude-opus-5-low set thinking, effort, and fast", func(t *testing.T) {
		for _, tc := range []struct {
			model       string
			wantOutput  string
			wantReqList []string
		}{
			{
				model:       "claude-opus-5-thinking-low-fast",
				wantOutput:  "model=claude-opus-5",
				wantReqList: []string{"set_config_option:model=claude-opus-5", "set_config_option:effort=low", "set_config_option:fast=true"},
			},
			{
				model:       "claude-opus-5-low",
				wantOutput:  "thinking=false fast=false",
				wantReqList: []string{"set_config_option:model=claude-opus-5", "set_config_option:thinking=false", "set_config_option:effort=low"},
			},
		} {
			t.Run(tc.model, func(t *testing.T) {
				dir := t.TempDir()
				spawnLog := filepath.Join(dir, "spawns.log")
				requests := filepath.Join(dir, "requests.log")
				fakeCursor := filepath.Join(dir, "cursor-agent")
				writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

				pool := newCursorWarmTestPool(t)
				b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
					"CURSOR_REQUESTS_FILE": requests,
				}, "task-1", "mat_t1")
				res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", tc.model)
				if res.Status != "completed" {
					t.Fatalf("result = %+v, want completed", res)
				}
				if !strings.Contains(res.Output, tc.wantOutput) || !strings.Contains(res.Output, "effort=low") {
					t.Fatalf("output = %q, want %q and effort=low", res.Output, tc.wantOutput)
				}
				reqData, _ := os.ReadFile(requests)
				reqStr := string(reqData)
				for _, wantReq := range tc.wantReqList {
					if !strings.Contains(reqStr, wantReq) {
						t.Fatalf("requests = %q, missing %q", reqStr, wantReq)
					}
				}
			})
		}
	})

	t.Run("grok-4.7-low overrides default fast=true to fast=false", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		requests := filepath.Join(dir, "requests.log")
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

		pool := newCursorWarmTestPool(t)
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_REQUESTS_FILE": requests,
		}, "task-1", "mat_t1")
		res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", "grok-4.7-low")
		if res.Status != "completed" {
			t.Fatalf("result = %+v, want completed", res)
		}
		if !strings.Contains(res.Output, "model=grok-4.7") || !strings.Contains(res.Output, "reasoning_effort=low") || !strings.Contains(res.Output, "fast=false") {
			t.Fatalf("output = %q, want grok-4.7 with reasoning_effort=low and fast=false", res.Output)
		}
		reqData, _ := os.ReadFile(requests)
		reqStr := string(reqData)
		if !strings.Contains(reqStr, "set_config_option:reasoning_effort=low") || !strings.Contains(reqStr, "set_config_option:fast=false") {
			t.Fatalf("requests = %q, want explicit reasoning_effort=low and fast=false", reqStr)
		}
	})

	t.Run("unsupported reasoning level never substitutes silently", func(t *testing.T) {
		t.Run("fresh falls back to print", func(t *testing.T) {
			dir := t.TempDir()
			spawnLog := filepath.Join(dir, "spawns.log")
			requests := filepath.Join(dir, "requests.log")
			coldArgs := filepath.Join(dir, "cold-args")
			fakeCursor := filepath.Join(dir, "cursor-agent")
			writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

			pool := newCursorWarmTestPool(t)
			b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
				"CURSOR_REQUESTS_FILE": requests,
				"COLD_ARGS":            coldArgs,
			}, "task-1", "mat_t1")
			res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", "gpt-6.3-astra-none")
			if res.Status != "completed" {
				t.Fatalf("result = %+v, want print fallback completed", res)
			}
			args, err := os.ReadFile(coldArgs)
			if err != nil || !strings.Contains(string(args), "--model\ngpt-6.3-astra-none\n") {
				t.Fatalf("expected print fallback with original model, got err=%v args=%q", err, string(args))
			}
			reqData, _ := os.ReadFile(requests)
			if strings.Contains(string(reqData), "session/prompt") {
				t.Fatalf("ACP must not prompt when reasoning level is unsupported: %q", string(reqData))
			}
			if pool.Len() != 0 {
				t.Fatalf("pool.Len() = %d, want 0", pool.Len())
			}
		})

		t.Run("resumed fails explicitly preserving session id", func(t *testing.T) {
			dir := t.TempDir()
			spawnLog := filepath.Join(dir, "spawns.log")
			requests := filepath.Join(dir, "requests.log")
			coldArgs := filepath.Join(dir, "cold-args")
			fakeCursor := filepath.Join(dir, "cursor-agent")
			writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

			pool := newCursorWarmTestPool(t)
			b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
				"CURSOR_REQUESTS_FILE": requests,
				"COLD_ARGS":            coldArgs,
			}, "task-1", "mat_t1")
			res := runCursorWarmTurn(t, b, dir, "task-1", "ses-param-1", "brief-v1", "gpt-6.3-astra-none")
			if res.Status != "failed" || res.ResumeRejected || res.SessionID != "ses-param-1" {
				t.Fatalf("result = %+v, want explicit failure preserving ses-param-1", res)
			}
			if _, err := os.Stat(coldArgs); err == nil {
				t.Fatal("resumed ACP session must not fall back to print")
			}
			reqData, _ := os.ReadFile(requests)
			if strings.Contains(string(reqData), "session/prompt") {
				t.Fatalf("ACP must not prompt when reasoning level is unsupported: %q", string(reqData))
			}
		})
	})

	t.Run("read-back refusal fails closed without prompting", func(t *testing.T) {
		for _, resumeID := range []string{"", "ses-param-1"} {
			name := "fresh falls back to print"
			if resumeID != "" {
				name = "resumed fails preserving session id"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				spawnLog := filepath.Join(dir, "spawns.log")
				requests := filepath.Join(dir, "requests.log")
				coldArgs := filepath.Join(dir, "cold-args")
				flags := filepath.Join(dir, "flags")
				if err := os.MkdirAll(flags, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(flags, "reject-reasoning"), []byte("1"), 0o600); err != nil {
					t.Fatal(err)
				}
				fakeCursor := filepath.Join(dir, "cursor-agent")
				writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

				pool := newCursorWarmTestPool(t)
				b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
					"CURSOR_REQUESTS_FILE": requests,
					"CURSOR_FLAGS_DIR":     flags,
					"COLD_ARGS":            coldArgs,
				}, "task-1", "mat_t1")
				res := runCursorWarmTurn(t, b, dir, "task-1", resumeID, "brief-v1", "gpt-6.3-astra-low")
				if resumeID == "" {
					if res.Status != "completed" {
						t.Fatalf("fresh result = %+v, want print fallback completed", res)
					}
					if _, err := os.Stat(coldArgs); err != nil {
						t.Fatalf("expected print fallback on read-back mismatch, got %v", err)
					}
				} else {
					if res.Status != "failed" || res.ResumeRejected || res.SessionID != resumeID {
						t.Fatalf("resumed result = %+v, want explicit failure preserving %q", res, resumeID)
					}
				}
				reqData, _ := os.ReadFile(requests)
				if strings.Contains(string(reqData), "session/prompt") {
					t.Fatalf("ACP must not prompt after unconfirmed read-back: %q", string(reqData))
				}
			})
		}
	})

	t.Run("ThinkingLevel change evicts parked process via fingerprint", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		requests := filepath.Join(dir, "requests.log")
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

		pool := newCursorWarmTestPool(t)
		runWithThinking := func(taskID, resumeID, level string) Result {
			b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
				"CURSOR_REQUESTS_FILE": requests,
			}, taskID, "mat_t1")
			sess, err := b.Execute(context.Background(), "hello", ExecOptions{
				Cwd:               dir,
				ResumeSessionID:   resumeID,
				WarmPoolBriefHash: "brief-v1",
				Model:             "gpt-6.3-astra",
				ThinkingLevel:     level,
				Timeout:           10 * time.Second,
			})
			if err != nil {
				t.Fatalf("Execute(%s): %v", taskID, err)
			}
			for range sess.Messages {
			}
			return <-sess.Result
		}

		r1 := runWithThinking("task-1", "", "low")
		if r1.Status != "completed" || !strings.Contains(r1.Output, "reasoning=low") {
			t.Fatalf("Turn 1 = %+v", r1)
		}
		if n := countFileLines(t, spawnLog); n != 1 {
			t.Fatalf("spawns after Turn 1 = %d, want 1", n)
		}

		r2 := runWithThinking("task-2", r1.SessionID, "high")
		if r2.Status != "completed" || !strings.Contains(r2.Output, "reasoning=high") {
			t.Fatalf("Turn 2 = %+v", r2)
		}
		if n := countFileLines(t, spawnLog); n != 2 {
			t.Fatalf("spawns after ThinkingLevel change = %d, want 2 (fingerprint must evict)", n)
		}
	})

	t.Run("bracket non-model parameter is rejected before any set_config_option", func(t *testing.T) {
		for _, model := range []string{"gpt-6.3-astra[reasoning=low,model=grok-4.7]", "gpt-6.3-astra[mode=plan]"} {
			t.Run(model, func(t *testing.T) {
				t.Run("resumed fails explicitly preserving session id", func(t *testing.T) {
					dir := t.TempDir()
					spawnLog := filepath.Join(dir, "spawns.log")
					requests := filepath.Join(dir, "requests.log")
					coldArgs := filepath.Join(dir, "cold-args")
					fakeCursor := filepath.Join(dir, "cursor-agent")
					writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

					pool := newCursorWarmTestPool(t)
					b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
						"CURSOR_REQUESTS_FILE": requests,
						"COLD_ARGS":            coldArgs,
					}, "task-1", "mat_t1")
					res := runCursorWarmTurn(t, b, dir, "task-1", "ses-param-1", "brief-v1", model)
					if res.Status != "failed" || res.ResumeRejected || res.SessionID != "ses-param-1" {
						t.Fatalf("resumed result = %+v, want explicit failure preserving ses-param-1", res)
					}
					if _, err := os.Stat(coldArgs); err == nil {
						t.Fatal("resumed ACP session must not fall back to print")
					}
					reqData, _ := os.ReadFile(requests)
					reqStr := string(reqData)
					if strings.Contains(reqStr, "set_config_option") || strings.Contains(reqStr, "session/prompt") {
						t.Fatalf("ACP must reject before set_config_option/prompt: %q", reqStr)
					}
				})

				t.Run("fresh falls back to print without ACP set_config_option or prompt", func(t *testing.T) {
					dir := t.TempDir()
					spawnLog := filepath.Join(dir, "spawns.log")
					requests := filepath.Join(dir, "requests.log")
					coldArgs := filepath.Join(dir, "cold-args")
					fakeCursor := filepath.Join(dir, "cursor-agent")
					writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

					pool := newCursorWarmTestPool(t)
					b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
						"CURSOR_REQUESTS_FILE": requests,
						"COLD_ARGS":            coldArgs,
					}, "task-1", "mat_t1")
					res := runCursorWarmTurn(t, b, dir, "task-1", "", "brief-v1", model)
					if res.Status != "completed" {
						t.Fatalf("fresh result = %+v, want print fallback completed", res)
					}
					args, err := os.ReadFile(coldArgs)
					if err != nil || !strings.Contains(string(args), "--model\n"+model+"\n") {
						t.Fatalf("expected print fallback with original model, got err=%v args=%q", err, string(args))
					}
					reqData, _ := os.ReadFile(requests)
					reqStr := string(reqData)
					if strings.Contains(reqStr, "set_config_option") || strings.Contains(reqStr, "session/prompt") {
						t.Fatalf("ACP must reject before set_config_option/prompt: %q", reqStr)
					}
					if pool.Len() != 0 {
						t.Fatalf("pool.Len() = %d, want 0", pool.Len())
					}
				})
			})
		}
	})

	t.Run("resumed fails when model set_config_option response omits currentValue", func(t *testing.T) {
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		requests := filepath.Join(dir, "requests.log")
		coldArgs := filepath.Join(dir, "cold-args")
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "omit-model-current"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

		pool := newCursorWarmTestPool(t)
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_REQUESTS_FILE": requests,
			"CURSOR_FLAGS_DIR":     flags,
			"COLD_ARGS":            coldArgs,
		}, "task-1", "mat_t1")
		res := runCursorWarmTurn(t, b, dir, "task-1", "ses-param-1", "brief-v1", "gpt-6.3-astra-low")
		if res.Status != "failed" || res.ResumeRejected || res.SessionID != "ses-param-1" {
			t.Fatalf("resumed result = %+v, want explicit failure preserving ses-param-1", res)
		}
		if _, err := os.Stat(coldArgs); err == nil {
			t.Fatal("resumed ACP session must not fall back to print")
		}
		reqData, _ := os.ReadFile(requests)
		if strings.Contains(string(reqData), "session/prompt") {
			t.Fatalf("ACP must not prompt when model currentValue is missing: %q", string(reqData))
		}
	})

	t.Run("cross-parameter drift in final snapshot fails closed before prompt", func(t *testing.T) {
		for _, resumeID := range []string{"", "ses-param-1"} {
			name := "fresh falls back to print"
			if resumeID != "" {
				name = "resumed fails preserving session id"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				spawnLog := filepath.Join(dir, "spawns.log")
				requests := filepath.Join(dir, "requests.log")
				coldArgs := filepath.Join(dir, "cold-args")
				flags := filepath.Join(dir, "flags")
				if err := os.MkdirAll(flags, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(flags, "fast-reverts-reasoning"), []byte("1"), 0o600); err != nil {
					t.Fatal(err)
				}
				fakeCursor := filepath.Join(dir, "cursor-agent")
				writeTestExecutable(t, fakeCursor, []byte(fakeCursorParameterizedWarmScript(spawnLog)))

				pool := newCursorWarmTestPool(t)
				b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
					"CURSOR_REQUESTS_FILE": requests,
					"CURSOR_FLAGS_DIR":     flags,
					"COLD_ARGS":            coldArgs,
				}, "task-1", "mat_t1")
				res := runCursorWarmTurn(t, b, dir, "task-1", resumeID, "brief-v1", "gpt-6.3-astra-low-fast")
				if resumeID == "" {
					if res.Status != "completed" {
						t.Fatalf("fresh result = %+v, want print fallback completed", res)
					}
					if _, err := os.Stat(coldArgs); err != nil {
						t.Fatalf("expected print fallback on final config mismatch, got %v", err)
					}
					if pool.Len() != 0 {
						t.Fatalf("pool.Len() = %d, want 0", pool.Len())
					}
				} else {
					if res.Status != "failed" || res.ResumeRejected || res.SessionID != resumeID {
						t.Fatalf("resumed result = %+v, want explicit failure preserving %q", res, resumeID)
					}
					if _, err := os.Stat(coldArgs); err == nil {
						t.Fatal("resumed ACP session must not fall back to print")
					}
				}
				reqData, _ := os.ReadFile(requests)
				if strings.Contains(string(reqData), "session/prompt") {
					t.Fatalf("ACP must not prompt after cross-parameter drift: %q", string(reqData))
				}
			})
		}
	})
}

func TestCursorWarmGHShimRotationAndColdPrintFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	realGHDir := filepath.Join(dir, "real-gh-bin")
	if err := os.MkdirAll(realGHDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realGH := filepath.Join(realGHDir, "gh")
	writeTestExecutable(t, realGH, []byte("#!/bin/sh\necho real-gh-called\n"))
	fakeCLI := filepath.Join(dir, "fake-multica")
	writeTestExecutable(t, fakeCLI, []byte(`#!/bin/sh
if [ "$1" = "`+GHRelayHelperArg+`" ]; then
  tok=$(sed -n 's/.*"GH_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
else
  tok="${GH_TOKEN:-}"
fi
host_cfg=no
[ -f "$GH_CONFIG_DIR/hosts.yml" ] && host_cfg=yes
printf 'arg1=%s tok=%s host_cfg=%s' "$1" "${tok:-EMPTY}" "$host_cfg"
`))
	fakeHostCfg := filepath.Join(dir, "host-gh-cfg")
	if err := os.MkdirAll(fakeHostCfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeHostCfg, "hosts.yml"), []byte("github.com:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_CONFIG_DIR", fakeHostCfg)
	t.Setenv("GH_TOKEN", "ghp_host_should_not_leak")

	overlayCapture := filepath.Join(dir, "overlay-path")
	spawnLog := filepath.Join(dir, "spawns.log")
	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(`#!/bin/sh
if [ "$1" = "acp" ]; then
  printf '%s\n' "$$" >> '`+spawnLog+`'
  printf '%s' "$MULTICA_TASK_ENV_FILE" > '`+overlayCapture+`'
  while IFS= read -r line; do
    id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
    case "$line" in
      *'"method":"initialize"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
        ;;
      *'"method":"session/new"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-gh-1","models":{"currentModelId":"composer-2.5"}}}\n' "$id"
        ;;
      *'"method":"session/prompt"'*)
        out=$("$MULTICA_GH_PATH" auth status 2>&1 || true)
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-gh-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s|static=%s"}}}}\n' "$out" "${GH_TOKEN:-EMPTY}"
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2}}}\n' "$id"
        ;;
    esac
  done
  exit 0
fi
# Cold print fallback (triggered by CustomArgs).
out=$("$MULTICA_GH_PATH" auth status 2>&1 || true)
printf '{"type":"assistant","session_id":"print-gh-1","message":{"content":[{"type":"text","text":"%s|cfg=%s"}]}}\n' "$out" "$GH_CONFIG_DIR"
printf '{"type":"result","session_id":"print-gh-1","result":"%s|cfg=%s","inputTokens":5,"outputTokens":1}\n' "$out" "$GH_CONFIG_DIR"
`))

	pool := newCursorWarmTestPool(t)
	mkEnv := func(tok string) map[string]string {
		return map[string]string{
			"PATH":                    realGHDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"MULTICA_CLI_PATH":        fakeCLI,
			"MULTICA_MANAGED_GH_AUTH": "1",
			"GH_TOKEN":                tok,
		}
	}

	b1 := newCursorWarmBackend(t, fakeCursor, pool, mkEnv("ghs_cursor_rot_1"), "task-1", "mat_t1")
	r1 := runCursorWarmTurn(t, b1, dir, "task-1", "", "brief-v1", "")
	if r1.Status != "completed" || !r1.Parked || !strings.Contains(r1.Output, "arg1="+GHRelayHelperArg+" tok=ghs_cursor_rot_1 host_cfg=no|static=EMPTY") {
		t.Fatalf("turn 1 = %+v", r1)
	}

	overlayBytes, err := os.ReadFile(overlayCapture)
	if err != nil {
		t.Fatal(err)
	}
	// Idle shim must fail closed once the turn parked and cleared task-env.json.
	t.Setenv(TaskEnvFileEnv, string(overlayBytes))
	if code := RunGHRelay([]string{realGH, "auth", "status"}); code == 0 {
		t.Fatal("RunGHRelay must fail closed while cursor process is idle")
	}

	b2 := newCursorWarmBackend(t, fakeCursor, pool, mkEnv("ghs_cursor_rot_2"), "task-2", "mat_t2")
	r2 := runCursorWarmTurn(t, b2, dir, "task-2", r1.SessionID, "brief-v1", "")
	if r2.Status != "completed" || !r2.Parked || !strings.Contains(r2.Output, "arg1="+GHRelayHelperArg+" tok=ghs_cursor_rot_2 host_cfg=no|static=EMPTY") {
		t.Fatalf("turn 2 = %+v", r2)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("spawns = %d, want 1 (rotating GH_TOKEN must reuse warm process)", n)
	}

	// Cold print fallback while WarmPool != nil must still run PrepareColdManagedGHEnv.
	b3 := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
		"PATH":                    realGHDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"MULTICA_CLI_PATH":        fakeCLI,
		"MULTICA_MANAGED_GH_AUTH": "1",
		"GH_TOKEN":                "ghs_cursor_cold_3",
	}, "task-3", "mat_t3")
	sess3, err := b3.Execute(context.Background(), "hello", ExecOptions{
		Cwd:        dir,
		CustomArgs: []string{"--approve-mcps"},
		Timeout:    10 * time.Second,
	})
	if err != nil {
		t.Fatalf("cold fallback Execute: %v", err)
	}
	for range sess3.Messages {
	}
	r3 := <-sess3.Result
	if r3.Status != "completed" || !strings.Contains(r3.Output, "arg1=gh tok=ghs_cursor_cold_3 host_cfg=no") {
		t.Fatalf("cold print fallback = %+v", r3)
	}
}

func TestCursorWarmPrepareSessionMCPOnEvictAndColdCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	flags := filepath.Join(dir, "flags")
	if err := os.MkdirAll(flags, 0o700); err != nil {
		t.Fatal(err)
	}
	mcpLog := filepath.Join(dir, "mcp.log")
	spawnLog := filepath.Join(dir, "spawns.log")
	fakeCursor := filepath.Join(dir, "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(`#!/bin/sh
flags="${CURSOR_FLAGS_DIR:-/nonexistent}"
if [ "$1" = "acp" ]; then
  printf '%s\n' "$$" >> '`+spawnLog+`'
  while IFS= read -r line; do
    id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
    case "$line" in
      *'"method":"initialize"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true}}}}\n' "$id"
        ;;
      *'"method":"session/load"'*)
        if [ -f "$flags/load-fail" ]; then
          printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"ACP session not found"}}\n' "$id"
        else
          printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-mcp-1"}}\n' "$id"
        fi
        ;;
      *'"method":"session/new"'*)
        printf '%s\n' "$line" >> '`+mcpLog+`'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-mcp-1","models":{"currentModelId":"composer-2.5"}}}\n' "$id"
        ;;
      *'"method":"session/prompt"'*)
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-mcp-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":20,"outputTokens":5}}}\n' "$id"
        ;;
    esac
  done
  exit 0
fi
printf '{"type":"result","session_id":"print-mcp-1","result":"ok","inputTokens":5,"outputTokens":1}\n'
`))

	pool := newCursorWarmTestPool(t)
	var events []string
	pool.SetOnEvict(func(provider, sessionID string) {
		events = append(events, fmt.Sprintf("evict:%s:%s", provider, sessionID))
	})

	var seq int
	makePrepare := func(failWarm bool) func(bool) (*SessionMCPBinding, error) {
		return func(warmHit bool) (*SessionMCPBinding, error) {
			if warmHit && failWarm {
				events = append(events, "prepare:warm:err")
				return nil, errors.New("slot missing")
			}
			seq++
			tok := fmt.Sprintf("slot-%d", seq)
			events = append(events, fmt.Sprintf("prepare:%t:%s", warmHit, tok))
			return &SessionMCPBinding{
				McpConfig: json.RawMessage(fmt.Sprintf(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/%s/apps"}}}`, tok)),
				Unbind:    func() { events = append(events, "unbind:"+tok) },
				Finish: func(parked bool, sid string) {
					events = append(events, fmt.Sprintf("finish:%s:%t:%s", tok, parked, sid))
				},
			}, nil
		}
	}

	tentative := json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/pending/apps"}}}`)
	b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-1", "mat_t1")
	sess1, err := b.Execute(context.Background(), "t1", ExecOptions{
		Cwd:               dir,
		McpConfig:         tentative,
		PrepareSessionMCP: makePrepare(false),
		Timeout:           10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess1.Messages {
	}
	r1 := <-sess1.Result
	if r1.Status != "completed" || !r1.Parked {
		t.Fatalf("r1 = %+v, want completed & parked", r1)
	}
	unbindIdx, finishIdx := -1, -1
	for i, ev := range events {
		if ev == "unbind:slot-1" {
			unbindIdx = i
		}
		if ev == "finish:slot-1:true:ses-mcp-1" {
			finishIdx = i
		}
	}
	if unbindIdx < 0 || finishIdx < 0 || unbindIdx >= finishIdx {
		t.Fatalf("expected unbind before finish(true), events=%v", events)
	}

	// Warm hit with failing PrepareSessionMCP(true) must evict and respawn with slot-2.
	events = nil
	slot1Cfg := json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/slot-1/apps"}}}`)
	b2 := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-2", "mat_t2")
	sess2, err := b2.Execute(context.Background(), "t2", ExecOptions{
		Cwd:               dir,
		ResumeSessionID:   r1.SessionID,
		McpConfig:         slot1Cfg,
		PrepareSessionMCP: makePrepare(true),
		Timeout:           10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess2.Messages {
	}
	r2 := <-sess2.Result
	if r2.Status != "completed" || !r2.Parked {
		t.Fatalf("r2 = %+v, want completed & parked", r2)
	}
	if got := strings.Join(events, ","); !strings.Contains(got, "prepare:warm:err,evict:cursor:ses-mcp-1,prepare:false:slot-2") {
		t.Fatalf("unexpected warm-bind fallback events: %s", got)
	}

	// Release-before-rebuild on errCursorSessionLost: evict parked process first, fail session/load,
	// ensure slot-3 is unbound & finished(false) before rebuilding with slot-4.
	pool.Evict("cursor", r2.SessionID)
	events = nil
	if err := os.WriteFile(filepath.Join(flags, "load-fail"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	b3 := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{"CURSOR_FLAGS_DIR": flags}, "task-3", "mat_t3")
	sess3, err := b3.Execute(context.Background(), "t3", ExecOptions{
		Cwd:               dir,
		ResumeSessionID:   "ses-mcp-1",
		McpConfig:         tentative,
		PrepareSessionMCP: makePrepare(false),
		Timeout:           10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess3.Messages {
	}
	r3 := <-sess3.Result
	if r3.Status != "completed" || !r3.Parked {
		t.Fatalf("r3 = %+v, want rebuilt completed & parked", r3)
	}
	if got := strings.Join(events, ","); !strings.Contains(got, "prepare:false:slot-3,unbind:slot-3,finish:slot-3:false:,prepare:false:slot-4") {
		t.Fatalf("expected slot-3 released before slot-4 rebuild, got: %s", got)
	}

	// Cold print path calls PrepareSessionMCP(false) and cleans up on completion.
	events = nil
	sess4, err := b3.Execute(context.Background(), "t4", ExecOptions{
		Cwd:               dir,
		CustomArgs:        []string{"--approve-mcps"},
		McpConfig:         tentative,
		PrepareSessionMCP: makePrepare(false),
		Timeout:           10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess4.Messages {
	}
	r4 := <-sess4.Result
	if r4.Status != "completed" || r4.Parked {
		t.Fatalf("r4 = %+v, want cold completed & unparked", r4)
	}
	if got := strings.Join(events, ","); got != "prepare:false:slot-5,unbind:slot-5,finish:slot-5:false:" {
		t.Fatalf("cold cleanup events = %s", got)
	}
	mcpData, err := os.ReadFile(mcpLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mcpData), "/s/pending/") {
		t.Fatalf("session/new received tentative pending slot: %s", mcpData)
	}
}

func TestCursorFreshFallbackPromptOnSessionLostAndSilentRebind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("errCursorSessionLost ACP-owned rebuild uses FreshFallbackPrompt without double prepend", func(t *testing.T) {
		dir := t.TempDir()
		flags := filepath.Join(dir, "flags")
		if err := os.MkdirAll(flags, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "load-fail"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		promptsFile := filepath.Join(dir, "prompts.log")
		spawnLog := filepath.Join(dir, "spawns.log")
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(fakeCursorWarmScript(spawnLog, filepath.Join(dir, "turn"))))
		recordCursorSessionTransport(dir, "ses-acp-lost", cursorTransportACP)

		pool := newCursorWarmTestPool(t)
		b := newCursorWarmBackend(t, fakeCursor, pool, map[string]string{
			"CURSOR_FLAGS_DIR":    flags,
			"CURSOR_PROMPTS_FILE": promptsFile,
		}, "task-lost", "mat_lost")
		sess, err := b.Execute(context.Background(), "delta prompt", ExecOptions{
			Cwd:                    dir,
			ResumeSessionID:        "ses-acp-lost",
			ResumeExpected:         true,
			ResumeContinuityNotice: "[notice]",
			FreshFallbackPrompt:    func() (string, *SkillInvocation) { return "FULL-BASELINE prompt", nil },
			Timeout:                10 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result
		if res.Status != "completed" {
			t.Fatalf("res = %+v, want completed", res)
		}
		data, err := os.ReadFile(promptsFile)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(string(data))
		want := `[notice]\n\nFULL-BASELINE prompt`
		if got != want {
			t.Fatalf("prompt = %q, want %q", got, want)
		}
	})

	t.Run("silent session/load rebind uses FreshFallbackPrompt", func(t *testing.T) {
		dir := t.TempDir()
		promptsFile := filepath.Join(dir, "prompts.log")
		fakeCursor := filepath.Join(dir, "cursor-agent")
		writeTestExecutable(t, fakeCursor, []byte(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-rebound-2"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' "$line" >> '`+promptsFile+`'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-rebound-2","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2}}}\n' "$id"
      ;;
  esac
done
`))

		pool := newCursorWarmTestPool(t)
		b := newCursorWarmBackend(t, fakeCursor, pool, nil, "task-rebind", "mat_rebind")
		sess, err := b.Execute(context.Background(), "delta prompt", ExecOptions{
			Cwd:                    dir,
			ResumeSessionID:        "ses-orig-1",
			ResumeExpected:         true,
			ResumeContinuityNotice: "[notice] ",
			FreshFallbackPrompt:    func() (string, *SkillInvocation) { return "FULL-BASELINE", nil },
			Timeout:                10 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result
		if res.Status != "completed" || res.SessionID != "ses-rebound-2" {
			t.Fatalf("res = %+v, want completed with ses-rebound-2", res)
		}
		data, err := os.ReadFile(promptsFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "[notice] FULL-BASELINE") {
			t.Fatalf("prompt = %s, want FreshFallbackPrompt with continuity notice", data)
		}
	})
}
