package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func wakeupDisabledRecord(t *testing.T, f principalFixture, id pgtype.UUID) db.IssueWakeup {
	t.Helper()
	w, err := f.q.LocklessWakeup(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func assertDisabledBy(t *testing.T, w db.IssueWakeup, reason string, by, task pgtype.UUID) {
	t.Helper()
	if !w.DisabledAt.Valid || w.DisabledReason.String != reason || w.DisabledBy != by || w.DisabledByTaskID != task {
		t.Fatalf("disabled record = at %v reason %q by %v task %v, want reason %q by %v task %v",
			w.DisabledAt.Valid, w.DisabledReason.String, w.DisabledBy, w.DisabledByTaskID, reason, by, task)
	}
}

// assertDisabledActivity checks the timeline entry names the same actor as the
// stored record.
func assertDisabledActivity(t *testing.T, f principalFixture, issue pgtype.UUID, actorType string, actorID pgtype.UUID) {
	t.Helper()
	var gotType string
	var gotID pgtype.UUID
	var n int
	f.QueryRow(t, `SELECT count(*) OVER (), actor_type, actor_id FROM activity_log WHERE issue_id=$1 AND action=$2`, issue, wakeupActivityDisabled).Scan(&n, &gotType, &gotID)
	if n != 1 || gotType != actorType || gotID != actorID {
		t.Fatalf("wakeup_disabled activity = %d rows, actor %s %v; want 1 row, actor %s %v", n, gotType, gotID, actorType, actorID)
	}
}

func TestWakeupDisableRecordsMemberAndClearsOnEnable(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	owner := parseTestUUID(t, f.UserID)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
	out, err := s.Disable(ctx, issue, w.ID, owner, pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	assertDisabledBy(t, out, wakeupDisabledManual, owner, pgtype.UUID{})
	assertDisabledActivity(t, f, issue, "member", owner)
	rows, err := f.q.ListIssueWakeups(ctx, db.ListIssueWakeupsParams{IssueID: issue, WorkspaceID: w.WorkspaceID, AgentIds: []pgtype.UUID{parseTestUUID(t, agent)}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("list = %d rows, %v", len(rows), err)
	}
	var name string
	f.QueryRow(t, `SELECT name FROM "user" WHERE id=$1`, owner).Scan(&name)
	if rows[0].DisabledReason.String != wakeupDisabledManual || rows[0].DisabledByName.String != name || rows[0].DisabledByAgentID.Valid {
		t.Fatalf("listed disabled record = reason %q by %q agent %v", rows[0].DisabledReason.String, rows[0].DisabledByName.String, rows[0].DisabledByAgentID)
	}

	restored, err := s.Enable(ctx, issue, owner, pgtype.UUID{}, w.ID, WakeupEnableInput{Revision: w.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if restored.DisabledAt.Valid || restored.DisabledReason.Valid || restored.DisabledBy.Valid || restored.DisabledByTaskID.Valid {
		t.Fatalf("enable kept the disabled record: %+v", restored)
	}
}

// An agent run working on one issue can turn off a wakeup on another. The
// record and the timeline name the agent and its run, not only the person.
func TestWakeupDisableByAgentRunOnAnotherIssue(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	owner := parseTestUUID(t, f.UserID)
	other := f.Issue(t, "Batch cleanup")
	f.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", other)
	run := parseTestUUID(t, f.Task(t, agent, testutil.Cols{"issue_id": other, "status": "running",
		"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")}))
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
	out, err := s.Disable(ctx, issue, w.ID, owner, run)
	if err != nil {
		t.Fatal(err)
	}
	assertDisabledBy(t, out, wakeupDisabledManual, owner, run)
	assertDisabledActivity(t, f, issue, "agent", parseTestUUID(t, agent))
	rows, err := f.q.ListIssueWakeups(ctx, db.ListIssueWakeupsParams{IssueID: issue, WorkspaceID: w.WorkspaceID, AgentIds: []pgtype.UUID{parseTestUUID(t, agent)}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("list = %d rows, %v", len(rows), err)
	}
	var agentName string
	f.QueryRow(t, "SELECT name FROM agent WHERE id=$1", agent).Scan(&agentName)
	if rows[0].DisabledByAgentID != parseTestUUID(t, agent) || rows[0].DisabledByAgentName.String != agentName {
		t.Fatalf("listed agent = %v %q", rows[0].DisabledByAgentID, rows[0].DisabledByAgentName.String)
	}
	// An agent the viewer cannot see stays anonymous; the run id still points to it.
	rows, err = f.q.ListIssueWakeups(ctx, db.ListIssueWakeupsParams{IssueID: issue, WorkspaceID: w.WorkspaceID, AgentIds: []pgtype.UUID{}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("list = %d rows, %v", len(rows), err)
	}
	if rows[0].DisabledByAgentID.Valid || rows[0].DisabledByAgentName.Valid || rows[0].DisabledByTaskID != run {
		t.Fatalf("hidden agent leaked: %v %q", rows[0].DisabledByAgentID, rows[0].DisabledByAgentName.String)
	}
}

// Restore undoes only the member's own cancel. A cancel an agent run sent is
// the agent's, so the member turns the rule back on with Enable.
func TestWakeupAgentRunCancelIsNotTheMembersToRestore(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	owner := parseTestUUID(t, f.UserID)
	run := parseTestUUID(t, f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "running",
		"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")}))
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
	if _, err := s.Disable(ctx, issue, w.ID, owner, run); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(ctx, issue, w.ID, owner, WakeupRestoreInput{Revision: w.Revision}); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("restore err = %v, want %v", err, ErrWakeupInput)
	}
	got, err := s.Enable(ctx, issue, owner, pgtype.UUID{}, w.ID, WakeupEnableInput{Revision: w.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.DisabledReason.Valid || got.DisabledBy.Valid || got.DisabledByTaskID.Valid {
		t.Fatalf("enable = %+v", got)
	}
}

func TestWakeupClosingIssueRecordsReasonAndKeepsFirstReason(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	owner := parseTestUUID(t, f.UserID)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
	wakeSetStatus(t, f, issue, "done")
	assertDisabledBy(t, wakeupDisabledRecord(t, f, w.ID), wakeupDisabledIssueClosed, pgtype.UUID{}, pgtype.UUID{})
	// Turning off a rule that is already off does not rewrite who stopped it.
	if _, err := s.Disable(ctx, issue, w.ID, owner, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	assertDisabledBy(t, wakeupDisabledRecord(t, f, w.ID), wakeupDisabledIssueClosed, pgtype.UUID{}, pgtype.UUID{})
}

func TestWakeupCreatorLeavingRecordsReason(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
	if _, err := f.q.DisableIssueWakeupsByCreator(context.Background(), db.DisableIssueWakeupsByCreatorParams{WorkspaceID: w.WorkspaceID, CreatedBy: w.CreatedBy}); err != nil {
		t.Fatal(err)
	}
	assertDisabledBy(t, wakeupDisabledRecord(t, f, w.ID), wakeupDisabledCreatorLeft, pgtype.UUID{}, pgtype.UUID{})
}

func TestWakeupPlatformStopRecordsReasonOnlyWhenRunsAreBlocked(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	burst := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	for range wakeupHourlyRunLimit {
		f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "completed", "context": `{"wakeup_id":"` + util.UUIDToString(burst.ID) + `"}`,
			"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")})
	}
	f.Comment(t, util.UUIDToString(issue), "one more")
	got := wakeTick(t, f, s, burst.ID)
	if got.PausedReason.String != wakeupPausedRate {
		t.Fatalf("burst paused for %q", got.PausedReason.String)
	}
	assertDisabledBy(t, got, wakeupDisabledPlatformStopped, pgtype.UUID{}, pgtype.UUID{})

	// Reaching the cap pauses without turning the rule off.
	capped := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", MaxFires: 1,
		EventTypes: []string{"comment.created"}, Instruction: "Answer once"})
	if err := f.q.PauseIssueWakeup(context.Background(), db.PauseIssueWakeupParams{ID: capped.ID, PausedReason: pgtype.Text{String: wakeupPausedMaxFires, Valid: true}, BlockRuns: false}); err != nil {
		t.Fatal(err)
	}
	if got := wakeupDisabledRecord(t, f, capped.ID); got.DisabledAt.Valid || got.DisabledReason.Valid {
		t.Fatalf("cap recorded a disable: at %v reason %q", got.DisabledAt.Valid, got.DisabledReason.String)
	}
}

func TestWakeupDispatchRecordsWhyItTurnedTheRuleOff(t *testing.T) {
	for _, reason := range []string{wakeupDisabledIssueClosed, wakeupDisabledAccessLost} {
		t.Run(reason, func(t *testing.T) {
			f, s, issue, agent := wakeFixture(t)
			w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, Instruction: "check"})
			if reason == wakeupDisabledIssueClosed {
				// A status written without the close rule, as a legacy writer could.
				f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", issue)
			} else {
				stranger := f.User(t, "stranger", fmt.Sprintf("stranger-%s@example.test", util.UUIDToString(dbid.NewV7())))
				f.Exec(t, "UPDATE issue_wakeup SET created_by=$2 WHERE id=$1", w.ID, stranger)
			}
			got := wakeTick(t, f, s, w.ID)
			if got.Enabled {
				t.Fatal("rule stayed on")
			}
			assertDisabledBy(t, got, reason, pgtype.UUID{}, pgtype.UUID{})
		})
	}
}

func TestSystemWakeupTurnedBackOnClearsDisabledRecord(t *testing.T) {
	f, _, issue, _ := wakeFixture(t)
	ctx := context.Background()
	rule, err := f.q.CreateSystemWakeup(ctx, db.CreateSystemWakeupParams{ID: dbid.NewV7(), WorkspaceID: parseTestUUID(t, f.WorkspaceID), IssueID: issue,
		EventTypes: []string{"issue.status_changed"}, Condition: childDoneCondition, Enabled: true, SystemRule: systemRuleText(SystemRuleChildDone)})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.q.PauseIssueWakeup(ctx, db.PauseIssueWakeupParams{ID: rule.ID, PausedReason: pgtype.Text{String: wakeupPausedRate, Valid: true}, BlockRuns: true}); err != nil {
		t.Fatal(err)
	}
	assertDisabledBy(t, wakeupDisabledRecord(t, f, rule.ID), wakeupDisabledPlatformStopped, pgtype.UUID{}, pgtype.UUID{})
	on, err := f.q.CustomizeSystemWakeup(ctx, db.CustomizeSystemWakeupParams{ID: rule.ID, Enabled: true, Instruction: ""})
	if err != nil {
		t.Fatal(err)
	}
	if on.DisabledAt.Valid || on.DisabledReason.Valid {
		t.Fatalf("turned-on system rule kept its disabled record: reason %q", on.DisabledReason.String)
	}
}
