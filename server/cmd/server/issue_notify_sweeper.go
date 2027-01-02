package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	issueNotifySweepBatch   = 100
	issueNotifySweepMaxRows = 1000
)

// postOverdueReplies finishes the final replies of completed runs that were left
// halfway: writing the comment failed, or the server stopped before or right
// after it. The request then settles on that reply, never on the draft before it
// (MUL-12028). It runs ahead of sweepPendingIssueNotifications in the same job.
func postOverdueReplies(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, tasks *service.TaskService) error {
	// Leave the rest of this one-minute job for regular reports. The
	// backoff outlasts this budget, so no draft is tried twice in a pass.
	drafts, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	for range issueNotifySweepBatch {
		draft, err := queries.ClaimUnreservedTaskCommentDraft(drafts)
		if errors.Is(err, pgx.ErrNoRows) || drafts.Err() != nil {
			break
		}
		if err != nil {
			return err
		}
		attempt, stop := context.WithTimeout(drafts, 5*time.Second)
		err = tasks.RetryTaskCommentDraft(attempt, draft)
		stop()
		if err != nil {
			slog.Warn("issue notify sweep: retry unreserved reply failed",
				"issue_id", util.UUIDToString(draft.IssueID), "task_id", util.UUIDToString(draft.TaskID), "error", err)
		}
	}
	overdue, err := queries.ListOverdueReplies(ctx, issueNotifySweepMaxRows)
	if err != nil {
		return err
	}
	for _, owed := range overdue {
		if ctx.Err() != nil {
			return nil
		}
		if err := postOverdueReply(ctx, pool, queries, tasks, owed); err != nil {
			slog.Warn("issue notify sweep: post overdue reply failed",
				"issue_id", util.UUIDToString(owed.IssueID), "task_id", util.UUIDToString(owed.OwedByTaskID), "error", err)
		}
	}
	return nil
}

// postOverdueReply finishes one of them. owed is as old as the sweep's list: the
// server that owes the reply may be going on by now. So each step decides on what
// is there, and does nothing that has been done.
func postOverdueReply(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, tasks *service.TaskService, owed db.IssuePendingReport) error {
	reply, err := queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{WorkspaceID: owed.WorkspaceID, ID: owed.CommentID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && !reply.DeletedAt.Valid {
		return announceOverdueReply(ctx, pool, queries, tasks, reply)
	}
	if err == nil || owed.ReplyPosted {
		// Somebody deleted it, or the issue with it.
		return queries.DeletePendingReport(ctx, db.DeletePendingReportParams{WorkspaceID: owed.WorkspaceID, IssueID: owed.IssueID, CommentID: owed.CommentID})
	}
	if handled, err := tasks.RetryPendingIssueReply(ctx, owed); handled || err != nil {
		return err
	}
	// A server from before issue_pending_report posts the reply under an id of
	// its own.
	comment, err := queries.LatestLiveAgentCommentForTask(ctx, db.LatestLiveAgentCommentForTaskParams{
		IssueID: owed.IssueID, WorkspaceID: owed.WorkspaceID, TaskID: owed.OwedByTaskID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return tasks.RetryFinalReply(ctx, owed)
	}
	if err != nil {
		return err
	}
	return service.WithIssueNotifyLock(ctx, pool, queries, owed.IssueID, func(q *db.Queries) error {
		if _, err := q.LockIssueForReports(ctx, owed.IssueID); err != nil {
			return err
		}
		dropped, err := q.DropUnpostedReply(ctx, db.DropUnpostedReplyParams{IssueID: owed.IssueID, CommentID: owed.CommentID})
		if err != nil || dropped == 0 {
			return err
		}
		return recordReport(ctx, q, comment, canBeReport(parseMentions(comment.Content), isAgentQuestionPayload(comment.Question)))
	})
}

// announceOverdueReply goes on where the server that wrote a final reply
// stopped: it starts the agents the reply mentions and notifies people.
func announceOverdueReply(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, tasks *service.TaskService, reply db.Comment) error {
	issue, err := queries.GetIssue(ctx, reply.IssueID)
	if err != nil {
		return err
	}
	tasks.StartFinalReplyMentions(ctx, issue, reply)
	workspaceID, issueID, authorID := util.UUIDToString(issue.WorkspaceID), util.UUIDToString(issue.ID), util.UUIDToString(reply.AuthorID)
	mentions := parseMentions(reply.Content)
	trackReport(ctx, pool, queries, tasks.Bus, commentNotice{
		event:   events.Event{Type: protocol.EventCommentCreated, WorkspaceID: workspaceID, ActorType: "agent", ActorID: authorID},
		issueID: issueID, issueTitle: issue.Title, issueStatus: issue.Status,
		commentID: util.UUIDToString(reply.ID), content: reply.Content, mentions: mentions,
		sourceTaskID: util.UUIDToString(reply.SourceTaskID), reserved: true,
	})
	subscribeCommentMentionedMembers(tasks.Bus, queries, workspaceID, issueID, authorID, mentions)
	return nil
}

// sweepPendingIssueNotifications settles reports whose request finished without
// a completion event reaching this process: a runtime went offline while a run
// was queued, a server restarted, or settling on completion failed (MUL-10815,
// MUL-11687). A request that still runs is left alone; stalled runs are owned by
// runtime liveness and run timeouts. The keyset scan position is kept in
// issue_notify_sweep_state, so a long backlog of busy issues never starves
// newer finished ones across ticks or replicas. It runs as the
// issue_notify_sweep scheduler job (MUL-10967).
func sweepPendingIssueNotifications(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, reads *dbreader.Selector, bus *events.Bus) (int, error) {
	settledCount := 0
	scanned := 0
	settle := func(issueID, workspaceID pgtype.UUID) {
		result, err := settleReports(ctx, pool, queries, bus, util.UUIDToString(workspaceID), issueID, pgtype.UUID{})
		if err != nil {
			slog.Warn("issue notify sweep: settle issue failed",
				"issue_id", util.UUIDToString(issueID), "error", err)
		}
		settledCount += result.delivered
	}

	// settleReports first adopts what a server from before issue_pending_report
	// left on the cursor, so each issue shows up here once.
	legacy, err := queries.ListPendingIssueNotifyCursors(ctx, issueNotifySweepMaxRows)
	if err != nil {
		return 0, err
	}
	for _, row := range legacy {
		if ctx.Err() != nil {
			return settledCount, nil
		}
		settle(row.IssueID, row.WorkspaceID)
	}

	var afterWaitingSince pgtype.Timestamptz
	var afterIssueID pgtype.UUID
	hadSavedCursor := false
	wrapped := false

	if state, err := queries.GetIssueNotifySweepState(ctx); err == nil {
		afterWaitingSince = state.AfterPendingSince
		afterIssueID = state.AfterIssueID
		hadSavedCursor = afterWaitingSince.Valid && afterIssueID.Valid
	} else if !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("issue notify sweep: load sweep cursor failed; starting from beginning", "error", err)
	}

	reachedEnd := false
	for scanned < issueNotifySweepMaxRows && ctx.Err() == nil {
		limit := issueNotifySweepBatch
		if remaining := issueNotifySweepMaxRows - scanned; remaining < limit {
			limit = remaining
		}
		rows, err := queries.ListIssuesWithPendingReports(ctx, db.ListIssuesWithPendingReportsParams{
			AfterWaitingSince: afterWaitingSince,
			AfterIssueID:      afterIssueID,
			RowLimit:          int32(limit),
		})
		if err != nil {
			return settledCount, err
		}
		if len(rows) == 0 {
			// If the saved bookmark sat past the current tail, wrap once in
			// this pass so we do not waste a tick scanning zero rows.
			if scanned == 0 && hadSavedCursor && !wrapped {
				afterWaitingSince = pgtype.Timestamptz{}
				afterIssueID = pgtype.UUID{}
				wrapped = true
				continue
			}
			reachedEnd = true
			break
		}
		for _, row := range rows {
			if scanned >= issueNotifySweepMaxRows || ctx.Err() != nil {
				break
			}
			scanned++
			afterWaitingSince = row.WaitingSince
			afterIssueID = row.IssueID

			if anyReportSettled(ctx, pool, reads, row.IssueID) {
				settle(row.IssueID, row.WorkspaceID)
			}
		}
		if len(rows) < limit {
			reachedEnd = true
			break
		}
	}

	if ctx.Err() == nil {
		var nextWaitingSince pgtype.Timestamptz
		var nextIssueID pgtype.UUID
		if !reachedEnd && scanned >= issueNotifySweepMaxRows {
			nextWaitingSince = afterWaitingSince
			nextIssueID = afterIssueID
		}
		if hadSavedCursor || nextWaitingSince.Valid {
			if err := queries.SaveIssueNotifySweepState(ctx, db.SaveIssueNotifySweepStateParams{
				AfterPendingSince: nextWaitingSince,
				AfterIssueID:      nextIssueID,
			}); err != nil {
				slog.Warn("issue notify sweep: save sweep cursor failed", "error", err)
			}
		}
	}

	return settledCount, nil
}

// anyReportSettled lets the replica screen out the issues whose requests are all
// still running. settleReports checks again on primary, because a lagging
// replica can miss a run queued moments ago. A failed check waits for the next
// sweep.
func anyReportSettled(ctx context.Context, primary *pgxpool.Pool, reads *dbreader.Selector, issueID pgtype.UUID) bool {
	settled, err := dbreader.ReadTx(ctx, reads, dbreader.BusinessIssueNotifySweep, dbreader.EventualConsistency, primary,
		func(ctx context.Context, starter dbreader.TxStarter) (bool, error) {
			return service.AnyReportSettled(ctx, starter, issueID)
		})
	if err != nil {
		slog.Warn("issue notify sweep: progress check failed; retrying next sweep",
			"issue_id", util.UUIDToString(issueID), "error", err)
	}
	return err == nil && settled
}
