package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// MUL-12502: with a project or open-only filter, comment_matches looked up
// comments issue by issue, and every lookup scanned the workspace's whole
// idx_comment_workspace range again. The rows are the same either way, so this
// asserts on the real plan. Scratch tables keep the statistics that lead to
// that plan independent of what other tests leave in the shared ones.
func TestBuildSearchQuery_FilteredCommentsScannedOnce(t *testing.T) {
	if testPool == nil {
		t.Skip("requires DB")
	}
	ctx := t.Context()
	schema := fmt.Sprintf("search_comment_scan_%d", time.Now().UnixNano())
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

	// 40 background workspaces of 50 issues with 10 comments each, then the
	// "main" workspace: 100 issues with 20 comments in project "target" and one
	// issue in "secret". Every tenth target issue is done. Issues 1 (open) and
	// 10 (done) of target, and the secret issue, match through a comment.
	//
	// The issue statistics deliberately predate the main workspace. The planner
	// then expects about one matching issue, so it does not charge for repeating
	// the workspace index scan with every issue's comment lookup.
	const insertIssues = `INSERT INTO issue (id, workspace_id, project_id, number, title, status, priority, creator_type, creator_id)
		SELECT md5(ws || project || n)::uuid, md5(ws)::uuid, md5(project)::uuid, n + base, 'Issue ' || n,
		       CASE WHEN n % 10 = 0 THEN 'done' ELSE 'todo' END, 'none', 'member', md5('user')::uuid `
	const insertComments = `INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content)
		SELECT i.id, i.workspace_id, 'member', md5('user')::uuid,
		       CASE WHEN k = 1 AND i.workspace_id = md5('main')::uuid AND i.number IN (1, 10, 1001) THEN 'needle ' ELSE '' END || repeat('filler ', 30)
		FROM issue i, generate_series(1, CASE WHEN i.workspace_id = md5('main')::uuid THEN 20 ELSE 10 END) k
		ORDER BY md5(i.id::text || k)`
	for _, statement := range []string{
		`CREATE TABLE issue (LIKE public.issue INCLUDING DEFAULTS) WITH (autovacuum_enabled = false)`,
		`CREATE TABLE comment (LIKE public.comment INCLUDING DEFAULTS) WITH (autovacuum_enabled = false)`,
		`CREATE TABLE issue_status (LIKE public.issue_status INCLUDING DEFAULTS)`,
		`CREATE UNIQUE INDEX issue_pkey ON issue (id)`,
		`CREATE INDEX idx_issue_project_status ON issue (project_id, workspace_id, status)`,
		`CREATE INDEX idx_issue_workspace_id_keyset ON issue (workspace_id, id)`,
		`CREATE UNIQUE INDEX comment_pkey ON comment (id)`,
		`CREATE INDEX comment_issue_resolved_at_idx ON comment (issue_id, resolved_at)`,
		`CREATE INDEX idx_comment_workspace ON comment (workspace_id)`,
		insertIssues + `FROM (SELECT 'ws' || w AS ws, 'project' || w AS project, 0 AS base FROM generate_series(1, 40) w) s, generate_series(1, 50) n`,
		`ANALYZE issue`,
		insertIssues + `FROM (VALUES ('main', 'target', 0, 100), ('main', 'secret', 1000, 1)) s(ws, project, base, size), generate_series(1, size) n`,
		insertComments,
		`ANALYZE comment, issue_status`,
	} {
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}
	id := func(name string) (u pgtype.UUID) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT md5($1)::uuid`, name).Scan(&u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	open, done, secret := uuidToString(id("maintarget1")), uuidToString(id("maintarget10")), uuidToString(id("mainsecret1"))

	for _, tc := range []struct {
		name          string
		project       pgtype.UUID
		includeClosed bool
		hidden        []pgtype.UUID
		want          []string
	}{
		{name: "project", project: id("target"), includeClosed: true, want: []string{open, done}},
		{name: "project and open only", project: id("target"), want: []string{open}},
		{name: "open only", want: []string{open, secret}},
		{name: "open only with a hidden project", hidden: []pgtype.UUID{id("secret")}, want: []string{open}},
		{name: "project and open only with a hidden project", project: id("target"), hidden: []pgtype.UUID{id("secret")}, want: []string{open}},
		{name: "hidden project", project: id("secret"), hidden: []pgtype.UUID{id("secret")}},
		{name: "project without issues", project: id("empty")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var terminal []string
			if !tc.includeClosed {
				terminal = []string{"done", "cancelled"}
			}
			query, args := buildSearchQuery("needle", []string{"needle"}, 0, false, tc.includeClosed, terminal, tc.project, tc.hidden...)
			args[3], args[len(args)-2], args[len(args)-1] = id("main"), 20, 0

			rows, err := conn.Query(ctx, "SELECT id::text FROM ("+query+") found", args...)
			if err != nil {
				t.Fatal(err)
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Errorf("found issues %v, want %v", got, tc.want)
			}

			var raw []byte
			if err := conn.QueryRow(ctx, "EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var plan []struct {
				Plan searchPlanNode `json:"Plan"`
			}
			if err := json.Unmarshal(raw, &plan); err != nil {
				t.Fatal(err)
			}
			cte := plan[0].Plan.find(func(n *searchPlanNode) bool { return n.SubplanName == "CTE comment_matches" })
			if cte == nil {
				t.Fatalf("plan has no comment_matches CTE:\n%s", raw)
			}
			if repeated := cte.find(func(n *searchPlanNode) bool {
				return (n.RelationName == "comment" || n.IndexName == "idx_comment_workspace") && n.ActualLoops > 1
			}); repeated != nil {
				t.Errorf("%s on comment ran %v times, want at most once:\n%s", repeated.NodeType, repeated.ActualLoops, raw)
			}
		})
	}
}
