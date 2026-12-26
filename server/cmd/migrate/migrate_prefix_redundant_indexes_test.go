package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MUL-11564: migrations 885–896 each drop an index whose key is a leading
// prefix of another index on the same table. Every lookup the dropped index
// served must plan on the index that covers it, both with the parameter bound
// and as the generic plan a cached prepared statement reuses, and rollback must
// rebuild each index with its original definition.
func TestPrefixRedundantIndexRetirement(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_prefix_redundant_")
	pool := openTestPoolWithSearchPath(t, schema)

	// key(n) is the leading-column value shared by every fixture table: 2,000
	// distinct values with 10 rows each, so an equality lookup is selective.
	const key = `md5('k-' || (n % 2000))::uuid`
	for _, statement := range []string{
		`CREATE TABLE agent_task_queue (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			issue_id UUID,
			status TEXT NOT NULL DEFAULT 'completed',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX idx_agent_task_queue_issue_id ON agent_task_queue (issue_id)`,
		`CREATE INDEX idx_agent_task_queue_issue_id_keyset ON agent_task_queue (issue_id, id)`,
		`INSERT INTO agent_task_queue (issue_id, created_at)
		 SELECT ` + key + `, now() - make_interval(secs => n) FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE issue (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			project_id UUID,
			status TEXT NOT NULL,
			position DOUBLE PRECISION NOT NULL DEFAULT 0,
			title TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX idx_issue_workspace ON issue (workspace_id)`,
		`CREATE INDEX idx_issue_status ON issue (workspace_id, status)`,
		`CREATE INDEX idx_issue_project ON issue (project_id)`,
		`CREATE INDEX idx_issue_workspace_id_keyset ON issue (workspace_id, id)`,
		`CREATE INDEX idx_issue_workspace_status_position ON issue (workspace_id, status, position)`,
		`CREATE INDEX idx_issue_project_status ON issue (project_id, workspace_id, status)`,
		`INSERT INTO issue (workspace_id, project_id, status, position)
		 SELECT ` + key + `, md5('p-' || (n % 4000))::uuid,
		        (ARRAY['backlog', 'todo', 'in_progress', 'done'])[n % 4 + 1], n
		 FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE agent_runtime (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			status TEXT NOT NULL
		)`,
		`CREATE INDEX idx_agent_runtime_workspace ON agent_runtime (workspace_id)`,
		`CREATE INDEX idx_agent_runtime_status ON agent_runtime (workspace_id, status)`,
		`CREATE INDEX idx_agent_runtime_workspace_id_keyset ON agent_runtime (workspace_id, id)`,
		`INSERT INTO agent_runtime (workspace_id, status)
		 SELECT ` + key + `, CASE WHEN n % 3 = 0 THEN 'online' ELSE 'offline' END
		 FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE github_pull_request (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			repo_owner TEXT NOT NULL,
			repo_name TEXT NOT NULL,
			pr_number INTEGER NOT NULL,
			UNIQUE (workspace_id, repo_owner, repo_name, pr_number)
		)`,
		`CREATE INDEX idx_github_pull_request_workspace ON github_pull_request (workspace_id)`,
		`INSERT INTO github_pull_request (workspace_id, repo_owner, repo_name, pr_number)
		 SELECT ` + key + `, 'owner', 'repo', n FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE skill_file (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			skill_id UUID NOT NULL,
			path TEXT NOT NULL,
			UNIQUE (skill_id, path)
		)`,
		`CREATE INDEX idx_skill_file_skill ON skill_file (skill_id)`,
		`INSERT INTO skill_file (skill_id, path)
		 SELECT ` + key + `, 'file-' || n FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE agent_skill (
			agent_id UUID NOT NULL,
			skill_id UUID NOT NULL,
			PRIMARY KEY (agent_id, skill_id)
		)`,
		`CREATE INDEX idx_agent_skill_agent ON agent_skill (agent_id)`,
		`INSERT INTO agent_skill (agent_id, skill_id)
		 SELECT ` + key + `, md5('s-' || n)::uuid FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE agent_invocation_target (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			agent_id UUID NOT NULL,
			target_type TEXT NOT NULL,
			target_id UUID NOT NULL,
			UNIQUE (agent_id, target_type, target_id)
		)`,
		`CREATE INDEX agent_invocation_target_agent_id_idx ON agent_invocation_target(agent_id)`,
		`INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
		 SELECT ` + key + `, 'member', md5('t-' || n)::uuid FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE agent (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			kind TEXT NOT NULL DEFAULT 'user',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX idx_agent_workspace ON agent(workspace_id)`,
		`CREATE INDEX idx_agent_workspace_id_keyset ON agent (workspace_id, id)`,
		`INSERT INTO agent (workspace_id, created_at)
		 SELECT ` + key + `, now() - make_interval(secs => n) FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE skill (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			name TEXT NOT NULL,
			UNIQUE (workspace_id, name)
		)`,
		`CREATE INDEX idx_skill_workspace ON skill(workspace_id)`,
		`INSERT INTO skill (workspace_id, name)
		 SELECT ` + key + `, 'skill-' || n FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE member (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			user_id UUID NOT NULL,
			UNIQUE (workspace_id, user_id)
		)`,
		`CREATE INDEX idx_member_workspace ON member(workspace_id)`,
		`INSERT INTO member (workspace_id, user_id)
		 SELECT ` + key + `, md5('u-' || n)::uuid FROM generate_series(1, 20000) AS n`,

		`CREATE TABLE squad_member (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			squad_id UUID NOT NULL,
			member_type TEXT NOT NULL,
			member_id UUID NOT NULL,
			UNIQUE (squad_id, member_type, member_id)
		)`,
		`CREATE INDEX idx_squad_member_squad ON squad_member(squad_id)`,
		`INSERT INTO squad_member (squad_id, member_type, member_id)
		 SELECT ` + key + `, 'agent', md5('m-' || n)::uuid FROM generate_series(1, 20000) AS n`,

		`ANALYZE`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture %q: %v", statement, err)
		}
	}

	boundKey := md5Hex("k-7")
	cases := []struct {
		version string
		index   string
		// lookup is a query the dropped index served. Its plan must use one of
		// covering, bound to args and as a generic plan.
		lookup   string
		args     []any
		covering []string
	}{
		{
			version:  "885_drop_redundant_agent_task_queue_issue_id_index",
			index:    "idx_agent_task_queue_issue_id",
			lookup:   `SELECT * FROM agent_task_queue WHERE issue_id = $1 ORDER BY created_at DESC`,
			covering: []string{"idx_agent_task_queue_issue_id_keyset"},
		},
		{
			version:  "886_drop_redundant_issue_project_index",
			index:    "idx_issue_project",
			lookup:   `SELECT id FROM issue WHERE project_id = $1`,
			args:     []any{md5Hex("p-7")},
			covering: []string{"idx_issue_project_status"},
		},
		{
			version:  "887_drop_redundant_issue_workspace_index",
			index:    "idx_issue_workspace",
			lookup:   `SELECT id, title FROM issue WHERE workspace_id = $1`,
			covering: []string{"idx_issue_status", "idx_issue_workspace_id_keyset", "idx_issue_workspace_status_position"},
		},
		{
			version:  "888_drop_redundant_agent_runtime_workspace_index",
			index:    "idx_agent_runtime_workspace",
			lookup:   `SELECT * FROM agent_runtime WHERE workspace_id = $1`,
			covering: []string{"idx_agent_runtime_status", "idx_agent_runtime_workspace_id_keyset"},
		},
		{
			version:  "889_drop_redundant_github_pr_workspace_index",
			index:    "idx_github_pull_request_workspace",
			lookup:   `SELECT * FROM github_pull_request WHERE workspace_id = $1`,
			covering: []string{"github_pull_request_workspace_id_repo_owner_repo_name_pr_nu_key"},
		},
		{
			version:  "890_drop_redundant_skill_file_skill_index",
			index:    "idx_skill_file_skill",
			lookup:   `SELECT * FROM skill_file WHERE skill_id = $1 ORDER BY path`,
			covering: []string{"skill_file_skill_id_path_key"},
		},
		{
			version:  "891_drop_redundant_agent_skill_agent_index",
			index:    "idx_agent_skill_agent",
			lookup:   `SELECT skill_id FROM agent_skill WHERE agent_id = $1`,
			covering: []string{"agent_skill_pkey"},
		},
		{
			version:  "892_drop_redundant_invocation_target_agent_index",
			index:    "agent_invocation_target_agent_id_idx",
			lookup:   `SELECT * FROM agent_invocation_target WHERE agent_id = $1`,
			covering: []string{"agent_invocation_target_agent_id_target_type_target_id_key"},
		},
		{
			version:  "893_drop_redundant_agent_workspace_index",
			index:    "idx_agent_workspace",
			lookup:   `SELECT * FROM agent WHERE workspace_id = $1 AND kind = 'user' ORDER BY created_at ASC`,
			covering: []string{"idx_agent_workspace_id_keyset"},
		},
		{
			version:  "894_drop_redundant_skill_workspace_index",
			index:    "idx_skill_workspace",
			lookup:   `SELECT * FROM skill WHERE workspace_id = $1 ORDER BY name`,
			covering: []string{"skill_workspace_id_name_key"},
		},
		{
			version:  "895_drop_redundant_member_workspace_index",
			index:    "idx_member_workspace",
			lookup:   `SELECT * FROM member WHERE workspace_id = $1`,
			covering: []string{"member_workspace_id_user_id_key"},
		},
		{
			version:  "896_drop_redundant_squad_member_squad_index",
			index:    "idx_squad_member_squad",
			lookup:   `SELECT * FROM squad_member WHERE squad_id = $1`,
			covering: []string{"squad_member_squad_id_member_type_member_id_key"},
		},
	}

	versions := make([]string, len(cases))
	definitions := make(map[string]string, len(cases))
	for i, c := range cases {
		versions[i] = c.version
		definitions[c.index] = indexDefinition(t, ctx, pool, schema, c.index)
	}

	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("drop prefix-redundant indexes: %v", err)
	}
	for _, c := range cases {
		assertIndexExists(t, pool, schema, c.index, false)
		for _, covering := range c.covering {
			assertIndexValidity(t, pool, schema, covering, true)
		}
		args := c.args
		if args == nil {
			args = []any{boundKey}
		}
		assertPlanUsesOneOf(t, c.index+" (bound)", explainBound(t, ctx, pool, c.lookup, args...), c.covering)
		assertPlanUsesOneOf(t, c.index+" (generic)", explainGeneric(t, ctx, pool, c.lookup), c.covering)
	}

	reversed := slices.Clone(versions)
	slices.Reverse(reversed)
	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back prefix-redundant index drops: %v", err)
	}
	for _, c := range cases {
		assertIndexValidity(t, pool, schema, c.index, true)
		if got := indexDefinition(t, ctx, pool, schema, c.index); got != definitions[c.index] {
			t.Fatalf("rollback rebuilt %s as\n%s\nwant\n%s", c.index, got, definitions[c.index])
		}
		assertMigrationVersionRecorded(t, ctx, pool, schema, c.version, false)
	}
}

// md5Hex mirrors the fixture's md5(text)::uuid keys; Postgres parses the hex
// string as a UUID.
func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func indexDefinition(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema, index string) string {
	t.Helper()
	var definition string
	if err := pool.QueryRow(ctx,
		"SELECT pg_get_indexdef($1::regclass)",
		pgx.Identifier{schema, index}.Sanitize(),
	).Scan(&definition); err != nil {
		t.Fatalf("read definition of %s: %v", index, err)
	}
	return definition
}

// explainBound plans the statement over the extended protocol with its
// parameters bound, as the first executions of a prepared statement are.
func explainBound(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) string {
	t.Helper()
	rows, err := pool.Query(ctx, "EXPLAIN (COSTS OFF) "+query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", query, err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("read plan of %q: %v", query, err)
	}
	return strings.Join(lines, "\n")
}

func assertPlanUsesOneOf(t *testing.T, label, plan string, indexes []string) {
	t.Helper()
	for _, index := range indexes {
		if strings.Contains(plan, index) {
			return
		}
	}
	t.Fatalf("%s: plan uses none of %v:\n%s", label, indexes, plan)
}
