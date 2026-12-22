package main

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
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
	queries *db.Queries,
	bus *events.Bus,
	e events.Event,
	issueID, issueTitle, issueStatus, body string,
	details []byte,
	targeted map[string]bool,
	parentID, sourceTaskID string,
) (recipients []string, delivered map[string]bool) {
	recipients = agentQuestionRecipients(ctx, queries, e.WorkspaceID, issueID, targeted, parentID, sourceTaskID)
	delivered = map[string]bool{}
	for _, recipient := range recipients {
		_, inserted, err := inbox.Deliver(ctx, queries, bus, issueNotification(e, "member", recipient,
			e.WorkspaceID, issueID, issueStatus, agentQuestionInboxType, "action_required", issueTitle, body,
			details, nil))
		if err != nil {
			slog.Error("agent question inbox creation failed", "issue_id", issueID, "recipient_id", recipient, "error", err)
			continue
		}
		if inserted {
			delivered[recipient] = true
		}
	}
	return recipients, delivered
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
	var runsAs pgtype.UUID
	if sourceTaskID != "" {
		facts, err := queries.GetDelegatedSubscriptionFacts(ctx, db.GetDelegatedSubscriptionFactsParams{
			OriginTaskID: parseUUID(sourceTaskID), WorkspaceID: ws, ThroughWakeups: true,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("agent question: resolve requester failed", "issue_id", issueID, "task_id", sourceTaskID, "error", err)
		}
		if requester, ok := attribution.HumanRequester(attribution.RequesterFacts{
			Originator:       facts.OriginatorUserID,
			RootSource:       attribution.Source(facts.RootSource.String),
			RootMemberWakeup: facts.RootMemberWakeup,
		}); ok {
			return []string{util.UUIDToString(requester)}
		}
		runsAs = facts.OriginatorUserID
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
