package main

import (
	"strings"
	"testing"
)

// MUL-12401: ListIssueUnread found the last comment of each unread run by
// walking the issue's comments. On copies of the real tables with every index
// the migrated schema has, it must look the run's comments up by
// source_task_id, with the values bound and as the generic plan a cached
// prepared statement reuses.
func TestListIssueUnreadFindsRunCommentsByIndex(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_issue_unread_comment_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, table := range []string{"issue", "issue_unread", "comment"} {
		if _, err := pool.Exec(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatalf("copy %s: %v", table, err)
		}
	}
	// 1,000 issues with 50 comments each. A run leaves two comments and a third
	// of the comments have no run. The user has 100 unread issues; every tenth
	// unread run left no comment.
	for _, stmt := range []string{
		`INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, created_at, source_task_id)
		 SELECT md5('issue-' || n % 1000)::uuid, md5('workspace')::uuid, 'agent', md5('agent')::uuid, repeat('x', 400),
		        now() - n * interval '1 minute',
		        CASE WHEN n / 1000 % 3 <> 0 THEN md5('run-' || n % 1000 || '-' || n / 3000)::uuid END
		 FROM generate_series(0, 49999) n`,
		`INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome, task_id)
		 SELECT md5('workspace')::uuid, md5('user-' || n / 100)::uuid, md5('issue-' || n)::uuid, 'completed',
		        CASE WHEN n % 10 = 0 THEN md5('silent-' || n)::uuid ELSE md5('run-' || n || '-0')::uuid END
		 FROM generate_series(0, 999) n`,
		`ANALYZE issue, issue_unread, comment`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("fixture: %v\n%s", err, stmt)
		}
	}

	query := readNamedQuery(t, "issue_unread.sql", "ListIssueUnread :many")
	params := strings.NewReplacer("sqlc.arg(workspace_id)", "$1", "sqlc.arg(user_id)", "$2",
		"sqlc.narg('hidden_project_ids')", "$3", "sqlc.narg(before_created_at)", "$4",
		"sqlc.narg(before_issue_id)", "$5", "sqlc.arg(page_limit)", "$6")
	bound := strings.NewReplacer("sqlc.arg(workspace_id)", "md5('workspace')::uuid", "sqlc.arg(user_id)", "md5('user-0')::uuid",
		"sqlc.narg('hidden_project_ids')", "NULL", "sqlc.narg(before_created_at)", "NULL",
		"sqlc.narg(before_issue_id)", "NULL", "sqlc.arg(page_limit)", "200")
	for _, plan := range []string{
		explainGeneric(t, ctx, pool, params.Replace(query)),
		explainPlan(t, ctx, pool, bound.Replace(query)),
	} {
		if !strings.Contains(plan, "Index Cond: (source_task_id = u.task_id)") {
			t.Errorf("ListIssueUnread does not look comments up by source_task_id:\n%s", plan)
		}
	}
}
