package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestParseGitHubPRURL(t *testing.T) {
	owner, repo, num, ok := parseGitHubPRURL("https://github.com/n8n-io/n8n/pull/1234/files?w=1")
	if !ok || owner != "n8n-io" || repo != "n8n" || num != 1234 {
		t.Fatalf("got (%q, %q, %d, %v), want (n8n-io, n8n, 1234, true)", owner, repo, num, ok)
	}
	if _, _, _, ok := parseGitHubPRURL("https://gitlab.com/acme/repo/-/merge_requests/5"); ok {
		t.Fatal("expected non-github URL to fail")
	}
}

func TestNormalizeLocalPRState(t *testing.T) {
	if got := normalizeLocalPRState("OPEN", true, false); got != "draft" {
		t.Fatalf("got %q, want draft", got)
	}
	if got := normalizeLocalPRState("CLOSED", false, true); got != "merged" {
		t.Fatalf("got %q, want merged", got)
	}
	if got := normalizeLocalPRState("MERGED", false, false); got != "merged" {
		t.Fatalf("got %q, want merged", got)
	}
	if got := normalizeLocalPRState("CLOSED", false, false); got != "closed" {
		t.Fatalf("got %q, want closed", got)
	}
}

func TestSyncAndListDaemonLocalGitHubPRs_EndToEnd(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	const appInstallationID int64 = 30990011
	created := prAutoCompleteTestIssue(t, "local gh pr sync", appInstallationID)

	// Sync a local-gh PR (installation_id = 0) with checks snapshot + explicit issue link.
	syncReq := withURLParam(newRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{
			{
				"repo_owner":          "n8n-io",
				"repo_name":           "n8n",
				"number":              701,
				"title":               created.Identifier + ": local gh PR",
				"state":               "open",
				"html_url":            "https://github.com/n8n-io/n8n/pull/701",
				"branch":              "fix/local-gh",
				"author_login":        "forrestchang",
				"head_sha":            "deadbeef01",
				"additions":           25,
				"deletions":           4,
				"changed_files":       2,
				"mergeable":           "MERGEABLE",
				"merge_state_status":  "CLEAN",
				"checks_rollup_state": "SUCCESS",
				"check_runs": []map[string]any{
					{"name": "ci/test", "status": "completed", "conclusion": "success"},
				},
				"issue_id":     created.ID,
				"linked_by_id": testUserID,
			},
		},
	}), "workspaceId", testWorkspaceID)
	w := testutil.Call(t, testHandler.SyncDaemonGitHubPRs, syncReq).Want(http.StatusOK)
	var syncBody struct {
		Synced int `json:"synced"`
	}
	if err := json.NewDecoder(w.Body).Decode(&syncBody); err != nil || syncBody.Synced != 1 {
		t.Fatalf("sync response = %+v (err=%v), want synced=1", syncBody, err)
	}

	// PR sidebar list returns the local-gh PR with snapshot fields even if PRRefresh is disabled.
	list := listIssuePRsForTest(t, created.ID)
	if len(list.PullRequests) != 1 {
		t.Fatalf("pull_requests count = %d, want 1", len(list.PullRequests))
	}
	pr := list.PullRequests[0]
	if pr.Number != 701 || pr.RepoOwner != "n8n-io" || pr.ChecksTotal != 1 || pr.ChecksPassed != 1 {
		t.Fatalf("unexpected PR card payload: %+v", pr)
	}
	if pr.Mergeable == nil || *pr.Mergeable != "mergeable" {
		t.Fatalf("expected mergeable snapshot on local-gh PR, got %+v", pr.Mergeable)
	}

	// Owner's daemon sees the PR in /github/local-prs for background polling.
	listReq := withURLParam(newRequest("GET", "/api/daemon/workspaces/"+testWorkspaceID+"/github/local-prs", nil), "workspaceId", testWorkspaceID)
	lw := testutil.Call(t, testHandler.ListDaemonLocalGitHubPRs, listReq).Want(http.StatusOK)
	var localList struct {
		PullRequests []daemonLocalGitHubPRItem `json:"pull_requests"`
	}
	if err := json.NewDecoder(lw.Body).Decode(&localList); err != nil {
		t.Fatalf("decode local-prs: %v", err)
	}
	found := false
	for _, item := range localList.PullRequests {
		if item.RepoOwner == "n8n-io" && item.RepoName == "n8n" && item.Number == 701 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected n8n-io/n8n#701 in local-prs list, got %+v", localList.PullRequests)
	}

	// Merging the local-gh PR completes the issue automatically.
	mergeReq := withURLParam(newRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{
			{
				"repo_owner": "n8n-io",
				"repo_name":  "n8n",
				"number":     701,
				"title":      created.Identifier + ": local gh PR",
				"state":      "merged",
				"merged":     true,
				"html_url":   "https://github.com/n8n-io/n8n/pull/701",
				"updated_at": "2026-12-20T20:00:00Z",
				"merged_at":  "2026-12-20T20:00:00Z",
			},
		},
	}), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, mergeReq).Want(http.StatusOK)
	if got := issueStatusForTest(t, created.ID); got != "done" {
		t.Fatalf("issue status after local-gh PR merge = %q, want done", got)
	}
}

func TestLinkIssuePullRequest_HydratesPublicExternalGitHubPR(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/oss-org/oss-repo/pulls/88" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":        88,
				"title":         "External OSS fix",
				"state":         "open",
				"draft":         false,
				"merged":        false,
				"html_url":      "https://github.com/oss-org/oss-repo/pull/88",
				"created_at":    "2026-12-20T10:00:00Z",
				"updated_at":    "2026-12-20T10:05:00Z",
				"additions":     10,
				"deletions":     2,
				"changed_files": 1,
				"head":          map[string]any{"ref": "fix-oss", "sha": "cafe1234"},
				"user":          map[string]any{"login": "contributor"},
				"base": map[string]any{
					"repo": map[string]any{
						"name":  "oss-repo",
						"owner": map[string]any{"login": "oss-org"},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	created := prAutoCompleteTestIssue(t, "external link", 30990012)
	req := withURLParam(newRequest("POST", "/api/issues/"+created.ID+"/pull-requests", map[string]any{
		"url": "https://github.com/oss-org/oss-repo/pull/88",
	}), "id", created.ID)
	testutil.Call(t, testHandler.LinkIssuePullRequest, req).Want(http.StatusOK)

	list := listIssuePRsForTest(t, created.ID)
	if len(list.PullRequests) != 1 || list.PullRequests[0].Number != 88 || list.PullRequests[0].RepoOwner != "oss-org" {
		t.Fatalf("expected hydrated external PR #88, got %+v", list.PullRequests)
	}
}

func TestGitHubSetupCallback_RedirectsToOAuthWhenExistingInstallLacksCode(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	t.Setenv("GITHUB_WEBHOOK_SECRET", "oauth-resume-secret")
	t.Setenv("GITHUB_APP_CLIENT_ID", "Iv1.testclient")
	t.Setenv("GITHUB_APP_CLIENT_SECRET", "test-client-secret")
	t.Setenv("FRONTEND_ORIGIN", "https://app.multica.test")

	state, err := signGitHubState(testWorkspaceID, false)
	if err != nil {
		t.Fatalf("signGitHubState: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/github/setup?installation_id=777888999&setup_action=update&state="+url.QueryEscape(state), nil)
	rec := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 redirect to GitHub OAuth", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "/login/oauth/authorize?") || !strings.Contains(loc, "client_id=Iv1.testclient") {
		t.Fatalf("Location = %q, want redirect to /login/oauth/authorize", loc)
	}
	parsedLoc, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	oauthState := parsedLoc.Query().Get("state")
	gotWS, gotInst, _, ok := verifyGitHubInstallOAuthState(oauthState)
	if !ok || gotWS != testWorkspaceID || gotInst != 777888999 {
		t.Fatalf("redirect oauth state = (%q, %d, %v), want (%q, 777888999, true)", gotWS, gotInst, ok, testWorkspaceID)
	}
}
