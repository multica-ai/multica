package daemon

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// RestartHandoff travels in the existing profile-locked shutdown record,
// including when launchd or systemd starts the replacement. It authorizes a
// receipt only, never an instruction to restart.
type RestartHandoff struct {
	Request   protocol.PendingRestart
	RuntimeID string
	Server    string
	Receipt   string
	At        time.Time
}

// EnableManualRestart is called only by the CLI foreground entrypoint.
// preflight re-resolves the original flags, environment and on-disk login.
func (d *Daemon) EnableManualRestart(preflight func(context.Context, string) error, previous *RestartHandoff) {
	if d.cfg.LaunchedBy != "" && d.cfg.LaunchedBy != "cli" {
		return
	}
	d.bootID = strings.ReplaceAll(uuid.NewString(), "-", "")
	d.restartPreflight = preflight
	d.client.restartInstance = d.restartInstance
	if previous != nil && sameServer(previous.Server, d.cfg.ServerBaseURL) && !previous.At.After(time.Now()) && time.Since(previous.At) < 5*time.Minute &&
		previous.Request.InstanceID != d.bootID && validRestartID(previous.Receipt) {
		d.previousRestart = previous
	}
}

// sameServer compares normalized addresses: the process that handed over may be
// an older CLI that still used the hosted cloud's website address.
func sameServer(previous, current string) bool {
	normalized, err := NormalizeServerBaseURL(previous)
	return err == nil && normalized == current
}

func validRestartID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 32 && err == nil
}

func (d *Daemon) restartInstance() *protocol.RestartInstance {
	if d.bootID == "" {
		return nil
	}
	return &protocol.RestartInstance{ID: d.bootID, Profile: d.cfg.Profile, PID: os.Getpid(), ActiveTasks: d.activeTasks.Load()}
}

func (d *Daemon) RestartHandoff() *RestartHandoff {
	d.restartMu.Lock()
	defer d.restartMu.Unlock()
	return d.restartHandoff
}

func (d *Daemon) reportRestart(ctx context.Context, runtimeID, id string, report protocol.RestartReport) (protocol.RestartGrant, error) {
	var grant protocol.RestartGrant
	if _, err := uuid.Parse(runtimeID); err != nil || !validRestartID(id) {
		return grant, fmt.Errorf("invalid restart target")
	}
	err := d.client.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/restart/%s/result", runtimeID, id), report, &grant)
	return grant, err
}

// Never trust an offer as authorization. The server must still grant this
// exact operation after the local idle barrier and the fresh login check.
// While busy we hold no barrier and accept no grant. Heartbeats re-offer
// the request until it starts, is cancelled, or expires.
func (d *Daemon) handleRestart(runtimeID string, req protocol.PendingRestart) {
	if d.bootID == "" || req.InstanceID != d.bootID || !validRestartID(req.ID) || !d.ready.Load() || d.restartPreflight == nil {
		return
	}
	d.mu.Lock()
	ws := d.workspaces[req.WorkspaceID]
	ours := ws != nil && slices.Contains(ws.runtimeIDs, runtimeID)
	d.mu.Unlock()
	if !ours {
		return
	}
	d.queuedUpdateMu.Lock()
	defer d.queuedUpdateMu.Unlock()
	ctx, cancel := context.WithTimeout(d.recoveryContext(), 15*time.Second)
	defer cancel()
	if ctx.Err() != nil || d.RestartBinary() != "" {
		return
	}
	report := func(status string) (protocol.RestartGrant, error) {
		return d.reportRestart(ctx, runtimeID, req.ID, protocol.RestartReport{Status: status, Instance: *d.restartInstance()})
	}
	if d.queuedUpdate != nil {
		_, _ = report("unavailable")
		return
	}
	switch d.tryBeginServerUpdate(ctx) {
	case serverUpdateRuntimeBusy:
		d.waitingRestartRuntime = runtimeID
		return
	case serverUpdateAlreadyRunning:
		return
	}
	d.waitingRestartRuntime = ""
	committed := false
	defer func() {
		if !committed {
			d.releaseClaimBarrier()
			d.updating.Store(false)
		}
	}()
	target, err := d.restartTargetBinary()
	if err != nil || !executableCandidate(target) {
		_, _ = report("unavailable")
		return
	}
	checkCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	err = d.restartPreflight(checkCtx, req.OwnerID)
	stop()
	if err != nil {
		d.logger.Warn("manual restart preflight failed; keeping the current daemon", "error", err)
		_, _ = report("preflight_failed")
		return
	}
	grant, err := report("restarting")
	if err != nil || grant.ID != req.ID || !validRestartID(grant.Receipt) || ctx.Err() != nil {
		d.logger.Info("manual restart not granted; resuming claims", "request_id", req.ID)
		return
	}
	handoff := &RestartHandoff{Request: req, RuntimeID: runtimeID, Server: d.cfg.ServerBaseURL, Receipt: grant.Receipt, At: time.Now()}
	committed = d.scheduleRestart(target, handoff)
}

// Called once registration has finished. Cache only the requesting workspace's
// receipt and expose a path-free fallback count through local health.
func (d *Daemon) recordRestartRegistration(workspaceID string, result protocol.RestartRegistration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fallbackCounts == nil {
		d.fallbackCounts = make(map[string]int)
	}
	d.fallbackCounts[workspaceID] = len(result.Fallback)
	if prev := d.previousRestart; prev != nil && prev.Request.WorkspaceID == workspaceID {
		d.restartRegistration = &result
	}
}

func (d *Daemon) fallbackCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	total := 0
	for _, count := range d.fallbackCounts {
		total += count
	}
	return total
}

func (d *Daemon) confirmRestart(ctx context.Context) {
	prev := d.previousRestart
	if prev == nil {
		return
	}
	d.mu.Lock()
	reg := d.restartRegistration
	d.mu.Unlock()
	if reg == nil {
		reg = &protocol.RestartRegistration{Incomplete: true}
	}
	report := protocol.RestartReport{Status: "completed", Instance: *d.restartInstance(), Receipt: prev.Receipt, Registration: reg}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for _, delay := range []time.Duration{0, time.Second, 3 * time.Second, 10 * time.Second} {
		if delay > 0 && sleepWithContext(ctx, delay) != nil {
			return
		}
		if _, err := d.reportRestart(ctx, prev.RuntimeID, prev.Request.ID, report); err == nil || isUpdateWithdrawn(err) {
			return
		}
	}
	d.logger.Warn("manual restart receipt not acknowledged", "request_id", prev.Request.ID)
}
