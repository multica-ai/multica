package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRepoCheckoutArgvProcess(t *testing.T) {
	if os.Getenv("MULTICA_TEST_REPO_CHECKOUT_ARGV") != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		t.Fatal("missing CLI argv")
	}
	// TestMain clears task variables; restore only synthetic context here.
	serverURL := os.Getenv("MULTICA_TEST_REPO_CHECKOUT_SERVER")
	t.Setenv("MULTICA_SERVER_URL", serverURL)
	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(serverURL, "http://127.0.0.1:"))
	t.Setenv("MULTICA_TOKEN", "mat_SYNTHETIC_ONLY")
	t.Setenv("MULTICA_WORKSPACE_ID", "11111111-1111-4111-8111-111111111111")
	t.Setenv("MULTICA_TASK_ID", "22222222-2222-4222-8222-222222222222")
	t.Setenv("MULTICA_AGENT_NAME", "Sandbox fixture")
	t.Setenv("MULTICA_REPO_CHECKOUT_MODE", os.Getenv("MULTICA_TEST_REPO_CHECKOUT_MODE"))
	rootCmd.SetArgs(os.Args[separator+1:])
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestRepoCheckoutIsolationModeArgv(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, hint, wantMode string
		args                 []string
		wantFresh            bool
		wantRef              string
		wantSparse           []string
		wantNoSparse         bool
	}{
		{name: "default"},
		{name: "managed hint", hint: " isolated ", wantMode: "isolated"},
		{name: "explicit isolated", args: []string{"--isolated"}, wantMode: "isolated"},
		{name: "explicit overrides hint", hint: "unsupported-hint", args: []string{"--isolated"}, wantMode: "isolated"},
		{name: "false preserves managed hint", hint: "isolated", args: []string{"--isolated=false"}, wantMode: "isolated"},
		{name: "ref and fresh", args: []string{"--isolated", "--ref", "release/v2", "--fresh"}, wantMode: "isolated", wantRef: "release/v2", wantFresh: true},
		{name: "isolated sparse checkout", args: []string{"--isolated", "--sparse-paths", "packages/ui,apps/web"}, wantMode: "isolated", wantSparse: []string{"packages/ui", "apps/web"}},
		{name: "isolated full checkout", args: []string{"--isolated", "--no-sparse"}, wantMode: "isolated", wantNoSparse: true},
		{name: "false preserves sparse checkout", args: []string{"--isolated=false", "--sparse-paths", "src"}, wantSparse: []string{"src"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/repo/checkout" {
					http.NotFound(w, r)
					return
				}
				if r.Header.Get("Authorization") != "Bearer mat_SYNTHETIC_ONLY" {
					t.Error("checkout did not carry the task credential")
					http.Error(w, "missing task credential", http.StatusUnauthorized)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode checkout request: %v", err)
					http.Error(w, "invalid body", http.StatusBadRequest)
					return
				}
				requests <- body
				_ = json.NewEncoder(w).Encode(map[string]string{"path": "/work/repo", "branch_name": "agent/fixture/task"})
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			argv := []string{"-test.run=^TestRepoCheckoutArgvProcess$", "--", "repo", "checkout", "https://example.test/org/repo.git"}
			child := exec.CommandContext(ctx, executable, append(argv, tc.args...)...)
			child.Env = append(os.Environ(),
				"MULTICA_TEST_REPO_CHECKOUT_ARGV=1",
				"MULTICA_TEST_REPO_CHECKOUT_SERVER="+server.URL,
				"MULTICA_TEST_REPO_CHECKOUT_MODE="+tc.hint,
			)
			output, err := child.CombinedOutput()
			if err != nil {
				t.Fatalf("checkout argv failed: %v\n%s", err, output)
			}
			select {
			case body := <-requests:
				if body["checkout_mode"] != tc.wantMode || body["fresh"] != tc.wantFresh || body["ref"] != tc.wantRef {
					t.Errorf("mode/fresh/ref = %v/%v/%v, want %q/%v/%q", body["checkout_mode"], body["fresh"], body["ref"], tc.wantMode, tc.wantFresh, tc.wantRef)
				}
				sparseJSON, _ := json.Marshal(body["sparse_paths"])
				wantSparseJSON, _ := json.Marshal(tc.wantSparse)
				if string(sparseJSON) != string(wantSparseJSON) || (body["no_sparse"] == true) != tc.wantNoSparse {
					t.Errorf("sparse/no_sparse = %s/%v, want %s/%v", sparseJSON, body["no_sparse"], wantSparseJSON, tc.wantNoSparse)
				}
				if body["retry_busy"] != true || body["task_id"] != "22222222-2222-4222-8222-222222222222" || body["workspace_id"] != "11111111-1111-4111-8111-111111111111" {
					t.Errorf("checkout lost task context: %+v", body)
				}
			default:
				t.Fatal("checkout made no daemon request")
			}
		})
	}
}
