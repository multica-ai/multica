package main

import (
	"context"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MUL-11645: the checks-watched sweep runs every minute on every API server.
// It must not filter every open/draft PR through the watcher sets, and it
// must read the few enabled "checks finished" rules through the partial index
// instead of walking every enabled wakeup. The test runs the real query text,
// so a predicate drift between the query and the index fails.
func TestIssueWakeupPRChecksIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_wakeup_pr_checks_")
	pool := openTestPoolWithSearchPath(t, schema)

	const checks = `'{"type":"pull_request","event":"checks_finished"}'::jsonb`
	for _, statement := range []string{
		`CREATE TABLE issue_wakeup (
			id UUID NOT NULL, issue_id UUID NOT NULL, kind TEXT NOT NULL,
			next_fire_at TIMESTAMPTZ, enabled BOOLEAN NOT NULL, condition JSONB,
			instruction TEXT NOT NULL
		)`,
		`CREATE INDEX issue_wakeup_due_idx ON issue_wakeup (next_fire_at) WHERE enabled`,
		`CREATE INDEX issue_wakeup_issue_idx ON issue_wakeup (issue_id)`,
		`CREATE INDEX idx_wakeup_event_issue ON issue_wakeup (issue_id) WHERE enabled AND kind = 'event'`,
		`CREATE TABLE github_pull_request (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, installation_id BIGINT NOT NULL,
			repo_owner TEXT NOT NULL, repo_name TEXT NOT NULL, pr_number INTEGER NOT NULL,
			state TEXT NOT NULL, head_sha TEXT NOT NULL DEFAULT '',
			snapshot_head_sha TEXT NOT NULL DEFAULT '', snapshot_fetched_at TIMESTAMPTZ,
			UNIQUE (workspace_id, repo_owner, repo_name, pr_number)
		)`,
		`CREATE INDEX idx_github_pull_request_workspace ON github_pull_request (workspace_id)`,
		`CREATE INDEX idx_github_pull_request_open_draft ON github_pull_request (id) WHERE state IN ('open', 'draft')`,
		`CREATE TABLE issue_pull_request (
			issue_id UUID NOT NULL, pull_request_id UUID NOT NULL,
			PRIMARY KEY (issue_id, pull_request_id)
		)`,
		`CREATE INDEX idx_issue_pull_request_pr ON issue_pull_request (pull_request_id)`,
		`CREATE TABLE chat_wakeup (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, kind TEXT NOT NULL,
			condition JSONB, next_eval_at TIMESTAMPTZ NOT NULL, status TEXT NOT NULL
		)`,
		`CREATE INDEX idx_chat_wakeup_due ON chat_wakeup (next_eval_at) WHERE status = 'active'`,
		// Target repository 777/acme/web PRs 1..20 in one workspace. All open
		// with a stale snapshot, except PR 3 (fresh), 4 (closed) and 2 (draft).
		`INSERT INTO github_pull_request (id, workspace_id, installation_id, repo_owner, repo_name, pr_number, state, snapshot_fetched_at)
		SELECT md5('target-pr-' || n)::uuid, md5('target-ws')::uuid, 777, 'acme', 'web', n,
		       CASE WHEN n = 2 THEN 'draft' WHEN n = 4 THEN 'closed' ELSE 'open' END,
		       CASE WHEN n = 3 THEN now() ELSE now() - interval '1 hour' END
		FROM generate_series(1, 20) AS n`,
		// Background: 40,000 open PRs in other workspaces, each linked to an
		// issue with an enabled wakeup that is not a checks rule, plus disabled
		// checks rules as history.
		`INSERT INTO github_pull_request (id, workspace_id, installation_id, repo_owner, repo_name, pr_number, state)
		SELECT md5('background-pr-' || n)::uuid, md5('background-ws-' || n % 400)::uuid,
		       1000 + n % 400, 'owner-' || n % 400, 'repo', n, 'open'
		FROM generate_series(1, 40000) AS n`,
		`INSERT INTO issue_pull_request (issue_id, pull_request_id)
		SELECT md5('background-issue-' || n)::uuid, md5('background-pr-' || n)::uuid
		FROM generate_series(1, 40000) AS n`,
		`INSERT INTO issue_wakeup (id, issue_id, kind, next_fire_at, enabled, condition, instruction)
		SELECT md5('background-wakeup-' || n)::uuid, md5('background-issue-' || n)::uuid, 'event',
		       now() + n * interval '1 second', n % 4 <> 0,
		       CASE WHEN n % 4 = 0 THEN ` + checks + `
		            WHEN n % 3 = 0 THEN '{"type":"pull_request","event":"conflicts"}'::jsonb
		            WHEN n % 3 = 1 THEN '{"type":"children_done"}'::jsonb
		       END,
		       repeat('x', 200)
		FROM generate_series(1, 40000) AS n`,
		`INSERT INTO chat_wakeup (id, workspace_id, kind, condition, next_eval_at, status)
		SELECT md5('background-chat-' || n)::uuid, md5('background-ws-' || n % 400)::uuid, 'condition',
		       jsonb_build_object('type', 'pull_request', 'repo', 'owner-' || n % 400 || '/repo',
		                          'number', n, 'event', 'merged'),
		       now(), CASE WHEN n % 2 = 0 THEN 'active' ELSE 'fired' END
		FROM generate_series(1, 2000) AS n`,
		// Rules on target-repo PRs. Issue side: open (1), draft (2), fresh (3),
		// closed (4), a disabled checks rule (5), a conflicts rule (6). Chat
		// side (repo matched case-insensitively): active (7), ended (8). Both
		// sides, with two issue rules: 9.
		`INSERT INTO issue_pull_request (issue_id, pull_request_id)
		SELECT md5('target-issue-' || n)::uuid, md5('target-pr-' || n)::uuid
		FROM generate_series(1, 20) AS n`,
		`INSERT INTO issue_pull_request (issue_id, pull_request_id)
		VALUES (md5('target-issue-9b')::uuid, md5('target-pr-9')::uuid)`,
		`INSERT INTO issue_wakeup (id, issue_id, kind, enabled, condition, instruction)
		VALUES
			(md5('rule-1')::uuid, md5('target-issue-1')::uuid, 'event', true, ` + checks + `, ''),
			(md5('rule-2')::uuid, md5('target-issue-2')::uuid, 'event', true, ` + checks + `, ''),
			(md5('rule-3')::uuid, md5('target-issue-3')::uuid, 'event', true, ` + checks + `, ''),
			(md5('rule-4')::uuid, md5('target-issue-4')::uuid, 'event', true, ` + checks + `, ''),
			(md5('rule-5')::uuid, md5('target-issue-5')::uuid, 'event', false, ` + checks + `, ''),
			(md5('rule-6')::uuid, md5('target-issue-6')::uuid, 'event', true,
			 '{"type":"pull_request","event":"conflicts"}'::jsonb, ''),
			(md5('rule-9')::uuid, md5('target-issue-9')::uuid, 'event', true, ` + checks + `, ''),
			(md5('rule-9b')::uuid, md5('target-issue-9b')::uuid, 'event', true, ` + checks + `, '')`,
		`INSERT INTO chat_wakeup (id, workspace_id, kind, condition, next_eval_at, status)
		VALUES
			(md5('chat-7')::uuid, md5('target-ws')::uuid, 'condition',
			 '{"type":"pull_request","repo":"Acme/Web","number":7,"event":"checks_finished"}'::jsonb, now(), 'active'),
			(md5('chat-8')::uuid, md5('target-ws')::uuid, 'condition',
			 '{"type":"pull_request","repo":"acme/web","number":8,"event":"checks_finished"}'::jsonb, now(), 'fired'),
			(md5('chat-9')::uuid, md5('target-ws')::uuid, 'condition',
			 '{"type":"pull_request","repo":"acme/web","number":9,"event":"checks_finished"}'::jsonb, now(), 'active')`,
		`ANALYZE issue_wakeup`,
		`ANALYZE github_pull_request`,
		`ANALYZE issue_pull_request`,
		`ANALYZE chat_wakeup`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	sweepQuery := readGitHubSnapshotQuery(t, "ListStaleChecksWatchedGitHubPRs", ":many", strings.NewReplacer(
		"sqlc.arg('older_than')", "now() - interval '2 minutes'",
		"sqlc.arg('after_installation_id')", "0",
		"sqlc.arg('after_repo_owner')", "''",
		"sqlc.arg('after_repo_name')", "''",
		"sqlc.arg('after_pr_number')", "0",
		"sqlc.arg('max_rows')", "200",
	))
	// Stale open/draft PRs watched by an enabled issue rule or an active chat
	// wakeup, each address once.
	want := []int32{1, 2, 7, 9}

	assertChecksWatchedResults(t, ctx, pool, sweepQuery, want)
	t.Logf("before index:\n%s", explainAnalyze(t, ctx, pool, sweepQuery))

	const (
		version   = "951_issue_wakeup_pr_checks_index"
		indexName = "idx_issue_wakeup_pr_checks_issue"
	)
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply PR checks wakeup index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
	assertChecksWatchedResults(t, ctx, pool, sweepQuery, want)
	plan := explainAnalyze(t, ctx, pool, sweepQuery)
	if !strings.Contains(plan, indexName) {
		t.Fatalf("sweep must read checks rules through %s instead of walking enabled wakeups:\n%s", indexName, plan)
	}
	for _, fullScan := range []string{"SubPlan", "Seq Scan on github_pull_request", "Bitmap Heap Scan on github_pull_request"} {
		if strings.Contains(plan, fullScan) {
			t.Fatalf("sweep must look up watched PRs by id instead of filtering every open/draft PR (%s):\n%s", fullScan, plan)
		}
	}
	t.Logf("after index:\n%s", plan)

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back PR checks wakeup index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, indexName, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)

	options.Direction = "up"
	options.Files = realMigrationFiles(t, []string{version}, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply PR checks wakeup index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
}

func assertChecksWatchedResults(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, want []int32) {
	t.Helper()
	rows, err := pool.Query(ctx, query)
	if err != nil {
		t.Fatalf("run sweep query: %v", err)
	}
	defer rows.Close()
	var got []int32
	for rows.Next() {
		var installationID int64
		var owner, repo string
		var n int32
		if err := rows.Scan(&installationID, &owner, &repo, &n); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if installationID != 777 || owner != "acme" || repo != "web" {
			t.Fatalf("sweep returned unwatched address %d/%s/%s#%d", installationID, owner, repo, n)
		}
		got = append(got, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read rows: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sweep returned %v, want %v", got, want)
	}
}
