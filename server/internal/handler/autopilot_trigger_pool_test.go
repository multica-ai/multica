package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Cancel before the handler can wait for the only connection it already holds.
type triggerPoolTracer struct{ cancel context.CancelFunc }

func (tr triggerPoolTracer) TraceAcquireStart(ctx context.Context, pool *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	if pool.Stat().AcquiredConns() != 0 {
		tr.cancel()
	}
	return ctx
}

func (triggerPoolTracer) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {
}

func (triggerPoolTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (triggerPoolTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestUpdateAutopilotTrigger_QuietHoursWithOneConnection(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	wsID := dbfx.Workspace(t, "Trigger quiet hours", "trigger-pool-"+uuid.NewString(), testutil.Cols{
		"settings": `{"automation_quiet_hours":{"enabled":true,"start":"01:00","end":"07:30","timezone":"UTC"}}`,
	})
	dbfx.Member(t, wsID, testUserID, "owner")
	agentID := dbfx.Agent(t, "Scheduled agent", "", testutil.Cols{"workspace_id": wsID})
	apID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": wsID, "title": "Daily run", "assignee_type": "agent", "assignee_id": agentID,
		"status": "active", "execution_mode": "run_only", "created_by_type": "member", "created_by_id": testUserID,
	})
	triggerID := dbfx.Insert(t, "autopilot_trigger", testutil.Cols{
		"autopilot_id": apID, "kind": "schedule", "cron_expression": "0 12 * * *", "timezone": "UTC",
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := testPool.Config()
	cfg.MaxConns = 1
	cfg.ConnConfig.Tracer = triggerPoolTracer{cancel: cancel}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	h := &Handler{Queries: db.New(pool), TxStarter: pool, Bus: events.New()}

	// Every 02:00 UTC occurrence falls inside the workspace's quiet hours.
	const cron = "0 2 * * *"
	req := newRequest(http.MethodPatch, "/api/autopilots/"+apID+"/triggers/"+triggerID, map[string]any{"cron_expression": cron})
	req.Header.Set("X-Workspace-ID", wsID)
	req = withURLParams(req.WithContext(ctx), "id", apID, "triggerId", triggerID)
	resp := testutil.Call(t, h.UpdateAutopilotTrigger, req)
	if ctx.Err() != nil {
		t.Fatal("schedule update requested a second connection while holding the transaction")
	}
	resp.Want(http.StatusOK)

	var savedCron string
	var next time.Time
	dbfx.QueryRow(t, `SELECT cron_expression, next_run_at FROM autopilot_trigger WHERE id = $1`, triggerID).Scan(&savedCron, &next)
	if savedCron != cron || next.UTC().Format(time.TimeOnly) != "07:30:00" {
		t.Fatalf("stored cron = %q, next_run_at = %s, want %q at 07:30 UTC", savedCron, next, cron)
	}
}
