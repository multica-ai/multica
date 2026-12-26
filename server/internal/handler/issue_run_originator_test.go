package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// GH #13671 — an agent's issue write must start the next run as the human its
// own live run acts for, not as whoever filed the issue. These tests keep the
// issue creator (alice) and the run's originator (bob) different people: when
// they are the same, both answers coincide and the bug cannot show.

type issueRunOriginatorFixture struct {
	alice, bob   string
	planner      string // bob's private agent, whose run makes the issue write
	privateAgent string // bob's private agent
	squad        string // squad led by privateAgent
	project      string // its in_progress step hands off to squad
}

func newIssueRunOriginatorFixture(t *testing.T) issueRunOriginatorFixture {
	t.Helper()
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	seedTestCatalog(t)
	// bob configures the handoff step, which needs invoke rights on the squad.
	bob := testUserID
	_, _, alice := privateAgentTestFixture(t)
	f := issueRunOriginatorFixture{alice: alice, bob: bob}
	f.planner = seedAllowListedAgent(t, "GH-13671 planner", bob, "private")
	f.privateAgent = seedAllowListedAgent(t, "GH-13671 private agent", bob, "private")
	f.squad = dbfx.Squad(t, "GH-13671 squad", f.privateAgent)
	f.project = createWorkflowTestProject(t, "GH-13671 project")
	wf := createTestWorkflow(t, "GH-13671 flow "+workflowTestSuffix(), "in_progress")
	setProjectWorkflow(t, f.project, map[string]any{"workflow_id": wf.ID}).Want(http.StatusOK)
	setWorkflowHandoff(t, wf.ID, "in_progress", map[string]any{
		"handler": map[string]any{"type": "squad", "id": f.squad},
	}).Want(http.StatusOK)
	return f
}

// issue is created by alice and assigned to bob the person.
func (f issueRunOriginatorFixture) issue(t *testing.T, cols testutil.Cols) string {
	t.Helper()
	base := testutil.Cols{
		"creator_type":  "member",
		"creator_id":    f.alice,
		"assignee_type": "member",
		"assignee_id":   f.bob,
		"status":        "todo",
		"number":        nextWorkspaceIssueNumber(t),
	}
	for k, v := range cols {
		base[k] = v
	}
	issueID := dbfx.Issue(t, "GH-13671 issue", base)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
	return issueID
}

// plannerRun is the planner's run on the issue; originator nil means no human
// authorized it.
func (f issueRunOriginatorFixture) plannerRun(t *testing.T, issueID, status string, originator any) string {
	t.Helper()
	accountable := originator
	if accountable == nil {
		accountable = f.bob
	}
	return dbfx.Task(t, f.planner, testutil.Cols{
		"runtime_id":          handlerTestRuntimeID(t),
		"issue_id":            issueID,
		"status":              status,
		"originator_user_id":  originator,
		"accountable_user_id": accountable,
		"originator_source":   "direct_human",
	})
}

func (f issueRunOriginatorFixture) plannerWrites(t *testing.T, taskID, issueID string, body map[string]any) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.UpdateIssue, testutil.WithURLParams(
		asRun(newRequest(http.MethodPut, "/api/issues/"+issueID, body), f.planner, taskID), "id", issueID))
}

type storedRunAttribution struct {
	Originator, Accountable, Source, DelegatedFrom string
}

func startedRuns(t *testing.T, issueID, agentID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, agentID)
}

func assertOneRunAs(t *testing.T, issueID, agentID string, want storedRunAttribution) {
	t.Helper()
	if n := startedRuns(t, issueID, agentID); n != 1 {
		t.Fatalf("runs started = %d, want 1", n)
	}
	var got storedRunAttribution
	dbfx.QueryRow(t, `
		SELECT COALESCE(originator_user_id::text, ''), COALESCE(accountable_user_id::text, ''),
		       COALESCE(originator_source, ''), COALESCE(delegated_from_task_id::text, '')
		FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issueID, agentID).
		Scan(&got.Originator, &got.Accountable, &got.Source, &got.DelegatedFrom)
	if got != want {
		t.Fatalf("started run attribution = %+v, want %+v", got, want)
	}
}

func TestAgentIssueWrite_StartsRunAsLiveOriginator(t *testing.T) {
	f := newIssueRunOriginatorFixture(t)

	for _, tc := range []struct {
		name  string
		issue testutil.Cols
		write map[string]any
	}{
		{"workflow handoff to squad", testutil.Cols{"project_id": f.project}, map[string]any{"status": "in_progress"}},
		{"assign to squad", nil, map[string]any{"assignee_type": "squad", "assignee_id": f.squad}},
		{"assign to agent", nil, map[string]any{"assignee_type": "agent", "assignee_id": f.privateAgent}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := f.issue(t, tc.issue)
			run := f.plannerRun(t, issueID, "running", f.bob)
			var resp struct {
				RunOutcome *IssueRunOutcome `json:"run_outcome"`
			}
			f.plannerWrites(t, run, issueID, tc.write).Want(http.StatusOK).JSON(&resp)
			if resp.RunOutcome == nil || resp.RunOutcome.Status != DispatchQueued {
				t.Errorf("run_outcome = %+v, want queued", resp.RunOutcome)
			}
			assertOneRunAs(t, issueID, f.privateAgent, storedRunAttribution{
				Originator: f.bob, Accountable: f.bob, Source: "delegation", DelegatedFrom: run,
			})
		})
	}
}

// The issue creator never gains bob's agents: not by moving the issue herself,
// before or after bob's run, and not through a run bob did not authorize.
func TestAgentIssueWrite_CreatorCannotReachPrivateLeader(t *testing.T) {
	f := newIssueRunOriginatorFixture(t)

	t.Run("creator moves the issue herself", func(t *testing.T) {
		issueID := f.issue(t, testutil.Cols{"project_id": f.project})
		f.plannerRun(t, issueID, "completed", f.bob)
		testutil.Call(t, testHandler.UpdateIssue, testutil.WithURLParams(
			testutil.WithHeaders(newRequest(http.MethodPut, "/api/issues/"+issueID, map[string]any{"status": "in_progress"}),
				"X-User-ID", f.alice), "id", issueID))
		if n := startedRuns(t, issueID, f.privateAgent); n != 0 {
			t.Fatalf("alice started bob's private leader (%d runs)", n)
		}
	})

	for _, tc := range []struct {
		name, status string
		originator   any
	}{
		{"run started by the creator", "running", f.alice},
		{"run with no authorizing human", "running", nil},
		{"finished run", "completed", f.bob},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := f.issue(t, testutil.Cols{"project_id": f.project})
			run := f.plannerRun(t, issueID, tc.status, tc.originator)
			f.plannerWrites(t, run, issueID, map[string]any{"status": "in_progress"})
			if n := startedRuns(t, issueID, f.privateAgent); n != 0 {
				t.Fatalf("private leader started without bob's authorization (%d runs)", n)
			}
		})
	}
}

// A target everyone may invoke still must not receive the issue creator's
// authority from a run that does not act for her.
func TestAgentIssueWrite_DoesNotLendCreatorAuthority(t *testing.T) {
	f := newIssueRunOriginatorFixture(t)
	open := seedAllowListedAgent(t, "GH-13671 open agent", f.bob, "public_to")
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{
		"agent_id": open, "target_type": "workspace", "target_id": testWorkspaceID,
	}, "agent_id = $1", open)
	openSquad := dbfx.Squad(t, "GH-13671 open squad", open)

	for _, target := range []struct{ kind, id string }{{"agent", open}, {"squad", openSquad}} {
		t.Run(target.kind, func(t *testing.T) {
			issueID := f.issue(t, nil)
			run := f.plannerRun(t, issueID, "running", nil)
			f.plannerWrites(t, run, issueID, map[string]any{"assignee_type": target.kind, "assignee_id": target.id}).Want(http.StatusOK)
			assertOneRunAs(t, issueID, open, storedRunAttribution{
				Accountable: f.bob, Source: "delegation", DelegatedFrom: run,
			})
		})
	}
}

// When the live run and the issue name the same human, the issue's own
// provenance stays on the run.
func TestAgentIssueWrite_SameHumanKeepsIssueProvenance(t *testing.T) {
	f := newIssueRunOriginatorFixture(t)
	issueID := f.issue(t, testutil.Cols{"creator_id": f.bob, "project_id": f.project})
	run := f.plannerRun(t, issueID, "running", f.bob)
	f.plannerWrites(t, run, issueID, map[string]any{"status": "in_progress"}).Want(http.StatusOK)
	assertOneRunAs(t, issueID, f.privateAgent, storedRunAttribution{
		Originator: f.bob, Accountable: f.bob, Source: "direct_human",
	})
}

// Two chains without an authorizing human are not the same chain: the started
// run is accountable to whoever answers for the run that wrote the issue, not to
// whoever published the autopilot that created it.
func TestAgentIssueWrite_NoHumanKeepsActingRunAccountable(t *testing.T) {
	f := newIssueRunOriginatorFixture(t)
	open := seedAllowListedAgent(t, "GH-13671 open agent", f.bob, "public_to")
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{
		"agent_id": open, "target_type": "workspace", "target_id": testWorkspaceID,
	}, "agent_id = $1", open)
	autopilotID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "GH-13671 autopilot", "assignee_id": f.planner,
		"created_by_type": "member", "created_by_id": f.alice,
	})
	dbfx.Insert(t, "autopilot_rule_version", testutil.Cols{
		"workspace_id": testWorkspaceID, "autopilot_id": autopilotID,
		"published_by_type": "member", "published_by_id": f.alice,
	})
	issueID := f.issue(t, testutil.Cols{
		"creator_type": "agent", "creator_id": f.planner,
		"origin_type": "autopilot", "origin_id": autopilotID,
	})
	run := f.plannerRun(t, issueID, "running", nil)
	f.plannerWrites(t, run, issueID, map[string]any{"assignee_type": "agent", "assignee_id": open}).Want(http.StatusOK)
	assertOneRunAs(t, issueID, open, storedRunAttribution{
		Accountable: f.bob, Source: "delegation", DelegatedFrom: run,
	})
}

// A write is judged once. The acting run ending between the decision and the
// enqueue must not start the target without the human who was checked, nor
// report a started run as refused.
func TestAgentIssueWrite_RunEndingMidWriteKeepsOneDecision(t *testing.T) {
	f := newIssueRunOriginatorFixture(t)
	endOnUpdate := func(t *testing.T, issueID, run string) {
		testHandler.Bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
			payload, _ := e.Payload.(map[string]any)
			if resp, ok := payload["issue"].(IssueResponse); ok && resp.ID == issueID {
				dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, run)
			}
		})
	}
	for _, target := range []struct{ kind, id string }{{"agent", f.privateAgent}, {"squad", f.squad}} {
		updates := map[string]any{"assignee_type": target.kind, "assignee_id": target.id}
		check := func(t *testing.T, issueID, run string, outcome *IssueRunOutcome) {
			t.Helper()
			if outcome == nil || outcome.Status != DispatchQueued {
				t.Errorf("run_outcome = %+v, want queued", outcome)
			}
			assertOneRunAs(t, issueID, f.privateAgent, storedRunAttribution{
				Originator: f.bob, Accountable: f.bob, Source: "delegation", DelegatedFrom: run,
			})
		}
		t.Run("single "+target.kind, func(t *testing.T) {
			issueID := f.issue(t, nil)
			run := f.plannerRun(t, issueID, "running", f.bob)
			endOnUpdate(t, issueID, run)
			var resp struct {
				RunOutcome *IssueRunOutcome `json:"run_outcome"`
			}
			f.plannerWrites(t, run, issueID, updates).Want(http.StatusOK).JSON(&resp)
			check(t, issueID, run, resp.RunOutcome)
		})
		t.Run("batch "+target.kind, func(t *testing.T) {
			issueID := f.issue(t, nil)
			run := f.plannerRun(t, issueID, "running", f.bob)
			endOnUpdate(t, issueID, run)
			var resp struct {
				Results []struct {
					RunOutcome *IssueRunOutcome `json:"run_outcome"`
				} `json:"results"`
			}
			testutil.Call(t, testHandler.BatchUpdateIssues, asRun(
				newRequest(http.MethodPatch, "/api/issues/batch?workspace_id="+testWorkspaceID, map[string]any{
					"issue_ids": []string{issueID}, "updates": updates,
				}), f.planner, run)).Want(http.StatusOK).JSON(&resp)
			if len(resp.Results) != 1 {
				t.Fatalf("batch results = %+v, want one", resp.Results)
			}
			check(t, issueID, run, resp.Results[0].RunOutcome)
		})
	}
}
