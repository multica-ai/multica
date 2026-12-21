package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeOpencodeWarmScript is a minimal `opencode` fake: the `acp` subcommand
// speaks the slice of ACP the warm transport drives (initialize → session/new
// → optional set_model → session/prompt), the `export` subcommand dumps one
// assistant message per prompted turn. Each prompt reads the per-turn
// credentials from MULTICA_TASK_ENV_FILE and echoes them into the answer
// text, so tests can assert the overlay plumbing: the static environment must
// carry no token at all (static=EMPTY).
func fakeOpencodeWarmScript(spawnLog, turnFile string) string {
	return `#!/bin/sh
if [ "$1" != "acp" ]; then
  # export mode: export <sessionId> [--sanitize]
  n=0
  if [ -f "` + turnFile + `" ]; then n=$(cat "` + turnFile + `"); fi
  if [ "$n" -gt 0 ]; then
    in=$((n * 100)); out=$((n * 10))
    printf '{"messages":[{"role":"assistant","time":{"created":%s},"tokens":{"input":%d,"output":%d}}]}\n' "$((${NOW_MS}999))" "$in" "$out"
  else
    printf '{"messages":[]}\n'
  fi
  exit 0
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
turn=0
while IFS= read -r line; do
  if [ -n "$OC_REQUESTS_FILE" ]; then
    case "$line" in
      *'"method":"initialize"'*) printf 'initialize\n' >> "$OC_REQUESTS_FILE";;
      *'"method":"session/new"'*) printf 'session/new\n' >> "$OC_REQUESTS_FILE";;
      *'"method":"session/load"'*) printf 'session/load\n' >> "$OC_REQUESTS_FILE";;
      *'"method":"session/prompt"'*) printf 'session/prompt\n' >> "$OC_REQUESTS_FILE";;
    esac
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$OC_LOAD_FAIL" ]; then
        # A real runtime refuses to restore a session it no longer has; the
        # daemon must stop instead of opening a look-alike continuation.
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"ACP session not found","data":{"sessionId":"ses-warm-1"}}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1"}}\n' "$id"
      fi
      ;;
    *'"method":"session/set_model"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '%s' "$turn" > "` + turnFile + `"
      tok=$(sed -n 's/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      tid=$(sed -n 's/.*"MULTICA_TASK_ID":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      static_tok="${MULTICA_TOKEN:-EMPTY}"
      static_task="${MULTICA_TASK_ID:-EMPTY}"
      if [ -n "$OC_PROMPT_FAIL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"prompt failed"}}\n' "$id"
        continue
      fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s token=%s task=%s static=%s/%s"}}}}\n' "$turn" "$tok" "$tid" "$static_tok" "$static_task"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":%d,"outputTokens":%d}}}\n' "$id" $((turn * 100)) $((turn * 10))
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`
}

func TestOpencodeWarmPoolReuseAndTokenIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	// NOW_MS anchors the export timestamps past the turn clock: the export's
	// per-turn messages must always fall inside the window the usage reader
	// filters on (created >= turnStart).
	os.Setenv("NOW_MS", "170000000000")
	t.Cleanup(func() { os.Unsetenv("NOW_MS") })

	fakeOpencode := filepath.Join(dir, "opencode")
	writeTestExecutable(t, fakeOpencode, []byte(fakeOpencodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	runTurn := func(taskID, token, resumeID, briefHash string) Result {
		t.Helper()
		b, err := New("opencode", Config{
			ExecutablePath: fakeOpencode,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         taskID,
			BuiltinRuntime: true,
			CLIVersion:     "1.19.4",
			WarmPool:       pool,
			Env: map[string]string{
				"MULTICA_TOKEN":        token,
				"MULTICA_TASK_ID":      taskID,
				"MULTICA_AGENT_ID":     "agent-1",
				"MULTICA_WORKSPACE_ID": "ws-1",
			},
		})
		if err != nil {
			t.Fatalf("New(opencode): %v", err)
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

	// Turn 1: cold spawn, gets parked.
	r1 := runTurn("task-1", "mat_turn_1", "", "brief-v1")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if !strings.Contains(r1.Output, "turn=1 token=mat_turn_1 task=task-1 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 1 output = %q (expected overlay delivery and stripped static env)", r1.Output)
	}
	if u := r1.Usage["unknown"]; u.InputTokens != 100 || u.OutputTokens != 10 {
		t.Fatalf("Turn 1 usage = %+v, want input=100 output=10", u)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// Verify the idle overlay holds NO live token while parked.
	pool.mu.Lock()
	parked := pool.entries[warmPoolKey{provider: "opencode", sessionID: "ses-warm-1"}].proc.(*opencodeWarmProcess)
	envFilePath := parked.taskEnvFile
	pool.mu.Unlock()
	idleData, err := os.ReadFile(envFilePath)
	if err != nil {
		t.Fatalf("read idle task-env.json: %v", err)
	}
	if strings.Contains(string(idleData), "mat_turn_1") {
		t.Fatalf("idle task-env.json leaked Turn 1 token: %s", string(idleData))
	}

	// Turn 2: warm hit on the SAME process with Turn 2's fresh overlay token.
	r2 := runTurn("task-2", "mat_turn_2", "ses-warm-1", "brief-v1")
	if r2.Status != "completed" || r2.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	if !strings.Contains(r2.Output, "turn=2 token=mat_turn_2 task=task-2 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 2 output = %q (expected same process turn=2 with fresh token)", r2.Output)
	}
	if u := r2.Usage["unknown"]; u.InputTokens != 200 || u.OutputTokens != 20 {
		t.Fatalf("Turn 2 usage = %+v, want input=200 output=20", u)
	}
	if n := spawnCount(); n != 1 {
		t.Fatalf("expected 1 opencode spawn across Turn 1 & 2, got %d", n)
	}

	// Turn 3: changing the brief hash must evict the parked process and spawn
	// a fresh one; the turn counter restarts.
	r3 := runTurn("task-3", "mat_turn_3", "ses-warm-1", "brief-v2")
	if r3.Status != "completed" {
		t.Fatalf("Turn 3 result = %+v", r3)
	}
	if !strings.Contains(r3.Output, "turn=1 token=mat_turn_3 task=task-3") {
		t.Fatalf("Turn 3 output = %q (expected a fresh process restarting at turn=1)", r3.Output)
	}
	if n := spawnCount(); n != 2 {
		t.Fatalf("expected 2 opencode spawns after the fingerprint change, got %d", n)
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
func TestOpencodeWarmFailedTurnNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	os.Setenv("NOW_MS", "170000000000")
	t.Cleanup(func() { os.Unsetenv("NOW_MS") })

	fakeOpencode := filepath.Join(dir, "opencode")
	writeTestExecutable(t, fakeOpencode, []byte(fakeOpencodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("opencode", Config{
		ExecutablePath: fakeOpencode,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		CLIVersion:     "1.19.4",
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_turn_1",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
			"OC_PROMPT_FAIL":       "1",
		},
	})
	if err != nil {
		t.Fatalf("New(opencode): %v", err)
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

// The warm gate holds the claim to the same eligibility contract the one-shot
// ACP transport enforces: no pool, or a claim that opencodeUsesACP rejects
// (custom profile, custom_args, forced run transport) must never spawn a
// pooled process.
func TestOpencodeWarmGateMatchesACPTransportGate(t *testing.T) {
	t.Parallel()
	base := func() Config {
		return Config{BuiltinRuntime: true, CLIVersion: "1.19.4"}
	}
	if useACP, reason := opencodeUsesACP(base(), ExecOptions{}); !useACP {
		t.Fatalf("baseline claim rejected by the ACP gate: %s", reason)
	}
	withPool := base()
	withPool.WarmPool = NewWarmSessionPool(WarmSessionPoolConfig{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer withPool.WarmPool.Close()
	if useACP, reason := opencodeUsesACP(withPool, ExecOptions{CustomArgs: []string{"--agent", "plan"}}); useACP {
		t.Fatalf("custom_args claim must stay on the run transport: %s", reason)
	}
}

// The fingerprint must not move between turns of the same conversation: the
// resume pointer selects the conversation, it is not part of how the process
// was built.
func TestOpencodeWarmFingerprintIgnoresResumePointer(t *testing.T) {
	t.Parallel()
	b := &opencodeBackend{cfg: Config{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:    map[string]string{"MULTICA_AGENT_ID": "agent-1"},
	}}
	envMap := map[string]string{"PATH": "/bin", "PWD": "/work"}
	fp1 := b.opencodeWarmFingerprint("opencode", ExecOptions{Cwd: "/work", Model: "m", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1"}, envMap)
	fp2 := b.opencodeWarmFingerprint("opencode", ExecOptions{Cwd: "/work", Model: "m", ResumeSessionID: "", WarmPoolBriefHash: "b1"}, envMap)
	if fp1 != fp2 {
		t.Fatal("resume pointer changed the fingerprint")
	}
	fp3 := b.opencodeWarmFingerprint("opencode", ExecOptions{Cwd: "/work", Model: "other", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1"}, envMap)
	if fp3 == fp1 {
		t.Fatal("model change did not change the fingerprint")
	}
	// A volatile credential rides the overlay, not the fingerprint.
	envTok := map[string]string{"PATH": "/bin", "PWD": "/work", "MULTICA_TOKEN": "secret"}
	fp4 := b.opencodeWarmFingerprint("opencode", ExecOptions{Cwd: "/work", Model: "m", WarmPoolBriefHash: "b1"}, envTok)
	if fp4 != fp1 {
		t.Fatal("volatile task env leaked into the fingerprint")
	}
}

// A turn cancelled while a synchronous setup write is wedged must return
// promptly: the stdin-close guard stays armed across the WHOLE setup (QA
// regression — an initialize-only guard let a blocked session/new write hold
// the turn until the CLI exited on its own). The fake answers initialize and
// then stops reading stdin entirely; a 1MiB MCP payload wedges the
// session/new write past the pipe buffer, and the run is cancelled 100ms in.
func TestOpencodeWarmCancelledSetupWithBlockedWriteReturns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	fakeOpencode := filepath.Join(dir, "opencode")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id"
      # The wedge: answer initialize, then stop reading stdin entirely
      # (replace the shell with a sleeper) so the next setup write wedges
      # once the pipe buffer fills.
      exec sleep 30
      ;;
  esac
done
`
	writeTestExecutable(t, fakeOpencode, []byte(script))

	// ~1MiB of local MCP servers: every entry survives the capability filter
	// (local entries carry no transport type), so the session/new write is
	// far larger than the pipe buffer.
	var b strings.Builder
	b.WriteString(`{"mcpServers":{"`)
	for i := 0; i < 9000; i++ {
		if i > 0 {
			b.WriteString(`,"`)
		}
		b.WriteString(fmt.Sprintf("srv%04d", i))
		b.WriteString(`":{"command":"node","args":["s.js","` + strings.Repeat("x", 90) + `"],"env":{"K":"` + strings.Repeat("v", 10) + `"}}`)
	}
	b.WriteString(`}}`)
	bigMcp := json.RawMessage(b.String())
	if len(bigMcp) < 900_000 {
		t.Fatalf("mcp payload too small to wedge the pipe: %d bytes", len(bigMcp))
	}

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	cfg := Config{
		ExecutablePath: fakeOpencode,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		CLIVersion:     "2.2.0",
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
		},
	}
	// Sanity: the V2 env build must not refuse the MCP config before the
	// turn starts (the MCP rides session/new, not the environment).
	if _, err := openCodeEnvironment(cfg, ExecOptions{Cwd: dir}); err != nil {
		t.Fatalf("openCodeEnvironment refused the V2 run: %v", err)
	}

	bk, err := New("opencode", cfg)
	if err != nil {
		t.Fatalf("New(opencode): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	sess, err := bk.Execute(ctx, "hello", ExecOptions{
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
	if elapsed > 8*time.Second {
		t.Fatalf("cancelled setup took %s to return; the blocked session/new write was not released (want <8s, ~3s)", elapsed)
	}
	if res.Status != "timeout" && res.Status != "failed" && res.Status != "aborted" {
		t.Fatalf("cancelled setup result = %+v", res)
	}
}

// A good turn gets evicted from the pool, and the cold fallback cannot
// restore the conversation: the turn must stop before sending a prompt —
// never open a fresh session that only looks like a continuation. Kept
// separate from TestOpencodeWarmFailedTurnNotParked, whose process is
// discarded after a prompt was already answered by the runtime; here nothing
// is ever prompted, and the daemon receives ResumeRejected so it can drop the
// pointer and retry as an explicitly fresh session.
func TestOpencodeWarmEvictedSessionColdFallbackStopsBeforePrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requestsFile := filepath.Join(dir, "requests.log")
	os.Setenv("NOW_MS", "170000000000")
	t.Cleanup(func() { os.Unsetenv("NOW_MS") })

	fakeOpencode := filepath.Join(dir, "opencode")
	writeTestExecutable(t, fakeOpencode, []byte(fakeOpencodeWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *opencodeBackend {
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
		b, err := New("opencode", Config{
			ExecutablePath: fakeOpencode,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			CLIVersion:     "1.19.4",
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(opencode): %v", err)
		}
		return b.(*opencodeBackend)
	}
	run := func(b *opencodeBackend, resumeID string) Result {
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

	// The eviction a full pool or an idle TTL performs: the parked process is
	// closed and the entry is gone.
	pool.Evict("opencode", "ses-warm-1")
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after evict = %d, want 0", pool.Len())
	}

	// Turn 2: resume the evicted session, but the runtime can no longer
	// restore it (OC_LOAD_FAIL).
	r2 := run(newBackend(map[string]string{"OC_LOAD_FAIL": "1", "OC_REQUESTS_FILE": requestsFile}), "ses-warm-1")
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

	// The fake saw initialize + session/load, and NOTHING after: no prompt,
	// no second session/new — the turn stopped before any conversation was
	// opened.
	data, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(got) != 2 || got[0] != "initialize" || got[1] != "session/load" {
		t.Fatalf("requests after the rejected resume = %v; want [initialize session/load] only (no prompt, no fresh session)", got)
	}
	spawns, _ := os.ReadFile(spawnLog)
	if n := strings.Count(strings.TrimSpace(string(spawns)), "\n") + 1; n != 2 {
		t.Fatalf("expected 2 spawns (turn 1 + cold fallback), got %d", n)
	}
}

// Cancelling an active follow-up turn on a parked warm OpenCode process must
// target the reused process, send session/cancel, report aborted, leave the
// pool empty, reap the process (including after opencodeACPCancelGrace when
// unresponsive), and recover on turn 3 via session/load on a fresh process.
func TestOpencodeWarmFollowUpCancellationLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	opencodeTerminateGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	t.Cleanup(func() { opencodeTerminateGraceNanos.Store(0) })

	cases := []struct {
		name string
		mode string // ack | unresponsive
	}{
		{name: "cancelled_ack", mode: "ack"},
		{name: "unresponsive_cancel", mode: "unresponsive"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			spawnLog := filepath.Join(dir, "spawns.log")
			requestsLog := filepath.Join(dir, "requests.log")
			fakeOpencode := filepath.Join(dir, "opencode")

			os.Setenv("NOW_MS", "170000000000")
			t.Cleanup(func() { os.Unsetenv("NOW_MS") })

			script := `#!/bin/sh
if [ "$1" != "acp" ]; then
  printf '{"messages":[]}\n'
  exit 0
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
loaded=0
prompts=0
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf 'pid=%s method=initialize\n' "$$" >> '` + requestsLog + `'
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf 'pid=%s method=session/new\n' "$$" >> '` + requestsLog + `'
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-oc-cancel-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      loaded=1
      printf 'pid=%s method=session/load\n' "$$" >> '` + requestsLog + `'
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-oc-cancel-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      prompts=$((prompts + 1))
      printf 'pid=%s method=session/prompt\n' "$$" >> '` + requestsLog + `'
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      if [ "$loaded" -eq 1 ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-oc-cancel-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn-3-recovered"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":20,"outputTokens":5}}}\n' "$id"
      elif [ "$prompts" -eq 1 ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-oc-cancel-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn-1-ok"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":3}}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-oc-cancel-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"waiting-for-cancel"}}}}\n'
        while IFS= read -r cancel_line; do
          case "$cancel_line" in
            *'"method":"session/cancel"'*)
              printf 'pid=%s method=session/cancel\n' "$$" >> '` + requestsLog + `'
              if [ "` + tc.mode + `" = "ack" ]; then
                printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}\n' "$id"
                break
              else
                while sleep 0.2; do :; done
              fi
              ;;
          esac
        done
      fi
      ;;
  esac
done
`
			writeTestExecutable(t, fakeOpencode, []byte(script))

			pool := NewWarmSessionPool(WarmSessionPoolConfig{
				IdleTTL: 30 * time.Second,
				MaxIdle: 4,
				Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			t.Cleanup(func() { pool.Close() })

			newBackend := func(taskID string) Backend {
				t.Helper()
				b, err := New("opencode", Config{
					ExecutablePath: fakeOpencode,
					Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
					TaskID:         taskID,
					BuiltinRuntime: true,
					CLIVersion:     "1.19.4",
					WarmPool:       pool,
					Env: map[string]string{
						"MULTICA_TOKEN":        "mat_x",
						"MULTICA_TASK_ID":      taskID,
						"MULTICA_AGENT_ID":     "agent-1",
						"MULTICA_WORKSPACE_ID": "ws-1",
					},
				})
				if err != nil {
					t.Fatalf("New(opencode): %v", err)
				}
				return b
			}

			readFile := func(path string) string {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					if os.IsNotExist(err) {
						return ""
					}
					t.Fatal(err)
				}
				return string(data)
			}

			// Turn 1: cold spawn, parks PID1.
			s1, err := newBackend("task-1").Execute(context.Background(), "turn-1", ExecOptions{
				Cwd:     dir,
				Timeout: 10 * time.Second,
			})
			if err != nil {
				t.Fatalf("turn 1 Execute: %v", err)
			}
			for range s1.Messages {
			}
			r1 := <-s1.Result
			if r1.Status != "completed" || r1.SessionID != "ses-oc-cancel-1" || pool.Len() != 1 {
				t.Fatalf("turn 1 = %+v, pool.Len=%d", r1, pool.Len())
			}

			spawns1 := strings.Fields(readFile(spawnLog))
			if len(spawns1) != 1 {
				t.Fatalf("spawns after turn 1 = %v, want 1", spawns1)
			}
			pid1 := spawns1[0]

			// Turn 2: warm hit on PID1, cancel deterministically after streaming begins.
			ctx2, cancel2 := context.WithCancel(context.Background())
			defer cancel2()
			s2, err := newBackend("task-2").Execute(ctx2, "turn-2", ExecOptions{
				Cwd:             dir,
				ResumeSessionID: r1.SessionID,
				Timeout:         15 * time.Second,
			})
			if err != nil {
				t.Fatalf("turn 2 Execute: %v", err)
			}
			cancelled := false
			for msg := range s2.Messages {
				if msg.Type == MessageText && strings.Contains(msg.Content, "waiting-for-cancel") && !cancelled {
					cancelled = true
					cancel2()
				}
			}
			if !cancelled {
				t.Fatal("did not observe streaming text message before turn 2 ended")
			}
			r2 := <-s2.Result
			if r2.Status != "aborted" {
				t.Fatalf("turn 2 result = %+v, want status=aborted", r2)
			}
			if pool.Len() != 0 {
				t.Fatalf("pool.Len() after aborted turn 2 = %d, want 0", pool.Len())
			}

			reaped := false
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if exec.Command("kill", "-0", pid1).Run() != nil {
					reaped = true
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if !reaped {
				t.Fatalf("original warm process pid=%s remained alive after turn 2 abort", pid1)
			}

			reqs2 := readFile(requestsLog)
			if !strings.Contains(reqs2, "pid="+pid1+" method=session/cancel") {
				t.Fatalf("expected session/cancel on reused pid=%s, requests:\n%s", pid1, reqs2)
			}
			if gotPrompts := strings.Count(reqs2, "pid="+pid1+" method=session/prompt"); gotPrompts != 2 {
				t.Fatalf("expected 2 prompts on pid=%s, got %d\n%s", pid1, gotPrompts, reqs2)
			}

			// Turn 3: fresh process, session/load once, completes normally.
			s3, err := newBackend("task-3").Execute(context.Background(), "turn-3", ExecOptions{
				Cwd:             dir,
				ResumeSessionID: r1.SessionID,
				Timeout:         10 * time.Second,
			})
			if err != nil {
				t.Fatalf("turn 3 Execute: %v", err)
			}
			for range s3.Messages {
			}
			r3 := <-s3.Result
			if r3.Status != "completed" || r3.Output != "turn-3-recovered" {
				t.Fatalf("turn 3 = %+v, want completed with turn-3-recovered only", r3)
			}
			spawnsAll := strings.Fields(readFile(spawnLog))
			if len(spawnsAll) != 2 || spawnsAll[0] != pid1 || spawnsAll[1] == pid1 {
				t.Fatalf("spawns = %v, want [pid1, pid2!=pid1]", spawnsAll)
			}
			pid2 := spawnsAll[1]
			reqsAll := readFile(requestsLog)
			if loads := strings.Count(reqsAll, "method=session/load"); loads != 1 || !strings.Contains(reqsAll, "pid="+pid2+" method=session/load") {
				t.Fatalf("expected exactly one session/load on pid=%s, requests:\n%s", pid2, reqsAll)
			}
		})
	}
}

func TestOpencodeWarmGHShimRotationAndColdRunFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	realGHDir := filepath.Join(dir, "real-gh")
	if err := os.MkdirAll(realGHDir, 0o700); err != nil {
		t.Fatal(err)
	}
	realGH := filepath.Join(realGHDir, "gh")
	writeTestExecutable(t, realGH, []byte("#!/bin/sh\necho real-gh-called\n"))
	fakeCLI := filepath.Join(dir, "fake-multica")
	writeTestExecutable(t, fakeCLI, []byte(`#!/bin/sh
if [ -n "$MULTICA_TASK_ENV_FILE" ]; then
  tok=$(sed -n 's/.*"GH_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
  printf 'arg1=%s arg2=%s env_gh=%s\n' "$1" "$2" "${tok:-EMPTY}"
else
  printf 'arg1=%s env_gh=%s\n' "$1" "${GH_TOKEN:-EMPTY}"
fi
`))

	fakeOC := filepath.Join(dir, "opencode")
	writeTestExecutable(t, fakeOC, []byte(`#!/bin/sh
if [ "$1" = "export" ]; then
  printf '{"messages":[{"info":{"role":"assistant","time":{"created":%s000},"tokens":{"input":10,"output":2}}}]}\n' "$(date +%s)"
  exit 0
fi
if [ "$1" = "run" ]; then
  cat >/dev/null
  shim_out=$(PATH="`+realGHDir+`:$PATH" "$MULTICA_GH_PATH" auth status 2>&1)
  printf '{"type":"step_start","timestamp":1000,"sessionID":"ses_run_1","part":{"type":"step-start"}}\n'
  printf '{"type":"text","timestamp":1001,"sessionID":"ses_run_1","part":{"type":"text","text":"cfg=%s|shim=%s"}}\n' "${GH_CONFIG_DIR:-EMPTY}" "$shim_out"
  printf '{"type":"step_finish","timestamp":1002,"sessionID":"ses_run_1","part":{"type":"step-finish","reason":"stop"}}\n'
  exit 0
fi
printf '%s\n' "$$" >> '`+spawnLog+`'
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-oc-gh-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      shim_out=$("$MULTICA_GH_PATH" auth status 2>&1)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-oc-gh-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s|static_gh=%s|cfg=%s|shim=%s"}}}}\n' "$turn" "${GH_TOKEN:-EMPTY}" "${GH_CONFIG_DIR:-EMPTY}" "$shim_out"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
  esac
done
`))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	t.Setenv("GH_TOKEN", "ghp_host_leak")
	t.Setenv("GH_CONFIG_DIR", "/host/gh-config")
	t.Setenv("PATH", realGHDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	run := func(version, taskID, ghToken, resumeID string) Result {
		t.Helper()
		b, err := New("opencode", Config{
			ExecutablePath: fakeOC,
			CLIVersion:     version,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env: map[string]string{
				"MULTICA_TOKEN":        "mat_" + taskID,
				"MULTICA_TASK_ID":      taskID,
				"MULTICA_CLI_PATH":     fakeCLI,
				ManagedGHAuthEnv:       "1",
				"GH_TOKEN":             ghToken,
				"MULTICA_AGENT_ID":     "agent-1",
				"MULTICA_WORKSPACE_ID": "ws-1",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := b.Execute(context.Background(), "hello", ExecOptions{
			Cwd:               dir,
			ResumeSessionID:   resumeID,
			WarmPoolBriefHash: "brief-gh",
			Timeout:           10 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}

	// Warm ACP 1.15.0: rotating GH_TOKEN reuses the same process and clears on idle.
	r1 := run("1.15.0", "t1", "ghs_oc_1", "")
	if r1.Status != "completed" || !r1.Parked {
		t.Fatalf("turn 1 = %+v, want completed & parked", r1)
	}
	if !strings.Contains(r1.Output, "turn=1|static_gh=EMPTY|") ||
		strings.Contains(r1.Output, "/host/gh-config") ||
		!strings.Contains(r1.Output, "arg1="+GHRelayHelperArg+" arg2="+realGH+" env_gh=ghs_oc_1") {
		t.Fatalf("turn 1 output = %q", r1.Output)
	}
	pool.mu.Lock()
	proc := pool.entries[warmPoolKey{provider: "opencode", sessionID: "ses-oc-gh-1"}].proc.(*opencodeWarmProcess)
	envFile := proc.taskEnvFile
	pool.mu.Unlock()
	t.Setenv(TaskEnvFileEnv, envFile)
	if code := RunGHRelay([]string{realGH, "auth", "status"}); code == 0 {
		t.Fatal("RunGHRelay must fail closed while opencode process is idle")
	}

	r2 := run("1.15.0", "t2", "ghs_oc_2", "ses-oc-gh-1")
	if r2.Status != "completed" || !r2.Parked || !strings.Contains(r2.Output, "turn=2|static_gh=EMPTY|") || !strings.Contains(r2.Output, "env_gh=ghs_oc_2") {
		t.Fatalf("turn 2 = %+v", r2)
	}
	data, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatal(err)
	}
	if spawns := strings.Fields(string(data)); len(spawns) != 1 {
		t.Fatalf("expected 1 warm spawn across rotating GH_TOKEN, got %v", spawns)
	}

	// Cold run fallback (1.2.15) with WarmPool enabled still gets isolated GH env.
	rRun := run("1.2.15", "t-run", "ghs_oc_run", "")
	if rRun.Status != "completed" || rRun.Parked {
		t.Fatalf("cold run fallback = %+v", rRun)
	}
	if strings.Contains(rRun.Output, "/host/gh-config") || !strings.Contains(rRun.Output, "arg1=gh env_gh=ghs_oc_run") {
		t.Fatalf("cold run fallback output = %q", rRun.Output)
	}
}

func TestOpencodeWarmPrepareSessionMCPV1V2OnEvictAndColdCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	for _, tc := range []struct {
		name    string
		version string
		checkV1 bool
	}{
		{name: "opencode 1.x updates OPENCODE_CONFIG_CONTENT", version: "1.15.0", checkV1: true},
		{name: "opencode 2.x updates session/new mcpServers", version: "2.2.0", checkV1: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			newLog := filepath.Join(dir, "session-new.log")
			envLog := filepath.Join(dir, "env.log")
			fakeOC := filepath.Join(dir, "opencode")
			writeTestExecutable(t, fakeOC, []byte(`#!/bin/sh
if [ "$1" = "export" ] || [ "$1" = "session" ]; then
  printf '{"messages":[{"info":{"role":"assistant","time":{"created":%s000},"tokens":{"input":10,"output":2}}}]}\n' "$(date +%s)"
  exit 0
fi
printf '%s\n' "${OPENCODE_CONFIG_CONTENT:-EMPTY}" >> '`+envLog+`'
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-oc-mcp-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-oc-mcp-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-oc-mcp-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s"}}}}\n' "$turn"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
  esac
done
`))

			var evicted []string
			pool := NewWarmSessionPool(WarmSessionPoolConfig{
				IdleTTL: 30 * time.Second,
				MaxIdle: 4,
				Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
				OnEvict: func(provider, sessionID string) {
					evicted = append(evicted, provider+":"+sessionID)
				},
			})
			t.Cleanup(func() { pool.Close() })

			var events []string
			var prepareHits []bool
			run := func(p *WarmSessionPool, tok, resumeID, briefHash string, tentativeCfg json.RawMessage) Result {
				t.Helper()
				b, err := New("opencode", Config{
					ExecutablePath: fakeOC,
					CLIVersion:     tc.version,
					Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
					BuiltinRuntime: true,
					WarmPool:       p,
					Env:            map[string]string{"MULTICA_TOKEN": "mat_" + tok},
				})
				if err != nil {
					t.Fatal(err)
				}
				sess, err := b.Execute(context.Background(), "hi", ExecOptions{
					Cwd:               dir,
					ResumeSessionID:   resumeID,
					WarmPoolBriefHash: briefHash,
					McpConfig:         tentativeCfg,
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

			r1 := run(pool, "tok-1", "", "b1", pendingCfg)
			if r1.Status != "completed" || !r1.Parked {
				t.Fatalf("turn 1 = %+v", r1)
			}
			r2 := run(pool, "tok-1", "ses-oc-mcp-1", "b1", tok1Cfg)
			if r2.Status != "completed" || !r2.Parked || r2.Output != "turn=2" {
				t.Fatalf("turn 2 = %+v", r2)
			}
			r3 := run(pool, "tok-2", "ses-oc-mcp-1", "b2", tok1Cfg)
			if r3.Status != "completed" || !r3.Parked || r3.Output != "turn=1" {
				t.Fatalf("turn 3 = %+v", r3)
			}
			rCold := run(nil, "tok-cold", "", "b2", pendingCfg)
			if rCold.Status != "completed" || rCold.Parked {
				t.Fatalf("cold turn = %+v", rCold)
			}

			if got := fmt.Sprint(prepareHits); got != "[false true false false]" {
				t.Fatalf("prepareHits = %s, want [false true false false]", got)
			}
			if len(evicted) != 1 || evicted[0] != "opencode:ses-oc-mcp-1" {
				t.Fatalf("evicted = %v, want [opencode:ses-oc-mcp-1]", evicted)
			}
			if tc.checkV1 {
				envRaw, err := os.ReadFile(envLog)
				if err != nil {
					t.Fatal(err)
				}
				envText := string(envRaw)
				if strings.Contains(envText, "/s/pending/") {
					t.Fatalf("OPENCODE_CONFIG_CONTENT received placeholder pending token:\n%s", envText)
				}
				for _, want := range []string{"/s/tok-1/apps", "/s/tok-2/apps", "/s/tok-cold/apps"} {
					if !strings.Contains(envText, want) {
						t.Fatalf("OPENCODE_CONFIG_CONTENT missing %q:\n%s", want, envText)
					}
				}
			} else {
				newRaw, err := os.ReadFile(newLog)
				if err != nil {
					t.Fatal(err)
				}
				newText := string(newRaw)
				if strings.Contains(newText, "/s/pending/") {
					t.Fatalf("session/new received placeholder pending token:\n%s", newText)
				}
				for _, want := range []string{"/s/tok-1/apps", "/s/tok-2/apps", "/s/tok-cold/apps"} {
					if !strings.Contains(newText, want) {
						t.Fatalf("session/new missing %q:\n%s", want, newText)
					}
				}
			}
			joined := strings.Join(events, ",")
			for _, seq := range []string{
				"unbind:tok-1,finish:true:ses-oc-mcp-1:tok-1",
				"unbind:tok-2,finish:true:ses-oc-mcp-1:tok-2",
				"unbind:tok-cold,finish:false::tok-cold",
			} {
				if !strings.Contains(joined, seq) {
					t.Fatalf("events = %v, missing %q", events, seq)
				}
			}
		})
	}
}

func TestOpencodeFreshFallbackPromptOnSilentRebind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	for _, tc := range []struct {
		name     string
		warm     bool
		servedID string
		wantText string
	}{
		{name: "warm silent rebind", warm: true, servedID: "ses-rebound", wantText: "[notice] FULL_BASELINE"},
		{name: "warm landed resume", warm: true, servedID: "ses-old", wantText: "delta prompt"},
		{name: "cold silent rebind", warm: false, servedID: "ses-rebound", wantText: "[notice] FULL_BASELINE"},
		{name: "cold landed resume", warm: false, servedID: "ses-old", wantText: "delta prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			capture := filepath.Join(dir, "prompt.json")
			fakeOC := filepath.Join(dir, "opencode")
			writeTestExecutable(t, fakeOC, []byte(`#!/bin/sh
if [ "$1" = "export" ]; then
  printf '{"messages":[{"info":{"role":"assistant","time":{"created":%s000},"tokens":{"input":10,"output":2}}}]}\n' "$(date +%s)"
  exit 0
fi
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"`+tc.servedID+`"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '%s' "$line" > '`+capture+`'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"`+tc.servedID+`","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
  esac
done
`))
			var pool *WarmSessionPool
			if tc.warm {
				pool = NewWarmSessionPool(WarmSessionPoolConfig{
					IdleTTL: 30 * time.Second,
					MaxIdle: 4,
					Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
				})
				t.Cleanup(func() { pool.Close() })
			}
			b, err := New("opencode", Config{
				ExecutablePath: fakeOC,
				CLIVersion:     "1.15.0",
				Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
				BuiltinRuntime: true,
				WarmPool:       pool,
			})
			if err != nil {
				t.Fatal(err)
			}
			sess, err := b.Execute(context.Background(), "delta prompt", ExecOptions{
				Cwd:                    dir,
				ResumeSessionID:        "ses-old",
				ResumeExpected:         true,
				ResumeContinuityNotice: "[notice] ",
				FreshFallbackPrompt:    "FULL_BASELINE",
				Timeout:                10 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			for range sess.Messages {
			}
			if res := <-sess.Result; res.Status != "completed" {
				t.Fatalf("result = %+v", res)
			}
			var frame struct {
				Params struct {
					Prompt []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				} `json:"params"`
			}
			captured, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(captured, &frame); err != nil {
				t.Fatal(err)
			}
			if got := frame.Params.Prompt[0].Text; got != tc.wantText {
				t.Fatalf("prompt text = %q, want %q", got, tc.wantText)
			}
		})
	}
}
