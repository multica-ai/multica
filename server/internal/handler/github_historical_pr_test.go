package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestParseGitHubHistoricalPRURL(t *testing.T) {
	tests := []struct {
		name        string
		url         string
		ok          bool
		owner, repo string
		number      int32
	}{
		{name: "canonical", url: "https://github.com/Acme/Project/pull/42", ok: true, owner: "Acme", repo: "Project", number: 42},
		{name: "pulls with query", url: "github.com/acme/project/pulls/7?tab=files#diff", ok: true, owner: "acme", repo: "project", number: 7},
		{name: "other host", url: "https://gitlab.com/acme/project/-/merge_requests/7", ok: false},
		{name: "wrong path", url: "https://github.com/acme/project/issues/7", ok: false},
		{name: "zero", url: "https://github.com/acme/project/pull/0", ok: false},
		{name: "extra path", url: "https://github.com/acme/project/pull/7/files", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseGitHubHistoricalPRURL(tt.url)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if !tt.ok {
				return
			}
			if got.Owner != tt.owner || got.Repo != tt.repo || got.Number != tt.number {
				t.Fatalf("address = %+v, want owner=%q repo=%q number=%d", got, tt.owner, tt.repo, tt.number)
			}
		})
	}
}

func TestGitHubHistoricalPRPayload(t *testing.T) {
	merged := "2026-12-10T00:00:00Z"
	body := githubHistoricalPRResponse{
		Number: 9, HTMLURL: "https://github.com/acme/project/pull/9", Title: "MUL-9 fix",
		State: "closed", MergedAt: &merged, CreatedAt: "2026-12-01T00:00:00Z", UpdatedAt: "2026-12-10T00:00:00Z",
	}
	body.Head.Ref = "feature"
	body.Head.SHA = "abc"
	p := githubHistoricalPRPayload(githubHistoricalPRAddress{Owner: "acme", Repo: "project", Number: 9}, body, 123)
	if !p.PullRequest.Merged || p.PullRequest.Number != 9 || p.Repository.Owner.Login != "acme" || p.Installation.ID != 123 {
		t.Fatalf("payload = %+v", p)
	}
}

func TestLinkHistoricalMergedPRDoesNotAutoLinkReferencedIssue(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	ctx := context.Background()
	const installationID int64 = 88112233
	oldBase := githubAPIBase
	t.Setenv("GITHUB_APP_ID", "424242")
	pemBytes, _ := generateTestRSAKeyPEM(t)
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	referencedIdentifier := "MUL-0"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/access_tokens"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"historical-token"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widget/pulls/77":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"number":77,"html_url":"https://github.com/acme/widget/pull/77","title":"Fix %s","body":"","state":"closed","draft":false,"merged_at":"2026-12-10T00:00:00Z","closed_at":"2026-12-10T00:00:00Z","created_at":"2026-12-09T00:00:00Z","updated_at":"2026-12-10T00:00:00Z","head":{"ref":"fix/mul-2","sha":"head-77"},"user":{"login":"octocat"}}`, referencedIdentifier)
		case r.Method == http.MethodDelete && r.URL.Path == "/installation/token":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	githubAPIBase = api.URL
	t.Cleanup(func() { githubAPIBase = oldBase })

	a := prAutoCompleteTestIssue(t, "historical A", installationID)
	b := prAutoCompleteTestIssue(t, "historical B", 0)
	referencedIdentifier = b.Identifier
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM issue_pull_request WHERE issue_id IN ($1, $2)`, a.ID, b.ID)
		testPool.Exec(ctx, `DELETE FROM github_pull_request WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(ctx, `DELETE FROM github_installation WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(ctx, `DELETE FROM issue WHERE id IN ($1, $2)`, a.ID, b.ID)
	})

	// The remote PR mentions B. Hydrating it must not create that link or move
	// B, because the member is only asking to link the PR to A.
	if rec := testutil.Call(t, testHandler.LinkIssuePullRequest,
		withURLParam(newRequest("POST", "/api/issues/"+a.ID+"/pull-requests", map[string]any{
			"url": "https://github.com/acme/widget/pull/77",
		}), "id", a.ID)); rec.Code != http.StatusOK {
		t.Fatalf("historical link: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	linkedA, err := testHandler.Queries.ListPullRequestsByIssue(ctx, parseUUID(a.ID))
	if err != nil {
		t.Fatal(err)
	}
	linkedB, err := testHandler.Queries.ListPullRequestsByIssue(ctx, parseUUID(b.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(linkedA) != 1 || len(linkedB) != 0 {
		t.Fatalf("links after historical manual link: A=%d B=%d", len(linkedA), len(linkedB))
	}
	updatedB, err := testHandler.Queries.GetIssue(ctx, parseUUID(b.ID))
	if err != nil {
		t.Fatal(err)
	}
	if updatedB.Status != "in_progress" {
		t.Fatalf("referenced issue B status = %q, want in_progress", updatedB.Status)
	}
}
