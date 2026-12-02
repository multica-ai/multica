package handler

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Queue aging (#8551, #11621): claims add priority_aging_per_hour * hours
// waited to a queued task's priority, so an older lower-priority task
// eventually beats newer higher-priority ones instead of starving.
func TestClaimAgentTask_PriorityAging(t *testing.T) {
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "claim aging runtime")
	agentID := dbfx.Agent(t, "claim aging agent", runtimeID, testutil.Cols{"max_concurrent_tasks": 4})
	oldIssue := dbfx.Issue(t, "claim aging old medium")
	newIssue := dbfx.Issue(t, "claim aging new high")
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM agent_task_queue WHERE agent_id = $1", agentID) })

	// A medium task queued 3h ago and a high task queued just now.
	oldMedium := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": oldIssue, "runtime_id": runtimeID, "priority": 2,
		"created_at": testutil.Raw("now() - interval '3 hours'"),
	})
	newHigh := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": newIssue, "runtime_id": runtimeID, "priority": 3,
	})

	claim := func(aging float64) string {
		t.Helper()
		task, err := testHandler.Queries.ClaimAgentTask(ctx, db.ClaimAgentTaskParams{
			AgentID: parseUUID(agentID), RuntimeID: parseUUID(runtimeID),
			PrepareLeaseSecs: 60, RuntimeStaleSecs: 120, PriorityAgingPerHour: aging,
		})
		if err != nil {
			t.Fatal(err)
		}
		// Put it back so the next case sees both rows again.
		dbfx.Exec(t, "UPDATE agent_task_queue SET status = 'queued', dispatched_at = NULL, prepare_lease_expires_at = NULL WHERE id = $1", uuidToString(task.ID))
		return uuidToString(task.ID)
	}

	if got := claim(0); got != newHigh {
		t.Fatalf("aging off: claimed %s, want the newer high-priority task %s", got, newHigh)
	}
	if got := claim(1.0); got != oldMedium {
		t.Fatalf("aging 1/h: claimed %s, want the 3h-old medium task %s", got, oldMedium)
	}
	// 0.25/h gives the old task only +0.75: still below the high task.
	if got := claim(0.25); got != newHigh {
		t.Fatalf("aging 0.25/h: claimed %s, want the newer high-priority task %s", got, newHigh)
	}
}

// The candidate lists decide which agent is tried first when a daemon has
// fewer free slots than agents with queued work, so they must age the same
// way ClaimAgentTask does.
func TestListQueuedClaimCandidates_PriorityAging(t *testing.T) {
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "candidate aging runtime")
	oldAgent := dbfx.Agent(t, "candidate aging old agent", runtimeID)
	newAgent := dbfx.Agent(t, "candidate aging new agent", runtimeID)
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM agent_task_queue WHERE agent_id IN ($1, $2)", oldAgent, newAgent)
	})

	// A low-priority task queued 3h ago for one agent and an urgent task
	// queued just now for another.
	oldLow := dbfx.Task(t, oldAgent, testutil.Cols{
		"issue_id": dbfx.Issue(t, "candidate aging old low"), "runtime_id": runtimeID, "priority": 1,
		"created_at": testutil.Raw("now() - interval '3 hours'"),
	})
	newUrgent := dbfx.Task(t, newAgent, testutil.Cols{
		"issue_id": dbfx.Issue(t, "candidate aging new urgent"), "runtime_id": runtimeID, "priority": 4,
	})

	rid := parseUUID(runtimeID)
	first := func(aging float64) (single, batch string) {
		t.Helper()
		one, err := testHandler.Queries.ListQueuedClaimCandidatesByRuntime(ctx, db.ListQueuedClaimCandidatesByRuntimeParams{
			RuntimeID: rid, PriorityAgingPerHour: aging,
		})
		if err != nil {
			t.Fatal(err)
		}
		many, err := testHandler.Queries.ListQueuedClaimCandidatesByRuntimes(ctx, db.ListQueuedClaimCandidatesByRuntimesParams{
			RuntimeIds: []pgtype.UUID{rid}, PriorityAgingPerHour: aging,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(one) != 2 || len(many) != 2 {
			t.Fatalf("want 2 candidates, got %d (single) and %d (batch)", len(one), len(many))
		}
		return uuidToString(one[0].ID), uuidToString(many[0].ID)
	}

	if single, batch := first(0); single != newUrgent || batch != newUrgent {
		t.Fatalf("aging off: first candidates %s / %s, want the urgent task %s", single, batch, newUrgent)
	}
	// 1/h lifts the 3h-old low task to 4.0, tying urgent; it is older, so it wins.
	if single, batch := first(1.0); single != oldLow || batch != oldLow {
		t.Fatalf("aging 1/h: first candidates %s / %s, want the 3h-old low task %s", single, batch, oldLow)
	}
}
