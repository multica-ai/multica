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
// scheduler job. The active-work check reads the replica: a stale answer only
// moves a settlement to the next sweep (MUL-10967).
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
			if !overdue {
				active, err := dbreader.Read(ctx, reads, dbreader.BusinessIssueNotifySweep, dbreader.EventualConsistency,
					func(ctx context.Context, q *db.Queries) (bool, error) {
						return q.IssueHasActiveWork(ctx, db.IssueHasActiveWorkParams{IssueID: row.IssueID})
					})
				if err != nil {
					slog.Warn("issue notify sweep: active-work check failed; settling",
						"issue_id", util.UUIDToString(row.IssueID), "error", err)
				} else if active {
					continue
				}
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
