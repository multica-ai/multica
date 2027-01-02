package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/dispatch"
	inboxwriter "github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The child_done system rule wakes a parent's assignee when a stage of its
// sub-issues closes while a later stage waits, and once more when every
// sub-issue is closed. Only a sub-issue closing, leaving or changing stage can
// wake; adding or reopening one is recorded without a run. A rule can wait for
// sub-issues to be delivered instead (see issue_wakeup_delivery.go). It is an ordinary
// issue_wakeup row with system_rule set: the shared condition, receipts,
// runaway protection, activity and run model apply. What differs is owned by
// the platform: it has no fixed agent or creator (the target is the parent's
// assignee when it fires, a squad's leader for a squad, an inbox notification
// for a member), it cannot be deleted or edited by agents, and it is evaluated
// when sub-issues change instead of on a polling schedule.
const (
	SystemRuleChildDone = "child_done"
	// MaxSystemWakeupInstruction bounds per-issue and workspace instructions.
	MaxSystemWakeupInstruction = 4000
	// WorkspaceSettingChildDone and WorkspaceSettingChildDoneInstruction hold
	// the rule's workspace default. Only an explicit false turns it off.
	WorkspaceSettingChildDone            = "system_wakeup_child_done"
	WorkspaceSettingChildDoneInstruction = "system_wakeup_child_done_instruction"
	// childChangeHint prompts an evaluation after sub-issues changed. Like
	// other hints it never becomes a run input.
	childChangeHint = "children.changed"
)

var childDoneCondition = json.RawMessage(`{"type":"children_done","each_stage":true}`)

// ChildDoneDefaultInstruction is what the woken assignee is asked to do when
// neither the issue nor the workspace sets an instruction. The trigger facts
// say which stage closed, which one is next and how many were cancelled.
const ChildDoneDefaultInstruction = "Sub-issues of this issue have closed; the trigger facts list each stage and which one is next. " +
	"If a later stage is waiting, check that its dependencies are met, then promote its sub-issues (move them out of any parked status or assign them) so they start. " +
	"If a sub-issue in the closed stages was cancelled rather than finished, decide whether its work is still needed before advancing. " +
	"When every sub-issue is closed, bring their results together on this issue and move it forward, or mark it ready for review when nothing remains."

// SystemWakeupDefault is the rule's workspace default: whether it is on and
// the instruction set for the workspace ("" when none).
func SystemWakeupDefault(settings []byte) (bool, string) {
	var values map[string]json.RawMessage
	if json.Unmarshal(settings, &values) != nil {
		return true, ""
	}
	var instruction string
	_ = json.Unmarshal(values[WorkspaceSettingChildDoneInstruction], &instruction)
	return string(values[WorkspaceSettingChildDone]) != "false", strings.TrimSpace(instruction)
}

// ChildDoneInstruction is the instruction the rule's runs receive.
func ChildDoneInstruction(issueInstruction string, settings []byte, timing string) string {
	if s := strings.TrimSpace(issueInstruction); s != "" {
		return s
	}
	if _, s := SystemWakeupDefault(settings); s != "" {
		return s
	}
	return ChildDoneBuiltinInstruction(timing)
}

// ChildDoneBuiltinInstruction is the platform's own instruction for a timing.
func ChildDoneBuiltinInstruction(timing string) string {
	if timing == ChildDoneTimingDelivered {
		return ChildDoneDeliveredInstruction
	}
	return ChildDoneDefaultInstruction
}

func systemRuleText(rule string) pgtype.Text { return pgtype.Text{String: rule, Valid: true} }

// childDoneBaseline is the state of a rule that has already seen what holds. A
// sub-issue whose closing is still on its way reads as open, so that change
// wakes the assignee when it arrives.
func childDoneBaseline(ctx context.Context, tx pgx.Tx, q *db.Queries, rule db.IssueWakeup) (string, error) {
	met, _, fingerprint, _, err := evaluateChildren(ctx, tx, q, rule, WakeupCondition{EachStage: true, Timing: ChildDoneTiming(rule)}, nil)
	if err != nil || !met {
		return "", err
	}
	return fingerprint, nil
}

// baselineChildDone records what already holds for a rule that was just
// turned on, so facts that became true while it was off do not wake anyone.
// The caller has handed over the changes recorded until then
// (handOverChildEvents); the hints this rule holds are dropped, so none of them
// reaches it afterwards.
func baselineChildDone(ctx context.Context, tx pgx.Tx, q *db.Queries, rule db.IssueWakeup) error {
	if err := q.DiscardWakeupReceipts(ctx, rule.ID); err != nil {
		return err
	}
	state, err := childDoneBaseline(ctx, tx, q, rule)
	if err != nil {
		return err
	}
	return q.SetWakeupConditionState(ctx, db.SetWakeupConditionStateParams{ID: rule.ID, ConditionState: state})
}

// EnsureChildDoneRule returns the parent's rule and whether it had to create it.
// The new rule's baseline treats sub-issues whose closing is recorded but not
// yet processed as still open, so that change still wakes the assignee,
// whichever writer creates the rule first.
func EnsureChildDoneRule(ctx context.Context, tx pgx.Tx, q *db.Queries, parent db.Issue) (rule db.IssueWakeup, created bool, err error) {
	rule, err = q.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: parent.ID, SystemRule: systemRuleText(SystemRuleChildDone)})
	if !errors.Is(err, pgx.ErrNoRows) {
		return rule, false, err
	}
	ws, err := q.GetWorkspace(ctx, parent.WorkspaceID)
	if err != nil {
		return rule, false, err
	}
	enabled, _ := SystemWakeupDefault(ws.Settings)
	condition := childDoneConditionFor(SystemWakeupTiming(ws.Settings))
	state, err := childDoneBaseline(ctx, tx, q, db.IssueWakeup{WorkspaceID: parent.WorkspaceID, IssueID: parent.ID, Condition: condition})
	if err != nil {
		return rule, false, err
	}
	rule, err = q.CreateSystemWakeup(ctx, db.CreateSystemWakeupParams{
		ID: dbid.NewV7(), WorkspaceID: parent.WorkspaceID, IssueID: parent.ID,
		EventTypes: []string{"issue.status_changed"}, Condition: condition, ConditionState: state,
		Enabled: enabled, SystemRule: systemRuleText(SystemRuleChildDone),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		rule, err = q.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: parent.ID, SystemRule: systemRuleText(SystemRuleChildDone)})
		return rule, false, err
	}
	return rule, err == nil, err
}

// ProcessChildEvents handles the sub-issue changes recorded on these parents:
// it creates each parent's child_done rule when missing, hands every
// sub-issue rule a hint, and evaluates them right away. The hints are the
// durable handoff; a rule the immediate pass could not dispatch is picked up
// by the scheduler.
func (s *IssueWakeupService) ProcessChildEvents(ctx context.Context, parentIDs ...pgtype.UUID) error {
	var errs []error
	seen := map[pgtype.UUID]bool{}
	for _, parentID := range parentIDs {
		if !parentID.Valid || seen[parentID] {
			continue
		}
		seen[parentID] = true
		if err := s.processChildEvents(ctx, parentID); err != nil {
			slog.Warn("sub-issue wakeups: processing failed; will retry", "error", err, "parent_id", util.UUIDToString(parentID))
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *IssueWakeupService) processChildEvents(ctx context.Context, parentID pgtype.UUID) error {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rules, created, err := handOverChildEvents(ctx, tx, s.Tasks.Queries.WithTx(tx), parentID)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if created.ID.Valid {
		// The change that needed the rule was announced before it existed.
		s.publishWakeupChanged(created.WorkspaceID, created.IssueID)
	}
	// People's and agents' rules first, so the system rule sees their run and
	// waits to join it instead of starting a second one for the same fact.
	var errs []error
	for _, w := range rules {
		if w.SystemRule.Valid {
			err = s.dispatchSystem(ctx, w)
		} else {
			err = s.dispatch(ctx, w)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("wakeup %s: %w", util.UUIDToString(w.ID), err))
		}
	}
	if len(errs) > 0 {
		slog.Info("sub-issue wakeups: immediate dispatch deferred to the scheduler", "parent_id", util.UUIDToString(parentID), "error", errors.Join(errs...))
	}
	return nil
}

// handOverChildEvents turns the changes recorded on a parent into one hint for
// each of its enabled sub-issue rules and returns those rules, system rule
// last. created is the child_done rule when the parent had none yet. The
// caller's transaction makes the handoff atomic.
func handOverChildEvents(ctx context.Context, tx pgx.Tx, q *db.Queries, parentID pgtype.UUID) (rules []db.IssueWakeup, created db.IssueWakeup, err error) {
	events, err := q.ClaimChildEvents(ctx, parentID)
	if err != nil || len(events) == 0 {
		return nil, created, err
	}
	ids := make([]pgtype.UUID, 0, len(events))
	kinds := map[string]bool{}
	var closed []pgtype.UUID
	// changed and ran events concern only a rule that waits for delivery.
	deliveryOnly := true
	changed := make([]childEvent, 0, len(events))
	// The agent runs that made the changes that can satisfy a sub-issue
	// condition (a sub-issue closing, leaving, or changing stage), when every
	// such change came from one. Adding or reopening a sub-issue satisfies
	// nothing, so it does not count.
	var sources []string
	allSourced := true
	for _, e := range events {
		ids = append(ids, e.ID)
		kinds[e.Kind] = true
		changed = append(changed, childEvent{ChildID: e.ChildID, Kind: e.Kind, PreviousStatus: e.PreviousStatus.String, SourceTaskID: e.SourceTaskID})
		if e.Kind == "changed" || e.Kind == "ran" {
			continue
		}
		deliveryOnly = false
		if e.Kind == "attached" || e.Kind == "reopened" {
			continue
		}
		if e.Kind == "closed" {
			closed = append(closed, e.ChildID)
		}
		if e.SourceTaskID.Valid {
			sources = append(sources, util.UUIDToString(e.SourceTaskID))
		} else {
			allSourced = false
		}
	}
	parent, err := q.GetIssue(ctx, parentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, created, q.FinishChildEvents(ctx, ids)
	}
	if err != nil {
		return nil, created, err
	}
	active, err := wakeupIssueActive(ctx, q, parent)
	if err != nil {
		return nil, created, err
	}
	if !active {
		return nil, created, q.FinishChildEvents(ctx, ids)
	}
	rule, isNew, err := EnsureChildDoneRule(ctx, tx, q, parent)
	if err != nil {
		return nil, created, err
	}
	if isNew {
		created = rule
	}
	if rules, err = q.ListChildConditionWakeups(ctx, parent.ID); err != nil {
		return nil, created, err
	}
	if deliveryOnly {
		rules = slices.DeleteFunc(rules, func(w db.IssueWakeup) bool { return !readsDelivery(w) })
	}
	changes := make([]string, 0, len(kinds))
	for kind := range kinds {
		changes = append(changes, kind)
	}
	hint := map[string]any{"changes": changes, "events": changed}
	if len(closed) > 0 {
		hint["closed_child_ids"] = closed
	}
	if allSourced && len(sources) > 0 {
		hint["source_task_ids"] = sources
	}
	payload, _ := json.Marshal(hint)
	key := "children:" + util.UUIDToString(events[len(events)-1].ID)
	for _, w := range rules {
		if _, err = q.RecordWakeupReceipt(ctx, db.RecordWakeupReceiptParams{ID: dbid.NewV7(), WakeupID: w.ID, Revision: w.Revision, EventKey: key, EventType: childChangeHint, Payload: payload}); err != nil {
			return nil, created, err
		}
	}
	return rules, created, q.FinishChildEvents(ctx, ids)
}

// SweepChildEvents processes changes that were recorded but not handled
// right after their write, and drops handled rows after a week.
func (s *IssueWakeupService) SweepChildEvents(ctx context.Context) error {
	parents, err := s.Tasks.Queries.ListStaleChildEventParents(ctx)
	if err != nil {
		return err
	}
	err = s.ProcessChildEvents(ctx, parents...)
	cleanupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, cleanupErr := s.Tasks.Queries.DeleteProcessedChildEvents(cleanupCtx, pgtype.Timestamptz{Time: time.Now().Add(-7 * 24 * time.Hour), Valid: true}); cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("expire sub-issue events: %w", cleanupErr))
	}
	return err
}

// BackfillChildDoneRules creates the rule on open parents that predate it,
// recording what already holds so nothing fires. It returns how many it
// created; zero means every open parent has its rule.
func (s *IssueWakeupService) BackfillChildDoneRules(ctx context.Context, limit int32) (int, error) {
	parents, err := s.Tasks.Queries.ListParentsWithoutSystemWakeup(ctx, db.ListParentsWithoutSystemWakeupParams{SystemRule: systemRuleText(SystemRuleChildDone), PageLimit: limit})
	if err != nil {
		return 0, err
	}
	created := 0
	for _, parent := range parents {
		if err := s.ensureRule(ctx, parent); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}

func (s *IssueWakeupService) ensureRule(ctx context.Context, parent db.Issue) error {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, _, err = EnsureChildDoneRule(ctx, tx, s.Tasks.Queries.WithTx(tx), parent); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// wakeTarget is who a system rule reaches: the parent's agent, its squad's
// leader, or its member assignee. Agent is set only when it can run; Assigned
// is the same agent also while it cannot, without a runtime or archived.
type wakeTarget struct {
	Type     string // agent | squad | member | none
	ID       pgtype.UUID
	Agent    db.Agent
	Assigned db.Agent
	SquadID  pgtype.UUID
}

func (t wakeTarget) key() string {
	return t.Type + ":" + util.UUIDToString(t.ID) + ":" + util.UUIDToString(t.Agent.ID) + ":" + util.UUIDToString(t.Agent.RuntimeID)
}

func resolveWakeTarget(ctx context.Context, q *db.Queries, issue db.Issue) (wakeTarget, error) {
	if !issue.AssigneeType.Valid || !issue.AssigneeID.Valid {
		return wakeTarget{Type: "none"}, nil
	}
	target := wakeTarget{Type: issue.AssigneeType.String, ID: issue.AssigneeID}
	assign := func(a db.Agent) {
		target.Assigned = a
		if AgentHasRuntimeBinding(a) && !a.ArchivedAt.Valid {
			target.Agent = a
		}
	}
	switch target.Type {
	case "member":
		return target, nil
	case "agent":
		agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: issue.AssigneeID, WorkspaceID: issue.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return target, err
		}
		if err == nil {
			assign(agent)
		}
		return target, nil
	case "squad":
		squad, err := q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: issue.AssigneeID, WorkspaceID: issue.WorkspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return target, nil
		}
		if err != nil {
			return target, err
		}
		target.SquadID = squad.ID
		leader, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: squad.LeaderID, WorkspaceID: issue.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return target, err
		}
		if err == nil {
			assign(leader)
		}
		return target, nil
	}
	return wakeTarget{Type: "none"}, nil
}

// childDoneFacts summarizes the newest observation for the timeline entry and
// a member's notification: the closed stage (absent when every sub-issue
// closed) and how many sub-issues that covers.
func childDoneFacts(receipts []db.IssueWakeupReceipt) map[string]any {
	facts := map[string]any{"rule": SystemRuleChildDone}
	for i := len(receipts) - 1; i >= 0; i-- {
		if receipts[i].EventType != wakeupConditionEventType {
			continue
		}
		var payload struct {
			Observed struct {
				All    bool         `json:"all"`
				Stage  *int32       `json:"stage"`
				Total  int          `json:"total"`
				Stages []stageCount `json:"stages"`
				// Set when a finished round of deliveries caused the wake.
				Delivery *deliveryCount `json:"delivery"`
			} `json:"observed"`
		}
		_ = json.Unmarshal(receipts[i].Payload, &payload)
		if d := payload.Observed.Delivery; d != nil {
			facts["timing"], facts["total"], facts["undelivered"] = ChildDoneTimingDelivered, d.Delivered+d.Undelivered, d.Undelivered
			break
		}
		facts["total"] = payload.Observed.Total
		if !payload.Observed.All && payload.Observed.Stage != nil {
			facts["stage"] = *payload.Observed.Stage
			for _, sc := range payload.Observed.Stages {
				if sc.Stage == *payload.Observed.Stage {
					facts["total"] = sc.Total
				}
			}
		}
		break
	}
	return facts
}

// otherChangePending reports whether a sub-issue left or changed stage without
// the rule having been told yet: a change not processed, or a hint that arrived
// after this pass took its own. Pending closes do not count; loadSubIssues reads
// those sub-issues as open.
func otherChangePending(ctx context.Context, tx pgx.Tx, w db.IssueWakeup) (bool, error) {
	var pending bool
	err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM issue_wakeup_receipt WHERE "+conditionHintSQL+
		" AND payload->'changes' ?| ARRAY['detached','restaged']) OR "+
		"EXISTS(SELECT 1 FROM issue_child_event WHERE parent_id=$2 AND processed_at IS NULL AND kind IN ('detached','restaged'))", w.ID, w.IssueID).Scan(&pending)
	return pending, err
}

// judgePass decides what an evaluated pass means for the rule: whether it wakes
// anyone, and the state that records the reading.
//
// Adding or reopening sub-issues closes nothing: a next stage added after the
// last one closed reads as a stage boundary, but the assignee was already woken
// for that close. When sub-issues were only added, reopened or closed, the
// closes alone decide whether a boundary was reached. A change of the parent
// itself that arrives with an addition counts only while the state is empty: a
// parent leaving a parked status may still be owed a wake then.
func judgePass(ctx context.Context, tx pgx.Tx, w db.IssueWakeup, hints conditionHints, met, crossed bool, fingerprint string) (wakes bool, state string, err error) {
	changed := fingerprint != w.ConditionState
	switch {
	case !met:
		return false, "", nil
	case crossed || changed && (hints.other || !hints.added || hints.own && w.ConditionState == ""):
		return true, fingerprint, nil
	case changed:
		// Record the new reading as seen; the next close that reaches a
		// boundary wakes again. A change this pass already reads but was not
		// handed keeps the state for that change's pass.
		pending, err := otherChangePending(ctx, tx, w)
		if err != nil || pending {
			return false, w.ConditionState, err
		}
	}
	return false, fingerprint, nil
}

// dispatchSystem evaluates a system rule and wakes, notifies or records its
// outcome. It mirrors dispatch: the same lock order, receipts, runaway
// protection and timeline entries.
func (s *IssueWakeupService) dispatchSystem(ctx context.Context, prev db.IssueWakeup) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Resolve the target and optional credentials before taking locks, then
	// confirm the target under them.
	snapshot, err := s.Tasks.Queries.GetIssue(ctx, prev.IssueID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	target, err := resolveWakeTarget(ctx, s.Tasks.Queries, snapshot)
	if err != nil {
		return err
	}
	headSHA := s.Tasks.ResolveIssueReviewSHAParam(ctx, prev.IssueID)
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL lock_timeout = '50ms'"); err != nil {
		return err
	}
	q := s.Tasks.Queries.WithTx(tx)
	if target.Agent.ID.Valid {
		var fenced bool
		if err = tx.QueryRow(ctx, "SELECT lock_task_owner_rows($1,$2,$3)", target.Agent.ID, prev.IssueID, target.Agent.RuntimeID).Scan(&fenced); err != nil {
			return err
		}
		if !fenced {
			return pgx.ErrNoRows
		}
	} else if _, err = q.LockWorkspaceForChatSessionCreate(ctx, prev.WorkspaceID); err != nil {
		return err
	}
	issue, err := q.LockWakeupIssue(ctx, prev.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return qCleanupMissingWakeup(ctx, tx, prev.ID)
	}
	if err != nil {
		return err
	}
	w, err := q.LockIssueWakeup(ctx, prev.ID)
	if err != nil {
		return err
	}
	if w.Revision != prev.Revision {
		return tx.Commit(ctx)
	}
	// Every commit below, including those that evaluate nothing, means this
	// pass got the locks an earlier failed pass did not; an error rolls it back.
	if _, err = tx.Exec(ctx, "UPDATE issue_wakeup SET last_error=NULL WHERE id=$1 AND last_error IS NOT NULL", w.ID); err != nil {
		return err
	}
	current, err := resolveWakeTarget(ctx, q, issue)
	if err != nil {
		return err
	}
	if current.key() != target.key() {
		// The assignee changed after the read above; the pending receipts
		// stay for the next pass.
		return s.commitDispatch(ctx, tx, q, w, nil)
	}
	if _, err = tx.Exec(ctx, "UPDATE issue_wakeup_receipt SET processed_at=now() WHERE wakeup_id=$1 AND revision<>$2 AND processed_at IS NULL", w.ID, w.Revision); err != nil {
		return err
	}
	active, err := wakeupIssueActive(ctx, q, issue)
	if err != nil {
		return err
	}
	sleep := func(state string) error {
		if err := q.SetWakeupConditionState(ctx, db.SetWakeupConditionStateParams{ID: w.ID, ConditionState: state}); err != nil {
			return err
		}
		return s.commitDispatch(ctx, tx, q, w, nil)
	}
	// A closed parent or a rule that is off or paused keeps its state; a
	// system rule is never disabled by the platform for a closed issue.
	if !active || !w.Enabled {
		if err = q.DiscardWakeupReceipts(ctx, w.ID); err != nil {
			return err
		}
		return sleep(w.ConditionState)
	}
	// From here on w.ConditionState is the stage reading alone; a rule that
	// waits for delivery keeps the sub-issues that changed next to it.
	waitsForDelivery := readsDelivery(w)
	var stored childDoneState
	if waitsForDelivery {
		stored = parseChildDoneState(w.ConditionState)
		w.ConditionState = stored.Stage
	}
	blocked, err := q.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		return err
	}
	// A parked parent holds: nothing fires and nothing is marked as seen, so
	// a stage that closed meanwhile wakes the assignee once it leaves the parked status.
	// For blockers_done, an unblock that happened before the status's parks_agent
	// flag was disabled is treated as parked so toggling auto-start never
	// retroactively starts issues for pre-toggle unblocks.
	staleBlockerUnblock := false
	if w.SystemRule.String == SystemRuleBlockersDone && w.ConditionState == "" && !blocked {
		if !w.NextFireAt.Valid {
			staleBlockerUnblock = true
		} else {
			allowed, err := issuestatus.CanDispatchRecoverySignal(ctx, q, issue.WorkspaceID, issue.Status, w.NextFireAt.Time)
			if err != nil {
				return err
			}
			staleBlockerUnblock = !allowed
		}
	}
	if issue.TriageState.Valid || issuestatus.IsParked(ctx, q, issue.WorkspaceID, issue.Status) || blocked || staleBlockerUnblock {
		hints, err := consumeConditionHints(ctx, tx, w.ID)
		if err != nil {
			return err
		}
		state := w.ConditionState
		switch {
		case blocked || w.SystemRule.String == SystemRuleBlockersDone:
			// Dependency completion owns the continuation of a blocked parent.
			// Retaining old completion inputs would retry the same queue gate.
			if err = q.DiscardWakeupReceipts(ctx, w.ID); err != nil {
				return err
			}
			state = ""
		case state != "" && (hints.added || hints.closing):
			// Follow the sub-issues as an active parent would, but owe the
			// wake: an empty state fires once the parent leaves the status.
			// One that is already empty may owe a wake, so it stays.
			met, crossed, fingerprint, _, err := s.evaluatePass(ctx, tx, q, w, hints)
			if err != nil {
				return err
			}
			wakes, seen, err := judgePass(ctx, tx, w, hints, met, crossed, fingerprint)
			if err != nil {
				return err
			}
			state = seen
			if wakes {
				state = ""
			}
		}
		if waitsForDelivery && !blocked {
			reading, err := s.readDelivery(ctx, tx, q, w, current.Agent.ID, stored.Changed, hints.events)
			if err != nil {
				return err
			}
			state = childDoneState{Stage: state, Owed: stored.Owed, Changed: reading.changed}.String()
		}
		return sleep(state)
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return err
	}
	hints, err := consumeConditionHints(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	met, crossed, fingerprint, observed, err := s.evaluatePass(ctx, tx, q, w, hints)
	if err != nil {
		return err
	}
	if w.SystemRule.String == SystemRuleBlockersDone && !met {
		if err = q.DiscardWakeupReceipts(ctx, w.ID); err != nil {
			return err
		}
	}
	var activities []wakeupActivity
	var pendingInbox inboxwriter.Deferred
	note := func(action string, details map[string]any) error {
		a, err := recordWakeupActivity(ctx, q, w, action, "system", pgtype.UUID{}, details)
		if err == nil {
			activities = append(activities, a)
		}
		return err
	}
	commit := func() error {
		if err := s.commitDispatch(ctx, tx, q, w, activities); err != nil {
			return err
		}
		if s.Tasks != nil {
			pendingInbox.Flush(s.Tasks.Bus)
		}
		return nil
	}
	// notify puts the facts in a member's inbox and records on them whom it
	// reached, if anyone.
	notify := func(recipient pgtype.UUID, facts map[string]any) error {
		facts["target_type"], facts["target_id"], facts["outcome"] = "member", util.UUIDToString(recipient), "notified"
		details, _ := json.Marshal(facts)
		_, inserted, err := inboxwriter.Deliver(ctx, q, &pendingInbox, inboxwriter.Notification{
			Params: db.CreateInboxItemParams{
				ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, RecipientType: "member", RecipientID: recipient,
				Type: systemInboxType(w), Severity: "info", IssueID: issue.ID, Title: issue.Title,
				ActorType: pgtype.Text{String: "system", Valid: true}, Details: details,
			},
			IssueStatus: &issue.Status,
		})
		if err == nil && !inserted {
			facts["outcome"] = "none"
		}
		return err
	}
	if waitsForDelivery && !hints.closing && !hints.own {
		// Only delivery reads these changes and the scheduled rechecks. Like an
		// added sub-issue they close nothing: parking the next stage's work
		// after the stage before it closed is no news about that stage.
		hints.added = true
	}
	wakes, state, err := judgePass(ctx, tx, w, hints, met, crossed, fingerprint)
	if err != nil {
		return err
	}
	var next pgtype.Timestamptz
	if waitsForDelivery {
		reading, err := s.readDelivery(ctx, tx, q, w, current.Agent.ID, stored.Changed, hints.events)
		if err != nil {
			return err
		}
		nextStage, _ := observed["next_stage"].(int32)
		if stored.Owed > 0 && met {
			wakes, state = true, fingerprint
			// The wake stays due whoever made this pass's changes, unless they
			// got past the owed stage: closing or moving what it still held.
			if nextStage <= stored.Owed || !hints.closing {
				hints.causes = nil
			}
		}
		// The agent's own run on the parent closed the stage. It knows, so this
		// starts no run (acknowledgedBySelf) and what changed stays unreported.
		own, err := allActiveRunsOf(ctx, q, current.Agent.ID, issue.ID, hints.causes)
		if err != nil {
			return err
		}
		// Otherwise a closed stage waits for the parent's agent and for the runs
		// of closed sub-issues: an agent can close its sub-issue and keep
		// working. What ends meanwhile then belongs to the same wake.
		owed := wakes && !own && (reading.held || reading.waitsFor(func(d SubIssueDelivery) bool { return d.facts.Closed }))
		if owed {
			wakes = false
		}
		finished := reading.complete() && !reading.held
		if finished {
			// Not the agent's own doing, whoever closed a stage in the same pass.
			wakes, own, hints.causes = true, false, nil
		}
		if wakes {
			ws, err := q.GetWorkspace(ctx, issue.WorkspaceID)
			if err != nil {
				return err
			}
			reading.observe(observed, ws.IssuePrefix, finished)
			if !own {
				reading.changed = reading.unreported()
			}
		}
		after := childDoneState{Stage: state, Changed: reading.changed}
		if owed {
			after.Owed = max(stored.Owed, nextStage)
		}
		state = after.String()
		next = reading.recheck(now, owed)
	}
	if wakes {
		// Only a run needs permission; a member assignee is just notified.
		allowed := true
		if current.Agent.ID.Valid {
			if allowed, err = s.mayWake(ctx, q, w, current.Agent, hints); err != nil {
				return err
			}
		}
		if allowed {
			if err = recordConditionMet(ctx, q, w, observed, hints.causes, now); err != nil {
				return err
			}
		} else {
			// No input is recorded, so no run can take this along. The person
			// responsible is told instead, and can start the agent themselves.
			facts := systemWakeupFacts(w, []db.IssueWakeupReceipt{conditionMetReceipt(w, observed, nil, now)})
			facts["target_type"], facts["target_id"] = current.Type, util.UUIDToString(current.ID)
			facts["outcome"], facts["reason"] = "none", string(dispatch.ReasonInvocationNotAllowed)
			person, err := s.wakeResponsible(ctx, q, issue, current.Agent)
			if err != nil {
				return err
			}
			if !person.Valid {
				facts["reason"] = string(dispatch.ReasonProjectAccessBlocked)
			} else if err = notify(person, facts); err != nil {
				return err
			}
			if err = note(wakeupActivityTriggered, facts); err != nil {
				return err
			}
		}
	}
	// Issue and dependency writes rearm these rules transactionally. Status
	// categories are immutable through the API, so waiting needs no polling.
	// A rule that owes a wake for delivered work checks again (recheck).
	if err = q.SetWakeupConditionState(ctx, db.SetWakeupConditionStateParams{ID: w.ID, ConditionState: state, NextFireAt: next}); err != nil {
		return err
	}
	receipts, err := q.ListPendingWakeupReceipts(ctx, db.ListPendingWakeupReceiptsParams{WakeupID: w.ID, Revision: w.Revision})
	if err != nil {
		return err
	}
	// Facts a claimed run took along count once that run starts; until then
	// they wait with it, and they come back if it ends without starting.
	receipts, _, taken, err := takenReceipts(ctx, q, receipts)
	if err != nil {
		return err
	}
	for _, run := range taken {
		if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: receiptIDs(run.receipts), TaskID: run.task.ID}); err != nil {
			return err
		}
		if err = q.AdvanceIssueWakeup(ctx, db.AdvanceIssueWakeupParams{ID: w.ID, Enabled: true, NextFireAt: next, LastTaskID: run.task.ID}); err != nil {
			return err
		}
		if err = q.CountWakeupFires(ctx, w.ID); err != nil {
			return err
		}
		facts := systemWakeupFacts(w, run.receipts)
		facts["target_type"], facts["target_id"] = "agent", util.UUIDToString(run.task.AgentID)
		if current.Agent.ID == run.task.AgentID {
			facts["target_type"], facts["target_id"] = current.Type, util.UUIDToString(current.ID)
		}
		facts["outcome"], facts["task_id"] = wakeupOutcomeMerged, util.UUIDToString(run.task.ID)
		if err = note(wakeupActivityTriggered, facts); err != nil {
			return err
		}
	}
	if len(receipts) == 0 {
		return commit()
	}
	ids := receiptIDs(receipts)
	facts := systemWakeupFacts(w, receipts)
	if current.Type != "none" {
		facts["target_type"], facts["target_id"] = current.Type, util.UUIDToString(current.ID)
	}
	// Recorded without a run: nobody to wake, a member to notify, or an
	// assignee whose agent cannot run.
	if current.Type == "member" || !current.Agent.ID.Valid {
		facts["outcome"] = "none"
		if w.SystemRule.String == SystemRuleBlockersDone && current.Type != "member" {
			facts["reason"] = "assignee_unavailable"
		}
		if current.Type == "member" {
			if err = notify(current.ID, facts); err != nil {
				return err
			}
		}
		if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids}); err != nil {
			return err
		}
		if err = note(wakeupActivityTriggered, facts); err != nil {
			return err
		}
		return commit()
	}
	agent := current.Agent
	task, err := q.FindPendingWakeupTask(ctx, util.UUIDToString(w.ID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	taskExists := err == nil
	if taskExists && task.Status == "dispatched" {
		// A claimed prompt is immutable; the new facts wait for the next run.
		return commit()
	}
	instruction := withPermittedInstruction(ctx, q, w, agent)
	if ws, e := q.GetWorkspace(ctx, issue.WorkspaceID); e == nil {
		instruction.Instruction = systemWakeupInstruction(instruction, ws.Settings)
	} else {
		instruction.Instruction = systemWakeupInstruction(instruction, nil)
	}
	noteText, evidence := mergeWakeupEvidence(instruction, task, receipts)
	if taskExists {
		task, err = q.ReplaceWakeupEvidence(ctx, db.ReplaceWakeupEvidenceParams{ID: task.ID, HandoffNote: pgtype.Text{String: noteText, Valid: true}, WakeupEvidence: evidence})
		if err != nil {
			return err
		}
		if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids, TaskID: task.ID}); err != nil {
			return err
		}
		return commit()
	}
	// The agent's own unfinished run on the parent closed the stage: no second
	// run. A run of the agent waiting to start there takes the facts along
	// when it is claimed (JoinWaitingWakeups).
	self, err := acknowledgedBySelf(ctx, q, w, agent.ID, issue.ID, receipts)
	if err != nil {
		return err
	}
	if self {
		facts["outcome"] = wakeupOutcomeAcknowledged
		if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids}); err != nil {
			return err
		}
		if err = note(wakeupActivityTriggered, facts); err != nil {
			return err
		}
		return commit()
	}
	if w.SystemRule.String == SystemRuleBlockersDone {
		var running bool
		// Only a non-comment assignment run (or an existing blockers_done run)
		// already covers the released work. A comment-triggered run only
		// answers its comment unless JoinWaitingWakeups hands it the release;
		// leaving the receipt alive lets a queued comment run take the release
		// on claim (via hasWaitingRun) or lets blockers_done queue a follow-up
		// behind an already-claimed/running comment run.
		if err = tx.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM agent_task_queue
			WHERE issue_id=$1 AND agent_id=$2
			  AND status IN ('queued','deferred','dispatched','running','waiting_local_directory')
			  AND trigger_comment_id IS NULL
			  AND COALESCE(cardinality(coalesced_comment_ids), 0) = 0
			  AND (context IS NULL OR context->>'wakeup_id' IS NULL OR context->>'wakeup_system' = 'blockers_done')
			  AND ($3::uuid IS NULL OR (squad_id = $3 AND is_leader_task))
		)`, issue.ID, agent.ID, current.SquadID).Scan(&running); err != nil {
			return err
		}
		if running {
			if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids}); err != nil {
				return err
			}
			facts["outcome"] = wakeupOutcomeAcknowledged
			if err = note(wakeupActivityTriggered, facts); err != nil {
				return err
			}
			return commit()
		}
	}
	attr, err := childDoneRunAs(ctx, q, issue, agent)
	if err != nil {
		return err
	}
	// Recorded without a run, like an assignee whose agent cannot run.
	if err = guardRunProjectsAccess(ctx, q, issue.WorkspaceID, agent, attr.UserID, attr.AccountableUserID, issue.ProjectID); err != nil {
		if !errors.Is(err, ErrProjectAccessDenied) {
			return err
		}
		facts["outcome"], facts["reason"] = "none", string(dispatch.ReasonProjectAccessBlocked)
		if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids}); err != nil {
			return err
		}
		if err = note(wakeupActivityTriggered, facts); err != nil {
			return err
		}
		return commit()
	}
	waiting, err := hasWaitingRun(ctx, q, issue.ID, agent.ID, attr.UserID)
	if err != nil {
		return err
	}
	if waiting {
		return commit()
	}
	recent, err := q.CountRecentWakeupTasks(ctx, db.CountRecentWakeupTasksParams{WakeupID: util.UUIDToString(w.ID), IssueID: w.IssueID, Since: pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}})
	if err != nil {
		return err
	}
	// Dependency completion is the queue's automatic admission path; it cannot be paused.
	if recent >= wakeupHourlyRunLimit && w.SystemRule.String != SystemRuleBlockersDone {
		if err = q.PauseIssueWakeup(ctx, db.PauseIssueWakeupParams{ID: w.ID, PausedReason: pgtype.Text{String: wakeupPausedRate, Valid: true}, BlockRuns: true}); err != nil {
			return err
		}
		if err = q.DiscardWakeupReceipts(ctx, w.ID); err != nil {
			return err
		}
		if err = note(wakeupActivityPaused, map[string]any{"rule": w.SystemRule.String, "reason": wakeupPausedRate, "limit": wakeupHourlyRunLimit}); err != nil {
			return err
		}
		return commit()
	}
	if err = guardIssueNotInTriage(ctx, q, issue.ID, OriginDerived); err != nil {
		return err
	}
	effective, err := resolveTaskRuntimeConfigOn(ctx, q, agent, attr.UserID, s.Tasks.LiveRuntimeModels)
	if err != nil {
		reason, ok := RuntimeConfigDispatchReason(err)
		if !ok {
			return err
		}
		facts["outcome"], facts["reason"] = "none", string(reason)
		if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids}); err != nil {
			return err
		}
		if err = note(wakeupActivityTriggered, facts); err != nil {
			return err
		}
		return commit()
	}
	overlay, err := s.Tasks.buildRuntimeMCPOverlayWithQueries(ctx, q, attr.UserID, agent)
	if err != nil {
		return err
	}
	source, delegatedFrom, _, _ := attributionCreateParams(attr)
	usageSquadID := current.SquadID
	if !usageSquadID.Valid {
		// System wakeups use the issue's origin for run identity. Usage
		// inheritance from that origin requires squad membership.
		usageSquadID = resolveIssueOriginSquadID(ctx, q, issue, agent.ID)
	}
	contextJSON, _ := json.Marshal(map[string]any{"wakeup_id": util.UUIDToString(w.ID), "wakeup_revision": w.Revision, "wakeup_evidence": evidence, "wakeup_system": w.SystemRule.String})
	task, err = q.CreateWakeupTask(ctx, db.CreateWakeupTaskParams{
		ID: dbid.NewV7(), AgentID: agent.ID, RuntimeID: effective.RuntimeID, EffectiveModel: TaskEffectiveModel(effective), EffectiveThinkingLevel: TaskEffectiveThinkingLevel(effective), EffectiveServiceTier: TaskEffectiveServiceTier(effective), EffectiveRuntimeConfig: effective.RuntimeConfig, EffectiveMaxConcurrentTasks: TaskEffectiveMaxConcurrentTasks(effective), RuntimeConfigSource: TaskRuntimeConfigSource(effective), RuntimeConfigHint: RuntimeConfigHintJSON(effective.Hint), IssueID: issue.ID, Priority: priorityToInt(issue.Priority),
		TriggerSummary: pgtype.Text{String: systemTriggerSummary(w), Valid: true}, HandoffNote: pgtype.Text{String: noteText, Valid: true},
		IsLeaderTask: pgtype.Bool{Bool: current.Type == "squad", Valid: current.Type == "squad"}, SquadID: current.SquadID, UsageSquadID: usageSquadID,
		OriginatorUserID: attr.UserID, AccountableUserID: attr.AccountableUserID, OriginatorSource: source, DelegatedFromTaskID: delegatedFrom,
		RuleVersionID: attr.RuleVersionID, TriggerEvidenceKind: pgtype.Text{String: "issue_wakeup", Valid: true}, TriggerEvidenceRefID: w.ID,
		HeadSha: headSHA, WakeupContext: contextJSON, RuntimeMcpOverlay: overlay.Overlay, RuntimeConnectedApps: overlay.ConnectedApps,
	})
	if err != nil {
		return err
	}
	if err = q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: ids, TaskID: task.ID}); err != nil {
		return err
	}
	if err = q.AdvanceIssueWakeup(ctx, db.AdvanceIssueWakeupParams{ID: w.ID, Enabled: true, NextFireAt: next, LastTaskID: task.ID}); err != nil {
		return err
	}
	if err = q.CountWakeupFires(ctx, w.ID); err != nil {
		return err
	}
	facts["outcome"], facts["task_id"] = "woke", util.UUIDToString(task.ID)
	if err = note(wakeupActivityTriggered, facts); err != nil {
		return err
	}
	if err = commit(); err != nil {
		return err
	}
	s.Tasks.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
	s.Tasks.NotifyTaskEnqueued(ctx, task)
	return nil
}

// SystemWakeupInput is a person's change to a system rule on one issue.
// Omitted fields keep their value.
type SystemWakeupInput struct {
	Enabled     *bool   `json:"enabled"`
	Instruction *string `json:"instruction"`
	// Timing is ChildDoneTimingClosed or ChildDoneTimingDelivered.
	Timing *string `json:"timing"`
}

func (in SystemWakeupInput) validate() error {
	if in.Timing != nil && !validChildDoneTiming(*in.Timing) {
		return fmt.Errorf("%w: timing must be %s or %s", ErrWakeupInput, ChildDoneTimingClosed, ChildDoneTimingDelivered)
	}
	if in.Instruction != nil && len(strings.TrimSpace(*in.Instruction)) > MaxSystemWakeupInstruction {
		return fmt.Errorf("%w: instruction must be at most %d bytes", ErrWakeupInput, MaxSystemWakeupInstruction)
	}
	return nil
}

// UpdateChildDoneRule applies a member's change on one issue. From then on
// the rule no longer follows the workspace default. Turning it off withdraws
// runs that have not started. Turning it on or changing its timing starts from
// what holds now: only later changes wake.
//
// The instruction goes into the assigned agent's prompt, so changing it takes
// the right to run that agent, and leaves an activity entry naming the member.
func (s *IssueWakeupService) UpdateChildDoneRule(ctx context.Context, issueID, member pgtype.UUID, in SystemWakeupInput) (db.IssueWakeup, error) {
	var out db.IssueWakeup
	if err := in.validate(); err != nil {
		return out, err
	}
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	issue, err := q.LockWakeupIssue(ctx, issueID)
	if err != nil {
		return out, err
	}
	// Changes recorded while the rule is off go to the parent's other rules
	// now, so turning it on below takes them as seen. This comes before
	// creating a missing rule, the order processChildEvents locks in. The
	// scheduler dispatches the hints.
	if in.Enabled != nil && *in.Enabled || in.Timing != nil {
		if _, _, err = handOverChildEvents(ctx, tx, q, issue.ID); err != nil {
			return out, err
		}
	}
	rule, _, err := EnsureChildDoneRule(ctx, tx, q, issue)
	if err != nil {
		return out, err
	}
	if rule, err = q.LockIssueWakeup(ctx, rule.ID); err != nil {
		return out, err
	}
	enabled, instruction := rule.Enabled, rule.Instruction
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.Instruction != nil {
		instruction = strings.TrimSpace(*in.Instruction)
	}
	timing := ChildDoneTiming(rule)
	retimed := in.Timing != nil && *in.Timing != timing
	if retimed {
		timing = *in.Timing
	}
	// Clients send the instruction along when they only flip the switch, so
	// an unchanged one is not an edit.
	edited := instruction != rule.Instruction
	if edited {
		target, err := resolveWakeTarget(ctx, q, issue)
		if err != nil {
			return out, err
		}
		// Also while the agent cannot run: the text waits for it.
		if target.Assigned.ID.Valid && !agentinvoke.Allowed(ctx, q, target.Assigned, "member", util.UUIDToString(member), "", util.UUIDToString(issue.WorkspaceID)) {
			return out, ErrWakeupAgentNotInvocable
		}
	}
	if out, err = q.CustomizeSystemWakeup(ctx, db.CustomizeSystemWakeupParams{ID: rule.ID, Enabled: enabled, Instruction: instruction, Condition: childDoneConditionFor(timing), UpdatedBy: member}); err != nil {
		return out, err
	}
	var activities []wakeupActivity
	if edited {
		a, err := recordWakeupActivity(ctx, q, out, wakeupActivityInstructionUpdated, "member", member, map[string]any{"rule": rule.SystemRule.String})
		if err != nil {
			return out, err
		}
		activities = append(activities, a)
	}
	if enabled && (!rule.Enabled || retimed) {
		if err = baselineChildDone(ctx, tx, q, out); err != nil {
			return out, err
		}
	}
	var cancelled []db.AgentTaskQueue
	if !enabled {
		if err = q.DiscardWakeupReceipts(ctx, rule.ID); err != nil {
			return out, err
		}
		if cancelled, err = q.CancelUnstartedWakeupTasks(ctx, util.UUIDToString(rule.ID)); err != nil {
			return out, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	s.publishWakeupActivities(activities...)
	if len(activities) == 0 && wakeupChanged(rule, out) {
		s.publishWakeupChanged(out.WorkspaceID, out.IssueID)
	}
	for _, task := range cancelled {
		s.Tasks.broadcastTaskEvent(ctx, protocol.EventTaskCancelled, task)
	}
	return out, nil
}

// SetChildDoneDefault stores the rule's workspace default and applies it to
// every rule nobody customized. It returns how many rules changed.
func (s *IssueWakeupService) SetChildDoneDefault(ctx context.Context, workspaceID pgtype.UUID, in SystemWakeupInput) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	patch := map[string]any{}
	if in.Enabled != nil {
		patch[WorkspaceSettingChildDone] = *in.Enabled
	}
	if in.Timing != nil {
		patch[WorkspaceSettingChildDoneTiming] = *in.Timing
	}
	if in.Instruction != nil {
		patch[WorkspaceSettingChildDoneInstruction] = strings.TrimSpace(*in.Instruction)
	}
	if len(patch) == 0 {
		return 0, nil
	}
	raw, _ := json.Marshal(patch)
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	// Fields the caller did not send keep their stored value, so another
	// change must not commit between this read and the merge.
	settings, err := q.LockWorkspaceSettings(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	if err = q.MergeWorkspaceSettings(ctx, db.MergeWorkspaceSettingsParams{ID: workspaceID, Patch: raw}); err != nil {
		return 0, err
	}
	wasEnabled, wasInstruction := SystemWakeupDefault(settings)
	enabled, timing := wasEnabled, SystemWakeupTiming(settings)
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	retimed := in.Timing != nil && *in.Timing != timing
	if retimed {
		timing = *in.Timing
	}
	var changed []db.IssueWakeup
	if in.Enabled != nil || in.Timing != nil {
		if changed, err = q.ApplySystemWakeupDefault(ctx, db.ApplySystemWakeupDefaultParams{WorkspaceID: workspaceID, SystemRule: systemRuleText(SystemRuleChildDone), Enabled: enabled, Condition: childDoneConditionFor(timing)}); err != nil {
			return 0, err
		}
		for _, rule := range changed {
			if enabled {
				// As in UpdateChildDoneRule. The rule already counts as on
				// here and gets a hint too; baselineChildDone drops it.
				if _, _, err = handOverChildEvents(ctx, tx, q, rule.IssueID); err != nil {
					return 0, err
				}
				if err = baselineChildDone(ctx, tx, q, rule); err != nil {
					return 0, err
				}
				continue
			}
			if err = q.DiscardWakeupReceipts(ctx, rule.ID); err != nil {
				return 0, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	if len(changed) > 0 || enabled != wasEnabled || retimed || (in.Instruction != nil && strings.TrimSpace(*in.Instruction) != wasInstruction) {
		s.publishWakeupChanged(workspaceID, pgtype.UUID{})
	}
	return int64(len(changed)), nil
}
