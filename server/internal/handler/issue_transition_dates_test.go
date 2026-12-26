package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func enableTransitionDates(t *testing.T) {
	t.Helper()
	var settings []byte
	dbfx.QueryRow(t, "SELECT settings FROM workspace WHERE id=$1", testWorkspaceID).Scan(&settings)
	dbfx.Cleanup(t, "UPDATE workspace SET settings=$2 WHERE id=$1", testWorkspaceID, settings)
	dbfx.Exec(t, `UPDATE workspace SET settings=settings || '{"issue_transition_date_timezone":"Pacific/Kiritimati"}'::jsonb WHERE id=$1`, testWorkspaceID)
}

func updateTransitionIssue(t *testing.T, id string, fields map[string]any) IssueResponse {
	t.Helper()
	var updated IssueResponse
	testutil.Call(t, testHandler.UpdateIssue, testutil.WithURLParams(
		newRequest(http.MethodPut, "/api/issues/"+id, fields), "id", id,
	)).Want(http.StatusOK).JSON(&updated)
	return updated
}

func TestIssueTransitionDates(t *testing.T) {
	id := dbfx.Issue(t, "Schedule", testutil.Cols{"status": "todo"})
	if got := updateTransitionIssue(t, id, map[string]any{"status": "in_progress"}); got.StartDate != nil {
		t.Fatal("start filled by default")
	}
	enableTransitionDates(t)
	id = dbfx.Issue(t, "First transitions", testutil.Cols{"status": "todo"})
	for _, step := range []struct {
		status     string
		start, due bool
	}{
		{"blocked", false, false}, {"in_review", false, false}, {"in_progress", true, false},
		{"in_progress", true, false}, {"done", true, true}, {"todo", true, true}, {"done", true, true},
	} {
		got := updateTransitionIssue(t, id, map[string]any{"status": step.status})
		if (got.StartDate != nil) != step.start || (got.DueDate != nil) != step.due {
			t.Fatalf("after %s: start=%v due=%v, want present %t/%t", step.status, got.StartDate, got.DueDate, step.start, step.due)
		}
	}
	var count int
	dbfx.QueryRow(t, `SELECT count(*) FROM activity_log WHERE issue_id=$1 AND details->>'source'='auto' AND action IN ('start_date_changed','due_date_changed')`, id).Scan(&count)
	if count != 2 {
		t.Fatalf("got %d automatic entries, want 2", count)
	}
}

func TestIssueTransitionDatesManualValues(t *testing.T) {
	enableTransitionDates(t)
	for _, clear := range []any{nil, ""} {
		id := dbfx.Issue(t, "Explicit clears", testutil.Cols{"due_date": "2031-10-01"})
		updateTransitionIssue(t, id, map[string]any{"status": "in_progress", "start_date": clear})
		got := updateTransitionIssue(t, id, map[string]any{"status": "done", "due_date": clear, "description": "Delivered"})
		if got.StartDate != nil || got.DueDate != nil {
			t.Fatal("ignored explicit clear")
		}
		updateTransitionIssue(t, id, map[string]any{"status": "in_progress"})
		got = updateTransitionIssue(t, id, map[string]any{"status": "done"})
		if got.StartDate != nil || got.DueDate != nil {
			t.Fatal("reopening refilled cleared dates")
		}
	}
	id := dbfx.Issue(t, "Dates set by hand", testutil.Cols{"due_date": "2031-01-07"})
	updateTransitionIssue(t, id, map[string]any{"status": "in_progress", "start_date": "2031-01-05"})
	got := updateTransitionIssue(t, id, map[string]any{"status": "done"})
	if got.StartDate == nil || *got.StartDate != "2031-01-05" || got.DueDate == nil || *got.DueDate != "2031-01-07" {
		t.Fatal("overwrote a manual date")
	}
	id = dbfx.Issue(t, "Clear after autofill")
	updateTransitionIssue(t, id, map[string]any{"status": "done"})
	updateTransitionIssue(t, id, map[string]any{"status": "todo", "due_date": nil})
	got = updateTransitionIssue(t, id, map[string]any{"status": "done"})
	if got.DueDate != nil || got.StartDate != nil {
		t.Fatal("direct completion filled a skipped or cleared date")
	}
}

func TestIssueTransitionDatesWorkflow(t *testing.T) {
	seedTestCatalog(t)
	resetDefaultWorkflow(t)
	enableTransitionDates(t)
	first := createTestCustomStatus(t, "date_work", "started").Key
	later := createTestCustomStatus(t, "date_verify", "started").Key
	done := createTestCustomStatus(t, "date_done", "done").Key
	closed := createTestCustomStatus(t, "date_skip", "closed").Key
	wf := createTestWorkflow(t, "Schedule "+workflowTestSuffix(), first, later, done, closed)
	project := createWorkflowTestProject(t, "Schedule project")
	remap := dbfx.Issue(t, "Administrative move", testutil.Cols{"project_id": project, "status": "in_review"})
	setProjectWorkflow(t, project, map[string]any{"workflow_id": wf.ID, "status_mapping": map[string]string{"in_review": first}}).Want(http.StatusOK)
	var filled bool
	dbfx.QueryRow(t, "SELECT start_date IS NOT NULL FROM issue WHERE id=$1", remap).Scan(&filled)
	if !filled {
		t.Fatal("workflow remap missed first working step")
	}
	id := dbfx.Issue(t, "Custom steps", testutil.Cols{"project_id": project})
	for _, status := range []string{later, closed} {
		got := updateTransitionIssue(t, id, map[string]any{"status": status})
		if got.StartDate != nil || got.DueDate != nil {
			t.Fatalf("%s filled a date", status)
		}
	}
	updateTransitionIssue(t, id, map[string]any{"status": first})
	got := updateTransitionIssue(t, id, map[string]any{"status": done})
	if got.StartDate == nil || got.DueDate == nil {
		t.Fatal("custom workflow missed a date")
	}
}

func TestIssueTransitionDatesBatch(t *testing.T) {
	enableTransitionDates(t)
	a := dbfx.Issue(t, "Batch schedule")
	b := dbfx.Issue(t, "Planned deadline", testutil.Cols{"due_date": "2030-06-15"})
	label := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": "schedule", "color": "#111111"})
	for _, dryRun := range []bool{true, false} {
		testutil.Call(t, testHandler.BatchUpdateIssues, newRequest("POST", "/api/issues/batch-update", map[string]any{
			"issue_ids": []string{a, b}, "dry_run": dryRun, "updates": map[string]any{"status": "done"},
			"labels": map[string]any{"add": []string{label}},
		})).Want(http.StatusOK)
		var valid bool
		dbfx.QueryRow(t, `SELECT start_date IS NULL AND (due_date IS NULL)=$2 AND due_date_considered<>$2 FROM issue WHERE id=$1`, a, dryRun).Scan(&valid)
		if !valid {
			t.Fatalf("unexpected date after dry_run=%t", dryRun)
		}
		dbfx.QueryRow(t, `SELECT start_date IS NULL AND due_date='2030-06-15' FROM issue WHERE id=$1`, b).Scan(&valid)
		if !valid {
			t.Fatal("batch changed a planned deadline")
		}
	}
	testutil.Call(t, testHandler.BatchUpdateIssues, newRequest("POST", "/api/issues/batch-update", map[string]any{
		"issue_ids": []string{a, b}, "updates": map[string]any{"status": "in_progress", "start_date": nil},
	})).Want(http.StatusOK)
	var count int
	dbfx.QueryRow(t, "SELECT count(*) FROM issue WHERE id IN ($1,$2) AND start_date IS NULL AND start_date_considered", a, b).Scan(&count)
	if count != 2 {
		t.Fatal("batch ignored explicit null")
	}
}

func TestIssueTransitionDatesAutomation(t *testing.T) {
	enableTransitionDates(t)
	runtime := dbfx.Runtime(t, "Schedule runtime", testutil.Cols{"provider": "qoder_cloud"})
	agent := dbfx.Agent(t, "Schedule agent", runtime)
	id := dbfx.Issue(t, "Claim", testutil.Cols{"assignee_type": "agent", "assignee_id": agent})
	task := dbfx.Task(t, agent, testutil.Cols{"issue_id": id, "runtime_id": runtime, "status": "dispatched", "dispatched_at": time.Now().UTC()})
	if _, err := testHandler.TaskService.StartTask(t.Context(), parseUUID(task)); err != nil {
		t.Fatal(err)
	}
	var valid bool
	dbfx.QueryRow(t, `SELECT start_date=(status_changed_at AT TIME ZONE 'Pacific/Kiritimati')::date AND due_date IS NULL FROM issue WHERE id=$1`, id).Scan(&valid)
	if !valid {
		t.Fatal("task start did not use workspace date")
	}

	const installation int64 = 30263868
	const secret = "date-test-secret"
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)
	pr := prAutoCompleteTestIssue(t, "Completed by merge", installation)
	setWorkspacePRMergeStatusForTest(t, "done")
	for _, action := range []string{"opened", "merged", "merged"} {
		firePRWebhook(t, secret, installation, 1, pr.Identifier+": change", "", "fix/dates", action)
	}
	dbfx.QueryRow(t, `SELECT status='done' AND due_date IS NOT NULL AND (SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='due_date_changed')=1 FROM issue WHERE id=$1`, pr.ID).Scan(&valid)
	if !valid {
		t.Fatal("PR merge must fill and log once")
	}
}

func TestIssueTransitionDatesConcurrentEdit(t *testing.T) {
	enableTransitionDates(t)
	id := dbfx.Issue(t, "Concurrent deadline")
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE issue SET due_date='2032-02-29' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.UpdateIssue(w, updateIssueRequest(id, map[string]any{"status": "done"}))
		done <- w
	}()
	timeout := time.After(5 * time.Second)
	for {
		var waiting bool
		dbfx.QueryRow(t, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))`, int(tx.Conn().PgConn().PID())).Scan(&waiting)
		if waiting {
			break
		}
		select {
		case w := <-done:
			t.Fatalf("update did not wait on the row: %s", w.Body.String())
		case <-timeout:
			t.Fatal("timed out waiting for the status write to block")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if w := <-done; w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	var kept bool
	dbfx.QueryRow(t, `SELECT due_date='2032-02-29' AND NOT EXISTS (SELECT FROM activity_log WHERE issue_id=$1 AND action='due_date_changed') FROM issue WHERE id=$1`, id).Scan(&kept)
	if !kept {
		t.Fatal("concurrent deadline overwritten or misattributed")
	}
}

func TestIssueTransitionDatesRollback(t *testing.T) {
	enableTransitionDates(t)
	id := dbfx.Issue(t, "Roll back")
	// A self-blocker fails after the field write in the atomic update.
	testutil.Call(t, testHandler.UpdateIssue, updateIssueRequest(id, map[string]any{"status": "done", "blocked_by": []string{id}})).Want(http.StatusBadRequest)
	var intact bool
	dbfx.QueryRow(t, `SELECT status='todo' AND due_date IS NULL AND NOT due_date_considered AND NOT EXISTS (SELECT FROM activity_log WHERE issue_id=$1) FROM issue WHERE id=$1`, id).Scan(&intact)
	if !intact {
		t.Fatal("failed update left a partial transition")
	}
}

func TestIssueTransitionDatesWorkspaceFence(t *testing.T) {
	enableTransitionDates(t)
	id := dbfx.Issue(t, "Teardown race")
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), "SELECT id FROM workspace WHERE id=$1 FOR UPDATE", testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	// The workspace delete holds its fence and may itself be waiting for the
	// issue. Fail this write without waiting for the two locks to deadlock.
	testutil.Call(t, testHandler.UpdateIssue, updateIssueRequest(id, map[string]any{"status": "in_progress"})).Want(http.StatusInternalServerError)
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	var intact bool
	dbfx.QueryRow(t, "SELECT status='todo' AND NOT start_date_considered AND start_date IS NULL FROM issue WHERE id=$1", id).Scan(&intact)
	if !intact {
		t.Fatal("date failure left a partial status change")
	}
	if got := updateTransitionIssue(t, id, map[string]any{"status": "in_progress"}); got.StartDate == nil {
		t.Fatal("retry did not fill the date")
	}
}
