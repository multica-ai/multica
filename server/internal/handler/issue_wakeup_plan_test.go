package handler

import (
	"context"
	"encoding/json"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The wakeup lists join each wakeup to its last task and to the agents and
// member it names. Generic plans used to read, once per wakeup, every
// task the agent ran on the issue (MUL-12602) and every agent and member of the
// workspace (MUL-12787), to keep the one the wakeup names.
func TestWakeupListsLookUpJoinedRowsByID(t *testing.T) {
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
	// the other tasks are spread over many agents and issues. The workspace has
	// 100 agents and 60 members among many workspaces with one or two, so the
	// planner expects reading a whole workspace to be cheap.
	for _, statement := range []string{
		`CREATE TEMP TABLE agent (LIKE public.agent INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE member (LIKE public.member INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE "user" (LIKE public."user" INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE issue_wakeup (LIKE public.issue_wakeup INCLUDING ALL) ON COMMIT DROP`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, instructions)
		 SELECT md5('agent-' || n)::uuid, md5('ws')::uuid, 'agent ' || n, 'local', repeat('x', 1000) FROM generate_series(1, 100) n
		 UNION ALL
		 SELECT md5('other-agent-' || n)::uuid, md5('ws-' || n % 8000)::uuid, 'other agent ' || n, 'local', repeat('x', 1000) FROM generate_series(1, 16000) n`,
		`INSERT INTO "user" (id, name, email)
		 SELECT md5('user-' || n)::uuid, 'user ' || n, 'user-' || n || '@wakeup-plan.test' FROM generate_series(1, 2000) n`,
		`INSERT INTO member (workspace_id, user_id, role)
		 SELECT md5('ws')::uuid, md5('user-' || n)::uuid, 'member' FROM generate_series(1, 60) n
		 UNION ALL
		 SELECT md5('ws-' || n)::uuid, md5('user-' || n)::uuid, 'owner' FROM generate_series(1, 2000) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status)
		 SELECT md5('other-' || n)::uuid, md5('agent-' || (1 + n % 100))::uuid, md5('runtime')::uuid, md5('issue-' || n / 4)::uuid, 'completed'
		 FROM generate_series(1, 10000) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status)
		 SELECT md5('task-' || n)::uuid, md5('agent-1')::uuid, md5('runtime')::uuid, md5('issue')::uuid, 'completed'
		 FROM generate_series(1, 400) n`,
		`INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status) VALUES
		 (md5('on another issue')::uuid, md5('agent-1')::uuid, md5('runtime')::uuid, md5('issue-1')::uuid, 'completed'),
		 (md5('by another agent')::uuid, md5('agent-2')::uuid, md5('runtime')::uuid, md5('issue')::uuid, 'completed'),
		 (md5('by a hidden agent')::uuid, md5('agent-100')::uuid, md5('runtime')::uuid, md5('issue')::uuid, 'completed'),
		 (md5('by an agent elsewhere')::uuid, md5('other-agent-1')::uuid, md5('runtime')::uuid, md5('issue')::uuid, 'completed')`,
		`INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode, last_task_id)
		 SELECT gen_random_uuid(), md5('ws')::uuid, md5('issue')::uuid, md5('agent-1')::uuid, md5('user')::uuid, name, 'every', 'continuous',
		        CASE WHEN name <> 'never ran' THEN md5(name)::uuid END
		 FROM unnest(ARRAY['task-1', 'task-400', 'never ran', 'on another issue', 'by another agent']) name`,
		`INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode, filter_actor_type, filter_actor_id, filter_agent_id, filter_task_id, source_task_id)
		 SELECT gen_random_uuid(), md5('ws')::uuid, md5('issue')::uuid, md5('agent-1')::uuid, md5('user')::uuid, name, 'event', 'continuous',
		        actor_type, md5(actor)::uuid, md5(source)::uuid, md5(task)::uuid, md5(creator_task)::uuid
		 FROM (VALUES
		  ('actor is an agent', 'agent', 'agent-2', NULL, NULL, NULL),
		  ('actor is a hidden agent', 'agent', 'agent-100', NULL, NULL, NULL),
		  ('actor is an agent elsewhere', 'agent', 'other-agent-1', NULL, NULL, NULL),
		  ('actor is a member', 'member', 'user-2', NULL, NULL, NULL),
		  ('actor is a member elsewhere', 'member', 'user-61', NULL, NULL, NULL),
		  ('source is an agent', NULL, NULL, 'agent-3', NULL, NULL),
		  ('source is a hidden agent', NULL, NULL, 'agent-100', NULL, NULL),
		  ('source is an agent elsewhere', NULL, NULL, 'other-agent-1', NULL, NULL),
		  ('task by an agent', NULL, NULL, NULL, 'by another agent', NULL),
		  ('task by a hidden agent', NULL, NULL, NULL, 'by a hidden agent', NULL),
		  ('task by an agent elsewhere', NULL, NULL, NULL, 'by an agent elsewhere', NULL),
		  ('created by an agent', NULL, NULL, NULL, NULL, 'by another agent'),
		  ('created by a hidden agent', NULL, NULL, NULL, NULL, 'by a hidden agent'),
		  ('created by an agent elsewhere', NULL, NULL, NULL, NULL, 'by an agent elsewhere')
		 ) v(name, actor_type, actor, source, task, creator_task)`,
		`INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode)
		 SELECT gen_random_uuid(), md5('ws-' || n / 4)::uuid, md5('issue-' || n / 4)::uuid, md5('other-agent-' || n)::uuid, md5('user')::uuid, 'other', 'every', 'continuous'
		 FROM generate_series(1, 1000) n`,
		`ANALYZE agent, member, "user", agent_task_queue, issue_wakeup`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	// The caller sees all but the last agent of the workspace. An agent of
	// another workspace is in the list too: only the workspace check drops it.
	var arg db.ListIssueWakeupsParams
	if err := tx.QueryRow(ctx, `SELECT md5('ws')::uuid, md5('issue')::uuid,
		(SELECT array_agg(id) FROM agent WHERE workspace_id = md5('ws')::uuid AND name <> 'agent 100') || md5('other-agent-1')::uuid`,
	).Scan(&arg.WorkspaceID, &arg.IssueID, &arg.AgentIds); err != nil {
		t.Fatal(err)
	}
	capture := &chatPageQuery{DBTX: tx}
	queries := db.New(capture)
	rows, err := queries.ListIssueWakeups(ctx, arg)
	if err != nil {
		t.Fatal(err)
	}
	type joined struct {
		lastTaskStatus, actor, source, creator string
		task                                   bool
	}
	want := map[string]joined{
		"task-1": {lastTaskStatus: "completed"}, "task-400": {lastTaskStatus: "completed"},
		"never ran": {}, "on another issue": {}, "by another agent": {},
		"actor is an agent": {actor: "agent 2"}, "actor is a hidden agent": {}, "actor is an agent elsewhere": {},
		"actor is a member": {actor: "user 2"}, "actor is a member elsewhere": {},
		"source is an agent": {source: "agent 3"}, "source is a hidden agent": {}, "source is an agent elsewhere": {},
		"task by an agent": {task: true}, "task by a hidden agent": {}, "task by an agent elsewhere": {},
		"created by an agent": {creator: "agent 2"}, "created by a hidden agent": {}, "created by an agent elsewhere": {},
	}
	if len(rows) != len(want) {
		t.Errorf("got %d wakeups, want %d", len(rows), len(want))
	}
	for _, row := range rows {
		got := joined{row.LastTaskStatus.String, row.FilterActorName, row.FilterAgentName.String, row.SourceAgentName.String, row.FilterTaskID.Valid}
		if got != want[row.Instruction] {
			t.Errorf("%s: got %+v, want %+v", row.Instruction, got, want[row.Instruction])
		}
		if row.FilterActorID.Valid != (got.actor != "") || row.FilterAgentID.Valid != (got.source != "") || row.FilterAgentName.Valid != (got.source != "") || row.SourceAgentID.Valid != (got.creator != "") {
			t.Errorf("%s: an id is returned without its name: %+v", row.Instruction, row)
		}
	}

	byID := map[string]string{
		"a": "(id = w.agent_id)", "actor_agent": "(id = w.filter_actor_id)",
		"actor_member": "(user_id = w.filter_actor_id)", "source": "(id = w.filter_agent_id)", "fa": "(id = ft.agent_id)",
	}
	checkPlan := func(name string, lookups map[string]string) {
		t.Helper()
		// Send placeholders verbatim; pgx.Query would try to bind them.
		results, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF, FORMAT JSON) "+capture.sql).ReadAll()
		if err != nil {
			t.Fatalf("%s: explain: %v", name, err)
		}
		raw := results[0].Rows[0][0]
		var plan []struct{ Plan resumePlanNode }
		if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
			t.Fatalf("%s: invalid plan: %s", name, raw)
		}
		for alias, cond := range lookups {
			if node := plan[0].Plan.find(alias); node == nil {
				t.Errorf("%s: %s is not in the plan:\n%s", name, alias, raw)
			} else if node.IndexCond != cond {
				t.Errorf("%s: %s is read by %q, want %q", name, alias, node.IndexCond, cond)
			}
		}
	}
	checkPlan("ListIssueWakeups", byID)
	checkPlan("ListIssueWakeups", map[string]string{"t": "(id = w.last_task_id)", "creator_agent": "(id = creator_task.agent_id)"})
	if _, err := queries.ListWorkspaceWakeupSummaryRows(ctx, db.ListWorkspaceWakeupSummaryRowsParams{WorkspaceID: arg.WorkspaceID, AgentIds: arg.AgentIds}); err != nil {
		t.Fatal(err)
	}
	checkPlan("ListWorkspaceWakeupSummaryRows", byID)
	if _, err := queries.ListWorkspaceSelfWaitingSummaryRows(ctx, db.ListWorkspaceSelfWaitingSummaryRowsParams{WorkspaceID: arg.WorkspaceID, AgentIds: arg.AgentIds}); err != nil {
		t.Fatal(err)
	}
	checkPlan("ListWorkspaceSelfWaitingSummaryRows", byID)
}
