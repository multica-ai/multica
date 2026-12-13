package daemon

import (
	"context"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type piCleanupScope struct {
	agent, runtime, provider string
}

type piCleanupCheck struct {
	confirmation protocol.PiCleanupConfirmation
	exited       func(context.Context) bool
}

// Only the observing daemon may recheck a timeout. Restarting the daemon or
// losing the check leaves the server fence in place for manual recovery.
func (d *Daemon) rememberPiCleanup(task Task, provider string, exited func(context.Context) bool) string {
	if exited == nil || (provider != "pi" && provider != "omp") || !task.StartClaimSupported ||
		task.ID == "" || task.AgentID == "" || task.RuntimeID == "" || task.DispatchedAt == "" {
		return ""
	}
	scope := piCleanupScope{task.AgentID, task.RuntimeID, provider}
	d.piCleanupChecks.Store(scope, &piCleanupCheck{
		confirmation: protocol.PiCleanupConfirmation{TaskID: task.ID, DispatchedAt: task.DispatchedAt, Provider: provider},
		exited:       exited,
	})
	return provider
}

func (d *Daemon) startTask(ctx context.Context, task Task, provider string, capabilities ...string) (bool, error) {
	scope := piCleanupScope{task.AgentID, task.RuntimeID, provider}
	pending, ok := d.piCleanupChecks.Load(scope)
	if !ok || !task.StartClaimSupported {
		return d.client.StartTask(ctx, task, capabilities...)
	}
	check := pending.(*piCleanupCheck)
	// One read-only pass per claim. A failed inspection, a live process or
	// an expired budget all leave the normal start guard in charge.
	checkCtx, cancel := context.WithTimeout(ctx, time.Second)
	if check.exited(checkCtx) && checkCtx.Err() == nil {
		task.confirmedPiCleanup = &check.confirmation
	}
	cancel()
	negotiated, err := d.client.StartTask(ctx, task, capabilities...)
	if err == nil && task.confirmedPiCleanup != nil {
		d.piCleanupChecks.CompareAndDelete(scope, check)
	}
	return negotiated, err
}
