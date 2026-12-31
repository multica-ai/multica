package testutil

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// lastKey is one of the relationships migrations 993-1026 dropped, and what its
// key did when the parent went: cascade, set the column to NULL, or refuse.
type lastKey struct {
	Reference
	onDelete string
}

var lastKeys = []lastKey{
	{Reference{"agent", "runtime_id", "agent_runtime"}, "restrict"},
	{Reference{"agent_skill", "agent_id", "agent"}, "cascade"},
	{Reference{"agent_task_queue", "agent_id", "agent"}, "cascade"},
	{Reference{"agent_task_queue", "issue_id", "issue"}, "cascade"},
	{Reference{"agent_task_queue", "parent_task_id", "agent_task_queue"}, "set null"},
	{Reference{"agent_task_queue", "runtime_id", "agent_runtime"}, "cascade"},
	{Reference{"activity_log", "issue_id", "issue"}, "cascade"},
	{Reference{"attachment", "issue_id", "issue"}, "cascade"},
	{Reference{"autopilot_run", "autopilot_id", "autopilot"}, "cascade"},
	{Reference{"autopilot_run", "issue_id", "issue"}, "set null"},
	{Reference{"autopilot_run", "task_id", "agent_task_queue"}, "set null"},
	{Reference{"autopilot_trigger", "autopilot_id", "autopilot"}, "cascade"},
	{Reference{"chat_session", "agent_id", "agent"}, "cascade"},
	{Reference{"chat_session", "runtime_id", "agent_runtime"}, "set null"},
	{Reference{"comment", "issue_id", "issue"}, "cascade"},
	{Reference{"daemon_connection", "agent_id", "agent"}, "cascade"},
	{Reference{"inbox_item", "issue_id", "issue"}, "cascade"},
	{Reference{"issue", "parent_issue_id", "issue"}, "set null"},
	{Reference{"issue_dependency", "depends_on_issue_id", "issue"}, "cascade"},
	{Reference{"issue_dependency", "issue_id", "issue"}, "cascade"},
	{Reference{"issue_pull_request", "issue_id", "issue"}, "cascade"},
	{Reference{"issue_reaction", "issue_id", "issue"}, "cascade"},
	{Reference{"issue_subscriber", "issue_id", "issue"}, "cascade"},
	{Reference{"issue_to_label", "issue_id", "issue"}, "cascade"},
	{Reference{"issue_to_label", "label_id", "issue_label"}, "cascade"},
	{Reference{"lark_binding_token", "installation_id", "lark_installation"}, "cascade"},
	{Reference{"lark_chat_session_binding", "installation_id", "lark_installation"}, "cascade"},
	{Reference{"lark_inbound_audit", "installation_id", "lark_installation"}, "set null"},
	{Reference{"lark_inbound_message_dedup", "installation_id", "lark_installation"}, "cascade"},
	{Reference{"lark_installation", "agent_id", "agent"}, "cascade"},
	{Reference{"lark_outbound_card_message", "task_id", "agent_task_queue"}, "set null"},
	{Reference{"lark_user_binding", "installation_id", "lark_installation"}, "cascade"},
	{Reference{"squad", "leader_id", "agent"}, "restrict"},
	{Reference{"squad_member", "squad_id", "squad"}, "cascade"},
	{Reference{"task_message", "task_id", "agent_task_queue"}, "cascade"},
	{Reference{"task_token", "agent_id", "agent"}, "cascade"},
	{Reference{"task_token", "task_id", "agent_task_queue"}, "cascade"},
	{Reference{"task_usage", "task_id", "agent_task_queue"}, "cascade"},
	{Reference{"webhook_delivery", "autopilot_id", "autopilot"}, "cascade"},
}

// ownedRows is a workspace with a row in every relationship of lastKeys, the
// parents of those rows by table, and the rows that must outlive a delete of
// one parent: a child task and a child issue, which only lose their parent
// pointer, and the issue the doomed one depends on.
type ownedRows struct {
	f                                    *Fixture
	parents                              map[string]string
	childTask, childIssue, otherIssue    string
	run, cardMessage, audit, chatSession string
}

func seedOwnedRows(t *testing.T, root *Fixture) ownedRows {
	t.Helper()
	wsID := root.Workspace(t, "Owned rows", "owned-"+uuid.NewString())
	f := New(testPool, wsID, root.UserID)

	runtime := f.Runtime(t, "owned runtime")
	agent := f.Agent(t, "owned agent", runtime)
	issue := f.Issue(t, "owned issue")
	label := f.Insert(t, "issue_label", Cols{"workspace_id": wsID, "name": "owned-" + uuid.NewString(), "color": "red"})
	squad := f.Squad(t, "owned squad", agent)
	autopilot := f.Insert(t, "autopilot", Cols{
		"workspace_id": wsID, "title": "owned autopilot", "assignee_id": agent, "created_by_type": "member", "created_by_id": f.UserID,
	})
	installation := f.Insert(t, "lark_installation", Cols{
		"workspace_id": wsID, "agent_id": agent, "app_id": "cli_" + uuid.NewString(),
		"app_secret_encrypted": []byte("secret"), "bot_open_id": "ou_bot", "installer_user_id": f.UserID,
	})
	chat := f.ChatSession(t, agent, Cols{"runtime_id": runtime})
	task := f.Task(t, agent, Cols{"issue_id": issue, "runtime_id": runtime, "status": "completed", "completed_at": Raw("now()")})

	o := ownedRows{f: f, chatSession: chat, parents: map[string]string{
		"agent_runtime": runtime, "agent": agent, "issue": issue, "issue_label": label, "squad": squad,
		"autopilot": autopilot, "lark_installation": installation, "agent_task_queue": task,
	}}
	o.childTask = f.Task(t, agent, Cols{"parent_task_id": task, "status": "completed", "completed_at": Raw("now()")})
	o.childIssue = f.Issue(t, "owned child issue", Cols{"parent_issue_id": issue})
	o.otherIssue = f.Issue(t, "owned other issue")

	skill := f.Insert(t, "skill", Cols{"workspace_id": wsID, "name": "owned-" + uuid.NewString()})
	f.Exec(t, `INSERT INTO agent_skill (agent_id, skill_id) VALUES ($1, $2)`, agent, skill)
	f.Insert(t, "daemon_connection", Cols{"agent_id": agent, "daemon_id": "owned-daemon"})
	f.Insert(t, "task_token", Cols{
		"token_hash": uuid.NewString(), "task_id": task, "agent_id": agent, "workspace_id": wsID,
		"user_id": f.UserID, "expires_at": Raw("now() + interval '1 hour'"),
	})
	f.Insert(t, "task_message", Cols{"task_id": task, "seq": 1, "type": "text"})
	f.Insert(t, "task_usage", Cols{"task_id": task, "model": "owned-model"})
	o.cardMessage = f.Insert(t, "lark_outbound_card_message", Cols{
		"chat_session_id": chat, "task_id": task, "lark_chat_id": "oc_" + chat, "lark_card_message_id": "om_" + chat,
	})
	o.run = f.Insert(t, "autopilot_run", Cols{"autopilot_id": autopilot, "source": "manual", "status": "completed", "issue_id": issue, "task_id": task})
	trigger := f.Insert(t, "autopilot_trigger", Cols{"autopilot_id": autopilot, "kind": "webhook"})
	f.Insert(t, "webhook_delivery", Cols{"workspace_id": wsID, "autopilot_id": autopilot, "trigger_id": trigger, "provider": "generic"})
	f.Insert(t, "squad_member", Cols{"squad_id": squad, "member_type": "agent", "member_id": agent})

	f.Insert(t, "activity_log", Cols{"workspace_id": wsID, "issue_id": issue, "action": "created"})
	f.Insert(t, "attachment", Cols{
		"workspace_id": wsID, "issue_id": issue, "uploader_type": "member", "uploader_id": f.UserID,
		"filename": "a.txt", "url": "https://files.example.test/" + uuid.NewString(), "content_type": "text/plain", "size_bytes": 1,
	})
	f.Comment(t, issue, "owned comment")
	f.Insert(t, "inbox_item", Cols{
		"workspace_id": wsID, "issue_id": issue, "recipient_type": "member", "recipient_id": f.UserID, "type": "issue_assigned", "title": "owned",
	})
	f.Insert(t, "issue_dependency", Cols{"issue_id": issue, "depends_on_issue_id": o.otherIssue, "type": "blocks"})
	f.Insert(t, "issue_dependency", Cols{"issue_id": o.otherIssue, "depends_on_issue_id": issue, "type": "blocks"})
	f.Exec(t, `INSERT INTO issue_pull_request (issue_id, pull_request_id) VALUES ($1, $2)`, issue, uuid.NewString())
	f.Insert(t, "issue_reaction", Cols{"issue_id": issue, "workspace_id": wsID, "actor_type": "member", "actor_id": f.UserID, "emoji": "+1"})
	f.Exec(t, `INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason) VALUES ($1, 'member', $2, 'creator')`, issue, f.UserID)
	f.Exec(t, `INSERT INTO issue_to_label (issue_id, label_id) VALUES ($1, $2)`, issue, label)

	f.Exec(t, `INSERT INTO lark_binding_token (token_hash, workspace_id, installation_id, lark_open_id, expires_at)
VALUES ($1, $2, $3, 'ou_owned', now() + interval '5 minutes')`, uuid.NewString(), wsID, installation)
	f.Insert(t, "lark_chat_session_binding", Cols{
		"chat_session_id": chat, "installation_id": installation, "lark_chat_id": "oc_" + chat, "lark_chat_type": "p2p",
	})
	o.audit = f.Insert(t, "lark_inbound_audit", Cols{"installation_id": installation, "event_type": "message", "drop_reason": "owned"})
	f.Exec(t, `INSERT INTO lark_inbound_message_dedup (installation_id, message_id) VALUES ($1, $2)`, installation, "om_"+uuid.NewString())
	f.Insert(t, "lark_user_binding", Cols{
		"workspace_id": wsID, "multica_user_id": f.UserID, "installation_id": installation, "lark_open_id": "ou_owned",
	})

	for _, key := range lastKeys {
		if n := f.References(t, key.Reference, o.parents[key.Parent]); n == 0 {
			t.Fatalf("seed: no row in %s", key)
		}
	}
	return o
}

// requireCleared fails for every relationship to parent (a table name) that
// still names it, and for every SET NULL child that went with it instead of
// letting go.
func (o ownedRows) requireCleared(t *testing.T, parent string) {
	t.Helper()
	for _, key := range lastKeys {
		if key.Parent == parent {
			if n := o.f.References(t, key.Reference, o.parents[parent]); n != 0 {
				t.Errorf("%d rows of %s still name the deleted %s", n, key, parent)
			}
		}
	}
}

func (o ownedRows) requireRows(t *testing.T, table string, ids ...string) {
	t.Helper()
	if n := o.f.Count(t, "SELECT count(*) FROM "+quoteIdent(table)+" WHERE id = ANY($1::uuid[])", ids); n != len(ids) {
		t.Errorf("%d of %d %s rows survived; they should have", n, len(ids), table)
	}
}

func (o ownedRows) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// The statements in owners.go and the new arms of DeleteAgentsWhere and
// DeleteWorkspacesWhere stand in for the last foreign keys, and fixture
// cleanups ignore their errors, so a statement that fails, misses a table or
// deletes a row a SET NULL key would have kept would only show up as rows
// piling up in, or vanishing from, the shared database.
func TestCleanupStatementsDoWhatTheLastKeysDid(t *testing.T) {
	root := newFixture(t)

	t.Run("task", func(t *testing.T) {
		o := seedOwnedRows(t, root)
		o.exec(t, DeleteTaskByID, o.parents["agent_task_queue"])
		o.requireCleared(t, "agent_task_queue")
		o.requireRows(t, "agent_task_queue", o.childTask)
		o.requireRows(t, "autopilot_run", o.run)
		o.requireRows(t, "lark_outbound_card_message", o.cardMessage)
	})

	t.Run("issue", func(t *testing.T) {
		o := seedOwnedRows(t, root)
		o.exec(t, DeleteIssueByID, o.parents["issue"])
		o.requireCleared(t, "issue")
		o.requireCleared(t, "agent_task_queue")
		o.requireRows(t, "issue", o.childIssue, o.otherIssue)
		o.requireRows(t, "agent_task_queue", o.childTask)
		o.requireRows(t, "autopilot_run", o.run)
		o.requireRows(t, "lark_outbound_card_message", o.cardMessage)
	})

	t.Run("agent", func(t *testing.T) {
		o := seedOwnedRows(t, root)
		agent := o.parents["agent"]
		o.exec(t, DeleteAgentByID, agent)
		o.requireRows(t, "agent", agent) // squad.leader_id was ON DELETE RESTRICT
		o.exec(t, DeleteSquadByID, o.parents["squad"])
		o.exec(t, DeleteAgentByID, agent)
		o.requireCleared(t, "agent")
		o.requireCleared(t, "agent_task_queue")
		o.requireCleared(t, "lark_installation")
		o.requireRows(t, "autopilot_run", o.run)
		o.requireRows(t, "lark_inbound_audit", o.audit)
	})

	t.Run("runtime", func(t *testing.T) {
		o := seedOwnedRows(t, root)
		runtime := o.parents["agent_runtime"]
		o.exec(t, DeleteRuntimeByID, runtime)
		o.requireRows(t, "agent_runtime", runtime) // agent.runtime_id was ON DELETE RESTRICT
		o.exec(t, `UPDATE agent SET runtime_id = NULL WHERE id = $1`, o.parents["agent"])
		o.exec(t, DeleteRuntimeByID, runtime)
		o.requireCleared(t, "agent_runtime")
		o.requireCleared(t, "agent_task_queue")
		o.requireRows(t, "chat_session", o.chatSession)
	})

	for _, tc := range []struct{ parent, sql string }{
		{"autopilot", DeleteAutopilotByID},
		{"squad", DeleteSquadByID},
		{"issue_label", DeleteLabelByID},
		{"lark_installation", DeleteLarkInstallationByID},
	} {
		t.Run(tc.parent, func(t *testing.T) {
			o := seedOwnedRows(t, root)
			o.exec(t, tc.sql, o.parents[tc.parent])
			o.requireCleared(t, tc.parent)
		})
	}

	t.Run("workspace", func(t *testing.T) {
		o := seedOwnedRows(t, root)
		o.exec(t, DeleteWorkspaceByID, o.f.WorkspaceID)
		for parent := range o.parents {
			o.requireCleared(t, parent)
		}
		if n := o.f.Count(t, `
SELECT (SELECT count(*) FROM agent_task_queue WHERE id = $1)
     + (SELECT count(*) FROM lark_inbound_audit WHERE id = $2)`, o.childTask, o.audit); n != 1 {
			t.Errorf("want the child task gone and the audit row kept, got %d of the 2", n)
		}
	})

	// The fixture's own cleanups pick the statement for each parent table, so a
	// parent missing there falls back to a plain DELETE and strands whatever
	// pointed at it in the shared database.
	t.Run("fixture cleanup", func(t *testing.T) {
		var o ownedRows
		t.Run("seed", func(t *testing.T) { o = seedOwnedRows(t, root) })
		for _, key := range lastKeys {
			if n := o.f.References(t, key.Reference, o.parents[key.Parent]); n != 0 {
				t.Errorf("fixture cleanup left %d rows of %s", n, key)
			}
		}
	})
}
