package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeQwenpawWarmScript is a minimal `qwenpaw` fake: the `acp` subcommand
// speaks the slice of ACP the warm transport drives (initialize →
// session/new|load → session/prompt). Each prompt reads the per-turn
// credentials from MULTICA_TASK_ENV_FILE and echoes them into the answer
// text, so tests can assert the overlay plumbing: the static environment must
// carry no token at all (static=EMPTY).
//
// The usage_update snapshot is deliberately larger on turn 1 (5000/500) than
// on every later turn (300/30): the per-process usage accumulator must be
// reset per turn, or turn 2 would report turn 1's maxima.
func fakeQwenpawWarmScript(spawnLog, turnFile string) string {
	return `#!/bin/sh
if [ -n "$QWENPAW_ARGS_FILE" ]; then
  for arg in "$@"; do
    printf '%s\n' "$arg" >> "$QWENPAW_ARGS_FILE"
  done
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
turn=0
while IFS= read -r line; do
  if [ -n "$QWENPAW_REQUESTS_FILE" ]; then
    case "$line" in
      *'"method":"initialize"'*) printf 'initialize\n' >> "$QWENPAW_REQUESTS_FILE";;
      *'"method":"session/load"'*) printf 'session/load %s\n' "$line" >> "$QWENPAW_REQUESTS_FILE";;
      *'"method":"session/new"'*) printf 'session/new\n' >> "$QWENPAW_REQUESTS_FILE";;
      *'"method":"session/prompt"'*) printf 'session/prompt\n' >> "$QWENPAW_REQUESTS_FILE";;
    esac
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$QWENPAW_LOAD_FAIL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"ACP session not found"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1"}}\n' "$id"
      fi
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '%s' "$turn" > "` + turnFile + `"
      tok=$(sed -n 's/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      tid=$(sed -n 's/.*"MULTICA_TASK_ID":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      static_tok="${MULTICA_TOKEN:-EMPTY}"
      static_task="${MULTICA_TASK_ID:-EMPTY}"
      if [ -n "$QWENPAW_PROMPT_FAIL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"prompt failed"}}\n' "$id"
        continue
      fi
      if [ -n "$QWENPAW_PROMPT_NOT_FOUND" ]; then
        # The session is gone by prompt time — the cold path's
        # resume-rejection shape, surfaced late.
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"ACP session not found"}}\n' "$id"
        continue
      fi
      if [ "$turn" -eq 1 ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"usage_update","usage":{"inputTokens":5000,"outputTokens":500}}}}\n'
      else
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"usage_update","usage":{"inputTokens":300,"outputTokens":30}}}}\n'
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s token=%s task=%s static=%s/%s"}}}}\n' "$turn" "$tok" "$tid" "$static_tok" "$static_task"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
}

func TestQwenpawWarmPoolReuseAndTokenIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	argsFile := filepath.Join(dir, "argv.txt")

	fakeQwenpaw := filepath.Join(dir, "qwenpaw")
	writeTestExecutable(t, fakeQwenpaw, []byte(fakeQwenpawWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	runTurn := func(taskID, token, resumeID, briefHash, workspace string) Result {
		t.Helper()
		b, err := New("qwenpaw", Config{
			ExecutablePath: fakeQwenpaw,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         taskID,
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env: map[string]string{
				"MULTICA_TOKEN":        token,
				"MULTICA_TASK_ID":      taskID,
				"MULTICA_AGENT_ID":     "agent-1",
				"MULTICA_WORKSPACE_ID": "ws-1",
				"QWENPAW_ARGS_FILE":    argsFile,
			},
		})
		if err != nil {
			t.Fatalf("New(qwenpaw): %v", err)
		}
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:               dir,
			ResumeSessionID:   resumeID,
			WarmPoolBriefHash: briefHash,
			QwenpawWorkspace:  workspace,
			Timeout:           10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute(%s): %v", taskID, err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	spawnCount := func() int {
		t.Helper()
		data, err := os.ReadFile(spawnLog)
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(strings.TrimSpace(string(data)), "\n") + 1
	}

	// Turn 1: cold spawn, gets parked. Usage is attributed to "unknown" —
	// QwenPaw's model selection is unsupported.
	r1 := runTurn("task-1", "mat_t1", "", "brief-v1", "/skills/ws-a")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if !strings.Contains(r1.Output, "turn=1 token=mat_t1 task=task-1 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 1 output = %q (expected overlay delivery and stripped static env)", r1.Output)
	}
	if u := r1.Usage["unknown"]; u.InputTokens != 5000 || u.OutputTokens != 500 {
		t.Fatalf("Turn 1 usage = %+v, want input=5000 output=500 keyed \"unknown\" (model selection unsupported)", u)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// The spawned command line carried the daemon-owned workspace flag.
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read argv: %v", err)
	}
	if !strings.Contains(string(args), "--workspace\n/skills/ws-a") {
		t.Fatalf("spawn argv = %q, want the daemon-owned --workspace flag", string(args))
	}

	// Turn 2: warm hit on the SAME process with Turn 2's fresh overlay token
	// and the SAME workspace (a workspace change would change the fingerprint).
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1", "brief-v1", "/skills/ws-a")
	if r2.Status != "completed" || r2.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	if !strings.Contains(r2.Output, "turn=2 token=mat_t2 task=task-2 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 2 output = %q (expected same process turn=2 with fresh token)", r2.Output)
	}
	if u := r2.Usage["unknown"]; u.InputTokens != 300 || u.OutputTokens != 30 {
		t.Fatalf("Turn 2 usage = %+v, want input=300 output=30 (previous turn's usage_update must not leak)", u)
	}
	if n := spawnCount(); n != 1 {
		t.Fatalf("expected 1 qwenpaw spawn across Turn 1 & 2, got %d", n)
	}

	// Turn 3: changing the brief hash must evict the parked process and spawn
	// a fresh one; the turn counter restarts.
	r3 := runTurn("task-3", "mat_t3", "ses-warm-1", "brief-v2", "/skills/ws-a")
	if r3.Status != "completed" {
		t.Fatalf("Turn 3 result = %+v", r3)
	}
	if !strings.Contains(r3.Output, "turn=1 token=mat_t3 task=task-3") {
		t.Fatalf("Turn 3 output = %q (expected a fresh process restarting at turn=1)", r3.Output)
	}
	if n := spawnCount(); n != 2 {
		t.Fatalf("expected 2 qwenpaw spawns after the fingerprint change, got %d", n)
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

// A failed turn is never parked: the process closes and the pool stays empty,
// so the daemon's next turn cold-starts.
func TestQwenpawWarmFailedTurnNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeQwenpaw := filepath.Join(dir, "qwenpaw")
	writeTestExecutable(t, fakeQwenpaw, []byte(fakeQwenpawWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("qwenpaw", Config{
		ExecutablePath: fakeQwenpaw,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
			"QWENPAW_PROMPT_FAIL":  "1",
		},
	})
	if err != nil {
		t.Fatalf("New(qwenpaw): %v", err)
	}
	sess, err := b.Execute(context.Background(), "hello", ExecOptions{
		Cwd:     dir,
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "failed" {
		t.Fatalf("failed-turn result = %+v", res)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after a failed turn = %d, want 0", pool.Len())
	}
	data, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(strings.TrimSpace(string(data)), "\n") + 1; lines != 1 {
		t.Fatalf("expected exactly 1 spawn, got %d", lines)
	}
}

// The fingerprint must not move between turns of the same conversation: the
// resume pointer selects the conversation, it is not part of how the process
// was built. Everything that does shape the process — the per-task workspace
// flag, surviving custom args — must change it.
func TestQwenpawWarmFingerprintIgnoresResumePointer(t *testing.T) {
	t.Parallel()
	b := &qwenpawBackend{cfg: Config{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:    map[string]string{"MULTICA_AGENT_ID": "agent-1"},
	}}
	envMap := map[string]string{"PATH": "/bin", "PWD": "/work"}
	base := ExecOptions{Cwd: "/work", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1", QwenpawWorkspace: "/skills/ws-a"}
	fp1 := b.qwenpawWarmFingerprint("qwenpaw", base, envMap)
	fp2 := b.qwenpawWarmFingerprint("qwenpaw", ExecOptions{Cwd: "/work", ResumeSessionID: "", WarmPoolBriefHash: "b1", QwenpawWorkspace: "/skills/ws-a"}, envMap)
	if fp1 != fp2 {
		t.Fatal("resume pointer changed the fingerprint")
	}
	// The workspace flag is part of the spawned command line, so a changed
	// workspace must change the fingerprint.
	fp3 := b.qwenpawWarmFingerprint("qwenpaw", ExecOptions{Cwd: "/work", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1", QwenpawWorkspace: "/skills/ws-b"}, envMap)
	if fp3 == fp1 {
		t.Fatal("workspace change did not change the fingerprint")
	}
	withArgs := base
	withArgs.CustomArgs = []string{"--verbose"}
	fp4 := b.qwenpawWarmFingerprint("qwenpaw", withArgs, envMap)
	if fp4 == fp1 {
		t.Fatal("custom args change did not change the fingerprint")
	}
	// A volatile credential rides the overlay, not the fingerprint.
	envTok := map[string]string{"PATH": "/bin", "PWD": "/work", "MULTICA_TOKEN": "secret"}
	fp5 := b.qwenpawWarmFingerprint("qwenpaw", base, envTok)
	if fp5 != fp1 {
		t.Fatal("volatile task env leaked into the fingerprint")
	}
}

// A turn cancelled while a synchronous setup write is wedged must return
// promptly: the stdin-close guard stays armed across the WHOLE setup (the
// devin warm QA regression, mirrored). The fake answers initialize and then
// stops reading stdin entirely; a 1MiB MCP config wedges the session/new
// write past the pipe buffer, and the run is cancelled 100ms in. The teardown
// graces are shortened so the assertion measures the released write, not the
// machine load.
func TestQwenpawWarmCancelledSetupWithBlockedWriteReturns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	fakeQwenpaw := filepath.Join(dir, "qwenpaw")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      # The wedge: answer initialize, then stop reading stdin entirely
      # (replace the shell with a sleeper) so the next setup write wedges
      # once the pipe buffer fills.
      exec sleep 30
      ;;
  esac
done
`
	writeTestExecutable(t, fakeQwenpaw, []byte(script))

	// ~1MiB of local MCP servers: every entry survives the capability filter
	// (local entries carry no transport type), so the session/new write is
	// far larger than the pipe buffer.
	var sb strings.Builder
	sb.WriteString(`{"mcpServers":{"`)
	for i := 0; i < 9000; i++ {
		if i > 0 {
			sb.WriteString(`,"`)
		}
		sb.WriteString(fmt.Sprintf("srv%04d", i))
		sb.WriteString(`":{"command":"node","args":["s.js","` + strings.Repeat("x", 90) + `"],"env":{"K":"` + strings.Repeat("v", 10) + `"}}`)
	}
	sb.WriteString(`}}`)
	bigMcp := json.RawMessage(sb.String())
	if len(bigMcp) < 900_000 {
		t.Fatalf("mcp payload too small to wedge the pipe: %d bytes", len(bigMcp))
	}

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	// The wedged sleeper never exits on its own, so the teardown would ride
	// the full 3s+3s graces and make the assertion measure machine load.
	// Shorten both so the test isolates the regression signal.
	qwenpawWarmExitGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	qwenpawWarmTerminateGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	t.Cleanup(func() {
		qwenpawWarmExitGraceNanos.Store(0)
		qwenpawWarmTerminateGraceNanos.Store(0)
	})

	b, err := New("qwenpaw", Config{
		ExecutablePath: fakeQwenpaw,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
		},
	})
	if err != nil {
		t.Fatalf("New(qwenpaw): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	sess, err := b.Execute(ctx, "hello", ExecOptions{
		Cwd:       dir,
		McpConfig: bigMcp,
		Timeout:   30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	elapsed := time.Since(start)
	if elapsed > 5*time.Second {
		t.Fatalf("cancelled setup took %s to return; the blocked session/new write was not released (want <5s)", elapsed)
	}
	if res.Status != "timeout" && res.Status != "failed" && res.Status != "aborted" {
		t.Fatalf("cancelled setup result = %+v", res)
	}
}

// A runtime that refuses the resumed session must stop before prompting: the
// turn reports ResumeRejected with no session id, and the fake saw exactly
// [initialize, session/load] — no prompt, no look-alike continuation. The
// load request carries the Coding Mode _meta the one-shot path sends for a
// real cwd.
func TestQwenpawWarmEvictedSessionColdFallbackStopsBeforePrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requestsFile := filepath.Join(dir, "requests.log")

	fakeQwenpaw := filepath.Join(dir, "qwenpaw")
	writeTestExecutable(t, fakeQwenpaw, []byte(fakeQwenpawWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *qwenpawBackend {
		t.Helper()
		env := map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
		}
		for k, v := range extraEnv {
			env[k] = v
		}
		b, err := New("qwenpaw", Config{
			ExecutablePath: fakeQwenpaw,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(qwenpaw): %v", err)
		}
		return b.(*qwenpawBackend)
	}
	run := func(b *qwenpawBackend, resumeID string) Result {
		t.Helper()
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:             dir,
			ResumeSessionID: resumeID,
			Timeout:         10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute(resume=%q): %v", resumeID, err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	// Turn 1: a good turn, parked.
	r1 := run(newBackend(nil), "")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" || pool.Len() != 1 {
		t.Fatalf("Turn 1 = %+v, pool.Len=%d", r1, pool.Len())
	}
	pool.Evict("qwenpaw", "ses-warm-1")

	// Turn 2: resume the evicted session, but the runtime can no longer
	// restore it (QWENPAW_LOAD_FAIL).
	r2 := run(newBackend(map[string]string{"QWENPAW_LOAD_FAIL": "1", "QWENPAW_REQUESTS_FILE": requestsFile}), "ses-warm-1")
	if r2.Status != "failed" {
		t.Fatalf("cold-fallback turn = %+v, want failed before prompting", r2)
	}
	if !r2.ResumeRejected {
		t.Fatalf("cold-fallback turn must report ResumeRejected so the daemon drops the pointer: %+v", r2)
	}
	if r2.SessionID != "" {
		t.Fatalf("cold-fallback turn leaked a session id %q; it must not present a new session as a continuation", r2.SessionID)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after the rejected resume = %d, want 0", pool.Len())
	}

	data, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(got) != 2 || got[0] != "initialize" || !strings.HasPrefix(got[1], "session/load") {
		t.Fatalf("requests after the rejected resume = %v; want [initialize session/load] only (no prompt, no fresh session)", got)
	}
	// One-shot parity: the load for a real cwd carries the Coding Mode meta.
	if !strings.Contains(got[1], "qwenpaw.coding_project_dir") {
		t.Fatalf("session/load = %q, want the qwenpaw.coding_project_dir meta", got[1])
	}
	spawns, _ := os.ReadFile(spawnLog)
	if n := strings.Count(strings.TrimSpace(string(spawns)), "\n") + 1; n != 2 {
		t.Fatalf("expected 2 spawns (turn 1 + cold fallback), got %d", n)
	}
}

// The runtime may accept the resumed session at load time and only reject it
// at prompt time. The warm path must surface the same signal the cold path
// does — ResumeRejected with no session id — so the daemon drops the stale
// pointer, and the process never parks; the fresh-session retry still
// completes.
func TestQwenpawWarmPromptTimeSessionNotFoundRejectsResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeQwenpaw := filepath.Join(dir, "qwenpaw")
	writeTestExecutable(t, fakeQwenpaw, []byte(fakeQwenpawWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *qwenpawBackend {
		t.Helper()
		env := map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
		}
		for k, v := range extraEnv {
			env[k] = v
		}
		b, err := New("qwenpaw", Config{
			ExecutablePath: fakeQwenpaw,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(qwenpaw): %v", err)
		}
		return b.(*qwenpawBackend)
	}
	run := func(b *qwenpawBackend, resumeID string) Result {
		t.Helper()
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:             dir,
			ResumeSessionID: resumeID,
			Timeout:         10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute(resume=%q): %v", resumeID, err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	// Turn 1: a good turn, parked.
	r1 := run(newBackend(nil), "")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" || pool.Len() != 1 {
		t.Fatalf("Turn 1 = %+v, pool.Len=%d", r1, pool.Len())
	}
	pool.Evict("qwenpaw", "ses-warm-1")

	// Turn 2: the cold fallback's session/load succeeds, but the runtime
	// refuses the session at prompt time (QWENPAW_PROMPT_NOT_FOUND).
	r2 := run(newBackend(map[string]string{"QWENPAW_PROMPT_NOT_FOUND": "1"}), "ses-warm-1")
	if r2.Status != "failed" {
		t.Fatalf("prompt-time rejection = %+v, want failed", r2)
	}
	if !r2.ResumeRejected {
		t.Fatalf("prompt-time rejection must report ResumeRejected so the daemon drops the pointer: %+v", r2)
	}
	if r2.SessionID != "" {
		t.Fatalf("prompt-time rejection leaked session id %q; it must not present the refused session", r2.SessionID)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after the rejected resume = %d, want 0", pool.Len())
	}

	// The daemon's fresh-session retry (no resume pointer) works normally.
	r3 := run(newBackend(nil), "")
	if r3.Status != "completed" || r3.SessionID != "ses-warm-1" {
		t.Fatalf("fresh-session retry = %+v", r3)
	}
	data, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(string(data)), "\n") + 1; n != 3 {
		t.Fatalf("expected 3 spawns (good, cold fallback, fresh retry), got %d", n)
	}
}

func TestQwenpawWarmGHShimPrepareSessionMCPAndFreshFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	newLog := filepath.Join(dir, "session-new.log")
	realGHDir := filepath.Join(dir, "real-gh")
	if err := os.MkdirAll(realGHDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realGH := filepath.Join(realGHDir, "gh")
	writeTestExecutable(t, realGH, []byte("#!/bin/sh\necho real-gh\n"))
	fakeCLI := filepath.Join(dir, "fake-multica")
	writeTestExecutable(t, fakeCLI, []byte(`#!/bin/sh
tok=$(sed -n 's/.*"GH_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
printf 'arg1=%s arg2=%s env_gh=%s\n' "$1" "$2" "${tok:-EMPTY}"
`))
	fakeQP := filepath.Join(dir, "qwenpaw")
	writeTestExecutable(t, fakeQP, []byte(`#!/bin/sh
printf '%s\n' "$$" >> '`+spawnLog+`'
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"mcpCapabilities":{"http":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-qp-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-qp-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      shim_out=$("$MULTICA_GH_PATH" auth status 2>&1)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-qp-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s|static_gh=%s|shim=%s"}}}}\n' "$turn" "${GH_TOKEN:-EMPTY}" "$shim_out"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
  esac
done
`))

	var evictedMu sync.Mutex
	var evicted []string
	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnEvict: func(provider, sessionID string) {
			evictedMu.Lock()
			evicted = append(evicted, provider+":"+sessionID)
			evictedMu.Unlock()
		},
	})
	t.Cleanup(func() { pool.Close() })
	t.Setenv("GH_TOKEN", "ghp_host_leak")
	t.Setenv("GH_CONFIG_DIR", "/host/gh-config")
	t.Setenv("PATH", realGHDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var events []string
	var prepareHits []bool
	run := func(p *WarmSessionPool, tok, ghToken, resumeID, briefHash string, cfg json.RawMessage) Result {
		t.Helper()
		b, err := New("qwenpaw", Config{
			ExecutablePath: fakeQP,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			BuiltinRuntime: true,
			WarmPool:       p,
			Env: map[string]string{
				"MULTICA_TOKEN":    "mat_" + tok,
				"MULTICA_CLI_PATH": fakeCLI,
				ManagedGHAuthEnv:   "1",
				"GH_TOKEN":         ghToken,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := b.Execute(context.Background(), "hi", ExecOptions{
			Cwd:               dir,
			ResumeSessionID:   resumeID,
			WarmPoolBriefHash: briefHash,
			McpConfig:         cfg,
			PrepareSessionMCP: func(warmHit bool) (*SessionMCPBinding, error) {
				prepareHits = append(prepareHits, warmHit)
				return &SessionMCPBinding{
					McpConfig: json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/` + tok + `/apps"}}}`),
					Unbind:    func() { events = append(events, "unbind:"+tok) },
					Finish: func(parked bool, sid string) {
						events = append(events, fmt.Sprintf("finish:%t:%s:%s", parked, sid, tok))
					},
				}, nil
			},
			Timeout: 10 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	pendingCfg := json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/pending/apps"}}}`)
	tok1Cfg := json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/tok-1/apps"}}}`)
	r1 := run(pool, "tok-1", "ghs_qp1", "", "b1", pendingCfg)
	if r1.Status != "completed" || !r1.Parked || !strings.Contains(r1.Output, "static_gh=EMPTY|") || !strings.Contains(r1.Output, "env_gh=ghs_qp1") {
		t.Fatalf("turn 1 = %+v", r1)
	}
	r2 := run(pool, "tok-1", "ghs_qp2", "ses-qp-1", "b1", tok1Cfg)
	if r2.Status != "completed" || !r2.Parked || !strings.Contains(r2.Output, "turn=2|") || !strings.Contains(r2.Output, "env_gh=ghs_qp2") {
		t.Fatalf("turn 2 = %+v", r2)
	}
	r3 := run(pool, "tok-2", "ghs_qp3", "ses-qp-1", "b2", tok1Cfg)
	if r3.Status != "completed" || !r3.Parked || !strings.Contains(r3.Output, "turn=1|") {
		t.Fatalf("turn 3 = %+v", r3)
	}
	rCold := run(nil, "tok-cold", "ghs_cold", "", "b2", pendingCfg)
	if rCold.Status != "completed" || rCold.Parked {
		t.Fatalf("cold turn = %+v", rCold)
	}
	if got := fmt.Sprint(prepareHits); got != "[false true false false]" {
		t.Fatalf("prepareHits = %s, want [false true false false]", got)
	}
	evictedMu.Lock()
	gotEvicted := append([]string(nil), evicted...)
	evictedMu.Unlock()
	if len(gotEvicted) != 1 || gotEvicted[0] != "qwenpaw:ses-qp-1" {
		t.Fatalf("evicted = %v, want [qwenpaw:ses-qp-1]", gotEvicted)
	}
	newRaw, _ := os.ReadFile(newLog)
	if strings.Contains(string(newRaw), "/s/pending/") || !strings.Contains(string(newRaw), "/s/tok-1/apps") || !strings.Contains(string(newRaw), "/s/tok-2/apps") || !strings.Contains(string(newRaw), "/s/tok-cold/apps") {
		t.Fatalf("session/new log = %s", newRaw)
	}
	if !strings.Contains(strings.Join(events, ","), "unbind:tok-cold,finish:false::tok-cold") {
		t.Fatalf("events = %v", events)
	}

	// Silent rebind on warm and cold paths swaps in FreshFallbackPrompt.
	for _, warm := range []bool{true, false} {
		capture := filepath.Join(dir, fmt.Sprintf("qp-prompt-%t.json", warm))
		rebindBin := filepath.Join(dir, fmt.Sprintf("qwenpaw-rebind-%t", warm))
		writeTestExecutable(t, rebindBin, []byte(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id" ;;
    *'"method":"session/load"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-rebound"}}\n' "$id" ;;
    *'"method":"session/prompt"'*)
      printf '%s' "$line" > '`+capture+`'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-rebound","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id" ;;
  esac
done
`))
		var p *WarmSessionPool
		if warm {
			p = pool
		}
		b, err := New("qwenpaw", Config{ExecutablePath: rebindBin, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), BuiltinRuntime: true, WarmPool: p})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := b.Execute(context.Background(), "delta prompt", ExecOptions{
			Cwd: dir, ResumeSessionID: "ses-old", ResumeExpected: true,
			ResumeContinuityNotice: "[notice] ", FreshFallbackPrompt: "FULL_BASELINE", Timeout: 10 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		if res := <-sess.Result; res.Status != "completed" {
			t.Fatalf("rebind warm=%t result = %+v", warm, res)
		}
		raw, _ := os.ReadFile(capture)
		var frame struct {
			Params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatal(err)
		}
		if got := frame.Params.Prompt[0].Text; got != "[notice] FULL_BASELINE" {
			t.Fatalf("warm=%t prompt = %q, want [notice] FULL_BASELINE", warm, got)
		}
	}
}
