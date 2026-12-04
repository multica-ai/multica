package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeQwenIssuePrompt(t *testing.T) {
	description := "This Issue has unique context."
	task := Task{
		Agent:                      &AgentData{Instructions: "Answer in plain text."},
		IssueID:                    "issue-id",
		ThreadName:                 "Issue title",
		NativeQwenIssueDescription: &description,
		TriggerCommentID:           "trigger-id",
		TriggerCommentContent:      "This is the triggering request.",
		ProjectResources: []ProjectResourceData{{ResourceType: "local_directory",
			ResourceRef: json.RawMessage(`{"daemon_id":"native","execution_mode":"in_place","local_path":"/user/project"}`)}},
		AuthToken: "token-must-not-reach-worker",
	}
	prompt, err := nativeQwenIssuePrompt(task, "native")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{task.ThreadName, description, task.TriggerCommentContent, task.Agent.Instructions} {
		if !strings.Contains(prompt, text) {
			t.Errorf("missing context %q", text)
		}
	}
	for _, text := range []string{"/user/project", task.AuthToken} {
		if strings.Contains(prompt, text) {
			t.Errorf("worker received restricted context %q", text)
		}
	}
	if _, err := nativeQwenIssuePrompt(task, "other-daemon"); err == nil {
		t.Error("accepted a project directory bound to another daemon")
	}
	task.TriggerCommentContent = ""
	if _, err := nativeQwenIssuePrompt(task, "native"); err == nil {
		t.Error("accepted a comment run without its trigger content")
	}
}
