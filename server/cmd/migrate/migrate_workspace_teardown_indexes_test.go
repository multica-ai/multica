package main

import (
	"context"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

// MUL-11574: workspace teardown deleted activity, feedback and invitations by
// workspace_id, which none of those tables indexes, so each statement read its
// whole table. Activity on an issue is now deleted one page of issues at a time
// through idx_activity_log_issue_keyset (DeleteWorkspaceIssueFeedBatch).
// Activity without an issue goes through idx_activity_log_unlinked_workspace
// (migration 963, TestLocalOpenPRAndUnlinkedActivityIndexMigrations), which
// these fixture tables do not have. Feedback and invitations have no owner but
// the workspace, so migrations 904 and 905 index them by it. The test explains the statements teardown runs, as
// the generic plan a cached prepared statement reuses and with the values
// bound, for an ordinary workspace and a large one, checks that between them
// they delete exactly the activity the old statement did, and rolls the
// migrations back and forward.
func TestWorkspaceTeardownIndexMigrationsAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_workspace_teardown_")
	pool := openTestPoolWithSearchPath(t, schema)

	// The three tables with the indexes they have before 904. 300 workspaces
	// hold 20 issues with 8 activity rows each, 2 activity rows without an
	// issue, 12 feedback rows and 10 invitations; one large workspace holds
	// 1,500 issues, 200 rows without an issue, 400 feedback rows and 600
	// invitations. A third of the feedback has no workspace.
	for _, statement := range []string{
		`CREATE TABLE activity_log (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			issue_id UUID,
			action TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX idx_activity_log_issue_keyset ON activity_log (issue_id, created_at DESC, id DESC)`,
		`CREATE INDEX idx_activity_log_status_changed ON activity_log (issue_id, created_at) WHERE action = 'status_changed'`,
		`CREATE TABLE feedback (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID NOT NULL,
			workspace_id UUID,
			message TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX idx_feedback_user_created ON feedback (user_id, created_at DESC)`,
		`CREATE TABLE workspace_invitation (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			invitee_email TEXT NOT NULL,
			invitee_user_id UUID,
			status TEXT NOT NULL DEFAULT 'pending'
		)`,
		`CREATE UNIQUE INDEX idx_invitation_unique_pending ON workspace_invitation (workspace_id, invitee_email) WHERE status = 'pending'`,
		`CREATE INDEX idx_invitation_invitee_email ON workspace_invitation (invitee_email) WHERE status = 'pending'`,
		`CREATE INDEX idx_invitation_invitee_user ON workspace_invitation (invitee_user_id) WHERE status = 'pending'`,
		`INSERT INTO activity_log (workspace_id, issue_id, action)
		 SELECT md5('ws-' || w)::uuid, md5('issue-' || w || '-' || i)::uuid,
		        CASE WHEN n % 4 = 0 THEN 'status_changed' ELSE 'commented' END
		 FROM generate_series(1, 300) w, generate_series(1, 20) i, generate_series(1, 8) n`,
		`INSERT INTO activity_log (workspace_id, issue_id, action)
		 SELECT md5('ws-large')::uuid, md5('issue-large-' || i)::uuid, 'commented'
		 FROM generate_series(1, 1500) i, generate_series(1, 2) n`,
		`INSERT INTO activity_log (workspace_id, action)
		 SELECT md5('ws-' || w)::uuid, 'agent_env_revealed' FROM generate_series(1, 300) w, generate_series(1, 2) n`,
		`INSERT INTO activity_log (workspace_id, action)
		 SELECT md5('ws-large')::uuid, 'agent_env_updated' FROM generate_series(1, 200) n`,
		`INSERT INTO feedback (user_id, workspace_id, message)
		 SELECT md5('user-' || n)::uuid, CASE WHEN n % 3 <> 0 THEN md5('ws-' || (n % 300 + 1))::uuid END, 'feedback'
		 FROM generate_series(1, 5400) n`,
		`INSERT INTO feedback (user_id, workspace_id, message)
		 SELECT md5('user-' || n)::uuid, md5('ws-large')::uuid, 'feedback' FROM generate_series(1, 400) n`,
		`INSERT INTO workspace_invitation (workspace_id, invitee_email, status)
		 SELECT md5('ws-' || w)::uuid, 'invitee-' || w || '-' || n || '@example.com',
		        (ARRAY['pending', 'accepted', 'declined', 'expired'])[n % 4 + 1]
		 FROM generate_series(1, 300) w, generate_series(1, 10) n`,
		`INSERT INTO workspace_invitation (workspace_id, invitee_email, status)
		 SELECT md5('ws-large')::uuid, 'invitee-large-' || n || '@example.com',
		        (ARRAY['pending', 'accepted', 'declined', 'expired'])[n % 4 + 1]
		 FROM generate_series(1, 600) n`,
		`VACUUM ANALYZE activity_log, feedback, workspace_invitation`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	issueArm := strings.NewReplacer("@issue_ids", "$1", "@workspace_id", "$2").Replace(
		cteBody(t, readNamedQuery(t, "workspace_delete.sql", "DeleteWorkspaceIssueFeedBatch :exec"), "deleted_activity"))
	leafData := readNamedQuery(t, "workspace_delete.sql", "DeleteWorkspaceLeafData :exec")
	administration := readNamedQuery(t, "workspace_delete.sql", "DeleteWorkspaceAdministration :exec")
	unlinkedArm := cteBody(t, leafData, "deleted_unlinked_activity")
	feedbackArm := cteBody(t, administration, "detached_feedback")
	invitationArm := regexp.MustCompile(`(?s)DELETE FROM workspace_invitation\s+WHERE.*`).FindString(administration)
	if invitationArm == "" {
		t.Fatal("DeleteWorkspaceAdministration no longer ends with the invitation DELETE")
	}

	const ordinary, large = "md5('ws-7')::uuid", "md5('ws-large')::uuid"
	largePage := "ARRAY(SELECT md5('issue-large-' || i)::uuid FROM generate_series(1, 500) i)"
	ordinaryIssues := "ARRAY(SELECT md5('issue-7-' || i)::uuid FROM generate_series(1, 20) i)"
	bindWorkspace := func(query, workspace string) string { return strings.ReplaceAll(query, "$1", workspace) }

	// Before 904 and 905 nothing but a full read finds a workspace's feedback
	// or invitations.
	for name, query := range map[string]string{"feedback": feedbackArm, "invitations": invitationArm} {
		if plan := explainPlan(t, ctx, pool, bindWorkspace(query, large)); !strings.Contains(plan, "Seq Scan") {
			t.Fatalf("fixture no longer reproduces the full read for %s:\n%s", name, plan)
		}
	}

	// Activity: all pages of the large workspace's issues plus the unlinked
	// arm delete exactly what DELETE ... WHERE workspace_id did, and nothing of
	// another workspace.
	func() {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var want, total int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE workspace_id = `+large+`), count(*) FROM activity_log`).Scan(&want, &total); err != nil {
			t.Fatal(err)
		}
		allIssues := "ARRAY(SELECT md5('issue-large-' || i)::uuid FROM generate_series(1, 1500) i)"
		for _, statement := range []string{
			strings.NewReplacer("$1", allIssues, "$2", large).Replace(issueArm),
			bindWorkspace(unlinkedArm, large),
		} {
			if _, err := tx.Exec(ctx, statement); err != nil {
				t.Fatalf("delete activity: %v\n%s", err, statement)
			}
		}
		var left, after int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE workspace_id = `+large+`), count(*) FROM activity_log`).Scan(&left, &after); err != nil {
			t.Fatal(err)
		}
		if left != 0 || total-after != want || want != 3200 {
			t.Fatalf("deleted %d of the workspace's %d activity rows and %d rows in all", want-left, want, total-after)
		}
	}()

	versions := []string{"904_feedback_workspace_idx", "905_workspace_invitation_workspace_idx"}
	newIndexes := []string{"idx_feedback_workspace", "idx_workspace_invitation_workspace"}
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply workspace teardown index migrations: %v", err)
	}
	for _, index := range newIndexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
	if _, err := pool.Exec(ctx, `ANALYZE activity_log, feedback, workspace_invitation`); err != nil {
		t.Fatal(err)
	}

	assertPlan := func(name, plan, table, index string) {
		t.Helper()
		if strings.Contains(plan, "Seq Scan on "+table) {
			t.Errorf("%s reads all of %s:\n%s", name, table, plan)
		}
		if !strings.Contains(plan, " "+index+" ") && !strings.Contains(plan, " "+index+"\n") && !strings.HasSuffix(plan, " "+index) {
			t.Errorf("%s must use %s:\n%s", name, index, plan)
		}
	}
	for _, arm := range []struct{ name, query, table, index string }{
		{"feedback", feedbackArm, "feedback", "idx_feedback_workspace"},
		{"invitations", invitationArm, "workspace_invitation", "idx_workspace_invitation_workspace"},
	} {
		assertPlan(arm.name+", generic", explainGeneric(t, ctx, pool, arm.query), arm.table, arm.index)
		assertPlan(arm.name+", ordinary workspace", explainPlan(t, ctx, pool, bindWorkspace(arm.query, ordinary)), arm.table, arm.index)
		assertPlan(arm.name+", large workspace", explainPlan(t, ctx, pool, bindWorkspace(arm.query, large)), arm.table, arm.index)
	}
	assertPlan("issue activity, generic", explainGeneric(t, ctx, pool, issueArm), "activity_log", "idx_activity_log_issue_keyset")
	assertPlan("issue activity, ordinary workspace",
		explainPlan(t, ctx, pool, strings.NewReplacer("$1", ordinaryIssues, "$2", ordinary).Replace(issueArm)),
		"activity_log", "idx_activity_log_issue_keyset")
	assertPlan("issue activity, page of the large workspace",
		explainPlan(t, ctx, pool, strings.NewReplacer("$1", largePage, "$2", large).Replace(issueArm)),
		"activity_log", "idx_activity_log_issue_keyset")
	if t.Failed() {
		t.FailNow()
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back workspace teardown index migrations: %v", err)
	}
	for i, index := range newIndexes {
		assertIndexExists(t, pool, schema, index, false)
		assertMigrationVersionRecorded(t, ctx, pool, schema, versions[i], false)
	}

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply workspace teardown index migrations: %v", err)
	}
	for _, index := range newIndexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
}

// cteBody returns the statement of one data-modifying CTE in query.
func cteBody(t *testing.T, query, name string) string {
	t.Helper()
	match := regexp.MustCompile(`(?s)\b` + name + ` AS \(\s*(.*?)\n\)`).FindStringSubmatch(query)
	if match == nil {
		t.Fatalf("CTE %s missing", name)
	}
	return match[1]
}
