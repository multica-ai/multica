package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHermesWarmACPScript speaks just enough ACP for warm-session tests: it
// serves initialize, session/new, session/resume and session/prompt over one
// long-lived stdin loop (the way a pooled process stays alive across turns).
// Every spawn and every prompt appends a line to $SPAWN_LOG so tests can tell
// whether a turn reused the process and what task-env overlay it saw.
func fakeHermesWarmACPScript() string {
	return `#!/bin/sh
printf 'spawn pid=%s token=%s\n' "$$" "${MULTICA_TOKEN:-none}" >> "$SPAWN_LOG"
n=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_warm","models":{"currentModelId":"aigw:deepseek-flash","availableModels":[{"modelId":"aigw:deepseek-flash","name":"deepseek-flash"}]}}}\n' "$id"
      ;;
    *'"method":"session/resume"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_warm"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      n=$((n + 1))
      printf 'prompt pid=%s n=%s overlay_token=%s\n' "$$" "$n" "$(sed -n 's/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE" 2>/dev/null)" >> "$SPAWN_LOG"
      case "$line" in
        *"please hang"*)
          sleep 30
          ;;
        *"please fail"*)
          printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"rate limit exceeded"}}\n' "$id"
          ;;
        *)
          printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_warm","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"reply-%s"}}}}\n' "$n"
          printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
          ;;
      esac
      ;;
  esac
done
`
}

func runHermesWarmTurn(t *testing.T, backend Backend, env map[string]string, prompt, resumeSessionID, token, cwd string) Result {
	t.Helper()
	env["MULTICA_TOKEN"] = token
	session, err := backend.Execute(context.Background(), prompt, ExecOptions{
		Timeout:         10 * time.Second,
		ResumeSessionID: resumeSessionID,
		Cwd:             cwd,
	})
	if err != nil {
		t.Fatalf("execute %q: %v", prompt, err)
	}
	var text strings.Builder
	go func() {
		for msg := range session.Messages {
			if msg.Type == MessageText {
				text.WriteString(msg.Content)
			}
		}
	}()
	select {
	case result := <-session.Result:
		if result.Status == "completed" && result.Output == "" {
			t.Fatalf("turn %q completed with empty output (messages %q)", prompt, text.String())
		}
		return result
	case <-time.After(10 * time.Second):
		t.Fatalf("timeout waiting for turn %q result", prompt)
		return Result{}
	}
}

func newHermesWarmTestBackend(t *testing.T) (Backend, map[string]string, string, string) {
	t.Helper()
	dir := t.TempDir()
	hermesHome := filepath.Join(dir, "hermes-home")
	if err := os.MkdirAll(hermesHome, 0o700); err != nil {
		t.Fatalf("mkdir hermes home: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("model:\n  default: test\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hermesHome, ".env"), []byte("HERMES_YOLO_MODE=1\n"), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}
	spawnLog := filepath.Join(dir, "spawn.log")
	fakePath := filepath.Join(dir, "hermes")
	writeTestExecutable(t, fakePath, []byte(fakeHermesWarmACPScript()))
	workdir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	env := map[string]string{
		"SPAWN_LOG":     spawnLog,
		"MULTICA_TOKEN": "mat_turn1",
		"HERMES_HOME":   hermesHome,
	}
	backend, err := New("hermes", Config{
		ExecutablePath: fakePath,
		Logger:         slog.Default(),
		Env:            env,
		WarmPool:       NewWarmSessionPool(WarmSessionPoolConfig{Logger: slog.Default()}),
	})
	if err != nil {
		t.Fatalf("new hermes backend: %v", err)
	}
	return backend, env, spawnLog, workdir
}

func TestHermesWarmSessionReusesProcessAcrossTurns(t *testing.T) {
	backend, env, spawnLog, workdir := newHermesWarmTestBackend(t)

	first := runHermesWarmTurn(t, backend, env, "first turn", "", "mat_turn1", workdir)
	if first.Status != "completed" || first.SessionID != "ses_warm" {
		t.Fatalf("turn 1 = %+v, want completed ses_warm", first)
	}
	second := runHermesWarmTurn(t, backend, env, "second turn", first.SessionID, "mat_turn2", workdir)
	if second.Status != "completed" || second.SessionID != first.SessionID {
		t.Fatalf("turn 2 = %+v, want completed ses_warm", second)
	}

	data, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatalf("read spawn log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("spawn log lines = %q, want 1 spawn + 2 prompts", lines)
	}
	if c := strings.Count(string(data), "spawn pid="); c != 1 {
		t.Fatalf("spawn count = %d, want 1 warm process reused across turns (%q)", c, string(data))
	}
	// The pooled process must not carry the volatile task token in its static
	// environment; each turn's token travels through the overlay file instead.
	if strings.Contains(lines[0], "token=mat_") {
		t.Fatalf("spawn line leaked the task token into the pooled environment: %q", lines[0])
	}
	if !strings.Contains(lines[1], "overlay_token=mat_turn1") {
		t.Fatalf("turn 1 overlay token missing: %q", lines[1])
	}
	if !strings.Contains(lines[2], "overlay_token=mat_turn2") {
		t.Fatalf("turn 2 overlay token missing: %q", lines[2])
	}
	pid1 := strings.SplitN(strings.TrimPrefix(lines[0], "spawn pid="), " ", 2)[0]
	if !strings.Contains(lines[2], "pid="+pid1+" ") {
		t.Fatalf("turn 2 ran on a different pid than turn 1 (%q vs %q)", lines[0], lines[2])
	}
}

func TestHermesWarmSessionClosesProcessWhenTurnTimesOut(t *testing.T) {
	backend, env, spawnLog, workdir := newHermesWarmTestBackend(t)

	first := runHermesWarmTurn(t, backend, env, "first turn", "", "mat_turn1", workdir)
	if first.Status != "completed" {
		t.Fatalf("turn 1 = %+v, want completed", first)
	}

	env["MULTICA_TOKEN"] = "mat_turn2"
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	session, err := backend.Execute(ctx, "please hang", ExecOptions{
		Timeout:         10 * time.Second,
		ResumeSessionID: first.SessionID,
		Cwd:             workdir,
	})
	if err != nil {
		t.Fatalf("execute hanging turn: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	var timedOut Result
	select {
	case timedOut = <-session.Result:
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for hanging turn result")
	}
	if timedOut.Status != "timeout" && timedOut.Status != "aborted" && timedOut.Status != "failed" {
		t.Fatalf("hanging turn = %+v, want a non-completed status", timedOut)
	}

	third := runHermesWarmTurn(t, backend, env, "third turn", first.SessionID, "mat_turn3", workdir)
	if third.Status != "completed" {
		t.Fatalf("turn 3 = %+v, want completed", third)
	}

	data, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatalf("read spawn log: %v", err)
	}
	if c := strings.Count(string(data), "spawn pid="); c != 2 {
		t.Fatalf("spawn count = %d, want 2 (timed-out process closed, next turn cold-starts): %q", c, string(data))
	}
}

func TestHermesWarmSessionClosesProcessAfterFailedTurn(t *testing.T) {
	backend, env, spawnLog, workdir := newHermesWarmTestBackend(t)

	first := runHermesWarmTurn(t, backend, env, "first turn", "", "mat_turn1", workdir)
	if first.Status != "completed" {
		t.Fatalf("turn 1 = %+v, want completed", first)
	}
	failed := runHermesWarmTurn(t, backend, env, "please fail", first.SessionID, "mat_turn2", workdir)
	if failed.Status != "failed" {
		t.Fatalf("turn 2 = %+v, want failed", failed)
	}
	third := runHermesWarmTurn(t, backend, env, "third turn", first.SessionID, "mat_turn3", workdir)
	if third.Status != "completed" {
		t.Fatalf("turn 3 = %+v, want completed", third)
	}

	data, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatalf("read spawn log: %v", err)
	}
	// A failed turn is never parked: turn 3 must have cold-started a new process.
	if c := strings.Count(string(data), "spawn pid="); c != 2 {
		t.Fatalf("spawn count = %d, want 2 (healthy process closed after the failed turn): %q", c, string(data))
	}
}
