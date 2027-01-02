package inbox

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// SettlementScope distinguishes a reply to a person from putting an agent
// to work. Only a comment that starts work also sets open questions aside.
type SettlementScope int

const (
	DirectMentions SettlementScope = iota
	AgentTrigger
	AgentComment
)

// SettleActorIssueInbox records what the actor handled without changing read
// or archive state. Newer notifications and other recipients are untouched.
func SettleActorIssueInbox(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID, actorType, actorID string, actedAt pgtype.Timestamptz, scope SettlementScope) {
	if actorType != "member" || !actedAt.Valid {
		return
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return
	}
	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		return
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	count, err := queries.SettleInboxByIssue(ctx, db.SettleInboxByIssueParams{
		WorkspaceID:      wsUUID,
		RecipientType:    "member",
		RecipientID:      actorUUID,
		IssueID:          issueUUID,
		ActedAt:          actedAt,
		MentionsOnly:     scope == DirectMentions,
		IncludeQuestions: scope == AgentComment,
	})
	if err != nil {
		slog.Error("settle actor issue inbox: query failed",
			"workspace_id", workspaceID, "issue_id", issueID, "error", err)
		return
	}
	if count == 0 {
		return
	}
	// Every client refetches the inbox on a batch read of no rows.
	publish(pub, events.Event{
		Type:        protocol.EventInboxBatchRead,
		WorkspaceID: workspaceID,
		Payload:     map[string]any{"recipient_id": actorID, "count": 0},
	})
}
