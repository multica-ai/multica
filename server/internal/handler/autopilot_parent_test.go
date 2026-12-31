package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func createParentAutopilot(t *testing.T, parent string) string {
	t.Helper()
	agent := createWebhookTestAgent(t, "Parent automation")
	req := newRequest("POST", "/api/autopilots", map[string]any{
		"title": "Daily report", "assignee_id": agent,
		"execution_mode": "create_issue", "parent_issue_id": parent,
	})
	var ap AutopilotResponse
	testutil.Call(t, testHandler.CreateAutopilot, req).Want(http.StatusCreated).JSON(&ap)
	if ap.ParentIssueID == nil || *ap.ParentIssueID != parent {
		t.Fatal("create response missing the selected parent")
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteAutopilotByID, ap.ID) })
	return ap.ID
}

func TestAutopilotParentWritesFitOneConnection(t *testing.T) {
	f := newPrivateProjectFixture(t)
	assignee := createWebhookTestAgent(t, "Parent assignment")

	// The originator and the assignee's owner can see the private issue,
	// but the calling agent's owner cannot. The request check matters even
	// when the dispatch check would allow the parent.
	runtimeID := dbfx.Runtime(t, "Caller runtime", testutil.Cols{"owner_id": f.outsider})
	caller := dbfx.Agent(t, "Caller", runtimeID, testutil.Cols{"owner_id": f.outsider})
	task := dbfx.Task(t, caller, testutil.Cols{
		"runtime_id": runtimeID, "status": "running", "originator_source": "direct_human",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	wantHidden := func(t *testing.T, res *testutil.Response) {
		t.Helper()
		body := res.Want(http.StatusBadRequest).Map()
		if len(body) != 1 || body["error"] != "parent issue not found in this workspace" {
			t.Fatalf("unexpected private parent error: %v", body)
		}
	}
	for _, tc := range []struct {
		name string
		as   actingCaller
	}{
		{"member", actingCaller{authUserID: f.outsideAdmin}},
		{"agent", actingCaller{authUserID: f.outsider, agentID: caller, taskID: task}},
	} {
		t.Run(tc.name+"/create", func(t *testing.T) {
			h := oneConnectionHandler(t)
			create := func(parent string) *testutil.Response {
				return testutil.Call(t, h.CreateAutopilot, tc.as.request("POST", "/api/autopilots", map[string]any{
					"title": "Daily report", "assignee_id": assignee, "execution_mode": "create_issue", "parent_issue_id": parent,
				}))
			}
			var ap AutopilotResponse
			create(f.publicIssue).Want(http.StatusCreated).JSON(&ap)
			dbfx.Cleanup(t, testutil.DeleteAutopilotByID, ap.ID)
			dbfx.Cleanup(t, `DELETE FROM autopilot_rule_version WHERE autopilot_id = $1`, ap.ID)
			if ap.ParentIssueID == nil || *ap.ParentIssueID != f.publicIssue {
				t.Fatal("create did not return the visible parent")
			}
			wantHidden(t, create(f.secretIssue))
			if n := dbfx.Count(t, `SELECT count(*) FROM autopilot WHERE assignee_id = $1`, assignee); n != 1 {
				t.Fatalf("got %d autopilots, want only the visible parent write", n)
			}
		})
		t.Run(tc.name+"/update", func(t *testing.T) {
			h := oneConnectionHandler(t)
			id := createWebhookTestAutopilot(t, assignee, "active", "create_issue")
			dbfx.Cleanup(t, `DELETE FROM autopilot_rule_version WHERE autopilot_id = $1`, id)
			update := func(parent string) *testutil.Response {
				req := tc.as.request("PATCH", "/api/autopilots/"+id, map[string]any{"parent_issue_id": parent})
				return testutil.Call(t, h.UpdateAutopilot, withURLParam(req, "id", id))
			}
			update(f.publicIssue).Want(http.StatusOK)
			wantHidden(t, update(f.secretIssue))
			saved, err := h.Queries.GetAutopilot(t.Context(), parseUUID(id))
			if err != nil || saved.ParentIssueID != parseUUID(f.publicIssue) {
				t.Fatalf("saved parent = %v, want %s, err = %v", saved.ParentIssueID, f.publicIssue, err)
			}
		})
	}
	t.Run("agent/squad", func(t *testing.T) {
		// In-process callers without a task token also need the actor lookup
		// on the transaction, both for the parent and for the squad leader.
		h := oneConnectionHandler(t)
		squad := dbfx.Squad(t, "Parent assignment squad", assignee)
		req := newRequestAs(f.outsider, "POST", "/api/autopilots", map[string]any{
			"title": "Squad report", "assignee_type": "squad", "assignee_id": squad,
			"execution_mode": "create_issue", "parent_issue_id": f.publicIssue,
		})
		req.Header.Set("X-Agent-ID", caller)
		req.Header.Set("X-Task-ID", task)
		ap := testutil.Decode[AutopilotResponse](t, h.CreateAutopilot, req, http.StatusCreated)
		dbfx.Cleanup(t, testutil.DeleteAutopilotByID, ap.ID)
		dbfx.Cleanup(t, `DELETE FROM autopilot_rule_version WHERE autopilot_id = $1`, ap.ID)
	})
}

func TestAutopilotParentBeforeAgentStarts(t *testing.T) {
	ctx := t.Context()
	parent := createTestIssue(t, "Report collection", "todo", "none")
	defer deleteTestIssue(t, parent)
	id := createParentAutopilot(t, parent)
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
	if err != nil || run == nil || !run.IssueID.Valid {
		t.Fatalf("dispatch = %+v, err = %v", run, err)
	}
	defer deleteTestIssue(t, uuidToString(run.IssueID))
	child, err := testHandler.Queries.GetIssue(ctx, run.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentIssueID != parseUUID(parent) || child.FirstExecutedAt.Valid {
		t.Fatalf("before first execution: parent = %v, want %s, executed = %t", child.ParentIssueID, parent, child.FirstExecutedAt.Valid)
	}
	// Simulate a queue failure before any agent can claim the task.
	if _, err := testPool.Exec(ctx, "UPDATE agent_task_queue SET status='failed', completed_at=now(), error='queue expired' WHERE id=$1", run.TaskID); err != nil {
		t.Fatal(err)
	}
	task, err := testHandler.Queries.GetAgentTask(ctx, run.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	testHandler.AutopilotService.SyncRunFromLinkedIssueTask(ctx, task)
	failed, err := testHandler.Queries.GetAutopilotRun(ctx, run.ID)
	if err != nil || failed.Status != "failed" {
		t.Fatalf("run status after queue failure: %s, %v", failed.Status, err)
	}
	child, err = testHandler.Queries.GetIssue(ctx, run.IssueID)
	if err != nil || child.ParentIssueID != parseUUID(parent) || child.FirstExecutedAt.Valid {
		t.Fatalf("queue failure lost the parent: %v", err)
	}
}

func patchAutopilotParent(t *testing.T, id string, fields map[string]any, status int) AutopilotResponse {
	t.Helper()
	req := withURLParam(newRequest("PATCH", "/api/autopilots/"+id, fields), "id", id)
	var ap AutopilotResponse
	res := testutil.Call(t, testHandler.UpdateAutopilot, req).Want(status)
	if status == http.StatusOK {
		res.JSON(&ap)
	}
	return ap
}

func TestAutopilotParentPatchAndRead(t *testing.T) {
	parent := createTestIssue(t, "Weekly reports", "todo", "none")
	defer deleteTestIssue(t, parent)
	other := createTestIssue(t, "Other reports", "done", "none")
	defer deleteTestIssue(t, other)
	id := createParentAutopilot(t, parent)
	patch := func(fields map[string]any, want string) {
		t.Helper()
		ap := patchAutopilotParent(t, id, fields, http.StatusOK)
		if want == "" && ap.ParentIssueID != nil || want != "" && (ap.ParentIssueID == nil || *ap.ParentIssueID != want) {
			t.Fatalf("parent = %v, want %q", ap.ParentIssueID, want)
		}
	}
	patch(map[string]any{"title": "New report"}, parent)
	patch(map[string]any{"parent_issue_id": other}, other)
	foreign := dbfx.Workspace(t, "Other", "other-"+id)
	foreignParent := dbfx.Issue(t, "Other workspace", testutil.Cols{"workspace_id": foreign})
	for _, bad := range []any{"", "bad", id, foreignParent} {
		patchAutopilotParent(t, id, map[string]any{"parent_issue_id": bad}, http.StatusBadRequest)
	}
	patchAutopilotParent(t, id, map[string]any{"execution_mode": "run_only"}, http.StatusBadRequest)
	var detail struct{ Autopilot AutopilotResponse }
	req := withURLParam(newRequest("GET", "/api/autopilots/"+id, nil), "id", id)
	testutil.Call(t, testHandler.GetAutopilot, req).Want(http.StatusOK).JSON(&detail)
	if detail.Autopilot.ParentIssueID == nil || *detail.Autopilot.ParentIssueID != other {
		t.Fatal("rejected edits changed the saved parent")
	}
	var list struct{ Autopilots []AutopilotResponse }
	testutil.Call(t, testHandler.ListAutopilots, newRequest("GET", "/api/autopilots", nil)).Want(http.StatusOK).JSON(&list)
	if !slices.ContainsFunc(list.Autopilots, func(ap AutopilotResponse) bool {
		return ap.ID == id && ap.ParentIssueID != nil && *ap.ParentIssueID == other
	}) {
		t.Fatal("list omitted the configured parent")
	}
	patch(map[string]any{"parent_issue_id": nil, "execution_mode": "run_only"}, "")
	patchAutopilotParent(t, id, map[string]any{"parent_issue_id": parent}, http.StatusBadRequest)
	patch(map[string]any{"execution_mode": "create_issue"}, "")
}

func TestAutopilotParentAccessAndLifecycle(t *testing.T) {
	ctx := t.Context()
	f := newPrivateProjectFixture(t)
	otherRuntime := dbfx.Runtime(t, "Parent access check", testutil.Cols{"owner_id": f.outsider})
	id := createParentAutopilot(t, f.secretIssue)
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	if autopilotToResponse(ap, nil).ParentIssueID != nil {
		t.Fatal("broadcast leaked the private parent")
	}
	req := withURLParam(asUser(newRequest("GET", "/api/autopilots/"+id, nil), f.outsider), "id", id)
	testutil.Call(t, testHandler.GetAutopilot, req).Want(http.StatusNotFound)
	var list struct{ Autopilots []AutopilotResponse }
	testutil.Call(t, testHandler.ListAutopilots, asUser(newRequest("GET", "/api/autopilots", nil), f.outsider)).Want(http.StatusOK).JSON(&list)
	if slices.ContainsFunc(list.Autopilots, func(row AutopilotResponse) bool { return row.ID == id }) {
		t.Fatal("outsider saw autopilot with private parent")
	}

	trigger := func() *db.AutopilotRun {
		t.Helper()
		run, _, err := testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
		if err != nil || run == nil {
			t.Fatalf("dispatch: %v, %v", run, err)
		}
		return run
	}
	run := trigger()
	if !run.IssueID.Valid {
		t.Fatalf("no child: %+v", run)
	}
	defer deleteTestIssue(t, uuidToString(run.IssueID))
	child, err := testHandler.Queries.GetIssue(ctx, run.IssueID)
	if err != nil || child.ProjectID != parseUUID(f.projectID) || child.ParentIssueID != parseUUID(f.secretIssue) {
		t.Fatalf("parent or inherited project missing: %v", err)
	}

	blocked := func() {
		t.Helper()
		run := trigger()
		if run.Status != "skipped" || run.IssueID.Valid || run.ReasonCode.String != string(dispatch.ReasonTargetUnavailable) ||
			!run.FailureReason.Valid || strings.Contains(run.FailureReason.String, f.secretIssue) {
			t.Fatalf("invalid parent must skip without disclosing it: %+v", run)
		}
	}
	removeProjectMemberRow(t, f.projectID, testUserID)
	blocked()
	req = newRequest("POST", "/api/autopilots", map[string]any{
		"title": "Private parent", "execution_mode": "create_issue", "assignee_id": uuidToString(ap.AssigneeID), "parent_issue_id": f.secretIssue,
	})
	testutil.Call(t, testHandler.CreateAutopilot, req).Want(http.StatusBadRequest)
	addProjectMemberRow(t, f.projectID, testUserID)
	// The member can still see the parent, but the execution owner cannot.
	if _, err := testPool.Exec(ctx, `UPDATE agent SET owner_id=$1, runtime_id=$2,
		visibility='workspace', permission_mode='public_to' WHERE id=$3`, f.outsider, otherRuntime, ap.AssigneeID); err != nil {
		t.Fatal(err)
	}
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{
		"agent_id": ap.AssigneeID, "target_type": "member", "target_id": testUserID,
	}, "agent_id=$1 AND target_id=$2", ap.AssigneeID, testUserID)
	blocked()
	addProjectMemberRow(t, f.projectID, f.outsider)
	if _, err := testPool.Exec(ctx, "UPDATE project SET archived_at=now() WHERE id=$1", f.projectID); err != nil {
		t.Fatal(err)
	}
	blocked()
}

func TestAutopilotParentConcurrentRetriesAndRetarget(t *testing.T) {
	ctx := t.Context()
	first := createTestIssue(t, "First collection", "todo", "none")
	defer deleteTestIssue(t, first)
	second := createTestIssue(t, "Second collection", "todo", "none")
	id := createParentAutopilot(t, first)
	load := func() db.Autopilot {
		t.Helper()
		ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		return ap
	}
	ap := load()
	var wg sync.WaitGroup
	var runs [4]*db.AutopilotRun
	var errs [4]error
	for i := range runs {
		wg.Go(func() {
			runs[i], _, errs[i] = testHandler.AutopilotService.DispatchAutopilotManualWithKey(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID), "same-click", service.ManualRunStartedByMember)
		})
	}
	wg.Wait()
	for i, run := range runs {
		if errs[i] != nil || run == nil || run.ID != runs[0].ID {
			t.Fatalf("retry %d: %+v %v", i, run, errs[i])
		}
	}
	var child string
	if err := testPool.QueryRow(ctx, "SELECT id FROM issue WHERE origin_id=$1 AND parent_issue_id=$2", id, first).Scan(&child); err != nil {
		t.Fatal(err)
	}
	defer deleteTestIssue(t, child)
	skip := func(ap db.Autopilot) {
		t.Helper()
		run, _, err := testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
		if err != nil || run == nil || run.Status != "skipped" || run.IssueID.Valid {
			t.Fatalf("expected skip: %+v, %v", run, err)
		}
	}
	skip(ap) // another request, same parent and recent title
	patchAutopilotParent(t, id, map[string]any{"parent_issue_id": second}, http.StatusOK)
	skip(ap) // stale snapshot
	ap = load()
	run, _, err := testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
	if err != nil || run == nil || !run.IssueID.Valid {
		t.Fatalf("new parent dispatch: %+v %v", run, err)
	}
	defer deleteTestIssue(t, uuidToString(run.IssueID))
	saved, err := testHandler.Queries.GetIssue(ctx, run.IssueID)
	if err != nil || saved.ParentIssueID != parseUUID(second) {
		t.Fatalf("wrong replacement parent: %v", err)
	}
	deleteTestIssue(t, second)
	skip(ap)
	var count int
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM issue WHERE origin_id=$1", id).Scan(&count); err != nil || count != 2 {
		t.Fatalf("created %d issues, want 2: %v", count, err)
	}
	patchAutopilotParent(t, id, map[string]any{"parent_issue_id": nil}, http.StatusOK)
	skip(ap)
}

func TestAutopilotParentMovedDuringDispatch(t *testing.T) {
	f := newPrivateProjectFixture(t)
	id := createParentAutopilot(t, f.publicIssue)
	ctx := t.Context()
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE issue SET project_id=$1 WHERE id=$2", f.projectID, f.publicIssue); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var run *db.AutopilotRun
	var dispatchErr error
	go func() {
		defer close(done)
		run, _, dispatchErr = testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
	}()
	waitForBackendBlockedBy(t, ctx, int32(tx.Conn().PgConn().PID()))
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if dispatchErr != nil || run == nil || run.IssueID.Valid || run.Status != "skipped" {
		t.Fatalf("dispatch used a stale project: %+v %v", run, dispatchErr)
	}
}

func TestAutopilotParentRunLinkRollback(t *testing.T) {
	parent := createTestIssue(t, "Rollback collection", "todo", "none")
	defer deleteTestIssue(t, parent)
	id := createParentAutopilot(t, parent)
	ctx := t.Context()
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	name := "fail_link_" + strings.ReplaceAll(id, "-", "")
	// Fail after the child is inserted. Other workspaces and autopilots
	// sharing this database never enter the trigger.
	if _, err := testPool.Exec(ctx, fmt.Sprintf(`
CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT FROM issue WHERE id = NEW.issue_id AND parent_issue_id = '%s') THEN
        RAISE EXCEPTION 'forced run link failure';
    END IF;
    RETURN NEW;
END;
$$;`, name, parent)); err != nil {
		t.Fatal(err)
	}
	defer testPool.Exec(ctx, "DROP FUNCTION "+name+"()")
	if err := testutil.ExecDDL(ctx, testPool, fmt.Sprintf(`
CREATE TRIGGER %s BEFORE UPDATE OF issue_id ON autopilot_run
FOR EACH ROW WHEN (NEW.autopilot_id = '%s') EXECUTE FUNCTION %s()`, name, id, name)); err != nil {
		t.Fatal(err)
	}
	defer testutil.ExecDDL(ctx, testPool, "DROP TRIGGER "+name+" ON autopilot_run")
	_, _, err = testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
	if err == nil || !strings.Contains(err.Error(), "forced run link failure") {
		t.Fatalf("expected forced failure, got %v", err)
	}
	var count int
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM issue WHERE origin_id=$1", id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback left %d children, err %v", count, err)
	}
}

// Drive one planned occurrence directly. The disabled trigger is never
// scheduled, and the retry uses the same timestamp regardless of wall time.
func TestAutopilotParentPlannedRetryKeepsExplicitProject(t *testing.T) {
	f := newPrivateProjectFixture(t)
	id := createParentAutopilot(t, f.secretIssue)
	project := dbfx.Project(t, "Digest destination")
	patchAutopilotParent(t, id, map[string]any{"project_id": project}, http.StatusOK)
	trigger := dbfx.Insert(t, "autopilot_trigger", testutil.Cols{
		"autopilot_id": id, "kind": "schedule", "enabled": false,
		"cron_expression": "0 8 * * *", "timezone": "UTC",
		"created_by_type": "member", "created_by_id": testUserID,
	})
	ctx := t.Context()
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	planned := time.Date(2026, 9, 8, 8, 0, 0, 0, time.UTC)
	dispatch := func() *db.AutopilotRun {
		t.Helper()
		run, err := testHandler.AutopilotService.DispatchAutopilotForPlan(ctx, ap, parseUUID(trigger), "schedule", nil, planned)
		if err != nil || run == nil || !run.IssueID.Valid {
			t.Fatalf("planned dispatch: %+v %v", run, err)
		}
		return run
	}
	run := dispatch()
	defer deleteTestIssue(t, uuidToString(run.IssueID))
	retry := dispatch()
	if retry.ID != run.ID || retry.IssueID != run.IssueID {
		t.Fatal("retry created a different run or issue")
	}
	child, err := testHandler.Queries.GetIssue(ctx, run.IssueID)
	if err != nil || child.ProjectID != parseUUID(project) || child.ParentIssueID != parseUUID(f.secretIssue) {
		t.Fatalf("explicit project or parent lost on planned run: %v", err)
	}
}

func TestAutopilotParentUnsetKeepsDuplicateGuardAfterManualMove(t *testing.T) {
	ctx := t.Context()
	parent := createTestIssue(t, "Collection", "todo", "none")
	defer deleteTestIssue(t, parent)
	id := createParentAutopilot(t, parent)
	patchAutopilotParent(t, id, map[string]any{"parent_issue_id": nil}, http.StatusOK)
	ap, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	dispatch := func() *db.AutopilotRun {
		t.Helper()
		run, _, err := testHandler.AutopilotService.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
		if err != nil || run == nil {
			t.Fatalf("dispatch: %+v, %v", run, err)
		}
		return run
	}
	first := dispatch()
	defer deleteTestIssue(t, uuidToString(first.IssueID))
	result, err := testPool.Exec(ctx, "UPDATE issue SET parent_issue_id=$1 WHERE id=$2 AND parent_issue_id IS NULL", parent, first.IssueID)
	if err != nil || result.RowsAffected() != 1 {
		t.Fatalf("expected a new top-level issue after clearing the parent: %v", err)
	}
	if retry := dispatch(); retry.Status != "skipped" || retry.IssueID.Valid {
		t.Fatalf("manual reparenting defeated the recent duplicate guard: %+v", retry)
	}
}
