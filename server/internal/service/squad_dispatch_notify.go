package service

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// NotifySquadDispatchRequested delivers the member-leader dispatch request
// for an issue assigned to a human-led squad. A human leader hosts no Agent
// run, so this notice is what starts the manual dispatch loop: the leader
// assigns the issue to a member (or takes it directly) from here.
//
// One live row per (leader, squad issue): when an unread request already
// exists, later triggers on the same issue merge into it silently instead of
// stacking duplicates. Squad autopilots are rejected on member-led squads, so
// the dispatch decision always belongs to the leader.
func NotifySquadDispatchRequested(ctx context.Context, q *db.Queries, bus *events.Bus, workspaceID, squadID, issueID, title, issueStatus string) error {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return err
	}
	squadUUID, err := util.ParseUUID(squadID)
	if err != nil {
		return err
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return err
	}
	squad, err := q.GetSquad(ctx, squadUUID)
	if err != nil {
		return err
	}
	// Agent-led squads dispatch through the leader run; only member leaders
	// are notified here.
	if squad.LeaderType != "member" || squad.ArchivedAt.Valid {
		return nil
	}

	hasUnread, err := q.HasUnreadSquadDispatchItem(ctx, db.HasUnreadSquadDispatchItemParams{
		WorkspaceID: wsUUID,
		RecipientID: squad.LeaderID,
		IssueID:     issueUUID,
	})
	if err != nil {
		return err
	}
	if hasUnread {
		return nil
	}

	details, err := json.Marshal(map[string]string{
		"squad_id":  util.UUIDToString(squad.ID),
		"leader_id": util.UUIDToString(squad.LeaderID),
	})
	if err != nil {
		return err
	}

	_, _, err = inbox.Deliver(ctx, q, bus, inbox.Notification{
		Params: db.CreateInboxItemParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   wsUUID,
			RecipientType: "member",
			RecipientID:   squad.LeaderID,
			Type:          "squad_dispatch_requested",
			Severity:      "action_required",
			IssueID:       issueUUID,
			Title:         title,
			ActorType:     pgtype.Text{String: "system", Valid: true},
			Details:       details,
		},
		IssueStatus: &issueStatus,
	})
	return err
}

// MarkSquadDispatchRequestedRead completes the live dispatch request rows for
// an issue the moment it leaves its squad: the leader dispatched the work or
// took it directly, which is exactly what the request asked for.
func MarkSquadDispatchRequestedRead(ctx context.Context, q *db.Queries, workspaceID, issueID string) error {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return err
	}
	issueUUID, err := util.ParseUUID(issueID)
	if err != nil {
		return err
	}
	_, err = q.MarkSquadDispatchItemsRead(ctx, db.MarkSquadDispatchItemsReadParams{
		WorkspaceID: wsUUID,
		IssueID:     issueUUID,
	})
	return err
}
