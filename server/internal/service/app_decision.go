package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// EnqueueAppDecisionRun resumes an agent on an issue after a person decided
// on one of its app requests. The decision rides in the handoff note. A run
// of the agent that is still waiting to start for the same person takes the
// note along instead of a second run being queued.
func (s *TaskService) EnqueueAppDecisionRun(ctx context.Context, issueID, agentID, actorID, requestID pgtype.UUID, note string) error {
	issue, err := s.Queries.GetIssue(ctx, issueID)
	if err != nil {
		return fmt.Errorf("load issue: %w", err)
	}
	agent, err := s.Queries.GetAgent(ctx, agentID)
	if err != nil {
		return fmt.Errorf("load agent: %w", err)
	}
	if agent.ArchivedAt.Valid {
		return ErrChatTaskAgentArchived
	}
	if !agent.RuntimeID.Valid {
		return ErrChatTaskAgentNoRuntime
	}
	if err := s.guardRunProjectAccess(ctx, issue, agent, actorID, actorID); err != nil {
		return err
	}
	waiting, err := s.Queries.FindWaitingIssueRun(ctx, db.FindWaitingIssueRunParams{IssueID: issueID, AgentID: agentID, OriginatorUserID: actorID})
	if err == nil {
		folded, err := s.Queries.AppendQueuedTaskHandoffNote(ctx, db.AppendQueuedTaskHandoffNoteParams{ID: waiting, Note: note})
		if err != nil {
			return fmt.Errorf("fold decision into waiting run: %w", err)
		}
		if folded > 0 {
			return nil
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("find waiting run: %w", err)
	}
	if err := guardIssueNotInTriage(ctx, s.Queries, issue.ID, OriginDerived); err != nil {
		return err
	}
	overlay, err := s.buildRuntimeMCPOverlay(ctx, actorID, agent)
	if err != nil {
		return err
	}
	cand, fbReason := s.ResolveEnqueueCandidate(ctx, s.Queries, agent)
	task, err := s.Queries.CreateWakeupTask(ctx, db.CreateWakeupTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              agent.ID,
		RuntimeID:            cand.RuntimeID,
		Model:                pgtype.Text{String: cand.Model, Valid: cand.Index > 0 && cand.Model != ""},
		ThinkingLevel:        pgtype.Text{String: cand.ThinkingLevel, Valid: cand.Index > 0 && cand.ThinkingLevel != ""},
		ServiceTier:          pgtype.Text{String: cand.ServiceTier, Valid: cand.Index > 0 && cand.ServiceTier != ""},
		FallbackIndex:        pgtype.Int4{Int32: cand.Index, Valid: true},
		FallbackReason:       pgtype.Text{String: fbReason, Valid: fbReason != ""},
		IssueID:              issue.ID,
		Priority:             priorityToInt(issue.Priority),
		TriggerSummary:       pgtype.Text{String: "App request decided", Valid: true},
		HandoffNote:          pgtype.Text{String: note, Valid: true},
		OriginatorUserID:     actorID,
		AccountableUserID:    actorID,
		OriginatorSource:     pgtype.Text{String: string(attribution.SourceDirectHuman), Valid: true},
		TriggerEvidenceKind:  pgtype.Text{String: "app_action_request", Valid: true},
		TriggerEvidenceRefID: requestID,
		RuntimeMcpOverlay:    overlay.Overlay,
		RuntimeConnectedApps: overlay.ConnectedApps,
	})
	if err != nil {
		return fmt.Errorf("create decision run: %w", err)
	}
	s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
	s.NotifyTaskEnqueued(ctx, task)
	return nil
}
