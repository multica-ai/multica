package main

import (
	"strings"
	"testing"
)

// MUL-12029: finding runtimes for retention GC and locking what a retired
// runtime still owns both read all of agent_task_queue, so their cost grew with
// the platform's whole task history. On copies of the real tables with every
// index the migrated schema has, each statement must reach its tasks and
// sessions through an index, with the values bound and as the generic plan a
// cached prepared statement reuses.
func TestRuntimeRetirementUsesIndexes(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_runtime_retirement_")
	pool := openTestPoolWithSearchPath(t, schema)
	// 2,000 offline runtimes with one agent each, a tenth of them system
	// agents. Runtime 0 owns a twentieth of the 100,000 tasks; 1 in 500 tasks
	// is unfinished.
	for _, stmt := range []string{
		`CREATE TABLE agent_runtime (LIKE public.agent_runtime INCLUDING ALL)`,
		`CREATE TABLE runtime_profile (LIKE public.runtime_profile INCLUDING ALL)`,
		`CREATE TABLE agent (LIKE public.agent INCLUDING ALL)`,
		`CREATE TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL)`,
		`CREATE TABLE chat_session (LIKE public.chat_session INCLUDING ALL)`,
		`INSERT INTO agent_runtime (id, workspace_id, daemon_id, name, runtime_mode, provider, status, last_seen_at)
		 SELECT md5('runtime-' || n)::uuid, md5('workspace-' || n % 200)::uuid, 'daemon-' || n, 'runtime', 'local', 'claude',
		        'offline', now() - n * interval '1 hour'
		 FROM generate_series(0, 1999) n`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id, owner_id, kind, system_key, archived_at)
		 SELECT md5('agent-' || n)::uuid, md5('workspace-' || n % 200)::uuid, 'agent ' || n, 'local',
		        md5('runtime-' || n)::uuid, md5('user')::uuid,
		        CASE WHEN n % 10 = 0 THEN 'system' ELSE 'user' END,
		        CASE WHEN n % 10 = 0 THEN 'agent_builder:' || n END,
		        CASE WHEN n % 2 = 1 THEN now() END
		 FROM generate_series(0, 1999) n`,
		`INSERT INTO agent_task_queue (agent_id, runtime_id, status, completed_at, work_dir)
		 SELECT md5('agent-' || o)::uuid, md5('runtime-' || o)::uuid,
		        CASE WHEN n % 500 = 0 THEN 'running' ELSE 'completed' END,
		        CASE WHEN n % 500 <> 0 THEN now() END, repeat('x', 400)
		 FROM (SELECT n, CASE WHEN n % 20 = 0 THEN 0 ELSE n % 2000 END AS o FROM generate_series(1, 100000) n) s`,
		`INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, runtime_id)
		 SELECT md5('workspace-' || n % 200)::uuid, md5('agent-' || n % 2000)::uuid, md5('user')::uuid, repeat('x', 200),
		        CASE WHEN n % 3 = 0 THEN md5('runtime-' || n % 2000)::uuid END
		 FROM generate_series(1, 30000) n`,
		`ANALYZE agent_runtime, runtime_profile, agent, agent_task_queue, chat_session`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("fixture: %v\n%s", err, stmt)
		}
	}

	for _, statement := range []struct {
		header, table string
		// params maps each named parameter to its placeholder and to the
		// values to bind, one plan per value.
		params *strings.Replacer
		bound  []*strings.Replacer
		want   []string
	}{
		{
			header: "ListStaleOfflineRuntimeGCCandidates :many", table: "agent_task_queue",
			params: strings.NewReplacer("@stale_seconds", "$1", "@max_per_tick", "$2"),
			bound:  []*strings.Replacer{strings.NewReplacer("@stale_seconds", "604800", "@max_per_tick", "500")},
		},
		{
			header: "LockRuntimeRetirementTasks :one", table: "agent_task_queue",
			params: strings.NewReplacer("@runtime_id", "$1"),
			bound: []*strings.Replacer{
				strings.NewReplacer("@runtime_id", "md5('runtime-0')::uuid"),
				strings.NewReplacer("@runtime_id", "md5('runtime-1')::uuid"),
			},
			want: []string{"Index Cond: (runtime_id = ", "Index Cond: (agent_id = ANY "},
		},
		{
			header: "LockRuntimeRetirementSessions :exec", table: "chat_session",
			params: strings.NewReplacer("@runtime_id", "$1"),
			bound: []*strings.Replacer{
				strings.NewReplacer("@runtime_id", "md5('runtime-0')::uuid"),
				strings.NewReplacer("@runtime_id", "md5('runtime-1')::uuid"),
			},
			want: []string{"Index Cond: (runtime_id = ", "Index Cond: (agent_id = ANY "},
		},
	} {
		query := readNamedQuery(t, "runtime.sql", statement.header)
		plans := []string{explainGeneric(t, ctx, pool, statement.params.Replace(query))}
		for _, values := range statement.bound {
			plans = append(plans, explainPlan(t, ctx, pool, values.Replace(query)))
		}
		for _, plan := range plans {
			if strings.Contains(plan, "Seq Scan on "+statement.table) {
				t.Errorf("%s reads all of %s:\n%s", statement.header, statement.table, plan)
			}
			for _, cond := range statement.want {
				if !strings.Contains(plan, cond) {
					t.Errorf("%s: want %q:\n%s", statement.header, cond, plan)
				}
			}
		}
	}
}
