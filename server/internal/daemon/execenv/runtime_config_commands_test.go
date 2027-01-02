package execenv

import (
	"regexp"
	"strings"
	"testing"
)

// TestManagedGitIdentityOverridesShellSafetyGitRule pins which Git identity
// rule wins in Managed Bot mode. Shell Safety lets an agent override the
// identity on request; the per-turn Managed Git Identity block forbids it. The
// brief must name that block as the override, and the block must still forbid
// the change when asked: the managed include sets author.* and committer.*,
// which outrank a later `git config --worktree user.name`, so following Shell
// Safety there would silently leave the bot author in place.
func TestManagedGitIdentityOverridesShellSafetyGitRule(t *testing.T) {
	t.Parallel()
	block := BuildGitIdentityBlock("bot", "Eve", "Alice", "alice", "MUL-1", "")
	heading := "## Managed Git Identity"
	if !strings.HasPrefix(block, heading+"\n") {
		t.Fatalf("per-turn block no longer starts with %q:\n%s", heading, block)
	}
	if !strings.Contains(block, "even when asked") {
		t.Errorf("per-turn block lost the even-when-asked prohibition:\n%s", block)
	}
	for kind, ctx := range briefSurfaces() {
		if kind == "quick-create" {
			continue // no Git rule and no shared command section
		}
		brief := buildMetaSkillContent("claude", ctx)
		if !strings.Contains(brief, "A `"+heading+"` block in the per-turn message overrides this rule.") {
			t.Errorf("%s brief does not name %q as overriding the Git identity rule", kind, heading)
		}
	}
}

// TestAvailableCommandsReferencesResolveInEveryKind fails when the shared
// Available Commands section points at a brief section or workflow step that
// the rendering kind does not have. A pointer that resolves in the issue brief
// but not in chat or autopilot silently drops the rule it stands in for.
func TestAvailableCommandsReferencesResolveInEveryKind(t *testing.T) {
	t.Parallel()
	headingRef := regexp.MustCompile("`(##+ [^`]+)`")
	stepRef := regexp.MustCompile(`(?i)\bworkflow step \d`)
	for kind, ctx := range briefSurfaces() {
		if kind == "quick-create" {
			continue // no Git rule and no shared command section
		}
		for _, provider := range []string{"claude", "codex"} {
			brief := buildMetaSkillContent(provider, ctx)
			ac := briefSection(t, brief, "## Available Commands")
			for _, m := range headingRef.FindAllStringSubmatch(ac, -1) {
				if !strings.HasPrefix(brief, m[1]+"\n") && !strings.Contains(brief, "\n"+m[1]+"\n") {
					t.Errorf("%s/%s: Available Commands points at %q, which this brief does not contain", kind, provider, m[1])
				}
			}
			if hasWorkflowSteps := strings.Contains(brief, "\n1. "); !hasWorkflowSteps {
				for _, m := range stepRef.FindAllString(ac, -1) {
					t.Errorf("%s/%s: Available Commands points at %q, but this brief has no numbered workflow", kind, provider, m)
				}
			}
		}
	}
}
