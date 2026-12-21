package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// IssueHasActiveWork runs IssueHasActiveWork in its own transaction with a
// forced generic plan (MUL-11205). Planning this statement costs far more than
// executing it: it references agent_task_queue and issue several times, and
// the planner checks each of their many partial indexes. Under the default
// plan_cache_mode = auto, PostgreSQL plans it again on every call for as long
// as the generic plan's estimated cost stays above the custom plans', which
// depends on the data distribution. The generic plan uses the same issue_id
// and primary-key index scans, so forcing it lets each pooled connection plan
// the prepared statement once and reuse that plan. SET LOCAL ends with the
// transaction and does not leak to other queries on the connection.
//
// A cached plan lasts only until a table it reads is analyzed or vacuumed, so
// IssueHasActiveWork leaves out the frequently vacuumed agent_runtime and
// returns the runtimes whose status still decides the answer; a cheap
// primary-key lookup checks them (MUL-11289). REPEATABLE READ gives both
// statements one snapshot, so the answer matches a single combined query.
func IssueHasActiveWork(ctx context.Context, starter dbreader.TxStarter, params db.IssueHasActiveWorkParams) (bool, error) {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY; SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		return false, err
	}
	q := db.New(tx)
	work, err := q.IssueHasActiveWork(ctx, params)
	if err != nil {
		return false, err
	}
	active := work.DefinitelyActive
	if !active && len(work.PendingRuntimeIds) > 0 {
		if active, err = q.AnyAgentRuntimeOnline(ctx, work.PendingRuntimeIds); err != nil {
			return false, err
		}
	}
	return active, tx.Commit(ctx)
}

// IssueHasActiveWorkInTx evaluates IssueHasActiveWork + AnyAgentRuntimeOnline
// inside the caller's existing transaction (for example while holding
// LockIssueNotifyCursor), forcing the generic plan locally for the transaction
// without opening a second pooled connection (MUL-11205, MUL-11289, MUL-11687).
func IssueHasActiveWorkInTx(ctx context.Context, tx pgx.Tx, q *db.Queries, params db.IssueHasActiveWorkParams) (bool, error) {
	if tx != nil {
		if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
			return false, err
		}
	}
	work, err := q.IssueHasActiveWork(ctx, params)
	if err != nil {
		return false, err
	}
	if work.DefinitelyActive || len(work.PendingRuntimeIds) == 0 {
		return work.DefinitelyActive, nil
	}
	return q.AnyAgentRuntimeOnline(ctx, work.PendingRuntimeIds)
}

// WithIssueNotifyLock serializes turn-settlement cursor mutations for one
// issue behind a per-issue transaction-scoped advisory lock (MUL-10815).
func WithIssueNotifyLock(ctx context.Context, starter dbreader.TxStarter, queries *db.Queries, issueID pgtype.UUID, fn func(q *db.Queries) error) error {
	return WithIssueNotifyLockTx(ctx, starter, queries, issueID, func(_ pgx.Tx, q *db.Queries) error {
		return fn(q)
	})
}

// WithIssueNotifyLockTx is like WithIssueNotifyLock but passes the active
// pgx.Tx (nil when starter is nil) to fn so callers can run transaction-scoped
// checks (such as IssueHasActiveWorkInTx) under the per-issue advisory lock.
func WithIssueNotifyLockTx(ctx context.Context, starter dbreader.TxStarter, queries *db.Queries, issueID pgtype.UUID, fn func(tx pgx.Tx, q *db.Queries) error) error {
	if starter == nil {
		return fn(nil, queries)
	}
	tx, err := starter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := queries.WithTx(tx)
	if err := qtx.LockIssueNotifyCursor(ctx, issueID); err != nil {
		return err
	}
	if err := fn(tx, qtx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ClearPendingIssueNotifyIfIdle clears the pending turn-settlement cursor when
// an issue has no remaining active work (e.g. after delegated recovery
// exhaustion, MUL-11687). It re-verifies active work and compare-and-swaps on
// pending_comment_id under WithIssueNotifyLockTx so a concurrently started run
// or newer comment is never cleared.
func ClearPendingIssueNotifyIfIdle(ctx context.Context, starter dbreader.TxStarter, queries *db.Queries, issueID, excludeTaskID pgtype.UUID) error {
	if queries == nil || !issueID.Valid {
		return nil
	}
	cursor, err := queries.GetIssueNotifyCursor(ctx, issueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if !cursor.PendingCommentID.Valid && !cursor.PendingSince.Valid {
		return nil
	}
	prevPendingCommentID := cursor.PendingCommentID
	return WithIssueNotifyLockTx(ctx, starter, queries, issueID, func(tx pgx.Tx, q *db.Queries) error {
		cur, err := q.GetIssueNotifyCursor(ctx, issueID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		if cur.PendingCommentID != prevPendingCommentID {
			return nil
		}
		if !cur.PendingCommentID.Valid && !cur.PendingSince.Valid {
			return nil
		}
		active, err := IssueHasActiveWorkInTx(ctx, tx, q, db.IssueHasActiveWorkParams{
			IssueID:       issueID,
			ExcludeTaskID: excludeTaskID,
		})
		if err != nil || active {
			return err
		}
		return q.ClearPendingIssueNotify(ctx, issueID)
	})
}
