package handler

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// failingDeleteStorage is a local store whose prefix deletes always fail.
type failingDeleteStorage struct{ *storage.LocalStorage }

func (failingDeleteStorage) DeleteObjects(context.Context, []string) error {
	return errors.New("object store unavailable")
}

// workspaceObjectsFixture is a workspace the test user owns, with a local
// store and purger installed on testHandler for the test's duration.
type workspaceObjectsFixture struct {
	wsID  string
	dir   string
	store *storage.LocalStorage
}

func newWorkspaceObjectsFixture(t *testing.T, slug string, purgeStore func(*storage.LocalStorage) storage.PrefixStorage) *workspaceObjectsFixture {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("LOCAL_UPLOAD_DIR", dir)
	t.Setenv("LOCAL_UPLOAD_BASE_URL", "")
	store := storage.NewLocalStorageFromEnv()
	origStorage, origPurger, origSigner := testHandler.Storage, testHandler.WorkspaceObjectPurger, testHandler.CFSigner
	testHandler.Storage, testHandler.CFSigner = store, nil
	testHandler.WorkspaceObjectPurger = &service.WorkspaceObjectPurger{Queries: testHandler.Queries, Storage: purgeStore(store)}
	t.Cleanup(func() {
		testHandler.Storage, testHandler.WorkspaceObjectPurger, testHandler.CFSigner = origStorage, origPurger, origSigner
	})

	_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE slug = $1`, slug)
	var wsID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description) VALUES ('Object Teardown', $1, '') RETURNING id
	`, slug).Scan(&wsID); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, wsID)
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, wsID)
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, testUserID); err != nil {
		t.Fatalf("create owner member: %v", err)
	}
	return &workspaceObjectsFixture{wsID: wsID, dir: dir, store: store}
}

// upload sends a file through UploadFile, the path issue, comment, chat and
// doc editors all use, and returns the attachment id.
func (f *workspaceObjectsFixture) upload(t *testing.T, filename string, data []byte, fields map[string]string) string {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for k, v := range fields {
		writer.WriteField(k, v)
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	part.Write(data)
	writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-User-ID", testUserID)
	req.Header.Set("X-Workspace-ID", f.wsID)
	var resp AttachmentResponse
	testutil.Call(t, testHandler.UploadFile, req).Want(http.StatusOK).JSON(&resp)
	return resp.ID
}

func (f *workspaceObjectsFixture) waitForFile(t *testing.T, key string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(f.dir, key)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was never stored", key)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f *workspaceObjectsFixture) filesUnder(t *testing.T, prefix string) []string {
	t.Helper()
	var files []string
	root := filepath.Join(f.dir, prefix)
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(f.dir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files
}

func (f *workspaceObjectsFixture) deleteWorkspace(t *testing.T) {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.DeleteWorkspace(w, withURLParam(newRequest(http.MethodDelete, "/api/workspaces/"+f.wsID, nil), "id", f.wsID))
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteWorkspace: expected 204, got %d: %s", w.Code, w.Body.String())
	}
}

func TestDeleteWorkspace_DeletesStoredObjects(t *testing.T) {
	f := newWorkspaceObjectsFixture(t, "handler-tests-delete-objects",
		func(s *storage.LocalStorage) storage.PrefixStorage { return s })
	prefix := storage.WorkspacePrefix(f.wsID)

	issueID := dbfx.Issue(t, "Teardown issue", testutil.Cols{"workspace_id": f.wsID})
	commentID := dbfx.Comment(t, issueID, "teardown comment", testutil.Cols{"workspace_id": f.wsID})
	issueImage := f.upload(t, "shot.jpg", testJPEG(t, 2400, 1800), map[string]string{"issue_id": issueID})
	f.upload(t, "log.txt", []byte("comment file"), map[string]string{"issue_id": issueID, "comment_id": commentID})
	// Chat and doc editors upload before their message or doc exists.
	f.upload(t, "draft.pdf", []byte("unbound file"), nil)
	// The upload pre-renders the image's thumbnail in the background.
	f.waitForFile(t, prefix+issueImage+".jpg.thumb")
	// Objects other paths write under the same prefix.
	for _, key := range []string{prefix + "source-context/clone.txt", prefix + "slack/installation/media"} {
		if _, err := f.store.Upload(context.Background(), key, []byte("x"), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	otherKey := storage.WorkspacePrefix(testWorkspaceID) + "kept.txt"
	if _, err := f.store.Upload(context.Background(), otherKey, []byte("x"), "", ""); err != nil {
		t.Fatal(err)
	}
	if n := len(f.filesUnder(t, prefix)); n < 6 {
		t.Fatalf("fixture stored %d files under the workspace, want at least 6", n)
	}

	f.deleteWorkspace(t)

	if left := f.filesUnder(t, prefix); len(left) != 0 {
		t.Fatalf("workspace delete left stored objects: %v", left)
	}
	if _, err := os.Stat(filepath.Join(f.dir, otherKey)); err != nil {
		t.Fatalf("another workspace's object was deleted: %v", err)
	}
	// The row stays for the later re-delete pass.
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_object_purge WHERE workspace_id = $1 AND passes_done = 1 AND lease_token IS NULL`, f.wsID); n != 1 {
		t.Fatalf("purge row after the first pass: got %d matching rows, want 1", n)
	}
}

func TestDeleteWorkspace_LeavesFailedObjectPurgeForRetry(t *testing.T) {
	f := newWorkspaceObjectsFixture(t, "handler-tests-delete-objects-retry",
		func(s *storage.LocalStorage) storage.PrefixStorage { return failingDeleteStorage{s} })
	prefix := storage.WorkspacePrefix(f.wsID)
	f.upload(t, "draft.pdf", []byte("unbound file"), nil)

	// A storage outage does not fail the delete; the purge waits for a retry.
	f.deleteWorkspace(t)

	if n := dbfx.Count(t, `
		SELECT count(*) FROM workspace_object_purge
		WHERE workspace_id = $1 AND passes_done = 0 AND lease_token IS NULL
		  AND last_error IS NOT NULL AND next_attempt_at > now()`, f.wsID); n != 1 {
		t.Fatalf("failed purge was not released for retry: got %d matching rows, want 1", n)
	}
	if n := len(f.filesUnder(t, prefix)); n == 0 {
		t.Fatal("objects vanished although every delete failed")
	}

	if _, err := testPool.Exec(context.Background(), `UPDATE workspace_object_purge SET next_attempt_at = now() WHERE workspace_id = $1`, f.wsID); err != nil {
		t.Fatal(err)
	}
	if !(&service.WorkspaceObjectPurger{Queries: testHandler.Queries, Storage: f.store}).PurgeNow(context.Background(), parseUUID(f.wsID)) {
		t.Fatal("retry pass did not run")
	}
	if left := f.filesUnder(t, prefix); len(left) != 0 {
		t.Fatalf("retry left stored objects: %v", left)
	}
}
