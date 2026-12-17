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

func newIssueGetFieldsTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Bool("resolve-properties", false, "")
	cmd.Flags().String("fields", "", "")
	cmd.Flags().Bool("compact", false, "")
	return cmd
}

func TestRunIssueGetSendsFieldsAndCompactQuery(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{
			"id":          "issue-1",
			"identifier":  "MUL-1",
			"title":       "t",
			"description": "drop me",
		})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueGetFieldsTestCmd()
	_ = cmd.Flags().Set("fields", "id,title")
	_ = cmd.Flags().Set("compact", "true")

	out, err := captureStdout(t, func() error { return runIssueGet(cmd, []string{"MUL-1"}) })
	if err != nil {
		t.Fatalf("runIssueGet: %v", err)
	}
	if got := gotQuery.Get("fields"); got != "id,title" {
		t.Errorf("fields query = %q, want id,title", got)
	}
	if got := gotQuery.Get("compact"); got != "true" {
		t.Errorf("compact query = %q, want true", got)
	}
	if got := gotQuery.Get("include"); got != "" {
		t.Errorf("include query = %q, want empty when --fields excludes pinned_comments", got)
	}
	var issue map[string]any
	if err := json.Unmarshal([]byte(out), &issue); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, out)
	}
	if len(issue) != 2 || issue["id"] != "issue-1" || issue["title"] != "t" {
		t.Fatalf("projected issue = %#v, want exactly id and title", issue)
	}
}

func TestRunIssueGetSkipsPinnedWhenFieldsExcludeIt(t *testing.T) {
	pinnedCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pinned-comments") {
			pinnedCalls++
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "title": "t"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueGetFieldsTestCmd()
	_ = cmd.Flags().Set("fields", "id,title")
	if _, err := captureStdout(t, func() error { return runIssueGet(cmd, []string{"MUL-1"}) }); err != nil {
		t.Fatalf("runIssueGet: %v", err)
	}
	if pinnedCalls != 0 {
		t.Fatalf("pinned-comments endpoint called %d times, want 0", pinnedCalls)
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

	cmd := newIssueGetFieldsTestCmd()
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
	cmd := newIssueGetFieldsTestCmd()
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
