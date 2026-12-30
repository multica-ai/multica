package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestProjectChatAttachmentPrivacy_DraftRemovedSentFailedAndRevoked covers
// MUL-12470 end-to-end across both standalone `new_project` and full
// `multica_v1` flag modes:
//   - Uploader B in a private project uploads draft files with chat_session_id
//     (text, binary zip, large PNG with thumbnail).
//   - Before send (selected unsent draft), after composer removal (unsent),
//     after send failure/cancellation & retry, and after normal send:
//       * Uploader B (while holding project access) can read/download/preview.
//       * Same-project member A gets 404 across every attachment endpoint and
//         cannot delete B's draft even as workspace admin/owner.
//       * Non-project workspace member C gets 404 across every endpoint.
//       * Neither A, B, nor C can link the draft to a shared issue, comment,
//         another chat session, or publish it as an avatar.
//   - After B loses access to the private project:
//       * B immediately gets 404 on every endpoint for unsent, removed, and
//         sent attachments, and cannot upload new drafts to that chat.
//   - Ordinary chat uploads and shared issue/comment attachments remain intact.
func TestProjectChatAttachmentPrivacy_DraftRemovedSentFailedAndRevoked(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	modes := []struct {
		name       string
		newProject bool
		multicaV1  bool
	}{
		{name: "new_project_only", newProject: true, multicaV1: false},
		{name: "multica_v1", newProject: false, multicaV1: true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			runProjectChatAttachmentPrivacyMatrix(t, mode.newProject, mode.multicaV1)
		})
	}
}

func runProjectChatAttachmentPrivacyMatrix(t *testing.T, newProject, multicaV1 bool) {
	t.Helper()
	h, _, _ := newWorkspaceFlagHandler(t, newProject, multicaV1)
	t.Setenv("LOCAL_UPLOAD_DIR", t.TempDir())
	t.Setenv("LOCAL_UPLOAD_BASE_URL", "")
	h.Storage = storage.NewLocalStorageFromEnv()

	suffix := time.Now().UnixNano()
	memberB := createWorkspaceMemberUser(t, "Member B", fmt.Sprintf("proj-att-b-%d@example.test", suffix))
	outsiderC := createWorkspaceMemberUser(t, "Outsider C", fmt.Sprintf("proj-att-c-%d@example.test", suffix))

	rtA := dbfx.Runtime(t, fmt.Sprintf("rt-a-%d", suffix), testutil.Cols{"owner_id": testUserID, "status": "online"})
	leadA := dbfx.Agent(t, fmt.Sprintf("Lead A %d", suffix), rtA, testutil.Cols{"owner_id": testUserID, "visibility": "private"})
	rtB := dbfx.Runtime(t, fmt.Sprintf("rt-b-%d", suffix), testutil.Cols{"owner_id": memberB, "status": "online"})
	leadB := dbfx.Agent(t, fmt.Sprintf("Lead B %d", suffix), rtB, testutil.Cols{"owner_id": memberB, "visibility": "private"})

	// Create private project with A (testUserID) and B (memberB); C is excluded.
	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         fmt.Sprintf("Private Pilot %d", suffix),
		"visibility":    projectaccess.VisibilityPrivate,
		"member_ids":    []string{testUserID, memberB},
		"lead_agent_id": leadA,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)

	// Member B picks their own Lead Agent to initialize their private project chat.
	var projB ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPut, "/api/projects/"+project.ID, map[string]any{
		"lead_agent_id": leadB,
	}), memberB), "id", project.ID)).Want(http.StatusOK).JSON(&projB)
	if projB.ChatSessionID == nil || *projB.ChatSessionID == "" {
		t.Fatal("expected member B project chat_session_id")
	}
	sessionB := *projB.ChatSessionID
	cleanupProjectChat(t, sessionB)

	upload := func(userID, filename string, content []byte, fields map[string]string) (*httptest.ResponseRecorder, AttachmentResponse) {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, err := w.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		w.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("X-User-ID", userID)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		req = withMemberEvalCtx(t, req, userID)
		rec := httptest.NewRecorder()
		h.UploadFile(rec, req)
		var resp AttachmentResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode upload response: %v (%s)", err, rec.Body.String())
			}
			t.Cleanup(func() {
				_, _ = testPool.Exec(context.Background(), `DELETE FROM attachment WHERE id = $1`, resp.ID)
			})
		}
		return rec, resp
	}

	assertAccess := func(stage, attID, userID string, wantCode int, wantBody string, checkText, checkBinary, checkThumb bool) {
		t.Helper()
		call := func(endpoint string, fn http.HandlerFunc, path string, withWorkspace bool) *httptest.ResponseRecorder {
			req := newRequestAs(userID, http.MethodGet, path, nil)
			if !withWorkspace {
				req.Header.Del("X-Workspace-ID")
			}
			req = withURLParam(withMemberEvalCtx(t, req, userID), "id", attID)
			rec := httptest.NewRecorder()
			fn(rec, req)
			if rec.Code != wantCode {
				t.Errorf("[%s] %s user=%s got %d, want %d (body=%s)", stage, endpoint, userID, rec.Code, wantCode, rec.Body.String())
			}
			return rec
		}

		call("GET /api/attachments/{id}", h.GetAttachmentByID, "/api/attachments/"+attID, true)
		call("GET /api/attachments/{id}/download-metadata", h.GetAttachmentForDownload, "/api/attachments/"+attID+"/download-metadata", false)
		dl := call("GET /api/attachments/{id}/download", h.DownloadAttachment, "/api/attachments/"+attID+"/download", false)
		if wantCode == http.StatusOK && wantBody != "" && dl.Body.String() != wantBody {
			t.Errorf("[%s] download body = %q, want %q", stage, dl.Body.String(), wantBody)
		}
		if checkText {
			txt := call("GET /api/attachments/{id}/content", h.GetAttachmentContent, "/api/attachments/"+attID+"/content", true)
			if wantCode == http.StatusOK && wantBody != "" && txt.Body.String() != wantBody {
				t.Errorf("[%s] content body = %q, want %q", stage, txt.Body.String(), wantBody)
			}
		}
		if checkBinary {
			call("GET /api/attachments/{id}/preview-binary", h.GetAttachmentBinaryPreview, "/api/attachments/"+attID+"/preview-binary", true)
		}
		if checkThumb {
			thumbRec := call("GET /api/attachments/{id}/thumbnail", h.GetAttachmentThumbnail, "/api/attachments/"+attID+"/thumbnail", false)
			if wantCode == http.StatusOK && thumbRec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("[%s] project chat thumbnail Cache-Control = %q, want no-store", stage, thumbRec.Header().Get("Cache-Control"))
			}
			call("GET /api/attachments/{id}/original", h.GetAttachmentOriginal, "/api/attachments/"+attID+"/original", false)
		}
	}

	assertDelete := func(stage, attID, userID string, wantCode int) {
		t.Helper()
		req := withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodDelete, "/api/attachments/"+attID, nil), userID), "id", attID)
		rec := httptest.NewRecorder()
		h.DeleteAttachment(rec, req)
		if rec.Code != wantCode {
			t.Errorf("[%s] DELETE /api/attachments/%s user=%s got %d, want %d (%s)", stage, attID, userID, rec.Code, wantCode, rec.Body.String())
		}
	}

	// 1. Other members cannot upload drafts into B's project chat session.
	for _, intruder := range []string{testUserID, outsiderC} {
		rec, _ := upload(intruder, "intrude.txt", []byte("nope"), map[string]string{"chat_session_id": sessionB})
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Fatalf("intruder %s upload to sessionB got %d, want 403/404", intruder, rec.Code)
		}
	}

	// 2. Combining chat_session_id with issue_id or comment_id is rejected.
	sharedIssueID := createTestProjectIssue(t, h, testUserID, project.ID)
	recMixed, _ := upload(memberB, "mixed.txt", []byte("secret"), map[string]string{
		"chat_session_id": sessionB,
		"issue_id":        sharedIssueID,
	})
	if recMixed.Code != http.StatusBadRequest {
		t.Fatalf("upload mixing chat_session_id and issue_id got %d, want 400", recMixed.Code)
	}

	// 3. Stage 1: Selected unsent draft (text, binary zip, large PNG).
	const unsentBody = "SYNTHETIC-UNSENT-DRAFT-TOKEN"
	recUnsent, unsent := upload(memberB, "unsent-draft.txt", []byte(unsentBody), map[string]string{"chat_session_id": sessionB})
	if recUnsent.Code != http.StatusOK {
		t.Fatalf("B unsent draft upload failed: %d %s", recUnsent.Code, recUnsent.Body.String())
	}
	if unsent.ChatSessionID == nil || *unsent.ChatSessionID != sessionB || unsent.ChatMessageID != nil {
		t.Fatalf("unexpected unsent draft bindings: %+v", unsent)
	}
	if !strings.HasSuffix(unsent.URL, "/api/attachments/"+unsent.ID+"/download") {
		t.Fatalf("local bound draft must use authenticated URL, got %q", unsent.URL)
	}

	// Binary previewable draft (.zip).
	recZip, zipAtt := upload(memberB, "draft.zip", []byte("PK\x03\x04synthetic-zip-payload"), map[string]string{"chat_session_id": sessionB})
	if recZip.Code != http.StatusOK {
		t.Fatalf("B zip draft upload failed: %d %s", recZip.Code, recZip.Body.String())
	}

	// Large raster PNG (> 4MP so thumbnail/original routes activate).
	largePNG := makeLargeTestPNG(t, 2100, 2000)
	recPNG, pngAtt := upload(memberB, "draft-large.png", largePNG, map[string]string{"chat_session_id": sessionB})
	if recPNG.Code != http.StatusOK {
		t.Fatalf("B large png draft upload failed: %d %s", recPNG.Code, recPNG.Body.String())
	}

	assertAccess("unsent-text", unsent.ID, memberB, http.StatusOK, unsentBody, true, false, false)
	assertAccess("unsent-text", unsent.ID, testUserID, http.StatusNotFound, "", true, false, false)
	assertAccess("unsent-text", unsent.ID, outsiderC, http.StatusNotFound, "", true, false, false)

	assertAccess("unsent-zip", zipAtt.ID, memberB, http.StatusOK, "", false, true, false)
	assertAccess("unsent-zip", zipAtt.ID, testUserID, http.StatusNotFound, "", false, true, false)
	assertAccess("unsent-zip", zipAtt.ID, outsiderC, http.StatusNotFound, "", false, true, false)

	assertAccess("unsent-png", pngAtt.ID, memberB, http.StatusOK, "", false, false, true)
	assertAccess("unsent-png", pngAtt.ID, testUserID, http.StatusNotFound, "", false, false, true)
	assertAccess("unsent-png", pngAtt.ID, outsiderC, http.StatusNotFound, "", false, false, true)

	// Even workspace owner/admin A and outsider C get 404 on DELETE.
	assertDelete("unsent-delete-denied", unsent.ID, testUserID, http.StatusNotFound)
	assertDelete("unsent-delete-denied", unsent.ID, outsiderC, http.StatusNotFound)

	// Unsent/removed draft cannot be published as an avatar or linked to shared issues/comments/other chats.
	if h.avatarKeyIsPublishable(t.Context(), "workspaces/"+testWorkspaceID+"/"+pngAtt.ID+".png") {
		t.Fatal("project chat draft PNG must not be publishable as avatar")
	}
	assertDraftCannotLinkToSharedEntities(t, h, memberB, testUserID, project.ID, sharedIssueID, unsent.ID, leadB)

	// 4. Stage 2: Removed from composer (row remains unsent with chat_session_id intact).
	// Verify DB row still carries chat_session_id and no message/issue/comment binding.
	var removedSessionID, removedMsgID *string
	if err := testPool.QueryRow(t.Context(), `SELECT chat_session_id::text, chat_message_id::text FROM attachment WHERE id=$1`, unsent.ID).Scan(&removedSessionID, &removedMsgID); err != nil {
		t.Fatal(err)
	}
	if removedSessionID == nil || *removedSessionID != sessionB || removedMsgID != nil {
		t.Fatalf("removed draft lost session binding: session=%v msg=%v", removedSessionID, removedMsgID)
	}
	assertAccess("removed-from-composer", unsent.ID, memberB, http.StatusOK, unsentBody, true, false, false)
	assertAccess("removed-from-composer", unsent.ID, testUserID, http.StatusNotFound, "", true, false, false)
	assertAccess("removed-from-composer", unsent.ID, outsiderC, http.StatusNotFound, "", true, false, false)

	// 5. Stage 3: Send failure/cancellation (detach) and retry, then normal send.
	const retryBody = "SYNTHETIC-RETRY-SENT-TOKEN"
	recRetry, retryAtt := upload(memberB, "retry-file.txt", []byte(retryBody), map[string]string{"chat_session_id": sessionB})
	if recRetry.Code != http.StatusOK {
		t.Fatalf("B retry draft upload failed: %d %s", recRetry.Code, recRetry.Body.String())
	}

	// Simulate failed send (empty content rejected with 400 before send): draft stays private.
	wFail := httptest.NewRecorder()
	h.SendChatMessage(wFail, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/chat/sessions/"+sessionB+"/messages", map[string]any{
		"content":        "",
		"attachment_ids": []string{retryAtt.ID},
	}), memberB), "sessionId", sessionB))
	if wFail.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on failed send, got %d", wFail.Code)
	}
	assertAccess("after-send-failure", retryAtt.ID, memberB, http.StatusOK, retryBody, true, false, false)
	assertAccess("after-send-failure", retryAtt.ID, testUserID, http.StatusNotFound, "", true, false, false)
	assertAccess("after-send-failure", retryAtt.ID, outsiderC, http.StatusNotFound, "", true, false, false)

	// Retry send succeeds and binds chat_message_id.
	var sendResp SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/chat/sessions/"+sessionB+"/messages", map[string]any{
		"content":        "Please review " + retryAtt.MarkdownURL,
		"attachment_ids": []string{retryAtt.ID},
	}), memberB), "sessionId", sessionB)).Want(http.StatusCreated).JSON(&sendResp)
	if len(sendResp.AttachmentIDs) != 1 || sendResp.AttachmentIDs[0] != retryAtt.ID {
		t.Fatalf("retry send bound_attachment_ids = %v, want [%s]", sendResp.AttachmentIDs, retryAtt.ID)
	}

	// Simulate task cancellation detaching the message's attachments back to draft restore:
	// chat_message_id becomes NULL, chat_session_id MUST remain sessionB.
	detached, err := h.Queries.DetachAttachmentsFromChatMessage(t.Context(), parseUUID(sendResp.MessageID))
	if err != nil || len(detached) != 1 {
		t.Fatalf("DetachAttachmentsFromChatMessage = %d, %v", len(detached), err)
	}
	if !detached[0].ChatSessionID.Valid || uuidToString(detached[0].ChatSessionID) != sessionB || detached[0].ChatMessageID.Valid {
		t.Fatalf("detached row did not preserve session scope: %+v", detached[0])
	}
	assertAccess("after-cancel-detach", retryAtt.ID, memberB, http.StatusOK, retryBody, true, false, false)
	assertAccess("after-cancel-detach", retryAtt.ID, testUserID, http.StatusNotFound, "", true, false, false)
	assertAccess("after-cancel-detach", retryAtt.ID, outsiderC, http.StatusNotFound, "", true, false, false)

	// Second retry after cancel-detach binds cleanly again.
	var retryResp SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/chat/sessions/"+sessionB+"/messages", map[string]any{
		"content":        "Retrying with file " + retryAtt.MarkdownURL,
		"attachment_ids": []string{retryAtt.ID},
	}), memberB), "sessionId", sessionB)).Want(http.StatusCreated).JSON(&retryResp)
	if len(retryResp.AttachmentIDs) != 1 || retryResp.AttachmentIDs[0] != retryAtt.ID {
		t.Fatalf("second retry bound_attachment_ids = %v, want [%s]", retryResp.AttachmentIDs, retryAtt.ID)
	}

	assertAccess("sent-final", retryAtt.ID, memberB, http.StatusOK, retryBody, true, false, false)
	assertAccess("sent-final", retryAtt.ID, testUserID, http.StatusNotFound, "", true, false, false)
	assertAccess("sent-final", retryAtt.ID, outsiderC, http.StatusNotFound, "", true, false, false)

	// 6. Agent task access rules (Must-fix 2):
	//   - Member's unsent, removed, and cancel-detached drafts are strictly
	//     human-only: denied to BOTH same-session tasks and cross-session tasks.
	//   - Member's sent attachment is readable by the same-session task while
	//     access holds, and denied once revoked or detached back to a draft.
	//   - Agent's own in-progress upload (task_id set, uploader_type='agent')
	//     stays readable by the producing task (and owner B) only.
	sameSessionTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": leadB, "runtime_id": rtB, "chat_session_id": sessionB,
		"status": "running", "priority": 3, "originator_user_id": memberB, "accountable_user_id": memberB,
	})
	otherSameSessionTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": leadB, "runtime_id": rtB, "chat_session_id": sessionB,
		"status": "queued", "priority": 3, "originator_user_id": memberB, "accountable_user_id": memberB,
	})
	issueTaskID := dbfx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": leadB, "runtime_id": rtB, "issue_id": sharedIssueID,
		"status": "running", "priority": 1, "originator_user_id": memberB, "accountable_user_id": memberB,
	})

	callAsTask := func(taskID, attID string) int {
		t.Helper()
		req := withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodGet, "/api/attachments/"+attID+"/download", nil), memberB), "id", attID)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Task-ID", taskID)
		req.Header.Set("X-Agent-ID", leadB)
		rec := httptest.NewRecorder()
		h.DownloadAttachment(rec, req)
		return rec.Code
	}

	// Same-session AND cross-session tasks cannot read member's unsent/removed draft.
	if code := callAsTask(sameSessionTaskID, unsent.ID); code != http.StatusNotFound {
		t.Fatalf("same-session task reading member unsent/removed draft got %d, want 404", code)
	}
	if code := callAsTask(issueTaskID, unsent.ID); code != http.StatusNotFound {
		t.Fatalf("issue task reading member unsent draft got %d, want 404", code)
	}

	// Same-session task CAN read member's sent attachment (chat_message_id set).
	if code := callAsTask(sameSessionTaskID, retryAtt.ID); code != http.StatusOK {
		t.Fatalf("same-session task reading sent member attachment got %d, want 200", code)
	}
	// Mint a capability URL as the task while sent; verify it works before revocation/detach.
	taskMetaReq := withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodGet, "/api/attachments/"+retryAtt.ID, nil), memberB), "id", retryAtt.ID)
	taskMetaReq.Header.Set("X-Actor-Source", "task_token")
	taskMetaReq.Header.Set("X-Task-ID", sameSessionTaskID)
	taskMetaReq.Header.Set("X-Agent-ID", leadB)
	var taskMetaResp AttachmentResponse
	testutil.Call(t, h.GetAttachmentByID, taskMetaReq).Want(http.StatusOK).JSON(&taskMetaResp)
	redeemCap := func(stage, rawCapURL string, wantCode int, wantBody string) {
		t.Helper()
		parsed, err := url.Parse(rawCapURL)
		if err != nil {
			t.Fatalf("[%s] parse capability %q: %v", stage, rawCapURL, err)
		}
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) < 4 || parts[3] != "signed-download" {
			t.Fatalf("[%s] expected /api/attachments/{id}/signed-download, got %q", stage, rawCapURL)
		}
		capReq, capRec := newCapabilityRequest(parts[2], parsed.Query())
		h.DownloadAttachmentWithCapability(capRec, capReq)
		if capRec.Code != wantCode {
			t.Errorf("[%s] redeem %q got %d, want %d (body=%s)", stage, rawCapURL, capRec.Code, wantCode, capRec.Body.String())
		}
		if wantCode == http.StatusOK && wantBody != "" && capRec.Body.String() != wantBody {
			t.Errorf("[%s] redeem body = %q, want %q", stage, capRec.Body.String(), wantBody)
		}
	}
	redeemCap("task-sent-cap-before-detach", taskMetaResp.DownloadURL, http.StatusOK, retryBody)

	// Cancel-detached member draft: detach retryResp.MessageID -> same-session task
	// AND its previously minted capability immediately get 404, then re-send restores access.
	if _, err := h.Queries.DetachAttachmentsFromChatMessage(t.Context(), parseUUID(retryResp.MessageID)); err != nil {
		t.Fatalf("detach retryResp: %v", err)
	}
	if code := callAsTask(sameSessionTaskID, retryAtt.ID); code != http.StatusNotFound {
		t.Fatalf("same-session task reading cancel-detached draft got %d, want 404", code)
	}
	redeemCap("task-cap-after-detach", taskMetaResp.DownloadURL, http.StatusNotFound, "")
	var finalSendResp SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/chat/sessions/"+sessionB+"/messages", map[string]any{
		"content":        "Final send " + retryAtt.MarkdownURL,
		"attachment_ids": []string{retryAtt.ID},
	}), memberB), "sessionId", sessionB)).Want(http.StatusCreated).JSON(&finalSendResp)
	if code := callAsTask(sameSessionTaskID, retryAtt.ID); code != http.StatusOK {
		t.Fatalf("same-session task reading re-sent attachment got %d, want 200", code)
	}

	// Agent's own in-progress artifact (uploaded with task_id, chat_message_id NULL):
	// readable by producing task and owner B; denied to another task, A, and C.
	var agentUploadBody bytes.Buffer
	agentMW := multipart.NewWriter(&agentUploadBody)
	agentPart, _ := agentMW.CreateFormFile("file", "agent-output.txt")
	const agentArtifactText = "SYNTHETIC-AGENT-ARTIFACT"
	_, _ = agentPart.Write([]byte(agentArtifactText))
	_ = agentMW.WriteField("task_id", sameSessionTaskID)
	agentMW.Close()
	agentUpReq := httptest.NewRequest(http.MethodPost, "/api/upload-file", &agentUploadBody)
	agentUpReq.Header.Set("Content-Type", agentMW.FormDataContentType())
	agentUpReq.Header.Set("X-User-ID", memberB)
	agentUpReq.Header.Set("X-Workspace-ID", testWorkspaceID)
	agentUpReq.Header.Set("X-Actor-Source", "task_token")
	agentUpReq.Header.Set("X-Task-ID", sameSessionTaskID)
	agentUpReq.Header.Set("X-Agent-ID", leadB)
	agentUpRec := httptest.NewRecorder()
	h.UploadFile(agentUpRec, agentUpReq)
	if agentUpRec.Code != http.StatusOK {
		t.Fatalf("agent task upload failed: %d %s", agentUpRec.Code, agentUpRec.Body.String())
	}
	var agentAtt AttachmentResponse
	if err := json.Unmarshal(agentUpRec.Body.Bytes(), &agentAtt); err != nil {
		t.Fatalf("decode agent upload: %v", err)
	}
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), `DELETE FROM attachment WHERE id = $1`, agentAtt.ID) })
	if code := callAsTask(sameSessionTaskID, agentAtt.ID); code != http.StatusOK {
		t.Fatalf("producing task reading its own in-progress artifact got %d, want 200", code)
	}
	if code := callAsTask(otherSameSessionTaskID, agentAtt.ID); code != http.StatusNotFound {
		t.Fatalf("other task reading producing task's in-progress artifact got %d, want 404", code)
	}
	assertAccess("agent-artifact-owner", agentAtt.ID, memberB, http.StatusOK, agentArtifactText, true, false, false)
	assertAccess("agent-artifact-other-member", agentAtt.ID, testUserID, http.StatusNotFound, "", true, false, false)
	assertAccess("agent-artifact-outsider", agentAtt.ID, outsiderC, http.StatusNotFound, "", true, false, false)

	// 7. Pre-revocation minted links (Must-fix 1): mint all 8 preview/download
	// capability URLs (GetAttachmentByID + GetAttachmentForDownload × load + dl=1
	// × unsent/removed + sent) BEFORE revoking B, verify 8/8 return 200 before
	// revocation and 8/8 return 404 immediately after revocation.
	mintLinks := func(attID string) []string {
		t.Helper()
		var byID, byDL AttachmentResponse
		testutil.Call(t, h.GetAttachmentByID, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodGet, "/api/attachments/"+attID, nil), memberB), "id", attID)).Want(http.StatusOK).JSON(&byID)
		dlReq := newRequestAs(memberB, http.MethodGet, "/api/attachments/"+attID+"/download-metadata", nil)
		dlReq.Header.Del("X-Workspace-ID")
		testutil.Call(t, h.GetAttachmentForDownload, withURLParam(withMemberEvalCtx(t, dlReq, memberB), "id", attID)).Want(http.StatusOK).JSON(&byDL)
		return []string{byID.DownloadURL, byID.AttachmentDownloadURL, byDL.DownloadURL, byDL.AttachmentDownloadURL}
	}
	unsentLinks := mintLinks(unsent.ID)
	sentLinks := mintLinks(retryAtt.ID)
	for i, link := range unsentLinks {
		redeemCap(fmt.Sprintf("pre-revoke-unsent-%d", i), link, http.StatusOK, unsentBody)
	}
	for i, link := range sentLinks {
		redeemCap(fmt.Sprintf("pre-revoke-sent-%d", i), link, http.StatusOK, retryBody)
	}
	// An unbound legacy capability (no uid) must fail closed on a project-chat attachment.
	legacyCap := attachmentCapabilityPath(unsent.ID, time.Now())
	redeemCap("legacy-unbound-cap-denied", legacyCap, http.StatusNotFound, "")

	// Stage 4: Revoke member B from the private project -> B loses access to
	// unsent draft, removed draft, sent file, agent artifact, AND every
	// pre-revocation minted link (8/8 + task link) immediately returns 404.
	revokeReq := withMemberEvalCtx(t, newRequest(http.MethodDelete, "/api/projects/"+project.ID+"/members/"+memberB, nil), testUserID)
	revokeReq = withURLParams(revokeReq, "id", project.ID, "userId", memberB)
	testutil.Call(t, h.RemoveProjectMember, revokeReq).Want(http.StatusNoContent)

	for i, link := range unsentLinks {
		redeemCap(fmt.Sprintf("post-revoke-unsent-%d", i), link, http.StatusNotFound, "")
	}
	for i, link := range sentLinks {
		redeemCap(fmt.Sprintf("post-revoke-sent-%d", i), link, http.StatusNotFound, "")
	}
	redeemCap("post-revoke-task-cap", taskMetaResp.DownloadURL, http.StatusNotFound, "")
	if code := callAsTask(sameSessionTaskID, retryAtt.ID); code != http.StatusNotFound {
		t.Fatalf("same-session task reading sent attachment after B revoked got %d, want 404", code)
	}
	if code := callAsTask(sameSessionTaskID, agentAtt.ID); code != http.StatusNotFound {
		t.Fatalf("producing task reading artifact after B revoked got %d, want 404", code)
	}

	assertAccess("revoked-unsent", unsent.ID, memberB, http.StatusNotFound, "", true, false, false)
	assertAccess("revoked-zip", zipAtt.ID, memberB, http.StatusNotFound, "", false, true, false)
	assertAccess("revoked-png", pngAtt.ID, memberB, http.StatusNotFound, "", false, false, true)
	assertAccess("revoked-sent", retryAtt.ID, memberB, http.StatusNotFound, "", true, false, false)
	assertAccess("revoked-agent-artifact", agentAtt.ID, memberB, http.StatusNotFound, "", true, false, false)
	assertDelete("revoked-delete", unsent.ID, memberB, http.StatusNotFound)

	recAfterRevoke, _ := upload(memberB, "after-revoke.txt", []byte("blocked"), map[string]string{"chat_session_id": sessionB})
	if recAfterRevoke.Code != http.StatusNotFound {
		t.Fatalf("revoked B upload to sessionB got %d, want 404", recAfterRevoke.Code)
	}

	// 8. Defense-in-depth: missing chat_session fails closed (404, not 200),
	// and a row carrying both issue_id and project-main chat_session_id still
	// enforces project-chat privacy.
	orphanAtt := dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "uploader_type": "member", "uploader_id": testUserID,
		"chat_session_id": "01900000-0000-7000-8000-000000000099",
		"filename": "orphan.txt", "url": "/uploads/orphan.txt", "content_type": "text/plain", "size_bytes": 1,
	})
	assertAccess("missing-chat-session-fails-closed", orphanAtt, testUserID, http.StatusNotFound, "", false, false, false)

	dbfx.Exec(t, `UPDATE attachment SET issue_id = $1 WHERE id = $2`, sharedIssueID, unsent.ID)
	assertAccess("issue-id-does-not-bypass-project-chat", unsent.ID, testUserID, http.StatusNotFound, "", true, false, false)
	dbfx.Exec(t, `UPDATE attachment SET issue_id = NULL WHERE id = $1`, unsent.ID)

	// 9. No regression on ordinary chat and shared issue/comment attachments.
	ordinarySession := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": leadA, "creator_id": testUserID,
		"title": "Ordinary Chat", "explicitly_created_at": time.Now(),
	})
	const ordBody = "ORDINARY-CHAT-FILE"
	recOrd, ordAtt := upload(testUserID, "ordinary.txt", []byte(ordBody), map[string]string{"chat_session_id": ordinarySession})
	if recOrd.Code != http.StatusOK {
		t.Fatalf("ordinary chat upload failed: %d %s", recOrd.Code, recOrd.Body.String())
	}
	assertAccess("ordinary-chat-owner", ordAtt.ID, testUserID, http.StatusOK, ordBody, true, false, false)
	assertAccess("ordinary-chat-workspace-member", ordAtt.ID, outsiderC, http.StatusOK, ordBody, true, false, false)

	// Shared issue attachment remains readable by project member A (and blocked for C outside private project).
	const issueBody = "SHARED-ISSUE-FILE"
	recIssueAtt, issueAtt := upload(testUserID, "issue-spec.txt", []byte(issueBody), map[string]string{"issue_id": sharedIssueID})
	if recIssueAtt.Code != http.StatusOK {
		t.Fatalf("issue attachment upload failed: %d %s", recIssueAtt.Code, recIssueAtt.Body.String())
	}
	assertAccess("shared-issue-member", issueAtt.ID, testUserID, http.StatusOK, issueBody, true, false, false)
	assertAccess("shared-issue-non-member", issueAtt.ID, outsiderC, http.StatusNotFound, "", true, false, false)
}

func assertDraftCannotLinkToSharedEntities(t *testing.T, h *Handler, memberB, memberA, projectID, sharedIssueID, draftAttID, leadB string) {
	t.Helper()
	// CreateIssue drops project-chat draft attachment.
	var createdIssue IssueResponse
	testutil.Call(t, h.CreateIssue, withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/issues", map[string]any{
		"title":           "Attempt link draft",
		"project_id":      projectID,
		"attachment_ids":  []string{draftAttID},
		"allow_duplicate": true,
	}), memberB)).Want(http.StatusCreated).JSON(&createdIssue)
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), testutil.DeleteIssueByID, createdIssue.ID) })

	// UpdateIssue also drops it.
	testutil.Call(t, h.UpdateIssue, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPut, "/api/issues/"+sharedIssueID, map[string]any{
		"description":    "Updated",
		"attachment_ids": []string{draftAttID},
	}), memberB), "id", sharedIssueID)).Want(http.StatusOK)

	// CreateComment refuses to adopt a project-chat draft (409).
	wComment := httptest.NewRecorder()
	h.CreateComment(wComment, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/issues/"+sharedIssueID+"/comments", map[string]any{
		"content":        "Trying to attach private draft",
		"attachment_ids": []string{draftAttID},
	}), memberB), "id", sharedIssueID))
	if wComment.Code != http.StatusConflict {
		t.Fatalf("CreateComment adopting project-chat draft got %d, want 409 (%s)", wComment.Code, wComment.Body.String())
	}

	// Sending in an ordinary chat cannot steal the project-chat draft either.
	otherChat := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": leadB, "creator_id": memberB,
		"title": "Other chat", "explicitly_created_at": time.Now(),
	})
	var otherSend SendChatMessageResponse
	testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/chat/sessions/"+otherChat+"/messages", map[string]any{
		"content":        "Trying to steal draft",
		"attachment_ids": []string{draftAttID},
	}), memberB), "sessionId", otherChat)).Want(http.StatusCreated).JSON(&otherSend)
	if len(otherSend.AttachmentIDs) != 0 {
		t.Fatalf("other chat stole project-chat draft: %v", otherSend.AttachmentIDs)
	}

	// Confirm the draft still belongs exclusively to its project chat with no issue/comment/message link.
	var issueID, commentID, msgID *string
	if err := testPool.QueryRow(t.Context(), `SELECT issue_id::text, comment_id::text, chat_message_id::text FROM attachment WHERE id=$1`, draftAttID).Scan(&issueID, &commentID, &msgID); err != nil {
		t.Fatal(err)
	}
	if issueID != nil || commentID != nil || msgID != nil {
		t.Fatalf("draft attachment leaked to issue=%v comment=%v msg=%v", issueID, commentID, msgID)
	}
	_ = memberA
}

func createTestProjectIssue(t *testing.T, h *Handler, userID, projectID string) string {
	t.Helper()
	var created IssueResponse
	testutil.Call(t, h.CreateIssue, withMemberEvalCtx(t, newRequestAs(userID, http.MethodPost, "/api/issues", map[string]any{
		"title":           "Shared Project Task",
		"project_id":      projectID,
		"allow_duplicate": true,
	}), userID)).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), testutil.DeleteIssueByID, created.ID) })
	return created.ID
}

func makeLargeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	// Fill a couple of pixels so the PNG encodes cleanly and compactly.
	img.Set(0, 0, color.NRGBA{R: 32, G: 64, B: 128, A: 255})
	img.Set(width-1, height-1, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// TestUploadFile_RejectsArchivedProjectChat verifies that uploading a draft to
// an archived project's chat session fails closed instead of creating an orphan.
func TestUploadFile_RejectsArchivedProjectChat(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _, _ := newWorkspaceFlagHandler(t, true, false)
	t.Setenv("LOCAL_UPLOAD_DIR", t.TempDir())
	h.Storage = storage.NewLocalStorageFromEnv()

	agentID := createHandlerTestAgent(t, "ArchivedProjLead", []byte("[]"))
	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title":         "Soon Archived",
		"lead_agent_id": agentID,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)

	testutil.Call(t, h.ArchiveProject, withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/"+project.ID+"/archive", nil), testUserID), "id", project.ID)).Want(http.StatusOK)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, _ := mw.CreateFormFile("file", "draft.txt")
	_, _ = part.Write([]byte("nope"))
	_ = mw.WriteField("chat_session_id", *project.ChatSessionID)
	mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-User-ID", testUserID)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	req = withMemberEvalCtx(t, req, testUserID)

	rec := httptest.NewRecorder()
	h.UploadFile(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("upload to archived project chat got %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	var count int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM attachment WHERE chat_session_id = $1`, *project.ChatSessionID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("archived project chat upload left %d rows", count)
	}
	_ = pgtype.UUID{}
	_ = db.Attachment{}
}

// fakeCloudStorage implements storage.Storage + storage.DownloadPresigner to
// exercise S3 presign, public CDN, and CloudFront modes without touching real
// cloud infrastructure.
type fakeCloudStorage struct {
	cdnDomain string
	objects   map[string][]byte
}

func (s *fakeCloudStorage) Upload(_ context.Context, key string, data []byte, _, _ string) (string, error) {
	if s.objects == nil {
		s.objects = map[string][]byte{}
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	s.objects[key] = cp
	return s.ObjectURL(key), nil
}

func (s *fakeCloudStorage) UploadStream(ctx context.Context, key string, r io.Reader, _ int64, contentType, filename string) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	return s.Upload(ctx, key, data, contentType, filename)
}

func (s *fakeCloudStorage) Delete(_ context.Context, key string) {
	delete(s.objects, key)
}

func (s *fakeCloudStorage) DeleteObject(_ context.Context, key string) error {
	delete(s.objects, key)
	return nil
}

func (s *fakeCloudStorage) DeleteKeys(_ context.Context, keys []string) {
	for _, k := range keys {
		delete(s.objects, k)
	}
}

func (s *fakeCloudStorage) KeyFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	return strings.TrimPrefix(u.Path, "/")
}

func (s *fakeCloudStorage) ObjectURL(key string) string {
	base := s.cdnDomain
	if base == "" {
		base = "https://s3.example.test"
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimPrefix(key, "/")
}

func (s *fakeCloudStorage) GetReader(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := s.objects[key]
	if !ok {
		return nil, fmt.Errorf("missing object %q", key)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s *fakeCloudStorage) CdnDomain() string {
	return s.cdnDomain
}

func (s *fakeCloudStorage) PresignGetWithContentDisposition(_ context.Context, key string, _ time.Duration, contentDisposition string) (string, error) {
	q := url.Values{}
	q.Set("X-Amz-Signature", "fake-presign-sig")
	if contentDisposition != "" {
		q.Set("response-content-disposition", contentDisposition)
	}
	return s.ObjectURL(key) + "?" + q.Encode(), nil
}

// TestProjectChatAttachment_CloudModesUseRevocableProxyLinks verifies that even
// when CloudFront signing, S3 presigning, or a public CDN domain is configured:
//   - Project-chat attachments never emit direct CDN/S3 signed or raw URLs in
//     upload responses, message lists, metadata endpoints, or /download.
//   - Pre-revocation capability links minted for project-chat files work (200)
//     before revocation and immediately fail (404) after revocation.
//   - Ordinary chat attachments keep using CloudFront / S3 presigned URLs as
//     before (no regression to non-project-chat storage modes).
func TestProjectChatAttachment_CloudModesUseRevocableProxyLinks(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	cloudModes := []struct {
		name      string
		cdnDomain string
		cfSigned  bool
		dlMode    string
	}{
		{name: "cloudfront_signed", cdnDomain: "https://static.example.test", cfSigned: true, dlMode: "auto"},
		{name: "s3_presign", cdnDomain: "", cfSigned: false, dlMode: "presign"},
		{name: "public_cdn_domain", cdnDomain: "https://public-cdn.example.test", cfSigned: false, dlMode: "auto"},
	}

	for _, cm := range cloudModes {
		t.Run(cm.name, func(t *testing.T) {
			h, _, _ := newWorkspaceFlagHandler(t, true, false)
			cloudStore := &fakeCloudStorage{cdnDomain: cm.cdnDomain, objects: map[string][]byte{}}
			h.Storage = cloudStore
			h.cfg.PublicURL = "https://app.example.test"
			h.cfg.AttachmentDownloadMode = cm.dlMode
			if cm.cfSigned {
				h.CFSigner = testCloudFrontSigner(t)
			} else {
				h.CFSigner = nil
			}

			suffix := time.Now().UnixNano()
			memberB := createWorkspaceMemberUser(t, "Cloud Member B", fmt.Sprintf("cloud-b-%d@example.test", suffix))
			rtA := dbfx.Runtime(t, fmt.Sprintf("cloud-rt-a-%d", suffix), testutil.Cols{"owner_id": testUserID, "status": "online"})
			leadA := dbfx.Agent(t, fmt.Sprintf("Cloud Lead A %d", suffix), rtA, testutil.Cols{"owner_id": testUserID, "visibility": "private"})
			rtB := dbfx.Runtime(t, fmt.Sprintf("cloud-rt-b-%d", suffix), testutil.Cols{"owner_id": memberB, "status": "online"})
			leadB := dbfx.Agent(t, fmt.Sprintf("Cloud Lead B %d", suffix), rtB, testutil.Cols{"owner_id": memberB, "visibility": "private"})

			var project ProjectResponse
			testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
				"title":         fmt.Sprintf("Cloud Private %d", suffix),
				"visibility":    projectaccess.VisibilityPrivate,
				"member_ids":    []string{testUserID, memberB},
				"lead_agent_id": leadA,
			}), testUserID)).Want(http.StatusCreated).JSON(&project)
			cleanupCreatedProject(t, project.ID, project.ChatSessionID)

			var projB ProjectResponse
			testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPut, "/api/projects/"+project.ID, map[string]any{
				"lead_agent_id": leadB,
			}), memberB), "id", project.ID)).Want(http.StatusOK).JSON(&projB)
			sessionB := *projB.ChatSessionID
			cleanupProjectChat(t, sessionB)

			uploadToSession := func(userID, sessID, filename, body string) AttachmentResponse {
				t.Helper()
				var buf bytes.Buffer
				mw := multipart.NewWriter(&buf)
				part, _ := mw.CreateFormFile("file", filename)
				_, _ = part.Write([]byte(body))
				_ = mw.WriteField("chat_session_id", sessID)
				mw.Close()
				req := httptest.NewRequest(http.MethodPost, "/api/upload-file", &buf)
				req.Header.Set("Content-Type", mw.FormDataContentType())
				req.Header.Set("X-User-ID", userID)
				req.Header.Set("X-Workspace-ID", testWorkspaceID)
				req = withMemberEvalCtx(t, req, userID)
				rec := httptest.NewRecorder()
				h.UploadFile(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
				}
				var resp AttachmentResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatalf("decode upload: %v", err)
				}
				t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), `DELETE FROM attachment WHERE id = $1`, resp.ID) })
				return resp
			}

			const secretBody = "CLOUD-STUB-PROJECT-CHAT-BODY"
			upResp := uploadToSession(memberB, sessionB, "cloud-draft.txt", secretBody)
			wantStable := "/api/attachments/" + upResp.ID + "/download"
			wantMarkdown := "https://app.example.test" + wantStable
			if upResp.DownloadURL != wantStable {
				t.Fatalf("project-chat upload download_url = %q, want stable %q", upResp.DownloadURL, wantStable)
			}
			if upResp.MarkdownURL != wantMarkdown || upResp.URL != wantMarkdown {
				t.Fatalf("project-chat upload markdown/url leaked raw storage URL: url=%q markdown=%q", upResp.URL, upResp.MarkdownURL)
			}

			// Send so ListChatMessages also returns the attachment; verify no CDN URL leaks there either.
			testutil.Call(t, h.SendChatMessage, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodPost, "/api/chat/sessions/"+sessionB+"/messages", map[string]any{
				"content":        "Cloud test " + upResp.MarkdownURL,
				"attachment_ids": []string{upResp.ID},
			}), memberB), "sessionId", sessionB)).Want(http.StatusCreated)
			var msgs []ChatMessageResponse
			testutil.Call(t, h.ListChatMessages, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodGet, "/api/chat/sessions/"+sessionB+"/messages", nil), memberB), "sessionId", sessionB)).Want(http.StatusOK).JSON(&msgs)
			foundMsgAtt := false
			for _, m := range msgs {
				for _, a := range m.Attachments {
					if a.ID == upResp.ID {
						foundMsgAtt = true
						if a.DownloadURL != wantStable || a.URL != wantMarkdown || a.MarkdownURL != wantMarkdown {
							t.Fatalf("ListChatMessages leaked direct storage URL: %+v", a)
						}
					}
				}
			}
			if !foundMsgAtt {
				t.Fatal("expected attachment in ListChatMessages")
			}

			// GetAttachmentByID & GetAttachmentForDownload must mint revocable actor capabilities, NOT CDN/S3 URLs.
			var metaResp, dlMetaResp AttachmentResponse
			testutil.Call(t, h.GetAttachmentByID, withURLParam(withMemberEvalCtx(t, newRequestAs(memberB, http.MethodGet, "/api/attachments/"+upResp.ID, nil), memberB), "id", upResp.ID)).Want(http.StatusOK).JSON(&metaResp)
			dlMetaReq := newRequestAs(memberB, http.MethodGet, "/api/attachments/"+upResp.ID+"/download-metadata", nil)
			dlMetaReq.Header.Del("X-Workspace-ID")
			testutil.Call(t, h.GetAttachmentForDownload, withURLParam(withMemberEvalCtx(t, dlMetaReq, memberB), "id", upResp.ID)).Want(http.StatusOK).JSON(&dlMetaResp)

			for _, link := range []string{metaResp.DownloadURL, metaResp.AttachmentDownloadURL, dlMetaResp.DownloadURL, dlMetaResp.AttachmentDownloadURL} {
				if !strings.HasPrefix(link, "/api/attachments/"+upResp.ID+"/signed-download?") {
					t.Fatalf("expected actor capability URL in %s mode, got %q", cm.name, link)
				}
				if strings.Contains(link, "X-Amz-Signature") || strings.Contains(link, "Policy=") || strings.Contains(link, "example.test") {
					t.Fatalf("project-chat metadata leaked direct cloud URL: %q", link)
				}
			}

			// /download must stream 200 directly (NO 302 redirect to CDN/S3).
			dlReq := newRequestAs(memberB, http.MethodGet, "/api/attachments/"+upResp.ID+"/download", nil)
			dlReq.Header.Del("X-Workspace-ID")
			dlRec := httptest.NewRecorder()
			h.DownloadAttachment(dlRec, withURLParam(withMemberEvalCtx(t, dlReq, memberB), "id", upResp.ID))
			if dlRec.Code != http.StatusOK || dlRec.Body.String() != secretBody {
				t.Fatalf("/download in %s mode = %d %q, want 200 %q (no redirect)", cm.name, dlRec.Code, dlRec.Body.String(), secretBody)
			}

			// Redeem all 4 capability links before revocation -> 200 with exact bytes.
			redeem := func(raw string, want int) {
				t.Helper()
				u, err := url.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				req, rec := newCapabilityRequest(upResp.ID, u.Query())
				h.DownloadAttachmentWithCapability(rec, req)
				if rec.Code != want {
					t.Errorf("capability %q got %d, want %d (%s)", raw, rec.Code, want, rec.Body.String())
				}
				if want == http.StatusOK && rec.Body.String() != secretBody {
					t.Errorf("capability body = %q, want %q", rec.Body.String(), secretBody)
				}
			}
			for _, link := range []string{metaResp.DownloadURL, metaResp.AttachmentDownloadURL, dlMetaResp.DownloadURL, dlMetaResp.AttachmentDownloadURL} {
				redeem(link, http.StatusOK)
			}

			// Revoke B -> all 4 pre-revocation capability links AND /download immediately return 404.
			revokeReq := withURLParams(withMemberEvalCtx(t, newRequest(http.MethodDelete, "/api/projects/"+project.ID+"/members/"+memberB, nil), testUserID), "id", project.ID, "userId", memberB)
			testutil.Call(t, h.RemoveProjectMember, revokeReq).Want(http.StatusNoContent)

			for _, link := range []string{metaResp.DownloadURL, metaResp.AttachmentDownloadURL, dlMetaResp.DownloadURL, dlMetaResp.AttachmentDownloadURL} {
				redeem(link, http.StatusNotFound)
			}
			dlAfterRec := httptest.NewRecorder()
			h.DownloadAttachment(dlAfterRec, withURLParam(withMemberEvalCtx(t, dlReq, memberB), "id", upResp.ID))
			if dlAfterRec.Code != http.StatusNotFound {
				t.Fatalf("/download after revoke got %d, want 404", dlAfterRec.Code)
			}

			// Control: ordinary chat attachment keeps existing CloudFront / S3 presign behavior.
			ordSession := dbfx.Insert(t, "chat_session", testutil.Cols{
				"workspace_id": testWorkspaceID, "agent_id": leadA, "creator_id": testUserID,
				"title": "Ordinary Cloud Chat", "explicitly_created_at": time.Now(),
			})
			ordUp := uploadToSession(testUserID, ordSession, "ordinary.txt", "ORDINARY-CLOUD")
			var ordMeta AttachmentResponse
			testutil.Call(t, h.GetAttachmentByID, withURLParam(withMemberEvalCtx(t, newRequestAs(testUserID, http.MethodGet, "/api/attachments/"+ordUp.ID, nil), testUserID), "id", ordUp.ID)).Want(http.StatusOK).JSON(&ordMeta)
			if cm.cfSigned && !strings.Contains(ordMeta.DownloadURL, "Signature=") {
				t.Fatalf("ordinary chat under CloudFront lost signed download_url: %q", ordMeta.DownloadURL)
			}
			if !cm.cfSigned && cm.dlMode == "presign" && !strings.Contains(ordMeta.DownloadURL, "X-Amz-Signature=") {
				t.Fatalf("ordinary chat under S3 presign lost presigned download_url: %q", ordMeta.DownloadURL)
			}
		})
	}
}

func TestAttachmentActorCapability_VerifyAndTamperRejection(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	attID := "01a2bbbd-0000-7000-8000-000000000001"
	userID := "01a2bbbd-0000-7000-8000-000000000002"
	otherUser := "01a2bbbd-0000-7000-8000-000000000003"
	taskID := "01a2bbbd-0000-7000-8000-000000000004"

	loadURL := attachmentActorCapabilityPath(attID, userID, "", now, false)
	dlURL := attachmentActorCapabilityPath(attID, userID, taskID, now, true)

	parseQ := func(raw string) url.Values {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		return u.Query()
	}

	qLoad := parseQ(loadURL)
	if !verifyAttachmentActorCapability(attID, qLoad.Get("exp"), qLoad.Get("sig"), "", qLoad.Get("uid"), qLoad.Get("tid"), now.Add(30*time.Second)) {
		t.Fatal("expected valid load actor capability to verify")
	}
	if verifyAttachmentActorCapability(attID, qLoad.Get("exp"), qLoad.Get("sig"), "", otherUser, "", now.Add(30*time.Second)) {
		t.Fatal("tampered uid must fail verification")
	}
	if verifyAttachmentActorCapability(attID, qLoad.Get("exp"), qLoad.Get("sig"), attachmentCapabilityDownloadIntent, qLoad.Get("uid"), "", now.Add(30*time.Second)) {
		t.Fatal("flipped dl=1 intent must fail verification")
	}
	if verifyAttachmentActorCapability("01a2bbbd-0000-7000-8000-000000000099", qLoad.Get("exp"), qLoad.Get("sig"), "", qLoad.Get("uid"), "", now.Add(30*time.Second)) {
		t.Fatal("replayed capability against another attachment id must fail verification")
	}
	if verifyAttachmentActorCapability(attID, qLoad.Get("exp"), qLoad.Get("sig"), "", qLoad.Get("uid"), "", now.Add(attachmentCapabilityTTL+time.Second)) {
		t.Fatal("expired actor capability must fail verification")
	}
	if verifyAttachmentActorCapability(attID, qLoad.Get("exp"), qLoad.Get("sig"), "", "", "", now.Add(30*time.Second)) {
		t.Fatal("missing actor must fail verification")
	}

	qDL := parseQ(dlURL)
	if !verifyAttachmentActorCapability(attID, qDL.Get("exp"), qDL.Get("sig"), attachmentCapabilityDownloadIntent, qDL.Get("uid"), qDL.Get("tid"), now.Add(30*time.Second)) {
		t.Fatal("expected valid task download actor capability to verify")
	}
	if verifyAttachmentActorCapability(attID, qDL.Get("exp"), qDL.Get("sig"), attachmentCapabilityDownloadIntent, qDL.Get("uid"), "", now.Add(30*time.Second)) {
		t.Fatal("stripped tid must fail verification")
	}
}
