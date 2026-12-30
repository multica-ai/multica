package handler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Bound the work owed after a comment or completion commits, even when the
// task CLI or its daemon has already given up waiting for the response.
const taskReplyDispatchTimeout = 2 * time.Minute

// DispatchSynthesizedCommentTriggers runs the comment trigger pipeline for a
// comment TaskService wrote from a run's final output. No request carried that
// comment, so without this an @mention in it would be saved but wake nobody.
//
// A plain final output must not wake the squad leader. An explicit CLI
// reply recovered at completion still owes its usual squad handoff. Route it
// and explicit @agent / @squad mentions as posted comments, with self-mention
// suppression and the fallback for refused mentions. That also means A and B
// mentioning each other in their final outputs is no more bounded here than it
// is for posted comments.
func (h *Handler) DispatchSynthesizedCommentTriggers(ctx context.Context, issue db.Issue, comment db.Comment) {
	if comment.ActorSource.String == service.RecoveredReplySource {
		// The comment already committed. Losing the daemon's /complete
		// connection must not interrupt the handoff before notification.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), taskReplyDispatchTimeout)
		defer cancel()
	} else if !hasAgentOrSquadMention(util.ParseMentions(comment.Content)) {
		return
	}
	if err := h.dispatchFinalReply(ctx, issue, comment); err != nil {
		slog.Error("synthesized comment trigger: load parent comment failed",
			"issue_id", uuidToString(issue.ID),
			"comment_id", uuidToString(comment.ID),
			"parent_id", uuidToString(comment.ParentID),
			"error", err)
	}
}

func (h *Handler) dispatchFinalReply(ctx context.Context, issue db.Issue, comment db.Comment) error {
	if isNoteComment(comment.Content) {
		return nil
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
			return err
		}
	}
	// As for a posted agent comment, the human at the top of the trigger chain
	// authorizes the mentions. A chain with no human stays empty (MUL-3963).
	originatorUserID := uuidToString(h.TaskService.ResolveOriginatorFromTriggerComment(ctx, issue.WorkspaceID, comment.ID))
	h.triggerTasksForComment(ctx, issue, comment, parentComment, "agent", uuidToString(comment.AuthorID), originatorUserID, comment.SuppressedAgentIds, commentSteerRequest{})
	return nil
}

// finishPendingIssueReply distinguishes the two possible owners of the key.
// The server can stop between committing a POST and dispatching it. Resume
// the handoff only for an unchanged comment from this run. A delivery
// obligation or even a cancelled run counts as taken up. Concurrent
// dispatches share the comment revision's lease.
func (h *Handler) finishPendingIssueReply(ctx context.Context, workspaceID pgtype.UUID, task db.AgentTaskQueue, reply protocol.PendingIssueReply, saved func(context.Context, db.Comment)) error {
	receipt, err := h.Queries.GetCommentIdempotencyReceipt(ctx, db.GetCommentIdempotencyReceiptParams{
		WorkspaceID: workspaceID, ActorType: "agent", ActorID: task.AgentID, IdempotencyKey: reply.IdempotencyKey,
	})
	if err != nil || receipt.IssueID != task.IssueID {
		return err
	}
	recovered := receipt.CommentID == service.FinalReplyID(task.ID)
	if recovered && saved == nil {
		return nil
	}
	comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: receipt.CommentID, WorkspaceID: workspaceID})
	if err != nil {
		return err
	}
	if comment.DeletedAt.Valid || comment.SourceTaskID != task.ID || comment.IssueID != task.IssueID ||
		comment.ParentID != task.TriggerCommentID || comment.AuthorType != "agent" || comment.AuthorID != task.AgentID ||
		comment.Type != "comment" || comment.Content != reply.Content {
		return nil
	}
	if recovered {
		// The original POST has its own scanner callback.
		saved(ctx, comment)
		return nil
	}
	taken, err := h.Queries.IsCommentTakenUp(ctx, db.IsCommentTakenUpParams{IssueID: task.IssueID, CommentID: comment.ID})
	if err != nil || taken {
		return err
	}
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: workspaceID})
	if err != nil {
		return err
	}
	return h.dispatchFinalReply(ctx, issue, comment)
}
