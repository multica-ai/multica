package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readToolReadLog(t *testing.T, path string) []ToolReadRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tool read log: %v", err)
	}
	var out []ToolReadRecord
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec ToolReadRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode tool read line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestGetJSONRecordsToolReadMetadata(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "tool_reads.jsonl")
	t.Setenv(ToolReadLogEnv, logPath)
	body := `{"ok":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	client := NewAPIClient(srv.URL, "ws-1", "test-token")
	client.Command = "issue get"
	var out map[string]any
	if err := client.GetJSON(context.Background(), "/api/issues/issue-1?fields=id", &out); err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	recs := readToolReadLog(t, logPath)
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Command != "issue get" {
		t.Errorf("command = %q, want issue get", rec.Command)
	}
	if rec.ArgsDigest == "" || len(rec.ArgsDigest) > 64 {
		t.Errorf("args_digest = %q, want short digest", rec.ArgsDigest)
	}
	if rec.ResultBytes != int64(len(body)) {
		t.Errorf("result_bytes = %d, want %d", rec.ResultBytes, len(body))
	}
	if rec.Truncated {
		t.Error("truncated = true, want false")
	}
	if rec.DurationMS < 0 {
		t.Errorf("duration_ms = %d, want >= 0", rec.DurationMS)
	}
}

func TestGetJSONWithHeadersRecordsTruncation(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "tool_reads.jsonl")
	t.Setenv(ToolReadLogEnv, logPath)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Comments-Truncated", "true")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	// No explicit Command: the path fallback labels the read.
	client := NewAPIClient(srv.URL, "ws-1", "test-token")
	var out []map[string]any
	if _, err := client.GetJSONWithHeaders(context.Background(), "/api/issues/issue-1/comments?roots_only=true", &out); err != nil {
		t.Fatalf("GetJSONWithHeaders: %v", err)
	}
	recs := readToolReadLog(t, logPath)
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1", len(recs))
	}
	if recs[0].Command != "issue comment list" {
		t.Errorf("command = %q, want issue comment list", recs[0].Command)
	}
	if !recs[0].Truncated {
		t.Error("truncated = false, want true from X-Comments-Truncated")
	}
}

func TestToolReadCommandForPath(t *testing.T) {
	cases := map[string]string{
		"/api/issues":          "issue list",
		"/api/issues?limit=10": "issue list",
		"/api/issues/MUL-1":    "issue get",
		"/api/issues/11111111-1111-1111-1111-111111111111?fields=id": "issue get",
		"/api/issues/issue-1/comments":                               "issue comment list",
		"/api/other":                                                 "http get",
	}
	for path, want := range cases {
		if got := toolReadCommandForPath(path); got != want {
			t.Errorf("toolReadCommandForPath(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestRecordToolReadSkippedWithoutLogEnv(t *testing.T) {
	t.Setenv(ToolReadLogEnv, "")
	RecordToolRead(ToolReadRecord{Command: "issue get", ResultBytes: 1})
}
