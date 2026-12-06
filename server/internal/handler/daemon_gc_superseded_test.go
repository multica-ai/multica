package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestBatchIssueGCCheckReportsSupersededTasks(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name, oldStatus, newerStatus          string
		otherAgent, otherIssue, older, triage bool
		want                                  bool
	}{
		{name: "completed successor", oldStatus: "completed", newerStatus: "completed", want: true},
		{name: "running successor", oldStatus: "completed", newerStatus: "running", want: true},
		{name: "dispatched successor", oldStatus: "failed", newerStatus: "dispatched", want: true},
		{name: "waiting successor", oldStatus: "cancelled", newerStatus: "waiting_local_directory", want: true},
		{name: "latest completed", oldStatus: "completed"},
		{name: "queued successor", oldStatus: "completed", newerStatus: "queued"},
		{name: "deferred successor", oldStatus: "completed", newerStatus: "deferred"},
		{name: "failed successor", oldStatus: "completed", newerStatus: "failed"},
		{name: "cancelled successor", oldStatus: "completed", newerStatus: "cancelled"},
		{name: "other agent", oldStatus: "completed", newerStatus: "completed", otherAgent: true},
		{name: "other issue", oldStatus: "completed", newerStatus: "completed", otherIssue: true},
		{name: "older completed", oldStatus: "completed", newerStatus: "completed", older: true},
		{name: "triage cannot supersede execution", oldStatus: "completed", newerStatus: "completed", triage: true},
		{name: "active original", oldStatus: "running", newerStatus: "completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := dbfx.Issue(t, "GC superseded runs")
			runtimeID := dbfx.Runtime(t, "GC runtime")
			agentID := dbfx.Agent(t, "GC agent", runtimeID)
			oldTime := time.Now().Add(-49 * time.Hour)
			oldID := dbfx.Task(t, agentID, testutil.Cols{
				"issue_id": issueID, "status": tc.oldStatus, "created_at": oldTime, "runtime_id": runtimeID,
			})
			taskIDs := []string{oldID}
			if tc.newerStatus != "" {
				newerAgent, newerIssue := agentID, issueID
				if tc.otherAgent {
					newerAgent = dbfx.Agent(t, "Other GC agent", runtimeID)
				}
				if tc.otherIssue {
					newerIssue = dbfx.Issue(t, "Other GC issue")
				}
				newerTime := time.Now().Add(-time.Hour)
				if tc.older {
					newerTime = oldTime.Add(-time.Hour)
				}
				cols := testutil.Cols{"issue_id": newerIssue, "status": tc.newerStatus, "created_at": newerTime, "runtime_id": runtimeID}
				if tc.triage {
					cols["context"] = testutil.Raw(`'{"type":"triage"}'::jsonb`)
				}
				dbfx.Task(t, newerAgent, cols)
			}
			r := newDaemonTokenRequest(http.MethodPost, "/api/daemon/workspaces/"+testWorkspaceID+"/issues/gc-check", map[string]any{
				"issue_ids": []string{issueID}, "task_ids": taskIDs,
			}, testWorkspaceID, "gc-superseded-test")
			r = withURLParam(r, "workspaceId", testWorkspaceID)
			var out struct {
				Issues []batchIssueGCCheckItem `json:"issues"`
			}
			testutil.Call(t, testHandler.BatchIssueGCCheck, r).Want(http.StatusOK).JSON(&out)
			if len(out.Issues) != 1 || out.Issues[0].ID != issueID || !out.Issues[0].Found {
				t.Fatalf("issue result = %+v", out.Issues)
			}
			got := out.Issues[0].SupersededTaskIDs
			if tc.want {
				if len(got) != 1 || got[0] != oldID {
					t.Fatalf("superseded = %v, want only %s", got, oldID)
				}
			} else if len(got) != 0 {
				t.Fatalf("retained task marked superseded: %v", got)
			}
		})
	}
}

func TestBatchIssueGCCheckRejectsInvalidTaskIDs(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, ids := range [][]string{{"not-a-uuid"}, make([]string, maxIssueGCBatchSize+1)} {
		r := newDaemonTokenRequest(http.MethodPost, "/api/daemon/workspaces/"+testWorkspaceID+"/issues/gc-check", map[string]any{
			"issue_ids": []string{}, "task_ids": ids,
		}, testWorkspaceID, "gc-superseded-test")
		r = withURLParam(r, "workspaceId", testWorkspaceID)
		testutil.Call(t, testHandler.BatchIssueGCCheck, r).Want(http.StatusBadRequest)
	}
}
