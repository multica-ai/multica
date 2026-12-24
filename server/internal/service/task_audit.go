package service

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Origins recorded in details.origin of agent.invoked audit rows. Each names
// the enqueue path that inserted the task; keep the values stable, audit
// readers filter on them.
const (
	auditOriginIssueAssign       = "issue_assign"
	auditOriginComment           = "comment"
	auditOriginMention           = "mention"
	auditOriginSquadLeader       = "squad_leader"
	auditOriginRerun             = "rerun"
	auditOriginChannelDeferred   = "channel_deferred"
	auditOriginDirectHandoff     = "direct_handoff"
	auditOriginSquadHandoff      = "squad_handoff"
	auditOriginQuickCreate       = "quick_create"
	auditOriginManualRetry       = "manual_retry"
	auditOriginRetry             = "retry"
	auditOriginChat              = "chat"
	auditOriginChatWakeup        = "chat_wakeup"
	auditOriginChatSupplement    = "chat_supplement"
	auditOriginIssueWakeup       = "issue_wakeup"
	auditOriginSystemWakeup      = "system_wakeup"
	auditOriginAutopilot         = "autopilot"
	auditOriginDocComment        = "doc_comment"
	auditOriginReassign          = "reassign"
	auditOriginAppDecision       = "app_decision"
	auditOriginDelegatedRecovery = "delegated_failure_recovery"
)

// recordAgentInvoked writes the agent.invoked security audit row for a task
// that was just inserted. Every Create*Task call must be followed by this call
// in the same function or closure, with the same q, so the audit row commits
// or rolls back together with the task; an error must abort the enqueue.
// TestEveryTaskInsertRecordsAgentInvoked enforces the call.
func recordAgentInvoked(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, origin string) error {
	if err := securityaudit.RecordAgentInvoked(ctx, q, task, origin); err != nil {
		return fmt.Errorf("record agent invoked: %w", err)
	}
	return nil
}

// issueRunAuditOrigin names the path of an issue run from what started it.
func issueRunAuditOrigin(triggerCommentID, rerunOfTaskID pgtype.UUID, fallback string) string {
	switch {
	case rerunOfTaskID.Valid:
		return auditOriginRerun
	case triggerCommentID.Valid:
		return auditOriginComment
	default:
		return fallback
	}
}
