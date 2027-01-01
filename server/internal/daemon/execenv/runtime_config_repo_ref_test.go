package execenv

import "testing"

// TestRepositoriesSection: the daemon checks a pinned repository out at its
// ref, so the brief names the ref and the pull request base. `gh pr create`
// targets the default branch without --base (MUL-7504).
func TestRepositoriesSection(t *testing.T) {
	t.Parallel()
	const (
		base   = "gh pr create --base"
		kept   = "KEPT an existing checkout"
		sparse = "git sparse-checkout add <dir>"
		// Meaningless without a starting point in the list.
		retarget = "Do not retarget it to a starting point listed above"
	)
	for _, tc := range []struct {
		name string
		repo RepoContextForEnv
		want []string
		deny []string
	}{
		{"default branch", RepoContextForEnv{URL: "https://example.com/r", Description: "the platform"},
			// A kept checkout may still hold work from a ref that was cleared
			// since, so its warning does not depend on a pin.
			[]string{"- https://example.com/r — the platform\n", kept},
			[]string{"starts from", base, retarget, "sparse"}},
		{"pinned", RepoContextForEnv{URL: "https://example.com/r", Ref: "release/v2"},
			// A pin may be a tag, which has no branch to merge back into, and
			// the branch of a kept checkout is a pull request head, never its base.
			[]string{"- https://example.com/r (starts from `release/v2`)\n", base, kept, retarget, "a tag or a commit rather than a branch", "never its base"},
			[]string{"sparse"}},
		{"sparse", RepoContextForEnv{URL: "https://example.com/r", SparsePaths: []string{"services/a", "packages/b"}},
			[]string{"- https://example.com/r (sparse paths: `services/a`, `packages/b`)\n", sparse, "git sparse-checkout disable", "`--no-sparse` applies only when"},
			[]string{base}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			brief := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1", Repos: []RepoContextForEnv{tc.repo}})
			assertBrief(t, briefSection(t, brief, "## Repositories"), tc.want, tc.deny)
		})
	}
	assertBrief(t, buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1"}), nil, []string{"## Repositories", kept})
}

// TestProjectContextRepoResource renders the same settings on the project's
// repository resource.
func TestProjectContextRepoResource(t *testing.T) {
	t.Parallel()
	brief := buildMetaSkillContent("claude", TaskContextForEnv{
		IssueID: "issue-1", ProjectID: "project-1",
		ProjectResources: []ProjectResourceForEnv{{
			ResourceType: "github_repo",
			ResourceRef:  []byte(`{"url":"https://example.com/r","ref":"release/v2","sparse_paths":["services/a"]}`),
		}},
	})
	assertBrief(t, briefSection(t, brief, "## Project Context"), []string{
		"**GitHub repo**: https://example.com/r", "`release/v2`", "sparse paths: `services/a`", "only to override it",
	}, nil)
}
