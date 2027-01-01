package ghsnapshot

import (
	"context"
	"errors"
	"log/slog"
	"math/rand"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TxBeginner is the subset of a pgx pool the manager needs to open the
// snapshot-write transaction. *pgxpool.Pool satisfies it.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// address is the refresh unit and the dedup / single-in-flight key
// (acceptance criterion 3): one (installation, owner, repo, number) tuple, which
// may fan out to multiple github_pull_request rows across workspaces.
type address struct {
	InstallationID int64
	Owner          string
	Repo           string
	Number         int32
}

// Default tuning. The chase-window backoff climbs 30s → 1m → 2m → 5m and holds
// at 5m; a chase stops when the snapshot is decided, the PR closes, or
// maxChaseAttempts is reached — never unbounded (acceptance criterion 7). The
// TTL sweep and page-visit refresh recover anything a stopped chase misses.
var (
	defaultChaseBackoff  = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	defaultConcurrency   = 12
	defaultViewTTL       = 60 * time.Second
	defaultSweepTTL      = 10 * time.Minute
	defaultSweepInterval = 10 * time.Minute
	defaultSweepMaxRows  = int32(200)
	// PRs watched by a "wake on merge conflict" rule stay in the sweep even
	// when decided, re-fetched once their snapshot is older than this.
	defaultWatchTTL = 5 * time.Minute
	// PRs watched by an active "wake on checks finished" rule (issue or chat)
	// use a tighter TTL and sweep cadence so missed webhooks or rate-limit
	// pauses never stall --until-pr checks for tens of minutes.
	defaultChecksWatchTTL = 2 * time.Minute
	defaultWatchInterval  = time.Minute
	// After a merge into a repository, GitHub recomputes the other PRs'
	// mergeability asynchronously and may still answer with the old verdict
	// at first, so watched PRs are fetched after each of these delays.
	defaultMergeWatchDelays = []time.Duration{30 * time.Second, 3 * time.Minute}
	maxChaseAttempts        = 12
	queueBuffer             = 2048
)

// StaleThreshold is how old an open PR's last successful fetch may be before
// the card greys it out as stale. Healthy pipelines refresh open PRs at least
// every sweep interval (~10m), so crossing 30m means refreshes are not landing
// (GitHub outage, revoked key) and the shown data is last-known.
const StaleThreshold = 30 * time.Minute

// Refresh results passed to Recorder. Bounded label values.
const (
	// RefreshChanged: a PR row's stored snapshot was replaced with new content.
	RefreshChanged = "changed"
	// RefreshUnchanged: the fetch matched a PR row's stored snapshot; only its
	// fetch time advanced.
	RefreshUnchanged = "unchanged"
	// RefreshHeadMismatch: the PR row's head moved past the fetched head, so
	// the response was discarded for that row.
	RefreshHeadMismatch = "head_mismatch"
	// RefreshFailed: the fetch, the row lookup, or a row write failed.
	RefreshFailed = "failed"
)

// Recorder receives one result per PR row a fetched snapshot was applied to,
// and one RefreshFailed for a fetch or row lookup that failed.
type Recorder interface {
	RecordGitHubPRSnapshotRefresh(result string)
}

// Manager owns the outbound GitHub API refresh pipeline. A Manager whose client
// is nil/disabled is inert: every trigger method is a no-op, so a deployment
// without a GitHub App private key degrades the feature off without touching
// PR linking, merge→Done, or any other existing behavior (acceptance
// criterion 4).
type Manager struct {
	client       *Client
	queries      *db.Queries
	readSelector *dbreader.Selector
	pool         TxBeginner
	onApplied    func(ctx context.Context, prID pgtype.UUID)
	recorder     Recorder

	concurrency    int
	viewTTL        time.Duration
	sweepTTL       time.Duration
	sweepInterval  time.Duration
	sweepMaxRows   int32
	watchTTL       time.Duration
	checksWatchTTL time.Duration
	watchInterval  time.Duration
	mergeDelays    []time.Duration
	chaseBackoff   []time.Duration
	now            func() time.Time
	jitter         func() time.Duration
	// afterFunc schedules chase retries; tests replace it to fire them on demand.
	afterFunc func(time.Duration, func()) *time.Timer
	// fetch is the snapshot fetcher, a seam so tests can drive the queue /
	// backoff without a live GitHub. Defaults to FetchPRSnapshot.
	fetch func(ctx context.Context, c *Client, installationID int64, owner, repo string, number int32) (*PRSnapshot, error)

	queue chan address

	mu          sync.Mutex
	active      map[address]bool // queued OR in-flight → coalesce (single in-flight per PR)
	inFlight    map[address]bool
	trailing    map[address]bool // one event that arrived while active; replay once after the current fetch
	attempts    map[address]int  // chase attempts for the current undecided window
	chaseTimers map[address]*time.Timer
	// Last address returned by the bounded TTL sweep. The query starts after
	// this cursor and wraps, preventing a fixed first page from starving later
	// installations when early addresses repeatedly fail.
	sweepAfter address
	// The same rotation for the conflict-watch and checks-watch sweeps.
	watchAfter       address
	checksWatchAfter address
	// Secondary rate limits are scoped to the installation whose token incurred
	// them. One customer must never pause every other installation.
	rateUntil map[int64]time.Time

	ctx     context.Context
	started bool
}

// NewManager wires the pipeline. onApplied is called for a PR row when a
// refresh changed what its card shows: new snapshot content, a first snapshot
// for the current head, or a fresh fetch after the stored one went stale. The
// handler broadcasts a realtime PR update from it, so a refresh that found
// nothing new stays silent. Passing a nil client yields a disabled (no-op)
// manager.
func NewManager(client *Client, queries *db.Queries, pool TxBeginner, onApplied func(ctx context.Context, prID pgtype.UUID)) *Manager {
	return &Manager{
		client:         client,
		queries:        queries,
		readSelector:   dbreader.NewPrimaryOnly(queries),
		pool:           pool,
		onApplied:      onApplied,
		concurrency:    defaultConcurrency,
		viewTTL:        defaultViewTTL,
		sweepTTL:       defaultSweepTTL,
		sweepInterval:  defaultSweepInterval,
		sweepMaxRows:   defaultSweepMaxRows,
		watchTTL:       defaultWatchTTL,
		checksWatchTTL: defaultChecksWatchTTL,
		watchInterval:  defaultWatchInterval,
		mergeDelays:    defaultMergeWatchDelays,
		chaseBackoff:   defaultChaseBackoff,
		now:            time.Now,
		jitter:         func() time.Duration { return time.Duration(rand.Int63n(int64(250 * time.Millisecond))) },
		afterFunc:      time.AfterFunc,
		fetch:          FetchPRSnapshot,
		queue:          make(chan address, queueBuffer),
		active:         map[address]bool{},
		inFlight:       map[address]bool{},
		trailing:       map[address]bool{},
		attempts:       map[address]int{},
		chaseTimers:    map[address]*time.Timer{},
		rateUntil:      map[int64]time.Time{},
	}
}

// SetReadSelector opts the refresh worker into the API server's configured
// replica routing. It must be called before Start; managers used by tests and
// primary-only deployments retain the safe primary default from NewManager.
func (m *Manager) SetReadSelector(selector *dbreader.Selector) {
	if selector != nil {
		m.readSelector = selector
	}
}

// SetRecorder reports refresh results to r. It must be called before Start.
func (m *Manager) SetRecorder(r Recorder) {
	m.recorder = r
}

func (m *Manager) record(result string) {
	if m.recorder != nil {
		m.recorder.RecordGitHubPRSnapshotRefresh(result)
	}
}

// Enabled reports whether the pipeline will actually do anything.
func (m *Manager) Enabled() bool { return m != nil && m.client.Enabled() }

// Start launches the worker pool and the TTL sweeper under ctx. No-op (and
// safe) when the manager is disabled.
func (m *Manager) Start(ctx context.Context) {
	if !m.Enabled() {
		return
	}
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.ctx = ctx
	m.mu.Unlock()

	context.AfterFunc(ctx, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for addr := range m.attempts {
			m.cancelChaseLocked(addr)
		}
	})

	for i := 0; i < m.concurrency; i++ {
		go m.worker(ctx)
	}
	go m.sweepLoop(ctx)
	if m.watchInterval > 0 {
		go m.watchSweepLoop(ctx)
	}
}

// Enqueue schedules a refresh for a PR address. Repeated events coalesce, but
// an event that arrives while the address is queued or in flight leaves one
// trailing refresh behind. That trailing edge matters when a synchronize event
// advances the head while the old head's request is still running: the guarded
// old response is discarded, then the new head is fetched immediately. At most
// one request per address is in flight, and at most one trailing request is
// retained. Never blocks the caller.
func (m *Manager) Enqueue(installationID int64, owner, repo string, number int32) {
	if !m.Enabled() || installationID <= 0 {
		return
	}
	addr := address{InstallationID: installationID, Owner: owner, Repo: repo, Number: number}
	m.mu.Lock()
	if m.active[addr] {
		if m.inFlight[addr] {
			m.trailing[addr] = true
		}
		m.mu.Unlock()
		return
	}
	m.active[addr] = true
	m.mu.Unlock()
	m.enqueueReserved(addr)
}

func (m *Manager) enqueueReserved(addr address) {
	select {
	case m.queue <- addr:
	default:
		// Queue is saturated; drop and let the TTL sweep / next event recover
		// rather than block a webhook handler. Unmark so it can be re-enqueued.
		m.release(addr)
		slog.Warn("ghsnapshot: refresh queue full, dropping enqueue")
	}
}

// EnqueueIfConsumed is the gated entry point for event-driven triggers (the
// pull_request webhook and CI events), which fire for every PR the
// installation can see. It enqueues only when the snapshot has a consumer: a
// PR linked to an issue (which renders a snapshot card) or one watched by an
// active chat "checks finished" wakeup (which matches by address, with no
// issue link). Refreshing any other PR is pure installation quota spend.
//
// Triggers whose candidates are already consumer-scoped (page visit, wakeup
// saves, the TTL and watch sweeps) keep calling Enqueue directly, so they do
// not pay for this lookup.
//
// The gate reads primary: the pull_request webhook creates auto-links just
// before calling it. On a gate-query failure the refresh is dropped, not
// enqueued, so a database hiccup cannot release every unconsumed PR onto the
// GitHub API; the sweeps re-arm consumed PRs on their next pass.
func (m *Manager) EnqueueIfConsumed(ctx context.Context, installationID int64, owner, repo string, number int32) {
	if !m.Enabled() || m.queries == nil || installationID <= 0 {
		return
	}
	consumed, err := m.queries.HasGitHubPRSnapshotConsumer(ctx, db.HasGitHubPRSnapshotConsumerParams{
		InstallationID: installationID,
		RepoOwner:      owner,
		RepoName:       repo,
		PrNumber:       number,
	})
	if err != nil {
		slog.Warn("ghsnapshot: consumer gate query failed; dropping snapshot refresh",
			"installation_id", installationID, "owner", owner, "repo", repo, "number", number, "err", err.Error())
		return
	}
	if !consumed {
		return
	}
	m.Enqueue(installationID, owner, repo, number)
}

// MaybeEnqueueOnView is the page-visit trigger: refresh only when the snapshot
// is missing or older than the view TTL, so opening a card that already has
// fresh data costs nothing. Reports whether it asked for a refresh.
func (m *Manager) MaybeEnqueueOnView(installationID int64, owner, repo string, number int32, fetchedAt time.Time, hasFetched bool) bool {
	if !m.Enabled() || installationID <= 0 {
		return false
	}
	if hasFetched && m.now().Sub(fetchedAt) < m.viewTTL {
		return false
	}
	m.Enqueue(installationID, owner, repo, number)
	return true
}

func (m *Manager) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case addr := <-m.queue:
			// A rate-limited installation waits outside the worker pool. Keep
			// the address active while a timer owns it, so events continue to
			// coalesce without letting one tenant occupy every global worker.
			if pause := m.rateLimitPause(addr.InstallationID); pause > 0 {
				m.deferActive(ctx, addr, pause)
				continue
			}
			m.mu.Lock()
			m.inFlight[addr] = true
			m.mu.Unlock()
			chase := m.process(ctx, addr)
			m.finish(addr, chase)
		}
	}
}

// process reports whether the worker should continue chasing this address.
func (m *Manager) process(ctx context.Context, addr address) bool {
	// Per-request jitter smooths bursts. Installation-scoped rate-limit waits
	// are handled before this point so they never consume a worker slot.
	if j := m.jitter(); j > 0 {
		if !sleepCtx(ctx, j) {
			return false
		}
	}

	snap, err := m.fetch(ctx, m.client, addr.InstallationID, addr.Owner, addr.Repo, addr.Number)
	if err != nil {
		m.record(RefreshFailed)
		var rl *RateLimitError
		if asRateLimit(err, &rl) {
			m.extendRateLimit(addr.InstallationID, rl.RetryAfter)
			// Do not create an unbounded retry loop for a persistently limited
			// installation. The bounded TTL sweep (open/draft PRs only) or the
			// next webhook/view event hands the address back after Retry-After.
			return false
		}
		// Transient/GitHub failure: keep the last-known snapshot (the row is
		// untouched, so the card shows stale data, never wrong data). No secret
		// is ever logged. The next trigger or the TTL sweep retries.
		slog.Warn("ghsnapshot: fetch failed", "owner", addr.Owner, "repo", addr.Repo, "number", addr.Number, "err", err.Error())
		return false
	}

	rows, err := m.listGitHubPRRowsByAddress(ctx, db.ListGitHubPRRowsByAddressParams{
		InstallationID: addr.InstallationID,
		RepoOwner:      addr.Owner,
		RepoName:       addr.Repo,
		PrNumber:       addr.Number,
	})
	if err != nil {
		m.record(RefreshFailed)
		slog.Warn("ghsnapshot: list rows failed", "err", err.Error())
		return false
	}

	anyApplied := false
	anyOpenApplied := false
	anyOpenUnapplied := false
	for _, row := range rows {
		outcome, err := m.applySnapshot(ctx, row.ID, snap)
		if err != nil {
			m.record(RefreshFailed)
			slog.Warn("ghsnapshot: apply snapshot failed", "err", err.Error())
			continue
		}
		m.record(outcome.result())
		if outcome == applyDiscarded {
			if row.State == "open" || row.State == "draft" {
				anyOpenUnapplied = true
			}
			continue
		}
		anyApplied = true
		if row.State == "open" || row.State == "draft" {
			anyOpenApplied = true
		}
		// Every broadcast makes each open client re-read the PR list, so a
		// refresh that changed nothing a card shows stays silent (MUL-11316).
		if outcome.notify() && m.onApplied != nil {
			m.onApplied(ctx, row.ID)
		}
	}

	// Chase while the snapshot is undecided AND a write proved an open PR row
	// still exists on this head. Also chase (bounded) when an open/draft PR row
	// rejected the write due to a head-SHA mismatch and no trailing webhook
	// refresh is already queued: right after pull_request.synchronize, GitHub's
	// REST API can transiently return the previous head SHA, so without a chase
	// the PR would wait for the next sweep. If the row was deleted or closed,
	// the next fetch observes empty/closed rows and stops immediately.
	if (anyApplied && anyOpenApplied && !snap.Decided()) || (!anyApplied && anyOpenUnapplied && !m.hasTrailing(addr)) {
		return true
	}
	m.mu.Lock()
	m.cancelChaseLocked(addr)
	m.mu.Unlock()
	return false
}

// listGitHubPRRowsByAddress is eventual-consistency safe because the returned
// IDs are only candidates for primary writes. Each write checks the current
// head SHA on the primary, so replica lag can omit an update but cannot apply a
// snapshot for an old head. The TTL sweep and page-view trigger recover omitted
// rows.
func (m *Manager) listGitHubPRRowsByAddress(ctx context.Context, params db.ListGitHubPRRowsByAddressParams) ([]db.ListGitHubPRRowsByAddressRow, error) {
	return dbreader.Read(
		ctx,
		m.readSelector,
		dbreader.BusinessGitHubPRRefresh,
		dbreader.EventualConsistency,
		func(ctx context.Context, queries *db.Queries) ([]db.ListGitHubPRRowsByAddressRow, error) {
			return queries.ListGitHubPRRowsByAddress(ctx, params)
		},
	)
}

func (m *Manager) rateLimitPause(installationID int64) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	until, ok := m.rateUntil[installationID]
	if !ok {
		return 0
	}
	pause := until.Sub(m.now())
	if pause <= 0 {
		delete(m.rateUntil, installationID)
		return 0
	}
	return pause
}

func (m *Manager) extendRateLimit(installationID int64, retryAfter time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	until := m.now().Add(retryAfter)
	if until.After(m.rateUntil[installationID]) {
		m.rateUntil[installationID] = until
	}
}

// deferActive returns a rate-limited address to the queue after delay without
// holding a worker. The active marker remains set while the timer owns the
// address, so duplicate triggers still coalesce into the scheduled fetch.
func (m *Manager) deferActive(ctx context.Context, addr address, delay time.Duration) {
	time.AfterFunc(delay, func() {
		if ctx.Err() != nil {
			m.release(addr)
			return
		}
		select {
		case m.queue <- addr:
		default:
			m.release(addr)
			slog.Warn("ghsnapshot: refresh queue full, dropping rate-limited enqueue")
		}
	})
}

func (m *Manager) release(addr address) {
	m.mu.Lock()
	m.releaseLocked(addr)
	m.mu.Unlock()
}

func (m *Manager) releaseLocked(addr address) {
	delete(m.active, addr)
	delete(m.inFlight, addr)
	delete(m.trailing, addr)
	// A failed or dropped refresh may have consumed the last chase timer.
	if m.chaseTimers[addr] == nil {
		delete(m.attempts, addr)
	}
}

// finish releases an address after a worker completes it, or turns the single
// coalesced trailing edge into the next queued refresh without ever allowing
// two workers to own the same address concurrently.
func (m *Manager) finish(addr address, chase bool) {
	m.mu.Lock()
	// Keep scheduling and release atomic so a timer cannot yield to a
	// worker that has already made its final scheduling decision.
	if chase {
		m.scheduleChaseLocked(addr)
	}
	if !m.trailing[addr] {
		m.releaseLocked(addr)
		m.mu.Unlock()
		return
	}
	delete(m.trailing, addr)
	delete(m.inFlight, addr)
	m.mu.Unlock()

	select {
	case m.queue <- addr:
	default:
		// The worker just consumed one slot, so saturation is unlikely, but keep
		// the webhook path non-blocking and let the TTL sweep recover.
		m.release(addr)
		slog.Warn("ghsnapshot: refresh queue full, dropping trailing enqueue")
	}
}

// applyOutcome is what applySnapshot did to one PR row.
type applyOutcome int

const (
	// applyDiscarded: the row's head moved past the snapshot's head, or the
	// row is gone. Nothing was written.
	applyDiscarded applyOutcome = iota
	// applyChanged: the row had no snapshot for this head, or a different one;
	// the snapshot columns and the per-check rows were replaced.
	applyChanged
	// applyUnchanged: the row already held this snapshot; only
	// snapshot_fetched_at advanced.
	applyUnchanged
	// applyUnchangedWasStale: as applyUnchanged, but the previous fetch was
	// older than StaleThreshold, so a card may be showing it as stale.
	applyUnchangedWasStale
)

// notify reports whether readers must hear about the write: the content
// changed, or a card shown as stale should learn the data is current again.
func (o applyOutcome) notify() bool {
	return o == applyChanged || o == applyUnchangedWasStale
}

func (o applyOutcome) result() string {
	switch o {
	case applyChanged:
		return RefreshChanged
	case applyUnchanged, applyUnchangedWasStale:
		return RefreshUnchanged
	default:
		return RefreshHeadMismatch
	}
}

// applySnapshot performs the head-SHA-guarded atomic batch replace for one PR
// row: guarded UPDATE of the snapshot columns, then a full DELETE + INSERT of
// the per-check rows — all in one transaction. Nothing is written when the
// row's head has advanced past the snapshot's head (acceptance criterion 1).
// When the row already holds exactly this snapshot, only snapshot_fetched_at
// advances and the per-check rows are left alone.
func (m *Manager) applySnapshot(ctx context.Context, prID pgtype.UUID, snap *PRSnapshot) (applyOutcome, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return applyDiscarded, err
	}
	defer tx.Rollback(ctx)
	q := m.queries.WithTx(tx)

	stored, err := q.GetGitHubPRSnapshotForUpdate(ctx, prID)
	if errors.Is(err, pgx.ErrNoRows) {
		return applyDiscarded, nil
	}
	if err != nil {
		return applyDiscarded, err
	}
	if stored.HeadSha != snap.HeadSHA {
		// Head advanced — discard the entire response, including the per-check
		// rows. Nothing is written.
		return applyDiscarded, nil
	}

	now := m.now()
	mergeable := textOrNull(snap.Mergeable)
	mergeState := textOrNull(snap.MergeStateStatus)
	rollup := pgtype.Text{}
	if snap.HasChecks {
		rollup = textOrNull(snap.RollupState)
	}

	if stored.SnapshotFetchedAt.Valid && stored.SnapshotHeadSha == snap.HeadSHA &&
		stored.ApiMergeable == mergeable &&
		stored.ApiMergeStateStatus == mergeState &&
		stored.ChecksRollupState == rollup {
		runs, err := q.ListGitHubPRCheckRunsForCompare(ctx, prID)
		if err != nil {
			return applyDiscarded, err
		}
		if sameCheckRuns(runs, snap) {
			n, err := q.TouchGitHubPRSnapshot(ctx, db.TouchGitHubPRSnapshotParams{
				FetchedAt: tsFromTime(now),
				PrID:      prID,
				HeadSha:   snap.HeadSHA,
			})
			if err != nil {
				return applyDiscarded, err
			}
			if n == 0 {
				return applyDiscarded, nil
			}
			if err := tx.Commit(ctx); err != nil {
				return applyDiscarded, err
			}
			if now.Sub(stored.SnapshotFetchedAt.Time) > StaleThreshold {
				return applyUnchangedWasStale, nil
			}
			return applyUnchanged, nil
		}
	}

	n, err := q.UpdateGitHubPRSnapshot(ctx, db.UpdateGitHubPRSnapshotParams{
		ApiMergeable:        mergeable,
		ApiMergeStateStatus: mergeState,
		ChecksRollupState:   rollup,
		HeadSha:             snap.HeadSHA,
		FetchedAt:           tsFromTime(now),
		PrID:                prID,
	})
	if err != nil {
		return applyDiscarded, err
	}
	if n == 0 {
		return applyDiscarded, nil
	}
	if err := q.DeleteGitHubPRCheckRuns(ctx, prID); err != nil {
		return applyDiscarded, err
	}
	for i, c := range snap.Contexts {
		if err := q.InsertGitHubPRCheckRun(ctx, db.InsertGitHubPRCheckRunParams{
			PrID:            prID,
			HeadSha:         snap.HeadSHA,
			Ordinal:         int32(i),
			Name:            c.Name,
			Status:          c.Status,
			Conclusion:      textOrNull(c.Conclusion),
			DetailsUrl:      textOrNull(c.DetailsURL),
			IsStatusContext: c.IsStatusContext,
		}); err != nil {
			return applyDiscarded, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return applyDiscarded, err
	}
	return applyChanged, nil
}

// sameCheckRuns reports whether the stored per-check rows hold exactly the
// snapshot's contexts, in any order: the write would change nothing but the
// ordinals.
func sameCheckRuns(stored []db.ListGitHubPRCheckRunsForCompareRow, snap *PRSnapshot) bool {
	if len(stored) != len(snap.Contexts) {
		return false
	}
	remaining := make(map[db.ListGitHubPRCheckRunsForCompareRow]int, len(stored))
	for _, r := range stored {
		remaining[r]++
	}
	for _, c := range snap.Contexts {
		key := db.ListGitHubPRCheckRunsForCompareRow{
			HeadSha:         snap.HeadSHA,
			Name:            c.Name,
			Status:          c.Status,
			Conclusion:      textOrNull(c.Conclusion),
			DetailsUrl:      textOrNull(c.DetailsURL),
			IsStatusContext: c.IsStatusContext,
		}
		if remaining[key] == 0 {
			return false
		}
		remaining[key]--
	}
	return true
}

func (m *Manager) cancelChaseLocked(addr address) {
	if timer := m.chaseTimers[addr]; timer != nil {
		timer.Stop()
		delete(m.chaseTimers, addr)
	}
	delete(m.attempts, addr)
}

// scheduleChaseLocked re-enqueues the address after the current backoff step. Bounded
// by maxChaseAttempts so an endlessly-pending CI or a wedged mergeability
// verdict can never spin forever (acceptance criterion 7).
func (m *Manager) scheduleChaseLocked(addr address) {
	if m.ctx != nil && m.ctx.Err() != nil {
		m.cancelChaseLocked(addr)
		return
	}
	attempt := m.attempts[addr]
	if m.chaseTimers[addr] != nil {
		// Count every undecided refresh, but keep the earliest deadline. The
		// cap only stops new retries: a burst of undecided webhooks must not
		// cancel the retry that is already scheduled.
		m.attempts[addr] = min(attempt+1, maxChaseAttempts)
		return
	}
	if attempt >= maxChaseAttempts {
		m.cancelChaseLocked(addr)
		return
	}
	m.attempts[addr] = attempt + 1
	delay := m.chaseBackoff[min(attempt, len(m.chaseBackoff)-1)]
	var timer *time.Timer
	timer = m.afterFunc(delay, func() {
		m.mu.Lock()
		// Stop may have lost a race with this callback.
		if m.chaseTimers[addr] != timer {
			m.mu.Unlock()
			return
		}
		delete(m.chaseTimers, addr)
		if m.ctx != nil && m.ctx.Err() != nil {
			delete(m.attempts, addr)
			m.mu.Unlock()
			return
		}
		// An active refresh takes over the chase without a trailing event.
		if m.active[addr] {
			m.mu.Unlock()
			return
		}
		m.active[addr] = true
		m.mu.Unlock()
		m.enqueueReserved(addr)
	})
	m.chaseTimers[addr] = timer
}

// scheduleRetry re-enqueues the address after delay, unless the manager is
// shutting down.
func (m *Manager) scheduleRetry(addr address, delay time.Duration) {
	ctx := m.ctx
	time.AfterFunc(delay, func() {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		m.Enqueue(addr.InstallationID, addr.Owner, addr.Repo, addr.Number)
	})
}

func (m *Manager) hasTrailing(addr address) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trailing[addr]
}

func (m *Manager) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(m.sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.sweepUndecided(ctx)
		}
	}
}

// watchSweepLoop runs on a tighter cadence than the platform-wide undecided
// sweep so PRs watched by active wakeup rules (--until-pr checks / conflicts)
// recover within minutes rather than waiting for the 10-minute general sweep.
func (m *Manager) watchSweepLoop(ctx context.Context) {
	ticker := time.NewTicker(m.watchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.sweepWatchedOnce(ctx)
		}
	}
}

func (m *Manager) sweepOnce(ctx context.Context) {
	m.sweepUndecided(ctx)
	m.sweepWatchedOnce(ctx)
}

func (m *Manager) sweepWatchedOnce(ctx context.Context) {
	m.sweepConflictWatched(ctx)
	m.sweepChecksWatched(ctx)
}

// sweepUndecided enqueues a refresh for every open PR whose snapshot is
// missing for the current head or both stale and undecided. Bounded by
// sweepMaxRows. This is the safety net for an undecided PR whose base branch
// changes without a pull_request webhook, and for any webhook or refresh that
// was dropped during a rate limit or deploy.
func (m *Manager) sweepUndecided(ctx context.Context) {
	if m.queries == nil {
		return
	}
	m.mu.Lock()
	after := m.sweepAfter
	m.mu.Unlock()

	rows, err := m.queries.ListStaleUndecidedGitHubPRs(ctx, db.ListStaleUndecidedGitHubPRsParams{
		OlderThan:           tsFromTime(m.now().Add(-m.sweepTTL)),
		AfterInstallationID: after.InstallationID,
		AfterRepoOwner:      after.Owner,
		AfterRepoName:       after.Repo,
		AfterPrNumber:       after.Number,
		MaxRows:             m.sweepMaxRows,
	})
	if err != nil {
		slog.Warn("ghsnapshot: sweep query failed", "err", err.Error())
		return
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		m.mu.Lock()
		m.sweepAfter = address{
			InstallationID: last.InstallationID,
			Owner:          last.RepoOwner,
			Repo:           last.RepoName,
			Number:         last.PrNumber,
		}
		m.mu.Unlock()
	}
	for _, r := range rows {
		m.Enqueue(r.InstallationID, r.RepoOwner, r.RepoName, r.PrNumber)
	}
}

// sweepConflictWatched keeps the PRs a "wake on merge conflict" rule watches
// fresh. A decided snapshot leaves the undecided sweep, yet a direct push to
// the base branch can make it conflicting with no event for the PR itself.
func (m *Manager) sweepConflictWatched(ctx context.Context) {
	if m.queries == nil {
		return
	}
	m.mu.Lock()
	after := m.watchAfter
	m.mu.Unlock()

	rows, err := m.queries.ListStaleConflictWatchedGitHubPRs(ctx, db.ListStaleConflictWatchedGitHubPRsParams{
		OlderThan:           tsFromTime(m.now().Add(-m.watchTTL)),
		AfterInstallationID: after.InstallationID,
		AfterRepoOwner:      after.Owner,
		AfterRepoName:       after.Repo,
		AfterPrNumber:       after.Number,
		MaxRows:             m.sweepMaxRows,
	})
	if err != nil {
		slog.Warn("ghsnapshot: conflict-watch sweep query failed", "err", err.Error())
		return
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		m.mu.Lock()
		m.watchAfter = address{InstallationID: last.InstallationID, Owner: last.RepoOwner, Repo: last.RepoName, Number: last.PrNumber}
		m.mu.Unlock()
	}
	for _, r := range rows {
		m.Enqueue(r.InstallationID, r.RepoOwner, r.RepoName, r.PrNumber)
	}
}

// sweepChecksWatched keeps the PRs watched by an active "checks finished"
// wakeup (issue or chat) fresh on a tighter TTL, covering missed CI webhooks,
// rate-limit pauses, zero-check initial snapshots, and same-head re-runs.
func (m *Manager) sweepChecksWatched(ctx context.Context) {
	if m.queries == nil {
		return
	}
	m.mu.Lock()
	after := m.checksWatchAfter
	m.mu.Unlock()

	// The sweep only nominates PRs to refresh, so it may lag primary. A lagging
	// replica can nominate a PR refreshed moments ago, costing one extra fetch,
	// or omit a newly watched PR until a sweep after the replica replays the
	// watch. Each refresh writes its snapshot on primary against the current
	// head SHA.
	params := db.ListStaleChecksWatchedGitHubPRsParams{
		OlderThan:           tsFromTime(m.now().Add(-m.checksWatchTTL)),
		AfterInstallationID: after.InstallationID,
		AfterRepoOwner:      after.Owner,
		AfterRepoName:       after.Repo,
		AfterPrNumber:       after.Number,
		MaxRows:             m.sweepMaxRows,
	}
	rows, err := dbreader.Read(ctx, m.readSelector, dbreader.BusinessGitHubPRChecksSweep, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) ([]db.ListStaleChecksWatchedGitHubPRsRow, error) {
			return q.ListStaleChecksWatchedGitHubPRs(ctx, params)
		})
	if err != nil {
		slog.Warn("ghsnapshot: checks-watch sweep query failed", "err", err.Error())
		return
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		m.mu.Lock()
		m.checksWatchAfter = address{InstallationID: last.InstallationID, Owner: last.RepoOwner, Repo: last.RepoName, Number: last.PrNumber}
		m.mu.Unlock()
	}
	for _, r := range rows {
		m.Enqueue(r.InstallationID, r.RepoOwner, r.RepoName, r.PrNumber)
	}
}

// RefreshConflictWatchers schedules refreshes for the open PRs in a repository
// that a "wake on merge conflict" rule watches, after the PR numbered merged
// merged there. That can move their base, which sends no event for them.
func (m *Manager) RefreshConflictWatchers(ctx context.Context, installationID int64, owner, repo string, merged int32) {
	if !m.Enabled() {
		return
	}
	numbers, err := m.queries.ListConflictWatchedGitHubPRNumbersInRepo(ctx, db.ListConflictWatchedGitHubPRNumbersInRepoParams{
		InstallationID: installationID,
		RepoOwner:      owner,
		RepoName:       repo,
		PrNumber:       merged,
	})
	if err != nil {
		slog.Warn("ghsnapshot: conflict-watch lookup failed", "err", err.Error())
		return
	}
	for _, number := range numbers {
		addr := address{InstallationID: installationID, Owner: owner, Repo: repo, Number: number}
		for _, delay := range m.mergeDelays {
			m.scheduleRetry(addr, delay)
		}
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

func asRateLimit(err error, target **RateLimitError) bool {
	if rl, ok := err.(*RateLimitError); ok {
		*target = rl
		return true
	}
	return false
}

func textOrNull(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

func tsFromTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}

// sleepCtx sleeps for d or until ctx is cancelled; returns false if cancelled.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
