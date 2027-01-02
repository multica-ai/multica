package handler

import (
	"maps"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func findCommentOutcome(t *testing.T, outcomes []CommentTriggerOutcome, targetID string) CommentTriggerOutcome {
	t.Helper()
	for _, o := range outcomes {
		if o.TargetID == targetID {
			return o
		}
	}
	t.Fatalf("no trigger outcome for target %s in %+v", targetID, outcomes)
	return CommentTriggerOutcome{}
}

// TestMentionOutcomesForSharedLeader: an agent runs once however many of the
// mentions lead to it, in the leader role when a squad is among them, and each
// named target still gets its own outcome (MUL-4525).
func TestMentionOutcomesForSharedLeader(t *testing.T) {
	leaderID := createHandlerTestAgent(t, "Shared leader", nil)
	squad1, squad2 := dbfx.Squad(t, "Shared squad 1", leaderID), dbfx.Squad(t, "Shared squad 2", leaderID)
	agent, s1, s2 := agentMention("A", leaderID), handoffMention("squad", "S1", squad1), handoffMention("squad", "S2", squad2)
	for _, tc := range []struct {
		name, content string
		want          map[string]DispatchStatus
	}{
		{"agent first", agent + " " + s1, map[string]DispatchStatus{leaderID: DispatchQueued, squad1: DispatchQueued}},
		{"squad first", s1 + " " + agent, map[string]DispatchStatus{leaderID: DispatchQueued, squad1: DispatchQueued}},
		{"two squads", s1 + " " + s2, map[string]DispatchStatus{squad1: DispatchQueued, squad2: DispatchCoalesced}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := createCommentTriggerPreviewIssue(t, "shared leader", "", "")
			got := map[string]DispatchStatus{}
			for _, o := range postMemberComment(t, issueID, map[string]any{"content": tc.content}).TriggerOutcomes {
				got[o.TargetID] = o.Status
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("outcomes = %v, want %v", got, tc.want)
			}
			requireQueuedRuns(t, issueID, []wokenRun{{leaderID, squad1}})
		})
	}
}

// A leader that names its own squad starts nothing. With no active run to pick
// the comment up, the outcome must not read like a success.
func TestLeaderSelfMentionWithoutActiveRunIsBlocked(t *testing.T) {
	leaderID := createHandlerTestAgent(t, "Self-mention leader", nil)
	squadID := dbfx.Squad(t, "Self-mention squad", leaderID)
	issueID := createCommentTriggerPreviewIssue(t, "self-mention after the run", "", "")
	taskID := dbfx.Task(t, leaderID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issueID, "status": "completed", "is_leader_task": true, "squad_id": squadID,
	})
	got := postAgentComment(t, issueID, leaderID, taskID, map[string]any{"content": handoffMention("squad", "S", squadID) + " revisit"})
	if o := findCommentOutcome(t, got.TriggerOutcomes, squadID); o.Status != DispatchBlocked || o.ReasonCode != ReasonSelfTriggerSuppressed {
		t.Errorf("outcome = %+v, want blocked/self_trigger_suppressed", o)
	}
	requireQueuedRuns(t, issueID, nil)
}

// The same report can be the final deliverable or a request for a specific
// next step. Report routing facts without inferring intent from the text.
func TestCreateComment_AgentHandoffRoute(t *testing.T) {
	for _, tc := range []struct {
		name, next string
		noRoute    bool
	}{
		{name: "reply to delegator without a mention", noRoute: true},
		{name: "plain name", next: "lead", noRoute: true},
		{name: "ask delegator to decide", next: "coordinator"},
		{name: "ask another agent to release", next: "release"},
		{name: "intentional note", next: "note"},
		{name: "blocked mention", next: "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			coordinator := dbfx.Agent(t, "Coordinator", testRuntimeID)
			worker := dbfx.Agent(t, "Tester", testRuntimeID)
			release := dbfx.Agent(t, "Release", testRuntimeID)
			issue := dbfx.Issue(t, "Regression results", testutil.Cols{
				"status": "in_progress", "assignee_type": "agent", "assignee_id": coordinator,
			})
			source := dbfx.Task(t, coordinator, testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": issue, "status": "completed",
			})
			parent := dbfx.Comment(t, issue, agentMention("Tester", worker)+" run the tests", testutil.Cols{
				"author_type": "agent", "author_id": coordinator, "source_task_id": source,
			})
			task := dbfx.Task(t, worker, testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": issue, "status": "running",
				"trigger_comment_id": parent, "trigger_evidence_kind": "comment", "delegated_from_task_id": source,
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			})
			dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), issue)
			dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1 AND id <> $2", issue, parent)
			content := "All tests passed."
			var want string
			switch tc.next {
			case "lead":
				content += " lead"
			case "coordinator":
				want = coordinator
				content += " " + agentMention("Coordinator", want) + " decide whether to ship"
			case "release":
				want = release
				content += " " + agentMention("Release", want) + " ship the release"
			case "note":
				content = "/note " + content
			case "blocked":
				content += " " + agentMention("Missing", "00000000-0000-4000-8000-000000000001")
			}
			got := postAgentComment(t, issue, worker, task, map[string]any{"content": content, "parent_id": parent})
			if got.NoAgentRoute != tc.noRoute {
				t.Fatalf("no_agent_route = %v, want %v, outcomes = %+v", got.NoAgentRoute, tc.noRoute, got.TriggerOutcomes)
			}
			if tc.next == "blocked" && (len(got.TriggerOutcomes) != 1 || got.TriggerOutcomes[0].Status != DispatchBlocked) {
				t.Fatalf("missing refusal: %+v", got.TriggerOutcomes)
			}
			for _, id := range []string{coordinator, release} {
				count := queuedTaskCountForAgentIssue(t, issue, id)
				if (id == want && count != 1) || (id != want && count != 0) {
					t.Fatalf("queued %d for %s, expected only %q", count, id, want)
				}
			}
		})
	}
}

func TestCreateComment_NoAgentRouteSkipsSquadAndHumanHandoffs(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		wantLeader    int
	}{
		{"implicit leader", "Tests passed.", 1},
		{"waiting for a person", handoffMention("member", "Owner", testUserID) + " please approve", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSquadHandoffFixture(t, service.SquadHandoffModeDirect)
			leaderTask := dbfx.Task(t, f.leaderID, testutil.Cols{
				"runtime_id": f.leaderRuntime, "issue_id": f.issueID, "status": "completed",
			})
			dbfx.Exec(t, "UPDATE agent_task_queue SET delegated_from_task_id = $1 WHERE id = $2", leaderTask, f.memberATask)
			got := postAgentComment(t, f.issueID, f.memberA, f.memberATask, map[string]any{"content": tc.content})
			if got.NoAgentRoute || len(got.TriggerOutcomes) != 0 {
				t.Fatalf("unexpected routing diagnostic %+v", got)
			}
			if n := f.queuedTasks(t, f.leaderID); n != tc.wantLeader {
				t.Fatalf("leader runs = %d, want %d", n, tc.wantLeader)
			}
		})
	}
}

func TestCreateComment_NoAgentRouteRequiresAnotherAgent(t *testing.T) {
	for _, tc := range []string{"member mention", "self wakeup", "unrelated issue", "failure recovery", "agent-created issue"} {
		t.Run(tc, func(t *testing.T) {
			worker := dbfx.Agent(t, "Review worker", testRuntimeID)
			issue := dbfx.Issue(t, "Review request")
			cols := testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": issue, "status": "running",
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			}
			body := map[string]any{"content": "Review complete."}
			switch tc {
			case "member mention":
				parent := dbfx.Comment(t, issue, agentMention("Reviewer", worker)+" review this")
				cols["trigger_comment_id"] = parent
				body["parent_id"] = parent
			case "self wakeup":
				cols["trigger_evidence_kind"] = "issue_wakeup"
				cols["delegated_from_task_id"] = dbfx.Task(t, worker, testutil.Cols{
					"runtime_id": testRuntimeID, "issue_id": issue, "status": "completed",
				})
			case "failure recovery":
				failed := dbfx.Agent(t, "Failed worker", testRuntimeID)
				cols["trigger_evidence_kind"] = "delegated_failure"
				cols["delegated_from_task_id"] = dbfx.Task(t, failed, testutil.Cols{
					"runtime_id": testRuntimeID, "issue_id": issue, "status": "failed",
				})
			case "agent-created issue":
				// Also covers quick-create: the issue's origin task belongs
				// to another agent, but the handoff is the assignment.
				creator := dbfx.Agent(t, "Issue creator", testRuntimeID)
				cols["trigger_evidence_kind"] = "issue_assignment"
				cols["delegated_from_task_id"] = dbfx.Task(t, creator, testutil.Cols{
					"runtime_id": testRuntimeID, "issue_id": dbfx.Issue(t, "Parent issue"), "status": "completed",
				})
			case "unrelated issue":
				other := dbfx.Agent(t, "Review coordinator", testRuntimeID)
				cols["trigger_evidence_kind"] = "comment"
				cols["delegated_from_task_id"] = dbfx.Task(t, other, testutil.Cols{
					"runtime_id": testRuntimeID, "issue_id": issue, "status": "completed",
				})
				issue = dbfx.Issue(t, "Another issue")
			}
			task := dbfx.Task(t, worker, cols)
			dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issue)
			got := postAgentComment(t, issue, worker, task, body)
			if got.NoAgentRoute || len(got.TriggerOutcomes) != 0 {
				t.Fatalf("unexpected handoff diagnostic for %s: %+v", tc, got)
			}
		})
	}
}

// The gate reads trigger_evidence_kind, so pin that a run started by a real
// agent mention still carries "comment" and keeps the hint.
func TestCreateComment_NoAgentRouteFollowsRealMentionDispatch(t *testing.T) {
	coordinator := dbfx.Agent(t, "Dispatch coordinator", testRuntimeID)
	worker := dbfx.Agent(t, "Dispatch tester", testRuntimeID)
	issue := dbfx.Issue(t, "Dispatch regression", testutil.Cols{
		"status": "in_progress", "assignee_type": "agent", "assignee_id": coordinator,
	})
	source := dbfx.Task(t, coordinator, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issue, "status": "running",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id = $1"), issue)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issue)
	handoff := postAgentComment(t, issue, coordinator, source, map[string]any{"content": agentMention("Dispatch tester", worker) + " run the tests"})
	var task string
	dbfx.QueryRow(t, `UPDATE agent_task_queue SET status = 'running' WHERE issue_id = $1 AND agent_id = $2 RETURNING id::text`, issue, worker).Scan(&task)
	got := postAgentComment(t, issue, worker, task, map[string]any{"content": "All tests passed.", "parent_id": handoff.ID})
	if !got.NoAgentRoute {
		t.Fatalf("mention-dispatched worker lost the hint: %+v", got)
	}
}

// GH #11621: a reviewer's rejection on another agent's issue reached nobody and
// said nothing. What started the author's run does not matter; whether another
// agent had a stake in the comment does.
func TestCreateComment_NoAgentRouteWhenAssignedAgentIsNotReached(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(t *testing.T, author, other string) (cols testutil.Cols, content string)
		reply   string // author of the replied-to comment: "", "other" or "member"
		ask     bool   // the comment is a question card, which waits for a person
		noRoute bool
	}{
		{name: "issue assigned to another agent", noRoute: true, setup: func(_ *testing.T, _, other string) (testutil.Cols, string) {
			return testutil.Cols{"assignee_type": "agent", "assignee_id": other}, "Rejected: tests are missing."
		}},
		{name: "person mentioned but the assignee is not", noRoute: true, setup: func(_ *testing.T, _, other string) (testutil.Cols, string) {
			return testutil.Cols{"assignee_type": "agent", "assignee_id": other}, handoffMention("member", "Owner", testUserID) + " rejected"
		}},
		{name: "question card", ask: true, setup: func(_ *testing.T, _, other string) (testutil.Cols, string) {
			return testutil.Cols{"assignee_type": "agent", "assignee_id": other}, "I need a decision."
		}},
		{name: "assignee mentioned", setup: func(_ *testing.T, _, other string) (testutil.Cols, string) {
			return testutil.Cols{"assignee_type": "agent", "assignee_id": other}, agentMention("Assignee", other) + " please fix"
		}},
		{name: "own issue", setup: func(_ *testing.T, author, _ string) (testutil.Cols, string) {
			return testutil.Cols{"assignee_type": "agent", "assignee_id": author}, "Done."
		}},
		{name: "leader on its squad's issue", setup: func(t *testing.T, author, _ string) (testutil.Cols, string) {
			return testutil.Cols{"assignee_type": "squad", "assignee_id": dbfx.Squad(t, "Route squad", author)}, "Summary."
		}},
		{name: "unassigned issue", setup: func(*testing.T, string, string) (testutil.Cols, string) {
			return testutil.Cols{}, "Note."
		}},
		{name: "reply to another agent", reply: "other", noRoute: true, setup: func(*testing.T, string, string) (testutil.Cols, string) {
			return testutil.Cols{}, "I disagree."
		}},
		{name: "reply to a person", reply: "member", setup: func(*testing.T, string, string) (testutil.Cols, string) {
			return testutil.Cols{}, "Here is the answer."
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			author := dbfx.Agent(t, "Route author", testRuntimeID)
			other := dbfx.Agent(t, "Route other", testRuntimeID)
			cols, content := tc.setup(t, author, other)
			issue := dbfx.Issue(t, "Route issue", cols)
			// A run on another issue: neither a comment nor a delegation started it here.
			// Its latest role on a squad issue is the leader's own.
			taskCols := testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": dbfx.Issue(t, "Author's own issue"), "status": "running",
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			}
			if cols["assignee_type"] == "squad" {
				taskCols["issue_id"], taskCols["is_leader_task"], taskCols["squad_id"] = issue, true, cols["assignee_id"]
			}
			body := map[string]any{"content": content}
			if tc.ask {
				taskCols["issue_id"], body["question"] = issue, exportQuestionBody("")["question"]
			}
			task := dbfx.Task(t, author, taskCols)
			dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", issue)
			dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issue)
			switch tc.reply {
			case "other":
				body["parent_id"] = dbfx.Comment(t, issue, "Looks fine to me.", testutil.Cols{"author_type": "agent", "author_id": other})
			case "member":
				body["parent_id"] = dbfx.Comment(t, issue, "What changed?")
			}
			if got := postAgentComment(t, issue, author, task, body); got.NoAgentRoute != tc.noRoute {
				t.Fatalf("no_agent_route = %v, want %v, outcomes = %+v", got.NoAgentRoute, tc.noRoute, got.TriggerOutcomes)
			}
		})
	}
}

// A member's plain comment normally starts the assignee, so the cases where it
// does not are worth telling; talking to a person is a choice.
func TestCreateComment_NoAgentRouteForMember(t *testing.T) {
	assignee := dbfx.Agent(t, "Member route assignee", testRuntimeID)
	issue := dbfx.Issue(t, "Member route issue", testutil.Cols{"assignee_type": "agent", "assignee_id": assignee})
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", issue)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issue)
	parent := dbfx.Comment(t, issue, "I think this is ready.")
	for _, tc := range []struct {
		name    string
		body    map[string]any
		noRoute bool
	}{
		{"reply to a person starts nobody", map[string]any{"content": "Not yet.", "parent_id": parent}, true},
		{"talking to a person", map[string]any{"content": handoffMention("member", "Owner", testUserID) + " ready?", "parent_id": parent}, false},
		{"note", map[string]any{"content": "/note check later", "parent_id": parent}, false},
		{"new comment starts the assignee", map[string]any{"content": "Please continue."}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got CommentResponse
			req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issue+"/comments", tc.body), "id", issue)
			testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&got)
			if got.NoAgentRoute != tc.noRoute {
				t.Fatalf("no_agent_route = %v, want %v, outcomes = %+v", got.NoAgentRoute, tc.noRoute, got.TriggerOutcomes)
			}
		})
	}
}
