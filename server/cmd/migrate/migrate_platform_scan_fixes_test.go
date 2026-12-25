package main

import (
	"context"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

// MUL-11712: six statements read rows of every workspace on the platform
// while serving one workspace, installation or the open PRs. Each test below
// builds the tables involved in a scratch schema with many other workspaces,
// then explains the statement as the generic plan a cached prepared statement
// reuses and with its values bound.

// bindSQLCParams replaces every sqlc parameter in query (sqlc.arg('name'),
// sqlc.arg(name) or @name) with the value given for its name.
func bindSQLCParams(t *testing.T, query string, values map[string]string) string {
	t.Helper()
	pattern := regexp.MustCompile(`sqlc\.arg\('?(\w+)'?\)|@(\w+)`)
	bound := pattern.ReplaceAllStringFunc(query, func(match string) string {
		groups := pattern.FindStringSubmatch(match)
		name := groups[1] + groups[2]
		value, ok := values[name]
		if !ok {
			t.Fatalf("no value for parameter %s in\n%s", name, query)
		}
		return value
	})
	if strings.Contains(bound, "sqlc.") {
		t.Fatalf("unbound sqlc parameter left in\n%s", bound)
	}
	return bound
}

func execFixture(t *testing.T, ctx context.Context, exec func(context.Context, string) error, statements []string) {
	t.Helper()
	for _, statement := range statements {
		if err := exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}
}

func planUses(plan, index string) bool {
	return strings.Contains(plan, " "+index+" ") || strings.Contains(plan, " "+index+"\n") || strings.HasSuffix(plan, " "+index)
}

func planReadsAll(plan, table string) bool {
	return strings.Contains(plan, "Seq Scan on "+table+" ") || strings.Contains(plan, "Seq Scan on "+table+"\n") ||
		strings.HasSuffix(plan, "Seq Scan on "+table)
}

// Migrations 962 and 963. The daemon's local PR poll intersected the
// workspace's PRs with every open/draft PR on the platform, and workspace
// teardown found the workspace's activity without an issue among every
// workspace's such rows.
func TestLocalOpenPRAndUnlinkedActivityIndexMigrations(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_platform_scan_")
	pool := openTestPoolWithSearchPath(t, schema)

	// 300 workspaces hold 100 PRs each, one in twenty open or draft and one in
	// four synced without a GitHub App, and 100 activity rows on issues plus 5
	// without an issue. The polled workspace holds 20 PRs, 3 of them open and
	// local, and 5 activity rows without an issue.
	execFixture(t, ctx, func(ctx context.Context, sql string) error { _, err := pool.Exec(ctx, sql); return err }, []string{
		`CREATE TABLE github_pull_request (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			installation_id BIGINT NOT NULL,
			repo_owner TEXT NOT NULL,
			repo_name TEXT NOT NULL,
			pr_number INTEGER NOT NULL,
			state TEXT NOT NULL,
			head_sha TEXT NOT NULL DEFAULT '',
			UNIQUE (workspace_id, repo_owner, repo_name, pr_number)
		)`,
		`CREATE INDEX idx_github_pull_request_open_draft ON github_pull_request (id) WHERE state IN ('open', 'draft')`,
		`CREATE TABLE issue_pull_request (
			issue_id UUID NOT NULL,
			pull_request_id UUID NOT NULL,
			linked_by_id UUID,
			PRIMARY KEY (issue_id, pull_request_id)
		)`,
		`CREATE INDEX idx_issue_pull_request_pr ON issue_pull_request (pull_request_id)`,
		`CREATE TABLE activity_log (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			issue_id UUID,
			action TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX idx_activity_log_issue_keyset ON activity_log (issue_id, created_at DESC, id DESC)`,
		`INSERT INTO github_pull_request (workspace_id, installation_id, repo_owner, repo_name, pr_number, state)
		 SELECT md5('ws-' || w)::uuid, CASE WHEN n % 4 = 0 THEN 0 ELSE w END, 'owner', 'repo', n,
		        CASE WHEN (w + n) % 20 = 0 THEN 'open' WHEN (w + n) % 20 = 1 THEN 'draft' ELSE 'merged' END
		 FROM generate_series(1, 300) w, generate_series(1, 100) n`,
		`INSERT INTO github_pull_request (workspace_id, installation_id, repo_owner, repo_name, pr_number, state)
		 SELECT md5('ws-polled')::uuid, 0, 'owner', 'repo', n, CASE WHEN n <= 3 THEN 'open' ELSE 'merged' END
		 FROM generate_series(1, 20) n`,
		`INSERT INTO issue_pull_request (issue_id, pull_request_id, linked_by_id)
		 SELECT gen_random_uuid(), id, md5('owner-' || (pr_number % 50))::uuid FROM github_pull_request`,
		`INSERT INTO activity_log (workspace_id, issue_id, action)
		 SELECT md5('ws-' || w)::uuid, md5('issue-' || w || '-' || (n % 20))::uuid, 'commented'
		 FROM generate_series(1, 300) w, generate_series(1, 100) n`,
		`INSERT INTO activity_log (workspace_id, action)
		 SELECT md5('ws-' || w)::uuid, 'agent_env_updated' FROM generate_series(1, 300) w, generate_series(1, 5) n`,
		`INSERT INTO activity_log (workspace_id, action)
		 SELECT md5('ws-polled')::uuid, 'agent_env_updated' FROM generate_series(1, 5) n`,
		`VACUUM ANALYZE github_pull_request, issue_pull_request, activity_log`,
	})

	const polled = "md5('ws-polled')::uuid"
	localPRs := readNamedQuery(t, "github.sql", "ListLocalSyncedOpenGitHubPRsForOwner :many")
	localPRsGeneric := bindSQLCParams(t, localPRs, map[string]string{
		"workspace_id": "$1", "owner_id": "$2", "after_repo_owner": "$3",
		"after_repo_name": "$4", "after_pr_number": "$5", "max_rows": "$6",
	})
	localPRsBound := bindSQLCParams(t, localPRs, map[string]string{
		"workspace_id": polled, "owner_id": "md5('owner-1')::uuid", "after_repo_owner": "''",
		"after_repo_name": "''", "after_pr_number": "0", "max_rows": "20",
	})
	unlinked := cteBody(t, readNamedQuery(t, "workspace_delete.sql", "DeleteWorkspaceLeafData :exec"), "deleted_unlinked_activity")
	unlinkedBound := strings.ReplaceAll(unlinked, "$1", polled)

	// Before the migrations: the platform-wide reads this fixes.
	if plan := explainGeneric(t, ctx, pool, localPRsGeneric); !planUses(plan, "idx_github_pull_request_open_draft") {
		t.Fatalf("fixture no longer reproduces the read of every open PR:\n%s", plan)
	}
	if plan := explainGeneric(t, ctx, pool, unlinked); !planUses(plan, "idx_activity_log_issue_keyset") {
		t.Fatalf("fixture no longer reproduces the read of every workspace's unlinked activity:\n%s", plan)
	}

	versions := []string{"962_github_pr_local_open_workspace_index", "963_activity_log_unlinked_workspace_index"}
	newIndexes := []string{"idx_github_pull_request_local_open_workspace", "idx_activity_log_unlinked_workspace"}
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	for _, index := range newIndexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
	if _, err := pool.Exec(ctx, `ANALYZE github_pull_request, activity_log`); err != nil {
		t.Fatal(err)
	}

	for _, check := range []struct{ name, plan, want, avoid string }{
		{"local PRs, generic", explainGeneric(t, ctx, pool, localPRsGeneric), newIndexes[0], "idx_github_pull_request_open_draft"},
		{"local PRs, bound", explainPlan(t, ctx, pool, localPRsBound), newIndexes[0], "idx_github_pull_request_open_draft"},
		{"unlinked activity, generic", explainGeneric(t, ctx, pool, unlinked), newIndexes[1], "idx_activity_log_issue_keyset"},
		{"unlinked activity, bound", explainPlan(t, ctx, pool, unlinkedBound), newIndexes[1], "idx_activity_log_issue_keyset"},
	} {
		if !planUses(check.plan, check.want) || planUses(check.plan, check.avoid) {
			t.Errorf("%s must use %s, not %s:\n%s", check.name, check.want, check.avoid, check.plan)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back migrations: %v", err)
	}
	for i, index := range newIndexes {
		assertIndexExists(t, pool, schema, index, false)
		assertMigrationVersionRecorded(t, ctx, pool, schema, versions[i], false)
	}

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply migrations: %v", err)
	}
	for _, index := range newIndexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
}

// The undecided PR sweep, the chat session agent state deletes of workspace
// teardown and the plugin skill deletes need no new index: each must reach
// its rows through an index it already has, whatever the table's statistics.
func TestPlatformScanQueriesStayWithinTheirScope(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "platform_scan_queries_")
	pool := openTestPoolWithSearchPath(t, schema)

	// 30,000 GitHub App PRs, one in twenty open or draft, each linked to an
	// issue; a tenth of the open ones are undecided. 50 workspaces with 400
	// chat sessions each and one with 5, each session with an agent state.
	// 300 workspaces with 50 skills each, a tenth from a plugin.
	execFixture(t, ctx, func(ctx context.Context, sql string) error { _, err := pool.Exec(ctx, sql); return err }, []string{
		`CREATE TABLE github_pull_request (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			installation_id BIGINT NOT NULL,
			repo_owner TEXT NOT NULL,
			repo_name TEXT NOT NULL,
			pr_number INTEGER NOT NULL,
			state TEXT NOT NULL,
			head_sha TEXT NOT NULL DEFAULT '',
			snapshot_head_sha TEXT NOT NULL DEFAULT '',
			snapshot_fetched_at TIMESTAMPTZ,
			api_mergeable TEXT,
			checks_rollup_state TEXT
		)`,
		`CREATE INDEX idx_github_pull_request_open_draft ON github_pull_request (id) WHERE state IN ('open', 'draft')`,
		`CREATE TABLE issue_pull_request (
			issue_id UUID NOT NULL,
			pull_request_id UUID NOT NULL,
			PRIMARY KEY (issue_id, pull_request_id)
		)`,
		`CREATE INDEX idx_issue_pull_request_pr ON issue_pull_request (pull_request_id)`,
		`CREATE TABLE github_pull_request_check_run (
			pr_id UUID NOT NULL,
			ordinal INTEGER NOT NULL,
			status TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX github_pull_request_check_run_pr_ordinal_idx ON github_pull_request_check_run (pr_id, ordinal)`,
		`CREATE INDEX idx_github_pull_request_check_run_incomplete ON github_pull_request_check_run (pr_id) WHERE status <> 'completed'`,
		`INSERT INTO github_pull_request (workspace_id, installation_id, repo_owner, repo_name, pr_number, state,
		     head_sha, snapshot_head_sha, snapshot_fetched_at, api_mergeable, checks_rollup_state)
		 SELECT md5('ws-' || w)::uuid, w, 'owner', 'repo', n,
		        CASE WHEN (w + n) % 20 = 0 THEN 'open' WHEN (w + n) % 20 = 1 THEN 'draft' ELSE 'merged' END,
		        'sha', 'sha', now() - interval '1 day',
		        CASE WHEN n % 10 = 0 THEN NULL ELSE 'MERGEABLE' END, 'SUCCESS'
		 FROM generate_series(1, 300) w, generate_series(1, 100) n`,
		`INSERT INTO issue_pull_request (issue_id, pull_request_id) SELECT gen_random_uuid(), id FROM github_pull_request`,
		`INSERT INTO github_pull_request_check_run (pr_id, ordinal, status)
		 SELECT id, 1, 'completed' FROM github_pull_request`,
		`CREATE TABLE chat_session (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL
		)`,
		`CREATE INDEX idx_chat_session_workspace ON chat_session (workspace_id)`,
		`CREATE TABLE chat_session_agent_state (
			chat_session_id UUID NOT NULL,
			agent_id UUID NOT NULL,
			PRIMARY KEY (chat_session_id, agent_id)
		)`,
		`INSERT INTO chat_session (workspace_id)
		 SELECT md5('ws-' || w)::uuid FROM generate_series(1, 50) w, generate_series(1, 400) n`,
		`INSERT INTO chat_session (workspace_id) SELECT md5('ws-small')::uuid FROM generate_series(1, 5) n`,
		`INSERT INTO chat_session_agent_state (chat_session_id, agent_id) SELECT id, gen_random_uuid() FROM chat_session`,
		`CREATE TABLE skill (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			name TEXT NOT NULL,
			plugin_installation_id UUID,
			UNIQUE (workspace_id, name)
		)`,
		`INSERT INTO skill (workspace_id, name, plugin_installation_id)
		 SELECT md5('ws-' || w)::uuid, 'skill-' || n, CASE WHEN n % 10 = 0 THEN md5('plugin-' || w)::uuid END
		 FROM generate_series(1, 300) w, generate_series(1, 50) n`,
		`VACUUM ANALYZE github_pull_request, issue_pull_request, github_pull_request_check_run,
		     chat_session, chat_session_agent_state, skill`,
	})

	// The undecided sweep probes idx_issue_pull_request_pr once per candidate
	// rather than reading the links of every PR, merged and closed included.
	sweep := readNamedQuery(t, "github_snapshot.sql", "ListStaleUndecidedGitHubPRs :many")
	sweepGeneric := bindSQLCParams(t, sweep, map[string]string{
		"older_than": "$1", "after_installation_id": "$2", "after_repo_owner": "$3",
		"after_repo_name": "$4", "after_pr_number": "$5", "max_rows": "$6",
	})
	sweepBound := bindSQLCParams(t, sweep, map[string]string{
		"older_than": "now() - interval '10 minutes'", "after_installation_id": "0", "after_repo_owner": "''",
		"after_repo_name": "''", "after_pr_number": "0", "max_rows": "200",
	})
	for name, plan := range map[string]string{
		"undecided sweep, generic": explainGeneric(t, ctx, pool, sweepGeneric),
		"undecided sweep, bound":   explainPlan(t, ctx, pool, sweepBound),
	} {
		probe := regexp.MustCompile(`(?s)Limit\s.*?Index (Only )?Scan using idx_issue_pull_request_pr on issue_pull_request.*?Index Cond: \(pull_request_id = pr\.id\)`)
		if planReadsAll(plan, "issue_pull_request") || !probe.MatchString(plan) {
			t.Errorf("%s must probe idx_issue_pull_request_pr per open PR:\n%s", name, plan)
		}
	}

	// Chat session agent states are deleted by primary key, one probe per
	// session of the workspace, in both teardown statements.
	leafData := readNamedQuery(t, "workspace_delete.sql", "DeleteWorkspaceLeafData :exec")
	sessions := regexp.MustCompile(`(?s)\bws_sessions AS MATERIALIZED \(\s*(.*?)\n\)`).FindStringSubmatch(leafData)
	if sessions == nil {
		t.Fatal("DeleteWorkspaceLeafData no longer defines ws_sessions")
	}
	leafArm := "WITH ws_sessions AS MATERIALIZED (" + sessions[1] + ")\n" +
		cteBody(t, leafData, "deleted_chat_session_agent_states")
	workspaceArm := cteBody(t, readNamedQuery(t, "workspace.sql", "DeleteWorkspace :exec"), "cleared_chat_session_agent_states")
	for _, arm := range []struct{ name, query string }{
		{"DeleteWorkspaceLeafData agent states", leafArm},
		{"DeleteWorkspace agent states", workspaceArm},
	} {
		for mode, plan := range map[string]string{
			"generic": explainGeneric(t, ctx, pool, arm.query),
			"small":   explainPlan(t, ctx, pool, strings.ReplaceAll(arm.query, "$1", "md5('ws-small')::uuid")),
			"large":   explainPlan(t, ctx, pool, strings.ReplaceAll(arm.query, "$1", "md5('ws-1')::uuid")),
		} {
			if planReadsAll(plan, "chat_session_agent_state") || !planUses(plan, "chat_session_agent_state_pkey") {
				t.Errorf("%s, %s must probe chat_session_agent_state_pkey:\n%s", arm.name, mode, plan)
			}
		}
	}

	// Plugin skill deletes stay within the installation's workspace.
	for _, header := range []string{"DeletePluginSkillsByInstallation :many", "DeletePluginSkillsNotIn :many"} {
		query := readNamedQuery(t, "plugin.sql", header)
		for mode, plan := range map[string]string{
			"generic": explainGeneric(t, ctx, pool, bindSQLCParams(t, query, map[string]string{
				"workspace_id": "$1", "plugin_installation_id": "$2", "keep_names": "$3",
			})),
			"bound": explainPlan(t, ctx, pool, bindSQLCParams(t, query, map[string]string{
				"workspace_id": "md5('ws-7')::uuid", "plugin_installation_id": "md5('plugin-7')::uuid",
				"keep_names": "ARRAY['skill-10']",
			})),
		} {
			if planReadsAll(plan, "skill") || !planUses(plan, "skill_workspace_id_name_key") {
				t.Errorf("%s, %s must stay within the workspace's skills:\n%s", header, mode, plan)
			}
		}
	}
}
