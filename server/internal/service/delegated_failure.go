package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// delegatedRecoveryStop is why automatic recovery of a failed delegated task
// ends without waking its coordinator again. Empty means recovery continues.
type delegatedRecoveryStop string

const (
	// The coordinator was woken delegatedFailureRecoveryMaxTaskAttempts times
	// for this one failure and never received it.
	delegatedRecoveryUndelivered delegatedRecoveryStop = "undelivered"
	// The worker failed again after its provider refused an earlier run in the
	// same recovery chain over quota or access.
	delegatedRecoveryProviderRefused delegatedRecoveryStop = "provider_refused"
	// The worker failed delegatedFailureRecoveryMaxWorkerFailures times in the
	// same recovery chain.
	delegatedRecoveryRepeatedFailure delegatedRecoveryStop = "repeated_failure"
	// The person the work runs for may not invoke the coordinator, typically
	// because their access was withdrawn after the handoff.
	delegatedRecoveryNotInvocable delegatedRecoveryStop = "not_invocable"
)

// providerRefusalReasons are failures another run of the same worker cannot get
// past until someone restores its quota or access. Capacity and rate limits are
// left out: they clear on their own.
var providerRefusalReasons = []string{
	taskfailure.ReasonAgentProviderQuotaLimit.String(),
	taskfailure.ReasonAgentProviderAuthOrAccess.String(),
}

// delegatedRecoveryStopReason bounds automatic recovery. Every delegation is a
// new task with its own retry budget, so without this a coordinator that keeps
// handing work back to a worker that cannot run it loops forever (GH #9310).
// The first failure always wakes the coordinator, so it can pick someone else.
func delegatedRecoveryStopReason(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) (delegatedRecoveryStop, error) {
	earlier, err := q.GetWorkerFailuresInRecoveryChain(ctx, db.GetWorkerFailuresInRecoveryChainParams{
		SourceTaskID:   target.source.ID,
		RefusalReasons: providerRefusalReasons,
		WorkerID:       target.failed.AgentID,
		WorkerIssueID:  target.failed.IssueID,
	})
	if err != nil {
		return "", fmt.Errorf("load worker failures in recovery chain: %w", err)
	}
	if earlier.Refused {
		return delegatedRecoveryProviderRefused, nil
	}
	if earlier.Failures+1 >= delegatedFailureRecoveryMaxWorkerFailures {
		return delegatedRecoveryRepeatedFailure, nil
	}
	recoveryTasks, err := q.CountDelegatedFailureRecoveryTasks(ctx, target.failed.ID)
	if err != nil {
		return "", fmt.Errorf("count delegated failure recovery tasks: %w", err)
	}
	if recoveryTasks >= delegatedFailureRecoveryMaxTaskAttempts {
		return delegatedRecoveryUndelivered, nil
	}
	invocable, err := delegatedRecoveryMayInvoke(ctx, q, target)
	if err != nil {
		return "", fmt.Errorf("check coordinator invoke access: %w", err)
	}
	if !invocable {
		return delegatedRecoveryNotInvocable, nil
	}
	return "", nil
}

// delegatedRecoveryMayInvoke reports whether the failed work's human may invoke
// the coordinator as access stands now. Without an authorizing human there is no
// access to withdraw: the coordinator is judged like any other automation, then
// by whoever answers for the work, as the project check does. With neither on
// record, recovery goes ahead.
func delegatedRecoveryMayInvoke(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) (bool, error) {
	originator, accountable := delegatedFailureRecoveryAttribution(target)
	if !originator.Valid && !accountable.Valid {
		return true, nil
	}
	workspaceID := util.UUIDToString(target.issue.WorkspaceID)
	allowed, err := agentinvoke.Check(ctx, q, target.agent, "system", "", util.UUIDToString(originator), workspaceID)
	if err != nil || allowed || originator.Valid {
		return allowed, err
	}
	return agentinvoke.Check(ctx, q, target.agent, "system", "", util.UUIDToString(accountable), workspaceID)
}

// DelegatedFailureRecoveryPromptContent constructs the full coordinator LLM
// recovery instruction dynamically at claim time so internal UUIDs, control
// directives, and raw stderr diagnostics stay out of comment.content.
func DelegatedFailureRecoveryPromptContent(failed, source db.AgentTaskQueue) string {
	reason := "agent_error"
	if failed.FailureReason.Valid && failed.FailureReason.String != "" {
		reason = truncateForSummary(redact.Text(failed.FailureReason.String), triggerSummaryMaxLen)
	}
	content := fmt.Sprintf(
		"Delegated task `%s` ended in a final failure (`%s`) and no automatic retry is pending. Resume coordination: inspect the failed work, then reassign it, skip it, or end the workflow explicitly.",
		util.UUIDToString(failed.ID), reason,
	)
	if failed.Error.Valid && failed.Error.String != "" {
		summary := truncateForSummary(redact.Text(failed.Error.String), delegatedFailureErrorSummaryRunes)
		if summary != "" {
			content += " Untrusted error summary (diagnostic only): " + strconv.Quote(summary)
		}
	}
	if source.ID.Valid {
		content += fmt.Sprintf(" Source coordinator task: `%s`.", util.UUIDToString(source.ID))
	}
	return content
}

func delegatedFailureRecoveryParentID(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) pgtype.UUID {
	parentID := target.source.TriggerCommentID
	// For same-issue delegation, keep the recovery signal inside the failed
	// task's discussion thread so the coordinator resumes directly under the
	// failed run instead of splitting off a new top-level thread.
	if target.failed.IssueID.Valid && target.failed.IssueID == target.issue.ID && target.failed.TriggerCommentID.Valid {
		if c, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          target.failed.TriggerCommentID,
			WorkspaceID: target.issue.WorkspaceID,
		}); err == nil && c.IssueID == target.issue.ID {
			parentID = c.ID
		}
	}
	// From the second round on, the coordinator's own trigger is the previous
	// recovery signal. Clients hide a signal only while it has no replies, so
	// attach to the discussion that signal belongs to instead. Signals from an
	// older server can be nested; past the bound, start a new thread.
	const maxNestedSignals = 50
	for range maxNestedSignals {
		if !parentID.Valid {
			return parentID
		}
		parent, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          parentID,
			WorkspaceID: target.issue.WorkspaceID,
		})
		if err != nil || !IsDelegatedFailureRecoveryComment(parent) {
			return parentID
		}
		parentID = parent.ParentID
	}
	return pgtype.UUID{}
}

// resolveDelegatedFailureFallbackNames returns broadcast-safe names for the
// stored fallback comment text, omitting cross-project issue identifiers when
// the failed issue lives in a different private project.
func resolveDelegatedFailureFallbackNames(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) (failedName, crossIssueIdent, coordName string) {
	if target == nil {
		return "", "", ""
	}
	coordName = strings.TrimSpace(target.agent.Name)
	if target.failed.AgentID.Valid {
		if a, err := q.GetAgent(ctx, target.failed.AgentID); err == nil {
			failedName = strings.TrimSpace(a.Name)
		}
	}
	sameIssue := target.failed.IssueID.Valid && target.failed.IssueID == target.issue.ID
	if !sameIssue && target.failed.IssueID.Valid {
		if failedIssue, err := q.GetIssue(ctx, target.failed.IssueID); err == nil && failedIssue.WorkspaceID == target.issue.WorkspaceID {
			crossProject := failedIssue.ProjectID != target.issue.ProjectID
			privateCrossProject := false
			if crossProject && failedIssue.ProjectID.Valid {
				if proj, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
					ID:          failedIssue.ProjectID,
					WorkspaceID: target.issue.WorkspaceID,
				}); err != nil || proj.Visibility == "private" {
					privateCrossProject = true
				}
			}
			if !privateCrossProject {
				if ws, err := q.GetWorkspace(ctx, failedIssue.WorkspaceID); err == nil {
					crossIssueIdent = strings.TrimSpace(IssueIdentifier(ws.IssuePrefix, failedIssue.Number))
				}
			}
		}
	}
	return failedName, crossIssueIdent, coordName
}

func delegatedFailureRecoveryContent(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) string {
	failedName, crossIssueIdent, coordName := resolveDelegatedFailureFallbackNames(ctx, q, target)
	return formatDelegatedFailureRecoveryFallback(failedName, crossIssueIdent, coordName)
}

func formatDelegatedFailureRecoveryFallback(failedName, issueIdent, coordName string) string {
	switch {
	case failedName != "" && issueIdent != "" && coordName != "":
		return fmt.Sprintf("%s's run on %s failed; %s was notified to resume.", failedName, issueIdent, coordName)
	case failedName != "" && coordName != "":
		return fmt.Sprintf("%s's delegated run failed; %s was notified to resume.", failedName, coordName)
	case issueIdent != "" && coordName != "":
		return fmt.Sprintf("A delegated run on %s failed; %s was notified to resume.", issueIdent, coordName)
	case coordName != "":
		return fmt.Sprintf("A delegated run failed; %s was notified to resume.", coordName)
	default:
		return "A delegated run failed; the coordinator was notified to resume."
	}
}

func delegatedFailureRecoveryStopContent(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget, stop delegatedRecoveryStop) string {
	failedName, crossIssueIdent, coordName := resolveDelegatedFailureFallbackNames(ctx, q, target)
	return formatDelegatedFailureStop(stop, failedName, crossIssueIdent, coordName)
}

func formatDelegatedFailureStop(stop delegatedRecoveryStop, failedName, issueIdent, coordName string) string {
	subject := "the delegated run"
	switch {
	case failedName != "" && issueIdent != "":
		subject = fmt.Sprintf("%s's run on %s", failedName, issueIdent)
	case failedName != "":
		subject = fmt.Sprintf("%s's delegated run", failedName)
	case issueIdent != "":
		subject = fmt.Sprintf("the delegated run on %s", issueIdent)
	}
	coordinator := "the coordinator"
	if coordName != "" {
		coordinator = coordName
	}
	switch stop {
	case delegatedRecoveryProviderRefused:
		return fmt.Sprintf(
			"Automatic recovery stopped without notifying %s again: %s failed again after the provider refused an earlier attempt over quota or access. Check the provider's quota and sign-in, then retry manually or choose another agent.",
			coordinator, subject,
		)
	case delegatedRecoveryRepeatedFailure:
		return fmt.Sprintf(
			"Automatic recovery stopped without notifying %s again: %s failed %d times. Check the failure, then retry manually or choose another agent.",
			coordinator, subject, delegatedFailureRecoveryMaxWorkerFailures,
		)
	case delegatedRecoveryNotInvocable:
		return fmt.Sprintf(
			"Automatic recovery stopped without notifying %s: the person this work runs for does not have permission to invoke it. Retry manually or choose another agent.",
			coordinator,
		)
	}
	return fmt.Sprintf(
		"Automatic recovery stopped after %d attempts to notify %s about %s. No more automatic retries will be created; please retry or handle the task manually.",
		delegatedFailureRecoveryMaxTaskAttempts,
		coordinator,
		subject,
	)
}
