package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func finishWakeupRuns(t *testing.T, f principalFixture, id pgtype.UUID) {
	t.Helper()
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE context->>'wakeup_id'=$1 AND status IN ('queued','dispatched','running')", util.UUIDToString(id))
}

func TestWakeupMaxFiresPausesAfterTheCap(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", MaxFires: 2,
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	for i := range 3 {
		f.Comment(t, util.UUIDToString(issue), "question")
		w = wakeTick(t, f, s, w.ID)
		if i < 2 {
			finishWakeupRuns(t, f, w.ID)
		}
	}
	if n := wakeRuns(t, f, w.ID); n != 2 {
		t.Fatalf("capped rule started %d runs, want 2", n)
	}
	if w.Enabled || w.PausedReason.String != wakeupPausedMaxFires || w.DisabledAt.Valid {
		t.Fatalf("rule after cap: enabled=%t reason=%q disabled_at=%v", w.Enabled, w.PausedReason.String, w.DisabledAt)
	}
	if n := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='wakeup_paused' AND details->>'reason'='max_fires'", issue); n != 1 {
		t.Fatalf("pause timeline entries = %d, want 1", n)
	}
	// Turning it back on starts a new count.
	w, err := s.Enable(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, w.ID, WakeupEnableInput{Revision: w.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if !w.Enabled || w.FireCount != 0 || w.PausedReason.Valid {
		t.Fatalf("re-enabled rule = enabled %t count %d reason %v", w.Enabled, w.FireCount, w.PausedReason)
	}
}

func TestWakeupBurstPausesTheRule(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	for range wakeupHourlyRunLimit {
		f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "completed", "context": `{"wakeup_id":"` + util.UUIDToString(w.ID) + `"}`,
			"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")})
	}
	f.Comment(t, util.UUIDToString(issue), "one more")
	got := wakeTick(t, f, s, w.ID)
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1 AND status='queued'", util.UUIDToString(w.ID)); n != 0 {
		t.Fatalf("burst still queued %d runs", n)
	}
	if got.Enabled || got.PausedReason.String != wakeupPausedRate || !got.DisabledAt.Valid {
		t.Fatalf("rule after burst: enabled=%t reason=%q disabled_at=%v", got.Enabled, got.PausedReason.String, got.DisabledAt)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 0 {
		t.Fatalf("paused rule kept %d pending inputs", n)
	}
	// "Wake now" is refused until someone turns the rule back on.
	if err := s.Trigger(context.Background(), issue, w.ID, parseTestUUID(t, f.UserID)); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("wake now on a paused rule: %v", err)
	}
}

func TestWakeupLoopBetweenRulesPausesTheRule(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	a := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Reply to the other agent"})
	b := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, Instruction: "Unrelated rule"})
	chain := func(ids ...pgtype.UUID) string {
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = util.UUIDToString(id)
		}
		raw, _ := json.Marshal(out)
		return string(raw)
	}
	// The other side of the review round is another agent: an agent's own
	// comments never wake it.
	var runtime string
	f.QueryRow(t, "SELECT runtime_id::text FROM agent WHERE id=$1", agent).Scan(&runtime)
	reviewer := f.Agent(t, "Reviewer", runtime)
	run := func(ctx string) string {
		return f.Task(t, reviewer, testutil.Cols{"issue_id": issue, "status": "running", "context": ctx, "runtime_id": runtime})
	}
	// Once through the loop is a normal review round: A's run wakes B's
	// agent, whose comment wakes A again.
	once := run(`{"wakeup_id":"` + util.UUIDToString(b.ID) + `","wakeup_chain":` + chain(a.ID, b.ID) + `}`)
	f.Comment(t, util.UUIDToString(issue), "round one", testutil.Cols{"author_type": "agent", "author_id": reviewer, "source_task_id": once})
	got := wakeTick(t, f, s, a.ID)
	if !got.Enabled || wakeRuns(t, f, a.ID) != 1 {
		t.Fatalf("first round was blocked: enabled=%t runs=%d", got.Enabled, wakeRuns(t, f, a.ID))
	}
	var stored struct {
		Chain []string `json:"wakeup_chain"`
	}
	task, err := f.q.GetAgentTask(context.Background(), got.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(task.Context, &stored)
	if strings.Join(stored.Chain, ",") != strings.Join([]string{util.UUIDToString(a.ID), util.UUIDToString(b.ID), util.UUIDToString(a.ID)}, ",") {
		t.Fatalf("run chain = %v", stored.Chain)
	}
	finishWakeupRuns(t, f, a.ID)
	// The third pass through A without a person in between is a loop.
	again := run(`{"wakeup_id":"` + util.UUIDToString(b.ID) + `","wakeup_chain":` + chain(a.ID, b.ID, a.ID, b.ID) + `}`)
	f.Comment(t, util.UUIDToString(issue), "round two", testutil.Cols{"author_type": "agent", "author_id": reviewer, "source_task_id": again})
	got = wakeTick(t, f, s, a.ID)
	if got.Enabled || got.PausedReason.String != wakeupPausedLoop || wakeRuns(t, f, a.ID) != 1 {
		t.Fatalf("loop not stopped: enabled=%t reason=%q runs=%d", got.Enabled, got.PausedReason.String, wakeRuns(t, f, a.ID))
	}
	// A person's comment starts a fresh chain once the rule is back on.
	got, err = s.Enable(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, a.ID, WakeupEnableInput{Revision: got.Revision})
	if err != nil {
		t.Fatal(err)
	}
	f.Comment(t, util.UUIDToString(issue), "from a person")
	if got = wakeTick(t, f, s, a.ID); !got.Enabled || wakeRuns(t, f, a.ID) != 2 {
		t.Fatalf("member comment after re-enable: enabled=%t runs=%d", got.Enabled, wakeRuns(t, f, a.ID))
	}
}

func TestWakeupTriggerDeleteAndCheckIn(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	member := parseTestUUID(t, f.UserID)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "Check the migration"})
	if err := s.Trigger(ctx, issue, w.ID, member); err != nil {
		t.Fatal(err)
	}
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("wake now started %d runs, want 1", n)
	}
	var taskID pgtype.UUID
	f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE context->>'wakeup_id'=$1", util.UUIDToString(w.ID)).Scan(&taskID)
	// Only the running check itself can check in.
	if err := s.CheckIn(ctx, issue, w.ID, taskID, agent, "Nothing changed"); !errors.Is(err, ErrWakeupConflict) {
		t.Fatalf("queued run check-in: %v", err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", taskID)
	if err := s.CheckIn(ctx, issue, w.ID, taskID, util.UUIDToString(member), "Nothing changed"); !errors.Is(err, ErrWakeupForbidden) {
		t.Fatalf("another actor's check-in: %v", err)
	}
	if err := s.CheckIn(ctx, issue, w.ID, taskID, agent, "  Progress 38%, 0 failures  "); err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if !HasWakeupCheckin(task) {
		t.Fatalf("check-in not stored: %s", task.Context)
	}
	if n := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='wakeup_checkin' AND details->>'note'='Progress 38%, 0 failures'", issue); n != 1 {
		t.Fatalf("check-in timeline entries = %d, want 1", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='wakeup_checkin' AND details->>'triggered_by_type'='member' AND details->>'triggered_by_id'=$2", issue, f.UserID); n != 1 {
		t.Fatalf("manual trigger operator not recorded on check-in activity: count=%d", n)
	}
	// Deleting withdraws queued runs and removes the rule.
	if err = s.Trigger(ctx, issue, w.ID, member); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, issue, w.ID, member); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup WHERE id=$1", w.ID); n != 0 {
		t.Fatal("rule not deleted")
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1 AND status='queued'", util.UUIDToString(w.ID)); n != 0 {
		t.Fatalf("delete left %d queued runs", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='running'", taskID); n != 1 {
		t.Fatal("delete must not stop a started run")
	}
}

// Check-ins are allowed only for scheduled checks (every/cron) and
// user-created continuous raw-event rules, and never for once rules, condition
// rules, system rules, timeout wakes, joined runs or stale rule revisions.
func TestWakeupCheckInBoundaries(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	member := parseTestUUID(t, f.UserID)

	checkInWithContext := func(w db.IssueWakeup, extra map[string]any) error {
		payload := map[string]any{
			"wakeup_id":       util.UUIDToString(w.ID),
			"wakeup_revision": w.Revision,
		}
		for k, v := range extra {
			payload[k] = v
		}
		raw, _ := json.Marshal(payload)
		task := f.Task(t, agent, testutil.Cols{
			"issue_id":   issue,
			"status":     "running",
			"context":    string(raw),
			"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')"),
		})
		return s.CheckIn(ctx, issue, w.ID, parseTestUUID(t, task), agent, "nothing needs attention")
	}

	// Allowed: every, cron, and user-created continuous raw-event rules (including comment.created).
	everyRule := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "Periodic check"})
	if err := checkInWithContext(everyRule, nil); err != nil {
		t.Fatalf("every rule check-in: %v", err)
	}
	cronRule := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "cron", CronExpression: "0 9 * * *", Instruction: "Daily check"})
	if err := checkInWithContext(cronRule, nil); err != nil {
		t.Fatalf("cron rule check-in: %v", err)
	}
	continuousStatus := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", EventTypes: []string{"issue.status_changed"}, Instruction: "Watch columns"})
	if err := checkInWithContext(continuousStatus, map[string]any{
		"wakeup_evidence": wakeupEvidence{Version: 1, Facts: []wakeupFact{{EventType: "issue.status_changed", Payload: json.RawMessage(`{"status":"todo"}`)}}},
	}); err != nil {
		t.Fatalf("continuous status event rule check-in: %v", err)
	}
	continuousComment := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", EventTypes: []string{"comment.created"}, Instruction: "Listen for risks"})
	if err := checkInWithContext(continuousComment, map[string]any{
		"wakeup_evidence": wakeupEvidence{Version: 1, Facts: []wakeupFact{{EventType: "comment.created", Payload: json.RawMessage(`{"comment_id":"c1"}`)}}},
	}); err != nil {
		t.Fatalf("continuous comment event rule check-in: %v", err)
	}

	// Excluded: once event, single-time at, continuous condition (--until-*), and system rules.
	onceEvent := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Reply once"})
	if err := checkInWithContext(onceEvent, nil); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("once event rule check-in: %v, want ErrWakeupInput", err)
	}
	atRule := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 600, Instruction: "One-shot reminder"})
	if err := checkInWithContext(atRule, nil); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("at rule check-in: %v, want ErrWakeupInput", err)
	}
	continuousCond := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		Condition: json.RawMessage(`{"type":"issue_field","field":"status","value":"in_review"}`), Instruction: "Review"})
	if err := checkInWithContext(continuousCond, nil); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("continuous condition rule check-in: %v, want ErrWakeupInput", err)
	}
	for _, sysName := range []string{SystemRuleChildDone, SystemRuleBlockersDone} {
		sysRule, err := f.q.CreateSystemWakeup(ctx, db.CreateSystemWakeupParams{
			ID:             dbid.NewV7(),
			WorkspaceID:    parseTestUUID(t, f.WorkspaceID),
			IssueID:        issue,
			EventTypes:     []string{"issue.status_changed"},
			Condition:      json.RawMessage(`{"type":"children_done","each_stage":true}`),
			ConditionState: "",
			Enabled:        true,
			SystemRule:     pgtype.Text{String: sysName, Valid: true},
		})
		if err != nil {
			t.Fatalf("create system rule %s: %v", sysName, err)
		}
		if err := checkInWithContext(sysRule, nil); !errors.Is(err, ErrWakeupInput) {
			t.Fatalf("system rule %s check-in: %v, want ErrWakeupInput", sysName, err)
		}
	}

	// Excluded: timeout wake (--on-timeout wake), alone or mixed with an ordinary event.
	if err := checkInWithContext(continuousStatus, map[string]any{
		"wakeup_evidence": wakeupEvidence{Version: 1, Facts: []wakeupFact{{EventType: wakeupTimeoutEventType, Payload: json.RawMessage(`{"expires_at":"2026-01-01T00:00:00Z"}`)}}},
	}); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("timeout wake check-in: %v, want ErrWakeupInput", err)
	}
	if err := checkInWithContext(continuousStatus, map[string]any{
		"wakeup_evidence": wakeupEvidence{Version: 1, Facts: []wakeupFact{
			{EventType: "issue.status_changed", Payload: json.RawMessage(`{"status":"todo"}`)},
			{EventType: wakeupTimeoutEventType, Payload: json.RawMessage(`{"expires_at":"2026-01-01T00:00:00Z"}`)},
		}},
	}); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("mixed event+timeout wake check-in: %v, want ErrWakeupInput", err)
	}

	// Excluded: another wakeup joined this run (wakeup_joined non-empty).
	if err := checkInWithContext(continuousStatus, map[string]any{
		"wakeup_joined": []joinedWakeup{{WakeupID: util.UUIDToString(onceEvent.ID), Revision: onceEvent.Revision, Note: "joined once rule"}},
	}); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("joined run check-in: %v, want ErrWakeupInput", err)
	}

	// Excluded: once rule updated to continuous while its earlier run is still in flight (revision mismatch).
	oldRevision := onceEvent.Revision
	updated, err := s.Save(ctx, issue, member, pgtype.UUID{}, onceEvent.ID, WakeupInput{
		AgentID: agent, Kind: "event", Mode: "continuous", EventTypes: []string{"comment.created"}, Instruction: "Now continuous",
	})
	if err != nil {
		t.Fatalf("update once rule to continuous: %v", err)
	}
	if updated.Revision == oldRevision {
		t.Fatal("updating wakeup did not bump revision")
	}
	if err := checkInWithContext(updated, map[string]any{"wakeup_revision": oldRevision}); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("stale-revision run check-in after once->continuous update: %v, want ErrWakeupInput", err)
	}
}

// Prompt check-in instructions share wakeupAllowsCheckin with CheckIn: only
// eligible rules without timeout/condition facts offer the check-in command,
// and adding a timeout fact to a queued continuous run strips the offer.
func TestWakeupPromptCheckInOfferMatchesBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		w        db.IssueWakeup
		evidence wakeupEvidence
		want     string
	}{
		{
			name: "every",
			w:    db.IssueWakeup{Kind: "every", Mode: "continuous", Instruction: "x"},
			want: "This is a scheduled check.",
		},
		{
			name: "cron",
			w:    db.IssueWakeup{Kind: "cron", Mode: "continuous", Instruction: "x"},
			want: "This is a scheduled check.",
		},
		{
			name:     "continuous raw event",
			w:        db.IssueWakeup{Kind: "event", Mode: "continuous", Instruction: "x"},
			evidence: wakeupEvidence{Version: 1, Facts: []wakeupFact{{EventType: "issue.status_changed", Payload: json.RawMessage(`{}`)}}},
			want:     "This is a repeating event rule.",
		},
		{
			name: "once event",
			w:    db.IssueWakeup{Kind: "event", Mode: "once", Instruction: "x"},
		},
		{
			name: "at",
			w:    db.IssueWakeup{Kind: "at", Mode: "once", Instruction: "x"},
		},
		{
			name: "continuous condition",
			w:    db.IssueWakeup{Kind: "event", Mode: "continuous", Condition: json.RawMessage(`{"type":"issue_field","field":"status","value":"in_review"}`), Instruction: "x"},
		},
		{
			name: "system rule",
			w:    db.IssueWakeup{Kind: "event", Mode: "continuous", SystemRule: pgtype.Text{String: SystemRuleChildDone, Valid: true}, Instruction: "x"},
		},
		{
			name:     "continuous event with timeout fact",
			w:        db.IssueWakeup{Kind: "event", Mode: "continuous", Instruction: "x"},
			evidence: wakeupEvidence{Version: 1, Facts: []wakeupFact{{EventType: "issue.status_changed", Payload: json.RawMessage(`{}`)}, {EventType: wakeupTimeoutEventType, Payload: json.RawMessage(`{}`)}}},
		},
	}
	for _, c := range cases {
		rendered := renderWakeupEvidence(c.w, c.evidence)
		hasOffer := strings.Contains(rendered, "wakeup checkin")
		if hasOffer != (c.want != "") || (c.want != "" && !strings.Contains(rendered, c.want)) {
			t.Errorf("%s: rendered check-in offer mismatch (hasOffer=%t, want=%q):\n%s", c.name, hasOffer, c.want, rendered)
		}
		if hasOffer && strings.Contains(rendered, "when something changed") {
			t.Errorf("%s: prompt still says 'when something changed':\n%s", c.name, rendered)
		}
	}

	// Merging a timeout receipt into a queued continuous event task removes the check-in offer cleanly without degrading to Legacy.
	w := db.IssueWakeup{Kind: "event", Mode: "continuous", Instruction: "Watch status"}
	note1, raw1 := mergeWakeupEvidence(w, db.AgentTaskQueue{}, []db.IssueWakeupReceipt{{EventType: "issue.status_changed", Payload: json.RawMessage(`{"status":"todo"}`)}})
	if !strings.Contains(note1, "wakeup checkin") {
		t.Fatalf("initial continuous event prompt lacks check-in offer:\n%s", note1)
	}
	ctx1, _ := json.Marshal(map[string]json.RawMessage{"wakeup_evidence": raw1})
	note2, raw2 := mergeWakeupEvidence(w, db.AgentTaskQueue{Context: ctx1, HandoffNote: pgtype.Text{String: note1, Valid: true}}, []db.IssueWakeupReceipt{{EventType: wakeupTimeoutEventType, Payload: json.RawMessage(`{"expires_at":"2026-01-01T00:00:00Z"}`)}})
	if strings.Contains(note2, "wakeup checkin") {
		t.Fatalf("timeout-merged prompt still offers check-in:\n%s", note2)
	}
	var merged wakeupEvidence
	if err := json.Unmarshal(raw2, &merged); err != nil || merged.Legacy != "" || len(merged.Facts) != 2 {
		t.Fatalf("timeout merge lost structured evidence: %s (err=%v)", raw2, err)
	}

	// JoinedWakeupNotes tells primary-wakeup runs to post a comment instead of checking in.
	withPrimary, _ := json.Marshal(map[string]any{
		"wakeup_id":     "w-primary",
		"wakeup_joined": []joinedWakeup{{WakeupID: "w-other", Revision: 1, Note: "Wakeup w-other fired."}},
	})
	if got := JoinedWakeupNotes(withPrimary); !strings.Contains(got, "rather than ending with a check-in") {
		t.Fatalf("primary wakeup with joined rule lacks no-check-in note: %q", got)
	}
	withoutPrimary, _ := json.Marshal(map[string]any{
		"wakeup_joined": []joinedWakeup{{WakeupID: "w-other", Revision: 1, Note: "Wakeup w-other fired."}},
	})
	if got := JoinedWakeupNotes(withoutPrimary); strings.Contains(got, "check-in") {
		t.Fatalf("non-wakeup run with joined rule should not mention check-in: %q", got)
	}
}

// The check-in exception is narrow: only a run that checked in completes
// without the synthesized fallback comment.
func TestCompleteTaskSkipsFallbackCommentOnlyAfterCheckIn(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "cron", CronExpression: "0 9 * * *", Instruction: "Daily check"})
	output, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Checked; nothing new."})
	complete := func(ctxJSON string, withComment bool) int {
		cols := testutil.Cols{"issue_id": issue, "status": "running", "started_at": testutil.Raw("now()"), "context": ctxJSON,
			"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")}
		if withComment {
			cols["trigger_comment_id"] = f.Comment(t, util.UUIDToString(issue), "please check")
		}
		id := parseTestUUID(t, f.Task(t, agent, cols))
		if _, err := s.Tasks.CompleteTask(ctx, id, output, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		return f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='agent' AND source_task_id=$2", issue, id)
	}
	wakeupCtx := `{"wakeup_id":"` + util.UUIDToString(w.ID) + `"`
	if n := complete(wakeupCtx+`,"wakeup_checkin":{"note":"nothing new"}}`, false); n != 0 {
		t.Fatalf("checked-in run posted %d fallback comments", n)
	}
	if n := complete(wakeupCtx+`}`, false); n != 1 {
		t.Fatalf("wakeup run without a check-in posted %d fallback comments, want 1", n)
	}
	if n := complete(`{}`, true); n != 1 {
		t.Fatalf("comment-triggered run posted %d fallback comments, want 1", n)
	}
	if n := complete(`{}`, false); n != 1 {
		t.Fatalf("assignment run posted %d fallback comments, want 1", n)
	}
}

// A member comment appended to a running wakeup turn (task_supplement) must
// never be silenced, regardless of whether it arrives before or after CheckIn.
func TestWakeupCheckInBlockedAndInvalidatedByTaskSupplement(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	member := parseTestUUID(t, f.UserID)
	wsID := parseTestUUID(t, f.WorkspaceID)
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
	f.Exec(t, "UPDATE agent_runtime SET provider='claude' WHERE id=(SELECT runtime_id FROM agent WHERE id=$1)", agent)

	w := wakeCreate(t, f, s, issue, WakeupInput{
		AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"issue.status_changed"}, Instruction: "Watch columns",
	})
	output, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Answering the member follow-up."})

	newRunningTask := func() pgtype.UUID {
		ctxJSON, _ := json.Marshal(map[string]any{
			"wakeup_id":       util.UUIDToString(w.ID),
			"wakeup_revision": w.Revision,
		})
		id := parseTestUUID(t, f.Task(t, agent, testutil.Cols{
			"issue_id":   issue,
			"status":     "running",
			"started_at": testutil.Raw("now()"),
			"context":    string(ctxJSON),
			"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')"),
		}))
		f.Exec(t, "INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1,$2,$3,'task-supplement-v1')", id, wsID, issue)
		return id
	}

	// Order 1: member appends a comment BEFORE CheckIn -> CheckIn is refused, fallback comment is posted.
	t1 := newRunningTask()
	if _, err := f.q.CreateTaskSupplement(ctx, db.CreateTaskSupplementParams{
		TaskID: t1, IssueID: issue, WorkspaceID: wsID, AuthorID: member,
		Content: "Wait, please also check deployment logs", ClientRequestID: dbid.NewV7(),
	}); err != nil {
		t.Fatalf("CreateTaskSupplement before check-in: %v", err)
	}
	f.Exec(t, "UPDATE task_supplement SET status='delivered', delivered_at=now() WHERE task_id=$1", t1)
	if err := s.CheckIn(ctx, issue, w.ID, t1, agent, "no criteria"); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("check-in after supplement: %v, want ErrWakeupInput", err)
	}
	if _, err := s.Tasks.CompleteTask(ctx, t1, output, "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='agent' AND source_task_id=$2", issue, t1); n != 1 {
		t.Fatalf("order 1 fallback comments = %d, want 1", n)
	}

	// Order 2: CheckIn runs BEFORE member appends a comment (via BindCommentTaskSupplement)
	// -> binding clears wakeup_checkin and CompleteTask posts the fallback comment.
	t2 := newRunningTask()
	if err := s.CheckIn(ctx, issue, w.ID, t2, agent, "no criteria"); err != nil {
		t.Fatalf("initial check-in before supplement: %v", err)
	}
	cID := parseTestUUID(t, f.Comment(t, util.UUIDToString(issue), "@agent please check this too"))
	if _, err := f.q.BindCommentTaskSupplement(ctx, db.BindCommentTaskSupplementParams{
		TaskID: t2, IssueID: issue, AgentID: parseTestUUID(t, agent), WorkspaceID: wsID,
		AuthorType: "member", CommentID: cID, AuthorID: member, ClientRequestID: cID,
		MaxAgentBindings: 3, MaxBindingsPerAgent: 2,
	}); err != nil {
		t.Fatalf("BindCommentTaskSupplement after check-in: %v", err)
	}
	f.Exec(t, "UPDATE task_supplement SET status='delivered', delivered_at=now() WHERE task_id=$1", t2)
	task2, err := f.q.GetAgentTask(ctx, t2)
	if err != nil {
		t.Fatal(err)
	}
	if HasWakeupCheckin(task2) {
		t.Fatalf("BindCommentTaskSupplement did not clear wakeup_checkin: %s", task2.Context)
	}
	if _, err := s.Tasks.CompleteTask(ctx, t2, output, "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='agent' AND source_task_id=$2", issue, t2); n != 1 {
		t.Fatalf("order 2 fallback comments = %d, want 1", n)
	}
}

// A retry task must never inherit the prior attempt's wakeup_checkin, and
// HasWakeupCheckin rejects any check-in stamped for a different task ID or
// paired with a joined wakeup.
func TestWakeupCheckInDoesNotCarryOverToRetry(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)

	w := wakeCreate(t, f, s, issue, WakeupInput{
		AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"issue.status_changed"}, Instruction: "Watch columns",
	})
	ctxJSON, _ := json.Marshal(map[string]any{
		"wakeup_id":             util.UUIDToString(w.ID),
		"wakeup_revision":       w.Revision,
		"manual_issue_dispatch": true,
	})
	attempt1 := parseTestUUID(t, f.Task(t, agent, testutil.Cols{
		"issue_id":   issue,
		"status":     "running",
		"started_at": testutil.Raw("now()"),
		"context":    string(ctxJSON),
		"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')"),
	}))
	if err := s.CheckIn(ctx, issue, w.ID, attempt1, agent, "attempt 1 checked in"); err != nil {
		t.Fatalf("attempt 1 check-in: %v", err)
	}
	// Simulate attempt 1 failing/timing out before completing, then retrying.
	f.Exec(t, "UPDATE agent_task_queue SET status='failed', completed_at=now(), error='timeout' WHERE id=$1", attempt1)
	attempt2, err := f.q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: attempt1})
	if err != nil {
		t.Fatalf("CreateRetryTask: %v", err)
	}
	if HasWakeupCheckin(attempt2) || strings.Contains(string(attempt2.Context), "wakeup_checkin") {
		t.Fatalf("retry task inherited wakeup_checkin: %s", attempt2.Context)
	}
	// An automatic retry keeps the rule identity, but must not count as
	// a manual recovery when it succeeds.
	if n := f.Count(t, `SELECT count(*) FROM agent_task_queue
		WHERE id=$1 AND context->>'wakeup_id'=$2 AND NOT (context ? 'manual_issue_dispatch')`,
		attempt2.ID, util.UUIDToString(w.ID)); n != 1 {
		t.Fatalf("retry lost its wakeup or inherited manual dispatch: %s", attempt2.Context)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", attempt2.ID)
	output, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Retry handled the joined rule."})
	if _, err := s.Tasks.CompleteTask(ctx, attempt2.ID, output, "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='agent' AND source_task_id=$2", issue, attempt2.ID); n != 1 {
		t.Fatalf("retry fallback comments = %d, want 1", n)
	}

	// Defense in depth: even if a task's context holds a wakeup_checkin stamped
	// with another task_id (or paired with wakeup_joined), HasWakeupCheckin is false.
	otherTask := db.AgentTaskQueue{
		ID:      dbid.NewV7(),
		Context: json.RawMessage(`{"wakeup_id":"` + util.UUIDToString(w.ID) + `","wakeup_checkin":{"note":"old","task_id":"` + util.UUIDToString(attempt1) + `"}}`),
	}
	if HasWakeupCheckin(otherTask) {
		t.Fatal("HasWakeupCheckin accepted a check-in stamped for a different task ID")
	}
	joinedTask := db.AgentTaskQueue{
		ID:      attempt1,
		Context: json.RawMessage(`{"wakeup_id":"` + util.UUIDToString(w.ID) + `","wakeup_checkin":{"note":"old","task_id":"` + util.UUIDToString(attempt1) + `"},"wakeup_joined":[{"wakeup_id":"other","wakeup_revision":1,"note":"joined"}]}`),
	}
	if HasWakeupCheckin(joinedTask) {
		t.Fatal("HasWakeupCheckin accepted a check-in on a task with wakeup_joined")
	}
}

func TestEffectiveWakeupHandoffNoteStripsCheckInWhenJoined(t *testing.T) {
	w := db.IssueWakeup{
		ID:          dbid.NewV7(),
		IssueID:     dbid.NewV7(),
		Kind:        "event",
		Mode:        "continuous",
		Instruction: "Watch status\nTrigger facts (read current state before deciding what to do):\nquoted in instruction",
	}
	note, rawEv := mergeWakeupEvidence(w, db.AgentTaskQueue{}, []db.IssueWakeupReceipt{{
		EventType: "issue.status_changed",
		Payload:   json.RawMessage(`{"status":"todo"}`),
	}})
	if !strings.Contains(note, "wakeup checkin") {
		t.Fatalf("expected check-in offer in unjoined note:\n%s", note)
	}
	unjoinedCtx, _ := json.Marshal(map[string]any{"wakeup_id": util.UUIDToString(w.ID), "wakeup_evidence": rawEv})
	if got := EffectiveWakeupHandoffNote(note, unjoinedCtx); got != note {
		t.Fatalf("unjoined note was unexpectedly modified:\n%s", got)
	}
	joinedCtx, _ := json.Marshal(map[string]any{
		"wakeup_id":       util.UUIDToString(w.ID),
		"wakeup_evidence": rawEv,
		"wakeup_joined":   []joinedWakeup{{WakeupID: "w-once", Revision: 1, Note: "Wakeup w-once fired."}},
	})
	stripped := EffectiveWakeupHandoffNote(note, joinedCtx)
	if strings.Contains(stripped, "wakeup checkin") {
		t.Fatalf("joined note still contains check-in offer:\n%s", stripped)
	}
	if !strings.Contains(stripped, "quoted in instruction") || !strings.Contains(stripped, `"status":"todo"`) {
		t.Fatalf("stripping check-in offer damaged instruction or trigger facts:\n%s", stripped)
	}
}

func TestWakeupFailureStreakRetainsInputAndAllowsWakeNow(t *testing.T) {
	f, s, issueID, agentID := conditionFixture(t)
	for _, minutesAgo := range []int{3, 2, 1} {
		at := time.Now().Add(-time.Duration(minutesAgo) * time.Minute)
		f.Task(t, agentID, testutil.Cols{
			"issue_id": issueID, "status": "failed", "failure_reason": "agent_error.process_failure",
			"created_at": at, "started_at": at, "completed_at": at,
		})
	}
	w := wakeCreate(t, f, s, issueID, WakeupInput{
		AgentID: agentID, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments",
	})
	f.Comment(t, util.UUIDToString(issueID), "input to retain")
	got := wakeTick(t, f, s, w.ID)
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("automatic wakeup started %d runs during failure pause", n)
	}
	if !got.Enabled || !got.LastError.Valid {
		t.Fatalf("paused wakeup enabled = %t, last error = %q", got.Enabled, got.LastError.String)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 1 {
		t.Fatalf("automatic wakeup retained %d inputs, want 1", n)
	}
	if err := s.Trigger(t.Context(), issueID, w.ID, parseTestUUID(t, f.UserID)); err != nil {
		t.Fatalf("wake now: %v", err)
	}
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("wake now started %d runs, want 1", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1 AND context->>'manual_issue_dispatch'='true'", util.UUIDToString(w.ID)); n != 1 {
		t.Fatalf("wake now stored %d manually initiated runs, want 1", n)
	}
}

func TestChildDoneWakeupRetainsInputDuringFailureStreak(t *testing.T) {
	f, s, issueID, agentID := conditionFixture(t)
	ctx := t.Context()
	f.Exec(t, "UPDATE issue SET status='in_progress',assignee_type='agent',assignee_id=$1 WHERE id=$2", agentID, issueID)
	childID := f.Issue(t, "Child closing during failure streak", testutil.Cols{"parent_issue_id": issueID, "status": "in_progress"})
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", issueID)
	if err := s.ProcessChildEvents(ctx, issueID); err != nil {
		t.Fatal(err)
	}
	for _, minutesAgo := range []int{3, 2, 1} {
		at := time.Now().Add(-time.Duration(minutesAgo) * time.Minute)
		f.Task(t, agentID, testutil.Cols{
			"issue_id": issueID, "status": "failed", "failure_reason": "agent_error.process_failure",
			"created_at": at, "started_at": at, "completed_at": at,
		})
	}
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", childID)
	if err := s.ProcessChildEvents(ctx, issueID); err != nil {
		t.Fatal(err)
	}
	w, err := f.q.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: issueID, SystemRule: systemRuleText(SystemRuleChildDone)})
	if err != nil {
		t.Fatal(err)
	}
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("child-done wakeup started %d runs during failure pause", n)
	}
	if !w.Enabled || w.LastError.String != ErrIssueAgentConsecutiveFailures.Error() {
		t.Fatalf("child-done rule enabled = %t, last error = %q", w.Enabled, w.LastError.String)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 1 {
		t.Fatalf("child-done rule retained %d inputs, want 1", n)
	}
	f.Task(t, agentID, testutil.Cols{"issue_id": issueID, "status": "completed", "completed_at": time.Now()})
	if err := s.dispatchSystem(ctx, w); err != nil {
		t.Fatal(err)
	}
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("child-done rule resumed with %d runs, want 1", n)
	}
}

func TestManualAppDecisionRunCanClearIssueFailureStreak(t *testing.T) {
	f, s, issueID, agentID := conditionFixture(t)
	ctx := t.Context()
	f.Exec(t, "UPDATE issue SET status='in_progress',assignee_type='agent',assignee_id=$1 WHERE id=$2", agentID, issueID)
	for _, minutesAgo := range []int{3, 2, 1} {
		at := time.Now().Add(-time.Duration(minutesAgo) * time.Minute)
		f.Task(t, agentID, testutil.Cols{
			"issue_id": issueID, "status": "failed", "failure_reason": "agent_error.process_failure",
			"created_at": at, "started_at": at, "completed_at": at,
		})
	}
	issue, err := f.q.GetIssue(ctx, issueID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tasks.EnqueueTaskForIssue(ctx, issue); !errors.Is(err, ErrIssueAgentConsecutiveFailures) {
		t.Fatalf("automatic dispatch before app decision: %v", err)
	}
	requestID := dbid.NewV7()
	if err := s.Tasks.EnqueueAppDecisionRun(ctx, issueID, parseTestUUID(t, agentID), parseTestUUID(t, f.UserID), requestID, "approved"); err != nil {
		t.Fatalf("enqueue app approval run: %v", err)
	}
	var taskID pgtype.UUID
	f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE trigger_evidence_ref_id=$1", requestID).Scan(&taskID)
	f.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", taskID)
	if _, err := s.Tasks.CompleteTask(ctx, taskID, []byte("{}"), "", "", "", false, "", ""); err != nil {
		t.Fatalf("complete app approval run: %v", err)
	}
	if _, err := s.Tasks.EnqueueTaskForIssue(ctx, issue); err != nil {
		t.Fatalf("automatic dispatch after successful app approval run: %v", err)
	}
}
