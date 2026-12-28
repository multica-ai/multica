package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/taskusagebackfill"
)

// rollupBatchHours mirrors the per-transaction hour cap that migration 907
// passes to rollup_task_usage_hourly_batch from both the tick and the drain.
const rollupBatchHours = 6

// rollupBacklogHours is more than three batches: after the test's own tick and
// the handler's tick, the drain still needs more than one batch.
const rollupBacklogHours = 20

// seedRollupHistory gives the fixture task one usage row in each of
// rollupBacklogHours consecutive historical hours (a different model per row,
// since task_usage is unique per task/provider/model) and returns the first
// hour and the total input tokens.
func seedRollupHistory(t *testing.T, pool *pgxpool.Pool, task string, updatedAt string) (time.Time, int64) {
	t.Helper()
	ctx := context.Background()
	var base time.Time
	if err := pool.QueryRow(ctx,
		`SELECT date_trunc('hour', now()) - interval '60 days'`).Scan(&base); err != nil {
		t.Fatalf("pick base hour: %v", err)
	}
	var total int64
	for h := 0; h < rollupBacklogHours; h++ {
		tokens := int64(1000 + h)
		createdAt := base.Add(time.Duration(h)*time.Hour + 10*time.Minute)
		if _, err := pool.Exec(ctx, `
			INSERT INTO task_usage (task_id, provider, model, input_tokens, created_at, updated_at)
			VALUES ($1, 'openai', $2, $3, $4, COALESCE($5::timestamptz, $4))
		`, task, fmt.Sprintf("batch-model-%02d", h), tokens, createdAt, nullableTime(updatedAt)); err != nil {
			t.Fatalf("seed usage hour %d: %v", h, err)
		}
		total += tokens
	}
	return base, total
}

func nullableTime(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func cleanupRollupBatchFixture(t *testing.T, pool *pgxpool.Pool, ws string) {
	t.Helper()
	cleanupRollupFixture(t, pool, ws)
	ctx := context.Background()
	// The cascade from the workspace delete fires the agent_task_queue
	// trigger, which queues the fixture's hours again.
	_, _ = pool.Exec(ctx, `DELETE FROM task_usage_hourly_dirty WHERE workspace_id = $1`, ws)
	_, _ = pool.Exec(ctx, `DELETE FROM task_usage_hourly WHERE workspace_id = $1`, ws)
}

type rollupBatchState struct {
	hoursPerRuntime map[string]int
	tokens          int64
	queuedHours     int
}

func readRollupBatchState(t *testing.T, pool *pgxpool.Pool, ws string) rollupBatchState {
	t.Helper()
	ctx := context.Background()
	st := rollupBatchState{hoursPerRuntime: map[string]int{}}
	rows, err := pool.Query(ctx, `
		SELECT runtime_id::text, COUNT(DISTINCT bucket_hour)::int
		  FROM task_usage_hourly
		 WHERE workspace_id = $1
		 GROUP BY runtime_id
	`, ws)
	if err != nil {
		t.Fatalf("read hourly rows: %v", err)
	}
	for rows.Next() {
		var rt string
		var n int
		if err := rows.Scan(&rt, &n); err != nil {
			t.Fatalf("scan hourly rows: %v", err)
		}
		st.hoursPerRuntime[rt] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate hourly rows: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(input_tokens), 0)::bigint FROM task_usage_hourly WHERE workspace_id = $1
	`, ws).Scan(&st.tokens); err != nil {
		t.Fatalf("sum hourly tokens: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT bucket_hour)::int FROM task_usage_hourly_dirty WHERE workspace_id = $1
	`, ws).Scan(&st.queuedHours); err != nil {
		t.Fatalf("count queued hours: %v", err)
	}
	return st
}

// tickRollup runs one rollup_task_usage_hourly() tick, retrying a tick that
// lost advisory lock 4246 to a workspace teardown in a parallel test binary
// (it then returns 0 without moving last_run_started_at).
func tickRollup(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for attempt := 0; attempt < 50; attempt++ {
		var before, after time.Time
		if err := pool.QueryRow(ctx, `SELECT COALESCE(last_run_started_at, 'epoch') FROM task_usage_hourly_rollup_state WHERE id = 1`).Scan(&before); err != nil {
			t.Fatalf("read last_run_started_at: %v", err)
		}
		if _, err := pool.Exec(ctx, `SELECT rollup_task_usage_hourly()`); err != nil {
			t.Fatalf("rollup tick: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT COALESCE(last_run_started_at, 'epoch') FROM task_usage_hourly_rollup_state WHERE id = 1`).Scan(&after); err != nil {
			t.Fatalf("read last_run_started_at: %v", err)
		}
		if after.After(before) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("rollup tick never acquired advisory lock 4246")
}

// drainRollupFixture runs the scheduler handler until the fixture's queue rows
// are gone and returns the drain batches it reported. Another writer holding
// 4246 ends a run's drain early, so a run that leaves rows behind is retried.
func drainRollupFixture(t *testing.T, pool *pgxpool.Pool, ws string) int {
	t.Helper()
	handler := makeTaskUsageHourlyHandler(pool)
	batches := 0
	for attempt := 0; attempt < 50; attempt++ {
		res, err := handler(context.Background(), HandlerInput{})
		if err != nil {
			t.Fatalf("rollup handler: %v", err)
		}
		batches += res.Result["drain_batches"].(int)
		if readRollupBatchState(t, pool, ws).queuedHours == 0 {
			return batches
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("handler runs never drained the fixture's queued hours")
	return 0
}

// seedMovedRollupBacklog rolls up rollupBacklogHours of a fresh fixture task's
// history under its runtime, then moves the task to a second runtime: the
// trigger queues every hour under both runtimes, and only those queue rows say
// the hours must move. It returns the workspace, both runtimes and the total
// input tokens, and leaves the queue rows enqueued `waited` ago.
func seedMovedRollupBacklog(t *testing.T, pool *pgxpool.Pool, waited string) (ws, rt1, rt2 string, total int64) {
	t.Helper()
	ctx := context.Background()

	ws, rt1, _, task := seedRollupFixture(t, pool)
	t.Cleanup(func() { cleanupRollupBatchFixture(t, pool, ws) })
	base, total := seedRollupHistory(t, pool, task, "")

	// Roll the history up under the original runtime.
	if _, err := pool.Exec(ctx, `SELECT rollup_task_usage_hourly_window($1, $2)`,
		base, base.Add(rollupBacklogHours*time.Hour)); err != nil {
		t.Fatalf("initial rollup: %v", err)
	}
	if st := readRollupBatchState(t, pool, ws); st.hoursPerRuntime[rt1] != rollupBacklogHours || st.tokens != total {
		t.Fatalf("initial rollup: hours per runtime %v tokens %d, want %d hours / %d tokens under %s",
			st.hoursPerRuntime, st.tokens, rollupBacklogHours, total, rt1)
	}

	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_runtime (
			workspace_id, daemon_id, name, runtime_mode, provider, status,
			device_info, metadata, last_seen_at
		)
		VALUES ($1, NULL, $2, 'cloud', 'p', 'online', '{}'::jsonb, '{}'::jsonb, now())
		RETURNING id
	`, ws, "rt2-"+uniqueSuffix()).Scan(&rt2); err != nil {
		t.Fatalf("seed second runtime: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET runtime_id = $1 WHERE id = $2`, rt2, task); err != nil {
		t.Fatalf("move task to second runtime: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE task_usage_hourly_dirty SET enqueued_at = now() - $2::interval WHERE workspace_id = $1
	`, ws, waited); err != nil {
		t.Fatalf("backdate queue rows: %v", err)
	}
	if st := readRollupBatchState(t, pool, ws); st.queuedHours != rollupBacklogHours {
		t.Fatalf("queued hours after the move = %d, want %d", st.queuedHours, rollupBacklogHours)
	}
	return ws, rt1, rt2, total
}

// parkRollupWatermark moves the shared watermark to `behind` before now().
func parkRollupWatermark(t *testing.T, pool *pgxpool.Pool, behind string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		UPDATE task_usage_hourly_rollup_state SET watermark_at = now() - $1::interval WHERE id = 1
	`, behind); err != nil {
		t.Fatalf("park watermark: %v", err)
	}
}

// TestRollupTaskUsageHourlyBoundsQueuedBacklog pins MUL-11591: a trigger that
// re-dirties a task's whole history must not be recomputed in one transaction.
// Moving a task to another runtime queues every hour it has usage in, under
// both runtimes. One tick recomputes at most rollupBatchHours of them and
// leaves the rest queued; the handler's drain batches then finish the job, and
// the result matches the raw usage.
func TestRollupTaskUsageHourlyBoundsQueuedBacklog(t *testing.T) {
	pool := integrationPool(t)
	lockRollupSingleton(t, pool)

	// The queue rows waited an hour, so the next tick may drain them.
	ws, rt1, rt2, total := seedMovedRollupBacklog(t, pool, "1 hour")
	parkRollupWatermark(t, pool, "10 minutes")

	// One tick: bounded. Before 907 it recomputed and drained every queued hour.
	tickRollup(t, pool)
	st := readRollupBatchState(t, pool, ws)
	if done := rollupBacklogHours - st.queuedHours; done > rollupBatchHours {
		t.Fatalf("one tick recomputed %d queued hours, want at most %d", done, rollupBatchHours)
	}
	if st.hoursPerRuntime[rt2] > rollupBatchHours {
		t.Fatalf("one tick wrote %d hours under the new runtime, want at most %d", st.hoursPerRuntime[rt2], rollupBatchHours)
	}
	// Hours are drained whole: an hour still queued has not been recomputed.
	if got := st.hoursPerRuntime[rt1] + st.hoursPerRuntime[rt2]; got != rollupBacklogHours {
		t.Fatalf("after one tick the hours under both runtimes sum to %d (%v), want %d",
			got, st.hoursPerRuntime, rollupBacklogHours)
	}
	if st.tokens != total {
		t.Fatalf("after one tick the rollup totals %d tokens, want %d", st.tokens, total)
	}

	// The handler drains the rest in more than one batch.
	if batches := drainRollupFixture(t, pool, ws); batches < 2 {
		t.Fatalf("handler drained %d queued hours in %d batches, want at least 2",
			st.queuedHours, batches)
	}
	st = readRollupBatchState(t, pool, ws)
	if st.hoursPerRuntime[rt1] != 0 || st.hoursPerRuntime[rt2] != rollupBacklogHours || st.tokens != total {
		t.Fatalf("after draining: hours per runtime %v tokens %d, want %d hours / %d tokens under %s only",
			st.hoursPerRuntime, st.tokens, rollupBacklogHours, total, rt2)
	}
}

// TestRollupTaskUsageHourlyKeepsAgedQueueRows pins MUL-11713. The tick ended
// with prune_task_usage_hourly_dirty(), which deletes every queue row enqueued
// more than 7 days ago. Once 907 capped a tick at rollupBatchHours, that
// included rows whose hours had not been recomputed yet. A queue row is the
// only record of a change such as this runtime move, so the hours it named
// stayed under the old runtime for good. However long a row has waited and
// however far behind the watermark is, it may leave the queue only with its
// hour's recompute.
func TestRollupTaskUsageHourlyKeepsAgedQueueRows(t *testing.T) {
	cases := []struct {
		name      string
		waited    string // how long the queue rows have waited
		watermark string // how far behind the watermark is
	}{
		// A backlog that outlived the 7-day retention, with a current watermark.
		{name: "aged backlog", waited: "7 days 1 hour", watermark: "10 minutes"},
		// A scheduler that stopped for 10 days and catches up a day per tick.
		{name: "catch-up", waited: "8 days", watermark: "10 days"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := integrationPool(t)
			lockRollupSingleton(t, pool)
			// Runs before the guard is released; the catch-up case can stop
			// with the watermark days behind.
			t.Cleanup(func() { parkRollupWatermark(t, pool, "10 minutes") })

			ws, rt1, rt2, total := seedMovedRollupBacklog(t, pool, tc.waited)
			parkRollupWatermark(t, pool, tc.watermark)

			drainRollupFixture(t, pool, ws)
			st := readRollupBatchState(t, pool, ws)
			if st.hoursPerRuntime[rt1] != 0 || st.hoursPerRuntime[rt2] != rollupBacklogHours || st.tokens != total {
				t.Fatalf("after draining: hours per runtime %v tokens %d, want %d hours / %d tokens under %s only",
					st.hoursPerRuntime, st.tokens, rollupBacklogHours, total, rt2)
			}
		})
	}
}

// TestTaskUsageHourlyHandlerReportsQueueBacklog checks that a run records what
// it left on the queue, so a backlog that is not draining can be alerted on
// (MUL-11713). Another writer holds 4246 for the whole run, so the fixture's
// rows are all still queued when the run reports.
func TestTaskUsageHourlyHandlerReportsQueueBacklog(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	lockRollupSingleton(t, pool)

	ws, _, _, _ := seedMovedRollupBacklog(t, pool, "2 days")
	var fixtureOldest time.Time
	if err := pool.QueryRow(ctx, `
		SELECT MIN(enqueued_at) FROM task_usage_hourly_dirty WHERE workspace_id = $1
	`, ws).Scan(&fixtureOldest); err != nil {
		t.Fatalf("read fixture's oldest queue row: %v", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock holder: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, taskusagebackfill.AdvisoryLockKey); err != nil {
		t.Fatalf("hold 4246: %v", err)
	}
	res, err := makeTaskUsageHourlyHandler(pool)(ctx, HandlerInput{})
	if err != nil {
		t.Fatalf("rollup handler: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("release 4246: %v", err)
	}

	// The queue is shared with other tests, so check bounds the fixture sets.
	if hours, _ := res.Result["queue_hours"].(int64); hours < rollupBacklogHours {
		t.Fatalf("queue_hours = %v, want at least the fixture's %d queued hours", res.Result["queue_hours"], rollupBacklogHours)
	}
	oldestText, _ := res.Result["queue_oldest_enqueued_at"].(string)
	oldest, err := time.Parse(time.RFC3339, oldestText)
	if err != nil {
		t.Fatalf("queue_oldest_enqueued_at = %v: %v", res.Result["queue_oldest_enqueued_at"], err)
	}
	if oldest.After(fixtureOldest) {
		t.Fatalf("queue_oldest_enqueued_at = %s, want no later than the fixture's oldest row %s", oldest, fixtureOldest)
	}
}

// TestRollupTaskUsageHourlyQueuesWindowOverflow covers the other source of a
// large tick: usage rows updated in the window whose hours span more than
// rollupBatchHours, as when many long-running tasks report usage every 30 s
// against the hours they started in, or old rows are corrected in bulk. The
// tick still advances the watermark past them, recomputes at most
// rollupBatchHours of their hours and queues the rest where the same run's
// drain picks them up. Because hours that stay active are deferred again by
// every tick, each round must still leave every hour current: queuing the
// overflow past the watermark starved them.
func TestRollupTaskUsageHourlyQueuesWindowOverflow(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	lockRollupSingleton(t, pool)

	ws, rt, _, task := seedRollupFixture(t, pool)
	t.Cleanup(func() { cleanupRollupBatchFixture(t, pool, ws) })

	// Every row was updated eight minutes ago, inside the next tick's window.
	seedRollupHistory(t, pool, task, time.Now().Add(-8*time.Minute).UTC().Format(time.RFC3339Nano))
	parkWatermark := func() time.Time {
		t.Helper()
		var wm time.Time
		if err := pool.QueryRow(ctx, `
			UPDATE task_usage_hourly_rollup_state SET watermark_at = now() - interval '10 minutes' WHERE id = 1
			RETURNING watermark_at
		`).Scan(&wm); err != nil {
			t.Fatalf("park watermark: %v", err)
		}
		return wm
	}
	rawTokens := func() int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, `SELECT SUM(input_tokens)::bigint FROM task_usage WHERE task_id = $1`, task).Scan(&n); err != nil {
			t.Fatalf("sum raw usage: %v", err)
		}
		return n
	}

	watermarkBefore := parkWatermark()
	tickRollup(t, pool)
	var watermarkAfter time.Time
	var ineligible int
	if err := pool.QueryRow(ctx, `
		SELECT s.watermark_at,
		       (SELECT COUNT(*)::int FROM task_usage_hourly_dirty d
		         WHERE d.workspace_id = $1 AND d.enqueued_at >= s.watermark_at)
		  FROM task_usage_hourly_rollup_state s WHERE s.id = 1
	`, ws).Scan(&watermarkAfter, &ineligible); err != nil {
		t.Fatalf("read watermark: %v", err)
	}
	if !watermarkAfter.After(watermarkBefore.Add(4 * time.Minute)) {
		t.Fatalf("watermark moved from %s to %s, want past the updated rows", watermarkBefore, watermarkAfter)
	}
	st := readRollupBatchState(t, pool, ws)
	if st.hoursPerRuntime[rt] > rollupBatchHours {
		t.Fatalf("one tick recomputed %d window hours, want at most %d", st.hoursPerRuntime[rt], rollupBatchHours)
	}
	if got := st.hoursPerRuntime[rt] + st.queuedHours; got != rollupBacklogHours {
		t.Fatalf("recomputed %d + queued %d window hours, want all %d accounted for",
			st.hoursPerRuntime[rt], st.queuedHours, rollupBacklogHours)
	}
	if ineligible != 0 {
		t.Fatalf("%d deferred queue rows sit at or past the watermark, out of the drain's reach", ineligible)
	}

	// The same handler run drains the overflow. Then keep every hour active,
	// as a 30 s usage flush does, and check that each later run still brings
	// every hour up to date.
	for round := 0; round < 3; round++ {
		if round > 0 {
			if _, err := pool.Exec(ctx, `
				UPDATE task_usage SET input_tokens = input_tokens + 1, updated_at = now() - interval '8 minutes'
				 WHERE task_id = $1
			`, task); err != nil {
				t.Fatalf("round %d: touch usage: %v", round, err)
			}
			parkWatermark()
		}
		drainRollupFixture(t, pool, ws)
		st = readRollupBatchState(t, pool, ws)
		if want := rawTokens(); st.hoursPerRuntime[rt] != rollupBacklogHours || st.tokens != want {
			t.Fatalf("round %d: %d hours / %d tokens in the rollup, want %d / %d",
				round, st.hoursPerRuntime[rt], st.tokens, rollupBacklogHours, want)
		}
	}
}

// drainOneRollupBatch runs exactly one rollup_task_usage_hourly_drain() batch,
// as a scheduler run whose budget fits only one batch after its tick. A call
// that lost advisory lock 4246 to a parallel test binary returns NULL while
// rows are still eligible, and is retried.
func drainOneRollupBatch(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for attempt := 0; attempt < 50; attempt++ {
		var drained *int64
		if err := pool.QueryRow(ctx, `SELECT rollup_task_usage_hourly_drain()`).Scan(&drained); err != nil {
			t.Fatalf("rollup drain: %v", err)
		}
		if drained != nil {
			return
		}
		var pending bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM task_usage_hourly_dirty d, task_usage_hourly_rollup_state s
				 WHERE s.id = 1 AND d.enqueued_at < s.watermark_at
			)
		`).Scan(&pending); err != nil {
			t.Fatalf("check drainable rows: %v", err)
		}
		if !pending {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("rollup drain never acquired advisory lock 4246")
}

// startOverloadedRollupRun puts the task's usage rows inside the next tick's
// window, as a task that reports usage every 30 s does, and parks the
// watermark just before them.
func startOverloadedRollupRun(t *testing.T, pool *pgxpool.Pool, task string) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		UPDATE task_usage SET input_tokens = input_tokens + 1, updated_at = now() - interval '8 minutes'
		 WHERE task_id = $1
	`, task); err != nil {
		t.Fatalf("touch live usage: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE task_usage_hourly_rollup_state SET watermark_at = now() - interval '10 minutes' WHERE id = 1
	`); err != nil {
		t.Fatalf("park watermark: %v", err)
	}
}

// TestRollupTaskUsageHourlyOldBacklogProgressesUnderLoad pins MUL-11714: a
// historical backlog (a task moved to another runtime) must keep draining
// while newer hours are dirtied in every window. Each run here fits one drain
// batch after its tick, and the live hours alone fill both: 907 picked the
// newest hours first, so the backlog never moved. Every run must now take some
// of the backlog, in the tick as well as in the drain, until it is gone.
func TestRollupTaskUsageHourlyOldBacklogProgressesUnderLoad(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	lockRollupSingleton(t, pool)

	ws, rt1, agent, oldTask := seedRollupFixture(t, pool)
	t.Cleanup(func() { cleanupRollupBatchFixture(t, pool, ws) })
	base, total := seedRollupHistory(t, pool, oldTask, "")
	if _, err := pool.Exec(ctx, `SELECT rollup_task_usage_hourly_window($1, $2)`,
		base, base.Add(rollupBacklogHours*time.Hour)); err != nil {
		t.Fatalf("initial rollup: %v", err)
	}

	// Twelve recent hours of a second task, updated in every run's window:
	// twice what a tick recomputes, so each run's tick and drain batch could
	// be spent on them alone.
	const liveHours = 12
	var liveTask string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id) VALUES ($1, $2) RETURNING id
	`, agent, rt1).Scan(&liveTask); err != nil {
		t.Fatalf("seed live task: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO task_usage (task_id, provider, model, input_tokens, created_at, updated_at)
		SELECT $1, 'openai', 'live-model-' || n, 100, h, h
		  FROM generate_series(1, $2::int) n,
		       LATERAL (SELECT date_trunc('hour', now()) - interval '2 days'
		                       + n * interval '1 hour' + interval '10 minutes' AS h) x
	`, liveTask, liveHours); err != nil {
		t.Fatalf("seed live usage: %v", err)
	}

	// Drain whatever other tests left on the shared queue, so the backlog
	// below is the longest-waiting work in it. The next test does the same.
	if _, err := makeTaskUsageHourlyHandler(pool)(ctx, HandlerInput{}); err != nil {
		t.Fatalf("pre-drain: %v", err)
	}

	var rt2 string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_runtime (
			workspace_id, daemon_id, name, runtime_mode, provider, status,
			device_info, metadata, last_seen_at
		)
		VALUES ($1, NULL, $2, 'cloud', 'p', 'online', '{}'::jsonb, '{}'::jsonb, now())
		RETURNING id
	`, ws, "rt2-"+uniqueSuffix()).Scan(&rt2); err != nil {
		t.Fatalf("seed second runtime: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET runtime_id = $1 WHERE id = $2`, rt2, oldTask); err != nil {
		t.Fatalf("move task to second runtime: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE task_usage_hourly_dirty SET enqueued_at = now() - interval '1 hour' WHERE workspace_id = $1
	`, ws); err != nil {
		t.Fatalf("backdate queue rows: %v", err)
	}

	queuedOld := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT bucket_hour)::int FROM task_usage_hourly_dirty
			 WHERE workspace_id = $1 AND model LIKE 'batch-model-%'
		`, ws).Scan(&n); err != nil {
			t.Fatalf("count queued backlog hours: %v", err)
		}
		return n
	}
	queued := queuedOld()
	if queued != rollupBacklogHours {
		t.Fatalf("queued backlog hours after the move = %d, want %d", queued, rollupBacklogHours)
	}

	// Two batches a run, each giving the backlog half its hours: four runs.
	const maxRuns = 6
	for run := 1; queued > 0; run++ {
		if run > maxRuns {
			t.Fatalf("%d backlog hours still queued after %d runs", queued, maxRuns)
		}
		startOverloadedRollupRun(t, pool, liveTask)
		tickRollup(t, pool)
		afterTick := queuedOld()
		if afterTick >= queued {
			t.Fatalf("run %d: the tick left the backlog at %d queued hours (was %d)", run, afterTick, queued)
		}
		drainOneRollupBatch(t, pool)
		queued = queuedOld()
		if queued > 0 && queued >= afterTick {
			t.Fatalf("run %d: the drain batch left the backlog at %d queued hours (was %d)", run, queued, afterTick)
		}
	}

	var movedHours int
	var movedTokens int64
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT bucket_hour)::int, COALESCE(SUM(input_tokens), 0)::bigint
		  FROM task_usage_hourly
		 WHERE workspace_id = $1 AND runtime_id = $2 AND model LIKE 'batch-model-%'
	`, ws, rt2).Scan(&movedHours, &movedTokens); err != nil {
		t.Fatalf("read moved backlog: %v", err)
	}
	if movedHours != rollupBacklogHours || movedTokens != total {
		t.Fatalf("backlog under the new runtime: %d hours / %d tokens, want %d / %d",
			movedHours, movedTokens, rollupBacklogHours, total)
	}
}

// TestRollupTaskUsageHourlyKeepsEveryActiveHourCurrent is the other shape of
// MUL-11714: more hours are updated in every window than one run recomputes,
// so the queue never empties. Each run fits one drain batch after its tick.
// 907 recomputed the newest hours every run and left the oldest ones at their
// first value forever. Every hour must now be recomputed within a few runs.
func TestRollupTaskUsageHourlyKeepsEveryActiveHourCurrent(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	lockRollupSingleton(t, pool)

	ws, _, _, task := seedRollupFixture(t, pool)
	t.Cleanup(func() { cleanupRollupBatchFixture(t, pool, ws) })
	base, _ := seedRollupHistory(t, pool, task, "")
	if _, err := pool.Exec(ctx, `SELECT rollup_task_usage_hourly_window($1, $2)`,
		base, base.Add(rollupBacklogHours*time.Hour)); err != nil {
		t.Fatalf("initial rollup: %v", err)
	}
	if _, err := makeTaskUsageHourlyHandler(pool)(ctx, HandlerInput{}); err != nil {
		t.Fatalf("pre-drain: %v", err)
	}

	// Every run updates every hour once, so an hour's lag behind its raw
	// usage counts the runs since it was last recomputed. A run recomputes
	// 12 of the 20 hours, so some lag is unavoidable; it must stay bounded.
	// It settles at 2 on an idle database; the slack absorbs usage rows that
	// other packages write into the same windows of the shared database. 907
	// fell one run further behind on its oldest hours every run.
	const runs = 10
	const maxLagRuns = 4
	for run := 1; run <= runs; run++ {
		startOverloadedRollupRun(t, pool, task)
		tickRollup(t, pool)
		drainOneRollupBatch(t, pool)

		rows, err := pool.Query(ctx, `
			SELECT tu.model, tu.input_tokens - COALESCE(h.input_tokens, 0)
			  FROM task_usage tu
			  LEFT JOIN task_usage_hourly h
			    ON h.workspace_id = $1 AND h.model = tu.model
			 WHERE tu.task_id = $2
			 ORDER BY tu.model
		`, ws, task)
		if err != nil {
			t.Fatalf("run %d: read lag: %v", run, err)
		}
		for rows.Next() {
			var model string
			var lag int64
			if err := rows.Scan(&model, &lag); err != nil {
				t.Fatalf("run %d: scan lag: %v", run, err)
			}
			if lag > maxLagRuns {
				t.Errorf("run %d: hour of %s is %d runs behind its raw usage, want at most %d",
					run, model, lag, maxLagRuns)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("run %d: iterate lag: %v", run, err)
		}
		if t.Failed() {
			t.FailNow()
		}
	}
}
