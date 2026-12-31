package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MUL-12602: idx_agent_task_queue_agent_issue led ListIssueWakeups to read
// every task the agent ran on the issue, once per wakeup, to find the one in
// last_task_id.
func TestListIssueWakeupsLooksUpLastTaskByID(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())

	// Temp copies shadow the shared tables, so the plan depends only on these
	// rows and on the migrated indexes. One agent ran 400 tasks on one issue;
	// the other tasks and wakeups are spread over many agents and issues.
	for _, statement := range []string{
		`CREATE TEMP TABLE agent (LIKE public.agent INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE issue_wakeup (LIKE public.issue_wakeup INCLUDING ALL) ON COMMIT DROP`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode)
		 SELECT md5('agent-' || n)::uuid, md5('ws')::uuid, 'agent ' || n, 'local' FROM generate_series(1, 100) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status)
		 SELECT md5('other-' || n)::uuid, md5('agent-' || (1 + n % 100))::uuid, md5('runtime')::uuid, md5('issue-' || n / 4)::uuid, 'completed'
		 FROM generate_series(1, 10000) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status)
		 SELECT md5('task-' || n)::uuid, md5('agent-1')::uuid, md5('runtime')::uuid, md5('issue')::uuid, 'completed'
		 FROM generate_series(1, 400) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status) VALUES
		 (md5('on another issue')::uuid, md5('agent-1')::uuid, md5('runtime')::uuid, md5('issue-1')::uuid, 'completed'),
		 (md5('by another agent')::uuid, md5('agent-2')::uuid, md5('runtime')::uuid, md5('issue')::uuid, 'completed')`,
		`INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode, last_task_id)
		 SELECT gen_random_uuid(), md5('ws')::uuid, md5('issue')::uuid, md5('agent-1')::uuid, md5('user')::uuid, name, 'every', 'continuous',
		        CASE WHEN name <> 'never ran' THEN md5(name)::uuid END
		 FROM unnest(ARRAY['task-1', 'task-400', 'never ran', 'on another issue', 'by another agent']) name`,
		`INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode)
		 SELECT gen_random_uuid(), md5('ws')::uuid, md5('issue-' || n)::uuid, md5('agent-' || (1 + n % 100))::uuid, md5('user')::uuid, 'other', 'every', 'continuous'
		 FROM generate_series(1, 1000) n`,
		`ANALYZE agent, agent_task_queue, issue_wakeup`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	var arg db.ListIssueWakeupsParams
	if err := tx.QueryRow(ctx, `SELECT md5('ws')::uuid, md5('issue')::uuid`).Scan(&arg.WorkspaceID, &arg.IssueID); err != nil {
		t.Fatal(err)
	}
	capture := &chatPageQuery{DBTX: tx}
	rows, err := db.New(capture).ListIssueWakeups(ctx, arg)
	if err != nil {
		t.Fatal(err)
	}
	completed := pgtype.Text{String: "completed", Valid: true}
	want := map[string]pgtype.Text{
		"task-1": completed, "task-400": completed,
		"never ran": {}, "on another issue": {}, "by another agent": {},
	}
	if len(rows) != len(want) {
		t.Errorf("got %d wakeups, want %d", len(rows), len(want))
	}
	for _, row := range rows {
		if row.LastTaskStatus != want[row.Instruction] {
			t.Errorf("%s: last task status = %+v, want %+v", row.Instruction, row.LastTaskStatus, want[row.Instruction])
		}
	}

	// Send placeholders verbatim; pgx.Query would try to bind them.
	results, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF, FORMAT JSON) "+capture.sql).ReadAll()
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	raw := results[0].Rows[0][0]
	var plan []struct{ Plan resumePlanNode }
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		t.Fatalf("invalid plan: %s", raw)
	}
	if last := plan[0].Plan.find("t"); last == nil || last.IndexCond != "(id = w.last_task_id)" {
		t.Fatalf("the last task is not looked up by id alone:\n%s", raw)
	}
}
