package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

// newLayoutEnabled reports whether the workspace opens in the new layout for
// this user. workspaceID may be empty (legacy onboarding calls send none).
func (h *Handler) newLayoutEnabled(ctx context.Context, workspaceID, userID string) bool {
	return featureflags.MulticaV1Enabled(featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}), h.FeatureFlags)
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
	writeJSON(w, http.StatusOK, h.userToResponse(r.Context(), user))
}
