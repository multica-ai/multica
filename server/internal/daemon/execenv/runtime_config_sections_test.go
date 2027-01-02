package execenv

import (
	"strings"
	"testing"
)

func TestBuildMetaSkillContentRuntimeOwnerGuidance(t *testing.T) {
	t.Parallel()

	issueBrief := buildMetaSkillContent("claude", TaskContextForEnv{
		IssueID: "issue-1",
	})
	if !strings.Contains(issueBrief, "--runtime-owner me") || !strings.Contains(issueBrief, "--runtime-owner default") {
		t.Fatalf("issue brief missing runtime-owner guidance:\n%s", issueBrief)
	}

	chatBrief := buildMetaSkillContent("claude", TaskContextForEnv{
		ChatSessionID: "chat-1",
	})
	if strings.Contains(chatBrief, "--runtime-owner") {
		t.Fatalf("chat brief must not include issue runtime-owner guidance:\n%s", chatBrief)
	}
}
