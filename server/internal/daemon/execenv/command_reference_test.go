package execenv

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCommandReferenceFallback(t *testing.T) {
	t.Parallel()
	builtin := platformSkillFixture()
	issue := TaskContextForEnv{IssueID: "issue-1", AgentSkills: []SkillContextForEnv{builtin}}
	for _, provider := range []string{"antigravity", "kiro", "unknown"} {
		if !reflect.DeepEqual(WithCommandReference(provider, issue), issue) {
			t.Errorf("unexpected reference for %s", provider)
		}
	}
	user := builtin
	user.BuiltinName = ""
	hidden := builtin
	hidden.Content = "---\nname: multica-platform\ndisable-model-invocation: true\n---\n"
	ephemeral := builtin
	ephemeral.Ephemeral = true
	conflict := builtin
	conflict.Files = []SkillFileContextForEnv{{Path: "./references/Runtime-Commands.md", Content: "server copy"}}
	for name, skill := range map[string]SkillContextForEnv{
		"same name only": user, "hidden": hidden, "ephemeral": ephemeral, "reserved path": conflict,
	} {
		task := TaskContextForEnv{IssueID: "issue-1", AgentSkills: []SkillContextForEnv{skill}}
		if !reflect.DeepEqual(WithCommandReference("codex", task), task) {
			t.Errorf("%s: expected inline fallback", name)
		}
	}
	for _, task := range []TaskContextForEnv{
		{ChatSessionID: "chat-1"}, {DocID: "doc-1"}, {AutopilotRunID: "run-1"}, {QuickCreatePrompt: "report a bug"}, {},
	} {
		task.AgentSkills = []SkillContextForEnv{builtin}
		if !reflect.DeepEqual(WithCommandReference("codex", task), task) {
			t.Errorf("non-issue task changed: %+v", task)
		}
	}
}

// Exercise the real preparation boundary. The first skill occupies the
// platform name; the reference must follow the built-in to its new directory.
func TestCommandReferenceDelivery(t *testing.T) {
	for _, tc := range []struct {
		provider, config, skills string
	}{
		{"codex", "AGENTS.md", ""},
		{"claude", "CLAUDE.md", ".claude/skills"},
		{"opencode", "AGENTS.md", ".opencode/skills"},
		{"copilot", "AGENTS.md", ".github/skills"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			testCommandReferenceDelivery(t, tc.provider, tc.config, tc.skills)
		})
	}
}

func testCommandReferenceDelivery(t *testing.T, provider, config, skills string) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	helper := preparationHelperTestCommand("CODEX_HOME="+t.TempDir(), "HOME="+t.TempDir())
	user := platformSkillFixture()
	user.BuiltinName = ""
	base := availableCommandsKinds["issue-enabled"]
	base.AgentSkills = []SkillContextForEnv{user, platformSkillFixture()}
	task := WithCommandReference(provider, base)
	if len(base.AgentSkills[1].Files) != 0 || len(task.AgentSkills[0].Files) != 0 {
		t.Fatal("the original skill or its namesake was modified")
	}
	inline := buildMetaSkillContent(provider, base)
	if buildMetaSkillContent(provider, task) != inline || buildMetaSkillContent(provider, ApplyPreparedSkillNames(task, nil)) != inline {
		t.Fatal("unconfirmed installation must leave the command list inline")
	}
	root := t.TempDir()
	env, err := PrepareIsolated(ctx, helper, PrepareParams{
		WorkspacesRoot: root, WorkspaceID: "workspace-ref", TaskID: "task-ref", Provider: provider, Task: task,
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for _, phase := range []string{"prepare", "reuse", "docs-off"} {
		if phase != "prepare" {
			base.TriggerCommentID = "comment-1"
			base.DocsEnabled = phase != "docs-off"
			task = WithCommandReference(provider, base)
			env, err = ReuseIsolated(ctx, helper, ReuseParams{
				WorkspacesRoot: root, WorkDir: env.WorkDir, Provider: provider, Task: task,
			}, discardLogger())
			if err != nil || env == nil {
				t.Fatalf("%s: reuse failed: %v", phase, err)
			}
		}
		prepared := ApplyPreparedSkillNames(task, env.PreparedSkillNames)
		brief, err := InjectRuntimeConfig(env.WorkDir, provider, prepared)
		if err != nil {
			t.Fatal(err)
		}
		disk, err := os.ReadFile(filepath.Join(env.WorkDir, config))
		if err != nil || !strings.Contains(string(disk), strings.TrimSpace(brief)) {
			t.Fatalf("%s: brief not delivered through %s: %v", phase, config, err)
		}
		const slug = "multica-platform-multica"
		pointer := "`references/runtime-commands.md` in the `" + slug + "` skill"
		dir := filepath.Join(env.CodexHome, "skills")
		if skills != "" {
			dir = filepath.Join(env.WorkDir, skills)
			pointer = "`" + skills + "/" + slug + "/references/runtime-commands.md`"
		}
		if !strings.Contains(brief, pointer) || strings.Contains(brief, "multica issue create --title") {
			t.Fatalf("%s: expected a pointer to the built-in instead of inline command detail", phase)
		}
		if _, err := os.Stat(filepath.Join(dir, platformSkillName, commandReferencePath)); !os.IsNotExist(err) {
			t.Errorf("%s: command reference leaked into a namesake skill: %v", phase, err)
		}
		path := filepath.Join(dir, slug, commandReferencePath)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		ref := string(data)
		if strings.Contains(ref, "multica doc list") != base.DocsEnabled {
			t.Errorf("%s: stale Docs capability", phase)
		}
		// All demoted entries must still be present, byte-for-byte.
		original := availableCommandsSection(t, buildMetaSkillContent(provider, base))
		for _, line := range strings.Split(original, "\n") {
			if strings.HasPrefix(line, "- ") && !strings.Contains(brief, line) && !strings.Contains(ref, line) {
				t.Errorf("%s: lost command %q", phase, line)
			}
		}
		for _, want := range []string{
			"multica issue get <id>", "multica issue comment list <issue-id>", "multica issue status <id>",
			"multica issue comment add <issue-id>", "multica issue question ask", "multica repo checkout",
			"## Background Task Safety", "## Shell Safety", "### Workflow", "## Output",
		} {
			if !strings.Contains(brief, want) {
				t.Errorf("%s: lost inline %q", phase, want)
			}
		}
		if phase == "prepare" {
			first = brief
			t.Logf("inline=%d bytes; on-demand=%d bytes; reference=%d bytes", len(inline), len(brief), len(data))
			if len(inline)-len(brief) < 1024 {
				t.Error("expected at least 1 KiB out of the issue brief")
			}
		} else if phase == "reuse" && brief != first {
			t.Error("the cached brief changed between assignment and comment")
		}
		other := "claude"
		if provider == "claude" {
			other = "codex"
		}
		if got := buildMetaSkillContent(other, prepared); got != buildMetaSkillContent(other, base) {
			t.Error("reference crossed provider boundaries")
		}
	}
}

// The three project-scoped providers use the existing sidecar manifest.
// An allocated suffix must keep both the user's skill and its reference intact.
func TestCommandReferenceCleanup(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"claude", "opencode", "copilot"} {
		t.Run(provider, func(t *testing.T) {
			dir := t.TempDir()
			root := skillsDirPath(dir, provider)
			mustWrite(t, filepath.Join(root, platformSkillName, "SKILL.md"), "User-owned skill.")
			mustWrite(t, filepath.Join(root, platformSkillName, commandReferencePath), "User-owned reference.")
			before := snapshot(t, dir)
			task := WithCommandReference(provider, TaskContextForEnv{IssueID: "issue-1", AgentSkills: []SkillContextForEnv{platformSkillFixture()}})
			runPrepareLikeCycle(t, dir, t.TempDir(), provider, task)
			assertSnapshotEqual(t, provider, before, snapshot(t, dir))
		})
	}
}
