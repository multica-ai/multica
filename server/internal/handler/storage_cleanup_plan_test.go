package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var storageCleanupSourceTable = regexp.MustCompile(`(?:FROM|JOIN) "?([a-z_]+)"?`)

// ListReferencedAttachments must cost what its own workspace holds, however
// much the others do. Reading through an index is not enough for that: with
// only a later column of the index known, the whole index is read, so every
// index the query uses must be entered by its first column.
//
// The tables are copied, with their indexes, into a scratch schema, so the
// rows and statistics are this test's own.
func TestStorageCleanupScanReadsOnlyItsWorkspace(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	schema := fmt.Sprintf("storage_cleanup_plan_%d", time.Now().UnixNano())
	if _, err := testPool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	config := testPool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })

	var statements, tables []string
	for _, source := range storageCleanupSourceTable.FindAllStringSubmatch(storageCleanupScanQuery(t), -1) {
		table := source[1]
		if table == "body" || table == "mentioned" || slices.Contains(tables, table) {
			continue
		}
		tables = append(tables, table)
		statements = append(statements, fmt.Sprintf(`CREATE TABLE %[1]q (LIKE public.%[1]q INCLUDING ALL)`, table))
	}
	// Workspace 0 has one agent with one queued run, which mentions the file.
	// 100 others share 2,000 agents and 10,000 runs, 1 in 100 of them queued,
	// and as many of each other thing the runs lead to.
	statements = append(statements,
		`INSERT INTO agent_runtime (id, workspace_id, name, runtime_mode, provider)
		 SELECT md5('runtime-' || i)::uuid, md5('ws-' || CASE WHEN i = 0 THEN 0 ELSE 1 + i % 100 END)::uuid, 'runtime', 'local', 'claude' FROM generate_series(0, 500) i`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id)
		 SELECT md5('agent-' || i)::uuid, md5('ws-' || CASE WHEN i = 0 THEN 0 ELSE 1 + i % 100 END)::uuid, 'agent-' || i, 'local',
		        md5('runtime-' || CASE WHEN i = 0 THEN 0 ELSE 1 + i % 500 END)::uuid FROM generate_series(0, 2000) i`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, autopilot_run_id, status, completed_at, handoff_note)
		 SELECT md5('run-' || i)::uuid, md5('agent-' || CASE WHEN i = 0 THEN 0 ELSE 1 + i % 2000 END)::uuid,
		        md5('runtime-' || CASE WHEN i = 0 THEN 0 ELSE 1 + i % 500 END)::uuid, md5('issue-' || i)::uuid, md5('autopilot-run-' || i)::uuid,
		        CASE WHEN i % 100 = 0 THEN 'queued' ELSE 'completed' END, CASE WHEN i % 100 = 0 THEN NULL ELSE now() END,
		        'See /api/attachments/' || md5('file')::uuid || '/download' FROM generate_series(0, 10000) i`,
		`INSERT INTO autopilot_run (id, autopilot_id, source, status) SELECT md5('autopilot-run-' || i)::uuid, gen_random_uuid(), 'webhook', 'completed' FROM generate_series(0, 10000) i`,
		`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, title)
		 SELECT md5('ws-' || i % 101)::uuid, 'member', gen_random_uuid(), 'quick_create_failed', 'Quick create' FROM generate_series(0, 10000) i`,
		`INSERT INTO app_action_request (workspace_id, approver_user_id, account_scope, toolkit_slug, expires_at)
		 SELECT md5('ws-' || i % 101)::uuid, gen_random_uuid(), 'team', 'mail', now() FROM generate_series(0, 10000) i`,
		// Named, because a bare ANALYZE would cover the shared tables too.
		`ANALYZE "`+strings.Join(tables, `", "`)+`"`,
	)
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}
	var workspace, file pgtype.UUID
	if err := conn.QueryRow(ctx, `SELECT md5('ws-0')::uuid, md5('file')::uuid`).Scan(&workspace, &file); err != nil {
		t.Fatal(err)
	}
	capture := &capturedQueryDB{DBTX: conn}
	found, err := db.New(capture).ListReferencedAttachments(ctx, db.ListReferencedAttachmentsParams{
		WorkspaceID: workspace, AttachmentIds: []pgtype.UUID{file},
	})
	if err != nil || !slices.Equal(found, []pgtype.UUID{file}) {
		t.Fatalf("mentioned files = %v, %v, want the one the queued run mentions", found, err)
	}

	// The tables with rows; the others are empty, which is read as it is.
	filled := []string{"agent", "agent_runtime", "agent_task_queue", "autopilot_run", "inbox_item", "app_action_request"}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := conn.Exec(ctx, "SET plan_cache_mode = "+mode); err != nil {
				t.Fatal(err)
			}
			var raw json.RawMessage
			if err := conn.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+capture.lastSQL, capture.lastArgs...).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var plans []map[string]any
			if err := json.Unmarshal(raw, &plans); err != nil {
				t.Fatal(err)
			}
			entered := map[string]string{}
			walkPlanNode(plans[0]["Plan"].(map[string]any), func(node map[string]any) bool {
				if table, _ := node["Relation Name"].(string); node["Node Type"] == "Seq Scan" && slices.Contains(filled, table) {
					t.Errorf("reads all of %s", table)
				}
				if index, ok := node["Index Name"].(string); ok {
					cond, _ := node["Index Cond"].(string)
					entered[index] = cond
				}
				return false
			})
			for index, cond := range entered {
				var table, first string
				if err := conn.QueryRow(ctx, `
					SELECT i.indrelid::regclass::text, a.attname
					FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
					WHERE i.indexrelid = $1::regclass`, pgx.Identifier{index}.Sanitize()).Scan(&table, &first); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(cond, "("+first+" = ") {
					t.Errorf("reads all of an index on %s that starts with %s: %s has %q", table, first, index, cond)
				}
			}
			if len(entered) < len(filled) {
				t.Errorf("plan uses %d indexes, want one for each table with rows: %v", len(entered), entered)
			}
		})
	}
}
