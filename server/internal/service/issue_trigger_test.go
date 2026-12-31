package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// An issue write that could have started a run but did not names why, so the
// write paths can log it (#10845). Writes that never start a run, such as a
// title edit, carry no reason and therefore log nothing.
func TestWillEnqueueRunNamesWhyAWriteStartsNoRun(t *testing.T) {
	ctx := context.Background()
	pool := newResolveOriginatorPool(t)
	q := db.New(pool)
	bootstrap := testutil.New(pool, "", "")
	suffix := time.Now().UnixNano()
	userID := bootstrap.User(t, "trigger-owner", fmt.Sprintf("trigger-owner-%d@example.com", suffix))
	workspaceID := bootstrap.Workspace(t, "issue trigger reasons", fmt.Sprintf("issue-trigger-%d", suffix))
	f := testutil.New(pool, workspaceID, userID)
	f.Member(t, workspaceID, userID, "owner")
	if err := q.SeedIssueStatusEntries(ctx, util.MustParseUUID(workspaceID)); err != nil {
		t.Fatalf("seed statuses: %v", err)
	}
	runtimeID := f.Runtime(t, "online runtime")
	agentID := f.Agent(t, "ready agent", runtimeID)
	unboundAgentID := f.Agent(t, "unbound agent", "")
	archivedAgentID := f.Agent(t, "archived agent", runtimeID, testutil.Cols{"archived_at": testutil.Raw("now()")})
	squadID := f.Squad(t, "squad with unbound leader", f.Agent(t, "unbound leader", ""))
	readySquadID := f.Squad(t, "squad with ready leader", agentID)
	offlineAgentID := f.Agent(t, "offline agent", f.Runtime(t, "offline runtime", testutil.Cols{"status": "offline"}))
	offlineSquadID := f.Squad(t, "squad with offline leader", offlineAgentID)
	f.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": workspaceID, "key": "custom_done", "name": "Custom Done",
		"category": "done", "color": "#22c55e", "position": 99,
	})
	f.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": workspaceID, "key": "custom_closed", "name": "Custom Closed",
		"category": "closed", "color": "#64748b", "position": 100,
	})
	svc := &IssueService{Queries: q, TaskService: NewTaskService(q, pool, nil, events.New())}

	assigned := func(assigneeType, assigneeID, status string) testutil.Cols {
		return testutil.Cols{"assignee_type": assigneeType, "assignee_id": assigneeID, "status": status}
	}
	assign := func(issue db.Issue) IssueTriggerInput {
		return IssueTriggerInput{Issue: issue, PrevStatus: issue.Status, AssigneeChanged: true}
	}
	create := func(issue db.Issue) IssueTriggerInput {
		return IssueTriggerInput{Issue: issue, IsCreate: true}
	}
	promote := func(issue db.Issue) IssueTriggerInput {
		return IssueTriggerInput{Issue: issue, PrevStatus: "backlog", StatusChanged: true}
	}
	edit := func(issue db.Issue) IssueTriggerInput {
		return IssueTriggerInput{Issue: issue, PrevStatus: issue.Status}
	}
	yes := func(pgtype.UUID) bool { return true }

	for _, tc := range []struct {
		name        string
		issue       testutil.Cols
		input       func(db.Issue) IssueTriggerInput
		probe       IssueTriggerProbe
		pendingTask bool
		wantRun     bool
		want        dispatch.ReasonCode
	}{
		{name: "assignment starts a run", issue: assigned("agent", agentID, "todo"), input: assign, wantRun: true},
		{name: "edit that triggers nothing", issue: assigned("agent", agentID, "todo"), input: edit},
		{name: "unassigned issue", issue: testutil.Cols{"status": "todo"}, input: promote},
		{name: "promotion straight to done", issue: assigned("agent", agentID, "done"), input: promote},
		{name: "create agent in done", issue: assigned("agent", agentID, "done"), input: create},
		{name: "assign agent in done", issue: assigned("agent", agentID, "done"), input: assign},
		{name: "create agent in cancelled", issue: assigned("agent", agentID, "cancelled"), input: create},
		{name: "assign agent in cancelled", issue: assigned("agent", agentID, "cancelled"), input: assign},
		{name: "create agent in custom done", issue: assigned("agent", agentID, "custom_done"), input: create},
		{name: "assign agent in custom done", issue: assigned("agent", agentID, "custom_done"), input: assign},
		{name: "create agent in custom closed", issue: assigned("agent", agentID, "custom_closed"), input: create},
		{name: "assign agent in custom closed", issue: assigned("agent", agentID, "custom_closed"), input: assign},
		{name: "create squad in done", issue: assigned("squad", readySquadID, "done"), input: create},
		{name: "assign squad in done", issue: assigned("squad", readySquadID, "done"), input: assign},
		{name: "create squad in custom done", issue: assigned("squad", readySquadID, "custom_done"), input: create},
		{name: "assign squad in custom closed", issue: assigned("squad", readySquadID, "custom_closed"), input: assign},
		{name: "edit while in triage", issue: inTriage(assigned("agent", agentID, "todo")), input: edit},
		{name: "assignment while in triage", issue: inTriage(assigned("agent", agentID, "todo")), input: assign, want: dispatch.ReasonIssueInTriage},
		{name: "assignment into backlog", issue: assigned("agent", agentID, "backlog"), input: assign, want: dispatch.ReasonDeferred},
		{name: "member assignment while in triage", issue: inTriage(assigned("member", userID, "todo")), input: assign},
		{name: "member assignment into backlog", issue: assigned("member", userID, "backlog"), input: assign},
		{name: "member creation while in triage", issue: inTriage(assigned("member", userID, "todo")), input: create},
		{name: "member creation in backlog", issue: assigned("member", userID, "backlog"), input: create},
		{name: "member promotion while in triage", issue: inTriage(assigned("member", userID, "todo")), input: promote},
		{name: "member promotion out of backlog", issue: assigned("member", userID, "todo"), input: promote},
		{name: "squad assignment while in triage", issue: inTriage(assigned("squad", squadID, "todo")), input: assign, want: dispatch.ReasonIssueInTriage},
		{name: "squad assignment into backlog", issue: assigned("squad", squadID, "backlog"), input: assign, want: dispatch.ReasonDeferred},
		{name: "agent without a runtime", issue: assigned("agent", unboundAgentID, "todo"), input: assign, want: dispatch.ReasonAgentRuntimeRequired},
		{name: "archived agent", issue: assigned("agent", archivedAgentID, "todo"), input: assign, want: dispatch.ReasonTargetUnavailable},
		{name: "agent the caller cannot invoke", issue: assigned("agent", agentID, "todo"), input: assign,
			probe: IssueTriggerProbe{CanAccessAgent: func(db.Agent) bool { return false }}, want: dispatch.ReasonInvocationNotAllowed},
		{name: "promotion from the assignee's own run", issue: assigned("agent", agentID, "todo"), input: promote,
			probe: IssueTriggerProbe{IsSelfLoop: yes}, want: dispatch.ReasonAlreadyActive},
		{name: "agent assigning itself while already active", issue: assigned("agent", agentID, "todo"), input: assign,
			probe: IssueTriggerProbe{SuppressActiveSelfAssignment: yes}, want: dispatch.ReasonAlreadyActive},
		{name: "promotion with a run already pending", issue: assigned("agent", agentID, "todo"), input: promote,
			pendingTask: true, want: dispatch.ReasonCoalesced},
		{name: "squad whose leader has no runtime", issue: assigned("squad", squadID, "todo"), input: assign, want: dispatch.ReasonAgentRuntimeRequired},
		// A merely offline machine still queues, for a squad as for an agent.
		{name: "agent whose runtime is offline", issue: assigned("agent", offlineAgentID, "todo"), input: assign, wantRun: true},
		{name: "squad whose leader's runtime is offline", issue: assigned("squad", offlineSquadID, "todo"), input: assign, wantRun: true},
		{name: "promotion of a squad whose leader's runtime is offline", issue: assigned("squad", offlineSquadID, "todo"), input: promote, wantRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := f.Issue(t, tc.name, tc.issue)
			f.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
			if tc.pendingTask {
				f.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "queued"})
			}
			issue, err := q.GetIssue(ctx, util.MustParseUUID(issueID))
			if err != nil {
				t.Fatalf("load issue: %v", err)
			}

			trigger, willRun := svc.WillEnqueueRun(ctx, tc.input(issue), tc.probe)
			if willRun != tc.wantRun || trigger.DeclineReason != tc.want {
				t.Fatalf("WillEnqueueRun = run:%v reason:%q, want run:%v reason:%q", willRun, trigger.DeclineReason, tc.wantRun, tc.want)
			}
		})
	}
}

// TestWillEnqueueRunReusesUnstartedRunOnPromotion is the regression for #12644.
//
// A comment-initiated run can be parked in waiting_local_directory: it is
// claimed and queued behind a busy local directory, but has not started
// executing. Promoting the issue out of backlog already means "run the
// assignee", so it must reuse that parked run instead of queueing a second one
// that would start the moment the first finishes. A run that is already
// executing is different: the promotion is new work and still queues behind it.
func TestWillEnqueueRunReusesUnstartedRunOnPromotion(t *testing.T) {
	ctx := context.Background()
	pool := newResolveOriginatorPool(t)
	q := db.New(pool)
	bootstrap := testutil.New(pool, "", "")
	suffix := time.Now().UnixNano()
	userID := bootstrap.User(t, "promote-waiting-owner", fmt.Sprintf("promote-waiting-%d@example.com", suffix))
	workspaceID := bootstrap.Workspace(t, "promote waiting", fmt.Sprintf("promote-waiting-%d", suffix))
	f := testutil.New(pool, workspaceID, userID)
	f.Member(t, workspaceID, userID, "owner")
	if err := q.SeedIssueStatusEntries(ctx, util.MustParseUUID(workspaceID)); err != nil {
		t.Fatalf("seed statuses: %v", err)
	}
	runtimeID := f.Runtime(t, "online runtime")
	agentID := f.Agent(t, "ready agent", runtimeID)
	squadID := f.Squad(t, "squad with ready leader", agentID)
	svc := &IssueService{Queries: q, TaskService: NewTaskService(q, pool, nil, events.New())}

	for _, tc := range []struct {
		name         string
		assigneeType string
		assigneeID   string
		taskStatus   string
		wantRun      bool
		want         dispatch.ReasonCode
	}{
		{name: "agent/waiting_local_directory", assigneeType: "agent", assigneeID: agentID, taskStatus: "waiting_local_directory", wantRun: false, want: dispatch.ReasonCoalesced},
		{name: "agent/running", assigneeType: "agent", assigneeID: agentID, taskStatus: "running", wantRun: true},
		{name: "squad/waiting_local_directory", assigneeType: "squad", assigneeID: squadID, taskStatus: "waiting_local_directory", wantRun: false, want: dispatch.ReasonCoalesced},
		{name: "squad/running", assigneeType: "squad", assigneeID: squadID, taskStatus: "running", wantRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := f.Issue(t, "promoted while a run holds the issue", testutil.Cols{
				"assignee_type": tc.assigneeType, "assignee_id": tc.assigneeID, "status": "backlog",
			})
			f.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), issueID)
			f.Task(t, agentID, testutil.Cols{
				"issue_id": issueID, "runtime_id": runtimeID, "status": tc.taskStatus,
			})
			issue, err := q.GetIssue(ctx, util.MustParseUUID(issueID))
			if err != nil {
				t.Fatalf("load issue: %v", err)
			}
			promoted := issue
			promoted.Status = "todo"
			trigger, willRun := svc.WillEnqueueRun(ctx,
				IssueTriggerInput{Issue: promoted, PrevStatus: "backlog", StatusChanged: true},
				IssueTriggerProbe{})
			if willRun != tc.wantRun || trigger.DeclineReason != tc.want {
				t.Fatalf("WillEnqueueRun = run:%v reason:%q, want run:%v reason:%q",
					willRun, trigger.DeclineReason, tc.wantRun, tc.want)
			}
		})
	}
}

func inTriage(cols testutil.Cols) testutil.Cols {
	cols["triage_state"] = "pending"
	return cols
}
