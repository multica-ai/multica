package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

// TestCreateComment_MixedMentionSurfacesPartialTriggerOutcomes is the MUL-4525 §2
// acceptance test for Bohan's exact scenario: a comment @mentions an agent the
// author can invoke AND a squad whose private leader they cannot. The comment is
// still saved (one blocked mention must not reject it), and the response carries
// per-target outcomes — queued for the allowed agent, blocked +
// invocation_not_allowed for the squad — so the client can show partial success
// instead of a silent no-op. The preview surfaces the same split before sending.
func TestCreateComment_MixedMentionSurfacesPartialTriggerOutcomes(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	allowedAgentID := createHandlerTestAgent(t, "Outcome Allowed Agent", nil)
	// A private leader owned by someone other than testUserID: the workspace
	// owner can VIEW it but cannot INVOKE it (no admin bypass).
	privateLeaderID, _, _ := privateAgentTestFixture(t)
	squadID := createCommentTriggerPreviewSquad(t, "Outcome Private Squad", privateLeaderID)
	issueID := createCommentTriggerPreviewIssue(t, "mixed mention partial outcomes", "", "")

	content := fmt.Sprintf(
		"[@Allowed](mention://agent/%s) [@Squad](mention://squad/%s) please take a look",
		allowedAgentID, squadID,
	)

	// Preview surfaces both the allowed agent and the blocked squad.
	preview := previewCommentTriggersForTest(t, issueID, map[string]any{"content": content})
	requirePreviewAgents(t, preview, allowedAgentID)
	if len(preview.Blocked) != 1 {
		t.Fatalf("preview blocked = %+v, want 1 entry", preview.Blocked)
	}
	if b := preview.Blocked[0]; b.TargetType != "squad" || b.TargetID != squadID ||
		b.Status != DispatchBlocked || b.ReasonCode != ReasonInvocationNotAllowed {
		t.Fatalf("preview blocked[0] = %+v, want squad %s blocked/invocation_not_allowed", b, squadID)
	}

	// Create the comment: it must save (201) and report partial outcomes.
	w := httptest.NewRecorder()
	r := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": content}), "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201 (comment must save despite blocked mention), got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode comment: %v", err)
	}
	if resp.ID == "" {
		t.Fatal("comment was not saved")
	}
	if len(resp.TriggerOutcomes) != 2 {
		t.Fatalf("trigger_outcomes = %+v, want 2 (one queued, one blocked)", resp.TriggerOutcomes)
	}

	allowed := findCommentOutcome(t, resp.TriggerOutcomes, allowedAgentID)
	if allowed.TargetType != "agent" || allowed.Status != DispatchQueued {
		t.Errorf("allowed outcome = %+v, want agent/queued", allowed)
	}
	blocked := findCommentOutcome(t, resp.TriggerOutcomes, squadID)
	if blocked.TargetType != "squad" || blocked.Status != DispatchBlocked || blocked.ReasonCode != ReasonInvocationNotAllowed {
		t.Errorf("blocked outcome = %+v, want squad/blocked/invocation_not_allowed", blocked)
	}

	// The allowed agent ran; the private leader was never enqueued.
	if got := countQueuedCommentTriggerTasks(t, issueID, allowedAgentID); got != 1 {
		t.Errorf("allowed agent queued tasks = %d, want 1", got)
	}
	var leaderTasks int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, privateLeaderID).Scan(&leaderTasks); err != nil {
		t.Fatalf("count leader tasks: %v", err)
	}
	if leaderTasks != 0 {
		t.Errorf("blocked private leader tasks = %d, want 0", leaderTasks)
	}
}

// TestCreateComment_BlockedMentionReasonDoesNotEnumeratePrivateAgent pins the
// enumeration-safety rule (MUL-4525 §2): a mention the author cannot invoke and a
// mention of a truly nonexistent agent both return the same generic
// invocation_not_allowed, so a blocked reason can never confirm a private
// agent's existence.
func TestCreateComment_BlockedMentionReasonDoesNotEnumeratePrivateAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	privateAgentID, _, _ := privateAgentTestFixture(t)
	issueID := createCommentTriggerPreviewIssue(t, "blocked mention enumeration safety", "", "")
	nonexistentID := "00000000-0000-0000-0000-0000000000ff"

	content := fmt.Sprintf(
		"[@Private](mention://agent/%s) [@Ghost](mention://agent/%s) ping",
		privateAgentID, nonexistentID,
	)
	preview := previewCommentTriggersForTest(t, issueID, map[string]any{"content": content})
	if len(preview.Agents) != 0 {
		t.Fatalf("preview agents = %+v, want none", preview.Agents)
	}
	if len(preview.Blocked) != 2 {
		t.Fatalf("preview blocked = %+v, want 2", preview.Blocked)
	}
	for _, b := range preview.Blocked {
		if b.ReasonCode != ReasonInvocationNotAllowed {
			t.Errorf("blocked %s reason = %q, want invocation_not_allowed (must not distinguish private-exists from not-found)", b.TargetID, b.ReasonCode)
		}
	}
}

// TestCreateComment_AgentAndSameLeaderSquad is Elon's round-3 must-fix 1
// acceptance test: when a comment names BOTH @Agent A and @Squad S whose leader
// is A, the run coalesces to ONE task that carries the LEADER role
// (is_leader_task + squad_id=S, so the daemon injects S's briefing) regardless
// of mention order, and each explicitly-named target still gets its own outcome
// (MUL-4525). The old first-mention-wins dedup could drop the leader role when
// @Agent A came first — this asserts the role independent of order.
func TestCreateComment_AgentAndSameLeaderSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	cases := []struct {
		name    string
		content func(agentID, squadID string) string
	}{
		{"agent mention first", func(a, s string) string {
			return fmt.Sprintf("[@A](mention://agent/%s) [@S](mention://squad/%s) please", a, s)
		}},
		{"squad mention first", func(a, s string) string {
			return fmt.Sprintf("[@S](mention://squad/%s) [@A](mention://agent/%s) please", s, a)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentID := createHandlerTestAgent(t, "Shared Leader Agent "+tc.name, nil)
			squadID := createCommentTriggerPreviewSquad(t, "Shared Leader Squad "+tc.name, agentID)
			issueID := createCommentTriggerPreviewIssue(t, "same-leader "+tc.name, "", "")

			w := httptest.NewRecorder()
			r := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": tc.content(agentID, squadID)}), "id", issueID)
			testHandler.CreateComment(w, r)
			if w.Code != http.StatusCreated {
				t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
			}
			var resp CommentResponse
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("decode comment: %v", err)
			}

			// One coalesced execution carrying the leader role for squad S.
			var taskCount int
			var isLeader bool
			var taskSquadID string
			if err := testPool.QueryRow(ctx, `
				SELECT count(*), COALESCE(bool_or(is_leader_task), false), COALESCE(max(squad_id::text), '')
				FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
			`, issueID, agentID).Scan(&taskCount, &isLeader, &taskSquadID); err != nil {
				t.Fatalf("read task role: %v", err)
			}
			if taskCount != 1 {
				t.Fatalf("queued tasks = %d, want 1 (coalesced execution)", taskCount)
			}
			if !isLeader {
				t.Errorf("execution is_leader_task = false, want true (leader role must win regardless of order)")
			}
			if taskSquadID != squadID {
				t.Errorf("execution squad_id = %q, want %q", taskSquadID, squadID)
			}

			// Two outcomes — one per explicitly-named target — both queued.
			if len(resp.TriggerOutcomes) != 2 {
				t.Fatalf("trigger_outcomes = %+v, want 2 (agent + squad)", resp.TriggerOutcomes)
			}
			if o := findCommentOutcome(t, resp.TriggerOutcomes, agentID); o.TargetType != "agent" || o.Status != DispatchQueued {
				t.Errorf("agent outcome = %+v, want agent/queued", o)
			}
			if o := findCommentOutcome(t, resp.TriggerOutcomes, squadID); o.TargetType != "squad" || o.Status != DispatchQueued {
				t.Errorf("squad outcome = %+v, want squad/queued", o)
			}
		})
	}
}

// TestCreateComment_TwoSquadsSharingLeaderCoalescesNonWinner is Elon's round-3
// must-fix 1 (multi-squad case): two DIFFERENT squads share the same leader and
// both are @mentioned. The single leader agent runs ONCE carrying one squad's
// context; the other squad's mention folds into that run and is reported
// coalesced — never a second task, and never both reported queued (MUL-4525).
func TestCreateComment_TwoSquadsSharingLeaderCoalescesNonWinner(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "Two-Squad Shared Leader", nil)
	squad1 := createCommentTriggerPreviewSquad(t, "Two-Squad S1", leaderID)
	squad2 := createCommentTriggerPreviewSquad(t, "Two-Squad S2", leaderID)
	issueID := createCommentTriggerPreviewIssue(t, "two squads sharing leader", "", "")
	content := fmt.Sprintf("[@S1](mention://squad/%s) [@S2](mention://squad/%s) please", squad1, squad2)

	w := httptest.NewRecorder()
	r := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": content}), "id", issueID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode comment: %v", err)
	}

	// Exactly one queued task (a single leader agent can only run once).
	if got := countQueuedCommentTriggerTasks(t, issueID, leaderID); got != 1 {
		t.Fatalf("queued tasks = %d, want 1", got)
	}
	// Two squad outcomes; exactly one queued (the executed squad) and one
	// coalesced (the folded squad) — never both queued.
	if len(resp.TriggerOutcomes) != 2 {
		t.Fatalf("trigger_outcomes = %+v, want 2", resp.TriggerOutcomes)
	}
	statuses := map[DispatchStatus]int{}
	for _, o := range resp.TriggerOutcomes {
		if o.TargetType != "squad" {
			t.Errorf("outcome %+v: want squad target", o)
		}
		statuses[o.Status]++
	}
	if statuses[DispatchQueued] != 1 || statuses[DispatchCoalesced] != 1 {
		t.Errorf("outcome statuses = %v, want exactly 1 queued + 1 coalesced (not both queued)", statuses)
	}
}

// TestCreateComment_SquadLeaderSelfMentionCompletedTaskDoesNotFakeSuccess is
// Elon's round-3 must-fix 2: a squad leader's own @mention of its squad is
// suppressed by the self-trigger guard, but when its latest task is already
// TERMINAL (no active run), the outcome must NOT be a success-shaped `deferred`
// — it is a non-success `blocked/self_trigger_suppressed`, and no new task runs.
func TestCreateComment_SquadLeaderSelfMentionCompletedTaskDoesNotFakeSuccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	leaderID := createHandlerTestAgent(t, "Self-Mention Leader", nil)
	squadID := createCommentTriggerPreviewSquad(t, "Self-Mention Squad", leaderID)
	issueID := createCommentTriggerPreviewIssue(t, "self-mention completed task", "", "")

	// The leader's latest task on this issue is a COMPLETED leader task: the
	// self-trigger guard suppresses (latest role is leader) AND there is no
	// active run to cover the comment.
	var completedTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority, issue_id, is_leader_task, squad_id, started_at, completed_at)
		VALUES ($1, $2, 'completed', 0, $3, true, $4, now(), now())
		RETURNING id
	`, leaderID, handlerTestRuntimeID(t), issueID, squadID).Scan(&completedTaskID); err != nil {
		t.Fatalf("seed completed leader task: %v", err)
	}

	content := fmt.Sprintf("[@S](mention://squad/%s) revisit please", squadID)
	w := httptest.NewRecorder()
	r := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": content}), "id", issueID)
	// Author the comment AS the leader agent (A2A self-mention).
	r.Header.Set("X-Agent-ID", leaderID)
	r.Header.Set("X-Task-ID", completedTaskID)
	testHandler.CreateComment(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp CommentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode comment: %v", err)
	}

	// The self-mention neither re-fired the leader nor is covered by an active
	// run: the outcome is non-success, never a fake `deferred`.
	if len(resp.TriggerOutcomes) != 1 {
		t.Fatalf("trigger_outcomes = %+v, want 1", resp.TriggerOutcomes)
	}
	o := resp.TriggerOutcomes[0]
	if o.TargetType != "squad" || o.TargetID != squadID {
		t.Fatalf("outcome target = %+v, want squad %s", o, squadID)
	}
	if o.Status != DispatchBlocked || o.ReasonCode != ReasonSelfTriggerSuppressed {
		t.Errorf("outcome = %+v, want blocked/self_trigger_suppressed (must not fake success)", o)
	}
	// No new task was enqueued (only the pre-seeded completed one exists).
	var total int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, leaderID).Scan(&total); err != nil {
		t.Fatalf("count leader tasks: %v", err)
	}
	if total != 1 {
		t.Errorf("leader tasks = %d, want 1 (self-mention suppressed, no new task)", total)
	}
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

func TestCommentEnqueueFailureReportsIssueAgentPause(t *testing.T) {
	err := fmt.Errorf("enqueue comment: %w", service.ErrIssueAgentConsecutiveFailures)
	if got := commentEnqueueFailureReason(err); got != "issue_agent_consecutive_failures" {
		t.Fatalf("comment trigger reason = %q, want issue_agent_consecutive_failures", got)
	}
}

func TestAgentCommentSavesWhenTargetDispatchIsPaused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		delayed bool
	}{
		{name: "at submission"},
		{name: "during deferred delivery", delayed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if testHandler == nil || testPool == nil {
				t.Skip("database not available")
			}
			targetID, runtimeID, _ := createRuntimeGuardAgent(t, t.Context())
			authorID := dbfx.Agent(t, "Comment author during failure pause", runtimeID, testutil.Cols{
				"runtime_mode": "local", "visibility": "workspace",
			})
			issueID := dbfx.Issue(t, "Comment while automatic dispatch is paused")
			authorTaskID := dbfx.Task(t, authorID, testutil.Cols{
				"issue_id": issueID, "runtime_id": runtimeID, "status": "running",
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
			})
			content := fmt.Sprintf("[@Target](mention://agent/%s) Please review the results.", targetID)
			dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
			var commentID string
			var record db.CommentDeliveryObligation
			if tc.delayed {
				// Accept the handoff before the target reaches its third failure.
				commentID = dbfx.Comment(t, issueID, content, testutil.Cols{
					"author_type": "agent", "author_id": authorID, "source_task_id": authorTaskID,
				})
				record = commentDeliveryRecordForTest(t, parseUUID(commentID), parseUUID(targetID))
			}
			for _, minutesAgo := range []int{3, 2, 1} {
				at := time.Now().Add(-time.Duration(minutesAgo) * time.Minute)
				dbfx.Task(t, targetID, testutil.Cols{
					"issue_id": issueID, "runtime_id": runtimeID,
					"status": "failed", "failure_reason": "agent_error.process_failure",
					"created_at": at, "started_at": at, "completed_at": at,
				})
			}
			if tc.delayed {
				// A stale second attempt must not repeat the notice.
				for range 2 {
					if err := testHandler.drainCommentDeliveryObligation(t.Context(), record); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": content}), "id", issueID)
				req.Header.Set("X-Agent-ID", authorID)
				req.Header.Set("X-Task-ID", authorTaskID)
				var response CommentResponse
				testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&response)
				if response.ID == "" || response.Content != content {
					t.Fatalf("saved comment = %s %q", response.ID, response.Content)
				}
				if response.NoAgentRoute {
					t.Fatal("paused explicit target must keep its blocked dispatch outcome, not a missing-route hint")
				}
				outcome := findCommentOutcome(t, response.TriggerOutcomes, targetID)
				if outcome.Status != DispatchBlocked || outcome.ReasonCode != ReasonIssueAgentConsecutiveFailures {
					t.Fatalf("dispatch outcome = %+v", outcome)
				}
				commentID = response.ID
			}
			if got := countQueuedCommentTriggerTasks(t, issueID, targetID); got != 0 {
				t.Fatalf("paused target queued %d comment-triggered runs", got)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation
				WHERE comment_id=$1 AND agent_id=$2`, commentID, targetID); n != 0 {
				t.Fatalf("blocked comment left %d inputs for automatic replay", n)
			}
			var notice string
			var notices int
			if err := testPool.QueryRow(t.Context(), `
				SELECT count(*), COALESCE(min(content), '') FROM comment
				WHERE issue_id = $1 AND parent_id = $2 AND author_type = 'system' AND type = 'system'
			`, issueID, commentID).Scan(&notices, &notice); err != nil {
				t.Fatalf("load pause notice: %v", err)
			}
			if notices != 1 {
				t.Fatalf("got %d pause notices, want one", notices)
			}
			if !strings.Contains(notice, "**Target**: Automatic runs paused after three consecutive failures.") ||
				!strings.Contains(notice, "Complete a manual run successfully to resume.") {
				t.Fatalf("pause notice did not explain recovery: %q", notice)
			}
		})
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
