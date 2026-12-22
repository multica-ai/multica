package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Once a run is saved as finished, its reply, error or retry must follow even
// if the daemon's connection drops. The daemon's second report finds the run
// already finished, so it cannot make up for a lost follow-up.
func TestTaskReportFinishesAfterDaemonDisconnects(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "report disconnect runtime")
	agentID := dbfx.Agent(t, "report disconnect agent", runtimeID)
	newRun := func(t *testing.T) (issueID, taskID string) {
		t.Helper()
		issueID = dbfx.Issue(t, "report disconnect")
		taskID = dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "issue_id": issueID, "status": "running",
			"dispatched_at": testutil.Raw("now()"), "started_at": testutil.Raw("now()"),
			"attempt": 1, "max_attempts": 2,
		})
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)
		return issueID, taskID
	}
	// The connection drops as soon as the first transaction commits.
	sendAndDisconnect := func(t *testing.T, call http.HandlerFunc, req *http.Request) {
		t.Helper()
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		original := testHandler.TaskService.TxStarter
		testHandler.TaskService.TxStarter = requestCancellationTxStarter{txStarter: testPool, afterCommit: cancel}
		defer func() { testHandler.TaskService.TxStarter = original }()
		testutil.Call(t, call, req.WithContext(ctx)).Want(http.StatusOK)
		if ctx.Err() == nil {
			t.Fatal("request was not cancelled after the commit")
		}
	}

	for _, tc := range []struct {
		name, action string
		call         http.HandlerFunc
		body         map[string]any
		wantStatus   string
		wantComment  string
	}{
		{"completed", "complete", testHandler.CompleteTask, map[string]any{"output": "Here is the answer."}, "completed", "Here is the answer."},
		{"failed", "fail", testHandler.FailTask, map[string]any{"error": "The build broke.", "failure_reason": "agent_error"}, "failed", "The build broke."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID, taskID := newRun(t)
			report := func() *http.Request {
				return withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/"+tc.action, tc.body), "taskId", taskID)
			}
			sendAndDisconnect(t, tc.call, report())
			testutil.Call(t, tc.call, report()).Want(http.StatusOK)

			if got := taskStatusOf(t, taskID); got != tc.wantStatus {
				t.Fatalf("task status = %q, want %q", got, tc.wantStatus)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_id = $2 AND content = $3`, issueID, agentID, tc.wantComment); n != 1 {
				t.Errorf("agent comments = %d, want 1", n)
			}
		})
	}

	t.Run("orphaned", func(t *testing.T) {
		_, taskID := newRun(t)
		sendAndDisconnect(t, testHandler.RecoverOrphanedTasks,
			withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/recover-orphans", nil), "runtimeId", runtimeID))
		if got := taskStatusOf(t, taskID); got != "failed" {
			t.Fatalf("task status = %q, want failed", got)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id = $1 AND status = 'queued'`, taskID); n != 1 {
			t.Errorf("queued retries = %d, want 1", n)
		}
	})
}

// beforeSaveTxStarter runs a step just before a report starts saving.
type beforeSaveTxStarter struct {
	txStarter
	beforeSave func()
}

func (s beforeSaveTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	s.beforeSave()
	return s.txStarter.Begin(ctx)
}

// A run that has not started can be delivered again under the same ID. A
// failure report whose daemon left before it was saved must not fail that new
// delivery.
func TestFailReportStopsWhenDaemonDisconnectsBeforeSave(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "stale failure runtime")
	agentID := dbfx.Agent(t, "stale failure agent", runtimeID)
	issueID := dbfx.Issue(t, "stale failure")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID, "status": "dispatched",
		"dispatched_at": testutil.Raw("now() - interval '5 minutes'"),
		"attempt":       1, "max_attempts": 2,
	})
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)

	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/fail",
		map[string]any{"error": "Skill download failed.", "failure_reason": "skill_bundle_unavailable"}), "taskId", taskID)
	ctx, disconnect := context.WithCancel(req.Context())
	defer disconnect()

	original := testHandler.TaskService.TxStarter
	defer func() { testHandler.TaskService.TxStarter = original }()
	redelivered := false
	testHandler.TaskService.TxStarter = beforeSaveTxStarter{txStarter: original, beforeSave: func() {
		if redelivered {
			return
		}
		disconnect()
		task, err := testHandler.Queries.ReclaimStaleDispatchedTaskForRuntime(t.Context(), db.ReclaimStaleDispatchedTaskForRuntimeParams{
			RuntimeID: parseUUID(runtimeID), PrepareLeaseSecs: 60, ClaimRecoverySecs: 90, DeliveryWindowSecs: 3600,
		})
		if err != nil || uuidToString(task.ID) != taskID {
			t.Fatalf("deliver the run again: id = %s, err = %v", uuidToString(task.ID), err)
		}
		redelivered = true
	}}
	testutil.Call(t, testHandler.FailTask, req.WithContext(ctx)).Want(http.StatusInternalServerError)

	if !redelivered {
		t.Fatal("the run was not delivered again before the save")
	}
	if got := taskStatusOf(t, taskID); got != "dispatched" {
		t.Errorf("task status = %q, want dispatched", got)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, issueID); n != 0 {
		t.Errorf("comments = %d, want 0", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id = $1`, taskID); n != 0 {
		t.Errorf("retries = %d, want 0", n)
	}
}
