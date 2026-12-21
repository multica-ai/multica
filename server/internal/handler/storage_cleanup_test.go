package handler

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// bulkMockStorage is a store that deletes many keys per request, as S3 does.
type bulkMockStorage struct {
	mockStorage
	mu      sync.Mutex
	deleted [][]string
}

func (m *bulkMockStorage) ListObjects(context.Context, string, func([]storage.ObjectInfo) error) error {
	return nil
}

func (m *bulkMockStorage) DeleteObjects(ctx context.Context, keys []string) error {
	m.mu.Lock()
	m.deleted = append(m.deleted, append([]string(nil), keys...))
	m.mu.Unlock()
	m.DeleteKeys(ctx, keys)
	return nil
}

// cleanupFixture is a workspace of its own with an attachment of each kind the
// cleanup must tell apart. Only the old attachments on done, cancelled and
// custom closed issues, or on comments on them, qualify.
type cleanupFixture struct {
	workspaceID string
	doneIssue   string
	openIssue   string
	doneComment string
	deletable   []string
	kept        []string
	before      time.Time
}

func newCleanupFixture(t *testing.T) cleanupFixture {
	t.Helper()
	workspaceID := memberLimitWorkspace(t, 0)
	dbfx.Cleanup(t, `DELETE FROM attachment WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM issue WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM issue_status WHERE workspace_id = $1`, workspaceID)
	fx := testutil.New(testPool, workspaceID, testUserID)

	// Only a custom status gets a catalog row: the built-in keys must qualify
	// without one, as in a workspace whose catalog was never seeded.
	fx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": workspaceID, "key": "shipped", "name": "Shipped", "category": "done",
		"color": "#3b82f6", "is_system": false, "position": 0,
	})
	fx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": workspaceID, "key": "qa", "name": "QA", "category": "started",
		"color": "#f59e0b", "is_system": false, "position": 0,
	})
	done := fx.Issue(t, "Done", testutil.Cols{"status": "done"})
	cancelled := fx.Issue(t, "Cancelled", testutil.Cols{"status": "cancelled"})
	shipped := fx.Issue(t, "Shipped", testutil.Cols{"status": "shipped"})
	open := fx.Issue(t, "Open", testutil.Cols{"status": "in_progress"})
	customOpen := fx.Issue(t, "In QA", testutil.Cols{"status": "qa"})
	comment := fx.Comment(t, done, "Review")
	openComment := fx.Comment(t, open, "Still going")
	runtimeID := fx.Runtime(t, "cleanup-runtime")
	agentID := fx.Agent(t, "cleanup-agent", runtimeID)
	chat := fx.ChatSession(t, agentID)

	old := time.Now().Add(-60 * 24 * time.Hour)
	recent := time.Now().Add(-1 * time.Hour)
	attach := func(name string, size int, created time.Time, owner testutil.Cols) string {
		cols := testutil.Cols{
			"workspace_id": workspaceID, "uploader_type": "member", "uploader_id": testUserID,
			"filename": name, "url": "https://cdn.example.com/workspaces/" + workspaceID + "/" + name,
			"content_type": "image/png", "size_bytes": size, "created_at": created,
		}
		for k, v := range owner {
			cols[k] = v
		}
		return fx.Insert(t, "attachment", cols)
	}
	f := cleanupFixture{
		workspaceID: workspaceID, doneIssue: done, openIssue: open, doneComment: comment,
		before: time.Now().Add(-30 * 24 * time.Hour),
	}
	f.deletable = []string{
		attach("done.png", 100, old, testutil.Cols{"issue_id": done}),
		attach("done-comment.png", 200, old, testutil.Cols{"issue_id": done, "comment_id": comment}),
		attach("cancelled.png", 300, old, testutil.Cols{"issue_id": cancelled}),
		attach("shipped.png", 400, old, testutil.Cols{"issue_id": shipped}),
		// A comment attachment that names no issue belongs to its comment's.
		attach("done-comment-only.png", 500, old, testutil.Cols{"comment_id": comment}),
	}
	f.kept = []string{
		attach("done-recent.png", 1000, recent, testutil.Cols{"issue_id": done}),
		attach("open.png", 1000, old, testutil.Cols{"issue_id": open}),
		attach("qa.png", 1000, old, testutil.Cols{"issue_id": customOpen}),
		// A Docs image or an avatar has no owner row.
		attach("doc.png", 1000, old, nil),
		// Mixed ownership: a file on a closed issue that is also bound to a
		// chat, one whose comment sits on an open issue while its issue_id
		// names the closed one, and a comment file on an open issue.
		attach("chat-bound.png", 1000, old, testutil.Cols{"issue_id": done, "chat_session_id": chat}),
		attach("conflict.png", 1000, old, testutil.Cols{"issue_id": done, "comment_id": openComment}),
		attach("open-comment.png", 1000, old, testutil.Cols{"comment_id": openComment}),
	}
	return f
}

func previewStorageCleanup(t *testing.T, workspaceID, days string) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodGet, "/api/workspaces/"+workspaceID+"/storage-cleanup?older_than_days="+days, nil)
	req.Header.Set("X-Workspace-ID", workspaceID)
	return testutil.Call(t, testHandler.PreviewStorageCleanup, withURLParam(req, "id", workspaceID))
}

func runStorageCleanup(t *testing.T, workspaceID, createdBefore, asOf string) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/storage-cleanup",
		map[string]string{"created_before": createdBefore, "as_of": asOf})
	req.Header.Set("X-Workspace-ID", workspaceID)
	return testutil.Call(t, testHandler.RunStorageCleanup, withURLParam(req, "id", workspaceID))
}

func remainingAttachmentIDs(t *testing.T, workspaceID string) []string {
	t.Helper()
	rows, err := testPool.Query(context.Background(),
		`SELECT id::text FROM attachment WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func TestStorageCleanupDeletesOldAttachmentsOfClosedIssuesOnly(t *testing.T) {
	f := newCleanupFixture(t)
	store := &bulkMockStorage{}
	prior := testHandler.Storage
	testHandler.Storage = store
	t.Cleanup(func() { testHandler.Storage = prior })

	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusOK).JSON(&preview)
	if preview.AttachmentCount != 5 || preview.IssueCount != 3 || preview.TotalBytes != 1500 {
		t.Fatalf("preview = %+v, want 5 attachments on 3 issues, 1500 bytes", preview)
	}

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, preview.CreatedBefore, preview.AsOf).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 5 || result.FreedBytes != 1500 || result.HasMore || result.RemainingCount != 0 {
		t.Fatalf("cleanup = %+v, want 5 deleted, 1500 bytes freed, nothing left", result)
	}

	want := append([]string(nil), f.kept...)
	sort.Strings(want)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(want) {
		t.Fatalf("remaining = %v, want the kept attachments %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("remaining = %v, want the kept attachments %v", got, want)
			}
		}
	}

	// Each deleted file goes in one bulk request with its thumbnail key.
	var keys []string
	for _, batch := range store.deleted {
		keys = append(keys, batch...)
	}
	if len(store.deleted) != 1 || len(keys) < 5 {
		t.Fatalf("bulk deletes = %v, want one request covering the 5 files", store.deleted)
	}

	// A second run finds nothing left.
	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusOK).JSON(&preview)
	if preview.AttachmentCount != 0 || preview.TotalBytes != 0 {
		t.Fatalf("preview after cleanup = %+v, want nothing", preview)
	}
}

// The cleanup deletes against the cutoff the preview returned, not "now
// minus N days" again, so a file that ages past the line meanwhile stays.
func TestStorageCleanupUsesThePreviewedCutoff(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, time.Now().Add(-90*24*time.Hour).Format(time.RFC3339Nano),
		time.Now().Format(time.RFC3339Nano)).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 0 {
		t.Fatalf("cleanup before every attachment = %+v, want nothing deleted", result)
	}
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}

func TestStorageCleanupRejectsBadInput(t *testing.T) {
	f := newCleanupFixture(t)
	for _, days := range []string{"", "0", "-1", "3651", "ten"} {
		previewStorageCleanup(t, f.workspaceID, days).Want(http.StatusBadRequest)
	}
	now := time.Now().Format(time.RFC3339Nano)
	runStorageCleanup(t, f.workspaceID, "yesterday", now).Want(http.StatusBadRequest)
	runStorageCleanup(t, f.workspaceID, f.before.Format(time.RFC3339Nano), "").Want(http.StatusBadRequest)
	runStorageCleanup(t, f.workspaceID, f.before.Format(time.RFC3339Nano),
		time.Now().Add(time.Hour).Format(time.RFC3339Nano)).Want(http.StatusBadRequest)
	runStorageCleanup(t, f.workspaceID, now, f.before.Format(time.RFC3339Nano)).Want(http.StatusBadRequest)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}

func TestStorageCleanupIsForAdminsOnly(t *testing.T) {
	f := newCleanupFixture(t)
	dbfx.Exec(t, `UPDATE member SET role = 'member' WHERE workspace_id = $1 AND user_id = $2`, f.workspaceID, testUserID)

	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusForbidden)
	runStorageCleanup(t, f.workspaceID, f.before.Format(time.RFC3339Nano), time.Now().Format(time.RFC3339Nano)).
		Want(http.StatusForbidden)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}

// An issue closed after the preview is not swept in: the cleanup deletes what
// the preview counted, never more.
func TestStorageCleanupIgnoresIssuesClosedAfterThePreview(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusOK).JSON(&preview)
	dbfx.Exec(t, `UPDATE issue SET status = 'done', updated_at = now() WHERE id = $1`, f.openIssue)

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, preview.CreatedBefore, preview.AsOf).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != preview.AttachmentCount || result.FreedBytes != preview.TotalBytes {
		t.Fatalf("cleanup = %+v, want exactly the previewed %+v", result, preview)
	}
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.kept) {
		t.Fatalf("remaining = %d attachments, want the %d kept ones", len(got), len(f.kept))
	}
}

// A row another writer holds is skipped, not waited for, and the response
// says so instead of reporting the cleanup complete.
func TestStorageCleanupReportsRowsItSkipped(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusOK).JSON(&preview)

	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM attachment WHERE id = $1 FOR UPDATE`, f.deletable[0]); err != nil {
		t.Fatal(err)
	}

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, preview.CreatedBefore, preview.AsOf).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != preview.AttachmentCount-1 || result.HasMore || result.RemainingCount != 1 {
		t.Fatalf("cleanup = %+v, want all but the locked row deleted and 1 remaining", result)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	runStorageCleanup(t, f.workspaceID, preview.CreatedBefore, preview.AsOf).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 1 || result.RemainingCount != 0 {
		t.Fatalf("second cleanup = %+v, want the released row deleted and nothing left", result)
	}
}

// Like a single attachment delete, the cleanup moves the issues and comments
// it touched to a new revision and tells open pages, so a deleted file does
// not stay on screen.
func TestStorageCleanupRefreshesIssuesAndComments(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	revision := func(table, id string) int64 {
		var rev int64
		if err := testPool.QueryRow(context.Background(), `SELECT revision FROM `+table+` WHERE id = $1`, id).Scan(&rev); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	issueBefore := revision("issue", f.doneIssue)
	commentBefore := revision("comment", f.doneComment)

	var mu sync.Mutex
	issueRevisions := map[string]int64{}
	var updatedComments []string
	testHandler.Bus.Subscribe(protocol.EventIssueAttachmentsChanged, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		if e.WorkspaceID != f.workspaceID || payload == nil {
			return
		}
		mu.Lock()
		issueRevisions[payload["issue_id"].(string)] = payload["issue_revision"].(int64)
		mu.Unlock()
	})
	testHandler.Bus.Subscribe(protocol.EventCommentUpdated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		if e.WorkspaceID != f.workspaceID || payload == nil {
			return
		}
		comment, ok := payload["comment"].(CommentResponse)
		if !ok {
			return
		}
		mu.Lock()
		updatedComments = append(updatedComments, comment.ID)
		mu.Unlock()
	})

	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusOK).JSON(&preview)
	runStorageCleanup(t, f.workspaceID, preview.CreatedBefore, preview.AsOf).Want(http.StatusOK)

	issueAfter := revision("issue", f.doneIssue)
	if issueAfter != issueBefore+1 {
		t.Fatalf("done issue revision = %d, want %d", issueAfter, issueBefore+1)
	}
	if got := revision("comment", f.doneComment); got != commentBefore+1 {
		t.Fatalf("comment revision = %d, want %d", got, commentBefore+1)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(issueRevisions) != 3 || issueRevisions[f.doneIssue] != issueAfter {
		t.Fatalf("issue_attachments:changed = %v, want 3 issues, done at revision %d", issueRevisions, issueAfter)
	}
	if _, ok := issueRevisions[f.openIssue]; ok {
		t.Fatalf("issue_attachments:changed for the open issue: %v", issueRevisions)
	}
	if len(updatedComments) != 1 || updatedComments[0] != f.doneComment {
		t.Fatalf("comment:updated = %v, want only %s", updatedComments, f.doneComment)
	}
}
