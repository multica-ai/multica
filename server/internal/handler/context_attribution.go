package handler

import (
	"context"
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Context attribution (token optimization, step 1): joins the per-run context
// receipt, per-task tool-read metadata and task_usage into one "source -> token"
// view:
//
//   GET /api/dashboard/usage/context?days=N
//
// Response includes byte sizes for the fixed/read context sources (brief,
// skills, prompt, MCP schema, tool reads), exact assistant/cache token totals,
// a per-command read breakdown, and repeat-read flags. When the previous
// same-length window has data, regression signals are returned in `alerts`.

type DashboardContextSource struct {
	Source          string `json:"source"`
	Bytes           int64  `json:"bytes,omitempty"`
	EstimatedTokens int64  `json:"estimated_tokens,omitempty"`
	Tokens          int64  `json:"tokens,omitempty"`
}

type DashboardContextCommand struct {
	Command        string `json:"command"`
	Calls          int64  `json:"calls"`
	ResultBytes    int64  `json:"result_bytes"`
	TruncatedCalls int64  `json:"truncated_calls"`
	DurationMS     int64  `json:"duration_ms"`
}

type DashboardAssistUsage struct {
	Purpose      string `json:"purpose"`
	Calls        int64  `json:"calls"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type DashboardContextAlert struct {
	Type     string  `json:"type"`
	Message  string  `json:"message"`
	Current  float64 `json:"current"`
	Previous float64 `json:"previous"`
}

type DashboardContextAttributionResponse struct {
	Days               int                       `json:"days"`
	Since              string                    `json:"since"`
	TaskCount          int64                     `json:"task_count"`
	InputTokens        int64                     `json:"input_tokens"`
	OutputTokens       int64                     `json:"output_tokens"`
	CacheReadTokens    int64                     `json:"cache_read_tokens"`
	CacheWriteTokens   int64                     `json:"cache_write_tokens"`
	CacheReadRatio     float64                   `json:"cache_read_ratio"`
	InputTokensP99     int64                     `json:"input_tokens_p99"`
	BriefBytes         int64                     `json:"brief_bytes"`
	SkillBytes         int64                     `json:"skill_bytes"`
	PromptBytes        int64                     `json:"prompt_bytes"`
	MCPSchemaBytes     int64                     `json:"mcp_schema_bytes"`
	ToolReadBytes      int64                     `json:"tool_read_bytes"`
	ToolReadCalls      int64                     `json:"tool_read_calls"`
	ToolReadTruncated  int64                     `json:"tool_read_truncated_calls"`
	ToolReadDurationMS int64                     `json:"tool_read_duration_ms"`
	TotalReads         int64                     `json:"total_reads"`
	RepeatReads        int64                     `json:"repeat_reads"`
	RepeatReadRate     float64                   `json:"repeat_read_rate"`
	AssistCalls        int64                     `json:"assist_calls"`
	AssistInputTokens  int64                     `json:"assist_input_tokens"`
	AssistOutputTokens int64                     `json:"assist_output_tokens"`
	AssistReadTokens   int64                     `json:"assist_cache_read_tokens"`
	AssistWriteTokens  int64                     `json:"assist_cache_write_tokens"`
	Assist             []DashboardAssistUsage    `json:"assist"`
	Sources            []DashboardContextSource  `json:"sources"`
	Commands           []DashboardContextCommand `json:"commands"`
	Alerts             []DashboardContextAlert   `json:"alerts"`
}

type contextAttributionWindow struct {
	totals   db.GetDashboardContextTotalsRow
	tools    db.GetDashboardToolReadBytesTotalsRow
	repeat   db.GetDashboardToolReadRepeatStatsRow
	assist   db.GetDashboardAssistUsageTotalsRow
	assistBy []db.GetDashboardAssistUsageByPurposeRow
	p99      int64
	commands []db.GetDashboardToolReadByCommandRow
}

func (h *Handler) loadContextAttributionWindow(ctx context.Context, ws pgtype.UUID, since, until time.Time) (contextAttributionWindow, error) {
	var out contextAttributionWindow
	sinceTS := pgtype.Timestamptz{Time: since, Valid: true}
	untilTS := pgtype.Timestamptz{Time: until, Valid: true}

	var err error
	out.totals, err = h.Queries.GetDashboardContextTotals(ctx, db.GetDashboardContextTotalsParams{WsID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	out.tools, err = h.Queries.GetDashboardToolReadBytesTotals(ctx, db.GetDashboardToolReadBytesTotalsParams{WsID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	out.repeat, err = h.Queries.GetDashboardToolReadRepeatStats(ctx, db.GetDashboardToolReadRepeatStatsParams{WsID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	out.p99, err = h.Queries.GetDashboardTaskInputTokensP99(ctx, db.GetDashboardTaskInputTokensP99Params{WsID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	out.commands, err = h.Queries.GetDashboardToolReadByCommand(ctx, db.GetDashboardToolReadByCommandParams{WsID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	out.assist, err = h.Queries.GetDashboardAssistUsageTotals(ctx, db.GetDashboardAssistUsageTotalsParams{WorkspaceID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	out.assistBy, err = h.Queries.GetDashboardAssistUsageByPurpose(ctx, db.GetDashboardAssistUsageByPurposeParams{WorkspaceID: ws, Since: sinceTS, Until: untilTS})
	if err != nil {
		return contextAttributionWindow{}, err
	}
	return out, nil
}

func cacheReadRatio(input, cacheRead, cacheWrite int64) float64 {
	total := input + cacheRead + cacheWrite
	if total <= 0 {
		return 0
	}
	return float64(cacheRead) / float64(total)
}

func repeatReadRate(total, repeat int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(repeat) / float64(total)
}

func estimatedTokensFromBytes(inputTokens, bytes, totalBytes int64) int64 {
	if inputTokens <= 0 || bytes <= 0 || totalBytes <= 0 {
		return 0
	}
	return int64(math.Round(float64(inputTokens) * float64(bytes) / float64(totalBytes)))
}

func buildContextAttributionResponse(days int, since time.Time, cur, prev contextAttributionWindow) DashboardContextAttributionResponse {
	resp := DashboardContextAttributionResponse{
		Days:               days,
		Since:              since.UTC().Format(time.RFC3339),
		TaskCount:          cur.totals.TaskCount,
		InputTokens:        cur.totals.InputTokens,
		OutputTokens:       cur.totals.OutputTokens,
		CacheReadTokens:    cur.totals.CacheReadTokens,
		CacheWriteTokens:   cur.totals.CacheWriteTokens,
		CacheReadRatio:     cacheReadRatio(cur.totals.InputTokens, cur.totals.CacheReadTokens, cur.totals.CacheWriteTokens),
		InputTokensP99:     cur.p99,
		BriefBytes:         cur.totals.BriefBytes,
		SkillBytes:         cur.totals.SkillBytes,
		PromptBytes:        cur.totals.PromptBytes,
		MCPSchemaBytes:     cur.totals.McpSchemaBytes,
		ToolReadBytes:      cur.tools.ResultBytes,
		ToolReadCalls:      cur.tools.Calls,
		ToolReadTruncated:  cur.tools.TruncatedCalls,
		ToolReadDurationMS: cur.tools.DurationMs,
		TotalReads:         cur.repeat.TotalReads,
		RepeatReads:        cur.repeat.RepeatReads,
		RepeatReadRate:     repeatReadRate(cur.repeat.TotalReads, cur.repeat.RepeatReads),
		AssistCalls:        cur.assist.Calls,
		AssistInputTokens:  cur.assist.InputTokens,
		AssistOutputTokens: cur.assist.OutputTokens,
		AssistReadTokens:   cur.assist.CacheReadTokens,
		AssistWriteTokens:  cur.assist.CacheWriteTokens,
		Assist:             make([]DashboardAssistUsage, 0, len(cur.assistBy)),
		Commands:           make([]DashboardContextCommand, 0, len(cur.commands)),
		Alerts:             []DashboardContextAlert{},
	}
	totalBytes := resp.BriefBytes + resp.SkillBytes + resp.PromptBytes + resp.MCPSchemaBytes + resp.ToolReadBytes
	source := func(name string, bytes int64) DashboardContextSource {
		return DashboardContextSource{
			Source:          name,
			Bytes:           bytes,
			EstimatedTokens: estimatedTokensFromBytes(resp.InputTokens, bytes, totalBytes),
		}
	}
	resp.Sources = []DashboardContextSource{
		source("brief", resp.BriefBytes),
		source("skills", resp.SkillBytes),
		source("prompt", resp.PromptBytes),
		source("mcp_schema", resp.MCPSchemaBytes),
		source("tool_reads", resp.ToolReadBytes),
		{Source: "assistant_output", Tokens: resp.OutputTokens},
		{Source: "cache_read", Tokens: resp.CacheReadTokens},
		{Source: "assist_llm", Tokens: resp.AssistInputTokens + resp.AssistOutputTokens},
	}
	for _, a := range cur.assistBy {
		resp.Assist = append(resp.Assist, DashboardAssistUsage{
			Purpose:      a.Purpose,
			Calls:        a.Calls,
			InputTokens:  a.InputTokens,
			OutputTokens: a.OutputTokens,
		})
	}
	for _, c := range cur.commands {
		resp.Commands = append(resp.Commands, DashboardContextCommand{
			Command:        c.Command,
			Calls:          c.Calls,
			ResultBytes:    c.ResultBytes,
			TruncatedCalls: c.TruncatedCalls,
			DurationMS:     c.DurationMs,
		})
	}

	// Regression signals against the previous same-length window.
	if cur.totals.TaskCount > 0 && prev.totals.TaskCount > 0 {
		prevRatio := cacheReadRatio(prev.totals.InputTokens, prev.totals.CacheReadTokens, prev.totals.CacheWriteTokens)
		if prevRatio > 0 && resp.CacheReadRatio < prevRatio*0.85 {
			resp.Alerts = append(resp.Alerts, DashboardContextAlert{
				Type:     "cache_read_ratio_drop",
				Message:  "prompt cache read ratio dropped more than 15% versus the previous window",
				Current:  resp.CacheReadRatio,
				Previous: prevRatio,
			})
		}
		if prev.p99 > 0 && resp.InputTokensP99 > prev.p99*6/5 {
			resp.Alerts = append(resp.Alerts, DashboardContextAlert{
				Type:     "input_tokens_p99_spike",
				Message:  "per-task input tokens p99 rose more than 20% versus the previous window",
				Current:  float64(resp.InputTokensP99),
				Previous: float64(prev.p99),
			})
		}
		prevRate := repeatReadRate(prev.repeat.TotalReads, prev.repeat.RepeatReads)
		if cur.repeat.TotalReads > 0 && resp.RepeatReadRate > prevRate+0.10 {
			resp.Alerts = append(resp.Alerts, DashboardContextAlert{
				Type:     "repeated_read_rate_increase",
				Message:  "same-argument repeated read rate rose by more than 10 points versus the previous window",
				Current:  resp.RepeatReadRate,
				Previous: prevRate,
			})
		}
	}
	return resp
}

// GetDashboardContextAttribution serves the source -> token attribution view
// for a workspace over the dashboard time window.
func (h *Handler) GetDashboardContextAttribution(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	tz := h.resolveViewingTZ(r)
	window := h.dashboardCutoff(w, r, workspaceID, tz, 0)
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid workspace_id")
		return
	}
	now := dayWindowNow()
	since := window.since.Time
	cur, err := h.loadContextAttributionWindow(r.Context(), wsUUID, since, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load context attribution")
		return
	}
	prev, err := h.loadContextAttributionWindow(r.Context(), wsUUID, since.Add(-now.Sub(since)), since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load context attribution")
		return
	}
	writeJSON(w, http.StatusOK, buildContextAttributionResponse(window.requestedDays, since, cur, prev))
}
