package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
)

func TestRepoCheckoutHandlerSparsePrecedenceAndValidation(t *testing.T) {
	t.Parallel()

	const (
		workspaceID = "ws-sparse"
		repoURL     = "https://github.com/org/monorepo.git"
		taskID      = "task-1"
	)

	cache := &recordingRepoCache{lookupPath: "/cache/monorepo.git"}
	root := t.TempDir()
	wsRepos := []RepoData{{URL: repoURL, SparsePaths: []string{"packages/workspace-default"}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/daemon/workspaces/"+workspaceID+"/repos" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(WorkspaceReposResponse{
			WorkspaceID:  workspaceID,
			Repos:        wsRepos,
			ReposVersion: "v1",
		})
	}))
	t.Cleanup(srv.Close)
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, root, cache)
	d.client = NewClient(srv.URL)
	d.workspaces[workspaceID] = newWorkspaceState(workspaceID, nil, "v1", wsRepos, nil)

	callCheckout := func(req repoCheckoutRequest) *httptest.ResponseRecorder {
		req.URL = repoURL
		req.WorkspaceID = workspaceID
		req.WorkDir = root
		req.TaskID = taskID
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(bytes.NewReader(body)))
		return rec
	}

	// 1. Workspace repo default applies when neither CLI nor task overrides it.
	rec := callCheckout(repoCheckoutRequest{})
	if rec.Code != http.StatusOK {
		t.Fatalf("workspace default status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().SparsePaths; !slices.Equal(got, []string{"packages/workspace-default"}) {
		t.Fatalf("workspace default SparsePaths = %v", got)
	}

	// 2. Task-level (project github_repo) sparse paths override workspace default.
	d.registerTaskRepos(workspaceID, taskID, []RepoData{
		{URL: repoURL, SparsePaths: []string{"services/project-service", "packages/shared"}, WorktreeShared: &util.WorktreeShared{Paths: []string{"web/deps/"}, TTL: "0"}},
	})
	d.waitBackgroundSyncs()

	rec = callCheckout(repoCheckoutRequest{})
	if rec.Code != http.StatusOK {
		t.Fatalf("project default status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().SparsePaths; !slices.Equal(got, []string{"services/project-service", "packages/shared"}) {
		t.Fatalf("project default SparsePaths = %v", got)
	}

	if got := cache.lastCreateParams().WorktreeShared; got == nil || got.TTL != "0" || !slices.Equal(got.Paths, []string{"web/deps"}) {
		t.Fatalf("missing project sharing policy: %+v", got)
	}
	if d.taskRepoSharing(workspaceID, "another-task", repoURL) != nil {
		t.Fatal("cross-task policy leak")
	}

	// 3. Explicit CLI --sparse-paths overrides project & workspace defaults.
	rec = callCheckout(repoCheckoutRequest{SparsePaths: []string{"apps/web/"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("cli override status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().SparsePaths; !slices.Equal(got, []string{"apps/web"}) {
		t.Fatalf("cli override SparsePaths = %v", got)
	}

	// 4. Explicit --no-sparse forces full checkout despite project & workspace defaults.
	rec = callCheckout(repoCheckoutRequest{NoSparse: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("no-sparse status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().SparsePaths; len(got) != 0 {
		t.Fatalf("no-sparse SparsePaths = %v, want empty", got)
	}

	// 5. --no-sparse combined with --sparse-paths is rejected with HTTP 400.
	rec = callCheckout(repoCheckoutRequest{NoSparse: true, SparsePaths: []string{"apps/web"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mutually exclusive status = %d, want 400", rec.Code)
	}

	// 6. Invalid sparse path is rejected with HTTP 400 before hitting repocache.
	rec = callCheckout(repoCheckoutRequest{SparsePaths: []string{"../escape"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid path status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid sparse checkout path") {
		t.Fatalf("unexpected error body: %q", rec.Body.String())
	}

	// 7. Clearing task refs also clears task-scoped sparse paths (falling back to workspace default).
	d.clearTaskRepoRefs(workspaceID, taskID)
	if d.taskRepoSharing(workspaceID, taskID, repoURL) != nil {
		t.Fatal("stale policy after cleanup")
	}
	rec = callCheckout(repoCheckoutRequest{})
	if rec.Code != http.StatusOK {
		t.Fatalf("post-clear status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().SparsePaths; !slices.Equal(got, []string{"packages/workspace-default"}) {
		t.Fatalf("post-clear SparsePaths = %v, want workspace default", got)
	}
}
