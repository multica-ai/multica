package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// MUL-12786: a project's page in manual order read and sorted the whole
// project. It must come off an index already in order, as the generic plan a
// cached prepared statement reuses. A page that also filters by status must
// keep looking that status up instead of walking the project.
func TestListIssuesReadsProjectPageInIndexOrder(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	projectID := dbfx.Project(t, "Project page plan")
	pageSQL := func(t *testing.T, filter string) string {
		t.Helper()
		recorder := &statementRecordingReplica{Pool: testPool}
		h := *testHandler
		h.DB = recorder
		testutil.Call(t, h.ListIssues, newRequest(http.MethodGet, "/api/issues?project_id="+projectID+filter, nil)).Want(http.StatusOK)
		ran := recorder.ran()
		i := slices.IndexFunc(ran, func(sql string) bool { return strings.HasPrefix(sql, "SELECT i.id,") })
		if i < 0 {
			t.Fatalf("no page query among %q", ran)
		}
		return ran[i]
	}

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	// The temp copy shadows the shared table, so the plan depends only on these
	// rows and on the migrated indexes: 20 workspaces of 5 projects.
	for _, statement := range []string{
		`CREATE TEMP TABLE issue (LIKE public.issue INCLUDING ALL) ON COMMIT DROP`,
		`INSERT INTO issue (workspace_id, project_id, title, status, creator_type, creator_id, number, position)
		 SELECT md5('ws-' || n % 20)::uuid, md5('project-' || n % 100)::uuid, 'Issue ' || n,
		        (ARRAY['todo', 'done', 'blocked', 'backlog'])[1 + n / 100 % 4], 'member', md5('user')::uuid, n, n * 7919 % 10007
		 FROM generate_series(1, 10000) n`,
		`ANALYZE issue`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	for _, tc := range []struct {
		name, filter, indexCond string
		sorts                   bool
	}{
		{name: "project only", indexCond: "uuid_send(project_id)"},
		{name: "project and status", filter: "&statuses=blocked", indexCond: "(status = ANY", sorts: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Send the placeholders verbatim; pgx.Query would try to bind them.
			results, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+pageSQL(t, tc.filter)).ReadAll()
			if err != nil {
				t.Fatalf("explain: %v", err)
			}
			var plan strings.Builder
			indexed := false
			for _, row := range results[0].Rows {
				line := string(row[0])
				indexed = indexed || strings.Contains(line, "Index Cond: ") && strings.Contains(line, tc.indexCond)
				plan.WriteString(line + "\n")
			}
			if sorts := strings.Contains(plan.String(), "Sort Key"); !indexed || sorts != tc.sorts {
				t.Errorf("indexed on %s = %v, sorts = %v, want %v:\n%s", tc.indexCond, indexed, sorts, tc.sorts, &plan)
			}
		})
	}
}

// The project page finds workspace and project through one combined key, which
// has to keep both limits: the caller's workspace and the projects hidden from
// the caller.
func TestListIssuesProjectPageStaysInScope(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	private := newPrivateProjectFixture(t)
	slug := fmt.Sprintf("project-page-%d", time.Now().UnixNano())
	otherWorkspace := dbfx.Workspace(t, "Project page", slug)
	foreign := dbfx.Project(t, "Foreign project", testutil.Cols{"workspace_id": otherWorkspace})
	dbfx.Issue(t, "Foreign issue", testutil.Cols{"workspace_id": otherWorkspace, "project_id": foreign, "number": 1})
	// Gives the outsider a hidden project to filter next to a readable one.
	open := dbfx.Project(t, "Open project")
	openIssue := dbfx.Issue(t, "Open issue", testutil.Cols{"project_id": open})

	for _, tc := range []struct {
		name, userID, projectID string
		want                    []string
	}{
		{"own private project", private.insider, private.projectID, []string{private.secretIssue}},
		{"project hidden from the caller", private.outsider, private.projectID, nil},
		{"open project while another is hidden", private.outsider, open, []string{openIssue}},
		{"project of another workspace", testUserID, foreign, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var page struct {
				Issues []IssueResponse `json:"issues"`
				Total  int             `json:"total"`
			}
			req := asUser(newRequest(http.MethodGet, "/api/issues?project_id="+tc.projectID, nil), tc.userID)
			testutil.Call(t, testHandler.ListIssues, req).Want(http.StatusOK).JSON(&page)
			var got []string
			for _, issue := range page.Issues {
				got = append(got, issue.ID)
			}
			if !slices.Equal(got, tc.want) || page.Total != len(tc.want) {
				t.Errorf("issues = %v of total %d, want %v", got, page.Total, tc.want)
			}
		})
	}
}
