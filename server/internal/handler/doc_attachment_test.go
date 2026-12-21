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

func TestDocAttachmentMarkdownUsesCurrentDocAccess(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler
	h.Storage = &mockStorage{}
	h.cfg.PublicURL = "https://app.example.test"
	upload := func(docID string) AttachmentResponse {
		t.Helper()
		var att AttachmentResponse
		testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, docID, nil)).Want(http.StatusOK).JSON(&att)
		want := "https://app.example.test/api/attachments/" + att.ID + "/download"
		if att.MarkdownURL != want {
			t.Errorf("Markdown URL = %q, want %q", att.MarkdownURL, want)
		}
		return att
	}
	draft := upload("")
	var doc DocResponse
	testutil.Call(t, h.CreateDoc, newRequest("POST", "/api/docs", map[string]any{
		"title": "Personal notes", "visibility": "private", "attachment_ids": []string{draft.ID},
	})).Want(http.StatusCreated).JSON(&doc)
	upload(doc.ID)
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
	path := "/api/docs/attachments"
	if id != "" {
		path = "/api/docs/" + id + "/attachments"
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", path, &body)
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

func TestDocAttachmentSurvivesCollaborativeIssueReference(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler
	store := &mockStorage{}
	h.Storage = store
	doc := createDocForTest(t)
	var att AttachmentResponse
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, doc.ID, nil)).Want(http.StatusOK).JSON(&att)
	issueID := dbfx.Issue(t, "Document file reference")
	issue := getIssueForTest(t, issueID)
	content := fmt.Sprintf("[Document file](/api/attachments/%s/download)", att.ID)
	if len(referencedAttachmentIDs(content)) != 1 {
		t.Fatal("fixture must contain a live-description attachment reference")
	}
	testutil.Call(t, h.StoreCollabIssue, withURLParam(newRequest("POST", "/internal/collab/issues/"+issueID+"/store", map[string]any{
		"base_revision": *issue.DescriptionRevision,
		"content":       content,
		"ystate":        "AQID",
		"contributors":  []DocContributor{{Type: "member", ID: testUserID}},
	}), "id", issueID)).Want(http.StatusOK)
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND doc_id=$2 AND issue_id IS NULL`, att.ID, doc.ID); got != 1 {
		t.Fatal("collaborative issue reference adopted the document's attachment")
	}
	testutil.Call(t, h.DeleteIssue, withURLParam(newRequest("DELETE", "/api/issues/"+issueID, nil), "id", issueID)).Want(http.StatusNoContent)
	if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id=$1 AND doc_id=$2`, att.ID, doc.ID); got != 1 {
		t.Fatal("issue deletion removed the referenced document's attachment")
	}
	store.mu.Lock()
	stored := len(store.files)
	store.mu.Unlock()
	if stored != 1 {
		t.Fatalf("stored document files after issue deletion = %d, want 1", stored)
	}
	testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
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
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, "00000000-0000-4000-8000-000000000001", nil)).Want(http.StatusNotFound)
	guest := dbfx.User(t, "Guest", fmt.Sprintf("doc-guest-%s@example.test", uuid.NewString()))
	dbfx.Member(t, testWorkspaceID, guest, "guest")
	guestRequest := docFileRequest(t, doc.ID, nil)
	guestRequest.Header.Set("X-User-ID", guest)
	testutil.Call(t, h.UploadDocAttachment, guestRequest).Want(http.StatusForbidden)
	otherWorkspace := dbfx.Workspace(t, "Other", "doc-owner-"+uuid.NewString())
	dbfx.Member(t, otherWorkspace, testUserID, "member")
	foreignRequest := docFileRequest(t, doc.ID, nil)
	foreignRequest.Header.Set("X-Workspace-ID", otherWorkspace)
	testutil.Call(t, h.UploadDocAttachment, foreignRequest).Want(http.StatusNotFound)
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

func TestDocAttachmentFollowsVisibility(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler
	h.Storage = &mockStorage{}
	doc := createDocForTest(t)
	peer := dbfx.User(t, "Member", "doc-reader-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, testWorkspaceID, peer, "member")
	upload := func() *http.Request {
		req := docFileRequest(t, doc.ID, nil)
		req.Header.Set("X-User-ID", peer)
		return req
	}
	var att AttachmentResponse
	testutil.Call(t, h.UploadDocAttachment, upload()).Want(http.StatusOK).JSON(&att)
	file := func(user, method string) *http.Request {
		return withURLParam(newRequestAs(user, method, "/api/attachments/"+att.ID, nil), "id", att.ID)
	}
	move := func(visibility string) {
		req := newRequest("POST", "/api/docs/"+doc.ID+"/move", map[string]any{"visibility": visibility})
		testutil.Call(t, h.MoveDoc, withURLParam(req, "id", doc.ID)).Want(http.StatusOK)
	}
	// Even the uploader cannot discard a file referenced by a doc version.
	testutil.Call(t, h.DeleteAttachment, file(peer, "DELETE")).Want(http.StatusNotFound)
	move("private")
	testutil.Call(t, h.UploadDocAttachment, upload()).Want(http.StatusNotFound)
	testutil.Call(t, h.GetAttachmentByID, file(peer, "GET")).Want(http.StatusNotFound)
	testutil.Call(t, h.DownloadAttachment, file(peer, "GET")).Want(http.StatusNotFound)
	testutil.Call(t, h.GetAttachmentByID, file(testUserID, "GET")).Want(http.StatusOK)
	testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, doc.ID, nil)).Want(http.StatusOK)
	move("workspace")
	testutil.Call(t, h.GetAttachmentByID, file(peer, "GET")).Want(http.StatusOK)
	testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
}

func TestDocChangesDuringUploadLeaveNoAttachmentOrBytes(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	for _, change := range []string{"delete", "make private"} {
		t.Run(change, func(t *testing.T) {
			store := &pausedDocUploadStorage{mockStorage: &mockStorage{}, stored: make(chan struct{}), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(store.release) })
			t.Cleanup(release)
			h := *testHandler
			h.Storage = store
			doc := createDocForTest(t)
			peer := dbfx.User(t, "Member", "doc-writer-"+uuid.NewString()+"@example.test")
			dbfx.Member(t, testWorkspaceID, peer, "member")
			request := docFileRequest(t, doc.ID, nil)
			request.Header.Set("X-User-ID", peer)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				response := httptest.NewRecorder()
				h.UploadDocAttachment(response, request)
				done <- response
			}()
			select {
			case <-store.stored:
			case response := <-done:
				t.Fatalf("upload returned before storage: %d %s", response.Code, response.Body.String())
			}
			if change == "delete" {
				testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
			} else {
				req := newRequest("POST", "/api/docs/"+doc.ID+"/move", map[string]any{"visibility": "private"})
				testutil.Call(t, h.MoveDoc, withURLParam(req, "id", doc.ID)).Want(http.StatusOK)
			}
			release()
			if response := <-done; response.Code != http.StatusNotFound {
				t.Fatalf("upload after %s = %d: %s", change, response.Code, response.Body.String())
			}
			if got := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE doc_id=$1`, doc.ID); got != 0 {
				t.Fatal("refused upload left attachment metadata")
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			if len(store.files) != 0 {
				t.Fatal("refused upload left stored bytes")
			}
		})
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

func TestDocAttachmentDraftCleanupOnlyDiscardsOwnUnboundFiles(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	h := *testHandler
	store := &mockStorage{}
	h.Storage = store
	upload := func() string {
		t.Helper()
		var att AttachmentResponse
		testutil.Call(t, h.UploadDocAttachment, docFileRequest(t, "", nil)).Want(http.StatusOK).JSON(&att)
		return att.ID
	}
	discard := func(id, user string, want int) {
		t.Helper()
		req := newRequestAs(user, http.MethodDelete, "/api/docs/attachments/"+id, nil)
		testutil.Call(t, h.DiscardDocAttachmentDraft, withURLParam(req, "id", id)).Want(want)
	}
	other := dbfx.User(t, "Other", "other-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	draft, adopted := upload(), upload()
	discard(draft, other, http.StatusNotFound)
	discard(draft, testUserID, http.StatusNoContent)
	discard(draft, testUserID, http.StatusNotFound)
	var doc DocResponse
	testutil.Call(t, h.CreateDoc, newRequest("POST", "/api/docs", map[string]any{
		"title": "Retain adopted file", "attachment_ids": []string{adopted},
	})).Want(http.StatusCreated).JSON(&doc)
	t.Cleanup(func() {
		testutil.Call(t, h.DeleteDoc, withURLParam(newRequest("DELETE", "/api/docs/"+doc.ID, nil), "id", doc.ID)).Want(http.StatusNoContent)
	})
	discard(adopted, testUserID, http.StatusNotFound)
	discard(unlinkedIssueAttachment(t, dbfx.Issue(t, "Issue file")), testUserID, http.StatusNotFound)
	if dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id=$1", draft) != 0 ||
		dbfx.Count(t, "SELECT count(*) FROM attachment WHERE id=$1 AND doc_id=$2", adopted, doc.ID) != 1 {
		t.Fatal("unexpected attachment rows after draft cleanup")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.files) != 1 {
		t.Fatalf("stored files = %d, want the adopted file only", len(store.files))
	}
}
