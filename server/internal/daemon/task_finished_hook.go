package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// TaskFinishedHookEnv names the environment variable that configures the
// task-finished hook (see Config.TaskFinishedHook).
const TaskFinishedHookEnv = "MULTICA_TASK_FINISHED_HOOK"

// taskFinishedHookTimeout bounds one hook invocation. The hook is a
// notification side channel: a hung command must not pile up processes on a
// long-lived daemon.
const taskFinishedHookTimeout = 30 * time.Second

// taskFinishedHookOutputLimit caps how much hook output is kept for the log.
const taskFinishedHookOutputLimit = 4 << 10

// taskFinishedHookEvent is the MULTICA_HOOK_EVENT value for this hook, so one
// script can serve several hooks if more are added later.
const taskFinishedHookEvent = "task_finished"

// taskFinishedHookEnv returns the variables that describe one finished task.
//
// Every key is always set, empty when it does not apply (a chat task has no
// issue, an issue task has no chat session), so a value the daemon happened to
// inherit under the same name can never be mistaken for this task's. Only
// identifiers and the terminal status are exposed, never task output: the
// command the operator configured stays the only code that runs.
func taskFinishedHookEnv(task Task, provider, status string, duration time.Duration) []string {
	agentName := ""
	if task.Agent != nil {
		agentName = task.Agent.Name
	}
	return []string{
		"MULTICA_HOOK_EVENT=" + taskFinishedHookEvent,
		"MULTICA_TASK_ID=" + task.ID,
		"MULTICA_TASK_STATUS=" + status,
		"MULTICA_TASK_DURATION_MS=" + strconv.FormatInt(duration.Milliseconds(), 10),
		"MULTICA_WORKSPACE_ID=" + task.WorkspaceID,
		"MULTICA_WORKSPACE_SLUG=" + task.WorkspaceSlug,
		"MULTICA_ISSUE_ID=" + task.IssueID,
		"MULTICA_ISSUE_IDENTIFIER=" + task.IssueIdentifier,
		"MULTICA_CHAT_SESSION_ID=" + task.ChatSessionID,
		"MULTICA_AGENT_ID=" + task.AgentID,
		"MULTICA_AGENT_NAME=" + agentName,
		"MULTICA_AGENT_PROVIDER=" + provider,
		"MULTICA_RUNTIME_ID=" + task.RuntimeID,
	}
}

// runTaskFinishedHook starts the configured task-finished hook for a task
// that reached a terminal status ("completed", "failed" or "cancelled").
//
// It returns immediately: the hook runs in its own goroutine so a slow or
// broken command can neither hold the task slot nor change the task's
// outcome. An empty status means the task was never this daemon's to finish
// (a rejected start claim), so nothing is announced.
func (d *Daemon) runTaskFinishedHook(task Task, provider, status string, startedAt time.Time, taskLog *slog.Logger) {
	hook := d.cfg.TaskFinishedHook
	if hook == "" || status == "" {
		return
	}
	env := taskFinishedHookEnv(task, provider, status, time.Since(startedAt))
	go func() {
		// execTaskFinishedHook logs its own outcome; the error is for tests.
		_ = execTaskFinishedHook(hook, env, taskFinishedHookTimeout, taskLog)
	}()
}

// execTaskFinishedHook runs hook through the platform shell with env appended
// to the daemon's environment, waits for it, and logs how it went. The
// returned error is for tests; production callers ignore it.
func execTaskFinishedHook(hook string, env []string, timeout time.Duration, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := taskFinishedHookCommand(ctx, hook)
	cmd.Env = append(os.Environ(), env...)
	out := &cappedBuffer{limit: taskFinishedHookOutputLimit}
	cmd.Stdout = out
	cmd.Stderr = out
	// A grandchild that keeps the output pipe open must not hold Wait past
	// the deadline.
	cmd.WaitDelay = time.Second

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start).Round(time.Millisecond).String()
	switch {
	case err == nil:
		log.Debug("task-finished hook completed", "duration", elapsed)
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		log.Warn("task-finished hook timed out and was stopped",
			"timeout", timeout.String(),
			"output", out.String(),
		)
		return context.DeadlineExceeded
	default:
		log.Warn("task-finished hook failed",
			"error", err,
			"duration", elapsed,
			"output", out.String(),
		)
		return err
	}
}

// cappedBuffer keeps the first limit bytes written to it and drops the rest,
// so a chatty hook cannot grow the daemon's memory or its log.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
			b.truncated = true
		} else {
			b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	// Report the whole write as consumed so the hook never sees a short
	// write on its stdout.
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	s := strings.TrimSpace(b.buf.String())
	if b.truncated {
		s += " …(truncated)"
	}
	return s
}
