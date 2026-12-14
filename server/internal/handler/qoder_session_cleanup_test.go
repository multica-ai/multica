package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// fakeQoderCleanupAPI serves the three endpoints the cleanup supervisor uses.
// Tests assert on their own session ids, never on global row counts (AGENTS.md).
type fakeQoderCleanupAPI struct {
	server           *httptest.Server
	archiveCalls     atomic.Int32
	getStatus        int
	sessionStatus    string
	sessionWorkspace string
}

func newFakeQoderCleanupAPI(t *testing.T) *fakeQoderCleanupAPI {
	t.Helper()
	f := &fakeQoderCleanupAPI{getStatus: http.StatusOK, sessionStatus: "idle", sessionWorkspace: testWorkspaceID}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			if f.getStatus != http.StatusOK {
				http.Error(w, "remote failure", f.getStatus)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id":     "sess",
				"status": f.sessionStatus,
				"metadata": map[string]string{
					"source":               "multica",
					"multica_workspace_id": f.sessionWorkspace,
				},
			})
		case r.Method == http.MethodPost:
			f.archiveCalls.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"id": "sess", "archived_at": "2026-12-13T00:00:00Z"})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func seedQoderCleanupConnection(t *testing.T, baseURL string) {
	t.Helper()
	tokenID := dbfx.Insert(t, "daemon_token", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"daemon_id":    "qoder-cleanup-test",
		"token_hash":   fmt.Sprintf("qoder-cleanup-%d", time.Now().UnixNano()),
		"expires_at":   time.Now().Add(time.Hour),
	})
	raw, err := json.Marshal(qoderSettings{
		Name: "cleanup test", BaseURL: baseURL, EnvironmentID: "env_test",
		QoderToken: "qca-test-token", MulticaToken: "mdt_test-token",
	})
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	sealed, err := testHandler.sealVCSSecret(string(raw))
	if err != nil {
		t.Fatalf("seal settings: %v", err)
	}
	dbfx.InsertNoID(t, "cloud_agent_connection", testutil.Cols{
		"workspace_id":     testWorkspaceID,
		"provider":         "qoder_cloud",
		"owner_id":         testUserID,
		"token_id":         tokenID,
		"config_encrypted": sealed,
	}, "workspace_id = $1 AND provider = 'qoder_cloud'", testWorkspaceID)
}

// createRuntimeGuardAgent registers an "opencode" runtime; session cleanup
// only targets Qoder runs, so mark the runtime the tests enqueue from.
func markRuntimeQoderCloud(t *testing.T, runtimeID string) {
	t.Helper()
	dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'qoder_cloud' WHERE id = $1`, runtimeID)
}

func cleanupQoderCleanupRows(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM qoder_session_cleanup WHERE workspace_id = $1`, testWorkspaceID)
	})
}

func qoderCleanupRow(t *testing.T, sessionID string) (status, reason, code string, attempts int32, next time.Time) {
	t.Helper()
	if err := testPool.QueryRow(context.Background(), `
		SELECT status, reason, last_error_code, attempts, next_attempt_at
		FROM qoder_session_cleanup
		WHERE workspace_id = $1 AND session_id = $2 AND action = 'archive'
	`, testWorkspaceID, sessionID).Scan(&status, &reason, &code, &attempts, &next); err != nil {
		t.Fatalf("read cleanup row: %v", err)
	}
	return
}

func TestDeleteChatQueuesAndArchivesQoderSession(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	cleanupQoderCleanupRows(t)
	fake := newFakeQoderCleanupAPI(t)
	seedQoderCleanupConnection(t, fake.server.URL)

	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	markRuntimeQoderCloud(t, runtimeID)
	sessionID := dbfx.ChatSession(t, agentID)
	const qoderSession = "sess_delete_chat_cleanup"
	dbfx.Task(t, agentID, testutil.Cols{
		"chat_session_id": sessionID, "runtime_id": runtimeID,
		"status": "completed", "session_id": qoderSession,
	})
	otherRuntimeID := createRuntimeGuardRuntime(t, ctx, "opencode")
	const otherSession = "sess_delete_chat_opencode"
	dbfx.Task(t, agentID, testutil.Cols{
		"chat_session_id": sessionID, "runtime_id": otherRuntimeID,
		"status": "completed", "session_id": otherSession,
	})

	req := httptest.NewRequest(http.MethodDelete, "/api/chat/sessions/"+sessionID, nil)
	req.Header.Set("X-User-ID", testUserID)
	req = withURLParam(req, "sessionId", sessionID)
	req = withChatTestWorkspaceCtx(t, req)
	w := httptest.NewRecorder()
	testHandler.DeleteChatSession(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteChatSession: expected 204, got %d: %s", w.Code, w.Body.String())
	}

	status, reason, _, attempts, _ := qoderCleanupRow(t, qoderSession)
	if status != "pending" || reason != "chat_delete" || attempts != 0 {
		t.Fatalf("queued cleanup = %q/%q attempts=%d, want pending/chat_delete/0", status, reason, attempts)
	}

	dbfx.Exec(t, `UPDATE qoder_session_cleanup SET next_attempt_at = now() WHERE workspace_id = $1`, testWorkspaceID)
	testHandler.drainQoderSessionCleanup(ctx)

	status, _, code, _, _ := qoderCleanupRow(t, qoderSession)
	if status != "done" || code != "" {
		t.Fatalf("cleanup after drain = %q/%q, want done", status, code)
	}
	if got := fake.archiveCalls.Load(); got != 1 {
		t.Fatalf("archive calls = %d, want 1", got)
	}
	var queued int
	dbfx.QueryRow(t, `SELECT count(*) FROM qoder_session_cleanup
		WHERE workspace_id = $1 AND session_id = $2`, testWorkspaceID, otherSession).Scan(&queued)
	if queued != 0 {
		t.Fatalf("non-qoder session cleanup rows = %d, want 0", queued)
	}
}

func TestDeleteIssueQueuesQoderSessionBeforeCascade(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	cleanupQoderCleanupRows(t)
	fake := newFakeQoderCleanupAPI(t)
	seedQoderCleanupConnection(t, fake.server.URL)

	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	markRuntimeQoderCloud(t, runtimeID)
	issueID := dbfx.Issue(t, "Qoder cleanup issue")
	const qoderSession = "sess_delete_issue_cleanup"
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID,
		"status": "completed", "session_id": qoderSession,
	})

	req := newRequest(http.MethodDelete, "/api/issues/"+issueID, nil)
	req = withURLParam(req, "id", issueID)
	w := httptest.NewRecorder()
	testHandler.DeleteIssue(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteIssue: expected 204, got %d: %s", w.Code, w.Body.String())
	}

	var taskRows int
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&taskRows)
	if taskRows != 0 {
		t.Fatalf("issue delete left %d task rows", taskRows)
	}
	status, reason, _, _, _ := qoderCleanupRow(t, qoderSession)
	if status != "pending" || reason != "issue_delete" {
		t.Fatalf("queued cleanup = %q/%q, want pending/issue_delete", status, reason)
	}

	dbfx.Exec(t, `UPDATE qoder_session_cleanup SET next_attempt_at = now() WHERE workspace_id = $1`, testWorkspaceID)
	testHandler.drainQoderSessionCleanup(ctx)
	status, _, code, _, _ := qoderCleanupRow(t, qoderSession)
	if status != "done" || code != "" {
		t.Fatalf("cleanup after drain = %q/%q, want done", status, code)
	}
	if got := fake.archiveCalls.Load(); got != 1 {
		t.Fatalf("archive calls = %d, want 1", got)
	}
}

func TestDeleteIssueQueuesOnlyQoderSessions(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	cleanupQoderCleanupRows(t)

	ctx := context.Background()
	agentID, qoderRuntimeID, _ := createRuntimeGuardAgent(t, ctx)
	markRuntimeQoderCloud(t, qoderRuntimeID)
	otherRuntimeID := createRuntimeGuardRuntime(t, ctx, "opencode")

	issueID := dbfx.Issue(t, "Qoder cleanup skips other runtimes")
	const qoderSession = "sess_delete_issue_qoder"
	const otherSession = "sess_delete_issue_opencode"
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": qoderRuntimeID,
		"status": "completed", "session_id": qoderSession,
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": otherRuntimeID,
		"status": "completed", "session_id": otherSession,
	})

	req := newRequest(http.MethodDelete, "/api/issues/"+issueID, nil)
	req = withURLParam(req, "id", issueID)
	w := httptest.NewRecorder()
	testHandler.DeleteIssue(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteIssue: expected 204, got %d: %s", w.Code, w.Body.String())
	}

	var queued int
	dbfx.QueryRow(t, `SELECT count(*) FROM qoder_session_cleanup
		WHERE workspace_id = $1 AND session_id = $2`, testWorkspaceID, qoderSession).Scan(&queued)
	if queued != 1 {
		t.Fatalf("qoder session cleanup rows = %d, want 1", queued)
	}
	dbfx.QueryRow(t, `SELECT count(*) FROM qoder_session_cleanup
		WHERE workspace_id = $1 AND session_id = $2`, testWorkspaceID, otherSession).Scan(&queued)
	if queued != 0 {
		t.Fatalf("non-qoder session cleanup rows = %d, want 0", queued)
	}
}

func TestQoderSessionCleanupProtectsForeignSessions(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	cleanupQoderCleanupRows(t)
	fake := newFakeQoderCleanupAPI(t)
	fake.sessionWorkspace = "00000000-0000-0000-0000-000000000001"
	seedQoderCleanupConnection(t, fake.server.URL)
	ctx := context.Background()

	const qoderSession = "sess_foreign_cleanup"
	dbfx.Exec(t, `
		INSERT INTO qoder_session_cleanup (workspace_id, session_id, action, reason, next_attempt_at)
		VALUES ($1, $2, 'archive', 'issue_delete', now())
	`, testWorkspaceID, qoderSession)

	testHandler.drainQoderSessionCleanup(ctx)

	status, _, code, _, _ := qoderCleanupRow(t, qoderSession)
	if status != "skipped" || code != "workspace_mismatch" {
		t.Fatalf("foreign session = %q/%q, want skipped/workspace_mismatch", status, code)
	}
	if got := fake.archiveCalls.Load(); got != 0 {
		t.Fatalf("archived a foreign session (%d calls)", got)
	}
}

func TestQoderSessionCleanupRetriesThenAccepts404(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	cleanupQoderCleanupRows(t)
	fake := newFakeQoderCleanupAPI(t)
	fake.getStatus = http.StatusInternalServerError
	seedQoderCleanupConnection(t, fake.server.URL)
	ctx := context.Background()

	const qoderSession = "sess_retry_cleanup"
	dbfx.Exec(t, `
		INSERT INTO qoder_session_cleanup (workspace_id, session_id, action, reason, next_attempt_at)
		VALUES ($1, $2, 'archive', 'chat_delete', now())
	`, testWorkspaceID, qoderSession)

	testHandler.drainQoderSessionCleanup(ctx)
	status, _, code, attempts, next := qoderCleanupRow(t, qoderSession)
	if status != "pending" || code != "http_500" || attempts != 1 || !next.After(time.Now()) {
		t.Fatalf("after 500 = %q/%q attempts=%d next=%v, want pending/http_500/1/future", status, code, attempts, next)
	}

	// A missing session is success, not an endless retry.
	fake.getStatus = http.StatusNotFound
	dbfx.Exec(t, `UPDATE qoder_session_cleanup SET next_attempt_at = now() WHERE workspace_id = $1`, testWorkspaceID)
	testHandler.drainQoderSessionCleanup(ctx)
	status, _, code, _, _ = qoderCleanupRow(t, qoderSession)
	if status != "done" || code != "" {
		t.Fatalf("after 404 = %q/%q, want done", status, code)
	}
}

func TestQoderCleanupRetryDelayIsBounded(t *testing.T) {
	if got := qoderCleanupRetryDelay(1); got != 30*time.Second {
		t.Fatalf("attempt 1 delay = %v", got)
	}
	if got := qoderCleanupRetryDelay(4); got != 4*time.Minute {
		t.Fatalf("attempt 4 delay = %v", got)
	}
	if got := qoderCleanupRetryDelay(99); got != 6*time.Hour {
		t.Fatalf("attempt 99 delay = %v", got)
	}
}
