package main

import "testing"

func TestClassifyGHInvocation(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantRepo   string
		wantOp     string
		wantPRMut  bool
	}{
		{
			name:      "pr create with explicit -R",
			args:      []string{"pr", "create", "-R", "multica-ai/multica", "--title", "Fix"},
			wantRepo:  "https://github.com/multica-ai/multica",
			wantOp:    "repo",
			wantPRMut: true,
		},
		{
			name:      "pr view by URL",
			args:      []string{"pr", "view", "https://github.com/n8n-io/n8n/pull/99"},
			wantRepo:  "https://github.com/n8n-io/n8n",
			wantOp:    "repo",
			wantPRMut: false,
		},
		{
			name:      "pr merge marks mutating",
			args:      []string{"pr", "merge", "12", "--repo=Acme/App", "--squash"},
			wantRepo:  "https://github.com/acme/app",
			wantOp:    "repo",
			wantPRMut: true,
		},
		{
			name:     "repo create is host_only",
			args:     []string{"repo", "create", "my-org/new-repo", "--private"},
			wantRepo: "",
			wantOp:   "host_only",
		},
		{
			name:     "secret set is host_only",
			args:     []string{"secret", "set", "API_KEY", "-R", "multica-ai/multica"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "host_only",
		},
		{
			name:     "api branch protection is host_only",
			args:     []string{"api", "-X", "PUT", "repos/multica-ai/multica/branches/main/protection"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "host_only",
		},
		{
			name:     "api pulls is standard repo op",
			args:     []string{"api", "repos/multica-ai/multica/pulls"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "repo",
		},
		{
			name:     "api /user/repos is host_only",
			args:     []string{"api", "-X", "POST", "/user/repos"},
			wantRepo: "",
			wantOp:   "host_only",
		},
		{
			name:     "api PATCH repo settings is host_only",
			args:     []string{"api", "--method=PATCH", "repos/multica-ai/multica"},
			wantRepo: "https://github.com/multica-ai/multica",
			wantOp:   "host_only",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyGHInvocation(tc.args, "")
			if got.RepoURL != tc.wantRepo {
				t.Errorf("RepoURL = %q, want %q", got.RepoURL, tc.wantRepo)
			}
			if got.OperationKind != tc.wantOp {
				t.Errorf("OperationKind = %q, want %q", got.OperationKind, tc.wantOp)
			}
			if got.PRMutating != tc.wantPRMut {
				t.Errorf("PRMutating = %v, want %v", got.PRMutating, tc.wantPRMut)
			}
		})
	}
}

func TestExtractPRTarget(t *testing.T) {
	owner, repo, num := extractPRTarget("Creating pull request...\nhttps://github.com/n8n-io/n8n/pull/456\n", []string{"pr", "create"}, "")
	if owner != "n8n-io" || repo != "n8n" || num != 456 {
		t.Fatalf("got (%q, %q, %d), want (n8n-io, n8n, 456)", owner, repo, num)
	}

	owner, repo, num = extractPRTarget("", []string{"pr", "merge", "#78", "--squash"}, "https://github.com/acme/demo")
	if owner != "acme" || repo != "demo" || num != 78 {
		t.Fatalf("got (%q, %q, %d), want (acme, demo, 78)", owner, repo, num)
	}
}
