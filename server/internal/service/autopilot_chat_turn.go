package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type resolvedChatTurnTarget struct {
	project   db.Project
	session   db.ChatSession
	leadAgent db.Agent
	principal pgtype.UUID
}

// resolveChatTurnTarget verifies every rollout, target-binding, readiness,
// invocation, and private-project invariant for an autopilot whose
// execution_mode is "chat_turn":
//  1. Project workbench must be enabled (`new_project` or `multica_v1`).
//  2. The autopilot must target a non-archived project with an active main chat
//     session (`is_project_main = true`, matching `project.chat_session_id` and
//     `session.project_id = project.id`); ordinary chat sessions are rejected.
//  3. Readiness, invocation authorization, and private-project visibility are
//     checked against the project's ACTUAL current Lead Agent (`session.agent_id`)
//     and the resolved human principal (never falling back to session.creator_id).
func (s *AutopilotService) resolveChatTurnTarget(
	ctx context.Context,
	ap db.Autopilot,
	actorUserID pgtype.UUID,
	triggerID pgtype.UUID,
) (resolvedChatTurnTarget, *errDispatchSkipped, error) {
	var out resolvedChatTurnTarget

	wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		WorkspaceID: util.UUIDToString(ap.WorkspaceID),
	})
	var ff *featureflag.Service
	if s.TaskSvc != nil {
		ff = s.TaskSvc.FeatureFlags
	}
	if !featureflags.ProjectWorkbenchEnabled(wsCtx, ff) {
		return out, &errDispatchSkipped{
			reason: "project workbench is not enabled for this workspace",
			code:   dispatch.ReasonTargetUnavailable,
		}, nil
	}

	if !ap.ProjectID.Valid {
		return out, &errDispatchSkipped{
			reason: formatAdmissionReason(ap, "chat_turn requires a project with an active Lead Agent main chat"),
			code:   dispatch.ReasonTargetUnavailable,
		}, nil
	}

	project, err := s.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
		ID:          ap.ProjectID,
		WorkspaceID: ap.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, &errDispatchSkipped{
				reason: formatAdmissionReason(ap, "target project no longer exists"),
				code:   dispatch.ReasonTargetUnavailable,
			}, nil
		}
		return out, nil, fmt.Errorf("load target project for chat_turn: %w", err)
	}
	if ap.TargetChatSessionID.Valid {
		chat, err := ProjectChatForSession(ctx, s.Queries, project, ap.TargetChatSessionID)
		if err != nil {
			return out, nil, fmt.Errorf("resolve project chat for chat_turn: %w", err)
		}
		project = chat.Project
	}
	if project.ArchivedAt.Valid || !project.ChatSessionID.Valid || !project.LeadAgentID.Valid {
		return out, &errDispatchSkipped{
			reason: formatAdmissionReason(ap, "target project has no active main chat"),
			code:   dispatch.ReasonTargetUnavailable,
		}, nil
	}
	if ap.TargetChatSessionID.Valid && ap.TargetChatSessionID != project.ChatSessionID {
		return out, &errDispatchSkipped{
			reason: formatAdmissionReason(ap, "target_chat_session_id does not match the project's main chat session"),
			code:   dispatch.ReasonTargetUnavailable,
		}, nil
	}

	session, err := s.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{
		ID:          project.ChatSessionID,
		WorkspaceID: ap.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, &errDispatchSkipped{
				reason: formatAdmissionReason(ap, "target chat session no longer exists"),
				code:   dispatch.ReasonTargetUnavailable,
			}, nil
		}
		return out, nil, fmt.Errorf("load target chat session: %w", err)
	}
	if !session.IsProjectMain || session.Status != "active" || session.ProjectID != project.ID {
		return out, &errDispatchSkipped{
			reason: formatAdmissionReason(ap, "target chat session is not an active project main chat"),
			code:   dispatch.ReasonTargetUnavailable,
		}, nil
	}

	principal := actorUserID
	if !principal.Valid {
		principal = ResolveAutopilotTriggerPrincipal(ctx, s.Queries, triggerID, ap.ID, ap.WorkspaceID)
	}
	if !principal.Valid || session.CreatorID != principal {
		return out, &errDispatchSkipped{
			reason: "only the owner of this project's main chat may dispatch chat_turn turns into it",
			code:   dispatch.ReasonInvocationNotAllowed,
		}, nil
	}

	leadAgent, err := s.Queries.GetAgent(ctx, session.AgentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, &errDispatchSkipped{
				reason: formatAdmissionReason(ap, "project Lead Agent no longer exists"),
				code:   dispatch.ReasonTargetUnavailable,
			}, nil
		}
		return out, nil, fmt.Errorf("load project Lead Agent: %w", err)
	}

	verdict, err := AgentReadiness(ctx, s.runtimeLookup(), leadAgent)
	if err != nil {
		return out, nil, fmt.Errorf("check Lead Agent readiness: %w", err)
	}
	if !verdict.Ready() {
		return out, &errDispatchSkipped{
			reason: formatAdmissionReason(ap, verdict.Detail),
			code:   verdict.Reason,
		}, nil
	}

	if !s.autopilotAdmitInvoke(ctx, ap, leadAgent, actorUserID, triggerID) {
		if actorUserID.Valid {
			return out, &errDispatchSkipped{
				reason: "you are not allowed to invoke this project's Lead Agent",
				code:   dispatch.ReasonInvocationNotAllowed,
			}, nil
		}
		if !triggerID.Valid {
			return out, &errDispatchSkipped{
				reason: "this dispatch resolved no authorizing human and carries no trigger to resolve one from",
				code:   dispatch.ReasonInvocationNotAllowed,
			}, nil
		}
		return out, &errDispatchSkipped{
			reason: "this trigger's owner lacks access to the project's Lead Agent, or the trigger records no owner",
			code:   dispatch.ReasonInvocationNotAllowed,
		}, nil
	}

	if err := guardRunProjectsAccess(ctx, s.TaskSvc.Queries, ap.WorkspaceID, leadAgent, principal, leadAgent.OwnerID, project.ID); err != nil {
		if errors.Is(err, ErrProjectAccessDenied) {
			return out, &errDispatchSkipped{
				reason: "the person this run acts for or the project's Lead Agent owner cannot access the project",
				code:   dispatch.ReasonProjectAccessBlocked,
			}, nil
		}
		return out, nil, fmt.Errorf("check chat_turn private project access: %w", err)
	}

	out.project = project
	out.session = session
	out.leadAgent = leadAgent
	out.principal = principal
	return out, nil, nil
}

// dispatchChatTurn executes an autopilot whose execution_mode is "chat_turn",
// delivering a scheduled or webhook check-in directly into the target Project's
// main chat session. The task carries autopilot_run_id so completion (including
// silent no-text completion), failure, and cancellation all settle autopilot_run.
func (s *AutopilotService) dispatchChatTurn(
	ctx context.Context,
	ap db.Autopilot,
	run *db.AutopilotRun,
	actorUserID pgtype.UUID,
) error {
	target, skipped, err := s.resolveChatTurnTarget(ctx, ap, actorUserID, run.TriggerID)
	if err != nil {
		return err
	}
	if skipped != nil {
		return skipped
	}

	fallbackLang := "their UI language (or English if unset)"
	if target.principal.Valid && s.Queries != nil {
		if owner, err := s.Queries.GetUser(ctx, target.principal); err == nil {
			if lang := strings.TrimSpace(owner.Language.String); lang != "" {
				_, label := ResolveSupportedUILocale(lang)
				fallbackLang = fmt.Sprintf("their UI language: %s", label)
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Scheduled Project Check-In: %s]\n", ap.Title)
	if desc := strings.TrimSpace(ap.Description.String); desc != "" {
		b.WriteString(desc)
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\nInstructions: If there are meaningful updates, anomalies, or blockers, post a concise digest in this Project chat. If everything is healthy with nothing new to report, end the turn with no text output so the chat stays quiet.\nLanguage: write your private digest in the language of this member's project conversation — honor any explicit reply-language instruction and its scope from the member first; otherwise match the member's current conversation language, falling back to %s only if there is no conversation language basis yet. Do not switch languages because of this English prompt, issue titles/comments, task receipts, or quoted text. Keep shared issues and the Project Overview in the project's existing language convention (or the deliverable language the member requested).", fallbackLang)

	ctxMeta, _ := json.Marshal(map[string]any{
		"autopilot_chat_turn": true,
		"autopilot_id":        util.UUIDToString(ap.ID),
		"project_id":          util.UUIDToString(target.project.ID),
	})

	tx, err := s.TaskSvc.TxStarter.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin chat_turn tx: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := s.Queries.WithTx(tx)

	// Re-verify the project's current main session and Lead Agent inside the
	// enqueue transaction so a concurrent Lead swap or archive cannot route
	// the turn to an unauthorized agent.
	lockedSession, err := qtx.LockChatSessionForEnqueue(ctx, target.session.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return &errDispatchSkipped{reason: formatAdmissionReason(ap, "target chat session no longer exists"), code: dispatch.ReasonTargetUnavailable}
	}
	if err != nil {
		return fmt.Errorf("lock chat_turn session: %w", err)
	}
	if !lockedSession.IsProjectMain || lockedSession.Status != "active" || lockedSession.ProjectID != target.project.ID {
		return &errDispatchSkipped{reason: formatAdmissionReason(ap, "target chat session is not an active project main chat"), code: dispatch.ReasonTargetUnavailable}
	}
	if lockedSession.AgentID != target.leadAgent.ID {
		return &errDispatchSkipped{reason: formatAdmissionReason(ap, "project Lead Agent changed during dispatch"), code: dispatch.ReasonTargetUnavailable}
	}

	task, err := s.TaskSvc.EnqueueAutomatedChatTurnTx(ctx, qtx, AutomatedChatTurnParams{
		ChatSessionID:  lockedSession.ID,
		RequesterID:    target.principal,
		Content:        b.String(),
		MessageKind:    protocol.ChatMessageKindProjectCheckin,
		TaskContext:    ctxMeta,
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
