package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func withIntentsV1Flag(t *testing.T, enabled bool) {
	t.Helper()
	withFeatureFlag(t, testHandler, featureflags.IntentsV1, enabled)
}

func createTestIntent(t *testing.T, body map[string]any) IntentResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.CreateIntent(w, newRequest(http.MethodPost, "/api/intents", body))
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateIntent: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var created IntentResponse
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode intent: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM issue_intent WHERE intent_id = $1`, created.ID)
		testPool.Exec(ctx, `DELETE FROM intent_event WHERE intent_id = $1`, created.ID)
		testPool.Exec(ctx, `DELETE FROM intent WHERE id = $1`, created.ID)
	})
	return created
}

func patchIntent(t *testing.T, id string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequest(http.MethodPatch, "/api/intents/"+id, body), "id", id)
	testHandler.UpdateIntent(w, req)
	return w
}

func setIssueIntentForTest(t *testing.T, issueID string, intentID any) IssueIntentResponse {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequest(http.MethodPut, "/api/issues/"+issueID+"/intent", map[string]any{"intent_id": intentID}), "id", issueID)
	testHandler.SetIssueIntent(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("SetIssueIntent: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp IssueIntentResponse
	json.NewDecoder(w.Body).Decode(&resp)
	return resp
}

func getIssueIntentForTest(t *testing.T, issueID string) IssueIntentResponse {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/intent", nil), "id", issueID)
	testHandler.GetIssueIntent(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GetIssueIntent: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp IssueIntentResponse
	json.NewDecoder(w.Body).Decode(&resp)
	return resp
}

func TestIntentRoutesAreHiddenWithoutTheFlag(t *testing.T) {
	withIntentsV1Flag(t, false)
	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"list":      testHandler.ListIntents,
		"create":    testHandler.CreateIntent,
		"war-table": testHandler.GetIntentWarTable,
	} {
		w := httptest.NewRecorder()
		call(w, newRequest(http.MethodGet, "/api/intents", map[string]any{"title": "x"}))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: expected 404 while intents_v1 is off, got %d", name, w.Code)
		}
	}
	issueID := dbfx.Issue(t, "flag off issue")
	w := httptest.NewRecorder()
	testHandler.SetIssueIntent(w, withURLParam(newRequest(http.MethodPut, "/", map[string]any{"intent_id": nil}), "id", issueID))
	if w.Code != http.StatusNotFound {
		t.Errorf("set issue intent: expected 404 while intents_v1 is off, got %d", w.Code)
	}
}

func TestIntentCRUDAndValidation(t *testing.T) {
	withIntentsV1Flag(t, true)

	parent := createTestIntent(t, map[string]any{
		"title":       "Checkout converts on mobile",
		"measure":     "Mobile checkout conversion at 3% for four weeks",
		"owner_id":    testUserID,
		"target_date": "2027-03-31",
	})
	if parent.Status != "on_track" || parent.OwnerID == nil || *parent.OwnerID != testUserID ||
		parent.TargetDate == nil || *parent.TargetDate != "2027-03-31" || parent.CreatedByType != "member" {
		t.Fatalf("unexpected created intent: %+v", parent)
	}

	for name, body := range map[string]map[string]any{
		"empty title":    {"title": "  "},
		"two-line title": {"title": "one\ntwo"},
		"bad status":     {"title": "ok", "status": "done"},
		"stranger owner": {"title": "ok", "owner_id": uuid.NewString()},
		"bad date":       {"title": "ok", "target_date": "next week"},
		"missing parent": {"title": "ok", "parent_intent_id": uuid.NewString()},
	} {
		w := httptest.NewRecorder()
		testHandler.CreateIntent(w, newRequest(http.MethodPost, "/api/intents", body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d: %s", name, w.Code, w.Body.String())
		}
	}

	child := createTestIntent(t, map[string]any{"title": "Payment step loads fast", "parent_intent_id": parent.ID})
	if child.ParentIntentID == nil || *child.ParentIntentID != parent.ID {
		t.Fatalf("child parent not set: %+v", child)
	}

	// A parent below the intent itself would make a loop.
	if w := patchIntent(t, parent.ID, map[string]any{"parent_intent_id": child.ID}); w.Code != http.StatusBadRequest {
		t.Fatalf("cycle: expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if w := patchIntent(t, parent.ID, map[string]any{"parent_intent_id": parent.ID}); w.Code != http.StatusBadRequest {
		t.Fatalf("self parent: expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if w := patchIntent(t, parent.ID, map[string]any{"colour": "red"}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: expected 400, got %d", w.Code)
	}

	time.Sleep(10 * time.Millisecond)
	w := patchIntent(t, parent.ID, map[string]any{"status": "at_risk", "owner_id": nil, "measure": "Conversion at 3%"})
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateIntent: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var updated IntentResponse
	json.NewDecoder(w.Body).Decode(&updated)
	if updated.Status != "at_risk" || updated.OwnerID != nil || updated.Measure != "Conversion at 3%" || updated.TargetDate == nil {
		t.Fatalf("unexpected update: %+v", updated)
	}
	// Responses carry seconds; compare the stored instants.
	var changedAt time.Time
	dbfx.QueryRow(t, `SELECT status_changed_at FROM intent WHERE id = $1 AND status_changed_at > created_at`, parent.ID).Scan(&changedAt)
	if changedAt.IsZero() {
		t.Fatalf("status_changed_at did not move with the status")
	}
	// The same status again leaves status_changed_at alone.
	patchIntent(t, parent.ID, map[string]any{"status": "at_risk"})
	var again time.Time
	dbfx.QueryRow(t, `SELECT status_changed_at FROM intent WHERE id = $1`, parent.ID).Scan(&again)
	if !again.Equal(changedAt) {
		t.Fatalf("status_changed_at moved without a status change: %s -> %s", changedAt, again)
	}
	if n := dbfx.Count(t, `SELECT COUNT(*) FROM intent_event WHERE intent_id = $1 AND kind = 'status_changed' AND from_status = 'on_track' AND to_status = 'at_risk'`, parent.ID); n != 1 {
		t.Fatalf("expected one status_changed event, got %d", n)
	}

	// Another workspace's id is not found here.
	otherWS := dbfx.Workspace(t, "Intent other ws", "intent-other-"+uuid.NewString()[:8])
	foreign := dbfx.Insert(t, "intent", testutil.Cols{
		"workspace_id": otherWS, "title": "Not yours", "created_by_type": "member", "created_by_id": testUserID,
	})
	gw := httptest.NewRecorder()
	testHandler.GetIntent(gw, withURLParam(newRequest(http.MethodGet, "/", nil), "id", foreign))
	if gw.Code != http.StatusNotFound {
		t.Fatalf("foreign intent: expected 404, got %d", gw.Code)
	}

	lw := httptest.NewRecorder()
	testHandler.ListIntents(lw, newRequest(http.MethodGet, "/api/intents", nil))
	var list struct {
		Intents []IntentResponse `json:"intents"`
	}
	json.NewDecoder(lw.Body).Decode(&list)
	seen := map[string]bool{}
	for _, it := range list.Intents {
		seen[it.ID] = true
		if it.ID == foreign {
			t.Fatalf("list leaked another workspace's intent")
		}
	}
	if !seen[parent.ID] || !seen[child.ID] {
		t.Fatalf("list misses created intents: %+v", list.Intents)
	}

	// Deleting the parent moves the child to the top level.
	dw := httptest.NewRecorder()
	testHandler.DeleteIntent(dw, withURLParam(newRequest(http.MethodDelete, "/", nil), "id", parent.ID))
	if dw.Code != http.StatusNoContent {
		t.Fatalf("DeleteIntent: expected 204, got %d: %s", dw.Code, dw.Body.String())
	}
	var childParent *string
	dbfx.QueryRow(t, `SELECT parent_intent_id::text FROM intent WHERE id = $1`, child.ID).Scan(&childParent)
	if childParent != nil {
		t.Fatalf("child kept a deleted parent: %v", *childParent)
	}
	if n := dbfx.Count(t, `SELECT COUNT(*) FROM intent_event WHERE intent_id = $1`, parent.ID); n != 0 {
		t.Fatalf("deleted intent kept %d events", n)
	}
}

func TestIssueIntentInheritanceAndCleanup(t *testing.T) {
	withIntentsV1Flag(t, true)
	a := createTestIntent(t, map[string]any{"title": "Intent A"})
	b := createTestIntent(t, map[string]any{"title": "Intent B"})

	parent := dbfx.Issue(t, "parent issue")
	child := dbfx.Issue(t, "child issue", testutil.Cols{"parent_issue_id": parent})
	grandchild := dbfx.Issue(t, "grandchild issue", testutil.Cols{"parent_issue_id": child})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM issue_intent WHERE issue_id = ANY($1::uuid[])`, []string{parent, child, grandchild})
	})

	if got := getIssueIntentForTest(t, grandchild); got.IntentID != nil {
		t.Fatalf("no intent yet, got %+v", got)
	}
	if got := setIssueIntentForTest(t, parent, a.ID); got.IntentID == nil || *got.IntentID != a.ID || !got.Explicit {
		t.Fatalf("set parent: %+v", got)
	}
	got := getIssueIntentForTest(t, grandchild)
	if got.IntentID == nil || *got.IntentID != a.ID || got.Explicit || got.InheritedFromIssueID == nil || *got.InheritedFromIssueID != parent {
		t.Fatalf("grandchild should inherit A from the parent: %+v", got)
	}
	setIssueIntentForTest(t, child, b.ID)
	got = getIssueIntentForTest(t, grandchild)
	if got.IntentID == nil || *got.IntentID != b.ID || *got.InheritedFromIssueID != child {
		t.Fatalf("grandchild should inherit B from the child: %+v", got)
	}
	setIssueIntentForTest(t, child, nil)
	got = getIssueIntentForTest(t, grandchild)
	if got.IntentID == nil || *got.IntentID != a.ID {
		t.Fatalf("clearing the child should fall back to A: %+v", got)
	}

	// A missing intent is refused.
	w := httptest.NewRecorder()
	testHandler.SetIssueIntent(w, withURLParam(newRequest(http.MethodPut, "/", map[string]any{"intent_id": uuid.NewString()}), "id", child))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown intent: expected 404, got %d", w.Code)
	}

	// Deleting the issue removes its link; deleting the intent removes the rest.
	setIssueIntentForTest(t, grandchild, b.ID)
	if err := testHandler.Queries.DeleteIssue(context.Background(), db.DeleteIssueParams{
		ID: util.MustParseUUID(grandchild), WorkspaceID: util.MustParseUUID(testWorkspaceID),
	}); err != nil {
		t.Fatalf("DeleteIssue: %v", err)
	}
	if n := dbfx.Count(t, `SELECT COUNT(*) FROM issue_intent WHERE issue_id = $1`, grandchild); n != 0 {
		t.Fatalf("issue delete left %d issue_intent rows", n)
	}
	dw := httptest.NewRecorder()
	testHandler.DeleteIntent(dw, withURLParam(newRequest(http.MethodDelete, "/", nil), "id", a.ID))
	if dw.Code != http.StatusNoContent {
		t.Fatalf("DeleteIntent: %d %s", dw.Code, dw.Body.String())
	}
	if n := dbfx.Count(t, `SELECT COUNT(*) FROM issue_intent WHERE intent_id = $1`, a.ID); n != 0 {
		t.Fatalf("intent delete left %d issue_intent rows", n)
	}
	if got := getIssueIntentForTest(t, child); got.IntentID != nil {
		t.Fatalf("child should have no intent after A is deleted: %+v", got)
	}
}

func TestIntentWarTableAndDetail(t *testing.T) {
	withIntentsV1Flag(t, true)
	ctx := context.Background()
	intent := createTestIntent(t, map[string]any{"title": "Docs answer every setup question", "measure": "No setup questions in support for a month"})

	otherUser := dbfx.User(t, "Intent Reviewer", "intent-reviewer-"+uuid.NewString()[:8]+"@example.com")
	dbfx.Member(t, testWorkspaceID, otherUser, "member")

	todo := dbfx.Issue(t, "Write the install page")
	working := dbfx.Issue(t, "Record the setup video", testutil.Cols{"status": "in_progress"})
	sub := dbfx.Issue(t, "Cut the intro", testutil.Cols{"status": "in_progress", "parent_issue_id": working})
	review := dbfx.Issue(t, "Proofread the FAQ", testutil.Cols{"status": "in_review", "assignee_type": "member", "assignee_id": testUserID})
	blocked := dbfx.Issue(t, "Pick a docs host", testutil.Cols{"status": "blocked", "assignee_type": "member", "assignee_id": otherUser})
	doneNow := dbfx.Issue(t, "Fix broken links", testutil.Cols{"status": "done"})
	doneOld := dbfx.Issue(t, "Old cleanup", testutil.Cols{
		"status": "done", "created_at": testutil.Raw("now() - interval '20 days'"), "updated_at": testutil.Raw("now() - interval '20 days'"),
	})
	cancelled := dbfx.Issue(t, "Dropped idea", testutil.Cols{"status": "cancelled"})
	loose := dbfx.Issue(t, "Issue with no intent")
	all := []string{todo, working, review, blocked, doneNow, doneOld, cancelled}
	for _, id := range all {
		setIssueIntentForTest(t, id, intent.ID)
	}
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM issue_intent WHERE issue_id = ANY($1::uuid[])`, all)
		testPool.Exec(ctx, `DELETE FROM activity_log WHERE issue_id = ANY($1::uuid[])`, append(all, sub, loose))
	})

	dbfx.Exec(t, `INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
		VALUES ($1, $2, 'member', $3, 'status_changed', '{"from":"in_progress","to":"in_review"}', now() - interval '4 days')`,
		testWorkspaceID, review, testUserID)
	dbfx.Exec(t, `INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
		VALUES ($1, $2, 'member', $3, 'status_changed', '{"from":"in_review","to":"done"}', now() - interval '30 minutes')`,
		testWorkspaceID, doneNow, testUserID)
	dbfx.Comment(t, review, "**Review needed**: check the FAQ wording", testutil.Cols{"created_at": testutil.Raw("now() - interval '2 hours'")})
	dbfx.Comment(t, blocked, "Decision needed: which host do we use?", testutil.Cols{"created_at": testutil.Raw("now() - interval '1 hour'")})

	runtime := dbfx.Runtime(t, "intent war table runtime")
	agent := dbfx.Agent(t, "intent war table agent", runtime)
	stalledTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": sub, "status": "running", "started_at": testutil.Raw("now() - interval '2 hours'"), "runtime_id": runtime})
	dbfx.Task(t, agent, testutil.Cols{"issue_id": todo, "status": "queued", "runtime_id": runtime})
	dbfx.Insert(t, "task_usage", testutil.Cols{"task_id": stalledTask, "provider": "test", "model": "test-model", "input_tokens": 1000, "output_tokens": 200})

	w := httptest.NewRecorder()
	testHandler.GetIntentWarTable(w, newRequest(http.MethodGet, "/api/intents/war-table", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("war table: %d %s", w.Code, w.Body.String())
	}
	var table WarTableResponse
	json.NewDecoder(w.Body).Decode(&table)
	var card *WarTableCard
	for i := range table.Intents {
		if table.Intents[i].Intent != nil && table.Intents[i].Intent.ID == intent.ID {
			card = &table.Intents[i]
		}
	}
	if card == nil {
		t.Fatalf("war table misses the intent")
	}
	want := WarTableCounts{Todo: 1, InProgress: 2, InReview: 1, Blocked: 1, Done7d: 1, Open: 5}
	if card.Counts != want {
		t.Fatalf("counts: got %+v, want %+v", card.Counts, want)
	}
	if card.Stuck != (WarTableStuck{Blocked: 1, StalledRuns: 1, StaleReviews: 1}) {
		t.Fatalf("stuck: %+v", card.Stuck)
	}
	if len(card.Waiting) != 2 || card.Waiting[0].IssueID != review || card.Waiting[0].Kind != "review" || !card.Waiting[0].ForViewer ||
		card.Waiting[1].IssueID != blocked || card.Waiting[1].Kind != "decision" || card.Waiting[1].ForViewer {
		t.Fatalf("waiting (viewer first): %+v", card.Waiting)
	}
	if len(card.ActiveRuns) != 2 {
		t.Fatalf("active runs: %+v", card.ActiveRuns)
	}
	stalled := 0
	for _, run := range card.ActiveRuns {
		if run.Stalled {
			stalled++
			if run.IssueID != sub || run.AgentID != agent {
				t.Fatalf("wrong stalled run: %+v", run)
			}
		}
	}
	if stalled != 1 {
		t.Fatalf("expected one stalled run, got %d", stalled)
	}
	if card.LastMovement == nil || card.LastMovement.Kind != "done" || card.LastMovement.IssueID != doneNow {
		t.Fatalf("last movement should be the done half an hour ago beating the older hand-backs: %+v", card.LastMovement)
	}
	if card.Tokens7d == nil || *card.Tokens7d != 1200 {
		t.Fatalf("tokens: %v", card.Tokens7d)
	}
	foundLoose := false
	dw := httptest.NewRecorder()
	testHandler.GetIntentDetail(dw, withURLParam(newRequest(http.MethodGet, "/", nil), "id", "unassigned"))
	var unassigned IntentDetailResponse
	json.NewDecoder(dw.Body).Decode(&unassigned)
	for _, is := range unassigned.Issues {
		if is.ID == loose {
			foundLoose = true
		}
		if is.ID == todo || is.ID == sub {
			t.Fatalf("an issue with an intent (own or inherited) is in the unassigned bucket: %+v", is)
		}
	}
	if !foundLoose || unassigned.Intent != nil {
		t.Fatalf("unassigned detail should list the loose issue and no intent")
	}

	dw = httptest.NewRecorder()
	testHandler.GetIntentDetail(dw, withURLParam(newRequest(http.MethodGet, "/", nil), "id", intent.ID))
	if dw.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", dw.Code, dw.Body.String())
	}
	var detail IntentDetailResponse
	json.NewDecoder(dw.Body).Decode(&detail)
	if len(detail.Issues) != 6 {
		t.Fatalf("detail issues (5 open + 1 done this week): %+v", detail.Issues)
	}
	kinds := map[string]bool{}
	for _, e := range detail.Timeline {
		kinds[e.Kind] = true
	}
	for _, k := range []string{"intent_created", "handback", "done", "in_review"} {
		if !kinds[k] {
			t.Errorf("timeline misses %s: %+v", k, detail.Timeline)
		}
	}
	if len(detail.Decisions) != 1 || detail.Decisions[0].IssueID != blocked || !detail.Decisions[0].Open {
		t.Fatalf("decisions: %+v", detail.Decisions)
	}
}
