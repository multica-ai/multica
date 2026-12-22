package handler

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// PinComment pins a comment to its issue. Any comment (root or reply) may be
// pinned; re-pinning is a no-op that keeps the original pinner.
func (h *Handler) PinComment(w http.ResponseWriter, r *http.Request) {
	comment, workspaceID, actorType, actorID, ok := h.loadCommentForActor(w, r)
	if !ok {
		return
	}
	wasPinned := comment.PinnedAt.Valid

	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid actor id")
		return
	}

	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.Comment, error) {
		return q.PinComment(r.Context(), db.PinCommentParams{
			ID:           comment.ID,
			PinnedByType: pgtype.Text{String: actorType, Valid: true},
			PinnedByID:   actorUUID,
		})
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// The comment was deleted after it was loaded.
		writeError(w, http.StatusNotFound, "comment not found")
		return
	case err != nil:
		slog.Warn("pin comment failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(comment.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to pin comment")
		return
	}

	resp := h.commentResponseWithExtras(r, updated)
	if !wasPinned {
		slog.Info("comment pinned", append(logger.RequestAttrs(r), "comment_id", resp.ID)...)
		h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{"comment": resp})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) UnpinComment(w http.ResponseWriter, r *http.Request) {
	comment, workspaceID, actorType, actorID, ok := h.loadCommentForActor(w, r)
	if !ok {
		return
	}
	wasPinned := comment.PinnedAt.Valid

	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.Comment, error) {
		return q.UnpinComment(r.Context(), comment.ID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if err != nil {
		slog.Warn("unpin comment failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(comment.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to unpin comment")
		return
	}

	resp := h.commentResponseWithExtras(r, updated)
	if wasPinned {
		slog.Info("comment unpinned", append(logger.RequestAttrs(r), "comment_id", resp.ID)...)
		h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, map[string]any{"comment": resp})
	}
	writeJSON(w, http.StatusOK, resp)
}

// ListPinnedComments returns an issue's pinned comments in thread order, for
// readers that do not load the timeline. Older CLIs call it after every
// `multica issue get`; newer ones read them from GetIssue with
// ?include=pinned_comments and only fall back here.
func (h *Handler) ListPinnedComments(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	resp, err := h.pinnedCommentResponses(r, issue)
	if err != nil {
		slog.Warn("list pinned comments failed", append(logger.RequestAttrs(r), "error", err, "issue_id", uuidToString(issue.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to list pinned comments")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// pinnedCommentResponses lists an already-authorized issue's pinned comments
// in thread order. The result is never nil, so an issue without pins
// serializes as [].
func (h *Handler) pinnedCommentResponses(r *http.Request, issue db.Issue) ([]CommentResponse, error) {
	rows, err := h.Queries.ListPinnedCommentsForIssue(r.Context(), db.ListPinnedCommentsForIssueParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, len(rows))
	for i, c := range rows {
		ids[i] = c.ID
	}
	reactions := h.groupReactions(r, ids)
	attachments := h.groupAttachments(r, ids)
	resp := make([]CommentResponse, len(rows))
	for i, c := range rows {
		cid := uuidToString(c.ID)
		resp[i] = commentToResponse(c, reactions[cid], attachments[cid])
	}
	if len(rows) > 0 {
		h.decorateCommentReplyActions(r, uuidToString(rows[0].WorkspaceID), resp)
	}
	return resp, nil
}

func (h *Handler) commentResponseWithExtras(r *http.Request, c db.Comment) CommentResponse {
	cid := uuidToString(c.ID)
	reactions := h.groupReactions(r, []pgtype.UUID{c.ID})
	attachments := h.groupAttachments(r, []pgtype.UUID{c.ID})
	resp := commentToResponse(c, reactions[cid], attachments[cid])
	h.decorateCommentReplyAction(r, uuidToString(c.WorkspaceID), &resp)
	return resp
}
