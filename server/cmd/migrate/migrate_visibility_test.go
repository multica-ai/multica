package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// waitAllVisible returns once every page of table is all-visible, which the
// planner needs to favor an index-only scan and the scan needs to skip the
// heap. Call it after the fixture's own VACUUM and before the first plan
// assertion: VACUUM succeeds without marking the pages while another session
// in the database holds an older snapshot, so it is repeated until they are
// marked. The caller's context and the go test timeout bound the wait.
func waitAllVisible(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) {
	t.Helper()
	if deadline, ok := t.Deadline(); ok {
		// Stop early enough to report the snapshot holders and clean up.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-time.Until(deadline)/10))
		defer cancel()
	}
	var pages, visible int64
	for {
		err := pool.QueryRow(ctx,
			`SELECT relpages, relallvisible FROM pg_class WHERE oid = $1::regclass`, table,
		).Scan(&pages, &visible)
		if err == nil && pages > 0 && visible >= pages {
			return
		}
		if err == nil {
			_, err = pool.Exec(ctx, "VACUUM "+table)
		}
		if err != nil {
			t.Fatalf("wait for %s to be all-visible, last seen %d of %d pages: %v\n%s",
				table, visible, pages, err, describeSnapshotHolders(pool))
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// describeSnapshotHolders lists the other sessions in this database whose
// transaction can hold back VACUUM or CREATE INDEX CONCURRENTLY. It runs after
// the caller's context may have expired, so it uses its own. Query text is left
// out because a shared server may be running unrelated statements.
func describeSnapshotHolders(pool *pgxpool.Pool) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := pool.Query(ctx, `
		SELECT format('pid=%s type=%s state=%s xact_age=%s backend_xid=%s backend_xmin=%s',
			pid, backend_type, state, clock_timestamp() - xact_start, backend_xid, backend_xmin)
		FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()
			AND (backend_xid IS NOT NULL OR backend_xmin IS NOT NULL)
		ORDER BY xact_start`)
	if err != nil {
		return fmt.Sprintf("could not list snapshot holders: %v", err)
	}
	defer rows.Close()
	var holders []string
	for rows.Next() {
		var holder string
		if err := rows.Scan(&holder); err != nil {
			return fmt.Sprintf("could not list snapshot holders: %v", err)
		}
		holders = append(holders, holder)
	}
	if err := rows.Err(); err != nil {
		return fmt.Sprintf("could not list snapshot holders: %v", err)
	}
	if len(holders) == 0 {
		return "no other session in this database holds a snapshot now"
	}
	return "sessions holding a snapshot:\n" + strings.Join(holders, "\n")
}
