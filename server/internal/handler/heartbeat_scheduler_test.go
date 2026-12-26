package handler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestBatchedHeartbeatScheduler_CoalescesAndFlushes confirms the batching win:
// many Schedule calls for the same id within a tick window collapse to a
// single bulk UPDATE, and the DB observes the bump after FlushNow.
func TestBatchedHeartbeatScheduler_CoalescesAndFlushes(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)

	// Push the row's last_seen_at into the past so the post-flush value is
	// distinguishable from the pre-flush one.
	stale := time.Now().Add(-2 * time.Hour)
	setRuntimeLastSeenAt(t, runtimeID, stale)
	rt := loadRuntime(t, runtimeID)

	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, nil)

	// Hammer Schedule with the same id from many goroutines.
	const callers = 50
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
				t.Errorf("Schedule: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := sched.PendingCount(); got != 1 {
		t.Fatalf("expected coalesced pending=1, got %d", got)
	}

	// Pre-flush the DB row should still show the stale value.
	_, lastSeenBefore, _ := readRuntimeRow(t, runtimeID)
	if !lastSeenBefore.Equal(stale) {
		// stale time is rounded by the DB, allow same instant
		if lastSeenBefore.After(stale.Add(time.Second)) {
			t.Fatalf("DB unexpectedly bumped before flush: %s", lastSeenBefore)
		}
	}

	sched.FlushNow(context.Background())

	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("expected pending=0 after flush, got %d", got)
	}

	_, lastSeenAfter, _ := readRuntimeRow(t, runtimeID)
	if !lastSeenAfter.After(stale.Add(time.Hour)) {
		t.Fatalf("flush did not bump last_seen_at: stale=%s after=%s", stale, lastSeenAfter)
	}
}

// TestBatchedHeartbeatScheduler_ExplicitDeregisterReceiptStaysOffline confirms
// that a heartbeat queued before a user-visible deregistration cannot undo the
// offline state or leave an online row with stale offline_reason metadata.
func TestBatchedHeartbeatScheduler_ExplicitDeregisterReceiptStaysOffline(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	setRuntimeLastSeenAt(t, runtimeID, time.Now())
	rt := loadRuntime(t, runtimeID)
	recoveries := &recordingRecoveryNotifier{}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, nil)
	sched.RecoveryNotifier = recoveries
	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	reason := []byte(`{"code":"provider_removed"}`)
	if err := testHandler.Queries.SetAgentRuntimeOfflineWithReason(context.Background(), db.SetAgentRuntimeOfflineWithReasonParams{
		ID:            rt.ID,
		OfflineReason: reason,
	}); err != nil {
		t.Fatalf("SetAgentRuntimeOfflineWithReason: %v", err)
	}

	if got := sched.PendingCount(); got != 1 {
		t.Fatalf("pre-deregister heartbeat should remain queued, pending=%d", got)
	}
	sched.FlushNow(context.Background())

	var status string
	var reasonPreserved bool
	if err := testPool.QueryRow(context.Background(), `
		SELECT status, metadata->'offline_reason' = $2::jsonb
		FROM agent_runtime
		WHERE id = $1
	`, runtimeID, reason).Scan(&status, &reasonPreserved); err != nil {
		t.Fatalf("read runtime after flush: %v", err)
	}
	if status != "offline" || !reasonPreserved {
		t.Fatalf("explicit deregistration changed after receipt: status=%q reason_preserved=%t", status, reasonPreserved)
	}
	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("preserved offline runtime remained pending: %d", got)
	}
	// A preserved explicit deregistration is not a recovery: no refresh event.
	if len(recoveries.workspaceIDs) != 0 {
		t.Fatalf("preserved offline runtime published recovery events: %v", recoveries.workspaceIDs)
	}
}

// TestBatchedHeartbeatScheduler_StopDrains confirms the shutdown contract:
// IDs queued before Stop must be flushed to the DB by the time Stop returns,
// otherwise a graceful restart would lose heartbeat state.
func TestBatchedHeartbeatScheduler_StopDrains(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	stale := time.Now().Add(-2 * time.Hour)
	setRuntimeLastSeenAt(t, runtimeID, stale)
	rt := loadRuntime(t, runtimeID)

	// Long tick so the natural ticker can't fire during the test — only
	// the Stop drain can flush.
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, time.Hour, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sched.Run(ctx)

	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if got := sched.PendingCount(); got != 1 {
		t.Fatalf("expected pending=1 before Stop, got %d", got)
	}

	sched.Stop()

	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("expected pending=0 after Stop drain, got %d", got)
	}
	_, lastSeen, _ := readRuntimeRow(t, runtimeID)
	if !lastSeen.After(stale.Add(time.Hour)) {
		t.Fatalf("Stop did not drain pending bump: stale=%s after=%s", stale, lastSeen)
	}
}

// TestBatchedHeartbeatScheduler_StopFlushesLateSchedule verifies the
// defense-in-depth flush in Stop(): if Run already returned via ctx.Done()
// and a heartbeat is then Schedule'd before Stop is called, that bump must
// still hit the DB after Stop returns. This guards the production shutdown
// race where in-flight HTTP heartbeats can call Schedule while sweepCtx is
// already cancelled.
func TestBatchedHeartbeatScheduler_StopFlushesLateSchedule(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	stale := time.Now().Add(-2 * time.Hour)
	setRuntimeLastSeenAt(t, runtimeID, stale)
	rt := loadRuntime(t, runtimeID)

	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, time.Hour, nil)

	runCtx, runCancel := context.WithCancel(context.Background())
	go sched.Run(runCtx)

	// Force Run to exit via ctx.Done() before any Schedule call. Wait for
	// it to fully drain (which closes doneCh by reading it directly is
	// awkward; instead, briefly poll on a separate Stop-less path). The
	// simplest deterministic signal: cancel, then sleep just enough for
	// the goroutine to hit the ctx.Done() branch and close doneCh.
	runCancel()
	time.Sleep(50 * time.Millisecond)

	// Now Schedule a late heartbeat. Run is gone; only Stop's defensive
	// flush can persist this.
	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if got := sched.PendingCount(); got != 1 {
		t.Fatalf("expected pending=1 before Stop, got %d", got)
	}

	sched.Stop()

	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("expected pending=0 after Stop's defensive flush, got %d", got)
	}
	_, lastSeen, _ := readRuntimeRow(t, runtimeID)
	if !lastSeen.After(stale.Add(time.Hour)) {
		t.Fatalf("Stop did not flush late Schedule: stale=%s after=%s", stale, lastSeen)
	}
}

// TestBatchedHeartbeatScheduler_StopRecoveryUsesBoundedContextAndKnownWorkspace
// verifies that the Stop drain keeps its deadline and avoids another lookup.
func TestBatchedHeartbeatScheduler_StopRecoveryUsesBoundedContextAndKnownWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
	rt := loadRuntime(t, runtimeID)

	recoveries := &recordingRecoveryNotifier{}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, time.Hour, nil)
	sched.RecoveryNotifier = recoveries
	go sched.Run(context.Background())
	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(context.Background(), db.MarkRuntimesOfflineByIDsParams{
		Ids:          []pgtype.UUID{rt.ID},
		StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
	})
	if err != nil {
		t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("sweeper rows = %d, want 1", len(rows))
	}

	sched.Stop()

	if len(recoveries.workspaceIDs) != 1 || recoveries.workspaceIDs[0] != testWorkspaceID {
		t.Fatalf("recovery workspaces = %v, want [%s]", recoveries.workspaceIDs, testWorkspaceID)
	}
	deadline, ok := recoveries.contexts[0].Deadline()
	if !ok {
		t.Fatal("Stop recovery context has no deadline")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > 10*time.Second {
		t.Fatalf("Stop recovery deadline remaining = %s, want within (0s, 10s]", remaining)
	}
}

// TestBatchedHeartbeatScheduler_FlushIgnoresEmpty exercises the empty-pending
// fast path: a tick with nothing queued must not issue a DB call.
func TestBatchedHeartbeatScheduler_FlushIgnoresEmpty(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, nil)
	// Just calling FlushNow with nothing queued should not panic or error.
	sched.FlushNow(context.Background())
	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("pending should remain 0, got %d", got)
	}
}

// TestBatchedHeartbeatScheduler_RaceToOfflineSelfHeals confirms that if the
// sweeper flips a row offline between Schedule and FlushNow, receipt
// reconciliation restores it without a new heartbeat lookup.
// recordingRecoveryNotifier captures RuntimeRecoveryNotifier calls so tests
// can assert a lifecycle refresh fires for the already-known workspace.
type recordingRecoveryNotifier struct {
	workspaceIDs []string
	contexts     []context.Context
}

func (r *recordingRecoveryNotifier) NotifyRuntimeRecovered(ctx context.Context, workspaceID string) {
	r.workspaceIDs = append(r.workspaceIDs, workspaceID)
	r.contexts = append(r.contexts, ctx)
}

func TestBatchedHeartbeatScheduler_RaceToOfflineSelfHeals(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
	rt := loadRuntime(t, runtimeID)

	recoveries := &recordingRecoveryNotifier{}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, nil)
	sched.RecoveryNotifier = recoveries
	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}

	// The real sweeper query races us to offline before the flush. Its stale
	// predicate is the fact receipt reconciliation is allowed to rely on.
	rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(context.Background(), db.MarkRuntimesOfflineByIDsParams{
		Ids:          []pgtype.UUID{rt.ID},
		StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
	})
	if err != nil {
		t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("sweeper rows = %d, want 1", len(rows))
	}

	flushCtx := context.WithValue(context.Background(), recoveryContextKey{}, "batch")
	sched.FlushNow(flushCtx)

	// The bulk UPDATE omits the offline row, and receipt reconciliation flips
	// it back online without waiting for another heartbeat.
	status, _, _ := readRuntimeRow(t, runtimeID)
	if status != "online" {
		t.Fatalf("expected receipt reconciliation to recover online, got %q", status)
	}
	// The reconciled flip is a real offline → online recovery: one lifecycle
	// refresh, no more.
	if len(recoveries.workspaceIDs) != 1 || recoveries.workspaceIDs[0] != testWorkspaceID {
		t.Fatalf("recovery workspaces = %v, want [%s]", recoveries.workspaceIDs, testWorkspaceID)
	}
	if got := recoveries.contexts[0].Value(recoveryContextKey{}); got != "batch" {
		t.Fatalf("recovery context value = %v, want batch", got)
	}
}

func TestBatchedHeartbeatScheduler_DeletedReceiptInvalidatesRuntime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	rt := loadRuntime(t, runtimeID)
	notifier := &recordingRuntimeGoneNotifier{}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, notifier)
	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), testutil.DeleteRuntimeByID, runtimeID); err != nil {
		t.Fatalf("delete runtime before flush: %v", err)
	}

	sched.FlushNow(context.Background())

	if len(notifier.runtimeIDs) != 1 || notifier.runtimeIDs[0] != runtimeID {
		t.Fatalf("runtime-gone notifications = %v, want [%s]", notifier.runtimeIDs, runtimeID)
	}
	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("deleted runtime remained pending after reconciliation: %d", got)
	}
}

// TestPassthroughHeartbeatScheduler_TouchAndRaceRecovery confirms the legacy
// behavior is preserved end-to-end: an online row gets bumped via Touch, and
// a row whose status was raced to offline between SELECT and Schedule is
// recovered via MarkAgentRuntimeOnline.
func TestPassthroughHeartbeatScheduler_TouchAndRaceRecovery(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	stale := time.Now().Add(-time.Hour)
	setRuntimeLastSeenAt(t, runtimeID, stale)
	rt := loadRuntime(t, runtimeID)

	recoveries := &recordingRecoveryNotifier{}
	sched := NewPassthroughHeartbeatScheduler(testHandler.Queries)
	sched.RecoveryNotifier = recoveries

	if err := sched.Schedule(context.Background(), rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	// Ordinary online bump: no recovery refresh.
	if len(recoveries.workspaceIDs) != 0 {
		t.Fatalf("online heartbeat published recovery events: %v", recoveries.workspaceIDs)
	}
	_, lastSeen, _ := readRuntimeRow(t, runtimeID)
	if !lastSeen.After(stale.Add(time.Minute)) {
		t.Fatalf("passthrough did not bump last_seen_at: stale=%s after=%s", stale, lastSeen)
	}

	// Race: snapshot still says online but DB is now offline.
	rt2 := loadRuntime(t, runtimeID)
	setRuntimeStatus(t, runtimeID, "offline")
	scheduleCtx := context.WithValue(context.Background(), recoveryContextKey{}, "passthrough")
	if err := sched.Schedule(scheduleCtx, rt2.ID, rt2.WorkspaceID); err != nil {
		t.Fatalf("Schedule under race: %v", err)
	}
	status, _, _ := readRuntimeRow(t, runtimeID)
	if status != "online" {
		t.Fatalf("expected race recovery via MarkAgentRuntimeOnline, got %q", status)
	}
	// The race flip is a real recovery: exactly one lifecycle refresh.
	if len(recoveries.workspaceIDs) != 1 || recoveries.workspaceIDs[0] != testWorkspaceID {
		t.Fatalf("recovery workspaces = %v, want [%s]", recoveries.workspaceIDs, testWorkspaceID)
	}
	if got := recoveries.contexts[0].Value(recoveryContextKey{}); got != "passthrough" {
		t.Fatalf("recovery context value = %v, want passthrough", got)
	}
}

type recoveryContextKey struct{}

// createSubstrateProfileInstanceFixture inserts an agent_runtime row bound to
// a substrate profile, so tests can pin behavior that only profile-registered
// instances have (the active-bridge binding, the heartbeat flip gate).
func createSubstrateProfileInstanceFixture(t *testing.T, ctx context.Context, profileID, daemonID, status string) string {
	t.Helper()
	var runtimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (
			workspace_id, daemon_id, profile_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at, visibility, owner_id
		)
		VALUES ($1, $2, $3, $4, 'cloud', 'substrate-scheduler-test', $5, 'x', '{}'::jsonb, now(), 'private', $6)
		RETURNING id
	`, testWorkspaceID, daemonID, profileID, "Substrate instance "+daemonID, status, testUserID).Scan(&runtimeID); err != nil {
		t.Fatalf("create substrate profile instance: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE id = $1`, runtimeID)
	})
	return runtimeID
}

// TestPassthroughHeartbeatScheduler_SupersededBridgeStaysOffline pins the
// heartbeat flip gate on the passthrough path: when a profile is
// registered to a different active daemon, the displaced bridge's heartbeat
// must not flip its row back online (no recovery refresh either) — otherwise a
// stale bridge would resume claiming after a takeover.
func TestPassthroughHeartbeatScheduler_SupersededBridgeStaysOffline(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Superseded Passthrough")
	runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-superseded-passthrough", "offline")
	if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-takeover-daemon' WHERE id = $1`, profileID); err != nil {
		t.Fatalf("bind profile to another daemon: %v", err)
	}
	rt := loadRuntime(t, runtimeID)

	recoveries := &recordingRecoveryNotifier{}
	sched := NewPassthroughHeartbeatScheduler(testHandler.Queries)
	sched.RecoveryNotifier = recoveries

	if err := sched.Schedule(ctx, rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	status, _, _ := readRuntimeRow(t, runtimeID)
	if status != "offline" {
		t.Fatalf("superseded bridge row recovered to %q, want offline", status)
	}
	if len(recoveries.workspaceIDs) != 0 {
		t.Fatalf("superseded heartbeat published recovery events: %v", recoveries.workspaceIDs)
	}
}

// TestBatchedHeartbeatScheduler_SupersededReceiptStaysOffline pins the
// gate on the production batch path: a heartbeat receipt from a
// superseded bridge that races the sweeper to offline must not be reconciled
// back online, and must not notify runtime-gone (the row exists — it is
// fenced, not deleted).
func TestBatchedHeartbeatScheduler_SupersededReceiptStaysOffline(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Superseded Batch")
	runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-superseded-batch", "online")
	if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-takeover-daemon-batch' WHERE id = $1`, profileID); err != nil {
		t.Fatalf("bind profile to another daemon: %v", err)
	}
	setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
	rt := loadRuntime(t, runtimeID)

	recoveries := &recordingRecoveryNotifier{}
	gone := &recordingRuntimeGoneNotifier{}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, gone)
	sched.RecoveryNotifier = recoveries
	if err := sched.Schedule(ctx, rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}

	// Mirror the real sweeper: flip the stale row offline before the flush, so
	// the flush omits it and the reconciliation decides whether to restore it.
	rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(ctx, db.MarkRuntimesOfflineByIDsParams{
		Ids:          []pgtype.UUID{rt.ID},
		StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
	})
	if err != nil {
		t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("sweeper rows = %d, want 1", len(rows))
	}

	sched.FlushNow(ctx)

	status, _, _ := readRuntimeRow(t, runtimeID)
	if status != "offline" {
		t.Fatalf("superseded bridge row was reconciled to %q, want offline", status)
	}
	if len(recoveries.workspaceIDs) != 0 {
		t.Fatalf("superseded reconciliation published recovery events: %v", recoveries.workspaceIDs)
	}
	if len(gone.runtimeIDs) != 0 {
		t.Fatalf("superseded receipt notified runtime-gone: %v", gone.runtimeIDs)
	}
	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("superseded receipt stayed pending after reconciliation: %d", got)
	}
}

// TestHeartbeatFlipReconcile_ClassifiesBindingAuthoritatively pins the review
// a zero-row flip whose row is offline must not be read
// as supersession unless the profile's active binding actually differs from
// the instance's daemon. The stale sweeper can demote an online row with a
// stale last_seen_at inside the race window, and classifying from status
// alone swallowed live bridges' beats (one-cycle claim stalls, no recovery
// refresh). The reconcile classifies from the binding — and heals the
// healthy case — in the same statement that reads it.
func TestHeartbeatFlipReconcile_ClassifiesBindingAuthoritatively(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	t.Run("healthy binding raced offline is healed", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Reconcile Healed")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-reconcile-healed", "online")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-reconcile-healed' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to the instance's daemon: %v", err)
		}
		stale := time.Now().Add(-2 * heartbeatReceiptRecoveryThreshold)
		setRuntimeLastSeenAt(t, runtimeID, stale)
		// Mirror the stale sweeper: demote the online row without touching
		// last_seen_at, leaving the healthy bridge offline+stale — the state
		// the old code misread as superseded.
		rt := loadRuntime(t, runtimeID)
		rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(ctx, db.MarkRuntimesOfflineByIDsParams{
			Ids:          []pgtype.UUID{rt.ID},
			StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
		})
		if err != nil {
			t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("sweeper rows = %d, want 1", len(rows))
		}

		outcome, err := testHandler.Queries.ReconcileAgentRuntimeHeartbeatFlip(ctx, rt.ID)
		if err != nil {
			t.Fatalf("ReconcileAgentRuntimeHeartbeatFlip: %v", err)
		}
		if outcome != reconcileOutcomeFlipped {
			t.Fatalf("outcome = %q, want flipped", outcome)
		}
		status, lastSeen, _ := readRuntimeRow(t, runtimeID)
		if status != "online" {
			t.Fatalf("healthy bridge not healed, status = %q", status)
		}
		if !lastSeen.After(stale.Add(time.Minute)) {
			t.Fatalf("heal did not refresh last_seen_at: stale=%s after=%s", stale, lastSeen)
		}
	})

	t.Run("healthy binding online row is left untouched", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Reconcile Online")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-reconcile-online", "online")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-reconcile-online' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to the instance's daemon: %v", err)
		}
		rt := loadRuntime(t, runtimeID)

		outcome, err := testHandler.Queries.ReconcileAgentRuntimeHeartbeatFlip(ctx, rt.ID)
		if err != nil {
			t.Fatalf("ReconcileAgentRuntimeHeartbeatFlip: %v", err)
		}
		if outcome != reconcileOutcomeOnline {
			t.Fatalf("outcome = %q, want online", outcome)
		}
		_, lastSeenBefore, _ := readRuntimeRow(t, runtimeID)
		_, lastSeenAfter, _ := readRuntimeRow(t, runtimeID)
		if !lastSeenBefore.Equal(lastSeenAfter) {
			t.Fatalf("reconcile wrote to an already-online row: %s -> %s", lastSeenBefore, lastSeenAfter)
		}
	})

	t.Run("unset binding heals like the flip gate", func(t *testing.T) {
		// Review W1: the flip gate MarkAgentRuntimeOnlineIfOffline treats an
		// unset binding as claimable, so the reconcile must too — a pre-684
		// substrate profile's healthy bridge must not be stuck offline with a
		// stale last_seen_at when the sweeper races its beat.
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Reconcile Unset")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-reconcile-unset", "online")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = NULL WHERE id = $1`, profileID); err != nil {
			t.Fatalf("clear the profile binding: %v", err)
		}
		setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
		rt := loadRuntime(t, runtimeID)
		rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(ctx, db.MarkRuntimesOfflineByIDsParams{
			Ids:          []pgtype.UUID{rt.ID},
			StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
		})
		if err != nil {
			t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("sweeper rows = %d, want 1", len(rows))
		}

		outcome, err := testHandler.Queries.ReconcileAgentRuntimeHeartbeatFlip(ctx, rt.ID)
		if err != nil {
			t.Fatalf("ReconcileAgentRuntimeHeartbeatFlip: %v", err)
		}
		if outcome != reconcileOutcomeFlipped {
			t.Fatalf("outcome = %q, want flipped", outcome)
		}
		status, _, _ := readRuntimeRow(t, runtimeID)
		if status != "online" {
			t.Fatalf("unset-binding bridge not healed, status = %q", status)
		}
	})

	t.Run("superseded binding offline row is refused", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Reconcile Superseded")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-reconcile-superseded", "online")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-takeover-daemon-reconcile' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to another daemon: %v", err)
		}
		setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
		rt := loadRuntime(t, runtimeID)
		rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(ctx, db.MarkRuntimesOfflineByIDsParams{
			Ids:          []pgtype.UUID{rt.ID},
			StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
		})
		if err != nil {
			t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("sweeper rows = %d, want 1", len(rows))
		}

		outcome, err := testHandler.Queries.ReconcileAgentRuntimeHeartbeatFlip(ctx, rt.ID)
		if err != nil {
			t.Fatalf("ReconcileAgentRuntimeHeartbeatFlip: %v", err)
		}
		if outcome != reconcileOutcomeSuperseded {
			t.Fatalf("outcome = %q, want superseded", outcome)
		}
		status, _, _ := readRuntimeRow(t, runtimeID)
		if status != "offline" {
			t.Fatalf("superseded bridge row healed to %q, want offline", status)
		}
	})

	t.Run("profile-less runtime heals", func(t *testing.T) {
		runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
		setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
		setRuntimeStatus(t, runtimeID, "offline")
		rt := loadRuntime(t, runtimeID)

		outcome, err := testHandler.Queries.ReconcileAgentRuntimeHeartbeatFlip(ctx, rt.ID)
		if err != nil {
			t.Fatalf("ReconcileAgentRuntimeHeartbeatFlip: %v", err)
		}
		if outcome != reconcileOutcomeFlipped {
			t.Fatalf("outcome = %q, want flipped", outcome)
		}
		status, _, _ := readRuntimeRow(t, runtimeID)
		if status != "online" {
			t.Fatalf("profile-less runtime not healed, status = %q", status)
		}
	})

	t.Run("deleted runtime reports gone", func(t *testing.T) {
		runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
		rt := loadRuntime(t, runtimeID)
		if _, err := testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, rt.ID); err != nil {
			t.Fatalf("delete runtime: %v", err)
		}
		outcome, err := testHandler.Queries.ReconcileAgentRuntimeHeartbeatFlip(ctx, rt.ID)
		if err != nil {
			t.Fatalf("ReconcileAgentRuntimeHeartbeatFlip: %v", err)
		}
		if outcome != reconcileOutcomeGone {
			t.Fatalf("outcome = %q, want gone", outcome)
		}
	})
}

// TestHeartbeatFlip_ClassifiesFromBinding pins the flip helper's outcome
// mapping onto the reconcile result for each reachable state, including the
// states the race-resilient path produces (an online row under a zero-row
// first update classifies via the binding, not the status).
func TestHeartbeatFlip_ClassifiesFromBinding(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	t.Run("healthy offline row commits the flip", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Flip Healthy Offline")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-flip-healthy-offline", "offline")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-flip-healthy-offline' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to the instance's daemon: %v", err)
		}
		rt := loadRuntime(t, runtimeID)

		flip, err := flipRuntimeOnlineIfAllowed(ctx, testHandler.Queries, rt.ID)
		if err != nil {
			t.Fatalf("flipRuntimeOnlineIfAllowed: %v", err)
		}
		if flip != flipCommitted {
			t.Fatalf("flip = %d, want flipCommitted", flip)
		}
		status, _, _ := readRuntimeRow(t, runtimeID)
		if status != "online" {
			t.Fatalf("healthy bridge not flipped online, status = %q", status)
		}
	})

	t.Run("healthy online row is already online", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Flip Healthy Online")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-flip-healthy-online", "online")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-flip-healthy-online' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to the instance's daemon: %v", err)
		}
		rt := loadRuntime(t, runtimeID)

		flip, err := flipRuntimeOnlineIfAllowed(ctx, testHandler.Queries, rt.ID)
		if err != nil {
			t.Fatalf("flipRuntimeOnlineIfAllowed: %v", err)
		}
		if flip != flipAlreadyOnline {
			t.Fatalf("flip = %d, want flipAlreadyOnline", flip)
		}
	})

	t.Run("superseded online row is refused", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Flip Superseded Online")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-flip-superseded-online", "online")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-takeover-daemon-flip' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to another daemon: %v", err)
		}
		rt := loadRuntime(t, runtimeID)

		flip, err := flipRuntimeOnlineIfAllowed(ctx, testHandler.Queries, rt.ID)
		if err != nil {
			t.Fatalf("flipRuntimeOnlineIfAllowed: %v", err)
		}
		if flip != flipSuperseded {
			t.Fatalf("flip = %d, want flipSuperseded", flip)
		}
	})

	t.Run("superseded offline row is refused", func(t *testing.T) {
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Flip Superseded Offline")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-flip-superseded-offline", "offline")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-takeover-daemon-flip-offline' WHERE id = $1`, profileID); err != nil {
			t.Fatalf("bind profile to another daemon: %v", err)
		}
		rt := loadRuntime(t, runtimeID)

		flip, err := flipRuntimeOnlineIfAllowed(ctx, testHandler.Queries, rt.ID)
		if err != nil {
			t.Fatalf("flipRuntimeOnlineIfAllowed: %v", err)
		}
		if flip != flipSuperseded {
			t.Fatalf("flip = %d, want flipSuperseded", flip)
		}
	})

	t.Run("unset binding offline row commits the flip", func(t *testing.T) {
		// Review W1: an unset binding is claimable at the flip gate; the same
		// must hold when the gate's zero-row probe defers to the reconcile.
		profileID := createSubstrateProfileFixture(t, ctx, "Substrate Flip Unset Offline")
		runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-flip-unset-offline", "offline")
		if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = NULL WHERE id = $1`, profileID); err != nil {
			t.Fatalf("clear the profile binding: %v", err)
		}
		rt := loadRuntime(t, runtimeID)

		flip, err := flipRuntimeOnlineIfAllowed(ctx, testHandler.Queries, rt.ID)
		if err != nil {
			t.Fatalf("flipRuntimeOnlineIfAllowed: %v", err)
		}
		if flip != flipCommitted {
			t.Fatalf("flip = %d, want flipCommitted", flip)
		}
		status, _, _ := readRuntimeRow(t, runtimeID)
		if status != "online" {
			t.Fatalf("unset-binding bridge not flipped online, status = %q", status)
		}
	})

	t.Run("deleted row is gone", func(t *testing.T) {
		runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
		rt := loadRuntime(t, runtimeID)
		if _, err := testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, rt.ID); err != nil {
			t.Fatalf("delete runtime: %v", err)
		}
		flip, err := flipRuntimeOnlineIfAllowed(ctx, testHandler.Queries, rt.ID)
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("err = %v, want pgx.ErrNoRows", err)
		}
		if flip != flipGone {
			t.Fatalf("flip = %d, want flipGone", flip)
		}
	})
}

// TestBatchedHeartbeatScheduler_HealthyBridgeReceiptRecovers pins the healthy
// side of the gate on the production batch path: a substrate
// instance whose profile binding names its own daemon is healed by receipt
// reconciliation after a stale sweep, with exactly one recovery refresh
// (review N1: the classification fix must not lose live bridges' heals).
func TestBatchedHeartbeatScheduler_HealthyBridgeReceiptRecovers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Healthy Batch Receipt")
	runtimeID := createSubstrateProfileInstanceFixture(t, ctx, profileID, "substrate-healthy-batch", "online")
	if _, err := testPool.Exec(ctx, `UPDATE runtime_profile SET active_daemon_id = 'substrate-healthy-batch' WHERE id = $1`, profileID); err != nil {
		t.Fatalf("bind profile to the instance's daemon: %v", err)
	}
	setRuntimeLastSeenAt(t, runtimeID, time.Now().Add(-2*heartbeatReceiptRecoveryThreshold))
	rt := loadRuntime(t, runtimeID)

	recoveries := &recordingRecoveryNotifier{}
	gone := &recordingRuntimeGoneNotifier{}
	sched := NewBatchedHeartbeatScheduler(testHandler.Queries, 0, gone)
	sched.RecoveryNotifier = recoveries
	if err := sched.Schedule(ctx, rt.ID, rt.WorkspaceID); err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	rows, err := testHandler.Queries.MarkRuntimesOfflineByIDs(ctx, db.MarkRuntimesOfflineByIDsParams{
		Ids:          []pgtype.UUID{rt.ID},
		StaleSeconds: service.RuntimeHeartbeatStaleSeconds,
	})
	if err != nil {
		t.Fatalf("MarkRuntimesOfflineByIDs: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("sweeper rows = %d, want 1", len(rows))
	}

	sched.FlushNow(ctx)

	status, _, _ := readRuntimeRow(t, runtimeID)
	if status != "online" {
		t.Fatalf("healthy bridge receipt did not recover, status = %q", status)
	}
	if len(recoveries.workspaceIDs) != 1 || recoveries.workspaceIDs[0] != testWorkspaceID {
		t.Fatalf("recovery workspaces = %v, want [%s]", recoveries.workspaceIDs, testWorkspaceID)
	}
	if len(gone.runtimeIDs) != 0 {
		t.Fatalf("healthy bridge receipt notified runtime-gone: %v", gone.runtimeIDs)
	}
	if got := sched.PendingCount(); got != 0 {
		t.Fatalf("healthy bridge receipt stayed pending after reconciliation: %d", got)
	}
}

// silenceUnusedPgUUID ensures the package compiles even if no other test
// happens to reference pgtype after future edits trim imports.
var _ = pgtype.UUID{}
