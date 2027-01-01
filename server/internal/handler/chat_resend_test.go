package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// resendStorage runs beforeCopy ahead of each stored copy, which is where a
// resend spends its time and where the rest of the chat can change.
type resendStorage struct {
	mockStorageNoCdn
	beforeCopy func(n int) error
	copies     int
}

func (s *resendStorage) UploadStream(ctx context.Context, key string, reader io.Reader, size int64, contentType, filename string) (string, error) {
	s.copies++
	if s.beforeCopy != nil {
		if err := s.beforeCopy(s.copies); err != nil {
			return "", err
		}
	}
	return s.mockStorageNoCdn.UploadStream(ctx, key, reader, size, contentType, filename)
}

func (s *resendStorage) keys() []string { return slices.Sorted(maps.Keys(s.files)) }

// chatResend is a failed turn with two files on it, in a chat of its own.
type chatResend struct {
	store                         *resendStorage
	sessionID, agentID, messageID string
	files                         []string // attachment IDs, oldest first
	content                       string
}

func newChatResend(t *testing.T) chatResend {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "Chat resend "+uuid.NewString(), nil)
	return seedChatResend(t, dbfx.ChatSession(t, agentID, testutil.Cols{"explicitly_created_at": testutil.Raw("now()")}), agentID)
}

func seedChatResend(t *testing.T, sessionID, agentID string) chatResend {
	t.Helper()
	store := &resendStorage{}
	store.files = map[string][]byte{}
	previous := testHandler.Storage
	testHandler.Storage = store
	t.Cleanup(func() { testHandler.Storage = previous })
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`chat_session_id = $1`), sessionID)
	dbfx.Cleanup(t, `DELETE FROM chat_message WHERE chat_session_id = $1`, sessionID)
	dbfx.Cleanup(t, `DELETE FROM attachment WHERE chat_session_id = $1`, sessionID)

	f := chatResend{store: store, sessionID: sessionID, agentID: agentID}
	f.messageID = dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": "user", "content": ""})
	var links []string
	for i, name := range []string{"workflow.png", "notes.txt"} {
		id := uuid.NewString()
		key := fmt.Sprintf("workspaces/%s/%s-%s", testWorkspaceID, id, name)
		store.files[key] = []byte("bytes of " + name)
		dbfx.Insert(t, "attachment", testutil.Cols{
			"id": id, "workspace_id": testWorkspaceID, "chat_session_id": sessionID, "chat_message_id": f.messageID,
			"uploader_type": "member", "uploader_id": testUserID, "filename": name, "url": store.ObjectURL(key),
			"content_type": "image/png", "size_bytes": len(store.files[key]),
			"created_at": testutil.Raw(fmt.Sprintf("now() - interval '%d seconds'", 60-i)),
		})
		f.files = append(f.files, id)
		links = append(links, fmt.Sprintf("![%s](/api/attachments/%s/download)", name, id))
	}
	f.content = strings.Join(links, "\n") + "\n\nUse these"
	dbfx.Exec(t, `UPDATE chat_message SET content = $2 WHERE id = $1`, f.messageID, f.content)
	return f
}

func (f chatResend) send(t *testing.T, extra map[string]any) *testutil.Response {
	t.Helper()
	body := map[string]any{"content": f.content, "resend_message_id": f.messageID}
	maps.Copy(body, extra)
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/messages", body)), "sessionId", f.sessionID)
	return testutil.Call(t, testHandler.SendChatMessage, req)
}

// wantNothingSent checks that a refused resend left the chat, its files and
// storage as they were.
func (f chatResend) wantNothingSent(t *testing.T, before []string) {
	t.Helper()
	if got := f.store.keys(); !slices.Equal(got, before) {
		t.Errorf("stored objects = %v, want %v", got, before)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE chat_session_id = $1`, f.sessionID); n != len(f.files) {
		t.Errorf("attachment rows = %d, want %d", n, len(f.files))
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1`, f.sessionID); n != 1 {
		t.Errorf("messages = %d, want only the original", n)
	}
}

func TestChatResendCopiesFiles(t *testing.T) {
	f := newChatResend(t)
	var sent SendChatMessageResponse
	f.send(t, nil).Want(http.StatusCreated).JSON(&sent)
	if len(sent.AttachmentIDs) != 2 {
		t.Fatalf("attachment ids = %v, want two copies", sent.AttachmentIDs)
	}

	for _, message := range fetchChatMessagesPageForTest(t, f.sessionID, nil).Messages {
		if len(message.Attachments) != 2 {
			t.Fatalf("message %s has %d files, want 2", message.ID, len(message.Attachments))
		}
		for i, file := range message.Attachments {
			if (message.ID == f.messageID) != (file.ID == f.files[i]) {
				t.Errorf("message %s holds file %s", message.ID, file.ID)
			}
			if want := []string{"workflow.png", "notes.txt"}[i]; file.Filename != want {
				t.Errorf("file %d of message %s is %s, want %s", i, message.ID, file.Filename, want)
			}
			// Each message links its own files, so deleting one leaves the other intact.
			if !strings.Contains(message.Content, file.ID) {
				t.Errorf("message %s does not link its file %s: %s", message.ID, file.ID, message.Content)
			}
			if got := f.store.files[f.store.KeyFromURL(file.URL)]; string(got) != "bytes of "+file.Filename {
				t.Errorf("%s holds %q", file.Filename, got)
			}
		}
	}

	claimed := claimChatTask(t, sent.TaskID)
	if len(claimed.ChatMessageAttachments) != 2 {
		t.Fatalf("the run received %d files, want 2", len(claimed.ChatMessageAttachments))
	}
	for _, file := range claimed.ChatMessageAttachments {
		if !slices.Contains(sent.AttachmentIDs, file.ID) {
			t.Errorf("the run received %s, not a copy", file.ID)
		}
		// What `multica attachment download` calls with the run's own token.
		req := withURLParam(newRequest(http.MethodGet, "/", nil), "id", file.ID)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", f.agentID)
		req.Header.Set("X-Task-ID", sent.TaskID)
		testutil.Call(t, testHandler.GetAttachmentForDownload, req).Want(http.StatusOK)
	}
}

// A publicly readable deployment links the object itself, not the API path.
func TestChatResendRewritesStorageLinks(t *testing.T) {
	f := newChatResend(t)
	var source string
	dbfx.QueryRow(t, `SELECT url FROM attachment WHERE id = $1`, f.files[0]).Scan(&source)
	var sent SendChatMessageResponse
	f.send(t, map[string]any{"content": "![workflow](" + source + ")"}).Want(http.StatusCreated).JSON(&sent)
	var content, copied string
	dbfx.QueryRow(t, `SELECT content FROM chat_message WHERE id = $1`, sent.MessageID).Scan(&content)
	dbfx.QueryRow(t, `SELECT url FROM attachment WHERE chat_message_id = $1 AND filename = 'workflow.png'`, sent.MessageID).Scan(&copied)
	if content != "![workflow]("+copied+")" {
		t.Errorf("content = %s, want a link to %s", content, copied)
	}
}

func TestChatResendLeavesNothingBehindWhenItFails(t *testing.T) {
	t.Run("the second file cannot be copied", func(t *testing.T) {
		f := newChatResend(t)
		before := f.store.keys()
		f.store.beforeCopy = func(n int) error {
			if n == 2 {
				return errors.New("storage unavailable")
			}
			return nil
		}
		f.send(t, nil).Want(http.StatusBadGateway)
		f.wantNothingSent(t, before)
	})
	t.Run("the chat is archived while copying", func(t *testing.T) {
		f := newChatResend(t)
		before := f.store.keys()
		f.store.beforeCopy = func(int) error {
			dbfx.Exec(t, `UPDATE chat_session SET status = 'archived' WHERE id = $1`, f.sessionID)
			return nil
		}
		f.send(t, nil).Want(http.StatusConflict)
		f.wantNothingSent(t, before)
	})
	t.Run("the client goes away while copying", func(t *testing.T) {
		f := newChatResend(t)
		before := f.store.keys()
		ctx, cancel := context.WithCancel(t.Context())
		f.store.beforeCopy = func(n int) error {
			if n == 2 {
				cancel()
			}
			return nil
		}
		req := newRequest(http.MethodPost, "/messages", map[string]any{"content": f.content, "resend_message_id": f.messageID})
		req = withURLParam(withChatTestWorkspaceCtx(t, req.WithContext(ctx)), "sessionId", f.sessionID)
		testutil.Call(t, testHandler.SendChatMessage, req)
		f.wantNothingSent(t, before)
	})
	t.Run("the workspace is out of storage", func(t *testing.T) {
		f := newChatResend(t)
		before := f.store.keys()
		dbfx.Cleanup(t, `DELETE FROM entitlement_limit_overage WHERE workspace_id = $1 AND gate = 'storage_bytes'`, testWorkspaceID)
		dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE workspace_id = $1 AND type = 'storage_quota_exceeded'`, testWorkspaceID)
		useStorageLimit(t, testWorkspaceID, entitlement.ActionEnforce, 1)
		resp := f.send(t, nil).Want(http.StatusForbidden)
		if !bytes.Contains(resp.Body.Bytes(), []byte(storageLimitReachedCode)) {
			t.Errorf("body = %s", resp.Body.String())
		}
		if f.store.copies != 0 {
			t.Errorf("%d files were copied before the limit was checked", f.store.copies)
		}
		f.wantNothingSent(t, before)
	})
}

func TestChatResendRefusesOtherMessages(t *testing.T) {
	f := newChatResend(t)
	before := f.store.keys()
	reply := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": f.sessionID, "role": "assistant", "content": "done"})
	elsewhere := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": dbfx.ChatSession(t, f.agentID), "role": "user", "content": "other chat"})
	for name, id := range map[string]string{"a reply": reply, "another chat's message": elsewhere, "a missing message": uuid.NewString()} {
		t.Run(name, func(t *testing.T) {
			f.send(t, map[string]any{"resend_message_id": id}).Want(http.StatusConflict)
		})
	}
	f.send(t, map[string]any{"resend_message_id": "not-a-uuid"}).Want(http.StatusBadRequest)
	dbfx.Exec(t, `DELETE FROM chat_message WHERE id = $1`, reply)
	f.wantNothingSent(t, before)
}

func TestChatResendSubmissionCopiesOnce(t *testing.T) {
	f := newChatResend(t)
	dbfx.Cleanup(t, `DELETE FROM chat_submission_receipt WHERE chat_session_id = $1`, f.sessionID)
	body := map[string]any{"submission_id": uuid.NewString()}
	var first, second SendChatMessageResponse
	f.send(t, body).Want(http.StatusCreated).JSON(&first)
	stored := f.store.keys()
	f.send(t, body).Want(http.StatusCreated).JSON(&second)
	if first.MessageID != second.MessageID || !slices.Equal(first.AttachmentIDs, second.AttachmentIDs) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := f.store.keys(); !slices.Equal(got, stored) {
		t.Errorf("the replay stored more objects: %v", got)
	}
}

// Copying takes time, and another tab can move the chat to another runtime
// meanwhile. The turn must run where the chat now says it runs.
func TestBuilderResendFollowsRuntimeSwitchedWhileCopying(t *testing.T) {
	_, runtimeID, _ := createRuntimeGuardAgent(t, context.Background())
	session := newBuilderSession(t)
	f := seedChatResend(t, session.SessionID, "")
	f.store.beforeCopy = func(n int) error {
		if n == 1 {
			if w := switchBuilderRuntime(t, f.sessionID, runtimeID); w.Code != http.StatusOK {
				t.Errorf("switch runtime: %d %s", w.Code, w.Body.String())
			}
		}
		return nil
	}
	var sent SendChatMessageResponse
	f.send(t, nil).Want(http.StatusCreated).JSON(&sent)
	var got string
	dbfx.QueryRow(t, `SELECT runtime_id FROM agent_task_queue WHERE id = $1`, sent.TaskID).Scan(&got)
	if got != runtimeID {
		t.Errorf("task runtime = %s, want the one the chat was switched to (%s)", got, runtimeID)
	}
}
