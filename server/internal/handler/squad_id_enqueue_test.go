package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestCreateComment_SquadMentionStampsSquadIDOnLeaderTask locks the enqueue
// side of the MUL-3730 fix: when a comment @mentions a squad, the leader task
// it enqueues must carry squad_id on the task row, so the daemon claim handler
// can locate the squad and inject the briefing (keyed off is_leader_task +
// squad_id, not issue assignee). The issue here is NOT assigned to the squad —
// exactly the comment-mention path that the old issue-assignee gate missed.
func TestCreateComment_SquadMentionStampsSquadIDOnLeaderTask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	var leaderID string
	if err := testPool.QueryRow(ctx, `
		SELECT id FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1
	`, testWorkspaceID).Scan(&leaderID); err != nil {
		t.Fatalf("load leader agent: %v", err)
	}

	var squadID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		VALUES ($1, 'Squad ID Stamp Squad', '', $2, $3)
		RETURNING id
	`, testWorkspaceID, leaderID, testUserID).Scan(&squadID); err != nil {
		t.Fatalf("create squad: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, squadID) })

	// Issue assigned to nobody (definitely not the squad) — the leader task is
	// produced purely by the @squad comment mention.
	var issueID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO issue (workspace_id, creator_type, creator_id, title)
		VALUES ($1, 'member', $2, 'squad_id stamp test')
		RETURNING id
	`, testWorkspaceID, testUserID).Scan(&issueID); err != nil {
		t.Fatalf("create issue: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1`, issueID)
	})

	w := httptest.NewRecorder()
	r := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "[@Squad](mention://squad/" + squadID + ") please handle this",
	})
	r = withURLParam(r, "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}

	// The leader task must be queued AND carry squad_id = squadID, with
	// is_leader_task = true.
	var gotSquadID string
	var isLeader bool
	if err := testPool.QueryRow(ctx, `
		SELECT squad_id::text, is_leader_task
		FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
	`, issueID, leaderID).Scan(&gotSquadID, &isLeader); err != nil {
		t.Fatalf("load leader task: %v", err)
	}
	if gotSquadID != squadID {
		t.Fatalf("leader task squad_id = %q, want %q", gotSquadID, squadID)
	}
	if !isLeader {
		t.Fatalf("leader task is_leader_task = false, want true")
	}
}

// TestCreateRetryTask_InheritsSquadID locks the retry-clone contract for the
// MUL-3730 fix: a retried leader task must inherit squad_id from its parent so
// the squad-leader briefing keeps being injected across retries. Parallels
// TestCreateRetryTask_InheritsIsLeaderTask.
func TestCreateRetryTask_InheritsSquadID(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadCommentTriggerFixture(t)
	issueID := uuidToString(fx.Issue.ID)

	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	})

	var runtimeID string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id FROM agent WHERE id = $1`, fx.LeaderID).Scan(&runtimeID); err != nil {
		t.Fatalf("load runtime: %v", err)
	}

	var parentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, attempt, max_attempts, is_leader_task, squad_id)
		VALUES ($1, $2, $3, 'failed', 1, 3, TRUE, $4)
		RETURNING id
	`, fx.LeaderID, runtimeID, issueID, fx.SquadID).Scan(&parentID); err != nil {
		t.Fatalf("seed parent task: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1 OR parent_task_id = $1`, parentID)
	})

	child, err := testHandler.Queries.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: util.MustParseUUID(parentID)})
	if err != nil {
		t.Fatalf("CreateRetryTask: %v", err)
	}
	if !child.SquadID.Valid || util.UUIDToString(child.SquadID) != fx.SquadID {
		t.Fatalf("child.SquadID = %v (valid=%v), want %s", util.UUIDToString(child.SquadID), child.SquadID.Valid, fx.SquadID)
	}
	if !child.IsLeaderTask {
		t.Fatalf("child.IsLeaderTask = false, want true (provenance must survive retry)")
	}
}

// TestCreateComment_LeaderAgentMentionOnAssignedSquadIssueIsLeaderTask covers
// #8875: an explicit @agent mention of the leader of the squad the issue is
// assigned to must enqueue a leader task (is_leader_task + squad_id), exactly
// like the implicit squad-assignee wake, so the leader can record
// `multica squad activity`. A plain @agent mention of a non-leader stays a
// plain mention task.
func TestCreateComment_LeaderAgentMentionOnAssignedSquadIssueIsLeaderTask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, author := range []string{"member", "worker"} {
		t.Run(author, func(t *testing.T) {
			ctx := context.Background()
			fx := newSquadCommentTriggerFixture(t)
			issueID := uuidToString(fx.Issue.ID)
			t.Cleanup(func() {
				testPool.Exec(context.Background(), `DELETE FROM activity_log WHERE issue_id = $1`, issueID)
				testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
				testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
			})

			w := httptest.NewRecorder()
			r := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
				"content": "[@Leader](mention://agent/" + fx.LeaderID + ") and [@Other](mention://agent/" + fx.OtherID + ") please review",
			})
			r = withURLParam(r, "id", issueID)
			expectedAuthorType, expectedAuthorID := "member", testUserID
			if author == "worker" {
				workerID := createHandlerTestAgent(t, "Leader Mention Worker", nil)
				dbfx.SquadMember(t, fx.SquadID, "agent", workerID)
				workerTaskID := dbfx.Task(t, workerID, testutil.Cols{
					"runtime_id": handlerTestRuntimeID(t), "issue_id": issueID,
					"status": "running", "squad_id": fx.SquadID,
				})
				r.Header.Set("X-Agent-ID", workerID)
				r.Header.Set("X-Task-ID", workerTaskID)
				expectedAuthorType, expectedAuthorID = "agent", workerID
			}
			testHandler.CreateComment(w, r)
			if w.Code != http.StatusCreated {
				t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
			}
			var authorType, authorID string
			if err := testPool.QueryRow(ctx, `SELECT author_type, author_id FROM comment WHERE issue_id = $1`, issueID).Scan(&authorType, &authorID); err != nil {
				t.Fatal(err)
			}
			if authorType != expectedAuthorType || authorID != expectedAuthorID {
				t.Fatalf("comment actor = %s/%s, want %s/%s", authorType, authorID, expectedAuthorType, expectedAuthorID)
			}

			load := func(agentID string) (string, string, bool) {
				t.Helper()
				var squadID *string
				var isLeader bool
				var taskID string
				if err := testPool.QueryRow(ctx, `
			SELECT id, squad_id::text, is_leader_task
			FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, issueID, agentID).Scan(&taskID, &squadID, &isLeader); err != nil {
					t.Fatalf("load task for agent %s: %v", agentID, err)
				}
				if squadID == nil {
					return taskID, "", isLeader
				}
				return taskID, *squadID, isLeader
			}

			leaderTaskID, squadID, isLeader := load(fx.LeaderID)
			if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, leaderTaskID); err != nil {
				t.Fatal(err)
			}
			testutil.Call(t, testHandler.RecordSquadLeaderEvaluation,
				evaluationRequest(issueID, fx.LeaderID, leaderTaskID, "no_action")).Want(http.StatusCreated)
			got := loadEvaluations(t, issueID)
			if len(got) != 1 || got[0].ActorID != fx.LeaderID || got[0].SquadID != fx.SquadID || got[0].Outcome != "no_action" {
				t.Fatalf("leader mention did not persist its evaluation: %+v", got)
			}
			if !isLeader || squadID != fx.SquadID {
				t.Fatalf("leader mention task: is_leader_task=%v squad_id=%q, want true / %q", isLeader, squadID, fx.SquadID)
			}
			if _, squadID, isLeader := load(fx.OtherID); isLeader || squadID != "" {
				t.Fatalf("non-leader mention task: is_leader_task=%v squad_id=%q, want false / empty", isLeader, squadID)
			}
		})
	}
}

func TestCreateComment_PlainReplyToAssignedSquadLeaderKeepsLeaderRole(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	runtimeID := dbfx.Runtime(t, "Squad reply runtime")
	leaderID := dbfx.Agent(t, "Squad reply leader", runtimeID)
	squadID := dbfx.Squad(t, "Squad reply", leaderID)
	issueID := dbfx.Issue(t, "Continue a squad conversation", testutil.Cols{
		"assignee_type": "squad",
		"assignee_id":   squadID,
	})

	rootID := postCommentForTriggerPreviewTest(t, issueID, map[string]any{
		"content": "[@Leader](mention://agent/" + leaderID + ") please coordinate the review",
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE trigger_comment_id = $1`, rootID)

	replyID := postCommentForTriggerPreviewTest(t, issueID, map[string]any{
		"content":   "Please continue with verification.",
		"parent_id": rootID,
	})

	var taskID, gotSquadID string
	var isLeader bool
	dbfx.QueryRow(t, `
		SELECT id, is_leader_task, COALESCE(squad_id::text, '')
		FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND trigger_comment_id = $3 AND status = 'queued'
	`, issueID, leaderID, replyID).Scan(&taskID, &isLeader, &gotSquadID)
	if !isLeader || gotSquadID != squadID {
		t.Fatalf("reply task: is_leader_task=%v squad_id=%q, want true / %q", isLeader, gotSquadID, squadID)
	}

	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, taskID)
	testutil.Call(t, testHandler.RecordSquadLeaderEvaluation,
		evaluationRequest(issueID, leaderID, taskID, "no_action")).Want(http.StatusCreated)
}
