package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Frequency rules for the "Star us on GitHub" prompt. The client mirrors them
// to avoid pointless claims; these are the authority.
const (
	starPromptMaxShowings = 3
	starPromptCooldown    = 7 * 24 * time.Hour
)

// ClaimStarPromptShowing grants the caller one showing of the star prompt.
// The client asks before showing, so 409 means "do not show" and covers a
// second tab or device that reacted to the same moment.
func (h *Handler) ClaimStarPromptShowing(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	now := time.Now()
	user, err := h.Queries.ClaimStarPromptShowing(r.Context(), db.ClaimStarPromptShowingParams{
		ID:          parseUUID(userID),
		MaxShowings: starPromptMaxShowings,
		ShownBefore: pgtype.Timestamptz{Time: now.Add(-starPromptCooldown), Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "star prompt is not due")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to claim star prompt")
		return
	}
	writeJSON(w, http.StatusOK, h.userToResponse(r.Context(), user))
}

// MarkStarPromptStarred records a confirmed GitHub star, retiring the prompt
// permanently across sessions and devices.
func (h *Handler) MarkStarPromptStarred(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, err := h.Queries.MarkStarPromptStarred(r.Context(), parseUUID(userID))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update star prompt")
		return
	}
	writeJSON(w, http.StatusOK, h.userToResponse(r.Context(), user))
}

// DismissStarPrompt permanently retires the prompt when the user explicitly
// asks not to be reminded again, without marking star_prompt_starred_at.
func (h *Handler) DismissStarPrompt(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, err := h.Queries.DismissStarPrompt(r.Context(), db.DismissStarPromptParams{
		ID:          parseUUID(userID),
		MaxShowings: starPromptMaxShowings,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to dismiss star prompt")
		return
	}
	writeJSON(w, http.StatusOK, h.userToResponse(r.Context(), user))
}
