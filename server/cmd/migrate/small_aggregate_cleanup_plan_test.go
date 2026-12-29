package main

import (
	"strings"
	"testing"
)

// TestSmallAggregateCleanupUsesIndexes checks the statements that replace the
// chat_session, chat_message and comment foreign keys' delete actions on the
// three large tables (MUL-11572), on copies of the real tables with every index
// the migrated schema has. Each must reach its rows through an index on the
// column the key used to cover, for a typical parent and for one with far more
// rows than the rest; none may scan the table.
func TestSmallAggregateCleanupUsesIndexes(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_small_aggregate_cleanup_")
	pool := openTestPoolWithSearchPath(t, schema)
	// 2000 chats with 20 messages each, plus chat 0 with a hundred times that.
	// Most attachments and tasks belong to issues, not chats; comment 0 has
	// far more of both than the rest.
	for _, stmt := range []string{
		`CREATE TABLE chat_message (LIKE public.chat_message INCLUDING ALL)`,
		`CREATE TABLE attachment (LIKE public.attachment INCLUDING ALL)`,
		`CREATE TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL)`,
		`INSERT INTO chat_message (id, chat_session_id, role, content)
		 SELECT md5('message-' || s || '-' || n)::uuid, md5('session-' || s)::uuid, 'user', 'hello'
		 FROM generate_series(0, 2000) s,
		      LATERAL generate_series(1, CASE WHEN s = 0 THEN 2000 ELSE 20 END) n`,
		`INSERT INTO attachment (workspace_id, uploader_type, uploader_id, filename, url, content_type, size_bytes,
		                         chat_session_id, chat_message_id)
		 SELECT md5('workspace')::uuid, 'member', md5('user')::uuid, 'chat.png', 'https://files.example.test/' || s || '/' || n,
		        'image/png', 1, CASE WHEN n % 2 = 0 THEN md5('session-' || s)::uuid END, md5('message-' || s || '-' || n)::uuid
		 FROM generate_series(0, 2000) s,
		      LATERAL generate_series(1, CASE WHEN s = 0 THEN 400 ELSE 4 END) n`,
		`INSERT INTO attachment (workspace_id, uploader_type, uploader_id, filename, url, content_type, size_bytes,
		                         issue_id, comment_id)
		 SELECT md5('workspace')::uuid, 'member', md5('user')::uuid, 'issue.png', 'https://files.example.test/issue/' || n,
		        'image/png', 1, md5('issue-' || n % 5000)::uuid,
		        CASE WHEN n % 3 = 0 THEN md5('comment-' || CASE WHEN n % 30 = 0 THEN 0 ELSE n END)::uuid END
		 FROM generate_series(1, 60000) n`,
		`INSERT INTO agent_task_queue (agent_id, status, completed_at, issue_id, trigger_comment_id, chat_session_id)
		 SELECT md5('agent-' || n % 50)::uuid, 'completed', now(),
		        CASE WHEN n % 4 <> 0 THEN md5('issue-' || n % 5000)::uuid END,
		        CASE WHEN n % 4 = 1 THEN md5('comment-' || CASE WHEN n % 40 = 1 THEN 0 ELSE n END)::uuid END,
		        CASE WHEN n % 4 = 0 THEN md5('session-' || CASE WHEN n % 40 = 0 THEN 0 ELSE n % 2000 END)::uuid END
		 FROM generate_series(1, 60000) n`,
		`ANALYZE chat_message`,
		`ANALYZE attachment`,
		`ANALYZE agent_task_queue`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	messages := func(parent string) string {
		return "ARRAY[md5('message-" + parent + "-1')::uuid, md5('message-" + parent + "-2')::uuid]"
	}
	comments := func(parent string) string {
		return "ARRAY[md5('comment-" + parent + "')::uuid, md5('comment-3')::uuid]"
	}
	for _, statement := range []struct {
		file, header string
		// args binds the statement's parameters for one parent; generic
		// replaces them with placeholders for the generic plan.
		args    func(parent string) *strings.Replacer
		generic *strings.Replacer
		// want is what each index lookup's condition starts with.
		want []string
	}{
		{
			file: "chat.sql", header: "LockChatMessagesBySession :many",
			args:    func(p string) *strings.Replacer { return strings.NewReplacer("$1", "md5('session-"+p+"')::uuid") },
			generic: strings.NewReplacer(),
			want:    []string{"(chat_session_id = "},
		},
		{
			file: "chat.sql", header: "DeleteChatMessagesBySession :exec",
			args:    func(p string) *strings.Replacer { return strings.NewReplacer("$1", "md5('session-"+p+"')::uuid") },
			generic: strings.NewReplacer(),
			want:    []string{"(chat_session_id = "},
		},
		{
			file: "chat.sql", header: "DeleteChatSessionAttachments :many",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer(
					"sqlc.arg(chat_session_id)", "md5('session-"+p+"')::uuid",
					"sqlc.arg(chat_message_ids)::uuid[]", messages(p))
			},
			generic: strings.NewReplacer("sqlc.arg(chat_session_id)", "$1", "sqlc.arg(chat_message_ids)", "$2"),
			want:    []string{"(chat_session_id = ", "(chat_message_id = ANY "},
		},
		{
			file: "chat.sql", header: "DetachTasksFromChatSession :exec",
			args:    func(p string) *strings.Replacer { return strings.NewReplacer("$1", "md5('session-"+p+"')::uuid") },
			generic: strings.NewReplacer(),
			want:    []string{"(chat_session_id = "},
		},
		{
			file: "attachment.sql", header: "DeleteChatMessageAttachments :many",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@chat_message_ids::uuid[]", messages(p))
			},
			generic: strings.NewReplacer("@chat_message_ids", "$1"),
			want:    []string{"(chat_message_id = ANY "},
		},
		{
			file: "attachment.sql", header: "DeleteCommentAttachments :many",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@comment_ids::uuid[]", comments(p), "@workspace_id", "md5('workspace')::uuid")
			},
			generic: strings.NewReplacer("@comment_ids", "$1", "@workspace_id", "$2"),
			want:    []string{"(comment_id = ANY "},
		},
		{
			file: "agent.sql", header: "DetachTasksFromComments :exec",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@comment_ids::uuid[]", comments(p))
			},
			generic: strings.NewReplacer("@comment_ids", "$1"),
			want:    []string{"(trigger_comment_id = ANY "},
		},
	} {
		query := readNamedQuery(t, statement.file, statement.header)
		plans := map[string]string{"generic": explainGeneric(t, ctx, pool, statement.generic.Replace(query))}
		for _, parent := range []string{"0", "1"} {
			plans["parent "+parent] = explainPlan(t, ctx, pool, statement.args(parent).Replace(query))
		}
		for name, plan := range plans {
			if strings.Contains(plan, "Seq Scan") {
				t.Errorf("%s (%s) scans the table:\n%s", statement.header, name, plan)
			}
			for _, cond := range statement.want {
				if !strings.Contains(plan, "Index Cond: "+cond) {
					t.Errorf("%s (%s): want an index lookup on %s:\n%s", statement.header, name, cond, plan)
				}
			}
		}
	}
}
