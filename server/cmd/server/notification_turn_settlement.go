package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Agent comments stay silent while the request they belong to is still being
// worked on, and its last one is delivered once nothing runs or is queued for
// it (MUL-10815). A request is what one person asked of one agent, with every
// handoff, retry and wakeup that follows from it. Requests on the same issue
// are independent: none waits for, replaces or discards another's report
// (MUL-12028).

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

// trackReport records a run's comment as the latest word on its request.
// mayBeReport is false for a comment that is never the request's result, such
// as an explicit @agent handoff or a question: it still replaces the report
// that was waiting.
func trackReport(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, issueID, commentID, sourceTaskID string, mayBeReport bool) {
	issueUUID, taskUUID, commentUUID := optionalUUID(issueID), optionalUUID(sourceTaskID), optionalUUID(commentID)
	if !issueUUID.Valid || !taskUUID.Valid || !commentUUID.Valid {
		return
	}
	if err := service.WithIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error {
		comment, err := q.GetComment(ctx, commentUUID)
		if err != nil {
			return err
		}
		return recordReport(ctx, q, comment, mayBeReport)
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("request report: track comment failed",
			"issue_id", issueID, "comment_id", commentID, "error", err)
	}
}

func recordReport(ctx context.Context, q *db.Queries, comment db.Comment, mayBeReport bool) error {
	request, err := q.GetTaskRequest(ctx, comment.SourceTaskID)
	if err != nil {
		return err
	}
	if err := q.SupersedePendingReports(ctx, db.SupersedePendingReportsParams{
		IssueID: comment.IssueID, RequestTaskID: request, CommentID: comment.ID,
	}); err != nil || !mayBeReport {
		return err
	}
	return q.InsertPendingReport(ctx, db.InsertPendingReportParams{
		IssueID: comment.IssueID, CommentID: comment.ID, WorkspaceID: comment.WorkspaceID,
		RequestTaskID: request, ReportedAt: comment.CreatedAt,
	})
}

// adoptPendingCursor moves the pending comment a server from before
// issue_pending_report left on issue_notify_cursor. Such a server can still run
// next to this one during a deploy.
func adoptPendingCursor(ctx context.Context, q *db.Queries, issueID pgtype.UUID) error {
	cursor, err := q.GetIssueNotifyCursor(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !cursor.PendingSince.Valid) {
		return nil
	}
	if err != nil {
		return err
	}
	if cursor.PendingCommentID.Valid && cursor.PendingCommentID != cursor.LastSettledCommentID {
		comment, err := q.GetComment(ctx, cursor.PendingCommentID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && comment.SourceTaskID.Valid && !hasAgentMention(parseMentions(comment.Content)) {
			pending, err := q.ListPendingReports(ctx, issueID)
			if err != nil {
				return err
			}
			request, err := q.GetTaskRequest(ctx, comment.SourceTaskID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			superseded := err != nil
			for _, report := range pending {
				superseded = superseded || (report.RequestTaskID == request && !report.CreatedAt.Time.Before(comment.CreatedAt.Time))
			}
			if !superseded {
				if err := recordReport(ctx, q, comment, true); err != nil {
					return err
				}
			}
		}
	}
	return q.ClearPendingIssueNotify(ctx, issueID)
}

// settledReport is a finished request's result, taken off the pending list and
// ready to deliver.
type settledReport struct {
	request pgtype.UUID
	comment db.Comment
}

// settlement is what settleReports did.
type settlement struct {
	delivered int
	// For the request of the run whose completion was handled: whether it is
	// still being worked on, and whether its report was just delivered.
	running, reported bool
}

// settleReports delivers the report of every request on the issue that has
// finished and drops the reports of aborted ones. finished is the run whose
// completion is being handled, or invalid.
func settleReports(
	ctx context.Context,
	pool *pgxpool.Pool,
	queries *db.Queries,
	bus *events.Bus,
	workspaceID string,
	issueID, finished pgtype.UUID,
) (settlement, error) {
	var result settlement
	var ready []settledReport
	var request pgtype.UUID
	if err := service.WithIssueNotifyLock(ctx, pool, queries, issueID, func(q *db.Queries) error {
		if err := adoptPendingCursor(ctx, q, issueID); err != nil {
			return err
		}
		pending, err := q.ListPendingReports(ctx, issueID)
		if err != nil || (len(pending) == 0 && !finished.Valid) {
			return err
		}
		runs, err := service.LoadRequestRuns(ctx, q, issueID, finished, pending)
		if err != nil {
			return err
		}
		if request = runs.Request(finished); request.Valid {
			result.running = runs.Running(request)
		}
		for _, report := range pending {
			progress, err := runs.Progress(ctx, report)
			if err != nil {
				return err
			}
			if progress == service.RequestRunning {
				continue
			}
			if err := q.DeletePendingReport(ctx, db.DeletePendingReportParams{IssueID: issueID, CommentID: report.CommentID}); err != nil {
				return err
			}
			if progress == service.RequestAborted {
				continue
			}
			comment, err := q.GetComment(ctx, report.CommentID)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && comment.DeletedAt.Valid) {
				continue
			}
			if err != nil {
				return err
			}
			if err := q.MarkIssueCommentSettled(ctx, db.MarkIssueCommentSettledParams{
				IssueID: issueID, WorkspaceID: report.WorkspaceID, CommentID: comment.ID,
			}); err != nil {
				return err
			}
			ready = append(ready, settledReport{request: report.RequestTaskID, comment: comment})
		}
		return nil
	}); err != nil {
		return settlement{}, err
	}
	for _, report := range ready {
		deliverReport(ctx, queries, bus, workspaceID, report)
		result.reported = result.reported || report.request == request
	}
	result.delivered = len(ready)
	return result, nil
}

// deliverReport notifies the issue's quiet-mode subscribers of a request's
// result and marks the issue unread. Whoever asked gets it wherever the agent
// wrote it, even on someone else's issue. A report that already @mentions
// specific people reached them when it was posted; the only other person it
// goes to is the one who asked.
func deliverReport(ctx context.Context, queries *db.Queries, bus *events.Bus, workspaceID string, report settledReport) {
	comment := report.comment
	issueID, authorID := util.UUIDToString(comment.IssueID), util.UUIDToString(comment.AuthorID)
	issue, err := queries.GetIssue(ctx, comment.IssueID)
	if err != nil {
		slog.Error("request report: load issue failed",
			"issue_id", issueID, "comment_id", util.UUIDToString(comment.ID), "error", err)
		return
	}
	details, _ := json.Marshal(map[string]string{
		"comment_id":            util.UUIDToString(comment.ID),
		inbox.SquadResultDetail: "true",
	})
	author := events.Event{
		Type:        "task:completed",
		WorkspaceID: workspaceID,
		ActorType:   "agent",
		ActorID:     authorID,
	}
	mentioned := targetedMemberIDs(parseMentions(comment.Content), authorID)
	requester, _ := runRequester(ctx, queries, workspaceID, issueID, report.request)

	told := map[string]bool{}
	if requester != "" && !mentioned[requester] {
		subscribed, err := queries.IsIssueSubscriber(ctx, db.IsIssueSubscriberParams{
			IssueID: comment.IssueID, UserType: "member", UserID: parseUUID(requester),
		})
		if err != nil {
			slog.Warn("request report: check requester subscription failed",
				"issue_id", issueID, "user_id", requester, "error", err)
		} else if subscribed {
			told[requester] = true
			createMemberInboxItem(ctx, queries, bus, requester, workspaceID, author, issueID, issue.Status,
				"new_comment", "info", issue.Title, comment.Content, details,
				loadUserPrefs(ctx, queries, workspaceID, []string{requester}))
		}
	}
	if len(mentioned) > 0 {
		unread := make([]pgtype.UUID, 0, len(mentioned)+1)
		for id := range mentioned {
			unread = append(unread, parseUUID(id))
		}
		if told[requester] {
			unread = append(unread, parseUUID(requester))
		}
		publishIssueUnreadForSelected(ctx, bus, queries, comment.IssueID, issueID, "completed", comment.AuthorID, authorID, comment.SourceTaskID, unread)
		return
	}
	notifySubscribers(ctx, queries, bus, issueID, issue.Status, workspaceID, author,
		told, "new_comment", "info", issue.Title, comment.Content, details)
	publishIssueUnread(ctx, bus, queries, comment.IssueID, issueID, "completed", comment.AuthorID, authorID, comment.SourceTaskID)
}

// settleCompletedTask runs on task:completed. When the run's request is
// finished but left no report to deliver, the issue is still marked unread, so
// its sidebar dot does not depend on the agent having commented.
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

	result, err := settleReports(ctx, pool, queries, bus, e.WorkspaceID, issueUUID, taskUUID)
	if err != nil {
		// Reports stay pending for the sweeper. The unread dot fails open.
		slog.Warn("request report: settle completed task failed",
			"issue_id", issueID, "task_id", taskID, "error", err)
	}
	if result.running || result.reported || (completedTask != nil && service.HasWakeupCheckin(*completedTask)) {
		return
	}
	markIssueUnreadForCompletedRun(ctx, bus, queries, e, issueUUID, completedTask, taskUUID, err != nil)
}

// settleEndedTask runs when a run failed for good or was cancelled: its request
// drops the progress comment that was waiting, and no other request is touched.
func settleEndedTask(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus, workspaceID, issueID, taskID string) {
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	if _, err := settleReports(ctx, pool, queries, bus, workspaceID, issueUUID, pgtype.UUID{}); err != nil {
		slog.Warn("request report: settle ended task failed",
			"issue_id", issueID, "task_id", taskID, "error", err)
	}
}
