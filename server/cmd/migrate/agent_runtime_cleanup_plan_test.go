package main

import (
	"strings"
	"testing"
)

// TestAgentRuntimeCleanupUsesIndexes checks the statements that replace the
// agent and agent_runtime foreign keys' delete actions and checks (MUL-11575),
// on copies of the real tables with every index the migrated schema has. Each
// must reach its rows through an index on the column the key used to cover,
// for a typical parent and for one with far more rows than the rest; none may
// scan a table.
func TestAgentRuntimeCleanupUsesIndexes(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_agent_runtime_cleanup_")
	pool := openTestPoolWithSearchPath(t, schema)
	// 500 runtimes with 10 agents each across 200 workspaces, a tenth of them
	// system agents; runtime 0 and agent 0 have far more of everything.
	for _, stmt := range []string{
		`CREATE TABLE agent (LIKE public.agent INCLUDING ALL)`,
		`CREATE TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL)`,
		`CREATE TABLE chat_session (LIKE public.chat_session INCLUDING ALL)`,
		`CREATE TABLE agent_skill (LIKE public.agent_skill INCLUDING ALL)`,
		`CREATE TABLE agent_project_admission (LIKE public.agent_project_admission INCLUDING ALL)`,
		`CREATE TABLE daemon_connection (LIKE public.daemon_connection INCLUDING ALL)`,
		`CREATE TABLE task_token (LIKE public.task_token INCLUDING ALL)`,
		`CREATE TABLE squad (LIKE public.squad INCLUDING ALL)`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id, owner_id, kind, system_key)
		 SELECT md5('agent-' || n)::uuid, md5('workspace-' || n % 200)::uuid, 'agent ' || n, 'cloud',
		        md5('runtime-' || CASE WHEN n % 10 = 0 THEN 0 ELSE n % 500 END)::uuid, md5('user')::uuid,
		        CASE WHEN n % 10 = 0 THEN 'system' ELSE 'user' END,
		        CASE WHEN n % 10 = 0 THEN 'agent_builder:' || n END
		 FROM generate_series(0, 5000) n`,
		`INSERT INTO agent_task_queue (agent_id, runtime_id, status, completed_at)
		 SELECT md5('agent-' || CASE WHEN n % 40 = 0 THEN 0 ELSE n % 5000 END)::uuid,
		        md5('runtime-' || CASE WHEN n % 40 = 0 THEN 0 ELSE n % 500 END)::uuid, 'completed', now()
		 FROM generate_series(1, 60000) n`,
		`INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, runtime_id)
		 SELECT md5('workspace-' || n % 200)::uuid, md5('agent-' || CASE WHEN n % 40 = 0 THEN 0 ELSE n % 5000 END)::uuid,
		        md5('user')::uuid, 'chat',
		        CASE WHEN n % 3 = 0 THEN md5('runtime-' || CASE WHEN n % 30 = 0 THEN 0 ELSE n % 500 END)::uuid END
		 FROM generate_series(1, 30000) n`,
		`INSERT INTO agent_project_admission (agent_id, workspace_id, limits)
		 SELECT id, workspace_id, jsonb_build_object(md5('project')::uuid::text, 1) FROM agent WHERE kind = 'user'`,
		`INSERT INTO agent_skill (agent_id, skill_id)
		 SELECT md5('agent-' || a)::uuid, md5('skill-' || s)::uuid
		 FROM generate_series(0, 5000) a, LATERAL generate_series(1, CASE WHEN a = 0 THEN 400 ELSE 4 END) s`,
		`INSERT INTO daemon_connection (agent_id, daemon_id)
		 SELECT md5('agent-' || a)::uuid, 'daemon-' || d
		 FROM generate_series(0, 5000) a, LATERAL generate_series(1, CASE WHEN a = 0 THEN 200 ELSE 2 END) d`,
		`INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
		 SELECT 'token-' || n, md5('task-' || n)::uuid, md5('agent-' || CASE WHEN n % 40 = 0 THEN 0 ELSE n % 5000 END)::uuid,
		        md5('workspace')::uuid, md5('user')::uuid, now()
		 FROM generate_series(1, 30000) n`,
		`INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		 SELECT md5('workspace-' || n % 200)::uuid, 'squad ' || n, '', md5('agent-' || n * 3)::uuid, md5('user')::uuid
		 FROM generate_series(1, 1600) n`,
		`ANALYZE agent`,
		`ANALYZE agent_task_queue`,
		`ANALYZE chat_session`,
		`ANALYZE agent_skill`,
		`ANALYZE agent_project_admission`,
		`ANALYZE daemon_connection`,
		`ANALYZE task_token`,
		`ANALYZE squad`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	runtime := func(p string) string { return "md5('runtime-" + p + "')::uuid" }
	agents := func(p string) string {
		return "ARRAY[md5('agent-" + p + "')::uuid, md5('agent-10')::uuid]"
	}
	byRuntime := func(p string) *strings.Replacer { return strings.NewReplacer("$1", runtime(p)) }
	for _, statement := range []struct {
		file, header string
		// args binds the statement's parameters for one parent; generic
		// replaces them with placeholders for the generic plan.
		args    func(parent string) *strings.Replacer
		generic *strings.Replacer
		// want is what each index lookup's condition starts with.
		want []string
	}{
		{
			file: "runtime.sql", header: "CountAgentRuntimeReferences :one",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@runtime_id", runtime(p))
			},
			generic: strings.NewReplacer("@runtime_id", "$1"),
			want:    []string{"(runtime_id = "},
		},
		{
			file: "runtime.sql", header: "DetachChatSessionsFromRuntime :exec",
			args: byRuntime, generic: strings.NewReplacer(),
			want: []string{"(runtime_id = "},
		},
		{
			file: "runtime.sql", header: "LockSystemAgentsByRuntime :many",
			args: byRuntime, generic: strings.NewReplacer(),
			want: []string{"(runtime_id = "},
		},
		{
			file: "chat.sql", header: "ListChatSessionsByAgents :many",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@agent_ids::uuid[]", agents(p))
			},
			generic: strings.NewReplacer("@agent_ids", "$1"),
			want:    []string{"(agent_id = ANY "},
		},
		{
			file: "agent.sql", header: "CountSquadsLedByAgents :one",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@agent_ids::uuid[]", agents(p))
			},
			generic: strings.NewReplacer("@agent_ids", "$1"),
			want:    []string{"(id = ANY ", "(workspace_id = "},
		},
		{
			file: "agent.sql", header: "DeleteSystemAgents :exec",
			args: func(p string) *strings.Replacer {
				return strings.NewReplacer("@agent_ids::uuid[]", agents(p))
			},
			generic: strings.NewReplacer("@agent_ids", "$1"),
			want:    []string{"(id = ANY ", "(agent_id = "},
		},
	} {
		query := readNamedQuery(t, statement.file, statement.header)
		plans := map[string]string{"generic": explainGeneric(t, ctx, pool, statement.generic.Replace(query))}
		for _, parent := range []string{"0", "1"} {
			plans["parent "+parent] = explainPlan(t, ctx, pool, statement.args(parent).Replace(query))
		}
		for name, plan := range plans {
			if strings.Contains(plan, "Seq Scan") {
				t.Errorf("%s (%s) scans a table:\n%s", statement.header, name, plan)
			}
			for _, cond := range statement.want {
				if !strings.Contains(plan, "Index Cond: "+cond) {
					t.Errorf("%s (%s): want an index lookup on %s:\n%s", statement.header, name, cond, plan)
				}
			}
		}
	}
}
