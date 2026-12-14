package testutil

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// ddlLockTimeout bounds how long one attempt may sit in a table's lock
	// queue, and so how long it can hold up anyone queued behind it.
	ddlLockTimeout = 100 * time.Millisecond
	// ddlRetryInterval is the pause between attempts, in which the sessions
	// that queued behind an attempt get the table.
	ddlRetryInterval = 50 * time.Millisecond
	// ddlRetryLimit bounds all attempts together.
	ddlRetryLimit = 2 * time.Minute
)

// ExecDDL runs a schema change — CREATE/DROP TRIGGER, ALTER TABLE and the like
// — against the database every test package shares, without stalling the
// others.
//
// `go test ./...` runs package test binaries in parallel against one
// DATABASE_URL. DDL needs a strong table lock, and while it waits for one it
// sits at the head of that table's lock queue: every later reader and writer
// of the table, in every package, queues behind it. One open transaction
// anywhere then freezes the table for the whole suite. When that transaction
// is itself waiting in Go for a statement queued behind the DDL, the cycle runs
// through test code where Postgres cannot see it, and every package involved
// hangs until the go test timeout.
//
// Each attempt runs with a short lock_timeout, so a blocked statement leaves
// the queue instead of holding it, and is retried until it succeeds, ctx ends,
// or the overall retry limit passes. sql is sent as one simple-protocol batch
// inside a transaction, so a multi-statement string applies atomically.
func ExecDDL(ctx context.Context, pool *pgxpool.Pool, sql string) error {
	ctx, cancel := context.WithTimeout(ctx, ddlRetryLimit)
	defer cancel()
	setLockTimeout := fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", ddlLockTimeout.Milliseconds())
	for {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, setLockTimeout); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, sql)
			return err
		})
		if !lockNotAcquired(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("schema change still waiting for its table lock: %w", err)
		case <-time.After(ddlRetryInterval):
		}
	}
}

// lockNotAcquired reports whether err means the attempt gave up its place in a
// lock queue (lock_not_available) or lost a deadlock, either of which a retry
// can get past.
func lockNotAcquired(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01")
}
