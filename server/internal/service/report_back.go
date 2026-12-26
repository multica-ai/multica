package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// A report condition waits for an explicit hand-back on a delegated issue.
//
// The agent that delegates (from a chat or from another issue) creates the
// wakeup naming the delegated issue; the server stores a report_back row whose
// id is the report ID. The delegate's runs on that issue are told a report is
// pending, and the delegate calls `multica report-back <id>` when the work is
// finished, blocked or needs a decision. That call is authorized by the
// calling run's own agent and issue (its task token), never a bearer token.
//
// Nothing is inferred from a run ending or a status change. The waiting rule
// wakes for exactly three things:
//
//  1. the final report (done, blocked or needs_decision), which ends the wait;
//  2. the delegated issue closing (or being deleted) without one, which wakes
//     once with "closed without report" and ends the wait;
//  3. the watchdog finding the delegate stalled, or its quiet extensions
//     reaching reportWatchdogCap, which wakes once and leaves the wait open,
//     so a report that arrives later still wakes the waiter.
//
// The watchdog is a database check at watchdog_at, never an agent turn. If the
// delegate shows activity (a run queued or active on the issue or one of its
// sub-issues, its own enabled wakeup there, or a run ending or a comment
// within the activity window) the check moves itself on by the watchdog
// interval and logs that, waking nobody. Progress notes are stored and wake nobody either.
const (
	reportConditionType = "report"
	// reportHintType is the input a final report leaves on an issue rule so
	// the scheduler evaluates it at once. The status trigger on the delegated
	// issue leaves report.issue_status the same way. Both are hints only.
	reportHintType = "report.received"
	// reportSummaryMax bounds a report's summary. The woken agent reads it in
	// its trigger facts; anything longer belongs in a comment it can link.
	reportSummaryMax = 8000
	// reportProgressKeep is how many progress notes a report keeps; older
	// ones are dropped first. reportWatchdogLogKeep is the same for the
	// watchdog's log.
	reportProgressKeep    = 20
	reportWatchdogLogKeep = 30
	// reportChatMaxExpiry is how long a chat may wait for a report. Chat
	// wakeups always end, so a report wait defaults to this instead of a day.
	reportChatMaxExpiry = 365 * 24 * time.Hour
	// ReportDefaultWatchdog is the watchdog's interval when the delegating
	// side sets none. The activity window defaults to twice the interval, so
	// a delegate's usual self-paced pause between runs is not a stall. One
	// hour and two hours caught every stall longer than 2.5h within 3h on a
	// week of real hand-offs, at about one waiter wake in six of the checks
	// that waiters ran by hand.
	ReportDefaultWatchdog = time.Hour
	reportWatchdogMin     = 5 * time.Minute
	reportWatchdogMax     = 7 * 24 * time.Hour
	// reportWatchdogCap bounds the quiet extensions since the watchdog was
	// (re)armed: past it the waiter is woken once even if the delegate looks
	// busy, so nothing waits unseen for ever.
	reportWatchdogCap = 14 * 24 * time.Hour
	// reportClosingPoll is how often a rule looks while the delegated issue
	// is closed and the run that closed it has not ended yet.
	reportClosingPoll = 30 * time.Second
)

// Report statuses. progress is a note; the others are final.
const (
	ReportStatusProgress      = "progress"
	ReportStatusDone          = "done"
	ReportStatusBlocked       = "blocked"
	ReportStatusNeedsDecision = "needs_decision"
)

// Outcomes a woken waiter reads in observed.outcome.
const (
	reportOutcomeReported     = "reported"
	reportOutcomeClosed       = "closed_without_report"
	reportOutcomeDeleted      = "issue_deleted"
	reportOutcomeStalled      = "no_report_stalled"
	reportOutcomeWatchdogCap  = "no_report_watchdog_cap"
	reportObservedWaitEnded   = "wait_ended"
	reportWatchdogLogExtended = "extended"
	reportWatchdogLogWoke     = "woke"
	reportWatchdogLogArmed    = "armed"
)

var (
	ErrReportBackInput = errors.New("invalid report")
	// ErrReportBackNotFound: no report has this id in the caller's workspace.
	ErrReportBackNotFound = errors.New("report not found")
	// ErrReportBackForbidden: the caller may not make (or manage) this report.
	ErrReportBackForbidden = errors.New("only a run of the delegated agent on the delegated issue can report back")
	// ErrReportBackWaiterOnly: only the waiting side manages the watchdog.
	ErrReportBackWaiterOnly = errors.New("only the waiting chat or issue, or the person it belongs to, can re-arm the watchdog")
	// ErrReportBackFinal: a final report was already made.
	ErrReportBackFinal = errors.New("this report already has its final report")
	// ErrReportBackEnded: the waiting wakeup has ended (it fired its final
	// wake, passed a deadline, was turned off, or its chat or issue is gone),
	// so nobody is waiting any more.
	ErrReportBackEnded = errors.New("nobody is waiting for this report any more")
)

// isReportCondition reports whether a stored or requested condition is a
// report.
func isReportCondition(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var c struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(raw, &c) == nil && c.Type == reportConditionType
}

// IsReportCondition is isReportCondition for handlers and clients.
func IsReportCondition(raw []byte) bool { return isReportCondition(raw) }

// reportCondition is the part of an issue or chat condition a report uses.
type reportCondition struct {
	ReportID        string `json:"report_id"`
	IssueID         string `json:"issue_id"`
	Identifier      string `json:"identifier"`
	WatchdogSeconds int64  `json:"watchdog_seconds"`
	ActivitySeconds int64  `json:"activity_seconds"`
}

// normalizeReportCondition resolves a new report condition in the workspace:
// the delegated issue (which must not be the waiting issue) and the watchdog.
// watchdog_seconds 0 takes the default and -1 turns the watchdog off; the
// activity window defaults to twice the interval.
func normalizeReportCondition(ctx context.Context, tx pgx.Tx, workspaceID, waitingIssue pgtype.UUID, c reportCondition) (reportCondition, error) {
	bad := func(msg string) (reportCondition, error) {
		return reportCondition{}, fmt.Errorf("%w: %s", ErrReportBackInput, msg)
	}
	if c.ReportID != "" {
		return bad("report_id is set by the server")
	}
	id, err := util.ParseUUID(c.IssueID)
	if err != nil {
		return bad("issue_id must be the delegated issue's UUID")
	}
	if waitingIssue.Valid && id == waitingIssue {
		return bad("wait for a report on another issue, not this one")
	}
	var identifier string
	err = tx.QueryRow(ctx, "SELECT ws.issue_prefix||'-'||i.number FROM issue i JOIN workspace ws ON ws.id=i.workspace_id WHERE i.workspace_id=$1 AND i.id=$2", workspaceID, id).Scan(&identifier)
	if errors.Is(err, pgx.ErrNoRows) {
		return bad("unknown issue")
	}
	if err != nil {
		return reportCondition{}, err
	}
	out := reportCondition{IssueID: util.UUIDToString(id), Identifier: identifier, WatchdogSeconds: c.WatchdogSeconds, ActivitySeconds: c.ActivitySeconds}
	inRange := func(s int64) bool {
		d := time.Duration(s) * time.Second
		return d >= reportWatchdogMin && d <= reportWatchdogMax
	}
	switch {
	case out.WatchdogSeconds == -1:
		if out.ActivitySeconds != 0 {
			return bad("an activity window needs the watchdog")
		}
		return out, nil
	case out.WatchdogSeconds == 0:
		out.WatchdogSeconds = int64(ReportDefaultWatchdog / time.Second)
	case !inRange(out.WatchdogSeconds):
		return bad("the watchdog interval must be between 5 minutes and 7 days, or -1 for none")
	}
	switch {
	case out.ActivitySeconds == 0:
		out.ActivitySeconds = defaultActivitySeconds(out.WatchdogSeconds)
	case !inRange(out.ActivitySeconds):
		return bad("the activity window must be between 5 minutes and 7 days")
	}
	return out, nil
}

// defaultActivitySeconds is twice the watchdog interval, within the limit.
func defaultActivitySeconds(watchdog int64) int64 {
	return min(2*watchdog, int64(reportWatchdogMax/time.Second))
}

// insertReportBack stores a new rule's report and returns the condition with
// the report id filled in. The delegate is the issue's agent assignee when the
// wait starts; a later agent assignee may report too.
func insertReportBack(ctx context.Context, tx pgx.Tx, workspaceID pgtype.UUID, kind string, wakeupID pgtype.UUID, condition []byte) ([]byte, error) {
	var c map[string]any
	if err := json.Unmarshal(condition, &c); err != nil {
		return nil, err
	}
	var rc reportCondition
	if err := json.Unmarshal(condition, &rc); err != nil {
		return nil, err
	}
	id := dbid.NewV7()
	watchdog := pgtype.Int4{Int32: int32(rc.WatchdogSeconds), Valid: rc.WatchdogSeconds > 0}
	activity := pgtype.Int4{Int32: int32(rc.ActivitySeconds), Valid: rc.ActivitySeconds > 0}
	tag, err := tx.Exec(ctx, `INSERT INTO report_back(id,workspace_id,issue_id,waiter_kind,wakeup_id,delegate_agent_id,watchdog_seconds,activity_seconds,watchdog_at,watchdog_started_at)
		SELECT $1,$2,i.id,$3,$4,CASE WHEN i.assignee_type='agent' THEN i.assignee_id END,$6::int,$7::int,
		       CASE WHEN $6::int IS NULL THEN NULL ELSE now()+make_interval(secs=>$6::int) END,
		       CASE WHEN $6::int IS NULL THEN NULL ELSE now() END
		FROM issue i WHERE i.id=$5 AND i.workspace_id=$2`,
		id, workspaceID, kind, wakeupID, rc.IssueID, watchdog, activity)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, fmt.Errorf("%w: unknown issue", ErrReportBackInput)
	}
	c["report_id"] = util.UUIDToString(id)
	return json.Marshal(c)
}

// reportNote is one progress note or the final report, as stored and as the
// woken agent reads it.
type reportNote struct {
	Status     string `json:"status"`
	Summary    string `json:"summary,omitempty"`
	AgentID    string `json:"agent_id,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	ReportedAt string `json:"reported_at"`
}

// reportRow is a report_back row as evaluation reads it.
type reportRow struct {
	ID                 pgtype.UUID
	IssueID            pgtype.UUID
	DelegateAgentID    pgtype.UUID
	FinalStatus        pgtype.Text
	FinalSummary       pgtype.Text
	FinalAgentID       pgtype.UUID
	FinalTaskID        pgtype.UUID
	FinalAt            pgtype.Timestamptz
	Progress           []byte
	WatchdogSeconds    pgtype.Int4
	ActivitySeconds    pgtype.Int4
	WatchdogAt         pgtype.Timestamptz
	WatchdogStartedAt  pgtype.Timestamptz
	WatchdogExtensions int32
	WatchdogNotice     []byte
}

const reportRowColumns = "id,issue_id,delegate_agent_id,final_status,final_summary,final_agent_id,final_task_id,final_at,progress,watchdog_seconds,activity_seconds,watchdog_at,watchdog_started_at,watchdog_extensions,watchdog_notice"

func scanReportRow(row pgx.Row) (reportRow, error) {
	var r reportRow
	err := row.Scan(&r.ID, &r.IssueID, &r.DelegateAgentID, &r.FinalStatus, &r.FinalSummary, &r.FinalAgentID, &r.FinalTaskID, &r.FinalAt, &r.Progress, &r.WatchdogSeconds, &r.ActivitySeconds, &r.WatchdogAt, &r.WatchdogStartedAt, &r.WatchdogExtensions, &r.WatchdogNotice)
	return r, err
}

// reportState is one evaluation of a report condition.
type reportState struct {
	met         bool
	fingerprint string
	observed    map[string]any
	// ends is true when this wake ends the wait (a final report, or the
	// delegated issue closed or deleted without one).
	ends bool
	// note explains a wait that is not met yet, for the rule's diagnostic.
	note string
	// next is when to look again without a hint.
	next time.Time
	// noticeID is set when this wake is a stored watchdog notice: the report
	// whose notice the caller clears in the transaction that makes delivery
	// durable (the chat turn's enqueue, or the issue rule's input).
	noticeID pgtype.UUID
}

// reportNotice is a watchdog wake kept on the report until it is delivered.
type reportNotice struct {
	Fingerprint string         `json:"fingerprint"`
	Observed    map[string]any `json:"observed"`
}

// clearReportNotice drops a delivered watchdog notice. The fingerprint check
// keeps a newer notice (after a re-arm) that this delivery did not carry.
func clearReportNotice(ctx context.Context, tx pgx.Tx, id pgtype.UUID, fingerprint string) error {
	_, err := tx.Exec(ctx, "UPDATE report_back SET watchdog_notice=NULL WHERE id=$1 AND watchdog_notice->>'fingerprint'=$2", id, fingerprint)
	return err
}

// delegateActivity is what the platform knows about the delegate's work on
// the issue at a watchdog check.
type delegateActivity struct {
	IssueStatus           string `json:"issue_status"`
	ActiveRuns            int64  `json:"active_runs"`
	QueuedRuns            int64  `json:"queued_runs"`
	SubIssueActiveRuns    int64  `json:"sub_issue_active_runs"`
	LastSubIssueRunEndAt  string `json:"last_sub_issue_run_ended_at,omitempty"`
	DelegateWakeups       int64  `json:"delegate_wakeups"`
	LastRunEndedAt        string `json:"last_run_ended_at,omitempty"`
	LastCommentAt         string `json:"last_comment_at,omitempty"`
	LastDelegateCommentAt string `json:"last_delegate_comment_at,omitempty"`
}

func formatOptionalTime(t pgtype.Timestamptz) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339)
}

// readDelegateActivity gathers the watchdog's facts and says whether the
// delegate looks alive, and why.
func readDelegateActivity(ctx context.Context, tx pgx.Tx, r reportRow, window time.Duration, now time.Time) (delegateActivity, bool, string, error) {
	var a delegateActivity
	var lastRun, lastComment, lastDelegateComment, lastChildRun pgtype.Timestamptz
	err := tx.QueryRow(ctx, `SELECT i.status,
			(SELECT count(*) FROM agent_task_queue t WHERE t.issue_id=i.id AND t.status IN ('dispatched','running','waiting_local_directory')),
			(SELECT count(*) FROM agent_task_queue t WHERE t.issue_id=i.id AND t.status IN ('queued','deferred')),
			(SELECT count(*) FROM issue_wakeup w WHERE w.issue_id=i.id AND w.enabled AND w.paused_reason IS NULL
				AND (w.agent_id=$2 OR (i.assignee_type='agent' AND w.agent_id=i.assignee_id))),
			(SELECT max(t.completed_at) FROM agent_task_queue t WHERE t.issue_id=i.id),
			(SELECT max(c.created_at) FROM comment c WHERE c.issue_id=i.id AND c.deleted_at IS NULL),
			(SELECT max(c.created_at) FROM comment c WHERE c.issue_id=i.id AND c.deleted_at IS NULL AND c.author_type='agent'
				AND (c.author_id=$2 OR (i.assignee_type='agent' AND c.author_id=i.assignee_id))),
			(SELECT count(*) FROM agent_task_queue t JOIN issue ch ON ch.id=t.issue_id WHERE ch.parent_issue_id=i.id
				AND t.status IN ('queued','deferred','dispatched','running','waiting_local_directory')),
			(SELECT max(t.completed_at) FROM agent_task_queue t JOIN issue ch ON ch.id=t.issue_id WHERE ch.parent_issue_id=i.id)
		FROM issue i WHERE i.id=$1`, r.IssueID, r.DelegateAgentID).
		Scan(&a.IssueStatus, &a.ActiveRuns, &a.QueuedRuns, &a.DelegateWakeups, &lastRun, &lastComment, &lastDelegateComment, &a.SubIssueActiveRuns, &lastChildRun)
	if err != nil {
		return a, false, "", err
	}
	a.LastRunEndedAt, a.LastCommentAt, a.LastDelegateCommentAt = formatOptionalTime(lastRun), formatOptionalTime(lastComment), formatOptionalTime(lastDelegateComment)
	a.LastSubIssueRunEndAt = formatOptionalTime(lastChildRun)
	since := now.Add(-window)
	switch {
	case a.ActiveRuns > 0:
		return a, true, "a run is active on the issue", nil
	case a.QueuedRuns > 0:
		return a, true, "a run is queued on the issue", nil
	case a.DelegateWakeups > 0:
		return a, true, "the delegate has its own wakeup on the issue", nil
	case lastRun.Valid && lastRun.Time.After(since):
		return a, true, "a run ended within the activity window", nil
	case lastComment.Valid && lastComment.Time.After(since):
		return a, true, "a comment arrived within the activity window", nil
	case a.SubIssueActiveRuns > 0:
		return a, true, "a run is queued or active on a sub-issue", nil
	case lastChildRun.Valid && lastChildRun.Time.After(since):
		return a, true, "a run on a sub-issue ended within the activity window", nil
	}
	return a, false, "", nil
}

// appendWatchdogLog adds an entry to the report's watchdog log, keeping the
// newest reportWatchdogLogKeep.
func appendWatchdogLog(ctx context.Context, tx pgx.Tx, id pgtype.UUID, entry map[string]any) error {
	raw, _ := json.Marshal(entry)
	_, err := tx.Exec(ctx, `UPDATE report_back SET watchdog_log=(
		SELECT COALESCE(jsonb_agg(e ORDER BY n),'[]'::jsonb) FROM (
			SELECT e, n FROM jsonb_array_elements(watchdog_log || jsonb_build_array($2::jsonb)) WITH ORDINALITY AS t(e,n)
			ORDER BY n DESC LIMIT $3) kept) WHERE id=$1`, id, raw, reportWatchdogLogKeep)
	return err
}

// evaluateReport reads a report condition at now, and runs the watchdog when
// it is due. It may write: a quiet extension moves watchdog_at on and logs
// it; a watchdog wake turns the watchdog off until the waiter re-arms it.
func evaluateReport(ctx context.Context, tx pgx.Tx, q *db.Queries, workspaceID pgtype.UUID, raw []byte, now time.Time) (reportState, error) {
	st := reportState{next: now.Add(callbackSafetyPoll)}
	var c reportCondition
	if err := json.Unmarshal(raw, &c); err != nil {
		return st, err
	}
	if c.ReportID == "" {
		return st, nil
	}
	r, err := scanReportRow(tx.QueryRow(ctx, "SELECT "+reportRowColumns+" FROM report_back WHERE id=$1 AND workspace_id=$2 FOR UPDATE", c.ReportID, workspaceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	base := func() map[string]any {
		observed := map[string]any{"report_id": c.ReportID, "issue": c.Identifier, "issue_id": c.IssueID}
		if len(r.Progress) > 2 {
			observed["progress"] = json.RawMessage(r.Progress)
		}
		return observed
	}
	if r.FinalAt.Valid {
		observed := base()
		observed["outcome"] = reportOutcomeReported
		observed[reportObservedWaitEnded] = true
		observed["report"] = reportNote{Status: r.FinalStatus.String, Summary: r.FinalSummary.String, AgentID: uuidOrEmpty(r.FinalAgentID), TaskID: uuidOrEmpty(r.FinalTaskID), ReportedAt: r.FinalAt.Time.UTC().Format(time.RFC3339)}
		st.met, st.ends, st.fingerprint, st.observed = true, true, "report:"+c.ReportID+":final", observed
		return st, nil
	}
	var status string
	err = tx.QueryRow(ctx, "SELECT status FROM issue WHERE id=$1 AND workspace_id=$2", c.IssueID, workspaceID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		observed := base()
		observed["outcome"] = reportOutcomeDeleted
		observed[reportObservedWaitEnded] = true
		if err := stopReportWatchdog(ctx, tx, r.ID); err != nil {
			return st, err
		}
		st.met, st.ends, st.fingerprint, st.observed = true, true, "report:"+c.ReportID+":deleted", observed
		return st, nil
	}
	if err != nil {
		return st, err
	}
	category, err := issuestatus.CategoryWithError(ctx, q, workspaceID, status)
	if err != nil {
		return st, err
	}
	if category == "done" || category == "closed" {
		// The run that closed the issue may still report in its last step.
		var active bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM agent_task_queue WHERE issue_id=$1 AND status IN ('dispatched','running','waiting_local_directory'))", c.IssueID).Scan(&active); err != nil {
			return st, err
		}
		if active {
			st.note = "The delegated issue is closed; waiting for its active run to end before waking with \"closed without report\""
			st.next = now.Add(reportClosingPoll)
			return st, nil
		}
		observed := base()
		observed["outcome"] = reportOutcomeClosed
		observed["issue_status"] = status
		observed[reportObservedWaitEnded] = true
		if err := stopReportWatchdog(ctx, tx, r.ID); err != nil {
			return st, err
		}
		st.met, st.ends, st.fingerprint, st.observed = true, true, "report:"+c.ReportID+":closed", observed
		return st, nil
	}
	if len(r.WatchdogNotice) > 0 {
		// A watchdog wake fired but has not reached the waiter yet (its
		// enqueue failed or was skipped): offer the same notice again.
		var n reportNotice
		if err := json.Unmarshal(r.WatchdogNotice, &n); err != nil {
			return st, err
		}
		if n.Fingerprint != "" {
			st.met, st.fingerprint, st.observed, st.noticeID = true, n.Fingerprint, n.Observed, r.ID
			st.next = now.Add(reportClosingPoll)
			st.note = "A watchdog notice is waiting to be delivered"
			return st, nil
		}
	}
	if !r.WatchdogAt.Valid {
		return st, nil
	}
	if r.WatchdogAt.Time.After(now) {
		if r.WatchdogAt.Time.Before(st.next) {
			st.next = r.WatchdogAt.Time
		}
		if r.WatchdogExtensions > 0 {
			st.note = fmt.Sprintf("Watchdog extended quietly %s; next check %s", reportTimes(int(r.WatchdogExtensions)), r.WatchdogAt.Time.UTC().Format(time.RFC3339))
		}
		return st, nil
	}
	interval := time.Duration(r.WatchdogSeconds.Int32) * time.Second
	window := time.Duration(r.ActivitySeconds.Int32) * time.Second
	if interval <= 0 {
		interval = ReportDefaultWatchdog
	}
	if window <= 0 {
		window = time.Duration(defaultActivitySeconds(int64(interval/time.Second))) * time.Second
	}
	activity, alive, why, err := readDelegateActivity(ctx, tx, r, window, now)
	if err != nil {
		return st, err
	}
	capAt := r.WatchdogStartedAt.Time.Add(reportWatchdogCap)
	if alive && now.Before(capAt) {
		next := r.WatchdogAt.Time
		for !next.After(now) {
			next = next.Add(interval)
		}
		if next.After(capAt) {
			next = capAt
		}
		if _, err = tx.Exec(ctx, "UPDATE report_back SET watchdog_at=$2,watchdog_extensions=watchdog_extensions+1,updated_at=$3 WHERE id=$1", r.ID, next, now); err != nil {
			return st, err
		}
		if err = appendWatchdogLog(ctx, tx, r.ID, map[string]any{"kind": reportWatchdogLogExtended, "at": now.UTC().Format(time.RFC3339), "reason": why, "next": next.UTC().Format(time.RFC3339)}); err != nil {
			return st, err
		}
		st.note = fmt.Sprintf("Watchdog extended quietly %s (%s); next check %s", reportTimes(int(r.WatchdogExtensions)+1), why, next.UTC().Format(time.RFC3339))
		if next.Before(st.next) {
			st.next = next
		}
		return st, nil
	}
	outcome := reportOutcomeStalled
	if alive {
		outcome = reportOutcomeWatchdogCap
	}
	observed := base()
	observed["outcome"] = outcome
	observed["delegate"] = activity
	observed["watchdog"] = map[string]any{"interval": interval.String(), "activity_window": window.String(), "quiet_extensions": r.WatchdogExtensions, "armed_at": formatOptionalTime(r.WatchdogStartedAt)}
	observed["next_step"] = fmt.Sprintf("Nobody has reported yet and the wait stays open: a later report still wakes you. To keep watching, re-arm with `multica report-back watchdog %s`; or nudge, reassign or cancel the delegated issue.", c.ReportID)
	st.met, st.observed, st.noticeID = true, observed, r.ID
	st.fingerprint = fmt.Sprintf("report:%s:watchdog:%d", c.ReportID, r.WatchdogAt.Time.Unix())
	notice, err := json.Marshal(reportNotice{Fingerprint: st.fingerprint, Observed: observed})
	if err != nil {
		return st, err
	}
	// The watchdog is off until re-armed, and the notice stays until the
	// waiter's delivery commits, so a failed enqueue cannot lose it.
	if _, err = tx.Exec(ctx, "UPDATE report_back SET watchdog_at=NULL,watchdog_wakes=watchdog_wakes+1,watchdog_notice=$3,updated_at=$2 WHERE id=$1", r.ID, now, notice); err != nil {
		return st, err
	}
	if err = appendWatchdogLog(ctx, tx, r.ID, map[string]any{"kind": reportWatchdogLogWoke, "at": now.UTC().Format(time.RFC3339), "outcome": outcome}); err != nil {
		return st, err
	}
	return st, nil
}

func uuidOrEmpty(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return util.UUIDToString(id)
}

// describeReportOutcome is one line for a woken chat turn.
func describeReportOutcome(observed map[string]any) string {
	outcome, _ := observed["outcome"].(string)
	issue, _ := observed["issue"].(string)
	switch outcome {
	case reportOutcomeReported:
		status := ""
		if n, ok := observed["report"].(reportNote); ok {
			status = strings.ReplaceAll(n.Status, "_", " ")
		}
		return fmt.Sprintf("The delegate reported back on %s: %s. Its summary is in the observed facts below.", issue, status)
	case reportOutcomeClosed:
		return fmt.Sprintf("%s was closed without a report. Read the issue to see how it ended.", issue)
	case reportOutcomeDeleted:
		return fmt.Sprintf("%s was deleted before anyone reported.", issue)
	case reportOutcomeStalled:
		return fmt.Sprintf("No report yet, and the delegate on %s looks stalled: no run queued or active, no wakeup of its own, and no run or comment within the activity window. The wait stays open.", issue)
	case reportOutcomeWatchdogCap:
		return fmt.Sprintf("No report yet on %s after 14 days of quiet watchdog extensions; the delegate still shows activity. The wait stays open.", issue)
	}
	return ""
}

// reportWaitEnded reports whether an issue rule holds a pending condition.met
// input that ends its report wait, so dispatch turns the rule off with it.
func reportWaitEnded(ctx context.Context, tx pgx.Tx, wakeupID pgtype.UUID) (bool, error) {
	var ended bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL
		AND event_type=$2 AND COALESCE((payload->'observed'->>'wait_ended')::boolean,false))`, wakeupID, wakeupConditionEventType).Scan(&ended)
	return ended, err
}

// issueReportRuleLive reports whether an issue rule still waits for its
// report. A report rule repeats (a watchdog wake leaves it waiting), so a run
// it started does not end it; turning it off, pausing it or its deadline does.
func issueReportRuleLive(w db.IssueWakeup, now time.Time) bool {
	return w.Enabled && !w.DisabledAt.Valid && !w.PausedReason.Valid && (!w.ExpiresAt.Valid || w.ExpiresAt.Time.After(now)) && isReportCondition(w.Condition)
}

func chatReportRuleLive(w db.ChatWakeup, now time.Time) bool {
	return w.Status == "active" && w.ExpiresAt.Time.After(now) && isReportCondition(w.Condition)
}

// ReportBackInput is one call of `multica report-back`.
type ReportBackInput struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

// ReportBackResult says what a report did.
type ReportBackResult struct {
	ReportID   string `json:"report_id"`
	Status     string `json:"status"`
	Final      bool   `json:"final"`
	WakeupKind string `json:"wakeup_kind"`
	WakeupID   string `json:"wakeup_id"`
	// Woke is true when the report woke the waiting rule (a final report).
	Woke bool `json:"woke"`
}

// NormalizeReportStatus accepts the CLI's spelling (needs-decision) as well.
func NormalizeReportStatus(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_")
}

// ReportBackService records reports from delegates and wakes their waiters.
type ReportBackService struct {
	Tasks *TaskService
}

// mayReport reports whether a run may report on r: it runs on the delegated
// issue as the delegate agent recorded when the wait started, or as the
// issue's agent assignee now.
func mayReport(task db.AgentTaskQueue, issueID, delegate pgtype.UUID, assigneeType pgtype.Text, assignee pgtype.UUID) bool {
	if !task.IssueID.Valid || task.IssueID != issueID || !task.AgentID.Valid {
		return false
	}
	return task.AgentID == delegate || (assigneeType.String == "agent" && task.AgentID == assignee)
}

// Report records a progress note or the final report from the delegate's run.
// A final report wakes the waiting rule at once and ends the wait; a progress
// note wakes nobody.
func (s *ReportBackService) Report(ctx context.Context, task db.AgentTaskQueue, reportID pgtype.UUID, in ReportBackInput) (ReportBackResult, error) {
	var out ReportBackResult
	status := NormalizeReportStatus(in.Status)
	switch status {
	case ReportStatusProgress, ReportStatusDone, ReportStatusBlocked, ReportStatusNeedsDecision:
	default:
		return out, fmt.Errorf("%w: status must be done, blocked, needs-decision or progress", ErrReportBackInput)
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		return out, fmt.Errorf("%w: a summary is required: what was done, what is blocking, or the decision needed", ErrReportBackInput)
	}
	if utf8.RuneCountInString(summary) > reportSummaryMax {
		return out, fmt.Errorf("%w: the summary is limited to %d characters; put the detail in a comment on the issue and link it", ErrReportBackInput, reportSummaryMax)
	}
	final := status != ReportStatusProgress
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	var workspaceID, issueID, wakeupID, delegate pgtype.UUID
	var kind string
	var finalAt pgtype.Timestamptz
	err = tx.QueryRow(ctx, "SELECT workspace_id,issue_id,waiter_kind,wakeup_id,delegate_agent_id,final_at FROM report_back WHERE id=$1 FOR UPDATE", reportID).
		Scan(&workspaceID, &issueID, &kind, &wakeupID, &delegate, &finalAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrReportBackNotFound
	}
	if err != nil {
		return out, err
	}
	var issueWorkspace, assignee pgtype.UUID
	var assigneeType pgtype.Text
	err = tx.QueryRow(ctx, "SELECT workspace_id,assignee_type,assignee_id FROM issue WHERE id=$1", issueID).Scan(&issueWorkspace, &assigneeType, &assignee)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrReportBackEnded
	}
	if err != nil {
		return out, err
	}
	if issueWorkspace != workspaceID {
		return out, ErrReportBackNotFound
	}
	if !mayReport(task, issueID, delegate, assigneeType, assignee) {
		return out, ErrReportBackForbidden
	}
	if finalAt.Valid {
		return out, ErrReportBackFinal
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return out, err
	}
	var issueRule db.IssueWakeup
	switch kind {
	case "issue":
		w, err := q.LockIssueWakeup(ctx, wakeupID)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrReportBackEnded
		}
		if err != nil {
			return out, err
		}
		if w.WorkspaceID != workspaceID || !issueReportRuleLive(w, now) {
			return out, ErrReportBackEnded
		}
		issueRule = w
	case "chat":
		w, err := q.LockChatWakeup(ctx, wakeupID)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrReportBackEnded
		}
		if err != nil {
			return out, err
		}
		if w.WorkspaceID != workspaceID || !chatReportRuleLive(w, now) {
			return out, ErrReportBackEnded
		}
	default:
		return out, fmt.Errorf("report: unknown waiter kind %q", kind)
	}
	note := reportNote{Status: status, Summary: summary, AgentID: util.UUIDToString(task.AgentID), TaskID: util.UUIDToString(task.ID), ReportedAt: now.UTC().Format(time.RFC3339)}
	if !final {
		raw, _ := json.Marshal(note)
		if _, err = tx.Exec(ctx, `UPDATE report_back SET updated_at=$2, progress=(
			SELECT COALESCE(jsonb_agg(e ORDER BY n),'[]'::jsonb) FROM (
				SELECT e, n FROM jsonb_array_elements(progress || jsonb_build_array($3::jsonb)) WITH ORDINALITY AS t(e,n)
				ORDER BY n DESC LIMIT $4) kept) WHERE id=$1`, reportID, now, raw, reportProgressKeep); err != nil {
			return out, err
		}
	} else {
		// The final report also ends the watchdog: it never fires after one.
		if _, err = tx.Exec(ctx, "UPDATE report_back SET final_status=$2,final_summary=$3,final_agent_id=$4,final_task_id=$5,final_at=$6,updated_at=$6,watchdog_at=NULL,watchdog_notice=NULL WHERE id=$1",
			reportID, status, summary, task.AgentID, task.ID, now); err != nil {
			return out, err
		}
		switch kind {
		case "issue":
			hint, _ := json.Marshal(map[string]any{"report_id": util.UUIDToString(reportID)})
			if _, err = q.RecordWakeupReceipt(ctx, db.RecordWakeupReceiptParams{ID: dbid.NewV7(), WakeupID: issueRule.ID, Revision: issueRule.Revision, EventKey: "report:" + util.UUIDToString(reportID), EventType: reportHintType, Payload: hint}); err != nil {
				return out, err
			}
		case "chat":
			if _, err = tx.Exec(ctx, "UPDATE chat_wakeup SET next_eval_at=$2 WHERE id=$1", wakeupID, now); err != nil {
				return out, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	out = ReportBackResult{ReportID: util.UUIDToString(reportID), Status: status, Final: final, WakeupKind: kind, WakeupID: util.UUIDToString(wakeupID), Woke: final}
	if final {
		s.wake(ctx, kind, issueRule, wakeupID)
	}
	return out, nil
}

// wake evaluates a waiting rule now rather than on the next scheduler pass,
// which retries if this attempt loses a lock race. The change that should
// wake it is already committed.
func (s *ReportBackService) wake(ctx context.Context, kind string, issueRule db.IssueWakeup, wakeupID pgtype.UUID) {
	switch kind {
	case "issue":
		issues := IssueWakeupService{Tasks: s.Tasks}
		_ = issues.dispatch(context.WithoutCancel(ctx), issueRule)
	case "chat":
		chats := ChatWakeupService{Tasks: s.Tasks}
		_, _ = chats.process(context.WithoutCancel(ctx), wakeupID)
	}
}

// ReportBackCaller is who calls a waiter-side or read endpoint: an agent run
// (Task set) or a person (Member set).
type ReportBackCaller struct {
	Task   *db.AgentTaskQueue
	Member pgtype.UUID
}

// WatchdogInput re-arms a report's watchdog. Zero keeps the report's current
// interval or window.
type WatchdogInput struct {
	WatchdogSeconds int64 `json:"watchdog_seconds"`
	ActivitySeconds int64 `json:"activity_seconds"`
}

// isWaiter reports whether the caller is the waiting side of a report: a run
// on the waiting issue or in the waiting chat, or the person the waiting rule
// belongs to.
func isWaiter(ctx context.Context, tx pgx.Tx, caller ReportBackCaller, kind string, wakeupID pgtype.UUID) (bool, error) {
	var anchor, owner pgtype.UUID
	var sql string
	switch kind {
	case "issue":
		sql = "SELECT issue_id,created_by FROM issue_wakeup WHERE id=$1"
	case "chat":
		sql = "SELECT chat_session_id,requester_id FROM chat_wakeup WHERE id=$1"
	default:
		return false, nil
	}
	err := tx.QueryRow(ctx, sql, wakeupID).Scan(&anchor, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if caller.Task != nil {
		if kind == "issue" {
			return caller.Task.IssueID.Valid && caller.Task.IssueID == anchor, nil
		}
		return caller.Task.ChatSessionID.Valid && caller.Task.ChatSessionID == anchor, nil
	}
	return caller.Member.Valid && caller.Member == owner, nil
}

// RearmWatchdog starts the watchdog again from now for the waiting side, for
// example after a stall wake, with the report's interval and window unless
// new ones are given. The report ID and its wait are unchanged.
func (s *ReportBackService) RearmWatchdog(ctx context.Context, workspaceID pgtype.UUID, caller ReportBackCaller, reportID pgtype.UUID, in WatchdogInput) (ReportBackView, error) {
	var view ReportBackView
	inRange := func(sec int64) bool {
		d := time.Duration(sec) * time.Second
		return d >= reportWatchdogMin && d <= reportWatchdogMax
	}
	if (in.WatchdogSeconds != 0 && !inRange(in.WatchdogSeconds)) || (in.ActivitySeconds != 0 && !inRange(in.ActivitySeconds)) {
		return view, fmt.Errorf("%w: the watchdog interval and activity window must be between 5 minutes and 7 days", ErrReportBackInput)
	}
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return view, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	var kind string
	var wakeupID pgtype.UUID
	var finalAt pgtype.Timestamptz
	var watchdog, activity pgtype.Int4
	err = tx.QueryRow(ctx, "SELECT waiter_kind,wakeup_id,final_at,watchdog_seconds,activity_seconds FROM report_back WHERE id=$1 AND workspace_id=$2 FOR UPDATE", reportID, workspaceID).
		Scan(&kind, &wakeupID, &finalAt, &watchdog, &activity)
	if errors.Is(err, pgx.ErrNoRows) {
		return view, ErrReportBackNotFound
	}
	if err != nil {
		return view, err
	}
	ok, err := isWaiter(ctx, tx, caller, kind, wakeupID)
	if err != nil {
		return view, err
	}
	if !ok {
		return view, ErrReportBackWaiterOnly
	}
	if finalAt.Valid {
		return view, ErrReportBackFinal
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return view, err
	}
	interval := int64(watchdog.Int32)
	if in.WatchdogSeconds != 0 {
		interval = in.WatchdogSeconds
	}
	if interval <= 0 {
		interval = int64(ReportDefaultWatchdog / time.Second)
	}
	window := int64(activity.Int32)
	if in.ActivitySeconds != 0 {
		window = in.ActivitySeconds
	}
	if window <= 0 {
		window = defaultActivitySeconds(interval)
	}
	at := now.Add(time.Duration(interval) * time.Second)
	switch kind {
	case "issue":
		w, err := q.LockIssueWakeup(ctx, wakeupID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !issueReportRuleLive(w, now)) {
			return view, ErrReportBackEnded
		}
		if err != nil {
			return view, err
		}
		if _, err = tx.Exec(ctx, "UPDATE issue_wakeup SET next_fire_at=LEAST(COALESCE(next_fire_at,$2),$2) WHERE id=$1", wakeupID, at); err != nil {
			return view, err
		}
	case "chat":
		w, err := q.LockChatWakeup(ctx, wakeupID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !chatReportRuleLive(w, now)) {
			return view, ErrReportBackEnded
		}
		if err != nil {
			return view, err
		}
		if _, err = tx.Exec(ctx, "UPDATE chat_wakeup SET next_eval_at=LEAST(next_eval_at,$2) WHERE id=$1", wakeupID, at); err != nil {
			return view, err
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE report_back SET watchdog_seconds=$2,activity_seconds=$3,watchdog_at=$4,watchdog_started_at=$5,watchdog_extensions=0,watchdog_notice=NULL,updated_at=$5 WHERE id=$1",
		reportID, interval, window, at, now); err != nil {
		return view, err
	}
	if err = appendWatchdogLog(ctx, tx, reportID, map[string]any{"kind": reportWatchdogLogArmed, "at": now.UTC().Format(time.RFC3339), "next": at.UTC().Format(time.RFC3339)}); err != nil {
		return view, err
	}
	if view, err = loadReportView(ctx, tx, reportID); err != nil {
		return view, err
	}
	return view, tx.Commit(ctx)
}

// ReportBackView is a report as `multica report-back get` shows it.
type ReportBackView struct {
	ID                 string          `json:"id"`
	IssueID            string          `json:"issue_id"`
	WaiterKind         string          `json:"waiter_kind"`
	WakeupID           string          `json:"wakeup_id"`
	DelegateAgentID    string          `json:"delegate_agent_id,omitempty"`
	FinalStatus        string          `json:"final_status,omitempty"`
	FinalSummary       string          `json:"final_summary,omitempty"`
	FinalAt            string          `json:"final_at,omitempty"`
	Progress           json.RawMessage `json:"progress"`
	WatchdogSeconds    int32           `json:"watchdog_seconds,omitempty"`
	ActivitySeconds    int32           `json:"activity_seconds,omitempty"`
	WatchdogAt         string          `json:"watchdog_at,omitempty"`
	WatchdogStartedAt  string          `json:"watchdog_started_at,omitempty"`
	WatchdogExtensions int32           `json:"watchdog_extensions"`
	WatchdogWakes      int32           `json:"watchdog_wakes"`
	WatchdogLog        json.RawMessage `json:"watchdog_log"`
	CreatedAt          string          `json:"created_at"`
}

func loadReportView(ctx context.Context, tx pgx.Tx, id pgtype.UUID) (ReportBackView, error) {
	var v ReportBackView
	var rid, issueID, wakeupID, delegate pgtype.UUID
	var finalStatus, finalSummary pgtype.Text
	var finalAt, watchdogAt, startedAt, created pgtype.Timestamptz
	var watchdog, activity pgtype.Int4
	var progress, log []byte
	err := tx.QueryRow(ctx, `SELECT id,issue_id,waiter_kind,wakeup_id,delegate_agent_id,final_status,final_summary,final_at,progress,
			watchdog_seconds,activity_seconds,watchdog_at,watchdog_started_at,watchdog_extensions,watchdog_wakes,watchdog_log,created_at
		FROM report_back WHERE id=$1`, id).Scan(&rid, &issueID, &v.WaiterKind, &wakeupID, &delegate, &finalStatus, &finalSummary, &finalAt, &progress,
		&watchdog, &activity, &watchdogAt, &startedAt, &v.WatchdogExtensions, &v.WatchdogWakes, &log, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrReportBackNotFound
	}
	if err != nil {
		return v, err
	}
	v.ID, v.IssueID, v.WakeupID, v.DelegateAgentID = util.UUIDToString(rid), util.UUIDToString(issueID), util.UUIDToString(wakeupID), uuidOrEmpty(delegate)
	v.FinalStatus, v.FinalSummary, v.FinalAt = finalStatus.String, finalSummary.String, formatOptionalTime(finalAt)
	v.Progress, v.WatchdogLog = json.RawMessage(progress), json.RawMessage(log)
	v.WatchdogSeconds, v.ActivitySeconds = watchdog.Int32, activity.Int32
	v.WatchdogAt, v.WatchdogStartedAt, v.CreatedAt = formatOptionalTime(watchdogAt), formatOptionalTime(startedAt), formatOptionalTime(created)
	return v, nil
}

// Get returns a report to its waiting side or its delegate.
func (s *ReportBackService) Get(ctx context.Context, workspaceID pgtype.UUID, caller ReportBackCaller, reportID pgtype.UUID) (ReportBackView, error) {
	var view ReportBackView
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return view, err
	}
	defer tx.Rollback(ctx)
	var kind string
	var issueID, wakeupID, delegate, assignee pgtype.UUID
	var assigneeType pgtype.Text
	err = tx.QueryRow(ctx, `SELECT r.waiter_kind,r.issue_id,r.wakeup_id,r.delegate_agent_id,i.assignee_type,i.assignee_id
		FROM report_back r LEFT JOIN issue i ON i.id=r.issue_id WHERE r.id=$1 AND r.workspace_id=$2`, reportID, workspaceID).
		Scan(&kind, &issueID, &wakeupID, &delegate, &assigneeType, &assignee)
	if errors.Is(err, pgx.ErrNoRows) {
		return view, ErrReportBackNotFound
	}
	if err != nil {
		return view, err
	}
	ok, err := isWaiter(ctx, tx, caller, kind, wakeupID)
	if err != nil {
		return view, err
	}
	if !ok && !(caller.Task != nil && mayReport(*caller.Task, issueID, delegate, assigneeType, assignee)) {
		return view, ErrReportBackForbidden
	}
	return loadReportView(ctx, tx, reportID)
}

// PendingReport is a report a delegate's run on an issue still owes.
type PendingReport struct {
	ID         string    `json:"id"`
	Waiter     string    `json:"waiter"`
	Title      string    `json:"title,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	Progress   int       `json:"progress_notes"`
	WatchdogAt string    `json:"watchdog_at,omitempty"`
}

// PendingReports lists the reports still owed on an issue whose waiting rule
// is live, for the notice in the delegate's run. agentID limits them to the
// reports that agent may make.
func PendingReports(ctx context.Context, q db.DBTX, issueID, agentID pgtype.UUID) ([]PendingReport, error) {
	rows, err := q.Query(ctx, `SELECT r.id, r.created_at, jsonb_array_length(r.progress), r.watchdog_at,
			CASE r.waiter_kind
			  WHEN 'issue' THEN COALESCE((SELECT ws.issue_prefix||'-'||i.number FROM issue i JOIN workspace ws ON ws.id=i.workspace_id WHERE i.id=iw.issue_id),'an issue')
			    ||' ('||COALESCE((SELECT a.name FROM agent a WHERE a.id=iw.agent_id),'an agent')||')'
			  ELSE 'a chat with '||COALESCE((SELECT a.name FROM agent a WHERE a.id=cw.agent_id),'an agent')
			    ||COALESCE(' for '||(SELECT u.name FROM "user" u WHERE u.id=cw.requester_id),'')
			END,
			COALESCE(cw.title,'')
		FROM report_back r
		JOIN issue di ON di.id=r.issue_id
		LEFT JOIN issue_wakeup iw ON r.waiter_kind='issue' AND iw.id=r.wakeup_id
		LEFT JOIN chat_wakeup cw ON r.waiter_kind='chat' AND cw.id=r.wakeup_id
		WHERE r.issue_id=$1 AND r.final_at IS NULL
		  AND ((r.waiter_kind='issue' AND iw.enabled AND iw.paused_reason IS NULL AND (iw.expires_at IS NULL OR iw.expires_at>now()))
		    OR (r.waiter_kind='chat' AND cw.status='active' AND cw.expires_at>now()))
		  AND (r.delegate_agent_id=$2 OR (di.assignee_type='agent' AND di.assignee_id=$2))
		ORDER BY r.created_at`, issueID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingReport
	for rows.Next() {
		var id pgtype.UUID
		var created, watchdogAt pgtype.Timestamptz
		var p PendingReport
		var progress int32
		if err = rows.Scan(&id, &created, &progress, &watchdogAt, &p.Waiter, &p.Title); err != nil {
			return nil, err
		}
		p.ID, p.CreatedAt, p.Progress, p.WatchdogAt = util.UUIDToString(id), created.Time, int(progress), formatOptionalTime(watchdogAt)
		out = append(out, p)
	}
	return out, rows.Err()
}

// sweepReportBacks deletes reports finished more than a week ago and those
// whose waiting rule is gone or ended more than a week ago.
func sweepReportBacks(ctx context.Context, tx pgx.Tx, cutoff time.Time) error {
	_, err := tx.Exec(ctx, `DELETE FROM report_back r WHERE r.updated_at < $1 AND (
		r.final_at IS NOT NULL
		OR (r.waiter_kind='issue' AND NOT EXISTS (SELECT 1 FROM issue_wakeup w WHERE w.id=r.wakeup_id AND w.enabled))
		OR (r.waiter_kind='chat' AND NOT EXISTS (SELECT 1 FROM chat_wakeup w WHERE w.id=r.wakeup_id AND w.status='active')))`, cutoff)
	return err
}

// reportTimes reads "once", "2 times", ... for the watchdog's notes.
func reportTimes(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// stopReportWatchdog clears the next watchdog check once the wait has ended
// for a reason other than the final report, which clears it itself.
func stopReportWatchdog(ctx context.Context, tx pgx.Tx, id pgtype.UUID) error {
	_, err := tx.Exec(ctx, "UPDATE report_back SET watchdog_at=NULL, watchdog_notice=NULL, updated_at=now() WHERE id=$1 AND (watchdog_at IS NOT NULL OR watchdog_notice IS NOT NULL)", id)
	return err
}
