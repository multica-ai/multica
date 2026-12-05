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

func findSnapshotTask(t *testing.T, h *Handler, userID, taskID string) (AgentTaskResponse, bool) {
	t.Helper()
	req := asUser(newRequest(http.MethodGet, "/api/agent-task-snapshot", nil), userID)
	var tasks []AgentTaskResponse
	testutil.Call(t, h.ListWorkspaceAgentTaskSnapshot, req).Want(http.StatusOK).JSON(&tasks)
	i := slices.IndexFunc(tasks, func(task AgentTaskResponse) bool { return task.ID == taskID })
	if i < 0 {
		return AgentTaskResponse{}, false
	}
	return tasks[i], true
}

// Working-agent presence and the agent task snapshot read the replica when one
// is configured, and still answer from primary when it is unreachable.
func TestAgentPresenceReadsFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ReplicaPresenceAgent", []byte("[]"))
	issueID := dbfx.Issue(t, "replica presence issue")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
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
		// Roles each presence read is routed to, in order.
		roles []string
	}{
		{name: "replica", replica: recording, roles: []string{"replica"}},
		{name: "unreachable replica", replica: unreachable, roles: []string{"replica", "primary"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			routes := &readRouteRecorder{}
			// Each endpoint starts with a closed circuit, so its first read on
			// the replica is not skipped because an earlier endpoint failed.
			freshSelector := func() { h.ReadSelector = dbreader.New(h.Queries, tc.replica, routes) }

			freshSelector()
			if ids, found := listWorkingAgentIssues(t, &h, testUserID, agentID); !found || !slices.Contains(ids, issueID) {
				t.Fatalf("working agent found=%v issue_ids=%v; want the agent working on %s", found, ids, issueID)
			}
			freshSelector()
			if task, found := findSnapshotTask(t, &h, testUserID, taskID); !found || task.Status != "running" {
				t.Fatalf("snapshot task found=%v status=%q; want running task %s", found, task.Status, taskID)
			}

			var want []string
			for _, business := range []string{"working_agents", "agent_task_snapshot"} {
				for _, role := range tc.roles {
					want = append(want, business+"/"+role)
				}
			}
			got := slices.DeleteFunc(slices.Clone(routes.routes), func(route string) bool {
				return !strings.HasPrefix(route, "working_agents/") && !strings.HasPrefix(route, "agent_task_snapshot/")
			})
			if !slices.Equal(got, want) {
				t.Fatalf("routes = %v, want %v", got, want)
			}
		})
	}

	ran := recording.ran()
	for _, name := range []string{"ListWorkspaceWorkingAgents", "ListWorkspaceAgentTaskSnapshot"} {
		if !slices.Contains(ran, name) {
			t.Errorf("%s did not run on the replica; replica ran %v", name, ran)
		}
	}
}

// A replica that has not replayed an issue's move into a private project still
// returns the run on it. Project access is resolved on primary, so a member
// who cannot see the project gets neither the issue nor the run's content.
func TestAgentPresenceFromLaggingReplicaHidesPrivateProjectIssue(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	f := newPrivateProjectFixture(t)
	agentID := createHandlerTestAgent(t, f.marker+"-replica-worker", []byte("[]"))
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":      f.publicIssue,
		"runtime_id":    handlerTestRuntimeID(t),
		"status":        "running",
		"dispatched_at": testutil.Raw("now()"),
		"started_at":    testutil.Raw("now()"),
		"result":        testutil.Raw(`'{"output":"secret result"}'::jsonb`),
	})

	// A snapshot taken before the move stands in for the lagging replica. Its
	// first statement fixes the snapshot.
	replica, err := testPool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = replica.Rollback(context.Background()) })
	if _, err := replica.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("fix replica snapshot: %v", err)
	}
	dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, f.projectID, f.publicIssue)

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)

	if ids, found := listWorkingAgentIssues(t, &h, f.outsider, agentID); !found || slices.Contains(ids, f.publicIssue) {
		t.Errorf("outsider working agent found=%v issue_ids=%v; want the agent without the moved issue", found, ids)
	}
	if ids, found := listWorkingAgentIssues(t, &h, f.insider, agentID); !found || !slices.Contains(ids, f.publicIssue) {
		t.Errorf("insider working agent found=%v issue_ids=%v; want the moved issue", found, ids)
	}
	task, found := findSnapshotTask(t, &h, f.outsider, taskID)
	if !found || !task.Restricted || task.Result != nil || task.IssueID != "" {
		t.Errorf("outsider snapshot task found=%v restricted=%v result=%v issue=%q; want a redacted run",
			found, task.Restricted, task.Result, task.IssueID)
	}
}
