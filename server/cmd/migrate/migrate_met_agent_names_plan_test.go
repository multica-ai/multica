package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The doc run source of ListMetAgentNames before MUL-12540, kept to show that
// the rewrite names the same agents.
const legacyMetAgentDocRuns = `SELECT t.agent_id FROM agent_task_queue t JOIN visible_doc d ON d.id = t.doc_id
    WHERE t.agent_id = ANY(@agent_ids::uuid[])`

// MUL-12540: ListMetAgentNames joined the docs a member can read with the doc
// runs of every workspace. On copies of the real tables with every index the
// migrated schema has, it must look doc runs up by the doc, with the values
// bound and as the generic plan a cached prepared statement reuses.
func TestListMetAgentNamesFindsDocRunsByDoc(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_met_agent_names_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, table := range []string{
		"agent", "issue", "project", "comment", "issue_subscriber", "doc", "doc_version", "doc_comment", "agent_task_queue",
	} {
		if _, err := pool.Exec(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatalf("copy %s: %v", table, err)
		}
	}
	// 50 workspaces of 300 docs and 10 agents, with 100 doc runs and 900 other
	// runs each. Workspace 0 is the one asked about: its agents 1 to 4 are the
	// candidates, and only the runs added below name any of its agents.
	for _, stmt := range []string{
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, owner_id)
		 SELECT md5('agent-' || w || '-' || n)::uuid, md5('workspace-' || w)::uuid, 'agent ' || n, 'local', md5('owner')::uuid
		 FROM generate_series(0, 49) w, generate_series(0, 9) n`,
		`INSERT INTO doc (id, workspace_id, created_by_type, created_by_id, updated_by_type, updated_by_id)
		 SELECT md5('doc-' || w || '-' || n)::uuid, md5('workspace-' || w)::uuid,
		        'member', md5('owner')::uuid, 'member', md5('owner')::uuid
		 FROM generate_series(0, 49) w, generate_series(0, 299) n`,
		`INSERT INTO agent_task_queue (agent_id, doc_id, status, completed_at, context)
		 SELECT md5('agent-' || w || '-' || n % 10)::uuid,
		        CASE WHEN n < 100 THEN md5('doc-' || w || '-' || n)::uuid END,
		        'completed', now(), jsonb_build_object('pad', repeat('x', 400))
		 FROM generate_series(0, 999) n, generate_series(1, 49) w`,
		// Agent 1 ran for a doc everyone reads, agent 2 for the viewer's own
		// private doc, agent 3 for someone else's, agent 4 for another
		// workspace's doc. Agent 5 ran for an open doc but is no candidate.
		`INSERT INTO doc (id, workspace_id, visibility, owner_id, created_by_type, created_by_id, updated_by_type, updated_by_id)
		 SELECT md5('private-' || name)::uuid, md5('workspace-0')::uuid, 'private', md5(name)::uuid,
		        'member', md5(name)::uuid, 'member', md5(name)::uuid
		 FROM unnest(ARRAY['viewer', 'other']) name`,
		`INSERT INTO agent_task_queue (agent_id, doc_id, status, completed_at)
		 SELECT md5('agent-0-' || agent)::uuid, md5(doc)::uuid, 'completed', now()
		 FROM (VALUES (1, 'doc-0-1'), (1, 'doc-0-2'), (2, 'private-viewer'), (3, 'private-other'), (4, 'doc-1-1'), (5, 'doc-0-1')) run (agent, doc)`,
		`ANALYZE agent, issue, project, comment, issue_subscriber, doc, doc_version, doc_comment, agent_task_queue`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("fixture: %v\n%s", err, stmt)
		}
	}

	query := readNamedQuery(t, "agent.sql", "ListMetAgentNames :many")
	params := strings.NewReplacer("@workspace_id", "$1", "sqlc.narg('hidden_project_ids')", "$2",
		"sqlc.narg('viewer_id')", "$3", "@agent_ids", "$4")
	var candidates string
	if err := pool.QueryRow(ctx, `SELECT quote_literal(array_agg(md5('agent-0-' || n)::uuid)::text) FROM generate_series(1, 4) n`).Scan(&candidates); err != nil {
		t.Fatal(err)
	}
	bound := strings.NewReplacer("@workspace_id", "md5('workspace-0')::uuid", "sqlc.narg('hidden_project_ids')", "NULL",
		"sqlc.narg('viewer_id')", "md5('viewer')::uuid", "@agent_ids", candidates)

	// LIKE names the copy of idx_agent_task_queue_doc itself.
	docRuns := regexp.MustCompile(`agent_task_queue_doc_id_created_at_idx.*\n\s+Index Cond: \(doc_id = d\w*\.id\)`)
	for name, plan := range map[string]string{
		"generic": explainGeneric(t, ctx, pool, params.Replace(query)),
		"bound":   explainPlan(t, ctx, pool, bound.Replace(query)),
	} {
		if !docRuns.MatchString(plan) {
			t.Errorf("%s plan does not look doc runs up by doc:\n%s", name, plan)
		}
	}

	const docRunsStart = "SELECT t.agent_id FROM visible_doc d\n"
	start := strings.Index(query, docRunsStart)
	if start < 0 {
		t.Fatalf("no doc run source in:\n%s", query)
	}
	end := start + strings.Index(query[start:], "\n)\nSELECT a.id")
	for name, text := range map[string]string{
		"current": query,
		"legacy":  query[:start] + legacyMetAgentDocRuns + query[end:],
	} {
		rows, err := pool.Query(ctx, "SELECT name FROM ("+strings.TrimSuffix(strings.TrimSpace(bound.Replace(text)), ";")+") q ORDER BY name")
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"agent 1", "agent 2"}; !slices.Equal(got, want) {
			t.Errorf("%s: agents = %v, want %v", name, got, want)
		}
	}
}
