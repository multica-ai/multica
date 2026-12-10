package handler

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestValidateGithubRepoRefSparsePaths(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{"url":"https://github.com/multica-ai/monorepo","ref":"main","sparse_paths":[" services/api/ ","packages\\shared","services/api"]}`)
	out, err := validateGithubRepoRef(raw)
	if err != nil {
		t.Fatalf("validateGithubRepoRef valid: %v", err)
	}
	var parsed githubRepoRef
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal normalized ref: %v", err)
	}
	want := []string{"services/api", "packages/shared"}
	if !slices.Equal(parsed.SparsePaths, want) {
		t.Fatalf("SparsePaths = %v, want %v", parsed.SparsePaths, want)
	}

	for _, bad := range []string{"/abs", "../up", ".git", "a//b", ""} {
		badJSON, _ := json.Marshal(map[string]any{
			"url":          "https://github.com/multica-ai/monorepo",
			"sparse_paths": []string{bad},
		})
		if _, err := validateGithubRepoRef(badJSON); err == nil {
			t.Fatalf("validateGithubRepoRef accepted invalid sparse path %q", bad)
		}
	}
}

func TestValidateAndNormalizeWorkspaceReposSparsePaths(t *testing.T) {
	t.Parallel()

	out, err := validateAndNormalizeWorkspaceRepos([]map[string]any{
		{
			"url":          "https://github.com/multica-ai/monorepo.git",
			"description":  "mono",
			"sparse_paths": []string{"apps/web/", "packages/ui", "apps/web"},
		},
	})
	if err != nil {
		t.Fatalf("validateAndNormalizeWorkspaceRepos valid: %v", err)
	}
	var repos []workspaceRepoRef
	if err := json.Unmarshal(out, &repos); err != nil {
		t.Fatalf("unmarshal normalized repos: %v", err)
	}
	if len(repos) != 1 || !slices.Equal(repos[0].SparsePaths, []string{"apps/web", "packages/ui"}) {
		t.Fatalf("unexpected repos: %+v", repos)
	}

	_, err = validateAndNormalizeWorkspaceRepos([]map[string]any{
		{
			"url":          "https://github.com/multica-ai/monorepo.git",
			"sparse_paths": []string{"../escape"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid sparse checkout path") {
		t.Fatalf("expected invalid sparse path error, got %v", err)
	}
}

func TestProjectResourcesForClaimAndNormalizeWorkspaceReposPreserveSparsePaths(t *testing.T) {
	t.Parallel()

	rows := []db.ProjectResource{
		{
			ID:           pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
			ResourceType: "github_repo",
			ResourceRef:  []byte(`{"url":"https://github.com/multica-ai/monorepo","ref":"release/v1","sparse_paths":["services/api/","packages/shared"]}`),
		},
	}
	_, repos := projectResourcesForClaim(rows)
	if len(repos) != 1 {
		t.Fatalf("len(repos) = %d, want 1", len(repos))
	}
	if repos[0].Ref != "release/v1" || !slices.Equal(repos[0].SparsePaths, []string{"services/api", "packages/shared"}) {
		t.Fatalf("unexpected lifted repo: %+v", repos[0])
	}

	wsRepos := normalizeWorkspaceRepos([]RepoData{
		{URL: " https://github.com/multica-ai/monorepo ", Description: "mono", SparsePaths: []string{"apps/web"}},
	})
	if len(wsRepos) != 1 || !slices.Equal(wsRepos[0].SparsePaths, []string{"apps/web"}) {
		t.Fatalf("normalizeWorkspaceRepos dropped sparse_paths: %+v", wsRepos)
	}
}
