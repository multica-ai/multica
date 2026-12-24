package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// quoteHistory is a settled exchange above the running turn of a fixture chat:
// two user/assistant pairs, oldest first.
type quoteHistory struct {
	askA, planA, askB, planB string
}

func seedQuoteHistory(t *testing.T, sessionID string) quoteHistory {
	t.Helper()
	add := func(role, content string, minutesAgo int) string {
		id := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": role, "content": content})
		dbfx.Exec(t, `UPDATE chat_message SET created_at = now() - make_interval(mins => $2) WHERE id=$1`, id, minutesAgo)
		return id
	}
	return quoteHistory{
		askA:  add("user", "Draft the login page copy", 40),
		planA: add("assistant", "Plan A: headline is Welcome back", 39),
		askB:  add("user", "Now the pricing table", 38),
		planB: add("assistant", "Plan B: three columns", 37),
	}
}

// claimChatTask builds the payload a daemon receives for a chat task.
func claimChatTask(t *testing.T, taskID string) AgentTaskResponse {
	t.Helper()
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := testHandler.Queries.GetAgentRuntime(t.Context(), task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), &task, runtime, uuidToString(task.RuntimeID), uuidToString(runtime.WorkspaceID))
	if failure != nil {
		t.Fatalf("claim failed: %+v", failure)
	}
	return resp
}

func claimChatSupplementContent(t *testing.T, taskID string) string {
	t.Helper()
	var wire struct {
		Content string `json:"content"`
	}
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)
	testutil.Call(t, testHandler.ClaimTaskSupplement, req).Want(http.StatusOK).JSON(&wire)
	return wire.Content
}

func wantInOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	rest := text
	for _, part := range parts {
		i := strings.Index(rest, part)
		if i < 0 {
			t.Fatalf("missing %q (in order) in:\n%s", part, text)
		}
		rest = rest[i+len(part):]
	}
}

func TestChatQuoteQueuedTurnsKeepTheirOwnQuotes(t *testing.T) {
	sessionID, _, _ := newChatSupplementFixture(t, false)
	history := seedQuoteHistory(t, sessionID)
	first := sendChatGuidance(t, sessionID, map[string]any{"content": "change this", "quoted_message_id": history.planA})
	second := sendChatGuidance(t, sessionID, map[string]any{"content": "shorten this", "quoted_message_id": history.planB})

	one, two := claimChatTask(t, first.TaskID).ChatMessage, claimChatTask(t, second.TaskID).ChatMessage
	wantInOrder(t, one, "being replied to**, from the assistant", "> Plan A: headline is Welcome back", "just before that one**, from the user", "> Draft the login page copy", "change this")
	wantInOrder(t, two, "> Plan B: three columns", "> Now the pricing table", "shorten this")
	if strings.Contains(one, "Plan B") || strings.Contains(two, "Plan A") {
		t.Fatalf("quotes crossed turns:\n%s\n---\n%s", one, two)
	}
	for text, original := range map[string]string{one: "Plan A", two: "Plan B"} {
		if strings.Count(text, original) != 1 {
			t.Fatalf("%s delivered %d times", original, strings.Count(text, original))
		}
	}

	var pending PendingChatTaskResponse
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/pending-task", nil)), "sessionId", sessionID)
	testutil.Call(t, testHandler.GetPendingChatTask, req).Want(http.StatusOK).JSON(&pending)
	if len(pending.QueuedTasks) != 2 || pending.QueuedTasks[0].QuotedMessage == nil || pending.QueuedTasks[0].QuotedMessage.ID != history.planA ||
		pending.QueuedTasks[1].QuotedMessage == nil || pending.QueuedTasks[1].QuotedMessage.ID != history.planB {
		t.Fatalf("queued quotes: %+v", pending.QueuedTasks)
	}
}

func TestChatQuoteInMidRunGuidance(t *testing.T) {
	sessionID, taskID, _ := newChatSupplementFixture(t, true)
	history := seedQuoteHistory(t, sessionID)
	sent := sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "change this", "quoted_message_id": history.planA})
	if !sent.Steered {
		t.Fatalf("not steered: %+v", sent)
	}
	wantInOrder(t, claimChatSupplementContent(t, taskID), "> Plan A: headline is Welcome back", "> Draft the login page copy", "change this")
}

// A failed attempt's retry sends one input to a resumed session, which already
// has the acknowledged guidance, and another to a cold start.
func TestChatQuoteSurvivesRetry(t *testing.T) {
	sessionID, taskID, _ := newChatSupplementFixture(t, true)
	history := seedQuoteHistory(t, sessionID)
	delivered := sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "delivered guidance", "quoted_message_id": history.planA})
	claimChatSupplementContent(t, taskID)
	req := withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}), "taskId", taskID, "commentId", delivered.MessageID)
	testutil.Call(t, testHandler.AckTaskSupplement, req).Want(http.StatusOK)
	sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "pending guidance", "quoted_message_id": history.planB})
	if _, err := testHandler.TaskService.FailTask(t.Context(), parseUUID(taskID), "connection reset", "provider-session", "/work", "", "agent_error.provider_network", false, "", ""); err != nil {
		t.Fatal(err)
	}
	var retryID string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE parent_task_id=$1`, taskID).Scan(&retryID)
	resp := claimChatTask(t, retryID)
	wantInOrder(t, resp.ChatMessage, "original objective", "> Plan A", "delivered guidance", "> Plan B", "pending guidance")
	if resp.ChatResumeMessage == nil {
		t.Fatal("no resumed input")
	}
	wantInOrder(t, *resp.ChatResumeMessage, "original objective", "> Plan B", "pending guidance")
	if strings.Contains(*resp.ChatResumeMessage, "Plan A") {
		t.Fatalf("resumed input repeats a delivered quote:\n%s", *resp.ChatResumeMessage)
	}
}

func TestChatQuoteRejectsMessagesOutsideTheChat(t *testing.T) {
	sessionID, _, agentID := newChatSupplementFixture(t, false)
	other := dbfx.ChatSession(t, agentID)
	foreign := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": other, "role": "assistant", "content": "another chat"})
	notice := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": "assistant", "content": "Switched Lead Agent", "message_kind": protocol.ChatMessageKindProjectNotice})
	hidden := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": "user", "content": "hidden input", "message_kind": protocol.ChatMessageKindWakeup})
	failed := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": "assistant", "content": "boom", "failure_reason": "agent_error"})
	before := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1`, sessionID)
	for name, id := range map[string]string{"another chat": foreign, "notice": notice, "hidden input": hidden, "failed turn": failed, "unknown": uuid.NewString(), "malformed": "nope"} {
		var body struct {
			Code string `json:"code"`
		}
		req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/messages", map[string]any{"content": "change this", "quoted_message_id": id})), "sessionId", sessionID)
		testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusConflict).JSON(&body)
		if body.Code != "quoted_message_unavailable" {
			t.Fatalf("%s: code=%q", name, body.Code)
		}
	}
	if after := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1`, sessionID); after != before {
		t.Fatalf("a rejected quote persisted a message: %d -> %d", before, after)
	}
}

func TestChatQuoteImageOnlyMessage(t *testing.T) {
	sessionID, _, _ := newChatSupplementFixture(t, false)
	imageID := uuid.NewString()
	original := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessionID, "role": "user", "content": "![](/api/attachments/" + imageID + "/download)"})
	dbfx.Insert(t, "attachment", testutil.Cols{
		"id": imageID, "workspace_id": testWorkspaceID, "chat_message_id": original, "chat_session_id": sessionID,
		"uploader_type": "member", "uploader_id": testUserID, "filename": "mock.png",
		"url": "https://files.test/mock.png", "content_type": "image/png", "size_bytes": 9,
	})
	dbfx.Cleanup(t, `DELETE FROM attachment WHERE id=$1`, imageID)
	sent := sendChatGuidance(t, sessionID, map[string]any{"content": "make it blue", "quoted_message_id": original})
	wantInOrder(t, claimChatTask(t, sent.TaskID).ChatMessage, "multica attachment download <id>", "> - id="+imageID+` filename="mock.png" content_type=image/png`, "make it blue")

	var pending PendingChatTaskResponse
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/pending-task", nil)), "sessionId", sessionID)
	testutil.Call(t, testHandler.GetPendingChatTask, req).Want(http.StatusOK).JSON(&pending)
	if len(pending.QueuedTasks) != 1 || pending.QueuedTasks[0].QuotedMessage == nil || pending.QueuedTasks[0].QuotedMessage.AttachmentName != "mock.png" {
		t.Fatalf("queued preview: %+v", pending.QueuedTasks)
	}
}

func TestChatQuoteOfADeletedMessage(t *testing.T) {
	sessionID, taskID, _ := newChatSupplementFixture(t, true)
	history := seedQuoteHistory(t, sessionID)
	sent := sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "change this", "quoted_message_id": history.planA})
	dbfx.Exec(t, `DELETE FROM chat_message WHERE id=$1`, history.planA)
	wantInOrder(t, claimChatSupplementContent(t, taskID), "no longer exists", "change this")

	var messages []ChatMessageResponse
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/messages", nil)), "sessionId", sessionID)
	testutil.Call(t, testHandler.ListChatMessages, req).Want(http.StatusOK).JSON(&messages)
	for _, m := range messages {
		if m.ID == sent.MessageID {
			if m.QuotedMessage == nil || !m.QuotedMessage.Unavailable || m.QuotedMessage.ID != history.planA {
				t.Fatalf("quote of a deleted message: %+v", m.QuotedMessage)
			}
			return
		}
	}
	t.Fatal("sent message not listed")
}

// A cancelled message goes back to the composer; its quote goes with it.
func TestChatQuoteReturnsWithTheDraft(t *testing.T) {
	sessionID, _, _ := newChatSupplementFixture(t, false)
	history := seedQuoteHistory(t, sessionID)
	sent := sendChatGuidance(t, sessionID, map[string]any{"content": "change this", "quoted_message_id": history.planA})
	var cancelled CancelTaskByUserResponse
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/cancel?expected_status=queued&chat_session_id="+sessionID+"&queue_action=edit", nil)), "taskId", sent.TaskID)
	testutil.Call(t, testHandler.CancelTaskByUser, req).Want(http.StatusOK).JSON(&cancelled)
	if cancelled.CancelledChatMessage == nil || cancelled.CancelledChatMessage.QuotedMessage == nil || cancelled.CancelledChatMessage.QuotedMessage.ID != history.planA {
		t.Fatalf("cancel response: %+v", cancelled.CancelledChatMessage)
	}
	dbfx.Cleanup(t, `DELETE FROM chat_draft_restore WHERE chat_session_id=$1`, sessionID)
	var restores ChatDraftRestoresResponse
	req = withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/draft-restores", nil)), "sessionId", sessionID)
	testutil.Call(t, testHandler.ListChatDraftRestores, req).Want(http.StatusOK).JSON(&restores)
	if len(restores.Restores) != 1 || restores.Restores[0].QuotedMessage == nil || !strings.HasPrefix(restores.Restores[0].QuotedMessage.Content, "Plan A") {
		t.Fatalf("draft restore: %+v", restores.Restores)
	}
}

// The same submission id with another quote is a different message.
func TestChatQuoteIsPartOfTheSubmission(t *testing.T) {
	sessionID, _, _ := newChatSupplementFixture(t, false)
	history := seedQuoteHistory(t, sessionID)
	body := map[string]any{"content": "change this", "submission_id": uuid.NewString(), "quoted_message_id": history.planA}
	first := sendChatGuidance(t, sessionID, body)
	if again := sendChatGuidance(t, sessionID, body); again.MessageID != first.MessageID {
		t.Fatalf("replay created %s, want %s", again.MessageID, first.MessageID)
	}
	body["quoted_message_id"] = history.planB
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/messages", body)), "sessionId", sessionID)
	testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusConflict)
}

func TestRenderChatQuoteIsInert(t *testing.T) {
	agentID := uuid.NewString()
	original := db.ChatMessage{
		ID: parseUUID(uuid.NewString()), Role: "assistant",
		Content: "Run [$deploy](slash://skill/deploy-1) and ask [@Nova](mention://agent/" + agentID + ") about [MUL-1](mention://issue/" + uuid.NewString() + ")\r\n```sh\nmake up",
	}
	message := []string{renderChatQuote(original, nil, &original), "[$review](slash://skill/review-1) this"}
	text := strings.Join(message, "\n\n")
	if refs := util.ExtractActiveSkillRefs(text); len(refs) != 1 || refs[0].ID != "review-1" {
		t.Fatalf("active skills: %+v", refs)
	}
	for _, mention := range util.ParseMentions(text) {
		if mention.Type != "issue" {
			t.Fatalf("quote still mentions %+v", mention)
		}
	}
	wantInOrder(t, text, "Run deploy and ask @Nova about [MUL-1](mention://issue/")
	if strings.Contains(text, "slash://skill/deploy-1") || strings.Contains(text, "\r") {
		t.Fatalf("quote not neutralised:\n%s", text)
	}
}

func TestRenderChatQuoteOmitsPrecedingRunError(t *testing.T) {
	original := db.ChatMessage{ID: parseUUID(uuid.NewString()), Role: "user", Content: "try again"}
	failed := db.ChatMessage{
		ID: parseUUID(uuid.NewString()), Role: "assistant", TaskID: parseUUID(uuid.NewString()),
		Content:       "403 rejected value",
		FailureReason: pgtype.Text{String: "agent_error.provider_auth_or_access", Valid: true},
	}
	text := renderChatQuote(original, nil, &failed)
	if strings.Contains(text, "rejected value") || !strings.Contains(text, "agent_error.provider_auth_or_access") {
		t.Fatalf("quote = %q, want the failure notice without the run error", text)
	}
}

func TestCapQuotedTextKeepsBothEnds(t *testing.T) {
	long := "开头" + strings.Repeat("中", quotedMessageHeadRunes+quotedMessageTailRunes) + "结论"
	got := capQuotedText(long, "message-1")
	if !strings.HasPrefix(got, "开头") || !strings.HasSuffix(got, "结论") || !strings.Contains(got, "4 characters left out; `multica chat history --around message-1`") {
		t.Fatalf("capped text lost an end or its marker: %d runes", len([]rune(got)))
	}
	short := strings.Repeat("中", quotedMessageHeadRunes+quotedMessageTailRunes)
	if capQuotedText(short, "message-1") != short {
		t.Fatal("text within the cap was cut")
	}
}

func TestPrependChatQuotesLeavesPlainTurnsAlone(t *testing.T) {
	messages := []db.ChatMessage{{Content: "hello"}, {Content: "world"}}
	// No quote means no query, so a nil Queries is never touched.
	if err := prependChatQuotes(t.Context(), nil, pgtype.UUID{}, pgtype.UUID{}, messages); err != nil || messages[0].Content != "hello" || messages[1].Content != "world" {
		t.Fatalf("messages=%+v err=%v", messages, err)
	}
}
