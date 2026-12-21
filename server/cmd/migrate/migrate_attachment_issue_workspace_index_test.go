package main

import (
	"context"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
)

// MUL-11539: ListAttachmentsByIssue filters on issue_id and workspace_id, and
// with one index per column the planner ANDs the two bitmaps, reading the
// workspace's whole range of idx_attachment_workspace_size on every issue
// detail read. Migration 868 adds an (issue_id, workspace_id) index and 869
// drops idx_attachment_issue, which the new key's leading column replaces.
// The test explains every attachment query that looks rows up by issue, with
// the values bound and as the generic plan a cached prepared statement reuses,
// and checks that once the old index is gone none of them reads the workspace
// index or the whole table, and the issue lookups go through the new index.
func TestAttachmentIssueWorkspaceIndexMigrationsAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_attachment_issue_ws_")
	pool := openTestPoolWithSearchPath(t, schema)

	// One busy workspace and 200 small ones, about 12 attachments per issue,
	// 30,000 rows in all so ANALYZE reads every row and the plans do not
	// depend on its sample. Rows land in time order across workspaces, so an
	// issue's rows are spread over the heap.
	for _, statement := range []string{
		`CREATE TABLE comment (id UUID PRIMARY KEY, issue_id UUID NOT NULL)`,
		`CREATE INDEX idx_comment_issue ON comment (issue_id)`,
		`CREATE TABLE member (workspace_id UUID NOT NULL, user_id UUID NOT NULL, role TEXT NOT NULL, PRIMARY KEY (workspace_id, user_id))`,
		`CREATE TABLE attachment (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			issue_id UUID,
			comment_id UUID,
			source_context_id UUID,
			doc_id UUID,
			uploader_type TEXT NOT NULL DEFAULT 'member',
			uploader_id UUID NOT NULL,
			url TEXT NOT NULL,
			size_bytes BIGINT NOT NULL DEFAULT 1000,
			created_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX idx_attachment_issue ON attachment (issue_id) WHERE issue_id IS NOT NULL`,
		`CREATE INDEX idx_attachment_comment ON attachment (comment_id) WHERE comment_id IS NOT NULL`,
		`CREATE INDEX idx_attachment_workspace_size ON attachment (workspace_id) INCLUDE (size_bytes)`,
		`CREATE INDEX idx_attachment_source_context ON attachment (source_context_id) WHERE source_context_id IS NOT NULL`,
		// Half of each issue's rows arrive through one of its 3 comments.
		`WITH ws AS (
			SELECT md5('ws-big')::uuid AS id, 6000 AS n
			UNION ALL SELECT md5('ws-' || w)::uuid, 120 FROM generate_series(1, 200) w
		 )
		 INSERT INTO attachment (workspace_id, issue_id, comment_id, uploader_id, url, created_at)
		 SELECT ws.id, md5(ws.id::text || '-issue-' || k % (ws.n / 12))::uuid,
		        CASE WHEN k % 2 = 0 THEN md5(ws.id::text || '-issue-' || k % (ws.n / 12) || '-comment-' || (k / 2) % 3)::uuid END,
		        md5(ws.id::text || '-user')::uuid, 'url-' || ws.id || '-' || k,
		        timestamptz '2026-01-01' + (hashint4(k) & 2147483647) * interval '1 millisecond'
		                                 + hashtext(ws.id::text) * interval '1 microsecond'
		 FROM ws, generate_series(1, ws.n) k
		 ORDER BY 6`,
		`INSERT INTO comment SELECT DISTINCT comment_id, issue_id FROM attachment WHERE comment_id IS NOT NULL`,
		`INSERT INTO member SELECT DISTINCT workspace_id, uploader_id, 'member' FROM attachment`,
		`VACUUM ANALYZE attachment`,
		`VACUUM ANALYZE comment`,
		`VACUUM ANALYZE member`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	// A small workspace's issue: the case the planner bitmap-ANDs even with
	// the values bound.
	var issue, workspace, comment, attachment string
	if err := pool.QueryRow(ctx, `
		SELECT a.issue_id::text, a.workspace_id::text, a.comment_id::text, a.id::text
		FROM attachment a
		WHERE a.workspace_id = md5('ws-7')::uuid AND a.comment_id IS NOT NULL
		ORDER BY a.id LIMIT 1`,
	).Scan(&issue, &workspace, &comment, &attachment); err != nil {
		t.Fatal(err)
	}

	type planCase struct {
		name    string
		query   string
		bind    []string // values for $1..$n in the bound plan
		wantUse string   // index the plan must use; empty accepts any lookup
	}
	uuidLit := func(id string) string { return "'" + id + "'::uuid" }
	uuidArray := func(id string) string { return "'{" + id + "}'::uuid[]" }
	cases := []planCase{
		{
			name:    "ListAttachmentsByIssue",
			query:   readNamedQuery(t, "attachment.sql", "ListAttachmentsByIssue :many"),
			bind:    []string{uuidLit(issue), uuidLit(workspace)},
			wantUse: "idx_attachment_issue_workspace",
		},
		{
			name: "ListSourceContextIssueAttachments",
			query: strings.NewReplacer("sqlc.arg(workspace_id)", "$1", "sqlc.arg(issue_id)", "$2").
				Replace(readNamedQuery(t, "attachment.sql", "ListSourceContextIssueAttachments :many")),
			bind:    []string{uuidLit(workspace), uuidLit(issue)},
			wantUse: "idx_attachment_issue_workspace",
		},
		{
			name: "ListSourceContextCommentAttachments",
			query: strings.NewReplacer("sqlc.arg(workspace_id)", "$1", "sqlc.arg(issue_id)", "$2", "sqlc.arg(comment_ids)", "$3").
				Replace(readNamedQuery(t, "attachment.sql", "ListSourceContextCommentAttachments :many")),
			bind: []string{uuidLit(workspace), uuidLit(issue), uuidArray(comment)},
		},
		{
			name:    "ListAttachmentURLsByIssueOrComments",
			query:   readNamedQuery(t, "attachment.sql", "ListAttachmentURLsByIssueOrComments :many"),
			bind:    []string{uuidLit(issue)},
			wantUse: "idx_attachment_issue_workspace",
		},
		{
			name: "ReplaceCommentAttachments",
			query: strings.ReplaceAll(readNamedQuery(t, "attachment.sql", "ReplaceCommentAttachments :execrows"),
				"sqlc.arg(attachment_ids)", "$3"),
			bind:    []string{uuidLit(comment), uuidLit(issue), uuidArray(attachment)},
			wantUse: "idx_attachment_issue_workspace",
		},
		{
			name: "LockAttachmentsForCommentLink",
			query: strings.NewReplacer("sqlc.arg(workspace_id)", "$1", "sqlc.arg(issue_id)", "$2", "sqlc.arg(attachment_ids)", "$3").
				Replace(readNamedQuery(t, "attachment.sql", "LockAttachmentsForCommentLink :many")),
			bind: []string{uuidLit(workspace), uuidLit(issue), uuidArray(attachment)},
		},
		{
			// The lookup attachment.issue_id's ON DELETE CASCADE runs for
			// every deleted issue.
			name:    "issue delete cascade",
			query:   `DELETE FROM ONLY attachment WHERE $1 OPERATOR(pg_catalog.=) issue_id`,
			bind:    []string{uuidLit(issue)},
			wantUse: "idx_attachment_issue_workspace",
		},
	}
	bound := func(c planCase) string {
		pairs := make([]string, 0, 2*len(c.bind))
		// Highest placeholder first, so $1 does not rewrite $10.
		for i := len(c.bind) - 1; i >= 0; i-- {
			pairs = append(pairs, "$"+strconv.Itoa(i+1), c.bind[i])
		}
		return strings.NewReplacer(pairs...).Replace(c.query)
	}

	// The fixture reproduces the production plan: before the migrations the
	// issue read bitmap-ANDs the workspace index, bound and generic.
	for _, plan := range []string{
		explainPlan(t, ctx, pool, bound(cases[0])),
		explainGeneric(t, ctx, pool, cases[0].query),
	} {
		if !strings.Contains(plan, "BitmapAnd") || !strings.Contains(plan, "idx_attachment_workspace_size") {
			t.Fatalf("fixture no longer reproduces the workspace bitmap AND:\n%s", plan)
		}
	}

	versions := []string{"868_attachment_issue_workspace_idx", "869_drop_attachment_issue_index"}
	const newIndex, oldIndex = "idx_attachment_issue_workspace", "idx_attachment_issue"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply attachment issue index migrations: %v", err)
	}
	assertIndexValidity(t, pool, schema, newIndex, true)
	assertIndexExists(t, pool, schema, oldIndex, false)
	if _, err := pool.Exec(ctx, `ANALYZE attachment`); err != nil {
		t.Fatal(err)
	}

	for _, c := range cases {
		for kind, plan := range map[string]string{
			"bound":   explainPlan(t, ctx, pool, bound(c)),
			"generic": explainGeneric(t, ctx, pool, c.query),
		} {
			if c.wantUse != "" && !strings.Contains(plan, c.wantUse) {
				t.Errorf("%s (%s) must use %s:\n%s", c.name, kind, c.wantUse, plan)
			}
			for _, banned := range []string{"idx_attachment_workspace_size", "Seq Scan on attachment"} {
				if strings.Contains(plan, banned) {
					t.Errorf("%s (%s) must not use %s:\n%s", c.name, kind, banned, plan)
				}
			}
		}
	}
	// The issue read is one index scan matching both columns.
	for _, plan := range []string{
		explainPlan(t, ctx, pool, bound(cases[0])),
		explainGeneric(t, ctx, pool, cases[0].query),
	} {
		if !strings.Contains(plan, "Index Scan using "+newIndex) || strings.Contains(plan, "BitmapAnd") ||
			!strings.Contains(plan, "AND (workspace_id = ") {
			t.Errorf("ListAttachmentsByIssue must be one index scan on issue and workspace:\n%s", plan)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back attachment issue index migrations: %v", err)
	}
	assertIndexValidity(t, pool, schema, oldIndex, true)
	assertIndexExists(t, pool, schema, newIndex, false)
	for _, version := range versions {
		assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
	}

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply attachment issue index migrations: %v", err)
	}
	assertIndexValidity(t, pool, schema, newIndex, true)
	assertIndexExists(t, pool, schema, oldIndex, false)
}
