package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Closing an issue leaves its recovery signals unsettled, so the outbox scan
// meets them again on every tick (MUL-12601). It must drop them on the issue
// alone, before it reads any run. This copies the tables the query reads into a
// scratch schema where almost every signal is ineligible, and counts the
// agent_task_queue rows each plan reads.
func TestPendingRecoveryScanReadsNoRunsForClosedIssues(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := t.Context()
	schema := fmt.Sprintf("recovery_scan_plan_%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	config := pool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })

	for _, table := range []string{"comment", "issue", "issue_status", "agent", "agent_task_queue", "squad", "squad_member"} {
		if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE TABLE %s (LIKE public.%s INCLUDING ALL)", table, table)); err != nil {
			t.Fatal(err)
		}
	}
	// 100 signals per issue. Signal g belongs to issue g % 10, and only issue 0
	// can still be recovered. Its signals are covered by a retry except the
	// first three.
	for _, statement := range []string{
		`CREATE FUNCTION pg_temp.id(kind text, n bigint) RETURNS uuid LANGUAGE sql IMMUTABLE AS $$ SELECT md5(kind || n)::uuid $$`,
		`INSERT INTO issue_status (workspace_id, key, name, category, color, parks_agent, parks_agent_disabled_at)
		 VALUES (pg_temp.id('ws', 0), 'shipped', 'Shipped', 'done', '#22c55e', NULL, NULL),
		        (pg_temp.id('ws', 0), 'wont_do', 'Won''t do', 'closed', '#22c55e', NULL, NULL),
		        (pg_temp.id('ws', 0), 'parked', 'Parked', 'started', '#22c55e', true, NULL),
		        (pg_temp.id('ws', 0), 'unparked', 'Unparked', 'started', '#22c55e', false, now())`,
		`INSERT INTO issue (id, workspace_id, title, creator_type, creator_id, number, status, triage_state)
		 SELECT pg_temp.id('issue', n - 1), pg_temp.id('ws', 0), 'issue', 'member', pg_temp.id('user', 0), n, status,
		        CASE WHEN n = 10 THEN 'pending' END
		 FROM unnest(ARRAY['in_progress', 'done', 'done', 'cancelled', 'shipped', 'wont_do', 'parked', 'unparked', 'removed_status', 'todo'])
		      WITH ORDINALITY AS s(status, n)`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id)
		 SELECT pg_temp.id('agent', n), pg_temp.id('ws', 0), 'agent ' || n, 'cloud', pg_temp.id('runtime', 0) FROM generate_series(0, 1) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status, completed_at)
		 SELECT pg_temp.id('source', g), pg_temp.id('agent', 0), pg_temp.id('runtime', 0), pg_temp.id('issue', g % 10), 'completed', now()
		 FROM generate_series(0, 999) g`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status, completed_at, delegated_from_task_id)
		 SELECT pg_temp.id('failed', g), pg_temp.id('agent', 1), pg_temp.id('runtime', 0), pg_temp.id('issue', g % 10), 'failed', now(), pg_temp.id('source', g)
		 FROM generate_series(0, 999) g`,
		`INSERT INTO agent_task_queue (agent_id, runtime_id, status, completed_at, parent_task_id)
		 SELECT pg_temp.id('agent', 1), pg_temp.id('runtime', 0), 'completed', now(), pg_temp.id('failed', g)
		 FROM generate_series(30, 990, 10) g`,
		`INSERT INTO comment (id, workspace_id, issue_id, author_type, author_id, type, content, source_task_id, created_at)
		 SELECT pg_temp.id('signal', g), pg_temp.id('ws', 0), pg_temp.id('issue', g % 10), 'system', pg_temp.id('user', 0), 'progress_update', 'run failed',
		        pg_temp.id('failed', g), now() - interval '1 day' + g * interval '1 second'
		 FROM generate_series(0, 999) g`,
		`ANALYZE comment, issue, issue_status, agent, agent_task_queue, squad, squad_member`,
	} {
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	collect := func(sql string) []string {
		t.Helper()
		rows, err := conn.Query(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		values, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return values
	}

	query := &claimCandidateQuery{DBTX: conn}
	pending, err := db.New(query).ListPendingDelegatedFailureRecoveries(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, comment := range pending {
		got = append(got, comment.ID.String())
	}
	if want := collect(`SELECT pg_temp.id('signal', g)::text FROM generate_series(0, 20, 10) g ORDER BY g`); !slices.Equal(got, want) {
		t.Fatalf("pending signals = %v, want the open issue's three uncovered ones, oldest first: %v", got, want)
	}

	queueIndexes := map[string]bool{}
	for _, name := range collect(`SELECT indexname::text FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'agent_task_queue'`) {
		queueIndexes[name] = true
	}
	// Which join runs first depends on estimates that are off by orders of
	// magnitude here, so also plan the joins in the order they are written.
	for _, limit := range []string{"DEFAULT", "1"} {
		if _, err := conn.Exec(ctx, "SET join_collapse_limit = "+limit); err != nil {
			t.Fatal(err)
		}
		var out string
		if err := conn.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+query.sql, 100).Scan(&out); err != nil {
			t.Fatal(err)
		}
		var plans []struct{ Plan claimPlanNode }
		if err := json.Unmarshal([]byte(out), &plans); err != nil {
			t.Fatal(err)
		}
		// The open issue's 100 signals read their failed run, its source and any
		// retry, plus the issue's runs for each of the three that are left. The
		// other 900 signals would add at least their failed run each.
		if read := plans[0].Plan.queueRowsRead(queueIndexes); read > 1000 {
			t.Errorf("join_collapse_limit %s: read %.0f agent_task_queue rows, want only those of the one recoverable issue:\n%s", limit, read, out)
		}
	}
}
