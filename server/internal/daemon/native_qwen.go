package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/edition"
)

func (d *Daemon) nativeQwenBridge(task Task, provider string) string {
	if !edition.Personal || provider != "qwen" {
		return ""
	}
	if _, custom := d.customProfileLaunchForRuntime(task.RuntimeID); custom {
		return ""
	}
	return os.Getenv("MULTICA_QWEN_BRIDGE")
}

// Build the worker's entire Issue input from the authorized claim. The worker
// does not get the task token, project files, CLI, or access to the app API.
func nativeQwenIssuePrompt(task Task, daemonID string) (string, error) {
	if task.NativeQwenIssueDescription == nil || task.IssueID == "" {
		return "", errors.New("native Qwen Issue execution requires Issue context from the bundled server")
	}
	if task.WakeupID != "" || task.AutopilotRunID != "" || taskIsSquadLeader(task) {
		return "", errors.New("native Qwen Issue execution does not support automation, wakeups, or squad coordination")
	}
	for _, resource := range task.ProjectResources {
		var ref localDirectoryRef
		if resource.ResourceType != "local_directory" || json.Unmarshal(resource.ResourceRef, &ref) != nil ||
			ref.DaemonID != daemonID || (ref.ExecutionMode != "" && ref.ExecutionMode != localDirectoryModeInPlace) {
			return "", errors.New("native Qwen Issue execution does not support this project resource or execution mode")
		}
	}
	if task.TriggerCommentID != "" && strings.TrimSpace(task.TriggerCommentContent) == "" ||
		len(task.CoalescedComments) != len(task.CoalescedCommentIDs) {
		return "", errors.New("native Qwen Issue execution did not receive the triggering comment context")
	}

	var b strings.Builder
	b.WriteString("Answer this Multica Issue in your final text. Multica will post it on the Issue")
	if task.TriggerCommentID != "" {
		b.WriteString(" as a reply to the triggering comment")
	}
	b.WriteString(". You have no access to the Multica CLI, project files, repositories, or attachments. " +
		"If the request requires access you do not have, explain that limitation; do not claim to have performed the action.\n")
	section := func(label, value string) {
		if value != "" {
			b.WriteString("\n" + label + ":\n" + value + "\n")
		}
	}
	section("Agent instructions", task.Agent.Instructions)
	section("Workspace context", task.WorkspaceContext)
	section("Project", task.ProjectTitle)
	section("Project description", task.ProjectDescription)
	section("Issue identifier", task.IssueIdentifier)
	section("Issue title", task.ThreadName)
	section("Issue description", *task.NativeQwenIssueDescription)
	for _, comment := range task.CoalescedComments {
		section("Earlier triggering comment", comment.Content)
	}
	section("Latest triggering comment", task.TriggerCommentContent)
	return b.String(), nil
}
