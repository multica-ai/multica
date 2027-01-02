package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// requireProjectFixture is a workspace of its own, so turning the setting on
// never changes how issues are created in the shared handler test workspace.
type requireProjectFixture struct {
	fx          *testutil.Fixture
	workspaceID string
	member      string
	projectID   string
	marker      string
}

func newRequireProjectFixture(t *testing.T) requireProjectFixture {
	t.Helper()
	marker := fmt.Sprintf("rip%d", time.Now().UnixNano())
	fx := testutil.New(testPool, "", testUserID)
	workspaceID := fx.Workspace(t, marker+" ws", marker)
	fx.WorkspaceID = workspaceID
	fx.Member(t, workspaceID, testUserID, "owner")
	member := fx.User(t, marker+" member", marker+"-member@multica.test")
	fx.Member(t, workspaceID, member, "member")
	projectID := fx.Project(t, marker+" project")
	fx.Cleanup(t, `DELETE FROM issue WHERE workspace_id = $1`, workspaceID)
	return requireProjectFixture{fx: fx, workspaceID: workspaceID, member: member, projectID: projectID, marker: marker}
}

func (f requireProjectFixture) setRequired(t *testing.T, on bool) {
	t.Helper()
	f.fx.Exec(t, `UPDATE workspace SET settings = settings || jsonb_build_object('require_issue_project', $2::boolean) WHERE id = $1`, f.workspaceID, on)
}

func (f requireProjectFixture) request(method, path, userID string, body any) *http.Request {
	req := asUser(newRequest(method, path, body), userID)
	req.Header.Set("X-Workspace-ID", f.workspaceID)
	return req
}

func (f requireProjectFixture) create(t *testing.T, userID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body["title"] = f.marker + " " + fmt.Sprint(time.Now().UnixNano())
	rec := httptest.NewRecorder()
	testHandler.CreateIssue(rec, f.request(http.MethodPost, "/api/issues", userID, body))
	return rec
}

func wantProjectRequired(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusBadRequest || body.Code != "project_required" {
		t.Fatalf("got %d %s, want 400 project_required", rec.Code, rec.Body.String())
	}
}

func TestRequireIssueProjectSettingPreservesOtherSettings(t *testing.T) {
	f := newRequireProjectFixture(t)
	f.fx.Exec(t, `UPDATE workspace SET settings = '{"github_enabled":true}' WHERE id = $1`, f.workspaceID)
	rec := httptest.NewRecorder()
	path := "/api/workspaces/" + f.workspaceID
	req := f.request(http.MethodPatch, path, testUserID, map[string]any{
		"settings": map[string]any{"require_issue_project": true},
	})
	testHandler.UpdateWorkspace(rec, withURLParam(req, "id", f.workspaceID))
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d %s", rec.Code, rec.Body.String())
	}
	var preservesBoth bool
	f.fx.QueryRow(t, `SELECT settings @> '{"github_enabled":true,"require_issue_project":true}' FROM workspace WHERE id = $1`, f.workspaceID).Scan(&preservesBoth)
	if !preservesBoth {
		t.Fatal("saving only the project rule removed another workspace setting")
	}
}

func TestRequireIssueProjectRechecksRemovalAfterLocking(t *testing.T) {
	f := newRequireProjectFixture(t)
	f.setRequired(t, true)
	for _, route := range []string{"field", "atomic", "batch"} {
		t.Run(route, func(t *testing.T) {
			id := f.fx.Issue(t, f.marker+" "+route, nil)
			ctx := t.Context()
			params := db.UpdateIssueParams{ID: parseUUID(id)}
			fields := map[string]json.RawMessage{"project_id": json.RawMessage(`null`)}
			before, err := testHandler.Queries.GetIssue(ctx, params.ID)
			if err != nil || before.ProjectID.Valid {
				t.Fatalf("expected initial issue without a project, got %#v (%v)", before.ProjectID, err)
			}
			// Another write assigns the project after our unlocked read.
			f.fx.Exec(t, `UPDATE issue SET project_id = $2 WHERE id = $1`, id, f.projectID)
			ws := parseUUID(f.workspaceID)
			switch route {
			case "field":
				_, _, err = testHandler.updateIssueWithStatusGuard(ctx, ws, "", params, fields, false)
			case "atomic":
				_, _, _, err = testHandler.updateIssueAtomically(ctx, ws, params, fields, nil, nil, nil, nil, nil, "", false)
			case "batch":
				_, err = testHandler.writeBatchIssue(ctx, ws, before, &params, fields, false, "", nil, nil)
			}
			if !errors.Is(err, service.ErrProjectRequired) {
				t.Fatalf("wanted project_required using the locked row, got %v", err)
			}
			current, err := testHandler.Queries.GetIssue(ctx, params.ID)
			if err != nil || current.ProjectID != parseUUID(f.projectID) {
				t.Fatalf("the concurrently assigned project was not preserved: %#v (%v)", current.ProjectID, err)
			}
		})
	}
}

// With the setting off (the default), an issue outside any project is
// created exactly as before.
func TestRequireIssueProjectOffKeepsIssuesWithoutProject(t *testing.T) {
	f := newRequireProjectFixture(t)
	if rec := f.create(t, f.member, map[string]any{}); rec.Code != http.StatusCreated {
		t.Fatalf("create without project = %d %s, want 201", rec.Code, rec.Body.String())
	}
	f.setRequired(t, false)
	if rec := f.create(t, f.member, map[string]any{}); rec.Code != http.StatusCreated {
		t.Fatalf("create without project, setting false = %d %s, want 201", rec.Code, rec.Body.String())
	}
}

// With the setting on, every new issue needs a project: a direct one, or a
// parent's that a sub-issue inherits.
func TestRequireIssueProjectRejectsIssuesWithoutProject(t *testing.T) {
	f := newRequireProjectFixture(t)
	f.setRequired(t, true)
	for _, actor := range []string{testUserID, f.member} {
		wantProjectRequired(t, f.create(t, actor, map[string]any{}))
	}
	if rec := f.create(t, f.member, map[string]any{"project_id": f.projectID}); rec.Code != http.StatusCreated {
		t.Fatalf("create with project = %d %s, want 201", rec.Code, rec.Body.String())
	}

	inProject := f.fx.Issue(t, f.marker+" parent in project", testutil.Cols{"project_id": f.projectID, "number": 900001})
	if rec := f.create(t, f.member, map[string]any{"parent_issue_id": inProject}); rec.Code != http.StatusCreated {
		t.Fatalf("sub-issue of a project issue = %d %s, want 201", rec.Code, rec.Body.String())
	}
	outside := f.fx.Issue(t, f.marker+" legacy parent", testutil.Cols{"number": 900002})
	wantProjectRequired(t, f.create(t, f.member, map[string]any{"parent_issue_id": outside}))

	var stray int
	f.fx.QueryRow(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND project_id IS NULL AND title LIKE $2`,
		f.workspaceID, f.marker+" 1%").Scan(&stray)
	if stray != 0 {
		t.Fatalf("refused creates still wrote %d issues without a project", stray)
	}
}

// An agent run creates issues through the same endpoint and is held to the
// same rule.
func TestRequireIssueProjectAppliesToAgentRuns(t *testing.T) {
	f := newRequireProjectFixture(t)
	f.setRequired(t, true)
	runtime := f.fx.Runtime(t, f.marker+" runtime")
	agent := f.fx.Agent(t, f.marker+" agent", runtime)
	task := f.fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "status": "running",
		"originator_user_id": testUserID, "accountable_user_id": testUserID})
	call := func(body map[string]any) *httptest.ResponseRecorder {
		body["title"] = f.marker + " agent " + fmt.Sprint(time.Now().UnixNano())
		req := f.request(http.MethodPost, "/api/issues", testUserID, body)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		rec := httptest.NewRecorder()
		testHandler.CreateIssue(rec, req)
		return rec
	}
	wantProjectRequired(t, call(map[string]any{}))
	if rec := call(map[string]any{"project_id": f.projectID}); rec.Code != http.StatusCreated {
		t.Fatalf("agent create with project = %d %s, want 201", rec.Code, rec.Body.String())
	}
}

// Taking an issue out of its project would leave it in no project, so the
// setting refuses that too, one issue at a time or in a batch. Issues that
// were already outside any project are left alone and stay editable.
func TestRequireIssueProjectRefusesRemovingProject(t *testing.T) {
	f := newRequireProjectFixture(t)
	issue := f.fx.Issue(t, f.marker+" in project", testutil.Cols{"project_id": f.projectID, "number": 900011})
	legacy := f.fx.Issue(t, f.marker+" legacy", testutil.Cols{"number": 900012})
	f.setRequired(t, true)

	update := func(id string, body map[string]any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		testHandler.UpdateIssue(rec, withURLParam(f.request(http.MethodPut, "/api/issues/"+id, f.member, body), "id", id))
		return rec
	}
	wantProjectRequired(t, update(issue, map[string]any{"project_id": nil}))
	if rec := update(legacy, map[string]any{"title": f.marker + " legacy renamed"}); rec.Code != http.StatusOK {
		t.Fatalf("edit legacy issue = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if rec := update(legacy, map[string]any{"project_id": f.projectID}); rec.Code != http.StatusOK {
		t.Fatalf("move legacy issue into a project = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// A batch skips the issues that would leave their project, with
	// project_required, and still updates the ones already outside any
	// project, the same way a single update lets them re-send null.
	other := f.fx.Issue(t, f.marker+" other legacy", testutil.Cols{"number": 900013})
	rec := httptest.NewRecorder()
	testHandler.BatchUpdateIssues(rec, f.request(http.MethodPost, "/api/issues/batch-update", f.member, map[string]any{
		"issue_ids": []string{issue, other}, "updates": map[string]any{"project_id": nil, "priority": "high"},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("batch = %d %s, want 200 with per-issue results", rec.Code, rec.Body.String())
	}
	var batch struct {
		Results []struct {
			IssueID string `json:"issue_id"`
			Outcome string `json:"outcome"`
			Code    string `json:"code"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil {
		t.Fatalf("decode batch: %v", err)
	}
	outcomes := map[string]string{}
	for _, r := range batch.Results {
		outcomes[r.IssueID] = r.Outcome + "/" + r.Code
	}
	if got := outcomes[issue]; got != "skipped/project_required" {
		t.Fatalf("issue in a project: outcome %q, want skipped/project_required (%s)", got, rec.Body.String())
	}
	if got := outcomes[other]; got == "" || got[:7] == "skipped" {
		t.Fatalf("issue already outside a project: outcome %q, want updated (%s)", got, rec.Body.String())
	}
	var priority string
	f.fx.QueryRow(t, `SELECT priority FROM issue WHERE id = $1`, other).Scan(&priority)
	if priority != "high" {
		t.Fatalf("issue outside a project was not updated: priority %q", priority)
	}

	var projectID *string
	f.fx.QueryRow(t, `SELECT project_id::text FROM issue WHERE id = $1`, issue).Scan(&projectID)
	if projectID == nil || *projectID != f.projectID {
		t.Fatalf("issue left its project after refused updates: %v", projectID)
	}
}

// Quick-create hands the title to an agent that files the issue later. It is
// refused up front instead of queueing a run whose create would fail.
func TestRequireIssueProjectRefusesQuickCreateWithoutProject(t *testing.T) {
	f := newRequireProjectFixture(t)
	f.setRequired(t, true)
	runtime := f.fx.Runtime(t, f.marker+" qc runtime", testutil.Cols{"metadata": testutil.Raw(`'{"cli_version":"99.0.0"}'::jsonb`)})
	agent := f.fx.Agent(t, f.marker+" qc agent", runtime)
	f.fx.Cleanup(t, `DELETE FROM agent_task_queue WHERE agent_id = $1`, agent)
	call := func(body map[string]any) *httptest.ResponseRecorder {
		body["prompt"] = "file a task"
		body["agent_id"] = agent
		rec := httptest.NewRecorder()
		testHandler.QuickCreateIssue(rec, f.request(http.MethodPost, "/api/issues/quick-create", testUserID, body))
		return rec
	}
	wantProjectRequired(t, call(map[string]any{}))
	if n := f.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, agent); n != 0 {
		t.Fatalf("refused quick-create queued %d task(s)", n)
	}
	if rec := call(map[string]any{"project_id": f.projectID}); rec.Code != http.StatusAccepted {
		t.Fatalf("quick-create with project = %d %s, want 202", rec.Code, rec.Body.String())
	}
}

// The setting is a boolean; anything else is refused rather than stored.
func TestRequireIssueProjectSettingMustBeBoolean(t *testing.T) {
	f := newRequireProjectFixture(t)
	call := func(value any) *httptest.ResponseRecorder {
		req := withURLParam(f.request(http.MethodPatch, "/api/workspaces/"+f.workspaceID, testUserID,
			map[string]any{"settings": map[string]any{"require_issue_project": value}}), "id", f.workspaceID)
		rec := httptest.NewRecorder()
		testHandler.UpdateWorkspace(rec, req)
		return rec
	}
	if rec := call("yes"); rec.Code != http.StatusBadRequest {
		t.Fatalf("string value = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if rec := call(true); rec.Code != http.StatusOK {
		t.Fatalf("true = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var stored bool
	f.fx.QueryRow(t, `SELECT COALESCE((settings->>'require_issue_project')::boolean, false) FROM workspace WHERE id = $1`, f.workspaceID).Scan(&stored)
	if !stored {
		t.Fatal("setting was not stored")
	}
}

// A redelivered webhook whose run already created its issue repairs the
// missing task, even when the workspace started requiring a project after the
// issue was created: the rule is for new issues, not for finishing old runs.
// (dispatchCreateIssue also applies the rule only after its own replay check,
// for a worker that reaches it while another one is finishing the same run.)
func TestRequireIssueProjectKeepsWebhookRunRepair(t *testing.T) {
	ctx := context.Background()
	agentID := createWebhookTestAgent(t, "Require project repair agent")
	apID := createWebhookTestAutopilot(t, agentID, "active", "create_issue")
	trig := createWebhookTriggerViaHandler(t, apID)
	deliveryID := requireAcceptedWebhookResponse(t, postWebhook(t, *trig.WebhookToken,
		map[string]any{"event": "require-project-repair"}, map[string]string{"Idempotency-Key": "require-project-repair"}))
	first := processQueuedWebhookDelivery(t, deliveryID)
	run, err := testHandler.Queries.GetAutopilotRun(ctx, first.AutopilotRunID)
	if err != nil || !run.IssueID.Valid {
		t.Fatalf("load create_issue run: run=%#v err=%v", run, err)
	}
	issueID := uuidToString(run.IssueID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1`, issueID)
	})

	// Crash window: the issue committed but its task was never queued.
	dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	dbfx.Exec(t, `UPDATE webhook_delivery SET status = 'queued', autopilot_run_id = NULL, available_at = now(),
		lease_token = NULL, lease_expires_at = NULL WHERE id = $1`, deliveryID)
	// The workspace starts requiring a project; the autopilot has none.
	dbfx.Exec(t, `UPDATE workspace SET settings = settings || '{"require_issue_project": true}'::jsonb WHERE id = $1`, testWorkspaceID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `UPDATE workspace SET settings = settings - 'require_issue_project' WHERE id = $1`, testWorkspaceID)
	})

	second := processQueuedWebhookDelivery(t, deliveryID)
	if got := uuidToString(second.AutopilotRunID); got != uuidToString(first.AutopilotRunID) {
		t.Fatalf("repair should reuse run: got %s want %s", got, uuidToString(first.AutopilotRunID))
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID); n != 1 {
		t.Fatalf("expected the issue's task to be repaired, got %d tasks", n)
	}
}
