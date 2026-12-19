package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestBuildContextAttributionResponse(t *testing.T) {
	cur := contextAttributionWindow{
		totals: db.GetDashboardContextTotalsRow{
			TaskCount: 2, InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 300, CacheWriteTokens: 100,
			BriefBytes: 1000, PromptBytes: 200, SkillBytes: 500, McpSchemaBytes: 300,
		},
		tools:  db.GetDashboardToolReadBytesTotalsRow{Calls: 3, ResultBytes: 1000, TruncatedCalls: 1, DurationMs: 25},
		repeat: db.GetDashboardToolReadRepeatStatsRow{TotalReads: 3, RepeatReads: 1},
		assist: db.GetDashboardAssistUsageTotalsRow{Calls: 2, InputTokens: 90, OutputTokens: 20, CacheReadTokens: 10, CacheWriteTokens: 5},
		assistBy: []db.GetDashboardAssistUsageByPurposeRow{
			{Purpose: "chat_title", Calls: 2, InputTokens: 90, OutputTokens: 20},
		},
		p99: 800,
		commands: []db.GetDashboardToolReadByCommandRow{
			{Command: "issue get", Calls: 2, ResultBytes: 600, DurationMs: 20},
		},
	}
	prev := contextAttributionWindow{
		totals: db.GetDashboardContextTotalsRow{TaskCount: 2, InputTokens: 1000, CacheReadTokens: 800, CacheWriteTokens: 100},
		repeat: db.GetDashboardToolReadRepeatStatsRow{TotalReads: 10, RepeatReads: 0},
		p99:    500,
	}
	resp := buildContextAttributionResponse(30, time.Unix(0, 0).UTC(), cur, prev)

	if resp.CacheReadRatio != 0.21428571428571427 {
		t.Fatalf("cache read ratio = %v", resp.CacheReadRatio)
	}
	if resp.InputTokensP99 != 800 || resp.TaskCount != 2 || resp.ToolReadBytes != 1000 || resp.ToolReadCalls != 3 {
		t.Fatalf("totals = %+v", resp)
	}
	if resp.RepeatReadRate != 1.0/3.0 {
		t.Fatalf("repeat read rate = %v", resp.RepeatReadRate)
	}
	if resp.AssistCalls != 2 || resp.AssistInputTokens != 90 || resp.AssistOutputTokens != 20 {
		t.Fatalf("assist totals = %+v", resp)
	}
	if len(resp.Assist) != 1 || resp.Assist[0].Purpose != "chat_title" {
		t.Fatalf("assist purpose rows = %+v", resp.Assist)
	}
	if len(resp.Commands) != 1 || resp.Commands[0].Command != "issue get" || resp.Commands[0].Calls != 2 {
		t.Fatalf("commands = %+v", resp.Commands)
	}
	sources := map[string]DashboardContextSource{}
	for _, s := range resp.Sources {
		sources[s.Source] = s
	}
	if sources["brief"].Bytes != 1000 || sources["brief"].EstimatedTokens <= 0 {
		t.Fatalf("brief source = %+v", sources["brief"])
	}
	if sources["assistant_output"].Tokens != 200 || sources["cache_read"].Tokens != 300 {
		t.Fatalf("token sources = %+v", sources)
	}
	if sources["assist_llm"].Tokens != 110 {
		t.Fatalf("assist token source = %+v", sources["assist_llm"])
	}
	alerts := map[string]bool{}
	for _, a := range resp.Alerts {
		alerts[a.Type] = true
	}
	for _, want := range []string{"cache_read_ratio_drop", "input_tokens_p99_spike", "repeated_read_rate_increase"} {
		if !alerts[want] {
			t.Errorf("missing alert %q; got %+v", want, resp.Alerts)
		}
	}

	// No previous window data → no regression alerts.
	quiet := buildContextAttributionResponse(30, time.Unix(0, 0).UTC(), cur, contextAttributionWindow{})
	if len(quiet.Alerts) != 0 {
		t.Fatalf("alerts without previous window = %+v", quiet.Alerts)
	}
}

func TestGetDashboardContextAttribution(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	_, taskID := contextReceiptFixture(t, "attribution")

	if _, err := testPool.Exec(ctx, `
		INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens)
		VALUES ($1, 'claude', 'claude-test', 1000, 200, 300, 100)
	`, taskID); err != nil {
		t.Fatalf("insert task usage: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM task_usage WHERE task_id = $1`, taskID) })

	if _, err := testPool.Exec(ctx, `
		INSERT INTO assist_llm_usage (workspace_id, purpose, provider, model, input_tokens, output_tokens)
		VALUES ($1, 'attr-test chat_title', 'openai-compatible', 'assist-test', 40, 10)
	`, testWorkspaceID); err != nil {
		t.Fatalf("insert assist usage: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM assist_llm_usage WHERE workspace_id = $1 AND purpose = 'attr-test chat_title'`, testWorkspaceID)
	})

	const cmdGet = "attr-test issue get"
	const cmdList = "attr-test comment list"
	receipt := sampleContextReceipt()
	receipt["mcp_tool_count"] = 14
	receipt["mcp_schema_bytes"] = 6592
	receipt["tool_reads"] = []map[string]any{
		{"command": cmdGet, "args_digest": "same", "result_bytes": 120, "duration_ms": 10},
		{"command": cmdGet, "args_digest": "same", "result_bytes": 100, "duration_ms": 5},
		{"command": cmdList, "args_digest": "other", "result_bytes": 900, "truncated": true, "duration_ms": 20},
	}
	reportContextReceipt(t, taskID, receipt).Want(http.StatusNoContent)

	req := newRequest(http.MethodGet, "/api/dashboard/usage/context?days=30&tz=UTC", nil)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
	var resp DashboardContextAttributionResponse
	testutil.Call(t, testHandler.GetDashboardContextAttribution, req).Want(http.StatusOK).JSON(&resp)

	if resp.TaskCount < 1 || resp.InputTokens < 1000 || resp.OutputTokens < 200 || resp.CacheReadTokens < 300 {
		t.Fatalf("token totals = %+v", resp)
	}
	if resp.BriefBytes < 19022 || resp.PromptBytes < 2640 || resp.SkillBytes < 19412 || resp.MCPSchemaBytes < 6592 {
		t.Fatalf("byte totals = %+v", resp)
	}
	if resp.AssistCalls < 1 || resp.AssistInputTokens < 40 || resp.AssistOutputTokens < 10 {
		t.Fatalf("assist totals = %+v", resp)
	}
	foundGet, foundList := false, false
	for _, c := range resp.Commands {
		if c.Command == cmdGet {
			foundGet = true
			if c.Calls != 2 || c.ResultBytes != 220 {
				t.Errorf("issue get command row = %+v, want 2 calls / 220 bytes", c)
			}
		}
		if c.Command == cmdList {
			foundList = true
			if c.Calls != 1 || c.ResultBytes != 900 || c.TruncatedCalls != 1 {
				t.Errorf("comment list command row = %+v", c)
			}
		}
	}
	if !foundGet || !foundList {
		t.Fatalf("commands missing our fixture rows: %+v", resp.Commands)
	}
	if !strings.Contains(resp.Since, "T") {
		t.Fatalf("since = %q", resp.Since)
	}
}
