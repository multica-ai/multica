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

// SettleActorIssueInbox records on the actor's active notifications for an issue
// that they put an agent to work on it at actedAt, so what those asked stays
// dealt with after the run is over. It keeps the rows, and whether they were
// read, as they are. Notifications that arrived since and other recipients' rows
// are untouched, and so are open questions unless setQuestionsAside is true.
func SettleActorIssueInbox(ctx context.Context, queries *db.Queries, pub Publisher, workspaceID, issueID, actorType, actorID string, actedAt pgtype.Timestamptz, setQuestionsAside bool) {
	if actorType != "member" {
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
		IncludeQuestions: setQuestionsAside,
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
