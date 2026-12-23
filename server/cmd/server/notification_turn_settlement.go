package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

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

func hasAllMention(mentions []mention) bool {
	for _, m := range mentions {
		if m.Type == "all" {
			return true
		}
	}
	return false
}

func hasMemberMention(mentions []mention) bool {
	for _, m := range mentions {
		if m.Type == "member" {
			if _, err := util.ParseUUID(m.ID); err == nil {
				return true
			}
		}
	}
	return false
}

func hasHumanMention(mentions []mention) bool {
	return hasAllMention(mentions) || hasMemberMention(mentions)
}

func hasAgentMention(mentions []mention) bool {
	for _, m := range mentions {
		if m.Type == "agent" || m.Type == "squad" {
			return true
		}
	}
	return false
}

func targetedMemberIDs(mentions []mention, excludeActorID string) map[string]bool {
	targets := map[string]bool{}
	for _, m := range mentions {
		if m.Type != "member" || m.ID == excludeActorID {
			continue
		}
		if _, err := util.ParseUUID(m.ID); err != nil {
			continue
		}
		targets[m.ID] = true
	}
	return targets
}

func isAgentQuestionPayload(raw []byte) bool {
	return len(raw) > 0 && string(raw) != "null"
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
	var starter dbreader.TxStarter
	if pool != nil {
		starter = pool
	}
	return service.WithIssueNotifyLock(ctx, starter, queries, issueID, fn)
}

func withIssueNotifyLockTx(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, issueID pgtype.UUID, fn func(tx pgx.Tx, q *db.Queries) error) error {
	var starter dbreader.TxStarter
	if pool != nil {
		starter = pool
	}
	return service.WithIssueNotifyLockTx(ctx, starter, queries, issueID, fn)
}

func issueHasActiveWork(ctx context.Context, starter dbreader.TxStarter, params db.IssueHasActiveWorkParams) (bool, error) {
	return service.IssueHasActiveWork(ctx, starter, params)
}

// handleAbortedTaskTurn reconciles issue_notify_cursor when a task ends in
// unrecovered failure or cancellation (MUL-11687).
//
// If the aborted task belongs to the pending comment's causal task chain, it
// clears the pending cursor immediately under the advisory lock — even when an
// unrelated parallel side task is still running — so the side task finishing
// later cannot settle the aborted turn's stale progress comment. Conversely,
// if the aborted task belongs to an unrelated parallel track, the main track's
// pending deliverable is preserved (and settled immediately on cancellation if
// the issue has now become idle).
func handleAbortedTaskTurn(
	ctx context.Context,
	pool *pgxpool.Pool,
	queries *db.Queries,
	bus *events.Bus,
	workspaceID, issueID, taskID string,
	settleIfUnrelatedIdle bool,
) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	taskUUID := optionalUUID(taskID)

	cursor, cursorErr := queries.GetIssueNotifyCursor(ctx, issueUUID)
	if cursorErr != nil {
		if errors.Is(cursorErr, pgx.ErrNoRows) {
			return
		}
	} else if !cursor.PendingCommentID.Valid && !cursor.PendingSince.Valid {
		return
	}

	unrelatedPending := false
	if err := withIssueNotifyLockTx(ctx, pool, queries, issueUUID, func(tx pgx.Tx, q *db.Queries) error {
		cur, err := q.GetIssueNotifyCursor(ctx, issueUUID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		if !cur.PendingCommentID.Valid {
			if cur.PendingSince.Valid {
				active, activeErr := service.IssueHasActiveWorkInTx(ctx, tx, q, db.IssueHasActiveWorkParams{
					IssueID:       issueUUID,
					ExcludeTaskID: taskUUID,
				})
				if activeErr != nil || active {
					return activeErr
				}
				return q.ClearPendingIssueNotify(ctx, issueUUID)
			}
			return nil
		}

		pendingComment, pendingErr := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          cur.PendingCommentID,
			WorkspaceID: wsUUID,
		})
		if pendingErr != nil {
			if errors.Is(pendingErr, pgx.ErrNoRows) {
				return q.ClearPendingIssueNotify(ctx, issueUUID)
			}
			return pendingErr
		}

		if taskUUID.Valid {
			if abortedTask, taskErr := q.GetAgentTask(ctx, taskUUID); taskErr == nil {
				if taskAbortsPending(ctx, q, wsUUID, abortedTask, pendingComment) {
					return q.ClearPendingIssueNotify(ctx, issueUUID)
				}
				unrelatedPending = true
				return nil
			} else if !errors.Is(taskErr, pgx.ErrNoRows) {
				return taskErr
			}
		}

		// Conservative fallback when taskID is absent or deleted: only clear if idle.
		active, activeErr := service.IssueHasActiveWorkInTx(ctx, tx, q, db.IssueHasActiveWorkParams{
			IssueID:       issueUUID,
			ExcludeTaskID: taskUUID,
		})
		if activeErr != nil || active {
			return activeErr
		}
		return q.ClearPendingIssueNotify(ctx, issueUUID)
	}); err != nil {
		slog.Warn("turn settlement: reconcile aborted task cursor failed",
			"issue_id", issueID, "task_id", taskID, "error", err)
		return
	}

	if settleIfUnrelatedIdle && unrelatedPending {
		settled, _, settleErr := trySettleIssueTurn(ctx, pool, queries, bus, workspaceID, issueUUID, nil, pgtype.UUID{})
		if settleErr != nil {
			slog.Warn("turn settlement: settle unrelated pending after cancel failed",
				"issue_id", issueID, "task_id", taskID, "error", settleErr)
			return
		}
		if settled != nil {
			markIssueUnreadForComment(ctx, bus, queries, issueUUID, *settled)
		}
	}
}

func threadRootID(ctx context.Context, q *db.Queries, wsUUID pgtype.UUID, c db.Comment) pgtype.UUID {
	if !c.ParentID.Valid {
		return c.ID
	}
	root, err := q.GetThreadRoot(ctx, db.GetThreadRootParams{
		CommentID:   c.ID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		return c.ParentID
	}
	return root.ID
}

func uuidSliceContains(ids []pgtype.UUID, target pgtype.UUID) bool {
	if !target.Valid {
		return false
	}
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

// strictSameCommentThread reports whether two comments belong to the same
// reply thread (either the same comment, one replying in the other's thread,
// or both replying under the same root comment). Two distinct top-level
// comments (both parent_id IS NULL with different IDs) are independent tracks
// and return false.
func strictSameCommentThread(ctx context.Context, q *db.Queries, wsUUID pgtype.UUID, a, b db.Comment) bool {
	if a.ID == b.ID {
		return true
	}
	return threadRootID(ctx, q, wsUUID, a) == threadRootID(ctx, q, wsUUID, b)
}

const maxTaskLineageHops = 16

func taskWakeupID(task db.AgentTaskQueue) pgtype.UUID {
	if task.TriggerEvidenceKind.String == "issue_wakeup" && task.TriggerEvidenceRefID.Valid {
		return task.TriggerEvidenceRefID
	}
	if len(task.Context) > 0 {
		var ctxObj struct {
			WakeupID string `json:"wakeup_id"`
		}
		if err := json.Unmarshal(task.Context, &ctxObj); err == nil && ctxObj.WakeupID != "" {
			if id, parseErr := util.ParseUUID(ctxObj.WakeupID); parseErr == nil {
				return id
			}
		}
	}
	return pgtype.UUID{}
}

// taskBelongsToPendingChain reports whether startTask belongs to the same
// causal task/thread lineage as pending (MUL-11687). It walks bounded ancestor
// hops across trigger comments, delivered/coalesced comment inputs, delegation/
// parent/retry/rerun/escalation links, and wakeup provenance
// (issue_wakeup.source_task_id and parent_comment_id), without blanket
// leader/top-level heuristics.
func taskBelongsToPendingChain(
	ctx context.Context,
	q *db.Queries,
	wsUUID pgtype.UUID,
	startTask db.AgentTaskQueue,
	pending db.Comment,
) bool {
	if !startTask.ID.Valid {
		return false
	}
	visited := map[pgtype.UUID]struct{}{startTask.ID: {}}
	queue := []db.AgentTaskQueue{startTask}

	enqueueTaskID := func(id pgtype.UUID) {
		if !id.Valid || len(visited) >= maxTaskLineageHops {
			return
		}
		if _, seen := visited[id]; seen {
			return
		}
		visited[id] = struct{}{}
		if t, err := q.GetAgentTask(ctx, id); err == nil && t.IssueID == pending.IssueID {
			queue = append(queue, t)
		}
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		if pending.SourceTaskID.Valid && cur.ID == pending.SourceTaskID {
			return true
		}
		if uuidSliceContains(cur.DeliveredCommentIds, pending.ID) ||
			uuidSliceContains(cur.CoalescedCommentIds, pending.ID) {
			return true
		}
		if cur.TriggerCommentID.Valid {
			if cur.TriggerCommentID == pending.ID {
				return true
			}
			if trigger, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
				ID:          cur.TriggerCommentID,
				WorkspaceID: wsUUID,
			}); err == nil {
				if strictSameCommentThread(ctx, q, wsUUID, trigger, pending) {
					return true
				}
				enqueueTaskID(trigger.SourceTaskID)
			}
		}
		if wakeupID := taskWakeupID(cur); wakeupID.Valid {
			if w, err := q.LocklessWakeup(ctx, wakeupID); err == nil && w.IssueID == pending.IssueID {
				if w.ParentCommentID.Valid {
					if w.ParentCommentID == pending.ID {
						return true
					}
					if wp, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
						ID:          w.ParentCommentID,
						WorkspaceID: wsUUID,
					}); err == nil {
						if strictSameCommentThread(ctx, q, wsUUID, wp, pending) {
							return true
						}
						enqueueTaskID(wp.SourceTaskID)
					}
				}
				enqueueTaskID(w.SourceTaskID)
			}
		}

		enqueueTaskID(cur.DelegatedFromTaskID)
		enqueueTaskID(cur.ParentTaskID)
		enqueueTaskID(cur.RetryOfTaskID)
		enqueueTaskID(cur.RerunOfTaskID)
		enqueueTaskID(cur.EscalationForTaskID)
	}
	return false
}

// taskAbortedBeforeComment reports whether abortedTask ended before comment was
// written (excluding comment's own authoring task). Shared between event
// listeners (handleAbortedTaskTurn) and lock-internal settlement
// (checkAbortedTurnForPending) so a late-arriving event from an earlier task in
// the same thread can never clear a newer deliverable (MUL-11687).
func taskAbortedBeforeComment(abortedTask db.AgentTaskQueue, comment db.Comment) bool {
	if comment.SourceTaskID.Valid && abortedTask.ID == comment.SourceTaskID {
		return false
	}
	if abortedTask.CompletedAt.Valid {
		return abortedTask.CompletedAt.Time.Before(comment.CreatedAt.Time)
	}
	return abortedTask.CreatedAt.Time.Before(comment.CreatedAt.Time)
}

// taskMatchesAbortedPending reports whether abortedTask belongs to the turn
// that produced pending (ignoring whether a failed attempt spawned a retry).
func taskMatchesAbortedPending(
	ctx context.Context,
	q *db.Queries,
	wsUUID pgtype.UUID,
	abortedTask db.AgentTaskQueue,
	pending db.Comment,
) bool {
	if taskAbortedBeforeComment(abortedTask, pending) {
		return false
	}

	if taskBelongsToPendingChain(ctx, q, wsUUID, abortedTask, pending) {
		return true
	}

	// If the aborted task posted a live comment on this issue, use that
	// comment's thread to decide whether it was part of pending's thread or an
	// unrelated side thread.
	if latest, err := q.LatestLiveAgentCommentForTask(ctx, db.LatestLiveAgentCommentForTaskParams{
		IssueID:     pending.IssueID,
		WorkspaceID: wsUUID,
		TaskID:      abortedTask.ID,
	}); err == nil {
		return strictSameCommentThread(ctx, q, wsUUID, latest, pending)
	}

	// Any task with its own trigger, lineage, or wakeup scope that did not
	// reach pending via taskBelongsToPendingChain belongs to a separate track.
	if abortedTask.TriggerCommentID.Valid ||
		abortedTask.DelegatedFromTaskID.Valid ||
		abortedTask.ParentTaskID.Valid ||
		abortedTask.RetryOfTaskID.Valid ||
		abortedTask.RerunOfTaskID.Valid ||
		abortedTask.EscalationForTaskID.Valid ||
		taskWakeupID(abortedTask).Valid {
		return false
	}

	// If pending already has a direct causal handler task that is active or
	// completed cleanly (for example a squad leader currently running on or
	// having completed no_action for pending), an unlinked aborted run (such as
	// cancelling a separate issue-level rerun) belongs to an unrelated track.
	if handled, err := q.HasTrackedTaskForComment(ctx, db.HasTrackedTaskForCommentParams{
		IssueID:       pending.IssueID,
		ExcludeTaskID: abortedTask.ID,
		CommentID:     pending.ID,
	}); err == nil && handled {
		return false
	}

	return true
}

// taskAbortsPending reports whether a failed or cancelled task aborted the turn
// that produced pending (MUL-11687).
func taskAbortsPending(
	ctx context.Context,
	q *db.Queries,
	wsUUID pgtype.UUID,
	abortedTask db.AgentTaskQueue,
	pending db.Comment,
) bool {
	if !taskMatchesAbortedPending(ctx, q, wsUUID, abortedTask, pending) {
		return false
	}

	// An intermediate failure that spawned an automatic retry is never the
	// terminal outcome of its retry chain; the retry descendant decides.
	if abortedTask.Status == "failed" {
		if hasRetry, err := q.TaskHasRetryAttempt(ctx, db.TaskHasRetryAttemptParams{
			IssueID: pending.IssueID,
			TaskID:  abortedTask.ID,
		}); err == nil && hasRetry {
			return false
		}
	}

	return true
}

type abortedPendingDecision int

const (
	abortedPendingNone abortedPendingDecision = iota
	abortedPendingClear
	abortedPendingHold
)

func checkAbortedTurnForPending(
	ctx context.Context,
	q *db.Queries,
	wsUUID pgtype.UUID,
	issueID pgtype.UUID,
	pending db.Comment,
) (abortedPendingDecision, error) {
	evaluate := func(t db.AgentTaskQueue) (abortedPendingDecision, error) {
		switch t.Status {
		case "cancelled":
			return abortedPendingClear, nil
		case "failed":
			hasRecovery, recErr := q.TaskHasActiveDelegatedRecovery(ctx, t.ID)
			if recErr != nil || hasRecovery {
				return abortedPendingHold, nil
			}
			return abortedPendingClear, nil
		default:
			return abortedPendingNone, nil
		}
	}

	if pending.SourceTaskID.Valid {
		srcTask, taskErr := q.GetAgentTask(ctx, pending.SourceTaskID)
		if taskErr == nil && (srcTask.Status == "failed" || srcTask.Status == "cancelled") {
			if taskAbortsPending(ctx, q, wsUUID, srcTask, pending) {
				if dec, err := evaluate(srcTask); err != nil || dec != abortedPendingNone {
					return dec, err
				}
			}
		} else if taskErr != nil && !errors.Is(taskErr, pgx.ErrNoRows) {
			return abortedPendingNone, taskErr
		}
	}

	// Read terminally aborted tasks and non-terminal automatic retries in a
	// single SQL statement (one PostgreSQL MVCC snapshot) so a retry
	// transitioning from deferred/queued to failed/cancelled cannot slip
	// between two reads and cause premature settlement (MUL-11687).
	tasks, err := q.ListAbortedTasksForIssue(ctx, issueID)
	if err != nil {
		return abortedPendingNone, err
	}
	pendingHold := false
	for _, t := range tasks {
		switch t.Status {
		case "failed", "cancelled":
			if !taskMatchesAbortedPending(ctx, q, wsUUID, t, pending) {
				continue
			}
			if t.Status == "failed" {
				if hasRetry, retryErr := q.TaskHasRetryAttempt(ctx, db.TaskHasRetryAttemptParams{
					IssueID: pending.IssueID,
					TaskID:  t.ID,
				}); retryErr == nil && hasRetry {
					// A retry was spawned after our snapshot; hold rather than
					// clearing or settling before the retry resolves.
					pendingHold = true
					continue
				}
			}
			dec, evalErr := evaluate(t)
			if evalErr != nil {
				return abortedPendingNone, evalErr
			}
			switch dec {
			case abortedPendingClear:
				return abortedPendingClear, nil
			case abortedPendingHold:
				pendingHold = true
			}
		default:
			if t.RetryOfTaskID.Valid && taskBelongsToPendingChain(ctx, q, wsUUID, t, pending) {
				pendingHold = true
			}
		}
	}
	if pendingHold {
		return abortedPendingHold, nil
	}
	return abortedPendingNone, nil
}

// commentSupersedesPending reports whether boundary comment C supersedes an
// already-pending comment P on issue_notify_cursor (MUL-11687).
//
// A boundary comment from an unrelated parallel thread or unrelated top-level
// task (e.g. a side thread posting "cc @member" or an unrelated wakeup) must
// NOT clear or overwrite the main track's pending receipt, regardless of
// whether the main track finished before or after the side thread.
func commentSupersedesPending(
	ctx context.Context,
	q *db.Queries,
	wsUUID pgtype.UUID,
	comment db.Comment,
	pending db.Comment,
	allMention bool,
) bool {
	if allMention || comment.ID == pending.ID {
		return true
	}
	if comment.SourceTaskID.Valid && pending.SourceTaskID.Valid && comment.SourceTaskID == pending.SourceTaskID {
		return true
	}
	if strictSameCommentThread(ctx, q, wsUUID, comment, pending) {
		return true
	}
	if !comment.SourceTaskID.Valid {
		return false
	}
	authorTask, err := q.GetAgentTask(ctx, comment.SourceTaskID)
	if err != nil {
		return false
	}
	return taskBelongsToPendingChain(ctx, q, wsUUID, authorTask, pending)
}

// updateCursorForBoundaryComment advances or clears issue_notify_cursor when
// an agent posts a boundary comment (directed @member/@all/question or an
// explicit @agent/@squad handoff, MUL-11687).
//
// Whenever a pending comment already exists on issue_notify_cursor, it is only
// cleared or superseded if the boundary comment belongs to the same thread or
// causally supersedes the pending comment's task (or mentions @all), regardless
// of whether the main track finished before or after the side thread. When no
// pending comment exists, a global @all or idle boundary comment advances
// last_settled_comment_id; a directed @member/@question posted while unrelated
// parallel work is still active leaves the cursor untouched.
func updateCursorForBoundaryComment(
	ctx context.Context,
	pool *pgxpool.Pool,
	queries *db.Queries,
	workspaceID, issueID, commentID, excludeTaskID string,
	allMention, settle bool,
) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	commentUUID := optionalUUID(commentID)
	excludeTaskUUID := optionalUUID(excludeTaskID)

	// Fast path for clearing stale pending state (explicit @agent handoff):
	// avoid running IssueHasActiveWork or taking the advisory lock when there
	// is no pending comment to clear.
	if !settle {
		cursor, cursorErr := queries.GetIssueNotifyCursor(ctx, issueUUID)
		if cursorErr != nil {
			if errors.Is(cursorErr, pgx.ErrNoRows) {
				return
			}
		} else if !cursor.PendingCommentID.Valid && !cursor.PendingSince.Valid {
			return
		}
	}

	otherActive := false
	if pool != nil && settle && !allMention {
		active, checkErr := issueHasActiveWork(ctx, pool, db.IssueHasActiveWorkParams{
			IssueID:       issueUUID,
			ExcludeTaskID: excludeTaskUUID,
		})
		if checkErr != nil {
			slog.Warn("turn settlement: boundary active-work check failed; preserving parallel cursor",
				"issue_id", issueID, "comment_id", commentID, "error", checkErr)
			otherActive = true
		} else {
			otherActive = active
		}
	}

	if err := withIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error {
		cursor, cursorErr := q.GetIssueNotifyCursor(ctx, issueUUID)
		hasCursor := cursorErr == nil
		if cursorErr != nil && !errors.Is(cursorErr, pgx.ErrNoRows) {
			return cursorErr
		}

		if hasCursor && cursor.PendingCommentID.Valid {
			if !commentUUID.Valid {
				return nil
			}
			pendingComment, pendingErr := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
				ID:          cursor.PendingCommentID,
				WorkspaceID: wsUUID,
			})
			if pendingErr == nil {
				boundaryComment, boundaryErr := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
					ID:          commentUUID,
					WorkspaceID: wsUUID,
				})
				if boundaryErr != nil {
					if errors.Is(boundaryErr, pgx.ErrNoRows) {
						return nil
					}
					return boundaryErr
				}
				if !commentSupersedesPending(ctx, q, wsUUID, boundaryComment, pendingComment, allMention) {
					return nil
				}
			} else if !errors.Is(pendingErr, pgx.ErrNoRows) {
				return pendingErr
			}

			if settle {
				return q.MarkIssueCommentSettled(ctx, db.MarkIssueCommentSettledParams{
					IssueID:     issueUUID,
					WorkspaceID: wsUUID,
					CommentID:   commentUUID,
				})
			}
			return q.ClearPendingIssueNotify(ctx, issueUUID)
		}

		if !settle {
			if hasCursor && cursor.PendingSince.Valid {
				return q.ClearPendingIssueNotify(ctx, issueUUID)
			}
			return nil
		}
		if !commentUUID.Valid {
			return nil
		}
		if allMention || !otherActive {
			return q.MarkIssueCommentSettled(ctx, db.MarkIssueCommentSettledParams{
				IssueID:     issueUUID,
				WorkspaceID: wsUUID,
				CommentID:   commentUUID,
			})
		}
		return nil
	}); err != nil {
		slog.Warn("turn settlement: update boundary cursor failed",
			"issue_id", issueID, "comment_id", commentID, "settle", settle, "error", err)
	}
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
	var settled *db.Comment
	settleFailed := false
	active, err := issueHasActiveWork(ctx, pool, db.IssueHasActiveWorkParams{
		IssueID:       issueUUID,
		ExcludeTaskID: taskUUID,
	})
	switch {
	case err != nil:
		// Settling blind could deliver a handoff as the final report; leave
		// the turn pending for the sweeper. The unread dot stays fail-open.
		settleFailed = true
		slog.Warn("turn settlement: active-work check failed; leaving turn pending",
			"issue_id", issueID, "error", err)
	case active:
		return
	default:
		var stillActive bool
		settled, stillActive, err = trySettleIssueTurn(ctx, pool, queries, bus, e.WorkspaceID, issueUUID, completedTask, pgtype.UUID{})
		if err != nil {
			settleFailed = true
			slog.Warn("turn settlement: settle completed task failed",
				"issue_id", issueID, "error", err)
		} else if stillActive {
			return
		}
	}
	markIssueUnreadForCompletedRun(ctx, bus, queries, e, issueUUID, completedTask, taskUUID, settled, settleFailed)
}

// trySettleIssueTurn settles the issue's pending turn once the caller has
// found no autonomous work still active. It serializes settlement on issueID
// with a per-issue advisory lock, re-verifies candidate stability and active
// work inside the lock so runs started between pre-check and lock acquisition
// are never settled prematurely, advances issue_notify_cursor atomically, and
// publishes the settled final report outside the transaction.
func trySettleIssueTurn(
	ctx context.Context,
	pool *pgxpool.Pool,
	queries *db.Queries,
	bus *events.Bus,
	workspaceID string,
	issueID pgtype.UUID,
	completedTask *db.AgentTaskQueue,
	expectedPendingCommentID pgtype.UUID,
) (settled *db.Comment, stillActive bool, err error) {
	wsUUID, parseErr := util.ParseUUID(workspaceID)
	if parseErr != nil {
		return nil, false, parseErr
	}

	var excludeTaskID pgtype.UUID
	if completedTask != nil && completedTask.ID.Valid {
		excludeTaskID = completedTask.ID
	}

	if err := withIssueNotifyLockTx(ctx, pool, queries, issueID, func(tx pgx.Tx, q *db.Queries) error {
		var cursor db.IssueNotifyCursor
		hasCursor := false
		if row, cursorErr := q.GetIssueNotifyCursor(ctx, issueID); cursorErr == nil {
			cursor = row
			hasCursor = true
		} else if !errors.Is(cursorErr, pgx.ErrNoRows) {
			return cursorErr
		}

		if expectedPendingCommentID.Valid && (!hasCursor || !cursor.PendingCommentID.Valid || cursor.PendingCommentID != expectedPendingCommentID) {
			stillActive = true
			return nil
		}

		active, activeErr := service.IssueHasActiveWorkInTx(ctx, tx, q, db.IssueHasActiveWorkParams{
			IssueID:       issueID,
			ExcludeTaskID: excludeTaskID,
		})
		if activeErr != nil {
			return activeErr
		}
		if active {
			stillActive = true
			return nil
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

		fromPendingCursor := hasCursor && cursor.PendingCommentID.Valid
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

		clearedByCursor := !fromPendingCursor && hasCursor && cursor.UpdatedAt.Valid &&
			!comment.CreatedAt.Time.After(cursor.UpdatedAt.Time)
		commentMentions := parseMentions(comment.Content)
		if clearedByCursor ||
			commentCoveredByCursor(comment, cursor, hasCursor, settledRow) ||
			comment.DeletedAt.Valid ||
			comment.IssueID != issueID ||
			comment.AuthorType != "agent" ||
			comment.Type == "system" ||
			isAgentQuestionPayload(comment.Question) ||
			hasHumanMention(commentMentions) ||
			hasAgentMention(commentMentions) {
			if hasCursor && cursor.PendingSince.Valid {
				return q.ClearPendingIssueNotify(ctx, issueID)
			}
			return nil
		}

		// Recognize aborted turns in this comment's task lineage inside the
		// advisory lock so a sweep or unrelated parallel completion cannot
		// settle a stale pending handoff, while an unrelated side task
		// cancelling never discards a cleanly completed main receipt (MUL-11687).
		abortedDecision, abortedErr := checkAbortedTurnForPending(ctx, q, wsUUID, issueID, comment)
		if abortedErr != nil {
			return abortedErr
		}
		switch abortedDecision {
		case abortedPendingHold:
			stillActive = true
			return nil
		case abortedPendingClear:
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
		return nil, false, err
	}

	if settled == nil {
		return nil, stillActive, nil
	}

	issue, issueErr := queries.GetIssue(ctx, issueID)
	if issueErr != nil {
		return settled, false, issueErr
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
	return settled, false, nil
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
