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
	scope  piCleanupScope
	exited func(context.Context) bool
}

// Only the observing daemon may recheck a timeout. Restarting the daemon or
// losing the check leaves the server fence in place for manual recovery.
func (d *Daemon) rememberPiCleanup(task Task, provider string, exited func(context.Context) bool) string {
	if exited == nil || (provider != "pi" && provider != "omp") || !task.StartClaimSupported ||
		task.ID == "" || task.AgentID == "" || task.RuntimeID == "" || task.DispatchedAt == "" {
		return ""
	}
	// Concurrent runs can fail in the same scope. Keep each dispatch's
	// evidence until a start carrying its confirmation succeeds.
	claim := protocol.PiCleanupConfirmation{TaskID: task.ID, DispatchedAt: task.DispatchedAt, Provider: provider}
	d.piCleanupChecks.Store(claim, &piCleanupCheck{
		scope:  piCleanupScope{task.AgentID, task.RuntimeID, provider},
		exited: exited,
	})
	return provider
}

func (d *Daemon) startTask(ctx context.Context, task Task, provider string, capabilities ...string) (bool, error) {
	if !task.StartClaimSupported || (provider != "pi" && provider != "omp") {
		return d.client.StartTask(ctx, task, capabilities...)
	}
	scope := piCleanupScope{task.AgentID, task.RuntimeID, provider}
	// Share one inspection budget across all prior runs for this claim.
	checkCtx, cancel := context.WithTimeout(ctx, time.Second)
	var confirmed []*piCleanupCheck
	d.piCleanupChecks.Range(func(key, value any) bool {
		if checkCtx.Err() != nil {
			return false
		}
		check := value.(*piCleanupCheck)
		if check.scope == scope && check.exited(checkCtx) && checkCtx.Err() == nil {
			task.confirmedPiCleanups = append(task.confirmedPiCleanups, key.(protocol.PiCleanupConfirmation))
			confirmed = append(confirmed, check)
		}
		return len(confirmed) < protocol.MaxPiCleanupConfirmations
	})
	cancel()
	negotiated, err := d.client.StartTask(ctx, task, capabilities...)
	if err == nil {
		for i, check := range confirmed {
			d.piCleanupChecks.CompareAndDelete(task.confirmedPiCleanups[i], check)
		}
	}
	return negotiated, err
}
