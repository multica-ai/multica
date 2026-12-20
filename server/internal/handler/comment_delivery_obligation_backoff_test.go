package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Input waiting on an active task is not re-checked every 30 seconds forever:
// the next check backs off with the input's age, and a terminal task wakes it.
func TestCommentDeliveryObligationBacksOffWhilePlanned(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "backoff obligation runtime")
	agentID := dbfx.Agent(t, "backoff obligation target", runtimeID)
	issueID := dbfx.Issue(t, "backoff obligation", testutil.Cols{
		"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID,
	})
	commentID := dbfx.Comment(t, issueID, "Accepted instruction")
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM comment_delivery_obligation WHERE issue_id=$1 AND agent_id=$2`, issueID, agentID)
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2`, issueID, agentID)
	})
	key := db.GetCommentDeliveryObligationParams{
		WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(commentID), AgentID: parseUUID(agentID),
	}
	if _, err := testHandler.Queries.UpsertCommentDeliveryObligation(t.Context(), commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
		WorkspaceID: key.WorkspaceID, CommentID: key.CommentID, AgentID: key.AgentID,
	})); err != nil {
		t.Fatal(err)
	}
	planned := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID, "trigger_comment_id": commentID,
		"status": "running", "started_at": testutil.Raw("now()"),
		"delivered_comment_ids": []string{commentID},
		"context":               map[string]any{"delivered_comment_revisions": map[string]int64{commentID: 1}},
	})
	nextCheckIn := func() time.Duration {
		t.Helper()
		var seconds float64
		dbfx.QueryRow(t, `SELECT EXTRACT(EPOCH FROM next_attempt_at - now())::float8 FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID).Scan(&seconds)
		return time.Duration(seconds * float64(time.Second))
	}
	drain := func() {
		t.Helper()
		dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID)
		if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.Queries.GetCommentDeliveryObligation(t.Context(), key); err != nil {
			t.Fatalf("planned input was settled or lost: %v", err)
		}
	}

	drain()
	if wait := nextCheckIn(); wait < 20*time.Second || wait > 40*time.Second {
		t.Fatalf("new planned input rechecks in %v, want about 30s", wait)
	}
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET created_at=now()-interval '2 minutes' WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID)
	drain()
	if wait := nextCheckIn(); wait < 110*time.Second || wait > 130*time.Second {
		t.Fatalf("2-minute-old planned input rechecks in %v, want about 2m", wait)
	}
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET created_at=now()-interval '1 hour' WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID)
	drain()
	if wait := nextCheckIn(); wait < 290*time.Second || wait > 5*time.Minute {
		t.Fatalf("hour-old planned input rechecks in %v, want the 5m cap", wait)
	}

	// The task ends with the input delivered. Its wakeup makes the parked
	// input due now, and the next drain settles it.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, planned)
	if err := testHandler.Queries.WakeCommentDeliveryObligations(t.Context(), db.WakeCommentDeliveryObligationsParams{
		IssueID: parseUUID(issueID), AgentID: parseUUID(agentID),
	}); err != nil {
		t.Fatal(err)
	}
	if wait := nextCheckIn(); wait > 0 {
		t.Fatalf("woken input still waits %v", wait)
	}
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.Queries.GetCommentDeliveryObligation(t.Context(), key); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("delivered input was not settled after its task ended: %v", err)
	}
}

// A task can end while a drainer holds the input's claim. Releasing that claim
// must keep the wakeup instead of replacing it with the backoff.
func TestCommentDeliveryObligationReleaseKeepsWakeup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "wakeup obligation runtime")
	agentID := dbfx.Agent(t, "wakeup obligation target", runtimeID)
	issueID := dbfx.Issue(t, "wakeup obligation", testutil.Cols{"status": "in_progress"})
	commentID := dbfx.Comment(t, issueID, "Accepted instruction")
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM comment_delivery_obligation WHERE issue_id=$1 AND agent_id=$2`, issueID, agentID)
	})
	claimed := commentDeliveryRecordForTest(t, parseUUID(commentID), parseUUID(agentID))
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET created_at=now()-interval '1 hour' WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID)
	if err := testHandler.Queries.WakeCommentDeliveryObligations(t.Context(), db.WakeCommentDeliveryObligationsParams{
		IssueID: parseUUID(issueID), AgentID: parseUUID(agentID),
	}); err != nil {
		t.Fatal(err)
	}
	testHandler.releaseCommentDeliveryObligation(t.Context(), claimed)
	var due, released bool
	dbfx.QueryRow(t, `SELECT next_attempt_at <= now(), lease_until = '-infinity' FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID).Scan(&due, &released)
	if !released || !due {
		t.Fatalf("after release: lease released=%v, input due=%v; want both", released, due)
	}
}
