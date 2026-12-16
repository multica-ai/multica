package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestDashboardUsageTiming(t *testing.T) {
	runtimeID := createClaimReclaimRuntime(t, t.Context(), "timing")
	id, issue := createClaimReclaimAgentAndIssue(t, t.Context(), runtimeID, "timed agent")
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM task_usage_hourly WHERE runtime_id=$1", runtimeID)
		dbfx.Exec(t, "DELETE FROM task_usage_hourly_dirty WHERE runtime_id=$1", runtimeID)
	})
	for _, kind := range []string{"stream", "snapshot", "invalid", "legacy"} {
		taskID := dbfx.Task(t, id, testutil.Cols{"issue_id": issue, "runtime_id": runtimeID, "status": "running"})
		entry := TaskUsagePayload{Provider: "test", Model: "model", OutputTokens: 500, CacheReadTokens: 60, InputTokens: 20, CacheWriteTokens: 20}
		if kind != "legacy" {
			entry.Timing = &protocol.UsageTiming{GenerationDurationMs: 5000, TTFTMsSum: 1500, TTFTSampleCount: 2}
		}
		if kind == "invalid" {
			entry.Timing.GenerationDurationMs = 1
		}
		for range 2 {
			body := map[string]any{"usage": []TaskUsagePayload{entry}, "snapshot": kind == "snapshot"}
			req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
			testutil.Call(t, testHandler.ReportTaskUsage, req).Want(http.StatusOK)
		}
	}
	var affected int64
	now := time.Now()
	dbfx.QueryRow(t, "SELECT rollup_task_usage_hourly_window($1,$2)", now.Add(-time.Minute), now.Add(time.Minute)).Scan(&affected)
	var rows []DashboardUsageByAgentResponse
	testutil.Call(t, testHandler.GetDashboardUsageByAgent, newRequest("GET", "/api/dashboard/usage/by-agent?days=7&tz=UTC", nil)).Want(200).JSON(&rows)
	for _, r := range rows {
		if r.AgentID != id {
			continue
		}
		if r.SpeedBins[232] != 1 || r.TimedTaskCount != 1 || r.TimedOutputTokens != 500 || r.GenerationDurationMs != 5000 || r.TtftMsSum != 1500 || r.TtftSampleCount != 2 || r.OutputTokens != 2000 || r.CacheReadTokens != 240 {
			t.Fatalf("unexpected timing rollup: %+v", r)
		}
		return
	}
	t.Fatal("timed agent missing")
}
