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
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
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
}
