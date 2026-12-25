package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The ListIssuesWithActiveWork text before MUL-12175, kept to show that the
// rewrite returns the same issues.
const legacyListIssuesWithActiveWork = `SELECT t.issue_id
FROM agent_task_queue t
WHERE t.issue_id = ANY(@issue_ids::uuid[])
  AND (
      t.status IN ('running', 'waiting_local_directory')
      OR (t.status IN ('queued', 'dispatched', 'deferred') AND (
          t.runtime_id IS NULL
          OR EXISTS (SELECT 1 FROM agent_runtime rt WHERE rt.id = t.runtime_id AND rt.status = 'online')
      ))
  )`

// MUL-12175: ListIssuesWithActiveWork read every task its issues ever had, and
// ListWorkspaceWakeups every unfinished task of a rule's agent. On copies of
// the real tables with every index the migrated schema has, both must find
// unfinished tasks through idx_agent_task_queue_issue_unfinished, with the
// values bound and as the generic plan a cached prepared statement reuses.
func TestUnfinishedTasksOfIssuesUseIndex(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_issue_unfinished_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, table := range []string{
		"workspace", "issue", "issue_status", "project", "agent", "agent_runtime", "agent_task_queue",
		"issue_wakeup", "squad", "member", `"user"`,
	} {
		if _, err := pool.Exec(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatalf("copy %s: %v", table, err)
		}
	}
	// One workspace of 500 issues with a rule and about 100 tasks each. Three
	// rules own every rule run and 1 in 250 tasks is unfinished, so looking a
	// rule's run up by its id or its agent looks no cheaper than it is.
	for _, stmt := range []string{
		// LIKE names the copy of idx_agent_task_queue_issue_unfinished itself.
		`ALTER INDEX agent_task_queue_issue_id_agent_id_idx RENAME TO idx_agent_task_queue_issue_unfinished`,
		`INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (md5('workspace')::uuid, 'w', 'w', 'W')`,
		`INSERT INTO agent_runtime (id, workspace_id, daemon_id, name, runtime_mode, provider, status)
		 SELECT md5('runtime-' || n)::uuid, md5('workspace')::uuid, 'daemon-' || n, 'runtime', 'local', 'claude',
		        CASE WHEN n % 2 = 0 THEN 'online' ELSE 'offline' END
		 FROM generate_series(0, 19) n`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id, owner_id)
		 SELECT md5('agent-' || n)::uuid, md5('workspace')::uuid, 'agent ' || n, 'local', md5('runtime-' || n)::uuid, md5('user')::uuid
		 FROM generate_series(0, 19) n`,
		`INSERT INTO issue (id, workspace_id, number, title, status, priority, creator_type, creator_id, position)
		 SELECT md5('issue-' || n)::uuid, md5('workspace')::uuid, n, 'issue', 'in_progress', 'none', 'member', md5('user')::uuid, n
		 FROM generate_series(0, 499) n`,
		`INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode, interval_seconds)
		 SELECT md5('wakeup-' || n)::uuid, md5('workspace')::uuid, md5('issue-' || n)::uuid, md5('agent-' || n % 20)::uuid,
		        md5('user')::uuid, 'check', 'every', 'continuous', 3600
		 FROM generate_series(0, 499) n`,
		`INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, completed_at, comment_thread_id, context, work_dir)
		 SELECT md5('agent-' || n % 20)::uuid, md5('runtime-' || n % 20)::uuid, md5('issue-' || n / 20 % 500)::uuid,
		        CASE WHEN n % 250 = 0
		             THEN (ARRAY['queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory'])[1 + n / 250 % 5]
		             ELSE 'completed' END,
		        CASE WHEN n % 250 <> 0 THEN now() END, gen_random_uuid(),
		        CASE WHEN n % 10 = 0 THEN jsonb_build_object('wakeup_id', md5('wakeup-' || n / 10 % 3)::uuid::text) END,
		        repeat('x', 400)
		 FROM generate_series(1, 50000) n`,
		`ANALYZE workspace, issue, agent, agent_runtime, agent_task_queue, issue_wakeup`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("fixture: %v\n%s", err, stmt)
		}
	}

	unfinishedScan := regexp.MustCompile(`Index Scan (?:using|on) idx_agent_task_queue_issue_unfinished.*\n\s+Index Cond: (.*)`)
	const issueIDs = `ARRAY(SELECT md5('issue-' || n)::uuid FROM generate_series(0, 99) n)`
	var boundIDs string
	if err := pool.QueryRow(ctx, "SELECT quote_literal("+issueIDs+"::text)").Scan(&boundIDs); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		file, header string
		// params maps each named parameter to its placeholder, bound to a value.
		params, bound *strings.Replacer
		// want lists what the scans of the index look up. The old text of
		// ListIssuesWithActiveWork scanned it once per side of its OR.
		want []string
	}{
		{
			file: "wakeup.sql", header: "ListIssuesWithActiveWork :many",
			params: strings.NewReplacer("@issue_ids", "$1", "@workspace_id", "$2"),
			bound:  strings.NewReplacer("@issue_ids", boundIDs, "@workspace_id", "md5('workspace')::uuid"),
			want:   []string{"(issue_id = ANY "},
		},
		{
			file: "workspace_wakeup.sql", header: "ListWorkspaceWakeups :one",
			params: strings.NewReplacer("sqlc.narg('hidden_project_ids')", "$1", "@workspace_id", "$2", "@agent_ids", "$3",
				"@member_id", "$4", "@is_admin", "$5", "@scope", "$6", "@kind", "$7", "@source", "$8",
				"@agent_id", "$9", "@search", "$10", "@page_limit", "$11", "@page_offset", "$12"),
			bound: strings.NewReplacer("sqlc.narg('hidden_project_ids')", "NULL", "@workspace_id", "md5('workspace')::uuid",
				"@agent_ids", "ARRAY[md5('agent-0')::uuid]", "@member_id", "md5('user')::uuid", "@is_admin", "true",
				"@scope", "'active'", "@kind", "'all'", "@source", "''", "@agent_id", "''", "@search", "''",
				"@page_limit", "50", "@page_offset", "0"),
			// active_runs of user rules and of system rules.
			want: []string{"((issue_id = w.issue_id) AND (agent_id = w.agent_id))", "(issue_id = w_1.issue_id)"},
		},
	} {
		query := readNamedQuery(t, statement.file, statement.header)
		for _, plan := range []string{
			explainGeneric(t, ctx, pool, statement.params.Replace(query)),
			explainPlan(t, ctx, pool, statement.bound.Replace(query)),
		} {
			var got []string
			for _, scan := range unfinishedScan.FindAllStringSubmatch(plan, -1) {
				// The latest run of each listed rule may use the rule's own index.
				if !strings.Contains(scan[1], "filtered.") {
					got = append(got, scan[1])
				}
			}
			if !slices.EqualFunc(got, statement.want, strings.HasPrefix) {
				t.Errorf("%s: scans of idx_agent_task_queue_issue_unfinished = %q, want %q:\n%s", statement.header, got, statement.want, plan)
			}
		}
	}

	// Every status with a runtime that is online, offline, gone or unset; an
	// unfinished task without a runtime needs completed_at (a table constraint).
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_task_queue (agent_id, issue_id, status, runtime_id, completed_at)
		SELECT md5('agent-0')::uuid, md5(status || '-' || runtime)::uuid, status,
		       CASE runtime WHEN 'online' THEN md5('runtime-0')::uuid WHEN 'offline' THEN md5('runtime-1')::uuid
		                    WHEN 'gone' THEN md5('gone')::uuid END,
		       CASE WHEN runtime = 'unset' THEN now() END
		FROM unnest(ARRAY['queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory', 'completed', 'failed', 'cancelled']) status,
		     unnest(ARRAY['online', 'offline', 'gone', 'unset']) runtime`); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	var want []string
	for _, status := range []string{"queued", "deferred", "dispatched", "running", "waiting_local_directory", "completed", "failed", "cancelled"} {
		for _, runtime := range []string{"online", "offline", "gone", "unset"} {
			name := status + "-" + runtime
			var id string
			if err := pool.QueryRow(ctx, "SELECT md5($1)::uuid::text", name).Scan(&id); err != nil {
				t.Fatal(err)
			}
			names[id] = name
			switch status {
			case "running", "waiting_local_directory":
				want = append(want, name)
			case "queued", "deferred", "dispatched":
				if runtime == "online" || runtime == "unset" {
					want = append(want, name)
				}
			}
		}
	}
	slices.Sort(want)
	ids := make([]string, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	for label, query := range map[string]string{
		"current": readNamedQuery(t, "wakeup.sql", "ListIssuesWithActiveWork :many"),
		"legacy":  legacyListIssuesWithActiveWork,
	} {
		query = strings.NewReplacer("@issue_ids", "$1", "@workspace_id", "md5('workspace')::uuid").Replace(query)
		rows, err := pool.Query(ctx, fmt.Sprintf("SELECT DISTINCT issue_id::text FROM (%s) q", query), ids)
		if err != nil {
			t.Fatal(err)
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(found))
		for _, id := range found {
			got = append(got, names[id])
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: active issues = %v, want %v", label, got, want)
		}
	}
}
