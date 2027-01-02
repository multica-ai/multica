package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/featureflags"
)

// Only the original trial offers the tour, and only while its anchors
// are present. A layout-only rollout must not consume the user's tour.
func (h *Handler) layoutTourEnabled(ctx context.Context, workspaceID, userID string) bool {
	flags := h.evaluateWorkspaceFeatureFlags(ctx, workspaceID, userID)
	layout, configured := flags[featureflags.NewLayout]
	return flags[featureflags.MulticaV1] && (!configured || layout)
}

// MarkLayoutTourSeen records that the user has seen the tour of the new
// layout, so it never starts by itself again on any device. Idempotent: the
// first timestamp is kept.
func (h *Handler) MarkLayoutTourSeen(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, err := h.Queries.MarkLayoutTourSeen(r.Context(), parseUUID(userID))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update layout tour state")
		return
	}
	writeJSON(w, http.StatusOK, h.userToResponse(user))
}
