package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type chatWakeupFixture struct {
	fx      *testutil.Fixture
	q       *db.Queries
	svc     *ChatWakeupService
	clock   time.Time
	session string
	source  db.AgentTaskQueue
	events  []protocol.ChatWakeupChangedPayload
}

// newChatWakeupFixture builds a chat whose running turn asked the agent to
// report back, so the turn can create wakeups the way the CLI does.
func newChatWakeupFixture(t *testing.T) *chatWakeupFixture {
	t.Helper()
	pool := sharedTestPool(t)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())
	owner := fx.User(t, "Wakeup owner", "chat-wakeup-"+suffix+"@example.test")
	workspace := fx.Workspace(t, "Chat wakeups", "chat-wakeup-"+suffix, testutil.Cols{"issue_prefix": "WK"})
	fx.UserID, fx.WorkspaceID = owner, workspace
	fx.Member(t, workspace, owner, "owner")
	runtime := fx.Runtime(t, "Wakeup runtime")
	agent := fx.Agent(t, "Wakeup agent", runtime)
	session := fx.ChatSession(t, agent)
	sourceID := fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": session, "status": "running"})
	fx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1", sourceID)
	fx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": session, "role": "user", "content": "Tell me when the release ships", "task_id": sourceID,
	})
	t.Cleanup(func() {
		ctx := context.Background()
		pool.Exec(ctx, "DELETE FROM chat_message WHERE chat_session_id = $1", session)
		pool.Exec(ctx, testutil.DeleteTasksWhere("chat_session_id = $1"), session)
		pool.Exec(ctx, "DELETE FROM chat_wakeup WHERE chat_session_id = $1", session)
	})

	q := db.New(pool)
	source, err := q.GetAgentTask(context.Background(), util.MustParseUUID(sourceID))
	if err != nil {
		t.Fatal(err)
	}
	f := &chatWakeupFixture{fx: fx, q: q, session: session, source: source, clock: time.Now()}
	bus := events.New()
	bus.Subscribe(protocol.EventChatWakeupChanged, func(e events.Event) {
		if e.ChatSessionOwnerID != owner {
			t.Errorf("wakeup event left the owner's scope: %+v", e)
		}
		f.events = append(f.events, e.Payload.(protocol.ChatWakeupChangedPayload))
	})
	f.svc = &ChatWakeupService{
		Tasks: &TaskService{Queries: q, TxStarter: pool, Bus: bus},
		now:   func() time.Time { return f.clock },
	}
	onOneConnection(t, f.svc.Tasks, pool)
	return f
}

func (f *chatWakeupFixture) at(t time.Time) { f.clock = t }

func (f *chatWakeupFixture) create(t *testing.T, in ChatWakeupInput) db.ChatWakeup {
	t.Helper()
	if in.Title == "" {
		in.Title = "Release shipped"
	}
	if in.Instruction == "" {
		in.Instruction = "Tell the user what shipped"
	}
	w, err := f.svc.Create(context.Background(), f.source, in)
	if err != nil {
		t.Fatalf("create wakeup: %v", err)
	}
	return w
}

func (f *chatWakeupFixture) process(t *testing.T, id pgtype.UUID) db.ChatWakeup {
	t.Helper()
	ctx := context.Background()
	if _, err := f.svc.process(ctx, id); err != nil {
		t.Fatalf("process wakeup: %v", err)
	}
	w, err := f.q.GetChatWakeup(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// turn returns the task a wakeup started and its single hidden input row.
func (f *chatWakeupFixture) turn(t *testing.T, w db.ChatWakeup) (db.AgentTaskQueue, db.ChatMessage) {
	t.Helper()
	ctx := context.Background()
	if !w.LastTaskID.Valid {
		t.Fatalf("wakeup started no turn: %+v", w)
	}
	task, err := f.q.GetAgentTask(ctx, w.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.ChatSessionID != w.ChatSessionID || task.Status != "queued" {
		t.Fatalf("wakeup turn = %+v, want a queued task in the same conversation", task)
	}
	rows, err := f.q.ListChatInputMessages(ctx, chatInputOwnerID(task))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].MessageKind != protocol.ChatMessageKindWakeup || rows[0].WakeupID != w.ID {
		t.Fatalf("wakeup turn input = %+v", rows)
	}
	msg, err := f.q.GetChatMessage(ctx, rows[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return task, msg
}

func (f *chatWakeupFixture) dueNow(t *testing.T, id pgtype.UUID) {
	t.Helper()
	f.fx.Exec(t, "UPDATE chat_wakeup SET next_eval_at = $2 WHERE id = $1", id, f.clock.Truncate(time.Microsecond))
}

func TestChatWakeupReminderStartsTurnInConversation(t *testing.T) {
	f := newChatWakeupFixture(t)
	start := time.Now().Add(-time.Hour)
	f.at(start)
	w := f.create(t, ChatWakeupInput{AfterSeconds: 600})
	if w.Kind != "at" || !w.ExpiresAt.Time.Equal(w.FireAt.Time) || !w.SourceMessageID.Valid || w.SourceTaskID != f.source.ID {
		t.Fatalf("created reminder = %+v", w)
	}

	f.at(start.Add(5 * time.Minute))
	if got := f.process(t, w.ID); got.Status != "active" || got.LastTaskID.Valid {
		t.Fatalf("reminder fired early: %+v", got)
	}

	f.at(time.Now())
	if err := f.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := f.q.GetChatWakeup(context.Background(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "fired" || got.EndReason.String != ChatWakeupReasonTime {
		t.Fatalf("reminder after its time = %+v", got)
	}
	task, input := f.turn(t, got)
	if input.ChannelIngested {
		t.Fatal("a web-only chat must not mark the wakeup turn for channel delivery")
	}
	for _, want := range []string{"[WAKEUP]", "> Tell me when the release ships", "Tell the user what shipped", "Ask before anything irreversible"} {
		if !strings.Contains(input.Content, want) {
			t.Fatalf("turn input lacks %q:\n%s", want, input.Content)
		}
	}
	pending, err := f.q.ListPendingChatTasksForSession(context.Background(), task.ChatSessionID)
	if err != nil {
		t.Fatal(err)
	}
	queued := pending[len(pending)-1]
	if queued.ID != task.ID || queued.MessageKind != protocol.ChatMessageKindWakeup || queued.WakeupID != w.ID {
		t.Fatalf("pending queue = %+v, want the wakeup turn tagged as one", pending)
	}
	last := f.events[len(f.events)-1]
	if last.Status != "fired" || last.TaskID != util.UUIDToString(task.ID) {
		t.Fatalf("last wakeup event = %+v", last)
	}
}

type singleChatWakeupDB struct {
	db.DBTX
	id  pgtype.UUID
	hit *bool
}

func (q singleChatWakeupDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	// Restrict the due scan before LIMIT so the injected failure can only
	// affect this fixture, even when other packages have due wakeups.
	if strings.Contains(sql, "-- name: ListDueChatWakeups :many") {
		*q.hit = true
		sql = "WITH chat_wakeup AS (SELECT * FROM chat_wakeup WHERE id = $2)\n" + sql
		args = append(args, q.id)
	}
	return q.DBTX.Query(ctx, sql, args...)
}

func TestChatWakeupTickBackoff(t *testing.T) {
	for _, tc := range []struct {
		name         string
		failOn       int
		rescheduleIn time.Duration
	}{
		{"decision failed", 1, 0},
		{"dispatch failed", 2, 0},
		{"rescheduled beyond retry", 2, 2 * time.Hour},
		{"rescheduled before retry", 2, 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChatWakeupFixture(t)
			ctx := t.Context()
			now := f.clock.Truncate(time.Second)
			f.at(now.Add(-time.Hour))
			w := f.create(t, ChatWakeupInput{AfterSeconds: 600})
			f.at(now)

			// The edit commits after the decision, before the enqueue transaction.
			starter := &afterCommitTxStarter{pool: f.fx.Pool}
			at := now.Add(tc.rescheduleIn)
			if tc.rescheduleIn != 0 {
				starter.afterCommit = func() {
					if _, err := f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{At: &at}); err != nil {
						t.Fatal(err)
					}
				}
			}
			fault := &failNthBeginTxStarter{inner: starter, failOn: tc.failOn}
			var scoped bool
			tick := ChatWakeupService{
				Tasks: &TaskService{Queries: db.New(singleChatWakeupDB{f.fx.Pool, w.ID, &scoped}), TxStarter: fault},
				now:   f.svc.now,
			}
			if err := tick.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			if !scoped {
				t.Fatal("due scan was not scoped to this wakeup; was ListDueChatWakeups renamed?")
			}
			if fault.count != tc.failOn {
				t.Fatalf("started %d transactions, want %d", fault.count, tc.failOn)
			}
			got, err := f.q.GetChatWakeup(ctx, w.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.rescheduleIn != 0 {
				if !got.FireAt.Time.Equal(at) || !got.NextEvalAt.Time.Equal(at) || got.LastError.Valid {
					t.Fatalf("want reminder at %v, got fire = %v, next = %v, error = %v", at, got.FireAt, got.NextEvalAt, got.LastError)
				}
			} else if !got.NextEvalAt.Time.Equal(now.Add(chatWakeupBusyRetry)) || !got.LastError.Valid {
				t.Fatalf("missing backoff: next = %v, error = %v", got.NextEvalAt, got.LastError)
			}
		})
	}
}

func TestChatWakeupConditionFiresOnceItHolds(t *testing.T) {
	f := newChatWakeupFixture(t)
	// Keep the service clock behind Postgres so using database time in dueNow would skip the evaluation.
	f.at(f.clock.Add(-time.Hour))
	issue := f.fx.Issue(t, "Ship the release")
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	w := f.create(t, ChatWakeupInput{Condition: cond})
	var stored ChatWakeupCondition
	if err := json.Unmarshal(w.Condition, &stored); err != nil || stored.Identifier == "" {
		t.Fatalf("stored condition = %s (%v), want a normalized one", w.Condition, err)
	}

	if got := f.process(t, w.ID); got.Status != "active" || got.LastTaskID.Valid {
		t.Fatalf("condition fired before it held: %+v", got)
	}

	f.fx.Exec(t, "UPDATE issue SET status = 'done' WHERE id = $1", issue)
	f.dueNow(t, w.ID)
	got := f.process(t, w.ID)
	if got.Status != "fired" || got.EndReason.String != ChatWakeupReasonCondition {
		t.Fatalf("condition after it held = %+v", got)
	}
	_, input := f.turn(t, got)
	if !strings.Contains(input.Content, "Observed by the platform") || !strings.Contains(input.Content, "the condition now holds") {
		t.Fatalf("turn input lacks the observation:\n%s", input.Content)
	}

	bad, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": util.UUIDToString(w.ID), "state": "done"})
	if _, err := f.svc.Create(context.Background(), f.source, ChatWakeupInput{Title: "x", Instruction: "y", Condition: bad}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("unknown issue: err = %v, want an input error", err)
	}
}

func TestChatWakeupCheckInStaysSilent(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	f.at(time.Now().Add(-35 * time.Minute))
	w := f.create(t, ChatWakeupInput{IntervalSeconds: 1800})

	f.at(time.Now())
	first := f.process(t, w.ID)
	if first.Status != "active" || first.CheckCount != 1 || !first.NextEvalAt.Time.After(time.Now()) {
		t.Fatalf("after the first check = %+v", first)
	}
	firstTask, _ := f.turn(t, first)

	if _, err := f.svc.CheckIn(ctx, firstTask, w.ID, "Release still building"); err != nil {
		t.Fatalf("check in: %v", err)
	}
	result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Nothing new yet."})
	row, err := f.svc.Tasks.writeChatCompletionOutcome(ctx, f.q, firstTask, result)
	if err != nil || row != nil {
		t.Fatalf("silent check wrote a reply: row=%+v err=%v", row, err)
	}
	if n := f.fx.Count(t, "SELECT count(*) FROM chat_message WHERE task_id = $1", util.UUIDToString(firstTask.ID)); n != 0 {
		t.Fatalf("silent check left %d message(s) in the conversation", n)
	}

	// The next check waits for the previous one to finish, then speaks up.
	f.dueNow(t, w.ID)
	if busy := f.process(t, w.ID); busy.CheckCount != 1 {
		t.Fatalf("a check started while the previous one ran: %+v", busy)
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1", util.UUIDToString(firstTask.ID))
	f.dueNow(t, w.ID)
	second := f.process(t, w.ID)
	if second.CheckCount != 2 || second.LastTaskID == firstTask.ID || second.LastCheckNote.Valid {
		t.Fatalf("after the second check = %+v", second)
	}
	secondTask, _ := f.turn(t, second)
	if _, err := f.svc.CheckIn(ctx, firstTask, w.ID, "late"); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("check-in from an earlier turn: err = %v", err)
	}
	result, _ = json.Marshal(protocol.TaskCompletedPayload{Output: "The release shipped."})
	row, err = f.svc.Tasks.writeChatCompletionOutcome(ctx, f.q, secondTask, result)
	if err != nil || row == nil || row.Content != "The release shipped." {
		t.Fatalf("reporting check: row=%+v err=%v", row, err)
	}
	if _, err := f.svc.Finish(ctx, secondTask, w.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.q.GetChatWakeup(ctx, w.ID); got.Status != "fired" || got.EndReason.String != "finished" {
		t.Fatalf("finished check = %+v", got)
	}
}

func (f *chatWakeupFixture) startCheck(t *testing.T) (db.ChatWakeup, db.AgentTaskQueue) {
	t.Helper()
	w := f.create(t, ChatWakeupInput{IntervalSeconds: 600, ExpiresInSeconds: 3600})
	f.at(f.clock.Add(11 * time.Minute))
	w = f.process(t, w.ID)
	task, _ := f.turn(t, w)
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'running' WHERE id = $1", task.ID)
	return w, task
}

func TestChatWakeupAutoRetryCheckInStaysSilent(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	w, root := f.startCheck(t)
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1", root.ID)
	child, err := f.q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: root.ID})
	if err != nil {
		t.Fatal(err)
	}

	checked, err := f.svc.CheckIn(ctx, child, w.ID, "Release still building")
	if err != nil || checked.LastTaskID != root.ID || checked.LastCheckinTaskID != child.ID {
		t.Fatalf("automatic retry check-in = %+v, err = %v", checked, err)
	}
	result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Nothing new yet."})
	row, err := f.svc.Tasks.writeChatCompletionOutcome(ctx, f.q, child, result)
	if err != nil || row != nil {
		t.Fatalf("silent retry wrote a reply: row=%+v err=%v", row, err)
	}
	if n := f.fx.Count(t, "SELECT count(*) FROM chat_message WHERE task_id IN ($1, $2)", root.ID, child.ID); n != 0 {
		t.Fatalf("silent retry left %d message(s) in the conversation", n)
	}
}

func (f *chatWakeupFixture) assertLateCheckInKeepsReport(t *testing.T, w db.ChatWakeup, task db.AgentTaskQueue) {
	t.Helper()
	ctx := t.Context()
	before := len(f.events)
	_, err := f.svc.CheckIn(ctx, task, w.ID, "late check-in")
	if !errors.Is(err, ErrChatWakeupInput) {
		t.Errorf("late check-in: err = %v, want ErrChatWakeupInput", err)
	} else if w.Status == "expired" && !strings.Contains(err.Error(), "deadline") {
		t.Errorf("missing deadline guidance: %v", err)
	}
	if len(f.events) != before {
		t.Error("rejected check-in published a wakeup change")
	}
	got, err := f.q.GetChatWakeup(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != w.Status || got.LastTaskID != w.LastTaskID || got.LastCheckNote != w.LastCheckNote ||
		got.LastCheckedAt != w.LastCheckedAt || got.LastCheckinTaskID != w.LastCheckinTaskID {
		t.Errorf("late check-in changed the wakeup: %+v", got)
	}

	const report = "The release shipped."
	result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: report})
	row, err := f.svc.Tasks.writeChatCompletionOutcome(ctx, f.q, task, result)
	if err != nil || row == nil || row.Content != report {
		t.Fatalf("final report: row=%+v err=%v", row, err)
	}
	if n := f.fx.Count(t, "SELECT count(*) FROM chat_message WHERE task_id = $1 AND role = 'assistant' AND content = $2", task.ID, report); n != 1 {
		t.Fatalf("saved %d copies of the final report, want one", n)
	}
}

func TestChatWakeupEndedCheckRejectsCheckIn(t *testing.T) {
	for _, tc := range []struct{ status, reason string }{
		{"fired", "finished"},
		{"cancelled", "cancelled_by_user"},
		{"failed", "dispatch_failed"},
		{"expired", "expired"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := newChatWakeupFixture(t)
			w, task := f.startCheck(t)
			ended, err := f.svc.end(t.Context(), w.ChatSessionID, w.ID, tc.status, tc.reason)
			if err != nil {
				t.Fatal(err)
			}
			f.assertLateCheckInKeepsReport(t, ended, task)
		})
	}
}

type chatWakeupCheckInProbe struct {
	db.DBTX
	beforeWrite func()
}

func (p chatWakeupCheckInProbe) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "-- name: CheckInChatWakeup ") {
		p.beforeWrite()
	}
	return p.DBTX.QueryRow(ctx, sql, args...)
}

func TestChatWakeupCheckInLosesRaceToNextCheck(t *testing.T) {
	f := newChatWakeupFixture(t)
	w, first := f.startCheck(t)

	// Advance the wakeup after the service has authorized the first task.
	var next db.ChatWakeup
	f.svc.Tasks.Queries = db.New(chatWakeupCheckInProbe{DBTX: f.fx.Pool, beforeWrite: func() {
		f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1", first.ID)
		f.at(f.clock.Add(11 * time.Minute))
		next = f.process(t, w.ID)
	}})
	_, err := f.svc.CheckIn(t.Context(), first, w.ID, "late check-in")
	if !next.LastTaskID.Valid || next.LastTaskID == first.ID || next.Status != "active" {
		t.Fatalf("wakeup did not advance: %+v", next)
	}
	if !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("check-in after the next check started: err = %v", err)
	}
}

func TestChatWakeupDeadlineWakesOnce(t *testing.T) {
	f := newChatWakeupFixture(t)
	issue := f.fx.Issue(t, "Never finishes")
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	f.at(time.Now().Add(-25 * time.Hour))
	w := f.create(t, ChatWakeupInput{Condition: cond})

	f.at(time.Now())
	f.dueNow(t, w.ID)
	got := f.process(t, w.ID)
	if got.Status != "expired" || got.EndReason.String != "expired" {
		t.Fatalf("past its deadline = %+v", got)
	}
	_, input := f.turn(t, got)
	if !strings.Contains(input.Content, "deadline") || !strings.Contains(input.Content, "ask whether to keep waiting") {
		t.Fatalf("deadline turn input:\n%s", input.Content)
	}
	f.dueNow(t, w.ID)
	if again := f.process(t, w.ID); again.LastTaskID != got.LastTaskID {
		t.Fatalf("an expired wakeup started another turn: %+v", again)
	}
}

func TestChatWakeupLimitsCancelAndArchive(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	var reminders []db.ChatWakeup
	for i := 0; i < ChatWakeupMaxPerSession; i++ {
		reminders = append(reminders, f.create(t, ChatWakeupInput{AfterSeconds: int64(3600 + i)}))
	}
	if _, err := f.svc.Create(ctx, f.source, ChatWakeupInput{Title: "one more", Instruction: "x", AfterSeconds: 60}); !errors.Is(err, ErrChatWakeupLimit) {
		t.Fatalf("11th wakeup: err = %v, want the limit", err)
	}

	other := util.MustParseUUID(f.fx.ChatSession(t, util.UUIDToString(f.source.AgentID)))
	if _, err := f.svc.Cancel(ctx, other, reminders[0].ID, "user"); !errors.Is(err, ErrChatWakeupNotFound) {
		t.Fatalf("cancel from another conversation: err = %v", err)
	}
	cancelled, err := f.svc.Cancel(ctx, f.source.ChatSessionID, reminders[0].ID, "user")
	if err != nil || cancelled.Status != "cancelled" || cancelled.EndReason.String != "cancelled_by_user" {
		t.Fatalf("cancel = %+v, %v", cancelled, err)
	}
	if _, err := f.svc.Update(ctx, f.source, reminders[0].ID, ChatWakeupInput{Title: "x", Instruction: "y", AfterSeconds: 60}); !errors.Is(err, ErrChatWakeupEnded) {
		t.Fatalf("update after cancel: err = %v", err)
	}
	cond, _ := json.Marshal(map[string]any{"type": "run", "task_id": util.UUIDToString(f.source.ID)})
	if _, err := f.svc.Update(ctx, f.source, reminders[1].ID, ChatWakeupInput{Title: "x", Instruction: "y", Condition: cond}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("changing a reminder into a condition: err = %v", err)
	}

	// A reminder due after the conversation was archived ends instead of running.
	f.fx.Exec(t, "UPDATE chat_session SET status = 'archived' WHERE id = $1", f.session)
	f.at(reminders[1].FireAt.Time.Add(time.Microsecond))
	if got := f.process(t, reminders[1].ID); got.Status != "cancelled" || got.EndReason.String != "session_archived" || got.LastTaskID.Valid {
		t.Fatalf("reminder in an archived conversation = %+v", got)
	}
	f.svc.EndForArchivedSession(ctx, f.source.ChatSessionID)
	if n := f.fx.Count(t, "SELECT count(*) FROM chat_wakeup WHERE chat_session_id = $1 AND status = 'active'", f.session); n != 0 {
		t.Fatalf("%d wakeup(s) still active after archive", n)
	}
}

// Undo is for a person's own cancel, moments ago. Nothing else comes back.
func TestChatWakeupRestoreOnlyUndoesARecentCancel(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	session := f.source.ChatSessionID
	cancel := func(by string) db.ChatWakeup {
		t.Helper()
		w := f.create(t, ChatWakeupInput{AfterSeconds: 3600})
		if _, err := f.svc.Cancel(ctx, session, w.ID, by); err != nil {
			t.Fatal(err)
		}
		return w
	}

	w := cancel("user")
	other := util.MustParseUUID(f.fx.ChatSession(t, util.UUIDToString(f.source.AgentID)))
	if _, err := f.svc.Restore(ctx, other, w.ID); !errors.Is(err, ErrChatWakeupNotFound) {
		t.Fatalf("restore from another conversation: err = %v", err)
	}
	got, err := f.svc.Restore(ctx, session, w.ID)
	if err != nil || got.Status != "active" || got.EndReason.Valid || got.EndedAt.Valid || !got.NextEvalAt.Time.Equal(w.NextEvalAt.Time) {
		t.Fatalf("restore = %+v, %v", got, err)
	}

	byAgent := cancel("agent")
	old := cancel("user")
	f.fx.Exec(t, "UPDATE chat_wakeup SET ended_at = now() - interval '11 minutes' WHERE id = $1", old.ID)
	for name, id := range map[string]pgtype.UUID{"agent cancel": byAgent.ID, "old cancel": old.ID} {
		if _, err := f.svc.Restore(ctx, session, id); !errors.Is(err, ErrChatWakeupEnded) {
			t.Fatalf("restore %s: err = %v, want ended", name, err)
		}
	}

	// The slot a cancel freed can be taken before the undo.
	last := cancel("user")
	for i := 1; i < ChatWakeupMaxPerSession; i++ {
		f.create(t, ChatWakeupInput{AfterSeconds: int64(3600 + i)})
	}
	if _, err := f.svc.Restore(ctx, session, last.ID); !errors.Is(err, ErrChatWakeupLimit) {
		t.Fatalf("restore over the limit: err = %v", err)
	}

	f.fx.Exec(t, "UPDATE chat_session SET status = 'archived' WHERE id = $1", f.session)
	if _, err := f.svc.Restore(ctx, session, last.ID); !errors.Is(err, ErrChatWakeupEnded) {
		t.Fatalf("restore in an archived conversation: err = %v", err)
	}
}

// TaskCreatedActiveChatWakeup tells the IM patcher that a turn's reply is
// only an acknowledgement, so it holds the @-mention for the report (#11447).
func TestTaskCreatedActiveChatWakeupFollowsTheCreatingTurn(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	pending := func(taskID pgtype.UUID) bool {
		t.Helper()
		got, err := f.q.TaskCreatedActiveChatWakeup(ctx, db.TaskCreatedActiveChatWakeupParams{
			ChatSessionID: f.source.ChatSessionID, SourceTaskID: taskID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if pending(f.source.ID) {
		t.Fatal("a turn that created no wakeup reports one")
	}
	w := f.create(t, ChatWakeupInput{AfterSeconds: 3600})
	if !pending(f.source.ID) {
		t.Fatal("the turn that created an active wakeup does not report it")
	}
	other := util.MustParseUUID(f.fx.Task(t, util.UUIDToString(f.source.AgentID), testutil.Cols{
		"runtime_id": util.UUIDToString(f.source.RuntimeID), "chat_session_id": f.session, "status": "running",
	}))
	if pending(other) {
		t.Fatal("another turn in the conversation reports this turn's wakeup")
	}
	if _, err := f.svc.Cancel(ctx, f.source.ChatSessionID, w.ID, "user"); err != nil {
		t.Fatal(err)
	}
	if pending(f.source.ID) {
		t.Fatal("a cancelled wakeup still holds the mention")
	}
}

func TestChatWakeupAnswersTheSenderNotTheSessionOwner(t *testing.T) {
	f := newChatWakeupFixture(t)
	sender := f.fx.User(t, "Group sender", fmt.Sprintf("sender-%d@example.test", time.Now().UnixNano()))
	f.fx.Member(t, f.fx.WorkspaceID, sender, "member")
	f.fx.Exec(t, "UPDATE agent_task_queue SET initiator_user_id = $1, originator_user_id = $1, accountable_user_id = $1 WHERE id = $2", sender, util.UUIDToString(f.source.ID))
	f.source.InitiatorUserID = util.MustParseUUID(sender)
	f.source.OriginatorUserID = f.source.InitiatorUserID
	f.fx.Exec(t, "UPDATE agent SET owner_id = $1 WHERE id = $2", sender, util.UUIDToString(f.source.AgentID))

	w := f.create(t, ChatWakeupInput{AfterSeconds: 60})
	if w.RequesterID != f.source.InitiatorUserID {
		t.Fatalf("requester = %s, want the sender %s", util.UUIDToString(w.RequesterID), sender)
	}
	f.at(f.clock.Add(2 * time.Minute))
	task, _ := f.turn(t, f.process(t, w.ID))
	if task.InitiatorUserID != w.RequesterID {
		t.Fatalf("wakeup turn initiator = %s, want the sender", util.UUIDToString(task.InitiatorUserID))
	}
}

func TestChatWakeupEndsWhenTheRequesterMayNoLongerRunTheAgent(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	member := f.fx.User(t, "Member", fmt.Sprintf("member-%d@example.test", time.Now().UnixNano()))
	f.fx.Member(t, f.fx.WorkspaceID, member, "member")
	f.fx.Exec(t, "UPDATE agent_task_queue SET initiator_user_id = $1 WHERE id = $2", member, util.UUIDToString(f.source.ID))
	f.source.InitiatorUserID = util.MustParseUUID(member)
	f.fx.Exec(t, "UPDATE agent SET owner_id = $1 WHERE id = $2", member, util.UUIDToString(f.source.AgentID))
	w := f.create(t, ChatWakeupInput{AfterSeconds: 60})

	f.fx.Exec(t, "UPDATE agent SET owner_id = $1, permission_mode = 'private' WHERE id = $2", f.fx.UserID, util.UUIDToString(f.source.AgentID))
	if allowed, err := f.svc.Tasks.MemberMayInvokeAgent(ctx, f.source.AgentID, w.RequesterID); err != nil || allowed {
		t.Fatalf("fixture: member still may run the agent (allowed=%v, err=%v)", allowed, err)
	}
	f.at(f.clock.Add(2 * time.Minute))
	got := f.process(t, w.ID)
	if got.LastTaskID.Valid || got.Status != "failed" || got.EndReason.String != "permission_revoked" {
		t.Fatalf("wakeup after the requester lost access = %+v", got)
	}
}

func TestChatWakeupHonorsPrivateProjects(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	member := f.fx.User(t, "Member", fmt.Sprintf("member-%d@example.test", time.Now().UnixNano()))
	f.fx.Member(t, f.fx.WorkspaceID, member, "member")
	f.fx.Exec(t, "UPDATE agent_task_queue SET initiator_user_id = $1 WHERE id = $2", member, util.UUIDToString(f.source.ID))
	f.source.InitiatorUserID = util.MustParseUUID(member)
	f.fx.Exec(t, "UPDATE agent SET owner_id = $1 WHERE id = $2", member, util.UUIDToString(f.source.AgentID))

	secret := f.fx.Project(t, "Secret", testutil.Cols{"visibility": "private"})
	hidden := f.fx.Issue(t, "Secret issue", testutil.Cols{"project_id": secret})
	if access, err := projectaccess.ForPrincipals(ctx, f.q, util.MustParseUUID(f.fx.WorkspaceID), util.MustParseUUID(member)); err != nil || access.CanSeeProject(util.MustParseUUID(secret)) {
		t.Fatalf("fixture: member can see the private project (err=%v)", err)
	}
	cond, _ := json.Marshal(map[string]any{"type": "issue_reply", "issue_id": hidden})
	if _, err := f.svc.Create(ctx, f.source, ChatWakeupInput{Title: "Watch", Instruction: "Report the reply", Condition: cond}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("watching a hidden issue: err = %v, want an input error", err)
	}

	// Visible when created, private by the time it fires.
	project := f.fx.Project(t, "Open for now")
	issue := f.fx.Issue(t, "Watch then hide", testutil.Cols{"project_id": project})
	cond, _ = json.Marshal(map[string]any{"type": "issue_reply", "issue_id": issue})
	w := f.create(t, ChatWakeupInput{Condition: cond})
	f.fx.Exec(t, "UPDATE project SET visibility = 'private' WHERE id = $1", project)
	f.fx.Insert(t, "comment", testutil.Cols{"workspace_id": f.fx.WorkspaceID, "issue_id": issue, "author_id": f.fx.UserID, "author_type": "member", "content": "posted after it went private"})
	f.dueNow(t, w.ID)
	got := f.process(t, w.ID)
	if got.LastTaskID.Valid || got.Status != "failed" || got.EndReason.String != "access_lost" {
		t.Fatalf("wakeup watching a now-private issue = %+v", got)
	}
}

func TestChatWakeupReplyGoesWhereTheRequestCameFrom(t *testing.T) {
	ctx := context.Background()

	t.Run("web request stays in Multica", func(t *testing.T) {
		f := newChatWakeupFixture(t)
		seedChannelTaskBinding(t, f.fx.Pool, f.session)
		w := f.create(t, ChatWakeupInput{AfterSeconds: 60})
		f.at(f.clock.Add(2 * time.Minute))
		task, input := f.turn(t, f.process(t, w.ID))
		if input.ChannelIngested {
			t.Fatal("a wakeup asked for on Web was routed to the IM channel")
		}
		if _, err := f.q.GetChannelTaskDelivery(ctx, task.ID); err == nil {
			t.Fatal("a wakeup asked for on Web got an IM delivery snapshot")
		}
	})

	t.Run("IM request answers in its thread after /new", func(t *testing.T) {
		f := newChatWakeupFixture(t)
		seedChannelTaskBinding(t, f.fx.Pool, f.session)
		f.fx.Exec(t, `
			INSERT INTO channel_task_delivery (task_id, binding_id, installation_id, channel_type, channel_chat_id, chat_type, channel_message_id, channel_thread_id, route_revision)
			SELECT $1, id, installation_id, channel_type, channel_chat_id, chat_type, 'msg-asked', 'thread-asked', route_revision
			FROM channel_chat_session_binding WHERE chat_session_id = $2`, util.UUIDToString(f.source.ID), f.session)
		w := f.create(t, ChatWakeupInput{AfterSeconds: 60})
		f.fx.Exec(t, "UPDATE channel_chat_session_binding SET retired_at = now() WHERE chat_session_id = $1", f.session)

		f.at(f.clock.Add(2 * time.Minute))
		task, input := f.turn(t, f.process(t, w.ID))
		if !input.ChannelIngested {
			t.Fatal("a wakeup asked for in IM was not delivered back to IM")
		}
		delivery, err := f.q.GetChannelTaskDelivery(ctx, task.ID)
		if err != nil {
			t.Fatalf("wakeup turn delivery: %v", err)
		}
		if delivery.ChannelMessageID.String != "msg-asked" || delivery.ChannelThreadID.String != "thread-asked" {
			t.Fatalf("wakeup turn delivery = %+v, want the asking message's thread", delivery)
		}
	})
}

func TestChatWakeupFirstCheckIsNoLaterThanTheDeadline(t *testing.T) {
	now := time.Now()
	p, err := (ChatWakeupInput{IntervalSeconds: 7200, ExpiresInSeconds: 3600}).plan(now)
	if err != nil {
		t.Fatal(err)
	}
	if !p.nextEval.Equal(p.expiresAt) {
		t.Fatalf("first check %s, deadline %s: want the check at the deadline", p.nextEval, p.expiresAt)
	}
}

func TestChatWakeupRetriesAFailedReport(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	w := f.create(t, ChatWakeupInput{AfterSeconds: 60})
	f.at(f.clock.Add(2 * time.Minute))
	fired := f.process(t, w.ID)
	first, _ := f.turn(t, fired)

	if _, err := f.svc.Retry(ctx, f.source.ChatSessionID, w.ID); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("retry while the report is queued: err = %v", err)
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1", util.UUIDToString(first.ID))
	listed, err := f.q.ListChatWakeupsForSession(ctx, f.source.ChatSessionID)
	if err != nil || len(listed) != 1 || listed[0].LastTaskStatus != "failed" {
		t.Fatalf("listed wakeups = %+v (%v), want the failed report visible", listed, err)
	}

	retried, err := f.svc.Retry(ctx, f.source.ChatSessionID, w.ID)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if retried.Status != "fired" || retried.LastTaskID == first.ID {
		t.Fatalf("retried wakeup = %+v", retried)
	}
	second, input := f.turn(t, retried)
	if !strings.Contains(input.Content, "Tell the user what shipped") || second.InitiatorUserID != w.RequesterID {
		t.Fatalf("retried turn = %+v\n%s", second, input.Content)
	}

	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1", util.UUIDToString(second.ID))
	if _, err := f.svc.Retry(ctx, f.source.ChatSessionID, w.ID); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("retry after a delivered report: err = %v", err)
	}
}

func TestChatWakeupOutlivingItsConversationIsDropped(t *testing.T) {
	f := newChatWakeupFixture(t)
	w := f.create(t, ChatWakeupInput{AfterSeconds: 60})
	f.fx.Exec(t, testutil.DeleteChatSessionByID, f.session)
	f.at(f.clock.Add(2 * time.Minute))
	if _, err := f.svc.process(context.Background(), w.ID); err != nil {
		t.Fatalf("process: %v", err)
	}
	if n := f.fx.Count(t, "SELECT count(*) FROM chat_wakeup WHERE id = $1", util.UUIDToString(w.ID)); n != 0 {
		t.Fatal("a wakeup whose conversation is gone was kept")
	}
}

// A wakeup turn can sit in the queue while its runtime is offline; the claim
// re-checks it, and so does the claim of an auto-retry of it.
func TestChatWakeupClaimRechecksTheRequester(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	member := f.fx.User(t, "Member", fmt.Sprintf("member-%d@example.test", time.Now().UnixNano()))
	f.fx.Member(t, f.fx.WorkspaceID, member, "member")
	f.fx.Exec(t, "UPDATE agent_task_queue SET initiator_user_id = $1 WHERE id = $2", member, util.UUIDToString(f.source.ID))
	f.source.InitiatorUserID = util.MustParseUUID(member)
	f.fx.Exec(t, "UPDATE agent SET owner_id = $1 WHERE id = $2", member, util.UUIDToString(f.source.AgentID))

	reminder := f.create(t, ChatWakeupInput{AfterSeconds: 60})
	project := f.fx.Project(t, "Open for now")
	issue := f.fx.Issue(t, "Ship it", testutil.Cols{"project_id": project})
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	watcher := f.create(t, ChatWakeupInput{Condition: cond})
	f.fx.Exec(t, "UPDATE issue SET status = 'done' WHERE id = $1", issue)

	f.at(f.clock.Add(2 * time.Minute))
	reminderTurn, _ := f.turn(t, f.process(t, reminder.ID))
	f.dueNow(t, watcher.ID)
	watcherTurn, _ := f.turn(t, f.process(t, watcher.ID))
	retryID := f.fx.Task(t, util.UUIDToString(f.source.AgentID), testutil.Cols{
		"runtime_id": util.UUIDToString(f.source.RuntimeID), "chat_session_id": f.session, "status": "queued",
		"chat_input_task_id": util.UUIDToString(reminderTurn.ID),
	})
	autoRetry, err := f.q.GetAgentTask(ctx, util.MustParseUUID(retryID))
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []db.AgentTaskQueue{reminderTurn, autoRetry, watcherTurn, f.source} {
		if err := f.svc.CheckClaim(ctx, task); err != nil {
			t.Fatalf("claim of %s while allowed: %v", util.UUIDToString(task.ID), err)
		}
	}

	f.fx.Exec(t, "UPDATE project SET visibility = 'private' WHERE id = $1", project)
	if err := f.svc.CheckClaim(ctx, watcherTurn); !errors.Is(err, ErrChatWakeupClaimForbidden) {
		t.Fatalf("claim after the watched issue went private: err = %v", err)
	}
	f.fx.Exec(t, "UPDATE agent SET owner_id = $1, permission_mode = 'private' WHERE id = $2", f.fx.UserID, util.UUIDToString(f.source.AgentID))
	for _, task := range []db.AgentTaskQueue{reminderTurn, autoRetry} {
		if err := f.svc.CheckClaim(ctx, task); !errors.Is(err, ErrChatWakeupClaimForbidden) {
			t.Fatalf("claim of %s after the requester lost the agent: err = %v", util.UUIDToString(task.ID), err)
		}
	}
}

// finish runs inside the check's turn, before its reply is written, so a turn
// that fails afterwards has not reported and can be retried.
func TestChatWakeupFinishedCheckWhoseReportFailedCanRetry(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := context.Background()
	w, task := f.startCheck(t)
	if _, err := f.svc.Finish(ctx, task, w.ID); err != nil {
		t.Fatal(err)
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1", util.UUIDToString(task.ID))

	retried, err := f.svc.Retry(ctx, f.source.ChatSessionID, w.ID)
	if err != nil {
		t.Fatalf("retry of a finished check whose report failed: %v", err)
	}
	if retried.Status != "fired" || retried.LastTaskID == task.ID {
		t.Fatalf("retried check = %+v", retried)
	}
	retry, input := f.turn(t, retried)
	if strings.Contains(input.Content, "checkin") || !strings.Contains(input.Content, "retries that report") {
		t.Fatalf("retry of a finished check must ask for the report, not another check:\n%s", input.Content)
	}
	f.assertLateCheckInKeepsReport(t, retried, retry)
}

func TestChatWakeupRescheduleCheckKeepsWhatItDoesNotChange(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	w := f.create(t, ChatWakeupInput{IntervalSeconds: 1800, ExpiresInSeconds: 6 * 3600})
	f.fx.Exec(t, "UPDATE chat_wakeup SET check_count = 6, last_check_note = 'Still building' WHERE id = $1", w.ID)
	// Postgres keeps microseconds; Linux clocks carry nanoseconds.
	f.at(f.clock.Add(321 * time.Nanosecond))
	near := func(got, want time.Time) bool { return got.Sub(want).Abs() < time.Millisecond }

	// Interval only: the deadline stays, the next check restarts from now.
	f.at(f.clock.Add(5 * time.Minute))
	updated, err := f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{IntervalSeconds: 600})
	if err != nil {
		t.Fatal(err)
	}
	if updated.IntervalSeconds.Int64 != 600 || !near(updated.ExpiresAt.Time, w.ExpiresAt.Time) ||
		!near(updated.NextEvalAt.Time, f.clock.Add(10*time.Minute)) ||
		updated.CheckCount != 6 || updated.LastCheckNote.String != "Still building" || updated.Title != w.Title {
		t.Fatalf("interval change: %+v", updated)
	}

	// Deadline only: the next check stays where it was.
	deadline := f.clock.Add(2 * time.Hour)
	updated, err = f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{ExpiresAt: &deadline})
	if err != nil {
		t.Fatal(err)
	}
	if updated.IntervalSeconds.Int64 != 600 || !near(updated.ExpiresAt.Time, deadline) || !near(updated.NextEvalAt.Time, f.clock.Add(10*time.Minute)) {
		t.Fatalf("deadline change: %+v", updated)
	}

	// The agent's limits apply: 10-minute checks for a day is 144 checks.
	far := f.clock.Add(24 * time.Hour)
	if _, err := f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{ExpiresAt: &far}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("schedule over the check limit: %v", err)
	}
	if _, err := f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{IntervalSeconds: 60}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("interval under the minimum: %v", err)
	}
	reminder := f.clock.Add(time.Hour)
	if _, err := f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{At: &reminder}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("reminder time on a check: %v", err)
	}
	if len(f.events) == 0 || f.events[len(f.events)-1].WakeupID != util.UUIDToString(w.ID) {
		t.Fatalf("reschedule was not published: %+v", f.events)
	}
}

func TestChatWakeupRescheduleReminderAndCondition(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	// Postgres keeps microseconds; Linux clocks carry nanoseconds.
	f.at(f.clock.Add(321 * time.Nanosecond))
	near := func(got, want time.Time) bool { return got.Sub(want).Abs() < time.Millisecond }

	at := f.clock.Add(2 * time.Hour)
	reminder := f.create(t, ChatWakeupInput{At: &at})
	later := f.clock.Add(20 * time.Hour)
	updated, err := f.svc.Reschedule(ctx, reminder.ChatSessionID, reminder.ID, ChatWakeupTiming{At: &later})
	if err != nil {
		t.Fatal(err)
	}
	if !near(updated.FireAt.Time, later) || !near(updated.NextEvalAt.Time, later) || !near(updated.ExpiresAt.Time, later) {
		t.Fatalf("moved reminder: %+v", updated)
	}
	past := f.clock.Add(-time.Minute)
	if _, err := f.svc.Reschedule(ctx, reminder.ChatSessionID, reminder.ID, ChatWakeupTiming{At: &past}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("reminder in the past: %v", err)
	}

	issue := f.fx.Issue(t, "Watch the release")
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	watch := f.create(t, ChatWakeupInput{Condition: cond})
	f.fx.Exec(t, "UPDATE chat_wakeup SET condition_state = 'baseline' WHERE id = $1", watch.ID)
	deadline := f.clock.Add(3 * 24 * time.Hour)
	updated, err = f.svc.Reschedule(ctx, watch.ChatSessionID, watch.ID, ChatWakeupTiming{ExpiresAt: &deadline})
	if err != nil {
		t.Fatal(err)
	}
	if string(updated.Condition) != string(watch.Condition) || updated.ConditionState != "baseline" ||
		!updated.NextEvalAt.Time.Equal(watch.NextEvalAt.Time) || !near(updated.ExpiresAt.Time, deadline) {
		t.Fatalf("condition deadline change: %+v", updated)
	}
	tooFar := f.clock.Add(8 * 24 * time.Hour)
	if _, err := f.svc.Reschedule(ctx, watch.ChatSessionID, watch.ID, ChatWakeupTiming{ExpiresAt: &tooFar}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("wait past 7 days: %v", err)
	}
	if _, err := f.svc.Reschedule(ctx, watch.ChatSessionID, watch.ID, ChatWakeupTiming{IntervalSeconds: 900}); !errors.Is(err, ErrChatWakeupInput) {
		t.Fatalf("interval on a condition: %v", err)
	}
}

// Checks that another GitHub App adds to the head after the wakeup was created
// are a new result even when the rollup read SUCCESS before and after (#12213).
func TestChatWakeupPRChecksFireWhenTheSuiteGrows(t *testing.T) {
	f := newChatWakeupFixture(t)
	f.svc.Tasks.PRSnapshotsEnabled = true
	pr := f.fx.Insert(t, "github_pull_request", testutil.Cols{
		"workspace_id": f.fx.WorkspaceID, "installation_id": 1,
		"repo_owner": "fixture", "repo_name": "growing-suite", "pr_number": 12,
		"title": "PR", "state": "open", "html_url": "https://example.test/pr/12",
		"pr_created_at": "2026-01-01T00:00:00Z", "pr_updated_at": "2026-01-01T00:00:00Z",
		"head_sha": "head", "snapshot_head_sha": "head", "checks_rollup_state": "SUCCESS",
	})
	f.fx.Cleanup(t, "DELETE FROM github_pull_request_check_run WHERE pr_id=$1", pr)
	checks := func(n int) {
		f.fx.Exec(t, "DELETE FROM github_pull_request_check_run WHERE pr_id=$1", pr)
		for i := range n {
			f.fx.Exec(t, `INSERT INTO github_pull_request_check_run(pr_id,head_sha,ordinal,name,status,conclusion)
				VALUES($1,'head',$2,$3,'completed','success')`, pr, i, fmt.Sprintf("check-%d", i))
		}
	}
	checks(1)
	cond, _ := json.Marshal(map[string]any{"type": "pull_request", "repo": "fixture/growing-suite", "number": 12, "event": "checks_finished"})
	w := f.create(t, ChatWakeupInput{Condition: cond})
	f.dueNow(t, w.ID)
	if got := f.process(t, w.ID); got.Status != "active" || got.LastTaskID.Valid {
		t.Fatalf("the result from before creation fired: %+v", got)
	}

	checks(3)
	f.dueNow(t, w.ID)
	got := f.process(t, w.ID)
	if got.Status != "fired" || got.EndReason.String != ChatWakeupReasonCondition {
		t.Fatalf("checks that finished after creation = %+v, want fired", got)
	}
}

// A check that joins a failed head is still running, not a new result.
func TestChatWakeupPRChecksIgnoreChecksJoiningAFailedHead(t *testing.T) {
	f := newChatWakeupFixture(t)
	f.svc.Tasks.PRSnapshotsEnabled = true
	pr := f.fx.Insert(t, "github_pull_request", testutil.Cols{
		"workspace_id": f.fx.WorkspaceID, "installation_id": 1,
		"repo_owner": "fixture", "repo_name": "failed-suite", "pr_number": 13,
		"title": "PR", "state": "open", "html_url": "https://example.test/pr/13",
		"pr_created_at": "2026-01-01T00:00:00Z", "pr_updated_at": "2026-01-01T00:00:00Z",
		"head_sha": "head", "snapshot_head_sha": "head", "checks_rollup_state": "FAILURE",
	})
	f.fx.Cleanup(t, "DELETE FROM github_pull_request_check_run WHERE pr_id=$1", pr)
	f.fx.Exec(t, `INSERT INTO github_pull_request_check_run(pr_id,head_sha,ordinal,name,status,conclusion)
		VALUES($1,'head',0,'lint','completed','failure')`, pr)
	cond, _ := json.Marshal(map[string]any{"type": "pull_request", "repo": "fixture/failed-suite", "number": 13, "event": "checks_finished"})
	w := f.create(t, ChatWakeupInput{Condition: cond})

	f.fx.Exec(t, `INSERT INTO github_pull_request_check_run(pr_id,head_sha,ordinal,name,status,conclusion)
		VALUES($1,'head',1,'e2e','queued',NULL)`, pr)
	f.dueNow(t, w.ID)
	if got := f.process(t, w.ID); got.Status != "active" || got.LastTaskID.Valid {
		t.Fatalf("a check that joined a failed head fired before it finished: %+v", got)
	}
}

func TestChatWakeupDispatchFailureAfterDecision(t *testing.T) {
	for _, edit := range []string{"unchanged", "reschedule", "cancel"} {
		t.Run(edit, func(t *testing.T) {
			f := newChatWakeupFixture(t)
			ctx := t.Context()
			now := f.clock.Truncate(time.Second)
			f.at(now.Add(-time.Hour))
			w := f.create(t, ChatWakeupInput{AfterSeconds: 600})
			f.at(now)
			at := now.Add(2 * time.Hour)
			var before int
			// Commit the edit after the scheduler releases the row lock but
			// before it discovers that the agent has lost its runtime.
			f.svc.Tasks.TxStarter = &afterCommitTxStarter{pool: f.fx.Pool, afterCommit: func() {
				f.svc.Tasks.TxStarter = f.fx.Pool
				switch edit {
				case "reschedule":
					if _, err := f.svc.Reschedule(ctx, w.ChatSessionID, w.ID, ChatWakeupTiming{At: &at}); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					if _, err := f.svc.Cancel(ctx, w.ChatSessionID, w.ID, "user"); err != nil {
						t.Fatal(err)
					}
				}
				before = len(f.events)
				f.fx.Exec(t, "UPDATE agent SET runtime_id = NULL WHERE id = $1", w.AgentID)
			}}

			got := f.process(t, w.ID)
			if got.LastTaskID.Valid {
				t.Fatal("started a turn without a runtime")
			}
			if edit == "unchanged" {
				if got.Status != "failed" || got.EndReason.String != "dispatch_failed" || !got.LastError.Valid || len(f.events) != before+1 {
					t.Fatalf("current failure: status=%s reason=%s events=%d", got.Status, got.EndReason.String, len(f.events)-before)
				}
				return
			}
			if got.LastError.Valid || len(f.events) != before {
				t.Fatalf("stale failure after %s: status=%s reason=%s events=%d", edit, got.Status, got.EndReason.String, len(f.events)-before)
			}
			if edit == "cancel" {
				if got.Status != "cancelled" || got.EndReason.String != "cancelled_by_user" {
					t.Fatalf("cancelled reminder became %s", got.Status)
				}
				return
			}
			if got.Status != "active" || got.EndedAt.Valid || !got.FireAt.Time.Equal(at) || !got.NextEvalAt.Time.Equal(at) {
				t.Fatalf("rescheduled reminder: status=%s fire=%v next=%v", got.Status, got.FireAt, got.NextEvalAt)
			}
			f.fx.Exec(t, "UPDATE agent SET runtime_id = $1 WHERE id = $2", f.source.RuntimeID, w.AgentID)
			f.at(at.Add(-time.Second))
			if early := f.process(t, w.ID); early.Status != "active" || early.LastTaskID.Valid {
				t.Fatal("rescheduled reminder fired early")
			}
			f.at(at)
			fired := f.process(t, w.ID)
			f.turn(t, fired)
			if again := f.process(t, w.ID); again.Status != "fired" || again.LastTaskID != fired.LastTaskID {
				t.Fatal("replaying the due check changed the completed reminder")
			}
			if n := f.fx.Count(t, "SELECT count(*) FROM chat_message WHERE wakeup_id = $1", w.ID); n != 1 {
				t.Fatalf("got %d wakeup messages after replay, want one", n)
			}
		})
	}
}

func TestChatWakeupFinishSilent_DoesNotOverwriteCancelled(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	w, firstTask := f.startCheck(t)

	// User cancels the active periodic check while its turn is still running.
	cancelled, err := f.svc.Cancel(ctx, w.ChatSessionID, w.ID, "user")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.Status != "cancelled" || cancelled.EndReason.String != "cancelled_by_user" {
		t.Fatalf("unexpected cancelled state: %+v", cancelled)
	}

	// Agent calling FinishSilent from the in-flight check turn must NOT
	// overwrite the user's cancellation into silent_dismissed.
	if _, err := f.svc.FinishSilent(ctx, firstTask, w.ID, "already handled"); !errors.Is(err, ErrChatWakeupEnded) {
		t.Fatalf("FinishSilent after cancel: err = %v, want ErrChatWakeupEnded", err)
	}
	reloaded, err := f.q.GetChatWakeup(ctx, w.ID)
	if err != nil {
		t.Fatalf("reload wakeup: %v", err)
	}
	if reloaded.Status != "cancelled" || reloaded.EndReason.String != "cancelled_by_user" {
		t.Fatalf("cancelled wakeup was overwritten: status=%q end_reason=%q", reloaded.Status, reloaded.EndReason.String)
	}
}

func TestChatWakeupFinishSilent_OneShotSuppressesMessageAndUnread(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	issue := f.fx.Issue(t, "Self handled issue")
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	w := f.create(t, ChatWakeupInput{Condition: cond})

	// Mark the session read up to now before the wakeup fires.
	readAt := time.Now().UTC()
	f.fx.Exec(t, `UPDATE chat_session SET last_read_at = $2 WHERE id = $1`, w.ChatSessionID, readAt)

	f.fx.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, issue)
	f.dueNow(t, w.ID)
	fired := f.process(t, w.ID)
	if fired.Status != "fired" || fired.EndReason.String != ChatWakeupReasonCondition || !fired.LastTaskID.Valid {
		t.Fatalf("expected fired condition wakeup, got %+v", fired)
	}
	task, _ := f.turn(t, fired)

	// Agent verifies requester already handled the issue and finishes silently.
	silenced, err := f.svc.FinishSilent(ctx, task, w.ID, "requester already closed the issue")
	if err != nil {
		t.Fatalf("FinishSilent on one-shot fired wakeup: %v", err)
	}
	if silenced.Status != "fired" || silenced.EndReason.String != "silent_dismissed" {
		t.Fatalf("unexpected silent state: %+v", silenced)
	}

	// Completing the turn must write zero assistant messages, remove the hidden
	// wakeup input row, and leave unread assistant message count at 0.
	result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Internal verification complete."})
	row, err := f.svc.Tasks.writeChatCompletionOutcome(ctx, f.q, task, result)
	if err != nil || row != nil {
		t.Fatalf("silent finish wrote a reply: row=%+v err=%v", row, err)
	}
	if n := f.fx.Count(t, `SELECT count(*) FROM chat_message WHERE task_id = $1`, util.UUIDToString(task.ID)); n != 0 {
		t.Fatalf("silent finish left %d message(s) for task", n)
	}
	if unread := f.fx.Count(t, `
		SELECT count(*) FROM chat_message m
		JOIN chat_session s ON s.id = m.chat_session_id
		WHERE m.chat_session_id = $1
		  AND m.role = 'assistant'
		  AND (s.last_read_at IS NULL OR m.created_at > s.last_read_at)`,
		util.UUIDToString(w.ChatSessionID),
	); unread != 0 {
		t.Fatalf("silent finish created %d unread assistant message(s), want 0", unread)
	}
}

func TestChatWakeupTurnInput_FeatureFlagIsolation(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	issue := f.fx.Issue(t, "Watched issue")
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	w := f.create(t, ChatWakeupInput{Condition: cond})
	check := f.create(t, ChatWakeupInput{IntervalSeconds: 1800})

	// Record requester activity on the watched issue after wakeup creation.
	f.fx.Exec(t, `INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content) VALUES ($1, $2, 'member', $3, 'Handled it myself')`,
		issue, util.UUIDToString(w.WorkspaceID), util.UUIDToString(w.RequesterID))

	// With Multica 1.0 flag OFF (legacy workspace), turnInput must not inject
	// self-handled signals or silent-finish prompts.
	f.svc.Tasks.FeatureFlags = nil
	legacyCondPrompt := f.svc.turnInput(ctx, w, ChatWakeupReasonCondition, nil, false)
	if strings.Contains(legacyCondPrompt, "Self-handled signals") || strings.Contains(legacyCondPrompt, "--silent") {
		t.Fatalf("legacy condition prompt leaked V1 silent behavior:\n%s", legacyCondPrompt)
	}
	legacyCheckPrompt := f.svc.turnInput(ctx, check, ChatWakeupReasonCheck, nil, false)
	if strings.Contains(legacyCheckPrompt, "--silent") {
		t.Fatalf("legacy check prompt leaked V1 silent behavior:\n%s", legacyCheckPrompt)
	}

	// With Multica 1.0 flag ON for this workspace, turnInput injects both.
	f.svc.Tasks.FeatureFlags = multicaV1Flags(util.UUIDToString(w.WorkspaceID))
	v1CondPrompt := f.svc.turnInput(ctx, w, ChatWakeupReasonCondition, nil, false)
	if !strings.Contains(v1CondPrompt, "Self-handled signals") || !strings.Contains(v1CondPrompt, "--silent") {
		t.Fatalf("V1 condition prompt missing self-handled or silent hint:\n%s", v1CondPrompt)
	}
	v1CheckPrompt := f.svc.turnInput(ctx, check, ChatWakeupReasonCheck, nil, false)
	if !strings.Contains(v1CheckPrompt, "--silent") {
		t.Fatalf("V1 check prompt missing silent hint:\n%s", v1CheckPrompt)
	}
}

func multicaV1Flags(workspaceID string) *featureflag.Service {
	p := featureflag.NewStaticProvider()
	p.Set(featureflags.MulticaV1, featureflag.Rule{
		AllowBy: "workspace_id",
		Allow:   []string{workspaceID},
	})
	return featureflag.NewService(p)
}
