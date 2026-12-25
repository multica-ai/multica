package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

func failWithCleanupCheck(t *testing.T, taskID string) {
	t.Helper()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/fail", map[string]any{
		"error": "pi process cleanup unconfirmed", "failure_reason": "cleanup_unconfirmed", "process_cleanup_check": true,
	}), "taskId", taskID)
	testutil.Call(t, testHandler.FailTask, req).Want(http.StatusOK)
}

func processCleanupHeld(t *testing.T, taskID string) bool {
	t.Helper()
	held, err := testHandler.Queries.TaskHeldByProcessCleanupCheck(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	return held
}

func claimOnRuntime(t *testing.T, runtimeID string) string {
	t.Helper()
	task, err := testHandler.TaskService.ClaimTaskForRuntime(t.Context(), parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	if task == nil {
		return ""
	}
	return uuidToString(task.ID)
}

// While the daemon checks a failed run's leftover processes, later automatic
// work stays queued without holding capacity, and starts once the daemon
// confirms the exit.
func TestProcessCleanupCheckHoldsLaterWorkInTheQueue(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	runtimeID := dbfx.Runtime(t, "cleanup check runtime", testutil.Cols{"max_concurrent_tasks": 1})
	agentID := dbfx.Agent(t, "cleanup check agent", runtimeID, testutil.Cols{"max_concurrent_tasks": 1})
	issue := dbfx.Issue(t, "cleanup check")
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issue, "status": "running", "result": piCleanupResult,
		"started_at": testutil.Raw("now() - interval '1 hour'"),
	})
	failWithCleanupCheck(t, failed)

	later := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "later work"), "status": "queued"})
	if processCleanupBlocked(t, later) || !processCleanupHeld(t, later) {
		t.Fatal("a pending check must hold, not fence, later work")
	}
	// Held work takes no capacity: another agent on the runtime still runs.
	other := dbfx.Agent(t, "cleanup check neighbour", runtimeID)
	neighbour := dbfx.Task(t, other, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "queued"})
	if got := claimOnRuntime(t, runtimeID); got != neighbour {
		t.Fatalf("claimed %q, want the other agent's task %s", got, neighbour)
	}
	if got := claimOnRuntime(t, runtimeID); got != "" {
		t.Fatalf("claimed held task %s", got)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, neighbour)

	// A run dispatched before the hold appeared goes back to the queue.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='dispatched', dispatched_at=now() WHERE id=$1`, later)
	testutil.Call(t, testHandler.StartTask, withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+later+"/start", nil), "taskId", later)).Want(http.StatusConflict)
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, later).Scan(&status)
	if status != "queued" {
		t.Fatalf("held start left the task %s", status)
	}

	if !confirmProcessCleanup(t, failed, http.StatusOK) {
		t.Fatal("confirmation was not recorded")
	}
	if processCleanupHeld(t, later) || processCleanupBlocked(t, later) {
		t.Fatal("confirmed check still held later work")
	}
	if got := claimOnRuntime(t, runtimeID); got != later {
		t.Fatalf("claimed %q after confirmation, want %s", got, later)
	}
}

// A manual rerun crosses a pending check like it crosses the fence, and its
// success releases the agent's other work at once.
func TestProcessCleanupCheckManualRerunCrosses(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	runtimeID := dbfx.Runtime(t, "cleanup check manual runtime")
	agentID := dbfx.Agent(t, "cleanup check manual agent", runtimeID)
	issue := dbfx.Issue(t, "cleanup check manual")
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issue, "status": "running", "result": piCleanupResult,
		"started_at": testutil.Raw("now() - interval '1 hour'"),
	})
	failWithCleanupCheck(t, failed)
	automatic := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "automatic"), "status": "queued", "created_at": testutil.Raw("now() - interval '1 second'")})
	manual := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issue, "status": "queued", "rerun_of_task_id": failed, "initiator_user_id": testUserID,
	})
	if processCleanupHeld(t, manual) {
		t.Fatal("a manual rerun waited for the check")
	}
	if got := claimOnRuntime(t, runtimeID); got != manual {
		t.Fatalf("claimed %q, want the manual rerun %s", got, manual)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, manual)
	if processCleanupHeld(t, automatic) || processCleanupBlocked(t, automatic) {
		t.Fatal("successful manual recovery did not release held work")
	}
}

// When the check window ends unconfirmed, the ordinary fence applies again.
func TestProcessCleanupCheckExpiresIntoTheFence(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "expired check agent", testRuntimeID)
	issue := dbfx.Issue(t, "expired check")
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "running", "result": piCleanupResult,
		"started_at": testutil.Raw("now() - interval '1 hour'"),
	})
	failWithCleanupCheck(t, failed)
	var until time.Time
	dbfx.QueryRow(t, `SELECT (result->>'process_cleanup_check_until')::timestamptz FROM agent_task_queue WHERE id=$1`, failed).Scan(&until)
	if d := time.Until(until); d < 25*time.Minute || d > 35*time.Minute {
		t.Fatalf("check window ends in %v", d)
	}
	successor := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "dispatched"})
	dbfx.Exec(t, `UPDATE agent_task_queue SET result = result || jsonb_build_object('process_cleanup_check_until', now() - interval '1 second') WHERE id=$1`, failed)
	if processCleanupHeld(t, successor) || !processCleanupBlocked(t, successor) {
		t.Fatal("an expired check did not fall back to the fence")
	}
}

// Only a Pi cleanup failure can carry a pending check, and the cancel path
// records it like the failure report does.
func TestProcessCleanupCheckMarking(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "cleanup check marking agent", testRuntimeID)
	issue := dbfx.Issue(t, "cleanup check marking")
	checkUntil := func(id string) bool {
		var marked bool
		dbfx.QueryRow(t, `SELECT result ? 'process_cleanup_check_until' FROM agent_task_queue WHERE id=$1`, id).Scan(&marked)
		return marked
	}
	muse := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "running",
		"result": `{"process_cleanup_capability":"museapp-process-cleanup-v1"}`, "started_at": testutil.Raw("now()"),
	})
	failWithCleanupCheck(t, muse)
	if checkUntil(muse) {
		t.Fatal("marked a pending check without Pi cleanup evidence")
	}
	cancelled := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "cancelled",
		"started_at": testutil.Raw("now() - interval '1 minute'"), "completed_at": testutil.Raw("now()"),
		"result": `{"process_cleanup_capability":"pi-process-cleanup-v1","process_cleanup_pending":true}`,
	})
	ackCancelled(t, cancelled, map[string]any{
		"process_cleanup_confirmed": false, "process_cleanup_check": true,
		"failure_reason": taskfailure.ReasonProcessCleanupUnconfirmed.String(), "error_message": "processes still active",
	})
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, cancelled).Scan(&status)
	if status != "failed" || !checkUntil(cancelled) {
		t.Fatalf("cancelled run: status=%s marked=%v", status, checkUntil(cancelled))
	}
}

// Whatever "now" the start sees, a run inside or just past its check window
// is either held or fenced; it never slips through as the window ends.
func TestProcessCleanupStartGateAtWindowEnd(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "window end agent", testRuntimeID)
	issue := dbfx.Issue(t, "window end")
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "failed",
		"failure_reason": "cleanup_unconfirmed", "result": piCleanupResult,
		"completed_at": testutil.Raw("now() - interval '1 minute'"),
	})
	successor := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "dispatched"})
	for i := range 200 {
		// Expire the window within microseconds of the gate's own clock.
		dbfx.Exec(t, `UPDATE agent_task_queue SET result = result || jsonb_build_object('process_cleanup_check_until', clock_timestamp() + make_interval(secs => $2::double precision)) WHERE id=$1`,
			failed, float64(i%20)/10000)
		blocked, held, err := testHandler.processCleanupStartGate(t.Context(), parseUUID(successor))
		if err != nil {
			t.Fatal(err)
		}
		if !blocked && !held {
			t.Fatalf("iteration %d: an unconfirmed run neither held nor fenced its successor", i)
		}
	}
}

// A start held while parked for its local directory goes back to the queue;
// when a newer task took its pending slot meanwhile, it is deferred instead
// and queued again once that slot frees.
func TestProcessCleanupHoldRequeuesLocalDirectoryWaiters(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	runtimeID := dbfx.Runtime(t, "local directory hold runtime")
	agentID := dbfx.Agent(t, "local directory hold agent", runtimeID)
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "earlier"), "status": "running", "result": piCleanupResult,
		"started_at": testutil.Raw("now() - interval '1 hour'"),
	})
	failWithCleanupCheck(t, failed)
	start := func(id string) {
		t.Helper()
		testutil.Call(t, testHandler.StartTask, withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+id+"/start", nil), "taskId", id)).Want(http.StatusConflict)
	}
	state := func(id string) (status string, reason bool) {
		t.Helper()
		dbfx.QueryRow(t, `SELECT status, wait_reason IS NOT NULL FROM agent_task_queue WHERE id=$1`, id).Scan(&status, &reason)
		return status, reason
	}
	waiter := func(issue string) string {
		return dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "issue_id": issue, "status": "waiting_local_directory",
			"dispatched_at": testutil.Raw("now()"), "wait_reason": "project",
		})
	}

	free := waiter(dbfx.Issue(t, "free slot"))
	start(free)
	if status, reason := state(free); status != "queued" || reason {
		t.Fatalf("held waiter = %s (wait reason kept: %v)", status, reason)
	}

	issue := dbfx.Issue(t, "taken slot")
	taken := waiter(issue)
	newer := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "queued"})
	start(taken)
	if status, _ := state(taken); status != "deferred" {
		t.Fatalf("held waiter with a taken slot = %s, want deferred", status)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, newer)
	if _, err := testHandler.Queries.PromoteDueDeferredTasksForRuntime(t.Context(), parseUUID(runtimeID)); err != nil {
		t.Fatal(err)
	}
	if status, _ := state(taken); status != "queued" {
		t.Fatalf("freed waiter = %s, want queued", status)
	}
	if !processCleanupHeld(t, taken) {
		t.Fatal("the requeued waiter is no longer held")
	}
}

// Deleting a chat keeps every process-cleanup marker on its runs, so a
// pending check keeps holding instead of turning into a fence.
func TestChatPurgeKeepsProcessCleanupMarkers(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	agentID := dbfx.Agent(t, "purged chat agent", testRuntimeID)
	chat := dbfx.ChatSession(t, agentID)
	run := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": testRuntimeID, "chat_session_id": chat, "status": "failed", "failure_reason": "cleanup_unconfirmed",
		"completed_at": testutil.Raw("now()"),
		"result": testutil.Raw(`jsonb_build_object('output', 'private', 'process_cleanup_capability', 'pi-process-cleanup-v1',
			'process_cleanup_confirmed', false, 'process_cleanup_check_until', now() + interval '30 minutes')`),
	})
	if _, err := testHandler.Queries.PurgeChatSessionTaskContent(t.Context(), db.PurgeChatSessionTaskContentParams{
		ChatSessionID: parseUUID(chat), PurgedBy: parseUUID(testUserID),
	}); err != nil {
		t.Fatal(err)
	}
	var output, capability, checkUntil bool
	dbfx.QueryRow(t, `SELECT result ? 'output', result ? 'process_cleanup_capability', result ? 'process_cleanup_check_until' FROM agent_task_queue WHERE id=$1`, run).
		Scan(&output, &capability, &checkUntil)
	if output || !capability || !checkUntil {
		t.Fatalf("purge kept output=%v capability=%v check_until=%v", output, capability, checkUntil)
	}
}

// A channel task claimed after its media bound still carries the
// media-pending marker. Deferring it must drop the marker, or the deferred row
// would collide with the newer task in the pending-slot index.
func TestProcessCleanupHoldDefersChannelMediaWaiter(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	runtimeID := dbfx.Runtime(t, "media waiter runtime")
	agentID := dbfx.Agent(t, "media waiter agent", runtimeID)
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "earlier"), "status": "running", "result": piCleanupResult,
		"started_at": testutil.Raw("now() - interval '1 hour'"),
	})
	failWithCleanupCheck(t, failed)
	issue := dbfx.Issue(t, "channel media")
	waiter := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issue, "status": "waiting_local_directory",
		"dispatched_at": testutil.Raw("now()"), "context": `{"channel_issue_media_pending":true}`,
	})
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "queued"})
	testutil.Call(t, testHandler.StartTask, withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+waiter+"/start", nil), "taskId", waiter)).Want(http.StatusConflict)
	var status string
	var marker bool
	dbfx.QueryRow(t, `SELECT status, context ? 'channel_issue_media_pending' FROM agent_task_queue WHERE id=$1`, waiter).Scan(&status, &marker)
	if status != "deferred" || marker {
		t.Fatalf("media waiter = %s (marker kept: %v)", status, marker)
	}
}

// The wait for a fresh cancellation's acknowledgement returns a task parked
// for its local directory to the queue too.
func TestProcessCleanupPendingRequeuesLocalDirectoryWaiter(t *testing.T) {
	if testHandler == nil {
		t.Fatal("PostgreSQL is required")
	}
	runtimeID := dbfx.Runtime(t, "pending waiter runtime")
	agentID := dbfx.Agent(t, "pending waiter agent", runtimeID)
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "stopping"), "status": "cancelled",
		"started_at": testutil.Raw("now() - interval '1 minute'"), "completed_at": testutil.Raw("now()"),
		"result": `{"process_cleanup_capability":"pi-process-cleanup-v1","process_cleanup_pending":true}`,
	})
	waiter := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "waiting"), "status": "waiting_local_directory",
		"dispatched_at": testutil.Raw("now()"), "wait_reason": "project",
	})
	testutil.Call(t, testHandler.StartTask, withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+waiter+"/start", nil), "taskId", waiter)).Want(http.StatusConflict)
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, waiter).Scan(&status)
	if status != "queued" {
		t.Fatalf("waiter = %s, want queued", status)
	}
}

// A task enqueued while the requeue runs can take the pending slot after the
// requeue's snapshot. The requeue retries once and defers instead of failing.
func TestProcessCleanupRequeueRetriesAConcurrentEnqueue(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Fatal("PostgreSQL is required")
	}
	ctx := t.Context()
	runtimeID := dbfx.Runtime(t, "racing waiter runtime")
	agentID := dbfx.Agent(t, "racing waiter agent", runtimeID)
	failed := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "earlier"), "status": "running", "result": piCleanupResult,
		"started_at": testutil.Raw("now() - interval '1 hour'"),
	})
	failWithCleanupCheck(t, failed)
	issue := dbfx.Issue(t, "racing slot")
	waiter := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issue, "status": "waiting_local_directory", "dispatched_at": testutil.Raw("now()"),
	})

	// Park the first requeue attempt on an advisory lock the test holds.
	key := time.Now().UnixNano()
	gate, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Release()
	if _, err := gate.Exec(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		t.Fatal(err)
	}
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			_, _ = gate.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, key)
		}
	}
	defer unlock()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	functionName, triggerName := "mul11115_requeue_race_"+suffix, "mul11115_requeue_race_trg_"+suffix
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), testPool, fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON agent_task_queue", triggerName)); err != nil {
			t.Errorf("drop race trigger: %v", err)
		}
		testPool.Exec(context.Background(), fmt.Sprintf("DROP FUNCTION IF EXISTS %s()", functionName))
	})
	if _, err := testPool.Exec(ctx, fmt.Sprintf(`
CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $fn$
BEGIN
	PERFORM pg_advisory_xact_lock(%d);
	RETURN NEW;
END
$fn$;`, functionName, key)); err != nil {
		t.Fatal(err)
	}
	if err := testutil.ExecDDL(ctx, testPool, fmt.Sprintf(`
CREATE TRIGGER %s BEFORE UPDATE ON agent_task_queue
FOR EACH ROW WHEN (OLD.id = '%s'::uuid AND NEW.status = 'queued')
EXECUTE FUNCTION %s();`, triggerName, waiter, functionName)); err != nil {
		t.Fatal(err)
	}

	code := make(chan int, 1)
	go func() {
		req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+waiter+"/start", nil), "taskId", waiter)
		rec := httptest.NewRecorder()
		testHandler.StartTask(rec, req)
		code <- rec.Code
	}()
	for {
		var parked int
		dbfx.QueryRow(t, `SELECT count(*) FROM pg_stat_activity WHERE wait_event = 'advisory' AND query LIKE '%name: RequeueTaskForProcessCleanup %'`).Scan(&parked)
		if parked > 0 {
			break
		}
		select {
		case c := <-code:
			t.Fatalf("start finished (%d) before the requeue reached the race", c)
		case <-time.After(10 * time.Millisecond):
		}
	}
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "queued"})
	unlock()
	if c := <-code; c != http.StatusConflict {
		t.Fatalf("start = %d, want 409", c)
	}
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, waiter).Scan(&status)
	if status != "deferred" {
		t.Fatalf("waiter = %s, want deferred", status)
	}
}
