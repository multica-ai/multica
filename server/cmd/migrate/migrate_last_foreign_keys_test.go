package main

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// The migrations that retire the last legacy foreign keys (MUL-11577), in the
// order they run.
var lastForeignKeyVersions = []string{
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
}

// TestLastForeignKeysMigration runs 993-1026 against the original shape of the
// 39 keys they retire. One more key, which no migration names, must survive
// them: each migration drops only the keys it lists.
func TestLastForeignKeysMigration(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_last_fk_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, stmt := range []string{
		`CREATE TABLE agent_runtime (id uuid PRIMARY KEY)`,
		`CREATE TABLE agent (id uuid PRIMARY KEY, runtime_id uuid REFERENCES agent_runtime(id) ON DELETE RESTRICT)`,
		`CREATE TABLE issue (id uuid PRIMARY KEY, parent_issue_id uuid REFERENCES issue(id) ON DELETE SET NULL)`,
		`CREATE TABLE issue_label (id uuid PRIMARY KEY)`,
		`CREATE TABLE autopilot (id uuid PRIMARY KEY)`,
		`CREATE TABLE squad (id uuid PRIMARY KEY, leader_id uuid REFERENCES agent(id) ON DELETE RESTRICT)`,
		`CREATE TABLE squad_member (id uuid PRIMARY KEY, squad_id uuid REFERENCES squad(id) ON DELETE CASCADE)`,
		`CREATE TABLE agent_task_queue (
			id uuid PRIMARY KEY,
			agent_id uuid REFERENCES agent(id) ON DELETE CASCADE,
			issue_id uuid REFERENCES issue(id) ON DELETE CASCADE,
			runtime_id uuid REFERENCES agent_runtime(id) ON DELETE CASCADE,
			parent_task_id uuid REFERENCES agent_task_queue(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE task_message (id uuid PRIMARY KEY, task_id uuid REFERENCES agent_task_queue(id) ON DELETE CASCADE)`,
		`CREATE TABLE task_usage (id uuid PRIMARY KEY, task_id uuid REFERENCES agent_task_queue(id) ON DELETE CASCADE)`,
		`CREATE TABLE task_token (
			id uuid PRIMARY KEY,
			agent_id uuid REFERENCES agent(id) ON DELETE CASCADE,
			task_id uuid REFERENCES agent_task_queue(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE autopilot_run (
			id uuid PRIMARY KEY,
			autopilot_id uuid REFERENCES autopilot(id) ON DELETE CASCADE,
			issue_id uuid REFERENCES issue(id) ON DELETE SET NULL,
			task_id uuid REFERENCES agent_task_queue(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE autopilot_trigger (id uuid PRIMARY KEY, autopilot_id uuid REFERENCES autopilot(id) ON DELETE CASCADE)`,
		`CREATE TABLE webhook_delivery (id uuid PRIMARY KEY, autopilot_id uuid REFERENCES autopilot(id) ON DELETE CASCADE)`,
		`CREATE TABLE activity_log (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE attachment (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE comment (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE inbox_item (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE issue_dependency (
			id uuid PRIMARY KEY,
			issue_id uuid REFERENCES issue(id) ON DELETE CASCADE,
			depends_on_issue_id uuid REFERENCES issue(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE issue_pull_request (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE issue_reaction (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE issue_subscriber (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id) ON DELETE CASCADE)`,
		`CREATE TABLE issue_to_label (
			issue_id uuid REFERENCES issue(id) ON DELETE CASCADE,
			label_id uuid REFERENCES issue_label(id) ON DELETE CASCADE,
			PRIMARY KEY (issue_id, label_id)
		)`,
		`CREATE TABLE agent_skill (agent_id uuid REFERENCES agent(id) ON DELETE CASCADE, skill_id uuid, PRIMARY KEY (agent_id, skill_id))`,
		`CREATE TABLE chat_session (
			id uuid PRIMARY KEY,
			agent_id uuid REFERENCES agent(id) ON DELETE CASCADE,
			runtime_id uuid REFERENCES agent_runtime(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE daemon_connection (id uuid PRIMARY KEY, agent_id uuid REFERENCES agent(id) ON DELETE CASCADE)`,
		`CREATE TABLE lark_installation (
			id uuid PRIMARY KEY,
			workspace_id uuid,
			agent_id uuid REFERENCES agent(id) ON DELETE CASCADE,
			UNIQUE (id, workspace_id)
		)`,
		`CREATE TABLE lark_binding_token (id uuid PRIMARY KEY, installation_id uuid REFERENCES lark_installation(id) ON DELETE CASCADE)`,
		`CREATE TABLE lark_chat_session_binding (id uuid PRIMARY KEY, installation_id uuid REFERENCES lark_installation(id) ON DELETE CASCADE)`,
		`CREATE TABLE lark_inbound_audit (id uuid PRIMARY KEY, installation_id uuid REFERENCES lark_installation(id) ON DELETE SET NULL)`,
		`CREATE TABLE lark_inbound_message_dedup (id uuid PRIMARY KEY, installation_id uuid REFERENCES lark_installation(id) ON DELETE CASCADE)`,
		`CREATE TABLE lark_user_binding (
			id uuid PRIMARY KEY,
			workspace_id uuid,
			installation_id uuid,
			CONSTRAINT lark_user_binding_installation_fk FOREIGN KEY (installation_id, workspace_id)
				REFERENCES lark_installation(id, workspace_id) ON DELETE CASCADE
		)`,
		`CREATE TABLE lark_outbound_card_message (id uuid PRIMARY KEY, task_id uuid REFERENCES agent_task_queue(id) ON DELETE SET NULL)`,
		// Named by no migration: must survive all of them.
		`CREATE TABLE bystander (id uuid PRIMARY KEY, issue_id uuid REFERENCES issue(id))`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(scratchForeignKeys(t, ctx, pool, schema)); got != 40 {
		t.Fatalf("scratch schema has %d foreign keys, want 40", got)
	}

	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string) {
		t.Helper()
		versions := slices.Clone(lastForeignKeyVersions)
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
		if got, want := scratchForeignKeys(t, ctx, pool, schema), []string{"bystander_issue_id_fkey"}; !slices.Equal(got, want) {
			t.Fatalf("after %s: foreign keys = %v, want %v", direction, got, want)
		}
	}
	migrate("up")
	// Down leaves the keys dropped, and up again finds nothing left to drop.
	migrate("down")
	migrate("up")
}
