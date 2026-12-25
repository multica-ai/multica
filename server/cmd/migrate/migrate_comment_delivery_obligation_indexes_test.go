package main

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// MUL-11518: issue and agent cancellation and workspace deletion clear pending
// comment inputs, and the sweeper claims due inputs every five seconds. The
// queue only had its (comment_id, agent_id) and due-order indexes, so the
// three deletes scanned every workspace's queue, and the claim's generic plan,
// costing LIMIT @batch_size as a tenth of the queue, hash-joined the update
// target over the whole table. Migrations 856 and 857 add the cleanup indexes
// and the claim caps its locking scan with a constant LIMIT. The test runs the
// real query text, bound and as the generic plan a cached prepared statement
// reuses, and checks that each statement still touches only its own rows.
func TestCommentDeliveryObligationIndexesMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_comment_delivery_obligation_")
	pool := openTestPoolWithSearchPath(t, schema)

	options := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"848_comment_delivery_obligation",
			"849_comment_delivery_obligation_unique_idx",
			"850_comment_delivery_obligation_due_idx",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("create comment delivery obligation table: %v", err)
	}

	// 1,000 workspaces with 5 issues and 2 agents each, and 40,000 pending
	// inputs spread over them. One in four is due; the rest are planned and
	// wait for a later retry, as a backlog in other workspaces would.
	for _, statement := range []string{
		`CREATE TABLE issue (id UUID PRIMARY KEY, workspace_id UUID NOT NULL)`,
		`CREATE TABLE agent (id UUID PRIMARY KEY, workspace_id UUID NOT NULL)`,
		`INSERT INTO issue SELECT md5('issue-' || i)::uuid, md5('ws-' || i % 1000)::uuid FROM generate_series(0, 4999) i`,
		`INSERT INTO agent SELECT md5('agent-' || a)::uuid, md5('ws-' || a % 1000)::uuid FROM generate_series(0, 1999) a`,
		`INSERT INTO comment_delivery_obligation (
			workspace_id, issue_id, comment_id, agent_id, comment_revision, comment_content,
			input_updated_at, actor_type, next_attempt_at
		)
		SELECT md5('ws-' || n % 1000)::uuid, md5('issue-' || n % 5000)::uuid,
		       md5('comment-' || n)::uuid, md5('agent-' || n % 2000)::uuid,
		       1, 'input ' || n, now(), 'member',
		       CASE WHEN n % 4 = 0 THEN now() - interval '1 minute' ELSE now() + interval '1 hour' END
		FROM generate_series(1, 40000) n`,
		// The oldest due input, so a one-row claim has a known answer.
		`UPDATE comment_delivery_obligation SET next_attempt_at = '-infinity' WHERE comment_id = md5('comment-8')::uuid`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	versions := []string{
		"856_comment_delivery_obligation_workspace_issue_idx",
		"857_comment_delivery_obligation_agent_idx",
	}
	const (
		workspaceIssueIndex = "idx_comment_delivery_obligation_workspace_issue"
		agentIndex          = "idx_comment_delivery_obligation_agent"
	)
	options.Files = realMigrationFiles(t, versions, "up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply comment delivery obligation index migrations: %v", err)
	}
	assertIndexValidity(t, pool, schema, workspaceIssueIndex, true)
	assertIndexValidity(t, pool, schema, agentIndex, true)
	assertMigrationIndexShape(t, pool, schema, workspaceIssueIndex, "USING btree (workspace_id, issue_id)", "")
	assertMigrationIndexShape(t, pool, schema, agentIndex, "USING btree (agent_id, comment_id)", "")
	if _, err := pool.Exec(ctx, `ANALYZE issue, agent, comment_delivery_obligation`); err != nil {
		t.Fatal(err)
	}

	issueDelete := readNamedQuery(t, "comment_delivery_obligation.sql", "DeleteCommentDeliveryObligationsForIssue :exec")
	agentDelete := readNamedQuery(t, "comment_delivery_obligation.sql", "DeleteCommentDeliveryObligationsForAgent :exec")
	claim := readNamedQuery(t, "comment_delivery_obligation.sql", "ClaimCommentDeliveryObligations :many")
	// DeleteWorkspaceLeafData clears the queue in one CTE of a statement that
	// spans the whole schema; explain that CTE on its own.
	const workspaceDelete = `DELETE FROM comment_delivery_obligation WHERE workspace_id = $1`
	leafData, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "workspace_delete.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(leafData), workspaceDelete) {
		t.Fatalf("workspace_delete.sql no longer clears the queue with %q", workspaceDelete)
	}

	var issueID, agentID, workspaceID string
	if err := pool.QueryRow(ctx, `SELECT md5('issue-7')::uuid::text, md5('agent-11')::uuid::text, md5('ws-13')::uuid::text`).
		Scan(&issueID, &agentID, &workspaceID); err != nil {
		t.Fatal(err)
	}

	assertDeletePlan := func(name, plan, index string) {
		t.Helper()
		if !strings.Contains(plan, index) || strings.Contains(plan, "Seq Scan on comment_delivery_obligation") {
			t.Errorf("%s must find its rows through %s:\n%s", name, index, plan)
		}
	}
	bindIssue := strings.ReplaceAll(issueDelete, "@issue_id", "'"+issueID+"'::uuid")
	bindAgent := strings.ReplaceAll(agentDelete, "@agent_id", "'"+agentID+"'::uuid")
	bindWorkspace := strings.ReplaceAll(workspaceDelete, "$1", "'"+workspaceID+"'::uuid")
	assertDeletePlan("issue delete", explainPlan(t, ctx, pool, bindIssue), workspaceIssueIndex)
	assertDeletePlan("generic issue delete", explainGeneric(t, ctx, pool, strings.ReplaceAll(issueDelete, "@issue_id", "$1")), workspaceIssueIndex)
	assertDeletePlan("agent delete", explainPlan(t, ctx, pool, bindAgent), agentIndex)
	assertDeletePlan("generic agent delete", explainGeneric(t, ctx, pool, strings.ReplaceAll(agentDelete, "@agent_id", "$1")), agentIndex)
	assertDeletePlan("workspace delete", explainPlan(t, ctx, pool, bindWorkspace), workspaceIssueIndex)
	assertDeletePlan("generic workspace delete", explainGeneric(t, ctx, pool, workspaceDelete), workspaceIssueIndex)

	// Each claimed row must be found by its full key, never by joining the
	// claimed batch against every workspace's queue.
	assertClaimPlan := func(name, plan string) {
		t.Helper()
		lines := strings.Split(plan, "\n")
		probed := false
		for i, line := range lines {
			if strings.Contains(line, "Seq Scan on comment_delivery_obligation") {
				t.Errorf("%s scans the queue:\n%s", name, plan)
				return
			}
			if strings.HasSuffix(line, "on comment_delivery_obligation o") && i+1 < len(lines) {
				cond := lines[i+1]
				probed = strings.Contains(line, "Index Scan") && strings.Contains(cond, "Index Cond:") &&
					strings.Contains(cond, "comment_id = due.comment_id") && strings.Contains(cond, "agent_id = due.agent_id")
			}
		}
		if !probed {
			t.Errorf("%s must probe each claimed row by (comment_id, agent_id):\n%s", name, plan)
		}
	}
	assertClaimPlan("claim of 50", explainPlan(t, ctx, pool, strings.ReplaceAll(claim, "@batch_size", "50")))
	assertClaimPlan("claim of 1", explainPlan(t, ctx, pool, strings.ReplaceAll(claim, "@batch_size", "1")))
	assertClaimPlan("generic claim", explainGeneric(t, ctx, pool, strings.ReplaceAll(claim, "@batch_size", "$1")))
	if t.Failed() {
		t.FailNow()
	}

	// A one-row claim takes the oldest due input and locks only that row:
	// the inner cap must not lock the other 49 while the outer LIMIT drops them.
	const lockableDue = `SELECT count(*) FROM (
		SELECT 1 FROM comment_delivery_obligation
		WHERE next_attempt_at <= now() AND lease_until <= now()
		FOR UPDATE SKIP LOCKED
	) s`
	var due int
	if err := pool.QueryRow(ctx, lockableDue).Scan(&due); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var claimedComment, oldestComment string
	var claimedRows int
	rows, err := tx.Query(ctx, `WITH claimed AS (`+strings.ReplaceAll(claim, "@batch_size", "$1")+`)
		SELECT comment_id::text FROM claimed`, 1)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		claimedRows++
		if err := rows.Scan(&claimedComment); err != nil {
			t.Fatal(err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT md5('comment-8')::uuid::text`).Scan(&oldestComment); err != nil {
		t.Fatal(err)
	}
	if claimedRows != 1 || claimedComment != oldestComment {
		t.Fatalf("one-row claim returned %d rows (%s), want the oldest input %s", claimedRows, claimedComment, oldestComment)
	}
	var stillLockable int
	if err := pool.QueryRow(ctx, lockableDue).Scan(&stillLockable); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if stillLockable != due-1 {
		t.Fatalf("a one-row claim left %d of %d due inputs lockable, want %d", stillLockable, due, due-1)
	}

	// A full claim leases 50 due inputs and nothing else.
	tag, err := pool.Exec(ctx, strings.ReplaceAll(claim, "@batch_size", "$1"), 50)
	if err != nil {
		t.Fatal(err)
	}
	var leased int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM comment_delivery_obligation WHERE lease_until > now()`).Scan(&leased); err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 50 || leased != 50 {
		t.Fatalf("claim of 50 updated %d rows and left %d leased, want 50", tag.RowsAffected(), leased)
	}

	// Each delete clears its own inputs and leaves every other one alone.
	for _, c := range []struct {
		name, query, id, predicate string
	}{
		{"issue", strings.ReplaceAll(issueDelete, "@issue_id", "$1"), issueID, "issue_id = $1"},
		{"agent", strings.ReplaceAll(agentDelete, "@agent_id", "$1"), agentID, "agent_id = $1"},
		{"workspace", workspaceDelete, workspaceID, "workspace_id = $1"},
	} {
		var own, total int
		count := func() {
			t.Helper()
			if err := pool.QueryRow(ctx,
				`SELECT count(*) FILTER (WHERE `+c.predicate+`), count(*) FROM comment_delivery_obligation`, c.id,
			).Scan(&own, &total); err != nil {
				t.Fatal(err)
			}
		}
		count()
		ownBefore, totalBefore := own, total
		if ownBefore == 0 {
			t.Fatalf("fixture has no inputs for the deleted %s", c.name)
		}
		if _, err := pool.Exec(ctx, c.query, c.id); err != nil {
			t.Fatalf("delete %s inputs: %v", c.name, err)
		}
		count()
		if own != 0 || total != totalBefore-ownBefore {
			t.Fatalf("%s delete left %d own of %d inputs, want 0 of %d", c.name, own, total, totalBefore-ownBefore)
		}
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back comment delivery obligation index migrations: %v", err)
	}
	for i, index := range []string{workspaceIssueIndex, agentIndex} {
		assertIndexExists(t, pool, schema, index, false)
		assertMigrationVersionRecorded(t, ctx, pool, schema, versions[i], false)
	}
	assertIndexValidity(t, pool, schema, "uq_comment_delivery_obligation_target", true)
	assertIndexValidity(t, pool, schema, "idx_comment_delivery_obligation_due", true)

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply comment delivery obligation index migrations: %v", err)
	}
	assertIndexValidity(t, pool, schema, workspaceIssueIndex, true)
	assertIndexValidity(t, pool, schema, agentIndex, true)
}
