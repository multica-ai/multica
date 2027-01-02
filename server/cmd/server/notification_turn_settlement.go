package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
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

// commentNotice is a new comment and what notifying people of it takes.
type commentNotice struct {
	event                            events.Event
	issueID, issueTitle, issueStatus string
	commentID, content               string
	mentions                         []mention
	sourceTaskID                     string // The agent run that wrote it, if any.
	reserved                         bool   // A sweep can also announce this reply.
	isQuestion                       bool
	questionRecipients               []string
	notified                         map[string]bool // Has it as a question.
}

func (n commentNotice) details() []byte {
	if n.commentID == "" {
		return emptyDetails
	}
	details, _ := json.Marshal(map[string]string{"comment_id": n.commentID})
	return details
}

// deliver notifies everyone the comment reaches right away. One comment is one
// notification per member: agent_question, else `mentioned`, else `new_comment`.
// A member who muted mentions still gets the comment.
//
// Quiet delivery (MUL-10815, MUL-11687, MUL-12028):
//   - Agent comments outside any task (source_task_id IS NULL) deliver
//     immediately because no task completion will ever settle them.
//   - A run's comment with @all, or a question nobody in particular is
//     asked, reaches every subscriber at once.
//   - A run's comment with a directed @member or an addressed question
//     reaches only the named recipients at once; quiet-mode subscribers
//     stay silent (squad_handoffs="all" subscribers see it live). An
//     @mentioned member who muted mentions still receives new_comment
//     via bypassHandoff.
//   - Any other comment of a run stays silent and waits as its
//     request's report until that request is finished. An explicit
//     @agent/@squad handoff is never a report.
func (n commentNotice) deliver(ctx context.Context, q *db.Queries, pub inbox.Publisher) {
	details := n.details()
	notified := map[string]bool{}
	maps.Copy(notified, n.notified)
	if len(n.mentions) > 0 {
		skip := maps.Clone(notified)
		skip[n.event.ActorID] = true
		maps.Copy(notified, notifyMentionedMembers(pub, q, n.event, n.mentions, n.issueID, n.issueTitle, n.issueStatus,
			n.issueTitle, n.content, skip, details))
	}

	liveDetails := details
	bypassHandoff := map[string]bool{}
	if n.sourceTaskID != "" && !hasAllMention(n.mentions) {
		targeted := targetedMemberIDs(n.mentions, n.event.ActorID)
		if !n.isQuestion || len(n.questionRecipients) > 0 || len(targeted) > 0 {
			liveDetails = withDetail(details, inbox.SquadHandoffDetail, "true")
			for id := range targeted {
				if !notified[id] {
					bypassHandoff[id] = true
				}
			}
		}
	}
	notifySubscribersWithDetailsOverride(ctx, q, pub, n.issueID, n.issueStatus, n.event.WorkspaceID, n.event,
		notified, "new_comment", "info", n.issueTitle, n.content, liveDetails, bypassHandoff, details)
}

// finalReplyIsResult reports whether a run's final reply is its request's result:
// always, unless an agent it mentions took over. Those were started before.
func finalReplyIsResult(ctx context.Context, q *db.Queries, reply db.Comment) (bool, error) {
	if !hasAgentMention(parseMentions(reply.Content)) {
		return true, nil
	}
	taken, err := q.IsCommentTakenUp(ctx, db.IsCommentTakenUpParams{IssueID: reply.IssueID, CommentID: reply.ID})
	return !taken, err
}

// trackReport records a run's comment as the latest word on its request and
// notifies the people it reaches right away. A comment that is never the
// request's result, such as an explicit @agent handoff or a question, still
// replaces the report that was waiting. One that is gone by now does nothing.
//
// Both happen in one transaction under the lock settlement takes, so a
// settlement running meanwhile sees either none of the comment or all of it, and
// never tells someone a second time.
//
// A final reply or recovered CLI post can be handled twice: by its writer and by
// the sweep when that server seems to have stopped. The reservation it clears
// here decides, so the second one tells nobody.
func trackReport(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus, n commentNotice) {
	workspaceUUID, err := util.ParseUUID(n.event.WorkspaceID)
	if err != nil {
		return
	}
	issueUUID, issueErr := util.ParseUUID(n.issueID)
	taskUUID, taskErr := util.ParseUUID(n.sourceTaskID)
	commentUUID, commentErr := util.ParseUUID(n.commentID)
	if issueErr != nil || taskErr != nil || commentErr != nil {
		n.deliver(ctx, queries, bus)
		return
	}
	isFinalReply := commentUUID == service.FinalReplyID(taskUUID)
	reserved := isFinalReply || n.reserved
	var announcements inbox.Deferred
	record := func(q *db.Queries, notify bool) error {
		if _, err := q.LockIssueForReports(ctx, issueUUID); err != nil {
			return err
		}
		// Recovered posts use their own IDs. Only the reservation decides
		// who can notify, even if the sweep read its list before the POST.
		if reserved {
			owed, err := q.IsReplyOwed(ctx, db.IsReplyOwedParams{WorkspaceID: workspaceUUID, IssueID: issueUUID, CommentID: commentUUID})
			if err != nil || !owed {
				return err
			}
		}
		comment, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID: commentUUID, WorkspaceID: workspaceUUID,
		})
		if errors.Is(err, pgx.ErrNoRows) || comment.DeletedAt.Valid {
			return q.DeletePendingReport(ctx, db.DeletePendingReportParams{WorkspaceID: workspaceUUID, IssueID: issueUUID, CommentID: commentUUID})
		}
		if err != nil {
			return err
		}
		mayBeReport := canBeReport(n.mentions, n.isQuestion)
		if isFinalReply {
			if mayBeReport, err = finalReplyIsResult(ctx, q, comment); err != nil {
				return err
			}
		}
		if err := recordReport(ctx, q, comment, mayBeReport); err != nil {
			return err
		}
		if notify {
			n.deliver(ctx, q, &announcements)
		}
		return nil
	}
	err = service.WithIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error { return record(q, true) })
	if err == nil {
		announcements.Flush(bus)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return // The issue is gone.
	}
	if reserved {
		// The sweep still has the reservation. Notifying in steps could leave it
		// half done, to be repeated.
		slog.Warn("request report: track final reply failed; the issue notify sweep tries again",
			"issue_id", n.issueID, "comment_id", n.commentID, "error", err)
		return
	}
	// One failed row undoes everything, so give each member their own try. The
	// report comes last: it is not settled before the live rows it has to see.
	slog.Warn("request report: track comment failed; retrying in steps",
		"issue_id", n.issueID, "comment_id", n.commentID, "error", err)
	n.deliver(ctx, queries, bus)
	if err := service.WithIssueNotifyLock(ctx, pool, queries, issueUUID, func(q *db.Queries) error { return record(q, false) }); err != nil {
		slog.Warn("request report: record comment failed",
			"issue_id", n.issueID, "comment_id", n.commentID, "error", err)
	}
}

func recordReport(ctx context.Context, q *db.Queries, comment db.Comment, mayBeReport bool) error {
	key := db.DeletePendingReportParams{WorkspaceID: comment.WorkspaceID, IssueID: comment.IssueID, CommentID: comment.ID}
	request, err := q.GetTaskRequest(ctx, comment.SourceTaskID)
	if errors.Is(err, pgx.ErrNoRows) {
		// Runs may be collected independently of their comments. Consume
		// the reservation with the live notices: no request can settle it.
		return q.DeletePendingReport(ctx, key)
	}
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
		return q.DeletePendingReport(ctx, key)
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
	// still being worked on, and whether it has a report, which marks the issue
	// unread: delivered now or before, or kept for the sweeper. Known on failure
	// too, unless the pending reports could not be read.
	running, reported bool
}

// settleReports delivers the report of every request on the issue that has
// finished and drops the reports of aborted ones, or all of them when the issue
// is gone. handled is the run whose end is being handled, or invalid.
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
			return q.DeletePendingReportsOfIssue(ctx, issueID)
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
		if result.reported, err = reportedBefore(ctx, q, optionalUUID(workspaceID), issueID, handled, pending); err != nil {
			return err
		}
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
			if err := q.DeletePendingReport(ctx, db.DeletePendingReportParams{WorkspaceID: report.WorkspaceID, IssueID: issueID, CommentID: report.CommentID}); err != nil {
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

// reportedBefore reports whether the run's own report is already out, delivered
// or replaced by a later one: it left one, and it is not pending. People may have
// read it since.
func reportedBefore(ctx context.Context, q *db.Queries, workspaceID, issueID, run pgtype.UUID, pending []db.IssuePendingReport) (bool, error) {
	if !run.Valid {
		return false, nil
	}
	comment, err := q.LatestLiveAgentCommentForTask(ctx, db.LatestLiveAgentCommentForTaskParams{IssueID: issueID, WorkspaceID: workspaceID, TaskID: run})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || slices.ContainsFunc(pending, func(r db.IssuePendingReport) bool { return r.CommentID == comment.ID }) {
		return false, err
	}
	if comment.ID == service.FinalReplyID(run) {
		return finalReplyIsResult(ctx, q, comment)
	}
	return canBeReport(parseMentions(comment.Content), isAgentQuestionPayload(comment.Question)), nil
}

// isRequestWaiting reports whether an agent of the request stopped to wait for
// something that will start the work again. Any of its agents may have set the
// wait, not only the one that wrote the report: a reviewer approves, and the
// leader it hands back to waits for CI.
func isRequestWaiting(ctx context.Context, q *db.Queries, report db.Comment, request pgtype.UUID) (bool, error) {
	runs, err := q.ListWaitingRuns(ctx, db.ListWaitingRunsParams{WorkspaceID: report.WorkspaceID, IssueID: report.IssueID})
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		of, err := q.GetTaskRequest(ctx, run)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		if err == nil && of == request {
			return true, nil
		}
	}
	return false, nil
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
	waiting, err := isRequestWaiting(ctx, q, comment, request)
	if err != nil {
		return err
	}
	fields := map[string]string{"comment_id": util.UUIDToString(comment.ID), inbox.SquadResultDetail: "true"}
	if waiting {
		fields[inbox.RequestWaitingDetail] = "true"
	}
	details, err := json.Marshal(fields)
	if err != nil {
		return err
	}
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
		if err := q.MarkHandoffAsResult(ctx, db.MarkHandoffAsResultParams{IssueID: comment.IssueID, CommentID: comment.ID, ResultDetails: details}); err != nil {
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
