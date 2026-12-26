package main

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MUL-11203: the merge webhook and the conflict sweep look for the few enabled
// "wake on merge conflict" rules. Without a matching index the planner walks
// every enabled wakeup and parses each condition. The test runs the real query
// text so a predicate drift between the queries and the partial index fails.
func TestIssueWakeupPRConflictsIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_wakeup_pr_conflicts_")
	pool := openTestPoolWithSearchPath(t, schema)

	const watched = `'{"type":"pull_request","event":"conflicts"}'::jsonb`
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
			id UUID PRIMARY KEY, installation_id BIGINT NOT NULL,
			repo_owner TEXT NOT NULL, repo_name TEXT NOT NULL, pr_number INTEGER NOT NULL,
			state TEXT NOT NULL, head_sha TEXT NOT NULL DEFAULT '',
			snapshot_head_sha TEXT NOT NULL DEFAULT '', snapshot_fetched_at TIMESTAMPTZ
		)`,
		`CREATE TABLE issue_pull_request (
			issue_id UUID NOT NULL, pull_request_id UUID NOT NULL,
			PRIMARY KEY (issue_id, pull_request_id)
		)`,
		`CREATE INDEX idx_issue_pull_request_pr ON issue_pull_request (pull_request_id)`,
		// Target repository 777/acme/web PRs 1..20 (11 closed, the rest open).
		`INSERT INTO github_pull_request (id, installation_id, repo_owner, repo_name, pr_number, state)
		SELECT md5('target-pr-' || n)::uuid, 777, 'acme', 'web', n,
		       CASE WHEN n = 11 THEN 'closed' WHEN n = 12 THEN 'draft' ELSE 'open' END
		FROM generate_series(1, 20) AS n`,
		// Background: 40,000 linked issues in other repositories, each with an
		// enabled wakeup that is not a conflicts rule, plus disabled history.
		`INSERT INTO github_pull_request (id, installation_id, repo_owner, repo_name, pr_number, state)
		SELECT md5('background-pr-' || n)::uuid, 1000 + n % 400, 'owner-' || n % 400, 'repo', n, 'open'
		FROM generate_series(1, 40000) AS n`,
		`INSERT INTO issue_pull_request (issue_id, pull_request_id)
		SELECT md5('background-issue-' || n)::uuid, md5('background-pr-' || n)::uuid
		FROM generate_series(1, 40000) AS n`,
		`INSERT INTO issue_wakeup (id, issue_id, kind, next_fire_at, enabled, condition, instruction)
		SELECT md5('background-wakeup-' || n)::uuid, md5('background-issue-' || n)::uuid, 'event',
		       now() + n * interval '1 second', n % 4 <> 0,
		       CASE WHEN n % 4 = 0 THEN ` + watched + `
		            WHEN n % 3 = 0 THEN '{"type":"pull_request","event":"checks_finished"}'::jsonb
		            WHEN n % 3 = 1 THEN '{"type":"children_done"}'::jsonb
		       END,
		       repeat('x', 200)
		FROM generate_series(1, 40000) AS n`,
		// Rules on target-repo PRs: watched open (10), watched draft (12),
		// watched closed (11), watched merged PR itself (1), a disabled
		// conflicts rule (13) and an enabled checks rule (14).
		`INSERT INTO issue_pull_request (issue_id, pull_request_id)
		SELECT md5('target-issue-' || n)::uuid, md5('target-pr-' || n)::uuid
		FROM generate_series(1, 20) AS n`,
		`INSERT INTO issue_wakeup (id, issue_id, kind, enabled, condition, instruction)
		VALUES
			(md5('rule-10')::uuid, md5('target-issue-10')::uuid, 'event', true, ` + watched + `, ''),
			(md5('rule-12')::uuid, md5('target-issue-12')::uuid, 'event', true, ` + watched + `, ''),
			(md5('rule-11')::uuid, md5('target-issue-11')::uuid, 'event', true, ` + watched + `, ''),
			(md5('rule-1')::uuid, md5('target-issue-1')::uuid, 'event', true, ` + watched + `, ''),
			(md5('rule-13')::uuid, md5('target-issue-13')::uuid, 'event', false, ` + watched + `, ''),
			(md5('rule-14')::uuid, md5('target-issue-14')::uuid, 'event', true,
			 '{"type":"pull_request","event":"checks_finished"}'::jsonb, '')`,
		`ANALYZE issue_wakeup`,
		`ANALYZE github_pull_request`,
		`ANALYZE issue_pull_request`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	mergeQuery := readGitHubSnapshotQuery(t, "ListConflictWatchedGitHubPRNumbersInRepo", ":many", strings.NewReplacer(
		"$1", "777", "$2", "'acme'", "$3", "'web'", "$4", "1",
	))
	sweepQuery := readGitHubSnapshotQuery(t, "ListStaleConflictWatchedGitHubPRs", ":many", strings.NewReplacer(
		"sqlc.arg('older_than')", "now()",
		"sqlc.arg('after_installation_id')", "0",
		"sqlc.arg('after_repo_owner')", "''",
		"sqlc.arg('after_repo_name')", "''",
		"sqlc.arg('after_pr_number')", "0",
		"sqlc.arg('max_rows')", "100",
	))
	// Open/draft target PRs watched by an enabled conflicts rule, minus the
	// merged PR itself.
	wantMerge := []int32{10, 12}
	// Every watched open/draft PR whose snapshot is stale (never fetched here).
	wantSweep := []int32{1, 10, 12}

	assertConflictWatchedResults(t, ctx, pool, mergeQuery, sweepQuery, wantMerge, wantSweep)
	const indexName = "idx_issue_wakeup_pr_conflicts_issue"
	t.Logf("before index, merge:\n%s", explainAnalyze(t, ctx, pool, mergeQuery))
	t.Logf("before index, sweep:\n%s", explainAnalyze(t, ctx, pool, sweepQuery))

	const version = "820_issue_wakeup_pr_conflicts_index"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply PR conflicts wakeup index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
	assertConflictWatchedResults(t, ctx, pool, mergeQuery, sweepQuery, wantMerge, wantSweep)
	for name, query := range map[string]string{"merge": mergeQuery, "sweep": sweepQuery} {
		plan := explainAnalyze(t, ctx, pool, query)
		if !strings.Contains(plan, indexName) {
			t.Fatalf("%s query must read conflicts rules through %s instead of walking enabled wakeups:\n%s", name, indexName, plan)
		}
		t.Logf("after index, %s:\n%s", name, plan)
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back PR conflicts wakeup index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, indexName, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)

	options.Direction = "up"
	options.Files = realMigrationFiles(t, []string{version}, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply PR conflicts wakeup index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
}

var positionalParam = regexp.MustCompile(`\$[0-9]`)

// readGitHubSnapshotQuery returns one named query from github_snapshot.sql with
// comments stripped and sqlc parameters replaced by literals.
func readGitHubSnapshotQuery(t *testing.T, name, kind string, args *strings.Replacer) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "github_snapshot.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, query, ok := strings.Cut(string(source), "-- name: "+name+" "+kind+"\n")
	if !ok {
		t.Fatalf("missing query %s", name)
	}
	lines := strings.Split(query, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines[i] = ""
		}
	}
	query, _, ok = strings.Cut(strings.Join(lines, "\n"), ";")
	if !ok {
		t.Fatalf("missing query terminator for %s", name)
	}
	query = args.Replace(query)
	if strings.Contains(query, "sqlc.") || positionalParam.MatchString(query) {
		t.Fatalf("unreplaced parameter in %s:\n%s", name, query)
	}
	return query
}

func assertConflictWatchedResults(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	mergeQuery, sweepQuery string,
	wantMerge, wantSweep []int32,
) {
	t.Helper()
	collect := func(query string, scan func(row interface{ Scan(...any) error }) (int32, error)) []int32 {
		rows, err := pool.Query(ctx, query)
		if err != nil {
			t.Fatalf("run query: %v", err)
		}
		defer rows.Close()
		var got []int32
		for rows.Next() {
			n, err := scan(rows)
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			got = append(got, n)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read rows: %v", err)
		}
		return got
	}
	gotMerge := collect(mergeQuery, func(row interface{ Scan(...any) error }) (int32, error) {
		var n int32
		return n, row.Scan(&n)
	})
	if !slices.Equal(gotMerge, wantMerge) {
		t.Fatalf("merge query returned %v, want %v", gotMerge, wantMerge)
	}
	gotSweep := collect(sweepQuery, func(row interface{ Scan(...any) error }) (int32, error) {
		var installationID int64
		var owner, repo string
		var n int32
		if err := row.Scan(&installationID, &owner, &repo, &n); err != nil {
			return 0, err
		}
		if installationID != 777 || owner != "acme" || repo != "web" {
			t.Fatalf("sweep returned unwatched address %d/%s/%s#%d", installationID, owner, repo, n)
		}
		return n, nil
	})
	if !slices.Equal(gotSweep, wantSweep) {
		t.Fatalf("sweep query returned %v, want %v", gotSweep, wantSweep)
	}
}
