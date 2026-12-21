package main

import (
	"context"
	"log/slog"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// agentQuestionInboxType is the action item an agent question (MUL-7067)
// leaves for the person it is addressed to.
const agentQuestionInboxType = "agent_question"

// deliverAgentQuestion sends an agent question to the one member who should
// answer it and returns that member's user id alongside whether an
// agent_question inbox item was inserted. Keeping recipient identification
// separate from insertion success ensures a question addressed to a departed
// or ineligible member still stays directed instead of spilling into quiet
// bystanders' inboxes (MUL-11687).
//
// The recipient is whoever the agent is working for, in this order: the
// member whose comment started the run (the question replies under it), the
// run's originator, then the issue's member assignee, then its member
// creator. One person gets the action item; everyone else subscribed sees the
// comment as usual and can answer it too.
func deliverAgentQuestion(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	e events.Event,
	issueID, issueTitle, issueStatus, body string,
	details []byte,
	parentID, sourceTaskID string,
) (recipient string, delivered bool) {
	recipient = agentQuestionRecipient(ctx, queries, e.WorkspaceID, issueID, parentID, sourceTaskID)
	if recipient == "" {
		return "", false
	}
	_, inserted, err := inbox.Deliver(ctx, queries, bus, issueNotification(e, "member", recipient,
		e.WorkspaceID, issueID, issueStatus, agentQuestionInboxType, "action_required", issueTitle, body,
		details, nil))
	if err != nil {
		slog.Error("agent question inbox creation failed", "issue_id", issueID, "recipient_id", recipient, "error", err)
		return recipient, false
	}
	return recipient, inserted
}

func agentQuestionRecipient(ctx context.Context, queries *db.Queries, workspaceID, issueID, parentID, sourceTaskID string) string {
	ws := parseUUID(workspaceID)
	if parentID != "" {
		if parent, err := queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID: parseUUID(parentID), WorkspaceID: ws,
		}); err == nil && parent.AuthorType == "member" && !parent.DeletedAt.Valid {
			return util.UUIDToString(parent.AuthorID)
		}
	}
	if sourceTaskID != "" {
		if task, err := queries.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{
			ID: parseUUID(sourceTaskID), WorkspaceID: ws,
		}); err == nil && task.OriginatorUserID.Valid {
			return util.UUIDToString(task.OriginatorUserID)
		}
	}
	issue, err := queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
		ID: parseUUID(issueID), WorkspaceID: ws,
	})
	if err != nil {
		return ""
	}
	if issue.AssigneeType.String == "member" && issue.AssigneeID.Valid {
		return util.UUIDToString(issue.AssigneeID)
	}
	if issue.CreatorType == "member" && issue.CreatorID.Valid {
		return util.UUIDToString(issue.CreatorID)
	}
	return ""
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
