package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

const redactedTokenMarker = "[REDACTED_MULTICA_TOKEN]"

func syntheticMulticaToken(prefix, pair string) string {
	return prefix + strings.Repeat(pair, 20)
}

// A run's final output is stored as the task result and becomes the fallback
// comment, so the token must be gone from both.
func TestCompleteTaskRedactsMulticaTokenInResult(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	token := syntheticMulticaToken("mat_", "a1")
	taskID := seedBatchTask(t, "complete-redaction")
	task, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.CompleteTask, daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/complete", taskID,
		map[string]any{"output": "done " + token})).Want(http.StatusOK)

	completed, err := testHandler.Queries.GetAgentTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(completed.Result), token) || !strings.Contains(string(completed.Result), redactedTokenMarker) {
		t.Fatalf("task result kept the token: %s", completed.Result)
	}
	var body string
	if err := testPool.QueryRow(ctx, "SELECT content FROM comment WHERE issue_id=$1 AND source_task_id=$2", task.IssueID, task.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "done "+redactedTokenMarker {
		t.Fatalf("fallback comment = %q", body)
	}
}

// The result becomes the reply, so links and code in it must survive as they do
// in the reply; an escaped blob is decoded before it is searched for tokens.
func TestCompleteTaskKeepsLinksAndCodeInResult(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	reply := "[Join](https://example.com/add?link_token=abc123)\n`token := r.Header.Get(\"X-Token\")` "
	ghToken := "ghp_" + strings.Repeat("a1B2", 9)
	for name, tc := range map[string]struct{ output, want string }{
		"reply":        {reply + ghToken, reply + "[REDACTED GITHUB TOKEN]"},
		"escaped blob": {`done\n\n` + ghToken, "done\n\n[REDACTED GITHUB TOKEN]"},
	} {
		t.Run(name, func(t *testing.T) {
			taskID := seedBatchTask(t, "complete-prose")
			testutil.Call(t, testHandler.CompleteTask, daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/complete", taskID,
				map[string]any{"output": tc.output})).Want(http.StatusOK)
			var result, comment string
			if err := testPool.QueryRow(ctx, `SELECT t.result->>'output', c.content FROM agent_task_queue t
				JOIN comment c ON c.source_task_id = t.id WHERE t.id = $1`, taskID).Scan(&result, &comment); err != nil {
				t.Fatal(err)
			}
			if result != tc.want || comment != tc.want {
				t.Fatalf("result = %q\ncomment = %q\nwant %q", result, comment, tc.want)
			}
		})
	}
}

// The /fail endpoint writes a log line of its own after the service's.
func TestFailTaskHandlerLogsRedactedError(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "fail-log-redaction")
	token := syntheticMulticaToken("mul_", "d4")
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	resp := testutil.Call(t, testHandler.FailTask, daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/fail", taskID,
		map[string]any{"error": "HTTP 401 unauthorized credential " + token})).Want(http.StatusOK)
	if strings.Contains(resp.Body.String(), token) {
		t.Fatalf("response kept the token: %s", resp.Body)
	}
	if strings.Contains(logs.String(), token) {
		t.Fatalf("log kept the token:\n%s", logs.String())
	}
	if want := `task_error="HTTP 401 unauthorized credential ` + redactedTokenMarker; !strings.Contains(logs.String(), want) {
		t.Fatalf("log lost the diagnostic, want %q in:\n%s", want, logs.String())
	}
}

// A question card is stored as JSON beside its Markdown copy, and the member's
// answer quotes that JSON. None of the three may keep a token.
func TestAgentQuestionRedactsTokensInCardAndAnswer(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	hexes := []string{strings.Repeat("a1", 20), strings.Repeat("b2", 20), strings.Repeat("c3", 20), strings.Repeat("d4", 20), strings.Repeat("e5", 20)}
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, map[string]any{
		"content":   "Found mat_" + hexes[0],
		"parent_id": f.triggerID,
		"question": map[string]any{"questions": []map[string]any{{
			"id": "rotate", "title": "Rotate mul_" + hexes[1] + "?", "description": "Set `TOKEN=$(gh auth token)`, not mdt_" + hexes[2],
			"options": []map[string]any{
				{"id": "yes", "label": "Yes, mcn_" + hexes[3], "description": "Replaces mul_" + hexes[4]},
				{"id": "no", "label": "No"},
			},
		}}},
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	member := "mine is mul_" + strings.Repeat("f6", 20)
	var answered AnswerCommentQuestionResponse
	answerQuestionWithNote(t, question.ID, []map[string]any{{"question_id": "rotate", "option_ids": []string{"yes"}}}, member).
		Want(http.StatusCreated).JSON(&answered)

	var content, card, answer string
	dbfx.QueryRow(t, `SELECT content, question::text FROM comment WHERE id = $1`, question.ID).Scan(&content, &card)
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE id = $1`, answered.Answer.ID).Scan(&answer)
	for where, text := range map[string]string{
		"question response": question.Content + string(question.Question), "stored content": content, "stored card": card,
		"answer response": answered.Answer.Content + string(answered.Question.Question), "stored answer": answer,
	} {
		for _, hex := range hexes {
			if strings.Contains(text, hex) {
				t.Errorf("%s kept %s: %s", where, hex, text)
			}
		}
		if !strings.Contains(text, "REDACTED") {
			t.Errorf("%s lost the marker: %s", where, text)
		}
	}
	if !strings.Contains(card, "Set `TOKEN=$(gh auth token)`, not "+redactedTokenMarker) {
		t.Errorf("ordinary text in the card changed: %s", card)
	}
	// The note is the member's own text.
	if !strings.Contains(answer, strings.Repeat("f6", 20)) {
		t.Errorf("member's note changed: %s", answer)
	}
}

// Agents also post and edit comments directly through the CLI. Those writes
// are filtered; a member's own comment is stored exactly as written.
func TestAgentCommentWritesRedactMulticaTokens(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	taskID := seedBatchTask(t, "comment-redaction")
	task, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	issueID := uuidToString(task.IssueID)
	agentID := uuidToString(task.AgentID)
	asAgent := func(r *http.Request) *http.Request {
		r.Header.Set("X-Agent-ID", agentID)
		r.Header.Set("X-Task-ID", taskID)
		return r
	}

	token := syntheticMulticaToken("mat_", "a1")
	create := asAgent(withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments",
		map[string]any{"content": "posted " + token}), "id", issueID))
	var created CommentResponse
	testutil.Call(t, testHandler.CreateComment, create).Want(http.StatusCreated).JSON(&created)
	if created.AuthorType != "agent" || created.Content != "posted "+redactedTokenMarker {
		t.Fatalf("agent comment: author=%s content=%q", created.AuthorType, created.Content)
	}

	// Code in an agent comment is not a credential and stays as written.
	code := "`token := r.Header.Get(\"X-Token\")`, `password: string` and `export TOKEN=$(gh auth token)`"
	createCode := asAgent(withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments",
		map[string]any{"content": code + " " + token}), "id", issueID))
	var withCode CommentResponse
	testutil.Call(t, testHandler.CreateComment, createCode).Want(http.StatusCreated).JSON(&withCode)
	if withCode.Content != code+" "+redactedTokenMarker {
		t.Fatalf("agent comment with code: content=%q", withCode.Content)
	}

	edited := syntheticMulticaToken("mul_", "b2")
	edit := asAgent(withURLParam(newRequest(http.MethodPatch, "/api/comments/"+created.ID, map[string]any{
		"content": "edited " + edited, "content_base": created.Content, "expected_revision": created.Revision,
	}), "commentId", created.ID))
	w := httptest.NewRecorder()
	testHandler.UpdateComment(w, edit)
	var updated CommentResponse
	if w.Code != http.StatusOK {
		t.Fatalf("agent edit status=%d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Content != "edited "+redactedTokenMarker {
		t.Fatalf("agent edit content = %q", updated.Content)
	}

	literal := "my note " + token
	human := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments",
		map[string]any{"content": literal}), "id", issueID)
	var humanComment CommentResponse
	testutil.Call(t, testHandler.CreateComment, human).Want(http.StatusCreated).JSON(&humanComment)
	if humanComment.AuthorType != "member" || humanComment.Content != literal {
		t.Fatalf("member comment changed: author=%s content=%q", humanComment.AuthorType, humanComment.Content)
	}
	humanEdit := withURLParam(newRequest(http.MethodPatch, "/api/comments/"+humanComment.ID,
		map[string]any{"content": literal + " (edited)"}), "commentId", humanComment.ID)
	var humanEdited CommentResponse
	testutil.Call(t, testHandler.UpdateComment, humanEdit).Want(http.StatusOK).JSON(&humanEdited)
	if humanEdited.Content != literal+" (edited)" {
		t.Fatalf("member edit changed: %q", humanEdited.Content)
	}
}

// The cancel acknowledgement can carry a diagnostic from the daemon; the
// stored error is filtered and the status and reason are untouched.
func TestCancelAckRedactsMulticaTokenInError(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "cancel-ack-redaction")
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'cancelled' WHERE id = $1`, taskID)
	token := syntheticMulticaToken("mcn_", "c3")
	testutil.Call(t, testHandler.AckTaskCancelled, daemonTaskRequest(t, "/api/daemon/tasks/"+taskID+"/cancel-ack", taskID, map[string]any{
		"error_message": "preserved work: " + token, "failure_reason": "worktree_finalize_failed",
	})).Want(http.StatusOK)
	task, err := testHandler.Queries.GetAgentTask(context.Background(), util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	if task.Error.String != "preserved work: "+redactedTokenMarker || task.Status != "cancelled" || task.FailureReason.String != "worktree_finalize_failed" {
		t.Fatalf("cancel ack: status=%s reason=%s error=%q", task.Status, task.FailureReason.String, task.Error.String)
	}
}
