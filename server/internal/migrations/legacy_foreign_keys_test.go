package migrations

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// legacyForeignKeys is every foreign key a fully migrated database may still
// hold, as "child(columns) -> parent ON-DELETE-ACTION".
//
// Migrations from 114 on cannot add one (TestMigrationsNoForeignKeysOrCascades);
// the ones before that are being retired in batches, with their cleanup moved
// into application code (MUL-11569). The list only shrinks: the migration that
// drops a key removes its entry here in the same change. Once it is empty, this
// test becomes "the database has no foreign keys".
var legacyForeignKeys = []string{
	"activity_log(issue_id) -> issue CASCADE",
	"activity_log(workspace_id) -> workspace CASCADE",
	"agent(archived_by) -> user NO ACTION",
	"agent(owner_id) -> user NO ACTION",
	"agent(runtime_id) -> agent_runtime RESTRICT",
	"agent(workspace_id) -> workspace CASCADE",
	"agent_runtime(owner_id) -> user NO ACTION",
	"agent_runtime(workspace_id) -> workspace CASCADE",
	"agent_skill(agent_id) -> agent CASCADE",
	"agent_skill(skill_id) -> skill CASCADE",
	"agent_task_queue(agent_id) -> agent CASCADE",
	"agent_task_queue(autopilot_run_id) -> autopilot_run SET NULL",
	"agent_task_queue(chat_session_id) -> chat_session SET NULL",
	"agent_task_queue(issue_id) -> issue CASCADE",
	"agent_task_queue(parent_task_id) -> agent_task_queue SET NULL",
	"agent_task_queue(runtime_id) -> agent_runtime CASCADE",
	"agent_task_queue(trigger_comment_id) -> comment SET NULL",
	"attachment(chat_message_id) -> chat_message CASCADE",
	"attachment(chat_session_id) -> chat_session CASCADE",
	"attachment(comment_id) -> comment CASCADE",
	"attachment(issue_id) -> issue CASCADE",
	"attachment(workspace_id) -> workspace CASCADE",
	"autopilot(project_id) -> project SET NULL",
	"autopilot(workspace_id) -> workspace CASCADE",
	"autopilot_run(autopilot_id) -> autopilot CASCADE",
	"autopilot_run(issue_id) -> issue SET NULL",
	"autopilot_run(squad_id) -> squad SET NULL",
	"autopilot_run(task_id) -> agent_task_queue SET NULL",
	"autopilot_trigger(autopilot_id) -> autopilot CASCADE",
	"chat_message(chat_session_id) -> chat_session CASCADE",
	"chat_session(agent_id) -> agent CASCADE",
	"chat_session(creator_id) -> user CASCADE",
	"chat_session(runtime_id) -> agent_runtime SET NULL",
	"chat_session(workspace_id) -> workspace CASCADE",
	"comment(issue_id) -> issue CASCADE",
	"comment(parent_id) -> comment CASCADE",
	"comment(workspace_id) -> workspace CASCADE",
	"comment_reaction(comment_id) -> comment CASCADE",
	"comment_reaction(workspace_id) -> workspace CASCADE",
	"daemon_connection(agent_id) -> agent CASCADE",
	"daemon_token(workspace_id) -> workspace CASCADE",
	"feedback(user_id) -> user CASCADE",
	"feedback(workspace_id) -> workspace SET NULL",
	"github_installation(connected_by_id) -> user SET NULL",
	"github_installation(workspace_id) -> workspace CASCADE",
	"github_pull_request(workspace_id) -> workspace CASCADE",
	"github_pull_request_check_suite(pr_id) -> github_pull_request CASCADE",
	"inbox_item(issue_id) -> issue CASCADE",
	"inbox_item(workspace_id) -> workspace CASCADE",
	"issue(parent_issue_id) -> issue SET NULL",
	"issue(project_id) -> project SET NULL",
	"issue(workspace_id) -> workspace CASCADE",
	"issue_dependency(depends_on_issue_id) -> issue CASCADE",
	"issue_dependency(issue_id) -> issue CASCADE",
	"issue_label(workspace_id) -> workspace CASCADE",
	"issue_pull_request(issue_id) -> issue CASCADE",
	"issue_pull_request(pull_request_id) -> github_pull_request CASCADE",
	"issue_reaction(issue_id) -> issue CASCADE",
	"issue_reaction(workspace_id) -> workspace CASCADE",
	"issue_subscriber(issue_id) -> issue CASCADE",
	"issue_to_label(issue_id) -> issue CASCADE",
	"issue_to_label(label_id) -> issue_label CASCADE",
	"lark_binding_token(installation_id) -> lark_installation CASCADE",
	"lark_binding_token(workspace_id) -> workspace CASCADE",
	"lark_chat_session_binding(chat_session_id) -> chat_session CASCADE",
	"lark_chat_session_binding(installation_id) -> lark_installation CASCADE",
	"lark_inbound_audit(installation_id) -> lark_installation SET NULL",
	"lark_inbound_message_dedup(installation_id) -> lark_installation CASCADE",
	"lark_installation(agent_id) -> agent CASCADE",
	"lark_installation(installer_user_id) -> user RESTRICT",
	"lark_installation(workspace_id) -> workspace CASCADE",
	"lark_outbound_card_message(chat_session_id) -> chat_session CASCADE",
	"lark_outbound_card_message(task_id) -> agent_task_queue SET NULL",
	"lark_user_binding(installation_id, workspace_id) -> lark_installation CASCADE",
	"lark_user_binding(workspace_id, multica_user_id) -> member CASCADE",
	"member(user_id) -> user CASCADE",
	"member(workspace_id) -> workspace CASCADE",
	"notification_preference(user_id) -> user CASCADE",
	"notification_preference(workspace_id) -> workspace CASCADE",
	"personal_access_token(user_id) -> user CASCADE",
	"pinned_item(user_id) -> user CASCADE",
	"pinned_item(workspace_id) -> workspace CASCADE",
	"project(workspace_id) -> workspace CASCADE",
	"project_resource(project_id) -> project CASCADE",
	"project_resource(workspace_id) -> workspace CASCADE",
	"skill(created_by) -> user NO ACTION",
	"skill(workspace_id) -> workspace CASCADE",
	"skill_file(skill_id) -> skill CASCADE",
	"squad(leader_id) -> agent RESTRICT",
	"squad(workspace_id) -> workspace CASCADE",
	"squad_member(squad_id) -> squad CASCADE",
	"task_message(task_id) -> agent_task_queue CASCADE",
	"task_token(agent_id) -> agent CASCADE",
	"task_token(task_id) -> agent_task_queue CASCADE",
	"task_token(user_id) -> user CASCADE",
	"task_token(workspace_id) -> workspace CASCADE",
	"task_usage(task_id) -> agent_task_queue CASCADE",
	"webhook_delivery(autopilot_id) -> autopilot CASCADE",
	"webhook_delivery(autopilot_run_id) -> autopilot_run SET NULL",
	"webhook_delivery(workspace_id) -> workspace CASCADE",
	"workspace_invitation(invitee_user_id) -> user NO ACTION",
	"workspace_invitation(inviter_id) -> user NO ACTION",
	"workspace_invitation(workspace_id) -> workspace CASCADE",
}

// legacyForeignKeysQuery describes each foreign key in the public schema the
// way legacyForeignKeys lists it. Scratch schemas other tests create are not
// part of the migrated database and are left out.
const legacyForeignKeysQuery = `
SELECT format('%s(%s) -> %s %s',
       child.relname,
       (SELECT string_agg(a.attname, ', ' ORDER BY k.ord)
          FROM unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord)
          JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum),
       parent.relname,
       CASE c.confdeltype
           WHEN 'a' THEN 'NO ACTION'
           WHEN 'r' THEN 'RESTRICT'
           WHEN 'c' THEN 'CASCADE'
           WHEN 'n' THEN 'SET NULL'
           WHEN 'd' THEN 'SET DEFAULT'
       END)
FROM pg_constraint c
JOIN pg_class child ON child.oid = c.conrelid
JOIN pg_class parent ON parent.oid = c.confrelid
WHERE c.contype = 'f'
  AND c.connamespace = 'public'::regnamespace
`

func TestLegacyForeignKeysMatchList(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, legacyForeignKeysQuery)
	if err != nil {
		t.Fatalf("list foreign keys: %v", err)
	}
	var actual []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan foreign key: %v", err)
		}
		actual = append(actual, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list foreign keys: %v", err)
	}

	listed := make(map[string]int, len(legacyForeignKeys))
	for _, key := range legacyForeignKeys {
		listed[key]++
		if listed[key] > 1 {
			t.Errorf("legacyForeignKeys lists %q twice", key)
		}
	}
	for _, key := range actual {
		if listed[key] == 0 {
			t.Errorf("the database has foreign key %q, which legacyForeignKeys does not list; "+
				"enforce the relationship and its cleanup in application code instead", key)
			continue
		}
		listed[key]--
	}
	for _, key := range legacyForeignKeys {
		if listed[key] > 0 {
			t.Errorf("legacyForeignKeys lists %q, but the database no longer has it; remove the entry", key)
			listed[key] = 0
		}
	}
}
