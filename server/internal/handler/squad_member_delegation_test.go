package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// squadDelegationFixture is a squad led by one agent with a second agent as
// worker, plus an issue assigned to a plain agent. Assigning the issue to an
// agent rather than the squad keeps the assigned-leader fallback out of the
// picture, so the only routing under test is the mention or reply itself.
type squadDelegationFixture struct {
	SquadID  string
	LeaderID string
	WorkerID string
	IssueID  string
}

func newSquadDelegationFixture(t *testing.T) squadDelegationFixture {
	t.Helper()
	leaderID := createHandlerTestAgent(t, "delegation leader", nil)
	workerID := createHandlerTestAgent(t, "delegation worker", nil)
	squadID := dbfx.Squad(t, "Delegation squad", leaderID)
	dbfx.SquadMember(t, squadID, "agent", leaderID, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, squadID, "agent", workerID)
	issueID := dbfx.Issue(t, "leader delegates to a squad member", testutil.Cols{
		"assignee_type": "agent",
		"assignee_id":   leaderID,
	})
	// Tasks the handlers enqueue and comments they store are not dbfx rows.
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	return squadDelegationFixture{SquadID: squadID, LeaderID: leaderID, WorkerID: workerID, IssueID: issueID}
}

// seedRun records a finished run of agentID on the fixture issue with the
// given role columns. Running, never queued or dispatched, so it never
// collides with the pending-task dedup of the run the test expects the
// handler to enqueue — and stays non-terminal, because the mention gate
// resolves the invoking human only from a live authoring task: a comment a
// finished run leaves behind has no originator and is fail-closed against
// every target but an explicit workspace invocation grant.
func (fx squadDelegationFixture) seedRun(t *testing.T, agentID string, cols ...testutil.Cols) string {
	t.Helper()
	all := append([]testutil.Cols{{
		"runtime_id":          handlerTestRuntimeID(t),
		"issue_id":            fx.IssueID,
		"status":              "running",
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	}}, cols...)
	return dbfx.Task(t, agentID, all...)
}

func (fx squadDelegationFixture) postAsAgent(t *testing.T, agentID, taskID, content, parentID string) CommentResponse {
	t.Helper()
	body := map[string]any{"content": content}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+fx.IssueID+"/comments", body), "id", fx.IssueID)
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	var resp CommentResponse
	postSquadDelegationComment(t, req, &resp)
	return resp
}

func (fx squadDelegationFixture) postAsMember(t *testing.T, content, parentID string) CommentResponse {
	t.Helper()
	body := map[string]any{"content": content}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+fx.IssueID+"/comments", body), "id", fx.IssueID)
	var resp CommentResponse
	postSquadDelegationComment(t, req, &resp)
	return resp
}

func postSquadDelegationComment(t *testing.T, req *http.Request, out *CommentResponse) {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.CreateComment(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("decode comment response: %v", err)
	}
}

// queuedTaskRole reads the role columns of the agent's newest queued task on
// the fixture issue.
func (fx squadDelegationFixture) queuedTaskRole(t *testing.T, agentID string) (isLeader bool, squadID *string) {
	t.Helper()
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, fx.IssueID, agentID); n != 1 {
		t.Fatalf("queued tasks for agent = %d, want exactly 1", n)
	}
	dbfx.QueryRow(t, `
		SELECT is_leader_task, squad_id::text FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
	`, fx.IssueID, agentID).Scan(&isLeader, &squadID)
	return isLeader, squadID
}

func squadDelegationMention(agentID, text string) string {
	return "[@Target](mention://agent/" + agentID + ") " + text
}

// TestCreateComment_LeaderDelegationStampsSquadMemberTask pins when an
// @mention enqueues a squad-scoped worker task (is_leader_task=false with the
// squad stamped) rather than a plain direct-agent task (squad_id NULL). Only a
// squad leader's run naming one of its own agent members is a delegation.
func TestCreateComment_LeaderDelegationStampsSquadMemberTask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	cases := []struct {
		name       string
		arrange    func(t *testing.T, fx squadDelegationFixture) (authorID, taskID, mentionedID string)
		wantSquad  bool
		wantLeader bool
	}{
		{
			name: "leader run mentions a squad member",
			arrange: func(t *testing.T, fx squadDelegationFixture) (string, string, string) {
				taskID := fx.seedRun(t, fx.LeaderID, testutil.Cols{"is_leader_task": true, "squad_id": fx.SquadID})
				return fx.LeaderID, taskID, fx.WorkerID
			},
			wantSquad: true,
		},
		{
			name: "leader run mentions an agent outside the squad",
			arrange: func(t *testing.T, fx squadDelegationFixture) (string, string, string) {
				taskID := fx.seedRun(t, fx.LeaderID, testutil.Cols{"is_leader_task": true, "squad_id": fx.SquadID})
				return fx.LeaderID, taskID, createHandlerTestAgent(t, "delegation outsider", nil)
			},
			wantSquad: false,
		},
		{
			name: "a plain run of the same agent is not a leader delegation",
			arrange: func(t *testing.T, fx squadDelegationFixture) (string, string, string) {
				taskID := fx.seedRun(t, fx.LeaderID)
				return fx.LeaderID, taskID, fx.WorkerID
			},
			wantSquad: false,
		},
		{
			name: "leader run of an archived squad delegates nothing",
			arrange: func(t *testing.T, fx squadDelegationFixture) (string, string, string) {
				taskID := fx.seedRun(t, fx.LeaderID, testutil.Cols{"is_leader_task": true, "squad_id": fx.SquadID})
				dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, fx.SquadID)
				return fx.LeaderID, taskID, fx.WorkerID
			},
			wantSquad: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newSquadDelegationFixture(t)
			authorID, taskID, mentionedID := tc.arrange(t, fx)

			fx.postAsAgent(t, authorID, taskID, squadDelegationMention(mentionedID, "please take this"), "")

			isLeader, squadID := fx.queuedTaskRole(t, mentionedID)
			if isLeader != tc.wantLeader {
				t.Errorf("mention task is_leader_task = %v, want %v", isLeader, tc.wantLeader)
			}
			if tc.wantSquad && (squadID == nil || *squadID != fx.SquadID) {
				t.Errorf("mention task squad_id = %v, want the delegating squad %s", squadID, fx.SquadID)
			}
			if !tc.wantSquad && squadID != nil {
				t.Errorf("plain mention task stamped squad_id = %s, want NULL", *squadID)
			}
		})
	}
}

// TestCreateComment_LeaderSelfMentionDelegatesNothing pins the boundary the
// stamping does not cross: a same-issue self-mention is suppressed outright,
// and the leader is never its own delegate.
func TestCreateComment_LeaderSelfMentionDelegatesNothing(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadDelegationFixture(t)
	taskID := fx.seedRun(t, fx.LeaderID, testutil.Cols{"is_leader_task": true, "squad_id": fx.SquadID})

	fx.postAsAgent(t, fx.LeaderID, taskID, squadDelegationMention(fx.LeaderID, "I will take this myself"), "")

	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, fx.IssueID, fx.LeaderID); n != 0 {
		t.Fatalf("a same-issue self-mention queued %d tasks for the leader, want none", n)
	}
}

// TestCreateComment_MemberMentionOfSquadMemberStaysPlain is the boundary the
// stamping does not cross: a human naming a member directly is an ordinary
// direct-agent mention, not a squad delegation, whoever they address.
func TestCreateComment_MemberMentionOfSquadMemberStaysPlain(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadDelegationFixture(t)

	fx.postAsMember(t, squadDelegationMention(fx.WorkerID, "can you look at this"), "")

	isLeader, squadID := fx.queuedTaskRole(t, fx.WorkerID)
	if isLeader {
		t.Errorf("member mention task is_leader_task = true, want false")
	}
	if squadID != nil {
		t.Errorf("member mention task stamped squad_id = %s, want NULL", *squadID)
	}
}

// TestCreateComment_ReplyToSquadMemberCommentContinuesMemberRole pins the
// thread-parent counterpart: a member replying to a delegated worker's comment
// continues that worker as a squad member rather than dropping it back to a
// generic direct-agent task (which would silently lose its squad env).
func TestCreateComment_ReplyToSquadMemberCommentContinuesMemberRole(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	cases := []struct {
		name      string
		arrange   func(t *testing.T, fx squadDelegationFixture)
		wantSquad bool
	}{
		{
			name:      "reply to a delegated worker",
			arrange:   func(t *testing.T, fx squadDelegationFixture) {},
			wantSquad: true,
		},
		{
			name: "reply to a worker the squad has since removed",
			arrange: func(t *testing.T, fx squadDelegationFixture) {
				dbfx.Exec(t, `DELETE FROM squad_member WHERE squad_id = $1 AND member_id = $2`, fx.SquadID, fx.WorkerID)
			},
			wantSquad: false,
		},
		{
			name: "reply to a worker of an archived squad",
			arrange: func(t *testing.T, fx squadDelegationFixture) {
				dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, fx.SquadID)
			},
			wantSquad: false,
		},
		{
			name: "reply to a worker whose run carried no squad",
			arrange: func(t *testing.T, fx squadDelegationFixture) {
				dbfx.Exec(t, `UPDATE agent_task_queue SET squad_id = NULL WHERE issue_id = $1`, fx.IssueID)
			},
			wantSquad: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newSquadDelegationFixture(t)
			workerRun := fx.seedRun(t, fx.WorkerID, testutil.Cols{"is_leader_task": false, "squad_id": fx.SquadID})
			tc.arrange(t, fx)
			workerComment := dbfx.Comment(t, fx.IssueID, "done, the change is up", testutil.Cols{
				"author_type":    "agent",
				"author_id":      fx.WorkerID,
				"source_task_id": workerRun,
			})

			fx.postAsMember(t, "please also add a test for this", workerComment)

			isLeader, squadID := fx.queuedTaskRole(t, fx.WorkerID)
			if isLeader {
				t.Errorf("worker continuation is_leader_task = true, want false")
			}
			if tc.wantSquad && (squadID == nil || *squadID != fx.SquadID) {
				t.Errorf("worker continuation squad_id = %v, want the worker's squad %s", squadID, fx.SquadID)
			}
			if !tc.wantSquad && squadID != nil {
				t.Errorf("direct-agent continuation stamped squad_id = %s, want NULL", *squadID)
			}
		})
	}
}

// TestConversationContinuationKeepsSquadMemberRole pins the other reader of a
// task's squad_id: a worker task that owns a human-rooted thread (its comment
// was coalesced into the run or delivered as a supplement) must continue as a
// squad member, never be promoted to the leader role by its squad_id alone.
func TestConversationContinuationKeepsSquadMemberRole(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadDelegationFixture(t)

	rootID := dbfx.Comment(t, fx.IssueID, "please look into this")
	dbfx.Task(t, fx.WorkerID, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t), "issue_id": fx.IssueID, "status": "completed",
		"trigger_comment_id": rootID, "is_leader_task": false, "squad_id": fx.SquadID,
	})
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(fx.IssueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	root, err := testHandler.Queries.GetComment(ctx, parseUUID(rootID))
	if err != nil {
		t.Fatalf("load root comment: %v", err)
	}

	triggers, owned := testHandler.routeConversationOwnersForRoot(ctx, issue, root, testUserID, commentTriggerComputeOptions{})
	if !owned || len(triggers) != 1 {
		t.Fatalf("owned=%t triggers=%d, want the worker as the single root owner", owned, len(triggers))
	}
	got := triggers[0]
	if uuidToString(got.Agent.ID) != fx.WorkerID {
		t.Fatalf("continued agent = %s, want the worker %s", uuidToString(got.Agent.ID), fx.WorkerID)
	}
	if got.Squad != nil {
		t.Fatalf("a worker's squad_id must not continue as the leader role, got squad %s", uuidToString(got.Squad.ID))
	}
	if !got.MemberSquadID.Valid || uuidToString(got.MemberSquadID) != fx.SquadID {
		t.Fatalf("worker continuation squad = %v, want its member squad %s", got.MemberSquadID, fx.SquadID)
	}
}
