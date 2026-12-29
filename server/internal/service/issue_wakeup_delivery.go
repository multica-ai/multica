package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The child_done rule has two timings. "closed" wakes the parent's assignee
// when sub-issues close (see issue_wakeup_system.go). "delivered" wakes it when
// the sub-issues have handed their work back: nobody is working on any of them
// and at least one ran or was delivered since the last wake. Reworking a
// sub-issue is another round and wakes the assignee again; accepting what it
// already heard about by closing it does not.
//
// Delivery does not advance stages: a later stage still starts when the one
// before it closes. When that later stage needs someone to promote or assign
// it, closing the stage wakes the assignee under both timings.
//
// What a rule with this timing remembers is the sub-issues that changed since
// the last wake (childDoneState). Database triggers record every change it
// depends on, in the writing transaction (migration 1055).
const (
	ChildDoneTimingClosed    = "closed"
	ChildDoneTimingDelivered = "delivered"
	// WorkspaceSettingChildDoneTiming holds the workspace default. Workspaces
	// without it wait for closing; new workspaces are created with "delivered".
	WorkspaceSettingChildDoneTiming = "system_wakeup_child_done_timing"

	// A rule that owes a wake hears about sub-issue changes at once. These
	// bound how late it notices what no sub-issue change announces: the parent
	// agent's own run ending, a reassignment, a wakeup turned off.
	deliveryRecheckSoon  = 30 * time.Second
	deliveryRecheckLater = 5 * time.Minute
	// maxNestedDelivery bounds how deep sub-issues of sub-issues are followed.
	maxNestedDelivery = 5
	// maxSubIssueFacts bounds the sub-issue list in a run's trigger facts.
	maxSubIssueFacts = 8000
)

// What a sub-issue counts as while its parent waits for delivery.
const (
	// SubIssueWaiting: someone is on it, or about to be.
	SubIssueWaiting = "waiting"
	// SubIssueSettled: nobody will change it until someone acts on it.
	SubIssueSettled = "settled"
	// SubIssueNotStarted: nobody was asked to work on it yet.
	SubIssueNotStarted = "not_started"
)

// ChildDoneDeliveredInstruction is ChildDoneDefaultInstruction for a rule that
// waits for delivery.
const ChildDoneDeliveredInstruction = "The sub-issues of this issue have stopped and wait for you; the trigger facts list them with their outcome and mark those that changed since you were last woken, which come first. If `sub_issues_omitted` is set, the list was cut: see the rest with `multica issue children <issue-id>`. " +
	"Review the changed ones. If one needs rework, say what to change in a comment on that same sub-issue that mentions its agent; you are woken again when it stops. " +
	"If one did not deliver (blocked, or its run failed or ended without a result), decide whether to unblock it, run it again or reassign it. " +
	"A later stage starts only once the stage before it is closed: when a later stage is waiting, close the sub-issues you may accept or ask the person who can, and promote the next stage's sub-issues that are parked or unassigned. " +
	"When every sub-issue holds up, bring their results together on this issue and move it to in_review."

func validChildDoneTiming(timing string) bool {
	return timing == ChildDoneTimingClosed || timing == ChildDoneTimingDelivered
}

// SystemWakeupTiming is the workspace default for when the rule wakes.
func SystemWakeupTiming(settings []byte) string {
	var values struct {
		Timing string `json:"system_wakeup_child_done_timing"`
	}
	if json.Unmarshal(settings, &values) == nil && values.Timing == ChildDoneTimingDelivered {
		return ChildDoneTimingDelivered
	}
	return ChildDoneTimingClosed
}

// ChildDoneTiming is when this rule wakes the parent's assignee.
func ChildDoneTiming(w db.IssueWakeup) string {
	var c WakeupCondition
	if json.Unmarshal(w.Condition, &c) == nil && c.Timing == ChildDoneTimingDelivered {
		return ChildDoneTimingDelivered
	}
	return ChildDoneTimingClosed
}

func readsDelivery(w db.IssueWakeup) bool {
	return w.SystemRule.String == SystemRuleChildDone && ChildDoneTiming(w) == ChildDoneTimingDelivered
}

// childDoneConditionFor is the condition a rule with this timing stores. A
// server that does not know timing reads it as "closed".
func childDoneConditionFor(timing string) json.RawMessage {
	if timing == ChildDoneTimingDelivered {
		return json.RawMessage(`{"type":"children_done","each_stage":true,"timing":"delivered"}`)
	}
	return childDoneCondition
}

// childDoneState is condition_state for a rule that waits for delivery: the
// stage reading both timings keep, and the sub-issues that changed since the
// last wake.
type childDoneState struct {
	Stage string
	// Owed is a stage that waits for someone to promote it although the wake
	// that says so still waits for a run to end. It is stored in place of the
	// stage reading, which is judged again then. 0 when no wake is owed.
	Owed    int32
	Changed []pgtype.UUID
}

const childStageOwed = "owed:"

func (s childDoneState) String() string {
	if s.Owed > 0 {
		s.Stage = childStageOwed + strconv.Itoa(int(s.Owed))
	}
	if len(s.Changed) == 0 {
		return s.Stage
	}
	ids := make([]string, len(s.Changed))
	for i, id := range s.Changed {
		ids[i] = util.UUIDToString(id)
	}
	return s.Stage + "|" + strings.Join(ids, ",")
}

func parseChildDoneState(raw string) childDoneState {
	stage, list, _ := strings.Cut(raw, "|")
	state := childDoneState{Stage: stage}
	if owed, ok := strings.CutPrefix(stage, childStageOwed); ok {
		n, _ := strconv.ParseInt(owed, 10, 32)
		state = childDoneState{Owed: int32(n)}
	}
	for _, part := range strings.Split(list, ",") {
		if id, err := util.ParseUUID(part); err == nil {
			state.Changed = append(state.Changed, id)
		}
	}
	return state
}

// childEvent is one recorded sub-issue change as a hint carries it.
type childEvent struct {
	ChildID        pgtype.UUID `json:"child_id"`
	Kind           string      `json:"kind"`
	PreviousStatus string      `json:"previous_status,omitempty"`
	SourceTaskID   pgtype.UUID `json:"source_task_id"`
}

// SubIssueDelivery is one sub-issue as a rule that waits for delivery reads it.
type SubIssueDelivery struct {
	ID     pgtype.UUID
	Number int32
	Title  string
	Status string
	// Restricted sub-issues are in a private project the parent is not in.
	Restricted bool
	State      string
	// Reason says why. Waiting: running, queued, member, wakeup or sub_issues.
	// Settled: delivered, cancelled, blocked, run_ended, run_failed or
	// run_cancelled.
	Reason string

	facts subIssueFacts
}

// Undelivered reports a sub-issue that stopped without handing over its work.
func (d SubIssueDelivery) Undelivered() bool {
	return d.State == SubIssueSettled && d.Reason != "delivered" && d.Reason != "cancelled"
}

type subIssueFacts struct {
	Status       string
	AssigneeType string
	Closed       bool
	Cancelled    bool
	Parked       bool // also while in Triage
	Blocked      bool // an earlier stage or a dependency is still open
	Starting     bool // its blockers ended and the platform is about to start it
	Pending      bool // a change the reading rule was not handed yet
	FollowUp     bool // accepted input that still has to reach its agent
	OwnWakeup    bool // its agent set a wakeup and waits for it
	ActiveRun    string
	LastRun      string // the last run that ended after starting, or failed
	Outdated     bool   // the last run failed or was cancelled, and the status is from before it
}

// explicit reports a status that says by itself whether the work was delivered.
func (f subIssueFacts) explicit() bool {
	return f.Closed || f.Status == issuestatus.InReview || f.Status == issuestatus.Blocked
}

// queued reports a run that did not start yet.
func (f subIssueFacts) queued() bool {
	return f.ActiveRun == "queued" || f.ActiveRun == "deferred"
}

// read decides what the sub-issue counts as. Whatever its status says, it
// waits while its agent has a run or input to read: an agent may deliver or
// close its sub-issue and keep working. Sub-issues of its own are the caller's
// to check (mayAwaitSubIssues).
func (f subIssueFacts) read() (state, reason string) {
	switch {
	case f.Pending || f.queued():
		return SubIssueWaiting, "queued"
	case f.ActiveRun != "":
		return SubIssueWaiting, "running"
	case f.FollowUp:
		return SubIssueWaiting, "queued"
	case f.Cancelled:
		return SubIssueSettled, "cancelled"
	case f.explicit() && f.Outdated:
		// Rework that failed: the status still says how the round before ended.
		return SubIssueSettled, "run_" + f.LastRun
	case f.Closed:
		return SubIssueSettled, "delivered"
	case f.Status == issuestatus.InReview:
		return SubIssueSettled, "delivered"
	case f.Status == issuestatus.Blocked:
		return SubIssueSettled, "blocked"
	case f.Parked || f.Blocked:
		return SubIssueNotStarted, ""
	case f.AssigneeType == "member":
		return SubIssueWaiting, "member"
	case f.AssigneeType != "" && f.Starting:
		return SubIssueWaiting, "queued"
	case f.AssigneeType != "" && f.OwnWakeup:
		return SubIssueWaiting, "wakeup"
	case f.LastRun == "failed":
		return SubIssueSettled, "run_failed"
	case f.LastRun == "cancelled":
		return SubIssueSettled, "run_cancelled"
	case f.LastRun != "":
		return SubIssueSettled, "run_ended"
	}
	return SubIssueNotStarted, ""
}

// mayAwaitSubIssues reports a sub-issue whose agent stopped without saying it
// is done, which it also does to wait for sub-issues of its own.
func (f subIssueFacts) mayAwaitSubIssues() bool {
	return !f.explicit() && !f.Parked && !f.Blocked && f.AssigneeType != "" && f.AssigneeType != "member"
}

// news reports whether a change means the sub-issue handed something back. A
// run ending always does. A status written outside a run does when nobody's
// run reports it: a member's own work, work that never ran, and a blocked
// sub-issue that got unblocked. Accepting delivered work, or calling off work
// that never started, does not.
func (e childEvent) news(now subIssueFacts, wasParked bool) bool {
	switch {
	case e.Kind == "ran":
		return true
	case e.Kind != "closed" && e.Kind != "changed", e.PreviousStatus == "", !now.explicit():
		return false
	case e.PreviousStatus == issuestatus.InReview:
		return now.Status == issuestatus.Blocked
	case e.PreviousStatus == issuestatus.Blocked:
		return true
	case now.Cancelled && (wasParked || now.AssigneeType != "member"):
		return false
	case now.AssigneeType == "member":
		return true
	}
	return (now.ActiveRun == "" || now.queued()) && now.LastRun == ""
}

const subIssueDeliverySQL = `SELECT i.id,i.number,i.title,i.status,COALESCE(i.assignee_type,''),
 i.triage_state IS NOT NULL,
 COALESCE(p.visibility='private' AND i.project_id IS DISTINCT FROM parent.project_id,false),
 $3::uuid IS NOT NULL AND (EXISTS(SELECT 1 FROM issue_child_event e WHERE e.child_id=i.id AND e.parent_id=$1 AND e.processed_at IS NULL)
  OR EXISTS(SELECT 1 FROM issue_wakeup_receipt r,jsonb_array_elements(r.payload->'events') e
   WHERE r.wakeup_id=$3 AND r.event_type=$4 AND r.processed_at IS NULL AND e->>'child_id'=i.id::text)),
 COALESCE((SELECT t.status FROM agent_task_queue t WHERE t.issue_id=i.id
  AND t.status IN ('queued','deferred','dispatched','running','waiting_local_directory')
  ORDER BY (t.status IN ('queued','deferred')) LIMIT 1),''),
 COALESCE(last.status,''),
 COALESCE(last.status IN ('failed','cancelled') AND i.status_changed_at<last.began,false),
 EXISTS(SELECT 1 FROM comment_delivery_obligation o WHERE o.workspace_id=$2 AND o.issue_id=i.id),
 EXISTS(SELECT 1 FROM issue_wakeup w WHERE w.issue_id=i.id AND w.enabled AND w.system_rule IS NULL AND w.mode='once'
  AND ((w.expires_at IS NOT NULL AND w.expires_at>now()) OR (w.kind='at' AND w.next_fire_at>now())
   OR (w.kind='event' AND w.condition IS NOT NULL AND w.expires_at IS NULL AND w.source_task_id IS NOT NULL))),
 EXISTS(SELECT 1 FROM issue_wakeup w WHERE w.issue_id=i.id AND w.enabled AND w.system_rule='blockers_done' AND w.condition_state='' AND w.next_fire_at IS NOT NULL),
 i.status NOT IN ('done','cancelled') AND issue_has_open_blockers(i.workspace_id,i.id)
 FROM issue i JOIN issue parent ON parent.id=i.parent_issue_id LEFT JOIN project p ON p.id=i.project_id
 LEFT JOIN LATERAL (SELECT t.status,COALESCE(t.started_at,t.created_at) AS began FROM agent_task_queue t WHERE t.issue_id=i.id
  AND (t.status IN ('completed','failed') OR t.status='cancelled' AND t.started_at IS NOT NULL)
  ORDER BY t.completed_at DESC NULLS LAST,t.id DESC LIMIT 1) last ON true
 WHERE i.parent_issue_id=$1 AND i.workspace_id=$2 ORDER BY i.stage NULLS LAST,i.number`

// ReadSubIssueDelivery reads what each sub-issue of an issue counts as while
// the issue waits for delivery.
func ReadSubIssueDelivery(ctx context.Context, conn db.DBTX, q *db.Queries, workspace, parent pgtype.UUID) ([]SubIssueDelivery, error) {
	return readSubIssueDelivery(ctx, conn, q, workspace, parent, pgtype.UUID{}, 0)
}

// readSubIssueDelivery is ReadSubIssueDelivery for a rule: a sub-issue with a
// change the rule was not handed yet counts as waiting until that change's own
// pass, so no change is reported twice.
func readSubIssueDelivery(ctx context.Context, conn db.DBTX, q *db.Queries, workspace, parent, rule pgtype.UUID, depth int) ([]SubIssueDelivery, error) {
	rows, err := conn.Query(ctx, subIssueDeliverySQL, parent, workspace, rule, childChangeHint)
	if err != nil {
		return nil, err
	}
	children, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SubIssueDelivery, error) {
		var d SubIssueDelivery
		f := &d.facts
		err := row.Scan(&d.ID, &d.Number, &d.Title, &d.Status, &f.AssigneeType, &f.Parked, &d.Restricted, &f.Pending,
			&f.ActiveRun, &f.LastRun, &f.Outdated, &f.FollowUp, &f.OwnWakeup, &f.Starting, &f.Blocked)
		f.Status = d.Status
		return d, err
	})
	if err != nil {
		return nil, err
	}
	type statusFacts struct {
		category string
		parked   bool
	}
	statuses := map[string]statusFacts{}
	for i := range children {
		d := &children[i]
		status, ok := statuses[d.Status]
		if !ok {
			if status.category, err = issuestatus.CategoryWithError(ctx, q, workspace, d.Status); err != nil {
				return nil, err
			}
			if status.parked, err = issuestatus.IsParkedWithError(ctx, q, workspace, d.Status); err != nil {
				return nil, err
			}
			statuses[d.Status] = status
		}
		d.facts.Closed = status.category == issuestatus.CategoryDone || status.category == issuestatus.CategoryClosed
		d.facts.Cancelled = status.category == issuestatus.CategoryClosed
		d.facts.Parked = d.facts.Parked || status.parked
		if d.State, d.Reason = d.facts.read(); d.State == SubIssueWaiting || !d.facts.mayAwaitSubIssues() {
			continue
		}
		awaits, err := awaitsSubIssues(ctx, conn, q, workspace, d.ID, depth+1)
		if err != nil {
			return nil, err
		}
		if awaits {
			d.State, d.Reason = SubIssueWaiting, "sub_issues"
		}
	}
	return children, nil
}

// awaitsSubIssues reports whether the issue's own child_done rule is going to
// wake its agent again.
func awaitsSubIssues(ctx context.Context, conn db.DBTX, q *db.Queries, workspace, issue pgtype.UUID, depth int) (bool, error) {
	if depth > maxNestedDelivery {
		return false, nil
	}
	rule, err := q.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: issue, SystemRule: systemRuleText(SystemRuleChildDone)})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !rule.Enabled {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	children, err := readSubIssueDelivery(ctx, conn, q, workspace, issue, pgtype.UUID{}, depth)
	if err != nil || len(children) == 0 {
		return false, err
	}
	if readsDelivery(rule) {
		return rule.NextFireAt.Valid || slices.ContainsFunc(children, func(d SubIssueDelivery) bool { return d.State == SubIssueWaiting }), nil
	}
	return slices.ContainsFunc(children, func(d SubIssueDelivery) bool { return !d.facts.Closed && !d.facts.Parked }), nil
}

// deliveryReading is one pass's reading for a rule that waits for delivery.
type deliveryReading struct {
	children []SubIssueDelivery
	// changed are the sub-issues that handed something back since the last wake.
	changed []pgtype.UUID
	// held: the woken agent is still working on the parent. It may be handing
	// out more work, so a wake waits until that run ends.
	held bool
}

func (r deliveryReading) waitsFor(match func(SubIssueDelivery) bool) bool {
	return slices.ContainsFunc(r.children, func(d SubIssueDelivery) bool { return d.State == SubIssueWaiting && match(d) })
}

// complete reports that the round is over: nobody is working on a sub-issue
// and at least one handed something back.
func (r deliveryReading) complete() bool {
	return len(r.changed) > 0 && !r.waitsFor(func(SubIssueDelivery) bool { return true })
}

// unreported are the changed sub-issues a wake sent now cannot settle: somebody
// is on them again, so how they end is left for the next one.
func (r deliveryReading) unreported() []pgtype.UUID {
	var ids []pgtype.UUID
	for _, d := range r.children {
		if d.State == SubIssueWaiting && slices.Contains(r.changed, d.ID) {
			ids = append(ids, d.ID)
		}
	}
	return ids
}

// recheck is when to look again although no sub-issue change was recorded. A
// rule that owes nothing does not. owed is a closed stage it did not report yet.
func (r deliveryReading) recheck(now time.Time, owed bool) pgtype.Timestamptz {
	if len(r.changed) == 0 && !owed {
		return pgtype.Timestamptz{}
	}
	wait := deliveryRecheckSoon
	// The platform is about to turn accepted input and ended blockers into runs;
	// everything else depends on people, runs and wakeups, which mostly announce
	// themselves.
	if r.waitsFor(func(d SubIssueDelivery) bool { return d.Reason != "queued" || d.facts.ActiveRun != "" }) {
		wait = deliveryRecheckLater
	}
	return pgtype.Timestamptz{Time: now.Add(wait), Valid: true}
}

// readDelivery reads the sub-issues and adds this pass's changes to the ones
// the rule already remembers. agent is whom the rule would wake.
func (s *IssueWakeupService) readDelivery(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup, agent pgtype.UUID, remembered []pgtype.UUID, events []childEvent) (deliveryReading, error) {
	var r deliveryReading
	var err error
	if r.children, err = readSubIssueDelivery(ctx, tx, q, w.WorkspaceID, w.IssueID, w.ID, 0); err != nil {
		return r, err
	}
	changed := map[pgtype.UUID]bool{}
	for _, id := range remembered {
		changed[id] = true
	}
	for _, e := range events {
		i := slices.IndexFunc(r.children, func(d SubIssueDelivery) bool { return d.ID == e.ChildID })
		if i < 0 {
			continue
		}
		if changed[e.ChildID] {
			// Closing it accepts what it handed back before: no news to the
			// agent when its own run on the parent did.
			if e.Kind != "closed" {
				continue
			}
		} else {
			wasParked := e.PreviousStatus != "" && issuestatus.IsParked(ctx, q, w.WorkspaceID, e.PreviousStatus)
			if !e.news(r.children[i].facts, wasParked) {
				continue
			}
		}
		known, err := s.parentKnows(ctx, q, w, agent, e)
		if err != nil {
			return r, err
		}
		changed[e.ChildID] = !known
	}
	for _, d := range r.children {
		if changed[d.ID] {
			r.changed = append(r.changed, d.ID)
		}
	}
	if agent.Valid {
		err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status IN ('dispatched','running','waiting_local_directory'))", w.IssueID, agent).Scan(&r.held)
	}
	return r, err
}

// parentKnows reports a change the parent's agent already has: its own run on
// the parent made it, or a failed run was handed back to it when it failed
// (recoverDelegatedTaskFailure).
func (s *IssueWakeupService) parentKnows(ctx context.Context, q *db.Queries, w db.IssueWakeup, agent pgtype.UUID, e childEvent) (bool, error) {
	if !agent.Valid || !e.SourceTaskID.Valid {
		return false, nil
	}
	source, err := q.GetAgentTask(ctx, e.SourceTaskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if e.Kind != "ran" {
		return source.IssueID == w.IssueID && source.AgentID == agent, nil
	}
	if source.Status != "failed" {
		return false, nil
	}
	target, err := loadDelegatedFailureRecoveryTarget(ctx, q, source)
	if err != nil || target == nil || target.issue.ID != w.IssueID || target.agent.ID != agent {
		return false, err
	}
	_, err = q.GetDelegatedFailureRecoveryComment(ctx, db.GetDelegatedFailureRecoveryCommentParams{IssueID: w.IssueID, WorkspaceID: w.WorkspaceID, SourceTaskID: source.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

type subIssueFact struct {
	Issue   string `json:"issue,omitempty"`
	Title   string `json:"title,omitempty"`
	Status  string `json:"status,omitempty"`
	Outcome string `json:"outcome"`
	Changed bool   `json:"changed,omitempty"`
	Private bool   `json:"private,omitempty"`
}

// observe adds the sub-issues to a wake's facts: the changed ones first, then
// the ones that did not deliver. A sub-issue in a private project the parent is
// not in is listed without its name. finished says the round itself caused the
// wake, not a stage closing meanwhile.
func (r deliveryReading) observe(observed map[string]any, prefix string, finished bool) {
	order := slices.Clone(r.children)
	changed := func(d SubIssueDelivery) bool {
		return d.State != SubIssueWaiting && slices.Contains(r.changed, d.ID)
	}
	rank := func(d SubIssueDelivery) int {
		switch {
		case changed(d):
			return 0
		case d.Undelivered():
			return 1
		case d.State == SubIssueWaiting:
			return 2
		}
		return 3
	}
	slices.SortStableFunc(order, func(a, b SubIssueDelivery) int { return rank(a) - rank(b) })
	list, size := []subIssueFact{}, 0
	delivered, undelivered := 0, 0
	for _, d := range order {
		if d.State == SubIssueSettled {
			if d.Undelivered() {
				undelivered++
			} else {
				delivered++
			}
		}
		fact := subIssueFact{Outcome: d.Reason, Changed: changed(d)}
		if d.State != SubIssueSettled {
			fact.Outcome = d.State
		}
		if d.Restricted {
			fact.Private = true
		} else {
			fact.Issue, fact.Title, fact.Status = prefix+"-"+strconv.Itoa(int(d.Number)), truncateForSummary(d.Title, 80), d.Status
		}
		raw, _ := json.Marshal(fact)
		if size += len(raw); size <= maxSubIssueFacts {
			list = append(list, fact)
		}
	}
	observed["sub_issues"] = list
	if omitted := len(order) - len(list); omitted > 0 {
		observed["sub_issues_omitted"] = omitted
	}
	if finished {
		observed["delivery"] = deliveryCount{Delivered: delivered, Undelivered: undelivered}
	}
}

// deliveryCount is on a wake that a finished round caused.
type deliveryCount struct {
	Delivered   int `json:"delivered"`
	Undelivered int `json:"undelivered"`
}

// notifySubIssueRunsEnded lets the parents of these runs' issues react now, and
// parents that waited for one of these runs themselves. Call it once everything
// that may start the next run on the issue has committed. The changes are
// recorded in the database, so what fails here is picked up by the scheduler.
func (s *TaskService) notifySubIssueRunsEnded(tasks ...db.AgentTaskQueue) {
	if s.Queries == nil || s.TxStarter == nil {
		return
	}
	var issues []pgtype.UUID
	for _, task := range tasks {
		if task.IssueID.Valid && !slices.Contains(issues, task.IssueID) {
			issues = append(issues, task.IssueID)
		}
	}
	if len(issues) == 0 {
		return
	}
	// The request that ended the run may be gone by now.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wakeups := &IssueWakeupService{Tasks: s}
	if parents, err := s.Queries.ListParentsOfChangedChildren(ctx, issues); err == nil {
		_ = wakeups.ProcessChildEvents(ctx, parents...)
	}
	if held, err := s.Queries.ListHeldChildDoneRules(ctx, issues); err == nil {
		for _, rule := range held {
			_ = wakeups.dispatchSystem(ctx, rule)
		}
	}
}

// NotifySubIssueInputSettled lets the parent of an issue look again once
// comments accepted for the issue's agent need no further run. Until then the
// issue counts as waiting, also when the run that read them already ended.
func (s *TaskService) NotifySubIssueInputSettled(ctx context.Context, issue pgtype.UUID) {
	held, err := s.Queries.ListHeldParentChildDoneRules(ctx, issue)
	if err != nil {
		return // the rule's own schedule picks it up
	}
	wakeups := &IssueWakeupService{Tasks: s}
	for _, rule := range held {
		_ = wakeups.dispatchSystem(ctx, rule)
	}
}
