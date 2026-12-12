package handler

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// canonicalRuntimeID normalizes a runtime ID to the lowercase UUID form every
// other writer of the alive set uses. Unparseable input is returned as is.
func canonicalRuntimeID(runtimeID string) string {
	id, err := util.ParseUUID(runtimeID)
	if err != nil {
		return runtimeID
	}
	return uuidToString(id)
}

// redisLivenessAuthority reports whether the Redis alive set decides runtime
// liveness, i.e. steady heartbeats must not write agent_runtime.
func (h *Handler) redisLivenessAuthority() bool {
	return h.RuntimeLivenessMode == RuntimeLivenessRedis && h.RuntimeAlive.Available()
}

// runtimeAliveBeat returns this heartbeat's alive-set write: the one already
// made in the shared pipeline, or a standalone one. nil when there is no set.
func (h *Handler) runtimeAliveBeat(ctx context.Context, runtimeID string, redisRound *heartbeatRedisRound) *RuntimeAliveBeat {
	if !h.RuntimeAlive.Available() {
		return nil
	}
	if redisRound != nil && redisRound.AliveBeat != nil {
		return redisRound.AliveBeat
	}
	beat := h.RuntimeAlive.Beat(ctx, canonicalRuntimeID(runtimeID))
	return &beat
}

// recordHeartbeatEdge is the heartbeat path when Redis is the liveness
// authority. A steady beat (the runtime was already in the alive set) writes
// nothing to the database; only a runtime entering the set writes the online
// edge. Whenever the database write does not leave the row online, the
// runtime is dropped from the set again so its next beat retries the edge:
// Redis is the side that gets corrected.
func (h *Handler) recordHeartbeatEdge(
	ctx context.Context,
	runtimeUUID pgtype.UUID,
	runtimeID string,
	state heartbeatLivenessState,
	beat *RuntimeAliveBeat,
	markOnline func(time.Time),
) error {
	member := canonicalRuntimeID(runtimeID)
	if beat == nil || beat.Err != nil {
		// Fail static while Redis is unhealthy: no steady-state database
		// writes, and the sweeper cannot evict anyone either. A runtime the
		// row says is offline is still brought online, so a daemon that
		// reconnects during the outage can take work.
		if beat != nil {
			slog.Warn("runtime alive beat failed; skipping steady-state liveness write",
				"runtime_id", runtimeID, "error", beat.Err)
		}
		if state.Status == "online" && state.LastSeenAtValid {
			return nil
		}
		if err := h.markRuntimeOnlineFromHeartbeat(ctx, runtimeUUID, state); err != nil {
			return err
		}
		if markOnline != nil {
			markOnline(time.Now())
		}
		return nil
	}
	if !beat.Added {
		return nil
	}

	res, err := h.Queries.MarkRuntimeOnlineEdge(ctx, db.MarkRuntimeOnlineEdgeParams{
		RuntimeID: runtimeUUID,
		SeenAt:    pgtype.Timestamptz{Time: beat.At, Valid: true},
	})
	if err != nil {
		h.dropFromAliveSet(ctx, member, "online edge write failed")
		return err
	}
	if !res.RowExists {
		h.dropFromAliveSet(ctx, member, "runtime row gone")
		return pgx.ErrNoRows
	}
	if !res.Applied {
		if res.PrevStatus != "online" {
			// A later offline transition (e.g. a deregister stamped after
			// this beat) won the version check. Forget the membership so the
			// next beat, if the daemon keeps beating, redoes the edge.
			h.dropFromAliveSet(ctx, member, "online edge lost to a later transition")
		}
		return nil
	}
	if markOnline != nil {
		markOnline(time.Now())
	}
	if res.PrevStatus != "online" && state.WorkspaceID.Valid {
		// Same refresh the legacy offline → online flip publishes.
		h.PublishRuntimeRefresh(uuidToString(state.WorkspaceID), "system", "", "heartbeat_recovery")
	}
	return nil
}

func (h *Handler) dropFromAliveSet(ctx context.Context, runtimeID, reason string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RuntimeAliveCompensationTimeout)
	defer cancel()
	if err := h.RuntimeAlive.Remove(ctx, runtimeID); err != nil {
		// Reconciliation drops members the database does not consider
		// online, so a failed removal only delays the retry.
		slog.Warn("runtime alive set: drop failed", "runtime_id", runtimeID, "reason", reason, "error", err)
	}
}

// markRuntimeOnlineFromHeartbeat is the legacy synchronous offline → online
// flip: only an actual flip publishes the lifecycle refresh, and a beat that
// lost the race (or a never-seen row already online) keeps the unconditional
// update so last_seen_at is bumped and pgx.ErrNoRows is preserved for
// deletions.
func (h *Handler) markRuntimeOnlineFromHeartbeat(ctx context.Context, runtimeUUID pgtype.UUID, state heartbeatLivenessState) error {
	flipped, err := h.Queries.MarkAgentRuntimeOnlineIfOffline(ctx, runtimeUUID)
	if err != nil {
		return err
	}
	if flipped > 0 {
		// Reuse daemon:register so web and mobile invalidate both runtime and
		// agent projections. Ordinary online heartbeats stay silent.
		if state.WorkspaceID.Valid {
			h.PublishRuntimeRefresh(uuidToString(state.WorkspaceID), "system", "", "heartbeat_recovery")
		}
		return nil
	}
	_, err = h.Queries.MarkAgentRuntimeOnline(ctx, runtimeUUID)
	return err
}

// markRuntimesAlive adds freshly registered runtimes to the alive set. The
// registration already wrote the row online, so whether a runtime was new to
// the set does not matter here. Best-effort: a runtime missing from the set is
// seeded by reconciliation, and its first heartbeat adds it anyway.
func (h *Handler) markRuntimesAlive(ctx context.Context, runtimeIDs []string) {
	if !h.RuntimeAlive.Available() {
		return
	}
	for _, id := range runtimeIDs {
		if beat := h.RuntimeAlive.Beat(ctx, canonicalRuntimeID(id)); beat.Err != nil {
			slog.Warn("runtime alive set: register add failed", "runtime_id", id, "error", beat.Err)
		}
	}
}

// forgetRuntimeLiveness drops runtimes that were just written offline from
// both liveness stores, so neither the legacy sweeper nor the alive-set
// sweeper reports them offline a second time. Best-effort.
func (h *Handler) forgetRuntimeLiveness(ctx context.Context, runtimeIDs []string) {
	if len(runtimeIDs) == 0 {
		return
	}
	members := make([]string, len(runtimeIDs))
	for i, id := range runtimeIDs {
		members[i] = canonicalRuntimeID(id)
		if h.LivenessStore != nil {
			h.LivenessStore.Forget(ctx, members[i])
		}
	}
	if err := h.RuntimeAlive.Remove(ctx, members...); err != nil {
		slog.Warn("runtime alive set: forget failed", "count", len(members), "error", err)
	}
}

// overlayRuntimeLastSeen replaces last_seen_at of online runtimes with their
// latest heartbeat from the alive set. With Redis-authoritative liveness the
// column only records the online edge, so this keeps the API field meaning
// "last heartbeat" for every client. Errors leave the database value.
func (h *Handler) overlayRuntimeLastSeen(ctx context.Context, resp []AgentRuntimeResponse) {
	if !h.RuntimeAlive.Available() || len(resp) == 0 {
		return
	}
	ids := make([]string, 0, len(resp))
	for _, rt := range resp {
		if rt.Status == "online" {
			ids = append(ids, canonicalRuntimeID(rt.ID))
		}
	}
	if len(ids) == 0 {
		return
	}
	scores, err := h.RuntimeAlive.Scores(ctx, ids)
	if err != nil {
		slog.Debug("runtime alive set: last_seen overlay failed", "error", err)
		return
	}
	for i := range resp {
		if resp[i].Status != "online" {
			continue
		}
		at, ok := scores[canonicalRuntimeID(resp[i].ID)]
		if !ok {
			continue
		}
		if resp[i].LastSeenAt != nil {
			if current, err := time.Parse(time.RFC3339Nano, *resp[i].LastSeenAt); err == nil && !at.After(current) {
				continue
			}
		}
		resp[i].LastSeenAt = timestampToPtr(pgtype.Timestamptz{Time: at, Valid: true})
	}
}
