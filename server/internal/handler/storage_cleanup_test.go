package handler

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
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
// custom closed issues qualify.
type cleanupFixture struct {
	workspaceID string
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
	f := cleanupFixture{workspaceID: workspaceID, before: time.Now().Add(-30 * 24 * time.Hour)}
	f.deletable = []string{
		attach("done.png", 100, old, testutil.Cols{"issue_id": done}),
		attach("done-comment.png", 200, old, testutil.Cols{"issue_id": done, "comment_id": comment}),
		attach("cancelled.png", 300, old, testutil.Cols{"issue_id": cancelled}),
		attach("shipped.png", 400, old, testutil.Cols{"issue_id": shipped}),
	}
	f.kept = []string{
		attach("done-recent.png", 1000, recent, testutil.Cols{"issue_id": done}),
		attach("open.png", 1000, old, testutil.Cols{"issue_id": open}),
		attach("qa.png", 1000, old, testutil.Cols{"issue_id": customOpen}),
		// A Docs image or an avatar has no owner row.
		attach("doc.png", 1000, old, nil),
	}
	return f
}

func previewStorageCleanup(t *testing.T, workspaceID, days string) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodGet, "/api/workspaces/"+workspaceID+"/storage-cleanup?older_than_days="+days, nil)
	req.Header.Set("X-Workspace-ID", workspaceID)
	return testutil.Call(t, testHandler.PreviewStorageCleanup, withURLParam(req, "id", workspaceID))
}

func runStorageCleanup(t *testing.T, workspaceID, createdBefore string) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/storage-cleanup",
		map[string]string{"created_before": createdBefore})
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
	if preview.AttachmentCount != 4 || preview.IssueCount != 3 || preview.TotalBytes != 1000 {
		t.Fatalf("preview = %+v, want 4 attachments on 3 issues, 1000 bytes", preview)
	}

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, preview.CreatedBefore).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 4 || result.FreedBytes != 1000 || result.HasMore {
		t.Fatalf("cleanup = %+v, want 4 deleted, 1000 bytes freed, nothing left", result)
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
	if len(store.deleted) != 1 || len(keys) < 4 {
		t.Fatalf("bulk deletes = %v, want one request covering the 4 files", store.deleted)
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
	runStorageCleanup(t, f.workspaceID, time.Now().Add(-90*24*time.Hour).Format(time.RFC3339Nano)).
		Want(http.StatusOK).JSON(&result)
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
	runStorageCleanup(t, f.workspaceID, "yesterday").Want(http.StatusBadRequest)
	runStorageCleanup(t, f.workspaceID, time.Now().Add(time.Hour).Format(time.RFC3339Nano)).Want(http.StatusBadRequest)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}

func TestStorageCleanupIsForAdminsOnly(t *testing.T) {
	f := newCleanupFixture(t)
	dbfx.Exec(t, `UPDATE member SET role = 'member' WHERE workspace_id = $1 AND user_id = $2`, f.workspaceID, testUserID)

	previewStorageCleanup(t, f.workspaceID, "30").Want(http.StatusForbidden)
	runStorageCleanup(t, f.workspaceID, f.before.Format(time.RFC3339Nano)).Want(http.StatusForbidden)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}
