package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func attachKeyLabel(issue, label string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues/"+issue+"/labels", map[string]any{"label_id": label})
	testHandler.AttachLabel(w, withURLParam(req, "id", issue))
	return w
}

func TestIssueLabelKeyReplacement(t *testing.T) {
	key := "area-" + uuid.NewString()[:8]
	a := createTestIssueLabel(t, key+"::web")
	b := createTestIssueLabel(t, key+"::server")
	plain := createTestIssueLabel(t, key)
	issue := createTestIssue(t, "Label replacement", "todo", "low")
	t.Cleanup(func() { deleteTestIssue(t, issue) })
	for _, id := range []string{plain, a, b, b} {
		if w := attachKeyLabel(issue, id); w.Code != 200 {
			t.Fatalf("attach: %d %s", w.Code, w.Body.String())
		}
	}
	if got := issueLabelSet(t, issue); len(got) != 2 || !got[plain] || !got[b] {
		t.Fatalf("expected plain and only new value, got %v", got)
	}
}

func TestIssueLabelKeyValidation(t *testing.T) {
	key := "type-" + uuid.NewString()[:8]
	for _, name := range []string{"::value", key + "::", key + ":::v", key + "::a::b", key + ":: v", "a,b::v", "two keys::v", "a::\u3000b"} {
		testutil.Call(t, testHandler.CreateLabel, newRequest("POST", "/api/labels", map[string]any{"name": name, "color": "123456"})).Want(400)
	}
	var skill LabelResponse
	testutil.Call(t, testHandler.CreateLabel, newRequest("POST", "/api/labels", map[string]any{"resource_type": "skill", "name": key + "::", "color": "123456"})).Want(201).JSON(&skill)
	t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteLabelByID, skill.ID) })
	a := createTestIssueLabel(t, key+"::a")
	b := createTestIssueLabel(t, strings.ToUpper(key)+"::b")
	title := "Invalid " + key
	testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{"title": title, "label_ids": []string{a, b}})).Want(400)
	if countIssuesWithTitle(t, title) != 0 {
		t.Fatal("invalid create persisted")
	}
	issue := dbfx.Issue(t, key)
	batch := func(want int, ids ...string) {
		t.Helper()
		status, _, raw := batchUpdate(t, map[string]any{"issue_ids": []string{issue}, "labels": map[string]any{"add": ids}})
		if status != want {
			t.Fatalf("batch: %d %s", status, raw)
		}
	}
	batch(200, a)
	batch(400, a, b)
	if got := issueLabelSet(t, issue); len(got) != 1 || !got[a] {
		t.Fatal(got)
	}
	batch(200, b, b)
	if got := issueLabelSet(t, issue); len(got) != 1 || !got[b] {
		t.Fatal(got)
	}
}

func renameKeyLabel(id, name string) int {
	w := httptest.NewRecorder()
	testHandler.UpdateLabel(w, withURLParam(newRequest("PATCH", "/api/labels/"+id, map[string]any{"name": name}), "id", id))
	return w.Code
}

func TestIssueLabelKeyHistoryAndRename(t *testing.T) {
	key := "stage-" + uuid.NewString()[:8]
	a := createTestIssueLabel(t, key+"::a")
	b := createTestIssueLabel(t, key+"::b")
	plain := createTestIssueLabel(t, key)
	issue := dbfx.Issue(t, key)
	if _, err := testPool.Exec(t.Context(), "INSERT INTO issue_to_label(issue_id,label_id) VALUES($1,$2),($1,$3)", issue, a, b); err != nil {
		t.Fatal(err)
	}
	if w := attachKeyLabel(issue, plain); w.Code != 200 || len(issueLabelSet(t, issue)) != 3 {
		t.Fatal("unrelated edit cleaned up historical assignments")
	}
	if renameKeyLabel(plain, key+"::") != 400 || renameKeyLabel(plain, key+"::c") != 409 {
		t.Fatal("invalid or conflicting rename accepted")
	}
	var name string
	if err := testPool.QueryRow(t.Context(), "SELECT name FROM issue_label WHERE id=$1", plain).Scan(&name); err != nil || name != key {
		t.Fatalf("failed rename persisted: %q %v", name, err)
	}
	if renameKeyLabel(plain, "new-"+key+"::yes") != 200 {
		t.Fatal("safe rename rejected")
	}
	if w := attachKeyLabel(issue, b); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if got := issueLabelSet(t, issue); len(got) != 2 || !got[b] || !got[plain] {
		t.Fatal(got)
	}
}

func TestIssueLabelKeyConcurrent(t *testing.T) {
	key := "area-" + uuid.NewString()[:8]
	issue := dbfx.Issue(t, key)
	a := createTestIssueLabel(t, key+"::web")
	b := createTestIssueLabel(t, key+"::server")
	start := make(chan struct{})
	results := make(chan int, 8)
	for _, id := range []string{a, b, a, b, a, b, a, b} {
		go func() { <-start; results <- attachKeyLabel(issue, id).Code }()
	}
	close(start)
	for range 8 {
		if code := <-results; code != 200 {
			t.Errorf("concurrent attach returned %d", code)
		}
	}
	if got := issueLabelSet(t, issue); len(got) != 1 || (!got[a] && !got[b]) {
		t.Fatalf("concurrent assignments: %v", got)
	}
	var adds, removes int
	if err := testPool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE action='label_added'),count(*) FILTER (WHERE action='label_removed') FROM activity_log WHERE issue_id=$1 AND actor_id=$2`, issue, testUserID).Scan(&adds, &removes); err != nil || adds != removes+1 {
		t.Fatalf("audit adds=%d removes=%d err=%v", adds, removes, err)
	}
}

func TestIssueLabelKeyConcurrentRenames(t *testing.T) {
	key := "area-" + uuid.NewString()[:8]
	issue := dbfx.Issue(t, key)
	a, b := createTestIssueLabel(t, key+"-a"), createTestIssueLabel(t, key+"-b")
	for _, id := range []string{a, b} {
		if w := attachKeyLabel(issue, id); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	start := make(chan struct{})
	results := make(chan int, 2)
	for id, name := range map[string]string{a: key + "::api", b: key + "::web"} {
		go func() { <-start; results <- renameKeyLabel(id, name) }()
	}
	close(start)
	first, second := <-results, <-results
	if !(first == 200 && second == 409 || first == 409 && second == 200) {
		t.Fatalf("rename responses: %d and %d", first, second)
	}
	if got := issueLabelSet(t, issue); len(got) != 2 {
		t.Fatalf("rename removed links: %v", got)
	}
}

func TestIssueLabelKeyConcurrentRenameAndAttach(t *testing.T) {
	key := "area-" + uuid.NewString()[:8]
	issue := dbfx.Issue(t, key)
	a, b := createTestIssueLabel(t, key), createTestIssueLabel(t, key+"::web")
	if w := attachKeyLabel(issue, a); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	start := make(chan struct{})
	rename, attach := make(chan int, 1), make(chan int, 1)
	go func() { <-start; rename <- renameKeyLabel(a, key+"::api") }()
	go func() { <-start; attach <- attachKeyLabel(issue, b).Code }()
	close(start)
	r, w := <-rename, <-attach
	// A successful rename must be followed by replacement. If the attach
	// won, the rename must preserve the plain label and reject the conflict.
	got := issueLabelSet(t, issue)
	if w != 200 || (r != 200 && r != 409) || !got[b] || got[a] != (r == 409) {
		t.Fatalf("rename=%d attach=%d labels=%v", r, w, got)
	}
}

// Inject a failure after the old link and its removal activity were written.
type failLabelAddStarter struct{ txStarter }

func (s failLabelAddStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.txStarter.Begin(ctx)
	return failLabelAddTx{tx}, err
}

type failLabelAddTx struct{ pgx.Tx }

func (tx failLabelAddTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "CreateActivity") && args[4] == "label_added" {
		return tx.Tx.QueryRow(ctx, "SELECT 1/0")
	}
	return tx.Tx.QueryRow(ctx, sql, args...)
}

func TestIssueLabelKeyRollback(t *testing.T) {
	key := "area-" + uuid.NewString()[:8]
	issue := dbfx.Issue(t, key)
	a := createTestIssueLabel(t, key+"::a")
	b := createTestIssueLabel(t, key+"::b")
	if w := attachKeyLabel(issue, a); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	h := *testHandler
	h.TxStarter = failLabelAddStarter{h.TxStarter}
	req := withURLParam(newRequest("POST", "/api/issues/"+issue+"/labels", map[string]any{"label_id": b}), "id", issue)
	testutil.Call(t, h.AttachLabel, req).Want(500)
	var batch batchUpdateTestResponse
	testutil.Call(t, h.BatchUpdateIssues, newRequest("POST", "/api/issues/batch-update", map[string]any{
		"issue_ids": []string{issue}, "updates": map[string]any{"title": "should roll back"},
		"labels": map[string]any{"add": []string{b}},
	})).Want(200).JSON(&batch)
	if resultFor(t, batch, issue).Code != "write_failed" {
		t.Fatalf("batch did not report failure: %+v", batch)
	}
	if got := issueLabelSet(t, issue); len(got) != 1 || !got[a] {
		t.Fatal(got)
	}
	var revision, count int
	var title string
	if err := testPool.QueryRow(t.Context(), `SELECT title,revision,(SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action LIKE 'label_%') FROM issue WHERE id=$1`, issue).Scan(&title, &revision, &count); err != nil || title != key || revision != 2 || count != 1 {
		t.Fatalf("revision=%d audit=%d err=%v", revision, count, err)
	}
}

func TestIssueLabelKeyFilters(t *testing.T) {
	key := "type-" + uuid.NewString()[:8]
	token := key + "::"
	issue := dbfx.Issue(t, key)
	a := createTestIssueLabel(t, strings.ToUpper(key)+"::a")
	if w := attachKeyLabel(issue, a); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	view, status, body := createIssueViewForTest(t, map[string]any{"name": key, "scope_type": "workspace", "visibility": "workspace", "query": map[string]any{"labelFilters": []string{token}}})
	if status != 201 {
		t.Fatalf("view: %d %s", status, body)
	}
	b := createTestIssueLabel(t, token+"b")
	second := dbfx.Issue(t, key+" second")
	if w := attachKeyLabel(second, b); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var page issueViewIssuesResponse
	listIssueViewIssuesForTest(t, testUserID, view.ID, "limit=10").Want(200).JSON(&page)
	if got := issueViewIssueTitles(page); len(got) != 2 {
		t.Fatalf("saved view missed new key member: %v", got)
	}
	fixture := map[string]struct{}{issue: {}, second: {}}
	if got := issueTableFixtureRows(t, fixture, issueTableFiltersRequest{LabelIDs: []string{a}}); len(got) != 1 || got[0] != issue {
		t.Fatal(got)
	}
	tree := &issueTableFilterNode{Match: "all", Children: []issueTableFilterNode{{Field: "label_ids", Values: rawValues(a, token)}}}
	if got := issueTableFixtureRows(t, fixture, issueTableFiltersRequest{Advanced: tree}); len(got) != 2 {
		t.Fatal(got)
	}
	var list struct{ Total int }
	testutil.Call(t, testHandler.ListIssues, newRequest("GET", "/api/issues?workspace_id="+testWorkspaceID+"&label_ids="+token, nil)).Want(200).JSON(&list)
	if list.Total != 2 {
		t.Fatalf("list count: %d", list.Total)
	}
	var grouped GroupedIssuesResponse
	testutil.Call(t, testHandler.ListGroupedIssues, newRequest("GET", "/api/issues/grouped?workspace_id="+testWorkspaceID+"&label_ids="+token, nil)).Want(200).JSON(&grouped)
	if len(grouped.Groups) != 1 || grouped.Groups[0].Total != 2 {
		t.Fatalf("wrong grouped result: %+v", grouped.Groups)
	}
	var facets issueTableFacetsResponse
	testutil.Call(t, testHandler.ListIssueTableFacets, newRequest("POST", "/api/issues/table/facets", issueTableFacetsRequest{
		Query: issueTableQuerySpec{Scope: issueTableScope{Kind: "workspace"}}, Facets: []issueTableFacetSpec{{Kind: "label"}},
	})).Want(200).JSON(&facets)
	for _, v := range facets.Facets[0].Values {
		if v.Key == token && v.Count == 2 {
			return
		}
	}
	t.Fatalf("missing key facet: %v", facets)
}
