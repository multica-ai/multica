package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCreateComment_RootAgentMentionContinuationUsesCurrentSquadRole(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name       string
		wantLeader bool
	}{
		{name: "assigned squad's current leader", wantLeader: true},
		{name: "ordinary agent"},
		{name: "reassigned issue"},
		{name: "replaced leader"},
		{name: "archived squad"},
		{name: "invoke permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID := handlerTestRuntimeID(t)
			leaderID := dbfx.Agent(t, "Root mention leader", runtimeID)
			otherID := dbfx.Agent(t, "Other root mention agent", runtimeID)
			squadID := dbfx.Squad(t, "Root mention squad", leaderID)
			assigneeType, assigneeID, targetID := "squad", squadID, leaderID
			authorID := testUserID
			switch tc.name {
			case "ordinary agent":
				targetID = otherID
			case "reassigned issue":
				assigneeType, assigneeID = "agent", otherID
			case "replaced leader":
				dbfx.Exec(t, `UPDATE squad SET leader_id = $1 WHERE id = $2`, otherID, squadID)
			case "archived squad":
				dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, squadID)
			case "invoke permission denied":
				authorID = dbfx.User(t, "Squad reply member", "squad-reply-"+uuid.NewString()+"@multica.test")
				dbfx.Member(t, testWorkspaceID, authorID, "member")
			}
			issueID := dbfx.Issue(t, "Root mention role", testutil.Cols{"assignee_type": assigneeType, "assignee_id": assigneeID})
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
			dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)
			rootID := dbfx.Comment(t, issueID, fmt.Sprintf("[@Owner](mention://agent/%s) please look", targetID))
			parentID := dbfx.Comment(t, issueID, "Adding context", testutil.Cols{"parent_id": rootID})
			req := idempotentCommentRequest(issueID, "", map[string]any{"content": "Any update?", "parent_id": parentID})
			req.Header.Set("X-User-ID", authorID)
			var reply CommentResponse
			testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&reply)

			if tc.name == "invoke permission denied" {
				if count := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID); count != 0 {
					t.Fatalf("restricted continuation created %d tasks", count)
				}
				return
			}
			var gotAgent, gotSquad string
			var gotLeader bool
			dbfx.QueryRow(t, `SELECT agent_id, is_leader_task, COALESCE(squad_id::text, '')
				FROM agent_task_queue WHERE issue_id = $1 AND trigger_comment_id = $2`, issueID, reply.ID).Scan(&gotAgent, &gotLeader, &gotSquad)
			wantSquad := ""
			if tc.wantLeader {
				wantSquad = squadID
			}
			if gotAgent != targetID || gotLeader != tc.wantLeader || gotSquad != wantSquad {
				t.Fatalf("continuation agent/leader/squad = %s/%t/%s, want %s/%t/%s",
					gotAgent, gotLeader, gotSquad, targetID, tc.wantLeader, wantSquad)
			}
		})
	}
}

func TestCreateComment_SquadLeaderReplyDispatchReceipt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	workerRuntime := createClaimReclaimRuntime(t, context.Background(), "Delegated worker runtime")
	workerID := dbfx.Agent(t, "Delegated worker", workerRuntime)
	_, sourceTaskID, issueID, post := newSquadLeaderReplyDispatch(t, workerID)

	var first, replay CommentResponse
	post(http.StatusCreated).JSON(&first)
	var taskID, sourceCommentID string
	dbfx.QueryRow(t, `SELECT id, trigger_comment_id FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`,
		issueID, workerID).Scan(&taskID, &sourceCommentID)
	outcome := findCommentOutcome(t, first.TriggerOutcomes, workerID)
	if first.SourceTaskID == nil || *first.SourceTaskID != sourceTaskID || sourceCommentID != first.ID ||
		outcome.TaskID != taskID || outcome.Status != DispatchQueued {
		t.Fatalf("reply/receipt/task linkage for comment %s = %v / %+v / %s:%s", first.ID, first.SourceTaskID, outcome, taskID, sourceCommentID)
	}

	claimAndStartSquadReplyTask(t, workerRuntime, taskID)
	replayed := post(http.StatusOK)
	replayed.JSON(&replay)
	if replayed.Header().Get(commentIdempotencyReplayedHeader) != "true" || first.ID != replay.ID ||
		replay.DispatchUnconfirmed || findCommentOutcome(t, replay.TriggerOutcomes, workerID) != outcome {
		t.Fatalf("retry did not replay the same comment/task receipt: %+v", replay)
	}
	if count := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, workerID); count != 1 {
		t.Fatalf("keyed reply created %d worker tasks, want 1", count)
	}
}

func TestCreateComment_SquadLeaderReplyDispatchFailureNotice(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	t.Run("permission refused", func(t *testing.T) {
		ownerID := dbfx.User(t, "Private worker owner", "squad-reply-worker-"+uuid.NewString()+"@multica.test")
		privateID := dbfx.Agent(t, "Private worker", handlerTestRuntimeID(t), testutil.Cols{"owner_id": ownerID})
		_, _, issueID, post := newSquadLeaderReplyDispatch(t, privateID)
		var reply, replay CommentResponse
		post(http.StatusCreated).JSON(&reply)
		post(http.StatusOK).JSON(&replay)
		if reply.ID != replay.ID || findCommentOutcome(t, replay.TriggerOutcomes, privateID).ReasonCode != ReasonInvocationNotAllowed {
			t.Fatalf("permission refusal receipt = %+v", replay)
		}
		if count := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, privateID); count != 0 {
			t.Fatalf("private target got %d tasks", count)
		}
		assertSquadDispatchNotice(t, issueID, reply.ID, "Worker alias", "permission not granted")
	})
	t.Run("target has no runtime", func(t *testing.T) {
		workerID := dbfx.Agent(t, "Worker without runtime", "")
		_, _, issueID, post := newSquadLeaderReplyDispatch(t, workerID)
		var reply CommentResponse
		post(http.StatusCreated).JSON(&reply)
		if outcome := findCommentOutcome(t, reply.TriggerOutcomes, workerID); outcome.Status != DispatchBlocked || outcome.ReasonCode != ReasonAgentRuntimeRequired {
			t.Fatalf("runtime refusal receipt = %+v", outcome)
		}
		assertSquadDispatchNotice(t, issueID, reply.ID, "Worker alias", "needs a runtime")
	})
	t.Run("dispatch receipt unavailable", func(t *testing.T) {
		workerID := dbfx.Agent(t, "Worker with unconfirmed receipt", handlerTestRuntimeID(t))
		key, _, issueID, post := newSquadLeaderReplyDispatch(t, workerID)
		var reply, replay CommentResponse
		post(http.StatusCreated).JSON(&reply)
		// Model interruption after the comment was committed but before its
		// dispatch result was saved. A keyed retry must never redispatch it.
		for _, stored := range []any{nil, "{}"} {
			dbfx.Exec(t, `UPDATE comment_idempotency_receipt SET trigger_outcomes = $2::jsonb WHERE idempotency_key = $1`, key, stored)
			post(http.StatusOK).JSON(&replay)
			if replay.ID != reply.ID || !replay.DispatchUnconfirmed {
				t.Fatalf("unconfirmed dispatch replay = %+v", replay)
			}
		}
		assertSquadDispatchNotice(t, issueID, reply.ID, "could not be confirmed", "before retrying")
		if count := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, workerID); count != 1 {
			t.Fatalf("unconfirmed retry left %d worker tasks, want 1", count)
		}
	})
}

func newSquadLeaderReplyDispatch(t *testing.T, workerID string) (key, leaderTaskID, issueID string, post func(int) *testutil.Response) {
	t.Helper()
	runtimeID := dbfx.Runtime(t, "Delegating squad runtime")
	leaderID := dbfx.Agent(t, "Delegating squad leader", runtimeID)
	squadID := dbfx.Squad(t, "Delegating squad", leaderID)
	issueID = dbfx.Issue(t, "Leader reply delegation", testutil.Cols{"assignee_type": "squad", "assignee_id": squadID, "status": "in_progress"})
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)
	rootID := dbfx.Comment(t, issueID, fmt.Sprintf("[@Lead](mention://agent/%s) track this", leaderID))
	var reply CommentResponse
	testutil.Call(t, testHandler.CreateComment, idempotentCommentRequest(issueID, "", map[string]any{"content": "Please follow up", "parent_id": rootID})).
		Want(http.StatusCreated).JSON(&reply)
	dbfx.QueryRow(t, `SELECT id FROM agent_task_queue
		WHERE issue_id = $1 AND trigger_comment_id = $2 AND agent_id = $3`, issueID, reply.ID, leaderID).Scan(&leaderTaskID)
	leader := claimAndStartSquadReplyTask(t, runtimeID, leaderTaskID)
	if !leader.LeaderRoleResolved || !leader.IsLeaderTask || leader.TriggerCommentID == nil || *leader.TriggerCommentID != reply.ID {
		t.Fatalf("claim for task %s did not carry the leader role and trigger reply %s", leaderTaskID, reply.ID)
	}

	key = newCommentIdempotencyKey(t)
	body := map[string]any{"content": fmt.Sprintf("[@Worker alias](mention://agent/%s) please take over", workerID), "parent_id": reply.ID}
	create := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.CreateComment))
	post = func(wantStatus int) *testutil.Response {
		t.Helper()
		req := idempotentCommentRequest(issueID, key, body)
		req.Header.Set("Authorization", "Bearer "+leader.AuthToken)
		return testutil.Call(t, create.ServeHTTP, req).Want(wantStatus)
	}
	return key, leaderTaskID, issueID, post
}

func claimAndStartSquadReplyTask(t *testing.T, runtimeID, taskID string) AgentTaskResponse {
	t.Helper()
	var claimed struct {
		Tasks []AgentTaskResponse `json:"tasks"`
	}
	testutil.Call(t, testHandler.ClaimTasksByRuntime, batchClaimRequest(testWorkspaceID, []string{runtimeID}, 1, "")).
		Want(http.StatusOK).JSON(&claimed)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != taskID || claimed.Tasks[0].AuthToken == "" || claimed.Tasks[0].DispatchedAt == nil {
		t.Fatalf("claim did not return the expected task %s with credentials", taskID)
	}
	task := claimed.Tasks[0]
	dispatchedAt, err := time.Parse(time.RFC3339Nano, *task.DispatchedAt)
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		Status string `json:"status"`
	}
	testutil.Call(t, testHandler.StartTask, startClaimRequest(taskID, runtimeID, dispatchedAt)).
		Want(http.StatusOK).JSON(&started)
	if started.Status != "running" {
		t.Fatalf("started task %s status = %s, want running", taskID, started.Status)
	}
	return task
}

func assertSquadDispatchNotice(t *testing.T, issueID, parentID string, snippets ...string) {
	t.Helper()
	read, comments := listComments(t, issueID, "thread="+parentID)
	if read.Code != http.StatusOK {
		t.Fatalf("list comments returned %d: %s", read.Code, read.Body.String())
	}
	var notices []string
	for _, comment := range comments {
		if comment.AuthorType == "system" && comment.ParentID != nil && *comment.ParentID == parentID {
			notices = append(notices, comment.Content)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("system replies for %s = %q, want exactly one", parentID, notices)
	}
	for _, snippet := range snippets {
		if !strings.Contains(notices[0], snippet) {
			t.Errorf("dispatch notice %q lacks %q", notices[0], snippet)
		}
	}
}
