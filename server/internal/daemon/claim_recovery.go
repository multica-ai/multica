package daemon

// Undelivered-claim recovery (GH #12028).
//
// A claim can commit tasks server-side whose response never reaches the
// poller: a WS claim that times out or disconnects after its frame left, a
// response the server drops on a full send buffer, an HTTP claim that times out
// after the commit. Those tasks sit dispatched with nobody running them. The
// server's time-based reclaim redelivers them only after 90s, and the
// redelivery usually rides the same transport that just lost a response.
//
// Instead, a claim attempt that may have committed without the daemon seeing
// the result marks recovery pending. The next claim that goes out carries
// held_task_ids, the complete list of tasks this process holds; the server
// redelivers every dispatched, never-started task on this daemon's runtimes
// that is not in it. The flag clears once such a claim gets a response.
//
// The held list must be complete, or the server would hand back a task that
// is already running here. The poller is the only claimer and it is serial:
// a later claim starts only after the previous one returned, and a response
// that arrives after its call gave up is discarded. So every task this process
// has accepted is in heldTasks (added before the next claim, removed when
// handleTask returns) or has a terminal report still waiting to be delivered.

func (d *Daemon) holdTask(taskID string) {
	d.claimRecoveryMu.Lock()
	defer d.claimRecoveryMu.Unlock()
	if d.heldTasks == nil {
		d.heldTasks = make(map[string]struct{})
	}
	d.heldTasks[taskID] = struct{}{}
}

func (d *Daemon) releaseHeldTask(taskID string) {
	d.claimRecoveryMu.Lock()
	defer d.claimRecoveryMu.Unlock()
	delete(d.heldTasks, taskID)
}

// markClaimRecoveryPending records that a claim may have committed tasks whose
// response this process never processed.
func (d *Daemon) markClaimRecoveryPending() {
	d.claimRecoveryMu.Lock()
	defer d.claimRecoveryMu.Unlock()
	d.claimRecoveryPending = true
}

// finishClaimRecovery clears the pending flag after a claim that carried the
// held list got a response.
func (d *Daemon) finishClaimRecovery() {
	d.claimRecoveryMu.Lock()
	defer d.claimRecoveryMu.Unlock()
	d.claimRecoveryPending = false
}

// claimRecoveryHeldTaskIDs returns the held list to send when recovery is
// pending. ok is false when nothing is pending, or when the list cannot be
// proven complete; recovery then stays pending and the server's time-based
// reclaim remains the fallback.
func (d *Daemon) claimRecoveryHeldTaskIDs() (held []string, ok bool) {
	d.claimRecoveryMu.Lock()
	if !d.claimRecoveryPending {
		d.claimRecoveryMu.Unlock()
		return nil, false
	}
	seen := make(map[string]struct{}, len(d.heldTasks))
	for id := range d.heldTasks {
		seen[id] = struct{}{}
	}
	d.claimRecoveryMu.Unlock()

	// A task whose terminal report has not reached the server yet is still
	// dispatched there when it failed before StartTask; redelivering it would
	// run it again.
	if d.terminalReports != nil {
		pending, err := d.terminalReports.list()
		if err != nil {
			d.logger.Debug("claim recovery: terminal report queue unreadable; deferring recovery", "error", err)
			return nil, false
		}
		for _, item := range pending {
			seen[item.report.taskID] = struct{}{}
		}
	}

	held = make([]string, 0, len(seen))
	for id := range seen {
		held = append(held, id)
	}
	return held, true
}
