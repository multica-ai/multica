package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// setWorkspaceDeleteLockTimeoutForTest is a package-private hook used only by
// the tests below to keep them fast.
func setWorkspaceDeleteLockTimeoutForTest(t *testing.T, v time.Duration) {
	t.Helper()
	workspaceDeleteLockTimeoutOverride = v
	t.Cleanup(func() { workspaceDeleteLockTimeoutOverride = 0 })
}

// createDeleteLockTestWorkspace creates a workspace owned by testUserID and
// removes whatever is left of it when the test ends.
func createDeleteLockTestWorkspace(t *testing.T, slug string) string {
	t.Helper()
	ctx := context.Background()
	_, _ = testPool.Exec(ctx, testutil.DeleteWorkspaceBySlug, slug)

	var wsID string
	if err := testPool.QueryRow(ctx, `
INSERT INTO workspace (name, slug, description)
VALUES ($1, $2, $3)
RETURNING id
`, "Handler Test "+slug, slug, "DeleteWorkspace lock test").Scan(&wsID); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), testutil.DeleteWorkspaceByID, wsID)
	})

	if _, err := testPool.Exec(ctx, `
INSERT INTO member (workspace_id, user_id, role)
VALUES ($1, $2, 'owner')
`, wsID, testUserID); err != nil {
		t.Fatalf("create owner member: %v", err)
	}
	return wsID
}

// deleteWorkspaceWithDeadline runs DeleteWorkspace on its own goroutine so a
// handler stuck on a lock fails the test instead of hanging the test binary.
// unblock is called on the deadline to let the handler return.
func deleteWorkspaceWithDeadline(t *testing.T, wsID string, deadline time.Duration, unblock func()) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("DELETE", "/api/workspaces/"+wsID, nil)
	req = withURLParam(req, "id", wsID)
	done := make(chan struct{})
	go func() {
		defer close(done)
		testHandler.DeleteWorkspace(w, req)
	}()
	select {
	case <-done:
	case <-time.After(deadline):
		unblock()
		<-done
		t.Fatal("DeleteWorkspace was still waiting at the deadline — this is the hang users see as 'delete workspace does nothing' (MUL-5983)")
	}
	return w
}

func workspaceExists(t *testing.T, wsID string) bool {
	t.Helper()
	var exists bool
	if err := testPool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM workspace WHERE id = $1)`, wsID).Scan(&exists); err != nil {
		t.Fatalf("verify workspace: %v", err)
	}
	return exists
}

// TestDeleteWorkspace_DoesNotWaitForRollupLock: a task_usage_hourly rollup tick
// holds global advisory lock 4246 for the whole tick, which can be minutes.
// Deleting an unrelated workspace during a tick must not wait for it — when the
// teardown took 4246 itself, such a delete failed with "workspace deletion is
// temporarily blocked by another operation" once its lock wait ran out.
func TestDeleteWorkspace_DoesNotWaitForRollupLock(t *testing.T) {
	if testPool == nil {
		t.Skip("DATABASE_URL not set; skipping live-Postgres workspace delete lock test")
	}
	ctx := context.Background()

	// Taking 4246 by hand is exactly what the rollup family's cross-binary
	// guard exists to serialise: internal/scheduler runs in parallel against
	// the same database, and its own 4246 tests read the lock's state (MUL-3980).
	lockRollupSingleton(t)

	// A real wait on 4246 would run out this budget and answer 503.
	setWorkspaceDeleteLockTimeoutForTest(t, 2*time.Second)

	// Hold 4246 on a pinned connection for the duration of the request, the
	// way a running rollup tick holds it in production.
	holder, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire advisory lock holder: %v", err)
	}
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_lock(4246)`); err != nil {
		holder.Release()
		t.Fatalf("hold advisory lock 4246: %v", err)
	}
	// Idempotent: the deadline branch releases the holder early to unblock
	// the handler, and the cleanup still runs afterwards. A second
	// Exec/Release on a returned pgxpool connection panics.
	var releaseOnce sync.Once
	releaseHolder := func() {
		releaseOnce.Do(func() {
			_, _ = holder.Exec(context.Background(), `SELECT pg_advisory_unlock(4246)`)
			holder.Release()
		})
	}
	t.Cleanup(releaseHolder)

	wsID := createDeleteLockTestWorkspace(t, "handler-tests-delete-rollup-lock")

	w := deleteWorkspaceWithDeadline(t, wsID, 15*time.Second, releaseHolder)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 while a rollup holds advisory lock 4246, got %d: %s", w.Code, w.Body.String())
	}
	if workspaceExists(t, wsID) {
		t.Fatal("workspace still exists after a successful delete")
	}
}

// TestDeleteWorkspace_SkipsUsageRollupRowsHeldByRollup: a tick recomputing
// this workspace's usage holds row locks on its task_usage_hourly rows until
// the tick commits. The teardown deletes the rows it can lock and leaves the
// held ones to the final workspace object purge pass instead of waiting.
func TestDeleteWorkspace_SkipsUsageRollupRowsHeldByRollup(t *testing.T) {
	if testPool == nil {
		t.Skip("DATABASE_URL not set; skipping live-Postgres workspace delete lock test")
	}
	ctx := context.Background()

	// The fixture's dirty row is rollup input: keep rollup ticks from the
	// parallel test binaries from consuming it mid-test.
	lockRollupSingleton(t)
	setWorkspaceDeleteLockTimeoutForTest(t, 2*time.Second)

	wsID := createDeleteLockTestWorkspace(t, "handler-tests-delete-rollup-rows")
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM task_usage_hourly WHERE workspace_id = $1`, wsID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM task_usage_hourly_dirty WHERE workspace_id = $1`, wsID)
	})

	if _, err := testPool.Exec(ctx, `
INSERT INTO task_usage_hourly (bucket_hour, workspace_id, runtime_id, agent_id, provider, model)
VALUES (date_trunc('hour', now()), $1, gen_random_uuid(), gen_random_uuid(), 'test', 'held'),
       (date_trunc('hour', now()), $1, gen_random_uuid(), gen_random_uuid(), 'test', 'free')
`, wsID); err != nil {
		t.Fatalf("seed task_usage_hourly: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, provider, model)
VALUES (date_trunc('hour', now()), $1, gen_random_uuid(), gen_random_uuid(), 'test', 'free')
`, wsID); err != nil {
		t.Fatalf("seed task_usage_hourly_dirty: %v", err)
	}

	// Stand in for a tick that is upserting the 'held' row right now.
	tick, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollup stand-in: %v", err)
	}
	var endTickOnce sync.Once
	endTick := func() { endTickOnce.Do(func() { _ = tick.Rollback(context.Background()) }) }
	t.Cleanup(endTick)
	if _, err := tick.Exec(ctx, `
SELECT 1 FROM task_usage_hourly WHERE workspace_id = $1 AND model = 'held' FOR UPDATE
`, wsID); err != nil {
		t.Fatalf("lock held rollup row: %v", err)
	}

	w := deleteWorkspaceWithDeadline(t, wsID, 15*time.Second, endTick)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 while a rollup holds one of the workspace's rows, got %d: %s", w.Code, w.Body.String())
	}
	endTick()

	if workspaceExists(t, wsID) {
		t.Fatal("workspace still exists after a successful delete")
	}
	var hourlyModels []string
	rows, err := testPool.Query(ctx, `SELECT model FROM task_usage_hourly WHERE workspace_id = $1 ORDER BY model`, wsID)
	if err != nil {
		t.Fatalf("read task_usage_hourly: %v", err)
	}
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			t.Fatalf("scan task_usage_hourly: %v", err)
		}
		hourlyModels = append(hourlyModels, model)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read task_usage_hourly: %v", err)
	}
	if len(hourlyModels) != 1 || hourlyModels[0] != "held" {
		t.Fatalf("task_usage_hourly rows left = %v, want only the row the rollup held", hourlyModels)
	}
	var dirtyLeft int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM task_usage_hourly_dirty WHERE workspace_id = $1`, wsID).Scan(&dirtyLeft); err != nil {
		t.Fatalf("count task_usage_hourly_dirty: %v", err)
	}
	if dirtyLeft != 0 {
		t.Fatalf("%d task_usage_hourly_dirty rows left, want the unheld row deleted", dirtyLeft)
	}
}

// TestDeleteWorkspace_SucceedsWithoutContention: the lock timeout must not make
// an uncontended delete flaky.
func TestDeleteWorkspace_SucceedsWithoutContention(t *testing.T) {
	if testPool == nil {
		t.Skip("DATABASE_URL not set; skipping live-Postgres workspace delete lock test")
	}
	setWorkspaceDeleteLockTimeoutForTest(t, 500*time.Millisecond)

	wsID := createDeleteLockTestWorkspace(t, "handler-tests-delete-lock-free")

	w := deleteWorkspaceWithDeadline(t, wsID, 15*time.Second, func() {})
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 from an uncontended delete, got %d: %s", w.Code, w.Body.String())
	}
	if workspaceExists(t, wsID) {
		t.Fatal("workspace still exists after a successful delete")
	}
}
