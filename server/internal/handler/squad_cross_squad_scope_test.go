package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// crossSquadFixture wires two squads that share one agent and give it
// different member variables and different squad rules, so a run that crosses
// the squads is visible in both the claim payload and the member briefing.
// The issue is assigned to squad B, which hands work on directly.
type crossSquadFixture struct {
	issueID                       string
	squadA, squadB                string
	shared, authorB, onlyB        string
	runtimeShared, runtimeAuthorB string
}

func newCrossSquadFixture(t *testing.T) crossSquadFixture {
	t.Helper()
	f := crossSquadFixture{}
	f.runtimeShared = dbfx.Runtime(t, "cross squad shared runtime")
	f.shared = dbfx.Agent(t, "Cross Squad Shared", f.runtimeShared)
	dbfx.Exec(t, `UPDATE agent SET custom_env = $1 WHERE id = $2`, `{"AGENT_ONLY":"a","SHARED":"agent"}`, f.shared)
	f.runtimeAuthorB = dbfx.Runtime(t, "cross squad author runtime")
	f.authorB = dbfx.Agent(t, "Cross Squad Author", f.runtimeAuthorB)
	f.onlyB = dbfx.Agent(t, "Cross Squad Only B", dbfx.Runtime(t, "cross squad only B runtime"))
	leaderA := dbfx.Agent(t, "Cross Squad Leader A", dbfx.Runtime(t, "cross squad leader A runtime"))
	leaderB := dbfx.Agent(t, "Cross Squad Leader B", dbfx.Runtime(t, "cross squad leader B runtime"))
	f.squadA = dbfx.Squad(t, "Cross Squad A", leaderA, testutil.Cols{"instructions": "SQUAD-A-RULES"})
	f.squadB = dbfx.Squad(t, "Cross Squad B", leaderB, testutil.Cols{
		"handoff_mode": service.SquadHandoffModeDirect,
		"instructions": "SQUAD-B-RULES",
	})
	dbfx.SquadMember(t, f.squadA, "agent", leaderA, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, f.squadA, "agent", f.shared, testutil.Cols{
		"custom_env": []byte(`{"SQUAD":"a","SHARED":"member-a"}`),
	})
	dbfx.SquadMember(t, f.squadB, "agent", leaderB, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, f.squadB, "agent", f.shared, testutil.Cols{
		"custom_env": []byte(`{"SQUAD":"b","SHARED":"member-b"}`),
	})
	dbfx.SquadMember(t, f.squadB, "agent", f.authorB)
	dbfx.SquadMember(t, f.squadB, "agent", f.onlyB)
	f.issueID = dbfx.Issue(t, "Cross squad handoff", testutil.Cols{
		"status": "in_progress", "assignee_type": "squad", "assignee_id": f.squadB,
	})
	return f
}

// postAgentComment creates an agent-authored comment from the run taskID and
// returns its id.
func (f crossSquadFixture) postAgentComment(t *testing.T, agentID, taskID, parentID, content string) string {
	t.Helper()
	return f.postAgentCommentBody(t, agentID, taskID, parentID, map[string]any{"content": content})
}

// postAgentCommentBody creates an agent-authored comment with the given body,
// so a case can also ask for a running turn to be steered.
func (f crossSquadFixture) postAgentCommentBody(t *testing.T, agentID, taskID, parentID string, body map[string]any) string {
	t.Helper()
	if parentID != "" {
		body["parent_id"] = parentID
	}
	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID)
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	var resp CommentResponse
	testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&resp)
	return resp.ID
}

// claimEnvAndInstructions claims the next queued task for runtimeID and
// returns the agent env and instructions carried on the claim response.
func claimEnvAndInstructions(t *testing.T, runtimeID string) (map[string]string, string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(
		newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil),
		"runtimeId", runtimeID,
	)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Task *struct {
			Agent *struct {
				CustomEnv    map[string]string `json:"custom_env"`
				Instructions string            `json:"instructions"`
			} `json:"agent"`
		} `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	if resp.Task == nil || resp.Task.Agent == nil {
		t.Fatalf("no task claimed: %s", w.Body.String())
	}
	return resp.Task.Agent.CustomEnv, resp.Task.Agent.Instructions
}

func wantMemberBriefing(t *testing.T, instructions, wantRules, otherRules string) {
	t.Helper()
	if !strings.Contains(instructions, wantRules) {
		t.Fatalf("claim instructions missing %q: %s", wantRules, instructions)
	}
	if strings.Contains(instructions, otherRules) {
		t.Fatalf("claim instructions carry the other squad's rules %q: %s", otherRules, instructions)
	}
}

// TestDirectMemberHandoffStaysInTheHandingOffSquad pins a member-to-member
// pass in a direct-mode squad: the named member runs as a member of THAT squad
// even when it already has a queued run for another squad in the same thread,
// and the comment is finally handled under that squad's variables.
func TestDirectMemberHandoffStaysInTheHandingOffSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	f := newCrossSquadFixture(t)

	root := dbfx.Comment(t, f.issueID, "please take a look")
	queuedA := dbfx.Task(t, f.shared, testutil.Cols{
		"runtime_id": f.runtimeShared, "issue_id": f.issueID, "status": "queued",
		"is_leader_task": false, "squad_id": f.squadA,
		"trigger_comment_id": root, "comment_thread_id": root,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	// The author run is live: a terminal run can post its final comment but may
	// not start new work as its human, so the gate would refuse the mention and
	// the routing under test would never run.
	authorTask := dbfx.Task(t, f.authorB, testutil.Cols{
		"runtime_id": f.runtimeAuthorB, "issue_id": f.issueID, "status": "running",
		"is_leader_task": false, "squad_id": f.squadB,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	commentID := f.postAgentComment(t, f.authorB, authorTask, root, handoffMention("agent", "Shared", f.shared)+" please review")

	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue
		WHERE id = $1 AND (trigger_comment_id = $2 OR $2 = ANY(coalesced_comment_ids))`, queuedA, commentID); n != 0 {
		t.Fatalf("squad A's queued run absorbed a handoff that belongs to squad B")
	}
	// Squad A's run is still the only queued task for the shared agent: the
	// comment waits for it to finish instead of running under squad A now.
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, f.shared); n != 1 {
		t.Fatalf("queued tasks for the shared agent = %d, want only squad A's run", n)
	}

	// Squad A's run finishes; completion reconciliation replays the comment.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, queuedA)
	completed, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(queuedA))
	if err != nil {
		t.Fatalf("load completed task: %v", err)
	}
	testHandler.reconcileCommentsOnCompletion(ctx, &completed)

	var squadID *string
	dbfx.QueryRow(t, `SELECT squad_id::text FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, f.shared).Scan(&squadID)
	if squadID == nil || *squadID != f.squadB {
		t.Fatalf("replayed handoff queued squad_id = %v, want squad B %s", squadID, f.squadB)
	}

	env, instructions := claimEnvAndInstructions(t, f.runtimeShared)
	want := map[string]string{"AGENT_ONLY": "a", "SHARED": "member-b", "SQUAD": "b"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("claimed env = %v, want squad B's member variables %v", env, want)
	}
	wantMemberBriefing(t, instructions, "SQUAD-B-RULES", "SQUAD-A-RULES")
}

// TestDirectMemberHandoffDoesNotSteerAnotherSquadsRun is the in-flight half
// of the same rule: the named member is already running a turn for another
// squad that can take additional input, and the pass must not be delivered
// into that turn. It keeps its own trigger and is finally handled by a run of
// the handing-off squad.
func TestDirectMemberHandoffDoesNotSteerAnotherSquadsRun(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newCrossSquadFixture(t)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, f.runtimeShared)

	root := dbfx.Comment(t, f.issueID, "please take a look")
	// Squad A's turn of the shared agent is live and steerable.
	runningA := dbfx.Task(t, f.shared, testutil.Cols{
		"runtime_id": f.runtimeShared, "issue_id": f.issueID, "status": "running",
		"started_at":     testutil.Raw("now()"),
		"is_leader_task": false, "squad_id": f.squadA,
		"trigger_comment_id": root, "comment_thread_id": root,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
		runningA, testWorkspaceID, f.issueID, protocol.DaemonCapabilityTaskSupplementV1)
	dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, runningA)
	dbfx.Cleanup(t, `DELETE FROM task_supplement WHERE task_id = $1`, runningA)
	// The author run is live: a terminal run can post its final comment but may
	// not start new work as its human, so the gate would refuse the mention and
	// the routing under test would never run.
	authorTask := dbfx.Task(t, f.authorB, testutil.Cols{
		"runtime_id": f.runtimeAuthorB, "issue_id": f.issueID, "status": "running",
		"is_leader_task": false, "squad_id": f.squadB,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	commentID := f.postAgentCommentBody(t, f.authorB, authorTask, root, map[string]any{
		"content":        handoffMention("agent", "Shared", f.shared) + " please review",
		"steer_task_ids": []string{runningA},
	})

	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE comment_id = $1`, commentID); n != 0 {
		t.Fatalf("squad B's handoff was delivered into squad A's running turn")
	}
	var squadID *string
	dbfx.QueryRow(t, `SELECT squad_id::text FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, f.shared).Scan(&squadID)
	if squadID == nil || *squadID != f.squadB {
		t.Fatalf("queued handoff squad_id = %v, want squad B %s", squadID, f.squadB)
	}

	// One agent runs one turn per issue at a time, so squad A's turn has to
	// finish before the handoff can be claimed. What the pass is worth is that
	// it then runs under squad B.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, runningA)

	env, instructions := claimEnvAndInstructions(t, f.runtimeShared)
	want := map[string]string{"AGENT_ONLY": "a", "SHARED": "member-b", "SQUAD": "b"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("claimed env = %v, want squad B's member variables %v", env, want)
	}
	wantMemberBriefing(t, instructions, "SQUAD-B-RULES", "SQUAD-A-RULES")
}

// TestClaimUsesTheTasksSquadForEnvAndBriefing pins that one run never mixes
// squads: a task another squad's leader delegated carries that squad's member
// variables AND that squad's briefing, whatever squad the issue is assigned to
// when the run is claimed.
func TestClaimUsesTheTasksSquadForEnvAndBriefing(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newCrossSquadFixture(t)
	dbfx.Task(t, f.shared, testutil.Cols{
		"runtime_id": f.runtimeShared, "issue_id": f.issueID, "status": "queued",
		"is_leader_task": false, "squad_id": f.squadA,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	env, instructions := claimEnvAndInstructions(t, f.runtimeShared)
	want := map[string]string{"AGENT_ONLY": "a", "SHARED": "member-a", "SQUAD": "a"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("claimed env = %v, want squad A's member variables %v", env, want)
	}
	wantMemberBriefing(t, instructions, "SQUAD-A-RULES", "SQUAD-B-RULES")
}

// TestHandoffFromAnotherSquadsRunIsNotThisSquadsHandoff pins the author side:
// a run stamped with squad A names an agent that is NOT a member of squad A, so
// the mention stays an ordinary mention — no handoff is recorded, and the named
// agent is not stamped with a squad it does not belong to.
func TestHandoffFromAnotherSquadsRunIsNotThisSquadsHandoff(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newCrossSquadFixture(t)
	dbfx.Exec(t, `UPDATE squad SET handoff_mode = $1 WHERE id = $2`, service.SquadHandoffModeDirect, f.squadA)
	authorTask := dbfx.Task(t, f.shared, testutil.Cols{
		"runtime_id": f.runtimeShared, "issue_id": f.issueID, "status": "running",
		"is_leader_task": false, "squad_id": f.squadA,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	f.postAgentComment(t, f.shared, authorTask, "", handoffMention("agent", "Only B", f.onlyB)+" please review")

	if n := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = $2`,
		f.issueID, service.SquadHandoffAction); n != 0 {
		t.Fatalf("recorded %d squad handoffs for a mention of an agent outside the run's squad, want none", n)
	}
	var squadID *string
	dbfx.QueryRow(t, `SELECT squad_id::text FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, f.onlyB).Scan(&squadID)
	if squadID != nil {
		t.Fatalf("mention of an agent outside the run's squad stamped squad_id = %s, want NULL", *squadID)
	}
}

// TestInvitedSquadsMemberPassStaysInTheInvitedSquad pins the second hop of an
// invited squad's chain. A member another squad's leader delegated to on an
// issue that belongs to a different squad claimed under the DELEGATING squad's
// variables and briefing, and that briefing tells it to pass the issue on to a
// member of that same squad. The named member must therefore run with that
// squad's variables and rules too — even though the issue is assigned
// elsewhere and the recipient is a member of both squads.
func TestInvitedSquadsMemberPassStaysInTheInvitedSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newCrossSquadFixture(t)
	dbfx.Exec(t, `UPDATE squad SET handoff_mode = $1 WHERE id = $2`, service.SquadHandoffModeDirect, f.squadA)

	// The recipient belongs to BOTH squads and carries different member
	// variables in each, so which squad ran it is visible in the claim.
	recipientRuntime := dbfx.Runtime(t, "cross squad recipient runtime")
	recipient := dbfx.Agent(t, "Cross Squad Recipient", recipientRuntime)
	dbfx.Exec(t, `UPDATE agent SET custom_env = $1 WHERE id = $2`, `{"AGENT_ONLY":"r","SHARED":"agent"}`, recipient)
	dbfx.SquadMember(t, f.squadA, "agent", recipient, testutil.Cols{
		"custom_env": []byte(`{"SQUAD":"a","SHARED":"recipient-a"}`),
	})
	dbfx.SquadMember(t, f.squadB, "agent", recipient, testutil.Cols{
		"custom_env": []byte(`{"SQUAD":"b","SHARED":"recipient-b"}`),
	})

	root := dbfx.Comment(t, f.issueID, "please take a look")
	// Squad A's leader delegated this run on an issue assigned to squad B. The
	// author run is live: a terminal run can post its final comment but may not
	// start new work as its human, so the gate would refuse the mention.
	authorTask := dbfx.Task(t, f.shared, testutil.Cols{
		"runtime_id": f.runtimeShared, "issue_id": f.issueID, "status": "running",
		"is_leader_task": false, "squad_id": f.squadA,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	f.postAgentComment(t, f.shared, authorTask, root, handoffMention("agent", "Recipient", recipient)+" please review")

	var squadID *string
	dbfx.QueryRow(t, `SELECT squad_id::text FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, recipient).Scan(&squadID)
	if squadID == nil || *squadID != f.squadA {
		t.Fatalf("queued pass squad_id = %v, want the invited squad A %s", squadID, f.squadA)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM activity_log
		WHERE issue_id = $1 AND action = $2 AND details->>'kind' = 'member' AND details->>'squad_id' = $3`,
		f.issueID, service.SquadHandoffAction, f.squadA); n != 1 {
		t.Fatalf("recorded %d member handoffs for squad A, want exactly 1", n)
	}

	env, instructions := claimEnvAndInstructions(t, recipientRuntime)
	want := map[string]string{"AGENT_ONLY": "r", "SHARED": "recipient-a", "SQUAD": "a"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("claimed env = %v, want squad A's member variables %v", env, want)
	}
	wantMemberBriefing(t, instructions, "SQUAD-A-RULES", "SQUAD-B-RULES")
}
