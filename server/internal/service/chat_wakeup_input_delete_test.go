package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A silent wakeup turn's hidden input row is deleted with whatever names it,
// without the attachment foreign key's cascade (MUL-11572; migration 971
// dropped the key).
func TestSilentChatWakeupInput_DeletesItsAttachmentsWithoutForeignKey(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	seed := testutil.New(pool, "", "")
	ref := testutil.Reference{Table: "attachment", Column: "chat_message_id", Parent: "chat_message"}
	if name := seed.ForeignKey(t, ref); name != "" {
		t.Fatalf("%s is still enforced by %s, whose cascade would do the cleanup this test checks", ref, name)
	}
	suffix := uuid.NewString()
	userID := seed.User(t, "Wakeup Owner", "wakeup-owner-"+suffix+"@multica.test")
	workspaceID := seed.Workspace(t, "Wakeup", "wakeup-input-delete-"+suffix)
	fx := testutil.New(pool, workspaceID, userID)
	runtimeID := fx.Runtime(t, "Wakeup Runtime")
	agentID := fx.Agent(t, "Wakeup Agent", runtimeID)
	sessionID := fx.ChatSession(t, agentID)
	taskID := fx.Task(t, agentID, testutil.Cols{"chat_session_id": sessionID, "runtime_id": runtimeID, "status": "running"})
	message := func(kind string) string {
		return fx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": sessionID, "role": "user", "content": "check in", "task_id": taskID, "message_kind": kind,
		})
	}
	wakeupInput, kept := message("wakeup"), message("text")
	attachment := func(messageID string) {
		fx.Insert(t, "attachment", testutil.Cols{
			"workspace_id": workspaceID, "uploader_type": "member", "uploader_id": userID, "filename": "note.txt",
			"url": "https://files.example.test/" + messageID, "content_type": "text/plain", "size_bytes": 1,
			"chat_session_id": sessionID, "chat_message_id": messageID,
		})
	}
	attachment(wakeupInput)
	attachment(kept)

	q := db.New(pool)
	task, err := q.GetAgentTask(ctx, util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	silent, err := chatWakeupTurnIsSilent(ctx, q, task, true)
	if err != nil {
		t.Fatal(err)
	}
	if !silent {
		t.Fatal("an empty wakeup turn should be silent")
	}
	if n := fx.Count(t, `SELECT count(*) FROM chat_message WHERE id = $1`, wakeupInput); n != 0 {
		t.Fatal("the hidden wakeup row was not deleted; the test did not exercise the delete")
	}
	if n := fx.References(t, ref, wakeupInput); n != 0 {
		t.Errorf("%d rows of %s still point at the deleted wakeup row", n, ref)
	}
	if n := fx.References(t, ref, kept); n != 1 {
		t.Errorf("another message's attachment: %d rows, want 1", n)
	}
}
