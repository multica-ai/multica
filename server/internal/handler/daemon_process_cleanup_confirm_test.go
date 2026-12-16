package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const piCleanupResult = `{"process_cleanup_capability":"pi-process-cleanup-v1"}`

func confirmProcessCleanup(t *testing.T, taskID string, want int) bool {
	t.Helper()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/process-cleanup-confirmed", nil), "taskId", taskID)
	resp := testutil.Call(t, testHandler.ConfirmTaskProcessCleanup, req).Want(want)
	if want != http.StatusOK {
		return false
	}
	var body struct {
		Confirmed bool `json:"confirmed"`
	}
	resp.JSON(&body)
	return body.Confirmed
}

func processCleanupBlocked(t *testing.T, taskID string) bool {
	t.Helper()
	blocked, err := testHandler.Queries.TaskBlockedByProcessCleanup(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	return blocked
}

// Every failed run keeps fencing until its own leftover processes are
// confirmed; confirming one run never releases another.
func TestProcessCleanupConfirmationLiftsOnlyThatRun(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "confirmed cleanup agent", testRuntimeID)
	issue := dbfx.Issue(t, "confirmed cleanup")
	failed := func(age string) string {
		return dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": testRuntimeID, "issue_id": issue, "status": "failed",
			"failure_reason": "cleanup_unconfirmed", "result": piCleanupResult,
			"started_at":   testutil.Raw("now() - interval '1 hour'"),
			"completed_at": testutil.Raw("now() - interval '" + age + "'"),
		})
	}
	older, newer := failed("2 minutes"), failed("1 minute")
	successor := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "dispatched", "dispatched_at": time.Now().UTC(),
	})

	if !confirmProcessCleanup(t, newer, http.StatusOK) {
		t.Fatal("first confirmation was not recorded")
	}
	if confirmProcessCleanup(t, newer, http.StatusOK) {
		t.Fatal("a replayed confirmation reported a new change")
	}
	if !processCleanupBlocked(t, successor) {
		t.Fatal("confirming the newer run released the older run's fence")
	}
	if !confirmProcessCleanup(t, older, http.StatusOK) {
		t.Fatal("second confirmation was not recorded")
	}
	if processCleanupBlocked(t, successor) {
		t.Fatal("fence remained after every run was confirmed")
	}
	testutil.Call(t, testHandler.StartTask, withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+successor+"/start", nil), "taskId", successor)).Want(http.StatusOK)

	for _, id := range []string{older, newer} {
		var status, reason string
		dbfx.QueryRow(t, `SELECT status, failure_reason FROM agent_task_queue WHERE id=$1`, id).Scan(&status, &reason)
		if status != "failed" || reason != taskfailure.ReasonProcessCleanupUnconfirmed.String() {
			t.Fatalf("confirmation rewrote the original outcome: %s/%s", status, reason)
		}
	}

	// A later cleanup failure fences again on its own.
	failed("0 seconds")
	next := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "dispatched"})
	if !processCleanupBlocked(t, next) {
		t.Fatal("an unconfirmed failure after confirmed ones did not fence")
	}
}

func TestProcessCleanupConfirmationRequiresPiEvidence(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "unconfirmable cleanup agent", testRuntimeID)
	issue := dbfx.Issue(t, "unconfirmable cleanup")
	// Muse workers run remotely; no daemon-side exit check can clear them.
	muse := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "failed",
		"failure_reason": "cleanup_unconfirmed", "result": `{"process_cleanup_capability":"museapp-process-cleanup-v1"}`,
		"completed_at": testutil.Raw("now() - interval '1 minute'"),
	})
	if confirmProcessCleanup(t, muse, http.StatusOK) {
		t.Fatal("confirmed a run without Pi cleanup evidence")
	}
	successor := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "dispatched"})
	if !processCleanupBlocked(t, successor) {
		t.Fatal("an unconfirmable failure stopped fencing")
	}

	// A run whose terminal report has not landed yet asks the daemon to retry.
	running := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "running",
		"started_at": testutil.Raw("now()"), "result": piCleanupResult,
	})
	confirmProcessCleanup(t, running, http.StatusConflict)
}

// A confirmation that lands while the cancellation acknowledgement is still
// outstanding lifts the hold, and a late unconfirmed acknowledgement keeps it
// lifted: the processes were verified gone after that run ended.
func TestProcessCleanupConfirmationBeforeCancelAcknowledgement(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "cancelled cleanup agent", testRuntimeID)
	issue := dbfx.Issue(t, "cancelled cleanup")
	stopping := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "cancelled",
		"started_at":   testutil.Raw("now() - interval '5 minutes'"),
		"completed_at": testutil.Raw("now() - interval '1 minute'"),
		"result":       `{"process_cleanup_capability":"pi-process-cleanup-v1","process_cleanup_pending":true}`,
	})
	successor := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "dispatched"})
	if !processCleanupBlocked(t, successor) {
		t.Fatal("expired acknowledgement did not fence")
	}
	if !confirmProcessCleanup(t, stopping, http.StatusOK) {
		t.Fatal("confirmation was not recorded")
	}
	if processCleanupBlocked(t, successor) {
		t.Fatal("confirmed cancellation still fenced")
	}
	ackCancelled(t, stopping, map[string]any{
		"failure_reason": taskfailure.ReasonProcessCleanupUnconfirmed.String(),
		"error_message":  "Background processes may still be running.",
	})
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, stopping).Scan(&status)
	if status != "failed" {
		t.Fatalf("late acknowledgement status = %s", status)
	}
	if processCleanupBlocked(t, successor) {
		t.Fatal("a late acknowledgement restored a confirmed fence")
	}
}

func TestProcessCleanupConfirmationDaemonOwnership(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	runtimeID := dbfx.Runtime(t, "confirm cleanup runtime", testutil.Cols{"daemon_id": "cleanup-owner-daemon", "provider": "pi"})
	agentID := dbfx.Agent(t, "confirm cleanup owner agent", runtimeID)
	issue := dbfx.Issue(t, "confirm cleanup ownership")
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issue, "status": "failed",
		"failure_reason": "cleanup_unconfirmed", "result": piCleanupResult,
		"completed_at": testutil.Raw("now()"),
	})
	foreign := withURLParam(newDaemonTokenRequest(http.MethodPost, "/", nil, testWorkspaceID, "other-daemon"), "taskId", failed)
	if code := testutil.Call(t, testHandler.ConfirmTaskProcessCleanup, foreign).Code; code == http.StatusOK {
		t.Fatal("another daemon confirmed this runtime's cleanup")
	}
	var confirmed bool
	dbfx.QueryRow(t, `SELECT COALESCE(result->>'process_cleanup_confirmed'='true', false) FROM agent_task_queue WHERE id=$1`, failed).Scan(&confirmed)
	if confirmed {
		t.Fatal("a rejected request recorded a confirmation")
	}
	owner := withURLParam(newDaemonTokenRequest(http.MethodPost, "/", nil, testWorkspaceID, "cleanup-owner-daemon"), "taskId", failed)
	testutil.Call(t, testHandler.ConfirmTaskProcessCleanup, owner).Want(http.StatusOK)
}

func TestClaimMarksManualRerun(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	for _, tc := range []struct {
		name  string
		rerun bool
		retry bool
		want  bool
	}{
		{name: "automatic"},
		{name: "manual rerun", rerun: true, want: true},
		{name: "retry of a rerun", rerun: true, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID := dbfx.Runtime(t, "manual rerun runtime")
			agentID := dbfx.Agent(t, "manual rerun agent", runtimeID)
			issue := dbfx.Issue(t, "manual rerun claim")
			source := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "failed", "completed_at": testutil.Raw("now()")})
			cols := testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "queued"}
			if tc.rerun {
				cols["rerun_of_task_id"] = source
			}
			if tc.retry {
				cols["retry_of_task_id"] = source
			}
			dbfx.Task(t, agentID, cols)
			var wire struct {
				Task *struct {
					ManualRerun bool `json:"manual_rerun"`
				} `json:"task"`
			}
			claimForRuntimeExpecting(t, testHandler, runtimeID, "", http.StatusOK).JSON(&wire)
			if wire.Task == nil || wire.Task.ManualRerun != tc.want {
				t.Fatalf("claimed task = %+v, want manual_rerun=%v", wire.Task, tc.want)
			}
		})
	}
}
