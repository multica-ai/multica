package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// reportFixture is an issue rule on the waiting issue that waits for a report
// on a second, delegated issue assigned to a delegate agent.
type reportFixture struct {
	f        principalFixture
	s        *IssueWakeupService
	waiting  pgtype.UUID
	waiter   string
	issue    string // the delegated issue
	delegate string
	reports  *ReportBackService
}

func newReportFixture(t *testing.T) reportFixture {
	t.Helper()
	f, s, waiting, waiter := conditionFixture(t)
	delegate := f.privateAgentOwnedBy(t, f.UserID, "delegate")
	issue := f.Issue(t, "Delegated work", testutil.Cols{"assignee_type": "agent", "assignee_id": delegate})
	f.Cleanup(t, "DELETE FROM report_back WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", issue)
	return reportFixture{f: f, s: s, waiting: waiting, waiter: waiter, issue: issue, delegate: delegate, reports: &ReportBackService{Tasks: s.Tasks}}
}

func (r reportFixture) rule(t *testing.T, extra map[string]any) (db.IssueWakeup, pgtype.UUID) {
	t.Helper()
	c := map[string]any{"type": "report", "issue_id": r.issue}
	for k, v := range extra {
		c[k] = v
	}
	w := wakeCreate(t, r.f, r.s, r.waiting, WakeupInput{AgentID: r.waiter, Kind: "event", Instruction: "Read the delegate's report", Condition: condition(t, c)})
	var stored WakeupCondition
	if err := json.Unmarshal(w.Condition, &stored); err != nil || stored.ReportID == "" {
		t.Fatalf("stored condition = %s (%v)", w.Condition, err)
	}
	return w, parseTestUUID(t, stored.ReportID)
}

// run is a run of agent on issue with the given status.
func (r reportFixture) run(t *testing.T, agent, issue, status string) db.AgentTaskQueue {
	t.Helper()
	id := r.f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": status, "runtime_id": testutil.Raw(fmt.Sprintf("(SELECT runtime_id FROM agent WHERE id='%s')", agent))})
	task, err := r.f.q.GetAgentTask(context.Background(), parseTestUUID(t, id))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func (r reportFixture) report(t *testing.T, task db.AgentTaskQueue, id pgtype.UUID, status, summary string) (ReportBackResult, error) {
	t.Helper()
	return r.reports.Report(context.Background(), task, id, ReportBackInput{Status: status, Summary: summary})
}

func (r reportFixture) note(t *testing.T, w db.IssueWakeup) string {
	t.Helper()
	after, err := r.f.q.LocklessWakeup(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := r.f.q.GetAgentTask(context.Background(), after.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	return task.HandoffNote.String
}

// The waiter sleeps through the delegate's runs ending, status changes and
// progress notes, and wakes once, at once, when the delegate reports final.
// Only the delegate's run on the delegated issue may report.
func TestReportBackFinalReportWakesTheWaitingIssueOnce(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, nil)

	// A run on the delegated issue ends without reporting: no wake.
	r.run(t, r.delegate, r.issue, "completed")
	r.f.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", r.issue)
	got := wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 0 {
		t.Fatalf("report rule started %d runs without a report", n)
	}
	if !got.Enabled || !got.NextFireAt.Valid || time.Until(got.NextFireAt.Time) < 5*time.Minute {
		t.Fatalf("report rule polls too often or ended: %+v", got)
	}

	live := r.run(t, r.delegate, r.issue, "running")
	pending, err := PendingReports(context.Background(), sharedTestPool(t), parseTestUUID(t, r.issue), live.AgentID)
	if err != nil || len(pending) != 1 || pending[0].ID != util.UUIDToString(id) {
		t.Fatalf("pending for the delegate = %+v (%v)", pending, err)
	}
	if others, _ := PendingReports(context.Background(), sharedTestPool(t), parseTestUUID(t, r.issue), parseTestUUID(t, r.waiter)); len(others) != 0 {
		t.Fatalf("another agent is told of the report: %+v", others)
	}

	// Progress is stored and wakes nobody.
	res, err := r.report(t, live, id, "progress", "Half the tests pass")
	if err != nil || res.Final || res.Woke {
		t.Fatalf("progress = %+v (%v)", res, err)
	}
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 0 {
		t.Fatalf("progress woke the waiter: %d runs", n)
	}

	// Wrong callers are refused and record nothing.
	stranger := r.run(t, r.waiter, r.issue, "running")
	if _, err := r.report(t, stranger, id, "done", "x"); !errors.Is(err, ErrReportBackForbidden) {
		t.Fatalf("another agent on the issue: err = %v", err)
	}
	elsewhere := r.run(t, r.delegate, util.UUIDToString(r.waiting), "running")
	if _, err := r.report(t, elsewhere, id, "done", "x"); !errors.Is(err, ErrReportBackForbidden) {
		t.Fatalf("the delegate on another issue: err = %v", err)
	}
	if _, err := r.report(t, live, id, "finished", "x"); !errors.Is(err, ErrReportBackInput) {
		t.Fatalf("bad status: err = %v", err)
	}
	if _, err := r.report(t, live, id, "done", "  "); !errors.Is(err, ErrReportBackInput) {
		t.Fatalf("empty summary: err = %v", err)
	}

	// The final report wakes the waiter at once, without a scheduler pass.
	res, err = r.report(t, live, id, "needs-decision", "Pick option B or C; B is cheaper")
	if err != nil || !res.Final || !res.Woke || res.Status != ReportStatusNeedsDecision {
		t.Fatalf("final = %+v (%v)", res, err)
	}
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("final report started %d runs, want 1", n)
	}
	note := r.note(t, w)
	for _, want := range []string{`"outcome":"reported"`, `"status":"needs_decision"`, "Pick option B or C", "Half the tests pass"} {
		if !strings.Contains(note, want) {
			t.Fatalf("trigger facts lack %q:\n%s", want, note)
		}
	}
	after, _ := r.f.q.LocklessWakeup(context.Background(), w.ID)
	if after.Enabled {
		t.Fatal("the final report must end the rule")
	}
	if _, err := r.report(t, live, id, "done", "again"); !errors.Is(err, ErrReportBackFinal) {
		t.Fatalf("second final: err = %v", err)
	}
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("woke again after the final report: %d runs", n)
	}
	if left, _ := PendingReports(context.Background(), sharedTestPool(t), parseTestUUID(t, r.issue), live.AgentID); len(left) != 0 {
		t.Fatalf("still pending after the final report: %+v", left)
	}
}

// Closing the delegated issue without a report wakes the waiter once with
// "closed without report", but not while the run that closed it is still
// going: that run may report in its last step.
func TestReportBackClosedWithoutReportWakesOnce(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, nil)
	live := r.run(t, r.delegate, r.issue, "running")
	r.f.Exec(t, "UPDATE issue SET status='cancelled' WHERE id=$1", r.issue)
	if n := r.f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND event_type='report.issue_status' AND processed_at IS NULL", w.ID); n != 1 {
		t.Fatalf("the status change left %d hints, want 1", n)
	}
	got := wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 0 {
		t.Fatal("woke while the closing run was still active")
	}
	if !strings.Contains(got.LastError.String, "waiting for its active run to end") || time.Until(got.NextFireAt.Time) > time.Minute {
		t.Fatalf("closing wait: %q next %v", got.LastError.String, got.NextFireAt.Time)
	}
	r.f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", live.ID)
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("closed issue woke %d times, want 1", n)
	}
	if n := r.f.Count(t, "SELECT count(*) FROM report_back WHERE id=$1 AND watchdog_at IS NOT NULL", id); n != 0 {
		t.Fatal("the watchdog stayed armed after the wait ended")
	}
	if note := r.note(t, w); !strings.Contains(note, `"outcome":"closed_without_report"`) || !strings.Contains(note, `"issue_status":"cancelled"`) {
		t.Fatalf("trigger facts:\n%s", note)
	}
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("closed issue woke again: %d", n)
	}
	if _, err := r.report(t, live, id, "done", "late"); !errors.Is(err, ErrReportBackEnded) {
		t.Fatalf("report after the wait ended: err = %v", err)
	}
}

// The watchdog is a database check: while the delegate shows activity it
// moves itself on and logs that, starting no run. Finding the delegate idle
// wakes the waiter once with the facts, leaves the wait open, and a report
// that comes later still wakes it. Re-arming keeps the report ID.
func TestReportBackWatchdogExtendsQuietlyThenWakesOnceForAStall(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, map[string]any{"watchdog_seconds": 3600, "activity_seconds": 1800})
	due := func() { r.f.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second' WHERE id=$1", id) }

	// Alive: a run is active on the delegated issue.
	active := r.run(t, r.delegate, r.issue, "running")
	for i := 1; i <= 3; i++ {
		due()
		got := wakeTick(t, r.f, r.s, w.ID)
		if n := wakeRuns(t, r.f, w.ID); n != 0 {
			t.Fatalf("an active delegate woke the waiter (%d runs)", n)
		}
		if !strings.Contains(got.LastError.String, "Watchdog extended quietly") {
			t.Fatalf("extension %d not shown on the rule: %q", i, got.LastError.String)
		}
	}
	if n := r.f.Count(t, "SELECT watchdog_extensions FROM report_back WHERE id=$1", id); n != 3 {
		t.Fatalf("extensions = %d, want 3", n)
	}
	// Alive: a comment within the activity window.
	r.f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now()-interval '2 hours' WHERE id=$1", active.ID)
	r.f.Comment(t, r.issue, "still on it")
	due()
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 0 {
		t.Fatal("a recent comment counts as activity")
	}

	// Stalled: nothing in the window, no run, no wakeup of its own.
	r.f.Exec(t, "UPDATE comment SET created_at=now()-interval '2 hours' WHERE issue_id=$1", r.issue)
	due()
	got := wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("stall woke %d times, want 1", n)
	}
	note := r.note(t, w)
	for _, want := range []string{`"outcome":"no_report_stalled"`, `"active_runs":0`, `"last_run_ended_at"`, `"quiet_extensions":4`, "multica report-back watchdog"} {
		if !strings.Contains(note, want) {
			t.Fatalf("stall facts lack %q:\n%s", want, note)
		}
	}
	if !got.Enabled {
		t.Fatal("a stall wake must leave the wait open")
	}
	// The watchdog is off until re-armed: more checks wake nobody.
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("a second stall wake without re-arming: %d runs", n)
	}

	// Re-arm from the waiting side; the delegate may not.
	waiterTask := r.run(t, r.waiter, util.UUIDToString(r.waiting), "running")
	if _, err := r.reports.RearmWatchdog(context.Background(), w.WorkspaceID, ReportBackCaller{Task: &active}, id, WatchdogInput{}); !errors.Is(err, ErrReportBackWaiterOnly) {
		t.Fatalf("delegate re-arming: err = %v", err)
	}
	view, err := r.reports.RearmWatchdog(context.Background(), w.WorkspaceID, ReportBackCaller{Task: &waiterTask}, id, WatchdogInput{WatchdogSeconds: 7200})
	if err != nil || view.WatchdogAt == "" || view.WatchdogSeconds != 7200 || view.WatchdogExtensions != 0 {
		t.Fatalf("re-arm = %+v (%v)", view, err)
	}

	// The report arrives after the watchdog fired (and its run finished): it
	// still wakes the waiter.
	r.f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE context->>'wakeup_id'=$1", util.UUIDToString(w.ID))
	late := r.run(t, r.delegate, r.issue, "running")
	if _, err := r.report(t, late, id, "done", "Shipped after all"); err != nil {
		t.Fatal(err)
	}
	if n := wakeRuns(t, r.f, w.ID); n != 2 {
		t.Fatalf("the late report started %d runs in total, want 2", n)
	}
	if after, _ := r.f.q.LocklessWakeup(context.Background(), w.ID); after.Enabled {
		t.Fatal("the final report must end the rule")
	}
	if n := r.f.Count(t, "SELECT count(*) FROM report_back WHERE id=$1 AND watchdog_at IS NULL", id); n != 1 {
		t.Fatal("the final report must turn the watchdog off")
	}
	view, err = r.reports.Get(context.Background(), w.WorkspaceID, ReportBackCaller{Task: &late}, id)
	if err != nil || view.FinalStatus != "done" || view.WatchdogWakes != 1 || !strings.Contains(string(view.WatchdogLog), `"extended"`) {
		t.Fatalf("view = %+v (%v)", view, err)
	}
}

// Quiet extensions stop at 14 days from arming: then the waiter is woken once
// even though the delegate still looks busy.
func TestReportBackWatchdogCapWakesOnce(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, map[string]any{"watchdog_seconds": 3600})
	r.run(t, r.delegate, r.issue, "running")
	r.f.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second', watchdog_started_at=now()-interval '15 days' WHERE id=$1", id)
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("cap woke %d times, want 1", n)
	}
	if note := r.note(t, w); !strings.Contains(note, `"outcome":"no_report_watchdog_cap"`) {
		t.Fatalf("cap facts:\n%s", note)
	}
}

// A report wait has no deadline unless one is given, and the watchdog's
// tuning is validated.
func TestReportBackConditionValidation(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, nil)
	if w.ExpiresAt.Valid {
		t.Fatalf("a report rule has no deadline by default: %v", w.ExpiresAt.Time)
	}
	if n := r.f.Count(t, "SELECT watchdog_seconds FROM report_back WHERE id=$1", id); n != int(ReportDefaultWatchdog/time.Second) {
		t.Fatalf("default watchdog = %ds", n)
	}
	if n := r.f.Count(t, "SELECT activity_seconds FROM report_back WHERE id=$1", id); n != 2*int(ReportDefaultWatchdog/time.Second) {
		t.Fatalf("default activity window = %ds, want twice the interval", n)
	}
	off, offID := r.rule(t, map[string]any{"watchdog_seconds": -1})
	_ = off
	if n := r.f.Count(t, "SELECT count(*) FROM report_back WHERE id=$1 AND watchdog_at IS NULL AND watchdog_seconds IS NULL", offID); n != 1 {
		t.Fatal("--watchdog off must store no watchdog")
	}
	for name, c := range map[string]map[string]any{
		"same issue":      {"type": "report", "issue_id": util.UUIDToString(r.waiting)},
		"client id":       {"type": "report", "issue_id": r.issue, "report_id": util.UUIDToString(id)},
		"short watchdog":  {"type": "report", "issue_id": r.issue, "watchdog_seconds": 60},
		"long window":     {"type": "report", "issue_id": r.issue, "activity_seconds": 30 * 86400},
		"window, no dog":  {"type": "report", "issue_id": r.issue, "watchdog_seconds": -1, "activity_seconds": 3600},
		"not an issue id": {"type": "report", "issue_id": "MUL-1"},
	} {
		in := WakeupInput{AgentID: r.waiter, Kind: "event", Instruction: "x", Condition: condition(t, c)}
		if _, err := r.s.Create(context.Background(), r.waiting, parseTestUUID(t, r.f.UserID), pgtype.UUID{}, in); !errors.Is(err, ErrWakeupInput) {
			t.Errorf("%s: err = %v, want an input error", name, err)
		}
	}
	edit := WakeupInput{AgentID: r.waiter, Kind: "event", Instruction: "y", Condition: condition(t, map[string]any{"type": "report", "issue_id": r.issue})}
	if _, err := r.s.Save(context.Background(), r.waiting, parseTestUUID(t, r.f.UserID), pgtype.UUID{}, w.ID, edit); !errors.Is(err, ErrWakeupInput) {
		t.Errorf("editing a report rule: err = %v", err)
	}
}

// A chat waits for a report for up to a year; a stall wake keeps it waiting,
// and the final report wakes it with the summary and ends it.
func TestReportBackWakesAChat(t *testing.T) {
	c := newChatWakeupFixture(t)
	c.fx.Exec(t, "UPDATE workspace SET issue_prefix='WK' WHERE id=$1", c.fx.WorkspaceID)
	runtime := c.fx.Runtime(t, "Delegate runtime")
	delegate := c.fx.Agent(t, "Delegate", runtime)
	issue := c.fx.Issue(t, "Delegated from a chat", testutil.Cols{"assignee_type": "agent", "assignee_id": delegate})
	t.Cleanup(func() {
		c.fx.Exec(t, "DELETE FROM report_back WHERE issue_id=$1", issue)
		c.fx.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	})
	cond, _ := json.Marshal(map[string]any{"type": "report", "issue_id": issue, "watchdog_seconds": 3600})
	c.at(time.Now())
	w := c.create(t, ChatWakeupInput{Title: "Delegated build", Condition: cond})
	if d := time.Until(w.ExpiresAt.Time); d < 360*24*time.Hour {
		t.Fatalf("a chat report wait ends in %v, want about a year", d)
	}
	var stored ChatWakeupCondition
	if err := json.Unmarshal(w.Condition, &stored); err != nil || stored.ReportID == "" {
		t.Fatalf("stored condition = %s", w.Condition)
	}
	id := util.MustParseUUID(stored.ReportID)
	if got := c.process(t, w.ID); got.Status != "active" || got.LastTaskID.Valid {
		t.Fatalf("fired before a report: %+v", got)
	}

	// Stall: the watchdog is due and nothing happened on the issue.
	c.fx.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second' WHERE id=$1", id)
	c.fx.Exec(t, "UPDATE chat_wakeup SET next_eval_at=now()-interval '1 second' WHERE id=$1", w.ID)
	c.at(time.Now())
	got := c.process(t, w.ID)
	if got.Status != "active" || !got.LastTaskID.Valid {
		t.Fatalf("a stall wake must start a turn and keep the wakeup: %+v", got)
	}
	_, input := c.turn(t, got)
	if !strings.Contains(input.Content, "looks stalled") || !strings.Contains(input.Content, "no_report_stalled") {
		t.Fatalf("stall turn input:\n%s", input.Content)
	}
	stallTurn := got.LastTaskID
	c.fx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", stallTurn)
	if again := c.process(t, w.ID); again.LastTaskID != stallTurn {
		t.Fatal("a second stall turn without re-arming")
	}

	taskID := c.fx.Task(t, delegate, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	task, _ := c.q.GetAgentTask(context.Background(), util.MustParseUUID(taskID))
	reports := ReportBackService{Tasks: c.svc.Tasks}
	if _, err := reports.Report(context.Background(), task, id, ReportBackInput{Status: "done", Summary: "Build is green; artifacts uploaded"}); err != nil {
		t.Fatal(err)
	}
	final, err := c.q.GetChatWakeup(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != "fired" || final.LastTaskID == stallTurn {
		t.Fatalf("after the report: %+v", final)
	}
	_, input = c.turn(t, final)
	if !strings.Contains(input.Content, "reported back on WK-") || !strings.Contains(input.Content, "Build is green") {
		t.Fatalf("report turn input:\n%s", input.Content)
	}
	if _, err := c.svc.Update(context.Background(), c.source, w.ID, ChatWakeupInput{Title: "x", Instruction: "y", Condition: cond}); err == nil {
		t.Fatal("a report wakeup must not be edited")
	}
}

// Work on a sub-issue counts as the delegate being active on its parent.
func TestReportBackWatchdogCountsSubIssueWork(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, map[string]any{"watchdog_seconds": 3600})
	child := r.f.Issue(t, "Sub-issue", testutil.Cols{"parent_issue_id": r.issue})
	r.f.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", child)
	r.run(t, r.delegate, child, "running")
	r.f.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second' WHERE id=$1", id)
	got := wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 0 {
		t.Fatal("a run on a sub-issue must count as activity")
	}
	if !strings.Contains(got.LastError.String, "sub-issue") {
		t.Fatalf("extension reason: %q", got.LastError.String)
	}
}

// An issue rule evaluates its report and enqueues the waiter's run in one
// dispatch transaction, and a watchdog notice lives on the report until that
// commits: a failed dispatch leaves the stall to be found again, and the
// next tick wakes the waiter exactly once.
func TestReportBackIssueWatchdogSurvivesAFailedDispatch(t *testing.T) {
	r := newReportFixture(t)
	w, id := r.rule(t, map[string]any{"watchdog_seconds": 3600})
	r.f.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second' WHERE id=$1", id)
	r.f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
	prev, err := r.f.q.LocklessWakeup(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	starter := r.s.Tasks.TxStarter
	r.s.Tasks.TxStarter = &failNthBeginTxStarter{inner: starter, failOn: 1}
	err = r.s.dispatch(context.Background(), prev)
	r.s.Tasks.TxStarter = starter
	if err == nil || !strings.Contains(err.Error(), "injected begin failure #1") {
		t.Fatalf("dispatch error = %v", err)
	}
	if n := wakeRuns(t, r.f, w.ID); n != 0 {
		t.Fatal("a failed dispatch started a run")
	}
	if n := r.f.Count(t, "SELECT count(*) FROM report_back WHERE id=$1 AND watchdog_at IS NOT NULL AND watchdog_wakes=0 AND watchdog_notice IS NULL", id); n != 1 {
		t.Fatal("a failed dispatch changed the watchdog")
	}
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("stall after the retry woke %d times, want 1", n)
	}
	if note := r.note(t, w); !strings.Contains(note, `"outcome":"no_report_stalled"`) {
		t.Fatalf("trigger facts:\n%s", note)
	}
	if n := r.f.Count(t, "SELECT count(*) FROM report_back WHERE id=$1 AND watchdog_notice IS NULL", id); n != 1 {
		t.Fatal("the delivered notice stayed on the report")
	}
	wakeTick(t, r.f, r.s, w.ID)
	if n := wakeRuns(t, r.f, w.ID); n != 1 {
		t.Fatalf("the same notice woke again: %d runs", n)
	}
}
