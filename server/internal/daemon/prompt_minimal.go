package daemon

import (
	"fmt"
	"strings"
)

// WithMinimalBrief marks a turn of an agent whose runtime_config selects the
// minimal brief (runtime_brief_mode.go). On an issue turn the per-turn message
// then carries the task and nothing else: who wrote what, and the command that
// reads the issue. The reads the workflow requires, the reply cookbook and the
// run-scoped context blocks all belong to the full brief and are left out.
func WithMinimalBrief() PromptOption {
	return func(o *promptOpts) { o.minimalBrief = true }
}

// minimalPromptApplies reports whether this turn gets the minimal message.
// A turn the minimal message cannot carry faithfully keeps the standard one.
func minimalPromptApplies(task Task, opts promptOpts) bool {
	if !opts.minimalBrief || !minimalBriefCoversTask(task) {
		return false
	}
	// A wakeup is its own instruction block, not a comment or an assignment.
	if task.WakeupID != "" {
		return false
	}
	// An explicit skill selection rides the standard prompt's invocation path.
	if len(opts.chatSkillRefs) > 0 || opts.triggerCommentStripped || opts.memberAsksInCommand {
		return false
	}
	if task.TriggerCommentID != "" {
		// The server could not deliver the comment body, so there is no task
		// text to carry; the standard prompt hands over the reads instead.
		if strings.TrimSpace(task.TriggerCommentContent) == "" {
			return false
		}
		// An older server names the folded comments without their text.
		if len(task.CoalescedComments) == 0 && len(task.CoalescedCommentIDs) > 0 {
			return false
		}
	}
	return true
}

// buildMinimalIssuePrompt renders an issue turn as the task alone.
func buildMinimalIssuePrompt(task Task, opts promptOpts) string {
	var b strings.Builder
	issue := task.IssueIdentifier
	if issue == "" {
		issue = task.IssueID
	}
	if task.TriggerCommentID != "" {
		verb := "commented on"
		if task.PriorSessionID != "" && !task.PriorSessionResumeUnavailable && task.TriggerCommentEditedAt != "" {
			verb = "edited a comment on"
		}
		fmt.Fprintf(&b, "%s %s Multica issue %s:\n\n", minimalPromptAuthor(task.TriggerAuthorType, task.TriggerAuthorName), verb, issue)
		writeMinimalPromptComment(&b, task.triggerTypedByMember(), task.TriggerCommentContent)
		if len(task.CoalescedComments) > 0 {
			b.WriteString("Earlier comments this run also covers, oldest first:\n\n")
			for _, cc := range task.CoalescedComments {
				fmt.Fprintf(&b, "%s:\n\n", minimalPromptAuthor(cc.AuthorType, cc.AuthorName))
				writeMinimalPromptComment(&b, cc.typedByMember(), cc.Content)
			}
		}
	} else {
		fmt.Fprintf(&b, "You are assigned Multica issue %s.\n\n", issue)
		if note := strings.TrimSpace(task.HandoffNote); note != "" {
			b.WriteString("Handoff note from the assigner:\n\n")
			writeMinimalPromptQuote(&b, note)
		}
	}
	if task.TriggerCommentID == "" && len(task.FirstTurnIssue) > 0 {
		// The compact record is one line of JSON, so nothing in it can close
		// the fence.
		b.WriteString("The issue, as `multica issue get` prints it:\n\n```json\n")
		b.Write(task.FirstTurnIssue)
		b.WriteString("\n```\n")
	} else {
		fmt.Fprintf(&b, "Read the issue with `multica issue get %s --compact --output json`.\n", task.IssueID)
	}
	// What the daemon did to this turn's working tree is not something the
	// agent can find out for itself, and the daemon enforces it at delivery.
	blocks := buildSharedLocalDirectoryBlock(opts.sharedLocalDirectory) +
		buildWorktreeReplayConflictBlock(opts.worktreeReplayConflicts) +
		buildWorktreeBranchBlock(opts.worktreeBranch, opts.worktreeBase, opts.worktreeCommitsAllLeftovers)
	if blocks != "" {
		b.WriteString("\n")
		b.WriteString(blocks)
	}
	return b.String()
}

// minimalPromptAuthor names who wrote a comment.
func minimalPromptAuthor(authorType, name string) string {
	name = strings.TrimSpace(name)
	switch authorType {
	case "system":
		return "The platform"
	case "agent":
		if name == "" {
			return "Another agent"
		}
		return fmt.Sprintf("Another agent (%s)", name)
	default:
		return "A user"
	}
}

// writeMinimalPromptComment writes one comment: what a member typed as the
// user's own words, anything else as a quote.
func writeMinimalPromptComment(b *strings.Builder, typedByMember bool, text string) {
	if typedByMember {
		writeMemberComment(b, text)
		b.WriteString("\n")
		return
	}
	writeMinimalPromptQuote(b, text)
}

// writeMinimalPromptQuote writes text as a Markdown block quote, every line
// prefixed, so a multi-line comment cannot be read as part of the prompt.
func writeMinimalPromptQuote(b *strings.Builder, text string) {
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		b.WriteString(strings.TrimRight("> "+strings.TrimRight(line, "\r"), " "))
		b.WriteString("\n")
	}
	b.WriteString("\n")
}
