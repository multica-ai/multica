package handler

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// workspaceTeardownIndexedTables must be reached through an index. All but
// project_member_chat have none on workspace_id, so teardown needs an owner key
// or a dedicated partial index for them (MUL-11574): a DELETE by workspace_id
// alone reads the whole table.
var workspaceTeardownIndexedTables = []string{
	"activity_log", "comment_reaction", "feedback", "issue_reaction",
	"lark_binding_token", "project_member_chat", "webhook_delivery",
	"workspace_invitation",
}

// TestWorkspaceTeardownReachesLeafTablesThroughIndexes explains every
// statement in workspace_delete.sql as the generic plan a prepared statement
// reuses, with sequential scans priced out. A table that still shows a
// sequential scan there has no index the statement can use, whatever the
// table's size or statistics.
func TestWorkspaceTeardownReachesLeafTablesThroughIndexes(t *testing.T) {
	ctx := context.Background()
	queries := generatedQueries(t, filepath.Join("..", "..", "pkg", "db", "generated", "workspace_delete.sql.go"))
	if len(queries) < 20 {
		t.Fatalf("found %d teardown queries; the generated file layout changed", len(queries))
	}

	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}

	reached := map[string]bool{}
	for name, query := range queries {
		// The simple protocol leaves the $n placeholders unbound, as
		// EXPLAIN (GENERIC_PLAN) expects.
		results, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+query).ReadAll()
		if err != nil {
			t.Fatalf("explain %s: %v", name, err)
		}
		var plan strings.Builder
		for _, row := range results[0].Rows {
			plan.Write(row[0])
			plan.WriteByte('\n')
		}
		for _, table := range workspaceTeardownIndexedTables {
			if !strings.Contains(query, table) {
				continue
			}
			reached[table] = true
			if strings.Contains(plan.String(), "Seq Scan on "+table+" ") ||
				strings.Contains(plan.String(), "Seq Scan on "+table+"\n") {
				t.Errorf("%s reads all of %s:\n%s", name, table, plan.String())
			}
		}
	}
	for _, table := range workspaceTeardownIndexedTables {
		if !reached[table] {
			t.Errorf("no teardown statement touches %s; update workspaceTeardownIndexedTables", table)
		}
	}
}

// generatedQueries returns the SQL of every sqlc query constant in a generated
// file, keyed by query name, with its parameters already numbered.
func generatedQueries(t *testing.T, path string) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	queries := map[string]string{}
	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil || !strings.HasPrefix(value, "-- name: ") {
			return true
		}
		header, body, _ := strings.Cut(value, "\n")
		name, _, _ := strings.Cut(strings.TrimPrefix(header, "-- name: "), " ")
		queries[name] = body
		return true
	})
	return queries
}
