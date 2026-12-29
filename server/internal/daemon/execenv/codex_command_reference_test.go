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

func TestCodexCommandReferenceFallback(t *testing.T) {
	t.Parallel()
	builtin := platformSkillFixture()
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
		if !reflect.DeepEqual(WithCodexCommandReference(task), task) {
			t.Errorf("%s: expected inline fallback", name)
		}
	}
	for _, task := range []TaskContextForEnv{
		{ChatSessionID: "chat-1"}, {DocID: "doc-1"}, {AutopilotRunID: "run-1"}, {QuickCreatePrompt: "report a bug"}, {},
	} {
		task.AgentSkills = []SkillContextForEnv{builtin}
		if !reflect.DeepEqual(WithCodexCommandReference(task), task) {
			t.Errorf("non-issue task changed: %+v", task)
		}
	}
}

// Exercise the real preparation boundary. The first skill occupies the
// platform name; the reference must follow the built-in to its new directory.
func TestCodexCommandReferenceDelivery(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	helper := preparationHelperTestCommand("CODEX_HOME=" + t.TempDir())
	user := platformSkillFixture()
	user.BuiltinName = ""
	base := availableCommandsKinds["issue-enabled"]
	base.AgentSkills = []SkillContextForEnv{user, platformSkillFixture()}
	task := WithCodexCommandReference(base)
	if len(base.AgentSkills[1].Files) != 0 || len(task.AgentSkills[0].Files) != 0 {
		t.Fatal("the original skill or its namesake was modified")
	}
	inline := buildMetaSkillContent("codex", base)
	if buildMetaSkillContent("codex", task) != inline || buildMetaSkillContent("codex", ApplyPreparedSkillNames(task, nil)) != inline {
		t.Fatal("unconfirmed installation must leave the command list inline")
	}
	root := t.TempDir()
	env, err := PrepareIsolated(ctx, helper, PrepareParams{
		WorkspacesRoot: root, WorkspaceID: "workspace-ref", TaskID: "task-ref", Provider: "codex", Task: task,
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for _, phase := range []string{"prepare", "reuse", "docs-off"} {
		if phase != "prepare" {
			base.TriggerCommentID = "comment-1"
			base.DocsEnabled = phase != "docs-off"
			task = WithCodexCommandReference(base)
			env, err = ReuseIsolated(ctx, helper, ReuseParams{
				WorkspacesRoot: root, WorkDir: env.WorkDir, Provider: "codex", Task: task,
			}, discardLogger())
			if err != nil || env == nil {
				t.Fatalf("%s: reuse failed: %v", phase, err)
			}
		}
		prepared := ApplyPreparedSkillNames(task, env.PreparedSkillNames)
		brief, err := InjectRuntimeConfig(env.WorkDir, "codex", prepared)
		if err != nil {
			t.Fatal(err)
		}
		const slug = "multica-platform-multica"
		pointer := "`references/runtime-commands.md` in the `" + slug + "` skill"
		if !strings.Contains(brief, pointer) || strings.Contains(brief, "multica issue create --title") {
			t.Fatalf("%s: expected a pointer to the built-in instead of inline command detail", phase)
		}
		path := filepath.Join(env.CodexHome, "skills", slug, codexCommandReference)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		ref := string(data)
		if strings.Contains(ref, "multica doc list") != base.DocsEnabled {
			t.Errorf("%s: stale Docs capability", phase)
		}
		// All demoted entries must still be present, byte-for-byte.
		original := availableCommandsSection(t, buildMetaSkillContent("codex", base))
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
		if got := buildMetaSkillContent("claude", prepared); got != buildMetaSkillContent("claude", base) {
			t.Error("non-Codex brief changed")
		}
	}
}
