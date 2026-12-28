package handler

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func listWorkingAgentIssues(t *testing.T, h *Handler, userID, agentID string) (issueIDs []string, found bool) {
	t.Helper()
	req := asUser(newRequest(http.MethodGet, "/api/working-agents?type=issue", nil), userID)
	var agents []WorkspaceWorkingAgent
	testutil.Call(t, h.ListWorkspaceWorkingAgents, req).Want(http.StatusOK).JSON(&agents)
	for _, a := range agents {
		if a.ID == agentID {
			return a.IssueIDs, true
		}
	}
	return nil, false
}

// beginLaggingReplica returns a read-only snapshot of the test database that
// stands in for a replica which has not replayed anything written after this
// call. Its first statement fixes the snapshot.
func beginLaggingReplica(t *testing.T) pgx.Tx {
	t.Helper()
	ctx := context.Background()
	replica, err := testPool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = replica.Rollback(context.Background()) })
	if _, err := replica.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("fix replica snapshot: %v", err)
	}
	return replica
}

// Working-agent presence reads the replica when one is configured, and still
// answers from primary when it is unreachable.
func TestWorkingAgentsReadFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ReplicaPresenceAgent", []byte("[]"))
	issueID := dbfx.Issue(t, "replica presence issue")
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":    handlerTestRuntimeID(t),
		"issue_id":      issueID,
		"status":        "running",
		"dispatched_at": testutil.Raw("now()"),
		"started_at":    testutil.Raw("now()"),
	})

	unreachable, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(unreachable.Close)
	recording := &queryRecordingReplica{Pool: testPool}

	for _, tc := range []struct {
		name    string
		replica dbreader.ReplicaPool
		// Roles the working-agents read is routed to, in order.
		roles []string
	}{
		{name: "replica", replica: recording, roles: []string{"replica"}},
		{name: "unreachable replica", replica: unreachable, roles: []string{"replica", "primary"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			routes := &readRouteRecorder{}
			h.ReadSelector = dbreader.New(h.Queries, tc.replica, routes)
			if ids, found := listWorkingAgentIssues(t, &h, testUserID, agentID); !found || !slices.Contains(ids, issueID) {
				t.Fatalf("working agent found=%v issue_ids=%v; want the agent working on %s", found, ids, issueID)
			}
			var want []string
			for _, role := range tc.roles {
				want = append(want, "working_agents/"+role)
			}
			got := slices.DeleteFunc(slices.Clone(routes.routes), func(route string) bool {
				return !strings.HasPrefix(route, "working_agents/")
			})
			if !slices.Equal(got, want) {
				t.Fatalf("routes = %v, want %v", got, want)
			}
		})
	}

	if !slices.Contains(recording.ran(), "ListWorkspaceWorkingAgents") {
		t.Errorf("ListWorkspaceWorkingAgents did not run on the replica; replica ran %v", recording.ran())
	}
}

// A replica that has not replayed an issue's move into a private project still
// returns the agent's work on it. Project access is resolved on primary, so a
// member who cannot see the project does not get the issue.
func TestWorkingAgentsFromLaggingReplicaHidePrivateProjectIssue(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	agentID := createHandlerTestAgent(t, f.marker+"-replica-worker", []byte("[]"))
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":      f.publicIssue,
		"runtime_id":    handlerTestRuntimeID(t),
		"status":        "running",
		"dispatched_at": testutil.Raw("now()"),
		"started_at":    testutil.Raw("now()"),
	})

	replica := beginLaggingReplica(t)
	dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, f.projectID, f.publicIssue)

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	if ids, found := listWorkingAgentIssues(t, &h, f.outsider, agentID); !found || slices.Contains(ids, f.publicIssue) {
		t.Errorf("outsider working agent found=%v issue_ids=%v; want the agent without the moved issue", found, ids)
	}
	if ids, found := listWorkingAgentIssues(t, &h, f.insider, agentID); !found || !slices.Contains(ids, f.publicIssue) {
		t.Errorf("insider working agent found=%v issue_ids=%v; want the moved issue", found, ids)
	}
}

// The agent task snapshot carries each agent's latest run output, so it must
// not be served by a replica that has not replayed the purge of that output.
func TestAgentTaskSnapshotDoesNotServePurgedOutputFromLaggingReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ReplicaSnapshotPurgeAgent", []byte("[]"))
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":   handlerTestRuntimeID(t),
		"status":       "completed",
		"completed_at": testutil.Raw("now()"),
		"result":       testutil.Raw(`'{"output":"purged output"}'::jsonb`),
	})

	replica := beginLaggingReplica(t)
	dbfx.Exec(t, `
		UPDATE agent_task_queue
		SET transcript_purged_at = now(), transcript_purged_by = $2, result = result - 'output'
		WHERE id = $1
	`, taskID, testUserID)

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	var tasks []AgentTaskResponse
	testutil.Call(t, h.ListWorkspaceAgentTaskSnapshot, newRequest(http.MethodGet, "/api/agent-task-snapshot", nil)).
		Want(http.StatusOK).JSON(&tasks)
	i := slices.IndexFunc(tasks, func(task AgentTaskResponse) bool { return task.ID == taskID })
	if i < 0 {
		t.Fatalf("run %s missing from the snapshot of %d tasks", taskID, len(tasks))
	}
	if result, _ := tasks[i].Result.(map[string]any); result["output"] != nil || tasks[i].TranscriptPurgedAt == nil {
		t.Fatalf("snapshot run result=%v transcript_purged_at=%v; want the purged run", tasks[i].Result, tasks[i].TranscriptPurgedAt)
	}
}

// A replica that has not replayed the deletion of private issues still returns
// the work on them. Only issues primary confirms visible are named, and a
// parent primary no longer has answers empty, so a member who cannot see the
// project learns nothing about them.
func TestWorkingAgentsFromLaggingReplicaHideDeletedPrivateIssues(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	child := dbfx.Issue(t, f.marker+" secret child", testutil.Cols{"project_id": f.projectID, "parent_issue_id": f.secretIssue})
	agentID := createHandlerTestAgent(t, f.marker+"-deleted-worker", []byte("[]"))
	for _, issueID := range []string{f.secretIssue, child} {
		dbfx.Task(t, agentID, testutil.Cols{
			"issue_id":      issueID,
			"runtime_id":    handlerTestRuntimeID(t),
			"status":        "running",
			"dispatched_at": testutil.Raw("now()"),
			"started_at":    testutil.Raw("now()"),
		})
	}

	replica := beginLaggingReplica(t)
	dbfx.Exec(t, testutil.DeleteIssuesWhere(`id = ANY($1::uuid[])`), []string{f.secretIssue, child})

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	if ids, _ := listWorkingAgentIssues(t, &h, f.outsider, agentID); slices.Contains(ids, f.secretIssue) || slices.Contains(ids, child) {
		t.Errorf("outsider issue_ids = %v; want neither deleted private issue", ids)
	}
	req := asUser(newRequest(http.MethodGet, "/api/working-agents?type=issue&parent="+f.secretIssue, nil), f.outsider)
	var agents []WorkspaceWorkingAgent
	testutil.Call(t, h.ListWorkspaceWorkingAgents, req).Want(http.StatusOK).JSON(&agents)
	if len(agents) != 0 {
		t.Errorf("outsider working agents under the deleted parent = %+v; want none", agents)
	}
}
