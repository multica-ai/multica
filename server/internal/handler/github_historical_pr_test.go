package handler

import "testing"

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
