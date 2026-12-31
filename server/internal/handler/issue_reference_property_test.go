package handler

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestIssueReferenceProperties(t *testing.T) {
	f := newPrivateProjectFixture(t)
	one := createTestProperty(t, map[string]any{"name": "Origin " + f.marker, "type": "issue"})
	many := createTestProperty(t, map[string]any{"name": "Related " + f.marker, "type": "multi_issue"})
	source := createIssueWithPropertyBody(t, map[string]any{
		"title":      "Reference source " + f.marker,
		"properties": map[string]any{one.ID: f.publicIssue, many.ID: []string{f.secretIssue, f.publicIssue, f.secretIssue}},
	})
	if source.Properties[one.ID] != f.publicIssue || !reflect.DeepEqual(source.Properties[many.ID], []any{f.secretIssue, f.publicIssue}) {
		t.Fatalf("unexpected properties: %v", source.Properties)
	}
	foreign := dbfx.Issue(t, "Other workspace", testutil.Cols{"workspace_id": createOtherTestWorkspace(t)})
	missing := uuid.NewString()
	lookup := func(user string, ids ...string) []IssueRefResponse {
		t.Helper()
		r := asUser(newRequest(http.MethodGet, "/api/issues/references?ids="+strings.Join(ids, ","), nil), user)
		res := testutil.Call(t, testHandler.ListIssueReferences, r).Want(http.StatusOK)
		var body struct {
			Issues []IssueRefResponse `json:"issues"`
		}
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Issues
	}
	if got := lookup(f.outsider, foreign, missing, f.publicIssue, f.secretIssue); len(got) != 1 || got[0].ID != f.publicIssue || got[0].Identifier == "" {
		t.Fatalf("unexpected visible references: %+v", got)
	}
	key := lookup(f.insider, f.secretIssue)[0].Identifier
	if got := lookup(f.outsideAdmin, key, f.publicIssue); len(got) != 1 || got[0].ID != f.publicIssue {
		t.Fatalf("hidden key returned: %+v", got)
	}
	if got := lookup(f.insider, strings.ToLower(key)); len(got) != 1 || got[0].ID != f.secretIssue {
		t.Fatalf("key lookup: %+v", got)
	}
	if _, err := testPool.Exec(t.Context(), "UPDATE issue SET title='New title' WHERE id=$1", f.secretIssue); err != nil {
		t.Fatal(err)
	}
	if got := lookup(f.insider, f.secretIssue); len(got) != 1 || got[0].Title != "New title" {
		t.Fatalf("renamed: %+v", got)
	}

	set := func(field string, value any, status int) {
		t.Helper()
		r := asUser(newRequest(http.MethodPut, "/api/issues/"+source.ID+"/properties/"+field, map[string]any{"value": value}), f.outsider)
		testutil.Call(t, testHandler.SetIssueProperty, withIssuePropertyParams(r, source.ID, field)).Want(status)
	}
	for _, id := range []string{foreign, missing, f.secretIssue} {
		set(one.ID, id, http.StatusBadRequest)
		body := map[string]any{"title": "Invalid reference " + uuid.NewString(), "properties": map[string]any{many.ID: []string{f.publicIssue, id}}}
		testutil.Call(t, testHandler.CreateIssue, asUser(newRequest(http.MethodPost, "/api/issues", body), f.outsider)).Want(http.StatusBadRequest)
		batch := map[string]any{"issue_ids": []string{source.ID}, "properties": map[string]any{"set": map[string]any{one.ID: id}}}
		testutil.Call(t, testHandler.BatchUpdateIssues, asUser(newRequest(http.MethodPost, "/api/issues/batch-update", batch), f.outsider)).Want(http.StatusBadRequest)
	}
	if got, _ := issuePropertyValue(t, source.ID, one.ID); got != f.publicIssue {
		t.Fatal("invalid writes changed the single reference")
	}
	other := dbfx.Issue(t, "Another issue")
	set(many.ID, []string{f.secretIssue, other}, http.StatusOK)
	set(many.ID, []string{f.publicIssue, other}, http.StatusOK)
	set(many.ID, []string{f.secretIssue, other}, http.StatusBadRequest)
	if _, err := testPool.Exec(t.Context(), testutil.DeleteIssueByID, other); err != nil {
		t.Fatal(err)
	}
	if got := lookup(f.insider, other); len(got) != 0 {
		t.Fatalf("deleted issue returned: %+v", got)
	}
	set(many.ID, []string{other}, http.StatusOK)
	set(many.ID, []string{f.publicIssue}, http.StatusOK)
	set(many.ID, []string{other}, http.StatusBadRequest)
	req := withIssuePropertyParams(newRequest(http.MethodDelete, "/api/issues/"+source.ID+"/properties/"+many.ID, nil), source.ID, many.ID)
	testutil.Call(t, testHandler.DeleteIssueProperty, req).Want(http.StatusOK)
	if _, ok := issuePropertyValue(t, source.ID, many.ID); ok {
		t.Fatal("reference not cleared")
	}
}

func TestIssueReferenceWriteFitsOneConnection(t *testing.T) {
	h := oneConnectionHandler(t)
	f := newPrivateProjectFixture(t)
	field := createTestProperty(t, map[string]any{"name": "Link " + f.marker, "type": "issue"})
	path := "/api/issues/" + f.publicIssue + "/properties/" + field.ID
	write := func(owner, originator string, want int) {
		t.Helper()
		agent := dbfx.Agent(t, "link-"+uuid.NewString()[:8], testRuntimeID, testutil.Cols{"owner_id": owner})
		task := dbfx.Task(t, agent, testutil.Cols{
			"runtime_id": testRuntimeID, "issue_id": f.publicIssue, "status": "running",
			"originator_user_id": originator, "accountable_user_id": originator,
		})
		req := asUser(newRequest(http.MethodPut, path, map[string]any{"value": f.secretIssue}), owner)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		testutil.Call(t, h.SetIssueProperty, withIssuePropertyParams(req, f.publicIssue, field.ID)).Want(want)
	}
	// Both the run originator and agent owner must see a newly added target.
	write(f.insider, f.outsider, http.StatusBadRequest)
	write(f.outsider, f.insider, http.StatusBadRequest)
	write(f.insider, testUserID, http.StatusOK)
	if got, _ := issuePropertyValue(t, f.publicIssue, field.ID); got != f.secretIssue {
		t.Fatalf("stored reference = %v, want %s", got, f.secretIssue)
	}
}

func TestIssueReferencesRespectGuestProjects(t *testing.T) {
	f := newGuestFixture(t)
	ids := strings.Join([]string{f.sharedIssue, f.otherIssue, f.secretIssue, f.looseIssue}, ",")
	r := guestRequest(t, testHandler.ListIssueReferences, f.guest, http.MethodGet, "/api/issues/references?ids="+ids, nil).Want(http.StatusOK)
	var result struct {
		Issues []IssueRefResponse `json:"issues"`
	}
	if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if len(result.Issues) != 1 || result.Issues[0].ID != f.sharedIssue {
		t.Fatalf("guest references: %+v", result.Issues)
	}
	field := createTestProperty(t, map[string]any{"name": "Link " + f.marker, "type": "issue"})
	path := "/api/issues/" + f.sharedIssue + "/properties/" + field.ID
	guestRequest(t, testHandler.SetIssueProperty, f.guest, http.MethodPut, path,
		map[string]any{"value": f.otherIssue}, "id", f.sharedIssue, "propertyId", field.ID).Want(http.StatusForbidden)
}
