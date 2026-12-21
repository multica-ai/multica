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

// fakeMcodeWarmScript is a minimal `mcode` fake mirroring the CLI's ACP
// surface: the `acp` subcommand speaks initialize → session/new →
// session/prompt, and initialize advertises loadSession:false unless
// MCAP_LOAD_OK is set so both current load-capable CLIs and older/non-loading
// backends can be exercised cleanly. Each prompt reads the per-turn
// credentials from MULTICA_TASK_ENV_FILE and echoes them into the answer text,
// so tests can assert the overlay plumbing: the static environment must carry
// no token at all (static=EMPTY).
//
// The usage_update snapshot is deliberately larger on turn 1 (5000/500) than
// on every later turn (300/30): the per-process usage accumulator must be
// reset per turn, or turn 2 would report turn 1's maxima.
func fakeMcodeWarmScript(spawnLog, turnFile string) string {
	return `#!/bin/sh
if [ -n "$MCODE_ARGS_FILE" ]; then
  for arg in "$@"; do
    printf '%s\n' "$arg" >> "$MCODE_ARGS_FILE"
  done
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
turn=0
while IFS= read -r line; do
  if [ -n "$MCODE_REQUESTS_FILE" ]; then
    case "$line" in
      *'"method":"initialize"'*) printf 'initialize\n' >> "$MCODE_REQUESTS_FILE";;
      *'"method":"session/load"'*) printf 'session/load\n' >> "$MCODE_REQUESTS_FILE";;
      *'"method":"session/new"'*) printf 'session/new\n' >> "$MCODE_REQUESTS_FILE";;
      *'"method":"session/prompt"'*) printf 'session/prompt\n' >> "$MCODE_REQUESTS_FILE";;
    esac
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      load='false'
      if [ -n "$MCAP_LOAD_OK" ]; then load='true'; fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":%s}}}\n' "$id" "$load"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$MCAP_LOAD_FAIL" ]; then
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
      if [ -n "$MCODE_PROMPT_FAIL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"prompt failed"}}\n' "$id"
        continue
      fi
      if [ -n "$MCODE_PROMPT_NOT_FOUND" ]; then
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

func TestMcodeWarmPoolReuseAndTokenIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeMcode := filepath.Join(dir, "mcode")
	writeTestExecutable(t, fakeMcode, []byte(fakeMcodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	runTurn := func(taskID, token, resumeID, briefHash string) Result {
		t.Helper()
		b, err := New("mcode", Config{
			ExecutablePath: fakeMcode,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         taskID,
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env: map[string]string{
				"MULTICA_TOKEN":        token,
				"MULTICA_TASK_ID":      taskID,
				"MULTICA_AGENT_ID":     "agent-1",
				"MULTICA_WORKSPACE_ID": "ws-1",
			},
		})
		if err != nil {
			t.Fatalf("New(mcode): %v", err)
		}
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:               dir,
			ResumeSessionID:   resumeID,
			WarmPoolBriefHash: briefHash,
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

	// Turn 1: cold spawn, gets parked. Even against a backend omitting
	// loadSession, a warm pool keeps the live process across turns directly.
	r1 := runTurn("task-1", "mat_t1", "", "brief-v1")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if !strings.Contains(r1.Output, "turn=1 token=mat_t1 task=task-1 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 1 output = %q (expected overlay delivery and stripped static env)", r1.Output)
	}
	if u := r1.Usage["unknown"]; u.InputTokens != 5000 || u.OutputTokens != 500 {
		t.Fatalf("Turn 1 usage = %+v, want input=5000 output=500 keyed \"unknown\" (no model reported by session)", u)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// Verify the idle overlay holds NO live token while parked.
	pool.mu.Lock()
	parked := pool.entries[warmPoolKey{provider: "mcode", sessionID: "ses-warm-1"}].proc.(*mcodeWarmProcess)
	envFilePath := parked.taskEnvFile
	pool.mu.Unlock()
	idleData, err := os.ReadFile(envFilePath)
	if err != nil {
		t.Fatalf("read idle task-env.json: %v", err)
	}
	if strings.Contains(string(idleData), "mat_t1") {
		t.Fatalf("idle task-env.json leaked Turn 1 token: %s", string(idleData))
	}

	// Turn 2: warm hit on the SAME process — no session/load needed because
	// the live process already holds the conversation.
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1", "brief-v1")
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
		t.Fatalf("expected 1 mcode spawn across Turn 1 & 2, got %d", n)
	}

	// Turn 3: changing the brief hash must evict the parked process and spawn
	// a fresh one. With ResumeSessionID empty, the next claim starts a fresh
	// session on the new process and the turn counter restarts.
	r3 := runTurn("task-3", "mat_t3", "", "brief-v2")
	if r3.Status != "completed" {
		t.Fatalf("Turn 3 result = %+v", r3)
	}
	if !strings.Contains(r3.Output, "turn=1 token=mat_t3 task=task-3") {
		t.Fatalf("Turn 3 output = %q (expected a fresh process restarting at turn=1)", r3.Output)
	}
	if n := spawnCount(); n != 2 {
		t.Fatalf("expected 2 mcode spawns after the fingerprint change, got %d", n)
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
func TestMcodeWarmFailedTurnNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeMcode := filepath.Join(dir, "mcode")
	writeTestExecutable(t, fakeMcode, []byte(fakeMcodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("mcode", Config{
		ExecutablePath: fakeMcode,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
			"MCODE_PROMPT_FAIL":    "1",
		},
	})
	if err != nil {
		t.Fatalf("New(mcode): %v", err)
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
// was built. Surviving custom args do shape it.
func TestMcodeWarmFingerprintIgnoresResumePointer(t *testing.T) {
	t.Parallel()
	b := &mcodeBackend{cfg: Config{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:    map[string]string{"MULTICA_AGENT_ID": "agent-1"},
	}}
	envMap := map[string]string{"PATH": "/bin", "PWD": "/work"}
	base := ExecOptions{Cwd: "/work", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1"}
	fp1 := b.mcodeWarmFingerprint("mcode", base, envMap)
	fp2 := b.mcodeWarmFingerprint("mcode", ExecOptions{Cwd: "/work", ResumeSessionID: "", WarmPoolBriefHash: "b1"}, envMap)
	if fp1 != fp2 {
		t.Fatal("resume pointer changed the fingerprint")
	}
	withArgs := base
	withArgs.CustomArgs = []string{"--profile", "fast"}
	fp3 := b.mcodeWarmFingerprint("mcode", withArgs, envMap)
	if fp3 == fp1 {
		t.Fatal("custom args change did not change the fingerprint")
	}
	// A volatile credential rides the overlay, not the fingerprint.
	envTok := map[string]string{"PATH": "/bin", "PWD": "/work", "MULTICA_TOKEN": "secret"}
	fp4 := b.mcodeWarmFingerprint("mcode", base, envTok)
	if fp4 != fp1 {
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
func TestMcodeWarmCancelledSetupWithBlockedWriteReturns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	fakeMcode := filepath.Join(dir, "mcode")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":false}}}\n' "$id"
      # The wedge: answer initialize, then stop reading stdin entirely
      # (replace the shell with a sleeper) so the next setup write wedges
      # once the pipe buffer fills.
      exec sleep 30
      ;;
  esac
done
`
	writeTestExecutable(t, fakeMcode, []byte(script))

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
	mcodeWarmExitGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	mcodeWarmTerminateGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	t.Cleanup(func() {
		mcodeWarmExitGraceNanos.Store(0)
		mcodeWarmTerminateGraceNanos.Store(0)
	})

	b, err := New("mcode", Config{
		ExecutablePath: fakeMcode,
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
		t.Fatalf("New(mcode): %v", err)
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

// The eviction a full pool or an idle TTL performs closes the process, and when
// the backend omits loadSession, the cold fallback cannot restore the
// conversation: the resumed turn answers with the same typed rejection the
// one-shot path returns — ResumeRejected with no session id — and the fake saw
// initialize only (the capability gate precedes session/load).
func TestMcodeWarmEvictedSessionColdFallbackStopsBeforePrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requestsFile := filepath.Join(dir, "requests.log")

	fakeMcode := filepath.Join(dir, "mcode")
	writeTestExecutable(t, fakeMcode, []byte(fakeMcodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *mcodeBackend {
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
		b, err := New("mcode", Config{
			ExecutablePath: fakeMcode,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(mcode): %v", err)
		}
		return b.(*mcodeBackend)
	}
	run := func(b *mcodeBackend, resumeID string) Result {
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
	pool.Evict("mcode", "ses-warm-1")

	// Turn 2: resume the evicted session — the capability gate answers with
	// the typed rejection before any session/load reaches the process.
	r2 := run(newBackend(map[string]string{"MCODE_REQUESTS_FILE": requestsFile}), "ses-warm-1")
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

	// The fake saw initialize ONLY: the gate fires before session/load.
	data, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(got) != 1 || got[0] != "initialize" {
		t.Fatalf("requests after the rejected resume = %v; want [initialize] only (capability gate precedes session/load)", got)
	}
	spawns, _ := os.ReadFile(spawnLog)
	if n := strings.Count(strings.TrimSpace(string(spawns)), "\n") + 1; n != 2 {
		t.Fatalf("expected 2 spawns (turn 1 + cold fallback), got %d", n)
	}
}

// Forward compatibility: if a later MCode advertises loadSession, the warm
// cold fallback's session/load runs — and a prompt-time not-found still
// reports ResumeRejected with no session id, the same signal everywhere else.
func TestMcodeWarmLoadCapableSurfacePromptTimeRejection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeMcode := filepath.Join(dir, "mcode")
	writeTestExecutable(t, fakeMcode, []byte(fakeMcodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *mcodeBackend {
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
		b, err := New("mcode", Config{
			ExecutablePath: fakeMcode,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(mcode): %v", err)
		}
		return b.(*mcodeBackend)
	}
	run := func(b *mcodeBackend, resumeID string) Result {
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
	r1 := run(newBackend(map[string]string{"MCAP_LOAD_OK": "1"}), "")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" || pool.Len() != 1 {
		t.Fatalf("Turn 1 = %+v, pool.Len=%d", r1, pool.Len())
	}
	pool.Evict("mcode", "ses-warm-1")

	// Turn 2: the load-capable fallback loads fine, but the runtime refuses
	// the session at prompt time.
	r2 := run(newBackend(map[string]string{"MCAP_LOAD_OK": "1", "MCODE_PROMPT_NOT_FOUND": "1"}), "ses-warm-1")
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
	r3 := run(newBackend(map[string]string{"MCAP_LOAD_OK": "1"}), "")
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

// fakeMcodeWarmConfigScript builds a POSIX fake `mcode` binary that supports
// initialize (loadSession:true), session/new, session/load,
// session/set_config_option (for model + thinkingEffort), and session/prompt,
// recording every JSON-RPC line to requestsLog and every process PID to
// spawnLog.
func fakeMcodeWarmConfigScript(spawnLog, requestsLog string) string {
	return `#!/bin/sh
printf '%s\n' "$$" >> '` + spawnLog + `'
turn=0
while IFS= read -r line; do
  printf '%s\n' "$line" >> '` + requestsLog + `'
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-cfg-1","configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"},{"value":"m:minimax:MiniMax-M3:v:thinking","name":"M3"}]},{"id":"thinkingEffort","category":"thought_level","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"max","name":"Max"}]}]}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$MCODE_CFG_LOAD_MINIMAL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-cfg-1"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-cfg-1","configOptions":[{"id":"model","category":"model","currentValue":"m:minimax:MiniMax-M4:v:thinking","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"},{"value":"m:minimax:MiniMax-M3:v:thinking","name":"M3"}]},{"id":"thinkingEffort","category":"thought_level","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"max","name":"Max"}]}]}}\n' "$id"
      fi
      ;;
    *'"method":"session/set_config_option"'*)
      cid=$(printf '%s' "$line" | sed -n 's/.*"configId":"\([^"]*\)".*/\1/p')
      val=$(printf '%s' "$line" | sed -n 's/.*"value":"\([^"]*\)".*/\1/p')
      if [ "$cid" = "model" ] && [ -n "$MCODE_REJECT_MODEL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Invalid params: Invalid model config value"}}\n' "$id"
        continue
      fi
      model_cur="m:minimax:MiniMax-M4:v:thinking"
      eff_cur="high"
      [ "$cid" = "model" ] && model_cur="$val"
      [ "$cid" = "thinkingEffort" ] && eff_cur="$val"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","category":"model","currentValue":"%s","options":[{"value":"m:minimax:MiniMax-M4:v:thinking","name":"M4"},{"value":"m:minimax:MiniMax-M3:v:thinking","name":"M3"}]},{"id":"thinkingEffort","category":"thought_level","currentValue":"%s","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"},{"value":"max","name":"Max"}]}]}}\n' "$id" "$model_cur" "$eff_cur"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-cfg-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pid=%s turn=%s"}}}}\n' "$$" "$turn"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":120,"outputTokens":40}}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
}

// Warm MCode must apply Model and ThinkingLevel via session/set_config_option
// on first-turn setup (before session/prompt), reject invalid models before
// prompting, ignore foreign model IDs, and attribute usage to the settled model
// on both cold and warm-hit turns.
func TestMcodeWarmAppliesModelAndThinkingConfiguration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	const m4 = "m:minimax:MiniMax-M4:v:thinking"
	const m3 = "m:minimax:MiniMax-M3:v:thinking"

	newPoolAndBackend := func(t *testing.T, extraEnv map[string]string) (string, string, string, *WarmSessionPool, Backend) {
		t.Helper()
		dir := t.TempDir()
		spawnLog := filepath.Join(dir, "spawns.log")
		requestsLog := filepath.Join(dir, "requests.jsonl")
		fakeMcode := filepath.Join(dir, "mcode")
		writeTestExecutable(t, fakeMcode, []byte(fakeMcodeWarmConfigScript(spawnLog, requestsLog)))

		pool := NewWarmSessionPool(WarmSessionPoolConfig{
			IdleTTL: 30 * time.Second,
			MaxIdle: 4,
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		t.Cleanup(func() { pool.Close() })

		env := map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
		}
		for k, v := range extraEnv {
			env[k] = v
		}
		b, err := New("mcode", Config{
			ExecutablePath: fakeMcode,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(mcode): %v", err)
		}
		return dir, spawnLog, requestsLog, pool, b
	}

	run := func(t *testing.T, b Backend, dir string, opts ExecOptions) Result {
		t.Helper()
		opts.Cwd = dir
		if opts.Timeout == 0 {
			opts.Timeout = 10 * time.Second
		}
		sess, err := b.Execute(context.Background(), "hello", opts)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	t.Run("model and thinking applied once and preserved across warm reuse", func(t *testing.T) {
		dir, spawnLog, requestsLog, pool, b := newPoolAndBackend(t, nil)

		r1 := run(t, b, dir, ExecOptions{Model: m3, ThinkingLevel: "low"})
		if r1.Status != "completed" || r1.SessionID != "ses-cfg-1" {
			t.Fatalf("turn 1 = %+v", r1)
		}
		if u, ok := r1.Usage["MiniMax-M3"]; !ok || u.InputTokens != 120 || u.OutputTokens != 40 {
			t.Fatalf("turn 1 usage = %+v, want MiniMax-M3", r1.Usage)
		}

		req1Bytes, err := os.ReadFile(requestsLog)
		if err != nil {
			t.Fatal(err)
		}
		req1 := string(req1Bytes)
		modelAt := strings.Index(req1, `"configId":"model"`)
		effortAt := strings.Index(req1, `"configId":"thinkingEffort"`)
		promptAt := strings.Index(req1, `"method":"session/prompt"`)
		if modelAt < 0 || effortAt < 0 || promptAt < 0 {
			t.Fatalf("missing model/thinking/prompt in turn 1 requests:\n%s", req1)
		}
		if modelAt > effortAt || effortAt > promptAt {
			t.Fatalf("order violation: model=%d effort=%d prompt=%d\n%s", modelAt, effortAt, promptAt, req1)
		}
		if !strings.Contains(req1, `"configId":"model","sessionId":"ses-cfg-1","value":"`+m3+`"`) {
			t.Fatalf("model switch payload missing:\n%s", req1)
		}
		if !strings.Contains(req1, `"configId":"thinkingEffort","sessionId":"ses-cfg-1","value":"low"`) {
			t.Fatalf("thinkingEffort payload missing:\n%s", req1)
		}

		// Warm hit with identical Model + ThinkingLevel reuses the same process,
		// does not re-send set_config_option, and preserves MiniMax-M3 usage.
		r2 := run(t, b, dir, ExecOptions{ResumeSessionID: r1.SessionID, Model: m3, ThinkingLevel: "low"})
		if r2.Status != "completed" {
			t.Fatalf("turn 2 = %+v", r2)
		}
		if u, ok := r2.Usage["MiniMax-M3"]; !ok || u.InputTokens != 120 || u.OutputTokens != 40 {
			t.Fatalf("turn 2 usage = %+v, want MiniMax-M3", r2.Usage)
		}
		if pool.Len() != 1 {
			t.Fatalf("pool.Len() = %d, want 1", pool.Len())
		}
		spawns, _ := os.ReadFile(spawnLog)
		if lines := strings.Split(strings.TrimSpace(string(spawns)), "\n"); len(lines) != 1 {
			t.Fatalf("spawns = %v, want 1", lines)
		}
		reqAll, _ := os.ReadFile(requestsLog)
		if cnt := strings.Count(string(reqAll), `"method":"session/set_config_option"`); cnt != 2 {
			t.Fatalf("set_config_option count across 2 turns = %d, want 2 (1 model + 1 effort on turn 1 only)\n%s", cnt, string(reqAll))
		}
	})

	t.Run("omits thinking effort when ThinkingLevel is empty", func(t *testing.T) {
		dir, _, requestsLog, _, b := newPoolAndBackend(t, nil)
		r := run(t, b, dir, ExecOptions{Model: m4})
		if r.Status != "completed" {
			t.Fatalf("result = %+v", r)
		}
		reqs, _ := os.ReadFile(requestsLog)
		if strings.Contains(string(reqs), `"configId":"thinkingEffort"`) {
			t.Fatalf("unexpected thinkingEffort request when ThinkingLevel is empty:\n%s", string(reqs))
		}
	})

	t.Run("foreign model uses CLI default and keeps confirmed usage", func(t *testing.T) {
		dir, _, requestsLog, _, b := newPoolAndBackend(t, nil)
		r := run(t, b, dir, ExecOptions{Model: "claude-opus-5"})
		if r.Status != "completed" {
			t.Fatalf("result = %+v", r)
		}
		if u, ok := r.Usage["MiniMax-M4"]; !ok || u.InputTokens != 120 {
			t.Fatalf("usage = %+v, want MiniMax-M4 fallback", r.Usage)
		}
		reqs, _ := os.ReadFile(requestsLog)
		if strings.Contains(string(reqs), `"method":"session/set_config_option"`) {
			t.Fatalf("foreign model should not call session/set_config_option:\n%s", string(reqs))
		}
	})

	t.Run("rejected model stops before prompt and never parks", func(t *testing.T) {
		dir, _, requestsLog, pool, b := newPoolAndBackend(t, map[string]string{"MCODE_REJECT_MODEL": "1"})
		r := run(t, b, dir, ExecOptions{Model: "m:minimax:MiniMax-M4:v:bogus"})
		if r.Status != "failed" {
			t.Fatalf("result = %+v, want failed", r)
		}
		if r.SessionID != "" {
			t.Fatalf("SessionID = %q, want empty on rejected model", r.SessionID)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
		for _, want := range []string{"m:minimax:MiniMax-M4:v:bogus", "Invalid model config value", "pick another model or clear it"} {
			if !strings.Contains(r.Error, want) {
				t.Fatalf("error = %q, missing %q", r.Error, want)
			}
		}
		reqs, _ := os.ReadFile(requestsLog)
		if strings.Contains(string(reqs), `"method":"session/prompt"`) {
			t.Fatalf("rejected model must not reach session/prompt:\n%s", string(reqs))
		}
	})
}

// mcodeWarmFingerprint must include both Model and ThinkingLevel so a claim
// changing either setting evicts the parked process, loads the session onto a
// fresh process, and applies the new configuration before prompting.
func TestMcodeWarmFingerprintTracksModelAndThinking(t *testing.T) {
	const m4 = "m:minimax:MiniMax-M4:v:thinking"
	const m3 = "m:minimax:MiniMax-M3:v:thinking"

	bUnit := &mcodeBackend{cfg: Config{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:    map[string]string{"MULTICA_AGENT_ID": "agent-1"},
	}}
	envMap := map[string]string{"PATH": "/bin", "PWD": "/work"}
	base := ExecOptions{Cwd: "/work", Model: m4, ThinkingLevel: "low", WarmPoolBriefHash: "b1"}
	fpBase := bUnit.mcodeWarmFingerprint("mcode", base, envMap)
	withOtherModel := base
	withOtherModel.Model = m3
	if bUnit.mcodeWarmFingerprint("mcode", withOtherModel, envMap) == fpBase {
		t.Fatal("Model change did not change mcodeWarmFingerprint")
	}
	withOtherThinking := base
	withOtherThinking.ThinkingLevel = "high"
	if bUnit.mcodeWarmFingerprint("mcode", withOtherThinking, envMap) == fpBase {
		t.Fatal("ThinkingLevel change did not change mcodeWarmFingerprint")
	}

	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	requestsLog := filepath.Join(dir, "requests.jsonl")
	fakeMcode := filepath.Join(dir, "mcode")
	writeTestExecutable(t, fakeMcode, []byte(fakeMcodeWarmConfigScript(spawnLog, requestsLog)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("mcode", Config{
		ExecutablePath: fakeMcode,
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
		t.Fatalf("New(mcode): %v", err)
	}

	run := func(resumeID, model, thinking string) Result {
		t.Helper()
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:             dir,
			ResumeSessionID: resumeID,
			Model:           model,
			ThinkingLevel:   thinking,
			Timeout:         10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	// Turn 1: parks PID1 with (m4, low).
	r1 := run("", m4, "low")
	if r1.Status != "completed" || r1.SessionID != "ses-cfg-1" {
		t.Fatalf("turn 1 = %+v", r1)
	}
	// Turn 2: unchanged config reuses PID1 without session/load or set_config_option.
	r2 := run(r1.SessionID, m4, "low")
	if r2.Status != "completed" || !strings.Contains(r2.Output, "turn=2") {
		t.Fatalf("turn 2 = %+v, want same-process turn=2", r2)
	}
	// Turn 3: ThinkingLevel change evicts PID1, spawns PID2, loads session once, reconfigures.
	r3 := run(r1.SessionID, m4, "high")
	if r3.Status != "completed" || !strings.Contains(r3.Output, "turn=1") {
		t.Fatalf("turn 3 = %+v, want fresh process turn=1", r3)
	}
	// Turn 4: Model change evicts PID2, spawns PID3, loads session once, switches to m3.
	r4 := run(r1.SessionID, m3, "high")
	if r4.Status != "completed" || !strings.Contains(r4.Output, "turn=1") {
		t.Fatalf("turn 4 = %+v, want fresh process turn=1", r4)
	}
	if _, ok := r4.Usage["MiniMax-M3"]; !ok {
		t.Fatalf("turn 4 usage = %+v, want MiniMax-M3", r4.Usage)
	}

	spawnsRaw, _ := os.ReadFile(spawnLog)
	spawns := strings.Split(strings.TrimSpace(string(spawnsRaw)), "\n")
	if len(spawns) != 3 {
		t.Fatalf("spawns = %v, want 3 distinct PIDs across config changes", spawns)
	}
	if spawns[0] == spawns[1] || spawns[1] == spawns[2] || spawns[0] == spawns[2] {
		t.Fatalf("expected distinct PIDs on eviction, got %v", spawns)
	}
	reqsRaw, _ := os.ReadFile(requestsLog)
	if loads := strings.Count(string(reqsRaw), `"method":"session/load"`); loads != 2 {
		t.Fatalf("session/load count = %d, want 2 (turn 3 and turn 4)\n%s", loads, string(reqsRaw))
	}
	if !strings.Contains(string(reqsRaw), `"configId":"thinkingEffort","sessionId":"ses-cfg-1","value":"high"`) ||
		!strings.Contains(string(reqsRaw), `"configId":"model","sessionId":"ses-cfg-1","value":"`+m3+`"`) {
		t.Fatalf("reconfigured model/thinking payloads missing:\n%s", string(reqsRaw))
	}
}

func TestMcodeWarmGHShimPrepareSessionMCPAndFreshFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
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
	fakeMcode := filepath.Join(dir, "mcode")
	writeTestExecutable(t, fakeMcode, []byte(`#!/bin/sh
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-mc-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-mc-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      shim_out=$("$MULTICA_GH_PATH" auth status 2>&1)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-mc-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s|static_gh=%s|shim=%s"}}}}\n' "$turn" "${GH_TOKEN:-EMPTY}" "$shim_out"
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
		b, err := New("mcode", Config{
			ExecutablePath: fakeMcode,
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
	r1 := run(pool, "tok-1", "ghs_mc1", "", "b1", pendingCfg)
	if r1.Status != "completed" || !r1.Parked || !strings.Contains(r1.Output, "static_gh=EMPTY|") || !strings.Contains(r1.Output, "env_gh=ghs_mc1") {
		t.Fatalf("turn 1 = %+v", r1)
	}
	r2 := run(pool, "tok-1", "ghs_mc2", "ses-mc-1", "b1", tok1Cfg)
	if r2.Status != "completed" || !r2.Parked || !strings.Contains(r2.Output, "turn=2|") || !strings.Contains(r2.Output, "env_gh=ghs_mc2") {
		t.Fatalf("turn 2 = %+v", r2)
	}
	r3 := run(pool, "tok-2", "ghs_mc3", "ses-mc-1", "b2", tok1Cfg)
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
	if len(gotEvicted) != 1 || gotEvicted[0] != "mcode:ses-mc-1" {
		t.Fatalf("evicted = %v, want [mcode:ses-mc-1]", gotEvicted)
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
		capture := filepath.Join(dir, fmt.Sprintf("mc-prompt-%t.json", warm))
		rebindBin := filepath.Join(dir, fmt.Sprintf("mcode-rebind-%t", warm))
		writeTestExecutable(t, rebindBin, []byte(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id" ;;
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
		b, err := New("mcode", Config{ExecutablePath: rebindBin, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), BuiltinRuntime: true, WarmPool: p})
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
