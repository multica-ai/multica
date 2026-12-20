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

	var projectMain strings.Builder
	writeWorkflowChat(&projectMain, TaskContextForEnv{IsProjectMainChat: true})
	got := projectMain.String()
	for _, want := range []string{
		"Project Lead Agent Contract",
		"multica project edit-description",
		"mention://issue/",
		"multica chat wakeup create",
		"multica project checkin-silent",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("project main chat brief missing %q:\n%s", want, got)
		}
	}
}
