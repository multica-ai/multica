package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Relationships whose parent only workspace teardown deletes, and whose foreign
// keys migrations 949 and 950 dropped (MUL-11571).
var (
	taskAutopilotRunRef     = testutil.Reference{Table: "agent_task_queue", Column: "autopilot_run_id", Parent: "autopilot_run"}
	deliveryAutopilotRunRef = testutil.Reference{Table: "webhook_delivery", Column: "autopilot_run_id", Parent: "autopilot_run"}
	runSquadRef             = testutil.Reference{Table: "autopilot_run", Column: "squad_id", Parent: "squad"}
	checkSuitePullRef       = testutil.Reference{Table: "github_pull_request_check_suite", Column: "pr_id", Parent: "github_pull_request"}
	issueLinkPullRef        = testutil.Reference{Table: "issue_pull_request", Column: "pull_request_id", Parent: "github_pull_request"}
)

// insertTeardownPullRequest adds a mirrored GitHub pull request to wsID.
func insertTeardownPullRequest(t *testing.T, wsID, title string) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
INSERT INTO github_pull_request (
    workspace_id, installation_id, repo_owner, repo_name, pr_number, title, state,
    html_url, pr_created_at, pr_updated_at
) VALUES ($1, 1, 'multica-test', 'teardown', 1, $2, 'open', 'https://example.test/pr/1', now(), now())
RETURNING id
`, wsID, title).Scan(&id); err != nil {
		t.Fatalf("create pull request: %v", err)
	}
	return id
}

// TestDeleteWorkspace_ClearsTeardownOnlyParentsWithoutForeignKeys builds one row
// on each side of every dropped relationship and deletes the workspace with no
// foreign key left to cascade or set NULL: teardown's own statements must leave
// nothing pointing at a deleted squad, autopilot run or pull request.
func TestDeleteWorkspace_ClearsTeardownOnlyParentsWithoutForeignKeys(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	refs := []testutil.Reference{taskAutopilotRunRef, deliveryAutopilotRunRef, runSquadRef, checkSuitePullRef, issueLinkPullRef}
	requireNoForeignKeys(t, refs...)
	ctx := context.Background()
	f := newWorkspaceDeletePathFixture(t, "fkparents")
	insert := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("setup: %v\n%s", err, sql)
		}
		return id
	}

	squadID := insert(`
INSERT INTO squad (workspace_id, name, leader_id, creator_id)
VALUES ($1, 'teardown squad', $2, $3) RETURNING id`, f.victimID, f.victimAgent, testUserID)
	autopilotID := insert(`
INSERT INTO autopilot (workspace_id, title, assignee_type, assignee_id, execution_mode, created_by_type, created_by_id)
VALUES ($1, 'teardown autopilot', 'squad', $2, 'run_only', 'member', $3) RETURNING id`, f.victimID, squadID, testUserID)
	triggerID := insert(`
INSERT INTO autopilot_trigger (autopilot_id, kind) VALUES ($1, 'api') RETURNING id`, autopilotID)
	runID := insert(`
INSERT INTO autopilot_run (autopilot_id, trigger_id, squad_id, source, status)
VALUES ($1, $2, $3, 'api', 'completed') RETURNING id`, autopilotID, triggerID, squadID)
	taskID := insert(`
INSERT INTO agent_task_queue (agent_id, runtime_id, autopilot_run_id, status, completed_at)
VALUES ($1, $2, $3, 'completed', now()) RETURNING id`, f.victimAgent, f.victimRuntime, runID)
	insert(`
INSERT INTO webhook_delivery (workspace_id, autopilot_id, trigger_id, autopilot_run_id, provider, status)
VALUES ($1, $2, $3, $4, 'generic', 'dispatched') RETURNING id`, f.victimID, autopilotID, triggerID, runID)
	pullID := insertTeardownPullRequest(t, f.victimID, "teardown pull request")
	if _, err := testPool.Exec(ctx, `
INSERT INTO github_pull_request_check_suite (pr_id, suite_id, head_sha, app_id, status, updated_at)
VALUES ($1, 1, 'abc123', 1, 'completed', now())`, pullID); err != nil {
		t.Fatalf("create check suite: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
INSERT INTO issue_pull_request (issue_id, pull_request_id) VALUES ($1, $2)`, f.victimIssue, pullID); err != nil {
		t.Fatalf("link issue to pull request: %v", err)
	}
	// Nothing cascades from the workspace to these if the test fails first.
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
		_, _ = testPool.Exec(bg, `DELETE FROM github_pull_request_check_suite WHERE pr_id = $1`, pullID)
	})

	w := httptest.NewRecorder()
	req := withURLParam(newRequest("DELETE", "/api/workspaces/"+f.victimID, nil), "id", f.victimID)
	testHandler.DeleteWorkspace(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteWorkspace = %d, want 204: %s", w.Code, w.Body.String())
	}

	for ref, id := range map[testutil.Reference]string{
		taskAutopilotRunRef:     runID,
		deliveryAutopilotRunRef: runID,
		runSquadRef:             squadID,
		checkSuitePullRef:       pullID,
		issueLinkPullRef:        pullID,
	} {
		if n := dbfx.References(t, ref, id); n != 0 {
			t.Errorf("%d rows of %s still point at a deleted row", n, ref)
		}
	}
}

// TestIssuePullRequestLink_WaitsForTeardownIssueLock covers the write side of
// issue_pull_request.pull_request_id now that its key is gone. Teardown deletes
// a workspace's links before its pull requests, so a link committed in between
// would outlive the pull request. What keeps one out is the issue: a link names
// an issue of the pull request's workspace and locks it, and teardown holds
// every issue of the workspace FOR UPDATE from before it deletes anything
// (LockWorkspaceTaskOwnerIssues). The writer waits there, and once the teardown
// commits it finds the issue gone and leaves no row.
//
// The lock is taken today by issue_pull_request.issue_id's foreign key. When
// that key is dropped its replacement must keep this test passing.
func TestIssuePullRequestLink_WaitsForTeardownIssueLock(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	requireNoForeignKeys(t, issueLinkPullRef)
	ctx := context.Background()
	f := newWorkspaceDeletePathFixture(t, "prlinkfence")
	pullID := insertTeardownPullRequest(t, f.victimID, "fenced pull request")

	writerConn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire writer: %v", err)
	}
	defer writerConn.Release()
	var writerPID int32
	if err := writerConn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID); err != nil {
		t.Fatalf("writer pid: %v", err)
	}

	teardown, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin teardown: %v", err)
	}
	defer teardown.Rollback(ctx)
	if err := testHandler.Queries.WithTx(teardown).LockWorkspaceTaskOwnerIssues(ctx, parseUUID(f.victimID)); err != nil {
		t.Fatalf("lock workspace issues: %v", err)
	}

	type result struct {
		rows int64
		err  error
	}
	done := make(chan result, 1)
	go func() {
		rows, err := db.New(writerConn).LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
			IssueID: parseUUID(f.victimIssue), PullRequestID: parseUUID(pullID),
		})
		done <- result{rows, err}
	}()
	waitForBlockedWriter(t, ctx, writerPID)

	// The rest of the teardown, in its order: links, then pull requests, then
	// issues.
	for _, stmt := range []string{
		`DELETE FROM issue_pull_request WHERE pull_request_id = $1`,
		`DELETE FROM github_pull_request WHERE id = $1`,
	} {
		if _, err := teardown.Exec(ctx, stmt, pullID); err != nil {
			t.Fatalf("teardown: %v", err)
		}
	}
	if _, err := teardown.Exec(ctx, `DELETE FROM issue WHERE id = $1`, f.victimIssue); err != nil {
		t.Fatalf("teardown: delete issue: %v", err)
	}
	if err := teardown.Commit(ctx); err != nil {
		t.Fatalf("commit teardown: %v", err)
	}

	got := <-done
	var pgErr *pgconn.PgError
	if got.err != nil && !(errors.As(got.err, &pgErr) && pgErr.Code == "23503") {
		t.Fatalf("LinkIssueToPullRequest: %v", got.err)
	}
	if got.err == nil && got.rows != 0 {
		t.Errorf("LinkIssueToPullRequest wrote %d rows for an issue the teardown deleted", got.rows)
	}
	if n := dbfx.References(t, issueLinkPullRef, pullID); n != 0 {
		t.Errorf("%d links outlived the pull request the teardown deleted", n)
	}
}
