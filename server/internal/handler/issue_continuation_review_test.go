package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/eventcontract"
)

// The pair is armed by the create and assign writes, so these tests drive those
// two handlers rather than the armer: the failure being removed is a card that
// was created or re-assigned and never had a reviewer wired. Reading the pair
// back through GET /api/issues/<id>/wakeups is the same read the board does.

var continuationReviewSeq atomic.Int64

type reviewPairWorkspace struct {
	workspace string
	reviewer  string
	coder     string
	other     string
}

// newReviewPairWorkspace builds a workspace that names its reviewer, with a
// runtime and three agents (reviewer, coder, second coder). It is a workspace of
// its own because "who reviews" is a workspace setting, and the shared handler
// test workspace must keep its own settings for every other test.
func newReviewPairWorkspace(t *testing.T, settings func(r reviewPairWorkspace) map[string]any) reviewPairWorkspace {
	t.Helper()
	n := continuationReviewSeq.Add(1)
	wsID := dbfx.Workspace(t, fmt.Sprintf("review pair %d", n), fmt.Sprintf("review-pair-%d", n))
	dbfx.Member(t, wsID, testUserID, "owner")
	if err := testHandler.Queries.SeedIssueStatusEntries(context.Background(), parseUUID(wsID)); err != nil {
		t.Fatal(err)
	}
	runtimeID := dbfx.Runtime(t, fmt.Sprintf("review-pair-rt-%d", n), testutil.Cols{
		"workspace_id": wsID, "owner_id": testUserID,
	})
	agent := func(name string) string {
		return dbfx.Agent(t, name, runtimeID, testutil.Cols{"workspace_id": wsID, "owner_id": testUserID})
	}
	r := reviewPairWorkspace{
		workspace: wsID,
		reviewer:  agent(fmt.Sprintf("review-pair-reviewer-%d", n)),
		coder:     agent(fmt.Sprintf("review-pair-coder-%d", n)),
		other:     agent(fmt.Sprintf("review-pair-coder-b-%d", n)),
	}
	raw, err := json.Marshal(settings(r))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE workspace SET settings=$1::jsonb WHERE id=$2", string(raw), wsID)
	return r
}

func reviewerSetting(r reviewPairWorkspace) map[string]any {
	return map[string]any{service.WorkspaceSettingContinuationReviewReviewer: r.reviewer}
}

// createCard posts the card through POST /api/issues, the flow a person or an
// agent actually uses, and returns its id.
func (r reviewPairWorkspace) createCard(t *testing.T, title, assignee string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues?workspace_id="+r.workspace, map[string]any{
		"title": title, "status": "todo", "assignee_type": "agent", "assignee_id": assignee,
	})
	req.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.CreateIssue(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create card %d: %s", rec.Code, rec.Body.String())
	}
	var issue IssueResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &issue); err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue.ID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue.ID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue.ID)
	dbfx.Cleanup(t, "DELETE FROM issue WHERE id=$1", issue.ID)
	return issue.ID
}

func (r reviewPairWorkspace) wakeups(t *testing.T, issueID string) []db.ListIssueWakeupsRow {
	t.Helper()
	rec := httptest.NewRecorder()
	req := newRequest("GET", "/api/issues/"+issueID+"/wakeups", nil)
	req.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.ListIssueWakeups(rec, withURLParam(req, "id", issueID))
	if rec.Code != http.StatusOK {
		t.Fatalf("list wakeups %d: %s", rec.Code, rec.Body.String())
	}
	var rows []db.ListIssueWakeupsRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// pairFromRead splits the board's own read into the two halves and fails on any
// other shape: zero halves is the un-armed card this change exists to remove, and
// more than one of either is the duplicate-watch failure.
func pairFromRead(t *testing.T, rows []db.ListIssueWakeupsRow) (forward, mirror db.ListIssueWakeupsRow) {
	t.Helper()
	for _, row := range rows {
		switch {
		case slices.Contains(row.EventTypes, eventcontract.EventTaskCompleted):
			forward = row
		case slices.Contains(row.EventTypes, eventcontract.EventCommentCreated):
			mirror = row
		default:
			t.Fatalf("card carries a watcher this change did not arm: %+v", row)
		}
	}
	if !forward.ID.Valid || !mirror.ID.Valid {
		t.Fatalf("card carries %d watchers, want the forward and mirror pair", len(rows))
	}
	if len(rows) != 2 {
		t.Fatalf("card carries %d watchers, want exactly 2", len(rows))
	}
	return forward, mirror
}

func TestCreateAndAssignArmTheContinuationReviewPair(t *testing.T) {
	r := newReviewPairWorkspace(t, reviewerSetting)
	issueID := r.createCard(t, "born assigned to a coder", r.coder)

	forward, mirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(forward.AgentID) != r.reviewer {
		t.Fatalf("the created card wakes %s, not its reviewer", uuidToString(forward.AgentID))
	}
	if uuidToString(forward.FilterAgentID) != r.coder {
		t.Fatalf("the created card's forward watcher is not filtered to the assignee: %+v", forward.FilterAgentID)
	}
	if uuidToString(mirror.AgentID) != r.coder || uuidToString(mirror.FilterActorID) != r.reviewer {
		t.Fatalf("the created card's mirror watcher is not the assignee woken by the reviewer: %+v", mirror)
	}
	if forward.MaxFires.Int32 != 10 || mirror.MaxFires.Int32 != 200 {
		t.Fatalf("pair max_fires = %v/%v, want 10/200", forward.MaxFires, mirror.MaxFires)
	}
	// No expiry may ever be set on these rules: an armed pair that quietly stops
	// firing is the same failure as never arming one.
	if forward.ExpiresAt.Valid || mirror.ExpiresAt.Valid {
		t.Fatalf("armed pair carries an expiry: %v / %v", forward.ExpiresAt, mirror.ExpiresAt)
	}

	// Re-assignment moves the pair with the card instead of arming a second one.
	rec := httptest.NewRecorder()
	patch := newRequest("PATCH", "/api/issues/"+issueID, map[string]any{"assignee_type": "agent", "assignee_id": r.other})
	patch.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.UpdateIssue(rec, withURLParams(patch, "id", issueID))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-assign %d: %s", rec.Code, rec.Body.String())
	}
	newForward, newMirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(newForward.ID) != uuidToString(forward.ID) || uuidToString(newMirror.ID) != uuidToString(mirror.ID) {
		t.Fatal("re-assignment replaced the pair instead of re-pointing it")
	}
	if uuidToString(newForward.FilterAgentID) != r.other {
		t.Fatalf("after re-assignment the forward watcher still filters %s, not %s", uuidToString(newForward.FilterAgentID), r.other)
	}
	if uuidToString(newMirror.AgentID) != r.other {
		t.Fatalf("after re-assignment the mirror watcher still wakes %s, not %s", uuidToString(newMirror.AgentID), r.other)
	}
	if newMirror.ExpiresAt.Valid || newForward.ExpiresAt.Valid {
		t.Fatalf("re-assignment set an expiry on the pair: %v / %v", newForward.ExpiresAt, newMirror.ExpiresAt)
	}
}

func TestCreateArmsNoPairForAnExcludedAssignee(t *testing.T) {
	r := newReviewPairWorkspace(t, func(r reviewPairWorkspace) map[string]any {
		return map[string]any{
			service.WorkspaceSettingContinuationReviewReviewer: r.reviewer,
			service.WorkspaceSettingContinuationReviewExcluded: []string{r.coder},
		}
	})
	issueID := r.createCard(t, "assigned to a do-not-watch agent", r.coder)
	if rows := r.wakeups(t, issueID); len(rows) != 0 {
		t.Fatalf("an excluded assignee was armed with %d watchers: %+v", len(rows), rows)
	}
}
