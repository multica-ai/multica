package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Pin the legacy category grouping API retained for installed clients.
// Current Board/List/Swimlane status grouping uses exact status keys.
func seedStatusCategoryFixture(t *testing.T) (projectID, customKey string) {
	t.Helper()
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	customKey = fmt.Sprintf("qa_%d", suffix)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title)
		VALUES ($1, $2)
		RETURNING id
	`, testWorkspaceID, fmt.Sprintf("Status category %d", suffix)).Scan(&projectID); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO issue_status (workspace_id, key, name, description, category, color, position)
		VALUES ($1, $2, 'QA', '', 'started', '#ff0000', 1)
	`, testWorkspaceID, customKey); err != nil {
		t.Fatalf("create custom status: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), testutil.DeleteIssuesWhere(`project_id = $1`), projectID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_status WHERE workspace_id = $1 AND key = $2`, testWorkspaceID, customKey)
	})

	var firstNumber int
	if err := testPool.QueryRow(ctx, `
		UPDATE workspace
		SET issue_counter = GREATEST(
			issue_counter,
			(SELECT COALESCE(MAX(number), 0) FROM issue WHERE workspace_id = $1)
		) + 4
		WHERE id = $1
		RETURNING issue_counter - 3
	`, testWorkspaceID).Scan(&firstNumber); err != nil {
		t.Fatalf("reserve issue numbers: %v", err)
	}
	// Two on the custom status, one on a built-in in the same category, one elsewhere.
	if _, err := testPool.Exec(ctx, `
		INSERT INTO issue (workspace_id, title, status, priority, creator_type, creator_id, position, number, project_id)
		VALUES
			($1, 'cat-a', $2,           'none', 'member', $3, 1, $4,     $5),
			($1, 'cat-b', $2,           'none', 'member', $3, 2, $4 + 1, $5),
			($1, 'cat-c', 'in_review',  'none', 'member', $3, 3, $4 + 2, $5),
			($1, 'cat-d', 'todo',       'none', 'member', $3, 4, $4 + 3, $5)
	`, testWorkspaceID, customKey, testUserID, firstNumber, projectID); err != nil {
		t.Fatalf("seed issues: %v", err)
	}
	return projectID, customKey
}

func statusCategoryQuery(projectID string) issueTableQuerySpec {
	return issueTableQuerySpec{
		Scope:   issueTableScope{Kind: "project", ProjectID: projectID},
		Filters: issueTableFiltersRequest{},
		Sort:    issueTableSortRequest{Field: "title", Direction: "asc"},
	}
}

func TestIssueTableAcceptsLegacyLifecycleGroupInputs(t *testing.T) {
	projectID, _ := seedStatusCategoryFixture(t)
	legacyKey := "status_category:in_review"
	w := httptest.NewRecorder()
	testHandler.ListIssueTableRows(w, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
		Query: statusCategoryQuery(projectID), Group: issueTableGroupSpec{Kind: "status_category", CategoryFormat: "lifecycle"},
		GroupKey: &legacyKey, Page: issueTablePageRequest{Limit: 50},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("legacy rows: %d %s", w.Code, w.Body.String())
	}
	var rows issueTableRowsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows.Rows) != 3 {
		t.Fatalf("legacy started rows = %d, want 3", len(rows.Rows))
	}

	// Distinct old categories combine, but an actually duplicated input is still
	// rejected by the existing validation contract.
	w = httptest.NewRecorder()
	group, ok := testHandler.resolveIssueTableGroup(w, newRequest(http.MethodPost, "/api/issues/table/groups", nil), parseUUID(testWorkspaceID), issueTableGroupSpec{
		Kind: "compound", Primary: "project", Secondary: "status_category", CategoryFormat: "lifecycle",
		SecondaryValues: []string{"in_progress", "in_review", "blocked"},
	}, false)
	if !ok {
		t.Fatalf("legacy compound: %d %s", w.Code, w.Body.String())
	}
	if len(group.secondaryValues) != 1 || group.secondaryValues[0] != "started" {
		t.Fatalf("normalized secondary values = %v", group.secondaryValues)
	}
	key := compoundCellGroupKey("project:"+projectID, "in_review", true)
	if _, ok := group.predicate(w, key, func(any) string { return "$2" }); !ok {
		t.Fatalf("legacy compound key rejected: %s", w.Body.String())
	}
}

func TestIssueTableStatusCategoryGroupsFoldCustomStatuses(t *testing.T) {
	projectID, _ := seedStatusCategoryFixture(t)

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{Kind: "status_category", CategoryFormat: "lifecycle"},
		Page:  issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d: %s", w.Code, w.Body.String())
	}
	var groups issueTableGroupsResponse
	if err := json.NewDecoder(w.Body).Decode(&groups); err != nil {
		t.Fatalf("decode groups: %v", err)
	}

	counts := map[string]int64{}
	for _, group := range groups.Groups {
		counts[group.Key] = group.Count
		// A custom status must never surface a column of its own.
		if group.Key != statusCategoryGroupKey(group.Value.Status) {
			t.Fatalf("group %q is not a category column: %#v", group.Key, group.Value)
		}
	}
	if got := counts[statusCategoryGroupKey("started")]; got != 3 {
		t.Fatalf("started category count = %d, want 3 (2 custom + 1 built-in): %#v", got, counts)
	}
	if got := counts[statusCategoryGroupKey("unstarted")]; got != 1 {
		t.Fatalf("unstarted category count = %d, want 1: %#v", got, counts)
	}
	if groups.Total != 4 {
		t.Fatalf("total = %d, want 4", groups.Total)
	}
}

func TestIssueTableStatusCategoryRowsReturnCustomStatusIssues(t *testing.T) {
	projectID, customKey := seedStatusCategoryFixture(t)

	groupKey := statusCategoryGroupKey("started")
	w := httptest.NewRecorder()
	testHandler.ListIssueTableRows(w, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
		Query:    statusCategoryQuery(projectID),
		Group:    issueTableGroupSpec{Kind: "status_category", CategoryFormat: "lifecycle"},
		GroupKey: &groupKey,
		Page:     issueTablePageRequest{Limit: 50},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("rows status = %d: %s", w.Code, w.Body.String())
	}
	var rows issueTableRowsResponse
	if err := json.NewDecoder(w.Body).Decode(&rows); err != nil {
		t.Fatalf("decode rows: %v", err)
	}

	byStatus := map[string]int{}
	for _, row := range rows.Rows {
		byStatus[row.Issue.Status]++
	}
	// The regression: paging the in_review column by concrete key returned only
	// the built-in row, so both QA cards vanished from the board.
	if byStatus[customKey] != 2 {
		t.Fatalf("custom-status rows = %d, want 2: %#v", byStatus[customKey], byStatus)
	}
	if byStatus["in_review"] != 1 {
		t.Fatalf("built-in rows = %d, want 1: %#v", byStatus["in_review"], byStatus)
	}
	if len(rows.Rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows.Rows))
	}
	// Every row carries its category, so the client can render the column
	// without a second catalog round-trip.
	for _, row := range rows.Rows {
		if row.Issue.StatusCategory != issuestatus.WireCategory(row.Issue.Status, "started") {
			t.Fatalf("row %q status_category = %q, want started", row.Issue.Title, row.Issue.StatusCategory)
		}
	}
}

func TestIssueTableCompoundStatusCategoryCellsFoldCustomStatuses(t *testing.T) {
	projectID, customKey := seedStatusCategoryFixture(t)

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{
			Kind:      "compound",
			Primary:   "project",
			Secondary: "status_category", CategoryFormat: "lifecycle",
		},
		Page: issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d: %s", w.Code, w.Body.String())
	}
	var groups issueTableGroupsResponse
	if err := json.NewDecoder(w.Body).Decode(&groups); err != nil {
		t.Fatalf("decode groups: %v", err)
	}
	if len(groups.Groups) != 1 {
		t.Fatalf("groups = %d, want 1 project lane", len(groups.Groups))
	}

	cells := map[string]int64{}
	for _, cell := range groups.Groups[0].SecondaryGroups {
		cells[cell.Value.Status] = cell.Count
	}
	// Swimlane cells are categories too: 2 QA + 1 In Review in one cell, and no
	// cell keyed by the custom status.
	if cells["started"] != 3 {
		t.Fatalf("started cell = %d, want 3: %#v", cells["started"], cells)
	}
	if _, exists := cells[customKey]; exists {
		t.Fatalf("custom status got its own swimlane cell: %#v", cells)
	}

	// And the cell's own group_key has to page back the same three rows.
	cellKey := compoundCellGroupKey(groups.Groups[0].Key, "started", true)
	rowsRecorder := httptest.NewRecorder()
	testHandler.ListIssueTableRows(rowsRecorder, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{
			Kind:      "compound",
			Primary:   "project",
			Secondary: "status_category", CategoryFormat: "lifecycle",
		},
		GroupKey: &cellKey,
		Page:     issueTablePageRequest{Limit: 50},
	}))
	if rowsRecorder.Code != http.StatusOK {
		t.Fatalf("cell rows status = %d: %s", rowsRecorder.Code, rowsRecorder.Body.String())
	}
	var cellRows issueTableRowsResponse
	if err := json.NewDecoder(rowsRecorder.Body).Decode(&cellRows); err != nil {
		t.Fatalf("decode cell rows: %v", err)
	}
	if len(cellRows.Rows) != 3 {
		t.Fatalf("cell rows = %d, want 3", len(cellRows.Rows))
	}
}

// A workspace with no custom statuses still folds concrete built-ins into the
// four lifecycle categories.
func TestIssueTableStatusCategoryFoldsBuiltInsWithoutCustomStatuses(t *testing.T) {
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	var projectID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title) VALUES ($1, $2) RETURNING id
	`, testWorkspaceID, fmt.Sprintf("Status category parity %d", suffix)).Scan(&projectID); err != nil {
		t.Fatalf("create project: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), testutil.DeleteIssuesWhere(`project_id = $1`), projectID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID)
	})
	var firstNumber int
	if err := testPool.QueryRow(ctx, `
		UPDATE workspace
		SET issue_counter = GREATEST(issue_counter, (SELECT COALESCE(MAX(number), 0) FROM issue WHERE workspace_id = $1)) + 2
		WHERE id = $1
		RETURNING issue_counter - 1
	`, testWorkspaceID).Scan(&firstNumber); err != nil {
		t.Fatalf("reserve issue numbers: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO issue (workspace_id, title, status, priority, creator_type, creator_id, position, number, project_id)
		VALUES ($1, 'parity-a', 'todo', 'none', 'member', $2, 1, $3, $4),
		       ($1, 'parity-b', 'done', 'none', 'member', $2, 2, $3 + 1, $4)
	`, testWorkspaceID, testUserID, firstNumber, projectID); err != nil {
		t.Fatalf("seed issues: %v", err)
	}

	collect := func(kind string) map[string]int64 {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
			Query: statusCategoryQuery(projectID),
			Group: issueTableGroupSpec{Kind: kind, CategoryFormat: "lifecycle"},
			Page:  issueTablePageRequest{Limit: 100},
		}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s groups status = %d: %s", kind, w.Code, w.Body.String())
		}
		var groups issueTableGroupsResponse
		if err := json.NewDecoder(w.Body).Decode(&groups); err != nil {
			t.Fatalf("decode %s groups: %v", kind, err)
		}
		out := map[string]int64{}
		for _, group := range groups.Groups {
			out[group.Value.Status] = group.Count
		}
		return out
	}

	byCategory := collect("status_category")
	want := map[string]int64{"unstarted": 1, "done": 1}
	if len(byCategory) != len(want) {
		t.Fatalf("category groups = %#v, want %#v", byCategory, want)
	}
	for category, count := range want {
		if byCategory[category] != count {
			t.Fatalf("category %q = %d, want %d", category, byCategory[category], count)
		}
	}
}

// countingCatalogQuerier wraps the real querier and counts catalog reads. This
// is the injection point the read-count assertions use: it is deterministic,
// unlike pg_stat_user_tables, whose counters are flushed asynchronously and so
// can report zero for a request that really did query — which is exactly why
// the previous `delta <= 1` assertion was vacuous.
type countingCatalogQuerier struct {
	issuestatus.Querier
	entryReads    int
	categoryReads int
	// keyReads counts point lookups. A caller resolving many statuses should
	// read the catalog ONCE (entryReads) rather than once per key — the
	// difference between the two is the N+1. (MUL-6243)
	keyReads int
}

func (c *countingCatalogQuerier) GetIssueStatusEntryByKey(
	ctx context.Context, arg db.GetIssueStatusEntryByKeyParams,
) (db.IssueStatus, error) {
	c.keyReads++
	return c.Querier.GetIssueStatusEntryByKey(ctx, arg)
}

func (c *countingCatalogQuerier) ListIssueStatusEntries(
	ctx context.Context, arg db.ListIssueStatusEntriesParams,
) ([]db.IssueStatus, error) {
	c.entryReads++
	return c.Querier.ListIssueStatusEntries(ctx, arg)
}

func (c *countingCatalogQuerier) ListIssueStatusKeysByCategories(
	ctx context.Context, arg db.ListIssueStatusKeysByCategoriesParams,
) ([]string, error) {
	c.categoryReads++
	return c.Querier.ListIssueStatusKeysByCategories(ctx, arg)
}

// withCountingCatalog installs the counter for the duration of a test.
func withCountingCatalog(t *testing.T) *countingCatalogQuerier {
	t.Helper()
	counter := &countingCatalogQuerier{Querier: testHandler.Queries}
	previous := testHandler.IssueStatusCatalog
	testHandler.IssueStatusCatalog = counter
	t.Cleanup(func() { testHandler.IssueStatusCatalog = previous })
	return counter
}

// A board loads up to four column branches as separate HTTP requests, so a catalog
// read that looks cheap per request is multiplied by four. The first
// cut ran ExpandCategories AND CustomKeyCategories per resolve — two reads
// where one suffices, i.e. 14 catalog reads behind one board load instead of 7.
func TestIssueTableStatusCategoryReadsCatalogOncePerRequest(t *testing.T) {
	projectID, _ := seedStatusCategoryFixture(t)
	counter := withCountingCatalog(t)

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{Kind: "status_category", CategoryFormat: "lifecycle"},
		Page:  issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d: %s", w.Code, w.Body.String())
	}

	// Exactly one, not "at most one": a zero would mean the counter never saw
	// the request and the assertion proved nothing.
	if counter.entryReads != 1 {
		t.Fatalf("catalog entry reads = %d, want exactly 1", counter.entryReads)
	}
	// Both maps are derived from that single read; the category expansion must
	// not issue a second query of its own.
	if counter.categoryReads != 0 {
		t.Fatalf("category-expansion reads = %d, want 0 (derived from the entry read)", counter.categoryReads)
	}
}

func TestIssueTableCompoundStatusCategoryReadsCatalogOncePerRequest(t *testing.T) {
	projectID, _ := seedStatusCategoryFixture(t)
	counter := withCountingCatalog(t)

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{
			Kind:      "compound",
			Primary:   "project",
			Secondary: "status_category", CategoryFormat: "lifecycle",
		},
		Page: issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d: %s", w.Code, w.Body.String())
	}
	if counter.entryReads != 1 {
		t.Fatalf("catalog entry reads = %d, want exactly 1", counter.entryReads)
	}
	if counter.categoryReads != 0 {
		t.Fatalf("category-expansion reads = %d, want 0", counter.categoryReads)
	}
}

// Plain status groups keep their concrete keys, but their order still follows
// each key's effective category. Resolve that map once per request rather than
// running issue_effective_status() for every row or doing a second catalog read.
func TestIssueTableStatusGroupingReadsCatalogOnce(t *testing.T) {
	projectID, _ := seedStatusCategoryFixture(t)
	counter := withCountingCatalog(t)

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{Kind: "status"},
		Page:  issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d: %s", w.Code, w.Body.String())
	}
	if counter.entryReads != 1 || counter.categoryReads != 0 {
		t.Fatalf("plain status grouping read the catalog (%d entry, %d category), want 1 entry and 0 category",
			counter.entryReads, counter.categoryReads)
	}
}

// Plain `status` grouping — what the Table view uses, and what every client
// falls back to before its catalog lands — must survive a workspace that has
// custom statuses. The descriptor used to reject any non-built-in raw value,
// which failed the WHOLE grouped response: one custom status made "group by
// status" 500 for the entire workspace.
func TestIssueTableStatusGroupingCarriesCustomStatusGroups(t *testing.T) {
	projectID, customKey := seedStatusCategoryFixture(t)
	ctx := context.Background()
	var cancelledNumber int
	if err := testPool.QueryRow(ctx, `
		UPDATE workspace
		SET issue_counter = issue_counter + 1
		WHERE id = $1
		RETURNING issue_counter
	`, testWorkspaceID).Scan(&cancelledNumber); err != nil {
		t.Fatalf("reserve cancelled issue number: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO issue (workspace_id, title, status, priority, creator_type, creator_id, position, number, project_id)
		VALUES ($1, 'cat-cancelled', 'cancelled', 'none', 'member', $2, 5, $3, $4)
	`, testWorkspaceID, testUserID, cancelledNumber, projectID); err != nil {
		t.Fatalf("seed cancelled issue: %v", err)
	}

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: statusCategoryQuery(projectID),
		Group: issueTableGroupSpec{Kind: "status"},
		Page:  issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d: %s", w.Code, w.Body.String())
	}
	var groups issueTableGroupsResponse
	if err := json.NewDecoder(w.Body).Decode(&groups); err != nil {
		t.Fatalf("decode groups: %v", err)
	}

	counts := map[string]int64{}
	for _, group := range groups.Groups {
		counts[group.Value.Status] = group.Count
	}
	if counts[customKey] != 2 {
		t.Fatalf("custom status group = %d, want 2: %#v", counts[customKey], counts)
	}
	if counts["in_review"] != 1 {
		t.Fatalf("built-in group = %d, want 1: %#v", counts["in_review"], counts)
	}
	if counts["cancelled"] != 1 {
		t.Fatalf("cancelled group = %d, want 1: %#v", counts["cancelled"], counts)
	}
	indexes := map[string]int{}
	for i, group := range groups.Groups {
		indexes[group.Value.Status] = i
	}
	if indexes[customKey] >= indexes["cancelled"] {
		t.Fatalf("custom in-review status sorted after cancelled: %#v", groups.Groups)
	}

	// And its group_key has to page back its own rows.
	groupKey := "status:" + customKey
	rowsRecorder := httptest.NewRecorder()
	testHandler.ListIssueTableRows(rowsRecorder, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
		Query:    statusCategoryQuery(projectID),
		Group:    issueTableGroupSpec{Kind: "status"},
		GroupKey: &groupKey,
		Page:     issueTablePageRequest{Limit: 50},
	}))
	if rowsRecorder.Code != http.StatusOK {
		t.Fatalf("rows status = %d: %s", rowsRecorder.Code, rowsRecorder.Body.String())
	}
	var rows issueTableRowsResponse
	if err := json.NewDecoder(rowsRecorder.Body).Decode(&rows); err != nil {
		t.Fatalf("decode rows: %v", err)
	}
	if len(rows.Rows) != 2 {
		t.Fatalf("custom status rows = %d, want 2", len(rows.Rows))
	}
}

// The surface sends the user's EXACT status keys in `filters.statuses` — that
// is what "filter by QA" means, and it is the whole point of a custom status.
// Validating that list against the 7 built-ins 400s the entire request, so the
// board, list and table all error out instead of filtering.
func TestIssueTableFiltersAcceptCustomStatusKeys(t *testing.T) {
	projectID, customKey := seedStatusCategoryFixture(t)

	query := statusCategoryQuery(projectID)
	query.Filters = issueTableFiltersRequest{Statuses: []string{customKey}}

	w := httptest.NewRecorder()
	testHandler.ListIssueTableGroups(w, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
		Query: query,
		Group: issueTableGroupSpec{Kind: "status_category", CategoryFormat: "lifecycle"},
		Page:  issueTablePageRequest{Limit: 100},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("groups status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var groups issueTableGroupsResponse
	if err := json.NewDecoder(w.Body).Decode(&groups); err != nil {
		t.Fatalf("decode groups: %v", err)
	}
	if groups.Total != 2 {
		t.Fatalf("total = %d, want 2 (only the QA rows)", groups.Total)
	}

	groupKey := statusCategoryGroupKey("started")
	rowsRecorder := httptest.NewRecorder()
	testHandler.ListIssueTableRows(rowsRecorder, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
		Query:    query,
		Group:    issueTableGroupSpec{Kind: "status_category", CategoryFormat: "lifecycle"},
		GroupKey: &groupKey,
		Page:     issueTablePageRequest{Limit: 50},
	}))
	if rowsRecorder.Code != http.StatusOK {
		t.Fatalf("rows status = %d, want 200: %s", rowsRecorder.Code, rowsRecorder.Body.String())
	}
	var rows issueTableRowsResponse
	if err := json.NewDecoder(rowsRecorder.Body).Decode(&rows); err != nil {
		t.Fatalf("decode rows: %v", err)
	}
	// The Started column holds 3 issues, but only the 2 on `qa` match the filter.
	if len(rows.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows.Rows))
	}
	for _, row := range rows.Rows {
		if row.Issue.Status != customKey {
			t.Fatalf("row %q status = %q, want %q", row.Issue.Title, row.Issue.Status, customKey)
		}
	}

	facetsRecorder := httptest.NewRecorder()
	testHandler.ListIssueTableFacets(facetsRecorder, newRequest(http.MethodPost, "/api/issues/table/facets", issueTableFacetsRequest{
		Query:  query,
		Facets: []issueTableFacetSpec{{Kind: "status"}},
	}))
	if facetsRecorder.Code != http.StatusOK {
		t.Fatalf("facets status = %d, want 200: %s", facetsRecorder.Code, facetsRecorder.Body.String())
	}
}
