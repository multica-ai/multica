package execenv

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestQuickCreateBriefIsolatesExecutionContext pins MUL-11485: quick-create
// briefs must exclude execution-time persona/squad instructions, skills,
// workspace/project instructions, repositories, and background-task CI rules,
// while keeping the minimal `multica issue create` command inside always-on
// rules so split-rule runtimes like Antigravity avoid an extra reference read.
func TestQuickCreateBriefIsolatesExecutionContext(t *testing.T) {
	t.Parallel()

	ctx := TaskContextForEnv{
		QuickCreatePrompt:                "review https://github.com/org/repo/pull/42",
		AgentID:                          "agent-1",
		AgentName:                        "Principal",
		AgentInstructions:                "## Squad Operating Protocol\nCoordinate, do not do the work yourself.",
		RequestingUserName:               "Jiayuan",
		RequestingUserProfileDescription: "CEO — skip code details.",
		WorkspaceContext:                 "Always write unit tests before answering.",
		ProjectID:                        "proj-1",
		ProjectTitle:                     "Core",
		ProjectDescription:               "Run go test before proposing changes.",
		ProjectResources: []ProjectResourceForEnv{
			{ID: "res-1", ResourceType: "github_repo", ResourceRef: []byte(`{"url":"https://github.com/org/repo"}`)},
		},
		Repos: []RepoContextForEnv{{URL: "https://github.com/org/repo", Description: "repo"}},
		AgentSkills: []SkillContextForEnv{
			{Name: "pr-review", Description: "Review PRs", Content: "---\nname: pr-review\n---\nReview body"},
			{Name: "multica-platform", BuiltinName: "multica-platform", Description: "Platform", Content: "---\nname: multica-platform\n---\nPlatform body"},
		},
	}

	for _, provider := range []string{"claude", "codex", "antigravity", "traecli"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			brief, segments := buildMetaSkillSegments(provider, ctx)

			for _, banned := range []string{
				"## Background Task Safety",
				"## Agent Identity",
				"Squad Operating Protocol",
				"## Requesting User",
				"## Workspace Context",
				"## Repositories",
				"## Project Context",
				"multica repo checkout",
				"## Skills",
				"pr-review",
				"multica-platform",
			} {
				if strings.Contains(brief, banned) {
					t.Errorf("%s quick-create brief leaked execution-time content %q\n---\n%s", provider, banned, brief)
				}
			}

			for _, want := range []string{
				"# Multica Agent Runtime",
				"## Available Commands",
				"multica issue create --title",
				"## Shell Safety",
				"## Issue Body Formatting",
				"### Workflow",
				"This task was triggered by quick-create.",
				"## Important: Always Use the `multica` CLI",
				"## Output",
			} {
				if !strings.Contains(brief, want) {
					t.Errorf("%s quick-create brief missing required rule %q\n---\n%s", provider, want, brief)
				}
			}

			// Every quick-create segment must stay in briefSegmentRules so
			// Antigravity emits only always_on rule files (no model_decision
			// reference lookup turn).
			for _, seg := range segments {
				if seg.kind != briefSegmentRules {
					t.Errorf("%s quick-create emitted non-rules segment kind=%d", provider, seg.kind)
				}
			}
		})
	}
}

// TestPrepareQuickCreateSkipsSkillsAndProjectResourcesOnDisk verifies that
// Prepare writes neither provider skills nor .multica/project/resources.json
// for quick-create tasks across native-discovery providers (Claude, Codex,
// Antigravity, Trae).
func TestPrepareQuickCreateSkipsSkillsAndProjectResourcesOnDisk(t *testing.T) {
	t.Parallel()

	for _, provider := range []string{"claude", "codex", "antigravity", "traecli"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			env, err := Prepare(PrepareParams{
				WorkspacesRoot: root,
				WorkspaceID:    "ws-qc",
				TaskID:         "task-qc-1",
				Provider:       provider,
				Task: TaskContextForEnv{
					QuickCreatePrompt: "check login button",
					AgentID:           "agent-1",
					AgentName:         "Eve",
					ProjectID:         "proj-1",
					ProjectTitle:      "Core",
					ProjectResources: []ProjectResourceForEnv{
						{ID: "res-1", ResourceType: "github_repo", ResourceRef: []byte(`{"url":"https://github.com/org/repo"}`)},
					},
					AgentSkills: []SkillContextForEnv{
						{Name: "pr-review", Description: "Review PRs", Content: "---\nname: pr-review\n---\nReview body"},
					},
				},
			}, slog.Default())
			if err != nil {
				t.Fatalf("Prepare(%s): %v", provider, err)
			}

			if len(env.PreparedSkillNames) != 0 {
				t.Errorf("%s quick-create prepared skill names = %v, want empty", provider, env.PreparedSkillNames)
			}
			if _, err := os.Stat(filepath.Join(env.WorkDir, ".multica", "project", "resources.json")); !os.IsNotExist(err) {
				t.Errorf("%s quick-create unexpectedly wrote .multica/project/resources.json", provider)
			}
			if _, err := os.Stat(skillsDirPath(env.WorkDir, provider)); !os.IsNotExist(err) {
				t.Errorf("%s quick-create unexpectedly created skills dir %s", provider, skillsDirPath(env.WorkDir, provider))
			}
			if env.CodexHome != "" {
				if entries, err := os.ReadDir(filepath.Join(env.CodexHome, "skills")); err == nil && len(entries) > 0 {
					t.Errorf("codex quick-create unexpectedly materialized skills in CODEX_HOME: %d entries", len(entries))
				}
			}
		})
	}
}
