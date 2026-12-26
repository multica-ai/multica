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
			workDir := t.TempDir()
			brief, segments := buildMetaSkillSegments(workDir, provider, ctx)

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
				"Decode the skill root",
				workDir,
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

// TestPrepareQuickCreateCodexSkipsPersonalInstructionConfigsAndExecutionKeepsThem
// pins MUL-11485 for every way Codex carries personal instructions in
// ~/.codex/config.toml: new `model_instructions_file`, legacy
// `experimental_instructions_file`, and inline `developer_instructions` /
// `base_instructions` (root and `[profiles.*]`). Both first Prepare and Reuse
// must skip copying the referenced instruction file and strip the inline/file
// directives, while normal issue execution still copies and inherits them.
func TestPrepareQuickCreateCodexSkipsPersonalInstructionConfigsAndExecutionKeepsThem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refKey  string
		refFile string
		refBody string
	}{
		{
			name:    "model_instructions_file",
			refKey:  "model_instructions_file",
			refFile: "my-model-instructions.md",
			refBody: "PERSONAL_MODEL_INSTRUCTIONS_SENTINEL\n",
		},
		{
			name:    "experimental_instructions_file",
			refKey:  "experimental_instructions_file",
			refFile: "legacy-experimental-instructions.md",
			refBody: "PERSONAL_LEGACY_INSTRUCTIONS_SENTINEL\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sharedHome := t.TempDir()
			t.Setenv("CODEX_HOME", sharedHome)

			if err := os.WriteFile(filepath.Join(sharedHome, tc.refFile), []byte(tc.refBody), 0o644); err != nil {
				t.Fatalf("write shared %s: %v", tc.refFile, err)
			}
			sharedConfig := `model = "gpt-5.4"
` + tc.refKey + ` = "` + tc.refFile + `"
developer_instructions = """
PERSONAL_INLINE_DEVELOPER_INSTRUCTIONS
"""
base_instructions = "PERSONAL_INLINE_BASE_INSTRUCTIONS"

[profiles.default]
model = "o3"
developer_instructions = "PERSONAL_PROFILE_INSTRUCTIONS"
`
			if err := os.WriteFile(filepath.Join(sharedHome, "config.toml"), []byte(sharedConfig), 0o600); err != nil {
				t.Fatalf("write shared config.toml: %v", err)
			}

			root := t.TempDir()
			qcTask := TaskContextForEnv{
				QuickCreatePrompt: "check login button",
				AgentID:           "agent-1",
				AgentName:         "Eve",
			}

			qcEnv, err := Prepare(PrepareParams{
				WorkspacesRoot: root,
				WorkspaceID:    "ws-qc",
				TaskID:         "task-qc-instr",
				Provider:       "codex",
				Task:           qcTask,
			}, slog.Default())
			if err != nil {
				t.Fatalf("Prepare(codex quick-create): %v", err)
			}

			assertClean := func(phase, codexHome string) {
				t.Helper()
				if _, err := os.Stat(filepath.Join(codexHome, tc.refFile)); !os.IsNotExist(err) {
					t.Errorf("%s: quick-create copied personal instruction file %s into CODEX_HOME", phase, tc.refFile)
				}
				cfgBytes, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
				if err != nil {
					t.Fatalf("%s: read config.toml: %v", phase, err)
				}
				cfg := string(cfgBytes)
				for _, banned := range []string{
					tc.refKey,
					tc.refFile,
					"developer_instructions",
					"base_instructions",
					"PERSONAL_INLINE_DEVELOPER_INSTRUCTIONS",
					"PERSONAL_INLINE_BASE_INSTRUCTIONS",
					"PERSONAL_PROFILE_INSTRUCTIONS",
				} {
					if strings.Contains(cfg, banned) {
						t.Errorf("%s: quick-create config.toml leaked %q:\n%s", phase, banned, cfg)
					}
				}
				if !strings.Contains(cfg, `model = "gpt-5.4"`) {
					t.Errorf("%s: quick-create dropped model setting:\n%s", phase, cfg)
				}
			}
			assertClean("Prepare", qcEnv.CodexHome)

			// Even if a stale copied instruction file sat inside codex-home
			// before Reuse, Reuse must remove it and refuse to re-copy it.
			if err := os.WriteFile(filepath.Join(qcEnv.CodexHome, tc.refFile), []byte("STALE"), 0o644); err != nil {
				t.Fatalf("seed stale instruction file: %v", err)
			}
			reused := Reuse(ReuseParams{
				WorkDir:  qcEnv.WorkDir,
				Provider: "codex",
				Task:     qcTask,
			}, slog.Default())
			if reused == nil {
				t.Fatal("Reuse(codex quick-create) returned nil")
			}
			assertClean("Reuse", reused.CodexHome)

			// Normal issue execution must still copy the referenced instruction
			// file and inherit inline/profile personal instructions.
			execEnv, err := Prepare(PrepareParams{
				WorkspacesRoot: root,
				WorkspaceID:    "ws-qc",
				TaskID:         "task-exec-instr",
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
			copied, err := os.ReadFile(filepath.Join(execEnv.CodexHome, tc.refFile))
			if err != nil {
				t.Fatalf("execution run must still copy %s into CODEX_HOME: %v", tc.refFile, err)
			}
			if string(copied) != tc.refBody {
				t.Errorf("execution copied %s = %q, want %q", tc.refFile, string(copied), tc.refBody)
			}
			execCfgBytes, err := os.ReadFile(filepath.Join(execEnv.CodexHome, "config.toml"))
			if err != nil {
				t.Fatalf("read execution config.toml: %v", err)
			}
			execCfg := string(execCfgBytes)
			for _, want := range []string{tc.refKey, "PERSONAL_INLINE_DEVELOPER_INSTRUCTIONS", "PERSONAL_INLINE_BASE_INSTRUCTIONS", "PERSONAL_PROFILE_INSTRUCTIONS"} {
				if !strings.Contains(execCfg, want) {
					t.Errorf("execution config.toml missing %q:\n%s", want, execCfg)
				}
			}
		})
	}
}

// TestPrepareQuickCreateCodexSkipsInlineTableProfileInstructionsAndExecutionKeepsThem
// pins MUL-11485 when a selected Codex profile is written as a single-line
// inline table (`profiles = { work = { ... } }` or `[profiles]\nwork = { ... }`
// or `profiles.work = { ... }`): both quick-create Prepare and Reuse must strip
// personal instructions equivalently to sectioned `[profiles.work]`, while
// normal issue execution keeps inheriting them.
func TestPrepareQuickCreateCodexSkipsInlineTableProfileInstructionsAndExecutionKeepsThem(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
	}{
		{
			name: "root profiles inline table",
			config: `profile = "work"
profiles = { work = { model = "o3", model_instructions_file = "inline-profile.md", developer_instructions = "INLINE_PROFILE_SECRET" } }
`,
		},
		{
			name: "section [profiles] inline entry",
			config: `profile = "work"

[profiles]
work = { model = "o3", experimental_instructions_file = "inline-profile.md", developer_instructions = "INLINE_PROFILE_SECRET" }
`,
		},
		{
			name: "dotted profiles.work inline table",
			config: `profile = "work"
profiles.work = { model = "o3", model_instructions_file = "inline-profile.md", developer_instructions = "INLINE_PROFILE_SECRET" }
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sharedHome := t.TempDir()
			t.Setenv("CODEX_HOME", sharedHome)

			if err := os.WriteFile(filepath.Join(sharedHome, "inline-profile.md"), []byte("INLINE_PROFILE_FILE_SECRET\n"), 0o644); err != nil {
				t.Fatalf("write inline-profile.md: %v", err)
			}
			if err := os.WriteFile(filepath.Join(sharedHome, "config.toml"), []byte(tc.config), 0o600); err != nil {
				t.Fatalf("write config.toml: %v", err)
			}

			root := t.TempDir()
			qcTask := TaskContextForEnv{
				QuickCreatePrompt: "check login button",
				AgentID:           "agent-1",
				AgentName:         "Eve",
			}

			qcEnv, err := Prepare(PrepareParams{
				WorkspacesRoot: root,
				WorkspaceID:    "ws-qc",
				TaskID:         "task-qc-inline-prof",
				Provider:       "codex",
				Task:           qcTask,
			}, slog.Default())
			if err != nil {
				t.Fatalf("Prepare(codex quick-create): %v", err)
			}

			assertClean := func(phase, codexHome string) {
				t.Helper()
				if _, err := os.Stat(filepath.Join(codexHome, "inline-profile.md")); !os.IsNotExist(err) {
					t.Errorf("%s: quick-create kept inline-profile.md in CODEX_HOME", phase)
				}
				cfgBytes, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
				if err != nil {
					t.Fatalf("%s: read config.toml: %v", phase, err)
				}
				cfg := string(cfgBytes)
				for _, banned := range []string{"model_instructions_file", "experimental_instructions_file", "developer_instructions", "INLINE_PROFILE_SECRET", "inline-profile.md"} {
					if strings.Contains(cfg, banned) {
						t.Errorf("%s: quick-create inline-table config leaked %q:\n%s", phase, banned, cfg)
					}
				}
				if !strings.Contains(cfg, `model = "o3"`) {
					t.Errorf("%s: quick-create dropped profile model from config.toml:\n%s", phase, cfg)
				}
			}
			assertClean("Prepare", qcEnv.CodexHome)

			if err := os.WriteFile(filepath.Join(qcEnv.CodexHome, "inline-profile.md"), []byte("STALE"), 0o644); err != nil {
				t.Fatalf("seed stale inline-profile.md: %v", err)
			}
			reused := Reuse(ReuseParams{
				WorkDir:  qcEnv.WorkDir,
				Provider: "codex",
				Task:     qcTask,
			}, slog.Default())
			if reused == nil {
				t.Fatal("Reuse(codex quick-create) returned nil")
			}
			assertClean("Reuse", reused.CodexHome)

			execEnv, err := Prepare(PrepareParams{
				WorkspacesRoot: root,
				WorkspaceID:    "ws-qc",
				TaskID:         "task-exec-inline-prof",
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
			execCfgBytes, err := os.ReadFile(filepath.Join(execEnv.CodexHome, "config.toml"))
			if err != nil {
				t.Fatalf("read execution config.toml: %v", err)
			}
			if !strings.Contains(string(execCfgBytes), "INLINE_PROFILE_SECRET") {
				t.Errorf("execution run must keep inheriting inline-table profile instructions:\n%s", string(execCfgBytes))
			}
		})
	}
}
