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

	"github.com/multica-ai/multica/server/pkg/taskfailure"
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
        if [ -f "$flags/load-replay-tool" ]; then
          printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-old","kind":"read","title":"read: old.json","status":"pending","rawInput":{"path":"old.json"}}}}\n'
          printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-old","status":"completed","content":[{"type":"content","content":{"type":"text","text":"old"}}]}}}\n'
        fi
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
      if [ -f "$flags/mid-turn-custom" ]; then
        steps_mode="none"
        [ -f "$flags/mid-turn-steps" ] && steps_mode=$(cat "$flags/mid-turn-steps")
        case "$steps_mode" in
          completed_tool)
            printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-mt","kind":"read","title":"read: issue.json","status":"pending","rawInput":{"path":"issue.json"}}}}\n'
            printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-mt","status":"completed","content":[{"type":"content","content":{"type":"text","text":"ok"}}]}}}\n'
            ;;
          pending_tool)
            printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-mt","kind":"read","title":"read: issue.json","status":"pending","rawInput":{"path":"issue.json"}}}}\n'
            ;;
        esac
        if [ -f "$flags/mid-turn-log-err" ]; then
          err_line=$(cat "$flags/mid-turn-log-err")
          printf 'E1214 12:23:34.638000 66201 log.go:92] agent executor error: %s\n' "$err_line" >> "$log_file"
        fi
        if [ -f "$flags/mid-turn-warn" ]; then
          warn_line=$(cat "$flags/mid-turn-warn")
          printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":%s}}}}\n' "$warn_line"
        fi
        if [ -f "$flags/mid-turn-rpc-error" ]; then
          rpc_err=$(cat "$flags/mid-turn-rpc-error")
          printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$rpc_err"
          continue
        fi
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":120,"outputTokens":20}}}\n' "$id"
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
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"ok"}}]}}}\n'
        printf 'E1214 12:23:34.638000 66201 log.go:92] agent executor error: generating and executing: transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found.\n' >> "$log_file"
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\\n⚠ NOT_FOUND (code 404): Requested entity was not found.\\n"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":3613,"outputTokens":521}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/log-404-no-tool" ]; then
        printf 'E1214 12:23:34.638000 66201 log.go:92] agent executor error: generating and executing: transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found.\n' >> "$log_file"
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\\n⚠ NOT_FOUND (code 404): Requested entity was not found.\\n"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":10}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/log-404-pending-tool" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-pend","kind":"read","title":"read: issue.json","status":"pending","rawInput":{"path":"issue.json"}}}}\n'
        printf 'E1214 12:23:34.638000 66201 log.go:92] agent executor error: generating and executing: transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found.\n' >> "$log_file"
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\\n⚠ NOT_FOUND (code 404): Requested entity was not found.\\n"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":10}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/tool-then-standalone-warning" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-w1","kind":"read","title":"read: issue.json","status":"pending","rawInput":{"path":"issue.json"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-w1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"ok"}}]}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\\n⚠ NOT_FOUND (code 404): Requested entity was not found.\\n"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":120,"outputTokens":15}}}\n' "$id"
        continue
      fi
      if [ -f "$flags/tool-then-rpc-404" ]; then
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call","toolCallId":"tc-r1","kind":"read","title":"read: issue.json","status":"pending","rawInput":{"path":"issue.json"}}}}\n'
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-r1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"ok"}}]}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"Internal error","data":"NOT_FOUND (code 404): Requested entity was not found."}}\n' "$id"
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
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses-warm-1","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-2","status":"completed","content":[{"type":"content","content":{"type":"text","text":"done"}}]}}}\n'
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
	if !strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix+": ") ||
		!strings.Contains(res.Error, "transport error (NotFound, HTTP 404): Requested entity was not found.") {
		t.Fatalf("Error = %q, want transient mid-turn prefix with 404 transport detail", res.Error)
	}
	if got := taskfailure.Classify(res.Error); got != taskfailure.ReasonAgentProviderNetwork {
		t.Fatalf("Classify(%q) = %q, want %q", res.Error, got, taskfailure.ReasonAgentProviderNetwork)
	}
	if res.SessionID != "ses-warm-1" || res.ResumeRejected {
		t.Fatalf("session = %q resumeRejected = %v, want ses-warm-1 preserved for retry", res.SessionID, res.ResumeRejected)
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
		if got := taskfailure.Classify(res.Error); got != taskfailure.ReasonAgentUnknown {
			t.Fatalf("Classify(%q) = %q, want %q", res.Error, got, taskfailure.ReasonAgentUnknown)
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

func TestAntigravityWarmTransientMidTurnTagging(t *testing.T) {
	t.Parallel()

	const logGeneric404 = "generating and executing: transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found."
	const bareTransport404 = "transport error (NotFound, HTTP 404): Requested entity was not found."
	const eof = `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": EOF`

	cases := []struct {
		name           string
		raw            string
		toolFinished   bool
		sawTool        bool
		sessionID      string
		resumeID       string
		resumeRejected bool
		wantTagged     bool
		wantReason     taskfailure.Reason
	}{
		{
			name:         "log generic 404 after tool finished with session",
			raw:          logGeneric404,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name:         "bare transport 404 after tool finished with session",
			raw:          bareTransport404,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name: "log generic 404 before any tool",
			raw:  logGeneric404, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
		},
		{
			name:         "log generic 404 after tool without session",
			raw:          logGeneric404,
			toolFinished: true, sawTool: true, sessionID: "",
			wantTagged: false, wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
		},
		{
			name:         "standalone warning 404 after tool finished with session",
			raw:          "⚠ " + antigravityUpstreamNotFoundError,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name:         "standalone warning emoji 404 after tool finished with session",
			raw:          "⚠️\t" + antigravityUpstreamNotFoundError,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name: "standalone warning 404 before any tool",
			raw:  "⚠ " + antigravityUpstreamNotFoundError, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentUnknown,
		},
		{
			name:         "missing model NOT_FOUND after tool is not tagged",
			raw:          "NOT_FOUND (code 404): Model gemini-x not found.",
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
		},
		{
			name:         "missing model transport 404 after tool is not tagged",
			raw:          "transport error (NotFound, HTTP 404): models/gemini-x not found",
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
		},
		{
			name:         "wrapped upstream EOF after tool with session",
			raw:          "generating and executing: " + eof,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name:         "bare upstream EOF without tool or session",
			raw:          eof,
			toolFinished: false, sawTool: false, sessionID: "",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name:         "upstream EOF after tool without session is not tagged",
			raw:          eof,
			toolFinished: false, sawTool: true, sessionID: "",
			wantTagged: false, wantReason: taskfailure.ReasonAgentUnknown,
		},
		{
			name:         "network issue sentence with session",
			raw:          antigravityNetworkIssueError,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name:         "stream interrupted sentence with session",
			raw:          antigravityStreamInterruptedError,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: true, wantReason: taskfailure.ReasonAgentProviderNetwork,
		},
		{
			name:         "local tool EOF is not tagged",
			raw:          "MCP tool failed: read stdin: EOF",
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentUnknown,
		},
		{
			name:         "non-transport upstream request failure is not tagged",
			raw:          `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent": model capacity exhausted`,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentUnknown,
		},
		{
			name:         "other provider 400 error is not tagged",
			raw:          "INVALID_ARGUMENT (code 400): bad request",
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			wantTagged: false, wantReason: taskfailure.ReasonAgentUnknown,
		},
		{
			name:           "resumeRejected blocks tagging",
			raw:            eof,
			toolFinished:   true,
			sawTool:        true,
			sessionID:      "",
			resumeRejected: true,
			wantTagged:     false,
			wantReason:     taskfailure.ReasonAgentUnknown,
		},
		{
			name:         "refused resume conversation missing blocks tagging",
			raw:          `conversation "11111111-2222-3333-4444-555555555555" not found`,
			toolFinished: true, sawTool: true, sessionID: "ses-1",
			resumeID:   "11111111-2222-3333-4444-555555555555",
			wantTagged: false, wantReason: taskfailure.ReasonAgentUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			formatted := antigravityWarmFormatProviderError(tc.raw, tc.toolFinished, tc.sawTool, tc.sessionID, tc.resumeID, tc.resumeRejected)
			tagged := strings.HasPrefix(formatted, taskfailure.AntigravityTransientFailurePrefix+": ")
			if tagged != tc.wantTagged {
				t.Fatalf("tagged = %v (%q), want %v", tagged, formatted, tc.wantTagged)
			}
			if got := taskfailure.Classify(formatted); got != tc.wantReason {
				t.Fatalf("Classify(%q) = %q, want %q", formatted, got, tc.wantReason)
			}
		})
	}

	t.Run("acpRPCError unwraps only empty or Internal error wrapper for transient data", func(t *testing.T) {
		t.Parallel()
		rpcInternal := &acpRPCError{
			Method:  "session/prompt",
			Code:    -32603,
			Message: "Internal error",
			Data:    antigravityUpstreamNotFoundError,
		}
		detail, ok := antigravityWarmTransientPromptError(rpcInternal, true, true, "ses-1", "")
		if !ok || detail != antigravityUpstreamNotFoundError {
			t.Fatalf("got (%q, %v), want (%q, true)", detail, ok, antigravityUpstreamNotFoundError)
		}
		if got := taskfailure.Classify(taskfailure.AntigravityTransientFailurePrefix + ": " + detail); got != taskfailure.ReasonAgentProviderNetwork {
			t.Fatalf("Classify = %q, want %q", got, taskfailure.ReasonAgentProviderNetwork)
		}

		rpcAuth := &acpRPCError{
			Method:  "session/prompt",
			Code:    -32603,
			Message: "HTTP 401 unauthorized",
			Data:    antigravityUpstreamNotFoundError,
		}
		if _, ok := antigravityWarmTransientPromptError(rpcAuth, true, true, "ses-1", ""); ok {
			t.Fatal("HTTP 401 unauthorized RPC error must not be unwrapped/tagged")
		}
		if got := taskfailure.Classify("antigravity session/prompt failed: " + rpcAuth.Error()); got != taskfailure.ReasonAgentProviderAuthOrAccess {
			t.Fatalf("Classify(rpcAuth) = %q, want %q", got, taskfailure.ReasonAgentProviderAuthOrAccess)
		}
	})
}

func TestAntigravityWarmMidTurnProviderErrorClassification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	t.Run("log generic 404 before any tool is not tagged as transient", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := flagsPath(t, dir)
		if err := os.WriteFile(filepath.Join(flags, "log-404-no-tool"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed", res.Status)
		}
		if strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix) {
			t.Fatalf("Error = %q, must not be tagged transient before any tool", res.Error)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("log generic 404 after pending-only tool is not tagged as transient", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := flagsPath(t, dir)
		if err := os.WriteFile(filepath.Join(flags, "log-404-pending-tool"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed", res.Status)
		}
		if strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix) {
			t.Fatalf("Error = %q, must not be tagged transient for pending-only tool", res.Error)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("standalone synthetic warning 404 after completed tool tags as provider_network", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := flagsPath(t, dir)
		if err := os.WriteFile(filepath.Join(flags, "tool-then-standalone-warning"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed", res.Status)
		}
		if !strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix+": ") {
			t.Fatalf("Error = %q, want transient mid-turn prefix", res.Error)
		}
		if got := taskfailure.Classify(res.Error); got != taskfailure.ReasonAgentProviderNetwork {
			t.Fatalf("Classify(%q) = %q, want %q", res.Error, got, taskfailure.ReasonAgentProviderNetwork)
		}
		if res.SessionID != "ses-warm-1" || res.ResumeRejected {
			t.Fatalf("session = %q resumeRejected = %v, want ses-warm-1 preserved", res.SessionID, res.ResumeRejected)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("turn-1 tool does not bleed into turn-2 standalone warning 404", func(t *testing.T) {
		dir, spawnLog, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := flagsPath(t, dir)
		if err := os.WriteFile(filepath.Join(flags, "tool-only-empty-text"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b1 := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		r1 := runAntigravityWarmTurn(t, b1, cwd, "task-1", "", "brief-v1", "")
		if r1.Status != "completed" || pool.Len() != 1 {
			t.Fatalf("Turn 1 = %+v, pool.Len=%d, want completed and parked", r1, pool.Len())
		}

		_ = os.Remove(filepath.Join(flags, "tool-only-empty-text"))
		if err := os.WriteFile(filepath.Join(flags, "standalone-warning"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		b2 := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-2", "mat_t2")
		r2 := runAntigravityWarmTurn(t, b2, cwd, "task-2", r1.SessionID, "brief-v1", "")
		if r2.Status != "failed" {
			t.Fatalf("Turn 2 Status = %q, want failed", r2.Status)
		}
		if strings.HasPrefix(r2.Error, taskfailure.AntigravityTransientFailurePrefix) {
			t.Fatalf("Turn 2 Error = %q, must not inherit Turn 1 tool completion", r2.Error)
		}
		if got := taskfailure.Classify(r2.Error); got != taskfailure.ReasonAgentUnknown {
			t.Fatalf("Classify(%q) = %q, want %q", r2.Error, got, taskfailure.ReasonAgentUnknown)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
		if n := countFileLines(t, spawnLog); n != 1 {
			t.Fatalf("spawns = %d, want 1", n)
		}
	})

	t.Run("session/load replayed tool does not count for current turn 404", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := flagsPath(t, dir)
		if err := os.WriteFile(filepath.Join(flags, "load-replay-tool"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(flags, "standalone-warning"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "ses-warm-1", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed", res.Status)
		}
		if strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix) {
			t.Fatalf("Error = %q, replayed session/load tool must not trigger transient tag", res.Error)
		}
		if got := taskfailure.Classify(res.Error); got != taskfailure.ReasonAgentUnknown {
			t.Fatalf("Classify(%q) = %q, want %q", res.Error, got, taskfailure.ReasonAgentUnknown)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("session/prompt RPC -32603 Internal error with 404 after tool tags as provider_network", func(t *testing.T) {
		dir, _, pool := newAntigravityWarmTestEnv(t)
		cwd := filepath.Join(dir, "work")
		flags := flagsPath(t, dir)
		if err := os.WriteFile(filepath.Join(flags, "tool-then-rpc-404"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		antigravityFakePath = filepath.Join(dir, "agy")
		t.Cleanup(func() { antigravityFakePath = "" })

		b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
		res := runAntigravityWarmTurn(t, b, cwd, "task-1", "", "brief-v1", "")
		if res.Status != "failed" {
			t.Fatalf("Status = %q, want failed (result=%+v)", res.Status, res)
		}
		if !strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix+": ") {
			t.Fatalf("Error = %q, want transient mid-turn prefix", res.Error)
		}
		if got := taskfailure.Classify(res.Error); got != taskfailure.ReasonAgentProviderNetwork {
			t.Fatalf("Classify(%q) = %q, want %q", res.Error, got, taskfailure.ReasonAgentProviderNetwork)
		}
		if res.SessionID != "ses-warm-1" || res.ResumeRejected {
			t.Fatalf("session = %q resumeRejected = %v, want ses-warm-1 preserved", res.SessionID, res.ResumeRejected)
		}
		if pool.Len() != 0 {
			t.Fatalf("pool.Len() = %d, want 0", pool.Len())
		}
	})

	t.Run("antigravityWarmCanTagTransient guard matrix", func(t *testing.T) {
		const notFound = "NOT_FOUND (code 404): Requested entity was not found."
		const eof = `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": EOF`
		const bareAttemptlessEOF = `request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": unexpected EOF`
		const attemptlessEOF = `generating and executing: ` + bareAttemptlessEOF
		const apiErrEOF = `API error: ` + bareAttemptlessEOF
		const cid = "87a6d8f2-8523-46fc-8fc9-87e630cbe295"

		for _, tc := range []struct {
			name         string
			detail       string
			toolFinished bool
			sawTool      bool
			sessionID    string
			resumeID     string
			rejected     bool
			want         bool
		}{
			{name: "404 after tool with session", detail: notFound, toolFinished: true, sawTool: true, sessionID: "ses-1", want: true},
			{name: "404 after tool without session", detail: notFound, toolFinished: true, sawTool: true, sessionID: "", want: false},
			{name: "eof after tool without session", detail: eof, toolFinished: true, sawTool: true, sessionID: "", want: false},
			{name: "eof before tool without session", detail: eof, toolFinished: false, sawTool: false, sessionID: "", want: true},
			{name: "attemptless generating eof after tool with session", detail: attemptlessEOF, toolFinished: true, sawTool: true, sessionID: "ses-1", want: true},
			{name: "attemptless generating eof after tool without session", detail: attemptlessEOF, toolFinished: true, sawTool: true, sessionID: "", want: false},
			{name: "attemptless generating eof before tool without session", detail: attemptlessEOF, toolFinished: false, sawTool: false, sessionID: "", want: true},
			{name: "bare attemptless eof after tool with session", detail: bareAttemptlessEOF, toolFinished: true, sawTool: true, sessionID: "ses-1", want: true},
			{name: "api error without attempt eof after tool with session", detail: apiErrEOF, toolFinished: true, sawTool: true, sessionID: "ses-1", want: true},
			{name: "attemptless eof resume rejected suppresses tagging", detail: attemptlessEOF, toolFinished: true, sawTool: true, sessionID: "ses-1", rejected: true, want: false},
			{name: "local tool EOF excluded", detail: "MCP tool failed: read stdin: EOF", toolFinished: true, sawTool: true, sessionID: "ses-1", want: false},
			{name: "local tool prefix wrapping request failed excluded", detail: "MCP tool failed: " + bareAttemptlessEOF, toolFinished: true, sawTool: true, sessionID: "ses-1", want: false},
			{name: "non-googleapis request failed EOF excluded", detail: `request failed: Post "https://mcp.example.com/rpc": unexpected EOF`, toolFinished: true, sawTool: true, sessionID: "ses-1", want: false},
			{name: "non-transport cause on attemptless request excluded", detail: `request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent": model capacity exhausted`, toolFinished: true, sawTool: true, sessionID: "ses-1", want: false},
			{name: "resume rejected suppresses tagging", detail: notFound, toolFinished: true, sawTool: true, sessionID: "ses-1", rejected: true, want: false},
			{name: "conversation missing never tagged", detail: `conversation "` + cid + `" not found`, toolFinished: true, sawTool: true, sessionID: cid, resumeID: cid, want: false},
		} {
			if got := antigravityWarmCanTagTransient(tc.detail, tc.toolFinished, tc.sawTool, tc.sessionID, tc.resumeID, tc.rejected); got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}

		longEOFWithAuth := eof + " trace=" + strings.Repeat("a", acpMaxErrorLineLen) + " HTTP 401 unauthorized"
		formatted := antigravityWarmFormatProviderError(longEOFWithAuth, true, true, "ses-1", "", false)
		if strings.HasPrefix(formatted, taskfailure.AntigravityTransientFailurePrefix+": ") {
			t.Fatalf("antigravityWarmFormatProviderError tagged oversized EOF+401: %q", formatted)
		}
		if got := taskfailure.Classify(formatted); got != taskfailure.ReasonAgentProviderAuthOrAccess {
			t.Fatalf("Classify(antigravityWarmFormatProviderError oversized EOF+401) = %q, want %q", got, taskfailure.ReasonAgentProviderAuthOrAccess)
		}

		longAttemptlessEOFWithAuth := attemptlessEOF + " trace=" + strings.Repeat("a", acpMaxErrorLineLen) + " HTTP 401 unauthorized"
		formattedAttemptless := antigravityWarmFormatProviderError(longAttemptlessEOFWithAuth, true, true, "ses-1", "", false)
		if strings.HasPrefix(formattedAttemptless, taskfailure.AntigravityTransientFailurePrefix+": ") {
			t.Fatalf("antigravityWarmFormatProviderError tagged oversized attemptless EOF+401: %q", formattedAttemptless)
		}
		if got := taskfailure.Classify(formattedAttemptless); got != taskfailure.ReasonAgentProviderAuthOrAccess {
			t.Fatalf("Classify(antigravityWarmFormatProviderError oversized attemptless EOF+401) = %q, want %q", got, taskfailure.ReasonAgentProviderAuthOrAccess)
		}
	})

	t.Run("antigravityWarmTransientPromptError dual-field matrix", func(t *testing.T) {
		const bare404 = "NOT_FOUND (code 404): Requested entity was not found."
		const bareAttemptlessEOF = `request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": unexpected EOF`
		const attemptlessEOF = `generating and executing: ` + bareAttemptlessEOF
		const cid = "87a6d8f2-8523-46fc-8fc9-87e630cbe295"

		for _, tc := range []struct {
			name       string
			msg        string
			data       string
			resumeID   string
			wantTagged bool
			wantDetail string
			wantReason taskfailure.Reason
		}{
			{
				name:       "explicit 401 primary with generic 404 data",
				msg:        "HTTP 401 unauthorized",
				data:       bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:       "explicit quota primary with generic 404 data",
				msg:        "quota exceeded",
				data:       bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderQuotaLimit,
			},
			{
				name:       "explicit 429 primary with generic 404 data",
				msg:        "HTTP 429 rate limit exceeded",
				data:       bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderCapacityOrRateLimit,
			},
			{
				name:       "explicit 503 primary with generic 404 data",
				msg:        "UNAVAILABLE (code 503): service unavailable",
				data:       bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderServerError,
			},
			{
				name:       "explicit missing model primary with generic 404 data",
				msg:        "NOT_FOUND (code 404): Model gemini-x not found.",
				data:       bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:       "generic 404 primary with opaque trace data",
				msg:        bare404,
				data:       "trace-123",
				wantTagged: true,
				wantDetail: bare404 + " (trace-123)",
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "internal error wrapper with generic 404 data",
				msg:        "Internal error",
				data:       bare404,
				wantTagged: true,
				wantDetail: bare404,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "empty message with generic 404 data",
				msg:        "",
				data:       bare404,
				wantTagged: true,
				wantDetail: bare404,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "generic 404 primary with 403 data keeps auth precedence",
				msg:        bare404,
				data:       "PERMISSION_DENIED (code 403)",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:       "generic 404 primary with missing model data suppresses tag",
				msg:        bare404,
				data:       "NOT_FOUND (code 404): Model gemini-x not found.",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:       "generic 404 primary with missing conversation data suppresses tag",
				msg:        bare404,
				data:       `conversation "` + cid + `" not found`,
				resumeID:   cid,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "internal error wrapper with 503 data suppresses tag",
				msg:        "Internal error",
				data:       "UNAVAILABLE (code 503): service unavailable",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderServerError,
			},
			// Trailing high-priority errors past acpMaxErrorLineLen must suppress
			// mid-turn tagging before truncation, while normal long opaque traces still tag.
			{
				name:       "3900-a trace + 401 suppresses tag and preserves auth",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 3900) + " HTTP 401 unauthorized",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:       "4000-a trace + 401 suppresses tag and preserves auth",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 4000) + " HTTP 401 unauthorized",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:       "3900-a trace + quota suppresses tag and preserves quota",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 3900) + " quota exceeded",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderQuotaLimit,
			},
			{
				name:       "4000-a trace + quota suppresses tag and preserves quota",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 4000) + " quota exceeded",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderQuotaLimit,
			},
			{
				name:       "3900-a trace + 429 suppresses tag and preserves rate limit",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 3900) + " HTTP 429 rate limit exceeded",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderCapacityOrRateLimit,
			},
			{
				name:       "4000-a trace + 429 suppresses tag and preserves rate limit",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 4000) + " HTTP 429 rate limit exceeded",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderCapacityOrRateLimit,
			},
			{
				name:       "3900-a trace + 503 suppresses tag and preserves server error",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 3900) + " UNAVAILABLE (code 503): service unavailable",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderServerError,
			},
			{
				name:       "4000-a trace + 503 suppresses tag and preserves server error",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 4000) + " UNAVAILABLE (code 503): service unavailable",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderServerError,
			},
			{
				name:       "4000-a trace + missing model suppresses tag and preserves model error",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 4000) + " NOT_FOUND (code 404): Model gemini-x not found.",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:       "3900-a normal trace tags provider_network",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 3900) + " normal-trace-end",
				wantTagged: true,
				wantDetail: bare404 + " (trace=" + strings.Repeat("a", 3900) + " normal-trace-end)",
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "4000-a normal trace tags provider_network even after truncation",
				msg:        bare404,
				data:       "trace=" + strings.Repeat("a", 4000) + " normal-trace-end",
				wantTagged: true,
				wantDetail: bare404 + " (trace=" + strings.Repeat("a", 4000) + " normal-trace-end)",
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "internal error wrapper with attemptless generating EOF data",
				msg:        "Internal error",
				data:       attemptlessEOF,
				wantTagged: true,
				wantDetail: attemptlessEOF,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "attemptless EOF primary with opaque trace data",
				msg:        bareAttemptlessEOF,
				data:       "trace-123",
				wantTagged: true,
				wantDetail: bareAttemptlessEOF + " (trace-123)",
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "attemptless EOF primary with 4000-a trace + 401 suppresses tag and preserves auth",
				msg:        bareAttemptlessEOF,
				data:       "trace=" + strings.Repeat("a", 4000) + " HTTP 401 unauthorized",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentProviderAuthOrAccess,
			},
		} {
			rpcErr := &acpRPCError{Method: "session/prompt", Code: -32603, Message: tc.msg, Data: tc.data}
			detail, ok := antigravityWarmTransientPromptError(rpcErr, true, true, "ses-warm-1", tc.resumeID)
			if ok != tc.wantTagged {
				t.Fatalf("%s: ok=%v, want %v (detail=%q)", tc.name, ok, tc.wantTagged, detail)
			}
			if ok && detail != tc.wantDetail {
				t.Fatalf("%s: detail=%q, want %q", tc.name, detail, tc.wantDetail)
			}
			errText := "antigravity session/prompt failed: " + rpcErr.Error()
			if ok {
				errText = acpTruncateError(taskfailure.AntigravityTransientFailurePrefix + ": " + detail)
			}
			if got := taskfailure.Classify(errText); got != tc.wantReason {
				t.Fatalf("%s: Classify(%q) = %q, want %q", tc.name, errText, got, tc.wantReason)
			}
		}
	})

	t.Run("mid-turn custom E2E matrix", func(t *testing.T) {
		const warmTransport404 = "generating and executing: transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found."
		const bare404 = "NOT_FOUND (code 404): Requested entity was not found."
		const eof = `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": EOF`
		const bareAttemptlessEOF = `request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": unexpected EOF`
		const attemptlessEOF = `generating and executing: ` + bareAttemptlessEOF
		const apiErrEOF = `API error: ` + bareAttemptlessEOF
		escapedAttemptlessEOFBytes, err := json.Marshal(attemptlessEOF)
		if err != nil {
			t.Fatal(err)
		}
		escapedAttemptlessEOF := string(escapedAttemptlessEOFBytes)

		for _, tc := range []struct {
			name         string
			resumeID     string
			replayTool   bool
			stepsMode    string
			logErr       string
			warnText     string
			rpcErrorJSON string
			wantTagged   bool
			wantReason   taskfailure.Reason
			wantRejected bool
		}{
			{
				name:       "log transport 404 after tool completed",
				stepsMode:  "completed_tool",
				logErr:     warmTransport404,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "log bare 404 after tool completed",
				stepsMode:  "completed_tool",
				logErr:     bare404,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "standalone synthetic warning 404 after tool completed",
				stepsMode:  "completed_tool",
				warnText:   "⚠ " + bare404,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:         "jsonrpc -32603 404 after tool completed",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"Internal error","data":"` + bare404 + `"}`,
				wantTagged:   true,
				wantReason:   taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "upstream transport EOF after tool completed",
				stepsMode:  "completed_tool",
				logErr:     eof,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "upstream transport EOF before any tool",
				stepsMode:  "none",
				logErr:     eof,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "network issue sentence",
				stepsMode:  "completed_tool",
				logErr:     antigravityNetworkIssueError,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "log transport 404 before any tool",
				stepsMode:  "none",
				logErr:     warmTransport404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:       "log bare 404 before any tool",
				stepsMode:  "none",
				logErr:     bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "standalone synthetic warning 404 before any tool",
				stepsMode:  "none",
				warnText:   "⚠ " + bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "log bare 404 after pending tool only",
				stepsMode:  "pending_tool",
				logErr:     bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "log bare 404 after only replayed session/load tool",
				resumeID:   "ses-warm-1",
				replayTool: true,
				stepsMode:  "none",
				logErr:     bare404,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "missing model 404 after tool completed",
				stepsMode:  "completed_tool",
				logErr:     "NOT_FOUND (code 404): Model gemini-x not found.",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:       "missing models path transport 404 after tool completed",
				stepsMode:  "completed_tool",
				logErr:     "generating and executing: transport error (NotFound, HTTP 404): models/gemini-99 not found",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:       "local tool EOF after tool completed",
				stepsMode:  "completed_tool",
				logErr:     "MCP tool failed: read stdin: EOF",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "non-transport upstream request error after tool completed",
				stepsMode:  "completed_tool",
				logErr:     `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent": model capacity exhausted`,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "other provider error after tool completed",
				stepsMode:  "completed_tool",
				logErr:     "INVALID_ARGUMENT (code 400): bad request",
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:         "refused resume at prompt time is never tagged",
				resumeID:     "ses-warm-1",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32002,"message":"ACP session not found"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentUnknown,
				wantRejected: true,
			},
			{
				name:         "explicit 401 primary with generic 404 data preserves auth",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"HTTP 401 unauthorized","data":"` + bare404 + `"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:         "explicit quota primary with generic 404 data preserves quota",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"quota exceeded","data":"` + bare404 + `"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderQuotaLimit,
			},
			{
				name:         "explicit 429 primary with generic 404 data preserves rate limit",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"HTTP 429 rate limit exceeded","data":"` + bare404 + `"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderCapacityOrRateLimit,
			},
			{
				name:         "explicit 503 primary with generic 404 data preserves server error",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"UNAVAILABLE (code 503): service unavailable","data":"` + bare404 + `"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderServerError,
			},
			{
				name:         "explicit missing model primary with generic 404 data preserves model error",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"NOT_FOUND (code 404): Model gemini-x not found.","data":"` + bare404 + `"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:         "generic 404 primary with opaque trace-123 data tags provider_network",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace-123"}`,
				wantTagged:   true,
				wantReason:   taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:         "generic 404 primary with opaque trace-123 data before any tool stays unknown",
				stepsMode:    "none",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace-123"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentUnknown,
			},
			{
				name:         "generic 404 primary with missing model data suppresses tag",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"NOT_FOUND (code 404): Model gemini-x not found."}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:         "3900-a trace + 401 preserves auth",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 3900) + ` HTTP 401 unauthorized"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:         "4000-a trace + 401 preserves auth",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 4000) + ` HTTP 401 unauthorized"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderAuthOrAccess,
			},
			{
				name:         "3900-a trace + quota preserves quota",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 3900) + ` quota exceeded"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderQuotaLimit,
			},
			{
				name:         "4000-a trace + quota preserves quota",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 4000) + ` quota exceeded"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderQuotaLimit,
			},
			{
				name:         "3900-a trace + 429 preserves rate limit",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 3900) + ` HTTP 429 rate limit exceeded"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderCapacityOrRateLimit,
			},
			{
				name:         "4000-a trace + 429 preserves rate limit",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 4000) + ` HTTP 429 rate limit exceeded"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderCapacityOrRateLimit,
			},
			{
				name:         "3900-a trace + 503 preserves server error",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 3900) + ` UNAVAILABLE (code 503): service unavailable"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderServerError,
			},
			{
				name:         "4000-a trace + 503 preserves server error",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 4000) + ` UNAVAILABLE (code 503): service unavailable"}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentProviderServerError,
			},
			{
				name:         "4000-a trace + missing model preserves model error",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 4000) + ` NOT_FOUND (code 404): Model gemini-x not found."}`,
				wantTagged:   false,
				wantReason:   taskfailure.ReasonAgentModelNotFoundOrUnavailable,
			},
			{
				name:         "4000-a normal trace tags provider_network for retry",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"` + bare404 + `","data":"trace=` + strings.Repeat("a", 4000) + ` normal-trace-end"}`,
				wantTagged:   true,
				wantReason:   taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "attemptless generating unexpected EOF log after tool completed",
				stepsMode:  "completed_tool",
				logErr:     attemptlessEOF,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "bare attemptless unexpected EOF log after tool completed",
				stepsMode:  "completed_tool",
				logErr:     bareAttemptlessEOF,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "bare attemptless unexpected EOF log before any tool",
				stepsMode:  "none",
				logErr:     bareAttemptlessEOF,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "api error without attempt unexpected EOF log after tool completed",
				stepsMode:  "completed_tool",
				logErr:     apiErrEOF,
				wantTagged: true,
				wantReason: taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:         "jsonrpc -32603 attemptless generating unexpected EOF after tool completed",
				stepsMode:    "completed_tool",
				rpcErrorJSON: `"error":{"code":-32603,"message":"Internal error","data":` + escapedAttemptlessEOF + `}`,
				wantTagged:   true,
				wantReason:   taskfailure.ReasonAgentProviderNetwork,
			},
			{
				name:       "non-googleapis request unexpected EOF after tool completed",
				stepsMode:  "completed_tool",
				logErr:     `request failed: Post "https://mcp.example.com/rpc": unexpected EOF`,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "local tool prefix wrapping upstream request failed after tool completed",
				stepsMode:  "completed_tool",
				logErr:     "MCP tool failed: " + bareAttemptlessEOF,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
			{
				name:       "attemptless generating request with non-transport cause after tool completed",
				stepsMode:  "completed_tool",
				logErr:     `generating and executing: request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent": model capacity exhausted`,
				wantTagged: false,
				wantReason: taskfailure.ReasonAgentUnknown,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir, _, pool := newAntigravityWarmTestEnv(t)
				cwd := filepath.Join(dir, "work")
				flags := flagsPath(t, dir)
				writeFlag := func(name, val string) {
					if err := os.WriteFile(filepath.Join(flags, name), []byte(val), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				writeFlag("mid-turn-custom", "1")
				writeFlag("mid-turn-steps", tc.stepsMode)
				if tc.replayTool {
					writeFlag("load-replay-tool", "1")
				}
				if tc.logErr != "" {
					writeFlag("mid-turn-log-err", tc.logErr)
				}
				if tc.warnText != "" {
					encoded, err := json.Marshal(tc.warnText)
					if err != nil {
						t.Fatal(err)
					}
					writeFlag("mid-turn-warn", string(encoded))
				}
				if tc.rpcErrorJSON != "" {
					writeFlag("mid-turn-rpc-error", tc.rpcErrorJSON)
				}

				antigravityFakePath = filepath.Join(dir, "agy")
				t.Cleanup(func() { antigravityFakePath = "" })

				b := newAntigravityWarmBackend(t, pool, map[string]string{"ANTIGRAVITY_FLAGS_DIR": flags}, "task-1", "mat_t1")
				res := runAntigravityWarmTurn(t, b, cwd, "task-1", tc.resumeID, "brief-v1", "")

				if res.Status != "failed" {
					t.Fatalf("Status = %q, want failed (result=%+v)", res.Status, res)
				}
				hasTag := strings.HasPrefix(res.Error, taskfailure.AntigravityTransientFailurePrefix+": ")
				if hasTag != tc.wantTagged {
					t.Fatalf("hasPrefix=%v want=%v (err=%q)", hasTag, tc.wantTagged, res.Error)
				}
				if tc.wantTagged && len(tc.rpcErrorJSON) > acpMaxErrorLineLen && len(res.Error) > acpMaxErrorLineLen+len("…(truncated)") {
					t.Fatalf("truncated tagged Error too long: len=%d", len(res.Error))
				}
				if got := taskfailure.Classify(res.Error); got != tc.wantReason {
					t.Fatalf("Classify(%q) = %q, want %q", res.Error, got, tc.wantReason)
				}
				if tc.wantRejected {
					if !res.ResumeRejected || res.SessionID != "" {
						t.Fatalf("SessionID=%q ResumeRejected=%v, want empty session and ResumeRejected=true", res.SessionID, res.ResumeRejected)
					}
				} else if res.SessionID != "ses-warm-1" || res.ResumeRejected {
					t.Fatalf("SessionID=%q ResumeRejected=%v, want ses-warm-1 kept", res.SessionID, res.ResumeRejected)
				}
				if pool.Len() != 0 {
					t.Fatalf("pool.Len() = %d, want 0 (failed turn must not park)", pool.Len())
				}
			})
		}
	})
}

func newAntigravityWarmTestPool(t *testing.T) *WarmSessionPool {
	t.Helper()
	pool := NewWarmSessionPool(WarmSessionPoolConfig{
		IdleTTL: 30 * time.Second,
		MaxIdle: 4,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	t.Cleanup(func() { pool.Close() })
	return pool
}

func TestAntigravityWarmGHShimRotationAndColdPrintFallback(t *testing.T) {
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
	fakeAgy := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeAgy, []byte(`#!/bin/sh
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
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"agy-gh-1"}}\n' "$id"
        ;;
      *'"method":"session/prompt"'*)
        out=$("$MULTICA_GH_PATH" auth status 2>&1 || true)
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-gh-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s|static=%s"}}}}\n' "$out" "${GH_TOKEN:-EMPTY}"
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2}}}\n' "$id"
        ;;
    esac
  done
  exit 0
fi
# Cold print fallback (triggered by CustomArgs).
out=$("$MULTICA_GH_PATH" auth status 2>&1 || true)
printf '{"event":"result","result":{"conversationId":"agy-cold-1","status":"SUCCESS","response":"%s"}}\n' "$out"
`))

	pool := newAntigravityWarmTestPool(t)
	mkEnv := func(tok string) map[string]string {
		return map[string]string{
			"PATH":                    realGHDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"MULTICA_CLI_PATH":        fakeCLI,
			"MULTICA_MANAGED_GH_AUTH": "1",
			"GH_TOKEN":                tok,
		}
	}

	b1, err := New("antigravity", Config{
		ExecutablePath: fakeAgy,
		CLIVersion:     "1.5.5",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		Env:            mkEnv("ghs_agy_rot_1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	r1 := runAntigravityWarmTurn(t, b1, dir, "task-1", "", "brief-v1", "")
	if r1.Status != "completed" || !r1.Parked || !strings.Contains(r1.Output, "arg1="+GHRelayHelperArg+" tok=ghs_agy_rot_1 host_cfg=no|static=EMPTY") {
		t.Fatalf("turn 1 = %+v", r1)
	}

	overlayBytes, err := os.ReadFile(overlayCapture)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(TaskEnvFileEnv, string(overlayBytes))
	if code := RunGHRelay([]string{realGH, "auth", "status"}); code == 0 {
		t.Fatal("RunGHRelay must fail closed while antigravity process is idle")
	}

	b2, err := New("antigravity", Config{
		ExecutablePath: fakeAgy,
		CLIVersion:     "1.5.5",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-2",
		Env:            mkEnv("ghs_agy_rot_2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	r2 := runAntigravityWarmTurn(t, b2, dir, "task-2", r1.SessionID, "brief-v1", "")
	if r2.Status != "completed" || !r2.Parked || !strings.Contains(r2.Output, "arg1="+GHRelayHelperArg+" tok=ghs_agy_rot_2 host_cfg=no|static=EMPTY") {
		t.Fatalf("turn 2 = %+v", r2)
	}
	if n := countFileLines(t, spawnLog); n != 1 {
		t.Fatalf("spawns = %d, want 1", n)
	}

	// Cold print fallback while WarmPool != nil must still prepare managed gh auth.
	b3, err := New("antigravity", Config{
		ExecutablePath: fakeAgy,
		CLIVersion:     "1.5.5",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-3",
		Env:            mkEnv("ghs_agy_cold_3"),
	})
	if err != nil {
		t.Fatal(err)
	}
	sess3, err := b3.Execute(context.Background(), "hello", ExecOptions{
		Cwd:        dir,
		CustomArgs: []string{"--print-timeout", "30s"},
		Timeout:    10 * time.Second,
	})
	if err != nil {
		t.Fatalf("cold fallback Execute: %v", err)
	}
	for range sess3.Messages {
	}
	r3 := <-sess3.Result
	if r3.Status != "completed" || !strings.Contains(r3.Output, "arg1=gh tok=ghs_agy_cold_3 host_cfg=no") {
		t.Fatalf("cold print fallback = %+v", r3)
	}
}

func TestAntigravityWarmPrepareSessionMCPOnEvictAndColdMCPDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	coldMCPCapture := filepath.Join(dir, "cold-mcp.json")
	fakeAgy := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeAgy, []byte(`#!/bin/sh
if [ "$1" = "acp" ]; then
  while IFS= read -r line; do
    id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
    case "$line" in
      *'"method":"initialize"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
        ;;
      *'"method":"session/new"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"agy-mcp-1"}}\n' "$id"
        ;;
      *'"method":"session/load"'*)
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"agy-mcp-1"}}\n' "$id"
        ;;
      *'"method":"session/prompt"'*)
        printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-mcp-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
        printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2}}}\n' "$id"
        ;;
    esac
  done
  exit 0
fi
# Cold print mode: capture the resolved .agents/mcp_config.json written by prepareAntigravityMcp.
prev=""
for arg in "$@"; do
  if [ "$prev" = "--add-dir" ] && [ -f "$arg/.agents/mcp_config.json" ]; then
    cat "$arg/.agents/mcp_config.json" > '`+coldMCPCapture+`'
  fi
  prev="$arg"
done
printf '{"event":"result","result":{"conversationId":"agy-cold-mcp-1","status":"SUCCESS","response":"ok"}}\n'
`))

	pool := newAntigravityWarmTestPool(t)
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
	b, err := New("antigravity", Config{
		ExecutablePath: fakeAgy,
		CLIVersion:     "1.5.31",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-1",
		Env:            map[string]string{"MULTICA_TOKEN": "mat_t1", "MULTICA_TASK_ID": "task-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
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
		if ev == "finish:slot-1:true:agy-mcp-1" {
			finishIdx = i
		}
	}
	if unbindIdx < 0 || finishIdx < 0 || unbindIdx >= finishIdx {
		t.Fatalf("expected unbind before finish(true), events=%v", events)
	}

	// Failing warm PrepareSessionMCP(true) must evict and respawn with slot-2.
	events = nil
	slot1Cfg := json.RawMessage(`{"mcpServers":{"apps":{"type":"http","url":"http://127.0.0.1:9/s/slot-1/apps"}}}`)
	sess2, err := b.Execute(context.Background(), "t2", ExecOptions{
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
	if got := strings.Join(events, ","); !strings.Contains(got, "prepare:warm:err,evict:antigravity:agy-mcp-1,prepare:false:slot-2") {
		t.Fatalf("unexpected warm-bind fallback events: %s", got)
	}

	// Cold print path must resolve PrepareSessionMCP(false) before prepareAntigravityMcp.
	events = nil
	sess3, err := b.Execute(context.Background(), "t3", ExecOptions{
		Cwd:               dir,
		CustomArgs:        []string{"--print-timeout", "30s"},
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
	if r3.Status != "completed" || r3.Parked {
		t.Fatalf("r3 = %+v, want cold completed & unparked", r3)
	}
	if got := strings.Join(events, ","); got != "prepare:false:slot-3,unbind:slot-3,finish:slot-3:false:" {
		t.Fatalf("cold cleanup events = %s", got)
	}
	data, err := os.ReadFile(coldMCPCapture)
	if err != nil {
		t.Fatalf("cold mcp_config.json was not passed via --add-dir: %v", err)
	}
	if strings.Contains(string(data), "/s/pending/") || !strings.Contains(string(data), "/s/slot-3/") {
		t.Fatalf("cold mcp_config = %s, want live slot-3 URL", data)
	}
}

func TestAntigravityFreshFallbackPromptOnSilentRebind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}

	dir := t.TempDir()
	promptsFile := filepath.Join(dir, "prompts.log")
	fakeAgy := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeAgy, []byte(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"agy-rebound-2"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' "$line" >> '`+promptsFile+`'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-rebound-2","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2}}}\n' "$id"
      ;;
  esac
done
`))

	pool := newAntigravityWarmTestPool(t)
	b, err := New("antigravity", Config{
		ExecutablePath: fakeAgy,
		CLIVersion:     "1.5.5",
		BuiltinRuntime: true,
		WarmPool:       pool,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		TaskID:         "task-rebind",
		Env:            map[string]string{"MULTICA_TOKEN": "mat_r", "MULTICA_TASK_ID": "task-rebind"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := b.Execute(context.Background(), "delta prompt", ExecOptions{
		Cwd:                    dir,
		ResumeSessionID:        "agy-orig-1",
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
	if res.Status != "completed" || res.SessionID != "agy-rebound-2" {
		t.Fatalf("res = %+v, want completed with agy-rebound-2", res)
	}
	data, err := os.ReadFile(promptsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[notice] FULL-BASELINE") {
		t.Fatalf("prompt = %s, want FreshFallbackPrompt with continuity notice", data)
	}
}
