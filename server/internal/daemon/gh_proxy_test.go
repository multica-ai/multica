package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGHAuthHandler_RoutingCachingAndCrossUserGuard(t *testing.T) {
	var tokenRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/workspaces/ws-1/github/repo-token" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			RepoURL string `json:"repo_url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		tokenRequests.Add(1)
		w.Header().Set("Content-Type", "application/json")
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
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "bot",
	})
	crossToken := "task-tok-cross"
	d.registerActiveRepoCheckoutTask(crossToken, activeRepoCheckoutTask{
		WorkspaceID:          "ws-1",
		TaskID:               "task-cross",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-colleague",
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

	// 1. Connected repo mints Bot token and caches subsequent calls.
	r1 := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"})
	if r1.Mode != "bot" || r1.Token != "ghs_org_a_token" {
		t.Fatalf("r1 = %+v, want bot ghs_org_a_token", r1)
	}
	r2 := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"})
	if r2.Mode != "bot" || r2.Token != "ghs_org_a_token" {
		t.Fatalf("r2 = %+v", r2)
	}
	if tokenRequests.Load() != 1 {
		t.Fatalf("expected cached token (1 upstream request), got %d", tokenRequests.Load())
	}

	// 2. Second owner in same workspace resolves its own distinct token (multi-owner support).
	rOrgB := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-b/other", OperationKind: "repo"})
	if rOrgB.Mode != "bot" || rOrgB.Token != "ghs_org_b_token" {
		t.Fatalf("rOrgB = %+v, want bot ghs_org_b_token", rOrgB)
	}

	// 3. Host-only admin op falls back on personal local runtime, but is blocked on cross-user task.
	rOwnerAdmin := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "host_only"})
	if rOwnerAdmin.Mode != "host_fallback" {
		t.Fatalf("rOwnerAdmin = %+v, want host_fallback", rOwnerAdmin)
	}
	rCrossAdmin := call(crossToken, ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "host_only"})
	if rCrossAdmin.Mode != "blocked" {
		t.Fatalf("rCrossAdmin = %+v, want blocked", rCrossAdmin)
	}

	// 4. External unconnected OSS repo falls back on personal local runtime, blocked on cross-user task.
	rOwnerExt := call(ownerToken, ghAuthRequest{RepoURL: "https://github.com/n8n-io/n8n", OperationKind: "repo"})
	if rOwnerExt.Mode != "host_fallback" {
		t.Fatalf("rOwnerExt = %+v, want host_fallback", rOwnerExt)
	}
	rCrossExt := call(crossToken, ghAuthRequest{RepoURL: "https://github.com/n8n-io/n8n", OperationKind: "repo"})
	if rCrossExt.Mode != "blocked" {
		t.Fatalf("rCrossExt = %+v, want blocked", rCrossExt)
	}

	// 5. Workspace in host mode passes straight through.
	d.workspaces["ws-host"] = newWorkspaceState("ws-host", nil, "v1", nil, json.RawMessage(`{"agent_git_identity_mode":"host"}`))
	d.registerActiveRepoCheckoutTask("task-tok-host", activeRepoCheckoutTask{
		WorkspaceID:          "ws-host",
		TaskID:               "task-host",
		RuntimeOwnerID:       "user-owner",
		InitiatorID:          "user-owner",
		AgentGitIdentityMode: "host",
	})
	rHost := call("task-tok-host", ghAuthRequest{RepoURL: "https://github.com/org-a/app", OperationKind: "repo"})
	if rHost.Mode != "host" {
		t.Fatalf("rHost = %+v, want host", rHost)
	}
}

func TestEnsureGHShim_SkipsOwnShimDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix executable permission test")
	}
	tmp := t.TempDir()
	fakeBinDir := filepath.Join(tmp, "real-bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGH := filepath.Join(fakeBinDir, "gh")
	if err := os.WriteFile(fakeGH, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wsRoot := filepath.Join(tmp, "workspaces")
	shimDirExpected := filepath.Join(wsRoot, ghShimDirName)
	t.Setenv("PATH", shimDirExpected+string(os.PathListSeparator)+fakeBinDir)

	d := New(Config{WorkspacesRoot: wsRoot, HealthPort: 19514}, discardLogger())
	shimDir, realGH, err := d.ensureGHShim()
	if err != nil {
		t.Fatalf("ensureGHShim: %v", err)
	}
	if shimDir != shimDirExpected {
		t.Fatalf("shimDir = %q, want %q", shimDir, shimDirExpected)
	}
	if realGH != fakeGH {
		t.Fatalf("realGH = %q, want %q", realGH, fakeGH)
	}
	if _, err := os.Stat(filepath.Join(shimDir, "gh")); err != nil {
		t.Fatalf("expected shim executable to exist: %v", err)
	}
}

func TestGHSyncPRHandler_StampsIssueAndInitiator(t *testing.T) {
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
	if len(received) != 1 || received[0].IssueID != "issue-123" || received[0].LinkedByID != "user-owner" {
		t.Fatalf("received = %+v", received)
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
}
