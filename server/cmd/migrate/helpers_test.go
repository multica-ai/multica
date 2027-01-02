package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func assertMigrationIndexShape(
	t *testing.T,
	pool *pgxpool.Pool,
	schema string,
	indexName string,
	wantKeys string,
	wantPredicate string,
) {
	t.Helper()
	var definition string
	var predicate string
	if err := pool.QueryRow(context.Background(), `
		SELECT pg_get_indexdef(indexrelid),
		       COALESCE(pg_get_expr(indpred, indrelid), '')
		FROM pg_index
		WHERE indexrelid = $1::regclass
	`, pgx.Identifier{schema, indexName}.Sanitize()).Scan(&definition, &predicate); err != nil {
		t.Fatalf("read index shape for %s.%s: %v", schema, indexName, err)
	}
	if !strings.Contains(definition, wantKeys) {
		t.Fatalf("index %s.%s definition = %q, want keys %q", schema, indexName, definition, wantKeys)
	}
	normalizedPredicate := strings.NewReplacer("(", "", ")", "", " ", "").Replace(predicate)
	if normalizedPredicate != wantPredicate {
		t.Fatalf("index %s.%s predicate = %q, want %q", schema, indexName, predicate, wantPredicate)
	}
}

func explainAnalyze(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) string {
	t.Helper()
	rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+query)
	if err != nil {
		t.Fatalf("explain query: %v", err)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain row: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read explain rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

func openTestPoolWithSearchPath(t *testing.T, schema string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig(testDatabaseURL())
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatalf("open schema-scoped test pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping schema-scoped test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func realMigrationFiles(t *testing.T, versions []string, direction string) []string {
	t.Helper()
	files := make([]string, 0, len(versions))
	for _, version := range versions {
		path := filepath.Join("..", "..", "migrations", version+"."+direction+".sql")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("stat migration %s: %v", path, err)
		}
		files = append(files, path)
	}
	return files
}

func assertIndexExists(
	t *testing.T,
	pool *pgxpool.Pool,
	schema string,
	indexName string,
	want bool,
) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(context.Background(), `
		SELECT EXISTS (
			SELECT 1
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1
			  AND c.relname = $2
			  AND c.relkind = 'i'
		)
	`, schema, indexName).Scan(&exists); err != nil {
		t.Fatalf("read existence for %s.%s: %v", schema, indexName, err)
	}
	if exists != want {
		t.Fatalf("index %s.%s existence = %v, want %v", schema, indexName, exists, want)
	}
}

func assertPlanUsesIndex(t *testing.T, pool *pgxpool.Pool, query, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := pool.Query(ctx, "EXPLAIN (COSTS OFF) "+query)
	if err != nil {
		t.Fatalf("explain query: %v", err)
	}
	defer rows.Close()
	var planLines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain row: %v", err)
		}
		planLines = append(planLines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read explain rows: %v", err)
	}
	plan := strings.Join(planLines, "\n")
	if !strings.Contains(plan, want) {
		t.Fatalf("query plan does not use %q:\n%s", want, plan)
	}
}
