package handler

import (
	"context"
	"math"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestReportTaskUsageSnapshotsReplaceRowsAndOnlyMeterTerminal(t *testing.T) {
	issueID := dbfx.Issue(t, "live usage")
	agentID := dbfx.Agent(t, "live usage agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	m := obsmetrics.NewBusinessMetrics()
	h.TaskService.Metrics = m
	var updates []events.Event
	h.Bus.Subscribe(protocol.EventTaskUsage, func(e events.Event) { updates = append(updates, e) })
	path := "/api/daemon/tasks/" + taskID + "/usage"
	entry := TaskUsagePayload{Provider: "Anthropic", Model: "claude-opus-5", InputTokens: 100, OutputTokens: 50,
		CacheReadTokens: 20, CacheWriteTokens: 10, CostUSDTicks: 10_000_000_000}
	report := func(snapshot bool) {
		t.Helper()
		body := map[string]any{"usage": []TaskUsagePayload{entry}}
		if snapshot {
			body["snapshot"] = true
		}
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, path, body), "taskId", taskID)
		var response map[string]string
		testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK).JSON(&response)
		if response["status"] != "ok" {
			t.Fatalf("usage response = %v", response)
		}
	}

	// Neither malformed input nor an unrelated daemon may write or notify.
	bad := withURLParam(newOwnerDaemonRequest(http.MethodPost, path, map[string]any{
		"usage": []TaskUsagePayload{entry}, "snapshot": "yes",
	}), "taskId", taskID)
	testutil.Call(t, h.ReportTaskUsage, bad).Want(http.StatusBadRequest)
	denied := withURLParam(newDaemonTokenRequest(http.MethodPost, path, map[string]any{
		"usage": []TaskUsagePayload{entry}, "snapshot": true,
	}, uuid.NewString(), uuid.NewString()), "taskId", taskID)
	testutil.Call(t, h.ReportTaskUsage, denied).Want(http.StatusNotFound)
	empty := withURLParam(newOwnerDaemonRequest(http.MethodPost, path, map[string]any{"usage": []TaskUsagePayload{}, "snapshot": true}), "taskId", taskID)
	testutil.Call(t, h.ReportTaskUsage, empty).Want(http.StatusOK)
	if len(updates) != 0 {
		t.Fatal("rejected or empty usage published a refresh")
	}

	report(true)
	entry.InputTokens = 200
	report(true)
	rows, err := h.Queries.GetTaskUsage(context.Background(), parseUUID(taskID))
	if err != nil || len(rows) != 1 {
		t.Fatalf("snapshot rows = %v, err=%v; want one overwritten row", rows, err)
	}
	if rows[0].InputTokens != 200 || rows[0].Provider != "anthropic" || rows[0].CostUsdTicks.Int64 != entry.CostUSDTicks {
		t.Fatalf("latest cumulative snapshot was not preserved: %+v", rows[0])
	}
	for _, name := range []string{"multica_llm_tokens_total", "multica_llm_cost_usd_total"} {
		if got := counterValue(t, m, name); got != 0 {
			t.Errorf("snapshots incremented %s by %v", name, got)
		}
	}

	// Omitting snapshot is the existing daemon contract and still meters once.
	entry.InputTokens = 300
	report(false)
	rows, err = h.Queries.GetTaskUsage(context.Background(), parseUUID(taskID))
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 300 {
		t.Fatalf("terminal usage = %v, err=%v; want one row with 300 input tokens", rows, err)
	}
	if got := counterValue(t, m, "multica_llm_tokens_total"); got != 380 {
		t.Errorf("metered tokens = %v, want final total 380", got)
	}
	if got := counterValue(t, m, "multica_llm_cost_usd_total"); math.Abs(got-1) > 1e-10 {
		t.Errorf("metered cost = %v, want final cost $1", got)
	}
	if len(updates) != 3 {
		t.Fatalf("refresh events = %d, want one per successful report", len(updates))
	}
	for _, update := range updates {
		payload, ok := update.Payload.(protocol.TaskUsageUpdatedPayload)
		if !ok || update.WorkspaceID != testWorkspaceID || update.TaskID != taskID || payload.TaskID != taskID ||
			payload.IssueID != issueID || payload.ChatSessionID != "" || payload.DocID != "" {
			t.Errorf("usage refresh has wrong scope: %+v", update)
		}
	}
}

func TestReportTaskUsageEventCarriesChatScope(t *testing.T) {
	agentID := dbfx.Agent(t, "chat usage agent", testRuntimeID)
	sessionID := dbfx.ChatSession(t, agentID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"chat_session_id": sessionID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	var updates []events.Event
	h.Bus.Subscribe(protocol.EventTaskUsage, func(e events.Event) { updates = append(updates, e) })
	body := map[string]any{"usage": []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 1}}, "snapshot": true}
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
	testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)

	if len(updates) != 1 {
		t.Fatalf("refresh events = %d, want 1", len(updates))
	}
	// A chat run's usage must not read as an unscoped event, which clients
	// treat as a change to every open issue.
	payload, ok := updates[0].Payload.(protocol.TaskUsageUpdatedPayload)
	if !ok || payload.ChatSessionID != sessionID || payload.IssueID != "" || updates[0].ChatSessionID != sessionID {
		t.Fatalf("chat usage refresh has wrong scope: %+v", updates[0])
	}
}

func TestQuotaRefusalUsageRefreshAndRollup(t *testing.T) {
	agentID := dbfx.Agent(t, "quota only", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": dbfx.Issue(t, "quota refusal"), "runtime_id": testRuntimeID,
		"status": "failed", "failure_reason": "agent_error.provider_quota_limit",
		"started_at": testutil.Raw("now() - interval '2 seconds'"), "completed_at": testutil.Raw("now()"),
	})
	h := *testHandler
	h.Bus = events.New()
	updates := 0
	h.Bus.Subscribe(protocol.EventTaskUsage, func(e events.Event) {
		if e.TaskID == taskID {
			updates++
		}
	})
	entry := TaskUsagePayload{Provider: "codex", Model: "test-model", QuotaRefused: true}
	report := func(snapshot bool) {
		t.Helper()
		req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", map[string]any{
			"usage": []TaskUsagePayload{entry}, "snapshot": snapshot,
		})
		testutil.Call(t, h.ReportTaskUsage, withURLParam(req, "taskId", taskID)).Want(http.StatusOK)
	}
	report(true)
	if updates != 0 {
		t.Fatal("a snapshot cannot confirm a refusal")
	}
	report(false)
	report(false)
	if updates != 1 {
		t.Fatalf("got %d refresh events, want one for the first insert", updates)
	}

	// A metered run without a rollup row would leave the leaderboard pending.
	dbfx.Exec(t, `SELECT rollup_task_usage_hourly_window(now() - interval '5 minutes', now() + interval '1 minute')`)
	var tasks, tokens, cost int64
	dbfx.QueryRow(t, `SELECT task_count, input_tokens + output_tokens + cache_read_tokens + cache_write_tokens, cost_usd_ticks
        FROM task_usage_hourly WHERE workspace_id=$1 AND agent_id=$2 AND model=$3`, testWorkspaceID, agentID, entry.Model).Scan(&tasks, &tokens, &cost)
	if tasks != 1 || tokens != 0 || cost != 0 {
		t.Fatalf("rollup tasks=%d tokens=%d cost=%d, want 1/0/0", tasks, tokens, cost)
	}

	entry.InputTokens = 42
	report(false)
	rows, err := h.Queries.GetTaskUsage(t.Context(), parseUUID(taskID))
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 42 {
		t.Fatalf("real usage must win over a refusal flag, got %+v, err=%v", rows, err)
	}
}
