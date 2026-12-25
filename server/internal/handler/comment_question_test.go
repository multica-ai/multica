package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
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

func answerQuestionWithNote(t *testing.T, commentID string, answers []map[string]any, note string) *testutil.Response {
	t.Helper()
	body := map[string]any{"answers": answers}
	if note != "" {
		body["note"] = note
	}
	req := newRequest(http.MethodPost, "/api/comments/"+commentID+"/question-answer", body)
	return testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", commentID))
}

func answerQuestion(t *testing.T, commentID string, answers []map[string]any) *testutil.Response {
	t.Helper()
	return answerQuestionWithNote(t, commentID, answers, "")
}

// The whole exchange: an agent run asks under its trigger comment, a member
// answers once, the answer is the member's reply under the question, and it
// starts exactly the asking agent with the answer as its trigger comment.
func TestAgentQuestionAnswerStartsTheAskingAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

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
		t.Fatalf("expected one follow-up run for the asking agent, got %d", queued)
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
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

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

	t.Run("an answer must choose a real option or say something", func(t *testing.T) {
		answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"nope"}}}).Want(http.StatusBadRequest)
		answerQuestion(t, question.ID, nil).Want(http.StatusBadRequest)
		answerQuestionWithNote(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{}}}, "  ").Want(http.StatusBadRequest)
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

func questionTaskCount(t *testing.T, issueID, agentID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')`, issueID, agentID)
}

// Someone who may not start the asking agent must not be able to close its
// question: the card stays open for someone who can.
func TestAgentQuestionAnswerNeedsPermissionToStartTheAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	answer := []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}

	// A private agent owned by someone else.
	otherOwner := dbfx.User(t, "Question owner", "question-owner@multica.test")
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'private', owner_id = $2 WHERE id = $1`, f.agentID, otherOwner)
	answerQuestion(t, question.ID, answer).Want(http.StatusForbidden)

	// An archived agent cannot continue either.
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'public_to', owner_id = $2, archived_at = now() WHERE id = $1`, f.agentID, testUserID)
	answerQuestion(t, question.ID, answer).Want(http.StatusConflict)

	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 0 {
		t.Fatalf("refused answers must not leave comments, got %d", n)
	}
	if answered := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NOT NULL`, question.ID); answered != 0 {
		t.Fatal("a refused answer must leave the question open")
	}

	// The owner can still answer once the agent is back.
	dbfx.Exec(t, `UPDATE agent SET archived_at = NULL WHERE id = $1`, f.agentID)
	answerQuestion(t, question.ID, answer).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one follow-up run, got %d", n)
	}
}

// A plain reply or quoted annotation directly under an open question routes
// like any reply to an agent comment: preview names the asking agent, sending
// starts it without recording hidden suppression, and the question card stays
// open until answered or dismissed (MUL-11773). Explicit @member mentions and
// author-chosen skips still suppress the trigger.
func TestAgentQuestionPlainReplyStartsTheAskingAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	preview := previewCommentTriggersForTest(t, f.issueID, CommentTriggerPreviewRequest{
		Content:  "> The filter decides how the export is built.\n\nCan we clarify scope first?",
		ParentID: &question.ID,
	})
	requirePreviewAgents(t, preview, f.agentID)
	if preview.Agents[0].Source != string(commentTriggerSourceThreadParent) {
		t.Fatalf("expected thread_parent trigger source, got %q", preview.Agents[0].Source)
	}

	// Mentioning a teammate stays human-to-human and starts no agent.
	colleague := dbfx.User(t, "Teammate", "question-colleague@multica.test")
	memberMentionPreview := previewCommentTriggersForTest(t, f.issueID, CommentTriggerPreviewRequest{
		Content:  "[@Teammate](mention://member/" + colleague + ") what do you think?",
		ParentID: &question.ID,
	})
	requirePreviewAgents(t, memberMentionPreview)

	// Explicitly skipping the asking agent via suppress_agent_ids leaves it quiet.
	skipReq := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":            "note to self before answering",
		"parent_id":          question.ID,
		"suppress_agent_ids": []string{f.agentID},
	})
	var skipped CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(skipReq, "id", f.issueID)).Want(http.StatusCreated).JSON(&skipped)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 0 {
		t.Fatalf("explicitly suppressed reply started %d runs", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, skipped.ID, f.agentID); n != 1 {
		t.Fatal("author's explicit skip must be persisted on the comment")
	}

	// Plain reply under the open question starts the asking agent and keeps the card open.
	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   "> The filter decides how the export is built.\n\nCan we clarify scope first?",
		"parent_id": question.ID,
	})
	var reply CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&reply)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("plain reply under an open question should start the asking agent, got %d runs", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, reply.ID, f.agentID); n != 0 {
		t.Fatal("plain reply under an open question must not record hidden suppression")
	}
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 1 {
		t.Fatal("plain reply must leave the question card open")
	}

	// The open card can still be answered afterwards.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status = 'queued'`, f.issueID)
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}}).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one follow-up run for the answer, got %d", n)
	}
}

// When a squad leader posts an open question from a leader run, a plain reply
// under that open question continues the leader in its squad leader role
// (MUL-11773).
func TestAgentQuestionPlainReplyContinuesSquadLeaderRole(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

	var squadID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		VALUES ($1, $2, '', $3, $4)
		RETURNING id
	`, testWorkspaceID, "Question Role Squad", f.agentID, testUserID).Scan(&squadID); err != nil {
		t.Fatalf("create squad: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteSquadByID, squadID)
	})
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID)
	dbfx.Exec(t, `UPDATE agent_task_queue SET squad_id = $2, is_leader_task = true WHERE id = $1`, f.taskID, squadID)

	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   "can we refine option 2 before I pick?",
		"parent_id": question.ID,
	})
	var reply CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&reply)

	leaderRuns := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND trigger_comment_id = $3
		  AND squad_id = $4 AND is_leader_task = true AND status = 'queued'
	`, f.issueID, f.agentID, reply.ID, squadID)
	if leaderRuns != 1 {
		t.Fatalf("expected 1 queued squad-leader run for plain reply under open question, got %d", leaderRuns)
	}
}

// Deleting the accepted answer cancels its run, so the question opens again
// and takes a new answer.
func TestAgentQuestionReopensWhenAnswerIsDeleted(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var first AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&first)

	del := newRequest(http.MethodDelete, "/api/comments/"+first.Answer.ID, nil)
	testutil.Call(t, testHandler.DeleteComment, withURLParam(del, "commentId", first.Answer.ID)).Want(http.StatusNoContent)

	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL AND question_answer_comment_id IS NULL`, question.ID); open != 1 {
		t.Fatal("deleting the answer must reopen the question")
	}
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 0 {
		t.Fatalf("the deleted answer's run must be cancelled, got %d queued", n)
	}
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}}).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("expected one run for the new answer, got %d", n)
	}
}

// A follow-up written after the question was answered is real input for the
// agent's run. Deleting the answer reopens the question and cancels that run;
// the follow-up must still come back while an author-suppressed reply stays
// quiet.
func TestAgentQuestionFollowUpSurvivesAnswerDeletion(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	// A reply where the author explicitly chose "don't start" stays suppressed
	// across later answer deletions and replays.
	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":            "checking with finance",
		"parent_id":          question.ID,
		"suppress_agent_ids": []string{f.agentID},
	})
	var discussion CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&discussion)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, discussion.ID, f.agentID); n != 1 {
		t.Fatal("author-suppressed reply must record the asking agent as not-to-start")
	}

	var first AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&first)

	req = newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{"content": "also include the notes column", "parent_id": question.ID})
	var followUp CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&followUp)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, followUp.ID, f.agentID); n != 0 {
		t.Fatal("a reply under an answered question must not be suppressed")
	}

	del := newRequest(http.MethodDelete, "/api/comments/"+first.Answer.ID, nil)
	testutil.Call(t, testHandler.DeleteComment, withURLParam(del, "commentId", first.Answer.ID)).Want(http.StatusNoContent)

	carried := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')
		  AND (trigger_comment_id = $3 OR $3::uuid = ANY(coalesced_comment_ids))
	`, f.issueID, f.agentID, followUp.ID)
	if carried != 1 {
		t.Fatalf("the follow-up must survive the answer's deletion, got %d runs carrying it", carried)
	}
	suppressedCarried := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')
		  AND (trigger_comment_id = $3 OR $3::uuid = ANY(coalesced_comment_ids))
	`, f.issueID, f.agentID, discussion.ID)
	if suppressedCarried != 0 {
		t.Fatalf("author-suppressed reply must stay suppressed after answer deletion, got %d runs", suppressedCarried)
	}
}

// Taking an answer back after its agent failed to start reopens the question
// in the same commit as the delete, even when the request is already gone.
func TestWithdrawQuestionAnswerReopensAtomically(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)

	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	// The start failed: no run carries the answer.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE trigger_comment_id = $1`, answer.ID)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	ctx, stop := context.WithTimeout(context.WithoutCancel(gone), questionFollowUpTimeout)
	defer stop()
	if err := testHandler.withdrawQuestionAnswer(ctx, issue, questionAgent(t, f.agentID), answer); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 1 {
		t.Fatal("withdrawing the answer must reopen the question")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, answer.ID); n != 0 {
		t.Fatal("the withdrawn answer must be gone")
	}
}

// Taking back an answer whose agent could not start reopens the question
// without touching its reminder: the answer was never published, so it never
// retired the reminder, and one that is archived was archived by the member.
// Only a member deleting a published answer brings the reminder back.
func TestWithdrawQuestionAnswerLeavesAManuallyArchivedReminder(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details, archived)
		VALUES ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'question', 'body', 'agent', $5, jsonb_build_object('comment_id', $6::text), true)
	`, uuidToString(dbid.NewV7()), testWorkspaceID, testUserID, f.issueID, f.agentID, question.ID)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)
	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	// The start failed: no run carries the answer.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE trigger_comment_id = $1`, answer.ID)
	if err := testHandler.withdrawQuestionAnswer(context.Background(), issue, questionAgent(t, f.agentID), answer); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 1 {
		t.Fatal("withdrawing the answer must reopen the question")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'agent_question' AND NOT archived`, f.issueID); n != 0 {
		t.Fatalf("a reminder the member archived must stay archived, %d open", n)
	}
}

// Naming the asking agent under its open question is a direct request: it
// starts the agent, now and on replay.
func TestAgentQuestionExplicitMentionStillStartsTheAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   agentMention("Asker", f.agentID) + " skip the question, export everything",
		"parent_id": question.ID,
	})
	var reply CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated).JSON(&reply)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND $2::uuid = ANY(suppressed_agent_ids)`, reply.ID, f.agentID); n != 0 {
		t.Fatal("an explicit mention of the asker must not be recorded as not-to-start")
	}
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("an explicit mention must start the asker, got %d runs", n)
	}
}

// A run that took the answer while it was being withdrawn (a completion
// replay of the asking run can) wins: the answer stands, the question stays
// answered, and the run keeps its trigger.
func TestWithdrawQuestionAnswerKeepsAnAnswerARunTook(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)
	if !answered.AgentStarted {
		t.Fatal("a normal answer reports the agent as started")
	}

	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := testHandler.withdrawQuestionAnswer(context.Background(), issue, questionAgent(t, f.agentID), answer); !errors.Is(err, errAnswerTaken) {
		t.Fatalf("withdraw must yield to the run carrying the answer, got %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, answer.ID); n != 1 {
		t.Fatal("the answer a run took must stay")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE trigger_comment_id = $1 AND status = 'queued'`, answer.ID); n != 1 {
		t.Fatal("the run must keep its trigger")
	}
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 0 {
		t.Fatal("the question must stay answered")
	}
}

func questionAgent(t *testing.T, agentID string) db.Agent {
	t.Helper()
	agent, err := testHandler.Queries.GetAgent(context.Background(), parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

// A run that already received the answer and finished has acted on it:
// withdrawing the answer then would have the agent act on a second answer.
func TestWithdrawQuestionAnswerKeepsAnAnswerAFinishedRunReceived(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)
	// The run took the answer and finished.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id] WHERE trigger_comment_id = $1`, answered.Answer.ID)

	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issueID))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := testHandler.Queries.GetComment(context.Background(), parseUUID(answered.Answer.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := testHandler.withdrawQuestionAnswer(context.Background(), issue, questionAgent(t, f.agentID), answer); !errors.Is(err, errAnswerTaken) {
		t.Fatalf("an answer a finished run received must stand, got %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1`, answer.ID); n != 1 {
		t.Fatal("the delivered answer must stay")
	}
}

func dismissQuestion(t *testing.T, commentID string) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/comments/"+commentID+"/question-dismiss", nil)
	return testutil.Call(t, testHandler.DismissCommentQuestion, withURLParam(req, "commentId", commentID))
}

// Dismissing closes the question without an answer (MUL-11760): nothing is
// posted, the asking agent is not started, the inbox row stays, and the
// question takes no answer afterwards. A reply under it is then ordinary
// discussion with the agent that asked.
func TestAgentQuestionDismissClosesWithoutStartingTheAgent(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details)
		VALUES ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'question', 'body', 'agent', $5, jsonb_build_object('comment_id', $6::text))
	`, uuidToString(dbid.NewV7()), testWorkspaceID, testUserID, f.issueID, f.agentID, question.ID)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)

	var dismissed CommentResponse
	dismissQuestion(t, question.ID).Want(http.StatusOK).JSON(&dismissed)
	if !dismissed.QuestionDismissed || dismissed.QuestionAnsweredAt == nil || dismissed.QuestionAnswerCommentID != nil {
		t.Fatalf("question should be closed with no answer: %+v", dismissed)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 0 {
		t.Fatalf("dismissing must not post anything, got %d replies", n)
	}
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 0 {
		t.Fatalf("dismissing must not start the agent, got %d runs", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'question_follow_up' AND read AND NOT archived`, f.issueID); n != 1 {
		t.Fatalf("expected a read follow-up in the inbox, got %d", n)
	}

	// Closed for good: neither a second dismissal nor an answer lands.
	dismissQuestion(t, question.ID).Want(http.StatusConflict)
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusConflict)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE parent_id = $1`, question.ID); n != 0 {
		t.Fatalf("an answer after dismissal must not post, got %d replies", n)
	}

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   "let's talk it over first",
		"parent_id": question.ID,
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated)
	if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
		t.Fatalf("a reply under a dismissed question should reach the agent that asked, got %d runs", n)
	}
}

func TestDismissedQuestionKeepsPersonalInboxState(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	q := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	other := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	peer := dbfx.User(t, "Peer", "dismiss-peer@multica.test")
	dbfx.Member(t, testWorkspaceID, peer, "member")
	reader := dbfx.User(t, "Reader", "dismiss-reader@multica.test")
	dbfx.Member(t, testWorkspaceID, reader, "member")
	archivedBy := dbfx.User(t, "Archived", "dismiss-archived@multica.test")
	dbfx.Member(t, testWorkspaceID, archivedBy, "member")
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)
	seed := func(user, commentID string, archived, snoozed bool) string {
		t.Helper()
		id := uuidToString(dbid.NewV7())
		dbfx.Exec(t, `
			INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details, archived, snoozed_until, snoozed_at)
			VALUES ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'question', jsonb_build_object('comment_id', $5::text),
				$6, CASE WHEN $7 THEN now() + interval '1 day' END, CASE WHEN $7 THEN now() END)
		`, id, testWorkspaceID, user, f.issueID, commentID, archived, snoozed)
		return id
	}
	mine := seed(testUserID, q.ID, false, false)
	sibling := seed(testUserID, other.ID, false, false)
	snoozed := seed(peer, q.ID, false, true)
	alreadyRead := seed(reader, q.ID, false, false)
	dbfx.Exec(t, `UPDATE inbox_item SET read = true WHERE id = $1`, alreadyRead)
	archived := seed(archivedBy, q.ID, true, false)
	dismissQuestion(t, q.ID).Want(http.StatusOK)
	check := func(id, kind string, read, archived, snoozed bool) {
		t.Helper()
		if dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND type = $2 AND read = $3 AND archived = $4
			AND (snoozed_until IS NOT NULL) = $5 AND (snoozed_at IS NOT NULL) = $5`, id, kind, read, archived, snoozed) != 1 {
			t.Fatalf("expected %s to be %s read=%v archived=%v snoozed=%v", id, kind, read, archived, snoozed)
		}
	}
	check(mine, "question_follow_up", true, false, false)
	check(sibling, "agent_question", false, false, false)
	check(snoozed, "question_follow_up", false, false, true)
	check(alreadyRead, "question_follow_up", true, false, false)
	check(archived, "agent_question", false, true, false)

	// An ordinary follow-up supports archive and undo without reopening the card.
	for _, action := range []string{"archive", "unarchive"} {
		req := newRequest(http.MethodPost, "/api/inbox/"+mine+"/"+action, nil)
		handler := testHandler.ArchiveInboxItem
		if action == "unarchive" {
			handler = testHandler.UnarchiveInboxItem
		}
		testutil.Call(t, handler, withURLParam(req, "id", mine)).Want(http.StatusOK)
		check(mine, "question_follow_up", true, action == "archive", false)
		check(snoozed, "question_follow_up", false, false, true)
	}
	// Another member's run respects their own opt-out and cannot archive mine.
	dbfx.Exec(t, `INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, '{"auto_archive_on_agent_trigger": "muted"}')`, testWorkspaceID, reader)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, reader)
	testHandler.archiveActorInboxOnAgentTrigger(t.Context(), testWorkspaceID, f.issueID, "member", reader)
	check(alreadyRead, "question_follow_up", true, false, false)
	check(mine, "question_follow_up", true, false, false)

	// A subsequent agent trigger settles the follow-up but not the open card.
	testHandler.archiveActorInboxOnAgentTrigger(t.Context(), testWorkspaceID, f.issueID, "member", testUserID)
	check(mine, "question_follow_up", true, true, false)
	check(sibling, "agent_question", false, false, false)
	check(snoozed, "question_follow_up", false, false, true)
}

// Replying so that an agent goes on handles what the issue asked of the member
// before, for good. Without auto-archive the notifications stay, marked settled
// (MUL-12259). A question or an app request still needs its own answer.
func TestCommentThatStartsAnAgentSettlesEarlierNotifications(t *testing.T) {
	f := newSupplementFixture(t, "claude", "completed", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	q := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	peer := dbfx.User(t, "Peer", "settle-peer@multica.test")
	dbfx.Member(t, testWorkspaceID, peer, "member")
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)
	dbfx.Exec(t, `INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, '{"auto_archive_on_agent_trigger": "muted"}')
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences`, testWorkspaceID, testUserID)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID)
	seed := func(user, kind string, details any) string {
		t.Helper()
		id := uuidToString(dbid.NewV7())
		dbfx.Exec(t, `
			INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
			VALUES ($1, $2, 'member', $3, $4, 'info', $5, 'settle', $6::jsonb)
		`, id, testWorkspaceID, user, kind, f.issueID, details)
		return id
	}
	mention := seed(testUserID, "mentioned", `{"comment_id":"c-1"}`)
	assigned := seed(testUserID, "issue_assigned", nil)
	question := seed(testUserID, "agent_question", `{"comment_id":"`+q.ID+`"}`)
	approval := seed(testUserID, "app_action_requested", `{"request_id":"r-1"}`)
	peers := seed(peer, "mentioned", `{"comment_id":"c-1"}`)
	check := func(when, id string, settled bool) {
		t.Helper()
		if dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND NOT archived
			AND ((details->>'settled_at')::timestamptz >= created_at) IS NOT DISTINCT FROM $2::boolean`, id, map[bool]any{true: true}[settled]) != 1 {
			t.Errorf("%s: want %s kept with settled=%v", when, id, settled)
		}
	}
	comment := func(body map[string]any) {
		t.Helper()
		req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body)
		testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated)
	}

	comment(map[string]any{"content": "noted", "suppress_agent_ids": []string{f.agentID}})
	check("a comment that starts nobody", mention, false)

	comment(map[string]any{"content": "please go on", "parent_id": q.ID})
	if n := questionTaskCount(t, f.issueID, f.agentID); n == 0 {
		t.Fatal("the reply did not reach the agent")
	}
	for id, settled := range map[string]bool{mention: true, assigned: true, question: false, approval: false, peers: false} {
		check("a reply that starts the agent", id, settled)
	}
	if dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND details->>'comment_id' = 'c-1'`, mention) != 1 {
		t.Error("the mention lost where it points")
	}
}

// Dismissing follows the answer's permission rule for as long as the asking
// agent's record exists, archived included, and opens up once it is deleted.
func TestAgentQuestionDismissNeedsPermissionWhileTheAgentExists(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))

	t.Run("an agent cannot dismiss", func(t *testing.T) {
		req := agentRequest(http.MethodPost, "/api/comments/"+question.ID+"/question-dismiss", nil, f.agentID, f.taskID)
		testutil.Call(t, testHandler.DismissCommentQuestion, withURLParam(req, "commentId", question.ID)).Want(http.StatusForbidden)
	})

	t.Run("a plain comment cannot be dismissed", func(t *testing.T) {
		dismissQuestion(t, f.triggerID).Want(http.StatusBadRequest)
	})

	otherOwner := dbfx.User(t, "Question owner", "question-dismiss-owner@multica.test")
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'private', owner_id = $2 WHERE id = $1`, f.agentID, otherOwner)
	dismissQuestion(t, question.ID).Want(http.StatusForbidden)
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 1 {
		t.Fatal("a refused dismissal must leave the question open")
	}

	// Archiving can be undone and a dismissal cannot, so an archived agent's
	// question stays closed to a member who could not have answered it.
	dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, f.agentID)
	dbfx.Cleanup(t, `UPDATE agent SET archived_at = NULL WHERE id = $1`, f.agentID)
	dismissQuestion(t, question.ID).Want(http.StatusForbidden)
	if open := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); open != 1 {
		t.Fatal("an archived agent's question must stay open for its owner")
	}

	// With the agent's record gone nobody can answer, so the question must
	// not stay open for good. Pointing the question at an agent id that does
	// not exist is what a deleted agent leaves behind.
	dbfx.Exec(t, `UPDATE comment SET author_id = $2 WHERE id = $1`, question.ID, uuidToString(dbid.NewV7()))
	dismissQuestion(t, question.ID).Want(http.StatusOK)
}

// An answer delete and a dismissal of the reopened question can interleave:
// the delete commits, a member dismisses right away, and only then does the
// delete request get to its notifications. The reminder is restored inside
// the delete's commit and retired inside the dismissal's, so the late
// notification step cannot bring it back for a closed question (MUL-11760).
func TestAgentQuestionDismissAfterAnswerDeleteKeepsFollowUp(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	var answered AnswerCommentQuestionResponse
	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated).JSON(&answered)
	// The answer retired the question's reminder.
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details, archived)
		VALUES ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'question', 'body', 'agent', $5, jsonb_build_object('comment_id', $6::text), true)
	`, uuidToString(dbid.NewV7()), testWorkspaceID, testUserID, f.issueID, f.agentID, question.ID)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)
	openReminders := func() int {
		return dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'agent_question' AND NOT archived`, f.issueID)
	}

	// The delete's transaction commits: the question and its reminder are back.
	deleted, err := testHandler.deleteComment(context.Background(), parseUUID(answered.Answer.ID), parseUUID(testWorkspaceID))
	if err != nil {
		t.Fatalf("delete answer: %v", err)
	}
	if len(deleted.ReopenedQuestions) != 1 || len(deleted.RestoredReminders) != 1 {
		t.Fatalf("the delete should reopen the question and restore its reminder, got %d questions, %d reminders",
			len(deleted.ReopenedQuestions), len(deleted.RestoredReminders))
	}
	if n := openReminders(); n != 1 {
		t.Fatalf("the reminder should be restored with the reopen, %d open", n)
	}

	// Another member dismisses before the delete request notifies anyone.
	dismissQuestion(t, question.ID).Want(http.StatusOK)
	if n := openReminders(); n != 0 {
		t.Fatalf("the dismissal should retire the reminder, %d open", n)
	}

	// The delete request's notification step runs last.
	del := newRequest(http.MethodDelete, "/api/comments/"+answered.Answer.ID, nil)
	testHandler.announceReopenedQuestions(del, deleted, "member", testUserID)
	if n := openReminders(); n != 0 {
		t.Fatalf("a closed question cannot ask for answers again, %d open", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'question_follow_up' AND NOT archived AND read`, f.issueID); n != 1 {
		t.Fatalf("the dismissed question must stay in the inbox, got %d follow-ups", n)
	}
}

func TestAgentQuestionAnswerWithSupplementalNote(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	// Over-limit note is rejected without closing the question.
	answerQuestionWithNote(
		t,
		question.ID,
		[]map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}},
		strings.Repeat("x", agentquestion.MaxNoteRunes+1),
	).Want(http.StatusBadRequest)

	var answered AnswerCommentQuestionResponse
	answerQuestionWithNote(
		t,
		question.ID,
		[]map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}},
		"  Keep legacy projects untouched.\nSkip mobile for now.  ",
	).Want(http.StatusCreated).JSON(&answered)

	var payload agentquestion.AnswerPayload
	if err := json.Unmarshal(answered.Answer.QuestionAnswer, &payload); err != nil {
		t.Fatalf("decode answer payload: %v", err)
	}
	if payload.Note != "Keep legacy projects untouched.\nSkip mobile for now." {
		t.Fatalf("stored note mismatch: %q", payload.Note)
	}
	wantSuffix := "\n\nAdditional note:\nKeep legacy projects untouched.\nSkip mobile for now."
	if !strings.HasSuffix(answered.Answer.Content, wantSuffix) {
		t.Fatalf("rendered answer content missing note suffix %q:\n%s", wantSuffix, answered.Answer.Content)
	}
}

// Quotes saved in the thread go out with the answer, alone if need be, and
// start only the asking agent even when a note mentions another one (MUL-12053).
func TestAgentQuestionAnswerWithAnnotations(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	answer := func(annotations ...map[string]any) *testutil.Response {
		req := newRequest(http.MethodPost, "/api/comments/"+question.ID+"/question-answer",
			map[string]any{"answers": []map[string]any{}, "annotations": annotations})
		return testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", question.ID))
	}

	// Nothing to say, and a quote without a note, leave the question open.
	answer().Want(http.StatusBadRequest)
	answer(map[string]any{"quote": "send an email", "note": " "}).Want(http.StatusBadRequest)

	var answered AnswerCommentQuestionResponse
	answer(map[string]any{
		"quote": "send an email",
		"note":  "Notify in the app, like [@Everyone](mention://all/all) said.",
	}).Want(http.StatusCreated).JSON(&answered)

	var payload agentquestion.AnswerPayload
	if err := json.Unmarshal(answered.Answer.QuestionAnswer, &payload); err != nil {
		t.Fatalf("decode answer payload: %v", err)
	}
	want := agentquestion.Annotation{Quote: "send an email", Note: "Notify in the app, like @Everyone said."}
	if len(payload.Annotations) != 1 || payload.Annotations[0] != want {
		t.Fatalf("stored annotations = %+v, want %+v", payload.Annotations, want)
	}
	if suffix := "\n\nAnnotations:\n\n> send an email\n\n" + want.Note; !strings.HasSuffix(answered.Answer.Content, suffix) {
		t.Fatalf("answer content missing %q:\n%s", suffix, answered.Answer.Content)
	}
	if runs := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND trigger_comment_id = $2`, f.issueID, answered.Answer.ID); runs != 1 {
		t.Fatalf("expected one run for the answer, got %d", runs)
	}
}

// A person can leave questions unanswered, or write only a note. Either one
// closes the card, starts the agent, and says what was not answered (MUL-12056).
func TestAgentQuestionPartialAnswerStartsTheAgent(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []map[string]any
		note    string
		stored  int
	}{
		"one of two answered": {answers: []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}}, stored: 1},
		"only a note":         {note: "Go with what you recommend."},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSupplementFixture(t, "claude", "running", false)
			dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
			body := exportQuestionBody(f.triggerID)
			payload := body["question"].(map[string]any)
			payload["questions"] = append(payload["questions"].([]map[string]any), map[string]any{
				"id": "notify", "title": "How should people hear about it?",
				"options": []map[string]any{{"id": "inbox", "label": "Inbox"}, {"id": "email", "label": "Email"}},
			})
			question := postAgentComment(t, f.issueID, f.agentID, f.taskID, body)
			dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

			var answered AnswerCommentQuestionResponse
			answerQuestionWithNote(t, question.ID, tc.answers, tc.note).Want(http.StatusCreated).JSON(&answered)
			if answered.Question.QuestionAnsweredAt == nil || !answered.AgentStarted {
				t.Fatalf("the card must close and start the agent: %+v", answered)
			}
			if !strings.Contains(answered.Answer.Content, "How should people hear about it?\n- Not answered") {
				t.Fatalf("the agent is not told what was left unanswered:\n%s", answered.Answer.Content)
			}
			var stored agentquestion.AnswerPayload
			if err := json.Unmarshal(answered.Answer.QuestionAnswer, &stored); err != nil {
				t.Fatalf("decode answer payload: %v", err)
			}
			if stored.Answers == nil || len(stored.Answers) != tc.stored {
				t.Fatalf("stored answers = %#v, want %d", stored.Answers, tc.stored)
			}
			if n := questionTaskCount(t, f.issueID, f.agentID); n != 1 {
				t.Fatalf("want one follow-up run, got %d", n)
			}
		})
	}
}

// Unarchiving a sibling notification on an issue must not resurrect an
// already-answered or dismissed agent_question row, while still restoring a
// still-open agent_question sibling.
func TestUnarchiveInboxByIssueSkipsClosedAgentQuestions(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)

	closedQuestion := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	openQuestion := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	dismissQuestion(t, closedQuestion.ID).Want(http.StatusOK)

	closedInboxID := uuidToString(dbid.NewV7())
	openInboxID := uuidToString(dbid.NewV7())
	commentInboxID := uuidToString(dbid.NewV7())
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details, archived)
		VALUES
		  ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'closed q', 'body', 'agent', $5, jsonb_build_object('comment_id', $6::text), true),
		  ($7, $2, 'member', $3, 'agent_question', 'action_required', $4, 'open q', 'body', 'agent', $5, jsonb_build_object('comment_id', $8::text), true),
		  ($9, $2, 'member', $3, 'new_comment', 'info', $4, 'comment', 'hello', 'agent', $5, '{}'::jsonb, true)
	`, closedInboxID, testWorkspaceID, testUserID, f.issueID, f.agentID, closedQuestion.ID, openInboxID, openQuestion.ID, commentInboxID)

	req := newRequest(http.MethodPost, "/api/inbox/"+commentInboxID+"/unarchive", nil)
	testutil.Call(t, testHandler.UnarchiveInboxItem, withURLParam(req, "id", commentInboxID)).Want(http.StatusOK)

	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND archived`, closedInboxID); n != 1 {
		t.Fatal("unarchiving a sibling must keep a closed agent_question archived")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND NOT archived`, openInboxID); n != 1 {
		t.Fatal("unarchiving a sibling must still restore an open agent_question")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND NOT archived`, commentInboxID); n != 1 {
		t.Fatal("target notification must be restored")
	}
}

// Directly targeting a closed agent_question via POST /api/inbox/{id}/unarchive
// must keep that closed question archived while still restoring any eligible
// sibling notifications on the issue (and return 200 with count=0 when it is
// the only row).
func TestUnarchiveClosedAgentQuestionDirectly(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)

	closedQuestion := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	openQuestion := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	dismissQuestion(t, closedQuestion.ID).Want(http.StatusOK)

	closedInboxID := uuidToString(dbid.NewV7())
	openInboxID := uuidToString(dbid.NewV7())
	commentInboxID := uuidToString(dbid.NewV7())
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details, archived)
		VALUES
		  ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'closed q', 'body', 'agent', $5, jsonb_build_object('comment_id', $6::text), true),
		  ($7, $2, 'member', $3, 'agent_question', 'action_required', $4, 'open q', 'body', 'agent', $5, jsonb_build_object('comment_id', $8::text), true),
		  ($9, $2, 'member', $3, 'new_comment', 'info', $4, 'comment', 'hello', 'agent', $5, '{}'::jsonb, true)
	`, closedInboxID, testWorkspaceID, testUserID, f.issueID, f.agentID, closedQuestion.ID, openInboxID, openQuestion.ID, commentInboxID)

	var resp inboxWriteResponse
	req := newRequest(http.MethodPost, "/api/inbox/"+closedInboxID+"/unarchive", nil)
	testutil.Call(t, testHandler.UnarchiveInboxItem, withURLParam(req, "id", closedInboxID)).Want(http.StatusOK).JSON(&resp)

	if !resp.Archived {
		t.Fatal("response item must remain archived for a closed agent_question")
	}
	if resp.Count != 2 {
		t.Fatalf("count = %d, want 2 restored siblings", resp.Count)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND archived`, closedInboxID); n != 1 {
		t.Fatal("direct unarchive must keep a closed agent_question archived")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND NOT archived`, openInboxID); n != 1 {
		t.Fatal("direct unarchive on a closed question must still restore an open agent_question sibling")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE id = $1 AND NOT archived`, commentInboxID); n != 1 {
		t.Fatal("direct unarchive on a closed question must still restore a comment sibling")
	}

	// Repeating when no archived siblings remain returns 200 with count=0 and
	// keeps the closed question archived.
	var soleResp inboxWriteResponse
	req2 := newRequest(http.MethodPost, "/api/inbox/"+closedInboxID+"/unarchive", nil)
	testutil.Call(t, testHandler.UnarchiveInboxItem, withURLParam(req2, "id", closedInboxID)).Want(http.StatusOK).JSON(&soleResp)
	if !soleResp.Archived || soleResp.Count != 0 {
		t.Fatalf("sole closed question unarchive = (archived=%v, count=%d), want (true, 0)", soleResp.Archived, soleResp.Count)
	}
}

// Answering a question must retire its agent_question inbox item before 201
// returns so an immediate primary read (?fresh=1) observes it archived without
// racing the async notification listener.
func TestAnswerCommentQuestionArchivesQuestionInboxBeforeResponse(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, f.issueID)

	question := postAgentComment(t, f.issueID, f.agentID, f.taskID, exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	dbfx.Exec(t, `
		INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, body, actor_type, actor_id, details)
		VALUES ($1, $2, 'member', $3, 'agent_question', 'action_required', $4, 'question', 'body', 'agent', $5, jsonb_build_object('comment_id', $6::text))
	`, uuidToString(dbid.NewV7()), testWorkspaceID, testUserID, f.issueID, f.agentID, question.ID)

	answerQuestion(t, question.ID, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated)

	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'agent_question' AND NOT archived`, f.issueID); n != 0 {
		t.Fatalf("answered question reminder must be archived before 201 returns, %d still open", n)
	}
}

// Every way of reading comments returns the same comment, so a question card
// reads as open, answered or dismissed whichever one the reader picked
// (MUL-12066). The thread-aware reads used to copy columns by hand and left the
// question's out.
func TestListCommentsReportQuestionStateInEveryReadMode(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)

	list := func(t *testing.T, query string) map[string]map[string]any {
		t.Helper()
		var rows []map[string]any
		req := newRequest(http.MethodGet, "/api/issues/"+f.issueID+"/comments?"+query, nil)
		testutil.Call(t, testHandler.ListComments, withURLParam(req, "id", f.issueID)).Want(http.StatusOK).JSON(&rows)
		byID := make(map[string]map[string]any, len(rows))
		for _, row := range rows {
			byID[row["id"].(string)] = row
		}
		return byID
	}

	// Three cards in one thread, then three that start threads of their own,
	// which is where roots_only can see them.
	type cards struct{ open, answered, answer, dismissed string }
	ask := func(body map[string]any) cards {
		c := cards{
			open:      postAgentComment(t, f.issueID, f.agentID, f.taskID, body).ID,
			answered:  postAgentComment(t, f.issueID, f.agentID, f.taskID, body).ID,
			dismissed: postAgentComment(t, f.issueID, f.agentID, f.taskID, body).ID,
		}
		answerQuestion(t, c.answered, []map[string]any{{"question_id": "scope", "option_ids": []string{"all"}}}).Want(http.StatusCreated)
		dbfx.QueryRow(t, `SELECT id FROM comment WHERE parent_id = $1`, c.answered).Scan(&c.answer)
		dismissQuestion(t, c.dismissed).Want(http.StatusOK)
		return c
	}
	replies := ask(exportQuestionBody(f.triggerID))
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id = NULL WHERE id = $1`, f.taskID)
	rootBody := exportQuestionBody("")
	delete(rootBody, "parent_id")
	roots := ask(rootBody)

	full := list(t, "")
	assertStates := func(t *testing.T, rows map[string]map[string]any, c cards) {
		t.Helper()
		for id, want := range map[string]map[string]any{
			c.open:      {"question_open": true},
			c.answered:  {"question_answer_comment_id": c.answer, "question_answered_at": full[c.answered]["question_answered_at"]},
			c.dismissed: {"question_dismissed": true, "question_answered_at": full[c.dismissed]["question_answered_at"]},
		} {
			got := map[string]any{}
			for _, key := range []string{"question_open", "question_answered_at", "question_answer_comment_id", "question_dismissed"} {
				if v, ok := rows[id][key]; ok {
					got[key] = v
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("card %s state = %v, want %v", id, got, want)
			}
		}
	}
	assertStates(t, full, replies)
	assertStates(t, full, roots)
	for _, c := range []cards{replies, roots} {
		if full[c.answered]["question"] == nil || full[c.answer]["question_answer"] == nil {
			t.Fatalf("the default read lacks the structured card: question %v, answer %v", full[c.answered], full[c.answer])
		}
	}

	for _, mode := range []struct {
		query string
		cards cards
	}{
		{"", replies},
		{"", roots},
		{"since=2000-01-01T00:00:00Z", replies},
		{"since=2000-01-01T00:00:00Z", roots},
		{"thread=" + f.triggerID, replies},
		{"thread=" + f.triggerID + "&tail=30", replies},
		{"recent=10", replies},
		{"recent=10", roots},
		{"roots_only=true", roots},
		{"roots_only=true&since=2000-01-01T00:00:00Z", roots},
	} {
		t.Run(mode.query, func(t *testing.T) {
			rows := list(t, mode.query)
			assertStates(t, rows, mode.cards)
			for id, row := range rows {
				// The roots reads add these two; the rest is the same comment.
				delete(row, "reply_count")
				delete(row, "last_activity_at")
				if !reflect.DeepEqual(row, full[id]) {
					t.Errorf("comment %s differs from the default read:\n got %v\nwant %v", id, row, full[id])
				}
			}

			// Content repeats the whole card, so compact keeps only its state,
			// with or without summary.
			for _, projection := range []string{"compact=true", "summary=true&compact=true"} {
				rows := list(t, mode.query+"&"+projection)
				assertStates(t, rows, mode.cards)
				for id, row := range rows {
					if row["question"] != nil || row["question_answer"] != nil {
						t.Errorf("%s still returns the structured card on comment %s", projection, id)
					}
				}
			}

			// summary clips content, not the card: callers that sent it before
			// compact existed read the options and the answer from there.
			rows = list(t, mode.query+"&summary=true")
			assertStates(t, rows, mode.cards)
			for id, row := range rows {
				for _, key := range []string{"question", "question_answer"} {
					if !reflect.DeepEqual(row[key], full[id][key]) {
						t.Errorf("summary=true %s of comment %s = %v, want %v", key, id, row[key], full[id][key])
					}
				}
			}
		})
	}
}
