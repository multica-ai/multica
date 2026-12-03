package handler

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDocUploadsReturnPrivateURLs(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("LOCAL_UPLOAD_DIR", t.TempDir())
	t.Setenv("LOCAL_UPLOAD_BASE_URL", "https://files.example.test")
	h := *testHandler
	h.Storage = storage.NewLocalStorageFromEnv()
	doc := createDocForTest(t)
	var att AttachmentResponse
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, doc.ID, nil)).Want(http.StatusOK).JSON(&att)
	if att.URL != att.MarkdownURL || !strings.Contains(att.URL, "/api/attachments/") {
		t.Fatalf("doc upload must expose the authenticated attachment URL: %+v", att)
	}
	testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
}

func TestDocAttachmentsKeepAvatarBoundary(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	withAvatarStorage(t, &mockStorageNoCdn{}, "")
	for _, adopted := range []bool{false, true} {
		t.Run(fmt.Sprint(adopted), func(t *testing.T) {
			key := seedAvatarObject(t, avatarObjectOpts{})
			id, ok := attachmentIDFromStorageKey(key)
			if !ok {
				t.Fatal("fixture storage key has no attachment ID")
			}
			if adopted {
				var doc DocResponse
				testutil.Call(t, testHandler.CreateDoc, newRequest("POST", "/api/docs", map[string]any{"title": "Own image", "attachment_ids": []string{uuidToString(id)}})).Want(http.StatusCreated).JSON(&doc)
				t.Cleanup(func() {
					testutil.Call(t, testHandler.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
				})
			} else {
				doc := createDocForTest(t)
				dbfx.Exec(t, `UPDATE attachment SET doc_id=$1 WHERE id=$2`, doc.ID, id)
			}
			if response := serveAvatarRequest(t, signAvatarKey(key), key); response.Code != http.StatusNotFound {
				t.Fatalf("doc-owned image avatar response = %d, want 404", response.Code)
			}
		})
	}
}

func docFileRequest(t *testing.T, id string, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("document-owned bytes")); err != nil {
		t.Fatal(err)
	}
	for name, value := range fields {
		if err := form.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/docs/"+id+"/attachments", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-User-ID", testUserID)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	return withURLParam(req, "id", id)
}

func TestDocAttachmentLifetimeAndOwnerIsolation(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler
	store := &mockStorage{}
	h.Storage = store
	doc := createDocForTest(t)
	var att AttachmentResponse
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, doc.ID, nil)).Want(http.StatusOK).JSON(&att)
	var owner string
	if err := testPool.QueryRow(t.Context(), `SELECT doc_id::text FROM attachment WHERE id = $1`, att.ID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != doc.ID {
		t.Fatalf("owner = %s, want doc %s", owner, doc.ID)
	}
	issueID := dbfx.Issue(t, "Unrelated source")
	testutil.Call(t, h.DeleteIssue, withURLParam(newRequest("DELETE", "/api/issues/"+issueID, nil), "id", issueID)).Want(http.StatusNoContent)
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND doc_id=$2`, att.ID, doc.ID); got != 1 {
		t.Fatal("unrelated issue deletion removed the doc's attachment")
	}
	testutil.Call(t, h.UpdateDoc, withURLParam(newRequest("PATCH", "/api/docs/"+doc.ID, map[string]any{"base_revision": 1, "content": "Changed"}), "id", doc.ID)).Want(http.StatusOK)
	testutil.Call(t, h.UpdateDoc, withURLParam(newRequest("PATCH", "/api/docs/"+doc.ID, map[string]any{"base_revision": 2, "action": "restore", "action_ref": 1}), "id", doc.ID)).Want(http.StatusOK)
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND doc_id=$2`, att.ID, doc.ID); got != 1 {
		t.Fatal("doc edits/restore removed its attachment")
	}
	testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1`, att.ID); got != 0 {
		t.Fatal("deleted doc retained attachment metadata")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.files) != 0 {
		t.Fatalf("deleted doc retained stored bytes: %d objects", len(store.files))
	}
}

func TestDocUploadsRejectOtherOwnersAndInvalidDocs(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler
	store := &mockStorage{}
	h.Storage = store
	doc := createDocForTest(t)
	for _, field := range []string{"doc_id", "issue_id", "comment_id", "chat_session_id", "task_id"} {
		t.Run(field, func(t *testing.T) {
			testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, doc.ID, map[string]string{field: doc.ID})).Want(http.StatusBadRequest)
		})
	}
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, "not-a-uuid", nil)).Want(http.StatusBadRequest)
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, "00000000-0000-4000-8000-000000000001", nil)).Want(http.StatusForbidden)
	guest := dbfx.User(t, "Guest", fmt.Sprintf("doc-guest-%s@example.test", uuid.NewString()))
	dbfx.Member(t, testWorkspaceID, guest, "guest")
	guestRequest := docFileRequest(t, doc.ID, nil)
	guestRequest.Header.Set("X-User-ID", guest)
	testutil.Call(t, h.UploadDocAttachment, guestRequest).Want(http.StatusForbidden)
	otherWorkspace := dbfx.Workspace(t, "Other", "doc-owner-"+uuid.NewString())
	dbfx.Member(t, otherWorkspace, testUserID, "member")
	foreignRequest := docFileRequest(t, doc.ID, nil)
	foreignRequest.Header.Set("X-Workspace-ID", otherWorkspace)
	testutil.Call(t, h.UploadDocAttachment, foreignRequest).Want(http.StatusForbidden)
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.files) != 0 {
		t.Fatal("refused doc uploads stored bytes")
	}
}

type pausedDocUploadStorage struct {
	*mockStorage
	stored  chan struct{}
	release chan struct{}
}

func (s *pausedDocUploadStorage) Upload(ctx context.Context, key string, data []byte, contentType, filename string) (string, error) {
	link, err := s.mockStorage.Upload(ctx, key, data, contentType, filename)
	if err != nil {
		return "", err
	}
	close(s.stored)
	select {
	case <-s.release:
		return link, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestDocDeletedDuringUploadLeavesNoAttachmentOrBytes(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	store := &pausedDocUploadStorage{mockStorage: &mockStorage{}, stored: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(store.release) }) }
	t.Cleanup(release)
	h := *testHandler
	h.Storage = store
	doc := createDocForTest(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	request := withURLParam(docFileRequest(t, doc.ID, nil).WithContext(ctx), "id", doc.ID)
	go func() {
		response := httptest.NewRecorder()
		h.UploadDocAttachment(response, request)
		done <- response
	}()
	select {
	case <-store.stored:
	case <-time.After(3 * time.Second):
		t.Fatal("upload did not reach storage")
	}
	testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
	release()
	select {
	case response := <-done:
		if response.Code != http.StatusForbidden {
			t.Fatalf("upload after doc deletion = %d: %s", response.Code, response.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("upload did not finish after doc deletion")
	}
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE doc_id=$1`, doc.ID); got != 0 {
		t.Fatal("upload left metadata for a deleted doc")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.files) != 0 {
		t.Fatal("upload left bytes for a deleted doc")
	}
}

func TestCreateDocAdoptsOnlyOwnDraftsAtomically(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	draft := unlinkedIssueAttachment(t, "")
	bound := unlinkedIssueAttachment(t, dbfx.Issue(t, "Source"))
	testutil.Call(t, testHandler.CreateDoc, newRequest("POST", "/api/docs", map[string]any{
		"title": "Atomic adoption", "attachment_ids": []string{draft, bound},
	})).Want(http.StatusBadRequest)
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND doc_id IS NULL`, draft); got != 1 {
		t.Fatal("rejected create adopted part of its attachments")
	}
	var doc DocResponse
	testutil.Call(t, testHandler.CreateDoc, newRequest("POST", "/api/docs", map[string]any{
		"title": "Own draft", "attachment_ids": []string{draft, draft},
	})).Want(http.StatusCreated).JSON(&doc)
	t.Cleanup(func() {
		testutil.Call(t, testHandler.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
	})
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND doc_id=$2`, draft, doc.ID); got != 1 {
		t.Fatal("create did not adopt its own draft")
	}
	issueID := dbfx.Issue(t, "Cannot steal doc file")
	linked, err := testHandler.Queries.LinkAttachmentsToIssue(t.Context(), db.LinkAttachmentsToIssueParams{WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(issueID), AttachmentIds: []pgtype.UUID{parseUUID(draft)}})
	if err != nil {
		t.Fatal(err)
	}
	if linked.LinkedCount != 0 {
		t.Fatal("issue write adopted a doc-owned file")
	}
}

func TestCreateDocRejectsAttachmentsItCannotAdopt(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	bound := unlinkedIssueAttachment(t, dbfx.Issue(t, "Attachment source"))
	other := dbfx.User(t, "Other uploader", fmt.Sprintf("doc-upload-%s@example.test", uuid.NewString()))
	foreign := dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "uploader_type": "member", "uploader_id": other,
		"filename": "notes.txt", "url": "https://example.test/notes.txt", "content_type": "text/plain", "size_bytes": 1,
	})
	for _, tc := range []struct{ name, id string }{
		{"bound", bound}, {"foreign uploader", foreign}, {"unknown", uuid.NewString()}, {"malformed", "not-a-uuid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := testutil.Call(t, testHandler.CreateDoc, newRequest("POST", "/api/docs", map[string]any{
				"title": "Must not adopt this file", "content": "A file", "attachment_ids": []string{tc.id},
			}))
			if response.Code == http.StatusCreated {
				var doc DocResponse
				response.JSON(&doc)
				t.Cleanup(func() {
					testutil.Call(t, testHandler.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
				})
			}
			response.Want(http.StatusBadRequest)
		})
	}
}
