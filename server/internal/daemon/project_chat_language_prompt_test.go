package daemon

import (
	"strings"
	"testing"
)

func TestBuildPrompt_ProjectChatMemberLocaleDeltaAndIsolation(t *testing.T) {
	baseTask := Task{
		ChatSessionID:           "sess-proj-1",
		IsProjectMainChat:       true,
		ProjectChatMemberLocale: "zh-Hans",
		ChatMessage:             "hello",
	}

	// Cold start includes Member UI Language block.
	cold := BuildPrompt(baseTask, "claude")
	if !strings.Contains(cold, "## Member UI Language") || !strings.Contains(cold, "Simplified Chinese (zh-Hans)") {
		t.Fatalf("cold project chat prompt missing Member UI Language:\n%s", cold)
	}

	// Resumed turn with unchanged locale omits the block (0 extra bytes).
	snap := buildSessionContextSnapshot(baseTask)
	resumedTask := baseTask
	resumedTask.PriorSessionID = "prior-sess-1"
	resumed := BuildPrompt(resumedTask, "claude", WithPriorContextSnapshot(&snap))
	if strings.Contains(resumed, "## Member UI Language") {
		t.Fatalf("unchanged resumed project chat prompt should omit Member UI Language:\n%s", resumed)
	}

	// Resumed turn where the member switched UI language re-emits the updated locale.
	changedTask := resumedTask
	changedTask.ProjectChatMemberLocale = "en"
	changed := BuildPrompt(changedTask, "claude", WithPriorContextSnapshot(&snap))
	if !strings.Contains(changed, "## Member UI Language") || !strings.Contains(changed, "English (en)") {
		t.Fatalf("changed locale resumed prompt missing updated English UI language:\n%s", changed)
	}

	// Resumed turn where saved locale was cleared emits clear notice.
	clearedTask := resumedTask
	clearedTask.ProjectChatMemberLocale = ""
	cleared := BuildPrompt(clearedTask, "claude", WithPriorContextSnapshot(&snap))
	if !strings.Contains(cleared, "No saved UI language is set for this member") {
		t.Fatalf("cleared locale resumed prompt missing clear notice:\n%s", cleared)
	}

	// Ordinary non-project chat must NEVER emit Member UI Language even if locale were populated.
	regular := BuildPrompt(Task{
		ChatSessionID:           "sess-regular-1",
		IsProjectMainChat:       false,
		ProjectChatMemberLocale: "zh-Hans",
		ChatMessage:             "hello",
	}, "claude")
	if strings.Contains(regular, "## Member UI Language") {
		t.Fatalf("regular non-project chat prompt must not emit Member UI Language:\n%s", regular)
	}
}
