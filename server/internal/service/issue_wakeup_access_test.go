package service

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// execAs runs a statement as a request of this actor does: triggers read the
// actor from the writing transaction. taskID is the agent run, or "".
func (f principalFixture) execAs(t *testing.T, actorType, actorID, taskID, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT set_config('multica.actor_type',$1,true),set_config('multica.actor_id',$2,true),set_config('multica.source_task_id',$3,true)", actorType, actorID, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("exec: %v\nSQL: %s", err, sql)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// allowMember lets a member run the agent.
func (f principalFixture) allowMember(t *testing.T, agent, userID string) {
	t.Helper()
	f.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", agent)
	f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "member", "target_id": userID})
}

// accessFixture is wakeFixture with the issue assigned to its private agent
// and a member who may not run that agent.
func accessFixture(t *testing.T) (f principalFixture, s *IssueWakeupService, issue pgtype.UUID, agent, member string) {
	t.Helper()
	f, s, issue, agent = conditionFixture(t)
	member = f.member(t, "wake-access")
	f.Exec(t, "UPDATE issue SET status='in_progress',assignee_type='agent',assignee_id=$2 WHERE id=$1", issue, agent)
	f.Cleanup(t, "DELETE FROM inbox_item WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", issue)
	f.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", issue)
	return f, s, issue, agent, member
}

// ruleOutcome counts the issue's runs and what its owner was told.
func ruleOutcome(t *testing.T, f principalFixture, issue pgtype.UUID, inboxType string) (runs, told int) {
	t.Helper()
	return f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue),
		f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND type=$2 AND recipient_id=$3", issue, inboxType, f.UserID)
}

// An issue whose last dependency ends starts its agent only when whoever ended
// it may run that agent. A sub-issue of a later stage waits the same way.
func TestBlockersDoneFollowsAgentInvocationAccess(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"finished blocker", "removed dependency", "earlier stage"} {
		for _, who := range []string{"owner", "member who may run the agent", "member who may not"} {
			t.Run(how+"/"+who, func(t *testing.T) {
				f, s, issue, agent, member := accessFixture(t)
				var blocker string
				if how == "earlier stage" {
					parent := f.Issue(t, "staged parent")
					f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", parent)
					f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", parent)
					blocker = f.Issue(t, "stage 1", testutil.Cols{"parent_issue_id": parent, "stage": 1})
					f.Exec(t, "UPDATE issue SET parent_issue_id=$2,stage=2 WHERE id=$1", issue, parent)
				} else {
					blocker = f.Issue(t, "blocker")
					if err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), issue, parseTestUUID(t, blocker), "member", parseTestUUID(t, f.UserID)); err != nil {
						t.Fatal(err)
					}
				}
				user, woke := f.UserID, true
				if who != "owner" {
					user = member
				}
				if who == "member who may run the agent" {
					f.allowMember(t, agent, member)
				}
				woke = who != "member who may not"
				if how == "removed dependency" {
					f.execAs(t, "member", user, "", "DELETE FROM issue_blocker WHERE issue_id=$1", issue)
				} else {
					f.execAs(t, "member", user, "", "UPDATE issue SET status='done' WHERE id=$1", blocker)
				}
				// A later change by someone else is not what ended the wait.
				other := f.UserID
				if woke {
					other = member
				}
				f.execAs(t, "member", other, "", "SELECT arm_issue_blocker_wakeup($1,$2,$3)", f.WorkspaceID, issue, blocker)
				tick := func() {
					t.Helper()
					if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
						t.Fatal(err)
					}
				}
				tick()
				tick()
				runs, told := ruleOutcome(t, f, issue, "blockers_done")
				if woke && (runs != 1 || told != 0) || !woke && (runs != 0 || told != 1) {
					t.Fatalf("woke = %t: runs = %d, notifications = %d", woke, runs, told)
				}
				if woke || how != "finished blocker" {
					return
				}
				// Waiting again and ending under the owner starts it.
				f.execAs(t, "member", user, "", "UPDATE issue SET status='todo' WHERE id=$1", blocker)
				f.execAs(t, "member", f.UserID, "", "UPDATE issue SET status='done' WHERE id=$1", blocker)
				tick()
				if runs, _ = ruleOutcome(t, f, issue, "blockers_done"); runs != 1 {
					t.Fatalf("runs after the owner finished it = %d, want 1", runs)
				}
			})
		}
	}
}

// A sub-issue the platform completes, as a merged pull request does, has no
// person of its own: the people behind the sub-issue decide.
func TestChildDoneByThePlatformFollowsThePeopleBehindTheSubIssue(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name            string
		createdByMember bool
		linkedBy        string
		openAgent       bool
		woke            bool
	}{
		{"created by the owner", false, "", false, true},
		{"created by a member who may not run the agent", true, "", false, false},
		{"pull request linked by a member who may not run the agent", false, "member", false, false},
		{"pull request linked by an agent for nobody", false, "other agent", false, false},
		{"pull request linked by an agent for nobody, agent open to the workspace", false, "other agent", true, true},
		{"pull request linked by the agent itself", false, "agent", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, issue, agent, member := accessFixture(t)
			if tc.openAgent {
				f.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", agent)
				f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": f.WorkspaceID})
			}
			creator := f.UserID
			if tc.createdByMember {
				creator = member
			}
			child := f.Issue(t, "child", testutil.Cols{"parent_issue_id": issue, "status": "in_progress", "creator_id": creator})
			if tc.linkedBy != "" {
				linker := map[string]string{"member": member, "agent": agent}[tc.linkedBy]
				if linker == "" {
					linker = f.Agent(t, "linking agent", "")
				}
				pr := f.Insert(t, "github_pull_request", testutil.Cols{
					"workspace_id": f.WorkspaceID, "installation_id": 1, "repo_owner": "acme", "repo_name": "widget", "pr_number": 7,
					"title": "Change", "state": "merged", "html_url": "https://github.com/acme/widget/pull/7",
					"pr_created_at": testutil.Raw("now()"), "pr_updated_at": testutil.Raw("now()"),
				})
				f.InsertNoID(t, "issue_pull_request", testutil.Cols{
					"issue_id": child, "pull_request_id": pr, "linked_by_type": "member", "linked_by_id": linker,
				}, "issue_id=$1", child)
			}
			f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", child)
			if err := s.ProcessChildEvents(ctx, issue); err != nil {
				t.Fatal(err)
			}
			runs, told := ruleOutcome(t, f, issue, "children_done")
			if tc.woke && (runs != 1 || told != 0) || !tc.woke && (runs != 0 || told != 1) {
				t.Fatalf("runs = %d, notifications = %d, want woke = %t", runs, told, tc.woke)
			}
		})
	}
}

// A closed stage can start waiting for the parent later, when a sub-issue of
// the next stage is parked, and a change to the parent then satisfies the
// rule. Whoever changed the parent decides.
func TestChildDoneAfterAParentChangeFollowsWhoMadeIt(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		byOwner bool
	}{{"owner", true}, {"member who may not run the agent", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, issue, agent, member := accessFixture(t)
			first := f.Issue(t, "stage 1", testutil.Cols{"parent_issue_id": issue, "stage": 1, "status": "in_progress"})
			next := f.Issue(t, "stage 2", testutil.Cols{"parent_issue_id": issue, "stage": 2, "assignee_type": "agent", "assignee_id": agent})
			for _, id := range []string{first, next} {
				f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", id)
				f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), id)
			}
			f.execAs(t, "member", f.UserID, "", "UPDATE issue SET status='done' WHERE id=$1", first)
			if err := s.ProcessChildEvents(ctx, issue); err != nil {
				t.Fatal(err)
			}
			if runs, _ := ruleOutcome(t, f, issue, "children_done"); runs != 0 {
				t.Fatalf("a stage that starts on its own woke the parent %d times", runs)
			}
			user := member
			if tc.byOwner {
				user = f.UserID
			}
			f.execAs(t, "member", user, "", "UPDATE issue SET status='backlog' WHERE id=$1", next)
			f.execAs(t, "member", user, "", "UPDATE issue SET status='in_review' WHERE id=$1", issue)
			if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
				t.Fatal(err)
			}
			runs, told := ruleOutcome(t, f, issue, "children_done")
			if tc.byOwner && (runs != 1 || told != 0) || !tc.byOwner && (runs != 0 || told != 1) {
				t.Fatalf("runs = %d, notifications = %d", runs, told)
			}
		})
	}
}

// The agent's own run closing sub-issues needs nobody else's permission, even
// when no person is on record for it.
func TestChildDoneByTheAgentsOwnRunWithoutAPerson(t *testing.T) {
	f, s, issue, agent, _ := accessFixture(t)
	child := f.Issue(t, "child", testutil.Cols{"parent_issue_id": issue, "status": "in_progress"})
	run := f.Task(t, agent, testutil.Cols{"status": "completed", "runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')")})
	f.execAs(t, "agent", agent, run, "UPDATE issue SET status='done' WHERE id=$1", child)
	if err := s.ProcessChildEvents(context.Background(), issue); err != nil {
		t.Fatal(err)
	}
	if runs, told := ruleOutcome(t, f, issue, "children_done"); runs != 1 || told != 0 {
		t.Fatalf("runs = %d, notifications = %d, want the agent woken", runs, told)
	}
}

// When the person the run would act for may not run the agent either, its
// owner is the one who can, so they are told.
func TestChildDoneTellsTheAgentOwnerWhenTheCreatorMayNotRunIt(t *testing.T) {
	f, s, issue, _, member := accessFixture(t)
	f.Exec(t, "UPDATE issue SET creator_id=$2 WHERE id=$1", issue, member)
	child := f.Issue(t, "child", testutil.Cols{"parent_issue_id": issue, "status": "in_progress"})
	f.execAs(t, "member", member, "", "UPDATE issue SET status='done' WHERE id=$1", child)
	if err := s.ProcessChildEvents(context.Background(), issue); err != nil {
		t.Fatal(err)
	}
	if runs, told := ruleOutcome(t, f, issue, "children_done"); runs != 0 || told != 1 {
		t.Fatalf("runs = %d, notifications to the agent's owner = %d", runs, told)
	}
}

// Nobody is told about an issue they cannot see; its timeline says why no run
// started.
func TestChildDoneInAProjectClosedToTheAgentOwner(t *testing.T) {
	f, s, issue, _, member := accessFixture(t)
	project := f.Project(t, "closed project", testutil.Cols{"visibility": "private"})
	f.Exec(t, "UPDATE issue SET project_id=$2 WHERE id=$1", issue, project)
	child := f.Issue(t, "child", testutil.Cols{"parent_issue_id": issue})
	f.execAs(t, "member", member, "", "UPDATE issue SET status='done' WHERE id=$1", child)
	if err := s.ProcessChildEvents(context.Background(), issue); err != nil {
		t.Fatal(err)
	}
	if runs, told := ruleOutcome(t, f, issue, "children_done"); runs != 0 || told != 0 {
		t.Fatalf("runs = %d, notifications = %d, want none", runs, told)
	}
	if n := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='wakeup_triggered' AND details->>'outcome'='none' AND details->>'reason'='project_access_blocked'", issue); n != 1 {
		t.Fatalf("timeline entries naming the reason = %d, want 1", n)
	}
}

// An instruction only reaches an agent its author may run, also when the issue
// changed hands after it was saved. One without an author keeps working.
func TestChildDoneInstructionFollowsItsAuthorsAccess(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f principalFixture, issue pgtype.UUID, agent, member string)
		used  bool
	}{
		{"author may not run the new assignee", func(*testing.T, principalFixture, pgtype.UUID, string, string) {}, false},
		{"author may run the new assignee", func(t *testing.T, f principalFixture, _ pgtype.UUID, agent, member string) {
			f.allowMember(t, agent, member)
		}, true},
		{"no author on record", func(t *testing.T, f principalFixture, issue pgtype.UUID, _, _ string) {
			f.Exec(t, "UPDATE issue_wakeup SET instruction_updated_by=NULL WHERE issue_id=$1", issue)
		}, true},
	} {
		for _, joined := range []bool{false, true} {
			name := tc.name + "/own run"
			if joined {
				name = tc.name + "/joined run"
			}
			t.Run(name, func(t *testing.T) {
				f, s, issue, agent, member := accessFixture(t)
				child := f.Issue(t, "child", testutil.Cols{"parent_issue_id": issue, "status": "in_progress"})
				// Nobody to run yet, so there is no agent to ask about.
				f.Exec(t, "UPDATE issue SET assignee_type=NULL,assignee_id=NULL WHERE id=$1", issue)
				text := "Follow the saved text"
				if _, err := s.UpdateChildDoneRule(ctx, issue, parseTestUUID(t, member), SystemWakeupInput{Instruction: &text}); err != nil {
					t.Fatal(err)
				}
				tc.setup(t, f, issue, agent, member)
				f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", issue, agent)
				var waiting string
				if joined {
					waiting = wakeWaitingRun(t, f, issue, agent, f.UserID)
				}
				f.execAs(t, "member", f.UserID, "", "UPDATE issue SET status='done' WHERE id=$1", child)
				if err := s.ProcessChildEvents(ctx, issue); err != nil {
					t.Fatal(err)
				}
				var note string
				if joined {
					note = wakeClaim(t, f, s, waiting)
				} else if err := f.Pool.QueryRow(ctx, "SELECT handoff_note FROM agent_task_queue WHERE issue_id=$1", issue).Scan(&note); err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(note, text); got != tc.used || strings.Contains(note, ChildDoneDefaultInstruction) == tc.used {
					t.Fatalf("saved text used = %t, want %t: %s", got, tc.used, note)
				}
			})
		}
	}
}
