package agent

import (
	"context"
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
