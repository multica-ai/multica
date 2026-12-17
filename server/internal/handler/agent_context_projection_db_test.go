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

// TestGetIssue_AgentContextProjection pins the agent-context-v1 detail
// projection: UI-only keys are dropped, pinned comments are clipped and marked
// content_truncated, and an explicit --fields whitelist narrows the payload.
// A caller without the capability keeps the full response.
func TestGetIssue_AgentContextProjection(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	long := strings.Repeat("决", agentPinnedCommentContentRunes+50)
	if _, err := testPool.Exec(context.Background(), `UPDATE comment SET content = $1 WHERE id = $2`, long, fx.A1); err != nil {
		t.Fatalf("update comment: %v", err)
	}
	pinCommentCall(t, testHandler, http.MethodPost, fx.A1).Want(http.StatusOK)

	get := func(query, capability string) map[string]json.RawMessage {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+query, nil), "id", fx.IssueID)
		if capability != "" {
			req.Header.Set("X-Client-Capabilities", capability)
		}
		var out map[string]json.RawMessage
		testutil.Call(t, testHandler.GetIssue, req).Want(http.StatusOK).JSON(&out)
		return out
	}

	full := get("?include=pinned_comments", "")
	for _, key := range []string{"workspace_id", "position"} {
		if _, ok := full[key]; !ok {
			t.Fatalf("non-agent response missing %q", key)
		}
	}

	agent := get("?include=pinned_comments", ClientCapabilityAgentContextV1)
	for _, dropped := range []string{"workspace_id", "reactions"} {
		if _, ok := agent[dropped]; ok {
			t.Errorf("agent response kept UI-only field %q", dropped)
		}
	}
	if _, ok := agent["position"]; !ok {
		t.Fatal("agent response lost position (read by `multica issue reorder`)")
	}
	var pinned []CommentResponse
	if err := json.Unmarshal(agent["pinned_comments"], &pinned); err != nil {
		t.Fatalf("decode pinned_comments: %v", err)
	}
	if len(pinned) != 1 {
		t.Fatalf("pinned comments = %d, want 1", len(pinned))
	}
	if pinned[0].ContentTruncated == nil || !*pinned[0].ContentTruncated {
		t.Fatal("agent pinned comment not marked content_truncated")
	}
	if got := len([]rune(pinned[0].Content)); got > agentPinnedCommentContentRunes+1 {
		t.Fatalf("agent pinned content = %d runes, want clipped to %d", got, agentPinnedCommentContentRunes)
	}

	only := get("?fields=id,title", "")
	if len(only) != 2 || only["id"] == nil || only["title"] == nil {
		t.Fatalf("fields whitelist response keys = %v, want id and title only", keysOfJSON(only))
	}

	// Explicit --fields is authoritative: it restores a key the default agent
	// projection would have dropped.
	explicit := get("?fields=id,position,workspace_id", ClientCapabilityAgentContextV1)
	for _, key := range []string{"id", "position", "workspace_id"} {
		if explicit[key] == nil {
			t.Errorf("explicit fields response missing %q; keys=%v", key, keysOfJSON(explicit))
		}
	}

	// --include merged with --fields keeps the included section.
	merged := get("?fields=id,title&include=pinned_comments", ClientCapabilityAgentContextV1)
	for _, key := range []string{"id", "title", "pinned_comments"} {
		if merged[key] == nil {
			t.Errorf("fields+include response missing %q; keys=%v", key, keysOfJSON(merged))
		}
	}
	if len(merged) != 3 {
		t.Fatalf("fields+include response keys = %v, want id,title,pinned_comments", keysOfJSON(merged))
	}

	// Unknown field names are rejected instead of silently returning {}.
	badReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"?fields=bogus_field", nil), "id", fx.IssueID)
	testutil.Call(t, testHandler.GetIssue, badReq).Want(http.StatusBadRequest)
}

func keysOfJSON(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func firstCommentID(comments []CommentResponse) string {
	if len(comments) == 0 {
		return ""
	}
	return comments[0].ID
}

// TestListIssues_AgentContextProjection pins that an agent list read omits the
// description (the dominant cost of a page) while an explicit include or
// fields entry brings it back, and a non-agent caller is unchanged.
func TestListIssues_AgentContextProjection(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	var projectID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title) VALUES ($1, $2) RETURNING id
	`, testWorkspaceID, fmt.Sprintf("Agent projection %d", suffix)).Scan(&projectID); err != nil {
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
	`, testWorkspaceID, "agent list projection", strings.Repeat("desc ", 100), testUserID, number, projectID).Scan(&issueID); err != nil {
		t.Fatalf("create issue: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1`, issueID) })

	list := func(query, capability string) map[string]json.RawMessage {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/issues?workspace_id="+testWorkspaceID+"&project_id="+projectID+"&limit=50"+query, nil)
		if capability != "" {
			req.Header.Set("X-Client-Capabilities", capability)
		}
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

	if _, ok := list("", "")["description"]; !ok {
		t.Fatal("non-agent list response missing description")
	}
	agentRow := list("", ClientCapabilityAgentContextV1)
	if _, ok := agentRow["description"]; ok {
		t.Fatal("agent list response kept description by default")
	}
	if _, ok := agentRow["position"]; !ok {
		t.Fatal("agent list row lost position (read by `multica issue reorder`)")
	}
	if _, ok := list("&include=description", ClientCapabilityAgentContextV1)["description"]; !ok {
		t.Fatal("include=description did not restore description")
	}
	fieldsRow := list("&fields=identifier,description", ClientCapabilityAgentContextV1)
	if len(fieldsRow) != 2 || fieldsRow["identifier"] == nil || fieldsRow["description"] == nil {
		t.Fatalf("fields list response keys = %v, want identifier and description", keysOfJSON(fieldsRow))
	}
}

// TestListComments_RootsOnlyLimitAndAgentBudget pins the roots_only --limit
// window and the agent-context content budget on a thread read.
func TestListComments_RootsOnlyLimitAndAgentBudget(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	list := func(query, capability string) ([]CommentResponse, http.Header) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"/comments"+query, nil), "id", fx.IssueID)
		if capability != "" {
			req.Header.Set("X-Client-Capabilities", capability)
		}
		w := testutil.Call(t, testHandler.ListComments, req).Want(http.StatusOK)
		var out []CommentResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode comments: %v", err)
		}
		return out, w.Header()
	}

	roots, hdr := list("?roots_only=true&root_limit=1", "")
	if len(roots) != 1 {
		t.Fatalf("roots with root_limit=1 = %d, want 1", len(roots))
	}
	if roots[0].ID != fx.Root2 {
		t.Fatalf("root_limit=1 kept root %s, want the newest root %s", roots[0].ID, fx.Root2)
	}
	if hdr.Get(HeaderCommentsTruncated) != "true" {
		t.Fatal("root_limit=1 omission did not set X-Comments-Truncated")
	}

	// Agent callers get a default roots limit even without passing --limit.
	prevDefault := agentCommentRootsDefaultLimit
	agentCommentRootsDefaultLimit = 1
	agentRoots, agentHdr := list("?roots_only=true", ClientCapabilityAgentContextV1)
	agentCommentRootsDefaultLimit = prevDefault
	if len(agentRoots) != 1 || agentRoots[0].ID != fx.Root2 {
		t.Fatalf("agent default roots = %d (first %q), want 1 newest root %s", len(agentRoots), firstCommentID(agentRoots), fx.Root2)
	}
	if agentHdr.Get(HeaderCommentsTruncated) != "true" {
		t.Fatal("agent default roots limit did not set X-Comments-Truncated")
	}

	// Make the thread exceed the agent content budget.
	big := strings.Repeat("x", 40000)
	for _, id := range []string{fx.Root1, fx.A1, fx.B1} {
		if _, err := testPool.Exec(context.Background(), `UPDATE comment SET content = $1 WHERE id = $2`, big, id); err != nil {
			t.Fatalf("grow comment: %v", err)
		}
	}

	thread, hdr := list("?thread="+fx.Root1+"&tail=10", ClientCapabilityAgentContextV1)
	if hdr.Get(HeaderCommentsBudgetTruncated) != "true" {
		t.Fatal("over-budget agent read did not set X-Comments-Budget-Truncated")
	}
	if len(thread) != 3 {
		t.Fatalf("thread comments = %d, want all 3 replies retained", len(thread))
	}
	total, clipped := 0, 0
	for _, c := range thread {
		total += len(c.Content)
		if c.ContentTruncated != nil && *c.ContentTruncated {
			clipped++
		}
	}
	if clipped == 0 {
		t.Fatal("no comment marked content_truncated under budget")
	}
	if total > agentCommentListContentBudgetBytes+3*len(thread) {
		t.Fatalf("total content bytes = %d, want within budget %d", total, agentCommentListContentBudgetBytes)
	}
}

// TestGetIssue_AgentContextSkipsUnneededDetailReads pins that detail reads
// whose field the response will not carry are not issued at all: the default
// agent detail read skips source_context and reactions, and an explicit
// fields=id,title read uses the description-free issue query and skips every
// excluded optional read.
func TestGetIssue_AgentContextSkipsUnneededDetailReads(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	queryNames := func(req *http.Request) map[string]bool {
		t.Helper()
		spy := &roundTripSpy{pool: testPool}
		copyH := *testHandler
		copyH.Queries = db.New(spy)
		testutil.Call(t, copyH.GetIssue, req).Want(http.StatusOK)
		names := map[string]bool{}
		for _, trip := range spy.take() {
			for _, name := range strings.Split(trip, "+") {
				names[name] = true
			}
		}
		return names
	}

	agentReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID, nil), "id", fx.IssueID)
	agentReq.Header.Set("X-Client-Capabilities", ClientCapabilityAgentContextV1)
	agentNames := queryNames(agentReq)
	for _, skipped := range []string{"GetIssueSourceContextByIssue", "ListIssueReactions"} {
		if agentNames[skipped] {
			t.Errorf("agent default detail read still ran %s", skipped)
		}
	}
	for _, ran := range []string{"GetIssueInWorkspace", "ListIssueBlockers", "ListIssueDependents", "ListLabelsForIssues", "ListAttachmentsByIssue"} {
		if !agentNames[ran] {
			t.Errorf("agent default detail read skipped %s", ran)
		}
	}

	fieldsReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"?fields=id,title", nil), "id", fx.IssueID)
	fieldsNames := queryNames(fieldsReq)
	for _, skipped := range []string{"GetIssueInWorkspace", "GetIssueSourceContextByIssue", "ListIssueReactions", "ListIssueDependents", "ListLabelsForIssues", "ListAttachmentsByIssue"} {
		if fieldsNames[skipped] {
			t.Errorf("fields=id,title still ran %s", skipped)
		}
	}
	if !fieldsNames["GetIssueInWorkspaceWithoutDescription"] {
		t.Error("fields=id,title did not use GetIssueInWorkspaceWithoutDescription")
	}
}

// TestGetIssue_NonAgentDefaultResponseKeysUnchanged pins the full default
// detail key set for a caller without the agent capability: the projection
// paths must never narrow or reshape this response.
func TestGetIssue_NonAgentDefaultResponseKeysUnchanged(t *testing.T) {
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
		t.Fatalf("non-agent default detail keys = %v, want %v", got, want)
	}
}
