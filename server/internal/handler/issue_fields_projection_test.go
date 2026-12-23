package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestParseFieldsParam(t *testing.T) {
	fields := parseFieldsParam(" id, title ,id,")
	if len(fields) != 2 || fields[0] != "id" || fields[1] != "title" {
		t.Fatalf("fields = %v, want ordered unique [id title]", fields)
	}
	if got := parseFieldsParam("  ,  "); len(got) != 0 {
		t.Fatalf("empty fields = %v", got)
	}
}

func TestValidateIssueFields(t *testing.T) {
	for _, known := range []string{"id", "description", "position", "source_context", "pinned_comments"} {
		if !knownIssueResponseFields()[known] {
			t.Errorf("knownIssueResponseFields missing %q", known)
		}
	}
	rec := httptest.NewRecorder()
	if !validateIssueFields(rec, []string{"id", "title"}, issueListUnsupportedFields) {
		t.Fatalf("valid fields rejected: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	if validateIssueFields(rec, []string{"bogus_field"}, issueDetailUnsupportedFields) {
		t.Fatal("unknown field accepted")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// TestValidateIssueFields_PerEndpoint pins that each endpoint only accepts the
// IssueResponse keys it actually fills: a key the endpoint never populates
// must be a 400, not a silently empty `{}` per row.
func TestValidateIssueFields_PerEndpoint(t *testing.T) {
	for _, f := range []string{"description", "blocking", "reactions", "attachments", "source_context", "autopilot_origin", "pinned_comments", "description_revision", "run_outcome"} {
		rec := httptest.NewRecorder()
		if validateIssueFields(rec, []string{"id", f}, issueListUnsupportedFields) {
			t.Errorf("list accepted %q, which it never fills", f)
		} else if rec.Code != http.StatusBadRequest {
			t.Errorf("list %q status = %d, want 400", f, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	if validateIssueFields(rec, []string{"id", "run_outcome"}, issueDetailUnsupportedFields) {
		t.Error("detail accepted run_outcome, which only the update response emits")
	} else if rec.Code != http.StatusBadRequest {
		t.Errorf("detail run_outcome status = %d, want 400", rec.Code)
	}
	for _, f := range []string{"blocking", "reactions", "attachments", "source_context", "autopilot_origin", "pinned_comments", "description_revision", "labels"} {
		rec := httptest.NewRecorder()
		if !validateIssueFields(rec, []string{f}, issueDetailUnsupportedFields) {
			t.Errorf("detail rejected %q: %s", f, rec.Body.String())
		}
	}
	for f := range issueListUnsupportedFields {
		if !knownIssueResponseFields()[f] {
			t.Errorf("issueListUnsupportedFields has %q, which IssueResponse does not emit", f)
		}
	}
	for f := range issueDetailUnsupportedFields {
		if !knownIssueResponseFields()[f] {
			t.Errorf("issueDetailUnsupportedFields has %q, which IssueResponse does not emit", f)
		}
	}
}

// TestProjection_NonAgentKeepsFullResponse pins that the extra projection path
// is never applied to a default response: normalized JSON matches
// encoding/json of IssueResponse exactly.
func TestProjection_NonAgentKeepsFullResponse(t *testing.T) {
	description := "full description"
	reactions := []IssueReactionResponse{{ID: "r1", IssueID: "i1", Emoji: "x"}}
	blocking := []IssueBlockerResponse{{
		IssueRefResponse: IssueRefResponse{ID: "b1", Identifier: "MUL-0", Title: "blocker", Status: "done"},
		Via:              "manual",
		Closed:           true,
	}}
	labels := []LabelResponse{{ID: "l1", Name: "bug"}}
	dup := &IssueRefResponse{ID: "o1", Identifier: "MUL-2", Title: "original", Status: "cancelled"}
	resp := IssueResponse{
		ID:           "i1",
		WorkspaceID:  "ws1",
		Identifier:   "MUL-1",
		Title:        "t",
		Description:  &description,
		Status:       "todo",
		Position:     3,
		Reactions:    reactions,
		Blocking:     &blocking,
		BlockedBy:    blocking,
		BlockedCount: 1,
		Labels:       &labels,
		DuplicateOf:  dup,
		Metadata:     map[string]any{"k": "v"},
		Properties:   map[string]any{},
	}
	normalize := func(v any) any {
		t.Helper()
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var out any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		return out
	}
	if got, want := normalize(projectIssueDetailPayload(resp, nil, false)), normalize(resp); !reflect.DeepEqual(got, want) {
		t.Fatalf("no-fields detail projection changed the response\n got: %#v\nwant: %#v", got, want)
	}
	list := projectIssueListPayloads([]IssueResponse{resp}, nil, false)
	if len(list) != 1 || !reflect.DeepEqual(normalize(list[0]), normalize(resp)) {
		t.Fatalf("no-fields list projection changed the response\n got: %#v", normalize(list))
	}
}

func TestProjectIssueDetailPayload_FieldsAndCompact(t *testing.T) {
	description := "desc"
	resp := IssueResponse{
		ID:          "i1",
		Identifier:  "MUL-1",
		Title:       "t",
		Description: &description,
		Status:      "todo",
		Metadata:    map[string]any{},
		Properties:  map[string]any{},
	}
	payload := projectIssueDetailPayload(resp, []string{"id", "title"}, false)
	if len(payload) != 2 || payload["id"] != "i1" || payload["title"] != "t" {
		t.Fatalf("fields whitelist payload = %#v", payload)
	}

	payload = projectIssueDetailPayload(resp, []string{"id", "metadata", "status"}, true)
	for _, gone := range []string{"metadata"} {
		if _, present := payload[gone]; present {
			t.Errorf("compact kept empty field %q", gone)
		}
	}
	if payload["id"] != "i1" || payload["status"] != "todo" {
		t.Fatalf("compact lost non-empty fields: %#v", payload)
	}

	payload = projectIssueDetailPayload(resp, nil, true)
	for _, gone := range []string{"metadata", "properties", "blocked_by"} {
		if _, present := payload[gone]; present {
			t.Errorf("compact kept empty field %q", gone)
		}
	}
}

func TestProjectIssueListPayloads_Fields(t *testing.T) {
	description := strings.Repeat("long ", 100)
	resp := []IssueResponse{
		{ID: "i1", WorkspaceID: "ws1", Identifier: "MUL-1", Title: "a", Description: &description, Status: "todo", Position: 5},
		{ID: "i2", WorkspaceID: "ws1", Identifier: "MUL-2", Title: "b", Description: &description, Status: "todo", Position: 6},
	}
	rows := projectIssueListPayloads(resp, []string{"id", "position"}, false)
	if len(rows) != 2 || len(rows[0]) != 2 || rows[0]["id"] != "i1" || rows[0]["position"] != float64(5) {
		t.Fatalf("projected rows = %#v", rows)
	}

	compacted := projectIssueListPayloads(resp, nil, true)
	for _, gone := range []string{"metadata", "properties", "blocked_by", "parent_issue_id"} {
		if _, present := compacted[0][gone]; present {
			t.Errorf("compact kept empty field %q", gone)
		}
	}
	if compacted[0]["id"] != "i1" || compacted[0]["title"] != "a" {
		t.Fatalf("compact lost non-empty fields: %#v", compacted[0])
	}
}

// TestGetIssue_FieldsProjection covers the explicit --fields/--compact contract
// on the detail endpoint: narrowed keys, pinned comments loaded only when
// requested, and unknown fields rejected.
func TestGetIssue_FieldsProjection(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)
	pinCommentCall(t, testHandler, http.MethodPost, fx.A1).Want(http.StatusOK)

	get := func(query string) map[string]json.RawMessage {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+query, nil), "id", fx.IssueID)
		var out map[string]json.RawMessage
		testutil.Call(t, testHandler.GetIssue, req).Want(http.StatusOK).JSON(&out)
		return out
	}

	only := get("?fields=id,title,position")
	if len(only) != 3 || only["id"] == nil || only["title"] == nil || only["position"] == nil {
		t.Fatalf("fields whitelist keys = %v, want id,title,position", keysOfJSON(only))
	}

	withPins := get("?fields=id,pinned_comments")
	if len(withPins) != 2 || withPins["pinned_comments"] == nil || withPins["id"] == nil {
		t.Fatalf("fields+pinned keys = %v, want id,pinned_comments", keysOfJSON(withPins))
	}
	var pinned []CommentResponse
	if err := json.Unmarshal(withPins["pinned_comments"], &pinned); err != nil {
		t.Fatalf("decode pinned_comments: %v", err)
	}
	if len(pinned) != 1 {
		t.Fatalf("pinned comments = %d, want 1", len(pinned))
	}

	compacted := get("?fields=id,parent_issue_id&compact=true")
	if _, present := compacted["parent_issue_id"]; present {
		t.Fatalf("compact kept null parent_issue_id: %v", keysOfJSON(compacted))
	}
	if compacted["id"] == nil || len(compacted) != 1 {
		t.Fatalf("compact keys = %v, want id", keysOfJSON(compacted))
	}

	badReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"?fields=bogus_field", nil), "id", fx.IssueID)
	testutil.Call(t, testHandler.GetIssue, badReq).Want(http.StatusBadRequest)

	// run_outcome is an IssueResponse key, but only the update response fills it.
	runOutcomeReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"?fields=id,run_outcome", nil), "id", fx.IssueID)
	testutil.Call(t, testHandler.GetIssue, runOutcomeReq).Want(http.StatusBadRequest)
}

// TestGetIssue_FieldsSkipsUnneededReads pins that a fields whitelist skips the
// description column and the detail batch reads whose field is excluded.
func TestGetIssue_FieldsSkipsUnneededReads(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	queryNames := func(req *http.Request) map[string]bool {
		t.Helper()
		spy := &roundTripSpy{pool: testPool}
		h := *testHandler
		h.Queries = db.New(spy)
		testutil.Call(t, h.GetIssue, req).Want(http.StatusOK)
		names := map[string]bool{}
		for _, trip := range spy.take() {
			for _, name := range strings.Split(trip, "+") {
				names[name] = true
			}
		}
		return names
	}

	fieldsReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"?fields=id,title", nil), "id", fx.IssueID)
	names := queryNames(fieldsReq)
	for _, skipped := range []string{"GetIssueInWorkspace", "GetIssueSourceContextByIssue", "ListIssueReactions", "ListIssueDependents", "ListLabelsForIssues", "ListAttachmentsByIssue"} {
		if names[skipped] {
			t.Errorf("fields=id,title still ran %s", skipped)
		}
	}
	if !names["GetIssueInWorkspaceWithoutDescription"] {
		t.Error("fields=id,title did not use GetIssueInWorkspaceWithoutDescription")
	}

	// Default (no fields) keeps the full historical read set.
	defaultReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID, nil), "id", fx.IssueID)
	defaultNames := queryNames(defaultReq)
	for _, ran := range []string{"GetIssueInWorkspace", "GetIssueSourceContextByIssue", "ListIssueReactions", "ListIssueDependents", "ListLabelsForIssues", "ListAttachmentsByIssue"} {
		if !defaultNames[ran] {
			t.Errorf("default detail read skipped %s", ran)
		}
	}
}

// TestListIssues_FieldsProjection pins server-side fields projection on the
// list endpoint, and that the list never returns a description: the default
// row keeps the key (installed clients require it) with a null value, and
// naming it in ?fields is refused.
func TestListIssues_FieldsProjection(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	var projectID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title) VALUES ($1, $2) RETURNING id
	`, testWorkspaceID, fmt.Sprintf("Fields projection %d", suffix)).Scan(&projectID); err != nil {
		t.Fatalf("create project: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID) })

	var number int
	if err := testPool.QueryRow(ctx, `
		UPDATE workspace
		SET issue_counter = GREATEST(issue_counter, (SELECT COALESCE(MAX(number), 0) FROM issue WHERE workspace_id = $1)) + 1
		WHERE id = $1 RETURNING issue_counter
	`, testWorkspaceID).Scan(&number); err != nil {
		t.Fatalf("next issue number: %v", err)
	}
	var issueID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO issue (workspace_id, title, description, status, priority, creator_type, creator_id, position, number, project_id)
		VALUES ($1, $2, $3, 'todo', 'none', 'member', $4, 0, $5, $6) RETURNING id
	`, testWorkspaceID, "fields list projection", strings.Repeat("desc ", 100), testUserID, number, projectID).Scan(&issueID); err != nil {
		t.Fatalf("create issue: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1`, issueID) })

	list := func(query string) map[string]json.RawMessage {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/issues?workspace_id="+testWorkspaceID+"&project_id="+projectID+"&limit=50"+query, nil)
		w := httptest.NewRecorder()
		testHandler.ListIssues(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("ListIssues: expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Issues []map[string]json.RawMessage `json:"issues"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Issues) != 1 {
			t.Fatalf("issues = %d, want 1", len(resp.Issues))
		}
		return resp.Issues[0]
	}

	for _, query := range []string{"", "&open_only=true"} {
		if got := string(list(query)["description"]); got != "null" {
			t.Fatalf("list %q description = %s, want the key present with null", query, got)
		}
	}
	// Asking for it is refused rather than answered with null in every row.
	for _, query := range []string{"", "&open_only=true"} {
		descriptionReq := newRequest(http.MethodGet, "/api/issues?workspace_id="+testWorkspaceID+"&project_id="+projectID+query+"&fields=id,description", nil)
		testutil.Call(t, testHandler.ListIssues, descriptionReq).Want(http.StatusBadRequest)
	}
	projected := list("&fields=identifier,title,position")
	if len(projected) != 3 || projected["identifier"] == nil || projected["title"] == nil || projected["position"] == nil {
		t.Fatalf("fields list keys = %v, want identifier,title,position", keysOfJSON(projected))
	}
	compacted := list("&fields=identifier,parent_issue_id&compact=true")
	if _, present := compacted["parent_issue_id"]; present {
		t.Fatalf("compact kept null parent_issue_id: %v", keysOfJSON(compacted))
	}
	if compacted["identifier"] == nil || len(compacted) != 1 {
		t.Fatalf("compact keys = %v, want identifier", keysOfJSON(compacted))
	}
	compactedDefault := list("&compact=true")
	for _, gone := range []string{"labels", "parent_issue_id", "blocked_by"} {
		if _, present := compactedDefault[gone]; present {
			t.Fatalf("compact kept empty field %q: %v", gone, keysOfJSON(compactedDefault))
		}
	}
	if compactedDefault["identifier"] == nil {
		t.Fatalf("compact lost identifier: %v", keysOfJSON(compactedDefault))
	}
	badReq := newRequest(http.MethodGet, "/api/issues?workspace_id="+testWorkspaceID+"&fields=bogus", nil)
	testutil.Call(t, testHandler.ListIssues, badReq).Want(http.StatusBadRequest)

	// blocking is a detail-only IssueResponse key the list never fills; it
	// must be rejected instead of returning `{}` for every row.
	blockingReq := newRequest(http.MethodGet, "/api/issues?workspace_id="+testWorkspaceID+"&fields=blocking", nil)
	testutil.Call(t, testHandler.ListIssues, blockingReq).Want(http.StatusBadRequest)
}

// TestGetIssue_DefaultResponseKeysUnchanged pins the full default detail key
// set for a caller that did not pass fields/compact.
func TestGetIssue_DefaultResponseKeysUnchanged(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID, nil), "id", fx.IssueID)
	var resp map[string]json.RawMessage
	testutil.Call(t, testHandler.GetIssue, req).Want(http.StatusOK).JSON(&resp)

	want := []string{
		"id", "workspace_id", "number", "identifier", "title", "description", "status",
		"status_category", "status_name", "priority", "assignee_type", "assignee_id",
		"creator_type", "creator_id", "requester_id", "parent_issue_id", "blocked_by",
		"blocked_count", "blocking", "duplicate_of", "project_id", "position", "stage",
		"start_date", "due_date", "created_at", "updated_at", "revision",
		"description_revision", "last_activity_at", "metadata", "properties", "labels",
	}
	got := keysOfJSON(resp)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("default detail keys = %v, want %v", got, want)
	}
}

func keysOfJSON(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
