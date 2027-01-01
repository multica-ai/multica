package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Runtime rate limits (MUL-9427). The agent backend hands every rate-limit
// change the CLI reports to ExecOptions.OnRateLimits; this reporter forwards
// the newest snapshot to the server, which keeps it as the runtime's latest
// state. Only the newest snapshot matters, so a lost post is simply replaced
// by the next one.

// rateLimitFlushEvery bounds how often a running task posts rate limits. The
// CLI reports a change whenever a window's rounded percentage moves, which
// can be every model call.
const rateLimitFlushEvery = 30 * time.Second

const rateLimitReportTimeout = 5 * time.Second

type rateLimitReporter struct {
	post   func(context.Context, agent.RateLimitSnapshot) error
	log    *slog.Logger
	latest atomic.Pointer[agent.RateLimitSnapshot]

	mu       sync.Mutex
	reported *agent.RateLimitSnapshot
	// disabled is set once the server answers that it has no rate-limit
	// endpoint (an older self-hosted server), so the task stops trying.
	disabled bool
}

// observe records a snapshot. It runs on the backend's protocol reader
// goroutine, so it only stores.
func (r *rateLimitReporter) observe(snapshot agent.RateLimitSnapshot) {
	r.latest.Store(&snapshot)
}

// flush posts the newest snapshot if it differs from the last one posted.
func (r *rateLimitReporter) flush(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.disabled {
		return
	}
	latest := r.latest.Load()
	if latest == nil || (r.reported != nil && rateLimitSnapshotsEqual(*latest, *r.reported)) {
		return
	}
	postCtx, cancel := context.WithTimeout(ctx, rateLimitReportTimeout)
	defer cancel()
	err := r.post(postCtx, *latest)
	if err == nil {
		r.reported = latest
		return
	}
	if isRateLimitEndpointUnsupported(err) {
		r.disabled = true
		r.log.Debug("server does not accept rate limits; skipping", "error", err)
		return
	}
	// Not fatal: the next change, or the final flush, posts again.
	r.log.Warn("report rate limits failed", "error", err)
}

// isRateLimitEndpointUnsupported distinguishes an older server that lacks the
// rate-limit route (405 or plain-text chi "404 page not found") from an
// application-level 404 such as a deleted runtime, task, or workspace.
func isRateLimitEndpointUnsupported(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	if reqErr.StatusCode == http.StatusMethodNotAllowed {
		return true
	}
	if reqErr.StatusCode != http.StatusNotFound {
		return false
	}
	if isRuntimeNotFoundError(err) || isTaskNotFoundError(err) || isWorkspaceNotFoundError(err) {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(reqErr.Body), "{") {
		return false
	}
	return true
}

func (d *Daemon) recordPostedRateLimits(runtimeID string, snap agent.RateLimitSnapshot) {
	if runtimeID == "" {
		return
	}
	d.rateLimitMu.Lock()
	defer d.rateLimitMu.Unlock()
	if d.rateLimitLastPosted == nil {
		d.rateLimitLastPosted = make(map[string]agent.RateLimitSnapshot)
	}
	if prev, ok := d.rateLimitLastPosted[runtimeID]; ok && !prev.ObservedAt.IsZero() && !snap.ObservedAt.IsZero() && snap.ObservedAt.Before(prev.ObservedAt) {
		// Match server UpsertRuntimeRateLimit (WHERE observed_at <= EXCLUDED.observed_at):
		// a delayed response for an older observation cannot overwrite a newer
		// snapshot already stored on the server.
		return
	}
	d.rateLimitLastPosted[runtimeID] = snap
}

func (d *Daemon) hasPostedRateLimits(runtimeID string, snap agent.RateLimitSnapshot) bool {
	d.rateLimitMu.Lock()
	prev, ok := d.rateLimitLastPosted[runtimeID]
	d.rateLimitMu.Unlock()
	return ok && rateLimitSnapshotsEqual(snap, prev)
}

func (d *Daemon) clearPostedRateLimits(runtimeID string) {
	d.rateLimitMu.Lock()
	delete(d.rateLimitLastPosted, runtimeID)
	d.rateLimitMu.Unlock()
}

// rateLimitSnapshotsEqual ignores ObservedAt, which moves on every event even
// when nothing the reader shows has changed.
func rateLimitSnapshotsEqual(a, b agent.RateLimitSnapshot) bool {
	a.ObservedAt, b.ObservedAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// startRateLimitFlush wires a reporter into the task's exec options and
// returns a stop func that posts whatever is still unposted. The stop func
// must run before the task's terminal report so the snapshot from a run that
// hit its limit is stored.
func (d *Daemon) startRateLimitFlush(ctx context.Context, taskID, runtimeID string, taskLog *slog.Logger) (observe func(agent.RateLimitSnapshot), stop func()) {
	reporter := &rateLimitReporter{
		post: func(ctx context.Context, s agent.RateLimitSnapshot) error {
			if err := d.client.ReportTaskRateLimits(ctx, taskID, s); err != nil {
				return err
			}
			d.recordPostedRateLimits(runtimeID, s)
			return nil
		},
		log: taskLog,
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(rateLimitFlushEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				reporter.flush(context.WithoutCancel(ctx))
			}
		}
	}()
	return reporter.observe, sync.OnceFunc(func() {
		close(done)
		<-stopped
		reporter.flush(context.WithoutCancel(ctx))
	})
}

const (
	rateLimitProbeInitialDelay = 5 * time.Second
	rateLimitProbeInterval     = 10 * time.Minute
)

type rateLimitProbeTarget struct {
	key        string
	provider   string
	cmd        agent.Command
	runtimeIDs []string
}

type rateLimitProbeState struct {
	disabled bool
	skipped  map[string]bool
}

func newRateLimitProbeState() *rateLimitProbeState {
	return &rateLimitProbeState{
		skipped: make(map[string]bool),
	}
}

func (d *Daemon) collectRateLimitProbeTargets(ctx context.Context) []rateLimitProbeTarget {
	ids := d.allRuntimeIDs()
	if len(ids) == 0 {
		return nil
	}
	agents := d.agents()
	byKey := make(map[string]*rateLimitProbeTarget)
	var order []string
	for _, id := range ids {
		rt := d.findRuntime(id)
		if rt == nil {
			continue
		}
		if dshQuotaTarget(rt) {
			key := "dsh/" + rt.ID
			byKey[key] = &rateLimitProbeTarget{key: key, provider: rt.Provider, runtimeIDs: []string{rt.ID}}
			order = append(order, key)
			continue
		}
		if !agent.SupportsRateLimitProbe(rt.Provider) {
			continue
		}
		var execPath string
		var fixedArgs []string
		if rt.ProfileID != "" {
			customSpec, ok := d.customProfileLaunchForRuntime(rt.ID)
			if !ok {
				continue
			}
			execPath = customSpec.path
			fixedArgs = agent.FilterLaunchPrefix(rt.Provider, customSpec.fixedArgs, d.logger)
		} else if entry, ok := agents[rt.Provider]; ok {
			entry, _ = d.resolveAgentEntry(ctx, rt.Provider, entry)
			execPath = entry.Path
		} else {
			continue
		}
		key := rt.Provider + "\x00" + execPath + "\x00" + strings.Join(fixedArgs, "\x00")
		t, ok := byKey[key]
		if !ok {
			t = &rateLimitProbeTarget{
				key:      key,
				provider: rt.Provider,
				cmd:      agent.NewCommand(execPath, fixedArgs),
			}
			byKey[key] = t
			order = append(order, key)
		}
		t.runtimeIDs = append(t.runtimeIDs, rt.ID)
	}
	targets := make([]rateLimitProbeTarget, 0, len(order))
	for _, k := range order {
		targets = append(targets, *byKey[k])
	}
	return targets
}

// probeRateLimitsRound probes each distinct (provider, command) once and fans
// out changed snapshots to every local runtime sharing that CLI account.
func (d *Daemon) probeRateLimitsRound(ctx context.Context, state *rateLimitProbeState) {
	if state.disabled {
		return
	}
	targets := d.collectRateLimitProbeTargets(ctx)
	for _, target := range targets {
		if ctx.Err() != nil || state.disabled {
			return
		}
		if state.skipped[target.key] {
			continue
		}
		var snap *agent.RateLimitSnapshot
		var err error
		if target.provider == "dsh" {
			snap = dshQuotaSnapshot(d.findRuntime(target.runtimeIDs[0]), time.Now())
		} else {
			snap, err = probeRateLimits(ctx, target.provider, target.cmd)
		}
		if errors.Is(err, agent.ErrRateLimitProbePermanentSkip) {
			state.skipped[target.key] = true
			d.logger.Debug("rate limit probe permanently skipped for runtime target", "provider", target.provider)
			continue
		}
		if err != nil {
			d.logger.Debug("rate limit probe failed", "provider", target.provider, "error", err)
			continue
		}
		if snap == nil || (len(snap.Windows) == 0 && snap.Credits == nil) {
			continue
		}
		for _, runtimeID := range target.runtimeIDs {
			if ctx.Err() != nil || state.disabled {
				return
			}
			report := *snap
			if target.provider == "antigravity" && runtimeID != "" && runtimeID == os.Getenv("MULTICA_GEMINI_QUOTA_RUNTIME_ID") {
				report, _ = agent.GeminiQuota(report, "", time.Now())
			}
			// A fresh wallet sample matters even if the amount is unchanged.
			if target.provider != "dsh" && d.hasPostedRateLimits(runtimeID, report) {
				continue
			}
			postCtx, cancel := context.WithTimeout(ctx, rateLimitReportTimeout)
			err := d.client.ReportRuntimeRateLimits(postCtx, runtimeID, report)
			cancel()
			if err == nil {
				d.recordPostedRateLimits(runtimeID, report)
				continue
			}
			if isRateLimitEndpointUnsupported(err) {
				state.disabled = true
				d.logger.Debug("server does not accept runtime rate limits; skipping periodic probe", "error", err)
				return
			}
			if isRuntimeNotFoundError(err) {
				d.clearPostedRateLimits(runtimeID)
				d.logger.Debug("runtime gone while reporting rate limits; skipping", "runtime_id", runtimeID, "provider", target.provider)
				continue
			}
			d.logger.Warn("report runtime rate limits failed", "runtime_id", runtimeID, "provider", target.provider, "error", err)
		}
	}
}

// rateLimitProbeLoop periodically probes installed CLIs for subscription quota
// and reports changes to the server so idle runtimes stay fresh in the bottom
// bar and runtime pages.
func (d *Daemon) rateLimitProbeLoop(ctx context.Context) {
	state := newRateLimitProbeState()
	runtimeSetCh, unsub := d.runtimeSet.Subscribe()
	defer unsub()

	initial := time.NewTimer(rateLimitProbeInitialDelay)
	select {
	case <-ctx.Done():
		initial.Stop()
		return
	case <-initial.C:
	}

	d.probeRateLimitsRound(ctx, state)
	ticker := time.NewTicker(rateLimitProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.probeRateLimitsRound(ctx, state)
		case <-runtimeSetCh:
			d.probeRateLimitsRound(ctx, state)
		}
	}
}
