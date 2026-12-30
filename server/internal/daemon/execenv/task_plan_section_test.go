package execenv

import (
	"strings"
	"testing"
)

func TestBriefIncludesTaskPlanForSupportedProviders(t *testing.T) {
	ctx := TaskContextForEnv{IssueID: "iss-1"}

	claude := buildMetaSkillContent("claude", ctx)
	if !strings.Contains(claude, "## Task Plan") || !strings.Contains(claude, "TaskCreate") || !strings.Contains(claude, "TaskList") {
		t.Fatalf("claude brief should instruct TaskCreate/TaskList; got:\n%s", claude)
	}
	codex := buildMetaSkillContent("codex", ctx)
	if !strings.Contains(codex, "## Task Plan") || !strings.Contains(codex, "update_plan") {
		t.Fatalf("codex brief should instruct update_plan; got:\n%s", codex)
	}
	antigravity := buildMetaSkillContent("antigravity", ctx)
	if !strings.Contains(antigravity, "## Task Plan") || !strings.Contains(antigravity, "update_steps") {
		t.Fatalf("antigravity brief should instruct update_steps; got:\n%s", antigravity)
	}
	if other := buildMetaSkillContent("opencode", ctx); strings.Contains(other, "## Task Plan") {
		t.Fatalf("providers without checklist support should not get ## Task Plan")
	}
	quickCreate := buildMetaSkillContent("claude", TaskContextForEnv{QuickCreatePrompt: "file a bug"})
	if strings.Contains(quickCreate, "## Task Plan") {
		t.Fatalf("quick-create brief should omit ## Task Plan")
	}
}
