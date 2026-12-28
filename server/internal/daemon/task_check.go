package daemon

import (
	"context"
	"slices"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// taskCheckTimeout is the server-side budget of one tasks.check.
const taskCheckTimeout = 3 * time.Second

// taskCheckLoop runs the safety net for lost task hints once per daemon instead
// of once per task (MUL-12343).
func (d *Daemon) taskCheckLoop(ctx context.Context) {
	ticker := time.NewTicker(defaultHintedTaskPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.checkRunningTasks(ctx)
		}
	}
}

// checkRunningTasks asks the server about every running task over the WebSocket
// and replays the hint a task turns out to have missed. The hinted loops do the
// real work: the cancellation watcher confirms through GetTaskStatus before it
// interrupts a run, and the supplement loop claims.
//
// While the latest check succeeded, those loops skip their own safety polls. If
// it failed, or this server does not answer tasks.check, they keep polling.
func (d *Daemon) checkRunningTasks(ctx context.Context) {
	generation, supported := d.wsRPC.taskCheckConnection()
	running := d.hintedTaskIDs()
	if !supported || len(running) == 0 {
		return
	}
	for taskIDs := range slices.Chunk(running, protocol.MaxTaskCheckIDs) {
		var resp protocol.TaskCheckResponse
		if _, err := d.wsRPC.CallIfRPCV1Supported(ctx, "tasks.check", taskCheckTimeout, protocol.TaskCheckRequest{TaskIDs: taskIDs}, &resp); err != nil {
			d.wsRPC.recordTaskCheck(generation, false)
			d.logger.Debug("task check failed; tasks fall back to their own polls", "task_count", len(taskIDs), "error", err)
			return
		}
		found := make(map[string]protocol.TaskCheckResult, len(resp.Tasks))
		for _, task := range resp.Tasks {
			found[task.TaskID] = task
		}
		for _, taskID := range taskIDs {
			task, ok := found[taskID]
			if !ok || isAgentTaskTerminal(task.Status) {
				d.taskTerminalSignals.notify(taskID)
			} else if task.SupplementPending {
				d.taskSupplementSignals.notify(taskID)
			}
		}
	}
	d.wsRPC.recordTaskCheck(generation, true)
}

// hintedTaskIDs lists the tasks that wait for a terminal or supplement hint.
func (d *Daemon) hintedTaskIDs() []string {
	taskIDs := append(d.taskTerminalSignals.taskIDs(), d.taskSupplementSignals.taskIDs()...)
	slices.Sort(taskIDs)
	return slices.Compact(taskIDs)
}
