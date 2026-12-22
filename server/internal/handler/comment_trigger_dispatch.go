package handler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// DispatchSynthesizedCommentTriggers runs the comment trigger pipeline for a
// comment TaskService wrote from a run's final output. No request carried that
// comment, so without this an @mention in it would be saved but wake nobody.
//
// Only an explicit @agent / @squad mention starts anything: a plain final
// output must not wake the squad leader. A comment that has one is routed
// exactly like the same comment posted by the agent, including self-mention
// suppression and the fallback for refused mentions. That also means A and B
// mentioning each other in their final outputs is no more bounded here than it
// is for posted comments.
func (h *Handler) DispatchSynthesizedCommentTriggers(ctx context.Context, issue db.Issue, comment db.Comment) {
	if isNoteComment(comment.Content) || !hasAgentOrSquadMention(util.ParseMentions(comment.Content)) {
		return
	}
	var parentComment *db.Comment
	if comment.ParentID.Valid {
		parent, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          comment.ParentID,
			WorkspaceID: issue.WorkspaceID,
		})
		switch {
		case err == nil:
			parentComment = &parent
		case !errors.Is(err, pgx.ErrNoRows):
			// The parent decides whether refused mentions fall back to a guest
			// squad's leader. Routing without it could wake the assigned
			// squad's leader instead, so start nobody.
			slog.Error("synthesized comment trigger: load parent comment failed",
				"issue_id", uuidToString(issue.ID),
				"comment_id", uuidToString(comment.ID),
				"parent_id", uuidToString(comment.ParentID),
				"error", err)
			return
		}
	}
	// As for a posted agent comment, the human at the top of the trigger chain
	// authorizes the mentions. A chain with no human stays empty (MUL-3963).
	originatorUserID := uuidToString(h.TaskService.ResolveOriginatorFromTriggerComment(ctx, issue.WorkspaceID, comment.ID))
	h.triggerTasksForComment(ctx, issue, comment, parentComment, "agent", uuidToString(comment.AuthorID), originatorUserID, nil, commentSteerRequest{})
}
