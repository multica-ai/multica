package main

import (
	"context"
	"log/slog"
	"time"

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
// autonomous work has ended without a completion event (for example an expired
// or disabled wakeup) or whose turn has stayed quiet past turnSilenceMaxAge
// (60m max-silence guarantee, MUL-10815). It runs as the issue_notify_sweep
// scheduler job (MUL-10967).
func sweepPendingIssueNotifications(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, reads *dbreader.Selector, bus *events.Bus, now time.Time) (int, error) {
	cutoff := now.Add(-turnSilenceMaxAge)
	settledCount := 0
	scanned := 0
	var afterPendingSince pgtype.Timestamptz
	var afterIssueID pgtype.UUID

	for scanned < issueNotifySweepMaxRows && ctx.Err() == nil {
		rows, err := queries.ListPendingIssueNotifyCursors(ctx, db.ListPendingIssueNotifyCursorsParams{
			AfterPendingSince: afterPendingSince,
			AfterIssueID:      afterIssueID,
			RowLimit:          issueNotifySweepBatch,
		})
		if err != nil {
			return settledCount, err
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			if scanned >= issueNotifySweepMaxRows || ctx.Err() != nil {
				break
			}
			scanned++
			afterPendingSince = row.PendingSince
			afterIssueID = row.IssueID

			overdue := row.PendingSince.Valid && !row.PendingSince.Time.After(cutoff)
			if !overdue && issueMayHaveActiveWork(ctx, pool, reads, row.IssueID) {
				continue
			}

			wsID := util.UUIDToString(row.WorkspaceID)
			comment, err := trySettleIssueTurn(ctx, pool, queries, bus, wsID, row.IssueID, nil)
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
		if len(rows) < issueNotifySweepBatch {
			break
		}
	}
	return settledCount, nil
}

// issueMayHaveActiveWork reports whether a pending turn must keep waiting. The
// replica screens out the issues that are still busy; an issue it reports idle
// is confirmed on primary before settling, because a lagging replica can miss
// work queued moments ago and a settled report cannot be taken back. A failed
// check also keeps the turn waiting: the next sweep retries it, and the
// max-silence fallback still delivers it.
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
