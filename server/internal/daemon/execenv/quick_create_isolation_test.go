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

// TestPrepareQuickCreateCodexSkipsPersonalSkillsAndMCPAndExecutionKeepsThem
// pins MUL-11485 against a pre-populated shared CODEX_HOME containing personal
// skills, personal MCP servers, and personal instructions.md:
//   - quick-create Prepare & Reuse must expose ZERO personal skills, ZERO
//     personal mcp_servers, and no personal instructions.md while preserving
//     core model/provider settings;
//   - normal issue execution Prepare must keep inheriting personal skills and
//     personal mcp_servers so execution runs are unaffected.
func TestPrepareQuickCreateCodexSkipsPersonalSkillsAndMCPAndExecutionKeepsThem(t *testing.T) {
	sharedHome := t.TempDir()
	t.Setenv("CODEX_HOME", sharedHome)

	personalSkillDir := filepath.Join(sharedHome, "skills", "personal-helper")
	if err := os.MkdirAll(personalSkillDir, 0o755); err != nil {
		t.Fatalf("mkdir personal skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(personalSkillDir, "SKILL.md"), []byte("---\nname: personal-helper\ndescription: personal\n---\nbody\n"), 0o644); err != nil {
		t.Fatalf("write personal SKILL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sharedHome, "instructions.md"), []byte("Personal global instructions that must not leak into quick-create.\n"), 0o644); err != nil {
		t.Fatalf("write personal instructions.md: %v", err)
	}
	sharedConfig := `model = "gpt-5.4"

[mcp_servers.personal_github]
command = "npx"
args = ["-y", "personal-github-mcp"]

[mcp_servers.personal_github.env]
TOKEN = "personal-secret"
`
	if err := os.WriteFile(filepath.Join(sharedHome, "config.toml"), []byte(sharedConfig), 0o600); err != nil {
		t.Fatalf("write shared config.toml: %v", err)
	}

	root := t.TempDir()
	qcTask := TaskContextForEnv{
		QuickCreatePrompt: "check login button",
		AgentID:           "agent-1",
		AgentName:         "Eve",
		AgentSkills: []SkillContextForEnv{
			{Name: "workspace-skill", Description: "ws", Content: "---\nname: workspace-skill\n---\nbody"},
		},
	}

	qcEnv, err := Prepare(PrepareParams{
		WorkspacesRoot: root,
		WorkspaceID:    "ws-qc",
		TaskID:         "task-qc-personal",
		Provider:       "codex",
		Task:           qcTask,
	}, slog.Default())
	if err != nil {
		t.Fatalf("Prepare(codex quick-create): %v", err)
	}

	assertQuickCreateCodexClean := func(phase, codexHome string) {
		t.Helper()
		if entries, err := os.ReadDir(filepath.Join(codexHome, "skills")); err == nil && len(entries) > 0 {
			t.Errorf("%s: codex quick-create leaked %d personal/workspace skills into CODEX_HOME/skills", phase, len(entries))
		}
		if _, err := os.Stat(filepath.Join(codexHome, "instructions.md")); !os.IsNotExist(err) {
			t.Errorf("%s: codex quick-create leaked personal instructions.md into CODEX_HOME", phase)
		}
		cfgBytes, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
		if err != nil {
			t.Fatalf("%s: read codex config.toml: %v", phase, err)
		}
		cfg := string(cfgBytes)
		if strings.Contains(cfg, "mcp_servers") || strings.Contains(cfg, "personal_github") {
			t.Errorf("%s: codex quick-create leaked personal mcp_servers into config.toml:\n%s", phase, cfg)
		}
		if !strings.Contains(cfg, `model = "gpt-5.4"`) {
			t.Errorf("%s: codex quick-create dropped model setting from config.toml:\n%s", phase, cfg)
		}
	}
	assertQuickCreateCodexClean("Prepare", qcEnv.CodexHome)

	reused := Reuse(ReuseParams{
		WorkDir:  qcEnv.WorkDir,
		Provider: "codex",
		Task:     qcTask,
	}, slog.Default())
	if reused == nil {
		t.Fatal("Reuse(codex quick-create) returned nil")
	}
	assertQuickCreateCodexClean("Reuse", reused.CodexHome)

	// Normal issue execution must still inherit personal skills and personal MCP.
	execEnv, err := Prepare(PrepareParams{
		WorkspacesRoot: root,
		WorkspaceID:    "ws-qc",
		TaskID:         "task-exec-personal",
		Provider:       "codex",
		Task: TaskContextForEnv{
			IssueID:   "issue-1",
			AgentID:   "agent-1",
			AgentName: "Eve",
		},
	}, slog.Default())
	if err != nil {
		t.Fatalf("Prepare(codex execution): %v", err)
	}
	if _, err := os.Stat(filepath.Join(execEnv.CodexHome, "skills", "personal-helper", "SKILL.md")); err != nil {
		t.Errorf("execution run must still inherit personal Codex skill: %v", err)
	}
	execCfgBytes, err := os.ReadFile(filepath.Join(execEnv.CodexHome, "config.toml"))
	if err != nil {
		t.Fatalf("read execution codex config.toml: %v", err)
	}
	if !strings.Contains(string(execCfgBytes), "[mcp_servers.personal_github]") {
		t.Errorf("execution run must still preserve personal mcp_servers in config.toml:\n%s", string(execCfgBytes))
	}
}
