package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/agent"
)

const assignmentIssueLimit = 16 << 10

// Only send the full issue through stdin or a protocol message. DevEco,
// OpenClaw and Antigravity put the prompt on argv, visible in process lists
// and subject to command-line size limits. Check new transports before opt-in.
func supportsAssignmentPrefetch(provider string) bool {
	family, ok := agent.RuntimeProtocolFamily(provider)
	if !ok {
		return false
	}
	switch family {
	case "claude", "codebuddy", "copilot", "opencode", "codearts", "pi", "cursor", "qwen", "droid", "amp",
		"codex", "zcode", "dsh", "muse", "museapp",
		"hermes", "kimi", "reasonix", "kiro", "qoder", "qoderclicn", "traecli", "grok", "qwenpaw",
		"mcode", "dim", "devin", "zeroclaw":
		return true
	default:
		return false
	}
}

// Only the ordinary first assignment has a fixed opening pair of reads.
// Other surfaces, follow-ups and collaborative runs have their own catch-up
// contracts. Older servers without claim-time ownership data stay on the CLI.
func canPrefetchAssignment(task Task, provider string, customCommand bool) bool {
	return !customCommand && supportsAssignmentPrefetch(provider) &&
		task.ID != "" && task.WorkspaceID != "" && task.IssueID != "" &&
		task.IssueStatus == "todo" && task.IssueAssigneeType == "agent" &&
		task.AgentID != "" && task.IssueAssigneeID == task.AgentID &&
		task.PriorSessionID == "" && task.PriorWorkDir == "" && !task.PriorSessionResumeUnavailable &&
		task.TriggerCommentID == "" && task.CommentThreadID == "" &&
		len(task.CoalescedCommentIDs) == 0 && len(task.CoalescedComments) == 0 &&
		task.WakeupID == "" && task.WakeupJoined == "" && task.HandoffNote == "" &&
		task.ChatSessionID == "" && task.DocID == "" && task.QuickCreatePrompt == "" &&
		task.AutopilotRunID == "" && task.SquadID == "" && !task.IsLeaderTask &&
		task.ParentIssue == nil && task.ParentIssueID == "" && task.ProjectWorkflow == nil &&
		len(task.ActiveSiblingRuns) == 0
}

// Run the same reads as issue get (including pins) and the root scan with
// the task's own authority. Bound the startup delay and fall back to the
// original prompt on any uncertainty, including incomplete history.
func prefetchAssignment(ctx context.Context, baseURL string, task Task, provider string, customCommand bool) string {
	if !canPrefetchAssignment(task, provider, customCommand) {
		return ""
	}
	token, err := taskScopedAuthToken(task)
	if err != nil {
		return ""
	}
	client := cli.NewAPIClient(baseURL, task.WorkspaceID, token)
	client.AgentID, client.TaskID = task.AgentID, task.ID
	path := "/api/issues/" + url.PathEscape(task.IssueID)
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	group, readCtx := errgroup.WithContext(ctx)
	var issue map[string]json.RawMessage
	group.Go(func() error {
		return client.GetBoundedJSON(readCtx, path, assignmentIssueLimit, &issue)
	})
	for _, suffix := range []string{"/pinned-comments", "/comments?roots_only=true&summary=true"} {
		group.Go(func() error {
			var items []json.RawMessage
			if err := client.GetBoundedJSON(readCtx, path+suffix, 128, &items); err != nil {
				return err
			}
			if items == nil || len(items) != 0 {
				return errors.New("expected an empty list")
			}
			return nil
		})
	}
	if group.Wait() != nil || ctx.Err() != nil || issue["pinned_comments"] != nil {
		return ""
	}
	for field, want := range map[string]string{
		"id": task.IssueID, "workspace_id": task.WorkspaceID, "status": task.IssueStatus,
		"assignee_id": task.AgentID, "assignee_type": "agent", "project_id": task.ProjectID,
	} {
		var got string
		if json.Unmarshal(issue[field], &got) != nil || got != want {
			return ""
		}
	}
	var title, description string
	if json.Unmarshal(issue["title"], &title) != nil || title == "" || (task.ThreadName != "" && task.ThreadName != title) ||
		json.Unmarshal(issue["description"], &description) != nil ||
		!bytes.Equal(issue["parent_issue_id"], []byte("null")) || issue["source_context"] != nil {
		return ""
	}
	issue["pinned_comments"] = json.RawMessage("[]")
	// Keep the complete issue in one JSON record. Marshal also escapes angle
	// brackets in user text, so it cannot close the record's delimiters.
	data, err := json.Marshal(issue)
	if err != nil || len(data) > assignmentIssueLimit {
		return ""
	}
	return string(data)
}
