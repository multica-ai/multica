package scheduler

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type tickQueryCounter struct{ calls atomic.Int64 }

func (c *tickQueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.calls.Add(1)
	return ctx
}

func (*tickQueryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestIdleAutopilotTickBatchesHistory(t *testing.T) {
	ctx := t.Context()
	cfg := integrationPool(t).Config()
	counter := &tickQueryCounter{}
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	now := time.Date(2026, 1, 2, 12, 30, 0, 0, time.UTC)
	cache := newAutopilotScheduleCache()
	configs := map[string]autopilotTriggerConfig{}
	var scopes []Scope
	for i := range 20 {
		id := fmt.Sprint(i)
		scopes = append(scopes, Scope{Kind: ScopeKindAutopilotTrigger, ID: id})
		configs[id] = autopilotTriggerConfig{CronExpression: "0 * * * *", Timezone: "UTC", CreatedAt: now.Add(-time.Minute)}
	}
	cache.replace(configs)
	job := AutopilotScheduleDispatchJob(pool, nil, nil, 0)
	job.Name = uniqueJobName(t, "batch")
	job.Scopes = StaticScopes(scopes...)
	job.PlansForScope = autopilotPlansForScope(cache, 0)
	job.Handler = func(context.Context, HandlerInput) (HandlerResult, error) {
		t.Error("idle trigger dispatched")
		return HandlerResult{}, nil
	}
	m := NewManager(pool, Options{})
	if err := m.runJob(ctx, &job, now); err != nil {
		t.Fatal(err)
	}
	// Static scopes and a fixed clock leave the stale sweep and history read.
	if got := counter.calls.Load(); got != 2 {
		t.Fatalf("idle tick issued %d queries, want 2", got)
	}
}

// The stale sweep makes the first scope retryable. While that retry runs,
// another runner advances the second scope past its pending retry.
func TestAutopilotBatchRefreshesDueScopes(t *testing.T) {
	ctx := t.Context()
	pool := integrationPool(t)
	job := AutopilotScheduleDispatchJob(pool, nil, nil, 0)
	job.Name = uniqueJobName(t, "refresh")
	t.Cleanup(func() { cleanupExecutions(t, pool, job.Name) })
	first := Scope{Kind: ScopeKindAutopilotTrigger, ID: "first"}
	second := Scope{Kind: ScopeKindAutopilotTrigger, ID: "second"}
	job.Scopes = StaticScopes(first, second)
	now := time.Date(2026, 1, 2, 12, 30, 0, 0, time.UTC)
	plan := now.Add(-time.Minute)
	cache := newAutopilotScheduleCache()
	cfg := autopilotTriggerConfig{CronExpression: "0 * * * *", Timezone: "UTC", CreatedAt: plan}
	cache.replace(map[string]autopilotTriggerConfig{first.ID: cfg, second.ID: cfg})
	job.PlansForScope = autopilotPlansForScope(cache, 0)
	_, err := pool.Exec(ctx, `
		INSERT INTO sys_cron_executions
		    (job_name, scope_kind, scope_id, plan_time, status, attempt, max_attempts, stale_after, next_retry_at)
		VALUES ($1,$2,'first',$3,'RUNNING',1,3,$3,NULL),
		       ($1,$2,'second',$3,'FAILED',1,3,NULL,$4)`, job.Name, first.Kind, plan, now)
	if err != nil {
		t.Fatal(err)
	}
	// Compare the batch with individual reads for RUNNING, FAILED with a
	// retry deadline, and a trigger that has never fired.
	scopes := []Scope{first, second, {Kind: first.Kind, ID: "missing"}}
	history, err := latestPlans(ctx, pool, job.Name, scopes)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range scopes {
		want, err := latestPlan(ctx, pool, job.Name, scope)
		if err != nil {
			t.Fatal(err)
		}
		if got := history[scope]; got != want {
			t.Fatalf("%s history = %+v, want %+v", scope, got, want)
		}
	}

	calls := 0
	job.Handler = func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		calls++
		if in.Scope != first || in.Attempt != 2 || !in.PlanTime.Equal(plan) {
			t.Errorf("unexpected dispatch %s at %s attempt %d", in.Scope, in.PlanTime, in.Attempt)
		}
		_, err := pool.Exec(ctx, `
		INSERT INTO sys_cron_executions (job_name, scope_kind, scope_id, plan_time, status)
		VALUES ($1,$2,$3,$4,'SUCCESS')`, job.Name, second.Kind, second.ID, now)
		if err != nil {
			t.Error(err)
		}
		return HandlerResult{}, err
	}
	if err := NewManager(pool, Options{}).runJob(ctx, &job, now); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("got %d calls, want only the stale retry", calls)
	}
}
