package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGHAuthHandler_RoutingCachingRevocationAndStrictGuards(t *testing.T) {
	var tokenRequests atomic.Int32
	var appDisconnected atomic.Bool
	var serverBroken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/workspaces/ws-1/github/repo-token" {
			http.NotFound(w, r)
			return
		}
		if serverBroken.Load() {
			http.Error(w, "upstream auth outage", http.StatusInternalServerError)
			return
		}
		var body struct {
			RepoURL string `json:"repo_url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		tokenRequests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if appDisconnected.Load() {
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
			return
		}
		switch strings.ToLower(body.RepoURL) {
		case "https://github.com/org-a/app":
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
				Managed: true,
				Token:   "ghs_org_a_token",
				Owner:   "org-a",
				Repo:    "app",
			})
		case "https://github.com/org-b/other":
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
				Managed: true,
				Token:   "ghs_org_b_token",
				Owner:   "org-b",
				Repo:    "other",
			})
		default:
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
		}
	}))
	t.Cleanup(srv.Close)

	d := New(Config{ServerBaseURL: srv.URL, HealthPort: 19514}, discardLogger())
	d.client = NewClient(srv.URL)
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))

	ownerToken := "task-tok-owner"
	d.registerActiveRepoCheckoutTask(ownerToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-owner",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "bot",
	})
	crossToken := "task-tok-cross"
	d.registerActiveRepoCheckoutTask(crossToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-cross",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-colleague",
		AgentGitIdentityMode: "bot",
	})
	cloudToken := "task-tok-cloud"
	d.registerActiveRepoCheckoutTask(cloudToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-cloud",
		RuntimeMode:          "cloud",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "bot",
	})
	ownerlessToken := "task-tok-ownerless"
	d.registerActiveRepoCheckoutTask(ownerlessToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-ownerless",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "bot",
	})
	autopilotToken := "task-tok-autopilot"
	d.registerActiveRepoCheckoutTask(autopilotToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-autopilot",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "", // unattended autopilot has no direct human initiator
		AgentGitIdentityMode: "bot",
	})

	call := func(tok string, reqBody ghAuthRequest) ghAuthResponse {
		t.Helper()
		b, _ := json.Marshal(reqBody)
		req := httptest.NewRequest(http.MethodPost, "/repo/gh-auth", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		d.ghAuthHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out ghAuthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return out
	}

	// 1. Connected repo mints Bot token and caches within the same task.
	r1 := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"})
	if r1.Mode != "bot" || r1.Token != "ghs_org_a_token" {
		t.Fatalf("r1 = %+v, want bot ghs_org_a_token", r1)
	}
	r2 := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"})
	if r2.Mode != "bot" || r2.Token != "ghs_org_a_token" {
		t.Fatalf("r2 = %+v", r2)
	}
	if tokenRequests.Load() != 1 {
		t.Fatalf("expected cached token within same task (1 upstream request), got %d", tokenRequests.Load())
	}

	// 2. Second owner in same workspace resolves its own distinct token (multi-owner support).
	rOrgB := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-b/other", OperationKind: "repo"})
	if rOrgB.Mode != "bot" || rOrgB.Token != "ghs_org_b_token" {
		t.Fatalf("rOrgB = %+v, want bot ghs_org_b_token", rOrgB)
	}

	// 3. Host-only admin op & unconnected external repo fall back ONLY on
	// confirmed personal local runtime; blocked on cross-user, cloud,
	// ownerless, and unattended autopilot tasks.
	if got := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "host_only"}); got.Mode != "host_fallback" {
		t.Fatalf("personal local admin op = %+v, want host_fallback", got)
	}
	if got := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/n8n-io/n8n", OperationKind: "repo"}); got.Mode != "host_fallback" {
		t.Fatalf("personal local external repo = %+v, want host_fallback", got)
	}
	for name, tok := range map[string]string{
		"cross-user": crossToken,
		"cloud":      cloudToken,
		"ownerless":  ownerlessToken,
		"autopilot":  autopilotToken,
	} {
		if got := call(tok, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "host_only"}); got.Mode != "blocked" {
			t.Fatalf("%s admin op = %+v, want blocked", name, got)
		}
		if got := call(tok, ghAuthRequest{RepoURL: "https://github.com/n8n-io/n8n", OperationKind: "repo"}); got.Mode != "blocked" {
			t.Fatalf("%s external repo = %+v, want blocked", name, got)
		}
	}

	// 4. Server/auth error fails closed even on personal local runtime (never silently borrows local gh).
	serverBroken.Store(true)
	if got := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-c/new", OperationKind: "repo"}); got.Mode != "blocked" {
		t.Fatalf("server error response = %+v, want blocked", got)
	}
	serverBroken.Store(false)

	// 5. Disconnect/revoke takes effect immediately on the next task (no cross-task stale cache).
	d.clearActiveRepoCheckoutTask(ownerToken)
	appDisconnected.Store(true)
	nextCrossToken := "task-tok-next-cross"
	d.registerActiveRepoCheckoutTask(nextCrossToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-next-cross",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-colleague",
		AgentGitIdentityMode: "bot",
	})
	if got := call(nextCrossToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"}); got.Mode != "blocked" {
		t.Fatalf("post-disconnect cross-user task = %+v, want blocked (must not reuse cached bot token)", got)
	}

	// 6. Pausing GitHub features mid-task on a Managed Bot workspace MUST NOT
	// downgrade it to unrestricted host mode: cross-user, unattended autopilot,
	// cloud, and ownerless runs remain blocked (both admin and repo ops), and
	// new tasks still stay in configured bot isolation; only explicit host
	// compatibility mode returns "host".
	d.mu.Lock()
	d.workspaces["ws-1"].settings = json.RawMessage(`{"agent_git_identity_mode":"bot","github_enabled":false}`)
	d.mu.Unlock()
	if got := d.taskConfiguredGitIdentityMode(Task{WorkspaceID: "ws-1", AgentGitIdentityMode: "bot"}); got != "bot" {
		t.Fatalf("taskConfiguredGitIdentityMode while paused = %q, want bot", got)
	}
	for name, tok := range map[string]string{
		"cross-user": crossToken,
		"cloud":      cloudToken,
		"ownerless":  ownerlessToken,
		"autopilot":  autopilotToken,
	} {
		if got := call(tok, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "host_only"}); got.Mode != "blocked" {
			t.Fatalf("paused GitHub %s admin op = %+v, want blocked", name, got)
		}
		if got := call(tok, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"}); got.Mode != "blocked" {
			t.Fatalf("paused GitHub %s repo op = %+v, want blocked", name, got)
		}
	}
	pausedOwnerToken := "task-tok-owner-paused"
	d.registerActiveRepoCheckoutTask(pausedOwnerToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-owner-paused",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "bot",
	})
	prevTokenReqs := tokenRequests.Load()
	if got := call(pausedOwnerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"}); got.Mode != "host_fallback" {
		t.Fatalf("paused GitHub personal local repo op = %+v, want host_fallback", got)
	}
	if tokenRequests.Load() != prevTokenReqs {
		t.Fatalf("paused GitHub should not mint Bot tokens; upstream calls grew from %d to %d", prevTokenReqs, tokenRequests.Load())
	}

	// 7. Explicit host compatibility mode passes straight through.
	d.workspaces["ws-host"] = newWorkspaceState("ws-host", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"host"}`))
	d.registerActiveRepoCheckoutTask("task-tok-host", activeRepoCheckoutTask{
		WorkspaceID:          "ws-host",
		TaskID:               "task-host",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "host",
	})
	if got := call("task-tok-host", ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"}); got.Mode != "host" {
		t.Fatalf("explicit host mode = %+v, want host", got)
	}
}

func TestEnsureGHShim_SkipsOwnShimDirAndSurvivesLoginShellPathReorder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix executable permission test")
	}
	tmp := t.TempDir()
	fakeBinDir := filepath.Join(tmp, "real-bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGH := filepath.Join(fakeBinDir, "gh")
	if err := os.WriteFile(fakeGH, []byte("#!/bin/sh\necho real-gh-bypassed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeMultica := filepath.Join(tmp, "multica")
	if err := os.WriteFile(fakeMultica, []byte("#!/bin/sh\nprintf 'proxied:%s\\n' \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	wsRoot := filepath.Join(tmp, "workspaces")
	shimDirExpected := filepath.Join(wsRoot, ghShimDirName)
	t.Setenv("PATH", shimDirExpected+string(os.PathListSeparator)+fakeBinDir)

	d := New(Config{WorkspacesRoot: wsRoot, HealthPort: 19514}, discardLogger())
	shimDir, shimPath, realGH, err := d.ensureGHShim()
	if err != nil {
		t.Fatalf("ensureGHShim: %v", err)
	}
	if shimDir != shimDirExpected {
		t.Fatalf("shimDir = %q, want %q", shimDir, shimDirExpected)
	}
	if shimPath != filepath.Join(shimDirExpected, "gh") {
		t.Fatalf("shimPath = %q, want %q", shimPath, filepath.Join(shimDirExpected, "gh"))
	}
	if realGH != fakeGH {
		t.Fatalf("realGH = %q, want %q", realGH, fakeGH)
	}

	// Simulate a macOS login shell whose profile puts system real-bin ahead of
	// PATH: bare `gh` hits system real-bin, while `"$MULTICA_GH_PATH"` stays
	// pinned to the Multica proxy shim.
	profile := filepath.Join(tmp, "profile")
	if err := os.WriteFile(profile, []byte("PATH=\"$TEST_SYSTEM_BIN:$PATH\"\nexport PATH\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `. "$TEST_PROFILE" && "$MULTICA_GH_PATH" pr view 12`)
	cmd.Env = append(os.Environ(),
		"TEST_PROFILE="+profile,
		"TEST_SYSTEM_BIN="+fakeBinDir,
		"MULTICA_CLI_PATH="+fakeMultica,
		"MULTICA_GH_PATH="+shimPath,
		"PATH="+shimDir+string(os.PathListSeparator)+fakeBinDir,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pinned MULTICA_GH_PATH failed: %v (out=%q)", err, out)
	}
	if strings.TrimSpace(string(out)) != "proxied:repo gh-proxy -- pr view 12" {
		t.Fatalf("output = %q, want proxied invocation", string(out))
	}
}

func TestEmptyGHConfigDir_StableWarmPoolFingerprintAndReadOnly(t *testing.T) {
	wsRoot := t.TempDir()
	d := New(Config{WorkspacesRoot: wsRoot}, discardLogger())
	dir1 := d.ensureEmptyGHConfigDir(filepath.Join(wsRoot, "tmp-task-1"))
	dir2 := d.ensureEmptyGHConfigDir(filepath.Join(wsRoot, "tmp-task-2"))
	if dir1 == "" || dir1 != dir2 {
		t.Fatalf("expected constant empty GH_CONFIG_DIR across tasks, got %q and %q", dir1, dir2)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir1)
		if err != nil {
			t.Fatalf("stat empty GH_CONFIG_DIR: %v", err)
		}
		if info.Mode().Perm() != 0o500 {
			t.Fatalf("empty GH_CONFIG_DIR perm = %o, want 0500", info.Mode().Perm())
		}
		t.Cleanup(func() { _ = os.Chmod(dir1, 0o700) })
	}

	// Verify the constant path is invariant across per-task temp dirs (which
	// lets warm-pooled Codex/Claude sessions reuse across tasks without leaking
	// ~/.config/gh; computeWarmSessionFingerprint stability is pinned in pkg/agent).
	if filepath.Dir(dir1) != filepath.Join(wsRoot, ghShimDirName) {
		t.Fatalf("empty GH_CONFIG_DIR = %q, want under %q", dir1, filepath.Join(wsRoot, ghShimDirName))
	}
}

func TestGHSyncPRHandler_EnforcesPersonalLocalAndNonBotAuth(t *testing.T) {
	var mu sync.Mutex
	var received []SyncGitHubPRItem
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/workspaces/ws-1/github/repo-token":
			var body struct {
				RepoURL string `json:"repo_url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			if strings.EqualFold(body.RepoURL, "https://github.com/connected-org/app") {
				_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: "ghs_connected"})
				return
			}
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
		case "/api/daemon/workspaces/ws-1/github/sync-prs":
			var body struct {
				PullRequests []SyncGitHubPRItem `json:"pull_requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			received = append(received, body.PullRequests...)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"synced":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	d := New(Config{ServerBaseURL: srv.URL, HealthPort: 19514}, discardLogger())
	d.client = NewClient(srv.URL)
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"bot","github_enabled":true}`))

	tasks := map[string]activeRepoCheckoutTask{
		"tok-owner": {
			WorkspaceID: "ws-1", TaskID: "t-owner", RuntimeMode: "local",
			RuntimeOwnerID: "user-owner", InitiatorID: "user-owner", AgentGitIdentityMode: "bot",
		},
		"tok-cross": {
			WorkspaceID: "ws-1", TaskID: "t-cross", RuntimeMode: "local",
			RuntimeOwnerID: "user-owner", InitiatorID: "user-colleague", AgentGitIdentityMode: "bot",
		},
		"tok-autopilot": {
			WorkspaceID: "ws-1", TaskID: "t-auto", RuntimeMode: "local",
			RuntimeOwnerID: "user-owner", InitiatorID: "", AgentGitIdentityMode: "bot",
		},
		"tok-cloud": {
			WorkspaceID: "ws-1", TaskID: "t-cloud", RuntimeMode: "cloud",
			RuntimeOwnerID: "user-owner", InitiatorID: "user-owner", AgentGitIdentityMode: "bot",
		},
		"tok-ownerless": {
			WorkspaceID: "ws-1", TaskID: "t-ownerless", RuntimeMode: "local",
			RuntimeOwnerID: "", InitiatorID: "user-owner", AgentGitIdentityMode: "bot",
		},
	}
	for tok, task := range tasks {
		d.registerActiveRepoCheckoutTask(tok, task)
	}
	// ws-1 starts out backing off with no local PRs; only an accepted shim
	// sync may reset it.
	d.backOffLocalPRPoll("ws-1", localGHPRIdleMaxTicks)
	backingOff := func() bool {
		d.localPRPollMu.Lock()
		defer d.localPRPollMu.Unlock()
		_, ok := d.localPRPollIdle["ws-1"]
		return ok
	}

	postSync := func(tok string, item SyncGitHubPRItem) int {
		payload, _ := json.Marshal(item)
		req := httptest.NewRequest(http.MethodPost, "/repo/gh-sync-pr", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		d.ghSyncPRHandler().ServeHTTP(rec, req)
		return rec.Code
	}

	extPR := SyncGitHubPRItem{
		RepoOwner: "n8n-io", RepoName: "n8n", Number: 99,
		Title: "Fix workflow", State: "open", HTMLURL: "https://github.com/n8n-io/n8n/pull/99",
	}

	// Cross-user, unattended autopilot, cloud, and ownerless tasks are all rejected with 403 and zero forwards.
	for _, tok := range []string{"tok-cross", "tok-autopilot", "tok-cloud", "tok-ownerless"} {
		if code := postSync(tok, extPR); code != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403", tok, code)
		}
	}
	// Personal local task targeting a Bot-managed GitHub App repo is also rejected (App webhooks stay authoritative).
	connectedPR := SyncGitHubPRItem{
		RepoOwner: "connected-org", RepoName: "app", Number: 10,
		Title: "App PR", State: "open", HTMLURL: "https://github.com/connected-org/app/pull/10",
	}
	if code := postSync("tok-owner", connectedPR); code != http.StatusForbidden {
		t.Fatalf("connected App repo status = %d, want 403", code)
	}
	mu.Lock()
	if len(received) != 0 {
		t.Fatalf("expected 0 forwards for rejected tasks/repos, got %+v", received)
	}
	mu.Unlock()
	if !backingOff() {
		t.Fatal("rejected shim syncs must not reset the local-prs idle backoff")
	}

	// Personal local task targeting an external unconnected repo succeeds and forwards once.
	if code := postSync("tok-owner", extPR); code != http.StatusNoContent {
		t.Fatalf("personal local external repo status = %d, want 204", code)
	}
	mu.Lock()
	if len(received) != 1 || received[0].RepoOwner != "n8n-io" || received[0].Number != 99 {
		t.Fatalf("received = %+v", received)
	}
	mu.Unlock()
	if backingOff() || !d.localPRPollDue("ws-1") {
		t.Fatal("an accepted shim sync must reset ws-1 to polling local-prs on the next tick")
	}

	// Pausing GitHub rejects local PR sync even for personal local runs.
	d.mu.Lock()
	d.workspaces["ws-1"].settings = json.RawMessage(`{"agent_git_identity_mode":"bot","github_enabled":false}`)
	d.mu.Unlock()
	if code := postSync("tok-owner", extPR); code != http.StatusForbidden {
		t.Fatalf("paused GitHub personal local sync status = %d, want 403", code)
	}
}

func TestPollLocalGitHubPRsOnce_AdvancesCursorPastFailingPRs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix fake gh script")
	}
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake gh fails for PR #1 (simulating persistent permission/404 failure)
	// and succeeds for PR #2.
	fakeGHScript := `#!/bin/sh
if [ "$3" = "1" ]; then
  exit 1
fi
printf '{"number":2,"title":"MUL-2 ok","state":"OPEN","isDraft":false,"url":"https://github.com/acme/repo/pull/2","headRefOid":"sha2","createdAt":"2026-12-20T10:00:00Z","updatedAt":"2026-12-20T10:05:00Z","statusCheckRollup":[]}'
`
	if err := os.WriteFile(filepath.Join(fakeBin, "gh"), []byte(fakeGHScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin)

	var mu sync.Mutex
	var queries []string
	var syncedNumbers []int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/workspaces/ws-1/github/local-prs":
			mu.Lock()
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("after_number") == "1" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pull_requests": []LocalGitHubPRItem{{RepoOwner: "acme", RepoName: "repo", Number: 2}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"pull_requests": []LocalGitHubPRItem{{RepoOwner: "acme", RepoName: "repo", Number: 1}},
			})
		case "/api/daemon/workspaces/ws-1/github/sync-prs":
			var body struct {
				PullRequests []SyncGitHubPRItem `json:"pull_requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			for _, p := range body.PullRequests {
				syncedNumbers = append(syncedNumbers, p.Number)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"synced":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: filepath.Join(tmp, "ws")}, discardLogger())
	d.client = NewClient(srv.URL)
	d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", nil, nil)

	// Tick 1 encounters failing PR #1 and must still advance cursor to acme/repo#1.
	d.pollLocalGitHubPRsOnce(context.Background())
	// Tick 2 passes after_number=1 and syncs PR #2.
	d.pollLocalGitHubPRsOnce(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 || !strings.Contains(queries[1], "after_number=1") {
		t.Fatalf("expected cursor to advance past failing PR #1, queries = %v", queries)
	}
	if len(syncedNumbers) != 1 || syncedNumbers[0] != 2 {
		t.Fatalf("expected PR #2 synced on tick 2, got %v", syncedNumbers)
	}

	// Pausing GitHub stops local polling for this workspace completely.
	d.mu.Lock()
	d.workspaces["ws-1"].settings = json.RawMessage(`{"github_enabled":false}`)
	d.mu.Unlock()
	mu.Unlock()
	d.pollLocalGitHubPRsOnce(context.Background())
	mu.Lock()
	if len(queries) != 2 {
		t.Fatalf("expected paused workspace to skip polling, queries = %v", queries)
	}
}

// localPRPollHarness runs poll ticks against a fake server and records the
// ticks that called local-prs. The mode passed to run picks the server's
// answer: "empty" lists nothing, "pr" lists one PR, "error" fails.
type localPRPollHarness struct {
	d      *Daemon
	mode   atomic.Value
	calls  atomic.Int32
	tick   int
	polled []int
}

func (h *localPRPollHarness) run(ticks int, mode string) {
	h.mode.Store(mode)
	for range ticks {
		h.tick++
		before := h.calls.Load()
		h.d.pollLocalGitHubPRsOnce(context.Background())
		if h.calls.Load() > before {
			h.polled = append(h.polled, h.tick)
		}
	}
}

func newLocalPRPollHarness(t *testing.T) *localPRPollHarness {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix fake gh script")
	}
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGHScript := `#!/bin/sh
printf '{"number":7,"title":"MUL-7","state":"OPEN","isDraft":false,"url":"https://github.com/acme/repo/pull/7","headRefOid":"sha7","statusCheckRollup":[]}'
`
	if err := os.WriteFile(filepath.Join(fakeBin, "gh"), []byte(fakeGHScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin)

	h := &localPRPollHarness{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/workspaces/ws-1/github/local-prs":
			h.calls.Add(1)
			switch h.mode.Load() {
			case "error":
				http.Error(w, "boom", http.StatusInternalServerError)
			case "pr":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"pull_requests": []LocalGitHubPRItem{{RepoOwner: "acme", RepoName: "repo", Number: 7}},
				})
			default:
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"pull_requests":[]}`))
			}
		case "/api/daemon/workspaces/ws-1/github/sync-prs":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"synced":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	h.d = New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: filepath.Join(tmp, "ws")}, discardLogger())
	h.d.client = NewClient(srv.URL)
	h.d.workspaces["ws-1"] = newWorkspaceState("ws-1", nil, "v1", nil, nil)
	return h
}

func TestPollLocalGitHubPRsOnce_BacksOffWhileIdle(t *testing.T) {
	h := newLocalPRPollHarness(t)
	// Connected to a server that does not push local PR hints.
	attachHintedWS(h.d, protocol.DaemonCapabilityRPCV1)

	// Empty list: intervals double 1 → 2 → 4 → 8 ticks, then cap at 10 ticks (15m).
	h.run(35, "empty")
	// A PR shows up: picked up on the next due tick (45), then polled every tick.
	h.run(12, "pr")
	// Errors back off like an empty list.
	h.run(3, "error")

	want := []int{1, 3, 7, 15, 25, 35, 45, 46, 47, 48, 50}
	if fmt.Sprint(h.polled) != fmt.Sprint(want) {
		t.Fatalf("local-prs polled on ticks %v, want %v", h.polled, want)
	}
}

func TestPollLocalGitHubPRsOnce_HintedServer(t *testing.T) {
	expect := func(t *testing.T, h *localPRPollHarness, want ...int) {
		t.Helper()
		if fmt.Sprint(h.polled) != fmt.Sprint(want) {
			t.Fatalf("local-prs polled on ticks %v, want %v", h.polled, want)
		}
	}

	t.Run("empty list backs off to 80 ticks (2h)", func(t *testing.T) {
		h := newLocalPRPollHarness(t)
		attachHintedWS(h.d, protocol.DaemonCapabilityLocalPRHintV1)
		h.run(287, "empty")
		expect(t, h, 1, 3, 7, 15, 31, 63, 127, 207, 287)
	})

	t.Run("dropped connection returns to 10 ticks (15m)", func(t *testing.T) {
		h := newLocalPRPollHarness(t)
		attachHintedWS(h.d, protocol.DaemonCapabilityLocalPRHintV1)
		h.run(130, "empty") // next poll was due on tick 207
		h.d.wsRPC.attach(nil)
		h.run(20, "empty")
		expect(t, h, 1, 3, 7, 15, 31, 63, 127, 140, 150)
	})

	t.Run("failing list keeps the 10 tick (15m) cap", func(t *testing.T) {
		h := newLocalPRPollHarness(t)
		attachHintedWS(h.d, protocol.DaemonCapabilityLocalPRHintV1)
		h.run(35, "error")
		expect(t, h, 1, 3, 7, 15, 25, 35)
	})
}

// A hint received over the real connection makes the next tick poll the
// workspace it names, and only that one.
func TestRunTaskWakeupConnectionLocalPRHintResetsBackoff(t *testing.T) {
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		payload, _ := json.Marshal(protocol.LocalPRsChangedPayload{WorkspaceID: "ws-1"})
		_ = conn.WriteJSON(protocol.Message{Type: protocol.EventDaemonLocalPRsChanged, Payload: payload})
		_, _, _ = conn.ReadMessage() // the first heartbeat
		_, _, _ = conn.ReadMessage() // blocks until the daemon disconnects
	}))
	defer srv.Close()

	d := New(Config{ServerBaseURL: srv.URL, HeartbeatInterval: time.Hour}, discardLogger())
	for range 3 {
		d.backOffLocalPRPoll("ws-1", localGHPRHintedIdleMaxTicks)
		d.backOffLocalPRPoll("ws-2", localGHPRHintedIdleMaxTicks)
	}
	backingOff := func(wsID string) bool {
		d.localPRPollMu.Lock()
		defer d.localPRPollMu.Unlock()
		_, ok := d.localPRPollIdle[wsID]
		return ok
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = d.runTaskWakeupConnection(ctx, []string{"runtime-1"}, make(chan taskWakeup, 2), make(chan struct{}))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for backingOff("ws-1") {
		if time.Now().After(deadline) {
			t.Fatal("local PR hint did not reset the backoff of its workspace")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !d.localPRPollDue("ws-1") || !backingOff("ws-2") {
		t.Fatal("the hint must make ws-1 due and leave ws-2 backing off")
	}
	cancel()
	<-done
}

func TestParseGHPRViewJSON_RollupAndCheckRuns(t *testing.T) {
	raw := []byte(`{
		"number": 42,
		"title": "MUL-11659 fix auth",
		"body": "Closes MUL-11659",
		"state": "OPEN",
		"isDraft": false,
		"url": "https://github.com/n8n-io/n8n/pull/42",
		"headRefName": "mul-11659-fix",
		"headRefOid": "abc1234",
		"author": {"login": "forrestchang"},
		"createdAt": "2026-12-20T10:00:00Z",
		"updatedAt": "2026-12-20T11:00:00Z",
		"additions": 120,
		"deletions": 15,
		"changedFiles": 4,
		"mergeable": "MERGEABLE",
		"mergeStateStatus": "CLEAN",
		"statusCheckRollup": [
			{"__typename": "CheckRun", "name": "backend", "status": "COMPLETED", "conclusion": "SUCCESS", "detailsUrl": "https://github.com/n8n-io/n8n/runs/1"},
			{"__typename": "CheckRun", "name": "lint", "status": "COMPLETED", "conclusion": "FAILURE", "detailsUrl": "https://github.com/n8n-io/n8n/runs/2"},
			{"__typename": "StatusContext", "context": "ci/deploy", "state": "PENDING", "targetUrl": "https://ci.example/3"}
		]
	}`)
	item, ok := ParseGHPRViewJSON(raw, "", "")
	if !ok {
		t.Fatal("expected ParseGHPRViewJSON to succeed")
	}
	if item.RepoOwner != "n8n-io" || item.RepoName != "n8n" || item.Number != 42 {
		t.Fatalf("unexpected repo identity: %+v", item)
	}
	if item.State != "open" || item.ChecksRollupState != "FAILURE" || len(item.CheckRuns) != 3 {
		t.Fatalf("unexpected rollup/checks: state=%q rollup=%q runs=%+v", item.State, item.ChecksRollupState, item.CheckRuns)
	}
	if !item.CheckRuns[2].IsStatusContext || item.CheckRuns[2].Name != "ci/deploy" || item.CheckRuns[2].Status != "in_progress" {
		t.Fatalf("unexpected status context mapping: %+v", item.CheckRuns[2])
	}

	// Unknown or empty conclusion on a completed check must stay PENDING (never SUCCESS),
	// matching ghsnapshot/snapshot.go.
	unknownConclusion := []byte(`{
		"number": 43,
		"title": "Unknown conclusion check",
		"state": "OPEN",
		"url": "https://github.com/n8n-io/n8n/pull/43",
		"headRefOid": "def5678",
		"statusCheckRollup": [
			{"__typename": "CheckRun", "name": "ok-check", "status": "COMPLETED", "conclusion": "SUCCESS"},
			{"__typename": "CheckRun", "name": "future-check", "status": "COMPLETED", "conclusion": "FUTURE_UNKNOWN"}
		]
	}`)
	uItem, ok := ParseGHPRViewJSON(unknownConclusion, "", "")
	if !ok {
		t.Fatal("expected ParseGHPRViewJSON to succeed for unknown conclusion")
	}
	if uItem.ChecksRollupState != "PENDING" {
		t.Fatalf("unknown completed check rollup = %q, want PENDING", uItem.ChecksRollupState)
	}

	// Unknown StatusContext state also stays PENDING (never SUCCESS).
	unknownStatus := []byte(`{
		"number": 44,
		"title": "Unknown status context",
		"state": "OPEN",
		"url": "https://github.com/n8n-io/n8n/pull/44",
		"headRefOid": "def9999",
		"statusCheckRollup": [
			{"__typename": "StatusContext", "context": "ci/custom", "state": "MYSTERY_STATE"}
		]
	}`)
	sItem, ok := ParseGHPRViewJSON(unknownStatus, "", "")
	if !ok {
		t.Fatal("expected ParseGHPRViewJSON to succeed for unknown status context")
	}
	if sItem.ChecksRollupState != "PENDING" {
		t.Fatalf("unknown status context rollup = %q, want PENDING", sItem.ChecksRollupState)
	}
}

func TestClearActiveRepoCheckoutTask_CleansGHTokenCacheAndLarkProxy(t *testing.T) {
	d := New(Config{
		ServerBaseURL:  "http://127.0.0.1:1",
		WorkspacesRoot: t.TempDir(),
	}, discardLogger())
	defer d.closeLarkProxy()

	taskCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.registerActiveRepoCheckoutTask("mat_cleanup_tok", activeRepoCheckoutTask{
		WorkspaceID: "ws-clean",
		TaskID:      "task-clean-1",
		TaskCtx:     taskCtx,
		turnCancel:  cancel,
	})
	d.storeGHRepoToken("task-clean-1", "https://github.com/org-a/repo-a", "ghs_cached_before_end")
	if _, ok := d.cachedGHRepoToken("task-clean-1", "https://github.com/org-a/repo-a"); !ok {
		t.Fatal("expected GH repo token to be cached before task cleanup")
	}

	binding, active, err := d.registerLarkProxyIfTaskActive("mat_cleanup_tok", "task-clean-1", "http://127.0.0.1:9999/api/apps/lark/proxy", "gw_tok_1")
	if err != nil || !active || binding.ProxyAddress == "" {
		t.Fatalf("registerLarkProxyIfTaskActive = (%+v, %v, %v), want active binding", binding, active, err)
	}

	d.clearActiveRepoCheckoutTask("mat_cleanup_tok")

	if tok, ok := d.cachedGHRepoToken("task-clean-1", "https://github.com/org-a/repo-a"); ok {
		t.Fatalf("expected GH repo token cache to be evicted on task end, got %q", tok)
	}
	if _, stillActive, regErr := d.registerLarkProxyIfTaskActive("mat_cleanup_tok", "task-clean-1", "http://127.0.0.1:9999/api/apps/lark/proxy", "gw_tok_1"); regErr != nil || stillActive {
		t.Fatalf("expected inactive task after clearActiveRepoCheckoutTask, got active=%v err=%v", stillActive, regErr)
	}
	d.larkProxyMu.Lock()
	proxy := d.larkProxy
	d.larkProxyMu.Unlock()
	if proxy == nil {
		t.Fatal("expected daemon lark proxy to exist")
	}
	proxy.mu.Lock()
	_, stillRegistered := proxy.routesByTask["task-clean-1"]
	proxy.mu.Unlock()
	if stillRegistered {
		t.Fatal("expected Lark proxy route to be unregistered on task end")
	}
}

// TestRunTaskUnifiedGHProxy_WarmReuseColdRepoSwitchRevokeAndPRSync verifies
// end-to-end (with the real compiled `multica` CLI binary and a live localhost
// daemon health server) that cold-start and warm-pooled sessions share the same
// per-repo dynamic `gh` proxy without later shim/PATH writes overwriting it:
//   - Warm-pooled Claude reuses the same PID across turns, switches repos
//     within one turn via `"$MULTICA_GH_PATH"` and `"$MULTICA_CLI_PATH" gh`
//     even after PATH reordering, falls back to personal local `gh` + syncs PRs
//     for external repos, isolates bare `gh`, fails closed while parked/idle,
//     evicts cached tokens on task end, and enforces revocation + cross-user
//     blocking on Turn 2;
//   - Cold non-pooled OpenCode with warmPool enabled uses the same per-repo
//     proxy (not overwritten by PrepareColdManagedGHEnv);
//   - Paused cross-user runs isolate all host credentials and emit the
//     unavailable prompt;
//   - Explicit `custom_env.GH_TOKEN` preserves static credentials, isolates
//     ambient host credentials, omits MULTICA_GH_PATH/MULTICA_GH_PROXY, reuses
//     warm PID, and emits the custom_env prompt.
func TestRunTaskUnifiedGHProxy_WarmReuseColdRepoSwitchRevokeAndPRSync(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixtures")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	// Build the real multica CLI binary once so `multica repo gh-proxy` and
	// `multica gh` execute the real overlay + dynamic proxy code end to end.
	realMulticaBin := filepath.Join(t.TempDir(), "multica")
	buildCmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", realMulticaBin, "../../cmd/multica")
	buildCmd.Env = append(os.Environ(), testGoBuildCacheEnv...)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ../../cmd/multica: %v\n%s", err, out)
	}
	origResolve := resolveSelfExecutable
	t.Cleanup(func() { resolveSelfExecutable = origResolve })
	resolveSelfExecutable = func() (string, error) { return realMulticaBin, nil }

	hostGHConfig := filepath.Join(t.TempDir(), "host-gh-config")
	if err := os.MkdirAll(hostGHConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostGHConfig, "hosts.yml"), []byte("github.com:\n  oauth_token: ghp_host_cfg_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "ghp_host_gh_token")
	t.Setenv("GITHUB_TOKEN", "ghp_host_github_token")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghp_host_ent_token")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghp_host_github_ent_token")
	t.Setenv("GH_CONFIG_DIR", hostGHConfig)

	realGHBinDir := t.TempDir()
	realGH := filepath.Join(realGHBinDir, "gh")
	writeTestExecutable(t, realGH, []byte(`#!/bin/sh
has_host_cfg="no"
if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
  has_host_cfg="yes"
fi
if [ "$1" = "pr" ] && [ "$2" = "create" ]; then
  if [ "$has_host_cfg" != "yes" ]; then
    echo "missing host config" >&2
    exit 1
  fi
  echo "https://github.com/ext/open-source/pull/77"
  exit 0
fi
if [ "$1" = "pr" ] && [ "$2" = "view" ]; then
  for a in "$@"; do
    if [ "$a" = "--json" ]; then
      printf '{"number":77,"title":"External PR","state":"OPEN","isDraft":false,"url":"https://github.com/ext/open-source/pull/77","headRefOid":"sha77","createdAt":"2026-12-20T10:00:00Z","updatedAt":"2026-12-20T10:05:00Z","statusCheckRollup":[]}\n'
      exit 0
    fi
  done
fi
printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|GH_ENT=%s|GITHUB_ENT=%s|HOST_CFG=%s\n' \
  "$GH_TOKEN" "$GITHUB_TOKEN" "$GH_ENTERPRISE_TOKEN" "$GITHUB_ENTERPRISE_TOKEN" "$has_host_cfg"
`))
	t.Setenv("PATH", realGHBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var repoARevoked atomic.Bool
	var repoBSeq atomic.Int32
	var syncMu sync.Mutex
	var syncedPRs []SyncGitHubPRItem
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/github/repo-token"):
			var req struct {
				RepoURL string `json:"repo_url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch strings.ToLower(req.RepoURL) {
			case "https://github.com/org-a/repo-a":
				if repoARevoked.Load() {
					_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
					return
				}
				_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: "ghs_repo_a_t1"})
			case "https://github.com/org-b/repo-b":
				n := repoBSeq.Add(1)
				tok := "ghs_repo_b_t1"
				if n >= 2 {
					tok = "ghs_repo_b_t2"
				}
				_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: tok})
			default:
				_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: false})
			}
		case strings.Contains(r.URL.Path, "/github/sync-prs"):
			var body struct {
				PullRequests []SyncGitHubPRItem `json:"pull_requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			syncMu.Lock()
			syncedPRs = append(syncedPRs, body.PullRequests...)
			syncMu.Unlock()
			_, _ = w.Write([]byte(`{"synced":1}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer apiSrv.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "fake-claude-unified.sh")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--version" ]; then
    echo "2.1.78 (Claude Code)"
    exit 0
  fi
done
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  echo "$$" >> "`+captureDir+`/claude-pids.log"
  printf '%s\n' "$line" > "`+captureDir+`/claude-prompt-${turn}.txt"
  printf '%s' "$MULTICA_GH_PATH" > "`+captureDir+`/claude-gh-path-${turn}.txt"
  printf '%s' "$MULTICA_GH_PROXY" > "`+captureDir+`/claude-gh-proxy-${turn}.txt"
  printf '%s' "$MULTICA_CLI_PATH" > "`+captureDir+`/claude-cli-path.txt"
  printf '%s' "$MULTICA_TASK_ENV_FILE" > "`+captureDir+`/claude-task-env-file.txt"
  (
    # Simulate a macOS login shell reordering PATH ahead of .multica-shims.
    export PATH="`+realGHBinDir+`:$PATH"
    if "$MULTICA_GH_PATH" pr view -R org-a/repo-a 10 > "`+captureDir+`/claude-repo-a-${turn}.txt" 2>&1; then
      echo "ok" > "`+captureDir+`/claude-repo-a-${turn}.rc"
    else
      echo "blocked" > "`+captureDir+`/claude-repo-a-${turn}.rc"
    fi
    if "$MULTICA_CLI_PATH" gh pr view -R org-b/repo-b 20 > "`+captureDir+`/claude-repo-b-${turn}.txt" 2>&1; then
      echo "ok" > "`+captureDir+`/claude-repo-b-${turn}.rc"
    else
      echo "blocked" > "`+captureDir+`/claude-repo-b-${turn}.rc"
    fi
    if "$MULTICA_GH_PATH" pr create -R ext/open-source --title "Fix" > "`+captureDir+`/claude-ext-pr-${turn}.txt" 2>&1; then
      echo "ok" > "`+captureDir+`/claude-ext-pr-${turn}.rc"
    else
      echo "blocked" > "`+captureDir+`/claude-ext-pr-${turn}.rc"
    fi
    gh pr view -R org-a/repo-a 10 > "`+captureDir+`/claude-raw-gh-${turn}.txt" 2>&1
  )
  printf '{"type":"system","subtype":"init","session_id":"sess-unified-1"}\n'
  printf '{"type":"result","subtype":"success","session_id":"sess-unified-1","result":"ok"}\n'
done
`))

	fakeOpenCode := filepath.Join(t.TempDir(), "fake-opencode-unified.sh")
	writeTestExecutable(t, fakeOpenCode, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "1.2.15"
  exit 0
fi
cat > "`+captureDir+`/oc-prompt.txt"
printf '%s' "$MULTICA_GH_PATH" > "`+captureDir+`/oc-gh-path.txt"
printf '%s' "$MULTICA_GH_PROXY" > "`+captureDir+`/oc-gh-proxy.txt"
(
  export PATH="`+realGHBinDir+`:$PATH"
  "$MULTICA_GH_PATH" pr view -R org-a/repo-a 10 > "`+captureDir+`/oc-repo-a.txt" 2>&1
  "$MULTICA_CLI_PATH" gh pr view -R org-b/repo-b 20 > "`+captureDir+`/oc-repo-b.txt" 2>&1
  gh pr view -R org-a/repo-a 10 > "`+captureDir+`/oc-raw-gh.txt" 2>&1
)
printf '{"type":"step_start","timestamp":1000,"sessionID":"ses_oc_u","part":{"type":"step-start"}}\n'
printf '{"type":"text","timestamp":1001,"sessionID":"ses_oc_u","part":{"type":"text","text":"ok"}}\n'
printf '{"type":"step_finish","timestamp":1002,"sessionID":"ses_oc_u","part":{"type":"step-finish","reason":"stop"}}\n'
`))

	fakeClaudeSimple := filepath.Join(t.TempDir(), "fake-claude-simple.sh")
	writeTestExecutable(t, fakeClaudeSimple, []byte(`#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--version" ]; then
    echo "2.1.78 (Claude Code)"
    exit 0
  fi
done
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  tag="${TEST_CASE_TAG:-default}"
  echo "$$" >> "`+captureDir+`/${tag}-pids.log"
  printf '%s\n' "$line" > "`+captureDir+`/${tag}-prompt-${turn}.txt"
  printf '%s' "$MULTICA_GH_PATH" > "`+captureDir+`/${tag}-gh-path-${turn}.txt"
  printf '%s' "$MULTICA_GH_PROXY" > "`+captureDir+`/${tag}-gh-proxy-${turn}.txt"
  if gh pr view -R org-a/repo-a 10 > "`+captureDir+`/${tag}-plain-gh-${turn}.txt" 2>&1; then
    echo "ok" > "`+captureDir+`/${tag}-plain-gh-${turn}.rc"
  else
    echo "blocked" > "`+captureDir+`/${tag}-plain-gh-${turn}.rc"
  fi
  if [ -n "$MULTICA_GH_PATH" ]; then
    if "$MULTICA_GH_PATH" pr view -R org-a/repo-a 10 >/dev/null 2>&1; then
      echo "ok" > "`+captureDir+`/${tag}-managed-path-${turn}.rc"
    else
      echo "blocked" > "`+captureDir+`/${tag}-managed-path-${turn}.rc"
    fi
  fi
  if "$MULTICA_CLI_PATH" gh pr view -R org-a/repo-a 10 >/dev/null 2>&1; then
    echo "ok" > "`+captureDir+`/${tag}-cli-gh-${turn}.rc"
  else
    echo "blocked" > "`+captureDir+`/${tag}-cli-gh-${turn}.rc"
  fi
  printf '{"type":"system","subtype":"init","session_id":"sess-simple-%s"}\n' "$tag"
  printf '{"type":"result","subtype":"success","session_id":"sess-simple-%s","result":"ok"}\n' "$tag"
done
`))

	d := &Daemon{
		client:          NewClient(apiSrv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces: map[string]*workspaceState{
			"ws-u":      {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
			"ws-paused": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot","github_enabled":false}`)},
		},
		activeEnvRoots: make(map[string]int),
	}
	defer d.closeSessionMCPProxy()

	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/repo/gh-auth", d.ghAuthHandler())
	healthMux.HandleFunc("/repo/gh-sync-pr", d.ghSyncPRHandler())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	healthSrv := &http.Server{Handler: healthMux}
	go func() { _ = healthSrv.Serve(ln) }()
	defer healthSrv.Close()

	healthPort := ln.Addr().(*net.TCPAddr).Port
	d.cfg = Config{
		WorkspacesRoot: workspacesRoot,
		AgentTimeout:   20 * time.Second,
		ServerBaseURL:  apiSrv.URL,
		HealthPort:     healthPort,
		Agents: map[string]AgentEntry{
			"claude":   {Path: fakeClaude},
			"opencode": {Path: fakeOpenCode},
		},
	}

	readTrim := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(captureDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return strings.TrimSpace(string(b))
	}

	// 1. Warm-pooled Claude Turn 1 (personal local runtime): multi-repo switch + external local fallback + PR sync.
	t1 := Task{
		ID:                   "u-t1",
		AuthToken:            "mat_u_t1",
		WorkspaceID:          "ws-u",
		RuntimeID:            "rt-u",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "owner-1",
		InitiatorID:          "owner-1",
		IssueID:              "issue-u",
		AgentID:              "agent-u",
		AgentGitIdentityMode: "bot",
		Agent:                &AgentData{ID: "agent-u", Name: "BotAgent"},
	}
	res1, err := d.runTask(t.Context(), t1, "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("warm turn 1 failed: %q %v", res1.Status, err)
	}
	if got := readTrim("claude-gh-proxy-1.txt"); got != "1" {
		t.Fatalf("turn 1 MULTICA_GH_PROXY = %q, want 1", got)
	}
	if !strings.Contains(readTrim("claude-gh-path-1.txt"), ghShimDirName) {
		t.Fatalf("turn 1 MULTICA_GH_PATH was overwritten: %q", readTrim("claude-gh-path-1.txt"))
	}
	if got := readTrim("claude-repo-a-1.txt"); got != "GH_TOKEN=ghs_repo_a_t1|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("turn 1 repo-a = %q", got)
	}
	if got := readTrim("claude-repo-b-1.txt"); got != "GH_TOKEN=ghs_repo_b_t1|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("turn 1 repo-b = %q", got)
	}
	if got := readTrim("claude-ext-pr-1.rc"); got != "ok" {
		t.Fatalf("turn 1 external PR fallback rc = %q (out=%q)", got, readTrim("claude-ext-pr-1.txt"))
	}
	syncMu.Lock()
	if len(syncedPRs) != 1 || syncedPRs[0].RepoOwner != "ext" || syncedPRs[0].RepoName != "open-source" || syncedPRs[0].Number != 77 {
		t.Fatalf("turn 1 syncedPRs = %+v, want ext/open-source#77", syncedPRs)
	}
	syncMu.Unlock()
	if got := readTrim("claude-raw-gh-1.txt"); got != "GH_TOKEN=|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("turn 1 bare gh after PATH reorder leaked host creds: %q", got)
	}
	p1 := readTrim("claude-prompt-1.txt")
	if !strings.Contains(p1, "MULTICA_GH_PATH") || !strings.Contains(p1, `MULTICA_CLI_PATH\" gh`) || !strings.Contains(p1, "fall back to local") {
		t.Fatalf("turn 1 prompt missing unified proxy + fallback instructions:\n%s", p1)
	}

	// Between turns: cached tokens for u-t1 MUST be evicted, and idle MULTICA_GH_PATH / `multica gh` MUST fail closed.
	if _, ok := d.cachedGHRepoToken("u-t1", "https://github.com/org-a/repo-a"); ok {
		t.Fatal("task 1 GH token cache was not evicted after turn 1")
	}
	idleGHPath := readTrim("claude-gh-path-1.txt")
	idleCLIPath := readTrim("claude-cli-path.txt")
	idleEnvFile := readTrim("claude-task-env-file.txt")
	for _, cmd := range []*exec.Cmd{
		exec.Command(idleGHPath, "pr", "view", "-R", "org-a/repo-a", "10"),
		exec.Command(idleCLIPath, "gh", "pr", "view", "-R", "org-a/repo-a", "10"),
	} {
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"MULTICA_CLI_PATH=" + idleCLIPath,
			"MULTICA_DAEMON_PORT=" + strings.TrimPrefix(ln.Addr().String(), "127.0.0.1:"),
			agent.ManagedGHProxyEnv + "=1",
			agent.ManagedGHPathEnv + "=" + idleGHPath,
			agent.TaskEnvFileEnv + "=" + idleEnvFile,
		}
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("idle %v must fail closed, got: %s", cmd.Args, out)
		}
	}

	// 2. Warm-pooled Claude Turn 2 (SAME PID, cross-user initiator, org-a/repo-a revoked, org-b/repo-b rotated).
	repoARevoked.Store(true)
	t2 := Task{
		ID:                   "u-t2",
		AuthToken:            "mat_u_t2",
		WorkspaceID:          "ws-u",
		RuntimeID:            "rt-u",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "owner-1",
		InitiatorID:          "other-member-2",
		IssueID:              "issue-u",
		AgentID:              "agent-u",
		PriorSessionID:       res1.SessionID,
		PriorWorkDir:         res1.WorkDir,
		AgentGitIdentityMode: "bot",
		Agent:                &AgentData{ID: "agent-u", Name: "BotAgent"},
	}
	res2, err := d.runTask(t.Context(), t2, "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("warm turn 2 failed: %q %v", res2.Status, err)
	}
	pids := strings.Fields(readTrim("claude-pids.log"))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("expected warm Claude PID reuse across dynamic proxy turns, got pids=%v", pids)
	}
	if got := readTrim("claude-repo-a-2.rc"); got != "blocked" {
		t.Fatalf("turn 2 revoked repo-a must be blocked (no stale cache or host fallback), got rc=%q out=%q", got, readTrim("claude-repo-a-2.txt"))
	}
	if got := readTrim("claude-repo-b-2.txt"); got != "GH_TOKEN=ghs_repo_b_t2|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("turn 2 rotated repo-b = %q", got)
	}
	if got := readTrim("claude-ext-pr-2.rc"); got != "blocked" {
		t.Fatalf("turn 2 cross-user external PR must be blocked, got rc=%q out=%q", got, readTrim("claude-ext-pr-2.txt"))
	}
	syncMu.Lock()
	if len(syncedPRs) != 1 {
		t.Fatalf("cross-user turn 2 must not trigger PR sync, syncedPRs=%+v", syncedPRs)
	}
	syncMu.Unlock()

	// 3. Cold non-pooled OpenCode with warmPool enabled: same per-repo proxy (never overwritten by PrepareColdManagedGHEnv).
	repoARevoked.Store(false)
	ocTask := Task{
		ID:                   "u-oc-1",
		AuthToken:            "mat_u_oc_1",
		WorkspaceID:          "ws-u",
		RuntimeID:            "rt-u",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "owner-1",
		InitiatorID:          "owner-1",
		IssueID:              "issue-oc",
		AgentID:              "agent-oc",
		AgentGitIdentityMode: "bot",
		Agent:                &AgentData{ID: "agent-oc", Name: "BotAgent"},
	}
	resOC, err := d.runTask(t.Context(), ocTask, "opencode", 0, logger)
	if err != nil || resOC.Status != "completed" {
		t.Fatalf("cold opencode failed: %q %v", resOC.Status, err)
	}
	if got := readTrim("oc-gh-proxy.txt"); got != "1" {
		t.Fatalf("opencode MULTICA_GH_PROXY = %q, want 1", got)
	}
	if !strings.Contains(readTrim("oc-gh-path.txt"), ghShimDirName) {
		t.Fatalf("opencode MULTICA_GH_PATH overwritten: %q", readTrim("oc-gh-path.txt"))
	}
	if got := readTrim("oc-repo-a.txt"); got != "GH_TOKEN=ghs_repo_a_t1|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("opencode repo-a = %q", got)
	}
	if got := readTrim("oc-repo-b.txt"); got != "GH_TOKEN=ghs_repo_b_t2|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("opencode repo-b = %q", got)
	}
	if got := readTrim("oc-raw-gh.txt"); got != "GH_TOKEN=|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no" {
		t.Fatalf("opencode bare gh leaked host creds: %q", got)
	}

	// 4. Paused cross-user task (HealthPort > 0): fail-closed on every gh entry + unavailable prompt.
	d.cfg.Agents["claude"] = AgentEntry{Path: fakeClaudeSimple}
	pausedTask := Task{
		ID:                   "u-paused-1",
		AuthToken:            "mat_u_paused_1",
		WorkspaceID:          "ws-paused",
		RuntimeID:            "rt-u",
		RuntimeMode:          "local",
		RuntimeOwnerID:       "owner-1",
		InitiatorID:          "other-member-2",
		IssueID:              "issue-paused",
		AgentID:              "agent-paused",
		AgentGitIdentityMode: "bot",
		Agent:                &AgentData{ID: "agent-paused", Name: "BotAgent", CustomEnv: map[string]string{"TEST_CASE_TAG": "paused"}},
	}
	resPaused, err := d.runTask(t.Context(), pausedTask, "claude", 0, logger)
	if err != nil || resPaused.Status != "completed" {
		t.Fatalf("paused cross-user task failed: %q %v", resPaused.Status, err)
	}
	for _, rcFile := range []string{"paused-plain-gh-1.rc", "paused-managed-path-1.rc", "paused-cli-gh-1.rc"} {
		if got := readTrim(rcFile); got != "blocked" {
			t.Fatalf("paused cross-user %s = %q, want blocked", rcFile, got)
		}
	}
	pausedPrompt := readTrim("paused-prompt-1.txt")
	if strings.Contains(pausedPrompt, "MULTICA_GH_PATH") || !strings.Contains(pausedPrompt, "unavailable") {
		t.Fatalf("paused cross-user prompt mismatch:\n%s", pausedPrompt)
	}

	// 5. Explicit custom_env.GH_TOKEN (HealthPort > 0, warm reuse across 2 turns):
	// preserves static token, strips ambient host creds, does not set proxy/MULTICA_GH_PATH.
	makeCustomTask := func(id, priorSess, priorDir string) Task {
		return Task{
			ID:                   id,
			AuthToken:            "mat_" + id,
			WorkspaceID:          "ws-u",
			RuntimeID:            "rt-u",
			RuntimeMode:          "local",
			RuntimeOwnerID:       "owner-1",
			InitiatorID:          "other-member-2",
			IssueID:              "issue-custom",
			AgentID:              "agent-custom",
			PriorSessionID:       priorSess,
			PriorWorkDir:         priorDir,
			AgentGitIdentityMode: "bot",
			Agent: &AgentData{
				ID:   "agent-custom",
				Name: "BotAgent",
				CustomEnv: map[string]string{
					"TEST_CASE_TAG": "custom",
					"GH_TOKEN":      "ghp_custom_explicit_777",
				},
			},
		}
	}
	resC1, err := d.runTask(t.Context(), makeCustomTask("u-c1", "", ""), "claude", 0, logger)
	if err != nil || resC1.Status != "completed" {
		t.Fatalf("custom_env turn 1 failed: %q %v", resC1.Status, err)
	}
	resC2, err := d.runTask(t.Context(), makeCustomTask("u-c2", resC1.SessionID, resC1.WorkDir), "claude", 0, logger)
	if err != nil || resC2.Status != "completed" {
		t.Fatalf("custom_env turn 2 failed: %q %v", resC2.Status, err)
	}
	customPids := strings.Fields(readTrim("custom-pids.log"))
	if len(customPids) != 2 || customPids[0] != customPids[1] {
		t.Fatalf("expected warm PID reuse with custom_env.GH_TOKEN under HealthPort>0, got pids=%v", customPids)
	}
	wantCustomGH := "GH_TOKEN=ghp_custom_explicit_777|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no"
	for _, turnNum := range []string{"1", "2"} {
		if got := readTrim("custom-plain-gh-" + turnNum + ".txt"); got != wantCustomGH {
			t.Fatalf("custom_env turn %s gh = %q, want %q", turnNum, got, wantCustomGH)
		}
		if got := readTrim("custom-gh-path-" + turnNum + ".txt"); got != "" {
			t.Fatalf("custom_env turn %s must not set MULTICA_GH_PATH, got %q", turnNum, got)
		}
		if got := readTrim("custom-gh-proxy-" + turnNum + ".txt"); got != "" {
			t.Fatalf("custom_env turn %s must not set MULTICA_GH_PROXY, got %q", turnNum, got)
		}
	}
	customPrompt := readTrim("custom-prompt-1.txt")
	if strings.Contains(customPrompt, "MULTICA_GH_PATH") || !strings.Contains(customPrompt, "configured environment credentials") {
		t.Fatalf("custom_env prompt mismatch:\n%s", customPrompt)
	}
}

// TestRunTaskFallbackPathIsolationMatrix verifies Must-fix #1: when the
// dynamic `gh` proxy shim is unavailable (either HealthPort == 0 or host `gh`
// not found on PATH) and no Bot token is minted (no authorized repos or HTTP
// 503), ONLY confirmed direct personal local runs (`RuntimeMode == "local" &&
// RuntimeOwnerID != "" && InitiatorID == RuntimeOwnerID`) may fall back to
// host GitHub credentials. Unattended tasks whose accountable owner matches
// the runtime owner, ownerless runtimes, same-user cloud runtimes, unknown
// runtime modes, and cross-user runs MUST all strip ambient host credentials
// and isolate GH_CONFIG_DIR on both cold and warm-pooled runs, while explicit
// agent custom_env.GH_TOKEN remains preserved.
func TestRunTaskFallbackPathIsolationMatrix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixtures")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	hostGHConfig := filepath.Join(t.TempDir(), "host-gh-config")
	if err := os.MkdirAll(hostGHConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostGHConfig, "hosts.yml"), []byte("github.com:\n  oauth_token: ghp_host_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "ghp_host_gh_token")
	t.Setenv("GITHUB_TOKEN", "ghp_host_github_token")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghp_host_ent_token")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghp_host_github_ent_token")
	t.Setenv("GH_CONFIG_DIR", hostGHConfig)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "github/repo-token") {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"mint unavailable"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	// Empty bin dir so findRealGHPath cannot locate host `gh` in the
	// missing_host_gh mode, while still keeping standard POSIX shell utils.
	systemPath := os.Getenv("PATH")
	var noGHDirs []string
	for _, dir := range filepath.SplitList(systemPath) {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "gh")); err == nil {
			continue
		}
		noGHDirs = append(noGHDirs, dir)
	}
	noGHPath := strings.Join(noGHDirs, string(os.PathListSeparator))

	type fallbackCase struct {
		name           string
		runtimeMode    string
		runtimeOwnerID string
		accountableID  string
		initiatorID    string
		customEnv      map[string]string
		wantIsolated   bool
		wantCustomTok  string
	}
	cases := []fallbackCase{
		{
			name:           "unattended_same_owner",
			runtimeMode:    "local",
			runtimeOwnerID: "owner-1",
			accountableID:  "owner-1",
			initiatorID:    "",
			wantIsolated:   true,
		},
		{
			name:           "ownerless_runtime",
			runtimeMode:    "local",
			runtimeOwnerID: "",
			initiatorID:    "owner-1",
			wantIsolated:   true,
		},
		{
			name:           "same_user_cloud",
			runtimeMode:    "cloud",
			runtimeOwnerID: "owner-1",
			initiatorID:    "owner-1",
			wantIsolated:   true,
		},
		{
			name:           "unknown_runtime_mode",
			runtimeMode:    "",
			runtimeOwnerID: "owner-1",
			initiatorID:    "owner-1",
			wantIsolated:   true,
		},
		{
			name:           "cross_user_local",
			runtimeMode:    "local",
			runtimeOwnerID: "owner-1",
			initiatorID:    "other-2",
			wantIsolated:   true,
		},
		{
			name:           "personal_local_direct",
			runtimeMode:    "local",
			runtimeOwnerID: "owner-1",
			initiatorID:    "owner-1",
			wantIsolated:   false,
		},
		{
			name:           "unattended_explicit_custom_env",
			runtimeMode:    "cloud",
			runtimeOwnerID: "owner-1",
			accountableID:  "owner-1",
			initiatorID:    "",
			customEnv:      map[string]string{"GH_TOKEN": "ghp_explicit_custom_555"},
			wantIsolated:   true,
			wantCustomTok:  "ghp_explicit_custom_555",
		},
	}

	type triggerMode struct {
		name       string
		healthPort int
		repos      []RepoData
		hideHostGH bool
	}
	triggers := []triggerMode{
		{
			name:       "health_port_zero_503",
			healthPort: 0,
			repos:      []RepoData{{URL: "https://github.com/acme/repo"}},
		},
		{
			name:       "missing_host_gh_no_repos",
			healthPort: 19555,
			repos:      nil,
			hideHostGH: true,
		},
	}

	for _, trig := range triggers {
		t.Run(trig.name, func(t *testing.T) {
			if trig.hideHostGH {
				t.Setenv("PATH", noGHPath)
			}
			for _, warmEnabled := range []bool{false, true} {
				poolLabel := "cold"
				if warmEnabled {
					poolLabel = "warm"
				}
				t.Run(poolLabel, func(t *testing.T) {
					captureDir := t.TempDir()
					fakeClaude := filepath.Join(t.TempDir(), "fake-claude-matrix.sh")
					writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--version" ]; then
    echo "2.1.78 (Claude Code)"
    exit 0
  fi
done
while IFS= read -r line; do
  [ -z "$line" ] && continue
  tag="$TEST_MATRIX_TAG"
  has_host_cfg="no"
  if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
    has_host_cfg="yes"
  fi
  printf '%s\n' "$line" > "`+captureDir+`/${tag}-prompt.txt"
  printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|GH_ENT=%s|GITHUB_ENT=%s|CFG_SET=%s|HOST_CFG=%s|GH_PATH=%s\n' \
    "$GH_TOKEN" "$GITHUB_TOKEN" "$GH_ENTERPRISE_TOKEN" "$GITHUB_ENTERPRISE_TOKEN" \
    "$([ -n "$GH_CONFIG_DIR" ] && echo yes || echo no)" "$has_host_cfg" "$MULTICA_GH_PATH" \
    > "`+captureDir+`/${tag}-env.txt"
  printf '{"type":"system","subtype":"init","session_id":"sess-%s"}\n' "$tag"
  printf '{"type":"result","subtype":"success","session_id":"sess-%s","result":"ok"}\n' "$tag"
done
`))

					logger := slog.New(slog.NewTextHandler(io.Discard, nil))
					var pool *agent.WarmSessionPool
					if warmEnabled {
						pool = agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{
							IdleTTL: time.Minute,
							MaxIdle: 4,
							Logger:  logger,
						})
						defer pool.Close()
					}
					workspacesRoot := t.TempDir()
					if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
						workspacesRoot = resolved
					}
					d := &Daemon{
						cfg: Config{
							ServerBaseURL:  srv.URL,
							WorkspacesRoot: workspacesRoot,
							HealthPort:     trig.healthPort,
							AgentTimeout:   20 * time.Second,
							Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
						},
						client:          NewClient(srv.URL),
						sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
						workspaces: map[string]*workspaceState{
							"ws-m": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
						},
						activeEnvRoots: make(map[string]int),
						warmPool:       pool,
						logger:         logger,
					}
					defer d.closeSessionMCPProxy()

					for _, tc := range cases {
						t.Run(tc.name, func(t *testing.T) {
							customEnv := map[string]string{"TEST_MATRIX_TAG": tc.name}
							for k, v := range tc.customEnv {
								customEnv[k] = v
							}
							task := Task{
								ID:                   "task-m-" + tc.name,
								AuthToken:            "mat_m_" + tc.name,
								WorkspaceID:          "ws-m",
								RuntimeID:            "rt-m",
								RuntimeMode:          tc.runtimeMode,
								RuntimeOwnerID:       tc.runtimeOwnerID,
								AccountableUserID:    tc.accountableID,
								InitiatorID:          tc.initiatorID,
								IssueID:              "issue-m-" + tc.name,
								AgentID:              "agent-m-" + tc.name,
								AgentGitIdentityMode: "bot",
								Repos:                trig.repos,
								Agent: &AgentData{
									ID:        "agent-m-" + tc.name,
									Name:      "BotAgent",
									CustomEnv: customEnv,
								},
							}
							res, err := d.runTask(t.Context(), task, "claude", 0, logger)
							if err != nil || res.Status != "completed" {
								t.Fatalf("runTask failed: %q %v", res.Status, err)
							}
							envBytes, err := os.ReadFile(filepath.Join(captureDir, tc.name+"-env.txt"))
							if err != nil {
								t.Fatal(err)
							}
							envLine := strings.TrimSpace(string(envBytes))
							promptBytes, err := os.ReadFile(filepath.Join(captureDir, tc.name+"-prompt.txt"))
							if err != nil {
								t.Fatal(err)
							}
							promptText := string(promptBytes)

							if tc.wantCustomTok != "" {
								wantPrefix := "GH_TOKEN=" + tc.wantCustomTok + "|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|CFG_SET=yes|HOST_CFG=no|GH_PATH="
								if envLine != wantPrefix {
									t.Fatalf("custom_env env = %q, want %q", envLine, wantPrefix)
								}
								if !strings.Contains(promptText, "configured environment credentials") || strings.Contains(promptText, "MULTICA_GH_PATH") {
									t.Fatalf("custom_env prompt mismatch:\n%s", promptText)
								}
								return
							}

							if tc.wantIsolated {
								wantPrefix := "GH_TOKEN=|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|CFG_SET=yes|HOST_CFG=no|"
								if !strings.HasPrefix(envLine, wantPrefix) {
									t.Fatalf("isolated run leaked host credentials: got %q, want prefix %q", envLine, wantPrefix)
								}
								if !strings.Contains(promptText, "unavailable") || strings.Contains(promptText, "MULTICA_GH_PATH") {
									t.Fatalf("isolated run prompt mismatch:\n%s", promptText)
								}
							} else {
								if !strings.Contains(envLine, "GH_TOKEN=ghp_host_gh_token") || !strings.Contains(envLine, "HOST_CFG=yes") {
									t.Fatalf("confirmed personal local fallback should retain host creds, got %q", envLine)
								}
							}
						})
					}
				})
			}
		})
	}
}

// TestGHAuthHandler_LateInFlightResponseAfterTaskClearDoesNotCacheOrReturnToken
// verifies Must-fix #2: when clearActiveRepoCheckoutTask runs while an upstream
// IssueGitHubRepoToken call is in flight, the upstream context is cancelled
// immediately, and even if the server already dispatched a late 200 token
// response after cleanup, the handler NEVER writes it into ghTokenCache and
// NEVER returns the token to the caller.
func TestGHAuthHandler_LateInFlightResponseAfterTaskClearDoesNotCacheOrReturnToken(t *testing.T) {
	const repoURL = "https://github.com/org-race/app"

	t.Run("deterministic_late_response_after_clear", func(t *testing.T) {
		inFlight := make(chan struct{})
		releaseServer := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseServer) }) }

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			close(inFlight)
			<-releaseServer
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
				Managed: true,
				Token:   "ghs_late_token_must_not_leak",
			})
		}))
		defer srv.Close()
		defer release()

		d := newTestDaemonForHealth(t, srv.URL)
		d.workspaces["ws-race"] = newWorkspaceState("ws-race", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))
		d.registerActiveRepoCheckoutTask("mat_race_1", activeRepoCheckoutTask{
			WorkspaceID:          "ws-race",
			TaskID:               "task-race-1",
			RuntimeMode:          "local",
			RuntimeOwnerID:       "u1",
			InitiatorID:          "u1",
			AgentGitIdentityMode: "bot",
		})

		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			body, _ := json.Marshal(ghAuthRequest{RepoURL: repoURL})
			req := httptest.NewRequest(http.MethodPost, "/repo/gh-auth", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer mat_race_1")
			rec := httptest.NewRecorder()
			d.ghAuthHandler().ServeHTTP(rec, req)
			done <- rec
		}()

		<-inFlight
		d.clearActiveRepoCheckoutTask("mat_race_1")

		// Because IssueGitHubRepoToken is bound to the turn's lifetime context,
		// ghAuthHandler must abort and return 401 immediately BEFORE the slow
		// upstream server is released.
		var rec *httptest.ResponseRecorder
		select {
		case rec = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("expected clearActiveRepoCheckoutTask to cancel in-flight IssueGitHubRepoToken immediately")
		}
		release()

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("late gh-auth status = %d, want 401; body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "ghs_late_token_must_not_leak") {
			t.Fatalf("late gh-auth response leaked token: %s", rec.Body.String())
		}
		if tok, ok := d.cachedGHRepoToken("task-race-1", repoURL); ok {
			t.Fatalf("late gh-auth repopulated cache for ended task: %q", tok)
		}
	})

	t.Run("late_response_ignoring_cancellation_never_caches_or_returns_token", func(t *testing.T) {
		// Simulate the narrow race where the upstream HTTP response already
		// arrived and decoded right as clearActiveRepoCheckoutTask ran, by
		// clearing the task inside a custom RoundTripper right after reading
		// the 200 response body before returning it to IssueGitHubRepoToken.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
				Managed: true,
				Token:   "ghs_post_read_race_token",
			})
		}))
		defer srv.Close()

		d := newTestDaemonForHealth(t, srv.URL)
		d.workspaces["ws-race2"] = newWorkspaceState("ws-race2", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))
		d.registerActiveRepoCheckoutTask("mat_race_2", activeRepoCheckoutTask{
			WorkspaceID:          "ws-race2",
			TaskID:               "task-race-2",
			RuntimeMode:          "local",
			RuntimeOwnerID:       "u1",
			InitiatorID:          "u1",
			AgentGitIdentityMode: "bot",
		})
		origTransport := d.client.client.Transport
		if origTransport == nil {
			origTransport = http.DefaultTransport
		}
		d.client.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			resp, err := origTransport.RoundTrip(req)
			// Clear the task AFTER the server responded 200 so IssueGitHubRepoToken
			// returns (tokenResp, nil) cleanly and hits the post-mint guard.
			d.clearActiveRepoCheckoutTask("mat_race_2")
			return resp, err
		})

		body, _ := json.Marshal(ghAuthRequest{RepoURL: repoURL})
		req := httptest.NewRequest(http.MethodPost, "/repo/gh-auth", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer mat_race_2")
		rec := httptest.NewRecorder()
		d.ghAuthHandler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("post-read race status = %d, want 401; body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "ghs_post_read_race_token") {
			t.Fatalf("post-read race leaked token in body: %s", rec.Body.String())
		}
		if tok, ok := d.cachedGHRepoToken("task-race-2", repoURL); ok {
			t.Fatalf("post-read race wrote token into cache for ended task: %q", tok)
		}
	})

	t.Run("concurrent_auth_and_clear_race_stress", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{
				Managed: true,
				Token:   "ghs_stress_token",
			})
		}))
		defer srv.Close()

		d := newTestDaemonForHealth(t, srv.URL)
		d.workspaces["ws-stress"] = newWorkspaceState("ws-stress", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"bot"}`))

		for i := 0; i < 30; i++ {
			tok := "mat_stress_" + string(rune('a'+i%26)) + "_" + time.Now().Format("150405.000000")
			taskID := "task-stress-" + tok
			d.registerActiveRepoCheckoutTask(tok, activeRepoCheckoutTask{
				WorkspaceID:          "ws-stress",
				TaskID:               taskID,
				RuntimeMode:          "local",
				RuntimeOwnerID:       "u1",
				InitiatorID:          "u1",
				AgentGitIdentityMode: "bot",
			})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				body, _ := json.Marshal(ghAuthRequest{RepoURL: repoURL})
				req := httptest.NewRequest(http.MethodPost, "/repo/gh-auth", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+tok)
				rec := httptest.NewRecorder()
				d.ghAuthHandler().ServeHTTP(rec, req)
			}()
			go func() {
				defer wg.Done()
				d.clearActiveRepoCheckoutTask(tok)
			}()
			wg.Wait()

			if cached, ok := d.cachedGHRepoToken(taskID, repoURL); ok {
				t.Fatalf("iteration %d: ended task %s still had cached token %q after concurrent clear", i, taskID, cached)
			}
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
