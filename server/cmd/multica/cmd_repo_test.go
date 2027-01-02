package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func newRepoRegistryTestCmd(serverURL string) *cobra.Command {
	cmd := &cobra.Command{Use: "repo-test"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().StringArray("url", nil, "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().StringSlice("sparse-paths", nil, "")
	cmd.Flags().Bool("clear-sparse-paths", false, "")
	cmd.Flags().String("output", "json", "")
	_ = cmd.Flags().Set("server-url", serverURL)
	_ = cmd.Flags().Set("workspace-id", "ws-1")
	return cmd
}

func TestRunRepoAddAppendsAndDedupes(t *testing.T) {
	initialRepos := []workspaceRepo{{URL: "https://git.example.com/web.git"}}
	var patched []workspaceRepo
	patchCount := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1":
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: initialRepos})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/workspaces/ws-1":
			patchCount++
			var body struct {
				Repos []workspaceRepo `json:"repos"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode patch body: %v", err)
			}
			patched = body.Repos
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: body.Repos})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cmd := newRepoRegistryTestCmd(srv.URL)
	if err := cmd.Flags().Set("url", "https://git.example.com/web.git"); err != nil {
		t.Fatal(err)
	}
	err := runRepoAdd(cmd, []string{
		"https://git.example.com/api.git",
		"https://git.example.com/api.git",
	})
	if err != nil {
		t.Fatalf("runRepoAdd: %v", err)
	}
	if patchCount != 1 {
		t.Fatalf("patchCount = %d, want 1", patchCount)
	}
	if len(patched) != 2 {
		t.Fatalf("patched repos = %+v, want 2 entries", patched)
	}
	if patched[0].URL != "https://git.example.com/web.git" || patched[1].URL != "https://git.example.com/api.git" {
		t.Fatalf("unexpected patched repos: %+v", patched)
	}
}

func TestRunRepoAddUpdatesDescriptionForExistingRepo(t *testing.T) {
	initialRepos := []workspaceRepo{{URL: "https://git.example.com/web.git", Description: "old"}}
	var patched []workspaceRepo

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1":
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: initialRepos})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/workspaces/ws-1":
			var body struct {
				Repos []workspaceRepo `json:"repos"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode patch body: %v", err)
			}
			patched = body.Repos
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: body.Repos})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cmd := newRepoRegistryTestCmd(srv.URL)
	if err := cmd.Flags().Set("description", "new"); err != nil {
		t.Fatal(err)
	}
	if err := runRepoAdd(cmd, []string{"https://git.example.com/web.git"}); err != nil {
		t.Fatalf("runRepoAdd: %v", err)
	}
	if len(patched) != 1 || patched[0].Description != "new" {
		t.Fatalf("patched repos = %+v, want updated description", patched)
	}
}

func TestRunRepoAddRejectsDescriptionForMultipleRepos(t *testing.T) {
	cmd := newRepoRegistryTestCmd("http://127.0.0.1:0")
	if err := cmd.Flags().Set("description", "shared"); err != nil {
		t.Fatal(err)
	}
	err := runRepoAdd(cmd, []string{"https://git.example.com/a.git", "https://git.example.com/b.git"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "--description") {
		t.Fatalf("error = %q, want description guidance", err)
	}
}

func TestRunRepoRemoveDeletesExistingRepos(t *testing.T) {
	initialRepos := []workspaceRepo{
		{URL: "https://git.example.com/web.git"},
		{URL: "https://git.example.com/api.git"},
		{URL: "https://git.example.com/mobile.git"},
	}
	var patched []workspaceRepo

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1":
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: initialRepos})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/workspaces/ws-1":
			var body struct {
				Repos []workspaceRepo `json:"repos"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode patch body: %v", err)
			}
			patched = body.Repos
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: body.Repos})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cmd := newRepoRegistryTestCmd(srv.URL)
	if err := cmd.Flags().Set("url", "https://git.example.com/mobile.git"); err != nil {
		t.Fatal(err)
	}
	if err := runRepoRemove(cmd, []string{"https://git.example.com/web.git"}); err != nil {
		t.Fatalf("runRepoRemove: %v", err)
	}
	if len(patched) != 1 || patched[0].URL != "https://git.example.com/api.git" {
		t.Fatalf("patched repos = %+v, want only api repo", patched)
	}
}

func TestRunRepoRemoveRejectsMissingRepoWithoutPatch(t *testing.T) {
	patchCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1":
			json.NewEncoder(w).Encode(repoWorkspaceResponse{
				ID:    "ws-1",
				Repos: []workspaceRepo{{URL: "https://git.example.com/web.git"}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/workspaces/ws-1":
			patchCount++
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cmd := newRepoRegistryTestCmd(srv.URL)
	err := runRepoRemove(cmd, []string{"https://git.example.com/missing.git"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %q, want not found", err)
	}
	if patchCount != 0 {
		t.Fatalf("patchCount = %d, want 0", patchCount)
	}
}

func TestRunRepoCheckoutForwardsManagedCheckoutMode(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repo/checkout" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode checkout body: %v", err)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer mat_repo_checkout_test" {
			t.Fatalf("Authorization = %q, want task-scoped bearer", got)
		}
		json.NewEncoder(w).Encode(map[string]string{
			"path":        "/work/repo",
			"branch_name": "agent/test/task",
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_AGENT_NAME", "Test Agent")
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_repo_checkout_test")
	t.Setenv("MULTICA_REPO_CHECKOUT_MODE", "isolated")

	previousRef, previousFresh := repoCheckoutRef, repoCheckoutFresh
	repoCheckoutRef, repoCheckoutFresh = "release/v2", true
	defer func() { repoCheckoutRef, repoCheckoutFresh = previousRef, previousFresh }()

	if err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/repo.git"}); err != nil {
		t.Fatalf("runRepoCheckout: %v", err)
	}
	if got := body["checkout_mode"]; got != "isolated" {
		t.Fatalf("checkout_mode = %q, want isolated", got)
	}
	if got := body["ref"]; got != "release/v2" {
		t.Fatalf("ref = %q, want release/v2", got)
	}
	if got := body["retry_busy"]; got != true {
		t.Fatalf("retry_busy = %v, want true", got)
	}
	if got := body["fresh"]; got != true {
		t.Fatalf("fresh = %v, want true", got)
	}
}

func TestRepoCheckoutSummary(t *testing.T) {
	t.Parallel()
	const repoURL = "https://github.com/org/repo.git"
	for _, tc := range []struct {
		name    string
		result  repoCheckoutResult
		want    []string
		notWant []string
	}{
		{
			name:   "new branch",
			result: repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/task"},
			want:   []string{"Checked out " + repoURL + " → /work/repo (branch: agent/test/task)"},
		},
		{
			name:   "kept for local work",
			result: repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/old", Kept: "local_work", UncommittedFiles: 2, UnpushedCommits: 1},
			want: []string{
				"Kept the existing checkout of " + repoURL + " at /work/repo (branch: agent/test/old; 2 uncommitted files, 1 unpushed commit)",
				"nothing was reset, cleaned, or switched; only remote refs were fetched.",
				"re-run with --fresh",
			},
		},
		{
			name:   "kept on the task branch",
			result: repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/task", Kept: "task_branch"},
			want:   []string{"(branch: agent/test/task, this task's branch; 0 uncommitted files, 0 unpushed commits)"},
		},
		{
			name:   "kept on a detached HEAD",
			result: repoCheckoutResult{Path: "/work/repo", Kept: "local_work", UnpushedCommits: 3},
			want:   []string{"(branch: detached HEAD; 0 uncommitted files, 3 unpushed commits)"},
		},
		{
			name:   "fetch failed",
			result: repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/task", FetchError: "git fetch: fatal: unable to access remote"},
			want: []string{
				"Checked out " + repoURL + " → /work/repo (branch: agent/test/task)",
				"\nWarning: fetching the remote failed, so this checkout comes from the cached copy and may be behind the remote.",
				"Fetch error: git fetch: fatal: unable to access remote",
			},
		},
		{
			name:    "kept after a failed fetch",
			result:  repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/task", Kept: "task_branch", FetchError: "git fetch: boom"},
			want:    []string{"nothing was reset, cleaned, or switched.\n", "Warning: fetching the remote failed", "Fetch error: git fetch: boom"},
			notWant: []string{"only remote refs were fetched"},
		},
		{
			name:   "cached commit, nothing fetched",
			result: repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/task", RefreshSkipped: true},
			want: []string{
				"Checked out " + repoURL + " → /work/repo (branch: agent/test/task)",
				"\nNote: the requested commit was already cached, so nothing was fetched and origin/* may be behind the remote.",
			},
		},
		{
			name:    "kept with a cached commit",
			result:  repoCheckoutResult{Path: "/work/repo", BranchName: "agent/test/task", Kept: "task_branch", RefreshSkipped: true},
			want:    []string{"nothing was reset, cleaned, or switched.\n", "nothing was fetched"},
			notWant: []string{"only remote refs were fetched"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := repoCheckoutSummary(repoURL, tc.result)
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("summary missing %q:\n%s", want, got)
				}
			}
			for _, notWant := range tc.notWant {
				if strings.Contains(got, notWant) {
					t.Fatalf("summary contains %q:\n%s", notWant, got)
				}
			}
			if kept := strings.HasPrefix(got, "Kept "); kept != (tc.result.Kept != "") {
				t.Fatalf("summary reads kept=%v for Kept=%q:\n%s", kept, tc.result.Kept, got)
			}
			if warned := strings.Contains(got, "Warning:"); warned != (tc.result.FetchError != "") {
				t.Fatalf("summary warns=%v for FetchError=%q:\n%s", warned, tc.result.FetchError, got)
			}
		})
	}
}

func TestRunRepoCheckoutRequiresTaskCredential(t *testing.T) {
	t.Setenv("MULTICA_DAEMON_PORT", "12345")
	t.Setenv("MULTICA_TOKEN", "")

	err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/repo.git"})
	if err == nil || !strings.Contains(err.Error(), "MULTICA_TOKEN not set") {
		t.Fatalf("runRepoCheckout error = %v, want missing task credential", err)
	}
}

func TestRunRepoCheckoutRetriesServiceUnavailable(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("X-Multica-Retryable", "repo-busy")
			w.Header().Set("Retry-After", "0")
			http.Error(w, "repository busy", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{
			"path":        "/work/repo",
			"branch_name": "agent/test/task",
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_AGENT_NAME", "Test Agent")
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_repo_checkout_test")

	if err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/repo.git"}); err != nil {
		t.Fatalf("runRepoCheckout: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("checkout attempts = %d, want 2", attempts)
	}
}

func TestRunRepoCheckoutDoesNotRetryUnmarkedServiceUnavailable(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, "daemon unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("MULTICA_TOKEN", "mat_repo_checkout_test")
	if err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/repo.git"}); err == nil {
		t.Fatal("runRepoCheckout unexpectedly succeeded")
	}
	if attempts != 1 {
		t.Fatalf("checkout attempts = %d, want 1", attempts)
	}
}

func TestRepoCheckoutRetryDelay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC)
	if got := repoCheckoutRetryDelay("7", now); got != 7*time.Second {
		t.Fatalf("seconds delay = %s, want 7s", got)
	}
	if got := repoCheckoutRetryDelay(now.Add(time.Minute).Format(http.TimeFormat), now); got != 30*time.Second {
		t.Fatalf("capped date delay = %s, want 30s", got)
	}
	if got := repoCheckoutRetryDelay("invalid", now); got != time.Second {
		t.Fatalf("default delay = %s, want 1s", got)
	}
}

func TestRunRepoAddSetsAndClearsSparsePaths(t *testing.T) {
	currentRepos := []workspaceRepo{{URL: "https://git.example.com/mono.git"}}
	var patched []workspaceRepo

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1":
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: currentRepos})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/workspaces/ws-1":
			var body struct {
				Repos []workspaceRepo `json:"repos"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode patch body: %v", err)
			}
			patched = body.Repos
			currentRepos = body.Repos
			json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: body.Repos})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cmd := newRepoRegistryTestCmd(srv.URL)
	if err := cmd.Flags().Set("sparse-paths", "services/api/,packages/shared"); err != nil {
		t.Fatal(err)
	}
	if err := runRepoAdd(cmd, []string{"https://git.example.com/mono.git"}); err != nil {
		t.Fatalf("runRepoAdd set sparse paths: %v", err)
	}
	if len(patched) != 1 || strings.Join(patched[0].SparsePaths, ",") != "services/api,packages/shared" {
		t.Fatalf("patched sparse_paths = %+v", patched)
	}

	clearCmd := newRepoRegistryTestCmd(srv.URL)
	if err := clearCmd.Flags().Set("clear-sparse-paths", "true"); err != nil {
		t.Fatal(err)
	}
	if err := runRepoAdd(clearCmd, []string{"https://git.example.com/mono.git"}); err != nil {
		t.Fatalf("runRepoAdd clear sparse paths: %v", err)
	}
	if len(patched) != 1 || len(patched[0].SparsePaths) != 0 {
		t.Fatalf("expected cleared sparse_paths, got %+v", patched)
	}
}

func TestRunRepoCheckoutForwardsSparseOptionsAndRejectsInvalid(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode checkout body: %v", err)
		}
		json.NewEncoder(w).Encode(repoCheckoutResult{
			Path:        "/work/mono",
			BranchName:  "agent/test/task",
			SparsePaths: []string{"services/api", "packages/shared"},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_AGENT_NAME", "Test Agent")
	t.Setenv("MULTICA_TASK_ID", "task-1")
	t.Setenv("MULTICA_TOKEN", "mat_repo_checkout_test")

	prevSparse, prevNoSparse := repoCheckoutSparsePaths, repoCheckoutNoSparse
	defer func() { repoCheckoutSparsePaths, repoCheckoutNoSparse = prevSparse, prevNoSparse }()

	repoCheckoutSparsePaths = []string{"services/api/", "packages/shared"}
	repoCheckoutNoSparse = false
	if err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/mono.git"}); err != nil {
		t.Fatalf("runRepoCheckout sparse: %v", err)
	}
	rawSparse, ok := body["sparse_paths"].([]any)
	if !ok || len(rawSparse) != 2 || rawSparse[0] != "services/api" || rawSparse[1] != "packages/shared" {
		t.Fatalf("sparse_paths body = %#v", body["sparse_paths"])
	}

	// Mutually exclusive flags fail locally before hitting daemon.
	repoCheckoutSparsePaths = []string{"services/api"}
	repoCheckoutNoSparse = true
	if err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/mono.git"}); err == nil || !strings.Contains(err.Error(), "--no-sparse") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}

	// Invalid sparse path fails locally before hitting daemon.
	repoCheckoutSparsePaths = []string{"../escape"}
	repoCheckoutNoSparse = false
	if err := runRepoCheckout(&cobra.Command{}, []string{"https://github.com/org/mono.git"}); err == nil || !strings.Contains(err.Error(), "invalid sparse checkout path") {
		t.Fatalf("expected invalid path error, got %v", err)
	}

	// Explicitly passing empty --sparse-paths "" fails locally instead of silently falling back.
	emptyFlagCmd := &cobra.Command{}
	emptyFlagCmd.Flags().StringSliceVar(&repoCheckoutSparsePaths, "sparse-paths", nil, "")
	if err := emptyFlagCmd.Flags().Set("sparse-paths", ""); err != nil {
		t.Fatal(err)
	}
	repoCheckoutNoSparse = false
	if err := runRepoCheckout(emptyFlagCmd, []string{"https://github.com/org/mono.git"}); err == nil || !strings.Contains(err.Error(), "--sparse-paths requires at least one directory") {
		t.Fatalf("expected empty --sparse-paths error, got %v", err)
	}
}

func TestRepoCheckoutSparseNotice(t *testing.T) {
	t.Parallel()
	const repoURL = "https://github.com/org/mono.git"

	freshSparse := repoCheckoutSummaryWithOptions(repoURL, repoCheckoutResult{
		Path:        "/work/mono",
		BranchName:  "agent/test/task",
		SparsePaths: []string{"services/api", "packages/shared"},
	}, []string{"services/api", "packages/shared"}, false)
	if !strings.Contains(freshSparse, "Sparse checkout (cone mode): materialized directories: services/api, packages/shared") {
		t.Fatalf("missing sparse summary:\n%s", freshSparse)
	}
	if !strings.Contains(freshSparse, "git -C /work/mono sparse-checkout add <dir>") {
		t.Fatalf("missing sparse expand hint:\n%s", freshSparse)
	}

	keptMismatch := repoCheckoutSummaryWithOptions(repoURL, repoCheckoutResult{
		Path:        "/work/mono",
		BranchName:  "agent/test/old",
		Kept:        "local_work",
		SparsePaths: []string{"services/api"},
	}, []string{"apps/web"}, false)
	if !strings.Contains(keptMismatch, "requested --sparse-paths (apps/web) was not applied") {
		t.Fatalf("missing kept mismatch notice:\n%s", keptMismatch)
	}

	keptNoSparse := repoCheckoutSummaryWithOptions(repoURL, repoCheckoutResult{
		Path:        "/work/mono",
		BranchName:  "agent/test/old",
		Kept:        "local_work",
		SparsePaths: []string{"services/api"},
	}, nil, true)
	if !strings.Contains(keptNoSparse, "--no-sparse was not applied") {
		t.Fatalf("missing kept --no-sparse notice:\n%s", keptNoSparse)
	}
}

func TestRunRepoCheckoutReportsBusyRepositoryWhenWaitEnds(t *testing.T) {
	tests := []struct {
		name string
		// handle answers the n-th (1-based) checkout request; cancel ends the
		// caller's context.
		handle   func(w http.ResponseWriter, r *http.Request, n int32, cancel context.CancelFunc)
		wantBusy bool
	}{
		{
			// The daemon holds a busy request while it waits for the repository
			// lock, so the deadline usually expires mid-request.
			name: "deadline during retry request",
			handle: func(w http.ResponseWriter, r *http.Request, n int32, _ context.CancelFunc) {
				if n == 1 {
					w.Header().Set("X-Multica-Retryable", "repo-busy")
					w.Header().Set("Retry-After", "0")
					http.Error(w, "repository busy", http.StatusServiceUnavailable)
					return
				}
				// Drain the body so the server notices the client hanging up.
				io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
			},
			wantBusy: true,
		},
		{
			name: "deadline during Retry-After wait",
			handle: func(w http.ResponseWriter, r *http.Request, _ int32, _ context.CancelFunc) {
				w.Header().Set("X-Multica-Retryable", "repo-busy")
				w.Header().Set("Retry-After", "10")
				http.Error(w, "repository busy", http.StatusServiceUnavailable)
			},
			wantBusy: true,
		},
		{
			name: "caller cancels during retry request",
			handle: func(w http.ResponseWriter, r *http.Request, n int32, cancel context.CancelFunc) {
				if n == 1 {
					w.Header().Set("X-Multica-Retryable", "repo-busy")
					w.Header().Set("Retry-After", "0")
					http.Error(w, "repository busy", http.StatusServiceUnavailable)
					return
				}
				cancel()
				io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tt.handle(w, r, attempts.Add(1), cancel)
			}))
			defer srv.Close()

			t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_AGENT_NAME", "Test Agent")
			t.Setenv("MULTICA_TASK_ID", "task-1")
			t.Setenv("MULTICA_TOKEN", "mat_repo_checkout_test")

			cmd := &cobra.Command{}
			cmd.SetContext(ctx)
			err := runRepoCheckout(cmd, []string{"https://github.com/org/repo.git"})
			if err == nil {
				t.Fatal("runRepoCheckout unexpectedly succeeded")
			}
			if strings.Contains(err.Error(), "connect to daemon") {
				t.Fatalf("error = %q, must not blame the daemon connection", err)
			}
			if got := strings.Contains(err.Error(), "busy with another checkout"); got != tt.wantBusy {
				t.Fatalf("error = %q, busy message = %v, want %v", err, got, tt.wantBusy)
			}
			if !tt.wantBusy && !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %q, want the caller's cancellation", err)
			}
		})
	}
}

func TestRepoMutationConfirmation(t *testing.T) {
	const url = "https://user:secret@git.example.com/web.git"
	const other = "git@example.com:org/api.git"
	web := workspaceRepo{URL: url}
	api := workspaceRepo{URL: other}
	sparse := workspaceRepo{URL: url, SparsePaths: []string{"src"}}
	for _, tc := range []struct {
		name              string
		initial, response []workspaceRepo
		args              []string
		flags             map[string]string
		remove            bool
		action            string
	}{
		{name: "ignored add", response: []workspaceRepo{}},
		{name: "partial add", args: []string{other, url}, response: []workspaceRepo{api}},
		{name: "ignored description", initial: []workspaceRepo{web}, response: []workspaceRepo{web}, flags: map[string]string{"description": "new"}},
		{name: "ignored sparse paths", initial: []workspaceRepo{web}, response: []workspaceRepo{web}, flags: map[string]string{"sparse-paths": "src"}},
		{name: "ignored clear", initial: []workspaceRepo{sparse}, response: []workspaceRepo{sparse}, flags: map[string]string{"clear-sparse-paths": "true"}},
		{name: "ignored removal", initial: []workspaceRepo{web}, response: []workspaceRepo{web}, remove: true},
		{name: "partial removal", initial: []workspaceRepo{api, web}, args: []string{other, url}, response: []workspaceRepo{web}, remove: true},
		{name: "null registry", initial: []workspaceRepo{web}, remove: true},
		{name: "last removal", initial: []workspaceRepo{web}, remove: true, response: []workspaceRepo{}, action: "removed"},
		{name: "add with unrelated entry", response: []workspaceRepo{api, sparse}, action: "added"},
		{name: "normalized update", initial: []workspaceRepo{web}, flags: map[string]string{"description": " new "}, response: []workspaceRepo{{URL: url, Description: "new"}}, action: "updated"},
		{name: "already present", initial: []workspaceRepo{web}, flags: map[string]string{"description": " "}, action: "noop"},
		{name: "normalized sparse paths", initial: []workspaceRepo{web}, flags: map[string]string{"sparse-paths": "src/,docs"}, response: []workspaceRepo{{URL: url, SparsePaths: []string{"docs", "src"}}}, action: "updated"},
		{name: "clear", initial: []workspaceRepo{sparse}, response: []workspaceRepo{web}, flags: map[string]string{"clear-sparse-paths": "true"}, action: "updated"},
	} {
		for _, format := range []string{"json", "table"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					repos := tc.initial
					if r.Method == http.MethodPatch {
						if tc.action == "noop" {
							t.Error("unexpected PATCH")
						}
						repos = tc.response
					}
					json.NewEncoder(w).Encode(repoWorkspaceResponse{ID: "ws-1", Repos: repos})
				}))
				defer srv.Close()
				cmd := newRepoRegistryTestCmd(srv.URL)
				for key, val := range tc.flags {
					if err := cmd.Flags().Set(key, val); err != nil {
						t.Fatal(err)
					}
				}
				cmd.Flags().Set("output", format)
				run := runRepoAdd
				if tc.remove {
					run = runRepoRemove
				}
				args := tc.args
				if args == nil {
					args = []string{url}
				}
				out, err := captureStdout(t, func() error { return run(cmd, args) })
				if tc.action == "" {
					if err == nil || !strings.Contains(err.Error(), "confirm") || strings.Contains(err.Error(), "secret") || out != "" {
						t.Errorf("expected safe failure without output, got %q, %v", out, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if format == "table" {
					if tc.action == "noop" {
						if strings.TrimSpace(out) != "No repository changes." {
							t.Error(out)
						}
					} else if !strings.Contains(strings.ToLower(out), tc.action) || !strings.Contains(out, url) {
						t.Error(out)
					}
					return
				}
				var result repoMutationResult
				if err := json.Unmarshal([]byte(out), &result); err != nil {
					t.Fatal(err)
				}
				want := repoMutationResult{WorkspaceID: "ws-1", Repos: tc.response}
				switch tc.action {
				case "noop":
					want.Repos = tc.initial
				case "added":
					want.Added = []workspaceRepo{sparse}
				case "updated":
					want.Updated = tc.response
				case "removed":
					want.Removed = tc.initial
				}
				if !reflect.DeepEqual(result, want) {
					t.Errorf("got %+v, want %+v", result, want)
				}
			})
		}
	}
}
