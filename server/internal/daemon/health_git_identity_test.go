package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestBuildGitIdentityBlock(t *testing.T) {
	if got := execenv.BuildGitIdentityBlock("host", "Emacs", "Alice", "alice", "MUL-1", ""); got != "" {
		t.Fatalf("expected empty block in host mode, got %q", got)
	}
	got := execenv.BuildGitIdentityBlock("bot", "Emacs", "Alice", "alice-gh", "MUL-10855", "")
	if !strings.Contains(got, "`Emacs (Multica)`") || !strings.Contains(got, "Requested by: alice-gh ·") || !strings.Contains(got, "Issue: MUL-10855") {
		t.Fatalf("unexpected bot git identity block:\n%s", got)
	}
	for _, login := range []string{"alice-gh", "@alice-gh"} {
		if block := execenv.BuildGitIdentityBlock("bot", "Emacs", "Alice", login, "MUL-10855", ""); strings.Contains(block, "@alice-gh") {
			t.Fatalf("attribution for login %q must not @mention the requester on GitHub:\n%s", login, block)
		}
	}
	// Only an "@" that GitHub would read as a mention goes; addresses stay whole.
	for name, want := range map[string]string{
		"@alice":                        "alice",
		"@@alice":                       "alice",
		"Alice (@alice)":                "Alice (alice)",
		"dev-@alice":                    "dev-alice",
		"dev-@alice.":                   "dev-alice.",
		"dev@example.test":              "dev@example.test",
		"dev-@example.test":             "dev-@example.test",
		"dev+@example.test":             "dev+@example.test",
		"Dev <dev-@a-b.test> or @alice": `Dev \<dev-@a-b.test> or alice`,
	} {
		for _, got := range []string{
			execenv.BuildGitIdentityBlock("bot", "Emacs", name, "", "MUL-1", ""),
			execenv.BuildGitIdentityBlock("bot", "Emacs", "", "", "MUL-1", name),
			execenv.BuildGitIdentityBlock("bot", name, "Alice", "", "MUL-1", ""),
		} {
			if !strings.Contains(got, ": "+want+" · ") {
				t.Errorf("attribution for %q: want %q in:\n%s", name, want, got)
			}
		}
	}
	if block := execenv.BuildGitIdentityBlock("bot", "@", "@", "", "MUL-1", "Nightly"); !strings.Contains(block, "`Agent: Multica Agent · Triggered by Autopilot: Nightly · Issue: MUL-1`") {
		t.Fatalf("a name that is only an @ must fall back:\n%s", block)
	}
	if strings.Contains(got, "MULTICA_GH_PATH") {
		t.Fatalf("default git identity block must not advertise MULTICA_GH_PATH when relay is inactive:\n%s", got)
	}
	proxy := execenv.BuildGitIdentityBlockWithAuth("bot", "Emacs", "Alice", "alice-gh", "MUL-10855", "", execenv.GitHubCLIAuthManagedProxy)
	if !strings.Contains(proxy, `"$MULTICA_GH_PATH"`) || !strings.Contains(proxy, `"$MULTICA_CLI_PATH" gh`) || !strings.Contains(proxy, "fall back to local `gh` on personal local runtimes") {
		t.Fatalf("managed proxy git identity block missing proxy entrypoints or fallback guidance:\n%s", proxy)
	}
	relay := execenv.BuildGitIdentityBlockWithAuth("bot", "Emacs", "Alice", "alice-gh", "MUL-10855", "", execenv.GitHubCLIAuthManagedRelay)
	if !strings.Contains(relay, `"$MULTICA_GH_PATH"`) || !strings.Contains(relay, `"$MULTICA_CLI_PATH" gh`) {
		t.Fatalf("managed relay git identity block missing managed gh entrypoints:\n%s", relay)
	}
	custom := execenv.BuildGitIdentityBlockWithAuth("bot", "Emacs", "Alice", "alice-gh", "MUL-10855", "", execenv.GitHubCLIAuthCustomEnv)
	if strings.Contains(custom, "MULTICA_GH_PATH") || !strings.Contains(custom, "configured environment credentials") {
		t.Fatalf("custom_env git identity block mismatch:\n%s", custom)
	}
	unavail := execenv.BuildGitIdentityBlockWithAuth("bot", "Emacs", "Alice", "alice-gh", "MUL-10855", "", execenv.GitHubCLIAuthUnavailable)
	if strings.Contains(unavail, "MULTICA_GH_PATH") || !strings.Contains(unavail, "unavailable") {
		t.Fatalf("unavailable git identity block mismatch:\n%s", unavail)
	}
	autopilot := execenv.BuildGitIdentityBlock("bot", "QA-Bot", "", "", "MUL-42", "Nightly Triage")
	if !strings.Contains(autopilot, "Triggered by Autopilot: Nightly Triage") {
		t.Fatalf("unexpected autopilot git identity block:\n%s", autopilot)
	}
}

func TestGitCredentialHandler_ReturnsManagedToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/workspaces/ws-1/github/repo-token" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["repo_url"] != "https://github.com/acme/demo.git" {
			t.Fatalf("unexpected repo_url: %q", req["repo_url"])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
			Managed:  true,
			Token:    "ghs_test_token_123",
			BotLogin: "multica[bot]",
			BotEmail: "123+multica[bot]@users.noreply.github.com",
			Owner:    "acme",
			Repo:     "demo",
		})
	}))
	defer server.Close()

	d := newTestDaemonForHealth(t, server.URL)
	d.registerActiveRepoCheckoutTask("mat_task_token", activeRepoCheckoutTask{
		WorkspaceID: "ws-1",
		TaskID:      "task-1",
		AgentName:   "Emacs",
		WorkDir:     t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodPost, "/repo/git-credential", strings.NewReader("protocol=https\nhost=github.com\npath=acme/demo.git\n\n"))
	req.Header.Set("Authorization", "Bearer mat_task_token")
	rec := httptest.NewRecorder()
	d.gitCredentialHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "username=x-access-token\npassword=ghs_test_token_123\n") {
		t.Fatalf("unexpected credential response: %q", rec.Body.String())
	}

	// Non-GitHub host returns 204 No Content without calling server.
	reqNonGH := httptest.NewRequest(http.MethodPost, "/repo/git-credential", strings.NewReader("protocol=https\nhost=gitlab.com\npath=acme/demo.git\n\n"))
	reqNonGH.Header.Set("Authorization", "Bearer mat_task_token")
	recNonGH := httptest.NewRecorder()
	d.gitCredentialHandler().ServeHTTP(recNonGH, reqNonGH)
	if recNonGH.Code != http.StatusNoContent {
		t.Fatalf("non-github status = %d, want 204", recNonGH.Code)
	}
}

// A pooled provider process has no MULTICA_TOKEN of its own: the token of the
// running task is only in the file MULTICA_TASK_ENV_FILE points at.
func TestManagedBotCheckout_GitCredentialInPooledSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: "ghs_pooled_push"})
	}))
	defer server.Close()
	d := newTestDaemonForHealth(t, server.URL)
	d.registerActiveRepoCheckoutTask("mat_current", activeRepoCheckoutTask{WorkspaceID: "ws-1", TaskID: "task-2"})
	credSrv := httptest.NewServer(d.gitCredentialHandler())
	defer credSrv.Close()

	runGit := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	source := t.TempDir()
	runGit("init", "-q", source)
	runGit("-C", source, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init")
	cache := repocache.New(t.TempDir(), discardLogger())
	if err := cache.Sync("ws-1", []repocache.RepoInfo{{URL: source}}); err != nil {
		t.Fatal(err)
	}
	wt, err := cache.CreateWorktree(repocache.WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     source,
		WorkDir:     t.TempDir(),
		AgentName:   "Emacs",
		TaskID:      "11111111-1111-1111-1111-111111111111",
		GitIdentity: &repocache.GitIdentityConfig{
			AuthorName:          "Emacs (Multica)",
			AuthorEmail:         "1+multica[bot]@users.noreply.github.com",
			RemoteHTTPSURL:      "https://github.com/acme/demo.git",
			CredentialHelperURL: credSrv.URL,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	envFile := filepath.Join(t.TempDir(), "task env.json")
	credential := func(staleToken string) string {
		cmd := exec.Command("git", "-C", wt.Path, "credential", "fill")
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=",
			"MULTICA_TOKEN="+staleToken, agent.TaskEnvFileEnv+"="+envFile)
		cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=acme/demo.git\n\n")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}

	if err := agent.WriteTaskEnvFile(envFile, map[string]string{"MULTICA_TOKEN": "mat_current", "MULTICA_TASK_ID": "task-2"}); err != nil {
		t.Fatal(err)
	}
	for _, staleToken := range []string{"", "mat_earlier_task"} {
		if out := credential(staleToken); !strings.Contains(out, "password=ghs_pooled_push") {
			t.Fatalf("MULTICA_TOKEN=%q: expected the running task's credential, got:\n%s", staleToken, out)
		}
	}

	// Between tasks the file is cleared, so git gets nothing.
	if err := agent.ClearTaskEnvFile(envFile); err != nil {
		t.Fatal(err)
	}
	if out := credential("mat_current"); strings.Contains(out, "password=") {
		t.Fatalf("expected no credential while no task is running, got:\n%s", out)
	}

	// A missing file fails closed too, instead of falling back to the environment.
	if err := os.Remove(envFile); err != nil {
		t.Fatal(err)
	}
	if out := credential("mat_current"); strings.Contains(out, "password=") {
		t.Fatalf("expected no credential when the task env file is missing, got:\n%s", out)
	}
}

func TestRepoCheckoutHandler_BlocksCrossUserUnconnectedRepoInBotMode(t *testing.T) {
	const repoURL = "https://github.com/acme/private-repo"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/daemon/workspaces/ws-1/repos" {
			_ = json.NewEncoder(w).Encode(WorkspaceReposResponse{
				WorkspaceID:  "ws-1",
				Repos:        []RepoData{{URL: repoURL}},
				ReposVersion: "v1",
				Settings:     json.RawMessage(`{"agent_git_identity_mode":"bot"}`),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
	}))
	defer server.Close()

	workDir := t.TempDir()
	d := newTestDaemonForHealth(t, server.URL)
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", []RepoData{{URL: repoURL}}, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))
	d.registerActiveRepoCheckoutTask("mat_cross_user", activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-1",
		AgentName:            "Lambda",
		WorkDir:              workDir,
		RuntimeOwnerID:       "owner-1",
		InitiatorID:          "other-user-2",
		AgentGitIdentityMode: "bot",
	})

	payload, _ := json.Marshal(repoCheckoutRequest{
		URL:         "https://github.com/acme/private-repo",
		WorkspaceID: "ws-1",
		TaskID:      "task-1",
		WorkDir:     workDir,
	})
	req := httptest.NewRequest(http.MethodPost, "/repo/checkout", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer mat_cross_user")
	rec := httptest.NewRecorder()
	d.repoCheckoutHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 Forbidden; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "git checkout blocked") {
		t.Fatalf("unexpected block message: %q", rec.Body.String())
	}
}

func TestRepoCheckoutHandler_PassesManagedBotIdentityToWorktree(t *testing.T) {
	const repoURL = "https://github.com/multica-ai/multica"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/daemon/workspaces/ws-1/repos" {
			_ = json.NewEncoder(w).Encode(WorkspaceReposResponse{
				WorkspaceID:  "ws-1",
				Repos:        []RepoData{{URL: repoURL}},
				ReposVersion: "v1",
				Settings:     json.RawMessage(`{"agent_git_identity_mode":"bot"}`),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
			Managed:  true,
			Token:    "ghs_live_token",
			BotLogin: "multica[bot]",
			BotEmail: "123+multica[bot]@users.noreply.github.com",
			Owner:    "multica-ai",
			Repo:     "multica",
		})
	}))
	defer server.Close()

	workDir := t.TempDir()
	cache := &recordingRepoCache{lookupPath: t.TempDir()}
	d := newTestDaemonForHealth(t, server.URL)
	d.repoCache = cache
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", []RepoData{{URL: repoURL}}, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))
	d.registerActiveRepoCheckoutTask("mat_bot_mode", activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-1",
		AgentName:            "Emacs",
		WorkDir:              workDir,
		RuntimeOwnerID:       "owner-1",
		InitiatorID:          "other-user-2",
		InitiatorName:        "Alice",
		InitiatorGitName:     "Alice",
		InitiatorGitEmail:    "42+alice@users.noreply.github.com",
		AgentGitIdentityMode: "bot",
	})

	payload, _ := json.Marshal(repoCheckoutRequest{
		URL:         "https://github.com/multica-ai/multica",
		WorkspaceID: "ws-1",
		TaskID:      "task-1",
		WorkDir:     workDir,
	})
	req := httptest.NewRequest(http.MethodPost, "/repo/checkout", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer mat_bot_mode")
	rec := httptest.NewRecorder()
	d.repoCheckoutHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if len(cache.params) != 1 || cache.params[0].GitIdentity == nil {
		t.Fatalf("expected 1 worktree call with GitIdentity, got %+v", cache.params)
	}
	gid := cache.params[0].GitIdentity
	if gid.AuthorName != "Emacs (Multica)" || gid.CommitterName != "multica[bot]" {
		t.Fatalf("unexpected author/committer: %+v", gid)
	}
	if gid.CoAuthorTrailer != "Co-authored-by: Alice <42+alice@users.noreply.github.com>" {
		t.Fatalf("unexpected trailer: %q", gid.CoAuthorTrailer)
	}
	if gid.CredentialHelperURL != "http://127.0.0.1:19514/repo/git-credential" {
		t.Fatalf("unexpected credential helper url: %q", gid.CredentialHelperURL)
	}
}

func newTestDaemonForHealth(t *testing.T, serverURL string) *Daemon {
	t.Helper()
	return &Daemon{
		cfg:        Config{ServerBaseURL: serverURL, HealthPort: 19514},
		client:     NewClient(serverURL),
		logger:     discardLogger(),
		workspaces: make(map[string]*workspaceState),
		repoCache:  &recordingRepoCache{lookupPath: t.TempDir()},
	}
}

func TestConfigureCodexTaskShellEnvironment_AllowsDaemonManagedGHToken(t *testing.T) {
	codexHome := t.TempDir()
	inherited := []string{"PATH=/usr/bin", "GH_TOKEN=ghp_host_secret"}
	agentEnv := map[string]string{
		"MULTICA_TOKEN": "mat_task",
		"GH_TOKEN":      "ghs_managed_bot",
	}
	if err := configureCodexTaskShellEnvironment("codex", codexHome, inherited, agentEnv, nil, discardLogger(), "GH_TOKEN"); err != nil {
		t.Fatalf("configureCodexTaskShellEnvironment: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `'GH_TOKEN'`) && !strings.Contains(string(raw), `"GH_TOKEN"`) {
		t.Fatalf("expected daemon-managed GH_TOKEN in Codex include_only, got:\n%s", string(raw))
	}

	// Without daemonManagedEnvKeys, inherited host GH_TOKEN must still be dropped.
	codexHomeHost := t.TempDir()
	if err := configureCodexTaskShellEnvironment("codex", codexHomeHost, inherited, map[string]string{"MULTICA_TOKEN": "mat_task"}, nil, discardLogger()); err != nil {
		t.Fatalf("configureCodexTaskShellEnvironment host: %v", err)
	}
	rawHost, err := os.ReadFile(filepath.Join(codexHomeHost, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawHost), `GH_TOKEN`) {
		t.Fatalf("expected inherited host GH_TOKEN to be excluded from Codex include_only, got:\n%s", string(rawHost))
	}
}

func TestResolveTaskManagedGitHubToken_MultiRepoWorkspace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RepoURLs []string `json:"repo_urls"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.RepoURLs) != 2 {
			t.Fatalf("expected 2 repo_urls, got %v", req.RepoURLs)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
			Managed: true,
			Token:   "ghs_multi_repo_bot",
		})
	}))
	defer server.Close()

	d := newTestDaemonForHealth(t, server.URL)
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", []RepoData{
		{URL: "https://github.com/multica-ai/multica"},
		{URL: "https://github.com/multica-ai/multica-cloud"},
	}, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))

	tok, botMode := d.resolveTaskManagedGitHubToken(context.Background(), Task{
		WorkspaceID:          "ws-1",
		AgentGitIdentityMode: "bot",
	})
	if !botMode || tok != "ghs_multi_repo_bot" {
		t.Fatalf("resolveTaskManagedGitHubToken = (%q, %v), want (ghs_multi_repo_bot, true)", tok, botMode)
	}
}

func TestRepoCheckoutHandler_BlocksUnattendedAutopilotOwnedByOtherUser(t *testing.T) {
	const repoURL = "https://github.com/acme/private-repo"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/daemon/workspaces/ws-1/repos" {
			_ = json.NewEncoder(w).Encode(WorkspaceReposResponse{
				WorkspaceID:  "ws-1",
				Repos:        []RepoData{{URL: repoURL}},
				ReposVersion: "v1",
				Settings:     json.RawMessage(`{"agent_git_identity_mode":"bot"}`),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
	}))
	defer server.Close()

	workDir := t.TempDir()
	d := newTestDaemonForHealth(t, server.URL)
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", []RepoData{{URL: repoURL}}, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))
	d.registerActiveRepoCheckoutTask("mat_autopilot", activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-auto",
		AgentName:            "QA-Bot",
		WorkDir:              workDir,
		RuntimeOwnerID:       "owner-1",
		AccountableUserID:    "other-owner-2",
		InitiatorID:          "", // unattended autopilot
		AgentGitIdentityMode: "bot",
	})

	payload, _ := json.Marshal(repoCheckoutRequest{
		URL:         repoURL,
		WorkspaceID: "ws-1",
		TaskID:      "task-auto",
		WorkDir:     workDir,
	})
	req := httptest.NewRequest(http.MethodPost, "/repo/checkout", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer mat_autopilot")
	rec := httptest.NewRecorder()
	d.repoCheckoutHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 Forbidden; body = %s", rec.Code, rec.Body.String())
	}
}
