package handler

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// invitedHandoffFixture wires an invited squad A in direct mode working on an
// issue that belongs to squad B. The agents below carry different variables in
// each squad, so which squad a run belongs to is visible in the queued row and
// in what the run claims.
type invitedHandoffFixture struct {
	issueID                        string
	squadA, squadB                 string
	leaderA, leaderB               string
	runtimeLeaderA, runtimeLeaderB string
	passer, passerRuntime          string
	recipient, recipientRuntime    string
}

// newInvitedHandoffFixture builds the fixture. sharedLeader makes one agent
// lead both squads; recipientLeadsB makes the pass recipient the leader of the
// squad the issue is assigned to.
func newInvitedHandoffFixture(t *testing.T, sharedLeader, recipientLeadsB bool) invitedHandoffFixture {
	t.Helper()
	f := invitedHandoffFixture{}
	f.runtimeLeaderA = dbfx.Runtime(t, "invited handoff leader A runtime")
	f.leaderA = dbfx.Agent(t, "Invited Handoff Leader A", f.runtimeLeaderA)
	dbfx.Exec(t, `UPDATE agent SET custom_env = $1 WHERE id = $2`, `{"AGENT_ONLY":"a","SHARED":"agent"}`, f.leaderA)
	f.passerRuntime = dbfx.Runtime(t, "invited handoff passer runtime")
	f.passer = dbfx.Agent(t, "Invited Handoff Passer", f.passerRuntime)
	f.recipientRuntime = dbfx.Runtime(t, "invited handoff recipient runtime")
	f.recipient = dbfx.Agent(t, "Invited Handoff Recipient", f.recipientRuntime)
	dbfx.Exec(t, `UPDATE agent SET custom_env = $1 WHERE id = $2`, `{"AGENT_ONLY":"r","SHARED":"agent"}`, f.recipient)

	switch {
	case recipientLeadsB:
		f.leaderB, f.runtimeLeaderB = f.recipient, f.recipientRuntime
	case sharedLeader:
		f.leaderB, f.runtimeLeaderB = f.leaderA, f.runtimeLeaderA
	default:
		f.runtimeLeaderB = dbfx.Runtime(t, "invited handoff leader B runtime")
		f.leaderB = dbfx.Agent(t, "Invited Handoff Leader B", f.runtimeLeaderB)
		dbfx.Exec(t, `UPDATE agent SET custom_env = $1 WHERE id = $2`, `{"AGENT_ONLY":"b","SHARED":"agent"}`, f.leaderB)
	}

	f.squadA = dbfx.Squad(t, "Invited Handoff A", f.leaderA, testutil.Cols{
		"handoff_mode": service.SquadHandoffModeDirect,
		"instructions": "SQUAD-A-RULES",
	})
	f.squadB = dbfx.Squad(t, "Invited Handoff B", f.leaderB, testutil.Cols{
		"handoff_mode": service.SquadHandoffModeDirect,
		"instructions": "SQUAD-B-RULES",
	})
	dbfx.SquadMember(t, f.squadA, "agent", f.leaderA, testutil.Cols{
		"role":       "leader",
		"custom_env": []byte(`{"SQUAD":"a","SHARED":"leader-a"}`),
	})
	dbfx.SquadMember(t, f.squadB, "agent", f.leaderB, testutil.Cols{
		"role":       "leader",
		"custom_env": []byte(`{"SQUAD":"b","SHARED":"leader-b"}`),
	})
	dbfx.SquadMember(t, f.squadA, "agent", f.passer, testutil.Cols{
		"custom_env": []byte(`{"SQUAD":"a","SHARED":"passer-a"}`),
	})
	dbfx.SquadMember(t, f.squadA, "agent", f.recipient, testutil.Cols{
		"custom_env": []byte(`{"SQUAD":"a","SHARED":"recipient-a"}`),
	})
	f.issueID = dbfx.Issue(t, "Invited squad handoff", testutil.Cols{
		"status": "in_progress", "assignee_type": "squad", "assignee_id": f.squadB,
	})
	return f
}

// postAgentComment creates an agent-authored comment from the run taskID and
// returns its id.
func (f invitedHandoffFixture) postAgentComment(t *testing.T, agentID, taskID, parentID, content string) string {
	t.Helper()
	return f.postAgentCommentBody(t, agentID, taskID, parentID, map[string]any{"content": content})
}

func (f invitedHandoffFixture) postAgentCommentBody(t *testing.T, agentID, taskID, parentID string, body map[string]any) string {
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

// memberRun is a live run of agentID executing as a member of squadID. The
// author must still be running: a terminal run may post its final comment but
// may not start new work as its human.
func (f invitedHandoffFixture) memberRun(t *testing.T, agentID, runtimeID, squadID string) string {
	t.Helper()
	return dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": f.issueID, "status": "running",
		"is_leader_task": false, "squad_id": squadID,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
}

// queuedRole reads the squad role of agentID's queued run on the issue.
func (f invitedHandoffFixture) queuedRole(t *testing.T, agentID string) (string, bool) {
	t.Helper()
	var squadID *string
	var isLeader bool
	dbfx.QueryRow(t, `SELECT squad_id::text, is_leader_task FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, agentID).Scan(&squadID, &isLeader)
	if squadID == nil {
		return "", isLeader
	}
	return *squadID, isLeader
}

func (f invitedHandoffFixture) queuedTasks(t *testing.T, agentID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, agentID)
}

// seedMemberHandoff records one member-to-member pass, as the guards read it
// from the handoff history.
func (f invitedHandoffFixture) seedMemberHandoff(t *testing.T, from, to string) {
	t.Helper()
	dbfx.Insert(t, "activity_log", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": f.issueID, "actor_type": "agent", "actor_id": from,
		"action":  service.SquadHandoffAction,
		"details": fmt.Sprintf(`{"kind":"member","to_type":"agent","to_id":%q}`, to),
	})
}

func (f invitedHandoffFixture) handoffCount(t *testing.T, kind, squadID, toID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM activity_log
		WHERE issue_id = $1 AND action = $2 AND details->>'kind' = $3
		  AND details->>'squad_id' = $4 AND details->>'to_id' = $5`,
		f.issueID, service.SquadHandoffAction, kind, squadID, toID)
}

// TestMemberPassToAnAgentThatLeadsTheIssuesSquad pins the role of a pass in an
// invited squad whose recipient also leads the squad the issue is assigned to.
// The pass is that squad's own delegation, so the recipient runs as a MEMBER of
// the squad that handed the issue off — on every path a comment can take.
func TestMemberPassToAnAgentThatLeadsTheIssuesSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	t.Run("a fresh run is queued as the passing squad's member", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, false, true)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		passerTask := f.memberRun(t, f.passer, f.passerRuntime, f.squadA)

		f.postAgentComment(t, f.passer, passerTask, root,
			handoffMention("agent", "Recipient", f.recipient)+" please review")

		squadID, isLeader := f.queuedRole(t, f.recipient)
		if squadID != f.squadA || isLeader {
			t.Fatalf("queued pass squad = %q leader = %v, want squad A %s as a member", squadID, isLeader, f.squadA)
		}
		if n := f.handoffCount(t, "member", f.squadA, f.recipient); n != 1 {
			t.Fatalf("recorded %d member handoffs for squad A, want exactly 1", n)
		}

		env, instructions := claimEnvAndInstructions(t, f.recipientRuntime)
		want := map[string]string{"AGENT_ONLY": "r", "SHARED": "recipient-a", "SQUAD": "a"}
		if !reflect.DeepEqual(env, want) {
			t.Fatalf("claimed env = %v, want squad A's member variables %v", env, want)
		}
		wantMemberBriefing(t, instructions, "SQUAD-A-RULES", "SQUAD-B-RULES")
	})

	t.Run("a queued run adopts the passing squad's member role", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, false, true)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		// The recipient already has a run queued for this thread that carries
		// no squad role yet, so the comment folds into it.
		queued := dbfx.Task(t, f.recipient, testutil.Cols{
			"runtime_id": f.recipientRuntime, "issue_id": f.issueID, "status": "queued",
			"is_leader_task":     false,
			"trigger_comment_id": root, "comment_thread_id": root,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		passerTask := f.memberRun(t, f.passer, f.passerRuntime, f.squadA)

		commentID := f.postAgentComment(t, f.passer, passerTask, root,
			handoffMention("agent", "Recipient", f.recipient)+" please review")

		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1
			AND (trigger_comment_id = $2 OR $2 = ANY(coalesced_comment_ids))`, queued, commentID); n != 1 {
			t.Fatalf("the pass did not fold into the queued run")
		}
		var squadID *string
		var isLeader bool
		dbfx.QueryRow(t, `SELECT squad_id::text, is_leader_task FROM agent_task_queue WHERE id = $1`, queued).Scan(&squadID, &isLeader)
		if squadID == nil || *squadID != f.squadA || isLeader {
			t.Fatalf("folded run squad = %v leader = %v, want squad A %s as a member", squadID, isLeader, f.squadA)
		}

		env, instructions := claimEnvAndInstructions(t, f.recipientRuntime)
		want := map[string]string{"AGENT_ONLY": "r", "SHARED": "recipient-a", "SQUAD": "a"}
		if !reflect.DeepEqual(env, want) {
			t.Fatalf("claimed env = %v, want squad A's member variables %v", env, want)
		}
		wantMemberBriefing(t, instructions, "SQUAD-A-RULES", "SQUAD-B-RULES")
	})

	t.Run("a running leader turn of the issue's squad is not steered", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, false, true)
		dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'codex' WHERE id = $1`, f.recipientRuntime)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		// The recipient is running a turn AS THE LEADER of the squad the issue
		// is assigned to, and that turn can take additional input.
		runningB := dbfx.Task(t, f.recipient, testutil.Cols{
			"runtime_id": f.recipientRuntime, "issue_id": f.issueID, "status": "running",
			"started_at":     testutil.Raw("now()"),
			"is_leader_task": true, "squad_id": f.squadB,
			"trigger_comment_id": root, "comment_thread_id": root,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
			runningB, testWorkspaceID, f.issueID, protocol.DaemonCapabilityTaskSupplementV1)
		dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, runningB)
		dbfx.Cleanup(t, `DELETE FROM task_supplement WHERE task_id = $1`, runningB)
		passerTask := f.memberRun(t, f.passer, f.passerRuntime, f.squadA)

		commentID := f.postAgentCommentBody(t, f.passer, passerTask, root, map[string]any{
			"content":        handoffMention("agent", "Recipient", f.recipient) + " please review",
			"steer_task_ids": []string{runningB},
		})

		if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE comment_id = $1`, commentID); n != 0 {
			t.Fatalf("squad A's pass was delivered into squad B's leader turn")
		}
		squadID, isLeader := f.queuedRole(t, f.recipient)
		if squadID != f.squadA || isLeader {
			t.Fatalf("queued pass squad = %q leader = %v, want squad A %s as a member", squadID, isLeader, f.squadA)
		}

		// One agent runs one turn per issue at a time, so the leader turn has
		// to finish before the pass can be claimed.
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, runningB)

		env, instructions := claimEnvAndInstructions(t, f.recipientRuntime)
		want := map[string]string{"AGENT_ONLY": "r", "SHARED": "recipient-a", "SQUAD": "a"}
		if !reflect.DeepEqual(env, want) {
			t.Fatalf("claimed env = %v, want squad A's member variables %v", env, want)
		}
		wantMemberBriefing(t, instructions, "SQUAD-A-RULES", "SQUAD-B-RULES")
	})
}

// TestInvitedSquadHandBackStaysInTheInvitedSquad pins where an invited squad's
// chain returns: a member of the invited squad that names no next owner, that
// hits a guard, or that names its own leader hands the issue back to the leader
// of the squad the handoff was authored in — never to the leader of the squad
// the issue happens to be assigned to.
func TestInvitedSquadHandBackStaysInTheInvitedSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	// wantLeaderClaim asserts the hand-back: one recorded leader handoff for
	// squad A, a queued LEADER run of squad A, and a claim that carries squad
	// A's variables and rules.
	wantLeaderClaim := func(t *testing.T, f invitedHandoffFixture) {
		t.Helper()
		if n := f.handoffCount(t, "leader", f.squadA, f.leaderA); n != 1 {
			t.Fatalf("recorded %d hand-backs to squad A's leader, want exactly 1", n)
		}
		squadID, isLeader := f.queuedRole(t, f.leaderA)
		if squadID != f.squadA || !isLeader {
			t.Fatalf("queued hand-back squad = %q leader = %v, want squad A %s as its leader", squadID, isLeader, f.squadA)
		}
		env, instructions := claimEnvAndInstructions(t, f.runtimeLeaderA)
		want := map[string]string{"AGENT_ONLY": "a", "SHARED": "leader-a", "SQUAD": "a"}
		if !reflect.DeepEqual(env, want) {
			t.Fatalf("claimed env = %v, want squad A's variables %v", env, want)
		}
		wantMemberBriefing(t, instructions, "SQUAD-A-RULES", "SQUAD-B-RULES")
	}

	t.Run("one agent leads both squads and the member names no next owner", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, true, false)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		recipientTask := f.memberRun(t, f.recipient, f.recipientRuntime, f.squadA)

		f.postAgentComment(t, f.recipient, recipientTask, root, "Done: the change is merge-ready.")

		wantLeaderClaim(t, f)
	})

	t.Run("one agent leads both squads and the member names its leader", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, true, false)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		recipientTask := f.memberRun(t, f.recipient, f.recipientRuntime, f.squadA)

		f.postAgentComment(t, f.recipient, recipientTask, root,
			handoffMention("agent", "Leader A", f.leaderA)+" the spec contradicts itself, please decide")

		wantLeaderClaim(t, f)
	})

	t.Run("one agent leads both squads and the round limit sends the pass back", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, true, false)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		for i := 0; i < service.SquadHandoffRoundLimit; i++ {
			f.seedMemberHandoff(t, f.passer, f.recipient)
			f.seedMemberHandoff(t, f.recipient, f.passer)
		}
		recipientTask := f.memberRun(t, f.recipient, f.recipientRuntime, f.squadA)

		f.postAgentComment(t, f.recipient, recipientTask, root,
			handoffMention("agent", "Passer", f.passer)+" one more pass please")

		if n := f.queuedTasks(t, f.passer); n != 0 {
			t.Fatalf("a pass past the round limit queued %d runs for the named member, want none", n)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM activity_log
			WHERE issue_id = $1 AND action = $2 AND details->>'reason' = $3`,
			f.issueID, service.SquadHandoffAction, "round_limit"); n != 1 {
			t.Fatalf("recorded %d round-limit hand-backs, want exactly 1", n)
		}
		wantLeaderClaim(t, f)
	})

	t.Run("one agent leads both squads and the daily limit sends the pass back", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, true, false)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		third := dbfx.Agent(t, "Invited Handoff Third", f.passerRuntime)
		dbfx.SquadMember(t, f.squadA, "agent", third)
		// Alternate pairs so no single pair reaches the round limit.
		for i := 0; i < service.SquadHandoffDailyLimit; i++ {
			if i%2 == 0 {
				f.seedMemberHandoff(t, third, f.recipient)
			} else {
				f.seedMemberHandoff(t, f.recipient, third)
			}
			f.seedMemberHandoff(t, f.passer, third)
		}
		recipientTask := f.memberRun(t, f.recipient, f.recipientRuntime, f.squadA)

		f.postAgentComment(t, f.recipient, recipientTask, root,
			handoffMention("agent", "Passer", f.passer)+" please review")

		if n := f.queuedTasks(t, f.passer); n != 0 {
			t.Fatalf("a pass past the daily limit queued %d runs for the named member, want none", n)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM activity_log
			WHERE issue_id = $1 AND action = $2 AND details->>'reason' = $3`,
			f.issueID, service.SquadHandoffAction, "daily_limit"); n != 1 {
			t.Fatalf("recorded %d daily-limit hand-backs, want exactly 1", n)
		}
		wantLeaderClaim(t, f)
	})

	t.Run("different leaders and the member names no next owner", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, false, false)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		recipientTask := f.memberRun(t, f.recipient, f.recipientRuntime, f.squadA)

		f.postAgentComment(t, f.recipient, recipientTask, root, "Done: the change is merge-ready.")

		if n := f.queuedTasks(t, f.leaderB); n != 0 {
			t.Fatalf("the hand-back queued %d runs for the issue's own squad leader, want none", n)
		}
		wantLeaderClaim(t, f)
	})

	t.Run("different leaders and the member names its own leader", func(t *testing.T) {
		f := newInvitedHandoffFixture(t, false, false)
		root := dbfx.Comment(t, f.issueID, "please take a look")
		recipientTask := f.memberRun(t, f.recipient, f.recipientRuntime, f.squadA)

		f.postAgentComment(t, f.recipient, recipientTask, root,
			handoffMention("agent", "Leader A", f.leaderA)+" the spec contradicts itself, please decide")

		if n := f.queuedTasks(t, f.leaderB); n != 0 {
			t.Fatalf("the hand-back queued %d runs for the issue's own squad leader, want none", n)
		}
		wantLeaderClaim(t, f)
	})
}
