package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Redis-authoritative runtime liveness (MUL-10946). See
// internal/handler/runtime_alive_set.go for the model.
const (
	// runtimeAliveSweepLimit bounds the runtimes one replica takes offline per
	// tick. The sweep script removes them atomically, so replicas sweeping
	// concurrently each get a disjoint batch.
	runtimeAliveSweepLimit = 500
	// runtimeAliveBreakerWindow, -Ratio and -Min trip the sweep circuit
	// breaker when more than max(Min, Ratio × set size) runtimes went stale
	// within the last window: that pattern means heartbeats stopped reaching
	// Redis (or its clock jumped), not that the fleet died. Those runtimes are
	// held for at most one window.
	runtimeAliveBreakerWindow = 10 * time.Minute
	runtimeAliveBreakerRatio  = 0.05
	runtimeAliveBreakerMin    = 100
	// runtimeOfflineEdgeFenceSeconds absorbs clock skew between Redis and the
	// database and the legacy flush, which stamps database time up to a batch
	// tick after the beat. It must stay below the liveness TTL so a revival
	// edge (always at least one TTL after the last beat) wins the version
	// check against a delayed offline write.
	runtimeOfflineEdgeFenceSeconds = 60.0
	// runtimeLivenessReconcileInterval and its lock TTL: one replica per
	// interval reconciles the alive set with the database.
	runtimeLivenessReconcileInterval = 5 * time.Minute
	runtimeLivenessReconcileLockTTL  = 4 * time.Minute
	// runtimeLivenessReconcilePage bounds one alive-set page read during
	// reconciliation.
	runtimeLivenessReconcilePage = 2000
	// runtimeLivenessShadowStaleAfter / -Limit: in legacy mode, alive-set
	// members silent for longer than the database stale window plus a tick
	// should already be offline in the database.
	runtimeLivenessShadowStaleAfter = time.Duration(staleThresholdSeconds)*time.Second + sweepInterval
	runtimeLivenessShadowLimit      = 500
)

// runtimeLivenessSweep carries both liveness stores and the mode choosing
// between them.
type runtimeLivenessSweep struct {
	legacy handler.LivenessStore
	alive  *handler.RuntimeAliveSet
	mode   handler.RuntimeLivenessMode
}

func (l runtimeLivenessSweep) redisAuthority() bool {
	return l.mode == handler.RuntimeLivenessRedis && l.alive.Available()
}

// runtimeOfflineTransition is one runtime the sweeper just wrote offline.
type runtimeOfflineTransition struct {
	ID          pgtype.UUID
	WorkspaceID pgtype.UUID
	OwnerID     pgtype.UUID
	DaemonID    pgtype.Text
	Provider    string
}

// publishRuntimesWentOffline records analytics and asks each affected
// workspace's clients to refetch the runtime list.
func publishRuntimesWentOffline(taskSvc *service.TaskService, bus *events.Bus, rows []runtimeOfflineTransition) {
	if len(rows) == 0 {
		return
	}
	if taskSvc != nil && taskSvc.Analytics != nil {
		for _, row := range rows {
			obsmetrics.RecordEvent(taskSvc.Analytics, taskSvc.Metrics, analytics.RuntimeOffline(
				util.UUIDToString(row.OwnerID),
				util.UUIDToString(row.WorkspaceID),
				util.UUIDToString(row.ID),
				row.DaemonID.String,
				row.Provider,
			))
		}
	}
	workspaces := make(map[string]bool)
	for _, row := range rows {
		workspaces[util.UUIDToString(row.WorkspaceID)] = true
	}
	slog.Info("runtime sweeper: marked stale runtimes offline", "count", len(rows), "workspaces", len(workspaces))
	if bus == nil {
		return
	}
	for wsID := range workspaces {
		bus.Publish(events.Event{
			Type:        protocol.EventDaemonRegister,
			WorkspaceID: wsID,
			ActorType:   "system",
			Payload: map[string]any{
				"action": "stale_sweep",
			},
		})
	}
}

// forgetSweptRuntimes drops runtimes the legacy sweeper just wrote offline
// from both liveness stores.
func forgetSweptRuntimes(ctx context.Context, live runtimeLivenessSweep, rows []runtimeOfflineTransition) {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = util.UUIDToString(row.ID)
		if live.legacy != nil && live.legacy.Available() {
			live.legacy.Forget(ctx, ids[i])
		}
	}
	if err := live.alive.Remove(ctx, ids...); err != nil {
		slog.Warn("runtime sweeper: alive set prune failed", "count", len(ids), "error", err)
	}
}

// sweepStaleRuntimesFromAliveSet takes runtimes that stopped heartbeating out
// of the alive set and writes their offline edge, stamped with the Redis time
// of each one's last beat. If Redis fails nothing is evicted (fail static); if
// the database write fails the runtimes are put back so the next tick retries.
func sweepStaleRuntimesFromAliveSet(ctx context.Context, queries *db.Queries, live runtimeLivenessSweep, taskSvc *service.TaskService, bus *events.Bus) (stats runtimeSweepStageStats) {
	startedAt := time.Now()
	metrics := taskServiceMetrics(taskSvc)
	defer func() {
		observeRuntimeSweepStage(metrics, obsmetrics.RuntimeSweepStageLiveness, startedAt, stats)
	}()

	sweep, err := live.alive.Sweep(ctx, handler.RuntimeAliveSweepOptions{
		TTL:           handler.RuntimeLivenessTTL,
		Limit:         runtimeAliveSweepLimit,
		BreakerWindow: runtimeAliveBreakerWindow,
		BreakerRatio:  runtimeAliveBreakerRatio,
		BreakerMin:    runtimeAliveBreakerMin,
	})
	if err != nil {
		slog.Warn("runtime sweeper: alive set sweep failed; no runtime taken offline this tick", "error", err)
		return
	}
	if sweep.BreakerTripped {
		metrics.ObserveRuntimeSweepStage(obsmetrics.RuntimeSweepStageLivenessBreaker, 0, int(sweep.Stale), 1)
		slog.Error("runtime sweeper: liveness circuit breaker tripped; holding recently silent runtimes online",
			"stale", sweep.Stale, "total", sweep.Total, "window", runtimeAliveBreakerWindow)
	}
	stats.candidates = len(sweep.Victims)
	if len(sweep.Victims) == 0 {
		return
	}

	ids := make([]pgtype.UUID, 0, len(sweep.Victims))
	seenAts := make([]pgtype.Timestamptz, 0, len(sweep.Victims))
	for _, v := range sweep.Victims {
		id, err := util.ParseUUID(v.RuntimeID)
		if err != nil {
			continue // not a runtime ID; already removed from the set
		}
		ids = append(ids, id)
		seenAts = append(seenAts, pgtype.Timestamptz{Time: v.At, Valid: true})
	}
	rows, err := queries.MarkRuntimesOfflineEdge(ctx, db.MarkRuntimesOfflineEdgeParams{
		Ids:       ids,
		SeenAts:   seenAts,
		FenceSecs: runtimeOfflineEdgeFenceSeconds,
	})
	if err != nil {
		slog.Warn("runtime sweeper: offline edge write failed; restoring runtimes to the alive set", "count", len(ids), "error", err)
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), handler.RuntimeAliveCompensationTimeout)
		defer cancel()
		if restoreErr := live.alive.Restore(restoreCtx, sweep.Victims); restoreErr != nil {
			// Reconciliation re-seeds runtimes the database still has online.
			slog.Warn("runtime sweeper: alive set restore failed", "error", restoreErr)
		}
		return
	}
	stats.changed = len(rows)
	transitions := make([]runtimeOfflineTransition, len(rows))
	for i, row := range rows {
		transitions[i] = runtimeOfflineTransition{ID: row.ID, WorkspaceID: row.WorkspaceID, OwnerID: row.OwnerID, DaemonID: row.DaemonID, Provider: row.Provider}
		if live.legacy != nil && live.legacy.Available() {
			live.legacy.Forget(ctx, util.UUIDToString(row.ID))
		}
	}
	publishRuntimesWentOffline(taskSvc, bus, transitions)
	return
}

// shadowCompareAliveSet runs in legacy mode only. It measures how the alive
// set would have decided, without acting on it:
//
//   - legacy-only: runtimes the legacy sweeper just took offline that the
//     alive set still sees beating.
//   - redis-only: alive-set members silent for longer than the database stale
//     window plus one tick that the database still has online.
//
// Silent members the database already has offline (or deleted) are pruned,
// which keeps the set tidy in legacy mode where nothing else evicts.
func shadowCompareAliveSet(ctx context.Context, queries *db.Queries, live runtimeLivenessSweep, taskSvc *service.TaskService, swept []runtimeOfflineTransition) {
	if !live.alive.Available() {
		return
	}
	metrics := taskServiceMetrics(taskSvc)
	startedAt := time.Now()

	legacyOnly := 0
	if len(swept) > 0 {
		ids := make([]string, len(swept))
		for i, row := range swept {
			ids[i] = util.UUIDToString(row.ID)
		}
		alive, err := live.alive.AliveBatch(ctx, ids, handler.RuntimeLivenessTTL)
		if err != nil {
			slog.Debug("runtime liveness shadow: alive check failed", "error", err)
		} else {
			for _, id := range ids {
				if alive[id] {
					legacyOnly++
				}
			}
		}
	}
	metrics.ObserveRuntimeSweepStage(obsmetrics.RuntimeSweepStageLivenessShadowLegacyOnly, time.Since(startedAt), len(swept), legacyOnly)

	startedAt = time.Now()
	silent, err := live.alive.Stale(ctx, runtimeLivenessShadowStaleAfter, runtimeLivenessShadowLimit)
	if err != nil {
		slog.Debug("runtime liveness shadow: stale scan failed", "error", err)
		return
	}
	redisOnly := 0
	if len(silent) > 0 {
		online, err := filterOnlineRuntimeIDs(ctx, queries, silent)
		if err != nil {
			slog.Debug("runtime liveness shadow: online filter failed", "error", err)
			return
		}
		var notOnline []string
		for _, id := range silent {
			if online[id] {
				redisOnly++
			} else {
				notOnline = append(notOnline, id)
			}
		}
		if err := live.alive.Remove(ctx, notOnline...); err != nil {
			slog.Debug("runtime liveness shadow: prune failed", "error", err)
		}
	}
	metrics.ObserveRuntimeSweepStage(obsmetrics.RuntimeSweepStageLivenessShadowRedisOnly, time.Since(startedAt), len(silent), redisOnly)
	if legacyOnly > 0 || redisOnly > 0 {
		slog.Info("runtime liveness shadow: decisions differ",
			"legacy_only", legacyOnly, "redis_only", redisOnly, "legacy_swept", len(swept))
	}
}

// filterOnlineRuntimeIDs returns which of ids the database has online.
// Strings that are not UUIDs are treated as not online.
func filterOnlineRuntimeIDs(ctx context.Context, queries *db.Queries, ids []string) (map[string]bool, error) {
	uuids := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if u, err := util.ParseUUID(id); err == nil {
			uuids = append(uuids, u)
		}
	}
	out := make(map[string]bool, len(ids))
	if len(uuids) == 0 {
		return out, nil
	}
	rows, err := queries.FilterOnlineRuntimeIDs(ctx, uuids)
	if err != nil {
		return nil, err
	}
	for _, id := range rows {
		out[util.UUIDToString(id)] = true
	}
	return out, nil
}

// runRuntimeLivenessReconciler periodically repairs disagreements between the
// alive set and the database. Only used when Redis is the authority.
func runRuntimeLivenessReconciler(ctx context.Context, queries *db.Queries, alive *handler.RuntimeAliveSet, metrics *obsmetrics.BusinessMetrics) {
	runPeriodicSweep(ctx, runtimeLivenessReconcileInterval, func() {
		locked, err := alive.TryReconcileLock(ctx, runtimeLivenessReconcileLockTTL)
		if err != nil {
			slog.Warn("runtime liveness reconcile: lock failed", "error", err)
			return
		}
		if !locked {
			return
		}
		reconcileRuntimeLiveness(ctx, queries, alive, metrics)
	})
}

// reconcileRuntimeLiveness only ever changes Redis, so the normal paths redo
// any database write:
//
//   - Online in the database but missing from the set (Redis lost data, or a
//     sweep's restore failed): seed it with the current time. Not being in the
//     set is not proof of death; the runtime gets one TTL to beat, and the
//     sweeper takes it offline if it does not.
//   - In the set but not online in the database (an online edge write failed
//     and its rollback failed too, or the runtime was deleted): drop it, so
//     its next real heartbeat writes the online edge (or reports it gone).
func reconcileRuntimeLiveness(ctx context.Context, queries *db.Queries, alive *handler.RuntimeAliveSet, metrics *obsmetrics.BusinessMetrics) (seeded, dropped int) {
	startedAt := time.Now()
	examined := 0
	defer func() {
		metrics.ObserveRuntimeSweepStage(obsmetrics.RuntimeSweepStageLivenessReconcile, time.Since(startedAt), examined, seeded+dropped)
		if seeded > 0 || dropped > 0 {
			slog.Info("runtime liveness reconcile: repaired alive set", "seeded", seeded, "dropped", dropped)
		}
	}()

	onlineRows, err := queries.ListOnlineRuntimeIDs(ctx)
	if err != nil {
		slog.Warn("runtime liveness reconcile: list online runtimes failed", "error", err)
		return
	}
	online := make([]string, len(onlineRows))
	for i, id := range onlineRows {
		online[i] = util.UUIDToString(id)
	}
	examined += len(online)
	scores, err := alive.Scores(ctx, online)
	if err != nil {
		slog.Warn("runtime liveness reconcile: read scores failed", "error", err)
		return
	}
	var missing []string
	for _, id := range online {
		if _, ok := scores[id]; !ok {
			missing = append(missing, id)
		}
	}
	if seeded, err = alive.Seed(ctx, missing); err != nil {
		slog.Warn("runtime liveness reconcile: seed failed", "error", err)
		return
	}

	for start := int64(0); ; start += runtimeLivenessReconcilePage {
		page, err := alive.Page(ctx, start, start+runtimeLivenessReconcilePage-1)
		if err != nil {
			slog.Warn("runtime liveness reconcile: page read failed", "error", err)
			return
		}
		if len(page) == 0 {
			return
		}
		examined += len(page)
		onlineInPage, err := filterOnlineRuntimeIDs(ctx, queries, page)
		if err != nil {
			slog.Warn("runtime liveness reconcile: online filter failed", "error", err)
			return
		}
		var drop []string
		for _, id := range page {
			if !onlineInPage[id] {
				drop = append(drop, id)
			}
		}
		if err := alive.Remove(ctx, drop...); err != nil {
			slog.Warn("runtime liveness reconcile: drop failed", "error", err)
			return
		}
		dropped += len(drop)
		// Removal shifts later ranks down; step back so no member is skipped.
		start -= int64(len(drop))
		if len(page) < runtimeLivenessReconcilePage {
			return
		}
	}
}

// runtimeLivenessModeFromEnv resolves RUNTIME_LIVENESS_MODE. Redis mode needs
// a Redis-backed alive set; without one, and for an invalid value, the server
// stays in legacy mode and says so.
func runtimeLivenessModeFromEnv(alive *handler.RuntimeAliveSet) handler.RuntimeLivenessMode {
	mode, err := handler.RuntimeLivenessModeFromEnv()
	if err != nil {
		slog.Error("runtime liveness: invalid mode; using legacy", "error", err)
	}
	if mode == handler.RuntimeLivenessRedis && !alive.Available() {
		slog.Error("runtime liveness: redis mode requires Redis; using legacy")
		mode = handler.RuntimeLivenessLegacy
	}
	slog.Info("runtime liveness mode", "mode", string(mode))
	return mode
}
