package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// JobNamePruneMCPCallLogs is the canonical scheduler job name for mcp_call_log pruning.
const JobNamePruneMCPCallLogs = "prune_mcp_call_logs"

const (
	// MCPCallLogRetention keeps 30 days of external MCP tool call audit rows.
	MCPCallLogRetention = 30 * 24 * time.Hour

	mcpCallLogPruneBatchSize  = 5000
	mcpCallLogPruneMaxBatches = 200
)

// MCPCallLogPruneJob drops mcp_call_log rows older than the 30-day retention window.
func MCPCallLogPruneJob(queries *db.Queries) JobSpec {
	return JobSpec{
		Name:              JobNamePruneMCPCallLogs,
		Cadence:           time.Hour,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     24 * time.Hour,
		RunTimeout:        10 * time.Minute,
		StaleTimeout:      15 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       3,
		RetryBackoff:      []time.Duration{time.Minute, 5 * time.Minute},
		Scopes:            StaticScopes(ScopeGlobal),
		Handler:           makeMCPCallLogPruneHandler(queries),
	}
}

func makeMCPCallLogPruneHandler(queries *db.Queries) Handler {
	return func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		cutoff := in.PlanTime.Add(-MCPCallLogRetention)
		var total int64
		for batch := 0; batch < mcpCallLogPruneMaxBatches; batch++ {
			deleted, err := queries.PruneMCPCallLogs(ctx, db.PruneMCPCallLogsParams{
				Cutoff:    pgtype.Timestamptz{Time: cutoff, Valid: true},
				BatchSize: mcpCallLogPruneBatchSize,
			})
			if err != nil {
				return HandlerResult{RowsAffected: total}, fmt.Errorf("prune mcp call logs: %w", err)
			}
			total += deleted
			if deleted < mcpCallLogPruneBatchSize {
				break
			}
			if in.Heartbeat != nil {
				if err := in.Heartbeat(ctx); err != nil {
					return HandlerResult{RowsAffected: total}, err
				}
			}
		}
		return HandlerResult{
			RowsAffected: total,
			Result:       map[string]any{"cutoff": cutoff.UTC().Format(time.RFC3339)},
		}, nil
	}
}
