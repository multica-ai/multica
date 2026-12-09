package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// departedUser returns a user who is not a member of the test workspace, the
// state member removal leaves behind.
func departedUser(t *testing.T, name string) string {
	t.Helper()
	return dbfx.User(t, name, "departed-"+uuid.NewString()+"@example.com")
}

func TestClaimTaskByRuntime_CancelsTaskStartedByDepartedMember(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	for _, column := range []string{"initiator_user_id", "originator_user_id"} {
		t.Run(column, func(t *testing.T) {
			departedID := departedUser(t, "Departed starter")
			runtimeID := createClaimReclaimRuntime(t, ctx, "Departed starter runtime")
			agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Departed starter agent")
			cols := testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, column: departedID}
			if column == "originator_user_id" {
				cols["accountable_user_id"] = departedID
			}
			taskID := dbfx.Task(t, agentID, cols)

			req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
			req = withURLParam(req, "runtimeId", runtimeID)
			w := testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)
			if strings.TrimSpace(w.Body.String()) != `{"task":null}` {
				t.Fatalf("ClaimTaskByRuntime body = %q, want empty successful poll", w.Body.String())
			}

			var status string
			var tokens int
			dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status)
			dbfx.QueryRow(t, `SELECT count(*) FROM task_token WHERE task_id = $1`, taskID).Scan(&tokens)
			if status != "cancelled" {
				t.Fatalf("task status = %q, want cancelled", status)
			}
			if tokens != 0 {
				t.Fatalf("task tokens minted = %d, want 0", tokens)
			}
		})
	}
}

func TestClaimTasksByRuntime_SkipsDepartedStarterAndReturnsValidTask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	departedID := departedUser(t, "Departed batch starter")
	runtimeID := createClaimReclaimRuntime(t, ctx, "Departed batch runtime")
	departedAgentID, departedIssueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Departed batch agent")
	validAgentID, validIssueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Valid batch agent")
	departedTaskID := dbfx.Task(t, departedAgentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": departedIssueID, "originator_user_id": departedID, "accountable_user_id": departedID})
	validTaskID := dbfx.Task(t, validAgentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": validIssueID, "originator_user_id": testUserID, "accountable_user_id": testUserID})

	w := postBatchClaim(t, testWorkspaceID, []string{runtimeID}, 2)
	if w.Code != http.StatusOK {
		t.Fatalf("batch claim status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp batchClaimResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode batch claim: %v", err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != validTaskID {
		t.Fatalf("batch tasks = %+v, want only valid task %s", resp.Tasks, validTaskID)
	}
	var departedStatus, validStatus string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, departedTaskID).Scan(&departedStatus)
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, validTaskID).Scan(&validStatus)
	if departedStatus != "cancelled" || validStatus != "dispatched" {
		t.Fatalf("task states = %q/%q, want cancelled/dispatched", departedStatus, validStatus)
	}
}

func TestCanInvokeAgent_DepartedOriginatorLosesWorkspaceException(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID := createPublicToAgentWithTargets(t, "departed-originator-workspace-agent", []map[string]any{
		{"target_type": "workspace"},
	})
	agent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	departedID := departedUser(t, "Departed originator")
	for _, actorType := range []string{"agent", "system"} {
		if testHandler.canInvokeAgent(ctx, agent, actorType, "", departedID, testWorkspaceID) {
			t.Errorf("%s trigger whose originator left the workspace must not hit the workspace target", actorType)
		}
		if !testHandler.canInvokeAgent(ctx, agent, actorType, "", "", testWorkspaceID) {
			t.Errorf("%s trigger with no originator must still hit the workspace target", actorType)
		}
		if !testHandler.canInvokeAgent(ctx, agent, actorType, "", testUserID, testWorkspaceID) {
			t.Errorf("%s trigger whose originator is a member must hit the workspace target", actorType)
		}
	}
}

// replayFixture is an agent comment, written by a leader run that originatorID
// started, that @-mentions a public_to-workspace worker.
type replayFixture struct {
	issue     db.Issue
	workerID  string
	runtimeID string
	commentID string
}

func newReplayFixture(t *testing.T, originatorID string) replayFixture {
	t.Helper()
	ctx := context.Background()
	runtimeID := handlerTestRuntimeID(t)
	workerID := createPublicToAgentWithTargets(t, "replay-worker-"+uuid.NewString()[:8], []map[string]any{
		{"target_type": "workspace"},
	})
	leaderID := dbfx.Agent(t, "replay-leader-"+uuid.NewString()[:8], runtimeID)
	issueID := dbfx.Issue(t, "replay departed originator issue")
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	})
	leaderTaskID := seedTaskOnIssue(t, leaderID, issueID, runtimeID, originatorID)
	commentID := dbfx.Comment(t, issueID, "[@Worker](mention://agent/"+workerID+") please take this", testutil.Cols{
		"author_type":    "agent",
		"author_id":      leaderID,
		"source_task_id": leaderTaskID,
	})
	issue, err := testHandler.Queries.GetIssue(ctx, util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	return replayFixture{issue: issue, workerID: workerID, runtimeID: runtimeID, commentID: commentID}
}

func (fx replayFixture) queuedWorkerTasks(t *testing.T) int {
	t.Helper()
	var n int
	dbfx.QueryRow(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
	`, fx.issue.ID, fx.workerID).Scan(&n)
	return n
}

func TestReconcileCommentsOnCompletion_DepartedOriginatorGetsNoFollowUp(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	cases := []struct {
		name       string
		originator func(t *testing.T) string
		want       int
	}{
		{"member originator replays", func(*testing.T) string { return testUserID }, 1},
		{"departed originator does not replay", func(t *testing.T) string { return departedUser(t, "Departed replay originator") }, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newReplayFixture(t, tc.originator(t))
			workerTaskID := seedCompletedTaskOnIssueBefore(t, fx.workerID, uuidToString(fx.issue.ID), fx.runtimeID)
			dbfx.Exec(t, `UPDATE agent_task_queue SET coalesced_comment_ids = ARRAY[$2::uuid] WHERE id = $1`, workerTaskID, fx.commentID)
			workerTask, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(workerTaskID))
			if err != nil {
				t.Fatalf("load worker task: %v", err)
			}
			testHandler.reconcileCommentsOnCompletion(ctx, &workerTask)
			if got := fx.queuedWorkerTasks(t); got != tc.want {
				t.Fatalf("queued worker follow-ups = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRetriggerCancelledTaskSurvivors_DepartedOriginatorGetsNoRetrigger(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	cases := []struct {
		name       string
		originator func(t *testing.T) string
		want       int
	}{
		{"member originator retriggers", func(*testing.T) string { return testUserID }, 1},
		{"departed originator does not retrigger", func(t *testing.T) string { return departedUser(t, "Departed retrigger originator") }, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newReplayFixture(t, tc.originator(t))
			cancelledID := dbfx.Task(t, fx.workerID, testutil.Cols{
				"runtime_id":         fx.runtimeID,
				"issue_id":           uuidToString(fx.issue.ID),
				"status":             "cancelled",
				"trigger_comment_id": fx.commentID,
			})
			cancelled, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(cancelledID))
			if err != nil {
				t.Fatalf("load cancelled task: %v", err)
			}
			testHandler.retriggerCancelledTaskSurvivors(ctx, fx.issue, []db.AgentTaskQueue{cancelled}, pgtype.UUID{})
			if got := fx.queuedWorkerTasks(t); got != tc.want {
				t.Fatalf("queued worker retriggers = %d, want %d", got, tc.want)
			}
		})
	}
}
