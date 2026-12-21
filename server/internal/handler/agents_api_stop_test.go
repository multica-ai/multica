package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestIssueAgentsAPIStopWaitsForBridgeConfirmation(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "stop-confirmation", testutil.Cols{"provider": "agents_api"})
	agentID := dbfx.Agent(t, "stop-confirmation", runtimeID)
	issueID := dbfx.Issue(t, "stop-confirmation")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID, "session_id": "session-a", "status": "running",
		"started_at": testutil.Raw("now() - interval '1 day'"),
	})
	type result struct {
		Status string `json:"status"`
		Stop   string `json:"agents_api_stop"`
	}
	assertStop := func(got result, status, stop string) {
		t.Helper()
		if got.Status != status || got.Stop != stop {
			t.Fatalf("got %+v, want status %q, stop %q", got, status, stop)
		}
	}
	stop := func(status, expected string) {
		t.Helper()
		path := "/api/issues/" + issueID + "/tasks/" + taskID + "/cancel"
		req := testutil.WithURLParams(newRequest(http.MethodPost, path, nil), "id", issueID, "taskId", taskID)
		var got result
		testutil.Call(t, testHandler.CancelTask, req).Want(http.StatusOK).JSON(&got)
		assertStop(got, status, expected)
	}
	status := func(expected, stop string) {
		t.Helper()
		path := "/api/daemon/tasks/" + taskID + "/status"
		req := testutil.WithURLParams(newOwnerDaemonRequest(http.MethodGet, path, nil), "taskId", taskID)
		var got result
		testutil.Call(t, testHandler.GetTaskStatus, req).Want(http.StatusOK).JSON(&got)
		assertStop(got, expected, stop)
		runs := []struct {
			ID string `json:"id"`
			result
		}{}
		runsResponse(t, issueID, "view=timeline").Want(http.StatusOK).JSON(&runs)
		if len(runs) != 1 || runs[0].ID != taskID {
			t.Fatalf("wrong issue timeline rows: %+v", runs)
		}
		assertStop(runs[0].result, expected, stop)
	}
	assertCancellationActivity := func(expected int) {
		t.Helper()
		var count, attributed int
		err := dbfx.Pool.QueryRow(t.Context(), `
			SELECT count(*), count(*) FILTER (WHERE actor_type = 'member' AND actor_id = $3)
			FROM activity_log
			WHERE issue_id = $1 AND action = 'task_cancelled' AND details->>'task_id' = $2
		`, parseUUID(issueID), taskID, parseUUID(testUserID)).Scan(&count, &attributed)
		if err != nil || count != expected || attributed != expected {
			t.Fatalf("cancellation activity = %d (%d attributed), want %d: %v", count, attributed, expected, err)
		}
	}
	report := func(stop, session string, code int) {
		t.Helper()
		req := daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/cancel-ack", taskID,
			map[string]any{"agents_api_stop": stop, "session_id": session})
		testutil.Call(t, testHandler.AckTaskCancelled, req).Want(code)
	}

	stop("running", "stopping")
	stop("running", "stopping")
	status("running", "stopping")
	ackCancelled(t, taskID, map[string]any{}) // A legacy acknowledgement is not remote confirmation.
	report("confirmed", "some-other-session", http.StatusConflict)
	report("unconfirmed", "session-a", http.StatusOK)
	stop("running", "unconfirmed")
	status("running", "unconfirmed")

	stalePin := daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/session", taskID,
		map[string]any{"session_id": "some-other-session"})
	testutil.Call(t, testHandler.PinTaskSession, stalePin).Want(http.StatusNoContent)
	complete := daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/complete", taskID, map[string]any{"session_id": "session-a"})
	testutil.Call(t, testHandler.CompleteTask, complete).Want(http.StatusConflict)
	if _, err := testHandler.TaskService.RecoverOrphanedTasksForRuntime(t.Context(), parseUUID(runtimeID)); err != nil {
		t.Fatal(err)
	}
	status("running", "unconfirmed")
	assertCancellationActivity(0)
	report("confirmed", "session-a", http.StatusOK)
	report("confirmed", "session-a", http.StatusOK)
	stop("cancelled", "confirmed")
	status("cancelled", "confirmed")
	assertCancellationActivity(1)
	row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil || row.SessionID.String != "session-a" || row.CancelledByID != parseUUID(testUserID) || !row.CompletedAt.Valid {
		t.Fatalf("wrong durable cancellation: %+v, %v", row, err)
	}
}
