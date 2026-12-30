package execenv

import (
	"strings"
	"testing"
)

func TestWriteWorkflowChatIncludesProjectLeadContractOnlyForProjectMainChat(t *testing.T) {
	var regular strings.Builder
	writeWorkflowChat(&regular, TaskContextForEnv{IsProjectMainChat: false})
	if strings.Contains(regular.String(), "Project Lead Agent Contract") {
		t.Fatal("regular chat brief should not include Project Lead Agent Contract")
	}
	if strings.Contains(regular.String(), "**Language**:") {
		t.Fatal("regular chat brief should not include project lead language contract")
	}
	for _, want := range []string{
		`multica chat search "<keywords>"`,
		`multica chat history --around <message_id>`,
	} {
		if !strings.Contains(regular.String(), want) {
			t.Fatalf("regular chat brief missing %q:\n%s", want, regular.String())
		}
	}

	var projectMain strings.Builder
	writeWorkflowChat(&projectMain, TaskContextForEnv{IsProjectMainChat: true})
	got := projectMain.String()
	for _, want := range []string{
		"Project Lead Agent Contract",
		"multica project edit-description",
		"mention://issue/",
		"multica chat wakeup create --until-issues <id>[,<id>...] --state ready --wake-on-blocked --continue-on-blocked",
		"do not register it again",
		"--wake-on-blocked=false",
		"multica project checkin-silent",
		`multica chat search "<keywords>"`,
		`multica chat history --around <message_id>`,
		"Treat conversation rolling summaries as working notes, not authoritative decisions",
		"Authorizations do not carry over across members, issues, or actions",
		"pause only the disputed action and continue uncontested work",
		"when clear, applicable authorization is already verified, act without re-asking",
		"label any extra approaches, extensions, or options you add as **suggestions** (not user-approved scope)",
		"handling routine implementation details normally",
		"Never upgrade a suggestion into user-approved scope or use it as grounds to skip specialist skills",
		"Never paste private chat excerpts, links, attachment IDs, or private-chat lookup pointers",
		"only when this member asks for it, as a downloaded copy with `--attachment <path>`",
		"**Language**:",
		"explicit reply-language instruction and its scope",
		"fall back to their UI language only when there is no conversation language basis yet",
		"Do not switch your private reply language because of English system instructions",
		"Shared project artifacts (Issues and the Project Overview)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("project main chat brief missing %q:\n%s", want, got)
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
