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

// fakeDevinWarmScript is a minimal `devin` fake: the `acp` subcommand speaks
// the slice of ACP the warm transport drives (initialize → optional
// authenticate → session/new → optional set_config_option → session/prompt).
// Each prompt reads the per-turn credentials from MULTICA_TASK_ENV_FILE and
// echoes them into the answer text, so tests can assert the overlay plumbing:
// the static environment must carry no token at all (static=EMPTY).
//
// The usage_update snapshot is deliberately larger on turn 1 (5000/500) than
// on every later turn (300/30): the per-process usage accumulator must be
// reset per turn, or turn 2 would report turn 1's maxima.
func fakeDevinWarmScript(spawnLog, turnFile string) string {
	return `#!/bin/sh
if [ -n "$DEVIN_ARGS_FILE" ]; then
  for arg in "$@"; do
    printf '%s\n' "$arg" >> "$DEVIN_ARGS_FILE"
  done
fi
printf '%s\n' "$$" >> '` + spawnLog + `'
turn=0
while IFS= read -r line; do
  if [ -n "$DEVIN_REQUESTS_FILE" ]; then
    case "$line" in
      *'"method":"initialize"'*) printf 'initialize\n' >> "$DEVIN_REQUESTS_FILE";;
      *'"method":"authenticate"'*) printf 'authenticate\n' >> "$DEVIN_REQUESTS_FILE";;
      *'"method":"session/new"'*) printf 'session/new\n' >> "$DEVIN_REQUESTS_FILE";;
      *'"method":"session/load"'*) printf 'session/load\n' >> "$DEVIN_REQUESTS_FILE";;
      *'"method":"session/set_config_option"'*) printf 'session/set_config_option\n' >> "$DEVIN_REQUESTS_FILE";;
      *'"method":"session/prompt"'*) printf 'session/prompt\n' >> "$DEVIN_REQUESTS_FILE";;
    esac
  fi
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      if [ -n "$DEVIN_INIT_DELAY" ]; then sleep "$DEVIN_INIT_DELAY"; fi
      load='"loadSession":true'
      if [ -n "$DEVIN_NO_LOAD" ]; then load='"loadSession":false'; fi
      auth=''
      if [ -n "$DEVIN_AUTH" ]; then auth=',"authMethods":[{"id":"windsurf-api-key"}]'; fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{%s}%s}}\n' "$id" "$load" "$auth"
      ;;
    *'"method":"authenticate"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1","models":{"currentModelId":"swe-1.7-lightning"},"configOptions":[{"id":"model","category":"model","currentValue":"swe-1.7-lightning","options":[{"value":"swe-1.7-lightning","name":"Lightning"},{"value":"swe-1.9-ultra","name":"Ultra"}]}]}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if [ -n "$DEVIN_LOAD_FAIL" ]; then
        # A real runtime refuses to restore a session it no longer has; the
        # daemon must stop instead of opening a look-alike continuation.
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32016,"message":"Session not found: ses-warm-1"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-1"}}\n' "$id"
      fi
      ;;
    *'"method":"session/set_config_option"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"model","category":"model","currentValue":"swe-1.9-ultra"}]}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '%s' "$turn" > "` + turnFile + `"
      tok=$(sed -n 's/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      tid=$(sed -n 's/.*"MULTICA_TASK_ID":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
      static_tok="${MULTICA_TOKEN:-EMPTY}"
      static_task="${MULTICA_TASK_ID:-EMPTY}"
      if [ -n "$DEVIN_PROMPT_FAIL" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"prompt failed"}}\n' "$id"
        continue
      fi
      if [ -n "$DEVIN_PROMPT_NOT_FOUND" ]; then
        # The runtime accepted session/load but the session is gone by prompt
        # time — the cold path's resume-rejection shape.
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32016,"message":"Session not found: ses-warm-1"}}\n' "$id"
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

func TestDevinWarmPoolReuseAndTokenIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	runTurn := func(taskID, token, resumeID, briefHash string) Result {
		t.Helper()
		b, err := New("devin", Config{
			ExecutablePath: fakeDevin,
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
			t.Fatalf("New(devin): %v", err)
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
	r1 := runTurn("task-1", "mat_t1", "", "brief-v1")
	if r1.Status != "completed" || r1.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 1 result = %+v", r1)
	}
	if !strings.Contains(r1.Output, "turn=1 token=mat_t1 task=task-1 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 1 output = %q (expected overlay delivery and stripped static env)", r1.Output)
	}
	if u := r1.Usage["swe-1.7-lightning"]; u.InputTokens != 5000 || u.OutputTokens != 500 {
		t.Fatalf("Turn 1 usage = %+v, want input=5000 output=500 keyed by the session's model", u)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool.Len() after Turn 1 = %d, want 1", pool.Len())
	}

	// Verify the idle overlay holds NO live token while parked.
	pool.mu.Lock()
	parked := pool.entries[warmPoolKey{provider: "devin", sessionID: "ses-warm-1"}].proc.(*devinWarmProcess)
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
	// The usage must be this turn's (300/30), not Turn 1's maxima (5000/500)
	// — the per-process usage accumulator is reset per turn.
	r2 := runTurn("task-2", "mat_t2", "ses-warm-1", "brief-v1")
	if r2.Status != "completed" || r2.SessionID != "ses-warm-1" {
		t.Fatalf("Turn 2 result = %+v", r2)
	}
	if !strings.Contains(r2.Output, "turn=2 token=mat_t2 task=task-2 static=EMPTY/EMPTY") {
		t.Fatalf("Turn 2 output = %q (expected same process turn=2 with fresh token)", r2.Output)
	}
	if u := r2.Usage["swe-1.7-lightning"]; u.InputTokens != 300 || u.OutputTokens != 30 {
		t.Fatalf("Turn 2 usage = %+v, want input=300 output=30 (previous turn's usage_update must not leak)", u)
	}
	if n := spawnCount(); n != 1 {
		t.Fatalf("expected 1 devin spawn across Turn 1 & 2, got %d", n)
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
	if n := spawnCount(); n != 2 {
		t.Fatalf("expected 2 devin spawns after the fingerprint change, got %d", n)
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
func TestDevinWarmFailedTurnNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("devin", Config{
		ExecutablePath: fakeDevin,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
			"DEVIN_PROMPT_FAIL":    "1",
		},
	})
	if err != nil {
		t.Fatalf("New(devin): %v", err)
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
// was built. Everything that does shape the process — model flag, surviving
// custom args — must change it.
func TestDevinWarmFingerprintIgnoresResumePointer(t *testing.T) {
	t.Parallel()
	b := &devinBackend{cfg: Config{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:    map[string]string{"MULTICA_AGENT_ID": "agent-1"},
	}}
	envMap := map[string]string{"PATH": "/bin", "PWD": "/work"}
	base := ExecOptions{Cwd: "/work", Model: "swe-1.7-lightning", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1"}
	fp1 := b.devinWarmFingerprint("devin", base, envMap)
	fp2 := b.devinWarmFingerprint("devin", ExecOptions{Cwd: "/work", Model: "swe-1.7-lightning", ResumeSessionID: "", WarmPoolBriefHash: "b1"}, envMap)
	if fp1 != fp2 {
		t.Fatal("resume pointer changed the fingerprint")
	}
	fp3 := b.devinWarmFingerprint("devin", ExecOptions{Cwd: "/work", Model: "swe-1.9-ultra", ResumeSessionID: "ses-a", WarmPoolBriefHash: "b1"}, envMap)
	if fp3 == fp1 {
		t.Fatal("model change did not change the fingerprint")
	}
	// A surviving custom arg is part of the spawned command line, so it must
	// change the fingerprint too.
	withArgs := base
	withArgs.CustomArgs = []string{"--add-dir", "/tmp/extra"}
	fp4 := b.devinWarmFingerprint("devin", withArgs, envMap)
	if fp4 == fp1 {
		t.Fatal("custom args change did not change the fingerprint")
	}
	// A volatile credential rides the overlay, not the fingerprint.
	envTok := map[string]string{"PATH": "/bin", "PWD": "/work", "MULTICA_TOKEN": "secret"}
	fp5 := b.devinWarmFingerprint("devin", base, envTok)
	if fp5 != fp1 {
		t.Fatal("volatile task env leaked into the fingerprint")
	}
}

// A turn cancelled while a synchronous setup write is wedged must return
// promptly: the stdin-close guard stays armed across the WHOLE setup (the
// opencode warm QA regression, mirrored for devin). The fake answers
// initialize and then stops reading stdin entirely; a 1MiB MCP config wedges
// the session/new write past the pipe buffer, and the run is cancelled 100ms in.
func TestDevinWarmCancelledSetupWithBlockedWriteReturns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	fakeDevin := filepath.Join(dir, "devin")
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      # The wedge: answer initialize, then stop reading stdin entirely
      # (replace the shell with a sleeper) so the next setup write wedges
      # once the pipe buffer fills.
      exec sleep 30
      ;;
  esac
done
`
	writeTestExecutable(t, fakeDevin, []byte(script))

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
	// Shorten both (the opencodeTerminateGraceNanos relief, mirrored) so the
	// test isolates the regression signal: cancellation must free the turn.
	devinWarmExitGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	devinWarmTerminateGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	t.Cleanup(func() {
		devinWarmExitGraceNanos.Store(0)
		devinWarmTerminateGraceNanos.Store(0)
	})

	b, err := New("devin", Config{
		ExecutablePath: fakeDevin,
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
		t.Fatalf("New(devin): %v", err)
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
	// The regression signal is the RELEASED WRITE: before the whole-setup
	// guard the turn returned only when the CLI exited on its own (~30s).
	// The teardown graces are shortened for this test (the wedged sleeper
	// never exits on its own, so their full span is pure wait): what the
	// assertion measures is that cancellation frees the turn promptly, not
	// the absolute teardown duration, which is load-sensitive by design.
	if elapsed > 5*time.Second {
		t.Fatalf("cancelled setup took %s to return; the blocked session/new write was not released (want <5s)", elapsed)
	}
	if res.Status != "timeout" && res.Status != "failed" && res.Status != "aborted" {
		t.Fatalf("cancelled setup result = %+v", res)
	}
}

// A good turn gets evicted from the pool, and the cold fallback cannot
// restore the conversation: the turn must stop before sending a prompt —
// never open a fresh session that only looks like a continuation. The daemon
// receives ResumeRejected so it can drop the pointer and retry as an
// explicitly fresh session.
func TestDevinWarmEvictedSessionColdFallbackStopsBeforePrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requestsFile := filepath.Join(dir, "requests.log")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *devinBackend {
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
		b, err := New("devin", Config{
			ExecutablePath: fakeDevin,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(devin): %v", err)
		}
		return b.(*devinBackend)
	}
	run := func(b *devinBackend, resumeID string) Result {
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
	pool.Evict("devin", "ses-warm-1")
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after evict = %d, want 0", pool.Len())
	}

	// Turn 2: resume the evicted session, but the runtime can no longer
	// restore it (DEVIN_LOAD_FAIL answers session/load with -32016).
	r2 := run(newBackend(map[string]string{"DEVIN_LOAD_FAIL": "1", "DEVIN_REQUESTS_FILE": requestsFile}), "ses-warm-1")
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

// The warm first-turn setup mirrors the one-shot handshake: the advertised
// API-key authentication runs when the credential exists, and the requested
// model is confirmed against the session's configOptions (set_config_option)
// — the usage then lands on the model the session actually runs.
func TestDevinWarmAuthenticateAndModelConfirm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requestsFile := filepath.Join(dir, "requests.log")
	argsFile := filepath.Join(dir, "argv.txt")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("devin", Config{
		ExecutablePath: fakeDevin,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
			"WINDSURF_API_KEY":     "wak_test",
			"DEVIN_AUTH":           "1",
			"DEVIN_REQUESTS_FILE":  requestsFile,
			"DEVIN_ARGS_FILE":      argsFile,
		},
	})
	if err != nil {
		t.Fatalf("New(devin): %v", err)
	}
	sess, err := b.Execute(context.Background(), "hello", ExecOptions{
		Cwd:     dir,
		Model:   "swe-1.9-ultra",
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" || res.SessionID != "ses-warm-1" {
		t.Fatalf("turn result = %+v", res)
	}
	data, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{"initialize", "authenticate", "session/new", "session/set_config_option", "session/prompt"}
	if len(got) != len(want) {
		t.Fatalf("setup requests = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("setup requests = %v, want %v", got, want)
		}
	}
	if u := res.Usage["swe-1.9-ultra"]; u.InputTokens != 5000 || u.OutputTokens != 500 {
		t.Fatalf("usage = %+v, want it keyed by the CONFIRMED model swe-1.9-ultra with input=5000 output=500", res.Usage)
	}
	// The model flag the process was spawned with is fixed for its lifetime
	// and part of the fingerprint.
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read argv file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	if len(lines) < 3 || lines[0] != "acp" || lines[1] != "--model" || lines[2] != "swe-1.9-ultra" {
		t.Fatalf("spawn argv = %q, want acp --model swe-1.9-ultra first", lines)
	}
}

// A runtime that accepts session/load but refuses the session at prompt time
// has lost the conversation: the turn must report ResumeRejected with no
// session id — the same signal the cold path reports — so the daemon drops
// the stale pointer and retries as an explicitly fresh session, and the
// process never parks.
func TestDevinWarmPromptTimeSessionNotFoundRejectsResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *devinBackend {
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
		b, err := New("devin", Config{
			ExecutablePath: fakeDevin,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(devin): %v", err)
		}
		return b.(*devinBackend)
	}
	run := func(b *devinBackend, resumeID string) Result {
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
	pool.Evict("devin", "ses-warm-1")

	// Turn 2: the cold fallback's session/load succeeds, but the runtime
	// refuses the session at prompt time (DEVIN_PROMPT_NOT_FOUND).
	r2 := run(newBackend(map[string]string{"DEVIN_PROMPT_NOT_FOUND": "1"}), "ses-warm-1")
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
	if n := strings.Count(strings.TrimSpace(mustReadFile(t, spawnLog)), "\n") + 1; n != 3 {
		t.Fatalf("expected 3 spawns (good, cold fallback, fresh retry), got %d", n)
	}
}

// The execution budget covers setup and prompt together: a first turn whose
// handshake eats past the budget reports timeout — never a late success that
// could be parked. The handshake keeps its own shorter cap for the blocked-
// write guard, but it cannot buy the turn extra time.
func TestDevinWarmSetupConsumesExecutionTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	b, err := New("devin", Config{
		ExecutablePath: fakeDevin,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Env: map[string]string{
			"MULTICA_TOKEN":        "mat_x",
			"MULTICA_TASK_ID":      "task-1",
			"MULTICA_AGENT_ID":     "agent-1",
			"MULTICA_WORKSPACE_ID": "ws-1",
			"DEVIN_INIT_DELAY":     "0.6",
		},
	})
	if err != nil {
		t.Fatalf("New(devin): %v", err)
	}
	start := time.Now()
	sess, err := b.Execute(context.Background(), "hello", ExecOptions{
		Cwd:     dir,
		Timeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	elapsed := time.Since(start)
	if res.Status != "timeout" {
		t.Fatalf("setup past the budget = %+v, want timeout (never a late success)", res)
	}
	if elapsed > time.Second {
		t.Fatalf("timeout turn took %s to return; the handshake must not escape the execution budget", elapsed)
	}
	if pool.Len() != 0 {
		t.Fatalf("pool.Len() after a timed-out turn = %d, want 0", pool.Len())
	}
	// And the process is really gone: a follow-up turn on the same session id
	// would cold-start (the pool holds nothing to acquire).
	if !pool.Close() {
		t.Fatal("pool.Close() returned false")
	}
}

func mustReadFile(t *testing.T, path string) string {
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

// A runtime that no longer advertises session/load cannot restore an evicted
// conversation either: the turn must stop before prompting with
// ResumeRejected, exactly like the explicit -32016 rejection.
func TestDevinWarmEvictedSessionWithoutLoadCapabilityStopsBeforePrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	turnFile := filepath.Join(dir, "turns.txt")
	requestsFile := filepath.Join(dir, "requests.log")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(fakeDevinWarmScript(spawnLog, turnFile)))

	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })

	newBackend := func(extraEnv map[string]string) *devinBackend {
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
		b, err := New("devin", Config{
			ExecutablePath: fakeDevin,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         "task-1",
			BuiltinRuntime: true,
			WarmPool:       pool,
			Env:            env,
		})
		if err != nil {
			t.Fatalf("New(devin): %v", err)
		}
		return b.(*devinBackend)
	}

	// Turn 1: a good turn under a runtime WITH loadSession, parked.
	r1 := func() Result {
		sess, err := newBackend(nil).Execute(context.Background(), "hello", ExecOptions{
			Cwd:     dir,
			Timeout: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}()
	if r1.Status != "completed" || pool.Len() != 1 {
		t.Fatalf("Turn 1 = %+v, pool.Len=%d", r1, pool.Len())
	}
	pool.Evict("devin", r1.SessionID)

	// Turn 2: resume, but this runtime no longer advertises loadSession.
	r2 := func() Result {
		sess, err := newBackend(map[string]string{"DEVIN_NO_LOAD": "1", "DEVIN_REQUESTS_FILE": requestsFile}).Execute(context.Background(), "hello", ExecOptions{
			Cwd:             dir,
			ResumeSessionID: r1.SessionID,
			Timeout:         10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Execute(resume): %v", err)
		}
		for range sess.Messages {
		}
		return <-sess.Result
	}()
	if r2.Status != "failed" || !r2.ResumeRejected || r2.SessionID != "" {
		t.Fatalf("cold-fallback turn = %+v, want failed+ResumeRejected with no session id", r2)
	}
	data, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(got) != 1 || got[0] != "initialize" {
		t.Fatalf("requests = %v, want [initialize] only (no session/load, no prompt)", got)
	}
}

// Cancelling an active follow-up turn on a parked warm Devin process must
// target the reused process, transmit session/cancel, report aborted, leave
// the pool empty, reap the process, and recover cleanly on a third turn via
// session/load on a freshly spawned process.
func TestDevinWarmFollowUpCancellationLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	devinWarmExitGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	devinWarmTerminateGraceNanos.Store(50 * time.Millisecond.Nanoseconds())
	t.Cleanup(func() {
		devinWarmExitGraceNanos.Store(0)
		devinWarmTerminateGraceNanos.Store(0)
	})

	cases := []struct {
		name string
		mode string // ack | ignore | end_turn
	}{
		{name: "cancelled_ack", mode: "ack"},
		{name: "ignored_cancel", mode: "ignore"},
		{name: "end_turn_after_cancel", mode: "end_turn"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			spawnLog := filepath.Join(dir, "spawns.log")
			requestsLog := filepath.Join(dir, "requests.log")
			fakeDevin := filepath.Join(dir, "devin")

			script := `#!/bin/sh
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
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-cancel-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      loaded=1
      printf 'pid=%s method=session/load\n' "$$" >> '` + requestsLog + `'
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-warm-cancel-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      prompts=$((prompts + 1))
      printf 'pid=%s method=session/prompt\n' "$$" >> '` + requestsLog + `'
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      if [ "$loaded" -eq 1 ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-cancel-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn-3-recovered"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      elif [ "$prompts" -eq 1 ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-cancel-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn-1-ok"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-cancel-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"waiting-for-cancel"}}}}\n'
        while IFS= read -r cancel_line; do
          case "$cancel_line" in
            *'"method":"session/cancel"'*)
              printf 'pid=%s method=session/cancel\n' "$$" >> '` + requestsLog + `'
              case "` + tc.mode + `" in
                ack)
                  printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}\n' "$id"
                  break
                  ;;
                end_turn)
                  printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
                  break
                  ;;
                ignore)
                  while sleep 0.2; do :; done
                  ;;
              esac
              ;;
          esac
        done
      fi
      ;;
  esac
done
`
			writeTestExecutable(t, fakeDevin, []byte(script))

			pool := NewWarmSessionPool(WarmSessionPoolConfig{
				IdleTTL: 30 * time.Second,
				MaxIdle: 4,
				Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			t.Cleanup(func() { pool.Close() })

			newBackend := func(taskID string) Backend {
				t.Helper()
				b, err := New("devin", Config{
					ExecutablePath: fakeDevin,
					Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
					TaskID:         taskID,
					BuiltinRuntime: true,
					WarmPool:       pool,
					Env: map[string]string{
						"MULTICA_TOKEN":        "mat_x",
						"MULTICA_TASK_ID":      taskID,
						"MULTICA_AGENT_ID":     "agent-1",
						"MULTICA_WORKSPACE_ID": "ws-1",
					},
				})
				if err != nil {
					t.Fatalf("New(devin): %v", err)
				}
				return b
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
			if r1.Status != "completed" || r1.SessionID != "ses-warm-cancel-1" || pool.Len() != 1 {
				t.Fatalf("turn 1 = %+v, pool.Len=%d", r1, pool.Len())
			}

			spawns1 := strings.Fields(mustReadFile(t, spawnLog))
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

			// Verify original process is reaped.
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

			reqs2 := mustReadFile(t, requestsLog)
			if !strings.Contains(reqs2, "pid="+pid1+" method=session/cancel") {
				t.Fatalf("expected session/cancel on reused pid=%s, requests:\n%s", pid1, reqs2)
			}
			if gotPrompts := strings.Count(reqs2, "pid="+pid1+" method=session/prompt"); gotPrompts != 2 {
				t.Fatalf("expected 2 prompts on pid=%s, got %d\n%s", pid1, gotPrompts, reqs2)
			}

			// Turn 3: fresh process, session/load once, completes with turn 3 output only.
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
			spawnsAll := strings.Fields(mustReadFile(t, spawnLog))
			if len(spawnsAll) != 2 || spawnsAll[0] != pid1 || spawnsAll[1] == pid1 {
				t.Fatalf("spawns = %v, want [pid1, pid2!=pid1]", spawnsAll)
			}
			pid2 := spawnsAll[1]
			reqsAll := mustReadFile(t, requestsLog)
			if loads := strings.Count(reqsAll, "method=session/load"); loads != 1 || !strings.Contains(reqsAll, "pid="+pid2+" method=session/load") {
				t.Fatalf("expected exactly one session/load on pid=%s, requests:\n%s", pid2, reqsAll)
			}
		})
	}
}

func TestDevinWarmGHShimRotationAndIdleFailClosed(t *testing.T) {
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
tok=$(sed -n 's/.*"GH_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
printf 'arg1=%s arg2=%s env_gh=%s\n' "$1" "$2" "${tok:-EMPTY}"
`))

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(`#!/bin/sh
printf '%s\n' "$$" >> '`+spawnLog+`'
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-gh-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      shim_out=$("$MULTICA_GH_PATH" auth status 2>&1)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-gh-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"turn=%s|static_gh=%s|cfg=%s|shim=%s"}}}}\n' "$turn" "${GH_TOKEN:-EMPTY}" "${GH_CONFIG_DIR:-EMPTY}" "$shim_out"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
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

	runTurn := func(taskID, ghToken, resumeID string) Result {
		t.Helper()
		b, err := New("devin", Config{
			ExecutablePath: fakeDevin,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			TaskID:         taskID,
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

	r1 := runTurn("t1", "ghs_turn_1", "")
	if r1.Status != "completed" || !r1.Parked {
		t.Fatalf("turn 1 = %+v, want completed & parked", r1)
	}
	if !strings.Contains(r1.Output, "turn=1|static_gh=EMPTY|") ||
		strings.Contains(r1.Output, "/host/gh-config") ||
		!strings.Contains(r1.Output, "arg1="+GHRelayHelperArg+" arg2="+realGH+" env_gh=ghs_turn_1") {
		t.Fatalf("turn 1 output = %q", r1.Output)
	}

	// Verify idle task env overlay cleared GH_TOKEN before park.
	pool.mu.Lock()
	proc := pool.entries[warmPoolKey{provider: "devin", sessionID: "ses-gh-1"}].proc.(*devinWarmProcess)
	envFile := proc.taskEnvFile
	pool.mu.Unlock()
	idleData, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(idleData), "ghs_turn_1") {
		t.Fatalf("idle task-env.json leaked GH_TOKEN: %s", idleData)
	}
	t.Setenv(TaskEnvFileEnv, envFile)
	if code := RunGHRelay([]string{realGH, "auth", "status"}); code == 0 {
		t.Fatal("RunGHRelay must fail closed while process is idle")
	}

	// Turn 2: rotating GH_TOKEN hits the SAME warm process and serves ghs_turn_2.
	r2 := runTurn("t2", "ghs_turn_2", "ses-gh-1")
	if r2.Status != "completed" || !r2.Parked {
		t.Fatalf("turn 2 = %+v, want completed & parked", r2)
	}
	if !strings.Contains(r2.Output, "turn=2|static_gh=EMPTY|") ||
		!strings.Contains(r2.Output, "env_gh=ghs_turn_2") {
		t.Fatalf("turn 2 output = %q", r2.Output)
	}
	spawns := strings.Fields(mustReadFile(t, spawnLog))
	if len(spawns) != 1 {
		t.Fatalf("expected warm hit with 1 spawn across rotating GH_TOKEN, got %v", spawns)
	}
}

func TestDevinWarmPrepareSessionMCPFingerprintOnEvictAndColdCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	newLog := filepath.Join(dir, "session-new.log")

	fakeDevin := filepath.Join(dir, "devin")
	writeTestExecutable(t, fakeDevin, []byte(`#!/bin/sh
printf '%s\n' "$$" >> '`+spawnLog+`'
turn=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-mcp-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '%s\n' "$line" >> '`+newLog+`'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-mcp-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      turn=$((turn + 1))
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-mcp-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pid=%s turn=%s"}}}}\n' "$$" "$turn"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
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
	makePrepare := func(tok string) func(bool) (*SessionMCPBinding, error) {
		return func(warmHit bool) (*SessionMCPBinding, error) {
			prepareHits = append(prepareHits, warmHit)
			events = append(events, fmt.Sprintf("prepare:%t:%s", warmHit, tok))
			return &SessionMCPBinding{
				McpConfig: json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/` + tok + `/apps"}}}`),
				Unbind:    func() { events = append(events, "unbind:"+tok) },
				Finish: func(parked bool, sid string) {
					events = append(events, fmt.Sprintf("finish:%t:%s:%s", parked, sid, tok))
				},
			}, nil
		}
	}

	run := func(p *WarmSessionPool, tok, resumeID, briefHash string, tentativeCfg json.RawMessage) Result {
		t.Helper()
		b, err := New("devin", Config{
			ExecutablePath: fakeDevin,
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
			PrepareSessionMCP: makePrepare(tok),
			Timeout:           10 * time.Second,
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

	r1 := run(pool, "tok-1", "", "brief-v1", pendingCfg)
	if r1.Status != "completed" || !r1.Parked {
		t.Fatalf("turn 1 = %+v", r1)
	}
	// Turn 2 peeks tok-1 so fingerprint matches Turn 1.
	r2 := run(pool, "tok-1", "ses-mcp-1", "brief-v1", tok1Cfg)
	if r2.Status != "completed" || !r2.Parked || !strings.Contains(r2.Output, "turn=2") {
		t.Fatalf("turn 2 = %+v", r2)
	}
	// Turn 3 changes briefHash -> evicts old process (fires OnEvict) and spawns fresh with tok-2.
	r3 := run(pool, "tok-2", "ses-mcp-1", "brief-v2", tok1Cfg)
	if r3.Status != "completed" || !r3.Parked || !strings.Contains(r3.Output, "turn=1") {
		t.Fatalf("turn 3 = %+v", r3)
	}
	// Cold path must still call PrepareSessionMCP(false) and release before returning Result.
	rCold := run(nil, "tok-cold", "", "brief-v2", pendingCfg)
	if rCold.Status != "completed" || rCold.Parked {
		t.Fatalf("cold turn = %+v", rCold)
	}

	if got := fmt.Sprint(prepareHits); got != "[false true false false]" {
		t.Fatalf("prepareHits = %s, want [false true false false]", got)
	}
	if len(evicted) != 1 || evicted[0] != "devin:ses-mcp-1" {
		t.Fatalf("evicted = %v, want [devin:ses-mcp-1]", evicted)
	}
	newLogText := mustReadFile(t, newLog)
	if strings.Contains(newLogText, "/s/pending/") {
		t.Fatalf("session/new received placeholder pending slot token:\n%s", newLogText)
	}
	for _, want := range []string{"/s/tok-1/apps", "/s/tok-2/apps", "/s/tok-cold/apps"} {
		if !strings.Contains(newLogText, want) {
			t.Fatalf("session/new missing %q:\n%s", want, newLogText)
		}
	}
	// Unbind must run strictly before Finish(true, ...) for Turn 1 and Turn 2.
	for _, seq := range []string{
		"unbind:tok-1,finish:true:ses-mcp-1:tok-1",
		"unbind:tok-2,finish:true:ses-mcp-1:tok-2",
		"unbind:tok-cold,finish:false::tok-cold",
	} {
		if !strings.Contains(strings.Join(events, ","), seq) {
			t.Fatalf("events = %v, missing ordering %q", events, seq)
		}
	}
}

func TestDevinFreshFallbackPromptOnSilentRebind(t *testing.T) {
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
			fakeDevin := filepath.Join(dir, "devin")
			writeTestExecutable(t, fakeDevin, []byte(`#!/bin/sh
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
			b, err := New("devin", Config{
				ExecutablePath: fakeDevin,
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
			if err := json.Unmarshal([]byte(mustReadFile(t, capture)), &frame); err != nil {
				t.Fatal(err)
			}
			if got := frame.Params.Prompt[0].Text; got != tc.wantText {
				t.Fatalf("prompt text = %q, want %q", got, tc.wantText)
			}
		})
	}
}
