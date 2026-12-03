package handler

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type bulkDeleteFixture struct {
	wsID    string
	agentID string
	issueID string
}

// newBulkDeleteFixture creates a workspace with one agent and one issue, five
// tasks with messages and usage, and issue activity and inbox rows.
func newBulkDeleteFixture(t *testing.T, slug string) bulkDeleteFixture {
	t.Helper()
	ctx := context.Background()
	f := bulkDeleteFixture{wsID: createDeleteLockTestWorkspace(t, slug)}
	var runtimeID string
	if err := testPool.QueryRow(ctx, `
INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id)
VALUES ($1, 'bulk delete runtime', 'cloud', 'bulk-delete-test', 'offline', '', '{}'::jsonb, $2)
RETURNING id`, f.wsID, testUserID).Scan(&runtimeID); err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	if err := testPool.QueryRow(ctx, `
INSERT INTO agent (workspace_id, name, runtime_mode, runtime_config, runtime_id, owner_id)
VALUES ($1, 'bulk delete agent', 'cloud', '{}'::jsonb, $2, $3)
RETURNING id`, f.wsID, runtimeID, testUserID).Scan(&f.agentID); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := testPool.QueryRow(ctx, `
INSERT INTO issue (workspace_id, title, creator_type, creator_id)
VALUES ($1, 'bulk delete issue', 'member', $2)
RETURNING id`, f.wsID, testUserID).Scan(&f.issueID); err != nil {
		t.Fatalf("create issue: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
WITH tasks AS (
    INSERT INTO agent_task_queue (agent_id, issue_id, runtime_id, status, completed_at)
    SELECT $1, $2, $3, 'completed', now() FROM generate_series(1, 5)
    RETURNING id
),
usage AS (
    INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens)
    SELECT id, 'bulk-delete-test', 'model', 1, 1, 0, 0 FROM tasks
)
INSERT INTO task_message (task_id, seq, type, content)
SELECT id, 1, 'text', 'hello' FROM tasks`, f.agentID, f.issueID, runtimeID); err != nil {
		t.Fatalf("create tasks: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details)
VALUES ($1, $2, 'member', $3, 'status_changed', '{}'::jsonb)`, f.wsID, f.issueID, testUserID); err != nil {
		t.Fatalf("create activity: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details)
VALUES ($1, 'member', $2, 'new_comment', 'info', $3, 'bulk delete', 'body', 'member', $2, '{}'::jsonb)`, f.wsID, testUserID, f.issueID); err != nil {
		t.Fatalf("create inbox item: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = testPool.Exec(bg, `DELETE FROM task_usage WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id = $1)`, f.agentID)
		_, _ = testPool.Exec(bg, `DELETE FROM task_message WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id = $1)`, f.agentID)
		_, _ = testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE agent_id = $1`, f.agentID)
		_, _ = testPool.Exec(bg, `DELETE FROM activity_log WHERE workspace_id = $1`, f.wsID)
		_, _ = testPool.Exec(bg, `DELETE FROM inbox_item WHERE workspace_id = $1`, f.wsID)
		_, _ = testPool.Exec(bg, `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, f.wsID)
	})
	return f
}

func bulkDeleteCount(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f bulkDeleteFixture) tasks(t *testing.T) int {
	return bulkDeleteCount(t, `SELECT count(*)::int FROM agent_task_queue WHERE agent_id = $1`, f.agentID)
}

func (f bulkDeleteFixture) taskMessages(t *testing.T) int {
	return bulkDeleteCount(t, `
SELECT count(*)::int FROM task_message tm
JOIN agent_task_queue atq ON atq.id = tm.task_id
WHERE atq.agent_id = $1`, f.agentID)
}

func (f bulkDeleteFixture) issueFeed(t *testing.T) int {
	return bulkDeleteCount(t, `
SELECT ((SELECT count(*) FROM activity_log WHERE workspace_id = $1)
      + (SELECT count(*) FROM inbox_item WHERE workspace_id = $1))::int`, f.wsID)
}

// TestDeleteWorkspace_InterruptedDeleteKeepsWorkspaceAndResumes: the bulk of a
// workspace's data is deleted in pages that commit one by one, so a delete that
// fails afterwards leaves the workspace in place without that data, and the
// next delete finishes the job.
func TestDeleteWorkspace_InterruptedDeleteKeepsWorkspaceAndResumes(t *testing.T) {
	if testPool == nil {
		t.Skip("DATABASE_URL not set; skipping live-Postgres workspace delete test")
	}
	ctx := context.Background()
	setWorkspaceDeleteLockTimeoutForTest(t, 300*time.Millisecond)
	prevPageSize := workspaceDeleteTaskPageSize
	workspaceDeleteTaskPageSize = 2
	t.Cleanup(func() { workspaceDeleteTaskPageSize = prevPageSize })

	f := newBulkDeleteFixture(t, "handler-tests-delete-bulk-resume")

	// Something else holds the workspace row, so the teardown transaction cannot
	// take it and the first delete fails after its bulk pages committed.
	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin workspace lock holder: %v", err)
	}
	t.Cleanup(func() { _ = holder.Rollback(context.Background()) })
	if _, err := holder.Exec(ctx, `SELECT 1 FROM workspace WHERE id = $1 FOR SHARE`, f.wsID); err != nil {
		t.Fatalf("hold workspace row: %v", err)
	}

	w := deleteWorkspaceWithDeadline(t, f.wsID, 15*time.Second, func() { _ = holder.Rollback(context.Background()) })
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("first delete: expected 503 while the workspace row is held, got %d: %s", w.Code, w.Body.String())
	}
	if !workspaceExists(t, f.wsID) {
		t.Fatal("the workspace must survive a delete whose teardown never ran")
	}
	if n := f.tasks(t); n != 0 {
		t.Fatalf("tasks left after the interrupted delete = %d, want 0 (deleted in committed pages)", n)
	}
	if n := f.taskMessages(t); n != 0 {
		t.Fatalf("task messages left after the interrupted delete = %d, want 0", n)
	}
	if n := f.issueFeed(t); n != 0 {
		t.Fatalf("issue activity and inbox rows left after the interrupted delete = %d, want 0", n)
	}
	var issueExists bool
	if err := testPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issue WHERE id = $1)`, f.issueID).Scan(&issueExists); err != nil {
		t.Fatalf("check issue: %v", err)
	}
	if !issueExists {
		t.Fatal("the issue belongs to the teardown transaction and must survive the interrupted delete")
	}

	if err := holder.Rollback(ctx); err != nil {
		t.Fatalf("release workspace row: %v", err)
	}
	w = deleteWorkspaceWithDeadline(t, f.wsID, 15*time.Second, func() {})
	if w.Code != http.StatusNoContent {
		t.Fatalf("second delete: expected 204, got %d: %s", w.Code, w.Body.String())
	}
	if workspaceExists(t, f.wsID) {
		t.Fatal("workspace still exists after the second delete")
	}
	if err := testPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issue WHERE id = $1)`, f.issueID).Scan(&issueExists); err != nil {
		t.Fatalf("check issue: %v", err)
	}
	if issueExists {
		t.Fatal("issue still exists after the second delete")
	}
}
