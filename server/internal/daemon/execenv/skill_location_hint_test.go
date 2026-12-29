package execenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBriefLocatesInstalledSkillFiles covers #13103: the brief alone must lead
// to a skill's script, including when a repository skill forces a rename, and
// it must not change with the work directory (MUL-5377).
func TestBriefLocatesInstalledSkillFiles(t *testing.T) {
	t.Parallel()
	const script = "scripts/prepare_review_context.py"
	for _, provider := range []string{"claude", "cursor", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			var briefs []string
			for range 2 {
				workDir := t.TempDir()
				mustWrite(t, filepath.Join(skillsDirPath(workDir, provider), "gerrit-change", "SKILL.md"), "User-owned skill.")
				task := TaskContextForEnv{IssueID: "issue-1", AgentSkills: []SkillContextForEnv{{
					ID: "ws-1", Name: "Gerrit Change", Content: "Review a change.",
					Files: []SkillFileContextForEnv{{Path: script, Content: "print(42)"}},
				}}}
				env, err := Prepare(PrepareParams{
					WorkspacesRoot: t.TempDir(), WorkspaceID: "workspace", TaskID: "task",
					Provider: provider, LocalWorkDir: workDir, Task: task,
				}, testLogger())
				if err != nil {
					t.Fatal(err)
				}
				defer env.Cleanup(true)
				brief, err := InjectRuntimeConfig(env.WorkDir, provider, ApplyPreparedSkillNames(task, env.PreparedSkillNames))
				if err != nil {
					t.Fatal(err)
				}
				briefs = append(briefs, brief)

				_, rest, _ := strings.Cut(brief, "\n- **")
				name, _, _ := strings.Cut(rest, "**")
				_, rest, _ = strings.Cut(brief, "Skill files, including scripts, are under `")
				pattern, _, _ := strings.Cut(rest, "`")
				dir := strings.Replace(pattern, "<listed name>", name, 1)
				data, err := os.ReadFile(filepath.Join(env.WorkDir, filepath.FromSlash(dir), script))
				if err != nil || string(data) != "print(42)" {
					t.Fatalf("brief leads to %q for skill %q: content %q, error %v", dir, name, data, err)
				}
			}
			if briefs[0] != briefs[1] {
				t.Fatalf("brief depends on the work directory.\n%s", firstBriefDiff(briefs[0], briefs[1]))
			}
		})
	}
}
