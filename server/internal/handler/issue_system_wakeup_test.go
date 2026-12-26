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

func createStagedChild(t *testing.T, parentID string, stage int, status string) IssueResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.CreateIssue(w, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title": "staged child " + time.Now().Format(time.RFC3339Nano), "status": status,
		"parent_issue_id": parentID, "stage": stage,
	}))
	if w.Code != http.StatusCreated {
		t.Fatalf("create staged child: %d %s", w.Code, w.Body.String())
	}
	var child IssueResponse
	if err := json.NewDecoder(w.Body).Decode(&child); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupChildDoneIssue(child.ID) })
	return child
}

func listSystemWakeupsFor(t *testing.T, issueID string) []systemWakeupResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ListIssueSystemWakeups(w, withURLParam(newRequest("GET", "/api/issues/"+issueID+"/system-wakeups", nil), "id", issueID))
	if w.Code != http.StatusOK {
		t.Fatalf("list system wakeups: %d %s", w.Code, w.Body.String())
	}
	var rules []systemWakeupResponse
	if err := json.NewDecoder(w.Body).Decode(&rules); err != nil {
		t.Fatal(err)
	}
	return rules
}

func putChildDoneRule(t *testing.T, issueID string, body map[string]any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParams(newRequest("PUT", "/api/issues/"+issueID+"/system-wakeups/child_done", body), "id", issueID, "rule", "child_done")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	testHandler.UpdateIssueSystemWakeup(w, req)
	return w
}

func TestSystemWakeupDescribesUnstagedWait(t *testing.T) {
	fx := newChildDoneFixture(t, "in_progress")
	rules := listSystemWakeupsFor(t, fx.parent.ID)
	if len(rules) != 1 {
		t.Fatalf("expected the child-done rule, got %+v", rules)
	}
	rule := rules[0]
	if rule.Rule != "child_done" || !rule.Enabled || rule.Staged || rule.Stage != nil || rule.Total != 1 || rule.Remaining != 1 {
		t.Fatalf("unexpected rule: %+v", rule)
	}
	if len(rule.Waiting) != 1 || rule.Waiting[0] != fx.child.Identifier || rule.Blocked != "no_assignee" || rule.DefaultInstruction != service.ChildDoneDefaultInstruction {
		t.Fatalf("waiting/blocked: %+v", rule)
	}
	updateChildStatus(t, fx.child.ID, "done")
	if rules = listSystemWakeupsFor(t, fx.parent.ID); len(rules) != 0 {
		t.Fatalf("finished sub-issues still reported: %+v", rules)
	}
	if rules = listSystemWakeupsFor(t, fx.child.ID); len(rules) != 0 {
		t.Fatalf("issue without sub-issues reports a rule: %+v", rules)
	}
}

func TestSystemWakeupDescribesLowestOpenStage(t *testing.T) {
	fx := newChildDoneFixture(t, "in_progress")
	// The fixture child is unstaged; staged siblings form the stages.
	createStagedChild(t, fx.parent.ID, 1, "done")
	open := createStagedChild(t, fx.parent.ID, 1, "in_progress")
	later := createStagedChild(t, fx.parent.ID, 2, "backlog")
	rules := listSystemWakeupsFor(t, fx.parent.ID)
	if len(rules) != 1 || !rules[0].Staged || rules[0].Stage == nil || *rules[0].Stage != 1 {
		t.Fatalf("expected stage 1: %+v", rules)
	}
	if rules[0].Total != 2 || rules[0].Remaining != 1 || rules[0].Waiting[0] != open.Identifier {
		t.Fatalf("stage progress: %+v", rules[0])
	}
	// Once every stage closed, the rule waits for the unstaged sub-issue.
	updateChildStatus(t, open.ID, "done")
	updateChildStatus(t, later.ID, "done")
	rules = listSystemWakeupsFor(t, fx.parent.ID)
	if len(rules) != 1 || rules[0].Staged || rules[0].Stage != nil || rules[0].Remaining != 1 || rules[0].Waiting[0] != fx.child.Identifier {
		t.Fatalf("expected the unstaged wait: %+v", rules)
	}
}

// Turning the rule off for one issue stops it there; an instruction set on the
// issue replaces the default in the run the assignee reads.
func TestSystemWakeupOverrideControlsChildDone(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"enabled": false, "instruction": ""}); w.Code != http.StatusOK {
			t.Fatalf("disable: %d %s", w.Code, w.Body.String())
		}
		if rules := listSystemWakeupsFor(t, fx.parent.ID); len(rules) != 1 || rules[0].Enabled || !rules[0].Customized || rules[0].ID == "" {
			t.Fatalf("override not reported: %+v", rules)
		}
		updateChildStatus(t, fx.child.ID, "done")
		if got := len(childDoneEntries(t, fx.parent.ID)); got != 0 {
			t.Fatalf("disabled rule still fired: %d entries", got)
		}
	})
	t.Run("instruction", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		setIssueAssigneeDirect(t, fx.parent.ID, "agent", handlerTestAgentID(t))
		if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"instruction": "  Ask Jiayuan to confirm the window first.  "}); w.Code != http.StatusOK {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
		updateChildStatus(t, fx.child.ID, "done")
		runs := childDoneRuns(t, fx.parent.ID)
		if len(runs) != 1 || !strings.Contains(runs[0].Note, "Instruction:\nAsk Jiayuan to confirm the window first.\n") || strings.Contains(runs[0].Note, service.ChildDoneDefaultInstruction) {
			t.Fatalf("issue instruction not delivered: %+v", runs)
		}
	})
	t.Run("validation", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"enabled": true, "instruction": strings.Repeat("x", 4001)}); w.Code != http.StatusBadRequest {
			t.Fatalf("oversized instruction: %d", w.Code)
		}
		if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"enabled": true, "extra": 1}); w.Code != http.StatusBadRequest {
			t.Fatalf("unknown field: %d", w.Code)
		}
		w := httptest.NewRecorder()
		testHandler.UpdateIssueSystemWakeup(w, withURLParams(newRequest("PUT", "/api/issues/"+fx.parent.ID+"/system-wakeups/other", map[string]any{"enabled": true}), "id", fx.parent.ID, "rule", "other"))
		if w.Code != http.StatusNotFound {
			t.Fatalf("unknown rule: %d", w.Code)
		}
	})
	t.Run("agents cannot change it", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		agentID := handlerTestAgentID(t)
		run := dbfx.Task(t, agentID, testutil.Cols{"issue_id": fx.parent.ID, "runtime_id": testRuntimeID, "status": "running"})
		if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"enabled": false}, "X-Agent-ID", agentID, "X-Task-ID", run, "X-Actor-Source", "task_token"); w.Code != http.StatusForbidden {
			t.Fatalf("agent change: %d %s", w.Code, w.Body.String())
		}
	})
	t.Run("not through the person's rule endpoints", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"enabled": true}); w.Code != http.StatusOK {
			t.Fatalf("create rule: %d", w.Code)
		}
		id := listSystemWakeupsFor(t, fx.parent.ID)[0].ID
		for name, handler := range map[string]http.HandlerFunc{"disable": testHandler.DisableIssueWakeup, "delete": testHandler.DeleteIssueWakeup, "trigger": testHandler.TriggerIssueWakeup} {
			rec := httptest.NewRecorder()
			handler(rec, withURLParams(newRequest("POST", "/", nil), "id", fx.parent.ID, "wakeupID", id))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s a system rule: %d %s", name, rec.Code, rec.Body.String())
			}
		}
	})
}

// The workspace default applies to every rule nobody changed on its issue;
// owners and admins set it.
func TestWorkspaceSystemWakeupDefault(t *testing.T) {
	var settings []byte
	dbfx.QueryRow(t, "SELECT settings FROM workspace WHERE id=$1", testWorkspaceID).Scan(&settings)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), "UPDATE workspace SET settings=$2 WHERE id=$1", testWorkspaceID, settings)
	})
	follows := newChildDoneFixture(t, "in_progress")
	custom := newChildDoneFixture(t, "in_progress")
	if w := putChildDoneRule(t, custom.parent.ID, map[string]any{"enabled": true}); w.Code != http.StatusOK {
		t.Fatalf("customize: %d", w.Code)
	}
	// Initialize only this fixture's uncustomized rule. A global backfill can
	// race another package's workspace/rule cleanup in CI.
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := testHandler.Queries.WithTx(tx)
	parent, err := q.GetIssue(ctx, parseUUID(follows.parent.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.EnsureChildDoneRule(ctx, tx, q, parent); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if rules := listSystemWakeupsFor(t, follows.parent.ID); len(rules) != 1 || rules[0].ID == "" || !rules[0].Enabled || rules[0].Customized {
		t.Fatalf("fixture did not initialize its default-following rule: %+v", rules)
	}
	put := func(body map[string]any, user string) *httptest.ResponseRecorder {
		req := withURLParam(newRequest("PUT", "/api/system-wakeups/child_done", body), "rule", "child_done")
		req.Header.Set("X-User-ID", user)
		rec := httptest.NewRecorder()
		testHandler.UpdateWorkspaceSystemWakeup(rec, req)
		return rec
	}
	outsider := dbfx.User(t, "plain member", fmt.Sprintf("plain-%d@example.com", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, outsider, "member")
	if rec := put(map[string]any{"enabled": false}, outsider); rec.Code != http.StatusForbidden {
		t.Fatalf("plain member changed the default: %d", rec.Code)
	}
	rec := put(map[string]any{"enabled": false, "instruction": "Wrap up in the parent."}, testUserID)
	if rec.Code != http.StatusOK {
		t.Fatalf("set default: %d %s", rec.Code, rec.Body.String())
	}
	var defaults []workspaceSystemWakeupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &defaults); err != nil || len(defaults) != 1 || defaults[0].Enabled ||
		defaults[0].Instruction != "Wrap up in the parent." || defaults[0].BuiltinInstruction != service.ChildDoneDefaultInstruction || defaults[0].Customized < 1 {
		t.Fatalf("defaults = %+v (%v)", defaults, err)
	}
	if rules := listSystemWakeupsFor(t, follows.parent.ID); len(rules) != 1 || rules[0].Enabled || rules[0].DefaultInstruction != "Wrap up in the parent." {
		t.Fatalf("uncustomized rule did not follow the default: %+v", rules)
	}
	if rules := listSystemWakeupsFor(t, custom.parent.ID); len(rules) != 1 || !rules[0].Enabled {
		t.Fatalf("customized rule followed the default: %+v", rules)
	}
	updateChildStatus(t, follows.child.ID, "done")
	if got := len(childDoneEntries(t, follows.parent.ID)); got != 0 {
		t.Fatalf("rule off by default fired: %d", got)
	}
	// Turning the default back on does not fire for what closed meanwhile.
	if rec := put(map[string]any{"enabled": true}, testUserID); rec.Code != http.StatusOK {
		t.Fatalf("enable default: %d", rec.Code)
	}
	dbfx.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", follows.parent.ID)
	runWakeupTick(t)
	if got := len(childDoneEntries(t, follows.parent.ID)); got != 0 {
		t.Fatalf("re-enabling fired for an old fact: %d", got)
	}
}

func TestSystemWakeupTiming(t *testing.T) {
	fx := newChildDoneFixture(t, "in_progress")
	if rule := listSystemWakeupsFor(t, fx.parent.ID)[0]; rule.Timing != "closed" || rule.WorkspaceTiming != "closed" || rule.DefaultInstruction != service.ChildDoneDefaultInstruction {
		t.Fatalf("a workspace without the setting = %+v", rule)
	}
	if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"timing": "sometimes"}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown timing: %d %s", w.Code, w.Body.String())
	}
	if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"timing": "delivered"}); w.Code != http.StatusOK {
		t.Fatalf("set timing: %d %s", w.Code, w.Body.String())
	}

	// One sub-issue a member works on, one nobody was asked to do.
	setIssueAssigneeDirect(t, fx.child.ID, "member", testUserID)
	idle := dbfx.Issue(t, "not handed out", testutil.Cols{"parent_issue_id": fx.parent.ID, "status": "todo"})
	t.Cleanup(func() { cleanupChildDoneIssue(idle) })
	rule := listSystemWakeupsFor(t, fx.parent.ID)[0]
	if rule.Timing != "delivered" || rule.WorkspaceTiming != "closed" || !rule.Enabled || !rule.Customized || rule.Staged ||
		rule.DefaultInstruction != service.ChildDoneDeliveredInstruction {
		t.Fatalf("rule = %+v", rule)
	}
	if rule.Total != 1 || rule.Remaining != 1 || rule.NotStarted != 1 || len(rule.Waiting) != 1 ||
		len(rule.WaitingOn) != 1 || rule.WaitingOn[0] != (systemWakeupWait{Identifier: rule.Waiting[0], Reason: "member"}) {
		t.Fatalf("progress = %+v", rule)
	}

	updateChildStatus(t, fx.child.ID, "in_review")
	if rule = listSystemWakeupsFor(t, fx.parent.ID)[0]; rule.Total != 1 || rule.Remaining != 0 || len(rule.WaitingOn) != 0 {
		t.Fatalf("after delivery = %+v", rule)
	}
	// Nobody is assigned to the parent, so the wake is only recorded.
	if got := len(childDoneEntries(t, fx.parent.ID)); got != 1 {
		t.Fatalf("recorded %d wakes for one delivery", got)
	}
	updateChildStatus(t, fx.child.ID, "done")
	if got := len(childDoneEntries(t, fx.parent.ID)); got != 1 {
		t.Fatalf("closing delivered work was recorded as another wake: %d", got)
	}

	// Turning it off keeps the timing for when it is turned on again.
	if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"enabled": false}); w.Code != http.StatusOK {
		t.Fatalf("turn off: %d", w.Code)
	}
	if rule = listSystemWakeupsFor(t, fx.parent.ID)[0]; rule.Enabled || rule.Timing != "delivered" {
		t.Fatalf("turned off = %+v", rule)
	}

	// What stopped without delivering is counted apart.
	updateChildStatus(t, idle, "blocked")
	if rule = listSystemWakeupsFor(t, fx.parent.ID)[0]; rule.Total != 2 || rule.Remaining != 0 || rule.Undelivered != 1 || rule.NotStarted != 0 {
		t.Fatalf("one delivered, one blocked = %+v", rule)
	}
}

// Only new workspaces wait for delivery; one without the setting keeps waiting
// for closing.
func TestNewWorkspaceWaitsForDelivery(t *testing.T) {
	ws := createTestWorkspaceForBindExisting(t)
	var settings []byte
	dbfx.QueryRow(t, "SELECT settings FROM workspace WHERE id=$1", ws).Scan(&settings)
	enabled, _ := service.SystemWakeupDefault(settings)
	if !enabled || service.SystemWakeupTiming(settings) != service.ChildDoneTimingDelivered {
		t.Fatalf("new workspace settings = %s", settings)
	}
	if service.SystemWakeupTiming([]byte(`{}`)) != service.ChildDoneTimingClosed || service.SystemWakeupTiming(nil) != service.ChildDoneTimingClosed {
		t.Fatal("a workspace without the setting stopped waiting for closing")
	}
}

func TestWorkspaceSystemWakeupTiming(t *testing.T) {
	var settings []byte
	dbfx.QueryRow(t, "SELECT settings FROM workspace WHERE id=$1", testWorkspaceID).Scan(&settings)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), "UPDATE workspace SET settings=$2 WHERE id=$1", testWorkspaceID, settings)
	})
	fx := newChildDoneFixture(t, "in_progress")
	put := func(body map[string]any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		testHandler.UpdateWorkspaceSystemWakeup(rec, withURLParam(newRequest("PUT", "/api/system-wakeups/child_done", body), "rule", "child_done"))
		return rec
	}
	if rec := put(map[string]any{"timing": ""}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty timing: %d", rec.Code)
	}
	rec := put(map[string]any{"timing": "delivered"})
	var defaults []workspaceSystemWakeupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &defaults); rec.Code != http.StatusOK || err != nil || len(defaults) != 1 ||
		defaults[0].Timing != "delivered" || !defaults[0].Enabled || defaults[0].BuiltinInstruction != service.ChildDoneDeliveredInstruction {
		t.Fatalf("defaults = %d %+v (%v)", rec.Code, defaults, err)
	}
	if rule := listSystemWakeupsFor(t, fx.parent.ID)[0]; rule.Timing != "delivered" || rule.Customized {
		t.Fatalf("the issue did not follow: %+v", rule)
	}
	rec = put(map[string]any{"timing": "closed"})
	if err := json.Unmarshal(rec.Body.Bytes(), &defaults); rec.Code != http.StatusOK || err != nil || defaults[0].Timing != "closed" {
		t.Fatalf("back to closed = %d %+v (%v)", rec.Code, defaults, err)
	}
}

// Asking a delivered sub-issue's agent for changes in a comment is the usual
// way to rework it. The comment is settled a moment after the run that read it
// ends, and the parent hears about the rework then, not on its next recheck.
func TestDeliveryWakesWhenReworkCommentSettles(t *testing.T) {
	fx := newChildDoneFixture(t, "in_progress")
	child := fx.child.ID
	runtimeID := dbfx.Runtime(t, "rework runtime")
	agentID := dbfx.Agent(t, "rework agent", runtimeID)
	setIssueAssigneeDirect(t, child, "agent", agentID)
	dbfx.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", child)
	if w := putChildDoneRule(t, fx.parent.ID, map[string]any{"timing": "delivered"}); w.Code != http.StatusOK {
		t.Fatalf("set timing: %d %s", w.Code, w.Body.String())
	}
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, child)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id=$1`), child)

	comment := dbfx.Comment(t, child, "Please rework the header")
	if _, err := testHandler.Queries.UpsertCommentDeliveryObligation(t.Context(), commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
		WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(comment), AgentID: parseUUID(agentID),
	})); err != nil {
		t.Fatal(err)
	}
	completeTaskViaDaemon(t, dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": child, "trigger_comment_id": comment,
		"status": "running", "started_at": testutil.Raw("now()"),
		"delivered_comment_ids": []string{comment},
		"context":               map[string]any{"delivered_comment_revisions": map[string]int64{comment: 1}},
	}))
	if got := len(childDoneEntries(t, fx.parent.ID)); got != 0 {
		t.Fatalf("woke %d times while the comment might still start a run", got)
	}
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE issue_id=$1`, child)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if got := len(childDoneEntries(t, fx.parent.ID)); got != 1 {
		t.Fatalf("woke %d times once the rework was over, want 1", got)
	}
}
