package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/taskusagebackfill"
)

// The migrations that replaced 957's batch function without changing its
// existing columns, oldest first.
var taskUsageHourlyRecomputes = []string{
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1086_task_usage_hourly_agent_lookup",
	"1087_task_usage_hourly_credits",
}

// newTaskUsageRollupSchema copies the tables the hourly rollup reads and
// writes, with every index the migrated schema has, and installs the rollup as
// 957 left it: 102 and 739 create the dirty-queue triggers, 907 and 956 the
// functions that call rollup_task_usage_hourly_batch.
func newTaskUsageRollupSchema(t *testing.T, ctx context.Context) (pool *pgxpool.Pool, migrate func(direction string, versions ...string)) {
	t.Helper()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_usage_dirty_agents_")
	pool = openTestPoolWithSearchPath(t, schema)
	for _, table := range []string{
		"agent", "issue", "agent_task_queue", "task_usage",
		"task_usage_hourly", "task_usage_hourly_dirty", "task_usage_hourly_rollup_state",
	} {
		if _, err := pool.Exec(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatalf("copy %s: %v", table, err)
		}
	}
	lockKey := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate = func(direction string, versions ...string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       lockKey,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("migrate %s %v: %v", direction, versions, err)
		}
	}
	migrate("up",
		"102_task_usage_hourly_pipeline",
		"739_task_usage_hourly_squad_pipeline",
		"907_task_usage_hourly_rollup_batched",
		"956_task_usage_hourly_rollup_keep_unprocessed_queue",
		"957_task_usage_hourly_dirty_wait_order",
	)
	return pool, migrate
}

// beginRollup opens a transaction for the caller to roll back. It waits for
// advisory lock 4246 first: the tick and the drain do nothing while a rollup of
// another test package holds it.
func beginRollup(t *testing.T, ctx context.Context, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, taskusagebackfill.AdvisoryLockKey); err != nil {
		_ = tx.Rollback(context.Background())
		t.Fatalf("wait for the rollup lock: %v", err)
	}
	return tx
}

func execAll(t *testing.T, ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		// Wrapped so that a statement matching no fixture row fails the test
		// instead of quietly testing nothing.
		var n int64
		if err := db.QueryRow(ctx, "WITH s AS ("+statement+" RETURNING 1) SELECT count(*) FROM s").Scan(&n); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
		if n == 0 {
			t.Fatalf("fixture statement touched no rows:\n%s", statement)
		}
	}
}

const hourlyRollupColumns = `bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model,
	input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd_ticks,
	uncosted_input_tokens, uncosted_output_tokens, uncosted_cache_read_tokens, uncosted_cache_write_tokens,
	task_count, event_count`

// rawHourlyRollup aggregates the raw usage directly, as the reference for what
// a fully drained rollup must hold.
const rawHourlyRollup = `
	SELECT task_usage_hour_bucket(tu.created_at), a.workspace_id, atq.runtime_id, atq.agent_id, i.project_id,
	       COALESCE(atq.usage_squad_id, atq.squad_id), tu.provider, tu.model,
	       SUM(tu.input_tokens)::bigint, SUM(tu.output_tokens)::bigint,
	       SUM(tu.cache_read_tokens)::bigint, SUM(tu.cache_write_tokens)::bigint,
	       COALESCE(SUM(tu.cost_usd_ticks), 0)::bigint,
	       COALESCE(SUM(tu.input_tokens) FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint,
	       COALESCE(SUM(tu.output_tokens) FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint,
	       COALESCE(SUM(tu.cache_read_tokens) FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint,
	       COALESCE(SUM(tu.cache_write_tokens) FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint,
	       COUNT(DISTINCT tu.task_id), COUNT(*)
	  FROM task_usage tu
	  JOIN agent_task_queue atq ON atq.id = tu.task_id
	  JOIN agent a ON a.id = atq.agent_id
	  LEFT JOIN issue i ON i.id = atq.issue_id
	 WHERE atq.runtime_id IS NOT NULL
	 GROUP BY 1, 2, 3, 4, 5, 6, 7, 8`

// 1083 recomputes a batch from the usage of its dirty agents instead of from
// every usage row of its hours (MUL-12666), and 1086 looks up only those agents
// (MUL-12741). 1087 adds credits. Each version must preserve the values of
// the original columns, the queue and the row counts from 957 after
// every batch: the uncapped window, the tick and the drain. Once drained, the
// rollup must equal the raw usage.
func TestTaskUsageHourlyDirtyAgentsMatchesPreviousRecompute(t *testing.T) {
	ctx := t.Context()
	pool, migrate := newTaskUsageRollupSchema(t, ctx)

	// 40 agents in 8 workspaces and 600 tasks with three usage rows each,
	// spread over ten hours ten days ago. A fifth of the tasks have no issue,
	// some issues have no project, some tasks have a squad, a usage squad that
	// overrides it, or no runtime, and a third of the usage has no cost. An
	// agent's tasks in the same hour can belong to different projects.
	execAll(t, ctx, pool,
		`INSERT INTO task_usage_hourly_rollup_state (id, watermark_at) VALUES (1, now() - interval '10 minutes')`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id)
		 SELECT md5('agent-' || n)::uuid, md5('workspace-' || n % 8)::uuid, 'agent ' || n, 'local', md5('runtime-' || n % 20)::uuid
		   FROM generate_series(0, 39) n`,
		`INSERT INTO issue (id, workspace_id, title, creator_type, creator_id, number, project_id)
		 SELECT md5('issue-' || n)::uuid, md5('workspace-' || n % 8)::uuid, 'issue ' || n, 'member', md5('user')::uuid, n,
		        CASE WHEN n % 4 <> 0 THEN md5('project-' || n % 12)::uuid END
		   FROM generate_series(0, 79) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, squad_id, usage_squad_id, status, completed_at)
		 SELECT md5('task-' || n)::uuid, md5('agent-' || n % 40)::uuid,
		        CASE WHEN n % 29 <> 0 THEN md5('runtime-' || n % 20)::uuid END,
		        CASE WHEN n % 5 <> 0 THEN md5('issue-' || n / 40 % 9 * 8 + n % 8)::uuid END,
		        CASE WHEN n % 3 = 0 THEN md5('squad-' || n % 2)::uuid END,
		        CASE WHEN n % 7 = 0 THEN md5('usage-squad')::uuid END,
		        'completed', now()
		   FROM generate_series(0, 599) n`,
		`INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, cache_read_tokens,
		                         cache_write_tokens, cost_usd_ticks, created_at, updated_at)
		 SELECT md5('task-' || n)::uuid, 'provider-' || m % 2, 'model-' || m, n + m, n * 2, n * 3 + m, m + 1,
		        CASE WHEN (n + m) % 3 <> 0 THEN n * 10 + m END, at, CASE WHEN n % 11 <> 0 THEN at END
		   FROM generate_series(0, 599) n, generate_series(0, 2) m,
		        LATERAL (SELECT date_trunc('hour', now()) - interval '10 days'
		                        + (n / 40 + m * 3) % 10 * interval '1 hour' + n % 40 * interval '80 seconds' AS at) x`,
	)
	if _, err := pool.Exec(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}

	// Every path runs in one transaction that is rolled back, so each version
	// of the function starts from the same data.
	run := func() (steps []string, rows [][]string) {
		t.Helper()
		tx := beginRollup(t, ctx, pool)
		defer func() { _ = tx.Rollback(context.Background()) }()
		read := func(query string) []string {
			t.Helper()
			result, err := tx.Query(ctx, query)
			if err != nil {
				t.Fatalf("read %s: %v", query, err)
			}
			out, err := pgx.CollectRows(result, pgx.RowTo[string])
			if err != nil {
				t.Fatalf("read %s: %v", query, err)
			}
			return out
		}
		// step calls the rollup and records what it returned and left behind.
		step := func(name, call string) (done bool) {
			t.Helper()
			var touched *int64
			if err := tx.QueryRow(ctx, "SELECT "+call).Scan(&touched); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if touched == nil {
				return true
			}
			state := []string{fmt.Sprintf("touched %d", *touched)}
			state = append(state, read(`SELECT 'hourly ' || r::text FROM (SELECT `+hourlyRollupColumns+` FROM task_usage_hourly) r ORDER BY 1`)...)
			state = append(state, read(`SELECT 'queued ' || r::text FROM (
				SELECT bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model
				  FROM task_usage_hourly_dirty) r ORDER BY 1`)...)
			steps = append(steps, name)
			rows = append(rows, state)
			return false
		}

		step("window", `rollup_task_usage_hourly_window('-infinity', 'infinity')`)

		// Changes only the queue sees, over all ten hours.
		execAll(t, ctx, tx,
			`UPDATE issue SET project_id = md5('project-moved')::uuid WHERE id IN (md5('issue-1')::uuid, md5('issue-4')::uuid)`,
			`DELETE FROM issue WHERE id = md5('issue-2')::uuid`,
			`UPDATE agent_task_queue SET issue_id = NULL WHERE issue_id = md5('issue-2')::uuid`,
			`UPDATE agent_task_queue SET runtime_id = md5('runtime-moved')::uuid WHERE id = md5('task-7')::uuid`,
			`UPDATE agent_task_queue SET usage_squad_id = md5('squad-new')::uuid WHERE id = md5('task-8')::uuid`,
			// Every usage row of agent 9, so its hourly rows must go.
			`DELETE FROM task_usage WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id = md5('agent-9')::uuid)`,
			`UPDATE task_usage_hourly_dirty SET enqueued_at = now() - interval '1 hour'`,
			// Usage the tick's window finds, in seven of the hours.
			`UPDATE task_usage SET input_tokens = input_tokens + 5, updated_at = now() - interval '8 minutes'
			  WHERE created_at < date_trunc('hour', now()) - interval '10 days' + interval '7 hours'
			    AND task_id IN (SELECT id FROM agent_task_queue WHERE agent_id IN (md5('agent-3')::uuid, md5('agent-12')::uuid))`,
		)
		step("tick", `rollup_task_usage_hourly()`)
		// The tick holds overflow back until six days ago; let the drain have it.
		if _, err := tx.Exec(ctx, `UPDATE task_usage_hourly_dirty SET enqueued_at = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		for n := 1; !step(fmt.Sprintf("drain %d", n), `rollup_task_usage_hourly_drain()`); n++ {
			if n > 10 {
				t.Fatal("the queue never drained")
			}
		}

		if stale := read(`SELECT r::text FROM (
			(SELECT 'extra', ` + hourlyRollupColumns + ` FROM task_usage_hourly EXCEPT ALL SELECT 'extra', raw.* FROM (` + rawHourlyRollup + `) raw)
			UNION ALL
			(SELECT 'missing', raw.* FROM (` + rawHourlyRollup + `) raw EXCEPT ALL SELECT 'missing', ` + hourlyRollupColumns + ` FROM task_usage_hourly)
		) r`); len(stale) > 0 {
			t.Fatalf("%d drained rollup rows differ from the raw usage, first: %s", len(stale), stale[0])
		}
		return steps, rows
	}
	definition := func() string {
		t.Helper()
		var source string
		if err := pool.QueryRow(ctx, `
			SELECT pg_get_functiondef('rollup_task_usage_hourly_batch(timestamptz, timestamptz, integer)'::regprocedure)
		`).Scan(&source); err != nil {
			t.Fatal(err)
		}
		return source
	}

	definitions := []string{definition()}
	wantSteps, want := run()
	if len(wantSteps) < 3 {
		t.Fatalf("steps = %v, want the window, the tick and at least one drain batch", wantSteps)
	}

	for _, version := range taskUsageHourlyRecomputes {
		migrate("up", version)
		if definition() == definitions[len(definitions)-1] {
			t.Fatalf("%s left the batch function unchanged", version)
		}
		definitions = append(definitions, definition())
		gotSteps, got := run()
		if !slices.Equal(gotSteps, wantSteps) {
			t.Fatalf("%s: steps = %v, want %v", version, gotSteps, wantSteps)
		}
		for i, name := range wantSteps {
			if !slices.Equal(got[i], want[i]) {
				t.Errorf("%s: %s: %d result rows differ from 957's %d:\ngot  %s\nwant %s",
					version, name, len(got[i]), len(want[i]), firstDifference(got[i], want[i]), firstDifference(want[i], got[i]))
			}
		}
	}

	for i, version := range slices.Backward(taskUsageHourlyRecomputes) {
		migrate("down", version)
		if definition() != definitions[i] {
			t.Fatalf("rolling back %s did not restore the previous batch function", version)
		}
	}
}

func firstDifference(rows, other []string) string {
	for _, row := range rows {
		if !slices.Contains(other, row) {
			return row
		}
	}
	return "(none)"
}

// A batch's cost must follow the dirty agents, not the platform's usage in the
// batch's hours (MUL-12666) or its number of agents (MUL-12741): agent and
// agent_task_queue are reached only through index lookups, for the dirty agents
// and their usage rows. plpgsql chooses between a custom and a generic plan per
// connection, so both must hold. The counters are the transaction's own
// statistics, which cover the statement inside the function.
func TestTaskUsageHourlyDirtyAgentsReadsOnlyDirtyAgents(t *testing.T) {
	ctx := t.Context()
	pool, migrate := newTaskUsageRollupSchema(t, ctx)
	migrate("up", taskUsageHourlyRecomputes...)

	// 2,000 agents and 24,000 tasks with one usage row each, 2,000 an hour.
	execAll(t, ctx, pool,
		`INSERT INTO task_usage_hourly_rollup_state (id, watermark_at) VALUES (1, now() - interval '10 minutes')`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id, instructions)
		 SELECT md5('agent-' || n)::uuid, md5('workspace-' || n % 200)::uuid, 'agent ' || n, 'local', md5('runtime-' || n)::uuid, repeat('x', 1500)
		   FROM generate_series(0, 1999) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, work_dir)
		 SELECT md5('task-' || n)::uuid, md5('agent-' || n % 2000)::uuid, md5('runtime-' || n % 2000)::uuid, 'completed', repeat('x', 1000)
		   FROM generate_series(0, 23999) n`,
		`INSERT INTO task_usage (task_id, provider, model, input_tokens, created_at, updated_at)
		 SELECT md5('task-' || n)::uuid, 'provider', 'model', n, at, at
		   FROM generate_series(0, 23999) n,
		        LATERAL (SELECT date_trunc('hour', now()) - interval '10 days' + n * interval '1.8 seconds' AS at) x`,
		// Older usage outside the batches. A generic plan expects a window to match
		// a fixed share of task_usage, so this is what makes it expect enough rows
		// to favour reading every agent.
		`INSERT INTO task_usage (task_id, provider, model, input_tokens, created_at, updated_at)
		 SELECT md5('task-' || n)::uuid, 'provider', 'older-model-' || m, n, at, at
		   FROM generate_series(0, 23999) n, generate_series(1, 5) m,
		        LATERAL (SELECT date_trunc('hour', now()) - interval '30 days' + n * interval '1.8 seconds' AS at) x`,
	)
	if _, err := pool.Exec(ctx, `VACUUM ANALYZE agent, agent_task_queue, task_usage`); err != nil {
		t.Fatal(err)
	}

	// Each path makes the given number of agents dirty, with one usage row each
	// in every one of six hours.
	queued := func(agents int) string {
		return fmt.Sprintf(`
			INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, provider, model, enqueued_at)
			SELECT date_trunc('hour', now()) - interval '10 days' + h * interval '1 hour', md5('workspace-' || n %% 200)::uuid,
			       md5('runtime-' || n)::uuid, md5('agent-' || n)::uuid, 'provider', 'model', now() - interval '1 hour'
			  FROM generate_series(0, 5) h, generate_series(0, %d) n`, agents-1)
	}
	inWindow := func(agents int) string {
		return fmt.Sprintf(`
			UPDATE task_usage SET updated_at = now() - interval '8 minutes'
			 WHERE model = 'model'
			   AND task_id IN (SELECT md5('task-' || h * 2000 + n)::uuid FROM generate_series(0, 5) h, generate_series(0, %d) n)`, agents-1)
	}
	for _, tc := range []struct {
		name    string
		fixture string
		call    string
		agents  int
		// Lookups the path is allowed: the window resolves its own usage rows
		// and agents before the recompute does.
		agentLookups, taskLookups int
	}{
		{"queue, a few dirty agents", queued(3), "rollup_task_usage_hourly_drain()", 3, 3, 3 + 6*3},
		// The estimates are highest here, and would favour full scans.
		{"queue, every agent dirty", queued(2000), "rollup_task_usage_hourly_drain()", 2000, 2000, 2000 + 6*2000},
		{"window, a few dirty agents", inWindow(3), "rollup_task_usage_hourly()", 3, 2 * 3, 3 + 2*6*3},
	} {
		for _, planMode := range []string{"force_custom_plan", "force_generic_plan"} {
			t.Run(tc.name+", "+planMode, func(t *testing.T) {
				tx := beginRollup(t, ctx, pool)
				defer func() { _ = tx.Rollback(context.Background()) }()
				execAll(t, ctx, tx, tc.fixture)
				if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
					t.Fatal(err)
				}

				// Sequential scans of the table, and the scans of all its indexes
				// with the entries they returned. A full index scan is one scan
				// that returns every entry, so scans alone would not show it.
				// Statistics gathered by the fixture are not the rollup's.
				reads := func(table string) (seqScans, indexScans, indexEntries int64) {
					t.Helper()
					if err := tx.QueryRow(ctx, `
						SELECT pg_stat_get_xact_numscans($1::regclass),
						       SUM(pg_stat_get_xact_numscans(indexrelid))::bigint,
						       SUM(pg_stat_get_xact_tuples_returned(indexrelid))::bigint
						  FROM pg_index WHERE indrelid = $1::regclass
					`, table).Scan(&seqScans, &indexScans, &indexEntries); err != nil {
						t.Fatal(err)
					}
					return seqScans, indexScans, indexEntries
				}
				agentSeq, _, agentEntries := reads("agent")
				taskSeq, taskIndex, _ := reads("agent_task_queue")
				var touched int64
				if err := tx.QueryRow(ctx, "SELECT "+tc.call).Scan(&touched); err != nil {
					t.Fatal(err)
				}
				if want := int64(6 * tc.agents); touched != want {
					t.Fatalf("the batch wrote %d rollup rows, want %d", touched, want)
				}

				// The slack covers the index-end probes the planner makes for its
				// estimates.
				const slack = 20
				afterSeq, _, afterEntries := reads("agent")
				if afterSeq != agentSeq {
					t.Errorf("the batch scanned all of agent %d times", afterSeq-agentSeq)
				}
				if got, want := afterEntries-agentEntries, int64(tc.agentLookups+slack); got > want {
					t.Errorf("the batch read %d agent index entries for %d dirty agents, want at most %d", got, tc.agents, want)
				}
				afterSeq, afterIndex, _ := reads("agent_task_queue")
				if afterSeq != taskSeq {
					t.Errorf("the batch scanned all of agent_task_queue %d times", afterSeq-taskSeq)
				}
				// Looking up every usage row of the six hours takes 12,000.
				if got, want := afterIndex-taskIndex, int64(tc.taskLookups+slack); got > want {
					t.Errorf("the batch probed agent_task_queue %d times for %d dirty agents, want at most %d", got, tc.agents, want)
				}
			})
		}
	}
}
