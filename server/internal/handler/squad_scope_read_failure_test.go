package handler

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestSquadScopeReadFailuresDoNotFallBackToGlobalEnv covers the two entries
// that decide a run's squad scope: the origin-run lookup behind an
// agent-created issue, and the squad a quick create was started with. A
// confirmed miss means "no squad"; a read failure has to reach the claim, or
// a run that exists to use this squad's credentials starts on the global ones.
func TestSquadScopeReadFailuresDoNotFallBackToGlobalEnv(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadMemberEnvClaimFixture(t, "scope read failure")
	squadID := fx.addSquad(t, "scope failure squad", `{"SQUAD":"A"}`)
	const missingID = "33333333-3333-3333-3333-333333333333"

	// Confirmed misses stay silent.
	missing := db.Issue{
		ID:          parseUUID(fx.IssueID),
		WorkspaceID: parseUUID(testWorkspaceID),
		OriginType:  pgtype.Text{String: "agent_create", Valid: true},
		OriginID:    parseUUID(missingID),
	}
	if scope, err := testHandler.squadScopeForClaim(ctx, missing); err != nil || scope.Valid {
		t.Fatalf("missing origin run = (%v, %v), want no squad and no error", scope, err)
	}
	if squad, err := testHandler.quickCreateSquadForClaim(ctx, parseUUID(testWorkspaceID), parseUUID(missingID)); err != nil || squad.ID.Valid {
		t.Fatalf("missing quick-create squad = (%v, %v), want no squad and no error", squad.ID, err)
	}

	// Read failures must surface.
	originTaskID := dbfx.Task(t, fx.AgentID, testutil.Cols{
		"runtime_id": fx.RuntimeID, "issue_id": fx.IssueID, "status": "completed",
		"is_leader_task": true, "squad_id": squadID,
	})
	origin := db.Issue{
		ID:          parseUUID(fx.IssueID),
		WorkspaceID: parseUUID(testWorkspaceID),
		OriginType:  pgtype.Text{String: "agent_create", Valid: true},
		OriginID:    parseUUID(originTaskID),
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := testHandler.squadScopeForClaim(canceled, origin); err == nil {
		t.Fatal("origin read failure returned no error; the claim would fall back to the agent's global env")
	}
	if _, err := testHandler.quickCreateSquadForClaim(canceled, parseUUID(testWorkspaceID), parseUUID(squadID)); err == nil {
		t.Fatal("quick-create squad read failure returned no error")
	}
}
