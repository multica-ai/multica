package main

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MUL-11359: an issue delete runs ListAttachmentURLsByIssueOrComments and
// DeleteIssue while holding the workspace's issue-blocker graph lock. The
// attachment lookup was an OR of the issue and a subquery over its comments,
// and four tables DeleteIssue clears by issue had no index for it, so each
// deleted issue scanned all five tables while every other delete in the
// workspace waited. The test runs the real query text, with the values bound
// and as the generic plan a cached prepared statement reuses, and checks that
// the delete still clears the deleted issue's rows and only those.
func TestIssueDeleteLookupIndexesMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_issue_delete_lookup_")
	pool := openTestPoolWithSearchPath(t, schema)

	statements := []string{
		`CREATE TABLE issue (id UUID PRIMARY KEY, workspace_id UUID NOT NULL)`,
		`CREATE TABLE comment (id UUID PRIMARY KEY, issue_id UUID NOT NULL)`,
		`CREATE INDEX idx_comment_issue ON comment (issue_id)`,
		`CREATE TABLE attachment (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), issue_id UUID, comment_id UUID, url TEXT NOT NULL)`,
		`CREATE INDEX idx_attachment_issue ON attachment (issue_id) WHERE issue_id IS NOT NULL`,
		`CREATE INDEX idx_attachment_comment ON attachment (comment_id) WHERE comment_id IS NOT NULL`,
		// The tables the migrations index, with the keys they had before.
		`CREATE TABLE task_comment_delivery (comment_id UUID PRIMARY KEY, workspace_id UUID NOT NULL, issue_id UUID NOT NULL, parent_id UUID)`,
		`CREATE TABLE task_supplement_capability (task_id UUID NOT NULL, workspace_id UUID NOT NULL, issue_id UUID NOT NULL)`,
		`CREATE UNIQUE INDEX task_supplement_capability_task_uidx ON task_supplement_capability (task_id)`,
		`CREATE TABLE task_supplement (task_id UUID NOT NULL, workspace_id UUID NOT NULL, issue_id UUID NOT NULL, comment_id UUID NOT NULL, PRIMARY KEY (comment_id, task_id))`,
		`CREATE TABLE issue_unread (workspace_id UUID NOT NULL, user_id UUID NOT NULL, issue_id UUID NOT NULL, PRIMARY KEY (workspace_id, user_id, issue_id))`,
		`CREATE INDEX idx_issue_unread_user ON issue_unread (user_id)`,
		`CREATE TABLE issue_child_event (id UUID NOT NULL DEFAULT gen_random_uuid(), workspace_id UUID NOT NULL, parent_id UUID NOT NULL, child_id UUID NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), processed_at TIMESTAMPTZ)`,
		`CREATE INDEX issue_child_event_pending_idx ON issue_child_event (parent_id, created_at) WHERE processed_at IS NULL`,
		// The rest of DeleteIssue's graph, reduced to the columns it reads.
		`CREATE TABLE issue_wakeup (id UUID PRIMARY KEY, issue_id UUID NOT NULL)`,
		`CREATE TABLE issue_wakeup_receipt (wakeup_id UUID NOT NULL)`,
		`CREATE TABLE issue_blocker (workspace_id UUID NOT NULL, issue_id UUID NOT NULL, blocker_issue_id UUID NOT NULL)`,
	}
	for _, table := range []string{
		"issue_vcs_pull_request", "issue_pr_automation", "issue_pull_request_exclusion",
		"issue_notify_cursor", "issue_pending_report", "issue_environment", "issue_environment_command",
		"issue_environment_config", "task_context_receipt",
		"issue_description_collab_state", "issue_description_revision",
	} {
		statements = append(statements, `CREATE TABLE `+table+` (issue_id UUID NOT NULL)`)
	}
	// 2,000 issues, each with 5 comments, 3 description attachments, one
	// attachment per comment, 10 capabilities, 3 supplements, 3 unread markers
	// and 5 child events as the parent. Comment attachments carry the issue id,
	// except every 20th, as legacy rows do.
	statements = append(statements,
		`INSERT INTO issue SELECT md5('issue-' || i)::uuid, md5('ws-' || i % 20)::uuid FROM generate_series(1, 2000) i`,
		`INSERT INTO comment SELECT md5('comment-' || i || '-' || c)::uuid, md5('issue-' || i)::uuid
		 FROM generate_series(1, 2000) i, generate_series(1, 5) c`,
		`INSERT INTO attachment (issue_id, url)
		 SELECT md5('issue-' || i)::uuid, 'issue-' || i || '-' || a FROM generate_series(1, 2000) i, generate_series(1, 3) a`,
		`INSERT INTO attachment (issue_id, comment_id, url)
		 SELECT CASE WHEN c % 20 <> 0 THEN md5('issue-' || i)::uuid END, md5('comment-' || i || '-' || c)::uuid, 'comment-' || i || '-' || c
		 FROM generate_series(1, 2000) i, generate_series(1, 5) c`,
		`INSERT INTO task_supplement_capability
		 SELECT gen_random_uuid(), md5('ws-' || i % 20)::uuid, md5('issue-' || i)::uuid FROM generate_series(1, 2000) i, generate_series(1, 10)`,
		`INSERT INTO task_comment_delivery (comment_id, workspace_id, issue_id)
		 SELECT gen_random_uuid(), workspace_id, id FROM issue`,
		`INSERT INTO task_supplement
		 SELECT gen_random_uuid(), md5('ws-' || i % 20)::uuid, md5('issue-' || i)::uuid, gen_random_uuid() FROM generate_series(1, 2000) i, generate_series(1, 3)`,
		`INSERT INTO issue_unread
		 SELECT md5('ws-' || i % 20)::uuid, md5('user-' || u)::uuid, md5('issue-' || i)::uuid FROM generate_series(1, 2000) i, generate_series(1, 3) u`,
		`INSERT INTO issue_child_event (workspace_id, parent_id, child_id, processed_at)
		 SELECT md5('ws-' || i % 20)::uuid, md5('issue-' || i)::uuid, md5('issue-' || (i % 2000 + 1))::uuid,
		        CASE WHEN e > 1 THEN now() END
		 FROM generate_series(1, 2000) i, generate_series(1, 5) e`,
	)
	for _, statement := range statements {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	attachmentQuery := readNamedQuery(t, "attachment.sql", "ListAttachmentURLsByIssueOrComments :many")
	deleteQuery := readNamedQuery(t, "issue.sql", "DeleteIssue :exec")
	const legacyAttachmentQuery = `SELECT a.url FROM attachment a
		WHERE a.issue_id = $1
		   OR a.comment_id IN (SELECT c.id FROM comment c WHERE c.issue_id = $1)`
	issueURLs := func(query, issue string) []string {
		t.Helper()
		rows, err := pool.Query(ctx, query, issue)
		if err != nil {
			t.Fatalf("list attachment urls: %v", err)
		}
		defer rows.Close()
		var urls []string
		for rows.Next() {
			var url string
			if err := rows.Scan(&url); err != nil {
				t.Fatal(err)
			}
			urls = append(urls, url)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(urls)
		return urls
	}

	// Target issue 7: a comment attachment whose own issue_id names another
	// issue still belongs to issue 7's comment, as it did with the OR.
	var target, workspace string
	if err := pool.QueryRow(ctx, `SELECT id::text, workspace_id::text FROM issue WHERE id = md5('issue-7')::uuid`).Scan(&target, &workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO attachment (issue_id, comment_id, url)
		VALUES (md5('issue-8')::uuid, md5('comment-7-1')::uuid, 'foreign-issue-on-comment-7-1')`); err != nil {
		t.Fatal(err)
	}
	wantURLs := []string{
		"comment-7-1", "comment-7-2", "comment-7-3", "comment-7-4", "comment-7-5",
		"foreign-issue-on-comment-7-1", "issue-7-1", "issue-7-2", "issue-7-3",
	}
	for _, issue := range []string{target, "00000000-0000-0000-0000-000000000000"} {
		got, legacy := issueURLs(attachmentQuery, issue), issueURLs(legacyAttachmentQuery, issue)
		if !slices.Equal(got, legacy) {
			t.Fatalf("attachment urls for %s = %v, legacy query returns %v", issue, got, legacy)
		}
	}
	if got := issueURLs(attachmentQuery, target); !slices.Equal(got, wantURLs) {
		t.Fatalf("attachment urls = %v, want %v", got, wantURLs)
	}

	versions := []string{
		"833_task_supplement_capability_issue_idx",
		"834_task_supplement_issue_idx",
		"835_issue_unread_issue_idx",
		"836_issue_child_event_child_idx",
		"837_issue_child_event_parent_idx",
		"1089_task_comment_delivery_workspace_issue_idx",
	}
	indexes := []string{
		"idx_task_supplement_capability_issue",
		"idx_task_supplement_issue",
		"idx_issue_unread_issue",
		"idx_issue_child_event_child",
		"idx_issue_child_event_parent",
		"idx_task_comment_delivery_workspace_issue",
	}
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply issue delete lookup index migrations: %v", err)
	}
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
	if _, err := pool.Exec(ctx, `ANALYZE issue, comment, attachment, task_comment_delivery, task_supplement_capability, task_supplement, issue_unread, issue_child_event`); err != nil {
		t.Fatal(err)
	}

	scanned := []string{"attachment", "task_comment_delivery", "task_supplement_capability", "task_supplement", "issue_unread", "issue_child_event"}
	assertPlan := func(name, plan string, wantIndexes []string) {
		t.Helper()
		for _, index := range wantIndexes {
			if !strings.Contains(plan, index) {
				t.Errorf("%s must use %s:\n%s", name, index, plan)
			}
		}
		for _, line := range strings.Split(plan, "\n") {
			_, scan, ok := strings.Cut(line, "Seq Scan on ")
			if fields := strings.Fields(scan); ok && slices.Contains(scanned, fields[0]) {
				t.Errorf("%s scans %s:\n%s", name, fields[0], plan)
			}
		}
	}
	bind := strings.NewReplacer("$1", "'"+target+"'::uuid", "$2", "'"+workspace+"'::uuid")
	attachmentIndexes := []string{"idx_attachment_issue", "idx_attachment_comment"}
	assertPlan("attachment lookup", explainPlan(t, ctx, pool, bind.Replace(attachmentQuery)), attachmentIndexes)
	assertPlan("generic attachment lookup", explainGeneric(t, ctx, pool, attachmentQuery), attachmentIndexes)
	assertPlan("issue delete", explainPlan(t, ctx, pool, bind.Replace(deleteQuery)), indexes)
	assertPlan("generic issue delete", explainGeneric(t, ctx, pool, deleteQuery), indexes)
	if t.Failed() {
		t.FailNow()
	}

	// The delete clears the issue's rows in both child-event roles and leaves
	// every other issue's rows alone.
	countRows := func() map[string][2]int {
		t.Helper()
		counts := map[string][2]int{}
		for table, predicate := range map[string]string{
			"task_supplement_capability": "issue_id = $1",
			"task_comment_delivery":      "issue_id = $1",
			"task_supplement":            "issue_id = $1",
			"issue_unread":               "issue_id = $1",
			"issue_child_event":          "parent_id = $1 OR child_id = $1",
		} {
			var own, total int
			if err := pool.QueryRow(ctx,
				`SELECT count(*) FILTER (WHERE `+predicate+`), count(*) FROM `+table, target,
			).Scan(&own, &total); err != nil {
				t.Fatal(err)
			}
			counts[table] = [2]int{own, total}
		}
		return counts
	}
	before := countRows()
	if _, err := pool.Exec(ctx, deleteQuery, target, workspace); err != nil {
		t.Fatalf("delete issue: %v", err)
	}
	for table, counts := range countRows() {
		own, total := before[table][0], before[table][1]
		if own == 0 {
			t.Fatalf("fixture has no %s rows for the deleted issue", table)
		}
		if counts[0] != 0 || counts[1] != total-own {
			t.Errorf("%s after delete: %d own of %d rows, want 0 of %d", table, counts[0], counts[1], total-own)
		}
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back issue delete lookup index migrations: %v", err)
	}
	for i, index := range indexes {
		assertIndexExists(t, pool, schema, index, false)
		assertMigrationVersionRecorded(t, ctx, pool, schema, versions[i], false)
	}

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply issue delete lookup index migrations: %v", err)
	}
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
}

// readNamedQuery returns one sqlc query's text without its comment lines,
// which may themselves contain semicolons.
func readNamedQuery(t *testing.T, file, header string) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", file))
	if err != nil {
		t.Fatal(err)
	}
	_, query, ok := strings.Cut(string(source), "-- name: "+header+"\n")
	if !ok {
		t.Fatalf("%s: query %q missing", file, header)
	}
	query, _, ok = strings.Cut(string(stripSQLLineComments([]byte(query))), ";")
	if !ok {
		t.Fatalf("%s: query %q terminator missing", file, header)
	}
	return query
}

// explainPlan explains a statement without running it, so a DELETE leaves
// the fixture intact.
func explainPlan(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) string {
	t.Helper()
	rows, err := pool.Query(ctx, "EXPLAIN (COSTS OFF) "+query)
	if err != nil {
		t.Fatalf("explain query: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}
