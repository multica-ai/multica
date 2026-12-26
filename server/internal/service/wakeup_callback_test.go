package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

func callbackOutcome(t *testing.T, body string) wakeupcallback.Outcome {
	t.Helper()
	o, err := wakeupcallback.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// An issue rule with a callback condition starts no run until the callback
// arrives, then wakes its agent once with the reported outcome. The token is
// single-use: a replay is refused and records nothing.
func TestWakeupCallbackWakesIssueRuleOnceWithTheOutcome(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	f.Cleanup(t, "DELETE FROM wakeup_callback WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	token, hash, err := wakeupcallback.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	in := WakeupInput{AgentID: agent, Kind: "event", Instruction: "Read the test result",
		Condition: condition(t, map[string]any{"type": "callback", "label": "make test"}), ExpiresInSeconds: 3600, OnTimeout: "wake"}
	in.SetCallbackHash(hash)
	w := wakeCreate(t, f, s, issue, in)
	var stored WakeupCondition
	if err := json.Unmarshal(w.Condition, &stored); err != nil || stored.Type != "callback" || stored.CallbackID == "" || stored.Label != "make test" {
		t.Fatalf("stored condition = %s (%v)", w.Condition, err)
	}
	if strings.Contains(string(w.Condition), token) {
		t.Fatal("the token must never be stored")
	}
	if n := f.Count(t, "SELECT count(*) FROM wakeup_callback WHERE wakeup_id=$1 AND token_hash=$2 AND used_at IS NULL", w.ID, hash); n != 1 {
		t.Fatalf("callback rows = %d", n)
	}

	// Waiting: no run however often the rule is checked, and the next check
	// is far off because delivery itself wakes the rule.
	got := wakeTick(t, f, s, w.ID)
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("callback rule started %d runs before the callback", n)
	}
	if !got.NextFireAt.Valid || time.Until(got.NextFireAt.Time) < 5*time.Minute {
		t.Fatalf("callback rule polls too often: next %v", got.NextFireAt.Time)
	}

	cb := WakeupCallbackService{Tasks: s.Tasks}
	delivery, err := cb.Deliver(context.Background(), token, callbackOutcome(t, `{"status":"exited","exit_code":1,"summary":"exited with code 1","log_tail":"FAIL pkg/x\n"}`))
	if err != nil {
		t.Fatal(err)
	}
	if delivery.WakeupKind != "issue" || delivery.WakeupID != util.UUIDToString(w.ID) {
		t.Fatalf("delivery = %+v", delivery)
	}
	// Delivery dispatches at once: no scheduler pass is needed.
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("callback started %d runs, want 1", n)
	}
	after, err := f.q.LocklessWakeup(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Enabled {
		t.Fatal("a callback rule fires once")
	}
	task, err := f.q.GetAgentTask(context.Background(), after.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	note := task.HandoffNote.String
	if !strings.Contains(note, "condition.met") || !strings.Contains(note, `"exit_code":1`) || !strings.Contains(note, "FAIL pkg/x") || strings.Contains(note, callbackHintType) {
		t.Fatalf("trigger facts = %s", note)
	}

	// Replay: refused, nothing more recorded.
	if _, err := cb.Deliver(context.Background(), token, callbackOutcome(t, `{"status":"exited","exit_code":0}`)); !errors.Is(err, ErrWakeupCallbackUsed) {
		t.Fatalf("replay: err = %v", err)
	}
	wakeTick(t, f, s, w.ID)
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("replay started a run: %d", n)
	}
	other, _, _ := wakeupcallback.NewToken()
	if _, err := cb.Deliver(context.Background(), other, wakeupcallback.Outcome{Status: "reported"}); !errors.Is(err, ErrWakeupCallbackNotFound) {
		t.Fatalf("unknown token: err = %v", err)
	}
	if _, err := cb.Deliver(context.Background(), "not-a-token", wakeupcallback.Outcome{Status: "reported"}); !errors.Is(err, ErrWakeupCallbackNotFound) {
		t.Fatalf("malformed token: err = %v", err)
	}
}

// The credential lives only as long as its rule waits: past the deadline, or
// once the rule is turned off, a callback is refused.
func TestWakeupCallbackExpiresWithItsRule(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	f.Cleanup(t, "DELETE FROM wakeup_callback WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	cb := WakeupCallbackService{Tasks: s.Tasks}
	create := func() (string, string) {
		token, hash, _ := wakeupcallback.NewToken()
		in := WakeupInput{AgentID: agent, Kind: "event", Instruction: "x", Condition: condition(t, map[string]any{"type": "callback"}), ExpiresInSeconds: 3600}
		in.SetCallbackHash(hash)
		return token, util.UUIDToString(wakeCreate(t, f, s, issue, in).ID)
	}
	expired, expiredID := create()
	f.Exec(t, "UPDATE issue_wakeup SET expires_at=now()-interval '1 second' WHERE id=$1", expiredID)
	if _, err := cb.Deliver(context.Background(), expired, wakeupcallback.Outcome{Status: "reported"}); !errors.Is(err, ErrWakeupCallbackEnded) {
		t.Fatalf("expired: err = %v", err)
	}
	if n := f.Count(t, "SELECT count(*) FROM wakeup_callback WHERE wakeup_id=$1 AND used_at IS NOT NULL", expiredID); n != 0 {
		t.Fatal("a refused callback must record nothing")
	}
	off, offID := create()
	if _, err := s.Disable(context.Background(), issue, parseTestUUID(t, offID), parseTestUUID(t, f.UserID)); err != nil {
		t.Fatal(err)
	}
	if _, err := cb.Deliver(context.Background(), off, wakeupcallback.Outcome{Status: "reported"}); !errors.Is(err, ErrWakeupCallbackEnded) {
		t.Fatalf("disabled: err = %v", err)
	}
}

func TestWakeupCallbackConditionValidation(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	f.Cleanup(t, "DELETE FROM wakeup_callback WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	_, hash, _ := wakeupcallback.NewToken()
	for name, in := range map[string]WakeupInput{
		"no deadline":     {Condition: condition(t, map[string]any{"type": "callback"})},
		"client id":       {Condition: condition(t, map[string]any{"type": "callback", "callback_id": util.UUIDToString(parseTestUUID(t, agent))}), ExpiresInSeconds: 600},
		"long label":      {Condition: condition(t, map[string]any{"type": "callback", "label": strings.Repeat("x", 201)}), ExpiresInSeconds: 600},
		"continuous mode": {Condition: condition(t, map[string]any{"type": "callback"}), ExpiresInSeconds: 600, Mode: "continuous"},
	} {
		in.AgentID, in.Kind, in.Instruction = agent, "event", "x"
		in.SetCallbackHash(hash)
		if _, err := s.Create(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, in); !errors.Is(err, ErrWakeupInput) {
			t.Errorf("%s: err = %v, want an input error", name, err)
		}
	}
	in := WakeupInput{AgentID: agent, Kind: "event", Instruction: "x", Condition: condition(t, map[string]any{"type": "callback"}), ExpiresInSeconds: 600}
	in.SetCallbackHash(hash)
	w := wakeCreate(t, f, s, issue, in)
	edit := in
	edit.Instruction = "y"
	if _, err := s.Save(context.Background(), issue, parseTestUUID(t, f.UserID), pgtype.UUID{}, w.ID, edit); !errors.Is(err, ErrWakeupInput) {
		t.Errorf("editing a callback rule: err = %v", err)
	}
}

// A chat wakeup with a callback condition fires once when the callback
// arrives, and its turn carries the outcome; a replay is refused.
func TestWakeupCallbackWakesChatOnce(t *testing.T) {
	f := newChatWakeupFixture(t)
	f.fx.Exec(t, "DELETE FROM wakeup_callback WHERE workspace_id=$1", f.fx.WorkspaceID)
	t.Cleanup(func() { f.fx.Exec(t, "DELETE FROM wakeup_callback WHERE workspace_id=$1", f.fx.WorkspaceID) })
	token, hash, _ := wakeupcallback.NewToken()
	cond, _ := json.Marshal(map[string]any{"type": "callback", "label": "pnpm build"})
	in := ChatWakeupInput{Condition: cond, ExpiresInSeconds: 3600}
	in.SetCallbackHash(hash)
	w := f.create(t, in)
	var stored ChatWakeupCondition
	if err := json.Unmarshal(w.Condition, &stored); err != nil || stored.CallbackID == "" {
		t.Fatalf("stored condition = %s", w.Condition)
	}
	if got := f.process(t, w.ID); got.Status != "active" || got.LastTaskID.Valid {
		t.Fatalf("fired before the callback: %+v", got)
	}
	// Real delivery uses the service's own clock, not the fixture's.
	cb := WakeupCallbackService{Tasks: f.svc.Tasks}
	if _, err := cb.Deliver(context.Background(), token, callbackOutcome(t, `{"status":"signaled","signal":"SIGKILL","summary":"killed by signal SIGKILL"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := f.q.GetChatWakeup(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "fired" || got.EndReason.String != ChatWakeupReasonCondition {
		t.Fatalf("after the callback: %+v", got)
	}
	_, input := f.turn(t, got)
	if !strings.Contains(input.Content, "a callback reports that pnpm build ended") || !strings.Contains(input.Content, `"signal":"SIGKILL"`) {
		t.Fatalf("turn input:\n%s", input.Content)
	}
	if _, err := cb.Deliver(context.Background(), token, wakeupcallback.Outcome{Status: "reported"}); !errors.Is(err, ErrWakeupCallbackUsed) {
		t.Fatalf("replay: err = %v", err)
	}
	if _, err := f.svc.Update(context.Background(), f.source, w.ID, ChatWakeupInput{Title: "x", Instruction: "y", Condition: cond}); err == nil {
		t.Fatal("a callback wakeup must not be edited")
	}
}

// A delivered callback stays on its row, and a chat wakeup that fires keeps
// its old condition state, so a failed enqueue does not lose the outcome: the
// next pass starts the turn, once.
func TestWakeupCallbackChatSurvivesAFailedEnqueue(t *testing.T) {
	ctx := context.Background()
	f := newChatWakeupFixture(t)
	f.fx.Exec(t, "DELETE FROM wakeup_callback WHERE workspace_id=$1", f.fx.WorkspaceID)
	t.Cleanup(func() { f.fx.Exec(t, "DELETE FROM wakeup_callback WHERE workspace_id=$1", f.fx.WorkspaceID) })
	_, hash, _ := wakeupcallback.NewToken()
	cond, _ := json.Marshal(map[string]any{"type": "callback", "label": "deploy"})
	in := ChatWakeupInput{Condition: cond, ExpiresInSeconds: 3600}
	in.SetCallbackHash(hash)
	w := f.create(t, in)
	// The outcome is recorded; the immediate dispatch is left to the tick.
	f.fx.Exec(t, `UPDATE wakeup_callback SET used_at=now(), outcome='{"status":"exited","exit_code":0}' WHERE wakeup_id=$1`, w.ID)
	due := func() {
		f.fx.Exec(t, "UPDATE chat_wakeup SET next_eval_at=now()-interval '1 second' WHERE id=$1", w.ID)
		f.at(time.Now())
	}
	due()
	starter := f.svc.Tasks.TxStarter
	f.svc.Tasks.TxStarter = &failNthBeginTxStarter{inner: starter, failOn: 2}
	_, err := f.svc.process(ctx, w.ID)
	f.svc.Tasks.TxStarter = starter
	if err == nil || !strings.Contains(err.Error(), "injected begin failure #2") {
		t.Fatalf("enqueue failure = %v", err)
	}
	if got, err := f.q.GetChatWakeup(ctx, w.ID); err != nil || got.LastTaskID.Valid || got.Status != "active" {
		t.Fatalf("after the failed enqueue: %+v (%v)", got, err)
	}
	due()
	got := f.process(t, w.ID)
	if !got.LastTaskID.Valid || got.Status != "fired" {
		t.Fatalf("after the retry: %+v", got)
	}
	if _, input := f.turn(t, got); !strings.Contains(input.Content, `"exit_code":0`) {
		t.Fatalf("turn input:\n%s", input.Content)
	}
	var n int
	if err := sharedTestPool(t).QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND id<>$2", f.session, f.source.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("callback queued %d turns, want 1", n)
	}
}
