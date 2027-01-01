package main

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// assertKeyedPlans explains query with its values bound and as the generic
// plan a cached prepared statement reuses. Both must use every wanted index,
// and neither may read a whole table or hash one.
func assertKeyedPlans(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, bind *strings.Replacer, want ...string) {
	t.Helper()
	for name, plan := range map[string]string{
		"bound":   explainPlan(t, ctx, pool, bind.Replace(query)),
		"generic": explainGeneric(t, ctx, pool, query),
	} {
		for _, node := range want {
			if !strings.Contains(plan, node) {
				t.Errorf("%s plan must use %s:\n%s", name, node, plan)
			}
		}
		for _, node := range []string{"Seq Scan", "Hash", "hashed SubPlan"} {
			if strings.Contains(plan, node) {
				t.Errorf("%s plan contains %q:\n%s", name, node, plan)
			}
		}
	}
}

// Every storage cleanup preview expires old previews of all workspaces, so
// that must cost the expired rows, not the day's worth that is still valid.
func TestStorageCleanupPreviewExpiryIndexMigrationAndPlan(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_storage_preview_expiry_")
	pool := openTestPoolWithSearchPath(t, schema)

	const version, index = "992_storage_cleanup_preview_created_at_idx", "idx_storage_cleanup_preview_created_at"
	run := func(direction string, versions ...string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("migrate %s %v: %v", direction, versions, err)
		}
	}
	run("up", "964_storage_cleanup_preview", version)
	assertIndexValidity(t, pool, schema, index, true)

	// Previews 1 to 25 expired, the lowest number longest ago; the rest are
	// valid. Each pins three attachments.
	for _, statement := range []string{
		`INSERT INTO storage_cleanup_preview
		 SELECT md5('ws-' || i % 300)::uuid, md5('preview-' || i)::uuid, gen_random_uuid(),
		        now() - CASE WHEN i <= 25 THEN interval '3 days' - i * interval '1 hour' ELSE i % 1400 * interval '1 minute' END
		 FROM generate_series(1, 20000) i`,
		`INSERT INTO storage_cleanup_preview_attachment (workspace_id, preview_id, attachment_id)
		 SELECT p.workspace_id, p.id, gen_random_uuid() FROM storage_cleanup_preview p, generate_series(1, 3)`,
		`ANALYZE storage_cleanup_preview, storage_cleanup_preview_attachment`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	query := readNamedQuery(t, "storage_cleanup.sql", "DeleteExpiredStorageCleanupPreviews :exec")
	query = strings.ReplaceAll(query, "sqlc.arg(expired_before)", "$1")
	assertKeyedPlans(t, ctx, pool, query, strings.NewReplacer("$1", "now() - interval '1 day'"),
		index, "Tid Scan on storage_cleanup_preview", "storage_cleanup_preview_attachment_pkey")

	// Oldest 20 first, then the other five; valid previews are never touched.
	for _, wantExpired := range []int{5, 0} {
		if _, err := pool.Exec(ctx, query, time.Now().Add(-24*time.Hour)); err != nil {
			t.Fatalf("expire previews: %v", err)
		}
		var expired, newest, valid, attachments int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE n <= 25), count(*) FILTER (WHERE n BETWEEN 21 AND 25), count(*) FILTER (WHERE n > 25),
			       (SELECT count(*) FROM storage_cleanup_preview_attachment)
			FROM generate_series(1, 20000) n JOIN storage_cleanup_preview p ON p.id = md5('preview-' || n)::uuid
		`).Scan(&expired, &newest, &valid, &attachments); err != nil {
			t.Fatal(err)
		}
		if expired != wantExpired || newest != wantExpired || valid != 19975 || attachments != 3*(expired+valid) {
			t.Fatalf("left %d expired (%d of the newest five), %d valid, %d attachments; want %d expired, 19975 valid, three attachments each",
				expired, newest, valid, attachments, wantExpired)
		}
	}

	run("down", version)
	assertIndexExists(t, pool, schema, index, false)
	run("up", version)
	assertIndexValidity(t, pool, schema, index, true)
}

// Storage cleanup reads one workspace's app action requests for file links, on
// every preview and run, so that must not cost the other workspaces' requests.
func TestAppActionRequestWorkspaceIndexMigrationAndPlan(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_app_request_workspace_")
	pool := openTestPoolWithSearchPath(t, schema)

	const version, index = "1072_app_action_request_workspace_idx", "idx_app_action_request_workspace"
	run := func(direction string, versions ...string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("migrate %s %v: %v", direction, versions, err)
		}
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE app_action_request (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, summary TEXT NOT NULL,
			arguments JSONB NOT NULL DEFAULT '{}', approved_arguments JSONB)`); err != nil {
		t.Fatal(err)
	}
	run("up", version)
	assertIndexValidity(t, pool, schema, index, true)
	for _, statement := range []string{
		`INSERT INTO app_action_request (id, workspace_id, summary)
		 SELECT md5('request-' || i)::uuid, md5('ws-' || i % 400)::uuid, repeat('summary ', 20) FROM generate_series(1, 40000) i`,
		`ANALYZE app_action_request`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	var query string
	for line := range strings.Lines(readNamedQuery(t, "storage_cleanup.sql", "ListReferencedAttachments :many")) {
		if strings.Contains(line, " FROM app_action_request ") {
			query = strings.TrimPrefix(strings.TrimSpace(line), "UNION ALL ")
		}
	}
	if query == "" {
		t.Fatal("ListReferencedAttachments no longer reads app_action_request")
	}
	query = strings.ReplaceAll(query, "sqlc.arg(workspace_id)", "$1")
	assertKeyedPlans(t, ctx, pool, query, strings.NewReplacer("$1", "md5('ws-1')::uuid"), index)

	run("down", version)
	assertIndexExists(t, pool, schema, index, false)
	run("up", version)
	assertIndexValidity(t, pool, schema, index, true)
}

// The quota reconciler lists recoverable reservations every minute. With a few
// thousand reserved, joining runs directly made the planner hash all of
// autopilot_run, and NOT EXISTS made it hash all of agent_task_queue.
func TestRecoverableAutopilotQuotaReservationsPlan(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_quota_recovery_plan_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE autopilot_quota_reservation (id UUID PRIMARY KEY, state TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL)`,
		`CREATE INDEX idx_autopilot_quota_reservation_state ON autopilot_quota_reservation (state, created_at) WHERE state = 'reserved'`,
		`CREATE TABLE autopilot_run (id UUID PRIMARY KEY, source TEXT NOT NULL, status TEXT NOT NULL, issue_id UUID, task_id UUID, quota_reservation_id UUID)`,
		`CREATE UNIQUE INDEX uq_autopilot_run_quota_reservation ON autopilot_run (quota_reservation_id) WHERE quota_reservation_id IS NOT NULL`,
		`CREATE TABLE agent_task_queue (id UUID PRIMARY KEY, autopilot_run_id UUID, status TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL, completed_at TIMESTAMPTZ)`,
		`CREATE INDEX idx_agent_task_queue_autopilot_run_created_at ON agent_task_queue (autopilot_run_id, created_at) WHERE autopilot_run_id IS NOT NULL`,
		// 30,000 runs with one task each; the newest 3,000 are still in flight.
		`INSERT INTO autopilot_quota_reservation
		 SELECT md5('reservation-' || i)::uuid, CASE WHEN i <= 3000 THEN 'reserved' ELSE 'consumed' END, now() - i * interval '1 minute'
		 FROM generate_series(1, 30000) i`,
		`INSERT INTO autopilot_run (id, source, status, quota_reservation_id)
		 SELECT md5('run-' || i)::uuid, (ARRAY['schedule', 'webhook', 'manual', 'api'])[1 + i % 4],
		        CASE WHEN i <= 3000 THEN 'running' ELSE 'completed' END, md5('reservation-' || i)::uuid
		 FROM generate_series(1, 30000) i`,
		`INSERT INTO agent_task_queue
		 SELECT gen_random_uuid(), md5('run-' || i)::uuid, CASE WHEN i <= 3000 THEN 'running' ELSE 'completed' END,
		        now() - i * interval '1 minute', CASE WHEN i > 3000 THEN now() END
		 FROM generate_series(1, 30000) i`,
		`ANALYZE autopilot_quota_reservation, autopilot_run, agent_task_queue`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	query := strings.NewReplacer("@terminal_created_before", "$1", "@partial_created_before", "$2", "@row_limit", "$3").
		Replace(readNamedQuery(t, "autopilot_quota.sql", "ListRecoverableAutopilotQuotaReservations :many"))
	assertKeyedPlans(t, ctx, pool, query,
		strings.NewReplacer("$1", "now() - interval '10 minutes'", "$2", "now() - interval '6 hours'", "$3", "100"),
		"idx_autopilot_quota_reservation_state", "uq_autopilot_run_quota_reservation", "idx_agent_task_queue_autopilot_run_created_at")
}
