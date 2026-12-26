package agentsapiruntime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type issueContextDigest struct {
	SessionID   string   `json:"session_id"`
	IssueID     string   `json:"issue_id"`
	AgentID     string   `json:"agent_id"`
	Title       [32]byte `json:"title"`
	Description [32]byte `json:"description"`
	Shared      [32]byte `json:"shared"`
}

func (b *Bridge) prepareIssueContinuation(ctx context.Context, task *claimedTask, r *run, issue issuePromptFields, shared string, turn *strings.Builder) {
	r.IssueContext = &issueContextDigest{
		IssueID: task.IssueID, AgentID: r.MulticaAgentID,
		Title: sha256.Sum256([]byte(issue.Title)), Description: sha256.Sum256([]byte(issue.Description)),
		Shared: sha256.Sum256([]byte(shared)),
	}
	if task.NewCommentCount > 0 && task.NewCommentsSince != "" {
		b.appendIssueComments(ctx, task, "since="+url.QueryEscape(task.NewCommentsSince)+"&summary=true", turn)
	}
	if !task.IssueStateDeltaKnown || r.PriorSessionID == "" || len(issue.Attachments) != 0 || r.Leader != nil {
		return
	}
	pos := slices.IndexFunc(b.state.IssueContexts, func(previous issueContextDigest) bool {
		return previous.SessionID == r.PriorSessionID && previous.IssueID == task.IssueID && previous.AgentID == r.MulticaAgentID
	})
	if pos < 0 {
		return
	}
	previous := b.state.IssueContexts[pos]
	var delta strings.Builder
	fmt.Fprintf(&delta, "Continue the existing Multica issue from the conversation so far.\nRun: %s\nIssue: %s\n", task.ID, task.IssueIdentifier)
	if previous.Title != r.IssueContext.Title || slices.Contains(task.IssueChangedFields, "title") {
		fmt.Fprintf(&delta, "\nUpdated issue title:\n%s\n", issue.Title)
		fmt.Fprintf(&delta, "\nFor code changes, use branch %s and prefix the review title with %q.\n", BranchName(task.IssueIdentifier, issue.Title), task.IssueIdentifier+": ")
	}
	if previous.Description != r.IssueContext.Description || slices.Contains(task.IssueChangedFields, "description") {
		if issue.Description == "" {
			delta.WriteString("\nIssue description was cleared.\n")
		} else {
			fmt.Fprintf(&delta, "\nUpdated issue description:\n%s\n", issue.Description)
		}
	}
	if previous.Shared != r.IssueContext.Shared {
		delta.WriteString("\nUpdated project and agent context:\n")
		delta.WriteString(shared)
	}
	delta.WriteString(turn.String())
	r.ContinuationPrompt = delta.String()
}

func (b *Bridge) rememberIssueContext(r *run) {
	if r.IssueContext == nil || !r.Started || r.SessionID == "" {
		return
	}
	digest := *r.IssueContext
	digest.SessionID = r.SessionID
	history := slices.DeleteFunc(b.state.IssueContexts, func(previous issueContextDigest) bool {
		return previous.SessionID == digest.SessionID
	})
	const retainedIssueContexts = 256
	if len(history) >= retainedIssueContexts {
		history = history[len(history)-retainedIssueContexts+1:]
	}
	b.state.IssueContexts = append(history, digest)
	key := r.replacementScope()
	if replacement, ok := b.state.SessionFallbacks[key]; ok && replacement.New == r.SessionID {
		replacement.Completed = true
		b.state.SessionFallbacks[key] = replacement
	}
}

func (b *Bridge) appendIssueComments(ctx context.Context, task *claimedTask, query string, out *strings.Builder) {
	taskAPI := *b.multica
	taskAPI.token = task.AuthToken
	var comments []struct {
		ID, Content string
		AuthorID    string  `json:"author_id"`
		DeletedAt   *string `json:"deleted_at"`
	}
	if err := taskAPI.call(ctx, http.MethodGet, "/api/issues/"+url.PathEscape(task.IssueID)+"/comments?"+query, nil, &comments); err != nil {
		out.WriteString("\nSome issue comments could not be loaded. Check the issue conversation for additional context.\n")
		return
	}
	for _, comment := range comments {
		if comment.ID == task.TriggerCommentID || comment.DeletedAt != nil || comment.Content == "" ||
			slices.ContainsFunc(task.CoalescedComments, func(c claimedComment) bool { return c.ID == comment.ID }) {
			continue
		}
		if strings.HasPrefix(query, "since=") && task.Agent != nil && comment.AuthorID == task.Agent.ID {
			continue
		}
		fmt.Fprintf(out, "\nIssue comment %s:\n%s\n", comment.ID, comment.Content)
	}
}
