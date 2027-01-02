package execenv

import (
	"strings"
	"testing"
)

// TestChatWorkflowProjectLeadContract: only a project's main chat acts as the
// project lead. Its authorization and privacy rules matter most, because the
// agent works on other members' issues from there.
func TestChatWorkflowProjectLeadContract(t *testing.T) {
	t.Parallel()
	always := []string{`multica chat search "<keywords>"`, "multica chat history --around <message_id>"}
	lead := []string{
		"Project Lead Agent Contract",
		"multica project edit-description",
		"multica project checkin-silent",
		"Authorizations do not carry over across members, issues, or actions",
		"Never upgrade a suggestion into user-approved scope",
		"verify the latest effective authorization",
		"pause only the disputed action",
		"Do not copy this conversation into shared issues or the Overview",
		"Never paste private chat excerpts, links, attachment IDs",
		"Put an attachment from this chat on an issue only when this member asks for it",
		"Do not create issues, edit the Overview or change the check-in settings during a check-in",
		"**Language**:", // BuildProjectChatMemberLanguageBlock points at it
	}
	for _, main := range []bool{false, true} {
		brief := buildMetaSkillContent("claude", TaskContextForEnv{ChatSessionID: "chat-1", IsProjectMainChat: main})
		if main {
			assertBrief(t, brief, append(always, lead...), nil)
		} else {
			assertBrief(t, brief, always, lead)
		}
	}
}

func TestBuildProjectChatMemberLanguageBlock(t *testing.T) {
	if got := BuildProjectChatMemberLanguageBlock(""); got != "" {
		t.Fatalf("empty locale = %q, want empty", got)
	}
	for locale, wantLabel := range map[string]string{
		"en":      "English (en)",
		"zh-Hans": "Simplified Chinese (zh-Hans)",
		"zh-Hant": "Traditional Chinese (zh-Hant)",
		"ja":      "Japanese (ja)",
		"ko":      "Korean (ko)",
		"fr":      "French (fr)",
		"es":      "Spanish (es)",
		"ru":      "Russian (ru)",
		"pt-BR":   "Brazilian Portuguese (pt-BR)",
	} {
		got := BuildProjectChatMemberLanguageBlock(locale)
		if !strings.Contains(got, "## Member UI Language") || !strings.Contains(got, wantLabel) || !strings.Contains(got, "only the fallback in the **Language** rules") {
			t.Fatalf("locale %q block missing %q:\n%s", locale, wantLabel, got)
		}
	}
}
