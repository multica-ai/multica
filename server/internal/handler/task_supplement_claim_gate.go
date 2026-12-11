package handler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// TaskSupplementClaimGate lets ClaimTaskSupplement answer an idle poll without
// reading the database (MUL-10995). Every running task polls the claim route,
// and almost every poll finds nothing. The server already knows when that can
// change: a supplement becomes claimable only through a write that then hints
// the daemon (signalTaskSupplement). So a poll may trust "nothing to claim"
// from an earlier database read until the next such write.
//
// Correctness rests on ordering, not on the TTL:
//   - The claim route reads the version before it reads the database, and
//     records the idle marker with that version.
//   - A write that makes a supplement claimable replaces the version after
//     its commit and before the daemon hint.
//
// A write that commits after the version read therefore always invalidates
// the marker, even when the marker is recorded after that write. The idle TTL
// only bounds the delay when replacing the version fails. Even then the
// supplement is not lost: it stays pending, and completion replays it as an
// ordinary trigger.
type TaskSupplementClaimGate interface {
	// Signal records that a supplement became claimable for the task.
	Signal(ctx context.Context, taskID string) error
	// Load returns the task's current version ("" when the task has none)
	// and its idle marker, if any.
	Load(ctx context.Context, taskID string) (version string, idle *TaskSupplementIdleMarker, err error)
	// MarkIdle records that a database read found nothing to claim.
	MarkIdle(ctx context.Context, taskID string, idle TaskSupplementIdleMarker) error
}

// TaskSupplementIdleMarker is what a claim may trust without a database read.
// It also carries the authorization facts that read verified, so a later poll
// re-runs the same workspace and runtime binding checks against them instead
// of trusting whoever asks.
type TaskSupplementIdleMarker struct {
	// Version is the one Load returned before the database read.
	Version string `json:"v"`
	// IncludeAgentAuthored is the claim filter the read used. A daemon that
	// cannot render agent-authored messages sees a different queue.
	IncludeAgentAuthored bool   `json:"a"`
	WorkspaceID          string `json:"w"`
	RuntimeDaemonID      string `json:"d,omitempty"`
	RuntimeOwnerID       string `json:"o,omitempty"`
}

const (
	// taskSupplementIdleTTL bounds how long one database read can answer
	// later polls. Five minutes skips about 98% of reads for a daemon polling
	// every 5s and about 90% for one polling every 30s.
	taskSupplementIdleTTL = 5 * time.Minute
	// taskSupplementVersionTTL only reclaims versions of finished tasks. An
	// expired version reads as "", which never matches a marker that recorded
	// a real version, so expiry can only cost a database read.
	taskSupplementVersionTTL = 24 * time.Hour
	// taskSupplementGateLoadTimeout caps what the gate adds to a claim when
	// Redis is slow. The claim then reads the database as before.
	taskSupplementGateLoadTimeout = 300 * time.Millisecond
	// taskSupplementGateWriteTimeout caps Signal and MarkIdle.
	taskSupplementGateWriteTimeout = time.Second

	taskSupplementGateKeyPrefix = "mul:task_supplement_gate:"
)

// Both keys of one task share a hash tag so Load's MGET stays in one Redis
// Cluster slot.
func taskSupplementVersionKey(taskID string) string {
	return taskSupplementGateKeyPrefix + "{" + taskID + "}:version"
}

func taskSupplementIdleKey(taskID string) string {
	return taskSupplementGateKeyPrefix + "{" + taskID + "}:idle"
}

// RedisTaskSupplementClaimGate shares the gate across API replicas. A version
// is a random token rather than a counter, so a version that expired and was
// set again can never equal one an old marker recorded.
type RedisTaskSupplementClaimGate struct {
	rdb        redis.UniversalClient
	idleTTL    time.Duration
	versionTTL time.Duration
}

func NewRedisTaskSupplementClaimGate(rdb redis.UniversalClient) *RedisTaskSupplementClaimGate {
	return &RedisTaskSupplementClaimGate{rdb: rdb, idleTTL: taskSupplementIdleTTL, versionTTL: taskSupplementVersionTTL}
}

func (g *RedisTaskSupplementClaimGate) Signal(ctx context.Context, taskID string) error {
	if err := g.rdb.Set(ctx, taskSupplementVersionKey(taskID), rand.Text(), g.versionTTL).Err(); err != nil {
		return fmt.Errorf("signal task supplement: %w", err)
	}
	return nil
}

func (g *RedisTaskSupplementClaimGate) Load(ctx context.Context, taskID string) (string, *TaskSupplementIdleMarker, error) {
	values, err := g.rdb.MGet(ctx, taskSupplementVersionKey(taskID), taskSupplementIdleKey(taskID)).Result()
	if err != nil {
		return "", nil, fmt.Errorf("load task supplement gate: %w", err)
	}
	if len(values) != 2 {
		return "", nil, fmt.Errorf("load task supplement gate: got %d values", len(values))
	}
	version, _ := values[0].(string)
	raw, ok := values[1].(string)
	if !ok {
		return version, nil, nil
	}
	var idle TaskSupplementIdleMarker
	if err := json.Unmarshal([]byte(raw), &idle); err != nil {
		// An unreadable marker answers nothing; the next empty read replaces it.
		return version, nil, nil
	}
	return version, &idle, nil
}

func (g *RedisTaskSupplementClaimGate) MarkIdle(ctx context.Context, taskID string, idle TaskSupplementIdleMarker) error {
	data, err := json.Marshal(idle)
	if err != nil {
		return fmt.Errorf("marshal task supplement idle marker: %w", err)
	}
	if err := g.rdb.Set(ctx, taskSupplementIdleKey(taskID), data, g.idleTTL).Err(); err != nil {
		return fmt.Errorf("mark task supplement idle: %w", err)
	}
	return nil
}

// signalTaskSupplement runs after the commit that made a supplement claimable
// for taskID. It replaces the gate's version first and hints the daemon
// second. In the other order, the claim the hint triggers could still read the
// old idle marker and answer "nothing to claim".
func (h *Handler) signalTaskSupplement(ctx context.Context, runtimeID, taskID pgtype.UUID) {
	if !taskID.Valid {
		return
	}
	if h.TaskSupplementClaimGate != nil {
		signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskSupplementGateWriteTimeout)
		err := h.TaskSupplementClaimGate.Signal(signalCtx, uuidToString(taskID))
		cancel()
		if err != nil {
			// The supplement stays pending: a poll reads the database again
			// once the idle marker expires, and completion replays it.
			slog.Warn("task supplement gate signal failed", "task_id", uuidToString(taskID), "error", err)
		}
	}
	if h.DaemonTaskSupplement != nil && runtimeID.Valid {
		h.DaemonTaskSupplement.NotifyTaskSupplementAvailable(uuidToString(runtimeID), uuidToString(taskID))
	}
}

// loadTaskSupplementGate reads the gate for one claim. ok is false when there
// is no gate or it could not be read; the claim then neither trusts nor
// records a marker.
func (h *Handler) loadTaskSupplementGate(ctx context.Context, taskID string) (version string, idle *TaskSupplementIdleMarker, ok bool) {
	if h.TaskSupplementClaimGate == nil {
		return "", nil, false
	}
	loadCtx, cancel := context.WithTimeout(ctx, taskSupplementGateLoadTimeout)
	defer cancel()
	version, idle, err := h.TaskSupplementClaimGate.Load(loadCtx, taskID)
	if err != nil {
		// Debug only: this runs on every poll, and a Redis outage surfaces
		// through Redis's own monitoring.
		slog.Debug("task supplement gate load failed", "task_id", taskID, "error", err)
		return "", nil, false
	}
	return version, idle, true
}

func (h *Handler) markTaskSupplementIdle(ctx context.Context, taskID string, idle TaskSupplementIdleMarker) {
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskSupplementGateWriteTimeout)
	defer cancel()
	if err := h.TaskSupplementClaimGate.MarkIdle(markCtx, taskID, idle); err != nil {
		slog.Debug("task supplement gate mark idle failed", "task_id", taskID, "error", err)
	}
}

// taskSupplementIdleAuthorized re-runs the claim route's authorization against
// the facts the marker's database read verified. It mirrors
// requireDaemonWorkspaceAccess and the runtime binding check in
// requireDaemonTaskAccessWithScope without writing a response: a refusal only
// sends the claim on to the database path, which gives the authoritative
// answer.
func (h *Handler) taskSupplementIdleAuthorized(r *http.Request, idle TaskSupplementIdleMarker) bool {
	// A task token is not daemon traffic, and its bound-workspace rule lives
	// only in requireWorkspaceMember. Send it to the database path.
	if idle.WorkspaceID == "" || isTaskTokenRequest(r) {
		return false
	}
	if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" && pat.WorkspaceID != idle.WorkspaceID {
		return false
	}
	if !h.verifyDaemonWorkspaceAccess(r, idle.WorkspaceID) {
		return false
	}
	daemonID := pgtype.Text{String: idle.RuntimeDaemonID, Valid: idle.RuntimeDaemonID != ""}
	var ownerID pgtype.UUID
	if idle.RuntimeOwnerID != "" {
		if err := ownerID.Scan(idle.RuntimeOwnerID); err != nil {
			return false
		}
	}
	return daemonRuntimeBindingAllowed(r, daemonID, ownerID)
}
