package main

import (
	"context"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const autopilotTriggerForeignKeysVersion = "906_drop_autopilot_trigger_foreign_keys"

// TestAutopilotTriggerForeignKeysMigration runs 906 against the 042/093 shape
// of the three keys it retires, next to two keys it must leave alone.
func TestAutopilotTriggerForeignKeysMigration(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_autopilot_trigger_fk_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, stmt := range []string{
		`CREATE TABLE autopilot (id uuid PRIMARY KEY)`,
		`CREATE TABLE autopilot_trigger (
			id uuid PRIMARY KEY,
			autopilot_id uuid NOT NULL REFERENCES autopilot(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE autopilot_run (
			id uuid PRIMARY KEY,
			autopilot_id uuid NOT NULL REFERENCES autopilot(id) ON DELETE CASCADE,
			trigger_id uuid REFERENCES autopilot_trigger(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE webhook_delivery (
			id uuid PRIMARY KEY,
			trigger_id uuid NOT NULL REFERENCES autopilot_trigger(id) ON DELETE CASCADE,
			replayed_from_delivery_id uuid REFERENCES webhook_delivery(id) ON DELETE SET NULL
		)`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, []string{autopilotTriggerForeignKeysVersion}, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("migrate %s: %v", direction, err)
		}
		got := scratchForeignKeys(t, ctx, pool, schema)
		want := []string{"autopilot_run_autopilot_id_fkey", "autopilot_trigger_autopilot_id_fkey"}
		if !slices.Equal(got, want) {
			t.Fatalf("after %s: foreign keys = %v, want %v", direction, got, want)
		}
	}
	migrate("up")
	// Down leaves the keys dropped, and up again finds nothing left to drop.
	migrate("down")
	migrate("up")
}

func scratchForeignKeys(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema string) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT conname FROM pg_constraint
		WHERE contype = 'f' AND connamespace = $1::regnamespace
		ORDER BY conname`, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

// TestAutopilotTriggerCleanupUsesAutopilotIndexes checks the statements that
// replace the dropped keys' delete actions on copies of the real tables, with
// every index the migrated schema has: each must reach the trigger's rows
// through an autopilot_id index, for a typical autopilot and for one with far
// more history than the rest. Nothing indexes trigger_id on its own, which is
// why the foreign key actions scanned both tables.
func TestAutopilotTriggerCleanupUsesAutopilotIndexes(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_autopilot_trigger_cleanup_")
	pool := openTestPoolWithSearchPath(t, schema)
	// 400 autopilots with two triggers each, plus autopilot 0 with ten times
	// their history.
	for _, stmt := range []string{
		`CREATE TABLE autopilot_run (LIKE public.autopilot_run INCLUDING ALL)`,
		`CREATE TABLE webhook_delivery (LIKE public.webhook_delivery INCLUDING ALL)`,
		`INSERT INTO autopilot_run (autopilot_id, trigger_id, source, status, triggered_at, created_at)
		 SELECT md5('autopilot-' || a)::uuid, md5('trigger-' || a || '-' || n % 2)::uuid,
		        'schedule', 'completed', now() - n * interval '1 hour', now() - n * interval '1 hour'
		 FROM generate_series(0, 400) a,
		      LATERAL generate_series(1, CASE WHEN a = 0 THEN 500 ELSE 50 END) n`,
		`INSERT INTO webhook_delivery (workspace_id, autopilot_id, trigger_id, provider, status, created_at)
		 SELECT md5('workspace')::uuid, md5('autopilot-' || a)::uuid,
		        md5('trigger-' || a || '-' || n % 2)::uuid, 'generic', 'dispatched',
		        now() - n * interval '1 hour'
		 FROM generate_series(0, 400) a,
		      LATERAL generate_series(1, CASE WHEN a = 0 THEN 200 ELSE 20 END) n`,
		`ANALYZE autopilot_run`,
		`ANALYZE webhook_delivery`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	for _, statement := range []struct{ file, header string }{
		{"autopilot.sql", "DetachAutopilotRunsFromTrigger :exec"},
		{"webhook_delivery.sql", "DeleteWebhookDeliveriesForTrigger :exec"},
	} {
		query := readNamedQuery(t, statement.file, statement.header)
		plans := map[string]string{"generic": explainGeneric(t, ctx, pool, query)}
		for _, autopilot := range []string{"0", "1"} {
			bound := strings.NewReplacer(
				"$1", "md5('autopilot-"+autopilot+"')::uuid",
				"$2", "md5('trigger-"+autopilot+"-0')::uuid",
			).Replace(query)
			plans["autopilot "+autopilot] = explainPlan(t, ctx, pool, bound)
		}
		for name, plan := range plans {
			if strings.Contains(plan, "Seq Scan") || !strings.Contains(plan, "Index Cond: (autopilot_id = ") {
				t.Errorf("%s (%s): want an autopilot_id index lookup:\n%s", statement.header, name, plan)
			}
		}
	}
}
