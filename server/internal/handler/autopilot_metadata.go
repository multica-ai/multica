package handler

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Autopilot metadata follows the issue metadata contract (issue_metadata.go):
// same key format, limits, primitive values and single-key writes. It only
// describes an autopilot, so a write neither changes how the autopilot runs nor
// publishes a new rule version.

func (h *Handler) ListAutopilotMetadata(w http.ResponseWriter, r *http.Request) {
	autopilot, ok := h.loadAutopilotInWorkspace(w, r, chi.URLParam(r, "id"), h.resolveWorkspaceID(r))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"metadata": parseIssueMetadata(autopilot.Metadata)})
}

func (h *Handler) SetAutopilotMetadataKey(w http.ResponseWriter, r *http.Request) {
	key, value, ok := decodeMetadataSet(w, r)
	if !ok {
		return
	}
	h.mutateAutopilotMetadata(w, r, func(ap db.Autopilot) (db.Autopilot, bool, error) {
		if !requireMetadataCapacity(w, ap.Metadata, key) {
			return db.Autopilot{}, false, nil
		}
		updated, err := h.Queries.SetAutopilotMetadataKey(r.Context(), db.SetAutopilotMetadataKeyParams{
			ID: ap.ID, WorkspaceID: ap.WorkspaceID, Key: key, Value: value,
		})
		return updated, true, err
	})
}

func (h *Handler) DeleteAutopilotMetadataKey(w http.ResponseWriter, r *http.Request) {
	key, ok := metadataKeyFromURL(w, r)
	if !ok {
		return
	}
	h.mutateAutopilotMetadata(w, r, func(ap db.Autopilot) (db.Autopilot, bool, error) {
		updated, err := h.Queries.DeleteAutopilotMetadataKey(r.Context(), db.DeleteAutopilotMetadataKeyParams{
			ID: ap.ID, WorkspaceID: ap.WorkspaceID, Key: key,
		})
		return updated, true, err
	})
}

// mutateAutopilotMetadata authorizes the caller, applies write, then broadcasts
// and returns the result. write reports false when it already responded.
func (h *Handler) mutateAutopilotMetadata(
	w http.ResponseWriter,
	r *http.Request,
	write func(db.Autopilot) (db.Autopilot, bool, error),
) {
	workspaceID := h.resolveWorkspaceID(r)
	autopilot, ok := h.loadAutopilotInWorkspace(w, r, chi.URLParam(r, "id"), workspaceID)
	if !ok {
		return
	}
	actor, ok := h.requireAutopilotWrite(w, r, autopilot, workspaceID)
	if !ok {
		return
	}
	updated, proceed, err := write(autopilot)
	if !proceed {
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			writeError(w, http.StatusNotFound, "autopilot not found")
		case isCheckViolation(err):
			writeError(w, http.StatusBadRequest, "metadata exceeds the 8KB size limit")
		default:
			slog.Warn("autopilot metadata write failed", append(logger.RequestAttrs(r), "error", err, "autopilot_id", uuidToString(autopilot.ID))...)
			writeError(w, http.StatusInternalServerError, "failed to update autopilot metadata")
		}
		return
	}
	// Clients refetch on this event, so the payload only identifies the row.
	h.publish(protocol.EventAutopilotUpdated, workspaceID, "member", uuidToString(actor.UserID), map[string]any{
		"autopilot_id": uuidToString(updated.ID),
	})
	writeJSON(w, http.StatusOK, map[string]any{"metadata": parseIssueMetadata(updated.Metadata)})
}
