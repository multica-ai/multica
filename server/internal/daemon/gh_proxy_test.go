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
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

	// 6. Explicit host compatibility mode passes straight through.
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

func TestGHSyncPRHandler_ForwardsWithoutClientIssueLink(t *testing.T) {
	var received []SyncGitHubPRItem
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/workspaces/ws-1/github/sync-prs" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			PullRequests []SyncGitHubPRItem `json:"pull_requests"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		received = append(received, body.PullRequests...)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"synced":1}`))
	}))
	t.Cleanup(srv.Close)

	d := New(Config{ServerBaseURL: srv.URL, HealthPort: 19514}, discardLogger())
	d.client = NewClient(srv.URL)
	d.registerActiveRepoCheckoutTask("tok-1", activeRepoCheckoutTask{
		WorkspaceID:    "ws-1",
		TaskID:         "task-1",
		IssueID:        "issue-123",
		InitiatorID:    "user-owner",
		RuntimeOwnerID: "user-owner",
		RuntimeMode:    "local",
	})

	payload, _ := json.Marshal(SyncGitHubPRItem{
		RepoOwner: "n8n-io",
		RepoName:  "n8n",
		Number:    99,
		Title:     "Fix workflow",
		State:     "open",
		HTMLURL:   "https://github.com/n8n-io/n8n/pull/99",
	})
	req := httptest.NewRequest(http.MethodPost, "/repo/gh-sync-pr", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer tok-1")
	rec := httptest.NewRecorder()
	d.ghSyncPRHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if len(received) != 1 || received[0].RepoOwner != "n8n-io" || received[0].Number != 99 {
		t.Fatalf("received = %+v", received)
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
