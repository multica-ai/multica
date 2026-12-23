package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

// canBeReport is false for a comment that already reached everyone it is for, or
// that hands the work to another agent: it is never its request's result.
func canBeReport(mentions []mention, isQuestion bool) bool {
	return !isQuestion && !hasAllMention(mentions) && !hasAgentMention(mentions)
}

// trackReport records a run's comment as the latest word on its request and
// tells the members who follow handoffs live about it. mayBeReport is false for
// a comment that is never the request's result, such as an explicit @agent
// handoff or a question: it still replaces the report that was waiting.
//
// Both happen in one transaction under the lock settlement takes, so a
// settlement running meanwhile sees either none of the comment or all of it, and
// never tells someone a second time.
func trackReport(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus, issueID, commentID, sourceTaskID string, mayBeReport bool, notifyLive func(*db.Queries, inbox.Publisher)) {
	issueUUID, taskUUID, commentUUID := optionalUUID(issueID), optionalUUID(sourceTaskID), optionalUUID(commentID)
	if !issueUUID.Valid || !taskUUID.Valid || !commentUUID.Valid {
		notifyLive(queries, bus)
		return
	}
	record := func(q *db.Queries) error {
		comment, err := q.GetComment(ctx, commentUUID)
		if err == nil {
			err = recordReport(ctx, q, comment, mayBeReport)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	var announcements inbox.Deferred
	err := service.WithIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error {
		if _, err := q.LockIssueForReports(ctx, issueUUID); err != nil {
			return err
		}
		if err := record(q); err != nil {
			return err
		}
		notifyLive(q, &announcements)
		return nil
	})
	if err == nil {
		announcements.Flush(bus)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return // The issue is gone.
	}
	// One failed row undoes everything, so give each member their own try. The
	// report comes last: it is not settled before the live rows it has to see.
	slog.Warn("request report: track comment failed; retrying in steps",
		"issue_id", issueID, "comment_id", commentID, "error", err)
	notifyLive(queries, bus)
	if err := service.WithIssueNotifyLock(ctx, pool, queries, issueUUID, record); err != nil {
		slog.Warn("request report: record comment failed",
			"issue_id", issueID, "comment_id", commentID, "error", err)
	}
}

func recordReport(ctx context.Context, q *db.Queries, comment db.Comment, mayBeReport bool) error {
	request, err := q.GetTaskRequest(ctx, comment.SourceTaskID)
	if err != nil {
		return err
	}
	if _, err := q.SupersedePendingReports(ctx, db.SupersedePendingReportsParams{
		IssueID: comment.IssueID, RequestTaskID: request, RunIds: []pgtype.UUID{comment.SourceTaskID},
	}); err != nil {
		return err
	}
	if !mayBeReport {
		// It may have been reserved as a run's final reply.
		return q.DeletePendingReport(ctx, db.DeletePendingReportParams{IssueID: comment.IssueID, CommentID: comment.ID})
	}
	return q.InsertPendingReport(ctx, db.InsertPendingReportParams{
		IssueID: comment.IssueID, CommentID: comment.ID, WorkspaceID: comment.WorkspaceID,
		RequestTaskID: request, ReportedAt: comment.CreatedAt,
	})
}

// adoptPendingCursor moves the pending comment a server from before
// issue_pending_report left on issue_notify_cursor, and returns the cursor. Such
// a server can still run next to this one during a deploy.
func adoptPendingCursor(ctx context.Context, q *db.Queries, issueID pgtype.UUID) (db.IssueNotifyCursor, error) {
	cursor, err := q.GetIssueNotifyCursor(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !cursor.PendingSince.Valid) {
		return cursor, nil
	}
	if err != nil {
		return cursor, err
	}
	if cursor.PendingCommentID.Valid && cursor.PendingCommentID != cursor.LastSettledCommentID {
		comment, err := q.GetComment(ctx, cursor.PendingCommentID)
		if err == nil && comment.SourceTaskID.Valid && !hasAgentMention(parseMentions(comment.Content)) {
			err = recordReport(ctx, q, comment, true)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return cursor, err
		}
	}
	return cursor, q.ClearPendingIssueNotify(ctx, issueID)
}

// oldServerDelivery is how long a server from before issue_pending_report may
// take to write the notifications of a report it has marked settled.
const oldServerDelivery = time.Minute

// settlement is what settleReports did.
type settlement struct {
	delivered int
	// For the request of the run whose end was handled: whether it is
	// still being worked on, and whether it has a report, delivered now or kept
	// for the sweeper, which marks the issue unread. Known on failure too, unless
	// the pending reports could not be read.
	running, reported bool
}

// settleReports delivers the report of every request on the issue that has
// finished and drops the reports of aborted ones. handled is the run whose end is
// being handled, or invalid.
//
// A report leaves the pending list in the transaction that stores its
// notifications. If any of that fails, nothing is stored, nobody is told, and
// the sweeper tries again.
func settleReports(
	ctx context.Context,
	pool *pgxpool.Pool,
	queries *db.Queries,
	bus *events.Bus,
	workspaceID string,
	issueID, handled pgtype.UUID,
) (settlement, error) {
	var result settlement
	var waiting bool // The handled run's request has a pending report.
	var announcements inbox.Deferred
	if err := service.WithIssueNotifyLock(ctx, pool, queries, issueID, func(q *db.Queries) error {
		issue, err := q.LockIssueForReports(ctx, issueID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		cursor, err := adoptPendingCursor(ctx, q, issueID)
		if err != nil {
			return err
		}
		pending, err := q.ListPendingReports(ctx, issueID)
		if err != nil || (len(pending) == 0 && !handled.Valid) {
			return err
		}
		runs, err := service.LoadRequestRuns(ctx, q, issueID, handled, pending)
		if err != nil {
			return err
		}
		if err := runs.ReserveMissingReplies(ctx); err != nil {
			return err
		}
		request := runs.Request(handled)
		result.running = request.Valid && runs.Running(request)
		for _, report := range pending {
			waiting = waiting || (request.Valid && report.RequestTaskID == request)
		}
		superseded := map[pgtype.UUID]bool{}
		for _, report := range pending {
			if superseded[report.CommentID] {
				continue
			}
			progress, err := runs.Progress(ctx, report)
			if err != nil {
				return err
			}
			if progress == service.RequestRunning {
				continue
			}
			// Normally the later comment did this when it was posted, but a server
			// from before issue_pending_report may have handled that one.
			replaced, err := q.SupersedePendingReports(ctx, db.SupersedePendingReportsParams{
				IssueID: issueID, RequestTaskID: report.RequestTaskID, RunIds: runs.RunIDs(report.RequestTaskID),
			})
			if err != nil {
				return err
			}
			for _, id := range replaced {
				superseded[id] = true
			}
			if superseded[report.CommentID] {
				continue
			}
			// Such a server settles on the cursor, leaves the report's row here,
			// and writes the notifications afterwards. deliverReport has to see
			// them.
			settledElsewhere := cursor.LastSettledCommentID == report.CommentID
			if settledElsewhere && time.Since(cursor.SettledAt.Time) < oldServerDelivery {
				result.reported = result.reported || report.RequestTaskID == request
				continue
			}
			comment, err := q.GetComment(ctx, report.CommentID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			drop := err != nil || comment.DeletedAt.Valid || progress == service.RequestAborted
			if err := q.DeletePendingReport(ctx, db.DeletePendingReportParams{IssueID: issueID, CommentID: report.CommentID}); err != nil {
				return err
			}
			if drop {
				continue
			}
			if err := q.MarkIssueCommentSettled(ctx, db.MarkIssueCommentSettledParams{
				IssueID: issueID, WorkspaceID: report.WorkspaceID, CommentID: comment.ID,
			}); err != nil {
				return err
			}
			if err := deliverReport(ctx, q, &announcements, workspaceID, issue, report.RequestTaskID, comment, settledElsewhere); err != nil {
				return err
			}
			result.delivered++
			result.reported = result.reported || report.RequestTaskID == request
		}
		return nil
	}); err != nil {
		return settlement{running: result.running, reported: waiting}, err
	}
	announcements.Flush(bus)
	return result, nil
}

// deliverReport notifies the issue's subscribers of a request's result and marks
// the issue unread. Whoever asked gets it wherever the agent wrote it, even on
// someone else's issue. A report that already @mentions specific people reached
// them when it was posted; the only other person it goes to is the one who
// asked, who also gets it if their own mention never arrived.
//
// Nobody is notified of one comment twice: a member who followed the request
// live has it as a handoff row, which becomes the result, and an older server
// may have told some of them already. That server marked the issue unread as
// well, and people may have read it since, so then only the ones told now are
// marked. settledElsewhere is true when it is known to have settled the comment.
//
// It runs inside the settlement's transaction. The fan-out helpers log a failed
// statement and go on, but that statement also fails the commit.
func deliverReport(ctx context.Context, q *db.Queries, pub inbox.Publisher, workspaceID string, issue db.LockIssueForReportsRow, request pgtype.UUID, comment db.Comment, settledElsewhere bool) error {
	issueID, authorID := util.UUIDToString(comment.IssueID), util.UUIDToString(comment.AuthorID)
	recipients, err := q.ListCommentRecipients(ctx, db.ListCommentRecipientsParams{IssueID: comment.IssueID, CommentID: comment.ID})
	if err != nil {
		return err
	}
	told := make(map[string]bool, len(recipients)+1)
	var live []string
	for _, r := range recipients {
		id := util.UUIDToString(r.RecipientID)
		told[id] = true
		settledElsewhere = settledElsewhere || r.IsResult
		if r.IsHandoff {
			live = append(live, id)
		}
	}
	if len(live) > 0 {
		if err := q.MarkHandoffAsResult(ctx, db.MarkHandoffAsResultParams{IssueID: comment.IssueID, CommentID: comment.ID}); err != nil {
			return err
		}
		for _, id := range live {
			// Every client refetches the inbox on a batch read of no rows, and
			// none raises a banner for it.
			pub.Publish(events.Event{
				Type: protocol.EventInboxBatchRead, WorkspaceID: workspaceID, ActorType: "agent", ActorID: authorID,
				Payload: map[string]any{"recipient_id": id, "count": 0},
			})
		}
	}

	details, err := json.Marshal(map[string]string{
		"comment_id":            util.UUIDToString(comment.ID),
		inbox.SquadResultDetail: "true",
	})
	if err != nil {
		return err
	}
	author := events.Event{
		Type:        "task:completed",
		WorkspaceID: workspaceID,
		ActorType:   "agent",
		ActorID:     authorID,
	}
	toldBefore := maps.Clone(told)
	mentioned := targetedMemberIDs(parseMentions(comment.Content), authorID)
	requester, _ := runRequester(ctx, q, workspaceID, issueID, request)
	asked := false
	if requester != "" && !(mentioned[requester] && told[requester]) {
		asked, err = q.IsIssueSubscriber(ctx, db.IsIssueSubscriberParams{
			IssueID: comment.IssueID, UserType: "member", UserID: parseUUID(requester),
		})
		if err != nil {
			return err
		}
		if asked && !told[requester] {
			told[requester] = true
			createMemberInboxItem(ctx, q, pub, requester, workspaceID, author, issueID, issue.Status,
				"new_comment", "info", issue.Title, comment.Content, details,
				loadUserPrefs(ctx, q, workspaceID, []string{requester}))
		}
	}
	if len(mentioned) == 0 {
		notifySubscribers(ctx, q, pub, issueID, issue.Status, workspaceID, author,
			told, "new_comment", "info", issue.Title, comment.Content, details)
	}

	markUnread := func(members []pgtype.UUID, includeLiveFollowers bool) {
		publishIssueUnreadForSelected(ctx, pub, q, comment.IssueID, issueID, "completed", comment.AuthorID, authorID, comment.SourceTaskID, members, includeLiveFollowers)
	}
	switch {
	case settledElsewhere:
		recipients, err := q.ListCommentRecipients(ctx, db.ListCommentRecipientsParams{IssueID: comment.IssueID, CommentID: comment.ID})
		if err != nil {
			return err
		}
		var toldNow []pgtype.UUID
		for _, r := range recipients {
			if !toldBefore[util.UUIDToString(r.RecipientID)] {
				toldNow = append(toldNow, r.RecipientID)
			}
		}
		markUnread(toldNow, false)
	case len(mentioned) > 0:
		members := make([]pgtype.UUID, 0, len(mentioned)+1)
		for id := range mentioned {
			members = append(members, parseUUID(id))
		}
		if asked && !mentioned[requester] {
			members = append(members, parseUUID(requester))
		}
		markUnread(members, true)
	default:
		publishIssueUnread(ctx, pub, q, comment.IssueID, issueID, "completed", comment.AuthorID, authorID, comment.SourceTaskID)
	}
	return nil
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
		// Reports stay pending for the sweeper.
		slog.Warn("request report: settle completed task failed",
			"issue_id", issueID, "task_id", taskID, "error", err)
	}
	if result.running || result.reported || (completedTask != nil && service.HasWakeupCheckin(*completedTask)) {
		return
	}
	markIssueUnreadForCompletedRun(ctx, bus, queries, e, issueUUID, completedTask, taskUUID)
}

// settleEndedTask runs when a run failed for good or was cancelled: its request
// drops the progress comment that was waiting, and no other request is touched.
func settleEndedTask(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus, workspaceID, issueID, taskID string) {
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	if _, err := settleReports(ctx, pool, queries, bus, workspaceID, issueUUID, optionalUUID(taskID)); err != nil {
		slog.Warn("request report: settle ended task failed",
			"issue_id", issueID, "task_id", taskID, "error", err)
	}
}
