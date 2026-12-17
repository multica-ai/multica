//go:build !windows

package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitForFile(t *testing.T, path string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return string(data)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s was not written within %s", path, timeout)
	return ""
}

func TestExecTaskFinishedHook_PassesTheTaskAndOverridesInheritedVariables(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("HOOK_OUT", out)
	// The daemon's own environment may already carry these names (the CLI
	// reads MULTICA_WORKSPACE_ID, an agent task exports MULTICA_TASK_ID).
	t.Setenv("MULTICA_TASK_ID", "inherited-task")
	t.Setenv("MULTICA_ISSUE_IDENTIFIER", "INHERITED-1")

	env := taskFinishedHookEnv(Task{ID: "task-9", WorkspaceID: "ws-9", ChatSessionID: "chat-9"}, "claude", "failed", time.Second)
	hook := `printf '%s|%s|%s|[%s]' "$MULTICA_HOOK_EVENT" "$MULTICA_TASK_ID" "$MULTICA_TASK_STATUS" "$MULTICA_ISSUE_IDENTIFIER" > "$HOOK_OUT"`

	if err := execTaskFinishedHook(hook, env, 10*time.Second, slog.Default()); err != nil {
		t.Fatalf("execTaskFinishedHook: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read hook output: %v", err)
	}
	if want := "task_finished|task-9|failed|[]"; string(got) != want {
		t.Fatalf("hook saw %q, want %q", got, want)
	}
}

func TestExecTaskFinishedHook_ReportsFailureWithItsOutput(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	err := execTaskFinishedHook(`echo "webhook unreachable" >&2; exit 3`, nil, 10*time.Second, log)
	if err == nil {
		t.Fatal("execTaskFinishedHook returned nil for a hook that exited 3")
	}
	if !strings.Contains(logs.String(), "task-finished hook failed") || !strings.Contains(logs.String(), "webhook unreachable") {
		t.Fatalf("failure log should name the hook and carry its output, got:\n%s", logs.String())
	}
}

func TestExecTaskFinishedHook_StopsAHungHookAtTheTimeout(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("HOOK_OUT", out)

	start := time.Now()
	// The background child inherits the output pipe, so without the process
	// group kill and WaitDelay this would block for the full 30s.
	err := execTaskFinishedHook(`sleep 30 & sleep 30; printf done > "$HOOK_OUT"`, nil, 200*time.Millisecond, slog.Default())
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("execTaskFinishedHook error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("hung hook held execTaskFinishedHook for %s", elapsed)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Fatal("hook kept running past its timeout and wrote its output")
	}
}

func TestRunTaskFinishedHook_RunsForATerminalTaskWithoutBlocking(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("HOOK_OUT", out)

	d := &Daemon{
		cfg:    Config{TaskFinishedHook: `sleep 0.2; printf '%s %s' "$MULTICA_TASK_ID" "$MULTICA_TASK_STATUS" > "$HOOK_OUT"`},
		logger: slog.Default(),
	}
	start := time.Now()
	d.runTaskFinishedHook(Task{ID: "task-async"}, "claude", "cancelled", time.Now(), slog.Default())
	if returned := time.Since(start); returned > 150*time.Millisecond {
		t.Fatalf("runTaskFinishedHook blocked for %s; it must return before the hook finishes", returned)
	}

	if got := waitForFile(t, out, 10*time.Second); got != "task-async cancelled" {
		t.Fatalf("hook saw %q, want %q", got, "task-async cancelled")
	}
}

func TestRunTaskFinishedHook_SkipsWithoutAHookOrATerminalStatus(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("HOOK_OUT", out)
	hook := `printf ran > "$HOOK_OUT"`

	// No hook configured: nothing to run.
	(&Daemon{logger: slog.Default()}).runTaskFinishedHook(Task{ID: "task-a"}, "claude", "completed", time.Now(), slog.Default())
	// Empty status: a rejected start claim, never this daemon's task.
	(&Daemon{cfg: Config{TaskFinishedHook: hook}, logger: slog.Default()}).runTaskFinishedHook(Task{ID: "task-b"}, "claude", "", time.Now(), slog.Default())

	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(out); err == nil {
		t.Fatal("hook ran although it was not configured or the task was not terminal")
	}
}
