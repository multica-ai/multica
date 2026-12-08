package handler

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestChatFolderAssignment(t *testing.T) {
	agentID := dbfx.Agent(t, "Chat folders agent", dbfx.Runtime(t, "Chat folders runtime"))
	other := createPlainMember(t, "chat-folders-"+uuid.NewString()+"@example.test")
	foreignFolder := dbfx.Insert(t, "chat_folder", testutil.Cols{
		"workspace_id": testWorkspaceID, "creator_id": other, "name": "Private folder",
	})
	dbfx.Cleanup(t, "DELETE FROM chat_folder WHERE id = $1", foreignFolder)

	newFolder := func(name string) string {
		var folder db.ChatFolder
		testutil.Call(t, testHandler.CreateChatFolder, withChatTestWorkspaceCtx(t,
			newRequest(http.MethodPost, "/api/chat/folders", map[string]string{"name": name}),
		)).Want(http.StatusCreated).JSON(&folder)
		id := uuidToString(folder.ID)
		dbfx.Cleanup(t, "DELETE FROM chat_folder WHERE id = $1", id)
		return id
	}
	first, second := newFolder("First"), newFolder("Second")

	var session ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, withChatTestWorkspaceCtx(t,
		newRequest(http.MethodPost, "/api/chat/sessions", map[string]string{"agent_id": agentID, "folder_id": first}),
	)).Want(http.StatusCreated).JSON(&session)
	dbfx.Cleanup(t, "DELETE FROM chat_session WHERE id = $1", session.ID)
	if session.FolderID == nil || *session.FolderID != first {
		t.Fatalf("created conversation folder = %v, want %s", session.FolderID, first)
	}

	move := func(folder string, status int) {
		request := withChatTestWorkspaceCtx(t,
			newRequest(http.MethodPatch, "/api/chat/sessions/"+session.ID+"/folder", map[string]string{"folder_id": folder}),
		)
		testutil.Call(t, testHandler.SetChatSessionFolder, withURLParam(request, "sessionId", session.ID)).Want(status)
	}
	move(foreignFolder, http.StatusNotFound)
	move(second, http.StatusNoContent)

	assertFolder := func(want *string) {
		t.Helper()
		var sessions []ChatSessionResponse
		testutil.Call(t, testHandler.ListChatSessions, withChatTestWorkspaceCtx(t,
			newRequest(http.MethodGet, "/api/chat/sessions?status=all", nil),
		)).Want(http.StatusOK).JSON(&sessions)
		for _, listed := range sessions {
			if listed.ID == session.ID {
				if (want == nil && listed.FolderID != nil) ||
					(want != nil && (listed.FolderID == nil || *listed.FolderID != *want)) {
					t.Fatalf("listed folder = %v, want %v", listed.FolderID, want)
				}
				if listed.UpdatedAt != session.UpdatedAt {
					t.Errorf("moving changed last activity: %s -> %s", session.UpdatedAt, listed.UpdatedAt)
				}
				return
			}
		}
		t.Fatalf("session %s missing from the conversation list", session.ID)
	}
	assertFolder(&second)

	request := withChatTestWorkspaceCtx(t, newRequest(http.MethodDelete, "/api/chat/folders/"+second, nil))
	testutil.Call(t, testHandler.DeleteChatFolder, withURLParam(request, "folderId", second)).Want(http.StatusNoContent)
	assertFolder(nil)
}
