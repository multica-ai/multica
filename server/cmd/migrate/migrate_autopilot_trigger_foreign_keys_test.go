package main

import (
	"strings"
	"testing"
)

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
