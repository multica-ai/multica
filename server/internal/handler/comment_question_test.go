package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func exportQuestionBody(parentID string) map[string]any {
	return map[string]any{
		"content":   "The filter decides how the export is built.",
		"parent_id": parentID,
		"question": map[string]any{
			"questions": []map[string]any{{
				"id":    "scope",
				"title": "Which orders should the export include?",
				"options": []map[string]any{
					{"id": "filtered", "label": "Current filter", "recommended": true},
					{"id": "all", "label": "All orders"},
				},
			}},
		},
	}
}

func answerQuestion(t *testing.T, commentID string, answers []map[string]any) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/comments/"+commentID+"/question-answer", map[string]any{"answers": answers})
	return testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", commentID))
}

// The whole exchange: an agent run asks under its trigger comment, a member
// answers once, the answer is the member's reply under the question, and it
// starts exactly the asking agent with the answer as its trigger comment.
func TestAgentQuestionAnswerStartsTheAskingAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	if len(question.Question) == 0 {
		t.Fatalf("question payload missing from response: %+v", question)
	}
	if !strings.HasPrefix(question.Content, "The filter decides how the export is built.\n\n**Which orders should the export include?**") {
		t.Fatalf("content should carry the text and the Markdown copy, got %q", question.Content)
	}
	var stored struct {
		Text      string `json:"text"`
		Questions []struct {
			Type       string `json:"type"`
			AllowOther *bool  `json:"allow_other"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(question.Question, &stored); err != nil {
		t.Fatalf("decode stored question: %v", err)
	}
	if stored.Text == "" || stored.Questions[0].Type != "single" || stored.Questions[0].AllowOther == nil {
		t.Fatalf("stored question not normalized: %s", question.Question)
	}

	// The asking run ends, as the brief tells it to.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"filtered"}},
	}).Want(http.StatusCreated).JSON(&answered)

	if answered.Question.QuestionAnsweredAt == nil || answered.Question.QuestionAnswerCommentID == nil ||
		*answered.Question.QuestionAnswerCommentID != answered.Answer.ID {
		t.Fatalf("question not marked answered by this answer: %+v", answered.Question)
	}
	if answered.Answer.ParentID == nil || *answered.Answer.ParentID != question.ID || answered.Answer.AuthorType != "member" {
		t.Fatalf("answer must be the member's reply under the question: %+v", answered.Answer)
	}
	if len(answered.Answer.QuestionAnswer) == 0 || !strings.Contains(answered.Answer.Content, "Current filter (`filtered`)") {
		t.Fatalf("answer content/payload wrong: %q %s", answered.Answer.Content, answered.Answer.QuestionAnswer)
	}

	queued := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND trigger_comment_id = $3 AND status IN ('queued', 'dispatched')
	`, f.issueID, f.agentID, answered.Answer.ID)
	if queued != 1 {
		t.Fatalf("expected one follow-up run for the asking agent, got %d (outcomes %+v)", queued, answered.TriggerOutcomes)
	}

	// The first answer wins; a second submit gets the question as it stands.
	resp := answerQuestion(t, question.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"all"}},
	}).Want(http.StatusConflict)
	if !strings.Contains(resp.Body.String(), answered.Answer.ID) {
		t.Fatalf("409 should carry the accepted answer, got %s", resp.Body)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 1 {
		t.Fatalf("expected exactly one answer comment, got %d", n)
	}
}

func TestAgentQuestionRequestsAreGuarded(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	t.Run("a member cannot post a question", func(t *testing.T) {
		req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", exportQuestionBody(f.triggerID))
		testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusForbidden)
	})

	t.Run("an invalid question names the problem", func(t *testing.T) {
		body := exportQuestionBody(f.triggerID)
		body["question"].(map[string]any)["questions"].([]map[string]any)[0]["options"] = []map[string]any{{"id": "only", "label": "Only"}}
		req := agentRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body, f.agentID, f.taskID)
		resp := testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusBadRequest)
		if !strings.Contains(resp.Body.String(), "options") {
			t.Fatalf("400 should name the options, got %s", resp.Body)
		}
	})

	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))

	t.Run("an agent cannot answer", func(t *testing.T) {
		req := agentRequest(http.MethodPost, "/api/comments/"+question.ID+"/question-answer",
			map[string]any{"answers": []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}},
			f.agentID, f.taskID)
		testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", question.ID)).Want(http.StatusForbidden)
	})

	t.Run("an answer must answer every question with a real option", func(t *testing.T) {
		answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"nope"}}}).Want(http.StatusBadRequest)
		answerQuestion(t, question.ID, nil).Want(http.StatusBadRequest)
	})

	t.Run("a plain comment cannot be answered", func(t *testing.T) {
		answerQuestion(t, f.triggerID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusBadRequest)
	})

	t.Run("a question cannot be edited", func(t *testing.T) {
		req := agentRequest(http.MethodPut, "/api/comments/"+question.ID, map[string]any{"content": "changed"}, f.agentID, f.taskID)
		testutil.Call(t, testHandler.UpdateComment, withURLParam(req, "commentId", question.ID)).Want(http.StatusConflict)
	})

	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 0 {
		t.Fatalf("rejected answers must not leave comments, got %d", n)
	}
}
