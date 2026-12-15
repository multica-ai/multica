package agent

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// fakeClaudeBackgroundScript replays the stream Claude Code 2.1.339 emits for
// a turn that ends while a backgrounded Bash runs: the task is listed, the
// turn's result arrives, the task ends and the list empties, and Claude opens
// a new turn to deliver the notification. That turn fires a hook callback and
// waits for its reply on stdin, as a real tool call under SDK hooks does.
// CLAUDE_FAKE_BG_MODE varies the tail:
//
//	notify      the notification turn runs and answers BG_DONE (default)
//	no_turn     the task ends but no new turn starts
//	never_ends  the task never ends
//	error       the turn ends with an error result while the task runs
const fakeClaudeBackgroundScript = `#!/bin/sh
mode="${CLAUDE_FAKE_BG_MODE:-notify}"
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"multica-supplement-initialize","response":{}}}\n'
      ;;
    *'"type":"user"'*)
      printf '{"type":"system","subtype":"init","session_id":"claude-bg-1"}\n'
      printf '{"type":"assistant","message":{"id":"msg-1","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"STARTED"}]}}\n'
      printf '{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"bg1","task_type":"local_bash"}],"session_id":"claude-bg-1"}\n'
      if [ "$mode" = error ]; then
        printf '{"type":"result","subtype":"error","session_id":"claude-bg-1","result":"rate limit exceeded","is_error":true}\n'
        continue
      fi
      printf '{"type":"result","subtype":"success","session_id":"claude-bg-1","result":"STARTED","is_error":false}\n'
      [ "$mode" = never_ends ] && continue
      sleep 0.3
      printf '{"type":"system","subtype":"task_notification","task_id":"bg1","status":"completed","session_id":"claude-bg-1"}\n'
      printf '{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":"claude-bg-1"}\n'
      [ "$mode" = no_turn ] && continue
      printf '{"type":"system","subtype":"init","session_id":"claude-bg-1"}\n'
      printf '{"type":"control_request","request_id":"hook-1","request":{"subtype":"hook_callback","callback_id":"multica-supplement-PreToolUse","input":{"hook_event_name":"PreToolUse"}}}\n'
      if IFS= read -r reply && case "$reply" in *'"request_id":"hook-1"'*) true ;; *) false ;; esac; then
        printf '{"type":"assistant","message":{"id":"msg-2","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"BG_DONE"}]}}\n'
        printf '{"type":"result","subtype":"success","session_id":"claude-bg-1","result":"BG_DONE","is_error":false}\n'
      else
        printf '{"type":"result","subtype":"success","session_id":"claude-bg-1","result":"hook unanswered","is_error":false}\n'
        exit 0
      fi
      ;;
  esac
done
`

type claudeBackgroundRun struct {
	result Result
	parked int
}

func runClaudeBackgroundFake(t *testing.T, mode string, pooled bool) claudeBackgroundRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	dir := t.TempDir()
	fakeClaude := filepath.Join(dir, "claude")
	writeTestExecutable(t, fakeClaude, []byte(fakeClaudeBackgroundScript))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var pool *WarmSessionPool
	if pooled {
		pool = NewWarmSessionPool(WarmSessionPoolConfig{IdleTTL: 30 * time.Second, MaxIdle: 4, Logger: logger})
		t.Cleanup(func() { pool.Close() })
	}
	cfg := Config{
		ExecutablePath: fakeClaude,
		Logger:         logger,
		TaskID:         "task-bg",
		Env:            map[string]string{"CLAUDE_FAKE_BG_MODE": mode, "MULTICA_TASK_ID": "task-bg"},
	}
	if pool != nil {
		cfg.WarmPool = pool
	}
	b, err := New("claude", cfg)
	if err != nil {
		t.Fatalf("New(claude): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := b.Execute(ctx, "run it in the background", ExecOptions{
		Cwd:                  dir,
		Model:                "claude-opus-5-5",
		Timeout:              15 * time.Second,
		EnableTaskSupplement: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	go func() {
		for range sess.Messages {
		}
	}()
	select {
	case res := <-sess.Result:
		run := claudeBackgroundRun{result: res}
		if pool != nil {
			run.parked = pool.Len()
		}
		return run
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the run's result")
	}
	return claudeBackgroundRun{}
}

// A turn that ends while a background task runs must stay open until the
// task's notification turn has run: its hooks are answered and its result is
// the run's answer. A pooled process is parked only after that.
func TestClaudeHoldsResultWhileBackgroundTasksRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pooled bool
	}{{"one_shot", false}, {"pooled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			run := runClaudeBackgroundFake(t, "notify", tc.pooled)
			if run.result.Status != "completed" || run.result.Output != "BG_DONE" {
				t.Fatalf("result = %+v, want completed with the notification turn's BG_DONE", run.result)
			}
			if run.result.SessionID != "claude-bg-1" {
				t.Fatalf("session id = %q", run.result.SessionID)
			}
			if tc.pooled && run.parked != 1 {
				t.Fatalf("pooled process parked = %d, want 1 once its background work is done", run.parked)
			}
		})
	}
}

// When the last task ends and Claude opens no new turn, the held result is the
// answer, after claudeBackgroundReleaseAfter.
func TestClaudeReleasesHeldResultWhenNoTurnFollows(t *testing.T) {
	claudeBackgroundReleaseAfterNanos.Store(int64(200 * time.Millisecond))
	t.Cleanup(func() { claudeBackgroundReleaseAfterNanos.Store(0) })
	for _, tc := range []struct {
		name   string
		pooled bool
	}{{"one_shot", false}, {"pooled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			run := runClaudeBackgroundFake(t, "no_turn", tc.pooled)
			if run.result.Status != "completed" || run.result.Output != "STARTED" {
				t.Fatalf("result = %+v, want completed with the held STARTED", run.result)
			}
			if tc.pooled && run.parked != 1 {
				t.Fatalf("pooled process parked = %d, want 1: no background work is left", run.parked)
			}
		})
	}
}

// A task that outlives claudeBackgroundHoldMax ends the hold with the answer
// the run has. A pooled process with that work still running is not parked.
func TestClaudeHoldLimitPassesResultAndDoesNotParkLiveWork(t *testing.T) {
	claudeBackgroundHoldMaxNanos.Store(int64(300 * time.Millisecond))
	t.Cleanup(func() { claudeBackgroundHoldMaxNanos.Store(0) })
	for _, tc := range []struct {
		name   string
		pooled bool
	}{{"one_shot", false}, {"pooled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			run := runClaudeBackgroundFake(t, "never_ends", tc.pooled)
			if run.result.Status != "completed" || run.result.Output != "STARTED" {
				t.Fatalf("result = %+v, want completed with the held STARTED", run.result)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("hold limit took %v", elapsed)
			}
			if tc.pooled && run.parked != 0 {
				t.Fatalf("pooled process with live background work was parked")
			}
		})
	}
}

// An error result is final at once, background tasks or not.
func TestClaudeErrorResultIsNotHeldForBackgroundTasks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pooled bool
	}{{"one_shot", false}, {"pooled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			run := runClaudeBackgroundFake(t, "error", tc.pooled)
			if run.result.Status != "failed" {
				t.Fatalf("result = %+v, want failed", run.result)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("error result took %v, want it passed on at once", elapsed)
			}
			if tc.pooled && run.parked != 0 {
				t.Fatalf("errored process was parked")
			}
		})
	}
}
