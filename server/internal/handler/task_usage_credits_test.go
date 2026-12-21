package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestReportTaskUsageStoresCreditsSeparatelyFromTokens(t *testing.T) {
	issueID := dbfx.Issue(t, "credits usage")
	agentID := dbfx.Agent(t, "credits usage agent", testRuntimeID)
	creditsTask := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	tokenTask := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	zeroTask := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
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
	// A confirmed zero on the platform is distinct from an absent amount.
	report(zeroTask, map[string]any{"provider": "agents_api", "model": "", "credits_micros": 0})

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
	zero := usage[zeroTask]
	if len(zero) != 1 || zero[0].Provider != "agents_api" || zero[0].InputTokens != 0 || zero[0].OutputTokens != 0 || zero[0].CreditsMicros == nil || *zero[0].CreditsMicros != 0 {
		t.Fatalf("zero-output usage = %+v, want a stored zero credit with no tokens", zero)
	}
}

func TestAgentsAPILateUsageOnCompletedTask(t *testing.T) {
	agentID := dbfx.Agent(t, "confirmed receipts", testRuntimeID)
	issueID := dbfx.Issue(t, "completed task usage")
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "completed"})
	for _, entry := range []map[string]any{
		{"provider": "agents_api", "model": "custom", "input_tokens": 7, "output_tokens": 20},
		{"provider": "agents_api", "credits_micros": 1234567},
		{"provider": "agents_api", "credits_micros": 1234567},
	} {
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage",
			map[string]any{"snapshot": true, "usage": []map[string]any{entry}}), "taskId", taskID)
		testutil.Call(t, testHandler.ReportTaskUsage, req).Want(http.StatusOK)
	}
	rows, err := testHandler.Queries.GetTaskUsage(t.Context(), parseUUID(taskID))
	if err != nil || len(rows) != 2 || rows[0].Model != "" || !rows[0].CreditsMicros.Valid || rows[0].CreditsMicros.Int64 != 1234567 ||
		rows[1].Model != "custom" || rows[1].CreditsMicros.Valid || rows[1].InputTokens != 7 || rows[1].OutputTokens != 20 {
		t.Fatalf("late or repeated snapshots lost confirmed usage: %+v, %v", rows, err)
	}
}
