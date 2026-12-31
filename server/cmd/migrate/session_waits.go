package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// migrationLockPollInterval is how often a queued runner retries the
	// migration advisory lock.
	migrationLockPollInterval = 200 * time.Millisecond
	// sessionTimeoutRestoreTimeout bounds putting the session timeouts back.
	sessionTimeoutRestoreTimeout = 5 * time.Second
)

// acquireMigrationLock takes the session-level migration advisory lock on conn,
// waiting for as long as another runner holds it.
//
// It polls pg_try_advisory_lock instead of blocking in pg_advisory_lock. A
// blocked SELECT keeps its snapshot open, and CREATE INDEX CONCURRENTLY waits
// for every older snapshot in the database: the runner holding the lock would
// wait on the queued runner, which waits on the lock, and PostgreSQL would
// cancel the index build as a deadlock. Between polls the session holds no
// snapshot, and no single poll lasts long enough to hit a lock_timeout or
// statement_timeout.
func acquireMigrationLock(ctx context.Context, conn *pgxpool.Conn, key int64) error {
	ticker := time.NewTicker(migrationLockPollInterval)
	defer ticker.Stop()

	for queued := false; ; {
		var acquired bool
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&acquired); err != nil {
			return err
		}
		if acquired {
			return nil
		}
		if !queued {
			queued = true
			slog.Info("another migration run is in progress; waiting for it to finish")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// execConcurrentIndexDDL runs one CREATE or DROP INDEX CONCURRENTLY statement
// on conn without the session's lock_timeout and statement_timeout.
//
// These statements wait for other transactions by design and do not block reads
// or writes meanwhile, so limits meant for application queries only turn a slow
// build into a failed one that leaves an INVALID index behind. They cannot run
// in a transaction block, which rules out SET LOCAL.
//
// The previous values are put back rather than RESET, which would discard a
// value an earlier migration set on this session. If that fails, conn is closed
// so the pool cannot hand out a session without its limits.
func execConcurrentIndexDDL(ctx context.Context, conn *pgxpool.Conn, sql string) (err error) {
	const setTimeouts = "SELECT set_config('lock_timeout', $1, false), set_config('statement_timeout', $2, false)"

	var lockTimeout, statementTimeout string
	if err := conn.QueryRow(ctx,
		"SELECT current_setting('lock_timeout'), current_setting('statement_timeout')",
	).Scan(&lockTimeout, &statementTimeout); err != nil {
		return fmt.Errorf("read session timeouts: %w", err)
	}
	if _, err := conn.Exec(ctx, setTimeouts, "0", "0"); err != nil {
		return fmt.Errorf("lift session timeouts: %w", err)
	}
	defer func() {
		if conn.Conn().IsClosed() {
			return
		}
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionTimeoutRestoreTimeout)
		defer cancel()
		if _, restoreErr := conn.Exec(restoreCtx, setTimeouts, lockTimeout, statementTimeout); restoreErr != nil {
			_ = conn.Conn().Close(restoreCtx)
			err = errors.Join(err, fmt.Errorf("restore session timeouts: %w", restoreErr))
		}
	}()

	_, err = conn.Exec(ctx, sql)
	return err
}
