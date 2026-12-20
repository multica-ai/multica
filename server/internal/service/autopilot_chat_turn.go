package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dispatch"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// dispatchChatTurn executes an autopilot whose execution_mode is "chat_turn",
// delivering a scheduled or webhook check-in directly into the target Project's
// main chat session (or an explicit target_chat_session_id). It reuses the
// wakeup-backed silent check-in path so quiet checks leave zero noise in chat.
func (s *AutopilotService) dispatchChatTurn(
	ctx context.Context,
	ap db.Autopilot,
	run *db.AutopilotRun,
	actorUserID pgtype.UUID,
) error {
	targetChatID := ap.TargetChatSessionID
	if !targetChatID.Valid && ap.ProjectID.Valid {
		project, err := s.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID:          ap.ProjectID,
			WorkspaceID: ap.WorkspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return &errDispatchSkipped{reason: formatAdmissionReason(ap, "target project no longer exists"), code: dispatch.ReasonTargetUnavailable}
			}
			return fmt.Errorf("load target project for chat_turn: %w", err)
		}
		if project.ArchivedAt.Valid || !project.ChatSessionID.Valid {
			return &errDispatchSkipped{reason: formatAdmissionReason(ap, "target project has no active main chat"), code: dispatch.ReasonTargetUnavailable}
		}
		targetChatID = project.ChatSessionID
	}
	if !targetChatID.Valid {
		return &errDispatchSkipped{reason: formatAdmissionReason(ap, "chat_turn requires a target_chat_session_id or project with a Lead Agent chat"), code: dispatch.ReasonTargetUnavailable}
	}

	session, err := s.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{
		ID:          targetChatID,
		WorkspaceID: ap.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &errDispatchSkipped{reason: formatAdmissionReason(ap, "target chat session no longer exists"), code: dispatch.ReasonTargetUnavailable}
		}
		return fmt.Errorf("load target chat session: %w", err)
	}
	if session.Status != "active" {
		return &errDispatchSkipped{reason: formatAdmissionReason(ap, "target chat session is archived"), code: dispatch.ReasonTargetUnavailable}
	}

	agent, err := s.Queries.GetAgent(ctx, session.AgentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &errDispatchSkipped{reason: formatAdmissionReason(ap, "chat session agent no longer exists"), code: dispatch.ReasonTargetUnavailable}
		}
		return fmt.Errorf("load chat session agent: %w", err)
	}
	verdict, err := AgentReadiness(ctx, s.runtimeLookup(), agent)
	if err != nil {
		return fmt.Errorf("check agent readiness: %w", err)
	}
	if !verdict.Ready() {
		return &errDispatchSkipped{reason: formatAdmissionReason(ap, verdict.Detail), code: verdict.Reason}
	}

	requesterID := actorUserID
	if !requesterID.Valid {
		requesterID = ResolveAutopilotTriggerPrincipal(ctx, s.Queries, run.TriggerID, ap.ID, ap.WorkspaceID)
	}
	if !requesterID.Valid {
		requesterID = session.CreatorID
	}

	var b strings.Builder
	fmt.Fprintf(&b, "[Scheduled Project Check-In: %s]\n", ap.Title)
	if desc := strings.TrimSpace(ap.Description.String); desc != "" {
		b.WriteString(desc)
		b.WriteString("\n")
	}
	b.WriteString("\nInstructions: If there are meaningful updates, anomalies, or blockers, post a concise digest in this Project chat. If everything is healthy with nothing new to report, end silently via `multica chat wakeup checkin` so the chat stays quiet.")

	tx, err := s.TaskSvc.TxStarter.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin chat_turn tx: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := s.Queries.WithTx(tx)

	task, err := s.TaskSvc.EnqueueAutomatedChatTurnTx(ctx, qtx, AutomatedChatTurnParams{
		ChatSessionID:  session.ID,
		RequesterID:    requesterID,
		Content:        b.String(),
		AutopilotRunID: run.ID,
		Priority:       0,
	})
	if err != nil {
		return err
	}
	if _, err := qtx.UpdateAutopilotRunRunning(ctx, db.UpdateAutopilotRunRunningParams{
		ID:     run.ID,
		TaskID: task.ID,
	}); err != nil {
		return fmt.Errorf("link chat_turn task to autopilot run: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit chat_turn tx: %w", err)
	}
	run.TaskID = task.ID
	run.Status = "running"
	s.TaskSvc.FinalizeAutomatedChatTurnEnqueue(ctx, task)
	return nil
}
