package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestExecutionHistoryPruneJobSpec(t *testing.T) {
	job := ExecutionHistoryPruneJob(nil, DefaultExecutionHistoryRetention)
	if err := job.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionHistoryPruneKeepsSchedulerState(t *testing.T) {
	pool := integrationPool(t)
	ctx := t.Context()
	name := uniqueJobName(t, "prune_history")
	t.Cleanup(func() { cleanupExecutions(t, pool, name) })

	// The database is shared with other packages. Everything here happens in
	// 2001, so the cutoff cannot reach another test's rows.
	now := time.Date(2001, 3, 1, 12, 0, 0, 0, time.UTC)
	const retention = 7 * 24 * time.Hour
	expired := now.Add(-30 * 24 * time.Hour)
	insert := func(scope, label, status string, attempt int, plan time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO sys_cron_executions
				(id, job_name, scope_kind, scope_id, plan_time, status, attempt, max_attempts, stale_after, finished_at, runner_id)
			VALUES ($1, $2, 'test', $3, $4, $5::text, $6, 3,
			        CASE WHEN $5::text = 'RUNNING' THEN now() + interval '1 hour' END,
			        CASE WHEN $5::text <> 'RUNNING' THEN $4::timestamptz END, $7)
		`, uuid.New(), name, scope, plan, status, attempt, label); err != nil {
			t.Fatalf("insert %s: %v", label, err)
		}
	}
	at := func(i int) time.Time { return expired.Add(time.Duration(i) * time.Hour) }

	// A busy scope: completed history, a leased run, a retryable failure.
	for i := range 5 {
		insert("busy", "old-success", "SUCCESS", 1, at(i))
	}
	insert("busy", "old-exhausted", "FAILED", 3, at(5))
	insert("busy", "retryable", "FAILED", 1, at(6))
	insert("busy", "leased", "RUNNING", 1, at(7))
	insert("busy", "recent", "SUCCESS", 1, now.Add(-24*time.Hour))
	insert("busy", "newest", "SUCCESS", 1, now.Add(-time.Hour))
	// Infrequent scopes whose newest run is older than the retention window.
	insert("rare", "old-success", "SUCCESS", 1, at(0))
	insert("rare", "rare-newest", "SUCCESS", 1, at(1))
	insert("rare-failed", "old-success", "SUCCESS", 1, at(0))
	insert("rare-failed", "rare-failed-newest", "FAILED", 3, at(1))

	job := newTestJobSpec(name)
	job.Cadence = time.Hour
	job.CatchUpMode = CatchUpEveryPlan
	job.CatchUpWindow = 60 * 24 * time.Hour
	job.MaxPlansPerTick = 3
	m := NewManager(pool, Options{})
	scopes := []Scope{{"test", "busy"}, {"test", "rare"}, {"test", "rare-failed"}}
	plans := func() [][]time.Time {
		t.Helper()
		var out [][]time.Time
		for _, scope := range scopes {
			p, err := m.plansForTick(ctx, job, scope, now)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}
	before := plans()

	heartbeats := 0
	// Two rows a batch: whole batches of kept rows must not stop the run.
	prune := makeExecutionHistoryPruneHandler(pool, retention, 2)
	run := func() int64 {
		t.Helper()
		res, err := prune(ctx, HandlerInput{PlanTime: now, Heartbeat: func(context.Context) error {
			heartbeats++
			return nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		return res.RowsAffected
	}
	if got := run(); got != 8 {
		t.Errorf("first run deleted %d rows, want 8", got)
	}
	if heartbeats < 5 {
		t.Errorf("heartbeats = %d, want one per batch", heartbeats)
	}
	if got := run(); got != 0 {
		t.Errorf("second run deleted %d rows, want 0", got)
	}

	rows, err := pool.Query(ctx, `SELECT runner_id FROM sys_cron_executions WHERE job_name = $1 ORDER BY runner_id`, name)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var kept []string
	for rows.Next() {
		var label string
		if err := rows.Scan(&label); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, label)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"leased", "newest", "rare-failed-newest", "rare-newest", "recent", "retryable"}; !slices.Equal(kept, want) {
		t.Errorf("kept = %v, want %v", kept, want)
	}
	for i, after := range plans() {
		if len(before[i]) == 0 || !slices.Equal(after, before[i]) {
			t.Errorf("scope %s: plans after prune = %v, want %v", scopes[i], after, before[i])
		}
	}
}
