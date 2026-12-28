package main

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// The migrations that retire the legacy keys to "user" and to the parents only
// workspace teardown deletes (MUL-11571), in the order they run.
var userAndTeardownParentForeignKeyVersions = []string{
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
}

// TestUserAndTeardownParentForeignKeysMigration runs 936-950 against the
// original shape of the twenty keys they retire, next to five keys on the same
// tables that still back a write fence and must stay.
func TestUserAndTeardownParentForeignKeysMigration(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_user_teardown_fk_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, stmt := range []string{
		`CREATE TABLE "user" (id uuid PRIMARY KEY)`,
		`CREATE TABLE autopilot (id uuid PRIMARY KEY)`,
		`CREATE TABLE squad (id uuid PRIMARY KEY)`,
		`CREATE TABLE github_pull_request (id uuid PRIMARY KEY)`,
		`CREATE TABLE issue_label (id uuid PRIMARY KEY)`,
		`CREATE TABLE chat_session (id uuid PRIMARY KEY, creator_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE feedback (id uuid PRIMARY KEY, user_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE github_installation (id uuid PRIMARY KEY, connected_by_id uuid REFERENCES "user"(id) ON DELETE SET NULL)`,
		`CREATE TABLE lark_installation (id uuid PRIMARY KEY, installer_user_id uuid REFERENCES "user"(id) ON DELETE RESTRICT)`,
		`CREATE TABLE member (id uuid PRIMARY KEY, user_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE notification_preference (id uuid PRIMARY KEY, user_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE personal_access_token (id uuid PRIMARY KEY, user_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE pinned_item (id uuid PRIMARY KEY, user_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE skill (id uuid PRIMARY KEY, created_by uuid REFERENCES "user"(id))`,
		`CREATE TABLE task_token (id uuid PRIMARY KEY, user_id uuid REFERENCES "user"(id) ON DELETE CASCADE)`,
		`CREATE TABLE workspace_invitation (
			id uuid PRIMARY KEY,
			inviter_id uuid REFERENCES "user"(id),
			invitee_user_id uuid REFERENCES "user"(id)
		)`,
		`CREATE TABLE agent (
			id uuid PRIMARY KEY,
			owner_id uuid REFERENCES "user"(id),
			archived_by uuid REFERENCES "user"(id)
		)`,
		`CREATE TABLE agent_runtime (id uuid PRIMARY KEY, owner_id uuid REFERENCES "user"(id))`,
		`CREATE TABLE autopilot_trigger (id uuid PRIMARY KEY, autopilot_id uuid REFERENCES autopilot(id) ON DELETE CASCADE)`,
		`CREATE TABLE autopilot_run (
			id uuid PRIMARY KEY,
			autopilot_id uuid REFERENCES autopilot(id) ON DELETE CASCADE,
			squad_id uuid REFERENCES squad(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE squad_member (id uuid PRIMARY KEY, squad_id uuid REFERENCES squad(id) ON DELETE CASCADE)`,
		`CREATE TABLE agent_task_queue (id uuid PRIMARY KEY, autopilot_run_id uuid REFERENCES autopilot_run(id) ON DELETE SET NULL)`,
		`CREATE TABLE webhook_delivery (
			id uuid PRIMARY KEY,
			autopilot_id uuid REFERENCES autopilot(id) ON DELETE CASCADE,
			autopilot_run_id uuid REFERENCES autopilot_run(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE github_pull_request_check_suite (id uuid PRIMARY KEY, pr_id uuid REFERENCES github_pull_request(id) ON DELETE CASCADE)`,
		`CREATE TABLE issue_pull_request (id uuid PRIMARY KEY, pull_request_id uuid REFERENCES github_pull_request(id) ON DELETE CASCADE)`,
		`CREATE TABLE issue_to_label (id uuid PRIMARY KEY, label_id uuid REFERENCES issue_label(id) ON DELETE CASCADE)`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(scratchForeignKeys(t, ctx, pool, schema)); got != 25 {
		t.Fatalf("scratch schema has %d foreign keys, want 25", got)
	}

	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string) {
		t.Helper()
		versions := slices.Clone(userAndTeardownParentForeignKeyVersions)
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
		want := []string{
			"autopilot_run_autopilot_id_fkey",
			"autopilot_trigger_autopilot_id_fkey",
			"issue_to_label_label_id_fkey",
			"squad_member_squad_id_fkey",
			"webhook_delivery_autopilot_id_fkey",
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
