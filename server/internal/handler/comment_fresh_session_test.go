package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCreateCommentFreshSessionEnqueuesFreshTask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "Fresh Session Target", nil)
	runtimeID := handlerTestRuntimeID(t)
	issueID := dbfx.Issue(t, "fresh session comment trigger", testutil.Cols{
		"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	})

	w := httptest.NewRecorder()
	r := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":       "Start over from the current issue state",
		"fresh_session": true,
	}), "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode comment response: %v", err)
	}
	if !resp.FreshSession {
		t.Fatal("response fresh_session = false, want true")
	}
	var stored bool
	if err := testPool.QueryRow(ctx, `SELECT fresh_session FROM comment WHERE id=$1`, resp.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored comment: %v", err)
	}
	if !stored {
		t.Fatal("stored comment fresh_session = false, want true")
	}
	var forced bool
	if err := testPool.QueryRow(ctx, `
		SELECT COALESCE(force_fresh_session, false)
		FROM agent_task_queue
		WHERE issue_id=$1 AND agent_id=$2 AND status='queued'
	`, issueID, agentID).Scan(&forced); err != nil {
		t.Fatalf("read queued task: %v", err)
	}
	if !forced {
		t.Fatalf("queued task force_fresh_session = false, want true (runtime %s)", runtimeID)
	}
}

func TestCreateCommentFreshSessionRejectsSteering(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "fresh session steering conflict", testutil.Cols{"status": "in_progress"})
	w := httptest.NewRecorder()
	r := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":       "Start fresh",
		"fresh_session": true,
		"steer":         true,
	}), "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("CreateComment: expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "fresh_session") {
		t.Fatalf("error body = %q, want fresh_session conflict", w.Body.String())
	}
	var count int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM comment WHERE issue_id=$1`, issueID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("comments created = %d, want 0", count)
	}
}

func TestCommentDeliveryObligationReplayPreservesFreshSession(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "Fresh Replay Target", nil)
	issueID := dbfx.Issue(t, "fresh session obligation replay", testutil.Cols{
		"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	})
	commentID := dbfx.Comment(t, issueID, "Start a fresh session after replay", testutil.Cols{"fresh_session": true})
	if _, err := testHandler.Queries.UpsertCommentDeliveryObligation(ctx, commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
		WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(commentID), AgentID: parseUUID(agentID),
	})); err != nil {
		t.Fatalf("upsert obligation: %v", err)
	}
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity', lease_until='-infinity' WHERE comment_id=$1 AND agent_id=$2`, commentID, agentID)
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("drain obligations: %v", err)
	}
	var forced bool
	if err := testPool.QueryRow(ctx, `
		SELECT COALESCE(force_fresh_session, false)
		FROM agent_task_queue
		WHERE issue_id=$1 AND agent_id=$2 AND status='queued'
	`, issueID, agentID).Scan(&forced); err != nil {
		t.Fatalf("read replayed task: %v", err)
	}
	if !forced {
		t.Fatal("replayed task force_fresh_session = false, want true")
	}
}

func TestMergeFreshSessionCommentMarksPendingTaskFresh(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID := createHandlerTestAgent(t, "Fresh Merge Target", nil)
	runtimeID := handlerTestRuntimeID(t)
	issueID := dbfx.Issue(t, "fresh session merge", testutil.Cols{
		"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	})
	rootID := dbfx.Comment(t, issueID, "Initial instruction")
	freshCommentID := dbfx.Comment(t, issueID, "Start a fresh session for this follow-up", testutil.Cols{
		"parent_id": rootID, "fresh_session": true,
	})
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID, "trigger_comment_id": rootID, "status": "queued",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
		"originator_source": "comment_source", "trigger_evidence_kind": "comment", "trigger_evidence_ref_id": rootID,
	})

	agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	trigger := commentAgentTrigger{Agent: agent, Source: commentTriggerSourceIssueAssignee}
	accepted := commentDeliveryRecordForTest(t, parseUUID(freshCommentID), parseUUID(agentID))
	if !accepted.FreshSession {
		t.Fatal("accepted obligation fresh_session = false, want true copied from comment")
	}
	if result := testHandler.mergeCommentIntoPendingTask(ctx, issue, trigger, accepted, pgtype.Text{}); result != commentMergeSucceeded {
		t.Fatalf("merge result = %d, want commentMergeSucceeded", result)
	}
	var forced bool
	var triggerComment string
	if err := testPool.QueryRow(ctx, `
		SELECT COALESCE(force_fresh_session, false), trigger_comment_id::text
		FROM agent_task_queue WHERE id=$1
	`, taskID).Scan(&forced, &triggerComment); err != nil {
		t.Fatal(err)
	}
	if !forced {
		t.Fatal("merged task force_fresh_session = false, want true")
	}
	if triggerComment != freshCommentID {
		t.Fatalf("merged task trigger_comment_id = %s, want %s", triggerComment, freshCommentID)
	}
}
