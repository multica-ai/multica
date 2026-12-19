package handler

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func sendTelepathyAs(t *testing.T, agentID, taskID string, body map[string]any) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.SendTelepathy, agentRequest(http.MethodPost, "/api/telepathy", body, agentID, taskID))
}

func sendIssueTelepathy(t *testing.T, f supplementFixture, body map[string]any) TelepathyResponse {
	t.Helper()
	dbfx.Cleanup(t, `DELETE FROM telepathy_message WHERE task_id = $1`, f.taskID)
	var sent TelepathyResponse
	sendTelepathyAs(t, f.agentID, f.taskID, body).Want(http.StatusCreated).JSON(&sent)
	return sent
}

func replyToTelepathy(t *testing.T, issueID, telepathyID, content string, sensitive bool) CommentResponse {
	t.Helper()
	body := map[string]any{"content": content, "telepathy_reply": map[string]any{"telepathy_id": telepathyID, "sensitive": sensitive}}
	var created CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", body), "id", issueID),
	).Want(http.StatusCreated).JSON(&created)
	return created
}

type telepathyClaim struct {
	CommentID string `json:"comment_id"`
	Content   string `json:"content"`
}

func claimTelepathySupplement(t *testing.T, taskID string) telepathyClaim {
	t.Helper()
	var claimed telepathyClaim
	testutil.Call(t, testHandler.ClaimTaskSupplement, withURLParam(
		newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)).Want(http.StatusOK).JSON(&claimed)
	return claimed
}

func ackTelepathySupplement(t *testing.T, taskID, commentID string) {
	t.Helper()
	testutil.Call(t, testHandler.AckTaskSupplement, withURLParams(
		newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}),
		"taskId", taskID, "commentId", commentID)).Want(http.StatusOK)
}

func waitTelepathy(t *testing.T, agentID, taskID, id, wait string) TelepathyWaitResponse {
	t.Helper()
	req := agentRequest(http.MethodGet, "/api/telepathy/"+id+"/reply?wait="+wait, nil, agentID, taskID)
	var resp TelepathyWaitResponse
	testutil.Call(t, testHandler.WaitTelepathyReply, withURLParam(req, "id", id)).Want(http.StatusOK).JSON(&resp)
	return resp
}

// The live-run exchange on an issue: the agent posts under its trigger, the
// person replies on the card, and the reply goes into the same running turn
// as additional input that names the message, without a new run.
func TestTelepathyIssueReplyReachesTheRunningTurn(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Which region should the export use?"})
	if sent.ID == "" || sent.CommentID == nil || sent.Source != "tool" || !sent.RunLive || sent.Status != "open" {
		t.Fatalf("send response = %+v", sent)
	}
	var parent, authorType string
	dbfx.QueryRow(t, `SELECT parent_id::text, author_type FROM comment WHERE id = $1`, *sent.CommentID).Scan(&parent, &authorType)
	if parent != f.triggerID || authorType != "agent" {
		t.Fatalf("carrier parent=%s author=%s, want the agent's reply under the trigger", parent, authorType)
	}

	reply := replyToTelepathy(t, f.issueID, sent.ID, "eu-west", false)
	if reply.TelepathyReply == nil || reply.TelepathyReply.Delivery != telepathyDeliveryRun {
		t.Fatalf("reply ref = %+v, want delivery into the run", reply.TelepathyReply)
	}
	if reply.ParentID == nil || *reply.ParentID != *sent.CommentID {
		t.Fatalf("reply parent = %v, want the Telepathy comment", reply.ParentID)
	}
	claimed := claimTelepathySupplement(t, f.taskID)
	if claimed.CommentID != reply.ID || claimed.Content != "Telepathy reply to your message "+sent.ID+":\n\neu-west" {
		t.Fatalf("claim = %+v", claimed)
	}
	ackTelepathySupplement(t, f.taskID, reply.ID)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID); n != 1 {
		t.Fatalf("the reply started %d runs, want the running turn only", n)
	}

	// The carrier now reads as answered, wherever comments are listed.
	var row struct{ Delivery string }
	dbfx.QueryRow(t, `SELECT reply_delivery FROM telepathy_message WHERE id = $1`, sent.ID).Scan(&row.Delivery)
	if row.Delivery != telepathyDeliveryRun {
		t.Fatalf("stored delivery = %q", row.Delivery)
	}
}

// --wait: the held request returns the reply, which is then not injected a
// second time as additional input.
func TestTelepathyWaitReturnsTheReplyOnce(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Ship it now?"})

	got := make(chan TelepathyWaitResponse, 1)
	go func() { got <- waitTelepathy(t, f.agentID, f.taskID, sent.ID, "20") }()
	deadline := time.Now().Add(10 * time.Second)
	for dbfx.Count(t, `SELECT count(*) FROM telepathy_message WHERE id = $1 AND wait_until > now()`, sent.ID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the wait never registered")
		}
		time.Sleep(20 * time.Millisecond)
	}

	start := time.Now()
	reply := replyToTelepathy(t, f.issueID, sent.ID, "yes", false)
	if reply.TelepathyReply == nil || reply.TelepathyReply.Delivery != telepathyDeliveryWait {
		t.Fatalf("reply ref = %+v, want delivery to the waiting command", reply.TelepathyReply)
	}
	select {
	case resp := <-got:
		if resp.Status != "answered" || resp.Reply == nil || resp.Reply.Content != "yes" || resp.Reply.Delivery != telepathyDeliveryWait {
			t.Fatalf("wait response = %+v", resp)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("the wait was not woken by the reply")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the wait did not return after the reply")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE comment_id = $1 AND status = 'pending'`, reply.ID); n != 0 {
		t.Fatalf("a reply handed to the waiting command was also queued for injection (%d)", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID); n != 1 {
		t.Fatalf("the reply started %d runs", n)
	}
}

func TestTelepathyWaitTimesOutOpen(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Anyone there?"})
	start := time.Now()
	resp := waitTelepathy(t, f.agentID, f.taskID, sent.ID, "1")
	if resp.Status != "open" || resp.Reply != nil || !resp.RunLive {
		t.Fatalf("wait response = %+v, want open on a live run", resp)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("the wait returned after %s, want it held", elapsed)
	}
	// Only the sending run may wait on it.
	other := dbfx.Task(t, f.agentID, testutil.Cols{"issue_id": f.issueID, "runtime_id": f.runtimeID, "status": "queued"})
	req := agentRequest(http.MethodGet, "/api/telepathy/"+sent.ID+"/reply?wait=0", nil, f.agentID, other)
	testutil.Call(t, testHandler.WaitTelepathyReply, withURLParam(req, "id", sent.ID)).Want(http.StatusForbidden)
}

// A reply after the run ended starts the next run the usual way, and the
// card says so.
func TestTelepathyReplyAfterTheRunEndedFallsBackToAFollowUp(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Which branch?"})
	completeTaskViaDaemon(t, f.taskID)

	reply := replyToTelepathy(t, f.issueID, sent.ID, "main", false)
	if reply.TelepathyReply == nil || reply.TelepathyReply.Delivery != telepathyDeliveryFollowUp {
		t.Fatalf("reply ref = %+v, want a follow-up", reply.TelepathyReply)
	}
	var trigger string
	dbfx.QueryRow(t, `SELECT trigger_comment_id::text FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`, f.issueID, f.taskID).Scan(&trigger)
	if trigger != reply.ID {
		t.Fatalf("follow-up trigger = %s, want the reply %s", trigger, reply.ID)
	}
}

// A sensitive reply never lands in the visible history: the comment holds a
// placeholder, the running turn gets the value at claim time, and the stored
// value is dropped once delivery is acknowledged.
func TestTelepathySensitiveReplyIsNotKept(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "What is the sign-in code?", "sensitive_reply": true})
	if !sent.SensitiveReply {
		t.Fatalf("send response = %+v, want sensitive_reply", sent)
	}

	reply := replyToTelepathy(t, f.issueID, sent.ID, "482913", true)
	if strings.Contains(reply.Content, "482913") || !strings.Contains(reply.Content, sent.ID) {
		t.Fatalf("visible reply = %q, want the placeholder", reply.Content)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND content LIKE '%482913%'`, f.issueID); n != 0 {
		t.Fatal("the sensitive value was stored in a comment")
	}
	claimed := claimTelepathySupplement(t, f.taskID)
	if claimed.CommentID != reply.ID || !strings.HasSuffix(claimed.Content, "\n\n482913") ||
		!strings.Contains(claimed.Content, "do not repeat it") {
		t.Fatalf("claim = %+v, want the value with the do-not-repeat note", claimed)
	}
	ackTelepathySupplement(t, f.taskID, reply.ID)
	if n := dbfx.Count(t, `SELECT count(*) FROM telepathy_message WHERE id = $1 AND reply_value IS NOT NULL`, sent.ID); n != 0 {
		t.Fatal("the value outlived its delivery")
	}
	// A second sensitive answer to the same message is refused.
	body := map[string]any{"content": "999999", "telepathy_reply": map[string]any{"telepathy_id": sent.ID, "sensitive": true}}
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID),
	).Want(http.StatusConflict)
}

// After the run ends the next run reads the value once with the CLI.
func TestTelepathySensitiveReplyReadOnce(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Code?", "sensitive_reply": true})
	completeTaskViaDaemon(t, f.taskID)
	replyToTelepathy(t, f.issueID, sent.ID, "771", true)

	read := func() *testutil.Response {
		req := agentRequest(http.MethodPost, "/api/telepathy/"+sent.ID+"/read", nil, f.agentID, f.taskID)
		return testutil.Call(t, testHandler.ReadTelepathyReply, withURLParam(req, "id", sent.ID))
	}
	var first TelepathyWaitResponse
	read().Want(http.StatusOK).JSON(&first)
	if first.Reply == nil || first.Reply.Content != "771" || !first.Reply.Sensitive {
		t.Fatalf("first read = %+v", first)
	}
	read().Want(http.StatusGone)
}

func TestTelepathyRefusesAgentsAndPeopleWhoCannotInvoke(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Proceed?"})

	// An agent cannot answer, even one in the same workspace.
	body := map[string]any{"content": "yes", "telepathy_reply": map[string]any{"telepathy_id": sent.ID}}
	req := agentRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body, f.agentID, f.taskID)
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusForbidden)

	// A member who may not invoke a private agent cannot answer either.
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'private', owner_id = NULL WHERE id = $1`, f.agentID)
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID),
	).Want(http.StatusForbidden)

	// Only a task token sends, and only from a live run.
	testutil.Call(t, testHandler.SendTelepathy, newRequest(http.MethodPost, "/api/telepathy", map[string]any{"content": "hi"})).
		Want(http.StatusForbidden)
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	sendTelepathyAs(t, f.agentID, f.taskID, map[string]any{"content": "late"}).Want(http.StatusConflict)
}

// Chat: the message posts into the conversation as a Telepathy message that is
// not the turn's answer, and the reply steers the same turn.
func TestTelepathyChatReplySteersTheRunningTurn(t *testing.T) {
	sessionID, taskID, agentID := newChatSupplementFixture(t, true)
	dbfx.Cleanup(t, `DELETE FROM telepathy_message WHERE task_id = $1`, taskID)

	var sent TelepathyResponse
	sendTelepathyAs(t, agentID, taskID, map[string]any{"content": "Draft or final?"}).Want(http.StatusCreated).JSON(&sent)
	if sent.ChatMessageID == nil || sent.ChatSessionID == nil || *sent.ChatSessionID != sessionID {
		t.Fatalf("send response = %+v", sent)
	}
	var kind string
	var hasTask bool
	dbfx.QueryRow(t, `SELECT message_kind, task_id IS NOT NULL FROM chat_message WHERE id = $1`, *sent.ChatMessageID).Scan(&kind, &hasTask)
	if kind != "telepathy" || hasTask {
		t.Fatalf("chat carrier kind=%s task=%v, want a telepathy message outside the turn's outcome", kind, hasTask)
	}

	resp := sendChatGuidance(t, sessionID, map[string]any{
		"content": "Final", "telepathy_reply": map[string]any{"telepathy_id": sent.ID},
	})
	if !resp.Steered || resp.TaskID != taskID {
		t.Fatalf("chat reply = %+v, want it steered into the running turn", resp)
	}
	claimed := claimTelepathySupplement(t, taskID)
	if claimed.CommentID != resp.MessageID || claimed.Content != "Telepathy reply to your message "+sent.ID+":\n\nFinal" {
		t.Fatalf("claim = %+v", claimed)
	}
	var delivery string
	dbfx.QueryRow(t, `SELECT reply_delivery FROM telepathy_message WHERE id = $1`, sent.ID).Scan(&delivery)
	if delivery != telepathyDeliveryRun {
		t.Fatalf("stored delivery = %q", delivery)
	}
}

// A share tells the person something now. It carries its kind on the card,
// and a reply to it still goes into the live run.
func TestTelepathyShareIsMarkedAndStillTakesAReply(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	ask := sendIssueTelepathy(t, f, map[string]any{"content": "Which region?"})
	if ask.Kind != telepathyKindAsk {
		t.Fatalf("default kind = %q, want ask", ask.Kind)
	}
	share := sendIssueTelepathy(t, f, map[string]any{"content": "Heads up: the eu-west bucket is 90% full.", "kind": "share"})
	if share.Kind != telepathyKindShare || share.Status != "open" || !share.RunLive {
		t.Fatalf("share = %+v", share)
	}
	var stored string
	dbfx.QueryRow(t, `SELECT kind FROM telepathy_message WHERE id = $1`, share.ID).Scan(&stored)
	if stored != telepathyKindShare {
		t.Fatalf("stored kind = %q", stored)
	}
	// The kind survives a reload of the thread, where the card is drawn.
	var listed []CommentResponse
	testutil.Call(t, testHandler.ListComments, withURLParam(
		newRequest(http.MethodGet, "/api/issues/"+f.issueID+"/comments", nil), "id", f.issueID),
	).Want(http.StatusOK).JSON(&listed)
	kinds := map[string]string{}
	for _, c := range listed {
		if c.Telepathy != nil {
			kinds[c.Telepathy.ID] = c.Telepathy.Kind
		}
	}
	if kinds[ask.ID] != telepathyKindAsk || kinds[share.ID] != telepathyKindShare {
		t.Fatalf("listed kinds = %v", kinds)
	}

	reply := replyToTelepathy(t, f.issueID, share.ID, "Thanks, clear the old exports first.", false)
	if reply.TelepathyReply == nil || reply.TelepathyReply.Delivery != telepathyDeliveryRun {
		t.Fatalf("reply ref = %+v, want delivery into the run", reply.TelepathyReply)
	}

	sendTelepathyAs(t, f.agentID, f.taskID, map[string]any{"content": "x", "kind": "poll"}).Want(http.StatusBadRequest)
	sendTelepathyAs(t, f.agentID, f.taskID, map[string]any{"content": "x", "kind": "share", "sensitive_reply": true}).Want(http.StatusBadRequest)
}

// The daemon's own wait route (its MCP tool) names no workspace on the
// request; holding the wait still works and marks the card as waiting.
func TestTelepathyDaemonWaitOnAnIssue(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", true)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	sent := sendIssueTelepathy(t, f, map[string]any{"content": "Ship it?"})

	req := newOwnerDaemonRequest(http.MethodGet, "/api/daemon/tasks/"+f.taskID+"/telepathy/"+sent.ID+"/reply?wait=1", nil)
	req.Header.Del("X-Workspace-ID")
	req.Header.Del("X-Workspace-Slug")
	var got TelepathyWaitResponse
	testutil.Call(t, testHandler.DaemonWaitTelepathyReply, withURLParams(req,
		"taskId", f.taskID, "id", sent.ID)).Want(http.StatusOK).JSON(&got)
	if got.Status != "open" || !got.RunLive || got.Reply != nil {
		t.Fatalf("wait = %+v, want open with the run live", got)
	}
}
