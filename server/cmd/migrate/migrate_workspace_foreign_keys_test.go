package main

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// workspaceForeignKeyTables are the tables whose workspace_id kept a legacy
// foreign key to workspace (MUL-11574). Only feedback's set NULL; the rest
// cascaded.
var workspaceForeignKeyTables = []string{
	"activity_log", "agent", "agent_runtime", "attachment", "autopilot",
	"chat_session", "comment", "comment_reaction", "daemon_token", "feedback",
	"github_installation", "github_pull_request", "inbox_item", "issue",
	"issue_label", "issue_reaction", "lark_binding_token", "lark_installation",
	"member", "notification_preference", "pinned_item", "project",
	"project_resource", "skill", "squad", "task_token", "webhook_delivery",
	"workspace_invitation",
}

// workspaceForeignKeyVersion finds the one migration that drops table's key.
// Looking it up by name keeps the test valid when the migrations are
// renumbered before merging.
func workspaceForeignKeyVersion(t *testing.T, table string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*_drop_"+table+"_workspace_foreign_key.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("migrations dropping %s's workspace key = %v, want exactly one", table, matches)
	}
	return strings.TrimSuffix(filepath.Base(matches[0]), ".up.sql")
}

// TestWorkspaceForeignKeysMigrations runs the 28 drops against the 001-era
// shape of the keys, next to a key they must leave alone. Each migration
// drops exactly its own table's key, so each holds workspace's ACCESS
// EXCLUSIVE lock for one catalog update; down leaves the keys dropped, and up
// again finds nothing left to drop.
func TestWorkspaceForeignKeysMigrations(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_workspace_fk_")
	pool := openTestPoolWithSearchPath(t, schema)
	stmts := []string{
		`CREATE TABLE workspace (id uuid PRIMARY KEY)`,
		`CREATE TABLE other (id uuid PRIMARY KEY)`,
	}
	for _, table := range workspaceForeignKeyTables {
		action := "CASCADE"
		if table == "feedback" {
			action = "SET NULL"
		}
		stmts = append(stmts, fmt.Sprintf(`CREATE TABLE %s (
			id uuid PRIMARY KEY,
			workspace_id uuid REFERENCES workspace(id) ON DELETE %s,
			other_id uuid REFERENCES other(id) ON DELETE CASCADE
		)`, table, action))
	}
	for _, stmt := range stmts {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	versions := make([]string, 0, len(workspaceForeignKeyTables))
	tableOf := map[string]string{}
	for _, table := range workspaceForeignKeyTables {
		version := workspaceForeignKeyVersion(t, table)
		versions = append(versions, version)
		tableOf[version] = table
	}
	slices.SortFunc(versions, func(a, b string) int {
		return migrationNumber(t, a) - migrationNumber(t, b)
	})

	remaining := map[string]bool{}
	for _, table := range workspaceForeignKeyTables {
		remaining[table] = true
	}
	want := func() []string {
		var names []string
		for _, table := range workspaceForeignKeyTables {
			names = append(names, table+"_other_id_fkey")
			if remaining[table] {
				names = append(names, table+"_workspace_id_fkey")
			}
		}
		slices.Sort(names)
		return names
	}

	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string, versions []string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("migrate %s %v: %v", direction, versions, err)
		}
	}
	for _, version := range versions {
		migrate("up", []string{version})
		delete(remaining, tableOf[version])
		if got := scratchForeignKeys(t, ctx, pool, schema); !slices.Equal(got, want()) {
			t.Fatalf("after %s: foreign keys = %v, want %v", version, got, want())
		}
	}

	reversed := slices.Clone(versions)
	slices.Reverse(reversed)
	migrate("down", reversed)
	if got := scratchForeignKeys(t, ctx, pool, schema); !slices.Equal(got, want()) {
		t.Fatalf("after down: foreign keys = %v, want %v", got, want())
	}
	migrate("up", versions)
	if got := scratchForeignKeys(t, ctx, pool, schema); !slices.Equal(got, want()) {
		t.Fatalf("after up again: foreign keys = %v, want %v", got, want())
	}
}

func migrationNumber(t *testing.T, version string) int {
	t.Helper()
	prefix, _, _ := strings.Cut(version, "_")
	n, err := strconv.Atoi(prefix)
	if err != nil {
		t.Fatalf("migration %s: %v", version, err)
	}
	return n
}
