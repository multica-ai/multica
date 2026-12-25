package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A run that an agent or a wakeup started says when its viewer asked for the
// work it continues, so the Inbox can tell a settled mention from an open one.
func TestAgentTaskSnapshotRequestTime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agent := dbfx.Agent(t, "snapshot request time", testRuntimeID)
	issue := dbfx.Issue(t, "snapshot request time")
	otherIssue := dbfx.Issue(t, "snapshot request time, other issue")
	otherUser := dbfx.User(t, "Snapshot Other", "snapshot-request-time@multica.test")

	asked := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	task := func(over testutil.Cols) string {
		t.Helper()
		cols := testutil.Cols{
			"issue_id": issue, "runtime_id": testRuntimeID, "status": "completed",
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
			"originator_source": "delegation",
		}
		for k, v := range over {
			cols[k] = v
		}
		return dbfx.Task(t, agent, cols)
	}
	root := task(testutil.Cols{"originator_source": "direct_human", "created_at": asked})
	first := task(testutil.Cols{"delegated_from_task_id": root})
	failed := task(testutil.Cols{"delegated_from_task_id": first, "status": "failed"})
	otherRoot := task(testutil.Cols{"originator_source": "direct_human", "originator_user_id": otherUser, "accountable_user_id": otherUser, "created_at": asked})
	autopilotRoot := task(testutil.Cols{"originator_source": "trigger_owner", "created_at": asked})
	elsewhere := task(testutil.Cols{"originator_source": "direct_human", "issue_id": otherIssue, "created_at": asked})
	reply := dbfx.Comment(t, issue, "handing over", testutil.Cols{"author_type": "agent", "author_id": agent, "source_task_id": root})

	cases := []struct {
		name string
		over testutil.Cols
		want bool
	}{
		{"second handoff", testutil.Cols{"delegated_from_task_id": first}, true},
		{"retry of a handoff", testutil.Cols{"retry_of_task_id": failed}, true},
		{"wakeup the agent set", testutil.Cols{"delegated_from_task_id": first, "originator_source": "trigger_owner"}, true},
		{"assignee reacting to the agent's comment", testutil.Cols{"trigger_comment_id": reply, "originator_source": "comment_source"}, true},
		{"the viewer's own run", testutil.Cols{"originator_source": "direct_human"}, false},
		{"someone else's request", testutil.Cols{"delegated_from_task_id": otherRoot, "originator_user_id": otherUser, "accountable_user_id": otherUser}, false},
		{"a chain that someone else started", testutil.Cols{"delegated_from_task_id": otherRoot}, false},
		{"an automation nobody asked for", testutil.Cols{"delegated_from_task_id": autopilotRoot}, false},
		{"asked for on another issue", testutil.Cols{"delegated_from_task_id": elsewhere}, false},
	}
	ids := make([]string, len(cases))
	for i, c := range cases {
		c.over["status"] = "running"
		ids[i] = task(c.over)
	}

	var tasks []AgentTaskResponse
	testutil.Call(t, testHandler.ListWorkspaceAgentTaskSnapshot, newRequest(http.MethodGet, "/api/agent-task-snapshot", nil)).
		Want(http.StatusOK).JSON(&tasks)
	got := map[string]string{}
	for _, task := range tasks {
		if task.Attribution != nil {
			got[task.ID] = task.Attribution.RequestedAt
		}
	}
	for i, c := range cases {
		requestedAt, found := got[ids[i]]
		if !found {
			t.Errorf("%s: not in the snapshot", c.name)
			continue
		}
		if !c.want {
			if requestedAt != "" {
				t.Errorf("%s: requested_at = %s, want none", c.name, requestedAt)
			}
			continue
		}
		if at, err := time.Parse(time.RFC3339, requestedAt); err != nil || !at.Equal(asked) {
			t.Errorf("%s: requested_at = %q, want %s", c.name, requestedAt, asked)
		}
	}
}
