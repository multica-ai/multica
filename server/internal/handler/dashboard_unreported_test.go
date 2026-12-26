package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestDashboardUnreportedRuns(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "coverage", runtimeID)
	projectID := dbfx.Project(t, "coverage")
	issueID := dbfx.Issue(t, "coverage", testutil.Cols{"project_id": projectID})
	squadID := dbfx.Squad(t, "coverage", agentID)
	now := time.Now().UTC()
	finished := testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID, "status": "completed",
		"started_at": now.Add(-time.Minute), "completed_at": now,
	}
	completed := dbfx.Task(t, agentID, finished)
	cancelled := dbfx.Task(t, agentID, finished, testutil.Cols{"status": "cancelled", "squad_id": squadID, "is_leader_task": true})
	failed := dbfx.Task(t, agentID, finished, testutil.Cols{
		"status": "failed", "usage_squad_id": squadID, "delegated_from_task_id": cancelled,
		"failure_reason": "agent_error.process_failure", "error": "private error text",
	})
	early := dbfx.Task(t, agentID, finished, testutil.Cols{"status": "failed", "failure_reason": "environment_prepare_failed"})
	// No rollup. Both the zero report and partial input-only usage already count.
	report := func(id, model string, tokens int) {
		dbfx.Insert(t, "task_usage", testutil.Cols{
			"task_id": id, "provider": "test", "model": model, "input_tokens": tokens, "output_tokens": 0,
		})
	}
	report(dbfx.Task(t, agentID, finished, testutil.Cols{"status": "failed"}), "zero", 0)
	partial := dbfx.Task(t, agentID, finished, testutil.Cols{"status": "cancelled"})
	report(partial, "partial", 42)
	report(partial, "second", 8)
	dbfx.Task(t, agentID, finished, testutil.Cols{"started_at": nil, "status": "failed"})
	dbfx.Task(t, agentID, finished, testutil.Cols{"status": "running", "completed_at": nil})
	dbfx.Task(t, agentID, finished, testutil.Cols{"issue_id": dbfx.Issue(t, "other")})
	dbfx.Task(t, agentID, finished, testutil.Cols{"started_at": now.AddDate(0, 0, -6), "completed_at": now.AddDate(0, 0, -5)})
	useDashboardHistoryLimit(t, historyDecision(entitlement.ActionEnforce, 3))

	check := func(filter string, want map[string]string) {
		t.Helper()
		params := "?days=30&tz=UTC&project_id=" + projectID + filter
		w := httptest.NewRecorder()
		testHandler.GetDashboardAgentRunTime(w, newRequest("GET", "/api/dashboard/agent-runtime"+params, nil))
		var runtime []DashboardAgentRunTimeResponse
		if err := json.Unmarshal(w.Body.Bytes(), &runtime); err != nil || len(runtime) != 1 ||
			runtime[0].AgentID != agentID || int(runtime[0].TaskCount-runtime[0].MeteredTaskCount) != len(want) {
			t.Fatalf("coverage %q: %s", filter, w.Body)
		}
		w = httptest.NewRecorder()
		testHandler.GetDashboardUnreportedRuns(w, newRequest("GET", "/api/dashboard/usage/unreported"+params+"&agent_id="+agentID, nil))
		var page unreportedRunsPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK ||
			w.Header().Get(HeaderDashboardHistoryLimit) != "3" || strings.Contains(w.Body.String(), "private error") ||
			strings.Contains(w.Body.String(), "failure_reason") || len(page.Runs) != len(want) {
			t.Fatalf("unexpected response %q: %d %s", filter, w.Code, w.Body)
		}
		got := map[string]string{}
		for _, run := range page.Runs {
			got[run.TaskID] = run.Reason
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("reasons %q = %v, want %v", filter, got, want)
		}
	}
	check("", map[string]string{completed: "completed", cancelled: "cancelled", failed: "failed", early: "failed_before_launch"})
	check("&squad_id="+squadID, map[string]string{cancelled: "cancelled", failed: "failed"})
	check("&squad_id=__standalone__", map[string]string{completed: "completed", early: "failed_before_launch"})
	report(completed, "late", 0)
	check("", map[string]string{cancelled: "cancelled", failed: "failed", early: "failed_before_launch"})
}

func TestDashboardUnreportedRunsAccessAndCursor(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID, ownerID, memberID := privateAgentTestFixture(t)
	foreign := dbfx.Workspace(t, "foreign", uuid.NewString())
	foreignAgent := dbfx.Agent(t, "foreign", "", testutil.Cols{"workspace_id": foreign})
	get := func(user, params string, status int) unreportedRunsPage {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.GetDashboardUnreportedRuns(w, newRequestAs(user, "GET", "/api/dashboard/usage/unreported?agent_id="+params, nil))
		var page unreportedRunsPage
		if w.Code != status || (status == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &page) != nil) {
			t.Fatalf("expected %d, got %d %s", status, w.Code, w.Body)
		}
		return page
	}
	get(memberID, agentID, http.StatusForbidden)
	get(ownerID, foreignAgent, http.StatusNotFound)
	get(ownerID, restrictedAgentsRowID, http.StatusBadRequest)
	get(ownerID, agentID+"&before=broken", http.StatusBadRequest)
	now := time.Now()
	issueID := dbfx.Issue(t, "tied timestamps")
	for range unreportedRunsPageSize + 1 {
		dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "status": "completed", "started_at": now, "completed_at": now})
	}
	first := get(ownerID, agentID, http.StatusOK)
	second := get(ownerID, agentID+"&before="+url.QueryEscape(first.NextCursor), http.StatusOK)
	if len(first.Runs) != unreportedRunsPageSize || first.NextCursor == "" || len(second.Runs) != 1 ||
		second.NextCursor != "" || second.Runs[0].TaskID >= first.Runs[len(first.Runs)-1].TaskID {
		t.Fatalf("cursor missed or repeated a run: %d + %d", len(first.Runs), len(second.Runs))
	}
}

func TestDashboardUnreportedRunsHiddenProject(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	agentID := createHandlerTestAgent(t, f.marker+"-coverage", []byte("[]"))
	id := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": f.secretIssue, "status": "completed", "runtime_id": handlerTestRuntimeID(t),
		"started_at": testutil.Raw("now() - interval '1 minute'"), "completed_at": testutil.Raw("now()"),
	})
	get := func(user, project string) string {
		t.Helper()
		w := httptest.NewRecorder()
		path := "/api/dashboard/usage/unreported?agent_id=" + agentID + "&project_id=" + project
		testHandler.GetDashboardUnreportedRuns(w, newRequestAs(user, "GET", path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(get(f.insider, f.projectID), id) {
		t.Fatal("project member cannot find the run")
	}
	for _, user := range []string{f.outsider, f.outsideAdmin} {
		hidden := get(user, f.projectID)
		if hidden != get(user, uuid.NewString()) || strings.Contains(hidden, id) {
			t.Fatalf("hidden project distinguishable from a missing project: %s", hidden)
		}
	}
}
