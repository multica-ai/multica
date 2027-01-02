package handler

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// This file owns "who does a comment wake". Each table row is one comment; add
// a row for a routing bug instead of a test. Folding into a pending run, steering and
// delivery retries have their own files.

func createCommentTriggerPreviewIssue(t *testing.T, title string, assigneeType, assigneeID string) string {
	t.Helper()
	cols := testutil.Cols{"last_activity_at": testutil.Raw("now()")}
	if assigneeType != "" {
		cols["assignee_type"], cols["assignee_id"] = assigneeType, assigneeID
	}
	issueID := dbfx.Issue(t, title, cols)
	cleanupCommentRuns(t, issueID)
	return issueID
}

// cleanupCommentRuns removes what the code under test adds to a fixture issue.
func cleanupCommentRuns(t *testing.T, issueID string) {
	t.Helper()
	dbfx.Cleanup(t, `DELETE FROM activity_log WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
}

func createCommentTriggerPreviewSquad(t *testing.T, name, leaderID string) string {
	t.Helper()
	return dbfx.Squad(t, name, leaderID)
}

func previewCommentTriggersForTest(t *testing.T, issueID string, body any) CommentTriggerPreviewResponse {
	t.Helper()
	var preview CommentTriggerPreviewResponse
	r := newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments/trigger-preview", body)
	testutil.Call(t, testHandler.PreviewCommentTriggers, withURLParam(r, "id", issueID)).Want(http.StatusOK).JSON(&preview)
	return preview
}

func postMemberComment(t *testing.T, issueID string, body map[string]any) CommentResponse {
	t.Helper()
	var created CommentResponse
	r := newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", body)
	testutil.Call(t, testHandler.CreateComment, withURLParam(r, "id", issueID)).Want(http.StatusCreated).JSON(&created)
	return created
}

func postCommentForTriggerPreviewTest(t *testing.T, issueID string, body map[string]any) string {
	t.Helper()
	return postMemberComment(t, issueID, body).ID
}

func updateCommentForTriggerPreviewTest(t *testing.T, commentID string, body map[string]any) {
	t.Helper()
	r := newRequest(http.MethodPut, "/api/comments/"+commentID, body)
	testutil.Call(t, testHandler.UpdateComment, withURLParam(r, "commentId", commentID)).Want(http.StatusOK)
}

func requirePreviewAgents(t *testing.T, preview CommentTriggerPreviewResponse, wantIDs ...string) {
	t.Helper()
	got := make([]string, 0, len(preview.Agents))
	for _, agent := range preview.Agents {
		got = append(got, agent.ID)
	}
	if want := sortedCopy(wantIDs...); !sameIDs(sortedCopy(got...), want) {
		t.Fatalf("preview agents = %+v, want ids %v", preview.Agents, want)
	}
}

// enqueueMentionedAgentTasksForTest mirrors the production path of a mention
// without the HTTP layer: compute the routes, then enqueue them.
func enqueueMentionedAgentTasksForTest(t *testing.T, ctx context.Context, issue db.Issue, comment db.Comment, parentComment *db.Comment, authorType, authorID string) {
	t.Helper()
	triggers, _ := testHandler.computeCommentAgentTriggers(ctx, issue, comment.Content, parentComment, authorType, authorID, commentTriggerComputeOptions{
		AuthoringTaskID: comment.SourceTaskID,
	})
	testHandler.enqueueCommentAgentTriggers(ctx, issue, commentDeliverySourceForTest(t, comment.ID), triggers)
}

// squadCommentTriggerFixture is an issue assigned to a squad. OtherID is an
// agent outside the squad's lead; both agents are open to the workspace.
type squadCommentTriggerFixture struct {
	Issue    db.Issue
	SquadID  string
	LeaderID string
	OtherID  string
}

func newSquadCommentTriggerFixture(t *testing.T) squadCommentTriggerFixture {
	t.Helper()
	fx := squadCommentTriggerFixture{
		LeaderID: createHandlerTestAgent(t, "Squad Comment Leader", nil),
		OtherID:  createHandlerTestAgent(t, "Squad Comment Other", nil),
	}
	fx.SquadID = dbfx.Squad(t, "Squad Comment Trigger", fx.LeaderID)
	issueID := createCommentTriggerPreviewIssue(t, "squad comment trigger", "squad", fx.SquadID)
	issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	fx.Issue = issue
	return fx
}

// wokenRun is a queued run as the routing tables compare it.
type wokenRun struct {
	AgentID string
	// LeadsSquad is the squad whose leader role the run carries.
	LeadsSquad string
}

// queuedRuns lists the issue's queued runs except the given ones.
func queuedRuns(t *testing.T, issueID string, except ...string) []wokenRun {
	t.Helper()
	tasks, err := testHandler.Queries.ListTasksByIssue(t.Context(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	var runs []wokenRun
	for _, task := range tasks {
		if task.Status != "queued" || slices.Contains(except, uuidToString(task.ID)) {
			continue
		}
		run := wokenRun{AgentID: uuidToString(task.AgentID)}
		if task.IsLeaderTask {
			run.LeadsSquad = uuidToString(task.SquadID)
		}
		runs = append(runs, run)
	}
	return runs
}

func requireQueuedRuns(t *testing.T, issueID string, want []wokenRun, except ...string) {
	t.Helper()
	byID := func(a, b wokenRun) int { return strings.Compare(a.AgentID+a.LeadsSquad, b.AgentID+b.LeadsSquad) }
	got := queuedRuns(t, issueID, except...)
	slices.SortFunc(got, byID)
	want = slices.SortedFunc(slices.Values(want), byID)
	if !slices.Equal(got, want) {
		t.Fatalf("queued runs = %+v, want %+v", got, want)
	}
}

const unknownAgentID = "00000000-0000-4000-8000-000000000001"

// TestMemberCommentRouting: the composer's preview, the created comment and an
// edit of it must all agree on the agents a member's comment starts.
func TestMemberCommentRouting(t *testing.T) {
	ids := map[string]string{
		"assignee": createHandlerTestAgent(t, "Routing assignee", nil),
		"leader":   createHandlerTestAgent(t, "Routing leader", nil),
		"A":        createHandlerTestAgent(t, "Routing A", nil),
		"B":        createHandlerTestAgent(t, "Routing B", nil),
		"unknown":  unknownAgentID,
		"dash":     "-",
		"hex":      "dead-beef",
	}
	// The author owns the workspace but not this agent, so may not start it.
	var otherOwner string
	ids["private"], otherOwner, _ = privateAgentTestFixture(t)
	archived := testutil.Cols{"archived_at": time.Now(), "owner_id": testUserID}
	ids["archived"] = dbfx.Agent(t, "Routing archived", testRuntimeID, archived)
	archived["owner_id"] = otherOwner
	ids["privateArchived"] = dbfx.Agent(t, "Routing private archived", testRuntimeID, archived)
	ids["squad"] = dbfx.Squad(t, "Routing squad", ids["leader"])
	ids["privateSquad"] = dbfx.Squad(t, "Routing private squad", ids["private"])
	var links []string
	for name, id := range ids {
		kind := "agent"
		if name == "squad" || name == "privateSquad" {
			kind = "squad"
		}
		links = append(links, "@"+name+";", "[@"+name+"](mention://"+kind+"/"+id+")")
	}
	links = append(links,
		"@badSquad;", "[@x](mention://squad/-)",
		"@member;", "[@Human](mention://member/"+testUserID+")",
		"@all;", "[@all](mention://all/all)",
		"@issue;", "[MUL-1](mention://issue/"+testUserID+")")
	expand := strings.NewReplacer(links...).Replace

	const (
		mentioned    = commentTriggerSourceMentionAgent
		squadMention = commentTriggerSourceMentionSquadLeader
		assigned     = commentTriggerSourceIssueAssignee
		replied      = commentTriggerSourceThreadParent
		conversation = commentTriggerSourceConversation
	)
	type comment struct{ author, content string }
	type routes map[string]commentAgentTriggerSource
	type refusals map[string]DispatchReasonCode
	for _, tc := range []struct {
		name     string
		assignee string // "", "assignee", "squad" or "privateSquad"
		thread   []comment
		content  string
		want     routes
		blocked  refusals
	}{
		// A new thread goes to the assignee unless it names someone.
		{name: "plain", assignee: "assignee", content: "any update?", want: routes{"assignee": assigned}},
		{name: "plain on squad issue", assignee: "squad", content: "any update?", want: routes{"leader": assigned}},
		{name: "plain on unassigned issue", content: "any update?"},
		{name: "issue link is not a mention", assignee: "squad", content: "blocked by @issue;", want: routes{"leader": assigned}},
		{name: "agent", assignee: "assignee", content: "@A; take this", want: routes{"A": mentioned}},
		{name: "two agents", assignee: "squad", content: "@A; @B; take this", want: routes{"A": mentioned, "B": mentioned}},
		{name: "squad", content: "@squad; take this", want: routes{"leader": squadMention}},
		{name: "leader of the assigned squad", assignee: "squad", content: "@leader; your call", want: routes{"leader": mentioned}},
		{name: "person", assignee: "assignee", content: "@member; can you answer?"},
		{name: "person on squad issue", assignee: "squad", content: "@member; can you answer?"},
		{name: "note", assignee: "assignee", content: "/note @A; for later"},

		// @all only silences the routes nobody named (MUL-5411).
		{name: "all", assignee: "assignee", content: "FYI @all;"},
		{name: "all on squad issue", assignee: "squad", content: "FYI @all;"},
		{name: "all and person", assignee: "assignee", content: "@all; @member; heads up"},
		{name: "all and agent", assignee: "assignee", content: "@all; heads up, @A; take this", want: routes{"A": mentioned}},
		{name: "all and squad", content: "@all; FYI @squad; take this", want: routes{"leader": squadMention}},

		// A reply stays with the thread's agent and never reaches the assignee.
		{name: "reply between people", assignee: "assignee", thread: []comment{{"member", "human-only"}}, content: "agreed"},
		{name: "reply between people on squad issue", assignee: "squad", thread: []comment{{"member", "human-only"}}, content: "agreed"},
		{name: "reply under a request", assignee: "assignee", thread: []comment{{"member", "@A; look"}}, content: "any update?", want: routes{"A": conversation}},
		{name: "reply under a request on squad issue", assignee: "squad", thread: []comment{{"member", "@A; look"}}, content: "any update?", want: routes{"A": conversation}},
		{name: "reply under a request to two agents", assignee: "assignee", thread: []comment{{"member", "@A; @B; look"}}, content: "any update?", want: routes{"A": conversation}},
		{name: "reply under a request to a squad", thread: []comment{{"member", "@squad; look"}}, content: "any update?", want: routes{"leader": conversation}},
		{name: "reply deeper in the thread", assignee: "assignee", thread: []comment{{"member", "@A; look"}, {"member", "please"}}, content: "any update?", want: routes{"A": conversation}},
		{name: "reply to an agent", assignee: "assignee", thread: []comment{{"A", "on it"}}, content: "any update?", want: routes{"A": replied}},
		{name: "reply to an agent on squad issue", assignee: "squad", thread: []comment{{"A", "on it"}}, content: "any update?", want: routes{"A": replied}},
		{name: "reply to the assignee", assignee: "assignee", thread: []comment{{"assignee", "on it"}}, content: "any update?", want: routes{"assignee": replied}},
		{name: "reply naming another agent", assignee: "assignee", thread: []comment{{"A", "on it"}}, content: "@B; take over", want: routes{"B": mentioned}},

		// A refusal never falls back to the assignee. An agent the author may not
		// start looks the same as one that does not exist (MUL-4525).
		{name: "private and unknown agent", assignee: "squad", content: "@private; @privateArchived; @unknown; ping",
			blocked: refusals{"private": ReasonInvocationNotAllowed, "privateArchived": ReasonInvocationNotAllowed, "unknown": ReasonInvocationNotAllowed}},
		{name: "archived agent", assignee: "assignee", content: "@archived; ping", blocked: refusals{"archived": ReasonTargetUnavailable}},
		{name: "plain on private squad issue", assignee: "privateSquad", content: "any update?"},
		{name: "reply under a request to a private agent", assignee: "assignee", thread: []comment{{"member", "@private; look"}}, content: "any update?"},
		{name: "allowed agent and private squad", content: "@A; @privateSquad; look",
			want: routes{"A": mentioned}, blocked: refusals{"privateSquad": ReasonInvocationNotAllowed}},
		// `-` passes the mention syntax but is not a UUID; it used to panic.
		{name: "malformed ids", assignee: "assignee", content: "@dash; @hex; @badSquad; look",
			blocked: refusals{"dash": ReasonTargetUnavailable, "hex": ReasonTargetUnavailable, "badSquad": ReasonTargetUnavailable}},
		{name: "all and malformed id", assignee: "assignee", content: "@all; @dash; look", blocked: refusals{"dash": ReasonTargetUnavailable}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assigneeType := map[string]string{"assignee": "agent", "squad": "squad", "privateSquad": "squad"}[tc.assignee]
			issueID := createCommentTriggerPreviewIssue(t, "routing "+tc.name, assigneeType, ids[tc.assignee])

			// Another thread that belongs to B, and a queued assignment run. Neither
			// may take the comment.
			other := dbfx.Comment(t, issueID, expand("@B; unrelated"))
			dbfx.Task(t, ids["B"], testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "completed", "trigger_comment_id": other})
			var assignment []string
			if tc.assignee != "" {
				cols := testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID}
				agentID := ids[map[string]string{"assignee": "assignee", "squad": "leader", "privateSquad": "private"}[tc.assignee]]
				if assigneeType == "squad" {
					cols["is_leader_task"], cols["squad_id"] = true, ids[tc.assignee]
				}
				assignment = append(assignment, dbfx.Task(t, agentID, cols))
			}

			body := map[string]any{"content": expand(tc.content)}
			for _, c := range tc.thread {
				cols := testutil.Cols{}
				if c.author != "member" {
					cols["author_type"], cols["author_id"] = "agent", ids[c.author]
				}
				if parent, ok := body["parent_id"]; ok {
					cols["parent_id"] = parent
				}
				body["parent_id"] = dbfx.Comment(t, issueID, expand(c.content), cols)
			}

			wantSources, wantBlocked := routes{}, refusals{}
			var wantAgents []string
			var wantRuns []wokenRun
			named := 0
			for name, source := range tc.want {
				wantSources[ids[name]] = source
				wantAgents = append(wantAgents, ids[name])
				run := wokenRun{AgentID: ids[name]}
				if name == "leader" {
					run.LeadsSquad = ids["squad"]
				}
				wantRuns = append(wantRuns, run)
				if source == mentioned || source == squadMention {
					named++
				}
			}
			for name, reason := range tc.blocked {
				id := ids[name]
				if name == "badSquad" {
					// Shares its id with "dash" but is a squad.
					wantBlocked["squad:-"] = reason
					continue
				}
				kind := "agent"
				if name == "privateSquad" {
					kind = "squad"
				}
				wantBlocked[kind+":"+id] = reason
			}
			check := func(step string, preview CommentTriggerPreviewResponse) {
				t.Helper()
				sources, blocked := routes{}, refusals{}
				for _, agent := range preview.Agents {
					sources[agent.ID] = commentAgentTriggerSource(agent.Source)
				}
				for _, o := range preview.Blocked {
					if o.Status != DispatchBlocked {
						t.Errorf("%s: refused target has status %q", step, o.Status)
					}
					blocked[o.TargetType+":"+o.TargetID] = o.ReasonCode
				}
				if len(preview.Agents) != len(wantSources) || !maps.Equal(sources, wantSources) || !maps.Equal(blocked, wantBlocked) {
					t.Fatalf("%s = %+v, want agents %v and blocked %v", step, preview, wantSources, wantBlocked)
				}
			}
			check("preview", previewCommentTriggersForTest(t, issueID, body))

			if len(wantAgents) > 0 {
				suppressed := maps.Clone(body)
				suppressed["suppress_agent_ids"] = wantAgents
				postMemberComment(t, issueID, suppressed)
				requireQueuedRuns(t, issueID, nil, assignment...)
			}

			created := postMemberComment(t, issueID, body)
			requireQueuedRuns(t, issueID, wantRuns, assignment...)
			queued := 0
			outcomes := refusals{}
			for _, o := range created.TriggerOutcomes {
				if o.Status == DispatchQueued {
					queued++
				} else {
					outcomes[o.TargetType+":"+o.TargetID] = o.ReasonCode
				}
			}
			if queued != named || !maps.Equal(outcomes, wantBlocked) {
				t.Fatalf("outcomes = %+v, want %d queued and blocked %v", created.TriggerOutcomes, named, wantBlocked)
			}

			// The comment's own pending run must not hide the agent from an edit.
			edit := maps.Clone(body)
			edit["content"], edit["editing_comment_id"] = body["content"].(string)+" again", created.ID
			check("edit preview", previewCommentTriggersForTest(t, issueID, edit))
		})
	}
}

// TestSuppressedAgentsAreSkipped: an unticked agent stays out, the others
// still run, and an id the comment does not reach changes nothing.
func TestSuppressedAgentsAreSkipped(t *testing.T) {
	a, b := createHandlerTestAgent(t, "Suppress A", nil), createHandlerTestAgent(t, "Suppress B", nil)
	for _, action := range []string{"create", "edit"} {
		t.Run(action, func(t *testing.T) {
			issueID := createCommentTriggerPreviewIssue(t, "suppress on "+action, "", "")
			body := map[string]any{
				"content":            agentMention("A", a) + " " + agentMention("B", b) + " look",
				"suppress_agent_ids": []string{b, unknownAgentID},
			}
			if action == "create" {
				postMemberComment(t, issueID, body)
			} else {
				updateCommentForTriggerPreviewTest(t, postCommentForTriggerPreviewTest(t, issueID, map[string]any{"content": "plain"}), body)
			}
			requireQueuedRuns(t, issueID, []wokenRun{{AgentID: a}})
		})
	}
}

// TestAgentCommentRouting covers an agent's comment on an issue assigned to a
// squad. The same text either is posted during the run or becomes the run's
// final output. A worker's result must return to the leader, and nobody may
// wake themselves. Final output wakes only an agent it names, unless every
// name was refused.
func TestAgentCommentRouting(t *testing.T) {
	fx := newSquadCommentTriggerFixture(t)
	target := createHandlerTestAgent(t, "Routing target", nil)
	expand := strings.NewReplacer(
		"@worker;", agentMention("Worker", fx.OtherID), "@leader;", agentMention("Leader", fx.LeaderID),
		"@target;", agentMention("Target", target), "@unknown;", agentMention("Ghost", unknownAgentID),
		"@squad;", handoffMention("squad", "Squad", fx.SquadID),
		"@member;", handoffMention("member", "Bob", testUserID), "@all;", "[@all](mention://all/all)",
	).Replace
	leader := wokenRun{AgentID: fx.LeaderID, LeadsSquad: fx.SquadID}
	runs := map[string][]wokenRun{
		"": nil, "leader": {leader}, "target": {{AgentID: target}}, "leader+target": {leader, {AgentID: target}},
	}
	for _, tc := range []struct {
		author, role  string
		content       string
		posted, final string
	}{
		{"worker", "worker", "done, the PR is up", "leader", ""},
		{"worker", "worker", "@member; please review", "leader", ""},
		{"worker", "worker", "@all; the PR is up", "leader", ""},
		{"worker", "worker", "@member; @all; the PR is up", "leader", ""},
		{"worker", "worker", "@target; take over", "target", "target"},
		{"worker", "worker", "@leader; @target; review this", "leader+target", "leader+target"},
		{"worker", "worker", "@squad; what is next?", "leader", "leader"},
		{"worker", "worker", "@unknown; please check", "leader", "leader"},
		// Naming only yourself is no hand-off, so nothing failed to arrive.
		{"worker", "worker", "summary by @worker;", "", ""},
		{"worker", "worker", "@worker; @unknown; please check", "leader", "leader"},
		// The leader agent's own run decides whose voice it is. Its earlier run
		// had the other role.
		{"leader", "worker", "done with my slice", "leader", ""},
		{"leader", "worker", "@squad; what is next?", "leader", "leader"},
		{"leader", "leader", "coordinating", "", ""},
		{"leader", "leader", "@member; @all; coordinating", "", ""},
		{"leader", "leader", "@target; take this", "target", "target"},
		{"leader", "leader", "@squad; revisit", "", ""},
		{"leader", "leader", "@leader; revisit", "", ""},
		// A run that names no squad is not a worker result (MUL-4024).
		{"leader", "generic", "checked, nothing to do", "", ""},
	} {
		for _, mode := range []string{"posted", "final"} {
			t.Run(tc.author+" as "+tc.role+" "+mode+" "+tc.content, func(t *testing.T) {
				issueID := createCommentTriggerPreviewIssue(t, "agent comment routing", "squad", fx.SquadID)
				run := func(agentID, role, status string) string {
					cols := testutil.Cols{
						"runtime_id": testRuntimeID, "issue_id": issueID, "status": status,
						"started_at":         testutil.Raw("now() - interval '1 minute'"),
						"originator_user_id": testUserID, "accountable_user_id": testUserID,
						"is_leader_task": role == "leader",
					}
					if role != "generic" {
						cols["squad_id"] = fx.SquadID
					}
					return dbfx.Task(t, agentID, cols)
				}
				if tc.role == "leader" {
					run(fx.LeaderID, "worker", "completed")
				} else {
					run(fx.LeaderID, "leader", "completed")
				}
				authorID := fx.OtherID
				if tc.author == "leader" {
					authorID = fx.LeaderID
				}
				taskID := run(authorID, tc.role, "running")
				want := tc.posted
				if mode == "posted" {
					postAgentComment(t, issueID, authorID, taskID, map[string]any{"content": expand(tc.content)})
				} else {
					want = tc.final
					completeSynthesizedRun(t, taskID, issueID, authorID, expand(tc.content))
				}
				requireQueuedRuns(t, issueID, runs[want])
			})
		}
	}
}

// guestSquadFixture is a worker that runs because the leader of a squad that
// does not own the issue delegated to it in delegationID.
type guestSquadFixture struct {
	issueID, assignedSquadID, assignedLeaderID string
	guestSquadID, guestLeaderID                string
	workerID, delegationID, workerTaskID       string
}

func newGuestSquadFixture(t *testing.T, assignee string) guestSquadFixture {
	t.Helper()
	fx := guestSquadFixture{
		assignedLeaderID: dbfx.Agent(t, "Assigned leader", testRuntimeID),
		guestLeaderID:    dbfx.Agent(t, "Guest leader", testRuntimeID),
		workerID:         dbfx.Agent(t, "Guest worker", testRuntimeID),
	}
	fx.assignedSquadID = dbfx.Squad(t, "Assigned squad", fx.assignedLeaderID)
	fx.guestSquadID = dbfx.Squad(t, "Guest squad", fx.guestLeaderID)
	assigneeID := testUserID
	if assignee == "squad" {
		assigneeID = fx.assignedSquadID
	}
	fx.issueID = createCommentTriggerPreviewIssue(t, "guest squad", assignee, assigneeID)
	leaderTaskID := fx.task(t, fx.guestLeaderID, testutil.Cols{"status": "completed", "is_leader_task": true})
	fx.delegationID = dbfx.Comment(t, fx.issueID, "please take this", testutil.Cols{
		"author_type": "agent", "author_id": fx.guestLeaderID, "source_task_id": leaderTaskID,
	})
	fx.workerTaskID = fx.task(t, fx.workerID, testutil.Cols{"trigger_comment_id": fx.delegationID, "delegated_from_task_id": leaderTaskID})
	return fx
}

func (fx guestSquadFixture) task(t *testing.T, agentID string, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": fx.issueID, "squad_id": fx.guestSquadID, "status": "running",
		"started_at":         testutil.Raw("now() - interval '1 minute'"),
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	}
	maps.Copy(cols, over)
	return dbfx.Task(t, agentID, cols)
}

// TestGuestSquadWorkerRouting: a guest worker's result returns to the leader
// that delegated the work, not to the leader of the squad that owns the issue.
// When that leader can no longer take it, nobody runs (GH #8301).
func TestGuestSquadWorkerRouting(t *testing.T) {
	memberMention := handoffMention("member", "Bob", testUserID)
	unknown := agentMention("Ghost", unknownAgentID)
	for _, tc := range []struct {
		name, assignee, content string
		final                   bool
		change                  func(t *testing.T, fx guestSquadFixture)
		want                    string
	}{
		{name: "plain", assignee: "squad", content: "done", want: "guest"},
		{name: "plain, issue of a person", assignee: "member", content: "done", want: "guest"},
		{name: "names a person", assignee: "member", content: memberMention + " please review", want: "guest"},
		{name: "names all", assignee: "squad", content: memberMention + " [@all](mention://all/all) done", want: "guest"},
		{name: "refused mention", assignee: "squad", content: unknown, want: "guest"},
		{name: "final output with a refused mention", assignee: "member", content: unknown, final: true, want: "guest"},
		{name: "guest leader replaced", assignee: "squad", content: "done", change: func(t *testing.T, fx guestSquadFixture) {
			dbfx.Exec(t, `UPDATE squad SET leader_id = $2 WHERE id = $1`, fx.guestSquadID, fx.workerID)
		}},
		{name: "guest leader out of reach", assignee: "squad", content: "done", change: func(t *testing.T, fx guestSquadFixture) {
			outsider := dbfx.User(t, "Guest outsider", fx.issueID+"@multica.test")
			dbfx.Exec(t, `UPDATE agent SET owner_id = $2 WHERE id = $1`, fx.guestLeaderID, outsider)
		}},
		{name: "delegation deleted", assignee: "squad", content: "done", want: "assigned", change: func(t *testing.T, fx guestSquadFixture) {
			dbfx.Comment(t, fx.issueID, "keeps the thread", testutil.Cols{"parent_id": fx.delegationID})
			dbfx.Exec(t, `UPDATE comment SET content = '', deleted_at = now(), revision = revision + 1 WHERE id = $1`, fx.delegationID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newGuestSquadFixture(t, tc.assignee)
			if tc.change != nil {
				tc.change(t, fx)
			}
			if tc.final {
				completeSynthesizedRun(t, fx.workerTaskID, fx.issueID, fx.workerID, tc.content)
			} else {
				postAgentComment(t, fx.issueID, fx.workerID, fx.workerTaskID, map[string]any{"content": tc.content, "parent_id": fx.delegationID})
			}
			requireQueuedRuns(t, fx.issueID, map[string][]wokenRun{
				"guest":    {{fx.guestLeaderID, fx.guestSquadID}},
				"assigned": {{fx.assignedLeaderID, fx.assignedSquadID}},
			}[tc.want])
		})
	}
	// The guest leader's own summary must not wake the squad that owns the issue.
	for _, content := range []string{"squad", "agent"} {
		t.Run("guest leader names its own "+content, func(t *testing.T) {
			fx := newGuestSquadFixture(t, "squad")
			taskID := fx.task(t, fx.guestLeaderID, testutil.Cols{"is_leader_task": true})
			id := map[string]string{"squad": fx.guestSquadID, "agent": fx.guestLeaderID}[content]
			completeSynthesizedRun(t, taskID, fx.issueID, fx.guestLeaderID, "summary by "+handoffMention(content, "Guest", id))
			requireQueuedRuns(t, fx.issueID, nil)
		})
	}
	// Completion replays such a reply only when a run had accepted it.
	trigger := commentAgentTrigger{Source: commentTriggerSourceThreadParent, NonLeaderAgentReply: true}
	for _, planned := range []bool{false, true} {
		if got := len(keepReplayableAgentTriggers([]commentAgentTrigger{trigger}, planned)) == 1; got != planned {
			t.Errorf("replay of a guest worker reply with planned=%v: %v", planned, got)
		}
	}
}

// TestPrivateSquadDelegationKeepsOriginator: agents only their owner may start
// can still hand work to each other, because each run inherits the person who
// started the chain through the comment's source task (MUL-4015).
func TestPrivateSquadDelegationKeepsOriginator(t *testing.T) {
	leaderID, workerID := dbfx.Agent(t, "Private leader", testRuntimeID), dbfx.Agent(t, "Private worker", testRuntimeID)
	squadID := dbfx.Squad(t, "Private squad", leaderID)
	issueID := createCommentTriggerPreviewIssue(t, "private delegation", "squad", squadID)
	leaderTaskID := dbfx.Task(t, leaderID, testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": issueID, "status": "running", "is_leader_task": true, "squad_id": squadID,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	delegation := postAgentComment(t, issueID, leaderID, leaderTaskID, map[string]any{"content": agentMention("Worker", workerID) + " please handle"})
	var workerTaskID, originator string
	dbfx.QueryRow(t, `UPDATE agent_task_queue SET status = 'running' WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		RETURNING id, COALESCE(originator_user_id::text, '')`, issueID, workerID).Scan(&workerTaskID, &originator)
	if originator != testUserID {
		t.Fatalf("worker run's originator = %q, want %s", originator, testUserID)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, leaderTaskID)
	postAgentComment(t, issueID, workerID, workerTaskID, map[string]any{"content": "done", "parent_id": delegation.ID})
	requireQueuedRuns(t, issueID, []wokenRun{{leaderID, squadID}})
}

// TestReplyToAgentCommentContinuesAuthoringRole: a reply to a leader's comment
// continues as the leader, which keeps its briefing and session (MUL-7006).
func TestReplyToAgentCommentContinuesAuthoringRole(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		leader, stamped, gone bool // role of the authoring run, whether the comment records it, squad archived since
		wantLeader            bool
	}{
		{name: "leader", leader: true, stamped: true, wantLeader: true},
		{name: "worker", stamped: true},
		{name: "authoring run not recorded", leader: true},
		{name: "squad archived", leader: true, stamped: true, gone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentID := dbfx.Agent(t, "Reply role leader", testRuntimeID)
			squadID := dbfx.Squad(t, "Reply role squad", agentID)
			issueID := createCommentTriggerPreviewIssue(t, "reply continues role", "squad", squadID)
			taskID := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": testRuntimeID, "issue_id": issueID, "status": "completed", "is_leader_task": tc.leader, "squad_id": squadID,
			})
			parent := testutil.Cols{"author_type": "agent", "author_id": agentID}
			if tc.stamped {
				parent["source_task_id"] = taskID
			}
			parentID := dbfx.Comment(t, issueID, "prior turn", parent)
			if tc.gone {
				// What DeleteSquad leaves behind.
				dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, squadID)
				dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issueID, agentID)
			}
			postMemberComment(t, issueID, map[string]any{"content": "any update?", "parent_id": parentID})
			want := wokenRun{AgentID: agentID}
			if tc.wantLeader {
				want.LeadsSquad = squadID
			}
			requireQueuedRuns(t, issueID, []wokenRun{want})
		})
	}
}

func TestIsNoteComment(t *testing.T) {
	for content, want := range map[string]bool{
		"/note check the API expiry": true,
		"/note":                      true,
		"/NOTE shout":                true,
		"   /note leading space":     true,
		"/note\nmultiline body":      true,
		"/notes are plural":          false,
		"/ note has a space":         false,
		"fyi /note":                  false,
		"":                           false,
	} {
		if got := isNoteComment(content); got != want {
			t.Errorf("isNoteComment(%q) = %v, want %v", content, got, want)
		}
	}
}
