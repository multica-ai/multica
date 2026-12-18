package handler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type blockerListQuery struct {
	db.DBTX
	sql string
}

func (d *blockerListQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.sql = sql
	return d.DBTX.Query(ctx, sql, args...)
}

// The ListIssueBlockers text before MUL-11540, kept to show the fixture
// reproduces the plan it chose and that the rewrite returns the same rows.
const legacyListIssueBlockers = `SELECT b.issue_id,i.id,i.number,i.title,i.status,i.project_id,COALESCE(p.visibility='private',false)::boolean AS private,b.via,
 (i.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed'))) AS closed
FROM effective_issue_blocker b JOIN issue i ON i.id=b.blocker_issue_id AND i.workspace_id=b.workspace_id
LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=i.workspace_id
WHERE b.workspace_id = $1 AND b.issue_id=ANY($2::uuid[])
ORDER BY b.issue_id,b.via,i.number`

// MUL-11540: ListIssueBlockers runs as a cached statement, which switches to a
// generic plan. Matched against the id array, that plan found the stage
// branch's issues by scanning the workspace's idx_issue_workspace_position
// range, so even a single issue read a whole workspace's worth of index pages.
// The fixture copies the tables the view reads into a scratch schema, with
// workspace sizes whose statistics lead the old query to that plan. A single
// issue reads through ListIssueBlockersForIssue, which must also reach a
// generic plan under the default plan_cache_mode, or every call plans again.
func TestListIssueBlockersGenericPlanLooksUpEachIssue(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	var view string
	if err := testPool.QueryRow(ctx, `SELECT pg_get_viewdef('public.effective_issue_blocker'::regclass)`).Scan(&view); err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("issue_blocker_plan_%d", time.Now().UnixNano())
	if _, err := testPool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	config := testPool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })

	// 20 workspaces of 100 issues. In each, issues 11-13, 21-23, … are stages
	// 1-3 under issue 10, 20, …; every 25th issue from 7 waits on the two
	// before it; stage 3 of every other group also has a manual edge to stage
	// 1, which the view reports as the stage relation. Every fourth issue is in
	// the workspace's private project, and every fifth is in a custom status
	// whose category is done.
	for _, statement := range []string{
		`CREATE TABLE issue (id UUID PRIMARY KEY, workspace_id UUID NOT NULL, number INT NOT NULL, title TEXT NOT NULL,
			status TEXT NOT NULL, project_id UUID, parent_issue_id UUID, stage INT,
			position DOUBLE PRECISION NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE INDEX idx_issue_workspace_id_keyset ON issue (workspace_id, id)`,
		`CREATE INDEX idx_issue_workspace_parent ON issue (workspace_id, parent_issue_id)`,
		`CREATE INDEX idx_issue_workspace_position ON issue (workspace_id, position, created_at DESC, id DESC)`,
		`CREATE TABLE issue_blocker (workspace_id UUID NOT NULL, issue_id UUID NOT NULL, blocker_issue_id UUID NOT NULL)`,
		`CREATE UNIQUE INDEX issue_blocker_unique ON issue_blocker (workspace_id, issue_id, blocker_issue_id)`,
		`CREATE TABLE issue_status (workspace_id UUID NOT NULL, key TEXT NOT NULL, category TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX idx_issue_status_workspace_key ON issue_status (workspace_id, key)`,
		`CREATE TABLE project (id UUID PRIMARY KEY, workspace_id UUID NOT NULL, visibility TEXT NOT NULL)`,
		`INSERT INTO issue (id, workspace_id, number, title, status, project_id, parent_issue_id, stage, position)
		 SELECT md5('issue-' || w || '-' || n)::uuid, md5('ws-' || w)::uuid, n, 'Issue ' || n,
		        CASE n % 5 WHEN 0 THEN 'shipped' WHEN 1 THEN 'done' ELSE 'todo' END,
		        CASE WHEN n % 4 = 0 THEN md5('project-' || w)::uuid END,
		        CASE WHEN n > 10 AND n % 10 BETWEEN 1 AND 3 THEN md5('issue-' || w || '-' || (n - n % 10))::uuid END,
		        CASE WHEN n > 10 AND n % 10 BETWEEN 1 AND 3 THEN n % 10 END,
		        (n * 7919) % 1000
		 FROM generate_series(1, 20) w, generate_series(1, 100) n`,
		`INSERT INTO issue_blocker
		 SELECT md5('ws-' || w)::uuid, md5('issue-' || w || '-' || n)::uuid, md5('issue-' || w || '-' || (n - d))::uuid
		 FROM generate_series(1, 20) w, generate_series(1, 100) n, generate_series(1, 2) d WHERE n % 25 = 7`,
		`INSERT INTO issue_blocker
		 SELECT md5('ws-' || w)::uuid, md5('issue-' || w || '-' || n)::uuid, md5('issue-' || w || '-' || (n - 2))::uuid
		 FROM generate_series(1, 20) w, generate_series(13, 100, 20) n`,
		`INSERT INTO issue_status SELECT md5('ws-' || w)::uuid, 'shipped', 'done' FROM generate_series(1, 20) w`,
		`INSERT INTO project SELECT md5('project-' || w)::uuid, md5('ws-' || w)::uuid, 'private' FROM generate_series(1, 20) w`,
		`CREATE VIEW effective_issue_blocker AS ` + view,
		`ANALYZE issue, issue_blocker, issue_status, project`,
	} {
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	explainGeneric := func(sql string) string {
		t.Helper()
		// Send placeholders verbatim; pgx.Query would try to bind them.
		results, err := conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+sql).ReadAll()
		if err != nil {
			t.Fatalf("explain generic plan: %v", err)
		}
		var lines []string
		for _, row := range results[0].Rows {
			lines = append(lines, string(row[0]))
		}
		return strings.Join(lines, "\n")
	}
	if plan := explainGeneric(legacyListIssueBlockers); !strings.Contains(plan, "idx_issue_workspace_position") {
		t.Fatalf("fixture no longer leads the old query to the workspace scan:\n%s", plan)
	}

	issue := func(w, n int) pgtype.UUID {
		t.Helper()
		var id pgtype.UUID
		if err := conn.QueryRow(ctx, `SELECT md5($1)::uuid`, fmt.Sprintf("issue-%d-%d", w, n)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	var ws pgtype.UUID
	if err := conn.QueryRow(ctx, `SELECT md5('ws-3')::uuid`).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	legacy := func(ids []pgtype.UUID) []db.ListIssueBlockersRow {
		t.Helper()
		rows, err := conn.Query(ctx, legacyListIssueBlockers, ws, ids)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[db.ListIssueBlockersRow])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	capture := &blockerListQuery{DBTX: conn}
	q := db.New(capture)
	page := make([]pgtype.UUID, 0, 100)
	for n := 1; n <= 100; n++ {
		page = append(page, issue(3, n))
	}
	single := map[string]pgtype.UUID{
		"stage 3 with a manual edge to stage 1": issue(3, 33),
		"manual blockers":                       issue(3, 57),
		"no blockers":                           issue(3, 45),
	}
	for name, id := range single {
		rows, err := q.ListIssueBlockersForIssue(ctx, db.ListIssueBlockersForIssueParams{WorkspaceID: ws, IssueID: id})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := make([]db.ListIssueBlockersRow, len(rows))
		for i, row := range rows {
			got[i] = db.ListIssueBlockersRow(row)
		}
		if want := legacy([]pgtype.UUID{id}); !slices.Equal(got, want) {
			t.Errorf("one issue, %s: got %+v, old query returns %+v", name, got, want)
		}
	}
	scalarSQL := capture.sql
	for name, ids := range map[string][]pgtype.UUID{
		"stage 3 with a manual edge to stage 1": {single["stage 3 with a manual edge to stage 1"]},
		"manual blockers":                       {single["manual blockers"]},
		"no blockers":                           {single["no blockers"]},
		"repeated, foreign and unknown ids": {
			issue(3, 57), issue(3, 22), issue(3, 57), issue(4, 22), issue(4, 57),
			{Bytes: [16]byte{1}, Valid: true}, issue(3, 13),
		},
		"whole workspace": page,
	} {
		got, err := q.ListIssueBlockers(ctx, db.ListIssueBlockersParams{WorkspaceID: ws, IssueIds: ids})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := legacy(ids)
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %+v, old query returns %+v", name, got, want)
		}
		if len(want) == 0 && name != "no blockers" {
			t.Errorf("%s: fixture yields no blockers", name)
		}
	}

	// The fixture's other tables are small enough that scanning them is the
	// planner's honest choice; only reads of issue have to be by key.
	for name, sql := range map[string]string{"ids": capture.sql, "one issue": scalarSQL} {
		plan := explainGeneric(sql)
		if strings.Contains(plan, "idx_issue_workspace_position") || strings.Contains(plan, "Seq Scan on issue ") {
			t.Errorf("%s: generic plan scans a workspace instead of looking up each issue:\n%s", name, plan)
		}
	}

	// Under the default plan_cache_mode, the statement for one issue switches
	// to its generic plan after five custom ones. A new connection starts with
	// an empty statement cache, so the counters belong to these calls only.
	fresh, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close(context.Background())
	var mode string
	if err := fresh.QueryRow(ctx, `SHOW plan_cache_mode`).Scan(&mode); err != nil || mode != "auto" {
		t.Fatalf("plan_cache_mode = %q, err=%v; want auto", mode, err)
	}
	const calls = 8
	for range calls {
		if _, err := db.New(fresh).ListIssueBlockersForIssue(ctx, db.ListIssueBlockersForIssueParams{WorkspaceID: ws, IssueID: single["stage 3 with a manual edge to stage 1"]}); err != nil {
			t.Fatal(err)
		}
	}
	var genericPlans, customPlans int64
	if err := fresh.QueryRow(ctx, `SELECT generic_plans, custom_plans FROM pg_prepared_statements
		WHERE statement LIKE '-- name: ListIssueBlockersForIssue %'`).Scan(&genericPlans, &customPlans); err != nil {
		t.Fatalf("read plan counters: %v", err)
	}
	if genericPlans != calls-5 {
		t.Errorf("plans for one issue: generic=%d custom=%d, want generic=%d", genericPlans, customPlans, calls-5)
	}
}
