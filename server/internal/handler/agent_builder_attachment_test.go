package handler

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestBuilderChatAttachmentDelivery(t *testing.T) {
	_, runtimeID, daemonID := createRuntimeGuardAgent(t, context.Background())
	session := newBuilderSession(t)
	if w := switchBuilderRuntime(t, session.SessionID, runtimeID); w.Code != http.StatusOK {
		t.Fatalf("switch builder runtime: %d %s", w.Code, w.Body.String())
	}
	previous := testHandler.Storage
	testHandler.Storage = &mockStorageNoCdn{}
	t.Cleanup(func() { testHandler.Storage = previous })

	// A small reference image has no thumbnail. A resend still needs the
	// original bytes, even on deployments where /download redirects to storage.
	image := makeLargeTestPNG(t, 32, 16)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "workflow.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(image); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("chat_session_id", session.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
	upload.Header.Set("Content-Type", writer.FormDataContentType())
	upload.Header.Set("X-User-ID", testUserID)
	upload.Header.Set("X-Workspace-ID", testWorkspaceID)
	var file AttachmentResponse
	testutil.Call(t, testHandler.UploadFile, upload).Want(http.StatusOK).JSON(&file)
	if w := originalRequest(t, file.ID); w.Code != http.StatusNotFound {
		t.Fatalf("unbound draft should not be available for resend: %d", w.Code)
	}

	content := "MULTICA_AGENT_BUILDER_INPUT\n" + `{"user_request":"Use ![workflow](` + file.MarkdownURL + `)","current_draft":{"name":"Reviewer"}}`
	send := newRequest(http.MethodPost, "/api/chat/sessions/"+session.SessionID+"/messages", map[string]any{
		"content": content, "attachment_ids": []string{file.ID},
	})
	send = withChatTestWorkspaceCtx(t, withURLParam(send, "sessionId", session.SessionID))
	var sent SendChatMessageResponse
	testutil.Call(t, testHandler.SendChatMessage, send).Want(http.StatusCreated).JSON(&sent)
	if len(sent.AttachmentIDs) != 1 || sent.AttachmentIDs[0] != file.ID {
		t.Fatalf("bound ids = %v, want %s", sent.AttachmentIDs, file.ID)
	}
	history := fetchChatMessagesPageForTest(t, session.SessionID, nil).Messages
	if len(history) != 1 || history[0].Content != content || len(history[0].Attachments) != 1 || history[0].Attachments[0].ID != file.ID {
		t.Fatalf("unexpected builder history: %+v", history)
	}
	var claim claimAttachmentsResponse
	claimForRuntimeExpecting(t, testHandler, runtimeID, daemonID, http.StatusOK).JSON(&claim)
	if claim.Task == nil || claim.Task.ChatMessage != content || len(claim.Task.ChatMessageAttachments) != 1 ||
		claim.Task.ChatMessageAttachments[0].ID != file.ID || claim.Task.ChatMessageAttachments[0].Filename != file.Filename {
		t.Fatalf("unexpected builder claim: %+v", claim.Task)
	}
	other := dbfx.User(t, "Other member", "builder-reader@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	read := newRequestAs(other, http.MethodGet, "/api/attachments/"+file.ID+"/original", nil)
	testutil.Call(t, testHandler.GetAttachmentOriginal, withURLParam(read, "id", file.ID)).Want(http.StatusNotFound)
	if w := originalRequest(t, file.ID); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), image) {
		t.Fatalf("could not read the original for resend: %d", w.Code)
	}
}
