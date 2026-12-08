package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	issueNotifySweepInterval = 2 * time.Minute
	issueNotifySweepBatch    = 100
	issueNotifySweepMaxRows  = 1000
)

// runIssueNotifySweeper periodically settles pending agent comments whose
// autonomous work has ended without a completion event (for example an expired
// or disabled wakeup) or whose turn has stayed quiet past turnSilenceMaxAge
// (60m max-silence guarantee, MUL-10815).
func runIssueNotifySweeper(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus) {
	ticker := time.NewTicker(issueNotifySweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, time.Minute)
			settled, err := sweepPendingIssueNotifications(sweepCtx, pool, queries, bus, time.Now())
			if err != nil {
				slog.Warn("issue notify sweep failed", "error", err)
			} else if settled > 0 {
				slog.Debug("issue notify sweep settled pending turns", "count", settled)
			}
			cancel()
		}
	}
}

func sweepPendingIssueNotifications(ctx context.Context, pool *pgxpool.Pool, queries *db.Queries, bus *events.Bus, now time.Time) (int, error) {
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
			scanned++
			afterPendingSince = row.PendingSince
			afterIssueID = row.IssueID

			wsID := util.UUIDToString(row.WorkspaceID)
			overdue := row.PendingSince.Valid && !row.PendingSince.Time.After(cutoff)
			comment, _, err := trySettleIssueTurn(ctx, pool, queries, bus, wsID, row.IssueID, nil, overdue)
			if err != nil {
				slog.Warn("issue notify sweep: settle issue failed",
					"issue_id", util.UUIDToString(row.IssueID), "error", err)
				continue
			}
			if comment != nil {
				settledCount++
				markIssueUnreadForComment(ctx, bus, queries, row.IssueID, *comment)
			}
			if scanned >= issueNotifySweepMaxRows || ctx.Err() != nil {
				break
			}
		}
		if len(rows) < issueNotifySweepBatch {
			break
		}
	}
	return settledCount, nil
}
