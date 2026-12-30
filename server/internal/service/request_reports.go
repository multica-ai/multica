package service

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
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

// AnyReportSettled reports whether the issue has something to settle: a pending
// report that no longer waits for its request, or a run whose final reply went
// missing. It takes no lock and writes nothing, so it can run on a replica;
// whoever acts on it checks again under WithIssueNotifyLock.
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
	if missing, err := runs.missingReplies(ctx); err != nil || len(missing) > 0 {
		return err == nil, err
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
	// run ended cleanly, or failed without anyone being told and the report still
	// stands. A wakeup it waits for does not keep it open.
	RequestFinished RequestProgress = iota
	// RequestRunning: some run of the request is still going or about to start.
	RequestRunning
	// RequestAborted: the last run of the request failed for good or was
	// cancelled, so an earlier progress comment is not its result.
	RequestAborted
)

// retryDecision is how long the server may take to retry a run after marking it
// failed. Past this, the server that was about to has gone away.
const retryDecision = time.Minute

// recoveryDecision is how long a failed run waits for its coordinator to be
// woken. The delegated_failure_recovery job tries again every five minutes, so
// past this nobody is coming for now: the issue is closed or parked, or the
// coordinator is archived or lost access.
const recoveryDecision = 15 * time.Minute

// RequestRuns answers RequestProgress for the requests of one issue.
type RequestRuns struct {
	queries *db.Queries
	handled pgtype.UUID
	pending []db.IssuePendingReport
	runs    []db.ListRequestRunsRow
	online  map[pgtype.UUID]bool
}

// LoadRequestRuns reads the runs behind an issue's requests. handled is the run
// whose end is being handled, or invalid: a retry it needed already exists.
// pending is the issue's pending reports, oldest first.
func LoadRequestRuns(ctx context.Context, q *db.Queries, issueID, handled pgtype.UUID, pending []db.IssuePendingReport) (*RequestRuns, error) {
	since := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	if len(pending) > 0 {
		since = pending[0].CreatedAt
	}
	runs, err := q.ListRequestRuns(ctx, db.ListRequestRunsParams{IssueID: issueID, HandledTaskID: handled, Since: since})
	if err != nil {
		return nil, err
	}
	// Completing a run takes no lock that holds back a settlement. Read after the
	// runs, the reports include the reply of any run seen completed.
	if pending, err = q.ListPendingReports(ctx, issueID); err != nil {
		return nil, err
	}
	r := &RequestRuns{queries: q, handled: handled, pending: pending, runs: runs, online: map[pgtype.UUID]bool{}}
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

// ReserveMissingReplies makes the request of every run whose final reply went
// missing wait for it.
func (r *RequestRuns) ReserveMissingReplies(ctx context.Context) error {
	missing, err := r.missingReplies(ctx)
	if err != nil {
		return err
	}
	for _, task := range missing {
		if err := reserveFinalReply(ctx, r.queries, task); err != nil {
			return err
		}
		r.pending = append(r.pending, db.IssuePendingReport{RequestTaskID: r.Request(task.ID), OwedByTaskID: task.ID})
	}
	return nil
}

// missingReplies returns the runs that owe a final reply nobody reserved. A
// server from before issue_pending_report completed them, and is still about to
// post it or stopped before it could.
//
// Only a run that began after a report still waiting in its request counts: any
// comment of its own would have replaced that report, so there never was one. A
// comment that somebody deleted is not posted again.
func (r *RequestRuns) missingReplies(ctx context.Context) ([]db.AgentTaskQueue, error) {
	var missing []db.AgentTaskQueue
	for _, run := range r.runs {
		if run.Status != "completed" {
			continue
		}
		beganAfterReport, reserved := false, false
		for _, report := range r.pending {
			reserved = reserved || report.OwedByTaskID == run.ID
			beganAfterReport = beganAfterReport || (!report.OwedByTaskID.Valid &&
				report.RequestTaskID == run.RequestTaskID && !run.BeganAt.Time.Before(report.CreatedAt.Time))
		}
		if reserved || !beganAfterReport {
			continue
		}
		task, err := r.queries.GetAgentTask(ctx, run.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		reply, err := owedFinalReply(ctx, r.queries, task)
		if err != nil {
			return nil, err
		}
		// Only legacy fallback summaries can be missing a reservation. A
		// CLI key was settled by the completion transaction, even if the
		// original comment was subsequently deleted.
		if reply.content != "" && reply.key == "" {
			missing = append(missing, task)
		}
	}
	return missing, nil
}

// Running reports whether the request still has a run going or about to start, or
// a final reply that is not posted yet.
// A queued run counts only while its runtime is online, so a runtime that went
// away cannot hold a report back. An automatic retry counts either way: it
// decides whether the attempt before it failed.
func (r *RequestRuns) Running(request pgtype.UUID) bool {
	for _, report := range r.pending {
		if report.RequestTaskID == request && report.OwedByTaskID.Valid {
			return true
		}
	}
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
		// Runs lost with their runtime are marked failed together, then retried
		// one by one.
		if last.ID != r.handled && time.Since(last.EndedAt.Time) < retryDecision {
			return RequestRunning, nil
		}
		recovering, err := r.queries.TaskHasActiveDelegatedRecovery(ctx, last.ID)
		if err != nil {
			return RequestRunning, err
		}
		if recovering {
			// A coordinator is about to take the failed run over, or has.
			if time.Since(last.EndedAt.Time) < recoveryDecision {
				return RequestRunning, nil
			}
			stranded, err := r.queries.IsDelegatedRecoveryStranded(ctx, last.ID)
			if err != nil || !stranded {
				return RequestRunning, err
			}
			another, err := r.anyRunRecovering(ctx, report)
			if err != nil || another {
				return RequestRunning, err
			}
			return r.withoutRecovery(ctx, report)
		}
	}
	return RequestAborted, nil
}

// anyRunRecovering reports whether a run is taking over any failed run of the
// report's request. That can be one that failed before the runs loaded here, and
// the run that takes it over can belong to another request.
func (r *RequestRuns) anyRunRecovering(ctx context.Context, report db.IssuePendingReport) (bool, error) {
	failed, err := r.queries.ListFailedRunsBeingRecovered(ctx, report.IssueID)
	if err != nil {
		return false, err
	}
	for _, run := range failed {
		request, err := r.queries.GetTaskRequest(ctx, run)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		if err == nil && request == report.RequestTaskID {
			return true, nil
		}
	}
	return false, nil
}

// withoutRecovery is what becomes of a report when nobody takes over the
// failure that ended its request. That failure was not announced because
// someone would, so a report that still stands is all there is to deliver. It
// stands or falls with the run that wrote it, as if that one had ended last: a
// failure that was taken over or announced, or a cancelled run, leaves nothing.
// If a recovery starts after all, say once the issue is reopened, it reports
// what it adds.
func (r *RequestRuns) withoutRecovery(ctx context.Context, report db.IssuePendingReport) (RequestProgress, error) {
	author, err := r.queries.GetReportRun(ctx, report.CommentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return RequestFinished, nil
	}
	if err != nil {
		return RequestRunning, err
	}
	switch author.Status {
	case "cancelled":
		return RequestAborted, nil
	case "failed":
		unsettled, err := r.queries.TaskHasActiveDelegatedRecovery(ctx, author.ID)
		if err != nil {
			return RequestRunning, err
		}
		if !unsettled {
			return RequestAborted, nil
		}
	}
	return RequestFinished, nil
}
