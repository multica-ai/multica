package substratebridge

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Bridge is the substrate bridge service: it registers as the cloud
// runtime for one substrate profile, claims Multica tasks, and drives each
// run through an ACP session in a substrate actor (run.go).
//
// Concurrency: the bridge bounds total in-flight runs with a semaphore and
// claims at most one task while a run is executing. Runs on the SAME issue
// are additionally serialized (W1): the per-issue actor must not host two
// concurrent ACP sessions, so executeRun takes a per-issue guard before the
// resume/session phase (after daemon start, so the daemon always sees the
// run started; a queued second claim waits its turn). M5 can widen this to
// N concurrent runs per bridge while keeping the per-issue exclusion.
type Bridge struct {
	cfg       Config
	ate       AteAPI
	daemon    *daemonClient
	actors    *ActorManager
	compiler  *TemplateCompiler
	log       *slog.Logger
	runtimeID string

	sem chan struct{}

	mu        sync.Mutex
	issueRuns map[string]*issueRun // W1: per-issue run exclusion
	idleAt    map[string]time.Time // actor name -> last active
	stopIdle  chan struct{}
	idleWG    sync.WaitGroup
	runWG     sync.WaitGroup // W5: in-flight runs joined on shutdown

	// W8: runs in flight per actor (candidate name pre-resolve, digest-
	// scoped name after). The idle reaper skips actors with a non-zero
	// count; actorOwner maps a resolved actor to the candidate name its
	// claiming run holds before ResolveOrReuse.
	activeRuns map[string]int
	actorOwner map[string]string
}

// issueRun is one per-issue guard slot (W1): the buffered exclusion channel
// plus the holder/waiter refcounts that keep the map entry alive exactly
// while a run holds the slot or a second run is queued on it. The refcount
// is what makes eviction safe (W5): an entry is deleted under b.mu only
// when the last holder releases with no waiter queued, so a run between
// guard acquire and release — the resolve fence — always finds its issue's
// entry and cannot be recreated while a waiter is still blocked on the old
// channel.
type issueRun struct {
	ch      chan struct{} // buffered(1); the token is the guard slot
	holders int           // runs currently holding the token
	waiters int           // runs registered but not yet holding
}

// New builds a bridge. cfg is validated; ate is the substrate control
// plane (AteClient in production, FakeAte in tests).
func New(cfg Config, ate AteAPI, log *slog.Logger) (*Bridge, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	daemon := newDaemonClient(cfg.ServerURL, cfg.OwnerToken)
	return &Bridge{
		cfg:        cfg,
		ate:        ate,
		daemon:     daemon,
		actors:     NewActorManager(ate, cfg.AteAtespace),
		compiler:   NewTemplateCompiler(ate, cfg.AteAtespace, &cfg),
		log:        log,
		sem:        make(chan struct{}, cfg.MaxConcurrentRuns),
		issueRuns:  map[string]*issueRun{},
		idleAt:     map[string]time.Time{},
		stopIdle:   make(chan struct{}),
		activeRuns: map[string]int{},
		actorOwner: map[string]string{},
	}, nil
}

// Run starts the bridge: register, heartbeat, claim loop, idle reaper.
// It blocks until ctx is cancelled. Shutdown is graceful for runs: the
// claim loop stops claiming and in-flight runs — whose contexts are
// derived without the shutdown signal — are joined before Run returns
// (W5), so a SIGTERM cannot abort a prompt mid-turn; the run completes,
// suspends and reports its terminal outcome as usual.
func (b *Bridge) Run(ctx context.Context) error {
	if err := b.register(ctx); err != nil {
		return fmt.Errorf("register substrate bridge: %w", err)
	}
	// W6 (round 4): the idle reaper only runs when idle suspension is
	// configured. Zero keeps it off entirely — no default is substituted
	// here (see DefaultIdleTTL in config.go for the process-level
	// default).
	if b.cfg.ActorIdleTTL > 0 {
		b.idleWG.Add(1)
		go b.idleReaper()
	}
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				hbCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err := b.heartbeat(hbCtx)
				cancel()
				if err != nil {
					b.log.Warn("substrate bridge heartbeat failed", "error", err)
				}
			}
		}
	}()
	defer func() {
		<-heartbeatDone
		close(b.stopIdle)
		b.idleWG.Wait()
	}()

	b.claimLoop(ctx)
	// W5: in-flight runs hold decoupled contexts; join them so Run does
	// not return (and the reaper is not torn down) while a run is still
	// driving its actor.
	b.runWG.Wait()
	return nil
}

// register posts this bridge as the cloud runtime for its profile. The
// server fences registration: profile creator-only (403) and one active
// bridge per profile (409) — this bridge surfaces both as fatal startup
// errors so the operator sees the fence instead of a silent polling loop.
func (b *Bridge) register(ctx context.Context) error {
	payload := map[string]any{
		"workspace_id": b.cfg.Workspace,
		"daemon_id":    b.cfg.DaemonID,
		"device_name":  "substrate-bridge",
		"runtimes": []map[string]any{{
			"name":         "Substrate Bridge",
			"type":         "substrate",
			"profile_id":   b.cfg.ProfileID,
			"runtime_mode": "cloud",
			"status":       "online",
			"version":      "0.1.0",
		}},
	}
	var resp struct {
		Runtimes []struct {
			ID string `json:"id"`
		} `json:"runtimes"`
	}
	if err := b.daemon.post(ctx, "/api/daemon/register", payload, &resp); err != nil {
		return err
	}
	if len(resp.Runtimes) == 0 || resp.Runtimes[0].ID == "" {
		return fmt.Errorf("register response carried no runtime id")
	}
	b.runtimeID = resp.Runtimes[0].ID
	b.log.Info("substrate bridge registered", "runtime", b.runtimeID, "profile", b.cfg.ProfileID)
	return nil
}

func (b *Bridge) heartbeat(ctx context.Context) error {
	return b.daemon.post(ctx, "/api/daemon/heartbeat", map[string]any{
		"workspace_id": b.cfg.Workspace,
		"daemon_id":    b.cfg.DaemonID,
		"runtimes": []map[string]any{{
			"id":     b.runtimeID,
			"status": "online",
		}},
	}, nil)
}

// claimLoop polls for claimed tasks. It claims at most one task at a time
// while a run executes (the semaphore is the hard cap).
func (b *Bridge) claimLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case b.sem <- struct{}{}:
			task, err := b.daemon.claim(ctx, b.runtimeID)
			if err != nil || task == nil {
				<-b.sem
				if err != nil {
					b.log.Warn("substrate bridge claim failed", "error", err)
				}
				sleepCtx(ctx, b.cfg.ClaimInterval)
				continue
			}
			b.markActive(candidateName(task))
			b.beginRun(candidateName(task)) // W8: in-flight from claim to suspend
			b.runWG.Add(1)
			go func(t *claimedTask) {
				defer b.runWG.Done()
				defer func() { <-b.sem }()
				// W5: the run must survive a shutdown signal — derive its
				// context without the shutdown cancellation. Daemon-side
				// cancellation and the run's own timeout still apply.
				runCtx := context.WithoutCancel(ctx)
				if err := b.executeRun(runCtx, t); err != nil {
					b.log.Error("substrate bridge run failed", "task", t.ID, "error", err)
				}
			}(task)
		}
	}
}

// issueGuard acquires the per-issue run slot (W1): exactly one run per
// issue may be in its resume/session phase at a time. The returned release
// func must be called. The channel is buffered(1); a second run on the
// same issue blocks on send until the current holder releases, so a
// run-level cancel (runCtx) unblocks it naturally.
//
// Each acquirer registers itself under b.mu (waiters++) before blocking on
// the send and moves the count to holders after it holds the token, so the
// release path below can tell live waiters from an empty slot. The entry
// is deleted under b.mu when the last holder releases with no waiter
// registered (W5): the refcount means the delete can never race the fence
// between a waiter's registration and its send — a waiter keeps the entry
// alive until it holds the token, and an entry deleted from the map is
// never the one a concurrent acquirer would pick up again.
func (b *Bridge) issueGuard(issueID string) func() {
	b.mu.Lock()
	e, ok := b.issueRuns[issueID]
	if !ok {
		e = &issueRun{ch: make(chan struct{}, 1)}
		b.issueRuns[issueID] = e
	}
	e.waiters++
	b.mu.Unlock()

	// Blocks while another run holds the slot.
	e.ch <- struct{}{}

	b.mu.Lock()
	e.waiters--
	e.holders++
	b.mu.Unlock()

	return func() { b.releaseIssue(issueID, e) }
}

// releaseIssue gives up the per-issue slot and deletes the entry when the
// last holder releases with no waiter queued (W5). The map-identity check
// is defensive: a delete must only ever remove the entry this release
// holds, never a replacement a concurrent acquirer created for the same
// issue after this entry was already removed.
func (b *Bridge) releaseIssue(issueID string, e *issueRun) {
	b.mu.Lock()
	e.holders--
	if e.holders == 0 && e.waiters == 0 && b.issueRuns[issueID] == e {
		delete(b.issueRuns, issueID)
	}
	b.mu.Unlock()
	// Drain this run's token; the slot becomes free for the next waiter
	// (its pending send completes when this buffer empties).
	<-e.ch
}

// candidateName is the best-known actor name for a claimed task before the
// compiled digest exists (W3: names are digest-scoped, so the exact name
// is only known after Compile). Claim-time marking of that slug keeps the
// reaper from suspending between claim and ResolveOrReuse: idleReaper
// re-checks the entry under b.mu and skips when it is gone. Names here use
// the same mu-<slug12> shape without a digest suffix, which cannot collide
// with a resolved digest-scoped actor name.
func candidateName(task *claimedTask) string {
	return "mu-" + slugID(task.WorkspaceID+"/"+task.IssueID, 12)
}

// markIdle records that the actor has no run in flight as of now, for the
// idle reaper. With the reaper disabled (ActorIdleTTL <= 0) nothing ever
// consumes or clears an entry, so none is written (W5, round-5 addendum):
// the map would otherwise grow one entry per distinct actor for the
// process lifetime.
func (b *Bridge) markIdle(actor string) {
	if b.cfg.ActorIdleTTL <= 0 {
		return
	}
	b.mu.Lock()
	b.idleAt[actor] = time.Now()
	b.mu.Unlock()
}

// markActive clears idle state for the actor (a run just started on it).
func (b *Bridge) markActive(actor string) {
	b.mu.Lock()
	delete(b.idleAt, actor)
	b.mu.Unlock()
}

// beginRun marks an actor (or its pre-resolve candidate name) as having a
// run in flight, from claim to turn-boundary suspend. The idle reaper
// skips actors with a non-zero count (W8): suspending an actor whose run
// is between claim and resume would kill the resumed session.
func (b *Bridge) beginRun(actor string) {
	b.mu.Lock()
	b.activeRuns[actor]++
	b.mu.Unlock()
}

// bindRun transfers the in-flight count from the pre-resolve candidate
// name to the resolved digest-scoped actor name, and records the mapping
// the reaper needs to find claims that are still pre-resolve (W8).
func (b *Bridge) bindRun(candidate, actor string) {
	b.mu.Lock()
	b.activeRuns[candidate]--
	if b.activeRuns[candidate] <= 0 {
		delete(b.activeRuns, candidate)
	}
	b.activeRuns[actor]++
	b.actorOwner[actor] = candidate
	b.mu.Unlock()
}

// endRun decrements the in-flight count for actor (W8) and deletes the
// owner mapping with it: bindRun records actorOwner[actor] together with a
// non-zero activeRuns count, so once the count reaches zero no claim can
// point at this actor anymore and the entry must go (W5) — the map grows
// one entry per distinct resolved actor otherwise. Safe to call without a
// matching begin (count never goes below 0 in the map).
func (b *Bridge) endRun(actor string) {
	b.mu.Lock()
	if n := b.activeRuns[actor]; n > 0 {
		b.activeRuns[actor] = n - 1
		if b.activeRuns[actor] == 0 {
			delete(b.activeRuns, actor)
			delete(b.actorOwner, actor)
		}
	}
	b.mu.Unlock()
}

// idleReaper suspends actors idle past the TTL. Deletion of long-idle
// actors is deliberately NOT implemented here: the ticket defers GC policy
// (what to delete and when) to M5; this sweep only suspends, which is
// always safe.
func (b *Bridge) idleReaper() {
	defer b.idleWG.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-b.stopIdle:
			return
		case <-ticker.C:
			b.sweepIdle()
		}
	}
}

// sweepIdle runs one reaper pass: suspend actors idle past the TTL.
// A package-private method so tests can drive it deterministically.
//
// Eligibility (idle past the cutoff) and the W8 in-flight check happen
// under ONE mutex hold, and the entry is cleared in the same hold, so a
// run that has already claimed the actor can never be suspended by this
// pass. The residual window — a claim landing after the cleared decision
// but before SuspendActor completes — is bounded by the suspend call
// itself; the next run's ResumeActor simply wakes the actor again, so the
// worst case is a re-resume, not a lost run.
func (b *Bridge) sweepIdle() {
	// W6 (round 4): zero TTL disables idle suspension entirely, even for
	// direct sweep calls in tests.
	if b.cfg.ActorIdleTTL <= 0 {
		return
	}
	cutoff := time.Now().Add(-b.cfg.ActorIdleTTL)
	var toSuspend []string
	b.mu.Lock()
	for actor, idleSince := range b.idleAt {
		if !idleSince.Before(cutoff) {
			continue
		}
		if b.activeRuns[actor] > 0 {
			continue // W8: a run is executing on this actor
		}
		if cand := b.actorOwner[actor]; cand != "" && b.activeRuns[cand] > 0 {
			continue // W8: a run is between claim and resolve on this actor
		}
		toSuspend = append(toSuspend, actor)
		// Clear now: a run claiming during the suspend call must not see
		// a stale eligible entry (W4/W8).
		delete(b.idleAt, actor)
	}
	b.mu.Unlock()
	for _, actor := range toSuspend {
		sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := b.actors.Suspend(sctx, actor, DurabilityAsync)
		cancel()
		if err != nil {
			b.log.Warn("idle suspend failed", "actor", actor, "error", err)
			// Re-add with a fresh timestamp; the next pass retries.
			b.markIdle(actor)
			continue
		}
		b.log.Info("idle actor suspended", "actor", actor)
	}
}

// wsURL renders the per-actor dial URL from the configured template.
func (b *Bridge) wsURL(actorName string) string {
	return strings.ReplaceAll(b.cfg.WSURLTemplate, "{actor}", actorName)
}

// sleepCtx sleeps d or until ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
