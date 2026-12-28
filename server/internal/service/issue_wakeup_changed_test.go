package service

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// wakeupChanges records wakeup:changed events. Each call returns the issues
// named since the last one, "" for a change that names none.
func wakeupChanges(t *testing.T, s *IssueWakeupService, workspace string) func() []string {
	t.Helper()
	var got []string
	s.Tasks.Bus.Subscribe(protocol.EventWakeupChanged, func(e events.Event) {
		if e.WorkspaceID != workspace {
			t.Errorf("wakeup:changed for workspace %q, want %q", e.WorkspaceID, workspace)
		}
		issue, _ := e.Payload.(map[string]any)["issue_id"].(string)
		got = append(got, issue)
	})
	return func() []string {
		out := got
		got = nil
		return out
	}
}

func wantChanges(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s published wakeup:changed for %q, want %q", what, got, want)
	}
}

func TestWakeupChangedWhenAScheduleMovesOn(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	id := util.UUIDToString(issue)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "every", Mode: "continuous", IntervalSeconds: 3600, Instruction: "Check CI"})
	changes := wakeupChanges(t, s, f.WorkspaceID)

	wakeDispatch(t, s, w)
	wantChanges(t, "a pass before the rule is due", changes())

	// A run of the agent already waits: the timer moves on and no run is queued.
	waiting := wakeWaitingRun(t, f, issue, agent, f.UserID)
	wakeTick(t, f, s, w.ID)
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("queued %d runs next to the waiting one", n)
	}
	wantChanges(t, "a timer that moved on without a run", changes(), id)

	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", waiting)
	wakeTick(t, f, s, w.ID)
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("queued %d runs, want 1", n)
	}
	wantChanges(t, "a scheduled run", changes(), id)

	// The rule's own run is claimed: the timer still moves on.
	f.Exec(t, "UPDATE agent_task_queue SET status='dispatched',dispatched_at=now() WHERE context->>'wakeup_id'=$1", util.UUIDToString(w.ID))
	wakeTick(t, f, s, w.ID)
	wantChanges(t, "a timer that moved on behind a claimed run", changes(), id)
}

func TestWakeupChangedWhenAConditionDiagnosticChanges(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	id := util.UUIDToString(issue)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Instruction: "Review when ready",
		Condition: condition(t, map[string]any{"type": "issue_field", "field": "status", "value": "in_review"})})
	changes := wakeupChanges(t, s, f.WorkspaceID)

	// Only the platform's own next check moves.
	wakeTick(t, f, s, w.ID)
	wantChanges(t, "a check with the same result", changes())

	f.Exec(t, "UPDATE issue_wakeup SET last_error='earlier failure' WHERE id=$1", w.ID)
	wakeTick(t, f, s, w.ID)
	wantChanges(t, "a check that cleared an error", changes(), id)
}

func TestWakeupChangedOnceForARepeatedFailure(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Instruction: "Review when ready",
		Condition: condition(t, map[string]any{"type": "issue_field", "field": "status", "value": "in_review"})})
	changes := wakeupChanges(t, s, f.WorkspaceID)
	// Every pass fails the same way: another writer holds the issue.
	failPass := func() {
		current, err := f.q.LocklessWakeup(ctx, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, "SELECT 1 FROM issue WHERE id=$1 FOR UPDATE", issue); err != nil {
			t.Fatal(err)
		}
		if errs := s.dispatchFromTick(ctx, current); len(errs) == 0 {
			t.Fatal("a pass blocked on its issue row reported no error")
		}
	}
	untilFailureNoted(t, f, w.ID, failPass, func(got db.IssueWakeup) bool { return got.LastError.Valid })
	wantChanges(t, "the first noted failure", changes(), util.UUIDToString(issue))

	noted, err := f.q.LocklessWakeup(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	untilFailureNoted(t, f, w.ID, failPass, func(got db.IssueWakeup) bool { return got.UpdatedAt.Time.After(noted.UpdatedAt.Time) })
	wantChanges(t, "the same failure again", changes())
}

func TestWakeupChangedWhenTheRuleIsTurnedOffForPermission(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "every", Mode: "continuous", IntervalSeconds: 3600, Instruction: "Check CI"})
	changes := wakeupChanges(t, s, f.WorkspaceID)
	f.Exec(t, "UPDATE agent SET archived_at=now() WHERE id=$1", agent)
	if got := wakeTick(t, f, s, w.ID); got.Enabled || !got.LastError.Valid {
		t.Fatalf("the rule kept running: enabled=%t error=%+v", got.Enabled, got.LastError)
	}
	wantChanges(t, "turning the rule off", changes(), util.UUIDToString(issue))
	wakeTick(t, f, s, w.ID)
	wantChanges(t, "a pass over the rule that is off", changes())
}

func TestWakeupChangedOnEdit(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	id, member := util.UUIDToString(issue), parseTestUUID(t, f.UserID)
	changes := wakeupChanges(t, s, f.WorkspaceID)
	in := WakeupInput{AgentID: agent, Kind: "every", Mode: "continuous", IntervalSeconds: 3600, Instruction: "Check CI"}
	w := wakeCreate(t, f, s, issue, in)
	wantChanges(t, "creating a rule, which has a timeline entry", changes())

	in.IntervalSeconds = 7200
	w, err := s.Save(ctx, issue, member, pgtype.UUID{}, w.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	wantChanges(t, "editing the schedule", changes(), id)

	edit := func(text string) {
		t.Helper()
		if err := s.EditInstruction(ctx, issue, w.ID, member, WakeupInstructionInput{Instruction: text, ExpectedInstruction: "Check CI", Revision: w.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	edit("Check CI")
	wantChanges(t, "saving the same instruction", changes())
	edit("Check CI twice")
	wantChanges(t, "editing the instruction", changes(), id)
}

func TestWakeupChangedForTheSubIssueRule(t *testing.T) {
	f, s, issue, _ := conditionFixture(t)
	ctx := context.Background()
	id, member := util.UUIDToString(issue), parseTestUUID(t, f.UserID)
	workspace := parseTestUUID(t, f.WorkspaceID)
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", issue)
	changes := wakeupChanges(t, s, f.WorkspaceID)

	// Adding a sub-issue is announced before the parent's rule exists.
	f.Issue(t, "Child", testutil.Cols{"parent_issue_id": id})
	if err := s.ProcessChildEvents(ctx, issue); err != nil {
		t.Fatal(err)
	}
	wantChanges(t, "creating the parent's rule", changes(), id)

	off, on := false, true
	set := func(enabled *bool) {
		t.Helper()
		if _, err := s.SetChildDoneDefault(ctx, workspace, SystemWakeupInput{Enabled: enabled}); err != nil {
			t.Fatal(err)
		}
	}
	set(&on)
	wantChanges(t, "saving the same workspace default", changes())
	set(&off)
	wantChanges(t, "changing the workspace default", changes(), "")

	toggle := func(enabled *bool) {
		t.Helper()
		if _, err := s.UpdateChildDoneRule(ctx, issue, member, SystemWakeupInput{Enabled: enabled}); err != nil {
			t.Fatal(err)
		}
	}
	toggle(&on)
	wantChanges(t, "turning the issue's rule on", changes(), id)
	toggle(&on)
	wantChanges(t, "turning it on again", changes())

	rule, err := f.q.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: issue, SystemRule: systemRuleText(SystemRuleChildDone)})
	if err != nil {
		t.Fatal(err)
	}
	pass := func() {
		t.Helper()
		if err := s.dispatchSystem(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	f.Exec(t, "UPDATE issue_wakeup SET last_error='earlier failure' WHERE id=$1", rule.ID)
	pass()
	wantChanges(t, "a pass that cleared an error", changes(), id)
	pass()
	wantChanges(t, "a pass that changed nothing", changes())
}
