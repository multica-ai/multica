package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestParseChatSearchTokensAndEscapeLike(t *testing.T) {
	tokens := parseChatSearchTokens("  MUL-8401   幂等  mul-8401  5%  webhook_retry_queue  a\\b  extra1 extra2 ", maxChatSearchTokens)
	want := []string{"MUL-8401", "幂等", "5%", "webhook_retry_queue", `a\b`, "extra1"}
	if len(tokens) != len(want) {
		t.Fatalf("tokens = %q, want %q", tokens, want)
	}
	for i := range want {
		if tokens[i] != want[i] {
			t.Errorf("tokens[%d] = %q, want %q", i, tokens[i], want[i])
		}
	}
	if got := escapeChatSearchLike(`50% of webhook_retry\queue`); got != `50\% of webhook\_retry\\queue` {
		t.Fatalf("escapeChatSearchLike = %q", got)
	}
}

func TestExtractSearchSnippetCentersMatchAndRespectsUTF8(t *testing.T) {
	prefix := strings.Repeat("前期排障日志内容背景说明。", 45)
	needle := "核心决策：STORAGE_FALLBACK_READONLY 默认关闭"
	suffix := strings.Repeat("后续跟进记录。", 30)
	full := prefix + needle + suffix

	snippet := extractSearchSnippet(full, []string{"storage_fallback_readonly"}, 120)
	if !utf8.ValidString(snippet) {
		t.Fatalf("snippet is invalid UTF-8: %q", snippet)
	}
	if !strings.Contains(snippet, "STORAGE_FALLBACK_READONLY") {
		t.Fatalf("snippet did not center on match: %q", snippet)
	}
	if !strings.HasPrefix(snippet, "…") || !strings.HasSuffix(snippet, "…") {
		t.Fatalf("expected leading and trailing ellipsis for centered mid-message snippet: %q", snippet)
	}
	if got := utf8.RuneCountInString(snippet); got > 122 {
		t.Fatalf("snippet rune length = %d, want <= 122", got)
	}
}

func TestBuildAroundWindowMessagesSymmetricContiguousBudget(t *testing.T) {
	mk := func(id string, content string, sec int) db.ChatMessage {
		return db.ChatMessage{
			ID:        util.MustParseUUID(id),
			Role:      "user",
			Content:   content,
			CreatedAt: pgtype.Timestamptz{Time: time.Unix(int64(sec), 0).UTC(), Valid: true},
		}
	}
	anchor := mk(uuid.NewString(), strings.Repeat("A", 120), 50)
	beforeDesc := []db.ChatMessage{
		mk(uuid.NewString(), strings.Repeat("B", 40), 40), // nearest before: fits
		mk(uuid.NewString(), strings.Repeat("C", 80), 30), // 2nd before: exceeds budget -> blocks before side
		mk(uuid.NewString(), "D", 20),                     // 3rd before: even though tiny, must NOT skip C and create a hole
	}
	afterAsc := []db.ChatMessage{
		mk(uuid.NewString(), strings.Repeat("E", 40), 60), // nearest after: fits
		mk(uuid.NewString(), strings.Repeat("F", 10), 70), // 2nd after: fits
	}

	got, truncated := buildAroundWindowMessages(anchor, beforeDesc, afterAsc, 100, 100, 200)
	if !truncated {
		t.Fatal("expected truncated=true when anchor and before side hit caps")
	}
	// Expected contiguous chronological order: B (40), anchor (100+…=101), E (40), F (10) -> total 191 <= 200.
	if len(got) != 4 {
		t.Fatalf("len(got) = %d, want 4: %+v", len(got), got)
	}
	if got[0].ID != uuidToString(beforeDesc[0].ID) ||
		got[1].ID != uuidToString(anchor.ID) ||
		got[2].ID != uuidToString(afterAsc[0].ID) ||
		got[3].ID != uuidToString(afterAsc[1].ID) {
		t.Fatalf("unexpected window order/ids: %+v", got)
	}
}

func insertSearchTestMessage(t *testing.T, sessionID, role, content, kind string, taskID *string, rev *int64, createdAt time.Time) string {
	t.Helper()
	if kind == "" {
		kind = protocol.ChatMessageKindMessage
	}
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO chat_message (chat_session_id, role, content, message_kind, task_id, channel_context_revision, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, sessionID, role, content, kind, taskID, rev, createdAt).Scan(&id); err != nil {
		t.Fatalf("insert chat_message: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM chat_message WHERE id = $1`, id)
	})
	return id
}

func insertSearchTestTask(t *testing.T, sessionID, status string, isolated bool, rev *int64) string {
	t.Helper()
	agentID := createHandlerTestAgent(t, "ChatSearchAgent-"+uuid.NewString(), []byte("[]"))
	runtimeID := handlerTestRuntimeID(t)
	ctxJSON := []byte(`{}`)
	if isolated {
		ctxJSON = []byte(`{"isolated_session":true,"project_checkin":true}`)
	}
	var taskID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority, chat_session_id, context, channel_context_revision)
		VALUES ($1, $2, $3, 0, $4, $5::jsonb, $6)
		RETURNING id
	`, agentID, runtimeID, status, sessionID, string(ctxJSON), rev).Scan(&taskID); err != nil {
		t.Fatalf("insert agent_task_queue: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTaskByID, taskID)
	})
	return taskID
}

func TestSearchChatHistory_MultiTermCJKWildcardsAndCheckinDemotion(t *testing.T) {
	if testHandler == nil {
		t.Skip("requires test database")
	}
	agentID := createHandlerTestAgent(t, "SearchMainAgent-"+uuid.NewString(), []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	otherSessionID := createHandlerTestChatSession(t, agentID)

	callerTaskID := insertSearchTestTask(t, sessionID, "completed", false, nil)
	checkinTaskID := insertSearchTestTask(t, sessionID, "completed", true, nil)

	base := time.Now().UTC().Add(-10 * time.Minute)
	m1 := insertSearchTestMessage(t, sessionID, "user", "前期拍板：MUL-8401 负责 v2 幂等键校验，首批灰度严格 5%，使用 webhook_retry_queue 表。", "", &callerTaskID, nil, base)
	_ = insertSearchTestMessage(t, sessionID, "assistant", "收到，记住 500 毫秒超时和 webhookXretryXqueue 对比测试。", "", &callerTaskID, nil, base.Add(1*time.Minute))
	// Newer automated check-in also mentions MUL-8401 + 幂等, plus a check-in-only token ENG-912.
	mCheckin := insertSearchTestMessage(t, sessionID, "assistant", "定时巡检简报：MUL-8401 幂等验证绿色；ENG-912 阻塞待确认。", "", &checkinTaskID, nil, base.Add(2*time.Minute))
	// Synthetic compaction divider & channel_command must be excluded.
	_ = insertSearchTestMessage(t, sessionID, "assistant", protocol.ChatContextCompactedNoticeText, protocol.ChatMessageKindProjectNotice, nil, nil, base.Add(3*time.Minute))
	_ = insertSearchTestMessage(t, sessionID, "user", "MUL-8401 幂等 secret command", "channel_command", nil, nil, base.Add(4*time.Minute))
	// Another session's message must never be visible.
	otherMsgID := insertSearchTestMessage(t, otherSessionID, "user", "MUL-8401 幂等 leaked from other session", "", nil, nil, base.Add(5*time.Minute))

	// 1. Multi-term CJK + ASCII search: interactive match ranks BEFORE newer check-in match.
	w := httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q="+url.QueryEscape("MUL-8401 幂等"), callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp ChatHistorySearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 2 {
		t.Fatalf("matches = %d, want 2: %+v", len(resp.Matches), resp.Matches)
	}
	if resp.Matches[0].ID != m1 || resp.Matches[0].IsCheckin {
		t.Fatalf("expected interactive message first, got %+v", resp.Matches[0])
	}
	if resp.Matches[1].ID != mCheckin || !resp.Matches[1].IsCheckin {
		t.Fatalf("expected demoted check-in second, got %+v", resp.Matches[1])
	}
	if resp.Hint == "" {
		t.Error("expected follow-up --around hint when matches exist")
	}

	// 2. exclude_checkins=true omits automated check-in briefs.
	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q="+url.QueryEscape("MUL-8401 幂等")+"&exclude_checkins=true", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	resp = ChatHistorySearchResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 1 || resp.Matches[0].ID != m1 {
		t.Fatalf("exclude_checkins matches = %+v, want only %s", resp.Matches, m1)
	}

	// 3. Check-in-only keyword still surfaces by default (demoted, not blind).
	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=ENG-912", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp = ChatHistorySearchResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 1 || resp.Matches[0].ID != mCheckin || !resp.Matches[0].IsCheckin {
		t.Fatalf("check-in-only search = %+v, want %s", resp.Matches, mCheckin)
	}

	// 4. Literal '%' and '_' escaping: "5%" must NOT match "500"; "webhook_retry_queue" must NOT match "webhookXretryXqueue".
	for _, q := range []string{"5%", "webhook_retry_queue"} {
		w = httptest.NewRecorder()
		testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q="+url.QueryEscape(q), callerTaskID))
		if w.Code != http.StatusOK {
			t.Fatalf("q=%q status = %d", q, w.Code)
		}
		resp = ChatHistorySearchResponse{}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Matches) != 1 || resp.Matches[0].ID != m1 {
			t.Fatalf("q=%q matches = %+v, want only %s", q, resp.Matches, m1)
		}
	}

	// 5. Cross-session --around fails closed with 404.
	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+otherMsgID, callerTaskID))
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-session around status = %d, want 404: %s", w.Code, w.Body.String())
	}

	// 6. Auth & validation checks.
	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, newRequest("GET", "/api/chat/history/search?q=test", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-task token status = %d, want 403", w.Code)
	}
	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=+++", callerTaskID))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty query status = %d, want 400", w.Code)
	}
}

func TestGetChatHistoryAround_WindowAndValidation(t *testing.T) {
	if testHandler == nil {
		t.Skip("requires test database")
	}
	agentID := createHandlerTestAgent(t, "AroundAgent-"+uuid.NewString(), []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)
	callerTaskID := insertSearchTestTask(t, sessionID, "completed", false, nil)
	runningTaskID := insertSearchTestTask(t, sessionID, "running", false, nil)
	queuedFutureTaskID := insertSearchTestTask(t, sessionID, "queued", false, nil)

	base := time.Now().UTC().Add(-10 * time.Minute)
	ids := make([]string, 7)
	for i := range ids {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		ids[i] = insertSearchTestMessage(t, sessionID, role, "turn-"+string(rune('0'+i)), "", &callerTaskID, nil, base.Add(time.Duration(i)*time.Minute))
	}
	// Insert a compaction notice right after ids[3] and a queued future message behind running head.
	_ = insertSearchTestMessage(t, sessionID, "assistant", protocol.ChatContextCompactedNoticeText, protocol.ChatMessageKindProjectNotice, nil, nil, base.Add(3*time.Minute+30*time.Second))
	_ = insertSearchTestMessage(t, sessionID, "user", "active turn", "", &runningTaskID, nil, base.Add(8*time.Minute))
	queuedFutureMsgID := insertSearchTestMessage(t, sessionID, "user", "queued future turn hidden", "", &queuedFutureTaskID, nil, base.Add(9*time.Minute))

	// Request window=2 around ids[3] -> expect chronological ids[1], ids[2], ids[3], ids[4], ids[5] (notice skipped).
	w := httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+ids[3]+"&window=2", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp ChatChannelHistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.AnchorID != ids[3] {
		t.Fatalf("anchor_id = %q, want %q", resp.AnchorID, ids[3])
	}
	wantIDs := []string{ids[1], ids[2], ids[3], ids[4], ids[5]}
	if len(resp.Messages) != len(wantIDs) {
		t.Fatalf("len(messages) = %d, want %d: %+v", len(resp.Messages), len(wantIDs), resp.Messages)
	}
	for i, wantID := range wantIDs {
		if resp.Messages[i].ID != wantID {
			t.Errorf("messages[%d].ID = %q, want %q", i, resp.Messages[i].ID, wantID)
		}
	}

	// Queued future user turn behind running head is hidden from both search and --around.
	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=queued+future", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("search status = %d", w.Code)
	}
	var sResp ChatHistorySearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &sResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(sResp.Matches) != 0 {
		t.Fatalf("expected queued future user message hidden from search, got %+v", sResp.Matches)
	}
	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+queuedFutureMsgID, callerTaskID))
	if w.Code != http.StatusNotFound {
		t.Fatalf("queued future around status = %d, want 404", w.Code)
	}

	// Combining around + before or passing invalid UUID returns 400.
	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+ids[3]+"&before=foo", callerTaskID))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("around+before status = %d, want 400", w.Code)
	}
	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around=not-a-uuid", callerTaskID))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid around uuid status = %d, want 400", w.Code)
	}
}

func TestSearchAndAround_ChannelContextRevisionIsolation(t *testing.T) {
	if testHandler == nil {
		t.Skip("requires test database")
	}
	agentID := createHandlerTestAgent(t, "RevIsolationAgent-"+uuid.NewString(), []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)

	// Seed channel context generations 1 and 2 so chatHistorySession accepts pinned revision 2.
	for _, rev := range []int64{1, 2} {
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO channel_chat_context_generation (chat_session_id, revision, history_start_message_id, history_end_message_id, history_boundary_pending)
			VALUES ($1, $2, '', '', FALSE)
		`, sessionID, rev); err != nil {
			t.Fatalf("insert generation %d: %v", rev, err)
		}
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM channel_chat_context_generation WHERE chat_session_id = $1`, sessionID)
	})

	rev1 := int64(1)
	rev2 := int64(2)
	taskRev1 := insertSearchTestTask(t, sessionID, "completed", false, &rev1)
	taskRev2 := insertSearchTestTask(t, sessionID, "completed", false, &rev2)

	base := time.Now().UTC().Add(-5 * time.Minute)
	rev1Msg := insertSearchTestMessage(t, sessionID, "user", "shared-token only in rev1", "", &taskRev1, &rev1, base)
	rev2Msg := insertSearchTestMessage(t, sessionID, "user", "shared-token visible in rev2", "", &taskRev2, &rev2, base.Add(1*time.Minute))

	w := httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=shared-token", taskRev2))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp ChatHistorySearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 1 || resp.Matches[0].ID != rev2Msg {
		t.Fatalf("rev2 search leaked rev1: %+v", resp.Matches)
	}

	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+rev1Msg, taskRev2))
	if w.Code != http.StatusNotFound {
		t.Fatalf("rev2 around rev1 status = %d, want 404", w.Code)
	}

	// Same revision 2: a running turn must NOT see a queued next user turn in
	// search, in --around neighbors, or via direct --around lookup.
	runningRev2Task := insertSearchTestTask(t, sessionID, "running", false, &rev2)
	queuedRev2Task := insertSearchTestTask(t, sessionID, "queued", false, &rev2)
	runningRev2Msg := insertSearchTestMessage(t, sessionID, "user", "rev2-running-turn shared-token", "", &runningRev2Task, &rev2, base.Add(2*time.Minute))
	queuedRev2Msg := insertSearchTestMessage(t, sessionID, "user", "rev2-queued-future-turn shared-token", "", &queuedRev2Task, &rev2, base.Add(3*time.Minute))

	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=rev2-queued-future-turn", runningRev2Task))
	if w.Code != http.StatusOK {
		t.Fatalf("rev2 running search status = %d, want 200", w.Code)
	}
	resp = ChatHistorySearchResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 0 {
		t.Fatalf("rev2 running task leaked queued future turn in search: %+v", resp.Matches)
	}

	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+runningRev2Msg+"&window=4", runningRev2Task))
	if w.Code != http.StatusOK {
		t.Fatalf("rev2 around running msg status = %d, want 200", w.Code)
	}
	var aroundResp ChatChannelHistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &aroundResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, m := range aroundResp.Messages {
		if m.ID == queuedRev2Msg {
			t.Fatalf("rev2 around running msg leaked queued future turn %s: %+v", queuedRev2Msg, aroundResp.Messages)
		}
	}

	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+queuedRev2Msg, runningRev2Task))
	if w.Code != http.StatusNotFound {
		t.Fatalf("rev2 direct around queued future turn status = %d, want 404", w.Code)
	}
}

func insertSearchTestTaskWithContext(t *testing.T, sessionID, status, ctxJSON string) string {
	t.Helper()
	agentID := createHandlerTestAgent(t, "ChatSearchCtxAgent-"+uuid.NewString(), []byte("[]"))
	runtimeID := handlerTestRuntimeID(t)
	var taskID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority, chat_session_id, context)
		VALUES ($1, $2, $3, 0, $4, $5::jsonb)
		RETURNING id
	`, agentID, runtimeID, status, sessionID, ctxJSON).Scan(&taskID); err != nil {
		t.Fatalf("insert agent_task_queue: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteTaskByID, taskID)
	})
	return taskID
}

func TestSearchAndAround_ExcludesHiddenInputsAndDemotesAutopilotCheckins(t *testing.T) {
	if testHandler == nil {
		t.Skip("requires test database")
	}
	agentID := createHandlerTestAgent(t, "HiddenInputAgent-"+uuid.NewString(), []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)

	callerTaskID := insertSearchTestTask(t, sessionID, "completed", false, nil)
	// Autopilot chat_turn check-in carries autopilot_chat_turn=true with NO isolated_session flag.
	autopilotTaskID := insertSearchTestTaskWithContext(t, sessionID, "completed", `{"autopilot_chat_turn":true,"autopilot_id":"ap-1","project_id":"proj-1"}`)
	// Manual project check-in carries project_checkin=true with NO isolated_session flag.
	manualCheckinTaskID := insertSearchTestTaskWithContext(t, sessionID, "completed", `{"project_checkin":true,"manual":true,"project_id":"proj-1"}`)

	base := time.Now().UTC().Add(-15 * time.Minute)
	// Hidden kickoff inputs & onboarding opening
	hiddenOnboardingKickoff := insertSearchTestMessage(t, sessionID, "user", "[Hidden Onboarding] MUL-8401 internal kickoff", protocol.ChatMessageKindOnboardingKickoff, &callerTaskID, nil, base)
	visibleOnboardingOpening := insertSearchTestMessage(t, sessionID, "assistant", "你好，我是项目主理人。", protocol.ChatMessageKindOnboardingOpening, &callerTaskID, nil, base.Add(1*time.Minute))
	hiddenProjectKickoff := insertSearchTestMessage(t, sessionID, "user", "[Hidden Project Kickoff] MUL-8401 bootstrap", protocol.ChatMessageKindProjectKickoff, &callerTaskID, nil, base.Add(2*time.Minute))

	// Real user decision message
	userMsg := insertSearchTestMessage(t, sessionID, "user", "MUL-8401 只灰度 5%", "", &callerTaskID, nil, base.Add(3*time.Minute))

	// Hidden autopilot project_checkin trigger prompt + visible assistant brief
	hiddenAutopilotPrompt := insertSearchTestMessage(t, sessionID, "user", "[Scheduled Project Check-In: MUL-8401]\nInstructions: check MUL-8401 status.", protocol.ChatMessageKindProjectCheckin, &autopilotTaskID, nil, base.Add(4*time.Minute))
	visibleAutopilotBrief := insertSearchTestMessage(t, sessionID, "assistant", "Autopilot 巡检简报：MUL-8401 进展正常。", "", &autopilotTaskID, nil, base.Add(5*time.Minute))

	// Hidden wakeup prompt + hidden no_response marker + visible manual check-in brief
	hiddenWakeupPrompt := insertSearchTestMessage(t, sessionID, "user", "[Chat Wakeup] MUL-8401 condition fired", protocol.ChatMessageKindWakeup, &callerTaskID, nil, base.Add(6*time.Minute))
	hiddenNoResponse := insertSearchTestMessage(t, sessionID, "assistant", "MUL-8401 silent no_response", protocol.ChatMessageKindNoResponse, &manualCheckinTaskID, nil, base.Add(7*time.Minute))
	visibleManualBrief := insertSearchTestMessage(t, sessionID, "assistant", "手动巡检简报：MUL-8401 无阻塞。", "", &manualCheckinTaskID, nil, base.Add(8*time.Minute))

	// Follow-up visible user message after hidden inputs
	followUpUserMsg := insertSearchTestMessage(t, sessionID, "user", "收到，继续推进下一步。", "", &callerTaskID, nil, base.Add(9*time.Minute))

	// 1. search MUL-8401 --exclude-checkins --limit 1 must return ONLY the real user message,
	// never the autopilot project_checkin prompt, wakeup, kickoffs, or no_response.
	w := httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=MUL-8401&exclude_checkins=true&limit=1", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp ChatHistorySearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 1 || resp.Matches[0].ID != userMsg || resp.Matches[0].IsCheckin {
		t.Fatalf("exclude_checkins limit=1 got %+v, want only userMsg %s", resp.Matches, userMsg)
	}
	if resp.Truncated {
		t.Fatalf("expected truncated=false when only 1 non-checkin visible match exists, got %+v", resp)
	}

	// 2. Default search (without exclude_checkins) returns interactive userMsg FIRST,
	// then visible check-in briefs (manual + autopilot, newest first) tagged is_checkin=true,
	// and zero hidden inputs.
	w = httptest.NewRecorder()
	testHandler.SearchChatHistory(w, taskActorReq("/api/chat/history/search?q=MUL-8401", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp = ChatHistorySearchResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Matches) != 3 {
		t.Fatalf("default search matches = %d, want 3: %+v", len(resp.Matches), resp.Matches)
	}
	if resp.Matches[0].ID != userMsg || resp.Matches[0].IsCheckin {
		t.Fatalf("matches[0] = %+v, want interactive userMsg %s", resp.Matches[0], userMsg)
	}
	if resp.Matches[1].ID != visibleManualBrief || !resp.Matches[1].IsCheckin {
		t.Fatalf("matches[1] = %+v, want demoted manual check-in brief %s", resp.Matches[1], visibleManualBrief)
	}
	if resp.Matches[2].ID != visibleAutopilotBrief || !resp.Matches[2].IsCheckin {
		t.Fatalf("matches[2] = %+v, want demoted autopilot check-in brief %s", resp.Matches[2], visibleAutopilotBrief)
	}

	// 3. Direct --around on any hidden input UUID must fail closed with 404.
	for name, hiddenID := range map[string]string{
		"onboarding_kickoff": hiddenOnboardingKickoff,
		"project_kickoff":    hiddenProjectKickoff,
		"project_checkin":    hiddenAutopilotPrompt,
		"wakeup":             hiddenWakeupPrompt,
		"no_response":        hiddenNoResponse,
	} {
		w = httptest.NewRecorder()
		testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+hiddenID, callerTaskID))
		if w.Code != http.StatusNotFound {
			t.Errorf("around hidden %s (%s) status = %d, want 404", name, hiddenID, w.Code)
		}
	}

	// 4. Expanding --around visibleAutopilotBrief with window=2 skips ALL interleaved hidden
	// inputs (project_checkin, project_kickoff, wakeup, no_response) and returns contiguous
	// visible messages: [visibleOnboardingOpening, userMsg, visibleAutopilotBrief, visibleManualBrief, followUpUserMsg].
	w = httptest.NewRecorder()
	testHandler.GetChatChannelHistory(w, taskActorReq("/api/chat/history?around="+visibleAutopilotBrief+"&window=2", callerTaskID))
	if w.Code != http.StatusOK {
		t.Fatalf("around visibleAutopilotBrief status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var aroundResp ChatChannelHistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &aroundResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	wantWindow := []string{visibleOnboardingOpening, userMsg, visibleAutopilotBrief, visibleManualBrief, followUpUserMsg}
	if len(aroundResp.Messages) != len(wantWindow) {
		t.Fatalf("around window len = %d, want %d: %+v", len(aroundResp.Messages), len(wantWindow), aroundResp.Messages)
	}
	for i, wantID := range wantWindow {
		if aroundResp.Messages[i].ID != wantID {
			t.Errorf("around messages[%d].ID = %q, want %q", i, aroundResp.Messages[i].ID, wantID)
		}
	}
}
