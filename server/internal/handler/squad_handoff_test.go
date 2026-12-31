package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSquadHandoffRound(t *testing.T) {
	a, b, c := parseUUID("00000000-0000-0000-0000-00000000000a"), parseUUID("00000000-0000-0000-0000-00000000000b"), parseUUID("00000000-0000-0000-0000-00000000000c")
	row := func(kind string, from, to pgtype.UUID) db.ActivityLog {
		details, _ := json.Marshal(map[string]string{"kind": kind, "to_id": uuidToString(to)})
		return db.ActivityLog{ActorID: from, Details: details}
	}
	cases := []struct {
		name    string
		history []db.ActivityLog // newest first
		want    int
	}{
		{name: "first handoff", want: 1},
		{name: "after a leader dispatch", history: []db.ActivityLog{row(squadHandoffKindDispatch, c, a)}, want: 1},
		{name: "reply after one round", history: []db.ActivityLog{row(squadHandoffKindMember, b, a), row(squadHandoffKindMember, a, b)}, want: 2},
		{name: "third round", history: []db.ActivityLog{
			row(squadHandoffKindMember, b, a), row(squadHandoffKindMember, a, b),
			row(squadHandoffKindMember, b, a), row(squadHandoffKindMember, a, b),
		}, want: 3},
		{name: "a third member breaks the streak", history: []db.ActivityLog{
			row(squadHandoffKindMember, b, a), row(squadHandoffKindMember, c, b), row(squadHandoffKindMember, a, b),
		}, want: 1},
		{name: "a person in between breaks the streak", history: []db.ActivityLog{
			row(squadHandoffKindMember, b, a), row(squadHandoffKindHuman, a, c), row(squadHandoffKindMember, a, b),
		}, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := squadHandoffRound(tc.history, a, b); got != tc.want {
				t.Fatalf("round = %d, want %d", got, tc.want)
			}
		})
	}
}

type squadHandoffFixture struct {
	issueID, squadID                  string
	leaderID, memberA, memberB        string
	leaderRuntime, runtimeA, runtimeB string
	memberATask                       string
}

func newSquadHandoffFixture(t *testing.T, mode string) squadHandoffFixture {
	t.Helper()
	var f squadHandoffFixture
	f.leaderRuntime = dbfx.Runtime(t, "Handoff leader runtime")
	f.leaderID = dbfx.Agent(t, "Handoff Leader", f.leaderRuntime)
	f.runtimeA = dbfx.Runtime(t, "Handoff A runtime")
	f.memberA = dbfx.Agent(t, "Handoff Builder", f.runtimeA)
	f.runtimeB = dbfx.Runtime(t, "Handoff B runtime")
	f.memberB = dbfx.Agent(t, "Handoff Reviewer", f.runtimeB)
	f.squadID = dbfx.Squad(t, "Handoff squad", f.leaderID, testutil.Cols{"handoff_mode": mode})
	dbfx.SquadMember(t, f.squadID, "agent", f.memberA)
	dbfx.SquadMember(t, f.squadID, "agent", f.memberB)
	f.issueID = dbfx.Issue(t, "Squad handoff", testutil.Cols{
		"status": "in_progress", "assignee_type": "squad", "assignee_id": f.squadID,
	})
	f.memberATask = dbfx.Task(t, f.memberA, testutil.Cols{
		"runtime_id": f.runtimeA, "issue_id": f.issueID, "status": "running",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	return f
}

func (f squadHandoffFixture) postAsMemberA(t *testing.T, content string) {
	t.Helper()
	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content": content,
	}), "id", f.issueID)
	req.Header.Set("X-Agent-ID", f.memberA)
	req.Header.Set("X-Task-ID", f.memberATask)
	testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated)
}

func (f squadHandoffFixture) queuedTasks(t *testing.T, agentID string) int {
	t.Helper()
	var n int
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, agentID).Scan(&n)
	return n
}

func (f squadHandoffFixture) handoffs(t *testing.T) []map[string]string {
	t.Helper()
	rows, err := testHandler.Queries.ListRecentSquadHandoffs(t.Context(), db.ListRecentSquadHandoffsParams{IssueID: parseUUID(f.issueID), RowLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]map[string]string, 0, len(rows))
	for _, row := range rows {
		var d map[string]string
		if err := json.Unmarshal(row.Details, &d); err != nil {
			t.Fatal(err)
		}
		d["actor_id"] = uuidToString(row.ActorID)
		out = append(out, d)
	}
	return out
}

func (f squadHandoffFixture) seedMemberHandoff(t *testing.T, from, to string) {
	t.Helper()
	dbfx.Insert(t, "activity_log", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": f.issueID, "actor_type": "agent", "actor_id": from,
		"action":  service.SquadHandoffAction,
		"details": fmt.Sprintf(`{"kind":"member","to_type":"agent","to_id":%q}`, to),
	})
}

func handoffMention(kind, name, id string) string {
	return fmt.Sprintf("[@%s](mention://%s/%s)", name, kind, id)
}

func TestBlockedIssueSquadMemberReportsWakeLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	seedTestCatalog(t)

	blockedSquad := func(t *testing.T, mode string) (squadHandoffFixture, string) {
		t.Helper()
		f := newSquadHandoffFixture(t, mode)
		blocker := dbfx.Issue(t, "Unfinished prerequisite")
		dbfx.Cleanup(t, `DELETE FROM issue_blocker WHERE issue_id=$1`, f.issueID)
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, f.issueID)
		updateIssueForTest(t, f.issueID, map[string]any{"blocked_by": []string{blocker}}).Want(http.StatusOK)
		if n := f.queuedTasks(t, f.leaderID); n != 0 {
			t.Fatalf("blocked assignment queued %d leader runs, want 0", n)
		}
		return f, blocker
	}

	for _, tc := range []struct {
		name  string
		reply bool
	}{
		{"top level", false},
		{"reply to leader", true},
	} {
		t.Run("leader mode/"+tc.name, func(t *testing.T) {
			f, blocker := blockedSquad(t, service.SquadHandoffModeLeader)
			body := map[string]any{"content": "Subtask finished and verified"}
			if tc.reply {
				body["parent_id"] = dbfx.Comment(t, f.issueID, "Let me know once that part is done", testutil.Cols{
					"author_type": "agent", "author_id": f.leaderID,
				})
			}
			report := postAgentComment(t, f.issueID, f.memberA, f.memberATask, body)
			if n := f.queuedTasks(t, f.leaderID); n != 1 {
				t.Fatalf("member report queued %d leader runs while blocked, want 1", n)
			}
			code, task, _ := claimTaskForTest(t, f.leaderRuntime)
			if code != http.StatusOK || task == nil || !task.IsLeaderTask || task.AgentID != f.leaderID ||
				task.TriggerCommentID == nil || *task.TriggerCommentID != report.ID || task.TriggerCommentContent != report.Content {
				t.Fatalf("leader did not receive report %s (claim status %d, task %+v)", report.ID, code, task)
			}
			startRun(t, task.ID)
			if w := completeTaskViaHandler(t, task.ID, ""); w.Code != http.StatusOK {
				t.Fatalf("complete leader run: %d %s", w.Code, w.Body.String())
			}

			// Clearing the blocker still starts the assigned work once without replaying the delivered report.
			updateIssueForTest(t, blocker, map[string]any{"status": "done"}).Want(http.StatusOK)
			runWakeupTick(t)
			if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
				t.Fatal(err)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND context->>'wakeup_system'='blockers_done'`, f.issueID, f.leaderID); n != 1 {
				t.Fatalf("blocker release queued %d assignment runs, want 1", n)
			}
			if commentCoveredByAnyActiveTask(t, f.issueID, f.leaderID, report.ID) {
				t.Fatal("blocker release replayed the already-delivered report")
			}
		})
	}

	t.Run("leader mode/running report overlaps blocker release", func(t *testing.T) {
		f, blocker := blockedSquad(t, service.SquadHandoffModeLeader)
		report := postAgentComment(t, f.issueID, f.memberA, f.memberATask, map[string]any{"content": "Subtask finished"})
		code, leaderTask, _ := claimTaskForTest(t, f.leaderRuntime)
		if code != http.StatusOK || leaderTask == nil || !leaderTask.IsLeaderTask ||
			leaderTask.TriggerCommentID == nil || *leaderTask.TriggerCommentID != report.ID {
			t.Fatalf("leader did not receive report %s (claim status %d, task %+v)", report.ID, code, leaderTask)
		}
		startRun(t, leaderTask.ID)

		// Prerequisite finishes and scheduler ticks BEFORE the leader's report run ends.
		updateIssueForTest(t, blocker, map[string]any{"status": "done"}).Want(http.StatusOK)
		runWakeupTick(t)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND squad_id=$3 AND is_leader_task=true AND context->>'wakeup_system'='blockers_done' AND status='queued'`, f.issueID, f.leaderID, f.squadID); n != 1 {
			t.Fatalf("tick while leader report task running queued %d blockers_done runs, want 1", n)
		}

		// Finish the leader's report run, then tick again.
		if w := completeTaskViaHandler(t, leaderTask.ID, ""); w.Code != http.StatusOK {
			t.Fatalf("complete leader report run: %d %s", w.Code, w.Body.String())
		}
		runWakeupTick(t)
		if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND context->>'wakeup_system'='blockers_done'`, f.issueID, f.leaderID); n != 1 {
			t.Fatalf("total blockers_done leader runs = %d, want 1", n)
		}
		if commentCoveredByAnyActiveTask(t, f.issueID, f.leaderID, report.ID) {
			t.Fatal("blocker release replayed the already-delivered report")
		}
		code, wakeupTask, _ := claimTaskForTest(t, f.leaderRuntime)
		if code != http.StatusOK || wakeupTask == nil || !wakeupTask.IsLeaderTask || wakeupTask.TriggerCommentID != nil || !strings.Contains(wakeupTask.HandoffNote, service.BlockersDoneInstruction) {
			t.Fatalf("claimed blockers_done leader task = (status %d, task %+v), want BlockersDoneInstruction with no trigger comment", code, wakeupTask)
		}
	})

	t.Run("direct mode fallback", func(t *testing.T) {
		f, _ := blockedSquad(t, service.SquadHandoffModeDirect)
		f.postAsMemberA(t, "Done: ready for leader review")
		if n := f.queuedTasks(t, f.leaderID); n != 1 {
			t.Fatalf("direct-mode fallback queued %d leader runs while blocked, want 1", n)
		}
	})

	t.Run("refused mention fallback", func(t *testing.T) {
		f, _ := blockedSquad(t, service.SquadHandoffModeLeader)
		f.postAsMemberA(t, handoffMention("agent", "Ghost", "00000000-0000-0000-0000")+" please review")
		if n := f.queuedTasks(t, f.leaderID); n != 1 {
			t.Fatalf("refused-mention fallback queued %d leader runs while blocked, want 1", n)
		}
	})

	t.Run("plain completion output stays silent", func(t *testing.T) {
		f, _ := blockedSquad(t, service.SquadHandoffModeLeader)
		if w := completeTaskViaHandler(t, f.memberATask, "Finished subtask"); w.Code != http.StatusOK {
			t.Fatalf("complete member run: %d %s", w.Code, w.Body.String())
		}
		if n := f.queuedTasks(t, f.leaderID); n != 0 {
			t.Fatalf("plain completion output queued %d leader runs, want 0", n)
		}
	})
}

func TestDirectSquadHandoffRouting(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	t.Run("member to member skips the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" please review the PR")
		if f.queuedTasks(t, f.memberB) != 1 || f.queuedTasks(t, f.leaderID) != 0 {
			t.Fatal("a member handoff must wake only the named member")
		}
		got := f.handoffs(t)
		if len(got) != 1 || got[0]["kind"] != "member" || got[0]["to_id"] != f.memberB || got[0]["actor_id"] != f.memberA || got[0]["round"] != "" {
			t.Fatalf("handoff records = %+v", got)
		}
	})

	t.Run("member to a person does not wake the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.postAsMemberA(t, handoffMention("member", "Owner", testUserID)+" which option should ship?")
		if f.queuedTasks(t, f.leaderID) != 0 {
			t.Fatal("asking a person must not wake the leader in direct mode")
		}
		got := f.handoffs(t)
		if len(got) != 1 || got[0]["kind"] != "human" || got[0]["to_id"] != testUserID {
			t.Fatalf("handoff records = %+v", got)
		}
	})

	t.Run("no next owner goes back to the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.postAsMemberA(t, "Done: the change is merged-ready.")
		if f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("a reply naming no next owner must reach the leader")
		}
		got := f.handoffs(t)
		if len(got) != 1 || got[0]["kind"] != "leader" || got[0]["to_id"] != f.leaderID || got[0]["reason"] != "" {
			t.Fatalf("handoff records = %+v", got)
		}
	})

	t.Run("mentioning the leader is recorded and ends the round", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.seedMemberHandoff(t, f.memberA, f.memberB)
		f.seedMemberHandoff(t, f.memberB, f.memberA)
		f.postAsMemberA(t, handoffMention("agent", "Leader", f.leaderID)+" the spec contradicts itself, please decide")
		if f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("an explicit leader mention must reach the leader")
		}
		got := f.handoffs(t)
		if got[0]["kind"] != "leader" || got[0]["to_id"] != f.leaderID || got[0]["reason"] != "" {
			t.Fatalf("handoff records = %+v", got)
		}
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" decided, please review")
		if got := f.handoffs(t); got[0]["kind"] != "member" || got[0]["round"] != "" {
			t.Fatalf("a pass after going to the leader must start at round 1, got %+v", got[0])
		}
	})

	t.Run("second round is recorded", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.seedMemberHandoff(t, f.memberA, f.memberB)
		f.seedMemberHandoff(t, f.memberB, f.memberA)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" fixed, please re-review")
		got := f.handoffs(t)
		if f.queuedTasks(t, f.memberB) != 1 || got[0]["kind"] != "member" || got[0]["round"] != "2" {
			t.Fatalf("handoff records = %+v", got)
		}
	})

	t.Run("round limit sends the issue to the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		for i := 0; i < service.SquadHandoffRoundLimit; i++ {
			f.seedMemberHandoff(t, f.memberA, f.memberB)
			f.seedMemberHandoff(t, f.memberB, f.memberA)
		}
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" one more pass please")
		if f.queuedTasks(t, f.memberB) != 0 || f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("a handoff past the round limit must go to the leader instead")
		}
		got := f.handoffs(t)
		if got[0]["kind"] != "leader" || got[0]["reason"] != "round_limit" {
			t.Fatalf("handoff records = %+v", got)
		}
	})

	t.Run("daily limit sends the issue to the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		other := dbfx.Agent(t, "Handoff Third", f.runtimeB)
		dbfx.SquadMember(t, f.squadID, "agent", other)
		// Alternate pairs so no single pair reaches the round limit.
		for i := 0; i < service.SquadHandoffDailyLimit; i++ {
			if i%2 == 0 {
				f.seedMemberHandoff(t, other, f.memberB)
			} else {
				f.seedMemberHandoff(t, f.memberB, other)
			}
			f.seedMemberHandoff(t, f.memberA, other)
		}
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" please review")
		if f.queuedTasks(t, f.memberB) != 0 || f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("a handoff past the daily limit must go to the leader instead")
		}
		if got := f.handoffs(t); got[0]["reason"] != "daily_limit" {
			t.Fatalf("handoff records = %+v", got[0])
		}
	})

	// GH #12094: a hand-off whose only named agent cannot be started must not
	// leave the issue with nobody working on it.
	for _, tc := range []struct{ name, target string }{
		{"malformed id", "00000000-0000-0000-0000"},
		{"unknown agent", "00000000-0000-4000-8000-000000000001"},
	} {
		t.Run("blocked mention goes back to the leader: "+tc.name, func(t *testing.T) {
			f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
			f.postAsMemberA(t, handoffMention("agent", "Reviewer", tc.target)+" please review the PR")
			if f.queuedTasks(t, f.leaderID) != 1 {
				t.Fatal("a hand-off whose every mention is blocked must reach the leader")
			}
			got := f.handoffs(t)
			if len(got) != 1 || got[0]["kind"] != "leader" || got[0]["to_id"] != f.leaderID {
				t.Fatalf("handoff records = %+v", got)
			}
		})
	}

	t.Run("mention refused at enqueue goes back to the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		outsider := createPlainMember(t, fmt.Sprintf("handoff-outsider-%s@multica.test", f.issueID[:8]))
		projectID := dbfx.Project(t, "Handoff private project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
		addProjectMemberRow(t, projectID, testUserID)
		dbfx.Exec(t, `UPDATE issue SET project_id = $2 WHERE id = $1`, f.issueID, projectID)
		// Invokable, but its owner cannot see the project, so no run may start.
		outsiderAgent := dbfx.Agent(t, "Handoff outsider agent", dbfx.Runtime(t, "Handoff outsider runtime", testutil.Cols{"owner_id": outsider}), testutil.Cols{
			"owner_id": outsider, "visibility": "workspace", "permission_mode": "public_to",
		})
		dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
			"agent_id": outsiderAgent, "target_type": "workspace", "target_id": testWorkspaceID,
		})
		f.postAsMemberA(t, handoffMention("agent", "Outsider", outsiderAgent)+" please review the PR")
		if f.queuedTasks(t, outsiderAgent) != 0 || f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("a hand-off refused at enqueue must reach the leader")
		}
		if got := f.handoffs(t); len(got) != 1 || got[0]["kind"] != "leader" {
			t.Fatalf("handoff records = %+v", got)
		}
	})

	t.Run("blocked mention next to a runnable one wakes only that one", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		f.postAsMemberA(t, handoffMention("agent", "Ghost", "00000000-0000-0000-0000")+" "+
			handoffMention("agent", "Reviewer", f.memberB)+" please review the PR")
		if f.queuedTasks(t, f.memberB) != 1 || f.queuedTasks(t, f.leaderID) != 0 {
			t.Fatal("a runnable mention must keep the hand-off with the named member")
		}
	})

	t.Run("leader mode sends a blocked mention to the leader", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeLeader)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", "00000000-0000-0000-0000")+" please review the PR")
		if f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("a member reply whose every mention is blocked must reach the leader")
		}
	})

	t.Run("leader mode keeps today's routing", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeLeader)
		f.postAsMemberA(t, handoffMention("member", "Owner", testUserID)+" which option should ship?")
		if f.queuedTasks(t, f.leaderID) != 1 {
			t.Fatal("leader mode must still wake the leader on a member reply")
		}
		if got := f.handoffs(t); len(got) != 0 {
			t.Fatalf("leader mode must not record handoffs, got %+v", got)
		}
	})
}

// asGuest moves the fixture's issue to a member, as when the squad was only
// @mentioned into it, and has the leader delegate to member A in a comment. It
// returns that delegation comment.
func (f squadHandoffFixture) asGuest(t *testing.T) string {
	t.Helper()
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'member', assignee_id = $2 WHERE id = $1`, f.issueID, testUserID)
	leaderTask := dbfx.Task(t, f.leaderID, testutil.Cols{
		"runtime_id": f.leaderRuntime, "issue_id": f.issueID, "status": "completed",
		"is_leader_task": true, "squad_id": f.squadID,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	delegation := dbfx.Comment(t, f.issueID, handoffMention("agent", "Builder", f.memberA)+" please build it", testutil.Cols{
		"author_type": "agent", "author_id": f.leaderID, "source_task_id": leaderTask,
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id = $2, trigger_evidence_kind = 'comment', delegated_from_task_id = $3 WHERE id = $1`,
		f.memberATask, delegation, leaderTask)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), f.issueID)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", f.issueID)
	return delegation
}

// MUL-12033: a squad @mentioned into someone else's issue follows its handoff
// mode for replies that hand the work to a person.
func TestGuestSquadPersonHandoffRouting(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	person := handoffMention("member", "Owner", testUserID)
	unknownAgent := handoffMention("agent", "Reviewer", "00000000-0000-4000-8000-000000000001")
	for _, tc := range []struct {
		name, mode string
		replies    []string
		outsider   bool // the worker is not a member of the squad
		wantLeader int
	}{
		{name: "two replies to a person", mode: service.SquadHandoffModeDirect, replies: []string{person + " here is the preview", person + " which option should ship?"}},
		{name: "refused agent next to a person", mode: service.SquadHandoffModeDirect, replies: []string{unknownAgent + " " + person + " please check"}},
		{name: "no next owner", mode: service.SquadHandoffModeDirect, replies: []string{"Done."}, wantLeader: 1},
		{name: "everyone is not a next owner", mode: service.SquadHandoffModeDirect, replies: []string{"[@all](mention://all/all) done"}, wantLeader: 1},
		{name: "refused agent only", mode: service.SquadHandoffModeDirect, replies: []string{unknownAgent + " please review"}, wantLeader: 1},
		{name: "worker outside the squad", mode: service.SquadHandoffModeDirect, replies: []string{person + " please check"}, outsider: true, wantLeader: 1},
		{name: "leader mode", mode: service.SquadHandoffModeLeader, replies: []string{person + " please check"}, wantLeader: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSquadHandoffFixture(t, tc.mode)
			delegation := f.asGuest(t)
			if tc.outsider {
				dbfx.Exec(t, `DELETE FROM squad_member WHERE squad_id = $1 AND member_id = $2`, f.squadID, f.memberA)
			}
			for _, reply := range tc.replies {
				got := postAgentComment(t, f.issueID, f.memberA, f.memberATask, map[string]any{"content": reply, "parent_id": delegation})
				if got.NoAgentRoute {
					t.Fatalf("reply %q got the no-route hint", reply)
				}
			}
			if n := f.queuedTasks(t, f.leaderID); n != tc.wantLeader {
				t.Fatalf("leader runs = %d, want %d", n, tc.wantLeader)
			}
			if got := f.handoffs(t); len(got) != 0 {
				t.Fatalf("a guest squad must not record handoffs, got %+v", got)
			}
		})
	}

	t.Run("does not fall through to the assigned squad", func(t *testing.T) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		delegation := f.asGuest(t)
		assignedLeader := dbfx.Agent(t, "Assigned leader", f.leaderRuntime)
		dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`,
			f.issueID, dbfx.Squad(t, "Assigned squad", assignedLeader))
		postAgentComment(t, f.issueID, f.memberA, f.memberATask, map[string]any{"content": person + " please check", "parent_id": delegation})
		if f.queuedTasks(t, f.leaderID) != 0 || f.queuedTasks(t, assignedLeader) != 0 {
			t.Fatal("a guest member's handoff to a person must wake neither leader")
		}
	})
}

func TestClaim_SquadMemberTaskGetsMemberBrief(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, mode := range []string{service.SquadHandoffModeLeader, service.SquadHandoffModeDirect} {
		t.Run(mode, func(t *testing.T) {
			f := newSquadHandoffFixture(t, mode)
			dbfx.Exec(t, `UPDATE squad SET instructions = 'Every change needs a second review.' WHERE id = $1`, f.squadID)
			dbfx.Exec(t, `UPDATE squad_member SET role = 'reviews PRs' WHERE squad_id = $1 AND member_id = $2`, f.squadID, f.memberB)
			want := dbfx.Task(t, f.memberB, testutil.Cols{
				"runtime_id": f.runtimeB, "issue_id": f.issueID, "status": "queued",
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			})
			got, instr, isLeader, raw := claimAgentInstructionsForTest(t, f.runtimeB)
			if got != want || isLeader {
				t.Fatalf("claimed %q leader=%v, want member task %q: %s", got, isLeader, want, raw)
			}
			for _, part := range []string{"## Squad Member Brief", `Your role in this squad: "reviews PRs"`, "Every change needs a second review.", "mention://agent/" + f.memberA} {
				if !strings.Contains(instr, part) {
					t.Fatalf("member brief misses %q:\n%s", part, instr)
				}
			}
			if strings.Contains(instr, "## Squad Operating Protocol") || strings.Contains(instr, "mention://agent/"+f.memberB) {
				t.Fatalf("member brief must not carry the leader protocol or offer the member itself:\n%s", instr)
			}
			direct := strings.Contains(instr, "hand the issue to each other directly")
			if direct != (mode == service.SquadHandoffModeDirect) {
				t.Fatalf("handoff section does not follow mode %s:\n%s", mode, instr)
			}
		})
	}
}

func TestUpdateSquadHandoffMode(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newSquadHandoffFixture(t, service.SquadHandoffModeLeader)
	put := func(mode string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		testHandler.UpdateSquad(w, squadScopeReq("", http.MethodPut, "/api/squads/"+f.squadID, map[string]any{"handoff_mode": mode}, map[string]string{"id": f.squadID}))
		return w
	}
	if w := put("sometimes"); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown mode: got %d", w.Code)
	}
	w := put(service.SquadHandoffModeDirect)
	var resp SquadResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.HandoffMode != service.SquadHandoffModeDirect {
		t.Fatalf("set direct: %d %s", w.Code, w.Body.String())
	}
	// A write that leaves the mode out keeps it.
	w = httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq("", http.MethodPut, "/api/squads/"+f.squadID, map[string]any{"description": "kept"}, map[string]string{"id": f.squadID}))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.HandoffMode != service.SquadHandoffModeDirect {
		t.Fatalf("partial update changed the mode: %d %s", w.Code, w.Body.String())
	}
}

func TestListSquadBriefs(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	w := httptest.NewRecorder()
	testHandler.ListSquadBriefs(w, squadScopeReq("", http.MethodGet, "/api/squads/"+f.squadID+"/briefs", nil, map[string]string{"id": f.squadID}))
	var resp SquadBriefsResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("list briefs: %d %s", w.Code, w.Body.String())
	}
	if resp.HandoffMode != service.SquadHandoffModeDirect || len(resp.Briefs) != 3 {
		t.Fatalf("briefs = %+v", resp)
	}
	if !resp.Briefs[0].IsLeader || resp.Briefs[0].MemberID != f.leaderID || !strings.Contains(resp.Briefs[0].Brief, "## Handoff Mode: Direct") {
		t.Fatalf("leader brief = %+v", resp.Briefs[0])
	}
	for _, b := range resp.Briefs[1:] {
		if b.IsLeader || !strings.Contains(b.Brief, "## Squad Member Brief") {
			t.Fatalf("member brief = %+v", b)
		}
	}

	stranger := createPlainMember(t, "squad-briefs-stranger@multica.test")
	w = httptest.NewRecorder()
	testHandler.ListSquadBriefs(w, squadScopeReq(stranger, http.MethodGet, "/api/squads/"+f.squadID+"/briefs", nil, map[string]string{"id": f.squadID}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("a member who cannot edit the squad: got %d", w.Code)
	}
}

// A comment the leader accepted because its named member was archived stays
// with the leader when it is replayed after that member is restored.
func TestBlockedMentionFallbackReplaysToLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	setup := func(t *testing.T) (squadHandoffFixture, db.Issue, string, db.AgentTaskQueue) {
		f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
		dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, f.memberB)
		f.postAsMemberA(t, handoffMention("agent", "Reviewer", f.memberB)+" please review the PR")
		var commentID, leaderTaskID string
		dbfx.QueryRow(t, `SELECT id FROM comment WHERE issue_id = $1 AND author_id = $2 ORDER BY created_at DESC LIMIT 1`, f.issueID, f.memberA).Scan(&commentID)
		dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, f.leaderID).Scan(&leaderTaskID)
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'cancelled' WHERE id = $1`, leaderTaskID)
		dbfx.Exec(t, `UPDATE agent SET archived_at = NULL WHERE id = $1`, f.memberB)
		issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(f.issueID))
		if err != nil {
			t.Fatal(err)
		}
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(leaderTaskID))
		if err != nil {
			t.Fatal(err)
		}
		return f, issue, commentID, task
	}

	t.Run("completion replay", func(t *testing.T) {
		f, _, commentID, _ := setup(t)
		completedID := seedCompletedTaskOnIssueBefore(t, f.leaderID, f.issueID, f.leaderRuntime)
		dbfx.Exec(t, `UPDATE agent_task_queue SET coalesced_comment_ids = ARRAY[$2::uuid] WHERE id = $1`, completedID, commentID)
		completed, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(completedID))
		if err != nil {
			t.Fatal(err)
		}
		testHandler.reconcileCommentsOnCompletion(ctx, &completed)
		if f.queuedTasks(t, f.leaderID) != 1 || f.queuedTasks(t, f.memberB) != 0 {
			t.Fatal("the accepted comment must be replayed to the leader only")
		}
	})

	t.Run("cancelled batch retrigger", func(t *testing.T) {
		f, issue, _, cancelled := setup(t)
		testHandler.retriggerCancelledTaskSurvivors(ctx, issue, []db.AgentTaskQueue{cancelled}, pgtype.UUID{})
		if f.queuedTasks(t, f.leaderID) != 1 || f.queuedTasks(t, f.memberB) != 0 {
			t.Fatal("the accepted comment must be retriggered for the leader only")
		}
	})

	t.Run("durable obligation replay", func(t *testing.T) {
		f, _, commentID, _ := setup(t)
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE comment_id = $1`, commentID)
		if dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id = $1 AND agent_id = $2`, commentID, f.leaderID) != 1 {
			t.Fatal("the fallback hand-off was not retained for the leader")
		}
		dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at = '-infinity', lease_until = '-infinity' WHERE comment_id = $1`, commentID)
		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatal(err)
		}
		if f.queuedTasks(t, f.leaderID) != 1 || f.queuedTasks(t, f.memberB) != 0 {
			t.Fatal("the retained hand-off must be replayed to the leader only")
		}
	})
}

// Suppressing the only runnable mention is the author's choice: no outcome,
// so the comment must not fall back to the leader (with or without another,
// refused mention next to it).
func TestSuppressedMentionDoesNotFallBackToLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for name, extra := range map[string]string{
		"only the suppressed mention": "",
		"with a refused mention":      " " + handoffMention("agent", "Ghost", "00000000-0000-0000-0000"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
			req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
				"content":            handoffMention("agent", "Reviewer", f.memberB) + extra + " please review",
				"suppress_agent_ids": []string{f.memberB},
			}), "id", f.issueID)
			req.Header.Set("X-Agent-ID", f.memberA)
			req.Header.Set("X-Task-ID", f.memberATask)
			testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated)
			if f.queuedTasks(t, f.memberB) != 0 || f.queuedTasks(t, f.leaderID) != 0 {
				t.Fatal("a suppressed mention must not start the member or the leader")
			}
		})
	}
}

// A refused hand-off that falls back to a running leader honors steer: the
// comment joins that turn instead of queuing a follow-up run.
func TestRefusedMentionFallbackSteersRunningLeader(t *testing.T) {
	f := newAgentSteerFixture(t)
	squadID := dbfx.Squad(t, "Refused mention steer squad", f.agentID)
	dbfx.SquadMember(t, squadID, "agent", f.callerAgent)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID)
	dbfx.Exec(t, `UPDATE agent_task_queue SET squad_id = $2, is_leader_task = true WHERE id = $1`, f.taskID, squadID)
	dbfx.Exec(t, `UPDATE agent_task_queue SET squad_id = $2, trigger_comment_id = $3 WHERE id = $1`, f.callerTask, squadID, f.triggerID)
	created := postAgentComment(t, f.issueID, f.callerAgent, f.callerTask, map[string]any{
		"content":   handoffMention("agent", "Ghost", "00000000-0000-0000-0000") + " done, please take it from here",
		"parent_id": f.triggerID, "steer": true,
	})
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1 AND comment_id = $2`, f.taskID, created.ID); n != 1 {
		t.Fatalf("leader steering bindings = %d, want 1; outcomes %+v", n, created.TriggerOutcomes)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND status = 'queued'`, f.agentID); n != 0 {
		t.Fatalf("queued leader follow-ups = %d, want 0", n)
	}
}

// The composer preview shows the leader for a hand-off whose mentions are
// already refused while resolving, as the submit will start it.
func TestPreviewShowsLeaderForRefusedMentions(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments/trigger-preview", map[string]any{
		"content": handoffMention("agent", "Ghost", "00000000-0000-0000-0000") + " please review",
	}), "id", f.issueID)
	req.Header.Set("X-Agent-ID", f.memberA)
	req.Header.Set("X-Task-ID", f.memberATask)
	var preview CommentTriggerPreviewResponse
	testutil.Call(t, testHandler.PreviewCommentTriggers, req).Want(http.StatusOK).JSON(&preview)
	if len(preview.Agents) != 1 || preview.Agents[0].ID != f.leaderID || len(preview.Blocked) != 1 {
		t.Fatalf("preview = %+v, want the leader and one blocked mention", preview)
	}
}

// An accepted direct hand-off at the round or daily limit waits behind the
// target's old-head run, then the drainer replays it. The replay must not count
// the hand-off's own record against the limit and hand it to the leader.
func TestDirectSquadHandoffReplayAtLimit(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for name, tc := range map[string]struct {
		pr   int
		seed func(squadHandoffFixture)
	}{
		"round limit": {9995601, func(f squadHandoffFixture) {
			for i := 0; i < service.SquadHandoffRoundLimit-1; i++ {
				f.seedMemberHandoff(t, f.memberA, f.memberB)
				f.seedMemberHandoff(t, f.memberB, f.memberA)
			}
		}},
		"daily limit": {9995602, func(f squadHandoffFixture) {
			for i := 0; i < service.SquadHandoffDailyLimit-1; i++ {
				f.seedMemberHandoff(t, f.memberB, f.leaderID)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
			tc.seed(f)
			seedDupRacePR(t, f.issueID, tc.pr)
			rootID := dbfx.Comment(t, f.issueID, "Old-head review request")
			blocker := dbfx.Task(t, f.memberB, testutil.Cols{
				"runtime_id": f.runtimeB, "issue_id": f.issueID, "trigger_comment_id": rootID,
				"status": "queued", "context": map[string]any{"head_sha": dupRaceHeadA},
			})
			dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id = $1`, f.issueID)
			before := len(f.handoffs(t))
			// Same thread as the old-head run, so the hand-off cannot get its own slot.
			req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
				"content": handoffMention("agent", "Reviewer", f.memberB) + " last pass please", "parent_id": rootID,
			}), "id", f.issueID)
			req.Header.Set("X-Agent-ID", f.memberA)
			req.Header.Set("X-Task-ID", f.memberATask)
			testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated)
			if got := f.handoffs(t); len(got) != before+1 || got[0]["kind"] != "member" || got[0]["to_id"] != f.memberB {
				t.Fatalf("the hand-off at the limit was not accepted: %+v", got[0])
			}
			if f.queuedTasks(t, f.memberB) != 1 || f.queuedTasks(t, f.leaderID) != 0 {
				t.Fatal("the hand-off must wait behind the old-head run")
			}
			dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, blocker)
			dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at = '-infinity', lease_until = '-infinity' WHERE issue_id = $1`, f.issueID)
			if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
				t.Fatal(err)
			}
			if f.queuedTasks(t, f.memberB) != 1 || f.queuedTasks(t, f.leaderID) != 0 {
				t.Fatal("the replayed hand-off must start the named member, not the leader")
			}
			if got := f.handoffs(t); len(got) != before+1 {
				t.Fatalf("the replay recorded the hand-off again: %+v", got[0])
			}
		})
	}
}
