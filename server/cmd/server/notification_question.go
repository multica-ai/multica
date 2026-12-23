package main

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// agentQuestionInboxType is the action item an agent question (MUL-7067)
// leaves for each person it is addressed to.
const agentQuestionInboxType = "agent_question"

// deliverAgentQuestion sends an agent question to each member who should answer
// it. It returns those members and, separately, the ones an agent_question
// inbox item was inserted for: a question addressed to a departed or ineligible
// member still stays directed instead of spilling into quiet bystanders'
// inboxes (MUL-11687).
//
// Everyone else subscribed sees the comment as usual and can answer it too.
func deliverAgentQuestion(
	ctx context.Context,
	pool *pgxpool.Pool,
	bus *events.Bus,
	e events.Event,
	issueID, issueTitle, issueStatus, body string,
	details []byte,
	targeted map[string]bool,
	parentID, questionID, sourceTaskID string,
) (recipients []string, delivered map[string]bool) {
	recipients = agentQuestionRecipients(ctx, db.New(pool), e.WorkspaceID, issueID, targeted, parentID, sourceTaskID)
	if len(recipients) == 0 {
		return nil, map[string]bool{}
	}
	notifications := make([]inbox.Notification, len(recipients))
	for i, recipient := range recipients {
		notifications[i] = issueNotification(e, "member", recipient,
			e.WorkspaceID, issueID, issueStatus, agentQuestionInboxType, "action_required", issueTitle, body,
			details, nil)
	}
	delivered, err := writeAgentQuestionCards(ctx, pool, bus, parseUUID(e.WorkspaceID), parseUUID(issueID), parseUUID(questionID), notifications)
	if err != nil {
		// None were written. The recipients still hear about the comment the
		// way any other comment would reach them. A question deleted meanwhile
		// is not a failure.
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("agent question inbox creation failed", "issue_id", issueID, "comment_id", questionID, "recipient_ids", recipients, "error", err)
		}
		return recipients, map[string]bool{}
	}
	return recipients, delivered
}

// writeAgentQuestionCards writes one question's cards together, holding the
// question so it cannot close halfway through: an answer or a dismissal either
// waits and then archives every card, or came first and is seen here. In the
// second case the cards are written already archived and nobody is told, which
// leaves what closing a moment later would have, including a card to bring back
// if the answer is deleted. Such a card names the answer, because an answer can
// also be taken back before anyone hears of it, and then these recipients are
// still waiting for their first notification.
func writeAgentQuestionCards(ctx context.Context, pool *pgxpool.Pool, bus *events.Bus, workspaceID, issueID, questionID pgtype.UUID, cards []inbox.Notification) (map[string]bool, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	// The inserts below take the workspace fence. Take it before the issue
	// and comment, the order a workspace delete locks them in.
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, workspaceID); err != nil {
		return nil, err
	}
	question, err := q.LockLiveComment(ctx, db.LockLiveCommentParams{ID: questionID, WorkspaceID: workspaceID})
	if err != nil {
		return nil, err
	}
	delivered := map[string]bool{}
	var announce inbox.Deferred
	for _, card := range cards {
		if question.QuestionAnswerCommentID.Valid {
			card.Params.Details = withDetail(card.Params.Details, inbox.ClosedByAnswerDetail, util.UUIDToString(question.QuestionAnswerCommentID))
		}
		_, inserted, err := inbox.Deliver(ctx, q, &announce, card)
		if err != nil {
			return nil, err
		}
		if inserted {
			delivered[util.UUIDToString(card.Params.RecipientID)] = true
		}
	}
	if question.QuestionAnsweredAt.Valid {
		if _, err := q.ArchiveInboxByIssueTypeAndComment(ctx, db.ArchiveInboxByIssueTypeAndCommentParams{
			WorkspaceID: workspaceID,
			IssueID:     issueID,
			Type:        agentQuestionInboxType,
			CommentID:   util.UUIDToString(questionID),
		}); err != nil {
			return nil, err
		}
		announce = inbox.Deferred{}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	announce.Flush(bus)
	return delivered, nil
}

// agentQuestionRecipients resolves who an agent question is for. The first rule
// that names someone wins:
//
//  1. every member the question @mentions, passed as targeted (@all names
//     nobody in particular);
//  2. the member whose comment it replies to;
//  3. the member who asked for the asking run's work, across agent handoffs and
//     wakeups. An autopilot's run carries its trigger creator only as
//     authorization, so it has no such member;
//  4. the issue's member assignee, then its member creator;
//  5. whoever the run acts as, so an autopilot's question is not lost when
//     nobody else can be named.
func agentQuestionRecipients(ctx context.Context, queries *db.Queries, workspaceID, issueID string, targeted map[string]bool, parentID, sourceTaskID string) []string {
	if len(targeted) > 0 {
		return slices.Sorted(maps.Keys(targeted))
	}
	ws := parseUUID(workspaceID)
	if parentID != "" {
		if parent, err := queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID: parseUUID(parentID), WorkspaceID: ws,
		}); err == nil && parent.AuthorType == "member" && !parent.DeletedAt.Valid {
			return []string{util.UUIDToString(parent.AuthorID)}
		}
	}
	requester, runsAs := runRequester(ctx, queries, workspaceID, issueID, optionalUUID(sourceTaskID))
	if requester != "" {
		return []string{requester}
	}
	issue, err := queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
		ID: parseUUID(issueID), WorkspaceID: ws,
	})
	switch {
	case err != nil:
		return nil
	case issue.AssigneeType.String == "member" && issue.AssigneeID.Valid:
		return []string{util.UUIDToString(issue.AssigneeID)}
	case issue.CreatorType == "member" && issue.CreatorID.Valid:
		return []string{util.UUIDToString(issue.CreatorID)}
	case runsAs.Valid:
		return []string{util.UUIDToString(runsAs)}
	}
	return nil
}

// runRequester resolves the member who asked for a run's work, across agent
// handoffs and wakeups, and the member the run acts as. An automation's run has
// no requester: whoever armed the trigger is not waiting for a result.
func runRequester(ctx context.Context, queries *db.Queries, workspaceID, issueID string, taskID pgtype.UUID) (requester string, runsAs pgtype.UUID) {
	if !taskID.Valid {
		return "", pgtype.UUID{}
	}
	facts, err := queries.GetDelegatedSubscriptionFacts(ctx, db.GetDelegatedSubscriptionFactsParams{
		OriginTaskID: taskID, WorkspaceID: parseUUID(workspaceID), ThroughWakeups: true,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("resolve run requester failed", "issue_id", issueID, "task_id", util.UUIDToString(taskID), "error", err)
	}
	if member, ok := attribution.HumanRequester(attribution.RequesterFacts{
		Originator:       facts.OriginatorUserID,
		RootSource:       attribution.Source(facts.RootSource.String),
		RootMemberWakeup: facts.RootMemberWakeup,
	}); ok {
		requester = util.UUIDToString(member)
	}
	return requester, facts.OriginatorUserID
}

// archiveAnsweredQuestionInbox retires the agent_question items of one
// question once it is answered, whoever answered it. Other questions on the
// issue keep theirs.
func archiveAnsweredQuestionInbox(ctx context.Context, queries *db.Queries, bus *events.Bus, workspaceID, issueID, questionCommentID string) {
	rows, err := queries.ArchiveInboxByIssueTypeAndComment(ctx, db.ArchiveInboxByIssueTypeAndCommentParams{
		WorkspaceID: parseUUID(workspaceID),
		IssueID:     parseUUID(issueID),
		Type:        agentQuestionInboxType,
		CommentID:   questionCommentID,
	})
	if err != nil {
		slog.Error("archive answered question inbox failed", "issue_id", issueID, "comment_id", questionCommentID, "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	recipients := make([]inboxArchivedRecipient, len(rows))
	for i, row := range rows {
		recipients[i] = inboxArchivedRecipient{Type: row.RecipientType, ID: row.RecipientID}
	}
	publishInboxBatchArchived(bus, workspaceID, issueID, "actor_acted", recipients)
}
