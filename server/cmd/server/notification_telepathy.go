package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// telepathyInboxType is the action item a Telepathy message leaves for the
// person the run works for.
const telepathyInboxType = "telepathy"

// deliverTelepathy sends an issue Telepathy message to its recipient (fixed
// when the message was sent). Like deliverAgentQuestion, it returns who the
// message is for apart from who was told, so a recipient who can't be told
// doesn't spill the comment to everyone else on the issue.
func deliverTelepathy(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	e events.Event,
	issueID, issueTitle, issueStatus, body string,
	details []byte,
	telepathyID string,
) (recipients []string, delivered map[string]bool) {
	delivered = map[string]bool{}
	msg, err := queries.GetTelepathyMessageInWorkspace(ctx, db.GetTelepathyMessageInWorkspaceParams{
		ID: parseUUID(telepathyID), WorkspaceID: parseUUID(e.WorkspaceID),
	})
	if err != nil {
		slog.Error("telepathy message lookup failed", "issue_id", issueID, "telepathy_id", telepathyID, "error", err)
		return nil, delivered
	}
	if !msg.RecipientID.Valid {
		return nil, delivered
	}
	recipient := util.UUIDToString(msg.RecipientID)
	// An ask needs the person; a share only informs them.
	severity := "action_required"
	if msg.Kind == "share" {
		severity = "info"
	}
	_, inserted, err := inbox.Deliver(ctx, queries, bus, issueNotification(e, "member", recipient,
		e.WorkspaceID, issueID, issueStatus, telepathyInboxType, severity, issueTitle, body,
		details, nil))
	if err != nil {
		slog.Error("telepathy inbox creation failed", "issue_id", issueID, "recipient_id", recipient, "error", err)
	} else if inserted {
		delivered[recipient] = true
	}
	return []string{recipient}, delivered
}

// telepathyCarrierRecipients reports whether the comment carries a Telepathy
// message, and the member it is for, if any.
func telepathyCarrierRecipients(ctx context.Context, queries *db.Queries, comment db.Comment) (recipients []string, carrier bool, err error) {
	rows, err := queries.ListTelepathyForComments(ctx, db.ListTelepathyForCommentsParams{
		WorkspaceID: comment.WorkspaceID, CommentIds: []pgtype.UUID{comment.ID},
	})
	if err != nil {
		return nil, false, err
	}
	for _, row := range rows {
		if row.CommentID != comment.ID {
			continue
		}
		if row.RecipientID.Valid {
			recipients = []string{util.UUIDToString(row.RecipientID)}
		}
		return recipients, true, nil
	}
	return nil, false, nil
}

// archiveAnsweredTelepathyInbox retires the telepathy items of one message
// once it has a reply, whoever replied.
func archiveAnsweredTelepathyInbox(ctx context.Context, queries *db.Queries, bus *events.Bus, workspaceID, issueID, telepathyID string) {
	msg, err := queries.GetTelepathyMessageInWorkspace(ctx, db.GetTelepathyMessageInWorkspaceParams{
		ID: parseUUID(telepathyID), WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil || !msg.CommentID.Valid {
		return
	}
	rows, err := queries.ArchiveInboxByIssueTypeAndComment(ctx, db.ArchiveInboxByIssueTypeAndCommentParams{
		WorkspaceID: parseUUID(workspaceID),
		IssueID:     parseUUID(issueID),
		Type:        telepathyInboxType,
		CommentID:   util.UUIDToString(msg.CommentID),
	})
	if err != nil {
		slog.Error("archive answered telepathy inbox failed", "issue_id", issueID, "telepathy_id", telepathyID, "error", err)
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
