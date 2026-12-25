package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A run that an agent, a wakeup or an automatic retry started says when its viewer
// asked for the work it continues, so the Inbox can tell a settled mention from an open one.
func TestAgentTaskSnapshotRequestTime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agent := dbfx.Agent(t, "snapshot request time", testRuntimeID)
	issue := dbfx.Issue(t, "snapshot request time")
	otherIssue := dbfx.Issue(t, "snapshot request time, other issue")
	otherUser := dbfx.User(t, "Snapshot Other", "snapshot-request-time@multica.test")

	asked := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	askedLater := asked.Add(30 * time.Minute)
	none := time.Time{}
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
	reply := dbfx.Comment(t, issue, "handing over", testutil.Cols{"author_type": "agent", "author_id": agent, "source_task_id": root, "created_at": asked.Add(time.Minute)})
	rerun := task(testutil.Cols{"trigger_comment_id": reply, "originator_source": "direct_human", "created_at": askedLater})
	ownComment := dbfx.Comment(t, issue, "go on", testutil.Cols{"created_at": asked.Add(-time.Second)})
	newerComment := dbfx.Comment(t, issue, "and this too", testutil.Cols{"created_at": askedLater})
	retried := task(testutil.Cols{"originator_source": "direct_human", "status": "failed", "created_at": asked, "trigger_comment_id": ownComment})
	otherRetried := task(testutil.Cols{"originator_source": "direct_human", "originator_user_id": otherUser, "accountable_user_id": otherUser, "status": "failed", "created_at": asked})
	// B's run failed and its retry is queued. The viewer asks A to go on, and A's
	// handoff comment is folded into that retry: 1h, 50m, 30m and 20m ago.
	askedA := task(testutil.Cols{"originator_source": "direct_human", "created_at": askedLater})
	handoff := dbfx.Comment(t, issue, "B, please take this", testutil.Cols{
		"author_type": "agent", "author_id": agent, "source_task_id": askedA, "created_at": askedLater.Add(10 * time.Minute),
	})
	foldedHandoff := func(over testutil.Cols) testutil.Cols {
		cols := testutil.Cols{
			"retry_of_task_id": retried, "trigger_comment_id": handoff, "delegated_from_task_id": askedA,
			"originator_source": "delegation", "created_at": asked.Add(10 * time.Minute),
		}
		for k, v := range over {
			cols[k] = v
		}
		return cols
	}
	foldedRetry := task(foldedHandoff(nil))
	retryCols := func(of, comment string) testutil.Cols {
		return testutil.Cols{"originator_source": "direct_human", "retry_of_task_id": of, "trigger_comment_id": comment, "created_at": asked.Add(10 * time.Minute)}
	}

	cases := []struct {
		name string
		over testutil.Cols
		want time.Time
	}{
		{"second handoff", testutil.Cols{"delegated_from_task_id": first}, asked},
		{"retry of a handoff", testutil.Cols{"retry_of_task_id": failed}, asked},
		{"wakeup the agent set", testutil.Cols{"delegated_from_task_id": first, "originator_source": "trigger_owner"}, asked},
		{"assignee reacting to the agent's comment", testutil.Cols{"trigger_comment_id": reply, "originator_source": "comment_source"}, asked},
		{"automatic retry of the viewer's own run", retryCols(retried, ownComment), asked},
		{"automatic retry the viewer's newer comment was folded into", retryCols(retried, newerComment), askedLater},
		{"someone else's retry the viewer's newer comment was folded into", retryCols(otherRetried, newerComment), askedLater},
		{"automatic retry another agent's newer handoff was folded into", foldedHandoff(nil), askedLater},
		{"the same, reacting as the assignee", foldedHandoff(testutil.Cols{"originator_source": "comment_source", "delegated_from_task_id": nil}), askedLater},
		{"handoff from that retry", testutil.Cols{"delegated_from_task_id": foldedRetry}, askedLater},
		{"automatic retry of that retry", testutil.Cols{"retry_of_task_id": foldedRetry, "delegated_from_task_id": askedA, "trigger_comment_id": handoff}, askedLater},
		{"automatic retry of a handoff the viewer asked for earlier", testutil.Cols{"retry_of_task_id": failed, "delegated_from_task_id": first, "created_at": askedLater}, asked},
		{"automatic retry whose source is gone", retryCols("00000000-0000-7000-8000-000000000001", ownComment), none},
		{"handoff after the viewer reran an old reply", testutil.Cols{"delegated_from_task_id": rerun}, askedLater},
		{"automatic retry of that rerun", testutil.Cols{"originator_source": "direct_human", "retry_of_task_id": rerun, "trigger_comment_id": reply}, askedLater},
		{"the viewer's own run", testutil.Cols{"originator_source": "direct_human"}, none},
		{"someone else's request", testutil.Cols{"delegated_from_task_id": otherRoot, "originator_user_id": otherUser, "accountable_user_id": otherUser}, none},
		{"a chain that someone else started", testutil.Cols{"delegated_from_task_id": otherRoot}, none},
		{"an automation nobody asked for", testutil.Cols{"delegated_from_task_id": autopilotRoot}, none},
		{"asked for on another issue", testutil.Cols{"delegated_from_task_id": elsewhere}, none},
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
		if c.want.IsZero() {
			if requestedAt != "" {
				t.Errorf("%s: requested_at = %s, want none", c.name, requestedAt)
			}
			continue
		}
		if at, err := time.Parse(time.RFC3339, requestedAt); err != nil || !at.Equal(c.want) {
			t.Errorf("%s: requested_at = %q, want %s", c.name, requestedAt, c.want)
		}
	}
}
