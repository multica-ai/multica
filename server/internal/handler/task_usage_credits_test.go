package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestReportTaskUsageStoresCreditsSeparatelyFromTokens(t *testing.T) {
	issueID := dbfx.Issue(t, "credits usage")
	agentID := dbfx.Agent(t, "credits usage agent", testRuntimeID)
	creditsTask := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	tokenTask := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	report := func(taskID string, entry map[string]any) {
		t.Helper()
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage",
			map[string]any{"usage": []map[string]any{entry}}), "taskId", taskID)
		testutil.Call(t, testHandler.ReportTaskUsage, req).Want(http.StatusOK)
	}
	report(creditsTask, map[string]any{"provider": "qoder_cloud", "model": "", "credits_micros": 120000})
	// A retried terminal report replaces the figure instead of adding to it.
	report(creditsTask, map[string]any{"provider": "qoder_cloud", "model": "", "credits_micros": 350000})
	report(tokenTask, map[string]any{"provider": "anthropic", "model": "claude-opus-5", "input_tokens": 10, "credits_micros": -1})

	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs", nil), "id", issueID)
	var runs []AgentTaskResponse
	testutil.Call(t, testHandler.ListTasksByIssue, req).Want(http.StatusOK).JSON(&runs)
	usage := map[string][]TaskUsageData{}
	for _, run := range runs {
		usage[run.ID] = run.Usage
	}
	credits := usage[creditsTask]
	if len(credits) != 1 || credits[0].Provider != "qoder_cloud" || credits[0].CreditsMicros == nil || *credits[0].CreditsMicros != 350000 {
		t.Fatalf("credits task usage = %+v, want one qoder_cloud row with 350000 credits_micros", credits)
	}
	if credits[0].InputTokens != 0 || credits[0].CostUsdTicks != nil {
		t.Fatalf("credits row gained tokens or USD cost: %+v", credits[0])
	}
	tokens := usage[tokenTask]
	if len(tokens) != 1 || tokens[0].CreditsMicros != nil {
		t.Fatalf("token task usage = %+v, want no credits", tokens)
	}
}

// A replayed terminal report and a repeated rollup must still account for one
// run. Exercise the wire shape, including the real-time coverage query.
func TestDashboardQoderCNCredits(t *testing.T) {
	issueID := dbfx.Issue(t, "Qoder CN credits")
	agentID := dbfx.Agent(t, "Qoder CN agent", testRuntimeID)
	now := time.Now().UTC()
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": testRuntimeID, "status": "completed",
		"started_at": now.Add(-time.Minute), "completed_at": now,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), "DELETE FROM task_usage_hourly WHERE agent_id = $1", agentID)
	})
	// Give this model a fixture-specific key even in workspace-wide daily rows.
	model := "dfmodel-" + agentID
	for range 2 {
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage",
			map[string]any{"usage": []map[string]any{{"provider": "qoderclicn", "model": model, "credits_micros": 1001397}}}), "taskId", taskID)
		testutil.Call(t, testHandler.ReportTaskUsage, req).Want(http.StatusOK)
		var affected int64
		dbfx.QueryRow(t, "SELECT rollup_task_usage_hourly_window($1, $2)", now.Add(-time.Minute), now.Add(time.Minute)).Scan(&affected)
	}
	var runs []DashboardAgentRunTimeResponse
	testutil.Call(t, testHandler.GetDashboardAgentRunTime, newRequest(http.MethodGet, "/api/dashboard/agent-runtime?days=7", nil)).Want(http.StatusOK).JSON(&runs)
	var metered int32
	for _, run := range runs {
		if run.AgentID == agentID {
			metered = run.MeteredTaskCount
		}
	}
	if metered != 1 {
		t.Fatalf("metered tasks = %d, want 1", metered)
	}
	for path, handler := range map[string]http.HandlerFunc{
		"daily":    testHandler.GetDashboardUsageDaily,
		"by-agent": testHandler.GetDashboardUsageByAgent,
		"by-squad": testHandler.GetDashboardUsageBySquad,
	} {
		var rows []struct {
			Model         string `json:"model"`
			CreditsMicros int64  `json:"credits_micros"`
			Cost          int64  `json:"cost_usd_ticks"`
			Input         int64  `json:"input_tokens"`
			Output        int64  `json:"output_tokens"`
		}
		testutil.Call(t, handler, newRequest(http.MethodGet, "/api/dashboard/usage/"+path+"?days=7", nil)).Want(http.StatusOK).JSON(&rows)
		var credits int64
		for _, row := range rows {
			if row.Model != model {
				continue
			}
			credits += row.CreditsMicros
			if row.Cost != 0 || row.Input != 0 || row.Output != 0 {
				t.Errorf("%s: unexpected tokens or USD: %+v", path, row)
			}
		}
		if credits != 1001397 {
			t.Errorf("%s: got %d credits_micros, want 1001397", path, credits)
		}
	}
}

func TestRestrictedDashboardCredits(t *testing.T) {
	restricted := map[string]struct{}{"a": {}, "b": {}}
	rows := foldRestrictedUsageByAgent([]DashboardUsageByAgentResponse{
		{AgentID: "a", Provider: "qoderclicn", Model: "dfmodel", CreditsMicros: new(int64(1_001_397))},
		{AgentID: "b", Provider: "qoderclicn", Model: "dfmodel", CreditsMicros: new(int64(1))},
		{AgentID: "b", Provider: "qoder_cloud", CreditsMicros: dashboardCredits(0, true)},
		{AgentID: "a", Provider: "other", CreditsMicros: dashboardCredits(0, false)},
	}, restricted)
	if len(rows) != 3 || rows[0].CreditsMicros == nil || *rows[0].CreditsMicros != 1_001_398 ||
		rows[1].CreditsMicros == nil || *rows[1].CreditsMicros != 0 || rows[2].CreditsMicros != nil {
		t.Fatalf("restricted credit totals = %+v", rows)
	}
}
