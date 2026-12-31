package execenv

import (
	"strings"
	"testing"
)

func TestReplyActionsBriefGatedByServerCapability(t *testing.T) {
	base := TaskContextForEnv{
		IssueID:   "issue-1",
		AgentID:   "agent-1",
		AgentName: "Lambda",
	}

	off := buildMetaSkillContent("claude", base)
	if strings.Contains(off, "### Built-in reply actions") || strings.Contains(off, "--action <spec>") {
		t.Fatalf("expected reply actions guidance omitted when ReplyActionsEnabled=false")
	}

	on := base
	on.ReplyActionsEnabled = true
	brief := buildMetaSkillContent("claude", on)
	for _, want := range []string{
		"### Built-in reply actions",
		"--action <spec>",
		"status=done",
		"duplicate=",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("expected %q in brief when ReplyActionsEnabled=true", want)
		}
	}

	// Non-issue tasks (chat) never get issue reply action guidance.
	chat := TaskContextForEnv{
		ChatSessionID:       "chat-1",
		AgentID:             "agent-1",
		AgentName:           "Lambda",
		ReplyActionsEnabled: true,
	}
	if chatBrief := buildMetaSkillContent("claude", chat); strings.Contains(chatBrief, "### Built-in reply actions") {
		t.Fatalf("expected reply actions guidance omitted for chat tasks")
	}
}
