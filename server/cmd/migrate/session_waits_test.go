package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// operatorTimeout stands in for a role-level lock_timeout and
	// statement_timeout. It is long enough for the runner's own bookkeeping
	// statements on a loaded machine.
	operatorTimeout = "2s"
	// pastOperatorTimeout is how long a test keeps a statement waiting to show
	// that operatorTimeout does not apply to it.
	pastOperatorTimeout = 3 * time.Second
)

var operatorTimeouts = map[string]string{
	"lock_timeout":      operatorTimeout,
	"statement_timeout": operatorTimeout,
}

// openSessionTestPool opens a pool whose sessions identify themselves as
// appName in pg_stat_activity and start with the given settings, the way a role
// or database default would apply them.
func openSessionTestPool(t *testing.T, appName string, settings map[string]string) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(testDatabaseURL())
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = appName
	for name, value := range settings {
		cfg.ConnConfig.RuntimeParams[name] = value
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// waitForSession polls pg_stat_activity until a session opened as appName
// matches condition.
func waitForSession(t *testing.T, admin *pgxpool.Pool, appName, condition string) {
	t.Helper()
	for {
		var found bool
		if err := admin.QueryRow(t.Context(),
			"SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = $1 AND "+condition+")",
			appName,
		).Scan(&found); err != nil {
			t.Fatalf("inspect sessions of %s: %v", appName, err)
		}
		if found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForQueuedRunner waits until a runner on appName's pool is queued for the
// migration lock: asking for it is the first thing a runner does, and one that
// got it would have moved on to its next statement by then.
func waitForQueuedRunner(t *testing.T, admin *pgxpool.Pool, appName string) {
	t.Helper()
	waitForSession(t, admin, appName,
		"query LIKE '%advisory_lock%' AND backend_start < clock_timestamp() - interval '500 milliseconds'")
}

// concurrentIndexFixture is a table in the fixture's private schema, plus the
// migration that builds an index on it concurrently and its rollback.
type concurrentIndexFixture struct {
	*fixture
	index    string
	version  string
	up, down string
}

func newConcurrentIndexFixture(t *testing.T) concurrentIndexFixture {
	t.Helper()
	f := concurrentIndexFixture{
		fixture: newFixture(t),
		index:   "idx_items_owner",
		version: "900_items_owner_idx",
	}
	if _, err := f.pool.Exec(t.Context(), "CREATE TABLE "+f.schema+".items (id BIGSERIAL PRIMARY KEY, owner_id BIGINT)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	f.up = writeMigration(t, f.version+".up.sql",
		"-- Build online.\nCREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS "+f.index+" ON "+f.schema+".items (owner_id);")
	f.down = writeMigration(t, f.version+".down.sql",
		"DROP INDEX CONCURRENTLY IF EXISTS "+f.schema+"."+f.index+";")
	return f
}

func writeMigration(t *testing.T, name, sql string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(sql), 0o600); err != nil {
		t.Fatalf("write migration: %v", err)
	}
	return path
}

func (f concurrentIndexFixture) options(direction string, files ...string) runOptions {
	opts := f.opts()
	opts.Direction = direction
	opts.Files = files
	return opts
}

// holdItemsOpen leaves a transaction that wrote to the items table open, which
// is what concurrent index DDL waits for, and returns the function ending it.
func (f concurrentIndexFixture) holdItemsOpen(t *testing.T) (release func()) {
	t.Helper()
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin blocking transaction: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), "INSERT INTO "+f.schema+".items (owner_id) VALUES (1)"); err != nil {
		t.Fatalf("write in blocking transaction: %v", err)
	}
	return func() {
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatalf("end blocking transaction: %v", err)
		}
	}
}

func startRun(t *testing.T, pool *pgxpool.Pool, opts runOptions) <-chan error {
	done := make(chan error, 1)
	go func() { done <- runMigrations(t.Context(), pool, opts) }()
	return done
}

func assertStillRunning(t *testing.T, name string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s finished while it should have been waiting: %v", name, err)
	default:
	}
}

func readSessionTimeouts(t *testing.T, conn *pgxpool.Conn) (timeouts [2]string) {
	t.Helper()
	if err := conn.QueryRow(t.Context(),
		"SELECT current_setting('lock_timeout'), current_setting('statement_timeout')",
	).Scan(&timeouts[0], &timeouts[1]); err != nil {
		t.Fatalf("read session timeouts: %v", err)
	}
	return timeouts
}

// Two replicas start together and the first has a concurrent index to build.
// The second must queue without failing on the operator's timeouts, and without
// holding a snapshot the build then waits for, which PostgreSQL would resolve
// by canceling the build as a deadlock.
func TestRunMigrationsQueuesBehindConcurrentIndexBuild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		settings map[string]string
		wait     time.Duration
	}{
		{name: "default timeouts"},
		{name: "short operator timeouts", settings: operatorTimeouts, wait: pastOperatorTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newConcurrentIndexFixture(t)
			firstName, secondName := f.schema+"_1", f.schema+"_2"
			firstPool := openSessionTestPool(t, firstName, tc.settings)
			secondPool := openSessionTestPool(t, secondName, tc.settings)
			opts := f.options("up", f.up)

			release := f.holdItemsOpen(t)
			first := startRun(t, firstPool, opts)
			waitForSession(t, f.pool, firstName, "query LIKE '%INDEX CONCURRENTLY%' AND wait_event_type = 'Lock'")
			second := startRun(t, secondPool, opts)
			waitForQueuedRunner(t, f.pool, secondName)
			time.Sleep(tc.wait)
			assertStillRunning(t, "first runner", first)
			assertStillRunning(t, "second runner", second)
			release()

			if err := <-first; err != nil {
				t.Fatalf("first runner: %v", err)
			}
			if err := <-second; err != nil {
				t.Fatalf("second runner: %v", err)
			}
			assertIndexReadyAndValid(t, f.pool, f.schema, f.index, true)
			if got, want := f.appliedVersions(t), []string{f.version}; !equalStrings(got, want) {
				t.Fatalf("schema_migrations = %v, want %v", got, want)
			}
		})
	}
}

// Every concurrent index statement the runner issues outlasts the operator's
// timeouts: dropping an INVALID leftover, building the index, and rolling it
// back. Everything else in the run still sees them.
func TestRunMigrationsLiftsTimeoutsOnlyForConcurrentIndexes(t *testing.T) {
	t.Parallel()
	f := newConcurrentIndexFixture(t)
	pool := openSessionTestPool(t, f.schema, operatorTimeouts)

	// Leave an INVALID index behind, as an interrupted build would.
	if _, err := f.pool.Exec(t.Context(), "INSERT INTO "+f.schema+".items (owner_id) VALUES (7), (7)"); err != nil {
		t.Fatalf("seed duplicates: %v", err)
	}
	if _, err := f.pool.Exec(t.Context(), "CREATE UNIQUE INDEX CONCURRENTLY "+f.index+" ON "+f.schema+".items (owner_id)"); err == nil {
		t.Fatal("building a unique index over duplicates succeeded")
	}
	assertIndexReadyAndValid(t, f.pool, f.schema, f.index, false)
	if _, err := f.pool.Exec(t.Context(), "DELETE FROM "+f.schema+".items"); err != nil {
		t.Fatalf("delete duplicates: %v", err)
	}

	ordinary := writeMigration(t, "901_record_timeouts.up.sql",
		"CREATE TABLE "+f.schema+".seen AS SELECT current_setting('lock_timeout') AS lock, current_setting('statement_timeout') AS statement;")
	up := f.options("up", f.up, ordinary)
	up.Hooks = map[string]preMigrationHook{f.version: cleanupInvalidConcurrentIndexHook(f.schema + "." + f.index)}
	down := f.options("down", f.down)

	// blockedStep runs until the given statement waits on an open transaction,
	// keeps it waiting past the operator's timeouts, then lets it go.
	blockedStep := func(done <-chan error, release func(), statement string) {
		t.Helper()
		waitForSession(t, f.pool, f.schema, "query LIKE '%"+statement+"%' AND wait_event_type = 'Lock'")
		time.Sleep(pastOperatorTimeout)
		assertStillRunning(t, statement, done)
		release()
	}

	release := f.holdItemsOpen(t)
	done := startRun(t, pool, up)
	blockedStep(done, release, "DROP INDEX CONCURRENTLY")
	if err := <-done; err != nil {
		t.Fatalf("up after cleaning the invalid index: %v", err)
	}
	assertIndexReadyAndValid(t, f.pool, f.schema, f.index, true)

	var seen [2]string
	if err := f.pool.QueryRow(t.Context(), "SELECT lock, statement FROM "+f.schema+".seen").Scan(&seen[0], &seen[1]); err != nil {
		t.Fatalf("read timeouts seen by the ordinary migration: %v", err)
	}
	if want := [2]string{operatorTimeout, operatorTimeout}; seen != want {
		t.Fatalf("ordinary migration ran with timeouts %v, want %v", seen, want)
	}

	release = f.holdItemsOpen(t)
	done = startRun(t, pool, down)
	blockedStep(done, release, "DROP INDEX CONCURRENTLY")
	if err := <-done; err != nil {
		t.Fatalf("down: %v", err)
	}

	release = f.holdItemsOpen(t)
	done = startRun(t, pool, up)
	blockedStep(done, release, "CREATE UNIQUE INDEX CONCURRENTLY")
	if err := <-done; err != nil {
		t.Fatalf("up: %v", err)
	}
	assertIndexReadyAndValid(t, f.pool, f.schema, f.index, true)

	for _, conn := range pool.AcquireAllIdle(t.Context()) {
		if got, want := readSessionTimeouts(t, conn), [2]string{operatorTimeout, operatorTimeout}; got != want {
			t.Errorf("pooled session kept timeouts %v, want %v", got, want)
		}
		conn.Release()
	}
}

func TestExecConcurrentIndexDDLRestoresSessionTimeouts(t *testing.T) {
	t.Parallel()
	f := newConcurrentIndexFixture(t)
	pool := openSessionTestPool(t, f.schema, operatorTimeouts)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()

	// Values set on the session, not its defaults, are what must come back.
	if _, err := conn.Exec(t.Context(), "SET lock_timeout = '45s'; SET statement_timeout = '55s'"); err != nil {
		t.Fatalf("set session timeouts: %v", err)
	}
	want := [2]string{"45s", "55s"}

	if err := execConcurrentIndexDDL(t.Context(), conn, "CREATE INDEX CONCURRENTLY idx_ok ON "+f.schema+".items (owner_id)"); err != nil {
		t.Fatalf("build index: %v", err)
	}
	if got := readSessionTimeouts(t, conn); got != want {
		t.Errorf("timeouts after a successful build = %v, want %v", got, want)
	}
	if err := execConcurrentIndexDDL(t.Context(), conn, "CREATE INDEX CONCURRENTLY idx_bad ON "+f.schema+".missing (owner_id)"); err == nil {
		t.Error("building an index on a missing table succeeded")
	}
	if got := readSessionTimeouts(t, conn); got != want {
		t.Errorf("timeouts after a failed build = %v, want %v", got, want)
	}
}

// A session whose timeouts cannot be put back must not return to the pool.
func TestExecConcurrentIndexDDLDropsConnectionWhenRestoreFails(t *testing.T) {
	t.Parallel()
	openTestPool(t) // skips without a database
	pool := openSessionTestPool(t, "migrate_restore_failure", operatorTimeouts)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	// An aborted transaction keeps the connection usable but rejects the
	// restoring statement.
	err = execConcurrentIndexDDL(t.Context(), conn, "BEGIN; SELECT 1/0")

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22012" {
		t.Errorf("error = %v, want it to keep the statement's division_by_zero", err)
	}
	if !conn.Conn().IsClosed() {
		t.Error("connection is still open without its timeouts; the pool would reuse it")
	}
}
