package handler

import (
	"bytes"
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
	if err := h.dispatchFinalReply(ctx, issue, comment, comment.ActorSource.String == service.RecoveredReplySource); err != nil {
		slog.Error("synthesized comment dispatch failed",
			"issue_id", uuidToString(issue.ID),
			"comment_id", uuidToString(comment.ID),
			"parent_id", uuidToString(comment.ParentID),
			"error", err)
	}
}

func (h *Handler) dispatchFinalReply(ctx context.Context, issue db.Issue, comment db.Comment, tracked bool) error {
	if !tracked && isNoteComment(comment.Content) {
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
	if tracked {
		_, _, err := h.dispatchTaskComment(ctx, issue, comment, parentComment)
		return err
	}
	// As for a posted agent comment, the human at the top of the trigger chain
	// authorizes the mentions. A chain with no human stays empty (MUL-3963).
	originatorUserID := uuidToString(h.TaskService.ResolveOriginatorFromTriggerComment(ctx, issue.WorkspaceID, comment.ID))
	h.triggerTasksForComment(ctx, issue, comment, parentComment, "agent", uuidToString(comment.AuthorID), originatorUserID, comment.SuppressedAgentIds, commentSteerRequest{})
	return nil
}

// finishPendingIssueReply retries the handoff for the exact receipt. A
// missing row means this revision has been admitted already or withdrawn.
func (h *Handler) finishPendingIssueReply(ctx context.Context, workspaceID pgtype.UUID, task db.AgentTaskQueue, parent pgtype.UUID, reply protocol.PendingIssueReply, saved func(context.Context, db.Comment)) (bool, error) {
	receipt, err := h.Queries.GetCommentIdempotencyReceipt(ctx, db.GetCommentIdempotencyReceiptParams{
		WorkspaceID: workspaceID, ActorType: "agent", ActorID: task.AgentID, IdempotencyKey: reply.IdempotencyKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// A stale completion cannot confirm a key it never reserved.
		return service.HasSquadLeaderNoActionEvaluationForTask(ctx, h.Queries, task)
	}
	if err != nil {
		return false, err
	}
	// The original target survives even if the comment has been removed.
	if receipt.IssueID != task.IssueID || !bytes.Equal(receipt.RequestFingerprint, service.CommentTargetFingerprint(task.IssueID, parent, "comment")) {
		return false, nil
	}
	comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: receipt.CommentID, WorkspaceID: workspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the private reservation still owns this key or the
		// comment has been deleted. Both are final for the daemon.
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if comment.SourceTaskID != task.ID || comment.IssueID != task.IssueID ||
		comment.ParentID != parent || comment.AuthorType != "agent" || comment.AuthorID != task.AgentID ||
		comment.Type != "comment" {
		return false, nil
	}
	if comment.DeletedAt.Valid {
		return true, nil
	}
	if saved != nil && comment.ActorSource.String == service.RecoveredReplySource && comment.Content == reply.Content {
		saved(ctx, comment)
	}
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: workspaceID})
	if err != nil {
		return false, err
	}
	return true, h.dispatchFinalReply(ctx, issue, comment, true)
}

// Both writers commit a handoff marker with the comment. Every dispatch,
// including the immediate one, reads the run again after that commit.
func (h *Handler) dispatchTaskComment(ctx context.Context, issue db.Issue, comment db.Comment, parent *db.Comment) ([]CommentTriggerOutcome, bool, error) {
	row, err := h.Queries.GetTaskCommentHandoff(ctx, db.GetTaskCommentHandoffParams{
		WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, CommentID: comment.ID,
		TaskID: comment.SourceTaskID, AgentID: comment.AuthorID, Content: comment.Content,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var outcomes []CommentTriggerOutcome
	var unrouted bool
	allowed := row.Status == "running" || (row.Status == "completed" && row.Confirmed)
	if allowed && !comment.DeletedAt.Valid && comment.Revision >= row.Revision && row.InputMatches {
		source := commentDeliverySource{
			Comment: comment, ActorType: "agent", ActorID: uuidToString(comment.AuthorID),
			OriginatorUserID: uuidToString(row.OriginatorUserID),
			PostRevision:     pgtype.Int8{Int64: row.Revision, Valid: true},
		}
		outcomes, unrouted, err = h.dispatchComment(ctx, issue, source, parent, comment.SuppressedAgentIds, commentSteerRequest{})
		if err != nil {
			return outcomes, unrouted, err
		}
	}
	return outcomes, unrouted, h.finishTaskCommentHandoff(ctx, issue.WorkspaceID, comment.ID, row.Revision)
}

func (h *Handler) finishTaskCommentHandoff(ctx context.Context, workspaceID, commentID pgtype.UUID, revision int64) error {
	return h.Queries.FinishTaskCommentHandoff(ctx, db.FinishTaskCommentHandoffParams{
		WorkspaceID: workspaceID, CommentID: commentID, Revision: revision,
	})
}

func (h *Handler) retryTaskCommentHandoff(ctx context.Context, item db.ClaimTaskCommentHandoffRow) error {
	comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
		WorkspaceID: item.WorkspaceID, ID: item.CommentID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (comment.DeletedAt.Valid || comment.IssueID != item.IssueID)) {
		return h.finishTaskCommentHandoff(ctx, item.WorkspaceID, item.CommentID, item.Revision)
	}
	if err != nil {
		return err
	}
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
		WorkspaceID: item.WorkspaceID, ID: item.IssueID,
	})
	if err != nil {
		return err
	}
	return h.dispatchFinalReply(ctx, issue, comment, true)
}
