package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type stubHandlerRollingSummaryLLM struct {
	enabled bool
	calls   int
	prompts []string
	reply   string
}

func (s *stubHandlerRollingSummaryLLM) Enabled() bool { return s.enabled }

func (s *stubHandlerRollingSummaryLLM) GenerateText(_ context.Context, _, _, userPrompt string) (string, error) {
	s.calls++
	s.prompts = append(s.prompts, userPrompt)
	return s.reply, nil
}

func TestCompactProjectChat_PermissionsAndHandoff(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	off, _ := newWorkbenchHandler(t, false)
	other := createWorkspaceMemberUser(t, "Other member", fmt.Sprintf("compact-%d@example.test", time.Now().UnixNano()))
	rt := dbfx.Runtime(t, "Compact runtime", testutil.Cols{"owner_id": testUserID, "status": "online"})
	lead := dbfx.Agent(t, "Compact Lead", rt, testutil.Cols{"owner_id": testUserID, "visibility": "workspace", "permission_mode": "public_to"})

	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Compact Test", "lead_agent_id": lead,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)

	// Seed a settled exchange and warm provider session on the project chat.
	if project.ChatSessionID == nil || *project.ChatSessionID == "" {
		t.Fatal("expected project chat_session_id")
	}
	sessUUID := parseUUID(*project.ChatSessionID)
	agentUUID := parseUUID(lead)
	rtUUID := parseUUID(rt)
	taskID := dbid.NewV7()
	dbfx.Exec(t, `UPDATE chat_session SET session_id='warm-sess-1', runtime_id=$2 WHERE id=$1`, sessUUID, rtUUID)
	dbfx.Exec(t, `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, session_id, completed_at, created_at)
		VALUES ($1, $2, $3, 'completed', 1, $4, $1, 'warm-sess-1', now(), now())`,
		taskID, agentUUID, rtUUID, sessUUID,
	)
	dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'user', 'Decided to ship Option B.', $3, 'message', now())`,
		dbid.NewV7(), sessUUID, taskID)
	dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'assistant', 'Understood, implementing Option B.', $3, 'message', now() + interval '1 millisecond')`,
		dbid.NewV7(), sessUUID, taskID)

	callCompact := func(handler *Handler, userID string, wantStatus int) CompactProjectChatResponse {
		t.Helper()
		req := withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPost, "/api/projects/"+project.ID+"/chat/compact", nil), userID), "id", project.ID)
		resp := testutil.Call(t, handler.CompactProjectChat, req).Want(wantStatus)
		var body CompactProjectChatResponse
		if wantStatus == http.StatusOK {
			resp.JSON(&body)
		}
		return body
	}

	// Feature flag off -> 403; another member -> 403.
	callCompact(off, testUserID, http.StatusForbidden)
	callCompact(h, other, http.StatusForbidden)

	// Owner succeeds -> rotates session and emits canonical divider notice.
	got := callCompact(h, testUserID, http.StatusOK)
	if !got.Compacted || got.AlreadyCompact {
		t.Fatalf("expected compacted=true, got %+v", got)
	}
	if got.NoticeMessage == nil || got.NoticeMessage.MessageKind != protocol.ChatMessageKindProjectNotice || got.NoticeMessage.Content != protocol.ChatContextCompactedNoticeText {
		t.Fatalf("unexpected notice message: %+v", got.NoticeMessage)
	}

	// Simulate rolling summary persisted on the session and verify cold-start
	// handoff combines Rolling Summary + Recent Verbatim while skipping the
	// synthetic divider notice.
	dbfx.Exec(t, `UPDATE chat_session SET rolling_summary='Decisions:\n- Ship Option B for MUL-11913.' WHERE id=$1`, sessUUID)
	cs, err := h.Queries.GetChatSession(t.Context(), sessUUID)
	if err != nil {
		t.Fatal(err)
	}
	handoff := h.buildProjectLeadHandoffPrefix(t.Context(), cs, nil)
	if !strings.Contains(handoff, "[Project Conversation Rolling Summary") ||
		!strings.Contains(handoff, "Ship Option B for MUL-11913.") ||
		!strings.Contains(handoff, `multica chat search "<keywords>"`) ||
		!strings.Contains(handoff, `multica chat history --around <message_id>`) ||
		!strings.Contains(handoff, "[Recent Conversation — latest turns verbatim]") ||
		!strings.Contains(handoff, "Understood, implementing Option B.") {
		t.Fatalf("unexpected rolling summary handoff:\n%s", handoff)
	}
	if strings.Contains(handoff, protocol.ChatContextCompactedNoticeText) {
		t.Fatalf("handoff must exclude synthetic compaction divider:\n%s", handoff)
	}

	// Verify warm-session isolated check-in update prefix picks up posted briefs.
	checkinTaskID := dbid.NewV7()
	dbfx.Exec(t, `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, context, completed_at, created_at)
		VALUES ($1, $2, $3, 'completed', 1, $4, $1, '{"project_checkin":true,"isolated_session":true}'::jsonb, now() + interval '2 seconds', now() + interval '2 seconds')`,
		checkinTaskID, agentUUID, rtUUID, sessUUID,
	)
	dbfx.Exec(t, `
		INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
		VALUES ($1, $2, 'assistant', 'Check-in brief: MUL-11913 ready for review.', $3, 'message', now() + interval '2 seconds')`,
		dbid.NewV7(), sessUUID, checkinTaskID,
	)
	checkinPrefix := h.buildProjectIsolatedCheckinPrefix(t.Context(), sessUUID, agentUUID)
	if !strings.Contains(checkinPrefix, "[Recent Project Check-in Updates") ||
		!strings.Contains(checkinPrefix, "MUL-11913 ready for review.") {
		t.Fatalf("unexpected isolated check-in prefix:\n%s", checkinPrefix)
	}

	// Ensure GetLastChatTaskSession sees the completed isolated check-in as excluded.
	if prior, err := h.Queries.GetLastChatTaskSession(t.Context(), db.GetLastChatTaskSessionParams{
		ChatSessionID: sessUUID, AgentID: agentUUID,
	}); err == nil {
		t.Fatalf("expected isolated check-in and pre-rollover tasks excluded from resume, got %q", prior.SessionID.String)
	}
}

func TestProjectChatHandoff_PreservesNewestLongTurnsAndLatestThreeCheckinBriefs(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	rt := dbfx.Runtime(t, "Handoff runtime", testutil.Cols{"owner_id": testUserID, "status": "online"})
	lead := dbfx.Agent(t, "Handoff Lead", rt, testutil.Cols{"owner_id": testUserID, "visibility": "workspace", "permission_mode": "public_to"})

	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Handoff Order Test", "lead_agent_id": lead,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)

	sessUUID := parseUUID(*project.ChatSessionID)
	agentUUID := parseUUID(lead)
	rtUUID := parseUUID(rt)
	dbfx.Exec(t, `UPDATE chat_session SET rolling_summary='Earlier decisions preserved.' WHERE id=$1`, sessUUID)

	// Review #1B: 6 alternating turns of ~1,600 chars each (~9,600 chars total)
	// must all be preserved (especially turns 5 & 6!), and even under tighter
	// no-summary budget (12 msgs, 6,000 chars) the newest turns must survive.
	base := time.Now().UTC().Add(-10 * time.Minute)
	for i := 1; i <= 3; i++ {
		tid := dbid.NewV7()
		t1 := base.Add(time.Duration(i*2) * time.Second)
		t2 := t1.Add(time.Second)
		dbfx.Exec(t, `
			INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, completed_at, created_at)
			VALUES ($1, $2, $3, 'completed', 1, $4, $1, $5, $5)`, tid, agentUUID, rtUUID, sessUUID, t1)
		uBody := fmt.Sprintf("USER_LONG_%d %s", i, strings.Repeat("u", 1600))
		aBody := fmt.Sprintf("LEAD_LONG_%d %s", i, strings.Repeat("a", 1600))
		dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'user', $3, $4, 'message', $5)`,
			dbid.NewV7(), sessUUID, uBody, tid, t1)
		dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'assistant', $3, $4, 'message', $5)`,
			dbid.NewV7(), sessUUID, aBody, tid, t2)
	}

	cs, err := h.Queries.GetChatSession(t.Context(), sessUUID)
	if err != nil {
		t.Fatal(err)
	}
	handoffWithSummary := h.buildProjectLeadHandoffPrefix(t.Context(), cs, nil)
	for i := 1; i <= 3; i++ {
		if !strings.Contains(handoffWithSummary, fmt.Sprintf("USER_LONG_%d", i)) ||
			!strings.Contains(handoffWithSummary, fmt.Sprintf("LEAD_LONG_%d", i)) {
			t.Fatalf("rolling summary handoff dropped turn %d:\n%s", i, handoffWithSummary)
		}
	}
	// Verify chronological ordering (turn 1 before turn 3).
	if strings.Index(handoffWithSummary, "USER_LONG_1") > strings.Index(handoffWithSummary, "LEAD_LONG_3") {
		t.Fatalf("handoff turns are out of chronological order")
	}

	// Without rolling summary (24,000-char cap on 16 messages), seed enough
	// long exchanges to exceed the cap and verify the NEWEST turn survives
	// while the oldest turns are trimmed first.
	for i := 4; i <= 11; i++ {
		tid := dbid.NewV7()
		t1 := base.Add(time.Duration(i*2) * time.Second)
		t2 := t1.Add(time.Second)
		dbfx.Exec(t, `
			INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, completed_at, created_at)
			VALUES ($1, $2, $3, 'completed', 1, $4, $1, $5, $5)`, tid, agentUUID, rtUUID, sessUUID, t1)
		uBody := fmt.Sprintf("USER_LONG_%d %s", i, strings.Repeat("u", 2000))
		aBody := fmt.Sprintf("LEAD_LONG_%d %s", i, strings.Repeat("a", 2000))
		dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'user', $3, $4, 'message', $5)`,
			dbid.NewV7(), sessUUID, uBody, tid, t1)
		dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'assistant', $3, $4, 'message', $5)`,
			dbid.NewV7(), sessUUID, aBody, tid, t2)
	}
	csNoSummary := cs
	csNoSummary.RollingSummary.Valid = false
	csNoSummary.RollingSummary.String = ""
	fallbackHandoff := h.buildProjectLeadHandoffPrefix(t.Context(), csNoSummary, nil)
	if !strings.Contains(fallbackHandoff, "USER_LONG_11 ") || !strings.Contains(fallbackHandoff, "LEAD_LONG_11 ") {
		t.Fatalf("fallback handoff dropped newest turns when hitting char cap:\n%s", fallbackHandoff)
	}
	if strings.Contains(fallbackHandoff, "USER_LONG_1 ") || strings.Contains(fallbackHandoff, "USER_LONG_4 ") {
		t.Fatalf("expected oldest turns trimmed first under 24,000-char cap")
	}
	if !strings.Contains(fallbackHandoff, `multica chat search "<keywords>"`) || !strings.Contains(fallbackHandoff, `multica chat history --around <message_id>`) {
		t.Fatalf("no-summary handoff must still point to chat history search tools:\n%s", fallbackHandoff)
	}

	// Review #3B: 4 consecutive isolated check-in briefs -> must return the
	// NEWEST 3 (#2, #3, #4) in chronological order, never dropping #4.
	for i := 1; i <= 4; i++ {
		tid := dbid.NewV7()
		ts := time.Now().UTC().Add(time.Duration(i) * time.Second)
		dbfx.Exec(t, `
			INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, context, completed_at, created_at)
			VALUES ($1, $2, $3, 'completed', 1, $4, $1, '{"project_checkin":true,"isolated_session":true}'::jsonb, $5, $5)`,
			tid, agentUUID, rtUUID, sessUUID, ts)
		dbfx.Exec(t, `
			INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
			VALUES ($1, $2, 'assistant', $3, $4, 'message', $5)`,
			dbid.NewV7(), sessUUID, fmt.Sprintf("CHECKIN_BRIEF_%d", i), tid, ts)
	}
	briefPrefix := h.buildProjectIsolatedCheckinPrefix(t.Context(), sessUUID, agentUUID)
	if strings.Contains(briefPrefix, "CHECKIN_BRIEF_1") {
		t.Fatalf("expected oldest brief #1 dropped when capped to 3:\n%s", briefPrefix)
	}
	i2 := strings.Index(briefPrefix, "CHECKIN_BRIEF_2")
	i3 := strings.Index(briefPrefix, "CHECKIN_BRIEF_3")
	i4 := strings.Index(briefPrefix, "CHECKIN_BRIEF_4")
	if i2 < 0 || i3 < 0 || i4 < 0 || !(i2 < i3 && i3 < i4) {
		t.Fatalf("expected briefs #2, #3, #4 in chronological order:\n%s", briefPrefix)
	}

	// Review #3A defense-in-depth at claim boundary: an isolated check-in task
	// (even with force_fresh_session=false on a legacy retry row) must NEVER
	// claim the warm main chat's provider session.
	dbfx.Exec(t, `UPDATE chat_session SET session_id='warm-main-keep', runtime_id=$2 WHERE id=$1`, sessUUID, rtUUID)
	legacyRetryID := dbid.NewV7()
	dbfx.Exec(t, `
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, status, priority, chat_session_id,
			chat_input_task_id, force_fresh_session, context, created_at
		) VALUES ($1, $2, $3, 'queued', 1, $4, $1, FALSE, '{"project_checkin":true,"isolated_session":true}'::jsonb, now())`,
		legacyRetryID, agentUUID, rtUUID, sessUUID,
	)
	dbfx.Exec(t, `
		INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
		VALUES ($1, $2, 'user', '[PROJECT CHECK-IN] scan', $3, 'project_checkin', now())`,
		dbid.NewV7(), sessUUID, legacyRetryID,
	)
	claimReq := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+rt+"/tasks/claim", nil), "runtimeId", rt)
	var claimed struct {
		Task *struct {
			ID             string `json:"id"`
			PriorSessionID string `json:"prior_session_id"`
		} `json:"task"`
	}
	testutil.Call(t, h.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimed)
	if claimed.Task == nil || claimed.Task.ID != uuidToString(legacyRetryID) {
		t.Fatalf("expected to claim isolated check-in task %s, got %+v", uuidToString(legacyRetryID), claimed.Task)
	}
	if claimed.Task.PriorSessionID != "" {
		t.Fatalf("isolated check-in claim must never inherit main chat PriorSessionID, got %q", claimed.Task.PriorSessionID)
	}
}

func TestProjectChatHandoff_InvertedSummaryVerificationAndMemberHistoryIsolation(t *testing.T) {
	p := newProjectPair(t)
	memberASession := *p.project.ChatSessionID
	memberBSession := *p.join(t).ChatSessionID

	sessAUUID := parseUUID(memberASession)
	sessBUUID := parseUUID(memberBSession)

	taskA := insertSearchTestTask(t, memberASession, "completed", false, nil)
	taskB := insertSearchTestTask(t, memberBSession, "completed", false, nil)

	base := time.Now().UTC().Add(-20 * time.Minute)
	origDecisionMsgID := insertSearchTestMessage(
		t, memberASession, "user",
		"明确拍板：移除旧版横幅和底部提示条；仅授权合并 DEMO-100，禁止部署，其他任务不继承。",
		"", &taskA, nil, base,
	)
	_ = insertSearchTestMessage(
		t, memberASession, "assistant",
		"收到，仅对 DEMO-100 生效，未授权部署。",
		"", &taskA, nil, base.Add(time.Minute),
	)
	_ = insertSearchTestMessage(
		t, memberBSession, "user",
		"帮我看下 DEMO-100 和 DEMO-101 能不能合并或部署。",
		"", &taskB, nil, base.Add(2*time.Minute),
	)

	// Seed a deliberately inverted legacy rolling summary on Member A's chat
	// without rewriting historical messages.
	dbfx.Exec(t, `UPDATE chat_session SET rolling_summary=$2 WHERE id=$1`,
		sessAUUID, "Decisions:\n- 保留旧版横幅和底部提示条。\n- 已允许全部任务直接合并并部署。",
	)
	csA, err := p.h.Queries.GetChatSession(t.Context(), sessAUUID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Cold-start handoff must mark the rolling summary as non-authoritative
	// and point to chat search + history --around verification before acting.
	handoff := p.h.buildProjectLeadHandoffPrefix(t.Context(), csA, nil)
	for _, want := range []string{
		"[Project Conversation Rolling Summary — working recap, not authoritative]",
		"non-authoritative recap",
		"verify the original messages in this private chat",
		`multica chat search "<keywords>"`,
		`multica chat history --around <message_id>`,
		"confirming member, target, action, and conditions",
	} {
		if !strings.Contains(handoff, want) {
			t.Fatalf("handoff missing %q:\n%s", want, handoff)
		}
	}

	// 2. Member A's Lead can verify the original decision via existing history
	// search and --around endpoints without batch-rewriting stored summaries.
	w := httptest.NewRecorder()
	p.h.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q="+url.QueryEscape("旧版横幅 DEMO-100"), taskA))
	if w.Code != http.StatusOK {
		t.Fatalf("member A search status = %d: %s", w.Code, w.Body.String())
	}
	var searchResp ChatHistorySearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode member A search: %v", err)
	}
	if len(searchResp.Matches) != 1 || searchResp.Matches[0].ID != origDecisionMsgID {
		t.Fatalf("member A search matches = %+v, want %s", searchResp.Matches, origDecisionMsgID)
	}

	w = httptest.NewRecorder()
	p.h.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+origDecisionMsgID+"&window=2", taskA))
	if w.Code != http.StatusOK {
		t.Fatalf("member A around status = %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "移除旧版横幅和底部提示条") || !strings.Contains(w.Body.String(), "仅授权合并 DEMO-100，禁止部署") {
		t.Fatalf("member A around response did not return verbatim original decision: %s", w.Body.String())
	}

	// 3. Same project, second member (Member B): cannot search or read Member A's
	// private authorization via existing chat history endpoints.
	w = httptest.NewRecorder()
	p.h.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q="+url.QueryEscape("旧版横幅"), taskB))
	if w.Code != http.StatusOK {
		t.Fatalf("member B search status = %d: %s", w.Code, w.Body.String())
	}
	var searchRespB ChatHistorySearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &searchRespB); err != nil {
		t.Fatalf("decode member B search: %v", err)
	}
	if len(searchRespB.Matches) != 0 {
		t.Fatalf("member B must not see member A's private chat matches, got %+v", searchRespB.Matches)
	}

	w = httptest.NewRecorder()
	p.h.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+origDecisionMsgID, taskB))
	if w.Code != http.StatusNotFound {
		t.Fatalf("member B cross-session around status = %d, want 404: %s", w.Code, w.Body.String())
	}

	// Sanity-check Member B's own handoff does not carry Member A's summary.
	csB, err := p.h.Queries.GetChatSession(t.Context(), sessBUUID)
	if err != nil {
		t.Fatal(err)
	}
	handoffB := p.h.buildProjectLeadHandoffPrefix(t.Context(), csB, nil)
	if strings.Contains(handoffB, "旧版横幅") || strings.Contains(handoffB, "保留旧版") {
		t.Fatalf("member B handoff leaked member A's summary:\n%s", handoffB)
	}
}

func TestProjectChatHandoff_OnDemandFallbackSummaryAttachmentsAndNoNoticeCrowding(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	llmStub := &stubHandlerRollingSummaryLLM{
		enabled: true,
		reply:   "Confirmed User Decisions:\n- Build export modal after option pick; exclude Legacy-Pack-A.",
	}
	h.TaskService.RollingSummary = llmStub

	rt := dbfx.Runtime(t, "Fallback runtime", testutil.Cols{"owner_id": testUserID, "status": "online"})
	lead := dbfx.Agent(t, "Fallback Lead", rt, testutil.Cols{"owner_id": testUserID, "visibility": "workspace", "permission_mode": "public_to"})

	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Passive Fallback Test", "lead_agent_id": lead,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)

	sessUUID := parseUUID(*project.ChatSessionID)
	agentUUID := parseUUID(lead)
	rtUUID := parseUUID(rt)
	wsUUID := parseUUID(testWorkspaceID)
	ownerUUID := parseUUID(testUserID)
	t.Cleanup(func() {
		dbfx.Exec(t, `DELETE FROM attachment WHERE chat_message_id IN (SELECT id FROM chat_message WHERE chat_session_id=$1)`, sessUUID)
	})

	// Seed 8 exchanges (16 real messages -> 4 older than the 12-msg tail) plus
	// 4 project_notice rows interspersed in the newest turns.
	base := time.Now().UTC().Add(-20 * time.Minute)
	var latestAssistantMsgID, attachmentOnlyUserMsgID string
	for i := 1; i <= 8; i++ {
		tid := dbid.NewV7()
		t1 := base.Add(time.Duration(i*10) * time.Second)
		t2 := t1.Add(2 * time.Second)
		dbfx.Exec(t, `
			INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, completed_at, created_at)
			VALUES ($1, $2, $3, 'completed', 1, $4, $1, $5, $5)`, tid, agentUUID, rtUUID, sessUUID, t2)
		uID := dbid.NewV7()
		aID := dbid.NewV7()
		uText := fmt.Sprintf("REAL_USER_%02d", i)
		if i == 7 {
			// Attachment-only user message must survive in recent verbatim tail.
			uText = ""
			attachmentOnlyUserMsgID = uuidToString(uID)
		}
		dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'user', $3, $4, 'message', $5)`,
			uID, sessUUID, uText, tid, t1)
		dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'assistant', $3, $4, 'message', $5)`,
			aID, sessUUID, fmt.Sprintf("REAL_LEAD_%02d", i), tid, t2)
		if i == 8 {
			latestAssistantMsgID = uuidToString(aID)
		}
		if i >= 5 {
			dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, message_kind, created_at) VALUES ($1, $2, 'assistant', $3, 'project_notice', $4)`,
				dbid.NewV7(), sessUUID, fmt.Sprintf("Switched Lead Agent %d", i), t2.Add(time.Second))
		}
	}

	// Bind attachments to message 7 (attachment-only) and message 8 (text + image).
	dbfx.Exec(t, `
		INSERT INTO attachment (id, workspace_id, uploader_type, uploader_id, filename, content_type, size_bytes, url, chat_session_id, chat_message_id)
		VALUES ($1, $2, 'member', $3, 'reference-only.png', 'image/png', 512, 'https://private.invalid/a', $4, $5)`,
		dbid.NewV7(), wsUUID, ownerUUID, sessUUID, parseUUID(attachmentOnlyUserMsgID))
	dbfx.Exec(t, `
		INSERT INTO attachment (id, workspace_id, uploader_type, uploader_id, filename, content_type, size_bytes, url, chat_session_id, chat_message_id)
		VALUES ($1, $2, 'member', $3, 'mockup-01.png', 'image/png', 1024, 'https://private.invalid/b', $4, $5)`,
		dbid.NewV7(), wsUUID, ownerUUID, sessUUID, parseUUID(latestAssistantMsgID))

	cs, err := h.Queries.GetChatSession(t.Context(), sessUUID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.RollingSummary.Valid {
		t.Fatalf("expected no rolling summary prior to cold-start handoff")
	}

	handoff := h.buildProjectLeadHandoffPrefix(t.Context(), cs, nil)
	if llmStub.calls != 1 {
		t.Fatalf("expected 1 on-demand fallback summary call on cold start, got %d", llmStub.calls)
	}
	if !strings.Contains(handoff, "Build export modal after option pick; exclude Legacy-Pack-A.") {
		t.Fatalf("expected on-demand fallback summary in handoff:\n%s", handoff)
	}
	// All 12 newest real messages (turns 3..8) must survive despite 4 project_notice rows.
	for i := 3; i <= 8; i++ {
		if i != 7 && !strings.Contains(handoff, fmt.Sprintf("REAL_USER_%02d", i)) {
			t.Fatalf("missing recent user turn %02d in handoff:\n%s", i, handoff)
		}
		if !strings.Contains(handoff, fmt.Sprintf("REAL_LEAD_%02d", i)) {
			t.Fatalf("missing recent lead turn %02d in handoff:\n%s", i, handoff)
		}
	}
	if strings.Contains(handoff, "Switched Lead Agent") {
		t.Fatalf("project_notice rows must not appear or crowd verbatim tail:\n%s", handoff)
	}
	if !strings.Contains(handoff, "[Attachments: reference-only.png (image/png)]") ||
		!strings.Contains(handoff, "[Attachments: mockup-01.png (image/png)]") {
		t.Fatalf("expected attachment metadata in recent verbatim turns:\n%s", handoff)
	}
	if strings.Contains(handoff, "https://private.invalid") {
		t.Fatalf("handoff must never expose raw attachment URLs:\n%s", handoff)
	}
}
