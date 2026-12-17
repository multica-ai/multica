package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func newIssueGetProjectionTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Bool("resolve-properties", false, "")
	cmd.Flags().String("fields", "", "")
	cmd.Flags().Bool("compact", false, "")
	cmd.Flags().String("include", "", "")
	return cmd
}

func TestRunIssueGetSendsProjectionQuery(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{
			"id":              "issue-1",
			"identifier":      "MUL-1",
			"title":           "t",
			"description":     "drop me",
			"pinned_comments": []any{},
		})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueGetProjectionTestCmd()
	_ = cmd.Flags().Set("fields", "id,title")
	_ = cmd.Flags().Set("compact", "true")
	_ = cmd.Flags().Set("include", "source_context")

	out, err := captureStdout(t, func() error { return runIssueGet(cmd, []string{"MUL-1"}) })
	if err != nil {
		t.Fatalf("runIssueGet: %v", err)
	}

	// --include is merged into the fields whitelist so the server keeps the
	// included section instead of whitelisting it away.
	if got := gotQuery.Get("fields"); got != "id,title,source_context" {
		t.Errorf("fields query = %q, want id,title,source_context", got)
	}
	if got := gotQuery.Get("compact"); got != "true" {
		t.Errorf("compact query = %q, want true", got)
	}
	if got := gotQuery.Get("include"); got != "source_context" {
		t.Errorf("include query = %q, want source_context (pinned_comments is excluded by --fields)", got)
	}

	var issue map[string]any
	if err := json.Unmarshal([]byte(out), &issue); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, out)
	}
	// Client-side fallback: even a server that ignores fields/compact returns
	// only the requested keys.
	if len(issue) != 2 || issue["id"] != "issue-1" || issue["title"] != "t" {
		t.Fatalf("projected issue = %#v, want exactly id and title", issue)
	}
}

func TestRunIssueGetSkipsPinnedWhenFieldsExcludeIt(t *testing.T) {
	var gotQuery url.Values
	pinnedCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pinned-comments") {
			pinnedCalls++
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "title": "t"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueGetProjectionTestCmd()
	_ = cmd.Flags().Set("fields", "id,title")
	if _, err := captureStdout(t, func() error { return runIssueGet(cmd, []string{"MUL-1"}) }); err != nil {
		t.Fatalf("runIssueGet: %v", err)
	}
	if got := gotQuery.Get("include"); got != "" {
		t.Errorf("include query = %q, want empty when --fields excludes pinned_comments", got)
	}
	if pinnedCalls != 0 {
		t.Fatalf("pinned-comments endpoint called %d times, want 0", pinnedCalls)
	}
}

func TestRunIssueGetFieldsWithIncludeKeepsIncludedSection(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pinned-comments") {
			t.Errorf("unexpected pinned-comments request")
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{
			"id":             "issue-1",
			"title":          "t",
			"source_context": map[string]any{"usage": "read_only_historical_background"},
		})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueGetProjectionTestCmd()
	_ = cmd.Flags().Set("fields", "id,title")
	_ = cmd.Flags().Set("include", "source_context")
	out, err := captureStdout(t, func() error { return runIssueGet(cmd, []string{"MUL-1"}) })
	if err != nil {
		t.Fatalf("runIssueGet: %v", err)
	}
	if got := gotQuery.Get("fields"); got != "id,title,source_context" {
		t.Errorf("fields query = %q, want id,title,source_context", got)
	}
	if got := gotQuery.Get("include"); got != "source_context" {
		t.Errorf("include query = %q, want source_context", got)
	}
	var issue map[string]any
	if err := json.Unmarshal([]byte(out), &issue); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if issue["source_context"] == nil || issue["id"] == nil || issue["title"] == nil {
		t.Fatalf("output = %#v, want id, title and source_context", issue)
	}
}

func TestRunIssueListIncludeDescription(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{map[string]any{"id": "i1", "description": "full"}}, "total": 1})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	cmd.Flags().String("include", "", "") // ensure the new flag exists on the test command
	_ = cmd.Flags().Set("include", "description")
	if _, err := captureStdout(t, func() error { return runIssueList(cmd, nil) }); err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
	if got := gotQuery.Get("include"); got != "description" {
		t.Fatalf("include query = %q, want description", got)
	}
}

func TestRunIssueReorderInAgentContextReadsPosition(t *testing.T) {
	var capabilities string
	gotPosition := -1.0
	all := []map[string]any{
		{"id": "a-id", "identifier": "MUL-1", "status": "todo", "position": 1.0, "project_id": "project-1"},
		{"id": "b-id", "identifier": "MUL-2", "status": "todo", "position": 9.0, "project_id": "project-1"},
		{"id": "t-id", "identifier": "MUL-9", "status": "todo", "position": 20.0, "project_id": "project-1"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capabilities = r.Header.Get("X-Client-Capabilities")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues":
			page := make([]any, len(all))
			for i := range all {
				page[i] = all[i]
			}
			writeReorderColumnPage(w, r, page)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/"):
			ref := strings.TrimPrefix(r.URL.Path, "/api/issues/")
			for _, m := range all {
				if m["identifier"] == ref || m["id"] == ref {
					json.NewEncoder(w).Encode(m)
					return
				}
			}
			http.NotFound(w, r)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/issues/"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if p, ok := body["position"].(float64); ok {
				gotPosition = p
			}
			json.NewEncoder(w).Encode(all[2])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_agent-task-token")
	t.Setenv("MULTICA_TASK_ID", "11111111-1111-4111-8111-111111111111")
	t.Setenv("MULTICA_AGENT_ID", "22222222-2222-4222-8222-222222222222")

	cmd := newIssueReorderTestCmd()
	_ = cmd.Flags().Set("before", "MUL-2")
	if err := runIssueReorder(cmd, []string{"MUL-9"}); err != nil {
		t.Fatalf("runIssueReorder: %v", err)
	}
	if !strings.Contains(capabilities, "agent-context-v1") {
		t.Fatalf("capabilities = %q, want agent-context-v1 in agent context", capabilities)
	}
	if gotPosition != 5 {
		t.Fatalf("PUT position = %v, want 5 (midpoint of 1 and 9); position field must survive the agent list projection", gotPosition)
	}
}

func TestRunIssueGetCompactDropsEmptyValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"id":              "issue-1",
			"identifier":      "MUL-1",
			"title":           "t",
			"description":     "keep",
			"metadata":        map[string]any{},
			"labels":          []any{},
			"parent_issue_id": nil,
			"pinned_comments": []any{},
		})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueGetProjectionTestCmd()
	_ = cmd.Flags().Set("compact", "true")
	out, err := captureStdout(t, func() error { return runIssueGet(cmd, []string{"MUL-1"}) })
	if err != nil {
		t.Fatalf("runIssueGet: %v", err)
	}
	var issue map[string]any
	if err := json.Unmarshal([]byte(out), &issue); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, out)
	}
	for _, gone := range []string{"metadata", "labels", "parent_issue_id", "pinned_comments"} {
		if _, present := issue[gone]; present {
			t.Errorf("compact kept empty key %q: %#v", gone, issue)
		}
	}
	if issue["description"] != "keep" || issue["id"] != "issue-1" {
		t.Fatalf("compact lost non-empty fields: %#v", issue)
	}
}

func TestRunIssueGetFieldsRejectsUnknownField(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	cmd := newIssueGetProjectionTestCmd()
	_ = cmd.Flags().Set("fields", "id,bogus")
	err := runIssueGet(cmd, []string{"MUL-1"})
	if err == nil || !strings.Contains(err.Error(), `invalid --fields value "bogus"`) {
		t.Fatalf("err = %v, want invalid --fields error", err)
	}
}

func TestRunIssueListFieldsSentToServer(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{}, "total": 0})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	_ = cmd.Flags().Set("fields", "id,title")
	if _, err := captureStdout(t, func() error { return runIssueList(cmd, nil) }); err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
	if got := gotQuery.Get("fields"); got != "id,title" {
		t.Fatalf("fields query = %q, want id,title", got)
	}
}

func TestRunIssueCommentListLimitPassesThrough(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.HasSuffix(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1"})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/comments") {
			gotQuery = r.URL.Query()
			w.Header().Set("X-Comments-Truncated", "true")
			w.Header().Set("X-Comments-Budget-Truncated", "true")
			w.Write([]byte("[]"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	capture := captureStderr(t)
	cmd := newIssueCommentListTestCmd()
	_ = cmd.Flags().Set("roots-only", "true")
	_ = cmd.Flags().Set("limit", "5")
	if _, err := captureStdout(t, func() error { return runIssueCommentList(cmd, []string{"MUL-1"}) }); err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}
	stderr := capture.read()

	if got := gotQuery.Get("roots_only"); got != "true" {
		t.Errorf("roots_only query = %q, want true", got)
	}
	if got := gotQuery.Get("root_limit"); got != "5" {
		t.Errorf("root_limit query = %q, want 5", got)
	}
	if !strings.Contains(stderr, "clipped to the context budget") {
		t.Errorf("stderr = %q, want budget warning", stderr)
	}
	if !strings.Contains(stderr, "omitted comments") {
		t.Errorf("stderr = %q, want X-Comments-Truncated warning", stderr)
	}
}

func TestRunIssueCommentListLimitRequiresRootsOnly(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	cmd := newIssueCommentListTestCmd()
	_ = cmd.Flags().Set("limit", "5")
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err == nil || !strings.Contains(err.Error(), "--limit is only supported with --roots-only") {
		t.Fatalf("err = %v, want --limit guard", err)
	}
}

func TestRunIssueCommentListLimitRejectsSince(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	cmd := newIssueCommentListTestCmd()
	_ = cmd.Flags().Set("roots-only", "true")
	_ = cmd.Flags().Set("since", "2026-01-01T00:00:00Z")
	_ = cmd.Flags().Set("limit", "5")
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err == nil || !strings.Contains(err.Error(), "--limit cannot be combined with --since") {
		t.Fatalf("err = %v, want --limit/--since guard", err)
	}
}
