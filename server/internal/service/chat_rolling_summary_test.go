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
		pool.Exec(context.Background(), `DELETE FROM attachment WHERE chat_message_id IN (SELECT id FROM chat_message WHERE chat_session_id=$1)`, sid)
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

func TestCompleteTask_NormalTurnsNeverAutoSummarizeOrAutoRollover(t *testing.T) {
	// MUL-12506: normal Project main chat turns rely on the underlying
	// provider's warm session and native compaction. Even past the old 24-msg /
	// 40k-char / 400k-token thresholds, completing a turn must NOT invoke the
	// assist LLM, must NOT clear the warm session, and must NOT emit an
	// "Earlier context organized" divider.
	llmStub := &stubRollingSummaryLLM{enabled: true, reply: "Should never run on normal turn."}
	f := newRollingSummaryFixture(t, llmStub)

	for i := 1; i <= 14; i++ {
		f.addCompletedExchange(t,
			fmt.Sprintf("User turn %d %s", i, strings.Repeat("u", 2000)),
			fmt.Sprintf("Lead reply %d %s", i, strings.Repeat("a", 2000)),
			"prov-sess-1",
		)
	}

	// Complete a 15th turn through CompleteTask with high cumulative token usage.
	runTaskID := dbid.NewV7()
	f.fx.Exec(t, `
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, status, priority, chat_session_id,
			chat_input_task_id, session_id, started_at, created_at
		) VALUES ($1, $2, $3, 'running', 1, $4, $1, 'prov-sess-1', now(), now())`,
		runTaskID, f.agent, f.runtime, f.session,
	)
	f.fx.Exec(t, `
		INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
		VALUES ($1, $2, 'user', 'Pick option 01', $3, 'message', now())`,
		dbid.NewV7(), f.session, runTaskID,
	)
	f.fx.Exec(t, `INSERT INTO task_usage (task_id, provider, model, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens)
		VALUES ($1, 'claude', 'claude-sonnet', 50000, 600000, 0, 2000)`, runTaskID)

	if _, err := f.svc.CompleteTask(t.Context(), runTaskID, []byte(`{"output":"Dispatched option 01."}`), "prov-sess-1", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask failed: %v", err)
	}

	if llmStub.calls != 0 {
		t.Fatalf("normal turn must make 0 assist-LLM summary calls, got %d", llmStub.calls)
	}
	cs, err := f.svc.Queries.GetChatSession(t.Context(), f.session)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
		t.Fatalf("normal turn must keep warm session intact, got %+v", cs.SessionID)
	}
	if cs.SessionRolloverAt.Valid {
		t.Fatalf("normal turn must not stamp session_rollover_at")
	}
	if cs.RollingSummary.Valid && cs.RollingSummary.String != "" {
		t.Fatalf("normal turn must not write rolling_summary, got %q", cs.RollingSummary.String)
	}
	var noticeCount int
	if err := sharedTestPool(t).QueryRow(t.Context(),
		`SELECT COUNT(*) FROM chat_message WHERE chat_session_id=$1 AND message_kind='project_notice' AND content=$2`,
		f.session, protocol.ChatContextCompactedNoticeText,
	).Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 0 {
		t.Fatalf("normal turn must emit 0 compaction divider notices, got %d", noticeCount)
	}
}

func TestEnsureProjectChatFallbackSummary_ShortChatSkipsAndLongChatFoldsContiguouslyWithAttachments(t *testing.T) {
	llmStub := &stubRollingSummaryLLM{enabled: true, reply: "Merged fallback summary."}
	f := newRollingSummaryFixture(t, llmStub)

	// 6 exchanges = 12 settled messages (<= rollingSummaryKeepRecentMessages):
	// everything fits verbatim in the recent tail -> 0 LLM calls.
	for i := 1; i <= 6; i++ {
		f.addCompletedExchange(t, fmt.Sprintf("Short U%d", i), fmt.Sprintf("Short A%d", i), "prov-sess-1")
	}
	_, updated, err := f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session)
	if err != nil {
		t.Fatalf("EnsureProjectChatFallbackSummary on short chat failed: %v", err)
	}
	if updated || llmStub.calls != 0 {
		t.Fatalf("expected 0 LLM calls and updated=false for <=12 messages, got updated=%v calls=%d", updated, llmStub.calls)
	}

	// Attach a file to the very first user message and add 44 more exchanges
	// (100 settled messages total -> 88 older than the 12-message tail -> 2 batches: 80 + 8).
	var firstUserMsgID pgtype.UUID
	if err := sharedTestPool(t).QueryRow(t.Context(),
		`SELECT id FROM chat_message WHERE chat_session_id=$1 AND role='user' ORDER BY created_at ASC, id ASC LIMIT 1`,
		f.session,
	).Scan(&firstUserMsgID); err != nil {
		t.Fatal(err)
	}
	f.fx.Exec(t, `
		INSERT INTO attachment (id, workspace_id, uploader_type, uploader_id, filename, content_type, size_bytes, url, chat_session_id, chat_message_id)
		VALUES ($1, $2, 'member', $3, 'mockup-01.png', 'image/png', 1024, 'https://private.invalid/secret-token', $4, $5)`,
		dbid.NewV7(), f.ws, f.owner, f.session, firstUserMsgID,
	)
	for i := 7; i <= 50; i++ {
		f.addCompletedExchange(t,
			fmt.Sprintf("Backlog user %03d", i),
			fmt.Sprintf("Backlog reply %03d", i),
			"prov-sess-1",
		)
	}

	cs, updated, err := f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session)
	if err != nil {
		t.Fatalf("EnsureProjectChatFallbackSummary on 100-msg backlog failed: %v", err)
	}
	if !updated {
		t.Fatalf("expected updated=true on 100-msg backlog")
	}
	if llmStub.calls != 2 {
		t.Fatalf("expected 2 contiguous batches (80 + 8 = 88), got %d calls", llmStub.calls)
	}
	if !strings.Contains(llmStub.prompts[0], "[Attachments: mockup-01.png (image/png)]") {
		t.Fatalf("expected attachment metadata in summarizer prompt:\n%s", llmStub.prompts[0])
	}
	if strings.Contains(llmStub.prompts[0], "https://private.invalid") || strings.Contains(llmStub.prompts[0], "secret/key.png") {
		t.Fatalf("summarizer prompt must never leak attachment URL or storage key:\n%s", llmStub.prompts[0])
	}
	if !strings.Contains(llmStub.prompts[1], "Backlog reply 044") || strings.Contains(llmStub.prompts[1], "Backlog user 045") {
		t.Fatalf("second batch should end at message 88 (reply 044) and leave 89..100 verbatim:\n%s", llmStub.prompts[1])
	}
	if !cs.RollingSummary.Valid || cs.RollingSummary.String != "Merged fallback summary." {
		t.Fatalf("expected refreshed rolling_summary, got %+v", cs.RollingSummary)
	}
	// EnsureProjectChatFallbackSummary itself must NOT rotate a warm session.
	if !cs.SessionID.Valid || cs.SessionID.String != "prov-sess-1" {
		t.Fatalf("fallback summary catch-up must not clear session_id, got %+v", cs.SessionID)
	}

	// Second immediate call must make 0 additional LLM calls.
	_, updated2, err := f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session)
	if err != nil {
		t.Fatalf("second EnsureProjectChatFallbackSummary failed: %v", err)
	}
	if updated2 || llmStub.calls != 2 {
		t.Fatalf("expected no-op on already-caught-up session, got updated=%v calls=%d", updated2, llmStub.calls)
	}

	// Partial failure on a multi-batch backlog (batch 1 succeeds and persists,
	// batch 2 fails/times out) must still return the persisted batch-1 summary
	// alongside the error so callers never drop committed progress.
	partialLLM := &stubRollingSummaryLLM{
		enabled: true,
		reply:   "Batch 1 persisted summary.",
	}
	partialLLM.onCall = func(call int) {
		if call == 2 {
			partialLLM.err = context.DeadlineExceeded
		}
	}
	fPartial := newRollingSummaryFixture(t, partialLLM)
	for i := 1; i <= 50; i++ {
		fPartial.addCompletedExchange(t, fmt.Sprintf("P-U%03d", i), fmt.Sprintf("P-A%03d", i), "prov-sess-1")
	}
	partialCS, partialUpdated, partialErr := fPartial.svc.EnsureProjectChatFallbackSummary(t.Context(), fPartial.session)
	if !errors.Is(partialErr, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on batch 2, got %v", partialErr)
	}
	if !partialUpdated || partialCS.RollingSummary.String != "Batch 1 persisted summary." {
		t.Fatalf("expected persisted batch-1 summary returned despite batch-2 timeout, got updated=%v summary=%+v", partialUpdated, partialCS.RollingSummary)
	}
}

func TestEnsureProjectChatFallbackSummary_DeduplicatesConcurrentWaiter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	llmStub := &stubRollingSummaryLLM{
		enabled: true,
		reply:   "Single-flight summary.",
		onCall: func(call int) {
			if call == 1 {
				close(started)
				<-release
			}
		},
	}
	f := newRollingSummaryFixture(t, llmStub)
	for i := 1; i <= 8; i++ {
		f.addCompletedExchange(t, fmt.Sprintf("U%d", i), fmt.Sprintf("A%d", i), "prov-sess-1")
	}

	// Start async pre-warm (simulating post-overflow FailTask) and wait until
	// the LLM call is in flight.
	f.svc.PrepareProjectChatFallbackSummaryAsync(f.session)
	<-started

	// Concurrent cold-start claim calls EnsureProjectChatFallbackSummary; it
	// must wait for the in-flight pass instead of issuing a second LLM call.
	done := make(chan struct{})
	var gotCS db.ChatSession
	var gotUpdated bool
	var gotErr error
	go func() {
		defer close(done)
		gotCS, gotUpdated, gotErr = f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session)
	}()

	time.Sleep(50 * time.Millisecond)
	close(release)
	<-done

	if gotErr != nil {
		t.Fatalf("concurrent EnsureProjectChatFallbackSummary failed: %v", gotErr)
	}
	if !gotUpdated || gotCS.RollingSummary.String != "Single-flight summary." {
		t.Fatalf("expected waiter to receive freshly persisted summary, got updated=%v summary=%+v", gotUpdated, gotCS.RollingSummary)
	}
	if llmStub.calls != 1 {
		t.Fatalf("expected exactly 1 LLM call across async pre-warm + waiter, got %d", llmStub.calls)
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

func TestCompactProjectChat_DegradesCleanlyWithoutLLMAndPreservesSessionOnLLMError(t *testing.T) {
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

	// Clicking Organize context a second time with no LLM and no new messages
	// must return AlreadyCompact and never emit a second divider.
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

	// LLM failure during manual compact on a >12-message chat must fail closed
	// with ErrProjectChatSummaryIncomplete and keep the live session intact.
	failLLM := &stubRollingSummaryLLM{enabled: true, err: errors.New("upstream 503")}
	f2 := newRollingSummaryFixture(t, failLLM)
	for i := 1; i <= 8; i++ {
		f2.addCompletedExchange(t, fmt.Sprintf("U%d", i), fmt.Sprintf("A%d", i), "prov-sess-1")
	}
	if _, err := f2.svc.CompactProjectChat(t.Context(), f2.session); !errors.Is(err, ErrProjectChatSummaryIncomplete) {
		t.Fatalf("manual compact must fail closed with ErrProjectChatSummaryIncomplete when older turns fail to summarize, got %v", err)
	}
	cs2After, _ := f2.svc.Queries.GetChatSession(t.Context(), f2.session)
	if !cs2After.SessionID.Valid || cs2After.SessionID.String != "prov-sess-1" {
		t.Fatalf("manual compact failure must preserve healthy session, got %+v", cs2After.SessionID)
	}
}

func TestContextOverflowStampsRolloverCutoffAndPreWarmsFallbackSummary(t *testing.T) {
	summaryDone := make(chan struct{})
	llmStub := &stubRollingSummaryLLM{
		enabled: true,
		reply:   "Pre-warmed overflow summary.",
		onCall: func(call int) {
			if call == 1 {
				close(summaryDone)
			}
		},
	}
	f := newRollingSummaryFixture(t, llmStub)

	// Earlier healthy exchanges (8 exchanges = 16 messages > 12-message tail).
	for i := 1; i <= 8; i++ {
		f.addCompletedExchange(t, fmt.Sprintf("Old turn %d", i), fmt.Sprintf("Old reply %d", i), "prov-sess-old")
	}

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

	// Wait for the detached post-overflow fallback summary pre-warm to finish.
	select {
	case <-summaryDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected FailTask(context_overflow) to pre-warm fallback summary")
	}
	// Coordinate via EnsureProjectChatFallbackSummary to observe the persisted row.
	cs, _, err := f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session)
	if err != nil {
		t.Fatalf("EnsureProjectChatFallbackSummary after overflow failed: %v", err)
	}
	if !cs.RollingSummary.Valid || cs.RollingSummary.String != "Pre-warmed overflow summary." {
		t.Fatalf("expected pre-warmed summary persisted after context_overflow, got %+v", cs.RollingSummary)
	}
	if llmStub.calls != 1 {
		t.Fatalf("expected 1 LLM call across overflow pre-warm + follow-up check, got %d", llmStub.calls)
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

	// Trigger check-in: must enqueue with force_fresh_session=true and isolated_session=true,
	// and pre-warm the fallback summary asynchronously when older turns exist.
	checkinSummaryDone := make(chan struct{})
	checkinLLM := &stubRollingSummaryLLM{
		enabled: true,
		reply:   "Pre-warmed check-in summary.",
		onCall: func(call int) {
			if call == 1 {
				close(checkinSummaryDone)
			}
		},
	}
	f.Tasks.RollingSummary = checkinLLM
	baseClock := time.Now().UTC().Add(-20 * time.Minute)
	for i := 1; i <= 8; i++ {
		tid := dbid.NewV7()
		t1 := baseClock.Add(time.Duration(i*2) * time.Second)
		t2 := t1.Add(time.Second)
		f.fx.Exec(t, `
			INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, session_id, completed_at, created_at)
			VALUES ($1, $2, $3, 'completed', 1, $4, $1, 'warm-main-sess', $5, $5)`, tid, agentID, f.runtime, f.session, t2)
		f.fx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'user', $3, $4, 'message', $5)`,
			dbid.NewV7(), f.session, fmt.Sprintf("Checkin old U%d", i), tid, t1)
		f.fx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'assistant', $3, $4, 'message', $5)`,
			dbid.NewV7(), f.session, fmt.Sprintf("Checkin old A%d", i), tid, t2)
	}
	f.check(t, true, "running")
	select {
	case <-checkinSummaryDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected isolated check-in enqueue to trigger background fallback summary pre-warm")
	}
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

func TestIsolatedProjectCheckinRetryPreservesForceFreshSession(t *testing.T) {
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

func TestManualCompact_RecheckCoverageUnderLockAfterConcurrentTurn(t *testing.T) {
	// If a new exchange completes while manual compact's LLM call is in flight,
	// >12 settled messages now sit after the summary cursor. Manual compact
	// must re-check coverage under the lock and keep the live session intact.
	var f *rollingSummaryFixture
	llmStub := &stubRollingSummaryLLM{
		enabled: true,
		reply:   "Summary of turns 1..6.",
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
		t.Fatalf("manual compact must preserve live session when >12 messages remain uncovered after lock, got %+v", cs.SessionID)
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
}

func TestChatRollingSummaryPromptContractAndTwoPassFolding(t *testing.T) {
	for _, want := range []string{
		"NOT an authoritative record",
		"Confirmed User Decisions & Authorizations",
		"Lead Suggestions / Unconfirmed Proposals",
		"Open Items & Uncertainties",
		"Never downgrade an already-confirmed user delivery goal",
		"NEVER fabricate unstated denials or prohibitions",
		`never flip "remove" vs "keep"`,
		`"optional / for reference" vs "must follow"`,
		`"approved implementation" vs "approved merge / deploy"`,
		"Latest explicit user correction supersedes older conclusions",
		"Never generalize one-off feedback",
		"cancelled plans, and excluded/legacy assets",
	} {
		if !strings.Contains(chatRollingSummarySystemPrompt, want) {
			t.Fatalf("chatRollingSummarySystemPrompt missing %q:\n%s", want, chatRollingSummarySystemPrompt)
		}
	}

	// Verify attachment metadata formatting sanitizes newlines/brackets, omits
	// URLs/keys, and caps long lists cleanly.
	meta := FormatChatMessageAttachmentMetadata([]db.Attachment{
		{Filename: "mockup-01\n[injected].png", ContentType: "image/png", Url: "https://secret.invalid/x"},
		{Filename: "spec.pdf", ContentType: "application/pdf"},
	})
	if meta != "[Attachments: mockup-01 (injected).png (image/png), spec.pdf (application/pdf)]" {
		t.Fatalf("unexpected attachment metadata: %q", meta)
	}
	many := make([]db.Attachment, 12)
	for i := range many {
		many[i] = db.Attachment{Filename: fmt.Sprintf("f%d.png", i+1), ContentType: "image/png"}
	}
	if got := FormatChatMessageAttachmentMetadata(many); !strings.Contains(got, "+2 more]") {
		t.Fatalf("expected capped attachment metadata suffix, got %q", got)
	}

	ts1 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ts2 := time.Date(2026, 12, 26, 10, 5, 0, 0, time.UTC)
	msg1ID := dbid.NewV7()
	prompt := buildRollingSummaryPrompt("Existing recap", []db.ListSettledChatMessagesAfterCursorRow{
		{ID: msg1ID, Role: "user", Content: "Remove the legacy banner widget; approved implementation only, do not merge.", MessageKind: protocol.ChatMessageKindMessage, CreatedAt: pgtype.Timestamptz{Time: ts1, Valid: true}},
		{ID: dbid.NewV7(), Role: "assistant", Content: "Suggestion: we could also reference DEMO-201 as an optional example.", MessageKind: protocol.ChatMessageKindMessage, CreatedAt: pgtype.Timestamptz{Time: ts2, Valid: true}},
	}, map[pgtype.UUID][]db.Attachment{
		msg1ID: {{Filename: "banner-v1.png", ContentType: "image/png"}},
	})
	for _, want := range []string{
		"EXISTING SUMMARY:\nExisting recap",
		"NEW MESSAGES (chronological, oldest first):",
		"[User | 2026-12-26 10:00 UTC]",
		"[Attachments: banner-v1.png (image/png)]",
		"[Lead Agent | 2026-12-26 10:05 UTC]",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildRollingSummaryPrompt missing %q:\n%s", want, prompt)
		}
	}

	// Verify two sequential on-demand fallback passes feed pass 1's summary
	// into EXISTING SUMMARY for pass 2 along with newer corrections.
	llmStub := &stubRollingSummaryLLM{
		enabled: true,
		replies: []string{
			"已确认决定：\n- 移除旧版横幅和底部提示条。\n- DEMO-200 仅同意实现，未允许合并。\n主管建议：\n- 可参考 DEMO-201 的旧方案（非必须照做）。",
			"已确认决定：\n- 保留底部提示条（用户更正替代旧决定）；仍移除旧版横幅。\n- DEMO-200 仅同意实现，未允许合并。\n主管建议：\n- 可参考 DEMO-201 的旧方案（非必须照做）。",
		},
	}
	f := newRollingSummaryFixture(t, llmStub)

	// Pass 1: 8 exchanges (16 msgs) -> folds first 4 messages (exchanges 1-2), keeping 12 verbatim.
	f.addCompletedExchange(t, "决定移除旧版横幅和底部提示条；DEMO-200 同意实现，不允许合并。", "收到。建议：可以参考 DEMO-201 的旧方案，不要求照做。", "prov-sess-1")
	for i := 2; i <= 8; i++ {
		f.addCompletedExchange(t, fmt.Sprintf("Follow-up %d", i), fmt.Sprintf("Ack %d", i), "prov-sess-1")
	}
	if _, updated, err := f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session); err != nil || !updated {
		t.Fatalf("pass 1 failed: updated=%v err=%v", updated, err)
	}
	if llmStub.calls != 1 {
		t.Fatalf("expected 1 LLM call after pass 1, got %d", llmStub.calls)
	}

	// Pass 2: add user correction + 6 more exchanges so the correction enters the foldable window.
	f.addCompletedExchange(t, "更正一下：保留底部提示条，旧版横幅仍然移除。", "已更新：保留底部提示条，移除旧版横幅。", "prov-sess-1")
	for i := 10; i <= 15; i++ {
		f.addCompletedExchange(t, fmt.Sprintf("Later turn %d", i), fmt.Sprintf("Later reply %d", i), "prov-sess-1")
	}
	if _, updated, err := f.svc.EnsureProjectChatFallbackSummary(t.Context(), f.session); err != nil || !updated {
		t.Fatalf("pass 2 failed: updated=%v err=%v", updated, err)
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
