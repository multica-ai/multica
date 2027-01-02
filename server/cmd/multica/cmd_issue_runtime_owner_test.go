package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
)

func TestIssueUpdateRuntimeOwnerFlag(t *testing.T) {
	t.Cleanup(func() {
		_ = issueUpdateCmd.Flags().Set("runtime-owner", "")
		issueUpdateCmd.Flags().Lookup("runtime-owner").Changed = false
	})

	if !slices.Contains(validIssueDetailFields, "runtime_owner_user_id") {
		t.Fatal("validIssueDetailFields must include runtime_owner_user_id")
	}
	if slices.Contains(validIssueFields, "runtime_owner_user_id") {
		t.Fatal("validIssueFields must not include detail-only runtime_owner_user_id")
	}

	const issueID = "11111111-1111-4111-8111-111111111111"
	var gotBodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut && r.URL.Path == "/api/issues/"+issueID {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			gotBodies = append(gotBodies, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TEST-1"})
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_TOKEN", "mat_SYNTHETIC_ONLY")
	t.Setenv("MULTICA_WORKSPACE_ID", "11111111-1111-4111-8111-111111111111")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "config"))

	for _, tc := range []struct {
		flag string
		want any
	}{
		{flag: "me", want: "me"},
		{flag: "22222222-2222-4222-8222-222222222222", want: "22222222-2222-4222-8222-222222222222"},
		{flag: "default", want: nil},
		{flag: "creator", want: nil},
		{flag: "", want: nil},
	} {
		if err := issueUpdateCmd.Flags().Set("runtime-owner", tc.flag); err != nil {
			t.Fatalf("set --runtime-owner=%q: %v", tc.flag, err)
		}
		if err := runIssueUpdate(issueUpdateCmd, []string{issueID}); err != nil {
			t.Fatalf("runIssueUpdate(%q): %v", tc.flag, err)
		}
		body := gotBodies[len(gotBodies)-1]
		got, exists := body["runtime_owner_user_id"]
		if !exists || got != tc.want {
			t.Fatalf("flag %q sent runtime_owner_user_id=(%v, exists=%v), want (%v, true)", tc.flag, got, exists, tc.want)
		}
	}
}
