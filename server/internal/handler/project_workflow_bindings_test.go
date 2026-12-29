package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Project workflow binding tests (MUL-12100).

func listProjectWorkflowBindings(t *testing.T, projectID string) *testutil.Response {
	t.Helper()
	req := withURLParam(workflowRequest("GET", "/api/projects/"+projectID+"/workflows", nil), "id", projectID)
	return testutil.Call(t, testHandler.ListProjectWorkflowBindings, req)
}

func setProjectWorkflowBindings(t *testing.T, projectID string, ids []string) *testutil.Response {
	t.Helper()
	req := withURLParam(workflowRequest("PUT", "/api/projects/"+projectID+"/workflows", map[string]any{
		"workflow_ids": ids,
	}), "id", projectID)
	return testutil.Call(t, testHandler.SetProjectWorkflowBindings, req)
}

func bindingsIDs(t *testing.T, resp *testutil.Response) []string {
	t.Helper()
	var body struct {
		WorkflowIDs []string `json:"workflow_ids"`
	}
	resp.JSON(&body)
	return body.WorkflowIDs
}

// defaultWorkflowID stores (and cleans up) the workspace's Default row.
func defaultWorkflowID(t *testing.T) string {
	t.Helper()
	resetDefaultWorkflow(t)
	var list struct {
		Workflows []IssueWorkflowResponse `json:"workflows"`
	}
	testutil.Call(t, testHandler.ListIssueWorkflows, workflowRequest("GET", "/api/issue-workflows", nil)).Want(http.StatusOK).JSON(&list)
	for _, wf := range list.Workflows {
		if wf.IsDefault {
			return wf.ID
		}
	}
	t.Fatal("no Default workflow in the workspace list")
	return ""
}

// A project that has never written a binding list keeps answering its legacy
// alias (or the workspace Default) as its one entry, so views can render the
// submenu before any binding write.
func TestListProjectWorkflowBindingsLegacyProject(t *testing.T) {
	seedTestCatalog(t)
	projectID := createWorkflowTestProject(t, "Legacy bindings")
	wf := createTestWorkflow(t, "Legacy binding target "+workflowTestSuffix(), "in_progress")
	setProjectWorkflow(t, projectID, map[string]any{"workflow_id": wf.ID}).Want(http.StatusOK)

	resp := listProjectWorkflowBindings(t, projectID).Want(http.StatusOK)
	ids := bindingsIDs(t, resp)
	if len(ids) != 1 || ids[0] != wf.ID {
		t.Fatalf("legacy project bindings = %v; want [%s]", ids, wf.ID)
	}
}

func TestSetProjectWorkflowBindingsOrdersAndGuards(t *testing.T) {
	seedTestCatalog(t)
	projectID := createWorkflowTestProject(t, "Bindings guards")
	w1 := createTestWorkflow(t, "Bindings first "+workflowTestSuffix(), "in_progress")
	w2 := createTestWorkflow(t, "Bindings second "+workflowTestSuffix(), "in_review")

	// An empty list refuses: a project always keeps at least one workflow.
	setProjectWorkflowBindings(t, projectID, nil).Want(http.StatusBadRequest)
	// A duplicate entry refuses.
	setProjectWorkflowBindings(t, projectID, []string{w1.ID, w1.ID}).Want(http.StatusBadRequest)
	// An unknown workflow refuses.
	setProjectWorkflowBindings(t, projectID, []string{w1.ID, "00000000-0000-0000-0000-000000000001"}).Want(http.StatusBadRequest)

	// The happy path writes the ordered list and reorders the default role.
	setProjectWorkflowBindings(t, projectID, []string{w1.ID, w2.ID}).Want(http.StatusOK)
	if ids := bindingsIDs(t, listProjectWorkflowBindings(t, projectID).Want(http.StatusOK)); len(ids) != 2 || ids[0] != w1.ID || ids[1] != w2.ID {
		t.Fatalf("bindings = %v; want [%s %s]", ids, w1.ID, w2.ID)
	}
	var alias *string
	dbfx.QueryRow(t, `SELECT workflow_id::text FROM project WHERE id = $1`, projectID).Scan(&alias)
	if alias == nil || *alias != w1.ID {
		t.Fatalf("project alias = %v; want %s", alias, w1.ID)
	}

	// Reordering to put w2 first moves the alias and re-homes the
	// default-following issues onto w1, the workflow they already belong to.
	issueID := dbfx.Issue(t, "Follows the default", testutil.Cols{"project_id": projectID, "status": "todo"})
	setProjectWorkflowBindings(t, projectID, []string{w2.ID, w1.ID}).Want(http.StatusOK)
	var materialized *string
	dbfx.QueryRow(t, `SELECT workflow_id::text FROM issue WHERE id = $1`, issueID).Scan(&materialized)
	if materialized == nil || *materialized != w1.ID {
		t.Fatalf("issue workflow = %v; want %s (materialized to its old default)", materialized, w1.ID)
	}
	var alias2 *string
	dbfx.QueryRow(t, `SELECT workflow_id::text FROM project WHERE id = $1`, projectID).Scan(&alias2)
	if alias2 == nil || *alias2 != w2.ID {
		t.Fatalf("project alias after reorder = %v; want %s", alias2, w2.ID)
	}
	if ids := bindingsIDs(t, listProjectWorkflowBindings(t, projectID).Want(http.StatusOK)); len(ids) != 2 || ids[0] != w2.ID || ids[1] != w1.ID {
		t.Fatalf("bindings after reorder = %v; want [%s %s]", ids, w2.ID, w1.ID)
	}

	// Unbinding a workflow that still holds issues refuses with 409.
	resp := setProjectWorkflowBindings(t, projectID, []string{w2.ID})
	if resp.Code != http.StatusConflict {
		t.Fatalf("unbind non-empty workflow = %d; want 409", resp.Code)
	}
	var errBody struct {
		Code string `json:"code"`
	}
	resp.JSON(&errBody)
	if errBody.Code != "workflow_in_use" {
		t.Fatalf("error code = %q; want workflow_in_use", errBody.Code)
	}
	// Deleting the issue frees the binding.
	dbfx.Exec(t, `DELETE FROM issue WHERE id = $1`, issueID)
	setProjectWorkflowBindings(t, projectID, []string{w2.ID}).Want(http.StatusOK)
	if ids := bindingsIDs(t, listProjectWorkflowBindings(t, projectID).Want(http.StatusOK)); len(ids) != 1 || ids[0] != w2.ID {
		t.Fatalf("bindings after unbind = %v; want [%s]", ids, w2.ID)
	}
}

func TestSetProjectWorkflowBindingsDefaultRow(t *testing.T) {
	seedTestCatalog(t)
	projectID := createWorkflowTestProject(t, "Bindings default row")
	def := defaultWorkflowID(t)
	w1 := createTestWorkflow(t, "Bindings with default "+workflowTestSuffix(), "in_progress")

	// Binding the Default row first keeps project.workflow_id NULL, because
	// NULL keeps meaning the workspace Default workflow.
	setProjectWorkflowBindings(t, projectID, []string{def, w1.ID}).Want(http.StatusOK)
	var alias *string
	dbfx.QueryRow(t, `SELECT workflow_id::text FROM project WHERE id = $1`, projectID).Scan(&alias)
	if alias != nil {
		t.Fatalf("project alias with Default first = %v; want NULL", alias)
	}
	if ids := bindingsIDs(t, listProjectWorkflowBindings(t, projectID).Want(http.StatusOK)); len(ids) != 2 || ids[0] != def || ids[1] != w1.ID {
		t.Fatalf("bindings = %v; want [%s %s]", ids, def, w1.ID)
	}
}

// The legacy switch stays the default-workflow alias: it moves the chosen
// workflow to the front of the binding list and re-homes only the
// default-following issues, remapping their statuses onto the new default.
// Issues explicitly bound to another workflow keep their workflow and status.
func TestSetProjectWorkflowLegacySwitchKeepsBoundIssues(t *testing.T) {
	seedTestCatalog(t)
	projectID := createWorkflowTestProject(t, "Legacy switch")
	w1 := createTestWorkflow(t, "Legacy switch from "+workflowTestSuffix(), "in_progress")
	w2 := createTestWorkflow(t, "Legacy switch to "+workflowTestSuffix(), "in_review")

	setProjectWorkflowBindings(t, projectID, []string{w1.ID, w2.ID}).Want(http.StatusOK)
	// A default-following issue on a status w2 does not list, and a bound one.
	follower := dbfx.Issue(t, "Follows default", testutil.Cols{"project_id": projectID, "status": "in_progress"})
	bound := dbfx.Issue(t, "Bound to w1", testutil.Cols{"project_id": projectID, "status": "in_progress"})
	dbfx.Exec(t, `UPDATE issue SET workflow_id = $1 WHERE id = $2`, w1.ID, bound)

	setProjectWorkflow(t, projectID, map[string]any{
		"workflow_id":    w2.ID,
		"status_mapping": map[string]any{"in_progress": "in_review"},
	}).Want(http.StatusOK)

	// The default-following issue keeps following the default (NULL) and is
	// remapped onto the new default's steps.
	var followerStatus string
	var followerWf *string
	dbfx.QueryRow(t, `SELECT status, workflow_id::text FROM issue WHERE id = $1`, follower).Scan(&followerStatus, &followerWf)
	if followerWf != nil {
		t.Fatalf("default-following issue workflow = %v; want NULL", followerWf)
	}
	if followerStatus != "in_review" {
		t.Fatalf("default-following issue status = %q; want in_review", followerStatus)
	}
	// The explicitly bound issue keeps its workflow and its status.
	var boundStatus string
	var boundWf *string
	dbfx.QueryRow(t, `SELECT status, workflow_id::text FROM issue WHERE id = $1`, bound).Scan(&boundStatus, &boundWf)
	if boundWf == nil || *boundWf != w1.ID {
		t.Fatalf("bound issue workflow = %v; want %s", boundWf, w1.ID)
	}
	if boundStatus != "in_progress" {
		t.Fatalf("bound issue status = %q; want in_progress", boundStatus)
	}

	// The binding list keeps both entries, new default first.
	if ids := bindingsIDs(t, listProjectWorkflowBindings(t, projectID).Want(http.StatusOK)); len(ids) != 2 || ids[0] != w2.ID || ids[1] != w1.ID {
		t.Fatalf("bindings after legacy switch = %v; want [%s %s]", ids, w2.ID, w1.ID)
	}
	var alias *string
	dbfx.QueryRow(t, `SELECT workflow_id::text FROM project WHERE id = $1`, projectID).Scan(&alias)
	if alias == nil || *alias != w2.ID {
		t.Fatalf("project alias after legacy switch = %v; want %s", alias, w2.ID)
	}
}

// New issues may be created inside one of the project's bindings; other
// workflows refuse. Omitting workflow_id follows the project default.
func TestCreateIssueWorkflowMembership(t *testing.T) {
	seedTestCatalog(t)
	projectID := createWorkflowTestProject(t, "Create membership")
	w1 := createTestWorkflow(t, "Create membership wf "+workflowTestSuffix(), "in_progress")
	setProjectWorkflowBindings(t, projectID, []string{w1.ID}).Want(http.StatusOK)

	var created IssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title": "Inside the binding", "status": "in_progress", "project_id": projectID, "workflow_id": w1.ID,
	})).Want(http.StatusCreated).JSON(&created)
	if created.WorkflowID == nil || *created.WorkflowID != w1.ID {
		t.Fatalf("created issue workflow = %v; want %s", created.WorkflowID, w1.ID)
	}

	var defaultCreated IssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title": "Follows the default", "status": "todo", "project_id": projectID,
	})).Want(http.StatusCreated).JSON(&defaultCreated)
	if defaultCreated.WorkflowID != nil {
		t.Fatalf("default-created issue workflow = %v; want NULL", defaultCreated.WorkflowID)
	}

	// A workflow outside the project's bindings refuses.
	w2 := createTestWorkflow(t, "Create membership stranger "+workflowTestSuffix(), "in_review")
	testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title": "Outside the bindings", "status": "todo", "project_id": projectID, "workflow_id": w2.ID,
	})).Want(http.StatusBadRequest)
}

// The table query's workflow filter narrows to the issues that belong to one
// workflow: created inside it, or default-following on a project whose
// default resolves to it. A projectless issue belongs to no workflow.
func TestIssueTableQueryWorkflowFilter(t *testing.T) {
	seedTestCatalog(t)
	projectID := createWorkflowTestProject(t, "Query workflow filter")
	w1 := createTestWorkflow(t, "Query filter first "+workflowTestSuffix(), "in_progress")
	w2 := createTestWorkflow(t, "Query filter second "+workflowTestSuffix(), "in_review")
	setProjectWorkflowBindings(t, projectID, []string{w1.ID, w2.ID}).Want(http.StatusOK)

	bound := dbfx.Issue(t, "Bound member", testutil.Cols{"project_id": projectID, "status": "todo"})
	follower := dbfx.Issue(t, "Default follower", testutil.Cols{"project_id": projectID, "status": "todo"})
	stray := dbfx.Issue(t, "No project", testutil.Cols{"status": "todo"})
	dbfx.Exec(t, `UPDATE issue SET workflow_id = $1 WHERE id = $2`, w1.ID, bound)

	fixture := map[string]bool{bound: true, follower: true, stray: true}
	rows := func(workflowID string) []string {
		t.Helper()
		var response issueTableRowsResponse
		testutil.Call(t, testHandler.ListIssueTableRows,
			newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
				Query: issueTableQuerySpec{
					Scope:   issueTableScope{Kind: "workspace"},
					Filters: issueTableFiltersRequest{WorkflowID: workflowID},
					Sort:    issueTableSortRequest{Field: "title", Direction: "asc"},
				},
				Group: issueTableGroupSpec{Kind: "none"},
				Page:  issueTablePageRequest{Limit: 100},
			}),
		).Want(http.StatusOK).JSON(&response)
		var got []string
		for _, row := range response.Rows {
			if fixture[row.Issue.ID] {
				got = append(got, row.Issue.ID)
			}
		}
		return got
	}

	// The project's default workflow holds both the bound issue and the
	// default-following one; the second binding holds only its own members —
	// none here — and the projectless issue holds nothing anywhere.
	if got := rows(w1.ID); len(got) != 2 || got[0] != bound || got[1] != follower {
		t.Fatalf("first workflow rows = %v; want [%s %s]", got, bound, follower)
	}
	if got := rows(w2.ID); len(got) != 0 {
		t.Fatalf("second workflow rows = %v; want none", got)
	}
}
