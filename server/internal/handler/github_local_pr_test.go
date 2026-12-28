package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newLocalPRDaemonRequest(method, path string, body any, workspaceID, daemonID, ownerID string) *http.Request {
	req := newDaemonTokenRequest(method, path, body, workspaceID, daemonID)
	// Strip the default testUserID owner from newDaemonTokenRequest when a
	// different owner (or ownerless cloud token) is requested.
	base := httptest.NewRequest(method, path, req.Body)
	base.Header.Set("Content-Type", "application/json")
	ctx := middleware.WithDaemonContext(base.Context(), workspaceID, daemonID)
	if ownerID != "" {
		ctx = middleware.WithDaemonTokenOwnerID(ctx, ownerID)
	}
	return base.WithContext(ctx)
}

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

	// Use deterministic strictly ascending timestamps so wall-clock time never
	// causes the subsequent merge sync to look older than the initial open sync.
	openTime := "2026-12-20T18:00:00Z"
	mergeTime := "2026-12-20T20:00:00Z"

	// Sync a local-gh PR (installation_id = 0) via an owner-bound mdt_ daemon
	// token (no X-User-ID header). Auto-linking binds the PR via identifier.
	syncReq := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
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
				"created_at":          openTime,
				"updated_at":          openTime,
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
			},
		},
	}, testWorkspaceID, "daemon-owner-a", testUserID), "workspaceId", testWorkspaceID)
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

	// Owner's mdt_ daemon sees the PR in /github/local-prs for background polling.
	listReq := withURLParam(newLocalPRDaemonRequest("GET", "/api/daemon/workspaces/"+testWorkspaceID+"/github/local-prs", nil, testWorkspaceID, "daemon-owner-a", testUserID), "workspaceId", testWorkspaceID)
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
		t.Fatalf("expected n8n-io/n8n#701 in owner's local-prs list, got %+v", localList.PullRequests)
	}

	// Merging the local-gh PR completes the issue automatically.
	mergeReq := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{
			{
				"repo_owner": "n8n-io",
				"repo_name":  "n8n",
				"number":     701,
				"title":      created.Identifier + ": local gh PR",
				"state":      "merged",
				"merged":     true,
				"html_url":   "https://github.com/n8n-io/n8n/pull/701",
				"created_at": openTime,
				"updated_at": mergeTime,
				"merged_at":  mergeTime,
			},
		},
	}, testWorkspaceID, "daemon-owner-a", testUserID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, mergeReq).Want(http.StatusOK)
	if got := issueStatusForTest(t, created.ID); got != "done" {
		t.Fatalf("issue status after local-gh PR merge = %q, want done", got)
	}
}

func TestSyncAndListDaemonLocalGitHubPRs_OwnerlessCrossMemberAndPagination(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	ctx := context.Background()
	const appInstallationID int64 = 30990014
	issueA := prAutoCompleteTestIssue(t, "owner A local prs", appInstallationID)
	issueB := prAutoCompleteTestIssue(t, "owner B local prs", appInstallationID)

	// Create a second member in the same workspace.
	memberBUser, err := testHandler.Queries.CreateUser(ctx, db.CreateUserParams{
		Name:  "Member B",
		Email: "member-b-" + uuid.NewString()[:8] + "@multica.test",
	})
	if err != nil {
		t.Fatalf("CreateUser member B: %v", err)
	}
	memberBID := uuidToString(memberBUser.ID)
	if _, err := testHandler.Queries.CreateMember(ctx, db.CreateMemberParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		UserID:      memberBUser.ID,
		Role:        "member",
	}); err != nil {
		t.Fatalf("CreateMember member B: %v", err)
	}

	// 1. Ownerless/cloud daemon token is rejected on sync and receives empty list.
	ownerlessSync := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "ext-org",
			"repo_name":  "ext-repo",
			"number":     1,
			"title":      issueA.Identifier + ": unauthorized cloud sync",
			"state":      "open",
			"created_at": "2026-12-20T10:00:00Z",
			"updated_at": "2026-12-20T10:00:00Z",
		}},
	}, testWorkspaceID, "cloud-daemon", ""), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, ownerlessSync).Want(http.StatusForbidden)

	ownerlessList := withURLParam(newLocalPRDaemonRequest("GET", "/api/daemon/workspaces/"+testWorkspaceID+"/github/local-prs", nil, testWorkspaceID, "cloud-daemon", ""), "workspaceId", testWorkspaceID)
	olw := testutil.Call(t, testHandler.ListDaemonLocalGitHubPRs, ownerlessList).Want(http.StatusOK)
	var olBody struct {
		PullRequests []daemonLocalGitHubPRItem `json:"pull_requests"`
	}
	if err := json.NewDecoder(olw.Body).Decode(&olBody); err != nil || len(olBody.PullRequests) != 0 {
		t.Fatalf("ownerless local-prs = %+v (err=%v), want empty", olBody, err)
	}

	// 2. Member A syncs 52 open PRs in two batches; Member B syncs 1 open PR.
	// SQL owner filtering must prevent Member A's 52 PRs from starving Member B.
	for batchStart := 1; batchStart <= 52; batchStart += 30 {
		var items []map[string]any
		for n := batchStart; n < batchStart+30 && n <= 52; n++ {
			items = append(items, map[string]any{
				"repo_owner": "alpha-org",
				"repo_name":  "alpha-repo",
				"number":     n,
				"title":      fmt.Sprintf("%s: alpha PR #%d", issueA.Identifier, n),
				"state":      "open",
				"created_at": "2026-12-20T11:00:00Z",
				"updated_at": "2026-12-20T11:00:00Z",
			})
		}
		req := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
			"pull_requests": items,
		}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
		testutil.Call(t, testHandler.SyncDaemonGitHubPRs, req).Want(http.StatusOK)
	}

	syncB := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "zeta-org",
			"repo_name":  "zeta-repo",
			"number":     901,
			"title":      issueB.Identifier + ": beta PR",
			"state":      "open",
			"created_at": "2026-12-20T11:05:00Z",
			"updated_at": "2026-12-20T11:05:00Z",
		}},
	}, testWorkspaceID, "daemon-b", memberBID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, syncB).Want(http.StatusOK)

	// Member B sees ONLY zeta-org/zeta-repo#901, never Member A's PRs.
	listBReq := withURLParam(newLocalPRDaemonRequest("GET", "/api/daemon/workspaces/"+testWorkspaceID+"/github/local-prs?limit=15", nil, testWorkspaceID, "daemon-b", memberBID), "workspaceId", testWorkspaceID)
	lbw := testutil.Call(t, testHandler.ListDaemonLocalGitHubPRs, listBReq).Want(http.StatusOK)
	var bBody struct {
		PullRequests []daemonLocalGitHubPRItem `json:"pull_requests"`
	}
	if err := json.NewDecoder(lbw.Body).Decode(&bBody); err != nil {
		t.Fatalf("decode member B local-prs: %v", err)
	}
	if len(bBody.PullRequests) != 1 || bBody.PullRequests[0].RepoOwner != "zeta-org" || bBody.PullRequests[0].Number != 901 {
		t.Fatalf("member B local-prs = %+v, want only zeta-org/zeta-repo#901", bBody.PullRequests)
	}

	// Member A paginates through all 52 PRs using the keyset cursor and never sees zeta-org#901.
	seenA := map[int32]bool{}
	var afterOwner, afterRepo string
	var afterNum int32
	for page := 0; page < 4; page++ {
		q := url.Values{"limit": {"20"}}
		if afterOwner != "" {
			q.Set("after_owner", afterOwner)
			q.Set("after_repo", afterRepo)
			q.Set("after_number", fmt.Sprintf("%d", afterNum))
		}
		req := withURLParam(newLocalPRDaemonRequest("GET", "/api/daemon/workspaces/"+testWorkspaceID+"/github/local-prs?"+q.Encode(), nil, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
		pw := testutil.Call(t, testHandler.ListDaemonLocalGitHubPRs, req).Want(http.StatusOK)
		var pBody struct {
			PullRequests []daemonLocalGitHubPRItem `json:"pull_requests"`
		}
		if err := json.NewDecoder(pw.Body).Decode(&pBody); err != nil {
			t.Fatalf("decode member A page %d: %v", page, err)
		}
		if len(pBody.PullRequests) == 0 {
			t.Fatalf("member A page %d returned 0 items", page)
		}
		for _, item := range pBody.PullRequests {
			if item.RepoOwner == "zeta-org" {
				t.Fatalf("member A saw member B's PR %+v", item)
			}
			if item.RepoOwner == "alpha-org" && item.RepoName == "alpha-repo" {
				seenA[item.Number] = true
			}
		}
		last := pBody.PullRequests[len(pBody.PullRequests)-1]
		afterOwner, afterRepo, afterNum = last.RepoOwner, last.RepoName, last.Number
	}
	if len(seenA) != 52 {
		t.Fatalf("member A paginated %d distinct alpha PRs, want 52", len(seenA))
	}

	// 3. Unauthorized member write guard (A5): Member B did NOT link Member A's
	// alpha-org/alpha-repo#1 and MUST NOT be able to mark it merged or move
	// issueA to done.
	memberBMergeAttempt := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "alpha-org",
			"repo_name":  "alpha-repo",
			"number":     1,
			"title":      issueA.Identifier + ": hijacked merge",
			"state":      "merged",
			"merged":     true,
			"created_at": "2026-12-20T11:00:00Z",
			"updated_at": "2026-12-20T12:00:00Z",
			"merged_at":  "2026-12-20T12:00:00Z",
		}},
	}, testWorkspaceID, "daemon-b", memberBID), "workspaceId", testWorkspaceID)
	mw := testutil.Call(t, testHandler.SyncDaemonGitHubPRs, memberBMergeAttempt).Want(http.StatusOK)
	var mBody struct {
		Synced int `json:"synced"`
	}
	if err := json.NewDecoder(mw.Body).Decode(&mBody); err != nil || mBody.Synced != 0 {
		t.Fatalf("member B unauthorized merge synced = %+v (err=%v), want synced=0", mBody, err)
	}
	storedAlpha1, err := testHandler.Queries.GetGitHubPullRequest(ctx, db.GetGitHubPullRequestParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		RepoOwner:   "alpha-org",
		RepoName:    "alpha-repo",
		PrNumber:    1,
	})
	if err != nil {
		t.Fatalf("GetGitHubPullRequest alpha #1: %v", err)
	}
	if storedAlpha1.State != "open" {
		t.Fatalf("member B mutated member A's PR state to %q, want open", storedAlpha1.State)
	}
	if got := issueStatusForTest(t, issueA.ID); got == "done" {
		t.Fatalf("member B's unauthorized sync closed member A's issueA")
	}

	// Member B CAN legitimately update and merge their own PR (zeta-org#901), moving issueB to done.
	memberBOwnMerge := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "zeta-org",
			"repo_name":  "zeta-repo",
			"number":     901,
			"title":      issueB.Identifier + ": beta PR",
			"state":      "merged",
			"merged":     true,
			"created_at": "2026-12-20T11:05:00Z",
			"updated_at": "2026-12-20T12:05:00Z",
			"merged_at":  "2026-12-20T12:05:00Z",
		}},
	}, testWorkspaceID, "daemon-b", memberBID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, memberBOwnMerge).Want(http.StatusOK)
	if got := issueStatusForTest(t, issueB.ID); got != "done" {
		t.Fatalf("issueB status after member B merged own PR = %q, want done", got)
	}
}

func TestWriteLocalGitHubPRSnapshot_AppTakeoverSameHeadPreservesAppCI(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	ctx := context.Background()
	const appInstallationID int64 = 30990016
	created := prAutoCompleteTestIssue(t, "same-head snapshot race", appInstallationID)
	wsUUID := parseUUID(testWorkspaceID)
	headSHA := "sameheaddeadbeef01"
	t0 := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)

	// 1. Local sync inserts the PR row first (installation_id = 0).
	localRow, err := testHandler.Queries.UpsertLocalGitHubPullRequest(ctx, db.UpsertLocalGitHubPullRequestParams{
		WorkspaceID: wsUUID,
		RepoOwner:   "race-org",
		RepoName:    "race-repo",
		PrNumber:    88,
		Title:       created.Identifier + ": race PR",
		State:       "open",
		HtmlUrl:     "https://github.com/race-org/race-repo/pull/88",
		PrCreatedAt: pgtype.Timestamptz{Time: t0, Valid: true},
		PrUpdatedAt: pgtype.Timestamptz{Time: t0, Valid: true},
		HeadSha:     headSHA,
		OwnerID:     parseUUID(testUserID),
	})
	if err != nil {
		t.Fatalf("UpsertLocalGitHubPullRequest: %v", err)
	}

	// 2. App webhook takes ownership of the SAME head SHA and writes FAILURE CI.
	if _, err := testHandler.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
		WorkspaceID:    wsUUID,
		InstallationID: appInstallationID,
		RepoOwner:      "race-org",
		RepoName:       "race-repo",
		PrNumber:       88,
		Title:          created.Identifier + ": race PR",
		State:          "open",
		HtmlUrl:        "https://github.com/race-org/race-repo/pull/88",
		PrCreatedAt:    pgtype.Timestamptz{Time: t0, Valid: true},
		PrUpdatedAt:    pgtype.Timestamptz{Time: t0.Add(time.Minute), Valid: true},
		HeadSha:        headSHA,
	}); err != nil {
		t.Fatalf("App UpsertGitHubPullRequest: %v", err)
	}
	tx, err := testHandler.TxStarter.Begin(ctx)
	if err != nil {
		t.Fatalf("begin app snapshot tx: %v", err)
	}
	qtx := testHandler.Queries.WithTx(tx)
	if _, err := qtx.UpdateGitHubPRSnapshot(ctx, db.UpdateGitHubPRSnapshotParams{
		PrID:              localRow.ID,
		HeadSha:           headSHA,
		ChecksRollupState: pgtype.Text{String: "FAILURE", Valid: true},
		FetchedAt:         pgtype.Timestamptz{Time: t0.Add(2 * time.Minute), Valid: true},
	}); err != nil {
		tx.Rollback(ctx)
		t.Fatalf("App UpdateGitHubPRSnapshot: %v", err)
	}
	if err := qtx.InsertGitHubPRCheckRun(ctx, db.InsertGitHubPRCheckRunParams{
		PrID:       localRow.ID,
		HeadSha:    headSHA,
		Ordinal:    0,
		Name:       "app/ci",
		Status:     "completed",
		Conclusion: pgtype.Text{String: "failure", Valid: true},
	}); err != nil {
		tx.Rollback(ctx)
		t.Fatalf("App InsertGitHubPRCheckRun: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit app snapshot tx: %v", err)
	}

	// 3. Delayed local snapshot for the SAME head tries to write SUCCESS.
	// UpdateLocalGitHubPRSnapshot must abort inside the transaction, report
	// lostOwnership=true, and preserve the App's FAILURE CI & check runs.
	applied, lostOwnership := testHandler.writeLocalGitHubPRSnapshot(ctx, localRow.ID, headSHA, daemonSyncGitHubPRItem{
		ChecksRollupState: "SUCCESS",
		CheckRuns: []daemonSyncGitHubPRCheckRun{
			{Name: "local/ci", Status: "completed", Conclusion: "success"},
		},
	})
	if applied || !lostOwnership {
		t.Fatalf("writeLocalGitHubPRSnapshot = (applied=%v, lostOwnership=%v), want (false, true)", applied, lostOwnership)
	}

	after, err := testHandler.Queries.GetGitHubPullRequestByID(ctx, localRow.ID)
	if err != nil {
		t.Fatalf("GetGitHubPullRequestByID: %v", err)
	}
	if after.InstallationID != appInstallationID || after.ChecksRollupState.String != "FAILURE" {
		t.Fatalf("App snapshot was corrupted: installation_id=%d rollup=%q", after.InstallationID, after.ChecksRollupState.String)
	}
	checks, err := testHandler.Queries.ListGitHubPRCheckRunsForCompare(ctx, localRow.ID)
	if err != nil {
		t.Fatalf("ListGitHubPRCheckRunsForCompare: %v", err)
	}
	if len(checks) != 1 || checks[0].Name != "app/ci" {
		t.Fatalf("App check runs were replaced by delayed local snapshot: %+v", checks)
	}
}

func fireTestGitHubPRWebhook(t *testing.T, secret string, installationID int64, prNumber int32, title, branch, lifecycle string, updatedAt string) {
	t.Helper()
	var action, state string
	var merged bool
	var mergedAt, closedAt any
	switch lifecycle {
	case "edited":
		action, state = "edited", "open"
	case "merged":
		action, state, merged = "closed", "closed", true
		mergedAt, closedAt = updatedAt, updatedAt
	default:
		t.Fatalf("unknown lifecycle %q", lifecycle)
	}
	payload := map[string]any{
		"action": action,
		"pull_request": map[string]any{
			"number":     prNumber,
			"html_url":   fmt.Sprintf("https://github.com/race-link-org/widget/pull/%d", prNumber),
			"title":      title,
			"body":       "",
			"state":      state,
			"draft":      false,
			"merged":     merged,
			"merged_at":  mergedAt,
			"closed_at":  closedAt,
			"created_at": "2026-12-20T14:00:00Z",
			"updated_at": updatedAt,
			"head":       map[string]any{"ref": branch, "sha": "samehead999"},
			"user":       map[string]any{"login": "octocat"},
		},
		"repository":   map[string]any{"name": "widget", "owner": map[string]any{"login": "race-link-org"}},
		"installation": map[string]any{"id": installationID},
	}
	raw, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github", bytes.NewReader(raw))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", sig)
	testutil.Call(t, testHandler.HandleGitHubWebhook, req).Want(http.StatusAccepted)
}

func TestSyncDaemonGitHubPRs_ConcurrentAppTakeoverAndReassignOnlyCompletesB(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	ctx := context.Background()
	const secret = "concurrent-race-webhook-secret"
	const appInstallationID int64 = 30990019
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)

	issueA := prAutoCompleteTestIssue(t, "race issue A", appInstallationID)
	issueB := prAutoCompleteTestIssue(t, "race issue B", appInstallationID)

	// Start a local sync claiming issue A (t1), and pause inside its
	// transaction right before reconcileAutoLinks while a competing real App
	// webhook (edited -> issue B at t2, then merged at t3) fires in another
	// goroutine. Because the local sync holds the PostgreSQL row lock on
	// github_pull_request for the entire upsert+snapshot+reconcile transaction,
	// the App webhook serializes cleanly after it, replaces A's link with B,
	// and completes ONLY B — leaving A unlinked and in_progress.
	webhookStarted := make(chan struct{})
	webhookDone := make(chan struct{})
	localPRSyncBeforeLinkHook = func() {
		close(webhookStarted)
		// Yield briefly so the concurrent App webhook goroutine reaches
		// UpsertGitHubPullRequest and contends on the same PR row lock.
		time.Sleep(40 * time.Millisecond)
	}
	t.Cleanup(func() { localPRSyncBeforeLinkHook = nil })

	go func() {
		defer close(webhookDone)
		<-webhookStarted
		fireTestGitHubPRWebhook(t, secret, appInstallationID, 101, issueB.Identifier+" only B", "topic", "edited", "2026-12-20T15:02:00Z")
		fireTestGitHubPRWebhook(t, secret, appInstallationID, 101, issueB.Identifier+" only B", "topic", "merged", "2026-12-20T15:03:00Z")
	}()

	localReq := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner":          "race-link-org",
			"repo_name":           "widget",
			"number":              101,
			"title":               issueA.Identifier + " stale local A",
			"state":               "open",
			"html_url":            "https://github.com/race-link-org/widget/pull/101",
			"branch":              "topic",
			"created_at":          "2026-12-20T14:00:00Z",
			"updated_at":          "2026-12-20T15:01:00Z",
			"head_sha":            "samehead999",
			"checks_rollup_state": "PENDING",
		}},
	}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, localReq).Want(http.StatusOK)
	<-webhookDone

	if got := issueStatusForTest(t, issueB.ID); got != "done" {
		t.Fatalf("issue B status = %q, want done", got)
	}
	if got := len(listIssuePRsForTest(t, issueB.ID).PullRequests); got != 1 {
		t.Fatalf("issue B linked PRs = %d, want 1", got)
	}
	if got := issueStatusForTest(t, issueA.ID); got == "done" {
		t.Fatalf("issue A was wrongly closed to done by stale local sync")
	}
	if got := len(listIssuePRsForTest(t, issueA.ID).PullRequests); got != 0 {
		t.Fatalf("issue A linked PRs = %d, want 0", got)
	}

	// Verify statement-level SQL guards also block direct stale link/unlink calls
	// once the PR row is owned by the GitHub App.
	stored, err := testHandler.Queries.GetGitHubPullRequest(ctx, db.GetGitHubPullRequestParams{
		WorkspaceID: parseUUID(testWorkspaceID),
		RepoOwner:   "race-link-org",
		RepoName:    "widget",
		PrNumber:    101,
	})
	if err != nil {
		t.Fatalf("GetGitHubPullRequest: %v", err)
	}
	if rows, err := testHandler.Queries.LinkIssueToPullRequestWithOwner(ctx, db.LinkIssueToPullRequestWithOwnerParams{
		IssueID:             parseUUID(issueA.ID),
		PullRequestID:       stored.ID,
		LinkedByID:          parseUUID(testUserID),
		ExpectedPrUpdatedAt: stored.PrUpdatedAt,
	}); err != nil || rows != 0 {
		t.Fatalf("stale LinkIssueToPullRequestWithOwner on App PR = (%d, %v), want (0, nil)", rows, err)
	}
	if rows, err := testHandler.Queries.UnlinkLocalIssueFromPullRequest(ctx, db.UnlinkLocalIssueFromPullRequestParams{
		IssueID:             parseUUID(issueB.ID),
		PullRequestID:       stored.ID,
		ExpectedPrUpdatedAt: stored.PrUpdatedAt,
	}); err != nil || rows != 0 {
		t.Fatalf("stale UnlinkLocalIssueFromPullRequest on App PR = (%d, %v), want (0, nil)", rows, err)
	}
}

func TestSyncDaemonGitHubPRs_ReopenClosedPRAndNoAppAutoLinkStatus(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	// Create an isolated workspace with NO GitHub App, NO VCS, and NO runtimes
	// so auto_link transitions from no_integration -> local_gh_only -> disabled
	// can be verified cleanly.
	wsID := createTestWorkspaceForBindExisting(t)
	t.Cleanup(func() {
		dbfx.Exec(t, testutil.DeleteWorkspaceByID, wsID)
	})
	createIssueReq := newRequest(http.MethodPost, "/api/workspaces/"+wsID+"/issues", map[string]any{
		"title":  "no-app local gh status & reopen",
		"status": "in_progress",
	})
	createIssueReq.Header.Set("X-Workspace-ID", wsID)
	createIssueReq = withURLParam(createIssueReq, "id", wsID)
	iw := testutil.Call(t, testHandler.CreateIssue, createIssueReq).Want(http.StatusCreated)
	var issue struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
	}
	if err := json.NewDecoder(iw.Body).Decode(&issue); err != nil || issue.ID == "" {
		t.Fatalf("CreateIssue decode: %v", err)
	}

	listPRs := func() issuePullRequestsBodyForTest {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issue.ID+"/pull-requests", nil), "id", issue.ID)
		req.Header.Set("X-Workspace-ID", wsID)
		w := testutil.Call(t, testHandler.ListPullRequestsForIssue, req).Want(http.StatusOK)
		var out issuePullRequestsBodyForTest
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatalf("decode pull requests: %v", err)
		}
		return out
	}

	// 1. Even with an online owner-bound local runtime present, before any local
	// gh PR has been observed (the host may not have gh installed/logged in),
	// auto_link still reports no_integration.
	dbfx.Exec(t, `INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, owner_id) VALUES ($1, 'local-no-gh', 'Local Mac', 'local', 'claude', 'online', $2)`, wsID, testUserID)
	before := listPRs()
	if before.AutoLink == nil || before.AutoLink.Active || before.AutoLink.Reason != prAutoLinkReasonNoIntegration {
		t.Fatalf("before sync auto_link = %+v, want {Active:false Reason:no_integration}", before.AutoLink)
	}

	syncPhase := func(state string, merged bool, updatedAt string) {
		t.Helper()
		item := map[string]any{
			"repo_owner": "demo-no-app",
			"repo_name":  "sample",
			"number":     81,
			"title":      issue.Identifier + " local change",
			"state":      state,
			"merged":     merged,
			"branch":     "feature/reopen",
			"head_sha":   "def456",
			"created_at": "2026-12-20T10:00:00Z",
			"updated_at": updatedAt,
		}
		if merged {
			item["merged_at"] = updatedAt
		}
		req := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+wsID+"/github/sync-prs", map[string]any{
			"pull_requests": []map[string]any{item},
		}, wsID, "local-daemon", testUserID), "workspaceId", wsID)
		testutil.Call(t, testHandler.SyncDaemonGitHubPRs, req).Want(http.StatusOK)
	}

	// 2. Local open -> closed -> reopened: card returns to open and auto_link reports active via local_gh_only.
	syncPhase("open", false, "2026-12-20T10:01:00Z")
	syncPhase("closed", false, "2026-12-20T10:02:00Z")
	if got := listPRs().PullRequests; len(got) != 1 || got[0].State != "closed" {
		t.Fatalf("after close PRs = %+v, want 1 closed PR", got)
	}
	syncPhase("open", false, "2026-12-20T10:03:00Z")
	afterReopen := listPRs()
	if len(afterReopen.PullRequests) != 1 || afterReopen.PullRequests[0].State != "open" {
		t.Fatalf("after reopen PRs = %+v, want 1 open PR", afterReopen.PullRequests)
	}
	if afterReopen.AutoLink == nil || !afterReopen.AutoLink.Active || afterReopen.AutoLink.Reason != prAutoLinkReasonLocalGHOnly {
		t.Fatalf("with local PR auto_link = %+v, want {Active:true Reason:local_gh_only}", afterReopen.AutoLink)
	}

	// 3. Disabling auto-link in settings reports disabled even with local PRs present.
	dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"github_auto_link_prs_enabled": false}'::jsonb WHERE id = $1`, wsID)
	whenDisabled := listPRs()
	if whenDisabled.AutoLink == nil || whenDisabled.AutoLink.Active || whenDisabled.AutoLink.Reason != prAutoLinkReasonDisabled {
		t.Fatalf("when auto-link disabled = %+v, want {Active:false Reason:disabled}", whenDisabled.AutoLink)
	}

	// 4. Re-enabling and merging completes the issue and keeps local_gh_only active status.
	dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"github_auto_link_prs_enabled": true}'::jsonb WHERE id = $1`, wsID)
	syncPhase("merged", true, "2026-12-20T10:04:00Z")
	if got := issueStatusForTest(t, issue.ID); got != "done" {
		t.Fatalf("issue status after local merge = %q, want done", got)
	}
	afterMerge := listPRs()
	if afterMerge.AutoLink == nil || !afterMerge.AutoLink.Active || afterMerge.AutoLink.Reason != prAutoLinkReasonLocalGHOnly {
		t.Fatalf("after merge auto_link = %+v, want {Active:true Reason:local_gh_only}", afterMerge.AutoLink)
	}
}

func TestSyncDaemonGitHubPRs_AutoLinkOffRemovalAndAppPriority(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	ctx := context.Background()
	const appInstallationID int64 = 30990015
	issueAutoOff := prAutoCompleteTestIssue(t, "auto-link off issue", appInstallationID)
	issueAutoOn := prAutoCompleteTestIssue(t, "auto-link on issue", appInstallationID)

	// Restore workspace settings at cleanup.
	t.Cleanup(func() {
		dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) - 'github_auto_link_prs_enabled' WHERE id = $1`, testWorkspaceID)
	})

	// 1. With auto-link OFF, syncing an unrelated merged PR must NOT create any
	// link or move an issue to done.
	dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"github_auto_link_prs_enabled": false}'::jsonb WHERE id = $1`, testWorkspaceID)
	unrelatedMerge := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "unrelated-org",
			"repo_name":  "unrelated-repo",
			"number":     404,
			"title":      "Completely unrelated merged PR",
			"state":      "merged",
			"merged":     true,
			"created_at": "2026-12-20T12:00:00Z",
			"updated_at": "2026-12-20T12:10:00Z",
			"merged_at":  "2026-12-20T12:10:00Z",
		}},
	}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, unrelatedMerge).Want(http.StatusOK)
	if got := issueStatusForTest(t, issueAutoOff.ID); got == "done" {
		t.Fatalf("unrelated merged PR closed issueAutoOff while auto-link was off")
	}
	if len(listIssuePRsForTest(t, issueAutoOff.ID).PullRequests) != 0 {
		t.Fatalf("expected 0 PRs linked to issueAutoOff")
	}

	// 2. With auto-link ON, removing the last identifier from an open PR title
	// clears the stale automatic link.
	dbfx.Exec(t, `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"github_auto_link_prs_enabled": true}'::jsonb WHERE id = $1`, testWorkspaceID)
	openWithIdent := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "reconcile-org",
			"repo_name":  "reconcile-repo",
			"number":     77,
			"title":      issueAutoOn.Identifier + ": initial title",
			"state":      "open",
			"created_at": "2026-12-20T13:00:00Z",
			"updated_at": "2026-12-20T13:00:00Z",
		}},
	}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, openWithIdent).Want(http.StatusOK)
	if len(listIssuePRsForTest(t, issueAutoOn.ID).PullRequests) != 1 {
		t.Fatalf("expected PR #77 auto-linked to issueAutoOn")
	}

	openWithoutIdent := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "reconcile-org",
			"repo_name":  "reconcile-repo",
			"number":     77,
			"title":      "Renamed PR with no issue identifier",
			"state":      "open",
			"created_at": "2026-12-20T13:00:00Z",
			"updated_at": "2026-12-20T13:05:00Z",
		}},
	}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, openWithoutIdent).Want(http.StatusOK)
	if got := listIssuePRsForTest(t, issueAutoOn.ID).PullRequests; len(got) != 0 {
		t.Fatalf("expected stale auto-link to be removed when last identifier was deleted, got %+v", got)
	}

	// 3. Atomic App priority:
	// (a) Local sync arrives first (installation_id=0), then App webhook upgrades to installation_id>0.
	wsUUID := parseUUID(testWorkspaceID)
	t0 := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Minute)
	t2 := t0.Add(4 * time.Minute)

	localFirst := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "priority-org",
			"repo_name":  "priority-repo",
			"number":     55,
			"title":      "Local first title",
			"state":      "open",
			"created_at": t0.Format(time.RFC3339),
			"updated_at": t0.Format(time.RFC3339),
		}},
	}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
	testutil.Call(t, testHandler.SyncDaemonGitHubPRs, localFirst).Want(http.StatusOK)

	upgraded, err := testHandler.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
		WorkspaceID:    wsUUID,
		InstallationID: appInstallationID,
		RepoOwner:      "priority-org",
		RepoName:       "priority-repo",
		PrNumber:       55,
		Title:          "App authoritative title",
		State:          "open",
		HtmlUrl:        "https://github.com/priority-org/priority-repo/pull/55",
		PrCreatedAt:    pgtype.Timestamptz{Time: t0, Valid: true},
		PrUpdatedAt:    pgtype.Timestamptz{Time: t1, Valid: true},
		HeadSha:        "appsha1",
	})
	if err != nil {
		t.Fatalf("UpsertGitHubPullRequest upgrade: %v", err)
	}
	if upgraded.InstallationID != appInstallationID || upgraded.Title != "App authoritative title" {
		t.Fatalf("expected App upgrade to take ownership, got %+v", upgraded)
	}

	// (b) Subsequent local sync with an even newer timestamp must NOT overwrite
	// or downgrade the App-owned PR row.
	localAfterApp := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
		"pull_requests": []map[string]any{{
			"repo_owner": "priority-org",
			"repo_name":  "priority-repo",
			"number":     55,
			"title":      "Local attempt after App",
			"state":      "closed",
			"created_at": t0.Format(time.RFC3339),
			"updated_at": t2.Format(time.RFC3339),
		}},
	}, testWorkspaceID, "daemon-a", testUserID), "workspaceId", testWorkspaceID)
	rw := testutil.Call(t, testHandler.SyncDaemonGitHubPRs, localAfterApp).Want(http.StatusOK)
	var rBody struct {
		Synced int `json:"synced"`
	}
	_ = json.NewDecoder(rw.Body).Decode(&rBody)
	if rBody.Synced != 0 {
		t.Fatalf("expected synced=0 for App-owned PR, got %d", rBody.Synced)
	}
	stored, err := testHandler.Queries.GetGitHubPullRequest(ctx, db.GetGitHubPullRequestParams{
		WorkspaceID: wsUUID,
		RepoOwner:   "priority-org",
		RepoName:    "priority-repo",
		PrNumber:    55,
	})
	if err != nil {
		t.Fatalf("GetGitHubPullRequest: %v", err)
	}
	if stored.InstallationID != appInstallationID || stored.Title != "App authoritative title" || stored.State != "open" {
		t.Fatalf("App row was mutated by local sync: %+v", stored)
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

func TestDaemonLocalGitHubPRs_SingleMemberLookupAndGuestHidden(t *testing.T) {
	h, recorder := newRecordingSearchHandler(t)
	const memberLookup = "-- name: GetMemberByUserAndWorkspace :one"
	stamp := time.Now().UnixNano()
	guest := dbfx.User(t, "Local PR Guest", fmt.Sprintf("local-pr-guest-%d@example.test", stamp))
	dbfx.Member(t, testWorkspaceID, guest, "guest")
	outsider := dbfx.User(t, "Local PR Outsider", fmt.Sprintf("local-pr-outsider-%d@example.test", stamp))

	listPath := "/api/daemon/workspaces/" + testWorkspaceID + "/github/local-prs"
	syncPath := "/api/daemon/workspaces/" + testWorkspaceID + "/github/sync-prs"
	list := func(ownerID string) *http.Request {
		return withURLParam(newLocalPRDaemonRequest("GET", listPath, nil, testWorkspaceID, "daemon-lookup", ownerID), "workspaceId", testWorkspaceID)
	}
	sync := func(ownerID string) *http.Request {
		return withURLParam(newLocalPRDaemonRequest("POST", syncPath, map[string]any{"pull_requests": []map[string]any{}}, testWorkspaceID, "daemon-lookup", ownerID), "workspaceId", testWorkspaceID)
	}

	// An owner-bound daemon reads the owner's member row once per call.
	recorder.reset()
	testutil.Call(t, h.ListDaemonLocalGitHubPRs, list(testUserID)).Want(http.StatusOK)
	if got := recorder.count(memberLookup); got != 1 {
		t.Fatalf("local-prs member lookups = %d, want 1", got)
	}
	recorder.reset()
	testutil.Call(t, h.SyncDaemonGitHubPRs, sync(testUserID)).Want(http.StatusOK)
	if got := recorder.count(memberLookup); got != 1 {
		t.Fatalf("sync-prs member lookups = %d, want 1", got)
	}

	// Guest and non-member owners still cannot see the routes.
	for _, ownerID := range []string{guest, outsider} {
		testutil.Call(t, h.ListDaemonLocalGitHubPRs, list(ownerID)).Want(http.StatusNotFound)
		testutil.Call(t, h.SyncDaemonGitHubPRs, sync(ownerID)).Want(http.StatusNotFound)
	}
}

type recordingLocalPRsNotifier struct {
	hints []string
}

func (n *recordingLocalPRsNotifier) NotifyLocalPRsChanged(userID, workspaceID string) {
	n.hints = append(n.hints, userID+"@"+workspaceID)
}

// Daemons back off for hours on an empty local-prs list, so the server must
// hint whenever the list may have gained a PR, and only then: a hint on a
// routine re-sync would make every machine of the user poll again.
func TestLocalPRHints_OnlyWhenListMayGainPR(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	notifier := &recordingLocalPRsNotifier{}
	previous := testHandler.DaemonLocalPRs
	testHandler.DaemonLocalPRs = notifier
	t.Cleanup(func() { testHandler.DaemonLocalPRs = previous })
	expect := func(step string, userIDs ...string) {
		t.Helper()
		var want []string
		for _, userID := range userIDs {
			want = append(want, userID+"@"+testWorkspaceID)
		}
		slices.Sort(want)
		slices.Sort(notifier.hints)
		if !slices.Equal(notifier.hints, want) {
			t.Fatalf("%s: hints = %v, want %v", step, notifier.hints, want)
		}
		notifier.hints = nil
	}

	issue := prAutoCompleteTestIssue(t, "local pr hints", 0)
	second := prAutoCompleteTestIssue(t, "local pr hints, second linker", 0)
	minute := 0
	sync := func(number int, title, state string) {
		t.Helper()
		minute++
		req := withURLParam(newLocalPRDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/github/sync-prs", map[string]any{
			"pull_requests": []map[string]any{{
				"repo_owner": "hint-org",
				"repo_name":  "sample",
				"number":     number,
				"title":      title,
				"state":      state,
				"created_at": "2026-12-20T10:00:00Z",
				"updated_at": fmt.Sprintf("2026-12-20T10:%02d:00Z", minute),
			}},
		}, testWorkspaceID, "daemon-hints", testUserID), "workspaceId", testWorkspaceID)
		testutil.Call(t, testHandler.SyncDaemonGitHubPRs, req).Want(http.StatusOK)
	}
	link := func(issueID string, number int) {
		t.Helper()
		req := withURLParam(newRequest("POST", "/api/issues/"+issueID+"/pull-requests", map[string]any{
			"url": fmt.Sprintf("https://github.com/hint-org/sample/pull/%d", number),
		}), "id", issueID)
		testutil.Call(t, testHandler.LinkIssuePullRequest, req).Want(http.StatusOK)
	}

	title := issue.Identifier + ": hinted"
	sync(1, title, "open")
	expect("first sync links the PR", testUserID)
	sync(1, title+" (edited)", "open")
	sync(1, title, "draft")
	expect("routine re-sync")
	sync(1, title, "closed")
	expect("close")

	// Another member linked the same PR, so a reopen reaches both.
	teammate := dbfx.User(t, "Local PR Teammate", fmt.Sprintf("local-pr-teammate-%d@example.test", time.Now().UnixNano()))
	dbfx.Exec(t, `INSERT INTO issue_pull_request (issue_id, pull_request_id, linked_by_type, linked_by_id)
SELECT $1, id, 'member', $2 FROM github_pull_request WHERE workspace_id = $3 AND repo_owner = 'hint-org' AND pr_number = 1`,
		second.ID, teammate, testWorkspaceID)
	sync(1, title, "open")
	expect("reopen", testUserID, teammate)

	sync(2, "Claims no issue", "open")
	expect("sync without a link")
	link(issue.ID, 2)
	expect("manual link", testUserID)
	link(issue.ID, 2)
	expect("repeated manual link")

	sync(3, "Claims no issue either", "closed")
	link(issue.ID, 3)
	expect("manual link of a closed PR")
}

// The capability promises delivery, so it is withheld from the one connection
// the hub cannot address by user: an owner-bound daemon token.
func TestHandleDaemonWSHeartbeat_AdvertisesLocalPRHints(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	runtimeID := dbfx.Runtime(t, "local-pr-hint-heartbeat", nil)
	for name, tc := range map[string]struct {
		identity daemonws.ClientIdentity
		want     bool
	}{
		"user credential":   {daemonws.ClientIdentity{UserID: testUserID}, true},
		"ownerless token":   {daemonws.ClientIdentity{}, true},
		"owner-bound token": {daemonws.ClientIdentity{DaemonTokenOwnerID: testUserID}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.identity.WorkspaceIDs = []string{testWorkspaceID}
			tc.identity.RuntimeLeases = map[string]*daemonws.RuntimeLease{
				runtimeID: daemonws.NewRuntimeLease(testWorkspaceID, "online", time.Now(), true),
			}
			ack, err := testHandler.HandleDaemonWSHeartbeat(t.Context(), tc.identity, runtimeID, protocol.DaemonHeartbeatRequestPayload{})
			if err != nil {
				t.Fatalf("HandleDaemonWSHeartbeat: %v", err)
			}
			if got := slices.Contains(ack.ServerCapabilities, protocol.DaemonCapabilityLocalPRHintV1); got != tc.want {
				t.Fatalf("capabilities = %v, local PR hints advertised = %v, want %v", ack.ServerCapabilities, got, tc.want)
			}
		})
	}
}
