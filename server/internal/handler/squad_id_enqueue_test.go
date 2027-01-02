package handler

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// An automatic retry keeps the leader role and the squad it leads; without
// them the retried run gets no squad briefing.
func TestCreateRetryTaskKeepsSquadRole(t *testing.T) {
	for role, leader := range map[string]bool{"leader": true, "worker": false} {
		t.Run(role, func(t *testing.T) {
			fx := newSquadCommentTriggerFixture(t)
			cols := testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": uuidToString(fx.Issue.ID),
				"status": "failed", "attempt": 1, "max_attempts": 3, "is_leader_task": leader,
			}
			if leader {
				cols["squad_id"] = fx.SquadID
			}
			child, err := testHandler.Queries.CreateRetryTask(t.Context(), db.CreateRetryTaskParams{ID: parseUUID(dbfx.Task(t, fx.LeaderID, cols))})
			if err != nil {
				t.Fatal(err)
			}
			if child.IsLeaderTask != leader || child.SquadID.Valid != leader || (leader && uuidToString(child.SquadID) != fx.SquadID) {
				t.Errorf("retry has is_leader_task=%v squad_id=%s", child.IsLeaderTask, uuidToString(child.SquadID))
			}
		})
	}
}
