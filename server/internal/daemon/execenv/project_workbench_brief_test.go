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
		"multica chat wakeup create",
		"multica project checkin-silent",
		`multica chat search "<keywords>"`,
		`multica chat history --around <message_id>`,
		"--first-executor",
		`handoff_mode: "direct"`,
		"multica squad list --output json",
		"multica squad member list <squad-id> --output json",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("project main chat brief missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(regular.String(), "--first-executor") {
		t.Fatal("regular chat brief should not include Project Lead squad first-executor guidance")
	}
}
