package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// restrictedParent is an in-progress parent created by the owner of a private
// agent and assigned to that agent.
type restrictedParent struct {
	id, agent, owner, member string
}

func newRestrictedParent(t *testing.T) restrictedParent {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	agent, owner, member := privateAgentTestFixture(t)
	parent := dbfx.Issue(t, "restricted parent", testutil.Cols{
		"status": "in_progress", "creator_id": owner, "assignee_type": "agent", "assignee_id": agent,
	})
	t.Cleanup(func() { cleanupChildDoneIssue(parent) })
	return restrictedParent{id: parent, agent: agent, owner: owner, member: member}
}

func (p restrictedParent) child(t *testing.T, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{"status": "in_progress", "parent_issue_id": p.id, "creator_id": p.owner}
	for k, v := range over {
		cols[k] = v
	}
	id := dbfx.Issue(t, "restricted child", cols)
	t.Cleanup(func() { cleanupChildDoneIssue(id) })
	return id
}

// allow lets the plain member run the agent.
func (p restrictedParent) allow(t *testing.T) {
	t.Helper()
	dbfx.Exec(t, `UPDATE agent SET permission_mode = 'public_to' WHERE id = $1`, p.agent)
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": p.agent, "target_type": "member", "target_id": p.member})
}

// workerRun is a running task of another agent, started by userID.
func (p restrictedParent) workerRun(t *testing.T, issueID, userID string) (agent, task string) {
	t.Helper()
	agent = createHandlerTestAgent(t, "wakeup-access-worker", nil)
	task = dbfx.Task(t, agent, testutil.Cols{
		"issue_id": issueID, "status": "running", "started_at": testutil.Raw("now()"),
		"runtime_id":         testutil.Raw("(SELECT runtime_id FROM agent WHERE id = '" + agent + "')"),
		"originator_user_id": userID, "accountable_user_id": userID,
	})
	return agent, task
}

// check asserts what the parent's sub-issue rule did: it started the agent, or
// it told the parent's creator and left the reason on the timeline.
func (p restrictedParent) check(t *testing.T, woke bool) {
	t.Helper()
	runs := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, p.id, p.agent)
	told := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'children_done'
		AND recipient_type = 'member' AND recipient_id = $2`, p.id, p.owner)
	entries := childDoneEntries(t, p.id)
	if len(entries) != 1 {
		t.Fatalf("timeline entries = %+v, want one", entries)
	}
	if woke {
		if runs != 1 || told != 0 || entries[0].Outcome != "woke" {
			t.Fatalf("runs = %d, notifications = %d, entry = %+v; want the agent woken", runs, told, entries[0])
		}
		return
	}
	reason := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id = $1
		AND details->>'reason' = 'invocation_not_allowed'`, p.id)
	if runs != 0 || told != 1 || entries[0].Outcome != "notified" || entries[0].TargetType != "member" || entries[0].TargetID != p.owner || reason != 1 {
		t.Fatalf("runs = %d, notifications = %d, entry = %+v, reasons = %d; want the parent's creator told", runs, told, entries[0], reason)
	}
	// Later passes neither start it after all nor tell them twice.
	runWakeupTick(t)
	if runs = dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, p.id); runs != 0 || len(childDoneEntries(t, p.id)) != 1 {
		t.Fatalf("a later pass left %d runs and %d entries", runs, len(childDoneEntries(t, p.id)))
	}
}

// Finishing sub-issues starts the parent's agent only when whoever finished
// them may run that agent, however they finish them.
func TestChildDoneFollowsAgentInvocationAccess(t *testing.T) {
	// finish closes the given sub-issues as req's actor.
	single := func(t *testing.T, as func(*http.Request), ids ...string) {
		for _, id := range ids {
			req := withURLParam(newRequest("PUT", "/api/issues/"+id, map[string]any{"status": "done"}), "id", id)
			as(req)
			testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK)
		}
	}
	batch := func(t *testing.T, as func(*http.Request), ids ...string) {
		req := newRequest("POST", "/api/issues/batch-update", map[string]any{"issue_ids": ids, "updates": map[string]any{"status": "done"}})
		as(req)
		testutil.Call(t, testHandler.BatchUpdateIssues, req).Want(http.StatusOK)
	}
	for _, how := range []struct {
		name   string
		finish func(*testing.T, func(*http.Request), ...string)
		staged bool
	}{
		{"one by one", single, false},
		{"batch", batch, false},
		{"one by one with a later stage", single, true},
		{"batch with a later stage", batch, true},
	} {
		for _, who := range []struct {
			name string
			// as returns the request's identity for closing sub-issues of p.
			as   func(t *testing.T, p restrictedParent, child string) func(*http.Request)
			woke bool
		}{
			{"agent owner", func(t *testing.T, p restrictedParent, _ string) func(*http.Request) {
				return func(r *http.Request) { r.Header.Set("X-User-ID", p.owner) }
			}, true},
			{"member who may run the agent", func(t *testing.T, p restrictedParent, _ string) func(*http.Request) {
				p.allow(t)
				return func(r *http.Request) { r.Header.Set("X-User-ID", p.member) }
			}, true},
			{"member who may not", func(t *testing.T, p restrictedParent, _ string) func(*http.Request) {
				return func(r *http.Request) { r.Header.Set("X-User-ID", p.member) }
			}, false},
			{"another agent's run started by the owner", func(t *testing.T, p restrictedParent, child string) func(*http.Request) {
				agent, task := p.workerRun(t, child, p.owner)
				return func(r *http.Request) {
					r.Header.Set("X-Agent-ID", agent)
					r.Header.Set("X-Task-ID", task)
				}
			}, true},
			{"another agent's run started by a member who may not", func(t *testing.T, p restrictedParent, child string) func(*http.Request) {
				agent, task := p.workerRun(t, child, p.member)
				return func(r *http.Request) {
					r.Header.Set("X-Agent-ID", agent)
					r.Header.Set("X-Task-ID", task)
				}
			}, false},
		} {
			t.Run(how.name+"/"+who.name, func(t *testing.T) {
				p := newRestrictedParent(t)
				stage := func(n int) testutil.Cols {
					if !how.staged {
						return nil
					}
					return testutil.Cols{"stage": n}
				}
				first, second := p.child(t, stage(1)), p.child(t, stage(1))
				if how.staged {
					p.child(t, testutil.Cols{"stage": 2, "status": "backlog"})
				}
				how.finish(t, who.as(t, p, first), first, second)
				p.check(t, who.woke)
			})
		}
	}
}

// Whoever closes the last open sub-issue of a stage decides, not whoever
// closed the earlier ones; closing it again goes by whoever does it then.
func TestChildDoneFollowsWhoClosedLast(t *testing.T) {
	set := func(t *testing.T, user, id, status string) {
		t.Helper()
		req := withURLParam(newRequestAs(user, "PUT", "/api/issues/"+id, map[string]any{"status": status}), "id", id)
		testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK)
	}
	t.Run("the owner closes last", func(t *testing.T) {
		p := newRestrictedParent(t)
		first, second := p.child(t, nil), p.child(t, nil)
		set(t, p.member, first, "done")
		set(t, p.owner, second, "done")
		p.check(t, true)
	})
	t.Run("the owner closes it again", func(t *testing.T) {
		p := newRestrictedParent(t)
		child := p.child(t, nil)
		set(t, p.member, child, "done")
		p.check(t, false)
		set(t, p.owner, child, "in_progress")
		set(t, p.owner, child, "done")
		if runs := childDoneRuns(t, p.id); len(runs) != 1 {
			t.Fatalf("runs after the owner closed it = %+v, want one", runs)
		}
	})
}

// A merged pull request completes a sub-issue on its own. When a request or a
// daemon report leads to that, its member counts as the one who completed it.
func TestChildDoneFollowsWhoLinkedAMergedPullRequest(t *testing.T) {
	const installationID int64 = 30264991
	secret := "wakeup-access-secret"
	link := func(t *testing.T, user, issueID string) {
		t.Helper()
		req := withURLParam(newRequestAs(user, "POST", "/api/issues/"+issueID+"/pull-requests", map[string]any{
			"url": "https://github.com/acme/widget/pull/71",
		}), "id", issueID)
		testutil.Call(t, testHandler.LinkIssuePullRequest, req).Want(http.StatusOK)
	}
	report := func(t *testing.T, user, issueID string) {
		t.Helper()
		var number int
		dbfx.QueryRow(t, `SELECT number FROM issue WHERE id = $1`, issueID).Scan(&number)
		at := "2026-12-20T20:00:00Z"
		testutil.Call(t, testHandler.SyncDaemonGitHubPRs, withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
			"pull_requests": []map[string]any{{
				"repo_owner": "acme", "repo_name": "local-widget", "number": 72, "state": "merged", "merged": true,
				"title": testHandler.getIssuePrefix(t.Context(), parseUUID(testWorkspaceID)) + "-" + strconv.Itoa(number) + ": change", "created_at": at, "updated_at": at, "merged_at": at,
			}},
		}, testWorkspaceID, "daemon-wakeup-access", user), "workspaceId", testWorkspaceID)).Want(http.StatusOK)
	}
	for _, tc := range []struct {
		name     string
		complete func(t *testing.T, user, issueID string)
		owner    bool
	}{
		{"linked by the owner", link, true},
		{"linked by a member who may not run the agent", link, false},
		{"reported by the owner's daemon", report, true},
		{"reported by the daemon of a member who may not run the agent", report, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITHUB_WEBHOOK_SECRET", secret)
			prAutoCompleteTestIssue(t, "installation", installationID)
			p := newRestrictedParent(t)
			child := p.child(t, nil)
			dbfx.Cleanup(t, `DELETE FROM issue_pull_request WHERE issue_id = $1`, child)
			firePRWebhook(t, secret, installationID, 71, "Unrelated change", "", "change/71", "merged")
			user := p.member
			if tc.owner {
				user = p.owner
			}
			tc.complete(t, user, child)
			if got := issueStatusForTest(t, child); got != "done" {
				t.Fatalf("sub-issue status = %q, want done", got)
			}
			p.check(t, tc.owner)
		})
	}
}

// A pull request can merge long after it was linked, with no request to name a
// person. Whoever linked it still counts, and an agent links for the person its
// run works for.
func TestChildDoneFollowsWhoLinkedAPullRequestMergedLater(t *testing.T) {
	const installationID int64 = 30264992
	secret := "wakeup-access-secret"
	member := func(user func(restrictedParent) string) func(*testing.T, restrictedParent, string) func(*http.Request) {
		return func(_ *testing.T, p restrictedParent, _ string) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set("X-User-ID", user(p)) }
		}
	}
	run := func(user func(restrictedParent) string) func(*testing.T, restrictedParent, string) func(*http.Request) {
		return func(t *testing.T, p restrictedParent, child string) func(*http.Request) {
			agent, task := p.workerRun(t, child, user(p))
			return func(r *http.Request) {
				r.Header.Set("X-Agent-ID", agent)
				r.Header.Set("X-Task-ID", task)
			}
		}
	}
	owner := func(p restrictedParent) string { return p.owner }
	other := func(p restrictedParent) string { return p.member }
	for _, tc := range []struct {
		name  string
		as    func(*testing.T, restrictedParent, string) func(*http.Request)
		later func(*testing.T, restrictedParent)
		woke  bool
	}{
		{"the owner", member(owner), nil, true},
		{"a member who may not run the agent", member(other), nil, false},
		{"a member who has left since", member(other), func(t *testing.T, p restrictedParent) {
			p.allow(t)
			dbfx.Exec(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, p.member)
		}, false},
		{"another agent's run started by the owner", run(owner), nil, true},
		{"another agent's run started by a member who may not", run(other), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITHUB_WEBHOOK_SECRET", secret)
			prAutoCompleteTestIssue(t, "installation", installationID)
			p := newRestrictedParent(t)
			child := p.child(t, nil)
			dbfx.Cleanup(t, `DELETE FROM issue_pull_request WHERE issue_id = $1`, child)
			firePRWebhook(t, secret, installationID, 73, "Unrelated change", "", "change/73", "opened")
			req := withURLParam(newRequest("POST", "/api/issues/"+child+"/pull-requests", map[string]any{
				"url": "https://github.com/acme/widget/pull/73",
			}), "id", child)
			tc.as(t, p, child)(req)
			testutil.Call(t, testHandler.LinkIssuePullRequest, req).Want(http.StatusOK)
			if tc.later != nil {
				tc.later(t, p)
			}
			firePRWebhook(t, secret, installationID, 73, "Unrelated change", "", "change/73", "merged")
			if got := issueStatusForTest(t, child); got != "done" {
				t.Fatalf("sub-issue status = %q, want done", got)
			}
			p.check(t, tc.woke)
		})
	}
}

// Deleting the last open sub-issue finishes the rest, one at a time or in a
// batch, and counts as the change of whoever deleted it.
func TestChildDoneFollowsWhoDeletedTheLastOpenSubIssue(t *testing.T) {
	for _, batch := range []bool{false, true} {
		for _, byOwner := range []bool{true, false} {
			t.Run(fmt.Sprintf("batch=%t/owner=%t", batch, byOwner), func(t *testing.T) {
				p := newRestrictedParent(t)
				user := p.member
				if byOwner {
					user = p.owner
				}
				p.child(t, testutil.Cols{"status": "done"})
				last := p.child(t, testutil.Cols{"creator_id": user})
				testHandler.processChildEvents(t.Context(), parseUUID(p.id))
				if batch {
					req := newRequestAs(user, "POST", "/api/issues/batch-delete", map[string]any{"issue_ids": []string{last}})
					testutil.Call(t, testHandler.BatchDeleteIssues, req).Want(http.StatusOK)
					// The background pass picks up a batch.
					testHandler.processChildEvents(t.Context(), parseUUID(p.id))
				} else {
					req := withURLParam(newRequestAs(user, "DELETE", "/api/issues/"+last, nil), "id", last)
					testutil.Call(t, testHandler.DeleteIssue, req).Want(http.StatusNoContent)
				}
				p.check(t, byOwner)
			})
		}
	}
}

// The rule's instruction is part of the agent's prompt, so changing it takes
// the right to run the agent and is on the record. Turning the rule on or off
// stays open to every member who sees the issue.
func TestSystemWakeupInstructionFollowsAgentInvocationAccess(t *testing.T) {
	p := newRestrictedParent(t)
	p.child(t, nil)
	stored := func() (instruction string) {
		dbfx.QueryRow(t, `SELECT COALESCE((SELECT instruction FROM issue_wakeup WHERE issue_id = $1 AND system_rule = 'child_done'), '')`, p.id).Scan(&instruction)
		return instruction
	}
	edits := func() int {
		return dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = 'wakeup_instruction_updated'`, p.id)
	}
	put := func(user string, body map[string]any, want int) {
		t.Helper()
		if w := putChildDoneRule(t, p.id, body, "X-User-ID", user); w.Code != want {
			t.Fatalf("PUT %v = %d %s, want %d", body, w.Code, w.Body.String(), want)
		}
	}

	put(p.member, map[string]any{"instruction": "Member text"}, http.StatusForbidden)
	if stored() != "" || edits() != 0 {
		t.Fatalf("refused edit left instruction %q and %d entries", stored(), edits())
	}
	put(p.owner, map[string]any{"instruction": "Owner text"}, http.StatusOK)
	if stored() != "Owner text" {
		t.Fatalf("instruction = %q", stored())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = 'wakeup_instruction_updated'
		AND actor_type = 'member' AND actor_id = $2`, p.id, p.owner); n != 1 {
		t.Fatalf("entries naming the owner = %d, want 1", n)
	}

	for _, body := range []map[string]any{
		{"instruction": "Member text"},
		{"instruction": ""},
		{"enabled": false, "instruction": "Member text"},
	} {
		put(p.member, body, http.StatusForbidden)
	}
	// Clients send the stored text along with the switch.
	put(p.member, map[string]any{"enabled": false, "instruction": "Owner text"}, http.StatusOK)
	put(p.member, map[string]any{"enabled": true}, http.StatusOK)
	if stored() != "Owner text" || edits() != 1 {
		t.Fatalf("after the refused edits and the switch: instruction %q, %d entries", stored(), edits())
	}

	p.allow(t)
	put(p.member, map[string]any{"instruction": "Allowed text"}, http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = 'wakeup_instruction_updated'
		AND actor_type = 'member' AND actor_id = $2`, p.id, p.member); stored() != "Allowed text" || n != 1 {
		t.Fatalf("allowed member: instruction %q, %d entries", stored(), n)
	}
}

// A squad parent is judged by the squad's leader, the agent that gets the text.
func TestSystemWakeupInstructionFollowsSquadLeaderAccess(t *testing.T) {
	p := newRestrictedParent(t)
	p.child(t, nil)
	squad := dbfx.Insert(t, "squad", testutil.Cols{
		"workspace_id": testWorkspaceID, "name": "Wakeup access squad", "description": "", "leader_id": p.agent, "creator_id": p.owner,
	})
	setIssueAssigneeDirect(t, p.id, "squad", squad)
	if w := putChildDoneRule(t, p.id, map[string]any{"instruction": "Member text"}, "X-User-ID", p.member); w.Code != http.StatusForbidden {
		t.Fatalf("member edit = %d %s, want 403", w.Code, w.Body.String())
	}
	if w := putChildDoneRule(t, p.id, map[string]any{"instruction": "Owner text"}, "X-User-ID", p.owner); w.Code != http.StatusOK {
		t.Fatalf("owner edit = %d %s, want 200", w.Code, w.Body.String())
	}
}

// The text waits for an agent that cannot run at the moment, so the same people
// may change it.
func TestSystemWakeupInstructionFollowsAccessWhileTheAgentCannotRun(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		squad        bool
	}{
		{"no runtime", `UPDATE agent SET runtime_id = NULL WHERE id = $1`, false},
		{"archived", `UPDATE agent SET archived_at = now() WHERE id = $1`, false},
		{"squad leader without a runtime", `UPDATE agent SET runtime_id = NULL WHERE id = $1`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newRestrictedParent(t)
			p.child(t, nil)
			if tc.squad {
				setIssueAssigneeDirect(t, p.id, "squad", dbfx.Insert(t, "squad", testutil.Cols{
					"workspace_id": testWorkspaceID, "name": "Resting squad", "description": "", "leader_id": p.agent, "creator_id": p.owner,
				}))
			}
			put := func(user, instruction string, want int) {
				t.Helper()
				if w := putChildDoneRule(t, p.id, map[string]any{"instruction": instruction}, "X-User-ID", user); w.Code != want {
					t.Fatalf("PUT %q = %d %s, want %d", instruction, w.Code, w.Body.String(), want)
				}
			}
			put(p.owner, "Owner text", http.StatusOK)
			dbfx.Exec(t, tc.change, p.agent)
			put(p.member, "Member text", http.StatusForbidden)
			put(p.member, "", http.StatusForbidden)
			if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup WHERE issue_id = $1 AND system_rule = 'child_done' AND instruction = 'Owner text'`, p.id); n != 1 {
				t.Fatal("the refused edits changed the instruction")
			}
			put(p.owner, "New owner text", http.StatusOK)
		})
	}
}
