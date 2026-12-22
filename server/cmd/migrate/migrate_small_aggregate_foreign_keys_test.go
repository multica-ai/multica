package main

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// The migrations that retire the legacy keys to chat_session, chat_message,
// comment, project, skill and member (MUL-11576), in the order they run.
var smallAggregateForeignKeyVersions = []string{
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
}

// TestSmallAggregateForeignKeysMigration runs 966-981 against the original
// shape of the sixteen keys they retire, next to keys on the same tables that
// belong to a later batch and must stay.
func TestSmallAggregateForeignKeysMigration(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_small_aggregate_fk_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, stmt := range []string{
		`CREATE TABLE agent (id uuid PRIMARY KEY)`,
		`CREATE TABLE project (id uuid PRIMARY KEY)`,
		`CREATE TABLE skill (id uuid PRIMARY KEY)`,
		`CREATE TABLE member (id uuid PRIMARY KEY, workspace_id uuid, user_id uuid, UNIQUE (workspace_id, user_id))`,
		`CREATE TABLE lark_installation (id uuid PRIMARY KEY, workspace_id uuid, UNIQUE (id, workspace_id))`,
		`CREATE TABLE issue (id uuid PRIMARY KEY, project_id uuid REFERENCES project(id) ON DELETE SET NULL)`,
		`CREATE TABLE chat_session (id uuid PRIMARY KEY, agent_id uuid REFERENCES agent(id) ON DELETE CASCADE)`,
		`CREATE TABLE chat_message (id uuid PRIMARY KEY, chat_session_id uuid REFERENCES chat_session(id) ON DELETE CASCADE)`,
		`CREATE TABLE comment (
			id uuid PRIMARY KEY,
			issue_id uuid REFERENCES issue(id) ON DELETE CASCADE,
			parent_id uuid REFERENCES comment(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE agent_task_queue (
			id uuid PRIMARY KEY,
			issue_id uuid REFERENCES issue(id) ON DELETE CASCADE,
			chat_session_id uuid REFERENCES chat_session(id) ON DELETE SET NULL,
			trigger_comment_id uuid REFERENCES comment(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE attachment (
			id uuid PRIMARY KEY,
			issue_id uuid REFERENCES issue(id) ON DELETE CASCADE,
			chat_session_id uuid REFERENCES chat_session(id) ON DELETE CASCADE,
			chat_message_id uuid REFERENCES chat_message(id) ON DELETE CASCADE,
			comment_id uuid REFERENCES comment(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE lark_chat_session_binding (
			id uuid PRIMARY KEY,
			chat_session_id uuid REFERENCES chat_session(id) ON DELETE CASCADE,
			installation_id uuid REFERENCES lark_installation(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE lark_outbound_card_message (id uuid PRIMARY KEY, chat_session_id uuid REFERENCES chat_session(id) ON DELETE CASCADE)`,
		`CREATE TABLE comment_reaction (id uuid PRIMARY KEY, comment_id uuid REFERENCES comment(id) ON DELETE CASCADE)`,
		`CREATE TABLE autopilot (id uuid PRIMARY KEY, project_id uuid REFERENCES project(id) ON DELETE SET NULL)`,
		`CREATE TABLE project_resource (id uuid PRIMARY KEY, project_id uuid REFERENCES project(id) ON DELETE CASCADE)`,
		`CREATE TABLE agent_skill (
			agent_id uuid REFERENCES agent(id) ON DELETE CASCADE,
			skill_id uuid REFERENCES skill(id) ON DELETE CASCADE,
			PRIMARY KEY (agent_id, skill_id)
		)`,
		`CREATE TABLE skill_file (id uuid PRIMARY KEY, skill_id uuid REFERENCES skill(id) ON DELETE CASCADE)`,
		`CREATE TABLE lark_user_binding (
			id uuid PRIMARY KEY,
			workspace_id uuid,
			multica_user_id uuid,
			installation_id uuid,
			CONSTRAINT lark_user_binding_member_fk FOREIGN KEY (workspace_id, multica_user_id)
				REFERENCES member(workspace_id, user_id) ON DELETE CASCADE,
			CONSTRAINT lark_user_binding_installation_fk FOREIGN KEY (installation_id, workspace_id)
				REFERENCES lark_installation(id, workspace_id) ON DELETE CASCADE
		)`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(scratchForeignKeys(t, ctx, pool, schema)); got != 23 {
		t.Fatalf("scratch schema has %d foreign keys, want 23", got)
	}

	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string) {
		t.Helper()
		versions := slices.Clone(smallAggregateForeignKeyVersions)
		if direction == "down" {
			slices.Reverse(versions)
		}
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("migrate %s: %v", direction, err)
		}
		got := scratchForeignKeys(t, ctx, pool, schema)
		// The keys to agent, issue and lark_installation go with the core
		// batch (MUL-11577).
		want := []string{
			"agent_skill_agent_id_fkey",
			"agent_task_queue_issue_id_fkey",
			"attachment_issue_id_fkey",
			"chat_session_agent_id_fkey",
			"comment_issue_id_fkey",
			"lark_chat_session_binding_installation_id_fkey",
			"lark_user_binding_installation_fk",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("after %s: foreign keys = %v, want %v", direction, got, want)
		}
	}
	migrate("up")
	// Down leaves the keys dropped, and up again finds nothing left to drop.
	migrate("down")
	migrate("up")
}
