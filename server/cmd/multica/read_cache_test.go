package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDaemonTaskMarker(t *testing.T) {
	t.Helper()
	dir := ".multica"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "daemon_task_context.json"),
		[]byte(`{"managed_by":"multica-daemon-task"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunIssueGetUsesReadCacheAndConsumesDelta(t *testing.T) {
	t.Chdir(t.TempDir())
	writeDaemonTaskMarker(t)
	t.Setenv("MULTICA_TASK_ID", "task-cache-1")
	t.Setenv("MULTICA_SERVER_URL", "http://placeholder")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	var gotIfNoneMatch []string
	step := 0
	pinned := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pinned-comments") {
			pinned++
			http.NotFound(w, r)
			return
		}
		gotIfNoneMatch = append(gotIfNoneMatch, r.Header.Get("If-None-Match"))
		step++
		switch step {
		case 1:
			w.Header().Set("ETag", `"i1:5:aaaaaaaaaaaa:bbbbbbbbbbbb"`)
			json.NewEncoder(w).Encode(map[string]any{
				"id": "issue-1", "identifier": "MUL-1", "title": "old", "revision": 5, "description_revision": 1,
				"pinned_comments": []any{},
			})
		case 2:
			json.NewEncoder(w).Encode(map[string]any{"unchanged": true, "revision": 5})
		default:
			w.Header().Set("ETag", `"i1:6:cccccccccccc:bbbbbbbbbbbb"`)
			json.NewEncoder(w).Encode(map[string]any{
				"changed": true, "id": "issue-1", "identifier": "MUL-1", "revision": 6, "description_revision": 1,
				"changed_fields": []string{"title"}, "title": "new", "status": "todo", "priority": "none",
			})
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	run := func() map[string]any {
		t.Helper()
		out, err := captureStdout(t, func() error { return runIssueGet(newIssueGetTestCmd("json", false), []string{"MUL-1"}) })
		if err != nil {
			t.Fatalf("runIssueGet: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		return m
	}

	first := run()
	if first["revision"] != float64(5) {
		t.Fatalf("first = %#v", first)
	}
	if gotIfNoneMatch[0] != "" {
		t.Fatalf("first If-None-Match = %q, want empty", gotIfNoneMatch[0])
	}
	if pinned != 0 {
		t.Fatalf("pinned endpoint called %d times on full response", pinned)
	}
	data, err := os.ReadFile(filepath.Join(".multica", "read-cache.json"))
	if err != nil {
		t.Fatalf("read cache file: %v", err)
	}
	if !strings.Contains(string(data), `"MUL-1"`) || !strings.Contains(string(data), `"revision": 5`) {
		t.Fatalf("read cache = %s", data)
	}

	second := run()
	if second["unchanged"] != true || second["revision"] != float64(5) {
		t.Fatalf("second = %#v", second)
	}
	if gotIfNoneMatch[1] != `"i1:5:aaaaaaaaaaaa:bbbbbbbbbbbb"` {
		t.Fatalf("second If-None-Match = %q", gotIfNoneMatch[1])
	}

	third := run()
	if third["changed"] != true || third["revision"] != float64(6) || third["title"] != "new" {
		t.Fatalf("third = %#v", third)
	}
	data, _ = os.ReadFile(filepath.Join(".multica", "read-cache.json"))
	if !strings.Contains(string(data), `"revision": 6`) || !strings.Contains(string(data), "cccccccccccc") {
		t.Fatalf("cache not updated after delta: %s", data)
	}
}

func TestRunIssueCommentListUsesReadCacheAfter(t *testing.T) {
	t.Chdir(t.TempDir())
	writeDaemonTaskMarker(t)
	t.Setenv("MULTICA_TASK_ID", "task-cache-2")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	var queries []string
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.HasSuffix(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1"})
			return
		}
		queries = append(queries, r.URL.RawQuery)
		step++
		if step == 1 {
			json.NewEncoder(w).Encode([]map[string]any{{"id": "c1"}, {"id": "c2"}})
			return
		}
		json.NewEncoder(w).Encode([]map[string]any{{"id": "c3"}})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	run := func() []map[string]any {
		t.Helper()
		cmd := newIssueCommentListTestCmd()
		_ = cmd.Flags().Set("thread", "thread-1")
		out, err := captureStdout(t, func() error { return runIssueCommentList(cmd, []string{"MUL-1"}) })
		if err != nil {
			t.Fatalf("runIssueCommentList: %v", err)
		}
		var m []map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		return m
	}

	if got := run(); len(got) != 2 {
		t.Fatalf("first = %v", got)
	}
	if strings.Contains(queries[0], "after=") {
		t.Fatalf("first request unexpectedly incremental: %q", queries[0])
	}
	if got := run(); len(got) != 1 || got[0]["id"] != "c3" {
		t.Fatalf("second = %v", got)
	}
	if !strings.Contains(queries[1], "after=c2") {
		t.Fatalf("second request = %q, want after=c2", queries[1])
	}
	data, err := os.ReadFile(filepath.Join(".multica", "read-cache.json"))
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	if !strings.Contains(string(data), "c3") {
		t.Fatalf("cache not updated: %s", data)
	}
}
