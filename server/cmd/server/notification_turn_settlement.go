package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// turnSilenceMaxAge bounds how long an unsettled agent comment may wait for
// other tasks or wakeups on the same issue before the sweeper force-settles it
// (MUL-10815).
const turnSilenceMaxAge = 60 * time.Minute

func hasHumanMention(mentions []mention) bool {
	for _, m := range mentions {
		if m.Type == "member" || m.Type == "all" {
			return true
		}
	}
	return false
}

func isSquadResult(details []byte) bool {
	if len(details) == 0 {
		return false
	}
	var d map[string]any
	if err := json.Unmarshal(details, &d); err != nil {
		return false
	}
	return d[inbox.SquadResultDetail] == "true"
}

func withIssueNotifyLock(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, issueID pgtype.UUID, fn func(q *db.Queries) error) error {
	if pool == nil {
		return fn(queries)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := queries.WithTx(tx)
	if err := qtx.LockIssueNotifyCursor(ctx, issueID); err != nil {
		return err
	}
	if err := fn(qtx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// issueHasActiveWork runs IssueHasActiveWork in its own transaction with a
// forced generic plan (MUL-11205). Planning this statement costs far more than
// executing it: it references agent_task_queue and issue several times, and
// the planner checks each of their many partial indexes. Under the default
// plan_cache_mode = auto, PostgreSQL plans it again on every call for as long
// as the generic plan's estimated cost stays above the custom plans', which
// depends on the data distribution. The generic plan uses the same issue_id
// and primary-key index scans, so forcing it lets each pooled connection plan
// the prepared statement once and reuse that plan. SET LOCAL ends with the
// transaction and does not leak to other queries on the connection.
//
// A cached plan lasts only until a table it reads is analyzed or vacuumed, so
// IssueHasActiveWork leaves out the frequently vacuumed agent_runtime and
// returns the runtimes whose status still decides the answer; a cheap
// primary-key lookup checks them (MUL-11289). REPEATABLE READ gives both
// statements one snapshot, so the answer matches a single combined query.
func issueHasActiveWork(ctx context.Context, starter dbreader.TxStarter, params db.IssueHasActiveWorkParams) (bool, error) {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY; SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		return false, err
	}
	q := db.New(tx)
	work, err := q.IssueHasActiveWork(ctx, params)
	if err != nil {
		return false, err
	}
	active := work.DefinitelyActive
	if !active && len(work.PendingRuntimeIds) > 0 {
		if active, err = q.AnyAgentRuntimeOnline(ctx, work.PendingRuntimeIds); err != nil {
			return false, err
		}
	}
	return active, tx.Commit(ctx)
}

func recordPendingAgentComment(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, workspaceID, issueID, commentID string) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	commentUUID, err := util.ParseUUID(commentID)
	if err != nil {
		return
	}
	if err := withIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error {
		return q.RecordPendingAgentComment(ctx, db.RecordPendingAgentCommentParams{
			IssueID:     issueUUID,
			WorkspaceID: wsUUID,
			CommentID:   commentUUID,
		})
	}); err != nil {
		slog.Warn("turn settlement: record pending agent comment failed",
			"issue_id", issueID, "comment_id", commentID, "error", err)
	}
}

func markIssueCommentSettled(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, workspaceID, issueID, commentID string) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	commentUUID, err := util.ParseUUID(commentID)
	if err != nil {
		return
	}
	if err := withIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error {
		return q.MarkIssueCommentSettled(ctx, db.MarkIssueCommentSettledParams{
			IssueID:     issueUUID,
			WorkspaceID: wsUUID,
			CommentID:   commentUUID,
		})
	}); err != nil {
		slog.Warn("turn settlement: mark comment settled failed",
			"issue_id", issueID, "comment_id", commentID, "error", err)
	}
}

// settleCompletedTask runs on task:completed. Under the Turn-Boundary model
// (MUL-10815), agent comments authored inside a task (without @member/@all)
// stay silent while the issue still has autonomous work in flight (another
// active task on an online runtime, or an active continuation wakeup). Once
// the last in-flight work finishes, this settles the turn once, delivers the
// final deliverable comment to quiet-mode subscribers, and marks the issue
// unread. One active-work check serves both (MUL-10967).
func settleCompletedTask(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus, e events.Event) {
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	issueID, _ := payload["issue_id"].(string)
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	taskID, _ := payload["task_id"].(string)
	taskUUID := optionalUUID(taskID)

	var completedTask *db.AgentTaskQueue
	if taskUUID.Valid {
		if t, lookupErr := queries.GetAgentTask(ctx, taskUUID); lookupErr == nil {
			completedTask = &t
		}
	}
	if completedTask != nil && service.HasWakeupCheckin(*completedTask) {
		return
	}

	// Primary, not the replica: the handoff task or wakeup a finishing agent
	// created just before it exited must count as active work here.
	active, err := issueHasActiveWork(ctx, pool, db.IssueHasActiveWorkParams{
		IssueID:       issueUUID,
		ExcludeTaskID: taskUUID,
	})
	switch {
	case err != nil:
		// Settling blind could deliver a handoff as the final report; leave
		// the turn pending for the sweeper. The unread dot stays fail-open.
		slog.Warn("turn settlement: active-work check failed; leaving turn pending",
			"issue_id", issueID, "error", err)
	case active:
		return
	default:
		if _, err := trySettleIssueTurn(ctx, pool, queries, bus, e.WorkspaceID, issueUUID, completedTask); err != nil {
			slog.Warn("turn settlement: settle completed task failed",
				"issue_id", issueID, "error", err)
		}
	}
	markIssueUnreadForCompletedRun(ctx, bus, queries, e, issueUUID, completedTask, taskUUID)
}

// trySettleIssueTurn settles the issue's pending turn once the caller has
// found no autonomous work still active (or the max-silence fallback applies).
// It serializes settlement on issueID with a per-issue advisory lock, advances
// issue_notify_cursor atomically, and publishes the settled final report
// outside the transaction.
func trySettleIssueTurn(
	ctx context.Context,
	pool *pgxpool.Pool,
	queries *db.Queries,
	bus *events.Bus,
	workspaceID string,
	issueID pgtype.UUID,
	completedTask *db.AgentTaskQueue,
) (settled *db.Comment, err error) {
	wsUUID, parseErr := util.ParseUUID(workspaceID)
	if parseErr != nil {
		return nil, parseErr
	}

	if err := withIssueNotifyLock(ctx, pool, queries, issueID, func(q *db.Queries) error {
		var cursor db.IssueNotifyCursor
		hasCursor := false
		if row, cursorErr := q.GetIssueNotifyCursor(ctx, issueID); cursorErr == nil {
			cursor = row
			hasCursor = true
		} else if !errors.Is(cursorErr, pgx.ErrNoRows) {
			return cursorErr
		}

		var settledRow *db.Comment
		if hasCursor && cursor.LastSettledCommentID.Valid {
			if row, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
				ID:          cursor.LastSettledCommentID,
				WorkspaceID: wsUUID,
			}); err == nil {
				settledRow = &row
			}
		}

		candidateID := selectSettlementCandidate(ctx, q, wsUUID, issueID, cursor, hasCursor, completedTask)
		if !candidateID.Valid {
			if hasCursor && cursor.PendingSince.Valid {
				return q.ClearPendingIssueNotify(ctx, issueID)
			}
			return nil
		}

		comment, commentErr := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          candidateID,
			WorkspaceID: wsUUID,
		})
		if commentErr != nil {
			if errors.Is(commentErr, pgx.ErrNoRows) && hasCursor && cursor.PendingSince.Valid {
				return q.ClearPendingIssueNotify(ctx, issueID)
			}
			return commentErr
		}

		if commentCoveredByCursor(comment, cursor, hasCursor, settledRow) ||
			comment.DeletedAt.Valid ||
			comment.IssueID != issueID ||
			comment.AuthorType != "agent" ||
			comment.Type == "system" ||
			hasHumanMention(parseMentions(comment.Content)) {
			if hasCursor && cursor.PendingSince.Valid {
				return q.ClearPendingIssueNotify(ctx, issueID)
			}
			return nil
		}

		if err := q.MarkIssueCommentSettled(ctx, db.MarkIssueCommentSettledParams{
			IssueID:     issueID,
			WorkspaceID: wsUUID,
			CommentID:   comment.ID,
		}); err != nil {
			return err
		}
		settled = &comment
		return nil
	}); err != nil {
		return nil, err
	}

	if settled == nil {
		return nil, nil
	}

	issue, issueErr := queries.GetIssue(ctx, issueID)
	if issueErr != nil {
		return settled, issueErr
	}
	commentID := util.UUIDToString(settled.ID)
	details, _ := json.Marshal(map[string]string{
		"comment_id":            commentID,
		inbox.SquadResultDetail: "true",
	})
	author := events.Event{
		Type:        "task:completed",
		WorkspaceID: workspaceID,
		ActorType:   "agent",
		ActorID:     util.UUIDToString(settled.AuthorID),
	}
	notifySubscribers(ctx, queries, bus, util.UUIDToString(issue.ID), issue.Status, workspaceID, author,
		nil, "new_comment", "info",
		issue.Title, settled.Content,
		details)
	return settled, nil
}

// commentCoveredByCursor reports whether candidate has already been settled or
// superseded by a newer settled comment (for example, a leader posting an
// explicit @member report after a worker handoff, or a concurrent task
// settling a newer comment before an older task finishes).
func commentCoveredByCursor(candidate db.Comment, cursor db.IssueNotifyCursor, hasCursor bool, settledRow *db.Comment) bool {
	if !hasCursor || !cursor.LastSettledCommentID.Valid {
		return false
	}
	if candidate.ID == cursor.LastSettledCommentID {
		return true
	}
	if settledRow != nil {
		if candidate.CreatedAt.Time.Before(settledRow.CreatedAt.Time) {
			return true
		}
		if candidate.CreatedAt.Time.Equal(settledRow.CreatedAt.Time) &&
			util.UUIDToString(candidate.ID) <= util.UUIDToString(settledRow.ID) {
			return true
		}
	}
	return false
}

func selectSettlementCandidate(
	ctx context.Context,
	q *db.Queries,
	workspaceID pgtype.UUID,
	issueID pgtype.UUID,
	cursor db.IssueNotifyCursor,
	hasCursor bool,
	completedTask *db.AgentTaskQueue,
) pgtype.UUID {
	if hasCursor && cursor.PendingCommentID.Valid {
		return cursor.PendingCommentID
	}

	if completedTask == nil || !completedTask.ID.Valid {
		return pgtype.UUID{}
	}

	// Fallback when no pending cursor row was written (for example a comment
	// created prior to this migration or a test fixture that inserted comments
	// directly without publishing comment:created). If the completing task
	// posted its own comment, stop here even if that comment is already
	// settled — never fall through to an earlier TriggerCommentID.
	latest, err := q.LatestLiveAgentCommentForTask(ctx, db.LatestLiveAgentCommentForTaskParams{
		IssueID:     issueID,
		WorkspaceID: workspaceID,
		TaskID:      completedTask.ID,
	})
	if err == nil {
		return latest.ID
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}
	}

	if completedTask.IsLeaderTask && completedTask.TriggerCommentID.Valid {
		if trigger, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          completedTask.TriggerCommentID,
			WorkspaceID: workspaceID,
		}); err == nil && !trigger.DeletedAt.Valid && trigger.AuthorType == "agent" && trigger.AuthorID != completedTask.AgentID && trigger.IssueID == issueID {
			return trigger.ID
		}
	}

	return pgtype.UUID{}
}
