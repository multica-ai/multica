package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunWarningSummary(t *testing.T) {
	tests := []struct {
		run  string
		want string
	}{
		{run: `{"status":"completed","result":{"output":"done"}}`},
		{run: `{"status":"completed","result":null}`},
		{run: `{"status":"completed","result":{"warnings":[{"code":"safeguards_interrupted","category":"frontier_llm","stops":1}]}}`, want: "warning: safety classifier (frontier_llm)"},
		{run: `{"status":"completed","result":{"warnings":[{"code":"safeguards_interrupted"}]}}`, want: "warning: safety classifier"},
		{run: `{"status":"completed","result":{"warnings":[{"code":""},{"code":"something_new"}]}}`, want: "warning: something_new"},
	}
	for _, tt := range tests {
		var run map[string]any
		if err := json.Unmarshal([]byte(tt.run), &run); err != nil {
			t.Fatal(err)
		}
		if got := runWarningSummary(run); got != tt.want {
			t.Errorf("runWarningSummary(%s) = %q, want %q", tt.run, got, tt.want)
		}
	}
}

// The table column is cut at 50 characters; the category must survive it.
func TestRunIssueRunsTableShowsRunWarning(t *testing.T) {
	issueID := "1881a167-4bb6-4602-944b-f40ce4192fe6"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/" + issueID + "/task-runs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": "abcd1234-0000-0000-0000-000000000000", "agent_id": "agent-1", "status": "completed",
				"result": map[string]any{"warnings": []any{map[string]any{"code": "safeguards_interrupted", "category": "frontier_llm", "stops": 1}}},
			}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	out, err := captureStdout(t, func() error { return runIssueRuns(newIssueRunsTestCmd(t, "table"), []string{issueID}) })
	if err != nil {
		t.Fatalf("issue runs: %v", err)
	}
	if !strings.Contains(out, "warning: safety classifier (frontier_llm)") {
		t.Fatalf("table output = %q", out)
	}
}
