package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	issueNotifySweepBatch   = 100
	issueNotifySweepMaxRows = 1000
)

// sweepPendingIssueNotifications settles pending agent comments whose
// autonomous work has ended without a completion event on this issue (for
// example an expired or disabled wakeup, a runtime going offline while queued,
// a child/blocker finishing, or a transient check failure on completion;
// MUL-10815, MUL-11687). It never force-settles while autonomous work is still
// active — stalled runs are owned by runtime liveness and run timeouts. It
// persists its keyset scan position in issue_notify_sweep_state so large
// backlogs of waiting issues never starve newer idle issues across ticks or
// replicas. It runs as the issue_notify_sweep scheduler job (MUL-10967).
func sweepPendingIssueNotifications(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, reads *dbreader.Selector, bus *events.Bus) (int, error) {
	settledCount := 0
	scanned := 0
	var afterPendingSince pgtype.Timestamptz
	var afterIssueID pgtype.UUID
	hadSavedCursor := false
	wrapped := false

	if state, err := queries.GetIssueNotifySweepState(ctx); err == nil {
		afterPendingSince = state.AfterPendingSince
		afterIssueID = state.AfterIssueID
		hadSavedCursor = afterPendingSince.Valid && afterIssueID.Valid
	} else if !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("issue notify sweep: load sweep cursor failed; starting from beginning", "error", err)
	}

	reachedEnd := false
	for scanned < issueNotifySweepMaxRows && ctx.Err() == nil {
		limit := issueNotifySweepBatch
		if remaining := issueNotifySweepMaxRows - scanned; remaining < limit {
			limit = remaining
		}
		rows, err := queries.ListPendingIssueNotifyCursors(ctx, db.ListPendingIssueNotifyCursorsParams{
			AfterPendingSince: afterPendingSince,
			AfterIssueID:      afterIssueID,
			RowLimit:          int32(limit),
		})
		if err != nil {
			return settledCount, err
		}
		if len(rows) == 0 {
			// If the saved bookmark sat past the current tail, wrap once in
			// this pass so we do not waste a tick scanning zero rows.
			if scanned == 0 && hadSavedCursor && !wrapped {
				afterPendingSince = pgtype.Timestamptz{}
				afterIssueID = pgtype.UUID{}
				wrapped = true
				continue
			}
			reachedEnd = true
			break
		}
		for _, row := range rows {
			if scanned >= issueNotifySweepMaxRows || ctx.Err() != nil {
				break
			}
			scanned++
			afterPendingSince = row.PendingSince
			afterIssueID = row.IssueID

			if issueMayHaveActiveWork(ctx, pool, reads, row.IssueID) {
				continue
			}

			wsID := util.UUIDToString(row.WorkspaceID)
			comment, _, err := trySettleIssueTurn(ctx, pool, queries, bus, wsID, row.IssueID, nil, row.PendingCommentID)
			if err != nil {
				slog.Warn("issue notify sweep: settle issue failed",
					"issue_id", util.UUIDToString(row.IssueID), "error", err)
				continue
			}
			if comment != nil {
				settledCount++
				markIssueUnreadForComment(ctx, bus, queries, row.IssueID, *comment)
			}
		}
		if len(rows) < limit {
			reachedEnd = true
			break
		}
	}

	if ctx.Err() == nil {
		var nextPendingSince pgtype.Timestamptz
		var nextIssueID pgtype.UUID
		if !reachedEnd && scanned >= issueNotifySweepMaxRows {
			nextPendingSince = afterPendingSince
			nextIssueID = afterIssueID
		}
		if hadSavedCursor || nextPendingSince.Valid {
			if err := queries.SaveIssueNotifySweepState(ctx, db.SaveIssueNotifySweepStateParams{
				AfterPendingSince: nextPendingSince,
				AfterIssueID:      nextIssueID,
			}); err != nil {
				slog.Warn("issue notify sweep: save sweep cursor failed", "error", err)
			}
		}
	}

	return settledCount, nil
}

// issueMayHaveActiveWork reports whether a pending turn must keep waiting. The
// replica screens out the issues that are still busy; an issue it reports idle
// is confirmed on primary before settling, because a lagging replica can miss
// work queued moments ago and a settled report cannot be taken back. A failed
// check also keeps the turn waiting until the next sweep succeeds.
func issueMayHaveActiveWork(ctx context.Context, primary *pgxpool.Pool, reads *dbreader.Selector, issueID pgtype.UUID) bool {
	params := db.IssueHasActiveWorkParams{IssueID: issueID}
	active, err := dbreader.ReadTx(ctx, reads, dbreader.BusinessIssueNotifySweep, dbreader.EventualConsistency, primary,
		func(ctx context.Context, starter dbreader.TxStarter) (bool, error) {
			return issueHasActiveWork(ctx, starter, params)
		})
	if err == nil && !active {
		active, err = issueHasActiveWork(ctx, primary, params)
	}
	if err != nil {
		slog.Warn("issue notify sweep: active-work check failed; retrying next sweep",
			"issue_id", util.UUIDToString(issueID), "error", err)
		return true
	}
	return active
}
