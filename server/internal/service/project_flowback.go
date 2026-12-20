package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	// ProjectFlowbackMaxDepth caps un-interrupted automated causal hops
	// (Project chat -> child issue -> Project chat -> child issue -> ...).
	// A human message naturally has depth 0 and resets the chain.
	ProjectFlowbackMaxDepth = 2
	// ProjectFlowbackHourlyLimit caps automated flowback turns per Project per
	// rolling hour; exceeding it degrades to a passive chat notice (zero LLM cost).
	ProjectFlowbackHourlyLimit = 12
	projectFlowbackBatchLimit  = 50
)

// ProjectFlowbackService coordinates child-issue status auto-flowback into a
// Project workbench's 1:1 Lead Agent chat, with four production guardrails:
//   1. Self-suppression when the Project's own main chat task made the change.
//   2. Batch coalescing while a turn is already active (or multiple issues settle).
//   3. Causal loop depth breaker (max 2 hops) + per-project hourly turn cap (12/h).
//   4. Silent check-in support via wakeup-backed automated chat turns.
type ProjectFlowbackService struct {
	Queries      *db.Queries
	TxStarter    TxStarter
	TaskSvc      *TaskService
	Bus          *events.Bus
	FeatureFlags *featureflag.Service
}

type flowbackTaskContext struct {
	ProjectFlowbackDepth int      `json:"project_flowback_depth,omitempty"`
	ProjectID            string   `json:"project_id,omitempty"`
	IssueIDs             []string `json:"issue_ids,omitempty"`
}

// ShouldFlowbackStatus reports whether transitioning an issue from oldStatus to
// newStatus warrants automatic flowback to the parent Project's Lead Agent chat.
func (s *ProjectFlowbackService) ShouldFlowbackStatus(
	ctx context.Context,
	workspaceID pgtype.UUID,
	oldStatus, newStatus string,
) (bool, error) {
	if oldStatus == newStatus || newStatus == "" {
		return false, nil
	}
	if newStatus == issuestatus.InReview || newStatus == issuestatus.Blocked {
		return true, nil
	}
	cat, err := issuestatus.CategoryWithError(ctx, s.Queries, workspaceID, newStatus)
	if err != nil {
		return false, err
	}
	if cat == issuestatus.CategoryDone {
		// Only flow back when entering done (not done -> done).
		if oldStatus != "" {
			oldCat, oldErr := issuestatus.CategoryWithError(ctx, s.Queries, workspaceID, oldStatus)
			if oldErr == nil && oldCat == issuestatus.CategoryDone {
				return false, nil
			}
		}
		return true, nil
	}
	// Custom non-built-in status that parks agents waiting for human action
	// (such as awaiting_decision).
	if !issuestatus.IsBuiltIn(newStatus) {
		parked, err := issuestatus.IsParkedWithError(ctx, s.Queries, workspaceID, newStatus)
		if err != nil {
			return false, err
		}
		return parked, nil
	}
	return false, nil
}

// HandleIssueStatusChanged records a qualifying child-issue transition and
// attempts immediate coalesced dispatch to the Project's Lead Agent chat.
func (s *ProjectFlowbackService) HandleIssueStatusChanged(
	ctx context.Context,
	issue db.Issue,
	oldStatus, newStatus, actorType string,
	actorID, sourceTaskID pgtype.UUID,
) error {
	if !issue.ProjectID.Valid {
		return nil
	}
	wsID := util.UUIDToString(issue.WorkspaceID)
	evalCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{WorkspaceID: wsID})
	if !featureflags.ProjectWorkbenchV0Enabled(evalCtx, s.FeatureFlags) {
		return nil
	}

	qualifies, err := s.ShouldFlowbackStatus(ctx, issue.WorkspaceID, oldStatus, newStatus)
	if err != nil || !qualifies {
		return err
	}

	project, err := s.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
		ID:          issue.ProjectID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if !project.ChatSessionID.Valid || !project.LeadAgentID.Valid || project.ArchivedAt.Valid {
		return nil
	}

	// Guardrail 1: Self-suppression — if the status update was performed by a
	// task running inside this Project's own main chat, never wake itself.
	depth := int32(0)
	if sourceTaskID.Valid {
		srcTask, taskErr := s.Queries.GetAgentTask(ctx, sourceTaskID)
		if taskErr == nil {
			if srcTask.ChatSessionID.Valid && srcTask.ChatSessionID == project.ChatSessionID {
				return nil
			}
			var meta flowbackTaskContext
			if len(srcTask.Context) > 0 && json.Unmarshal(srcTask.Context, &meta) == nil {
				depth = int32(meta.ProjectFlowbackDepth)
			}
		}
	}

	identifier := fmt.Sprintf("#%d", issue.Number)
	if ws, wsErr := s.Queries.GetWorkspace(ctx, issue.WorkspaceID); wsErr == nil && ws.IssuePrefix != "" {
		identifier = fmt.Sprintf("%s-%d", ws.IssuePrefix, issue.Number)
	}

	if _, err := s.Queries.InsertProjectFlowbackEvent(ctx, db.InsertProjectFlowbackEventParams{
		WorkspaceID:     issue.WorkspaceID,
		ProjectID:       project.ID,
		IssueID:         issue.ID,
		IssueIdentifier: identifier,
		IssueTitle:      issue.Title,
		OldStatus:       oldStatus,
		NewStatus:       newStatus,
		ActorType:       actorType,
		ActorID:         actorID,
		SourceTaskID:    sourceTaskID,
		FlowbackDepth:   depth,
	}); err != nil {
		return fmt.Errorf("insert project flowback event: %w", err)
	}

	return s.ProcessProjectFlowback(ctx, project.ID, project.WorkspaceID)
}

// ProcessProjectFlowback drains all pending flowback events for a Project into
// at most one coalesced automated chat turn (or a passive notice when loop or
// rate-limit guardrails trip). If a turn is already active in the Project chat,
// events stay pending and drain together once that turn completes.
func (s *ProjectFlowbackService) ProcessProjectFlowback(
	ctx context.Context,
	projectID, workspaceID pgtype.UUID,
) error {
	project, err := s.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
		ID:          projectID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if !project.ChatSessionID.Valid || !project.LeadAgentID.Valid || project.ArchivedAt.Valid {
		return nil
	}

	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin flowback tx: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := s.Queries.WithTx(tx)

	session, err := qtx.LockChatSessionForEnqueue(ctx, project.ChatSessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lock project chat for flowback: %w", err)
	}
	if session.Status != "active" {
		return nil
	}

	pending, err := qtx.ListPendingProjectFlowbackEvents(ctx, db.ListPendingProjectFlowbackEventsParams{
		ProjectID: project.ID,
		Limit:     projectFlowbackBatchLimit,
	})
	if err != nil || len(pending) == 0 {
		return err
	}

	// Guardrail 2: Coalesce while a turn is already running in this Project chat.
	hasActive, err := qtx.HasActiveChatTaskInSession(ctx, session.ID)
	if err != nil {
		return fmt.Errorf("check active chat task: %w", err)
	}
	if hasActive {
		return nil
	}

	eventIDs := make([]pgtype.UUID, len(pending))
	issueIDs := make([]string, 0, len(pending))
	maxDepth := int32(0)
	for i, ev := range pending {
		eventIDs[i] = ev.ID
		issueIDs = append(issueIDs, util.UUIDToString(ev.IssueID))
		if ev.FlowbackDepth > maxDepth {
			maxDepth = ev.FlowbackDepth
		}
	}

	// Guardrail 3a: Causal loop circuit breaker.
	if maxDepth >= ProjectFlowbackMaxDepth {
		return s.commitPassiveNoticeTx(ctx, tx, qtx, project, session, eventIDs, pending,
			"Auto-flowback paused to prevent an automated loop. Recent issue updates:")
	}

	// Guardrail 3b: Per-project hourly rate cap.
	recentCount, err := qtx.CountRecentProjectFlowbackTasks(ctx, db.CountRecentProjectFlowbackTasksParams{
		ProjectID:   project.ID,
		ProcessedAt: pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true},
	})
	if err != nil {
		return fmt.Errorf("count recent flowback tasks: %w", err)
	}
	if recentCount >= ProjectFlowbackHourlyLimit {
		return s.commitPassiveNoticeTx(ctx, tx, qtx, project, session, eventIDs, pending,
			fmt.Sprintf("Auto-flowback reached the hourly limit (%d/hr). Recording status updates without waking the Lead Agent:", ProjectFlowbackHourlyLimit))
	}

	ctxJSON, _ := json.Marshal(flowbackTaskContext{
		ProjectFlowbackDepth: int(maxDepth + 1),
		ProjectID:            util.UUIDToString(project.ID),
		IssueIDs:             issueIDs,
	})
	prompt := formatProjectFlowbackPrompt(project, pending)

	task, err := s.TaskSvc.EnqueueAutomatedChatTurnTx(ctx, qtx, AutomatedChatTurnParams{
		ChatSessionID: session.ID,
		RequesterID:   session.CreatorID,
		Content:       prompt,
		TaskContext:   ctxJSON,
		Priority:      1,
	})
	if err != nil {
		// If agent/runtime is temporarily unavailable, degrade cleanly to a passive notice.
		slog.Warn("project flowback: automated chat turn skipped; recording passive notice",
			"project_id", util.UUIDToString(project.ID), "error", err)
		return s.commitPassiveNoticeTx(ctx, tx, qtx, project, session, eventIDs, pending,
			"Child issue updates (Lead Agent currently unavailable):")
	}

	if err := qtx.MarkProjectFlowbackEventsProcessed(ctx, db.MarkProjectFlowbackEventsProcessedParams{
		EventIds: eventIDs,
		TaskID:   task.ID,
	}); err != nil {
		return fmt.Errorf("mark flowback processed: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit flowback tx: %w", err)
	}
	s.TaskSvc.FinalizeAutomatedChatTurnEnqueue(ctx, task)
	return nil
}

func (s *ProjectFlowbackService) commitPassiveNoticeTx(
	ctx context.Context,
	tx pgx.Tx,
	qtx *db.Queries,
	project db.Project,
	session db.ChatSession,
	eventIDs []pgtype.UUID,
	pending []db.ProjectFlowbackEvent,
	header string,
) error {
	var b strings.Builder
	b.WriteString(header)
	for _, ev := range pending {
		fmt.Fprintf(&b, "\n- [%s](mention://issue/%s) %s (%s -> %s)",
			ev.IssueIdentifier, util.UUIDToString(ev.IssueID), ev.IssueTitle, ev.OldStatus, ev.NewStatus)
	}
	msg, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ChatSessionID: session.ID,
		Role:          "assistant",
		Content:       b.String(),
		MessageKind:   pgtype.Text{String: protocol.ChatMessageKindProjectNotice, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("create passive flowback notice: %w", err)
	}
	if err := qtx.MarkProjectFlowbackEventsProcessed(ctx, db.MarkProjectFlowbackEventsProcessedParams{
		EventIds: eventIDs,
		TaskID:   pgtype.UUID{Valid: false},
	}); err != nil {
		return fmt.Errorf("mark passive flowback processed: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit passive flowback tx: %w", err)
	}
	if s.Bus != nil {
		wsID := util.UUIDToString(project.WorkspaceID)
		ownerID := util.UUIDToString(session.CreatorID)
		sessID := util.UUIDToString(session.ID)
		s.Bus.Publish(events.Event{
			Type:               protocol.EventChatMessage,
			WorkspaceID:        wsID,
			ActorType:          "agent",
			ActorID:            ownerID,
			ChatSessionID:      sessID,
			ChatSessionOwnerID: ownerID,
			Payload: map[string]any{
				"chat_session_id": sessID,
				"message": map[string]any{
					"id":              util.UUIDToString(msg.ID),
					"chat_session_id": sessID,
					"role":            msg.Role,
					"content":         msg.Content,
					"message_kind":    protocol.ChatMessageKindProjectNotice,
					"created_at":      msg.CreatedAt.Time.UTC().Format(time.RFC3339),
				},
			},
		})
	}
	return nil
}

// SweepPending drains any flowback events that were deferred while a turn was
// running in a Project's main chat.
func (s *ProjectFlowbackService) SweepPending(ctx context.Context) {
	projectIDs, err := s.Queries.ListProjectsWithPendingFlowback(ctx, 50)
	if err != nil || len(projectIDs) == 0 {
		return
	}
	for _, pid := range projectIDs {
		// Look up workspace via the first pending row.
		pending, err := s.Queries.ListPendingProjectFlowbackEvents(ctx, db.ListPendingProjectFlowbackEventsParams{
			ProjectID: pid,
			Limit:     1,
		})
		if err != nil || len(pending) == 0 {
			continue
		}
		if err := s.ProcessProjectFlowback(ctx, pid, pending[0].WorkspaceID); err != nil {
			slog.Warn("project flowback sweep failed", "project_id", util.UUIDToString(pid), "error", err)
		}
	}
}

func formatProjectFlowbackPrompt(project db.Project, pending []db.ProjectFlowbackEvent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Project Auto-Flowback for %q]\n", project.Title)
	b.WriteString("The following child issue(s) in this Project changed status:\n")
	for _, ev := range pending {
		fmt.Fprintf(&b, "- [%s](mention://issue/%s) %s: %s -> %s\n",
			ev.IssueIdentifier, util.UUIDToString(ev.IssueID), ev.IssueTitle, ev.OldStatus, ev.NewStatus)
	}
	b.WriteString("\nInstructions:\n")
	b.WriteString("1. Inspect the updated issue(s) if needed (`multica issue get <id>` / latest comments) to understand the concrete outcome or blocker.\n")
	b.WriteString("2. Reply concisely in this Project chat with: (a) a crisp summary of the result/blocker linking each issue via `[IDENTIFIER](mention://issue/<id>)`, and (b) your recommended next step (e.g., whether to create a follow-up issue or update the Project Overview).\n")
	b.WriteString("3. If nothing actually requires user attention, end silently with `multica chat wakeup checkin` (or leave no noisy reply).\n")
	return b.String()
}
