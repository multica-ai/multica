package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestCreateIssueAssignedToSquadEnqueuesLeader verifies that creating an
// issue with assignee_type=squad immediately enqueues a task for the squad
// leader (mirrors the agent-assignee parking-lot rule: skip backlog only).
func TestCreateIssueAssignedToSquadEnqueuesLeader(t *testing.T) {
	ctx := context.Background()

	// Look up the seeded test agent — it has a runtime, so it can lead a squad.
	var leaderID string
	if err := testPool.QueryRow(ctx, `
		SELECT id FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1
	`, testWorkspaceID).Scan(&leaderID); err != nil {
		t.Fatalf("load test agent: %v", err)
	}

	// Create a squad with that agent as leader.
	var squadID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		VALUES ($1, $2, '', $3, $4)
		RETURNING id
	`, testWorkspaceID, "Trigger Test Squad", leaderID, testUserID).Scan(&squadID); err != nil {
		t.Fatalf("create squad: %v", err)
	}
	defer testPool.Exec(ctx, testutil.DeleteSquadByID, squadID)

	// Create an issue assigned to the squad.
	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":         "Squad-assigned at creation",
		"assignee_type": "squad",
		"assignee_id":   squadID,
	})
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateIssue: expected 201, got %d: %s", w.Code, w.Body.String())
	}

	var created IssueResponse
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode issue: %v", err)
	}
	defer func() {
		cleanupReq := newRequest("DELETE", "/api/issues/"+created.ID, nil)
		cleanupReq = withURLParam(cleanupReq, "id", created.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), cleanupReq)
	}()

	// A task for the squad leader should now exist for this issue.
	var taskCount int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2
	`, created.ID, leaderID).Scan(&taskCount); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if taskCount == 0 {
		t.Fatalf("expected squad-leader task to be enqueued after squad-assigned create, got 0")
	}
}

// TestSquadAssignmentQueuesWhileLeaderRuntimeIsOffline: assigning an issue to a
// squad whose leader's machine is offline queues the leader's run, as assigning
// it to the agent directly or mentioning the squad does. The run waits for the
// machine; dropping it left the issue assigned with nothing to start it.
func TestSquadAssignmentQueuesWhileLeaderRuntimeIsOffline(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "Offline squad runtime", testutil.Cols{"status": "offline"})
	leaderID := dbfx.Agent(t, "Offline Squad Leader", runtimeID)
	squadID := dbfx.Squad(t, "Offline Leader Squad", leaderID)

	wantQueued := func(t *testing.T, issue IssueResponse) {
		t.Helper()
		wantRunOutcome(t, issue.RunOutcome, "squad", squadID, DispatchQueued, ReasonQueued)
		if got := taskCountFor(t, issue.ID, leaderID); got != 1 {
			t.Fatalf("leader tasks = %d, want 1 waiting for the runtime", got)
		}
	}

	t.Run("create", func(t *testing.T) {
		wantQueued(t, blockerTestIssue(t, map[string]any{
			"status": "todo", "assignee_type": "squad", "assignee_id": squadID,
		}))
	})

	t.Run("assign", func(t *testing.T) {
		issue := blockerTestIssue(t, map[string]any{"status": "todo"})
		var updated IssueResponse
		updateIssueForTest(t, issue.ID, map[string]any{
			"assignee_type": "squad", "assignee_id": squadID,
		}).Want(http.StatusOK).JSON(&updated)
		wantQueued(t, updated)
	})
}
