package handler

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
// custom closed issues, or on comments on them, qualify. No URL here carries
// its attachment's ID, so none counts as unused; storage_cleanup_unused_test.go
// covers those.
type cleanupFixture struct {
	workspaceID string
	doneIssue   string
	openIssue   string
	doneComment string
	// commentOnly is the deletable attachment that names no issue itself.
	commentOnly string
	// draft is the kept attachment with no owner yet.
	draft     string
	deletable []string
	kept      []string
}

func newCleanupFixture(t *testing.T) cleanupFixture {
	t.Helper()
	workspaceID := memberLimitWorkspace(t, 0)
	dbfx.Cleanup(t, `DELETE FROM attachment WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, testutil.DeleteIssuesWhere(`workspace_id = $1`), workspaceID)
	dbfx.Cleanup(t, `DELETE FROM issue_status WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM storage_cleanup_preview WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM storage_cleanup_preview_attachment WHERE workspace_id = $1`, workspaceID)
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
	f := cleanupFixture{workspaceID: workspaceID, doneIssue: done, openIssue: open, doneComment: comment}
	f.commentOnly = attach("done-comment-only.png", 500, old, testutil.Cols{"comment_id": comment})
	f.draft = attach("draft.png", 1000, old, nil)
	f.deletable = []string{
		attach("done.png", 100, old, testutil.Cols{"issue_id": done}),
		attach("done-comment.png", 200, old, testutil.Cols{"issue_id": done, "comment_id": comment}),
		attach("cancelled.png", 300, old, testutil.Cols{"issue_id": cancelled}),
		attach("shipped.png", 400, old, testutil.Cols{"issue_id": shipped}),
		// A comment attachment that names no issue belongs to its comment's.
		f.commentOnly,
	}
	f.kept = []string{
		attach("done-recent.png", 1000, recent, testutil.Cols{"issue_id": done}),
		attach("open.png", 1000, old, testutil.Cols{"issue_id": open}),
		attach("qa.png", 1000, old, testutil.Cols{"issue_id": customOpen}),
		// Nothing owns or mentions it, but its URL does not carry its ID, so
		// that nothing uses it cannot be told.
		f.draft,
		// Mixed ownership: a file on a closed issue that is also bound to a
		// chat, one whose comment sits on an open issue while its issue_id
		// names the closed one, and a comment file on an open issue.
		attach("chat-bound.png", 1000, old, testutil.Cols{"issue_id": done, "chat_session_id": chat}),
		attach("conflict.png", 1000, old, testutil.Cols{"issue_id": done, "comment_id": openComment}),
		attach("open-comment.png", 1000, old, testutil.Cols{"comment_id": openComment}),
	}
	return f
}

func previewStorageCleanup(t *testing.T, workspaceID string, days ...int) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/storage-cleanup/preview",
		map[string]any{"older_than_days": days})
	req.Header.Set("X-Workspace-ID", workspaceID)
	return testutil.Call(t, testHandler.PreviewStorageCleanup, withURLParam(req, "id", workspaceID))
}

// previewOne previews one age and returns the preview's ID and that age's figures.
func previewOne(t *testing.T, workspaceID string, days int) (string, StorageCleanupPreviewOption) {
	t.Helper()
	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, workspaceID, days).Want(http.StatusOK).JSON(&preview)
	if preview.PreviewID == "" || len(preview.Options) != 1 || preview.Options[0].OlderThanDays != days {
		t.Fatalf("preview = %+v, want an ID and the %d-day option", preview, days)
	}
	return preview.PreviewID, preview.Options[0]
}

func runStorageCleanup(t *testing.T, workspaceID string, previewID any, days int) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/storage-cleanup",
		map[string]any{"preview_id": previewID, "older_than_days": days})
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

	previewID, preview := previewOne(t, f.workspaceID, 30)
	if preview.AttachmentCount != 5 || preview.IssueCount != 3 || preview.TotalBytes != 1500 {
		t.Fatalf("preview = %+v, want 5 attachments on 3 issues, 1500 bytes", preview)
	}

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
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

	// A second preview finds nothing left.
	_, preview = previewOne(t, f.workspaceID, 30)
	if preview.AttachmentCount != 0 || preview.TotalBytes != 0 {
		t.Fatalf("preview after cleanup = %+v, want nothing", preview)
	}
}

// One preview reports every age asked about, measured from the preview's own
// time, and running an age deletes only that age's share.
func TestStorageCleanupPreviewsSeveralAges(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.workspaceID, 90, 7, 30).Want(http.StatusOK).JSON(&preview)
	got := map[int]int64{}
	for _, o := range preview.Options {
		got[o.OlderThanDays] = o.AttachmentCount
	}
	if len(preview.Options) != 3 || preview.Options[0].OlderThanDays != 90 ||
		got[90] != 0 || got[30] != 5 || got[7] != 5 {
		t.Fatalf("preview = %+v, want 90/7/30 days in order holding 0/5/5 attachments", preview)
	}

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, preview.PreviewID, 90).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 0 {
		t.Fatalf("cleanup of the 90-day option = %+v, want nothing deleted", result)
	}
	runStorageCleanup(t, f.workspaceID, preview.PreviewID, 30).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 5 {
		t.Fatalf("cleanup of the 30-day option = %+v, want 5 deleted", result)
	}
}

func TestStorageCleanupRejectsBadInput(t *testing.T) {
	f := newCleanupFixture(t)
	for _, days := range [][]int{nil, {0}, {-1}, {3651}, {30, 0}, {1, 2, 3, 4, 5, 6, 7, 8, 9}} {
		previewStorageCleanup(t, f.workspaceID, days...).Want(http.StatusBadRequest)
	}
	previewID, _ := previewOne(t, f.workspaceID, 30)
	runStorageCleanup(t, f.workspaceID, "not-a-preview", 30).Want(http.StatusBadRequest)
	runStorageCleanup(t, f.workspaceID, previewID, 0).Want(http.StatusBadRequest)
	runStorageCleanup(t, f.workspaceID, uuid.NewString(), 30).Want(http.StatusNotFound)
	// Another workspace's preview is not found either.
	other := memberLimitWorkspace(t, 0)
	runStorageCleanup(t, other, previewID, 30).Want(http.StatusNotFound)
	// An expired preview cannot be run.
	dbfx.Exec(t, `UPDATE storage_cleanup_preview SET created_at = created_at - interval '2 days' WHERE id = $1`, previewID)
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusNotFound)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}

func TestStorageCleanupIsForAdminsOnly(t *testing.T) {
	f := newCleanupFixture(t)
	dbfx.Exec(t, `UPDATE member SET role = 'member' WHERE workspace_id = $1 AND user_id = $2`, f.workspaceID, testUserID)

	previewStorageCleanup(t, f.workspaceID, 30).Want(http.StatusForbidden)
	runStorageCleanup(t, f.workspaceID, uuid.NewString(), 30).Want(http.StatusForbidden)
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.deletable)+len(f.kept) {
		t.Fatalf("remaining = %d attachments, want all %d", len(got), len(f.deletable)+len(f.kept))
	}
}

// The cleanup deletes only what the preview pinned. An issue whose close was
// still uncommitted while the preview read, and an old draft linked to a
// closed issue's comment after the preview, both qualify by the time the
// cleanup runs, and are left alone.
func TestStorageCleanupDeletesOnlyWhatThePreviewPinned(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	closing, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closing.Rollback(context.Background())
	if _, err := closing.Exec(t.Context(),
		`UPDATE issue SET status = 'done', updated_at = now() WHERE id = $1`, f.openIssue); err != nil {
		t.Fatal(err)
	}

	previewID, preview := previewOne(t, f.workspaceID, 30)
	if err := closing.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `UPDATE attachment SET issue_id = $2, comment_id = $3 WHERE id = $1`,
		f.draft, f.doneIssue, f.doneComment)

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != preview.AttachmentCount || result.FreedBytes != preview.TotalBytes || result.RemainingCount != 0 {
		t.Fatalf("cleanup = %+v, want exactly the previewed %+v", result, preview)
	}
	if got := remainingAttachmentIDs(t, f.workspaceID); len(got) != len(f.kept) {
		t.Fatalf("remaining = %d attachments, want the %d kept ones", len(got), len(f.kept))
	}
}

// A pinned attachment whose issue is reopened before the cleanup runs stays.
func TestStorageCleanupRechecksPinnedAttachments(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	previewID, _ := previewOne(t, f.workspaceID, 30)
	dbfx.Exec(t, `UPDATE issue SET status = 'in_progress' WHERE id = $1`, f.doneIssue)

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
	// done.png, done-comment.png and done-comment-only.png belong to the
	// reopened issue; cancelled.png and shipped.png go.
	if result.DeletedCount != 2 || result.FreedBytes != 700 || result.RemainingCount != 0 {
		t.Fatalf("cleanup = %+v, want the 2 attachments of still-closed issues", result)
	}
}

// A row another writer holds is skipped, not waited for, and the response
// says so instead of reporting the cleanup complete.
func TestStorageCleanupReportsRowsItSkipped(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)

	previewID, preview := previewOne(t, f.workspaceID, 30)

	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM attachment WHERE id = $1 FOR UPDATE`, f.deletable[0]); err != nil {
		t.Fatal(err)
	}

	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != preview.AttachmentCount-1 || result.HasMore || result.RemainingCount != 1 {
		t.Fatalf("cleanup = %+v, want all but the locked row deleted and 1 remaining", result)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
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

	previewID, _ := previewOne(t, f.workspaceID, 30)
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK)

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

// A comment attachment that names no issue still refreshes its comment's
// issue when it is the only file deleted there.
func TestStorageCleanupRefreshesTheIssueOfACommentOnlyAttachment(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)
	dbfx.Exec(t, `DELETE FROM attachment WHERE workspace_id = $1 AND id <> $2`, f.workspaceID, f.commentOnly)

	var before int64
	if err := testPool.QueryRow(context.Background(), `SELECT revision FROM issue WHERE id = $1`, f.doneIssue).Scan(&before); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var changed []string
	testHandler.Bus.Subscribe(protocol.EventIssueAttachmentsChanged, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		if e.WorkspaceID != f.workspaceID || payload == nil {
			return
		}
		mu.Lock()
		changed = append(changed, payload["issue_id"].(string))
		mu.Unlock()
	})

	previewID, _ := previewOne(t, f.workspaceID, 30)
	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, previewID, 30).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 1 {
		t.Fatalf("cleanup = %+v, want the comment attachment deleted", result)
	}
	var after int64
	if err := testPool.QueryRow(context.Background(), `SELECT revision FROM issue WHERE id = $1`, f.doneIssue).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before+1 {
		t.Fatalf("issue revision = %d, want %d", after, before+1)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(changed) != 1 || changed[0] != f.doneIssue {
		t.Fatalf("issue_attachments:changed = %v, want only %s", changed, f.doneIssue)
	}
}

// A guest can detach a file from a comment and attach the same upload to a
// comment on another closed issue. The preview pinned it under the first
// owner, so the cleanup leaves it.
func TestStorageCleanupKeepsAnAttachmentMovedToAnotherClosedIssue(t *testing.T) {
	f := newCleanupFixture(t)
	useMockStorage(t)
	fx := testutil.New(testPool, f.workspaceID, testUserID)
	user := fx.User(t, "Guest", uuid.NewString()+"@example.test")
	fx.Member(t, f.workspaceID, user, "guest")
	project := fx.Project(t, "Shared")
	fx.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": f.workspaceID, "project_id": project, "user_id": user}, "project_id=$1 AND user_id=$2", project, user)
	other := fx.Issue(t, "Other", testutil.Cols{"status": "done", "project_id": project})
	dbfx.Exec(t, "UPDATE issue SET project_id=$2 WHERE id=$1", f.doneIssue, project)
	from := fx.Comment(t, f.doneIssue, "Original", testutil.Cols{"author_id": user})
	to := fx.Comment(t, other, "New owner", testutil.Cols{"author_id": user})
	file := f.deletable[1]
	dbfx.Exec(t, "UPDATE attachment SET uploader_id=$2,comment_id=$3 WHERE id=$1", file, user, from)
	id, summary := previewOne(t, f.workspaceID, 30)
	edit := func(comment, text string, files []string) {
		t.Helper()
		req := withGuestCapability(asUser(newRequest(http.MethodPut, "/api/comments/"+comment, map[string]any{"content": text, "attachment_ids": files}), user))
		req.Header.Set("X-Workspace-ID", f.workspaceID)
		testutil.Call(t, testHandler.UpdateComment, withURLParam(req, "commentId", comment)).Want(http.StatusOK)
	}
	edit(from, "Original", []string{})
	edit(to, "New owner", []string{file})
	if dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id=$1 AND issue_id=$2 AND comment_id=$3", file, other, to) != 1 {
		t.Fatal("attachment not moved")
	}
	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, id, 30).Want(http.StatusOK).JSON(&result)
	if dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id=$1", file) != 1 {
		t.Errorf("deleted file moved to another closed issue: preview=%+v result=%+v", summary, result)
	}
}

// The run measures the age from the preview time in UTC, as the preview did.
// Only meaningful where the local offset changed by an hour over the last 180
// days (e.g. TZ=Australia/Sydney in December); skipped elsewhere.
func TestStorageCleanupCutoffIgnoresDaylightSaving(t *testing.T) {
	now := time.Now()
	cutoff := now.UTC().AddDate(0, 0, -180)
	if now.AddDate(0, 0, -180).Sub(cutoff) != time.Hour {
		t.Skip("requires a DST transition across the selected age")
	}
	f := newCleanupFixture(t)
	useMockStorage(t)
	dbfx.Exec(t, "UPDATE attachment SET created_at=$2 WHERE id=$1", f.deletable[0], cutoff.Add(30*time.Minute))
	dbfx.Exec(t, "UPDATE attachment SET created_at=$2 WHERE id=$1", f.deletable[1], cutoff.Add(-time.Hour))
	var preview StorageCleanupPreviewResponse
	previewStorageCleanup(t, f.workspaceID, 7, 30, 90, 180).Want(http.StatusOK).JSON(&preview)
	if preview.Options[3].AttachmentCount != 1 {
		t.Fatalf("preview = %+v", preview)
	}
	var result StorageCleanupResponse
	runStorageCleanup(t, f.workspaceID, preview.PreviewID, 180).Want(http.StatusOK).JSON(&result)
	if result.DeletedCount != 1 || result.FreedBytes != preview.Options[3].TotalBytes {
		t.Errorf("cutoff changed: preview=%+v result=%+v", preview.Options[3], result)
	}
}

// A preview can finish reading candidates before teardown but reach its
// insert after teardown commits. No new preview should survive that ordering.
func TestStorageCleanupPreviewAfterWorkspaceDeletionWritesNothing(t *testing.T) {
	ctx := t.Context()
	wsID := memberLimitWorkspace(t, 0)
	ws := parseUUID(wsID)
	dbfx.Cleanup(t, "DELETE FROM storage_cleanup_preview WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM storage_cleanup_preview_attachment WHERE workspace_id=$1", ws)
	candidates := []db.ListStorageCleanupCandidatesRow{{ID: parseUUID(uuid.NewString())}}
	if err := testHandler.deleteWorkspaceData(ctx, ws, testUserID); err != nil {
		t.Fatal(err)
	}
	saved, err := testHandler.saveStorageCleanupPreview(ctx, ws, parseUUID(uuid.NewString()), parseUUID(testUserID), time.Now().UTC(), candidates)
	if err != nil || saved {
		t.Fatalf("save after teardown = %v, %v; want nothing saved", saved, err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM storage_cleanup_preview WHERE workspace_id=$1", ws) != 0 {
		t.Error("preview inserted after workspace teardown")
	}
	if dbfx.Count(t, "SELECT count(*) FROM storage_cleanup_preview_attachment WHERE workspace_id=$1", ws) != 0 {
		t.Error("preview attachments inserted after workspace teardown")
	}
}
