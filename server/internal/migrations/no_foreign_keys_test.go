package migrations

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// foreignKeysQuery describes each foreign key in the public schema as
// "child(columns) -> parent". Scratch schemas other tests create are not part
// of the migrated database and are left out.
const foreignKeysQuery = `
SELECT format('%s(%s) -> %s',
       child.relname,
       (SELECT string_agg(a.attname, ', ' ORDER BY k.ord)
          FROM unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord)
          JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum),
       parent.relname)
FROM pg_constraint c
JOIN pg_class child ON child.oid = c.conrelid
JOIN pg_class parent ON parent.oid = c.confrelid
WHERE c.contype = 'f'
  AND c.connamespace = 'public'::regnamespace
ORDER BY 1
`

// TestDatabaseHasNoForeignKeys checks that a fully migrated database has no
// foreign key. The application owns every relationship: the delete paths clean
// up the rows that name a deleted parent, and the writers lock the parent they
// name (MUL-11569). The last legacy keys were dropped by migrations 993-1026
// (MUL-11577); TestMigrationsNoForeignKeysOrCascades keeps new migrations from
// adding one.
func TestDatabaseHasNoForeignKeys(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, foreignKeysQuery)
	if err != nil {
		t.Fatalf("list foreign keys: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan foreign key: %v", err)
		}
		t.Errorf("the database has foreign key %s; enforce the relationship and its cleanup in application code instead", key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list foreign keys: %v", err)
	}
}
