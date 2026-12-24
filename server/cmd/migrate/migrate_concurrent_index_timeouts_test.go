package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestIsConcurrentIndexMigration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		sql  string
		want bool
	}{
		{
			name: "create index concurrently",
			sql:  "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_foo ON bar (workspace_id);",
			want: true,
		},
		{
			name: "create unique index concurrently multiline",
			sql:  "-- leading note\ncreate\n  unique\n  index\n  concurrently if not exists idx_foo\n  on bar (workspace_id, name) where status = 'open';",
			want: true,
		},
		{
			name: "drop index concurrently",
			sql:  "DROP INDEX CONCURRENTLY IF EXISTS public.idx_foo;",
			want: true,
		},
		{
			name: "quoted identifiers in concurrent DDL",
			sql:  `CREATE INDEX CONCURRENTLY "idx_foo" ON "public"."bar" ("id");`,
			want: true,
		},
		{
			name: "nested block comment before concurrent DDL",
			sql:  "/* outer /* inner */ note */\nDROP INDEX CONCURRENTLY IF EXISTS idx_foo;",
			want: true,
		},
		{
			name: "non-concurrent create index",
			sql:  "CREATE INDEX IF NOT EXISTS idx_foo ON bar (workspace_id);",
			want: false,
		},
		{
			name: "transactional alter table with SET LOCAL lock_timeout",
			sql:  "BEGIN;\nSET LOCAL lock_timeout = '3s';\nALTER TABLE bar ADD COLUMN note TEXT;\nCOMMIT;",
			want: false,
		},
		{
			name: "mentioned only in line comment",
			sql:  "-- Build with CREATE INDEX CONCURRENTLY in the next migration\nALTER TABLE bar ADD COLUMN note TEXT;",
			want: false,
		},
		{
			name: "mentioned only in nested block comment",
			sql:  "/* DROP INDEX CONCURRENTLY /* CREATE INDEX CONCURRENTLY */ */\nALTER TABLE bar ADD COLUMN note TEXT;",
			want: false,
		},
		{
			name: "mentioned only in single-quoted string",
			sql:  "INSERT INTO note (body) VALUES ('CREATE INDEX CONCURRENTLY idx_foo ON bar (a)');",
			want: false,
		},
		{
			name: "mentioned only in escape string",
			sql:  `INSERT INTO note (body) VALUES (E'escaped \' quote CREATE INDEX CONCURRENTLY idx_foo ON bar (a)');`,
			want: false,
		},
		{
			name: "mentioned only in dollar-quoted block",
			sql:  "DO $body$ BEGIN RAISE NOTICE 'DROP INDEX CONCURRENTLY idx_foo'; END $body$;",
			want: false,
		},
		{
			name: "quoted identifier named CONCURRENTLY",
			sql:  `CREATE INDEX "CONCURRENTLY" ON bar (workspace_id);`,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isConcurrentIndexMigration(tt.sql); got != tt.want {
				t.Fatalf("isConcurrentIndexMigration(%q) = %v, want %v", tt.sql, got, tt.want)
			}
		})
	}
}

func TestIsConcurrentIndexMigrationMatchesMigrationCorpus(t *testing.T) {
	t.Parallel()

	migrationsDir := filepath.Join("..", "..", "migrations")
	for version := range concurrentIndexCleanups {
		path := filepath.Join(migrationsDir, version+".up.sql")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if !isConcurrentIndexMigration(string(raw)) {
			t.Errorf("%s.up.sql is registered in concurrentIndexCleanups but isConcurrentIndexMigration returned false", version)
		}
	}
	for version := range concurrentDownIndexCleanups {
		path := filepath.Join(migrationsDir, version+".down.sql")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if !isConcurrentIndexMigration(string(raw)) {
			t.Errorf("%s.down.sql is registered in concurrentDownIndexCleanups but isConcurrentIndexMigration returned false", version)
		}
	}

	// Migrations that only mention CONCURRENTLY in prose comments must keep
	// normal session timeout enforcement.
	for _, proseOnly := range []string{
		"073_task_usage_daily_rollup.up.sql",
		"102_task_usage_hourly_pipeline.up.sql",
		"137_search_index_pg_trgm_extension.up.sql",
	} {
		path := filepath.Join(migrationsDir, proseOnly)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if isConcurrentIndexMigration(string(raw)) {
			t.Errorf("%s only mentions CONCURRENTLY in comments, want isConcurrentIndexMigration = false", proseOnly)
		}
	}
}

func openTimeoutTestPool(t *testing.T, schema string, maxConns int32, lockTimeout, statementTimeout string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(testDatabaseURL())
	if err != nil {
		t.Skipf("parse test database URL: %v", err)
	}
	cfg.MaxConns = maxConns
	if schema != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
	}
	if lockTimeout != "" {
		cfg.ConnConfig.RuntimeParams["lock_timeout"] = lockTimeout
	}
	if statementTimeout != "" {
		cfg.ConnConfig.RuntimeParams["statement_timeout"] = statementTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Skipf("open timeout test pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("database not reachable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func createTimeoutTestSchema(t *testing.T, ctx context.Context, adminPool *pgxpool.Pool, prefix string) string {
	t.Helper()
	schema := fmt.Sprintf("%s_%d_%d", prefix, time.Now().UnixNano(), rand.Uint32())
	schemaIdent := pgx.Identifier{schema}.Sanitize()
	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+schemaIdent); err != nil {
		t.Fatalf("create schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminPool.Exec(cleanupCtx, "DROP SCHEMA IF EXISTS "+schemaIdent+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	return schema
}

func assertPoolConnTimeouts(t *testing.T, ctx context.Context, conn *pgxpool.Conn, wantLock, wantStmt string) {
	t.Helper()
	var gotLock, gotStmt string
	if err := conn.QueryRow(ctx, "SHOW lock_timeout").Scan(&gotLock); err != nil {
		t.Fatalf("SHOW lock_timeout: %v", err)
	}
	if err := conn.QueryRow(ctx, "SHOW statement_timeout").Scan(&gotStmt); err != nil {
		t.Fatalf("SHOW statement_timeout: %v", err)
	}
	if gotLock != wantLock || gotStmt != wantStmt {
		t.Fatalf("session timeouts = (lock=%q, statement=%q), want (lock=%q, statement=%q)",
			gotLock, gotStmt, wantLock, wantStmt)
	}
}

func waitForWaitingBackend(t *testing.T, ctx context.Context, adminPool *pgxpool.Pool, queryNeedle string) int32 {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var pid int32
		err := adminPool.QueryRow(ctx, `
			SELECT pid
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND pid <> pg_backend_pid()
			  AND state = 'active'
			  AND wait_event IS NOT NULL
			  AND strpos(query, $1) > 0
			LIMIT 1
		`, queryNeedle).Scan(&pid)
		if err == nil {
			return pid
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("inspect pg_stat_activity for %q: %v", queryNeedle, err)
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for backend executing %q to enter wait state", queryNeedle)
	return 0
}

func TestRunMigrationsConcurrentIndexGuardWithTightTimeouts(t *testing.T) {
	t.Parallel()
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	schema := createTimeoutTestSchema(t, ctx, adminPool, "migrate_conc_timeout")
	const (
		lockTimeout = "150ms"
		stmtTimeout = "150ms"
	)
	// MaxConns=1 proves runMigrations executes CONCURRENTLY migrations on its
	// existing pinned advisory-lock connection without deadlocking on a second
	// pool.Acquire, and guarantees subsequent acquires observe the exact same
	// backend session.
	pool := openTimeoutTestPool(t, schema, 1, lockTimeout, stmtTimeout)

	tableName := pgx.Identifier{schema, "items"}.Sanitize()
	indexName := "idx_items_owner_" + fmt.Sprintf("%d", rand.Uint32())
	if _, err := adminPool.Exec(ctx, "CREATE TABLE "+tableName+` (
		id BIGSERIAL PRIMARY KEY,
		owner_id BIGINT NOT NULL
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	dir := t.TempDir()
	const version = "001_items_owner_idx"
	upPath := filepath.Join(dir, version+".up.sql")
	downPath := filepath.Join(dir, version+".down.sql")
	upSQL := "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + pgx.Identifier{indexName}.Sanitize() + " ON " + tableName + " (owner_id);\n"
	downSQL := "DROP INDEX CONCURRENTLY IF EXISTS " + pgx.Identifier{schema, indexName}.Sanitize() + ";\n"
	if err := os.WriteFile(upPath, []byte(upSQL), 0o600); err != nil {
		t.Fatalf("write up migration: %v", err)
	}
	if err := os.WriteFile(downPath, []byte(downSQL), 0o600); err != nil {
		t.Fatalf("write down migration: %v", err)
	}

	lockKey := int64(rand.Uint64()&0x7fffffffffffffff) | 1

	// 1. Up migration: hold an open write transaction past the 150ms timeouts so
	// CREATE INDEX CONCURRENTLY must wait in WaitForLockers longer than both
	// configured timeouts.
	blocker, err := adminPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire blocker: %v", err)
	}
	blockerTx, err := blocker.Begin(ctx)
	if err != nil {
		blocker.Release()
		t.Fatalf("begin blocker tx: %v", err)
	}
	if _, err := blockerTx.Exec(ctx, "INSERT INTO "+tableName+" (owner_id) VALUES (1)"); err != nil {
		_ = blockerTx.Rollback(ctx)
		blocker.Release()
		t.Fatalf("blocker insert: %v", err)
	}

	upErrCh := make(chan error, 1)
	go func() {
		upErrCh <- runMigrations(ctx, pool, runOptions{
			Direction:             "up",
			Files:                 []string{upPath},
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       lockKey,
		})
	}()

	waitForWaitingBackend(t, ctx, adminPool, indexName)
	time.Sleep(250 * time.Millisecond)
	select {
	case err := <-upErrCh:
		_ = blockerTx.Rollback(ctx)
		blocker.Release()
		t.Fatalf("CREATE INDEX CONCURRENTLY returned early while blocked (likely hit tight timeout): %v", err)
	default:
	}

	if err := blockerTx.Rollback(ctx); err != nil {
		blocker.Release()
		t.Fatalf("rollback blocker tx: %v", err)
	}
	blocker.Release()

	if err := <-upErrCh; err != nil {
		t.Fatalf("runMigrations(up) with tight timeouts failed: %v", err)
	}
	assertIndexReadyAndValid(t, adminPool, schema, indexName, true)

	// Verify the pooled connection had both timeouts restored after the up run.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn after up: %v", err)
	}
	assertPoolConnTimeouts(t, ctx, conn, lockTimeout, stmtTimeout)
	conn.Release()

	// 2. Non-CONCURRENTLY migration immediately afterward must still enforce
	// configured timeouts (not leak '0' from the concurrent migration).
	normalPath := filepath.Join(dir, "002_normal_sleep.up.sql")
	if err := os.WriteFile(normalPath, []byte("SELECT pg_sleep(0.4);\n"), 0o600); err != nil {
		t.Fatalf("write normal migration: %v", err)
	}
	normalErr := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 []string{upPath, normalPath},
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       lockKey,
	})
	var pgErr *pgconn.PgError
	if !errors.As(normalErr, &pgErr) || pgErr.Code != "57014" {
		t.Fatalf("normal migration error = %v, want PostgreSQL 57014 statement_timeout", normalErr)
	}

	// 3. Down migration: DROP INDEX CONCURRENTLY must also wait past tight
	// timeouts and restore them afterward.
	downBlocker, err := adminPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire down blocker: %v", err)
	}
	downTx, err := downBlocker.Begin(ctx)
	if err != nil {
		downBlocker.Release()
		t.Fatalf("begin down blocker tx: %v", err)
	}
	if _, err := downTx.Exec(ctx, "SELECT count(*) FROM "+tableName); err != nil {
		_ = downTx.Rollback(ctx)
		downBlocker.Release()
		t.Fatalf("down blocker select: %v", err)
	}

	downErrCh := make(chan error, 1)
	go func() {
		downErrCh <- runMigrations(ctx, pool, runOptions{
			Direction:             "down",
			Files:                 []string{downPath},
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       lockKey,
		})
	}()

	waitForWaitingBackend(t, ctx, adminPool, "DROP INDEX CONCURRENTLY")
	time.Sleep(250 * time.Millisecond)
	select {
	case err := <-downErrCh:
		_ = downTx.Rollback(ctx)
		downBlocker.Release()
		t.Fatalf("DROP INDEX CONCURRENTLY returned early while blocked: %v", err)
	default:
	}

	if err := downTx.Rollback(ctx); err != nil {
		downBlocker.Release()
		t.Fatalf("rollback down blocker: %v", err)
	}
	downBlocker.Release()

	if err := <-downErrCh; err != nil {
		t.Fatalf("runMigrations(down) with tight timeouts failed: %v", err)
	}

	var indexExists bool
	if err := adminPool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2
		)
	`, schema, indexName).Scan(&indexExists); err != nil {
		t.Fatalf("check dropped index: %v", err)
	}
	if indexExists {
		t.Fatalf("index %s.%s still exists after concurrent down migration", schema, indexName)
	}

	conn, err = pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn after down: %v", err)
	}
	assertPoolConnTimeouts(t, ctx, conn, lockTimeout, stmtTimeout)
	conn.Release()
}

func TestCleanupInvalidConcurrentIndexHookGuardWithTightTimeouts(t *testing.T) {
	t.Parallel()
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	schema := createTimeoutTestSchema(t, ctx, adminPool, "migrate_cleanup_timeout")
	const (
		lockTimeout = "150ms"
		stmtTimeout = "150ms"
	)
	// MaxConns=2: one connection for runMigrations' advisory lock and one for
	// the pre-migration hook's pinned DROP INDEX CONCURRENTLY execution.
	pool := openTimeoutTestPool(t, schema, 2, lockTimeout, stmtTimeout)

	tableName := pgx.Identifier{schema, "tokens"}.Sanitize()
	indexName := "uq_tokens_code_" + fmt.Sprintf("%d", rand.Uint32())
	indexRegclass := pgx.Identifier{schema, indexName}.Sanitize()
	if _, err := adminPool.Exec(ctx, "CREATE TABLE "+tableName+` (
		id BIGSERIAL PRIMARY KEY,
		code TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "INSERT INTO "+tableName+" (code) VALUES ('dup'), ('dup')"); err != nil {
		t.Fatalf("seed duplicates: %v", err)
	}

	createSQL := "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS " + pgx.Identifier{indexName}.Sanitize() + " ON " + tableName + " (code)"
	if _, err := adminPool.Exec(ctx, createSQL); err == nil {
		t.Fatal("expected initial unique index build to fail on duplicates")
	}
	assertIndexReadyAndValid(t, adminPool, schema, indexName, false)

	if _, err := adminPool.Exec(ctx, "DELETE FROM "+tableName+" WHERE id = (SELECT max(id) FROM "+tableName+")"); err != nil {
		t.Fatalf("delete duplicate: %v", err)
	}

	// Hold an open snapshot on the table while cleanupInvalidConcurrentIndexHook
	// runs DROP INDEX CONCURRENTLY under tight 150ms timeouts.
	blocker, err := adminPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire blocker: %v", err)
	}
	blockerTx, err := blocker.Begin(ctx)
	if err != nil {
		blocker.Release()
		t.Fatalf("begin blocker tx: %v", err)
	}
	if _, err := blockerTx.Exec(ctx, "SELECT count(*) FROM "+tableName); err != nil {
		_ = blockerTx.Rollback(ctx)
		blocker.Release()
		t.Fatalf("blocker select: %v", err)
	}

	const version = "001_tokens_code_uq"
	upPath := filepath.Join(t.TempDir(), version+".up.sql")
	if err := os.WriteFile(upPath, []byte(createSQL+";\n"), 0o600); err != nil {
		_ = blockerTx.Rollback(ctx)
		blocker.Release()
		t.Fatalf("write migration: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- runMigrations(ctx, pool, runOptions{
			Direction:             "up",
			Files:                 []string{upPath},
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
			Hooks: map[string]preMigrationHook{
				version: cleanupInvalidConcurrentIndexHook(indexRegclass),
			},
		})
	}()

	waitForWaitingBackend(t, ctx, adminPool, "DROP INDEX CONCURRENTLY IF EXISTS "+indexRegclass)
	time.Sleep(250 * time.Millisecond)
	select {
	case err := <-errCh:
		_ = blockerTx.Rollback(ctx)
		blocker.Release()
		t.Fatalf("invalid-index cleanup hook returned early while blocked: %v", err)
	default:
	}

	if err := blockerTx.Rollback(ctx); err != nil {
		blocker.Release()
		t.Fatalf("rollback blocker: %v", err)
	}
	blocker.Release()

	if err := <-errCh; err != nil {
		t.Fatalf("runMigrations with invalid-index cleanup under tight timeouts failed: %v", err)
	}
	assertIndexReadyAndValid(t, adminPool, schema, indexName, true)

	// Acquire both pool connections simultaneously to verify neither retained '0'.
	c1, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire c1: %v", err)
	}
	defer c1.Release()
	c2, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire c2: %v", err)
	}
	defer c2.Release()
	assertPoolConnTimeouts(t, ctx, c1, lockTimeout, stmtTimeout)
	assertPoolConnTimeouts(t, ctx, c2, lockTimeout, stmtTimeout)
}

func TestWithUnboundedConcurrentIndexTimeoutsRestoresPriorSessionValues(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool := openTimeoutTestPool(t, "", 1, "200ms", "300ms")
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer conn.Release()

	// Set non-default session values to verify exact restoration rather than RESET.
	if _, err := conn.Exec(ctx, "SET lock_timeout = '450ms'"); err != nil {
		t.Fatalf("set lock_timeout: %v", err)
	}
	if _, err := conn.Exec(ctx, "SET statement_timeout = '550ms'"); err != nil {
		t.Fatalf("set statement_timeout: %v", err)
	}

	// Success path.
	hijacked, err := withUnboundedConcurrentIndexTimeouts(ctx, conn, func(ctx context.Context, c *pgxpool.Conn) error {
		assertPoolConnTimeouts(t, ctx, c, "0", "0")
		return nil
	})
	if err != nil || hijacked {
		t.Fatalf("success path = (hijacked=%v, err=%v), want (false, nil)", hijacked, err)
	}
	assertPoolConnTimeouts(t, ctx, conn, "450ms", "550ms")

	// Callback error path must still restore prior timeouts cleanly.
	sentinel := errors.New("ddl failed")
	hijacked, err = withUnboundedConcurrentIndexTimeouts(ctx, conn, func(ctx context.Context, c *pgxpool.Conn) error {
		assertPoolConnTimeouts(t, ctx, c, "0", "0")
		return sentinel
	})
	if hijacked || !errors.Is(err, sentinel) {
		t.Fatalf("error path = (hijacked=%v, err=%v), want (false, %v)", hijacked, err, sentinel)
	}
	assertPoolConnTimeouts(t, ctx, conn, "450ms", "550ms")
}

func TestWithUnboundedConcurrentIndexTimeoutsClosesDirtyConnOnRestoreFailure(t *testing.T) {
	t.Parallel()
	adminPool := openTestPool(t)

	const (
		lockTimeout = "150ms"
		stmtTimeout = "250ms"
	)

	t.Run("live connection with failed restore is hijacked and closed", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		pool := openTimeoutTestPool(t, "", 1, lockTimeout, stmtTimeout)
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire conn: %v", err)
		}

		var oldPID int32
		hijacked, runErr := withUnboundedConcurrentIndexTimeouts(ctx, conn, func(ctx context.Context, c *pgxpool.Conn) error {
			assertPoolConnTimeouts(t, ctx, c, "0", "0")
			if err := c.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&oldPID); err != nil {
				return err
			}
			// Leave the session in an aborted transaction state so the TCP
			// connection stays open while restore's set_config fails with 25P02.
			if _, err := c.Exec(ctx, "BEGIN"); err != nil {
				return err
			}
			_, _ = c.Exec(ctx, "SELECT 1 / 0")
			return nil
		})
		if !hijacked {
			conn.Release()
			t.Fatal("expected connection to be hijacked after failed timeout restore")
		}
		if runErr == nil || !strings.Contains(runErr.Error(), "restore session lock_timeout") {
			t.Fatalf("expected timeout restore error, got %v", runErr)
		}

		fresh, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire fresh conn after hijack: %v", err)
		}
		defer fresh.Release()
		var newPID int32
		if err := fresh.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&newPID); err != nil {
			t.Fatalf("read fresh backend pid: %v", err)
		}
		if newPID == oldPID {
			t.Fatalf("dirty backend pid %d was recycled instead of closed", oldPID)
		}
		assertPoolConnTimeouts(t, ctx, fresh, lockTimeout, stmtTimeout)
	})

	t.Run("terminated backend closes cleanly without recycling", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		pool := openTimeoutTestPool(t, "", 1, lockTimeout, stmtTimeout)
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire conn: %v", err)
		}

		var oldPID int32
		hijacked, runErr := withUnboundedConcurrentIndexTimeouts(ctx, conn, func(ctx context.Context, c *pgxpool.Conn) error {
			if err := c.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&oldPID); err != nil {
				return err
			}
			if _, err := adminPool.Exec(ctx, "SELECT pg_terminate_backend($1)", oldPID); err != nil {
				return err
			}
			return nil
		})
		if !hijacked {
			conn.Release()
			t.Fatal("expected terminated connection to be hijacked on restore failure")
		}
		if runErr == nil {
			t.Fatal("expected restore failure error after backend termination")
		}

		fresh, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire fresh conn: %v", err)
		}
		defer fresh.Release()
		var newPID int32
		if err := fresh.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&newPID); err != nil {
			t.Fatalf("read fresh pid: %v", err)
		}
		if newPID == oldPID {
			t.Fatalf("terminated backend pid %d unexpectedly reused", oldPID)
		}
		assertPoolConnTimeouts(t, ctx, fresh, lockTimeout, stmtTimeout)
	})

	t.Run("runMigrations handles hijacked connection without panic or leaked advisory lock", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		schema := createTimeoutTestSchema(t, ctx, adminPool, "migrate_hijack_run")
		pool := openTimeoutTestPool(t, schema, 2, lockTimeout, stmtTimeout)

		tableName := pgx.Identifier{schema, "events"}.Sanitize()
		indexName := "idx_events_kind_" + fmt.Sprintf("%d", rand.Uint32())
		if _, err := adminPool.Exec(ctx, "CREATE TABLE "+tableName+" (id BIGSERIAL PRIMARY KEY, kind TEXT NOT NULL)"); err != nil {
			t.Fatalf("create table: %v", err)
		}

		const version = "001_events_kind_idx"
		upPath := filepath.Join(t.TempDir(), version+".up.sql")
		upSQL := "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + pgx.Identifier{indexName}.Sanitize() + " ON " + tableName + " (kind);\n"
		if err := os.WriteFile(upPath, []byte(upSQL), 0o600); err != nil {
			t.Fatalf("write migration: %v", err)
		}

		blocker, err := adminPool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire blocker: %v", err)
		}
		blockerTx, err := blocker.Begin(ctx)
		if err != nil {
			blocker.Release()
			t.Fatalf("begin blocker tx: %v", err)
		}
		if _, err := blockerTx.Exec(ctx, "INSERT INTO "+tableName+" (kind) VALUES ('created')"); err != nil {
			_ = blockerTx.Rollback(ctx)
			blocker.Release()
			t.Fatalf("blocker insert: %v", err)
		}

		lockKey := int64(rand.Uint64()&0x7fffffffffffffff) | 1
		opts := runOptions{
			Direction:             "up",
			Files:                 []string{upPath},
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       lockKey,
			Hooks: map[string]preMigrationHook{
				version: cleanupInvalidConcurrentIndexHook(pgx.Identifier{schema, indexName}.Sanitize()),
			},
		}

		errCh := make(chan error, 1)
		go func() {
			errCh <- runMigrations(ctx, pool, opts)
		}()

		// Terminate the migration backend while CREATE INDEX CONCURRENTLY is
		// waiting, forcing both the DDL and the timeout restore to fail and
		// hijacking runMigrations' advisory-lock connection.
		migPID := waitForWaitingBackend(t, ctx, adminPool, indexName)
		if _, err := adminPool.Exec(ctx, "SELECT pg_terminate_backend($1)", migPID); err != nil {
			_ = blockerTx.Rollback(ctx)
			blocker.Release()
			t.Fatalf("terminate migration backend: %v", err)
		}
		if err := blockerTx.Rollback(ctx); err != nil {
			blocker.Release()
			t.Fatalf("rollback blocker: %v", err)
		}
		blocker.Release()

		if err := <-errCh; err == nil {
			t.Fatal("expected runMigrations to fail when backend is terminated mid-DDL")
		}

		// Re-running with the same AdvisoryLockKey must not deadlock (closing
		// the hijacked connection released the advisory lock) and must clean up
		// any INVALID leftover and build the valid index.
		if err := runMigrations(ctx, pool, opts); err != nil {
			t.Fatalf("retry runMigrations after hijacked connection failed: %v", err)
		}
		assertIndexReadyAndValid(t, adminPool, schema, indexName, true)
	})
}
