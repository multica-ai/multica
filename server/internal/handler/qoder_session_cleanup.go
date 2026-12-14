package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/qoderruntime"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Qoder Cloud Agents sessions outlive the Multica task that created them.
// Deleting a chat or issue therefore writes the sessions it used to this
// outbox in the same transaction, and the elected Qoder supervisor archives
// them afterwards. The delete request never waits for Qoder.
const (
	qoderCleanupBatchSize    = 5
	qoderCleanupDrainBatches = 8
	qoderCleanupDrainBudget  = 15 * time.Second
	// A short grace period lets a cancelled run reach the bridge before the
	// session is archived.
	qoderCleanupGrace       = time.Minute
	qoderCleanupMaxAttempts = 10
)

type qoderCleanupConfig struct {
	baseURL string
	token   string
}

// enqueueQoderSessionCleanup records one archive request per distinct session.
// It runs inside the caller's delete transaction: a failure rolls the delete
// back instead of silently losing the remote session mapping.
func enqueueQoderSessionCleanup(ctx context.Context, qtx *db.Queries, workspaceID pgtype.UUID, reason string, sessionIDs []string) error {
	nextAttempt := pgtype.Timestamptz{Time: time.Now().Add(qoderCleanupGrace), Valid: true}
	for _, sessionID := range sessionIDs {
		if sessionID == "" {
			continue
		}
		if err := qtx.EnqueueQoderSessionCleanup(ctx, db.EnqueueQoderSessionCleanupParams{
			WorkspaceID:   workspaceID,
			SessionID:     sessionID,
			Action:        "archive",
			Reason:        reason,
			NextAttemptAt: nextAttempt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// drainQoderSessionCleanup archives due sessions. It runs on the supervisor
// tick, which already holds the single-leader advisory lock, and is bounded so
// a slow Qoder API cannot stall bridge supervision.
func (h *Handler) drainQoderSessionCleanup(ctx context.Context) {
	if h.VCSSecretBox == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, qoderCleanupDrainBudget)
	defer cancel()
	_, _ = h.Queries.ReclaimStaleQoderSessionCleanup(ctx)
	configs := map[string]qoderCleanupConfig{}
	for range qoderCleanupDrainBatches {
		items, err := h.Queries.ClaimQoderSessionCleanup(ctx, qoderCleanupBatchSize)
		if err != nil || len(items) == 0 {
			return
		}
		for _, item := range items {
			h.processQoderSessionCleanup(ctx, item, configs)
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func (h *Handler) processQoderSessionCleanup(ctx context.Context, item db.ClaimQoderSessionCleanupRow, configs map[string]qoderCleanupConfig) {
	workspaceID := uuidToString(item.WorkspaceID)
	cfg, ok := configs[workspaceID]
	if !ok {
		settings, _, _, _, err := h.readQoderSettings(ctx, workspaceID)
		if errors.Is(err, pgx.ErrNoRows) {
			h.failQoderCleanup(ctx, item, "connection_missing")
			return
		}
		if err != nil {
			h.retryQoderCleanup(ctx, item, "configuration_unavailable")
			return
		}
		cfg = qoderCleanupConfig{baseURL: settings.BaseURL, token: settings.QoderToken}
		if cfg.baseURL == "" {
			cfg.baseURL = qoderAPIURL
		}
		if cfg.token == "" {
			h.failQoderCleanup(ctx, item, "connection_missing")
			return
		}
		configs[workspaceID] = cfg
	}

	// A live task still owns the session; defer instead of archiving under it.
	active, err := h.Queries.QoderSessionHasActiveTask(ctx, item.SessionID)
	if err != nil {
		h.retryQoderCleanup(ctx, item, "database_unavailable")
		return
	}
	if active {
		h.retryQoderCleanup(ctx, item, "still_in_use")
		return
	}

	session, err := qoderruntime.GetRemoteSession(ctx, cfg.baseURL, cfg.token, item.SessionID)
	if err != nil {
		h.handleQoderCleanupRemoteError(ctx, item, err)
		return
	}
	// Never touch a session that is not explicitly ours and in this workspace:
	// one Qoder account can serve several Multica workspaces.
	if session.Metadata["source"] != "multica" || session.Metadata["multica_workspace_id"] != workspaceID {
		h.skipQoderCleanup(ctx, item, "workspace_mismatch")
		return
	}
	if session.ArchivedAt != nil && *session.ArchivedAt != "" {
		h.completeQoderCleanup(ctx, item)
		return
	}
	switch session.Status {
	case "idle", "terminated":
	case "running", "rescheduling":
		// Cancellation is asynchronous; ask Qoder to stop and try archiving later.
		_ = qoderruntime.CancelRemoteSession(ctx, cfg.baseURL, cfg.token, item.SessionID)
		h.retryQoderCleanup(ctx, item, "session_running")
		return
	case "canceling":
		h.retryQoderCleanup(ctx, item, "session_canceling")
		return
	default:
		h.retryQoderCleanup(ctx, item, "session_status_unknown")
		return
	}

	switch item.Action {
	case "archive":
		err = qoderruntime.ArchiveRemoteSession(ctx, cfg.baseURL, cfg.token, item.SessionID)
	case "delete":
		err = qoderruntime.DeleteRemoteSession(ctx, cfg.baseURL, cfg.token, item.SessionID)
	default:
		h.failQoderCleanup(ctx, item, "invalid_action")
		return
	}
	if err != nil {
		h.handleQoderCleanupRemoteError(ctx, item, err)
		return
	}
	h.completeQoderCleanup(ctx, item)
}

func (h *Handler) handleQoderCleanupRemoteError(ctx context.Context, item db.ClaimQoderSessionCleanupRow, err error) {
	status, ok := qoderruntime.RemoteErrorStatus(err)
	switch {
	case ok && status == 404:
		// The session is already gone; retrying can never succeed.
		h.completeQoderCleanup(ctx, item)
	case ok && (status == 401 || status == 403):
		h.failQoderCleanup(ctx, item, "needs_reauth")
	case ok && status == 429:
		h.retryQoderCleanup(ctx, item, "rate_limited")
	case ok && status >= 500:
		h.retryQoderCleanup(ctx, item, fmt.Sprintf("http_%d", status))
	case ok:
		h.failQoderCleanup(ctx, item, fmt.Sprintf("http_%d", status))
	default:
		h.retryQoderCleanup(ctx, item, "transport")
	}
}

func (h *Handler) completeQoderCleanup(ctx context.Context, item db.ClaimQoderSessionCleanupRow) {
	if err := h.Queries.CompleteQoderSessionCleanup(ctx, item.ID); err != nil {
		slog.WarnContext(ctx, "cannot record Qoder session cleanup", "workspace_id", uuidToString(item.WorkspaceID), "error", err)
	}
}

func (h *Handler) failQoderCleanup(ctx context.Context, item db.ClaimQoderSessionCleanupRow, code string) {
	if err := h.Queries.FailQoderSessionCleanup(ctx, db.FailQoderSessionCleanupParams{ID: item.ID, LastErrorCode: code}); err != nil {
		slog.WarnContext(ctx, "cannot record Qoder session cleanup failure", "workspace_id", uuidToString(item.WorkspaceID), "error", err)
		return
	}
	slog.WarnContext(ctx, "Qoder session cleanup failed", "workspace_id", uuidToString(item.WorkspaceID), "session_id", item.SessionID, "code", code)
}

func (h *Handler) skipQoderCleanup(ctx context.Context, item db.ClaimQoderSessionCleanupRow, code string) {
	if err := h.Queries.SkipQoderSessionCleanup(ctx, db.SkipQoderSessionCleanupParams{ID: item.ID, LastErrorCode: code}); err != nil {
		slog.WarnContext(ctx, "cannot record skipped Qoder session cleanup", "workspace_id", uuidToString(item.WorkspaceID), "error", err)
	}
}

func (h *Handler) retryQoderCleanup(ctx context.Context, item db.ClaimQoderSessionCleanupRow, code string) {
	if item.Attempts >= qoderCleanupMaxAttempts {
		h.failQoderCleanup(ctx, item, "retry_exhausted")
		return
	}
	next := pgtype.Timestamptz{Time: time.Now().Add(qoderCleanupRetryDelay(item.Attempts)), Valid: true}
	if err := h.Queries.RetryQoderSessionCleanup(ctx, db.RetryQoderSessionCleanupParams{
		ID:            item.ID,
		NextAttemptAt: next,
		LastErrorCode: code,
	}); err != nil {
		slog.WarnContext(ctx, "cannot record Qoder session cleanup retry", "workspace_id", uuidToString(item.WorkspaceID), "error", err)
	}
}

// qoderCleanupRetryDelay backs off 30s, 1m, 2m ... up to 6h. Attempts is
// already one-based when the row is claimed.
func qoderCleanupRetryDelay(attempts int32) time.Duration {
	shift := attempts - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	delay := 30 * time.Second << shift
	if delay > 6*time.Hour {
		delay = 6 * time.Hour
	}
	return delay
}
