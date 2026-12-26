package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

type stubRollingSummaryLLM struct {
	enabled       bool
	calls         int
	systemPrompts []string
	prompts       []string
	reply         string
	replies       []string
	err           error
	onCall        func(call int)
}

func (s *stubRollingSummaryLLM) Enabled() bool { return s.enabled }

func (s *stubRollingSummaryLLM) GenerateText(_ context.Context, _, systemPrompt, userPrompt string) (string, error) {
	s.calls++
	s.systemPrompts = append(s.systemPrompts, systemPrompt)
	s.prompts = append(s.prompts, userPrompt)
	if s.onCall != nil {
		s.onCall(s.calls)
	}
	if s.err != nil {
		return "", s.err
	}
	if len(s.replies) >= s.calls {
		return s.replies[s.calls-1], nil
	}
	return s.reply, nil
}

type rollingSummaryFixture struct {
	svc        *TaskService
	fx         *testutil.Fixture
	ws         pgtype.UUID
	owner      pgtype.UUID
	runtime    pgtype.UUID
	agent      pgtype.UUID
	project    pgtype.UUID
	session    pgtype.UUID
	llm        *stubRollingSummaryLLM
	eventsSeen []events.Event
	msgClock   time.Time
}

func newRollingSummaryFixture(t *testing.T, llmStub *stubRollingSummaryLLM) *rollingSummaryFixture {
	t.Helper()
	pool := sharedTestPool(t)
	fx := testutil.New(pool, "", "")
	key := fmt.Sprint(time.Now().UnixNano())
	owner := fx.User(t, "RS Owner", "rs-"+key+"@example.test")
	ws := fx.Workspace(t, "RS Workspace", "rs-"+key)
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	rt := fx.Runtime(t, "RS Runtime", testutil.Cols{"owner_id": owner, "status": "online"})
	agent := fx.Agent(t, "RS Lead", rt, testutil.Cols{"owner_id": owner})
	p := fx.Project(t, "Long Session Project")
	sid := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      owner,
		"project_id":      p,
		"is_project_main": true,
		"runtime_id":      rt,
		"session_id":      "prov-sess-1",
	})
	fx.Exec(t, `UPDATE project SET lead_agent_id=$2, chat_session_id=$3 WHERE id=$1`, p, agent, sid)
	fx.Exec(t, `INSERT INTO chat_session_agent_state (chat_session_id, agent_id, runtime_id, session_id) VALUES ($1, $2, $3, 'prov-sess-1')`, sid, agent, rt)

	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM task_usage WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id=$1)`, sid)
		pool.Exec(context.Background(), `DELETE FROM chat_message WHERE chat_session_id=$1`, sid)
		pool.Exec(context.Background(), `DELETE FROM chat_session_agent_state WHERE chat_session_id=$1`, sid)
		pool.Exec(context.Background(), testutil.DeleteTasksWhere(`chat_session_id=$1`), sid)
	})

	bus := events.New()
	f := &rollingSummaryFixture{
		svc: &TaskService{
			Queries:        db.New(pool),
			TxStarter:      pool,
			Bus:            bus,
			FeatureFlags:   projectWorkbenchFlags(ws),
			RollingSummary: llmStub,
		},
		fx:       fx,
		ws:       util.MustParseUUID(ws),
		owner:    util.MustParseUUID(owner),
		runtime:  util.MustParseUUID(rt),
		agent:    util.MustParseUUID(agent),
		project:  util.MustParseUUID(p),
		session:  util.MustParseUUID(sid),
		llm:      llmStub,
		msgClock: time.Now().UTC().Add(-1 * time.Hour),
	}
	bus.Subscribe(protocol.EventChatMessage, func(ev events.Event) {
		if ev.ChatSessionID == sid {
			f.eventsSeen = append(f.eventsSeen, ev)
		}
	})
	return f
}

func (f *rollingSummaryFixture) addCompletedExchange(t *testing.T, userText, assistantText, provSession string) db.AgentTaskQueue {
	t.Helper()
	taskID := dbid.NewV7()
	f.msgClock = f.msgClock.Add(2 * time.Second)
	uTime := f.msgClock
	aTime := f.msgClock.Add(1 * time.Second)
	f.fx.Exec(t, `
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, status, priority, chat_session_id,
			chat_input_task_id, session_id, completed_at, created_at
		) VALUES ($1, $2, $3, 'completed', 1, $4, $1, $5, $6, $6)`,
		taskID, f.agent, f.runtime, f.session, provSession, aTime,
	)
	f.fx.Exec(t, `
		INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
		VALUES ($1, $2, 'user', $3, $4, 'message', $5)`,
		dbid.NewV7(), f.session, userText, taskID, uTime,
	)
	f.fx.Exec(t, `
		INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
		VALUES ($1, $2, 'assistant', $3, $4, 'message', $5)`,
		dbid.NewV7(), f.session, assistantText, taskID, aTime,
	)
	task, err := f.svc.Queries.GetAgentTask(t.Context(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestMaintainProjectChatContext_IncrementalSummaryWithoutPrematureRollover(t *testing.T) {
	llmStub := &stubRollingSummaryLLM{
		enabled: true,
		reply:   "Decisions:\n- Keep Postgres additive.\nOpen Items:\n- Ship MUL-11913.",
	}
	f := newRollingSummaryFixture(t, llmStub)

	// 5 exchanges = 10 settled messages: 4 foldable messages (10 - 6 verbatim
	// tail) meets rollingSummaryMinDeltaMessages, while staying well below
	// rolloverMaxSegmentMessages (24).
	var lastTask db.AgentTaskQueue
	for i := 1; i <= 5; i++ {
		lastTask = f.addCompletedExchange(t,
			fmt.Sprintf("User turn %d", i),
			fmt.Sprintf("Lead reply %d", i),
			"prov-sess-1",
		)
	}

	if err := f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatalf("MaintainProjectChatContext failed: %v", err)
	}
	if llmStub.calls != 1 {
		t.Fatalf("expected 1 LLM summary call, got %d", llmStub.calls)
	}
	if !strings.Contains(llmStub.prompts[0], "User turn 1") || strings.Contains(llmStub.prompts[0], "Lead reply 5") {
		t.Fatalf("expected only older turns folded and latest 6 verbatim kept out of summary prompt:\n%s", llmStub.prompts[0])
	}

	cs, err := f.svc.Queries.GetChatSession(t.Context(), f.session)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.RollingSummary.Valid || !strings.Contains(cs.RollingSummary.String, "MUL-11913") {
		t.Fatalf("expected rolling_summary persisted, got %+v", cs.RollingSummary)
	}
	if !cs.RollingSummaryCursorAt.Valid || !cs.RollingSummaryCursorID.Valid {
		t.Fatalf("expected rolling summary cursor persisted")
	}
	// Session must NOT have rolled over yet.
	if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
		t.Fatalf("expected warm session preserved below threshold, got %+v", cs.SessionID)
	}
	if cs.SessionRolloverAt.Valid {
		t.Fatalf("expected session_rollover_at unset before rollover")
	}
}

func TestMaintainProjectChatContext_AutoRolloverOnTokenThresholdRespectsMinFloor(t *testing.T) {
	llmStub := &stubRollingSummaryLLM{enabled: true, reply: "Summary before rollover."}
	f := newRollingSummaryFixture(t, llmStub)

	// 3 exchanges (6 messages < rolloverMinSegmentMessages=8) with huge token
	// burn must NOT trigger rollover (prevents cache thrashing on fresh chat).
	var lastTask db.AgentTaskQueue
	for i := 1; i <= 3; i++ {
		lastTask = f.addCompletedExchange(t, fmt.Sprintf("U%d", i), fmt.Sprintf("A%d", i), "prov-sess-1")
	}
	f.fx.Exec(t, `INSERT INTO task_usage (task_id, provider, model, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens)
		VALUES ($1, 'claude', 'claude-sonnet', 50000, 450000, 0, 2000)`, lastTask.ID)

	if err := f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatal(err)
	}
	cs, _ := f.svc.Queries.GetChatSession(t.Context(), f.session)
	if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
		t.Fatalf("expected no rollover below min segment floor, got %+v", cs.SessionID)
	}

	// Add 1 more exchange -> 8 settled messages >= floor, plus high token usage -> rollover fires!
	lastTask = f.addCompletedExchange(t, "U4", "A4", "prov-sess-1")
	f.fx.Exec(t, `INSERT INTO task_usage (task_id, provider, model, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens)
		VALUES ($1, 'claude', 'claude-sonnet', 50000, 450000, 0, 2000)`, lastTask.ID)

	if err := f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatal(err)
	}

	cs, _ = f.svc.Queries.GetChatSession(t.Context(), f.session)
	if cs.SessionID.Valid {
		t.Fatalf("expected session_id cleared after idle rollover, got %q", cs.SessionID.String)
	}
	if !cs.SessionRolloverAt.Valid {
		t.Fatalf("expected session_rollover_at stamped after idle rollover")
	}
	if !cs.RollingSummary.Valid || cs.RollingSummary.String != "Summary before rollover." {
		t.Fatalf("expected summary folded prior to rollover, got %+v", cs.RollingSummary)
	}

	// Agent state pointer must also be cleared.
	state, err := f.svc.Queries.GetChatSessionAgentState(t.Context(), db.GetChatSessionAgentStateParams{
		ChatSessionID: f.session, AgentID: f.agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.SessionID.Valid {
		t.Fatalf("expected agent state session_id cleared after rollover, got %q", state.SessionID.String)
	}

	// Subtle divider notice must be written and broadcast.
	var noticeCount int
	if err := sharedTestPool(t).QueryRow(t.Context(),
		`SELECT COUNT(*) FROM chat_message WHERE chat_session_id=$1 AND message_kind='project_notice' AND content=$2`,
		f.session, protocol.ChatContextCompactedNoticeText,
	).Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 1 {
		t.Fatalf("expected 1 rollover divider notice, got %d", noticeCount)
	}
	if len(f.eventsSeen) == 0 || f.eventsSeen[len(f.eventsSeen)-1].Type != protocol.EventChatMessage {
		t.Fatalf("expected chat:message broadcast for divider notice, got %+v", f.eventsSeen)
	}

	// GetLastChatTaskSession must NOT fall back to pre-rollover prov-sess-1!
	if _, err := f.svc.Queries.GetLastChatTaskSession(t.Context(), db.GetLastChatTaskSessionParams{
		ChatSessionID: f.session, AgentID: f.agent,
	}); err == nil {
		t.Fatalf("expected GetLastChatTaskSession to respect session_rollover_at cutoff")
	}
}

func TestCompactProjectChat_ManualFlowBusyAndIdempotent(t *testing.T) {
	llmStub := &stubRollingSummaryLLM{enabled: true, reply: "Manual compact summary."}
	f := newRollingSummaryFixture(t, llmStub)
	f.addCompletedExchange(t, "Plan milestone 1", "Here is the plan for milestone 1.", "prov-sess-1")

	// Active task blocks manual compact with ErrProjectChatBusy.
	runningID := dbid.NewV7()
	f.fx.Exec(t, `INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id)
		VALUES ($1, $2, $3, 'running', 1, $4)`, runningID, f.agent, f.runtime, f.session)
	if _, err := f.svc.CompactProjectChat(t.Context(), f.session); !errors.Is(err, ErrProjectChatBusy) {
		t.Fatalf("expected ErrProjectChatBusy while running, got %v", err)
	}
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, runningID)

	// Manual compact folds summary, rotates session, writes notice.
	res, err := f.svc.CompactProjectChat(t.Context(), f.session)
	if err != nil {
		t.Fatalf("CompactProjectChat failed: %v", err)
	}
	if !res.Compacted || res.AlreadyCompact || !res.SummaryUpdated || res.NoticeMessage == nil {
		t.Fatalf("unexpected compact result: %+v", res)
	}

	// Calling again immediately with no new messages returns AlreadyCompact
	// without inserting a duplicate divider.
	res2, err := f.svc.CompactProjectChat(t.Context(), f.session)
	if err != nil {
		t.Fatalf("second CompactProjectChat failed: %v", err)
	}
	if res2.Compacted || !res2.AlreadyCompact {
		t.Fatalf("expected AlreadyCompact on immediate repeat, got %+v", res2)
	}
}

func TestCompactProjectChat_DegradesCleanlyWithoutLLM(t *testing.T) {
	f := newRollingSummaryFixture(t, &stubRollingSummaryLLM{enabled: false})
	f.addCompletedExchange(t, "Need rollout plan", "Drafted rollout plan.", "prov-sess-1")

	res, err := f.svc.CompactProjectChat(t.Context(), f.session)
	if err != nil {
		t.Fatalf("CompactProjectChat without LLM failed: %v", err)
	}
	if !res.Compacted || res.SummaryUpdated {
		t.Fatalf("expected rotation without LLM summary update, got %+v", res)
	}
	if f.llm.calls != 0 {
		t.Fatalf("disabled LLM must make 0 calls, got %d", f.llm.calls)
	}

	// Review #2B: clicking Organize context a second time with no LLM and no
	// new messages must return AlreadyCompact and never emit a second divider.
	res2, err := f.svc.CompactProjectChat(t.Context(), f.session)
	if err != nil {
		t.Fatalf("second CompactProjectChat without LLM failed: %v", err)
	}
	if res2.Compacted || !res2.AlreadyCompact {
		t.Fatalf("expected AlreadyCompact on second no-LLM click, got %+v", res2)
	}
	var noticeCount int
	if err := sharedTestPool(t).QueryRow(t.Context(),
		`SELECT COUNT(*) FROM chat_message WHERE chat_session_id=$1 AND message_kind='project_notice' AND content=$2`,
		f.session, protocol.ChatContextCompactedNoticeText,
	).Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 1 {
		t.Fatalf("expected exactly 1 divider notice after repeated no-LLM compact, got %d", noticeCount)
	}
}

func TestContextOverflowStampsRolloverCutoffPreventingBackwardFallback(t *testing.T) {
	f := newRollingSummaryFixture(t, nil)

	// Earlier healthy session prov-sess-old completed in the past.
	f.addCompletedExchange(t, "Old turn", "Old reply", "prov-sess-old")

	// Newer running task on prov-sess-1 fails with context_overflow.
	failTaskID := dbid.NewV7()
	f.fx.Exec(t, `
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, status, priority, chat_session_id,
			chat_input_task_id, session_id, started_at, created_at
		) VALUES ($1, $2, $3, 'running', 1, $4, $1, 'prov-sess-1', now(), now())`,
		failTaskID, f.agent, f.runtime, f.session,
	)

	if _, err := f.svc.FailTask(t.Context(), failTaskID, "Prompt is too long", taskfailure.ReasonAgentContextOverflow.String(), "prov-sess-1", "", "", false, "", ""); err != nil {
		t.Fatalf("FailTask failed: %v", err)
	}

	// GetLastChatTaskSession must NOT fall back to prov-sess-old!
	if prior, err := f.svc.Queries.GetLastChatTaskSession(t.Context(), db.GetLastChatTaskSessionParams{
		ChatSessionID: f.session, AgentID: f.agent,
	}); err == nil {
		t.Fatalf("expected no fallback after context_overflow cutoff, got session %q", prior.SessionID.String)
	}
}

func TestProjectCheckinIsolationPreservesMainSessionAndSurfacesBrief(t *testing.T) {
	f := newManualCheckin(t)
	// Pin a warm main session pointer before running check-in.
	f.fx.Exec(t, `UPDATE chat_session SET session_id='warm-main-sess', runtime_id=$2 WHERE id=$1`, f.session, f.runtime)
	agentID := func() pgtype.UUID {
		cs, err := f.Tasks.Queries.GetChatSession(t.Context(), f.session)
		if err != nil {
			t.Fatal(err)
		}
		return cs.AgentID
	}()
	f.fx.Exec(t, `INSERT INTO chat_session_agent_state (chat_session_id, agent_id, runtime_id, session_id)
		VALUES ($1, $2, $3, 'warm-main-sess') ON CONFLICT (chat_session_id, agent_id) DO UPDATE SET session_id='warm-main-sess'`,
		f.session, agentID, f.runtime,
	)

	// Trigger check-in: must enqueue with force_fresh_session=true and isolated_session=true.
	f.check(t, true, "running")
	checkinTaskID := f.load(t).CheckinLastTaskID
	checkinTask, err := f.Tasks.Queries.GetAgentTask(t.Context(), checkinTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if !checkinTask.ForceFreshSession || !IsIsolatedProjectCheckinTask(checkinTask) {
		t.Fatalf("expected isolated fresh check-in task, got force_fresh=%v context=%s", checkinTask.ForceFreshSession, string(checkinTask.Context))
	}

	// Complete the check-in with its own ephemeral provider session id and a visible brief.
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1`, checkinTaskID)
	if _, err := f.Tasks.CompleteTask(t.Context(), checkinTaskID, []byte(`{"output":"DEV-9 is blocked on API review."}`), "ephemeral-checkin-sess", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}

	// Main chat's warm session pointer MUST stay 'warm-main-sess'!
	cs, err := f.Tasks.Queries.GetChatSession(t.Context(), f.session)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.SessionID.Valid || cs.SessionID.String != "warm-main-sess" {
		t.Fatalf("isolated check-in clobbered main session pointer: got %+v", cs.SessionID)
	}

	// Actionable brief must be returned by ListIsolatedCheckinMessagesSinceLastMainTask
	// so the warm main session sees it on the user's next reply.
	briefs, err := f.Tasks.Queries.ListIsolatedCheckinMessagesSinceLastMainTask(t.Context(), db.ListIsolatedCheckinMessagesSinceLastMainTaskParams{
		ChatSessionID: f.session, AgentID: agentID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(briefs) != 1 || !strings.Contains(briefs[0].Content, "DEV-9 is blocked") {
		t.Fatalf("expected isolated check-in brief surfaced, got %+v", briefs)
	}
}

func TestMaintainProjectChatContext_100MessageBacklogFoldsContiguouslyAndPreservesOnLLMError(t *testing.T) {
	// Review #1A: 100 settled messages on first auto-rollover must fold all
	// 94 messages older than the 6-message verbatim tail across 2 batches
	// (1..80, 81..94) instead of dropping 81..94.
	llmStub := &stubRollingSummaryLLM{enabled: true, reply: "Merged backlog summary."}
	f := newRollingSummaryFixture(t, llmStub)

	var lastTask db.AgentTaskQueue
	for i := 1; i <= 50; i++ {
		lastTask = f.addCompletedExchange(t,
			fmt.Sprintf("Backlog user %03d", i),
			fmt.Sprintf("Backlog reply %03d", i),
			"prov-sess-1",
		)
	}

	if err := f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatalf("MaintainProjectChatContext on 100-msg backlog failed: %v", err)
	}
	if llmStub.calls != 2 {
		t.Fatalf("expected 2 contiguous batches (80 + 14 = 94), got %d calls", llmStub.calls)
	}
	if !strings.Contains(llmStub.prompts[1], "Backlog reply 047") || strings.Contains(llmStub.prompts[1], "Backlog user 048") {
		t.Fatalf("second batch should end right at message 94 (reply 047) and leave 95..100 verbatim:\n%s", llmStub.prompts[1])
	}
	cs, err := f.svc.Queries.GetChatSession(t.Context(), f.session)
	if err != nil {
		t.Fatal(err)
	}
	if cs.SessionID.Valid {
		t.Fatalf("expected rollover after contiguous catch-up, got session_id=%q", cs.SessionID.String)
	}

	// LLM failure during auto-rollover OR manual compact must keep the live
	// session intact rather than discarding it with an unsummarized gap.
	failLLM := &stubRollingSummaryLLM{enabled: true, err: errors.New("upstream 503")}
	f2 := newRollingSummaryFixture(t, failLLM)
	for i := 1; i <= 12; i++ {
		lastTask = f2.addCompletedExchange(t, fmt.Sprintf("U%d", i), fmt.Sprintf("A%d", i), "prov-sess-1")
	}
	if err := f2.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatalf("auto maintenance should swallow LLM error gracefully, got %v", err)
	}
	cs2, _ := f2.svc.Queries.GetChatSession(t.Context(), f2.session)
	if !cs2.SessionID.Valid || cs2.SessionID.String != "prov-sess-1" {
		t.Fatalf("auto rollover must preserve healthy session when summary fails, got %+v", cs2.SessionID)
	}
	if _, err := f2.svc.CompactProjectChat(t.Context(), f2.session); !errors.Is(err, ErrProjectChatSummaryIncomplete) {
		t.Fatalf("manual compact must fail closed with ErrProjectChatSummaryIncomplete when older turns fail to summarize, got %v", err)
	}
	cs2After, _ := f2.svc.Queries.GetChatSession(t.Context(), f2.session)
	if !cs2After.SessionID.Valid || cs2After.SessionID.String != "prov-sess-1" {
		t.Fatalf("manual compact failure must preserve healthy session, got %+v", cs2After.SessionID)
	}
}

func TestMaintainProjectChatContext_ConcurrentEnqueueBlocksIdleRollover(t *testing.T) {
	// Review #2A: when a concurrent enqueue holds the chat_session row lock
	// and inserts a queued task before committing, idle rollover waiting on
	// that lock must observe the newly-committed queued task and abort rotation.
	llmStub := &stubRollingSummaryLLM{enabled: true, reply: "Summary ok."}
	f := newRollingSummaryFixture(t, llmStub)

	var lastTask db.AgentTaskQueue
	for i := 1; i <= 12; i++ {
		lastTask = f.addCompletedExchange(t, fmt.Sprintf("U%d", i), fmt.Sprintf("A%d", i), "prov-sess-1")
	}

	pool := sharedTestPool(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	qtx := db.New(tx)

	// Hold FOR UPDATE lock on chat_session and insert a queued turn.
	if _, err := qtx.LockChatSessionForEnqueue(t.Context(), f.session); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id)
		VALUES ($1, $2, $3, 'queued', 1, $4)`,
		dbid.NewV7(), f.agent, f.runtime, f.session,
	); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		done <- f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1")
	}()

	// Give MaintainProjectChatContext time to finish LLM stub + block on lock.
	time.Sleep(150 * time.Millisecond)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("MaintainProjectChatContext returned error: %v", err)
	}

	cs, err := f.svc.Queries.GetChatSession(t.Context(), f.session)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
		t.Fatalf("idle rollover clobbered session_id despite concurrent enqueue: %+v", cs.SessionID)
	}
	var noticeCount int
	if err := pool.QueryRow(t.Context(),
		`SELECT COUNT(*) FROM chat_message WHERE chat_session_id=$1 AND message_kind='project_notice' AND content=$2`,
		f.session, protocol.ChatContextCompactedNoticeText,
	).Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 0 {
		t.Fatalf("expected 0 divider notices when concurrent enqueue won, got %d", noticeCount)
	}
}

func TestIsolatedProjectCheckinRetryPreservesForceFreshSession(t *testing.T) {
	// Review #3A: when an isolated Project check-in fails with a retryable
	// provider_network error, the automatic retry child MUST keep
	// force_fresh_session=true, isolated_session=true, and NULL session_id so
	// it can never resume the main chat's warm provider session.
	f := newManualCheckin(t)
	f.fx.Exec(t, `UPDATE chat_session SET session_id='warm-main-sess', runtime_id=$2 WHERE id=$1`, f.session, f.runtime)

	f.check(t, true, "running")
	checkinTaskID := f.load(t).CheckinLastTaskID
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1`, checkinTaskID)

	if _, err := f.Tasks.FailTask(t.Context(), checkinTaskID, "dial tcp: connection reset by peer", taskfailure.ReasonAgentProviderNetwork.String(), "ephemeral-checkin-1", "", "", false, "", ""); err != nil {
		t.Fatalf("FailTask on isolated check-in failed: %v", err)
	}

	var retryID pgtype.UUID
	var forceFresh bool
	var retrySessionID pgtype.Text
	var retryContext []byte
	if err := sharedTestPool(t).QueryRow(t.Context(), `
		SELECT id, force_fresh_session, session_id, context
		FROM agent_task_queue
		WHERE retry_of_task_id = $1`, checkinTaskID,
	).Scan(&retryID, &forceFresh, &retrySessionID, &retryContext); err != nil {
		t.Fatalf("expected auto-retry row for isolated check-in: %v", err)
	}
	if !forceFresh {
		t.Fatalf("isolated check-in retry dropped force_fresh_session=true")
	}
	if retrySessionID.Valid {
		t.Fatalf("isolated check-in retry should have NULL session_id, got %q", retrySessionID.String)
	}
	if !IsIsolatedProjectCheckinTask(db.AgentTaskQueue{Context: retryContext}) {
		t.Fatalf("isolated check-in retry lost isolated_session context flag: %s", string(retryContext))
	}

	// Main chat session pointer must remain untouched.
	cs, err := f.Tasks.Queries.GetChatSession(t.Context(), f.session)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.SessionID.Valid || cs.SessionID.String != "warm-main-sess" {
		t.Fatalf("failed isolated check-in touched main session pointer: %+v", cs.SessionID)
	}
}

func TestRolloverAndManualCompact_RecheckCoverageUnderLockAfterConcurrentTurn(t *testing.T) {
	// Review Round 2: if a new exchange (turn 13) completes while the summary
	// LLM is in flight for turns 1..9 (after turn 12), the session is idle
	// again when the lock is acquired, yet >6 settled messages (turns 10..13)
	// now sit after the summary cursor. Both auto rollover and manual compact
	// must re-check coverage under the lock and keep the live session intact.
	t.Run("auto_rollover_skips_when_turn_completes_mid_summary", func(t *testing.T) {
		var f *rollingSummaryFixture
		llmStub := &stubRollingSummaryLLM{
			enabled: true,
			reply:   "Summary of turns 1..9.",
			onCall: func(call int) {
				if call == 1 {
					// Turn 13 arrives and completes on the same provider session
					// before the LLM returns.
					f.addCompletedExchange(t, "Turn 13 user", "Turn 13 reply", "prov-sess-1")
				}
			},
		}
		f = newRollingSummaryFixture(t, llmStub)

		var turn12 db.AgentTaskQueue
		for i := 1; i <= 12; i++ {
			turn12 = f.addCompletedExchange(t, fmt.Sprintf("Turn %d user", i), fmt.Sprintf("Turn %d reply", i), "prov-sess-1")
		}

		if err := f.svc.MaintainProjectChatContext(t.Context(), turn12, "prov-sess-1"); err != nil {
			t.Fatalf("MaintainProjectChatContext failed: %v", err)
		}

		cs, err := f.svc.Queries.GetChatSession(t.Context(), f.session)
		if err != nil {
			t.Fatal(err)
		}
		if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
			t.Fatalf("auto rollover must preserve live session when >6 messages remain uncovered after lock, got %+v", cs.SessionID)
		}
		var noticeCount int
		if err := sharedTestPool(t).QueryRow(t.Context(),
			`SELECT COUNT(*) FROM chat_message WHERE chat_session_id=$1 AND message_kind='project_notice' AND content=$2`,
			f.session, protocol.ChatContextCompactedNoticeText,
		).Scan(&noticeCount); err != nil {
			t.Fatal(err)
		}
		if noticeCount != 0 {
			t.Fatalf("expected 0 divider notices when auto rollover aborted for coverage gap, got %d", noticeCount)
		}
	})

	t.Run("manual_compact_returns_incomplete_when_turn_completes_mid_summary", func(t *testing.T) {
		var f *rollingSummaryFixture
		llmStub := &stubRollingSummaryLLM{
			enabled: true,
			reply:   "Summary of turns 1..9.",
			onCall: func(call int) {
				if call == 1 {
					f.addCompletedExchange(t, "Turn 13 user", "Turn 13 reply", "prov-sess-1")
				}
			},
		}
		f = newRollingSummaryFixture(t, llmStub)

		for i := 1; i <= 12; i++ {
			f.addCompletedExchange(t, fmt.Sprintf("Turn %d user", i), fmt.Sprintf("Turn %d reply", i), "prov-sess-1")
		}

		if _, err := f.svc.CompactProjectChat(t.Context(), f.session); !errors.Is(err, ErrProjectChatSummaryIncomplete) {
			t.Fatalf("expected ErrProjectChatSummaryIncomplete when concurrent turn creates coverage gap, got %v", err)
		}

		cs, err := f.svc.Queries.GetChatSession(t.Context(), f.session)
		if err != nil {
			t.Fatal(err)
		}
		if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
			t.Fatalf("manual compact must preserve live session when >6 messages remain uncovered after lock, got %+v", cs.SessionID)
		}
		var noticeCount int
		if err := sharedTestPool(t).QueryRow(t.Context(),
			`SELECT COUNT(*) FROM chat_message WHERE chat_session_id=$1 AND message_kind='project_notice' AND content=$2`,
			f.session, protocol.ChatContextCompactedNoticeText,
		).Scan(&noticeCount); err != nil {
			t.Fatal(err)
		}
		if noticeCount != 0 {
			t.Fatalf("expected 0 divider notices when manual compact aborted for coverage gap, got %d", noticeCount)
		}
	})
}

func TestChatRollingSummaryPromptContractAndTwoPassFolding(t *testing.T) {
	for _, want := range []string{
		"NOT an authoritative record",
		"Confirmed User Decisions & Authorizations",
		"Lead Suggestions / Unconfirmed Proposals",
		"Open Items & Uncertainties",
		`never flip "remove" vs "keep"`,
		`"optional / for reference" vs "must follow"`,
		`"approved implementation" vs "approved merge / deploy"`,
		"Latest explicit user correction supersedes older conclusions",
		"Never generalize one-off feedback",
	} {
		if !strings.Contains(chatRollingSummarySystemPrompt, want) {
			t.Fatalf("chatRollingSummarySystemPrompt missing %q:\n%s", want, chatRollingSummarySystemPrompt)
		}
	}

	ts1 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ts2 := time.Date(2026, 12, 26, 10, 5, 0, 0, time.UTC)
	prompt := buildRollingSummaryPrompt("Existing recap", []db.ListSettledChatMessagesAfterCursorRow{
		{Role: "user", Content: "Remove the legacy banner widget; approved implementation only, do not merge.", MessageKind: protocol.ChatMessageKindMessage, CreatedAt: pgtype.Timestamptz{Time: ts1, Valid: true}},
		{Role: "assistant", Content: "Suggestion: we could also reference DEMO-201 as an optional example.", MessageKind: protocol.ChatMessageKindMessage, CreatedAt: pgtype.Timestamptz{Time: ts2, Valid: true}},
	})
	for _, want := range []string{
		"EXISTING SUMMARY:\nExisting recap",
		"NEW MESSAGES (chronological, oldest first):",
		"[User | 2026-12-26 10:00 UTC]",
		"[Lead Agent | 2026-12-26 10:05 UTC]",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildRollingSummaryPrompt missing %q:\n%s", want, prompt)
		}
	}

	// Verify two consecutive folding passes feed the first pass's output into
	// EXISTING SUMMARY for the second pass along with newer corrections.
	llmStub := &stubRollingSummaryLLM{
		enabled: true,
		replies: []string{
			"已确认决定：\n- 移除旧版横幅和底部提示条。\n- DEMO-200 仅同意实现，未允许合并。\n主管建议：\n- 可参考 DEMO-201 的旧方案（非必须照做）。",
			"已确认决定：\n- 保留底部提示条（用户更正替代旧决定）；仍移除旧版横幅。\n- DEMO-200 仅同意实现，未允许合并。\n主管建议：\n- 可参考 DEMO-201 的旧方案（非必须照做）。",
		},
	}
	f := newRollingSummaryFixture(t, llmStub)

	// Pass 1: 5 exchanges (10 msgs) -> folds first 4 messages (exchanges 1-2).
	var lastTask db.AgentTaskQueue
	lastTask = f.addCompletedExchange(t, "决定移除旧版横幅和底部提示条；DEMO-200 同意实现，不允许合并。", "收到。建议：可以参考 DEMO-201 的旧方案，不要求照做。", "prov-sess-1")
	for i := 2; i <= 5; i++ {
		lastTask = f.addCompletedExchange(t, fmt.Sprintf("Follow-up %d", i), fmt.Sprintf("Ack %d", i), "prov-sess-1")
	}
	if err := f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatalf("pass 1 failed: %v", err)
	}
	if llmStub.calls != 1 {
		t.Fatalf("expected 1 LLM call after pass 1, got %d", llmStub.calls)
	}

	// Pass 2: add user correction + 4 more exchanges so the correction enters the foldable window.
	f.addCompletedExchange(t, "更正一下：保留底部提示条，旧版横幅仍然移除。", "已更新：保留底部提示条，移除旧版横幅。", "prov-sess-1")
	for i := 7; i <= 10; i++ {
		lastTask = f.addCompletedExchange(t, fmt.Sprintf("Later turn %d", i), fmt.Sprintf("Later reply %d", i), "prov-sess-1")
	}
	if err := f.svc.MaintainProjectChatContext(t.Context(), lastTask, "prov-sess-1"); err != nil {
		t.Fatalf("pass 2 failed: %v", err)
	}
	if llmStub.calls != 2 {
		t.Fatalf("expected 2 LLM calls after pass 2, got %d", llmStub.calls)
	}
	if llmStub.systemPrompts[0] != chatRollingSummarySystemPrompt || llmStub.systemPrompts[1] != chatRollingSummarySystemPrompt {
		t.Fatalf("expected chatRollingSummarySystemPrompt on both passes")
	}
	if !strings.Contains(llmStub.prompts[1], "EXISTING SUMMARY:\n已确认决定：") {
		t.Fatalf("pass 2 must include pass 1 output as EXISTING SUMMARY:\n%s", llmStub.prompts[1])
	}
	if !strings.Contains(llmStub.prompts[1], "更正一下：保留底部提示条") {
		t.Fatalf("pass 2 must include the newer user correction:\n%s", llmStub.prompts[1])
	}
}
