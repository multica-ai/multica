package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Search queries are bounded at the Postgres level.
//
// SearchProjects runs LOWER(col) LIKE '%pattern%' queries whose fast path
// depends on pg_bigm / pg_trgm GIN indexes (see migrations 032, 033, 036,
// 137–142). SearchIssues instead deliberately uses a candidate-first plan that
// scans each selected workspace's issues and comments once, avoiding repeated
// global GIN/hashed-subplan work at the cost of giving up content-index
// selectivity. Missing extensions or an unexpectedly large workspace can
// therefore still make either path slow enough that the frontend appears to
// hang ("搜索卡死没有任何反应", MUL-4059).
//
// The default 8 s cap adds three seconds of headroom above the MUL-7146
// requests that reached the previous 5 s database fuse. Self-hosted operators
// can raise it to 25 s, leaving room for the 3 s partial fallback below the
// CLI and mobile clients' 30 s request timeout. Interactive web callers cancel
// superseded searches, limiting how long abandoned work can occupy a pooled
// connection. On timeout the caller sees a 503 with a descriptive error rather
// than a stalled connection — SearchIssues / SearchProjects map SQLSTATE 57014
// to http.StatusServiceUnavailable so the frontend can distinguish this from a
// generic 500. A SearchIssues caller that sends allow_partial=true gets the
// title and description matches with comments_incomplete=true instead, and a
// 503 only if that narrower search times out too.
const (
	defaultSearchStatementTimeout    = 8 * time.Second
	maxSearchStatementTimeoutSeconds = 25
	searchStatementTimeoutEnv        = "DATABASE_SEARCH_STATEMENT_TIMEOUT_SECONDS"

	// The title and description search that follows a full search which timed
	// out gets its own 3 s. Taking it out of the full-search budget would turn searches
	// that finish late, but complete, into partial ones.
	//
	// SearchIssues runs the whole request under one deadline, so waiting for a
	// connection, retrying on primary, and the lookups around the search shorten
	// it instead of extending the request past the configured timeout plus 3 s
	// (11 s by default, at most 28 s). Earlier caller deadlines still apply.
	issueSearchPartialTimeout = 3 * time.Second

	searchWorkMemEnv       = "DATABASE_SEARCH_WORK_MEM_MB"
	defaultSearchWorkMemMB = 64
)

// Read once at startup, matching the search work_mem setting. A zero timeout
// would disable the database limit, so only bounded positive values are valid.
var searchStatementTimeout = searchStatementTimeoutFromEnv()

func parseSearchStatementTimeout(raw string) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultSearchStatementTimeout, true
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 1 || seconds > maxSearchStatementTimeoutSeconds {
		return defaultSearchStatementTimeout, false
	}
	return time.Duration(seconds) * time.Second, true
}

func searchStatementTimeoutFromEnv() time.Duration {
	raw := os.Getenv(searchStatementTimeoutEnv)
	value, ok := parseSearchStatementTimeout(raw)
	if !ok {
		slog.Warn("invalid search statement timeout; using default",
			"name", searchStatementTimeoutEnv,
			"value", raw,
			"default", defaultSearchStatementTimeout,
		)
	}
	return value
}

func issueSearchPartialDeadline() time.Duration {
	return searchStatementTimeout + issueSearchPartialTimeout
}

// configuredSearchWorkMemMB removes the candidate-first comment aggregation
// spill seen at Postgres' 4 MB default. work_mem is a per-node ceiling, not a
// reservation: the production plan's dominant sort used about 9 MB, but the
// query has roughly three memory-using sort/hash nodes. With the default 25
// primary connections, the theoretical ceiling is therefore about 4.8 GB per
// API process's connection set, not 1.6 GB for the whole query set. Actual use
// is demand-driven and was much lower in the measured plan.
//
// runSearchQuery backs both issue and project search. Project search inherits
// the same ceiling, but its indexed candidate and small sort do not approach it;
// no memory is reserved merely by setting the ceiling. Keep this transaction-
// local so unrelated pooled work retains its database default. Self-hosted
// operators can set DATABASE_SEARCH_WORK_MEM_MB to 0 to keep that default or to
// 1-64 to lower the cap; higher values are rejected to avoid expanding risk.
var configuredSearchWorkMemMB = searchWorkMemMBFromEnv()

func parseSearchWorkMemMB(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultSearchWorkMemMB, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 || value > defaultSearchWorkMemMB {
		return defaultSearchWorkMemMB, false
	}
	return value, true
}

func searchWorkMemMBFromEnv() int {
	raw := os.Getenv(searchWorkMemEnv)
	value, ok := parseSearchWorkMemMB(raw)
	if !ok {
		slog.Warn("invalid search work_mem; using default",
			"name", searchWorkMemEnv,
			"value", raw,
			"default_mb", defaultSearchWorkMemMB,
		)
	}
	return value
}

func searchWorkMemValue() string {
	if configuredSearchWorkMemMB == 0 {
		return ""
	}
	return fmt.Sprintf("%dMB", configuredSearchWorkMemMB)
}

// runSearchQuery runs a search under the configured search timeout.
func runSearchQuery(
	ctx context.Context,
	txStarter txStarter,
	sql string,
	args []any,
	rowsFn func(pgx.Rows) error,
) error {
	return runSearchQueryWithTimeout(ctx, txStarter, searchStatementTimeout, sql, args, rowsFn)
}

// searchStatementTimeoutMs caps timeout at the time left before ctx expires, so
// Postgres does not keep running a search its caller has given up on. It never
// returns 0, which would switch the statement timeout off.
func searchStatementTimeoutMs(ctx context.Context, timeout time.Duration) int {
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	return max(int(timeout/time.Millisecond), 1)
}

// runSearchQueryWithTimeout executes a search SQL query inside a short-lived
// read-only transaction with transaction-local timeout and working-memory
// settings. rowsFn receives each pgx.Rows result and is responsible for
// scanning and accumulating results before returning; this function handles
// commit / rollback and returns the first error encountered.
//
// tx uses IsoLevel ReadCommitted (Postgres default) and AccessMode ReadOnly
// so a stuck search cannot hold row locks against writers.
func runSearchQueryWithTimeout(
	ctx context.Context,
	txStarter txStarter,
	timeout time.Duration,
	sql string,
	args []any,
	rowsFn func(pgx.Rows) error,
) error {
	tx, err := txStarter.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin search tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			// Best-effort rollback with a fresh context so a caller
			// cancellation still lets the connection go back clean.
			_ = tx.Rollback(context.Background())
		}
	}()

	// SET LOCAL is transaction-scoped, so pgxpool can safely hand this
	// connection back out after COMMIT without search-specific settings leaking
	// to unrelated queries.
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", searchStatementTimeoutMs(ctx, timeout))); err != nil {
		return fmt.Errorf("set search statement_timeout: %w", err)
	}
	if workMem := searchWorkMemValue(); workMem != "" {
		// workMem is constructed only from the bounded integer parsed above, so
		// interpolating it cannot introduce SQL syntax or user input.
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL work_mem = '%s'", workMem)); err != nil {
			return fmt.Errorf("set search work_mem: %w", err)
		}
	}
	// The read-only mode is applied here rather than via TxOptions so we
	// keep the txStarter interface signature (Begin only) intact. It's
	// belt-and-suspenders — the search queries only SELECT anyway.
	if _, err := tx.Exec(ctx, "SET LOCAL transaction_read_only = on"); err != nil {
		return fmt.Errorf("set search transaction_read_only: %w", err)
	}

	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	// Close rows before commit so pgx does not complain about a busy
	// connection during Commit.
	if err := rowsFn(rows); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	committed = true
	return nil
}

// isSearchStatementTimeout reports whether err is the canonical Postgres
// query_canceled error (SQLSTATE 57014) produced when the transaction-local
// statement timeout fires. A client-side context cancellation surfaces from
// pgx as context.Canceled instead, so it is intentionally not classified as a
// database statement timeout here.
func isSearchStatementTimeout(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "57014"
	}
	return false
}
