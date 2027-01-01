package daemon

import (
	"strings"
	"testing"
)

func TestBuildPromptAppendsTaskPlanReminder(t *testing.T) {
	task := Task{IssueID: "iss-1"}

	claude := BuildPrompt(task, "claude")
	if !strings.Contains(claude, "## Task Plan for This Turn") || !strings.Contains(claude, "TaskCreate") {
		t.Fatalf("claude prompt should include TaskCreate reminder, got:\n%s", claude)
	}

	agy := BuildPrompt(task, "antigravity")
	if !strings.Contains(agy, "## Task Plan for This Turn") || !strings.Contains(agy, "update_steps") {
		t.Fatalf("antigravity prompt should include update_steps reminder, got:\n%s", agy)
	}

	codex := BuildPrompt(task, "codex")
	if strings.Contains(codex, "## Task Plan for This Turn") {
		t.Fatalf("codex prompt should not append per-turn plan reminder")
	}

	quickCreate := BuildPrompt(Task{QuickCreatePrompt: "file a bug"}, "claude")
	if strings.Contains(quickCreate, "## Task Plan for This Turn") {
		t.Fatalf("quick-create prompt should not append plan reminder")
	}
}
