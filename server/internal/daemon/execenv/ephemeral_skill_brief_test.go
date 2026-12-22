package execenv

import (
	"strings"
	"testing"
)

// TestBriefByteIdenticalWithEphemeralSkill pins MUL-5377 against the $skill
// ephemeral mount (MUL-11460): a member selecting an unbound workspace skill
// for one turn installs it on disk, but the runtime brief is the prompt-cache
// prefix and must render the same bytes with or without it. The per-turn
// prompt names the selection instead.
func TestBriefByteIdenticalWithEphemeralSkill(t *testing.T) {
	t.Parallel()

	resident := []SkillContextForEnv{
		{ID: "builtin:multica-platform", Name: "multica-platform", BuiltinName: "multica-platform", Description: "Platform contracts.", Content: "platform body"},
		{ID: "ws-1", Name: "PR Review", Description: "Review a pull request.", Content: "review body"},
	}
	ephemeral := []SkillContextForEnv{
		// Same display name as a resident skill: the slug collision must not
		// rename the resident entry either.
		{ID: "ws-2", Name: "PR Review", Description: "Another review flow.", Content: "other body", Ephemeral: true},
		{ID: "ws-3", Name: "Deploy Check", Description: "Check a deploy.", Content: "deploy body", Ephemeral: true},
	}

	kinds := map[string]TaskContextForEnv{
		"issue": {IssueID: "issue-1", TriggerCommentID: "c-1", AgentID: "a-1", AgentName: "Eve", DocsEnabled: true},
		"chat":  {ChatSessionID: "chat-1", AgentID: "a-1", AgentName: "Eve"},
	}
	for kindName, base := range kinds {
		for _, provider := range []string{"claude", "codex", "traecli", "opencode"} {
			kindName, base, provider := kindName, base, provider
			t.Run(kindName+"/"+provider, func(t *testing.T) {
				t.Parallel()
				without := base
				without.AgentSkills = append([]SkillContextForEnv(nil), resident...)
				with := base
				with.AgentSkills = append(append([]SkillContextForEnv(nil), resident...), ephemeral...)

				want := buildMetaSkillContent(provider, without)
				got := buildMetaSkillContent(provider, with)
				if got != want {
					t.Fatalf("ephemeral skill leaked into the cached brief (MUL-5377).\n%s", firstBriefDiff(want, got))
				}
				for _, leaked := range []string{"deploy-check", "Deploy Check", "pr-review-multica-2", "Another review flow."} {
					if strings.Contains(got, leaked) {
						t.Errorf("brief names ephemeral skill %q", leaked)
					}
				}
				if providerDiscoversSkillsNatively(provider) {
					if strings.Contains(got, "**pr-review**") {
						t.Errorf("native-discovery brief should not list resident skills")
					}
				} else if !strings.Contains(got, "pr-review") {
					t.Errorf("brief lost the resident skill")
				}
			})
		}
	}
}

// TestBriefSkillsOmitsSectionWhenOnlyEphemeral covers an agent with no
// resident skills: one ephemeral selection must not create a Skills section
// that the next turn would drop again.
func TestBriefSkillsOmitsSectionWhenOnlyEphemeral(t *testing.T) {
	t.Parallel()

	base := TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"}
	with := base
	with.AgentSkills = []SkillContextForEnv{{ID: "ws-3", Name: "Deploy Check", Content: "deploy body", Ephemeral: true}}

	want := buildMetaSkillContent("claude", base)
	got := buildMetaSkillContent("claude", with)
	if got != want {
		t.Fatalf("ephemeral-only skills changed the brief.\n%s", firstBriefDiff(want, got))
	}
	if strings.Contains(got, "## Skills") {
		t.Fatal("brief renders a Skills section for an ephemeral-only mount")
	}
}
