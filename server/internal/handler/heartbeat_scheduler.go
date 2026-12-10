package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// HeartbeatScheduler decides how a "this runtime is alive, bump its
// last_seen_at" request actually reaches the database.
//
// Two implementations exist:
//
//   - PassthroughHeartbeatScheduler runs the synchronous TouchAgentRuntimeLastSeen
//     followed by a MarkAgentRuntimeOnline fallback when the touch matches zero rows
//     (sweeper-race recovery). It is the default Handler wiring so unit tests
//     observe the bump immediately.
//
//   - BatchedHeartbeatScheduler queues runtime IDs in memory and flushes them as a
//     single bulk UPDATE every tick. Production wires this so a fleet of N runtimes
//     beating every 15s costs ~1 DB transaction per tick instead of N. IDs
//     omitted by UPDATE ... RETURNING are reconciled after each flush: rows
//     raced offline are restored, while deleted rows invalidate their connection.
//     See cmd/server/main.go for the goroutine wiring and shutdown drain.
type HeartbeatScheduler interface {
	// Schedule is called from the heartbeat hot path after the per-row flush
	// window check has decided a DB write is warranted. Runtime ownership and
	// status live in the connection lease. The workspace ID accompanies the
	// runtime ID so a rare passthrough recovery can publish without another read.
	//
	// When a Schedule/flush path itself flips an offline row back online
	// (sweeper-race fallback, batch-receipt reconciliation), it reports the
	// recovery through RecoveryNotifier so the workspace-scoped daemon:register
	// refresh fires exactly once per actual offline → online transition.
	Schedule(ctx context.Context, runtimeID, workspaceID pgtype.UUID) error
}

// PassthroughHeartbeatScheduler is the synchronous scheduler used as the
// default in handler.New so tests observe DB writes immediately.
type PassthroughHeartbeatScheduler struct {
	queries *db.Queries
	// RecoveryNotifier is optional; when nil, race recoveries stay silent
	// (plain last_seen_at bookkeeping).
	RecoveryNotifier RuntimeRecoveryNotifier
}

func NewPassthroughHeartbeatScheduler(queries *db.Queries) *PassthroughHeartbeatScheduler {
	return &PassthroughHeartbeatScheduler{queries: queries}
}

// offlineFlipResult reports what a heartbeat's offline → online attempt did.
type offlineFlipResult int

const (
	// flipCommitted: this beat flipped the row online.
	flipCommitted offlineFlipResult = iota
	// flipAlreadyOnline: the row was already online when this beat got there;
	// another writer performed the flip and bumped last_seen_at.
	flipAlreadyOnline
	// flipSuperseded: the runtime's profile is registered to a
	// different active bridge; the row stays offline and the heartbeat is a
	// no-op.
	flipSuperseded
	// flipGone: the runtime row no longer exists. The error carries
	// pgx.ErrNoRows so existing deletion handling is preserved.
	flipGone
)

// flipRuntimeOnlineIfAllowed performs a heartbeat's offline → online
// transition, refusing to flip a superseded substrate instance back online
//: once another daemon has registered as the profile's active
// bridge, the displaced bridge's heartbeat must not revive its row.
//
// The gate lives in the SQL (MarkAgentRuntimeOnlineIfOffline): the profile
// row is read under FOR NO KEY UPDATE — the same lock the registration path
// holds while it persists the binding — so the flip serializes against a
// concurrent takeover registration. Either the registration commits first
// and the flip is refused, or the flip commits first and the registration's
// fence check sees the flipped row online.
//
// A zero-row conditional update is ambiguous between "already online",
// "refused as superseded" and "deleted" — and, since the stale sweeper can
// demote an online row with a stale last_seen_at, a fourth case: a HEALTHY
// bridge whose row raced offline. Classifying from the row status alone
// would swallow that beat (recurring one-cycle claim stalls after
// staleness blips, with no recovery refresh published), so classification
// is binding-authoritative and heals the raced case in one statement:
// ReconcileAgentRuntimeHeartbeatFlip locks the profile, reads the binding,
// and flips the row online iff the binding matches (or is unset).
// Shared by the direct HTTP heartbeat path and the passthrough/batched
// schedulers so every offline → online write is gated identically.
func flipRuntimeOnlineIfAllowed(ctx context.Context, q *db.Queries, runtimeID pgtype.UUID) (offlineFlipResult, error) {
	flipped, err := q.MarkAgentRuntimeOnlineIfOffline(ctx, runtimeID)
	if err != nil {
		return flipGone, fmt.Errorf("mark runtime online if offline: %w", err)
	}
	if flipped > 0 {
		return flipCommitted, nil
	}
	// The conditional update matched nothing. Classify from the binding —
	// and heal a healthy bridge whose row raced offline — in one statement.
	outcome, err := q.ReconcileAgentRuntimeHeartbeatFlip(ctx, runtimeID)
	if err != nil {
		return flipGone, fmt.Errorf("reconcile runtime heartbeat flip: %w", err)
	}
	switch outcome {
	case reconcileOutcomeFlipped:
		return flipCommitted, nil
	case reconcileOutcomeSuperseded:
		return flipSuperseded, nil
	case reconcileOutcomeOnline:
		return flipAlreadyOnline, nil
	default: // reconcileOutcomeGone
		return flipGone, pgx.ErrNoRows
	}
}

// Outcomes of ReconcileAgentRuntimeHeartbeatFlip (see runtime.sql).
const (
	reconcileOutcomeGone       = "gone"
	reconcileOutcomeSuperseded = "superseded"
	reconcileOutcomeFlipped    = "flipped"
	reconcileOutcomeOnline     = "online"
)

func (p *PassthroughHeartbeatScheduler) Schedule(ctx context.Context, runtimeID, workspaceID pgtype.UUID) error {
	rows, err := p.queries.TouchAgentRuntimeLastSeen(ctx, runtimeID)
	if err != nil {
		return err
	}
	if rows > 0 {
		return nil
	}
	// The row either raced offline, is superseded (the profile is
	// registered to a different active bridge), or was deleted. The gated
	// update reports an actual offline → online flip so the recovery refresh
	// can fire; pgx.ErrNoRows is preserved for the deleted case and a
	// superseded bridge's heartbeat stays a silent no-op.
	flip, err := flipRuntimeOnlineIfAllowed(ctx, p.queries, runtimeID)
	if err != nil {
		return err
	}
	if flip == flipCommitted {
		p.notifyRuntimeRecovered(ctx, workspaceID)
	}
	return nil
}

func (p *PassthroughHeartbeatScheduler) notifyRuntimeRecovered(ctx context.Context, workspaceID pgtype.UUID) {
	if p.RecoveryNotifier != nil && workspaceID.Valid {
		p.RecoveryNotifier.NotifyRuntimeRecovered(ctx, uuidToString(workspaceID))
	}
}

// BatchedHeartbeatScheduler coalesces same-id Schedule calls within a tick
// window into a single bulk UPDATE.
//
// Concurrency model:
//   - Schedule grabs a short mutex, inserts into a map (deduped), releases.
//   - A single goroutine (Run) drains the map every tickInterval into a bulk
//     UPDATE.
//   - Stop signals the run loop, which performs one final drain so pending
//     IDs are not lost on graceful shutdown.
//
// Bounded growth: pending is keyed by runtime ID, so its size is bounded by
// the active runtime fleet (one entry per heartbeating runtime per tick).
// Failed flushes are re-queued because the connection lease has already
// advanced its local flush watermark; the map remains fleet-bounded during a
// persistent outage and retries once per tick.
type BatchedHeartbeatScheduler struct {
	queries      *db.Queries
	runtimeGone  RuntimeGoneNotifier
	tickInterval time.Duration
	// RecoveryNotifier is optional; when nil, reconciled race recoveries stay
	// silent (plain last_seen_at bookkeeping).
	RecoveryNotifier RuntimeRecoveryNotifier

	mu      sync.Mutex
	pending map[pgtype.UUID]struct{}

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// DefaultHeartbeatBatchInterval is the production tick cadence for the
// BatchedHeartbeatScheduler. Chosen so the load-bearing chain
// `flushInterval + heartbeatInterval + tickInterval < staleThresholdSeconds`
// holds with a comfortable buffer (60 + 15 + 30 = 105 < 150). One failed
// flush retry adds another tick (135 < 150); additional failures keep the ID
// fleet-bounded in pending until DB writes recover. Lengthening either interval
// requires bumping RuntimeClaimFreshnessSeconds in lockstep.
const DefaultHeartbeatBatchInterval = 30 * time.Second

// Only a row old enough for the sweeper to demote can be restored from a batch
// receipt. A freshly-offline row was explicitly deregistered and must remain
// offline even if an older heartbeat was already pending.
const heartbeatReceiptRecoveryThreshold = time.Duration(service.RuntimeClaimFreshnessSeconds) * time.Second

func NewBatchedHeartbeatScheduler(queries *db.Queries, tickInterval time.Duration, runtimeGone RuntimeGoneNotifier) *BatchedHeartbeatScheduler {
	if tickInterval <= 0 {
		tickInterval = DefaultHeartbeatBatchInterval
	}
	return &BatchedHeartbeatScheduler{
		queries:      queries,
		runtimeGone:  runtimeGone,
		tickInterval: tickInterval,
		pending:      make(map[pgtype.UUID]struct{}),
		stopCh:       make(chan struct{}),
		doneCh:       make(chan struct{}),
	}
}

func (b *BatchedHeartbeatScheduler) Schedule(_ context.Context, runtimeID, _ pgtype.UUID) error {
	b.mu.Lock()
	b.pending[runtimeID] = struct{}{}
	b.mu.Unlock()
	return nil
}

// Run drives periodic bulk flushes. Returns after Stop is called and the
// final drain has completed. Intended to be invoked once in its own
// goroutine from main.go.
func (b *BatchedHeartbeatScheduler) Run(ctx context.Context) {
	defer close(b.doneCh)
	t := time.NewTicker(b.tickInterval)
	defer t.Stop()
	for {
		select {
		case <-b.stopCh:
			// Drain whatever is still queued. Use a fresh, short-bounded
			// context so a cancelled parent ctx doesn't drop the final flush.
			drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			b.flushOnce(drainCtx)
			cancel()
			return
		case <-ctx.Done():
			drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			b.flushOnce(drainCtx)
			cancel()
			return
		case <-t.C:
			b.flushOnce(ctx)
		}
	}
}

// Stop signals the Run goroutine to drain and exit. Blocks until the final
// flush completes so callers can sequence shutdown deterministically.
//
// As a defense-in-depth, Stop also performs one more flush after Run has
// exited. This catches the rare case where Run already returned via its
// ctx.Done() branch (e.g. parent ctx was cancelled before Stop was called)
// and a late Schedule call has since added entries to the pending map.
func (b *BatchedHeartbeatScheduler) Stop() {
	b.stopOnce.Do(func() {
		close(b.stopCh)
	})
	<-b.doneCh
	finalCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	b.flushOnce(finalCtx)
	cancel()
}

// FlushNow is exposed for tests that want to assert post-flush DB state
// without sleeping for tickInterval. Production code should rely on Run.
func (b *BatchedHeartbeatScheduler) FlushNow(ctx context.Context) {
	b.flushOnce(ctx)
}

// PendingCount reports the number of unique runtime IDs currently queued.
// Exposed for tests and potential metrics.
func (b *BatchedHeartbeatScheduler) PendingCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

func (b *BatchedHeartbeatScheduler) flushOnce(ctx context.Context) {
	b.mu.Lock()
	if len(b.pending) == 0 {
		b.mu.Unlock()
		return
	}
	ids := make([]pgtype.UUID, 0, len(b.pending))
	for id := range b.pending {
		ids = append(ids, id)
	}
	b.pending = make(map[pgtype.UUID]struct{})
	b.mu.Unlock()

	touched, err := b.queries.TouchAgentRuntimesLastSeenBatch(ctx, ids)
	if err != nil {
		// The connection lease advances its flush watermark when Schedule
		// accepts the ID, so retain failed IDs here instead of waiting another
		// full lease interval before retrying.
		b.requeue(ids)
		slog.Warn("heartbeat batch flush failed",
			"scheduled", len(ids), "error", err)
		return
	}
	if len(touched) == len(ids) {
		return
	}

	touchedSet := make(map[pgtype.UUID]struct{}, len(touched))
	for _, id := range touched {
		touchedSet[id] = struct{}{}
	}
	omitted := make([]pgtype.UUID, 0, len(ids)-len(touched))
	for _, id := range ids {
		if _, ok := touchedSet[id]; !ok {
			omitted = append(omitted, id)
		}
	}

	states, err := b.queries.GetAgentRuntimeHeartbeatLeases(ctx, omitted)
	if err != nil {
		b.requeue(omitted)
		slog.Warn("heartbeat batch reconciliation query failed",
			"omitted", len(omitted), "error", err)
		return
	}
	existing := make(map[pgtype.UUID]struct{}, len(states))
	recovered := 0
	preservedOffline := 0
	missing := 0
	now := time.Now()
	for _, state := range states {
		existing[state.ID] = struct{}{}
		if state.Status != "offline" || !state.LastSeenAt.Valid || now.Sub(state.LastSeenAt.Time) < heartbeatReceiptRecoveryThreshold {
			// The omission was not a stale-sweeper race. In particular, preserve
			// recent explicit deregistration and its offline_reason metadata.
			preservedOffline++
			continue
		}
		flip, ferr := flipRuntimeOnlineIfAllowed(ctx, b.queries, state.ID)
		if ferr != nil {
			if errors.Is(ferr, pgx.ErrNoRows) {
				missing++
				b.notifyRuntimeGone(state.ID)
				continue
			}
			b.requeue([]pgtype.UUID{state.ID})
			slog.Warn("heartbeat batch offline recovery failed",
				"runtime_id", uuidToString(state.ID), "error", ferr)
			continue
		}
		if flip == flipCommitted {
			// The reconcile condition already established offline + stale, so
			// a refusal is supersession: the profile is registered
			// to a different active bridge and the row must stay offline —
			// neither recovered nor gone, so nothing is notified.
			recovered++
			b.notifyRuntimeRecovered(ctx, state.WorkspaceID)
		}
	}

	for _, id := range omitted {
		if _, ok := existing[id]; ok {
			continue
		}
		missing++
		b.notifyRuntimeGone(id)
	}
	slog.Info("heartbeat batch flush reconciled omitted runtimes",
		"scheduled", len(ids),
		"touched", len(touched),
		"recovered", recovered,
		"preserved_offline", preservedOffline,
		"missing", missing,
	)
}

func (b *BatchedHeartbeatScheduler) requeue(ids []pgtype.UUID) {
	// A runtime can disconnect while its ID waits here, so a recovered DB may
	// receive one final delayed last_seen_at refresh. That delay is bounded by
	// one retry tick after recovery; keeping the ID is required because the
	// connection lease already advanced its local flush watermark.
	b.mu.Lock()
	for _, id := range ids {
		b.pending[id] = struct{}{}
	}
	b.mu.Unlock()
}

func (b *BatchedHeartbeatScheduler) notifyRuntimeGone(id pgtype.UUID) {
	if b.runtimeGone != nil {
		b.runtimeGone.NotifyRuntimeGone(uuidToString(id))
	}
}

func (b *BatchedHeartbeatScheduler) notifyRuntimeRecovered(ctx context.Context, workspaceID pgtype.UUID) {
	if b.RecoveryNotifier != nil && workspaceID.Valid {
		b.RecoveryNotifier.NotifyRuntimeRecovered(ctx, uuidToString(workspaceID))
	}
}
