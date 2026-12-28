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
		"Treat conversation rolling summaries as working notes, not authoritative decisions",
		"Authorizations do not carry over across members, issues, or actions",
		"pause only the disputed action and continue uncontested work",
		"when clear, applicable authorization is already verified, act without re-asking",
		"label any extra approaches, extensions, or options you add as **suggestions** (not user-approved scope)",
		"handling routine implementation details normally",
		"Never upgrade a suggestion into user-approved scope or use it as grounds to skip specialist skills",
		"Never paste private chat excerpts, private chat attachments/links, or private-chat lookup pointers",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("project main chat brief missing %q:\n%s", want, got)
		}
	}
}
