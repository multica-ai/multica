package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/repocache"
)

// multica-ai/multica#12723: in Managed Bot mode a clean runtime — empty repo
// cache, no GitHub credentials on the host — must be able to clone and refresh
// a private repository with the workspace GitHub App token alone. Before the
// fix the cache clone ran with host credentials only and the checkout failed
// with "repo is configured but not synced".
func TestRepoCheckoutHandler_ManagedBotClonesEmptyCacheWithoutHostCredentials(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	isolateHostGitCredentials(t)

	const token = "ghs_clone_token_12723"
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))

	// A private Git remote that only accepts the GitHub App token.
	projectRoot := t.TempDir()
	servedRepo := filepath.Join(projectRoot, "acme", "demo.git")
	seed := t.TempDir()
	mustGit(t, "init", "-q", "-b", "main", seed)
	mustGit(t, "-C", seed, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "first")
	mustGit(t, "clone", "-q", "--bare", seed, servedRepo)
	mustGit(t, "-C", servedRepo, "config", "http.receivepack", "true")
	backend := &cgi.Handler{
		Path: gitPath,
		Args: []string{"http-backend"},
		Env:  []string{"GIT_PROJECT_ROOT=" + projectRoot, "GIT_HTTP_EXPORT_ALL=1"},
	}
	var unauthenticated atomic.Int32
	gitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != wantAuth {
			unauthenticated.Add(1)
			w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer gitSrv.Close()
	repoURL := gitSrv.URL + "/acme/demo.git"
	prevBase := managedGitHubRemoteBase
	managedGitHubRemoteBase = gitSrv.URL
	t.Cleanup(func() { managedGitHubRemoteBase = prevBase })

	var tokenMints atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/daemon/workspaces/ws-1/repos":
			_ = json.NewEncoder(w).Encode(WorkspaceReposResponse{
				WorkspaceID:  "ws-1",
				Repos:        []RepoData{{URL: repoURL}},
				ReposVersion: "v1",
				Settings:     json.RawMessage(`{"agent_git_identity_mode":"bot"}`),
			})
		case "/api/daemon/workspaces/ws-1/github/repo-token":
			tokenMints.Add(1)
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
				Managed:  true,
				Token:    token,
				BotLogin: "multica[bot]",
				BotEmail: "1+multica[bot]@users.noreply.github.com",
				Owner:    "acme",
				Repo:     "demo",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	cacheRoot := t.TempDir()
	d := newTestDaemonForHealth(t, api.URL)
	d.repoCache = repocache.New(cacheRoot, discardLogger())
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))

	checkout := func(taskID string) repocache.WorktreeResult {
		t.Helper()
		workDir := t.TempDir()
		tokenName := "mat_" + taskID
		d.registerActiveRepoCheckoutTask(tokenName, activeRepoCheckoutTask{
			WorkspaceID:          "ws-1",
			TaskID:               taskID,
			AgentName:            "Emacs",
			WorkDir:              workDir,
			RuntimeOwnerID:       "owner-1",
			InitiatorID:          "owner-1",
			AgentGitIdentityMode: "bot",
		})
		payload, _ := json.Marshal(repoCheckoutRequest{URL: repoURL, WorkspaceID: "ws-1", TaskID: taskID, WorkDir: workDir})
		req := httptest.NewRequest(http.MethodPost, "/repo/checkout", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+tokenName)
		rec := httptest.NewRecorder()
		d.repoCheckoutHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("checkout status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		var result repocache.WorktreeResult
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("decode checkout result: %v (%s)", err, rec.Body.String())
		}
		return result
	}

	// Empty cache: the initial bare clone must authenticate with the App token.
	first := checkout("11111111-1111-1111-1111-111111111111")
	if first.FetchError != "" {
		t.Fatalf("unexpected fetch error on first checkout: %s", first.FetchError)
	}
	if got := tokenMints.Load(); got != 1 {
		t.Fatalf("token mints for one checkout = %d, want 1 (clone and identity share one token)", got)
	}

	// Warm cache: the refresh fetch must authenticate too, so a new remote
	// commit reaches the next checkout instead of a stale snapshot.
	mustGit(t, "-C", seed, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "second")
	mustGit(t, "-C", seed, "push", "-q", servedRepo, "main")
	second := checkout("22222222-2222-2222-2222-222222222222")
	if second.FetchError != "" {
		t.Fatalf("cache refresh fetch failed: %s", second.FetchError)
	}
	out, err := exec.Command("git", "-C", second.Path, "log", "-1", "--format=%s").Output()
	if err != nil || strings.TrimSpace(string(out)) != "second" {
		t.Fatalf("second checkout HEAD = %q (err %v), want the new remote commit", strings.TrimSpace(string(out)), err)
	}

	// The token is passed per command only: it must not be written into the
	// shared cache's Git config or the checkout's.
	for _, root := range []string{cacheRoot, first.Path, second.Path} {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, "config") {
				return nil
			}
			raw, _ := os.ReadFile(path)
			if strings.Contains(string(raw), token) || strings.Contains(strings.ToLower(string(raw)), "extraheader") {
				t.Fatalf("managed token persisted in %s:\n%s", path, raw)
			}
			return nil
		})
	}
}

// isolateHostGitCredentials gives git subprocesses a host with no credential
// helpers, stored credentials, or system/global config, like a fresh container.
func isolateHostGitCredentials(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ASKPASS", "")
	t.Setenv("SSH_ASKPASS", "")
	t.Setenv("GIT_CONFIG_COUNT", "")
}

func mustGit(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
