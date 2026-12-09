package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/redact"
)

const (
	// DelegatedFailureRecoveryMaxTaskAttempts is the bounded coordinator
	// recovery attempt count before automatic recovery stops and escalates.
	DelegatedFailureRecoveryMaxTaskAttempts = delegatedFailureRecoveryMaxTaskAttempts
	delegatedFailureDisplayErrorRunes       = 240
)

// DelegatedFailureContext carries display-safe metadata about a delegated task
// failure for timeline rows, exhaustion notices, and coordinator recovery chips.
// It is hydrated on demand and redacted for private cross-project targets.
type DelegatedFailureContext struct {
	FailedTaskID          string `json:"failed_task_id"`
	FailedAgentID         string `json:"failed_agent_id,omitempty"`
	FailedAgentName       string `json:"failed_agent_name,omitempty"`
	FailedIssueID         string `json:"failed_issue_id,omitempty"`
	FailedIssueIdentifier string `json:"failed_issue_identifier,omitempty"`
	CoordinatorAgentID    string `json:"coordinator_agent_id,omitempty"`
	CoordinatorAgentName  string `json:"coordinator_agent_name,omitempty"`
	FailureReason         string `json:"failure_reason,omitempty"`
	ErrorSummary          string `json:"error_summary,omitempty"`
	SameIssue             bool   `json:"same_issue"`
	MaxAttempts           int    `json:"max_attempts,omitempty"`
}

// IsDelegatedFailureExhaustionComment identifies the platform comment posted
// when bounded automatic recovery attempts for a delegated failure are spent.
func IsDelegatedFailureExhaustionComment(comment db.Comment) bool {
	return comment.AuthorType == "system" &&
		comment.Type == "system" &&
		comment.SourceTaskID.Valid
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

// DelegatedFailureDiagnosticSummary returns a concise, redacted single-line
// error summary suitable for UI hover tooltips, stripping trailing CLI stderr
// dumps that belong in the task transcript rather than the activity row.
func DelegatedFailureDiagnosticSummary(raw string) string {
	text := strings.TrimSpace(redact.Text(raw))
	if text == "" {
		return ""
	}
	// Strip trailing "; <tool> stderr: ..." diagnostic blobs while keeping the
	// leading structured error message.
	if idx := strings.Index(text, " stderr:"); idx > 0 {
		prefix := text[:idx]
		if semi := strings.LastIndex(prefix, ";"); semi > 0 {
			text = strings.TrimSpace(prefix[:semi])
		}
	}
	if nl := strings.IndexAny(text, "\r\n"); nl >= 0 {
		text = strings.TrimSpace(text[:nl])
	}
	return truncateForSummary(text, delegatedFailureDisplayErrorRunes)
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

// BuildDelegatedFailureContext resolves human-readable display metadata for a
// failed delegated task relative to the coordinator issue. When canSeeProject
// returns false for the failed issue's project (or when broadcastSafe is true
// and the failed task lives in a different private project), cross-project
// issue identifiers and error summaries are redacted so private project
// details never leak.
func BuildDelegatedFailureContext(
	ctx context.Context,
	q *db.Queries,
	coordinatorIssue db.Issue,
	failed db.AgentTaskQueue,
	coordinatorAgent *db.Agent,
	canSeeProject func(pgtype.UUID) bool,
	broadcastSafe bool,
	includeMaxAttempts bool,
) *DelegatedFailureContext {
	sameIssue := failed.IssueID.Valid && failed.IssueID == coordinatorIssue.ID
	info := &DelegatedFailureContext{
		FailedTaskID:  util.UUIDToString(failed.ID),
		FailedAgentID: util.UUIDToString(failed.AgentID),
		SameIssue:     sameIssue,
	}
	if includeMaxAttempts {
		info.MaxAttempts = delegatedFailureRecoveryMaxTaskAttempts
	}
	if failed.FailureReason.Valid && failed.FailureReason.String != "" {
		info.FailureReason = truncateForSummary(redact.Text(failed.FailureReason.String), triggerSummaryMaxLen)
	}
	if failed.AgentID.Valid {
		if a, err := q.GetAgent(ctx, failed.AgentID); err == nil {
			info.FailedAgentName = a.Name
		}
	}
	if coordinatorAgent != nil && coordinatorAgent.ID.Valid {
		info.CoordinatorAgentID = util.UUIDToString(coordinatorAgent.ID)
		info.CoordinatorAgentName = coordinatorAgent.Name
	}

	redactCrossIssue := false
	if !sameIssue && failed.IssueID.Valid {
		if failedIssue, err := q.GetIssue(ctx, failed.IssueID); err == nil && failedIssue.WorkspaceID == coordinatorIssue.WorkspaceID {
			crossProject := failedIssue.ProjectID != coordinatorIssue.ProjectID
			if canSeeProject != nil && !canSeeProject(failedIssue.ProjectID) {
				redactCrossIssue = true
			}
			if !redactCrossIssue && broadcastSafe && crossProject && failedIssue.ProjectID.Valid {
				if proj, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
					ID:          failedIssue.ProjectID,
					WorkspaceID: coordinatorIssue.WorkspaceID,
				}); err != nil || proj.Visibility == "private" {
					redactCrossIssue = true
				}
			}
			if !redactCrossIssue {
				info.FailedIssueID = util.UUIDToString(failedIssue.ID)
				if ws, err := q.GetWorkspace(ctx, failedIssue.WorkspaceID); err == nil {
					info.FailedIssueIdentifier = IssueIdentifier(ws.IssuePrefix, failedIssue.Number)
				}
			}
		} else {
			redactCrossIssue = true
		}
	}

	if !redactCrossIssue && failed.Error.Valid && failed.Error.String != "" {
		info.ErrorSummary = DelegatedFailureDiagnosticSummary(failed.Error.String)
	}
	return info
}

// ResolveDelegatedFailureCoordinator resolves the coordinator agent that
// receives recovery for a failed delegated task on coordinatorIssue.
func ResolveDelegatedFailureCoordinator(
	ctx context.Context,
	q *db.Queries,
	coordinatorIssue db.Issue,
	failed db.AgentTaskQueue,
) *db.Agent {
	if !failed.DelegatedFromTaskID.Valid {
		return nil
	}
	source, err := q.GetAgentTask(ctx, failed.DelegatedFromTaskID)
	if err != nil {
		return nil
	}
	coordinatorID := source.AgentID
	if leaderSquad := squadDirectHandoffLeader(ctx, q, coordinatorIssue, failed, source); leaderSquad != nil {
		coordinatorID = leaderSquad.LeaderID
	}
	agent, err := q.GetAgent(ctx, coordinatorID)
	if err != nil {
		return nil
	}
	return &agent
}

func delegatedFailureRecoveryContent(info *DelegatedFailureContext) string {
	failedName := ""
	coordName := ""
	issueIdent := ""
	if info != nil {
		failedName = strings.TrimSpace(info.FailedAgentName)
		coordName = strings.TrimSpace(info.CoordinatorAgentName)
		if !info.SameIssue {
			issueIdent = strings.TrimSpace(info.FailedIssueIdentifier)
		}
	}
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

func delegatedFailureRecoveryExhaustionContent(info *DelegatedFailureContext) string {
	failedName := ""
	coordName := ""
	issueIdent := ""
	if info != nil {
		failedName = strings.TrimSpace(info.FailedAgentName)
		coordName = strings.TrimSpace(info.CoordinatorAgentName)
		if !info.SameIssue {
			issueIdent = strings.TrimSpace(info.FailedIssueIdentifier)
		}
	}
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
