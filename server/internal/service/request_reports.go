package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// WithIssueNotifyLock serializes changes to one issue's pending reports behind
// a per-issue transaction-scoped advisory lock (MUL-10815).
func WithIssueNotifyLock(ctx context.Context, starter dbreader.TxStarter, queries *db.Queries, issueID pgtype.UUID, fn func(q *db.Queries) error) error {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := queries.WithTx(tx)
	if err := q.LockIssueNotifyCursor(ctx, issueID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, forceGenericPlan); err != nil {
		return err
	}
	if err := fn(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Planning ListRequestRuns costs more than running it: each reference to
// agent_task_queue makes the planner check all of its partial indexes. The
// generic plan uses the same issue_id and primary-key lookups, so each pooled
// connection plans the statement once (MUL-11205). SET LOCAL ends with the
// transaction.
const forceGenericPlan = "SET LOCAL plan_cache_mode = force_generic_plan"

// AnyReportSettled reports whether a pending report on the issue no longer waits
// for its request. It takes no lock and writes nothing, so it can run on a
// replica; whoever acts on it checks again under WithIssueNotifyLock.
func AnyReportSettled(ctx context.Context, starter dbreader.TxStarter, issueID pgtype.UUID) (bool, error) {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY; "+forceGenericPlan); err != nil {
		return false, err
	}
	q := db.New(tx)
	pending, err := q.ListPendingReports(ctx, issueID)
	if err != nil || len(pending) == 0 {
		return false, err
	}
	runs, err := LoadRequestRuns(ctx, q, issueID, pgtype.UUID{}, pending)
	if err != nil {
		return false, err
	}
	for _, report := range pending {
		if progress, err := runs.Progress(ctx, report); err != nil || progress != RequestRunning {
			return err == nil, err
		}
	}
	return false, nil
}

// RequestProgress is where the request behind a pending report stands.
type RequestProgress int

const (
	// RequestFinished: nothing runs or is queued for the request, and its last
	// run ended cleanly. A wakeup it waits for does not keep it open.
	RequestFinished RequestProgress = iota
	// RequestRunning: some run of the request is still going or about to start.
	RequestRunning
	// RequestAborted: the last run of the request failed for good or was
	// cancelled, so an earlier progress comment is not its result.
	RequestAborted
)

// RequestRuns answers RequestProgress for the requests of one issue.
type RequestRuns struct {
	queries *db.Queries
	runs    []db.ListRequestRunsRow
	online  map[pgtype.UUID]bool
}

// LoadRequestRuns reads the runs behind an issue's requests. finished is the run
// whose completion is being handled, or invalid; naming it only makes sure
// Request knows it. pending is the issue's pending reports, oldest first.
func LoadRequestRuns(ctx context.Context, q *db.Queries, issueID, finished pgtype.UUID, pending []db.IssuePendingReport) (*RequestRuns, error) {
	since := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	if len(pending) > 0 {
		since = pending[0].CreatedAt
	}
	runs, err := q.ListRequestRuns(ctx, db.ListRequestRunsParams{IssueID: issueID, FinishedTaskID: finished, Since: since})
	if err != nil {
		return nil, err
	}
	r := &RequestRuns{queries: q, runs: runs, online: map[pgtype.UUID]bool{}}
	var waiting []pgtype.UUID
	for _, run := range runs {
		if isWaitingToStart(run.Status) && run.RuntimeID.Valid {
			waiting = append(waiting, run.RuntimeID)
		}
	}
	if len(waiting) > 0 {
		online, err := q.ListOnlineRuntimeIDs(ctx, waiting)
		if err != nil {
			return nil, err
		}
		for _, id := range online {
			r.online[id] = true
		}
	}
	return r, nil
}

func isWaitingToStart(status string) bool {
	return status == "queued" || status == "dispatched" || status == "deferred"
}

// Request returns the request a loaded run belongs to, or an invalid id.
func (r *RequestRuns) Request(taskID pgtype.UUID) pgtype.UUID {
	for _, run := range r.runs {
		if run.ID == taskID {
			return run.RequestTaskID
		}
	}
	return pgtype.UUID{}
}

// RunIDs returns the loaded runs of a request.
func (r *RequestRuns) RunIDs(request pgtype.UUID) []pgtype.UUID {
	var ids []pgtype.UUID
	for _, run := range r.runs {
		if run.RequestTaskID == request {
			ids = append(ids, run.ID)
		}
	}
	return ids
}

// Running reports whether the request still has a run going or about to start.
// A queued run counts only while its runtime is online, so a runtime that went
// away cannot hold a report back. An automatic retry counts either way: it
// decides whether the attempt before it failed.
func (r *RequestRuns) Running(request pgtype.UUID) bool {
	for _, run := range r.runs {
		if run.RequestTaskID != request {
			continue
		}
		switch {
		case run.Status == "running", run.Status == "waiting_local_directory":
			return true
		case isWaitingToStart(run.Status) && (run.IsRetry || !run.RuntimeID.Valid || r.online[run.RuntimeID]):
			return true
		}
	}
	return false
}

// Progress is where the request behind a pending report stands. Only the run
// that ended last says how the request went, whichever run's event is being
// handled: a run cancelled before others finished their part does not take their
// result with it, and one that failed after them does.
func (r *RequestRuns) Progress(ctx context.Context, report db.IssuePendingReport) (RequestProgress, error) {
	if r.Running(report.RequestTaskID) {
		return RequestRunning, nil
	}
	var last *db.ListRequestRunsRow
	for i, run := range r.runs {
		if run.RequestTaskID != report.RequestTaskID {
			continue
		}
		if isWaitingToStart(run.Status) || run.EndedAt.Time.Before(report.CreatedAt.Time) {
			continue
		}
		if last == nil || run.EndedAt.Time.After(last.EndedAt.Time) {
			last = &r.runs[i]
		}
	}
	if last == nil || last.Status == "completed" {
		return RequestFinished, nil
	}
	if last.Status == "failed" {
		// A coordinator is about to take the failed run over.
		recovering, err := r.queries.TaskHasActiveDelegatedRecovery(ctx, last.ID)
		if err != nil || recovering {
			return RequestRunning, err
		}
	}
	return RequestAborted, nil
}
