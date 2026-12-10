package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// seedMergedPR inserts one mirrored GitHub PR and drops it after the test. The
// endpoint under test only reads these rows, so a plain insert is enough; nothing
// here needs the webhook pipeline that writes them in production.
func seedMergedPR(t *testing.T, branch, state string, mergedAt time.Time) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO github_pull_request (workspace_id, installation_id, repo_owner, repo_name, pr_number, title, state, html_url, branch, merged_at, pr_created_at, pr_updated_at, head_sha)
		VALUES ($1, 1, 'multica-ai', 'multica', $2, 'merged work', $3, 'https://example.test/pr', $4, $5, now(), now(), '')
		RETURNING id
	`, testWorkspaceID, 900000+int(time.Now().UnixNano()%100000), state, branch, mergedAt).Scan(&id); err != nil {
		t.Fatalf("seed PR: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM issue_pull_request WHERE pull_request_id = $1`, id)
		testPool.Exec(context.Background(), `DELETE FROM github_pull_request WHERE id = $1`, id)
	})
	return id
}

type mergedBranchResponse struct {
	Branch   string `json:"branch"`
	Provider string `json:"provider"`
	RepoName string `json:"repo_name"`
	Number   int    `json:"number"`
	HtmlURL  string `json:"html_url"`
}

func lookupMergedBranches(t *testing.T, branches ...string) (int, []mergedBranchResponse) {
	t.Helper()
	params := url.Values{}
	for _, branch := range branches {
		params.Add("branch", branch)
	}
	var out struct {
		Branches []mergedBranchResponse `json:"branches"`
	}
	res := testutil.Call(t, testHandler.ListMergedPullRequestBranches,
		newRequest(http.MethodGet, "/api/pull-requests/merged?"+params.Encode(), nil))
	if res.Code != http.StatusOK {
		return res.Code, nil
	}
	res.JSON(&out)
	return res.Code, out.Branches
}

func TestListMergedPullRequestBranchesAnswersByBranchName(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	// Two merged PRs on asked-for branches, one open PR on the same branch, and
	// one merged PR nobody asked about. Only the merged, asked-for branches may
	// answer: an open PR says nothing about whether the work landed.
	older := time.Now().Add(-2 * time.Hour)
	newer := time.Now().Add(-1 * time.Hour)
	seedMergedPR(t, "agent/eng-71/first", "merged", older)
	seedMergedPR(t, "agent/eng-72/second", "merged", newer)
	seedMergedPR(t, "agent/eng-71/first", "open", time.Now())
	seedMergedPR(t, "agent/eng-73/unasked", "merged", time.Now())

	status, branches := lookupMergedBranches(t, "agent/eng-71/first", "agent/eng-72/second", "agent/eng-74/absent")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if len(branches) != 2 {
		t.Fatalf("branches = %+v, want the two merged asked-for branches", branches)
	}
	// Newest merge first, so a caller keeping one row per branch keeps the
	// merge that actually landed.
	if branches[0].Branch != "agent/eng-72/second" || branches[1].Branch != "agent/eng-71/first" {
		t.Fatalf("order = %q, %q; want newest merge first", branches[0].Branch, branches[1].Branch)
	}
	for _, branch := range branches {
		if branch.HtmlURL == "" || branch.Number == 0 || branch.Provider != "github" {
			t.Fatalf("row = %+v, want provider, number and url filled in", branch)
		}
	}
}

func TestListMergedPullRequestBranchesWithoutBranchesIsEmpty(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	status, branches := lookupMergedBranches(t)
	if status != http.StatusOK || len(branches) != 0 {
		t.Fatalf("status = %d, branches = %+v; want 200 and nothing", status, branches)
	}
}

func TestListMergedPullRequestBranchesRejectsOversizedLookup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	branches := make([]string, mergedBranchLookupMax+1)
	for i := range branches {
		branches[i] = fmt.Sprintf("agent/eng-%d/work", i)
	}
	if status, _ := lookupMergedBranches(t, branches...); status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", status)
	}
}

// A merged PR attached to an issue in a private project is that project's
// business: a workspace member outside it must not learn the branch name, while
// a project member still gets the label.
func TestListMergedPullRequestBranchesHidesPrivateProjectLinks(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	prID := seedMergedPR(t, "agent/eng-75/secret", "merged", time.Now())
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO issue_pull_request (issue_id, pull_request_id) VALUES ($1, $2)`, f.secretIssue, prID); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	as := func(userID string) []mergedBranchResponse {
		params := url.Values{"branch": {"agent/eng-75/secret"}}
		var out struct {
			Branches []mergedBranchResponse `json:"branches"`
		}
		req := asUser(newRequest(http.MethodGet, "/api/pull-requests/merged?"+params.Encode(), nil), userID)
		testutil.Call(t, testHandler.ListMergedPullRequestBranches, req).Want(http.StatusOK).JSON(&out)
		return out.Branches
	}

	if got := as(f.insider); len(got) != 1 {
		t.Fatalf("project member saw %d rows, want the merged branch", len(got))
	}
	if got := as(f.outsider); len(got) != 0 {
		t.Fatalf("member outside the private project saw %d rows, want none", len(got))
	}
}
