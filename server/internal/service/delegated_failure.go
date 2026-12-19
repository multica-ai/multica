package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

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
	// For same-issue delegation, keep the recovery signal inside the failed
	// task's discussion thread so the coordinator resumes directly under the
	// failed run instead of splitting off a new top-level thread.
	if target.failed.IssueID.Valid && target.failed.IssueID == target.issue.ID && target.failed.TriggerCommentID.Valid {
		if c, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          target.failed.TriggerCommentID,
			WorkspaceID: target.issue.WorkspaceID,
		}); err == nil && c.IssueID == target.issue.ID {
			return c.ID
		}
	}
	return target.source.TriggerCommentID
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

// Pending recovery notices can predate the server-side classifier upgrade.
func providerRefusedRun(failed *db.AgentTaskQueue) bool {
	reason := failed.FailureReason.String
	if !failed.FailureReason.Valid {
		reason = ""
	}
	if failed.Error.Valid {
		if reason == "" {
			reason = taskfailure.Classify(failed.Error.String).String()
		}
		reason = taskfailure.NormalizeDaemonReason(reason, failed.Error.String).String()
	}
	switch taskfailure.Reason(reason) {
	case taskfailure.ReasonAgentProviderQuotaLimit, taskfailure.ReasonAgentProviderCapacityOrRateLimit, taskfailure.ReasonAgentProviderAuthOrAccess:
		return true
	}
	return false
}

type delegatedStopReason string

const (
	stopProviderRefusal delegatedStopReason = "provider_refusal"
	stopRepeatedFailure delegatedStopReason = "repeated_failure"
)

func delegatedRecoveryStopReason(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) (delegatedStopReason, error) {
	if providerRefusedRun(&target.failed) {
		return stopProviderRefusal, nil
	}
	source := &target.source
	if !source.TriggerEvidenceKind.Valid || source.TriggerEvidenceKind.String != string(attribution.EvidenceDelegatedFailure) ||
		!source.DelegatedFromTaskID.Valid || source.TriggerEvidenceRefID != source.DelegatedFromTaskID {
		return "", nil
	}
	// The current failure plus two prior failures close this automatic chain.
	repeated, err := q.HasRepeatedDelegatedFailures(ctx, db.HasRepeatedDelegatedFailuresParams{
		PreviousID: source.DelegatedFromTaskID, WorkerID: target.failed.AgentID, WorkerIssueID: target.failed.IssueID,
		CoordinatorID: source.AgentID, CoordinatorIssueID: source.IssueID,
	})
	if err != nil || !repeated {
		return "", err
	}
	return stopRepeatedFailure, nil
}

func delegatedFailureRecoveryContent(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) string {
	failedName, crossIssueIdent, coordName := resolveDelegatedFailureFallbackNames(ctx, q, target)
	if target.stopReason != "" {
		if failedName == "" {
			failedName = "The delegated agent"
		}
		if target.stopReason == stopRepeatedFailure {
			return fmt.Sprintf("%s failed three consecutive times. Automatic recovery stopped. Check the task before retrying or choose another agent.", failedName)
		}
		return fmt.Sprintf("%s could not run. Automatic recovery stopped. Check provider access and quota before retrying or choose another agent.", failedName)
	}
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

func delegatedFailureRecoveryExhaustionContent(ctx context.Context, q *db.Queries, target *delegatedFailureRecoveryTarget) string {
	failedName, crossIssueIdent, coordName := resolveDelegatedFailureFallbackNames(ctx, q, target)
	return formatDelegatedFailureExhaustionFallback(failedName, crossIssueIdent, coordName)
}

func formatDelegatedFailureExhaustionFallback(failedName, issueIdent, coordName string) string {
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
	return fmt.Sprintf(
		"Automatic recovery stopped after %d attempts to notify %s about %s. No more automatic retries will be created; please retry or handle the task manually.",
		delegatedFailureRecoveryMaxTaskAttempts,
		coordinator,
		subject,
	)
}
