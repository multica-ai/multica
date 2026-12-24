package testutil

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// chatRows is a chat session with a row in every table that used to go with it
// through a foreign key (migrations 966-971).
type chatRows struct {
	session, message, task string
}

func seedChatRows(t *testing.T, f *Fixture, agentID, runtimeID, installationID string) chatRows {
	t.Helper()
	c := chatRows{session: f.ChatSession(t, agentID)}
	c.task = f.Task(t, agentID, Cols{"runtime_id": runtimeID, "chat_session_id": c.session, "status": "completed", "completed_at": Raw("now()")})
	c.message = f.Insert(t, "chat_message", Cols{"chat_session_id": c.session, "role": "user", "content": "hi", "task_id": c.task})
	for _, cols := range []Cols{{"chat_session_id": c.session}, {"chat_message_id": c.message}} {
		cols["workspace_id"], cols["uploader_type"], cols["uploader_id"] = f.WorkspaceID, "member", f.UserID
		cols["filename"], cols["url"], cols["content_type"], cols["size_bytes"] = "a.txt", "https://files.example.test/"+uuid.NewString(), "text/plain", 1
		f.Insert(t, "attachment", cols)
	}
	f.Insert(t, "lark_outbound_card_message", Cols{"chat_session_id": c.session, "lark_chat_id": "oc_" + c.session, "lark_card_message_id": "om_" + c.session})
	if installationID != "" {
		f.Insert(t, "lark_chat_session_binding", Cols{
			"chat_session_id": c.session, "installation_id": installationID, "lark_chat_id": "oc_" + c.session, "lark_chat_type": "p2p",
		})
	}
	return c
}

// chatRowsLeft counts what still names the session or its message, and the
// tasks still attached to the session.
func chatRowsLeft(t *testing.T, f *Fixture, c chatRows) int {
	t.Helper()
	return f.Count(t, `
SELECT (SELECT count(*) FROM chat_message WHERE chat_session_id = $1)
     + (SELECT count(*) FROM attachment WHERE chat_session_id = $1 OR chat_message_id = $2)
     + (SELECT count(*) FROM lark_outbound_card_message WHERE chat_session_id = $1)
     + (SELECT count(*) FROM lark_chat_session_binding WHERE chat_session_id = $1)
     + (SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1)`, c.session, c.message)
}

// skillRowsLeft counts the files and agent assignments that still name skillID.
func skillRowsLeft(t *testing.T, f *Fixture, skillID string) int {
	t.Helper()
	return f.Count(t, `
SELECT (SELECT count(*) FROM skill_file WHERE skill_id = $1)
     + (SELECT count(*) FROM agent_skill WHERE skill_id = $1)`, skillID)
}

func seedSkill(t *testing.T, f *Fixture, agentID string) string {
	t.Helper()
	id := f.Insert(t, "skill", Cols{"workspace_id": f.WorkspaceID, "name": "skill-" + uuid.NewString()})
	f.Insert(t, "skill_file", Cols{"skill_id": id, "path": "notes.md", "content": "notes"})
	f.InsertNoID(t, "agent_skill", Cols{"agent_id": agentID, "skill_id": id}, "agent_id = $1 AND skill_id = $2", agentID, id)
	return id
}

// The cleanup statements stand in for keys that no longer exist, and fixture
// cleanups ignore their errors, so a statement that fails or misses a table
// would only show up as rows piling up in the shared database. These run each
// one and check that nothing it was meant to clear is left.
func TestCleanupStatementsClearWhatTheDroppedKeysCascadedTo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	runtimeID := f.Runtime(t, "cleanup runtime")
	agentID := f.Agent(t, "cleanup agent", runtimeID)

	t.Run("chat session", func(t *testing.T) {
		doomed, kept := seedChatRows(t, f, agentID, runtimeID, ""), seedChatRows(t, f, agentID, runtimeID, "")
		if _, err := testPool.Exec(ctx, DeleteChatSessionByID, doomed.session); err != nil {
			t.Fatal(err)
		}
		if n := chatRowsLeft(t, f, doomed); n != 0 {
			t.Errorf("%d rows still name the deleted session or its message", n)
		}
		if n := f.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND chat_session_id IS NULL`, doomed.task); n != 1 {
			t.Error("the session's task should stay, detached")
		}
		if n := chatRowsLeft(t, f, kept); n != 5 {
			t.Errorf("another session kept %d of its 5 rows", n)
		}
	})

	t.Run("agent", func(t *testing.T) {
		doomedAgent := f.Agent(t, "doomed agent", runtimeID)
		doomed, kept := seedChatRows(t, f, doomedAgent, runtimeID, ""), seedChatRows(t, f, agentID, runtimeID, "")
		if _, err := testPool.Exec(ctx, DeleteAgentByID, doomedAgent); err != nil {
			t.Fatal(err)
		}
		if n := f.Count(t, `SELECT count(*) FROM chat_session WHERE id = $1`, doomed.session); n != 0 {
			t.Error("the agent's chat session survived it")
		}
		if n := chatRowsLeft(t, f, doomed); n != 0 {
			t.Errorf("%d rows still name the deleted agent's session or its message", n)
		}
		if n := chatRowsLeft(t, f, kept); n != 5 {
			t.Errorf("another agent's session kept %d of its 5 rows", n)
		}
	})

	t.Run("skill", func(t *testing.T) {
		doomed, kept := seedSkill(t, f, agentID), seedSkill(t, f, agentID)
		if _, err := testPool.Exec(ctx, DeleteSkillByID, doomed); err != nil {
			t.Fatal(err)
		}
		if n := skillRowsLeft(t, f, doomed); n != 0 {
			t.Errorf("%d rows still name the deleted skill", n)
		}
		if n := skillRowsLeft(t, f, kept); n != 2 {
			t.Errorf("another skill kept %d of its 2 rows", n)
		}
	})

	t.Run("workspace", func(t *testing.T) {
		wsID := f.Workspace(t, "Cleanup", "cleanup-"+uuid.NewString())
		ws := New(testPool, wsID, f.UserID)
		wsRuntime := ws.Runtime(t, "workspace runtime")
		wsAgent := ws.Agent(t, "workspace agent", wsRuntime)
		installation := ws.Insert(t, "lark_installation", Cols{
			"workspace_id": wsID, "agent_id": wsAgent, "app_id": "cli_" + uuid.NewString(),
			"app_secret_encrypted": []byte("secret"), "bot_open_id": "ou_bot", "installer_user_id": f.UserID,
		})
		chat := seedChatRows(t, ws, wsAgent, wsRuntime, installation)
		skill := seedSkill(t, ws, wsAgent)
		if _, err := testPool.Exec(ctx, DeleteWorkspaceByID, wsID); err != nil {
			t.Fatal(err)
		}
		if n := chatRowsLeft(t, f, chat); n != 0 {
			t.Errorf("%d rows still name the workspace's chat session or its message", n)
		}
		if n := skillRowsLeft(t, f, skill); n != 0 {
			t.Errorf("%d rows still name the workspace's skill", n)
		}
	})

	t.Run("user", func(t *testing.T) {
		userID := f.User(t, "Cleanup User", "cleanup-"+uuid.NewString()+"@multica.test")
		f.Member(t, f.WorkspaceID, userID, "member")
		installation := f.Insert(t, "lark_installation", Cols{
			"workspace_id": f.WorkspaceID, "agent_id": agentID, "app_id": "cli_" + uuid.NewString(),
			"app_secret_encrypted": []byte("secret"), "bot_open_id": "ou_bot", "installer_user_id": f.UserID,
		})
		f.Insert(t, "lark_user_binding", Cols{
			"workspace_id": f.WorkspaceID, "multica_user_id": userID, "installation_id": installation, "lark_open_id": "ou_" + userID,
		})
		creator := New(testPool, f.WorkspaceID, userID)
		chat := seedChatRows(t, creator, agentID, runtimeID, installation)
		if _, err := testPool.Exec(ctx, DeleteUserByID, userID); err != nil {
			t.Fatal(err)
		}
		if n := chatRowsLeft(t, f, chat); n != 0 {
			t.Errorf("%d rows still name the user's chat session or its message", n)
		}
		if n := f.Count(t, `SELECT count(*) FROM lark_user_binding WHERE multica_user_id = $1`, userID); n != 0 {
			t.Errorf("%d Lark bindings still name the deleted user's membership", n)
		}
	})
}
