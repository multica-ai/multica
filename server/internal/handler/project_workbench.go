package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var (
	errLeadAgentProjectAccessDenied = errors.New("lead agent owner cannot access private project")
	errProjectChatNotOwner          = errors.New("only the project chat owner can manage its Lead Agent")
)

func (h *Handler) workspaceFlagEvalContext(r *http.Request) context.Context {
	ctx := r.Context()
	if ec := featureflag.EvalContextFrom(ctx); ec.WorkspaceID == "" {
		//txconn:ignore RequireWorkspaceMember puts the workspace in the context
		if wsID := h.resolveWorkspaceID(r); wsID != "" {
			ctx = featureflag.WithEvalContext(ctx, featureflag.EvalContext{
				WorkspaceID: wsID,
				UserID:      r.Header.Get("X-User-ID"),
			})
		}
	}
	return ctx
}

func (h *Handler) multicaV1EnabledForRequest(r *http.Request) bool {
	return featureflags.MulticaV1Enabled(h.workspaceFlagEvalContext(r), h.FeatureFlags)
}

func (h *Handler) requireMulticaV1Enabled(w http.ResponseWriter, r *http.Request) bool {
	if !h.multicaV1EnabledForRequest(r) {
		writeErrorCode(w, http.StatusForbidden, "feature_disabled", "multica_v1 is not enabled for this workspace")
		return false
	}
	return true
}

func (h *Handler) projectWorkbenchEnabledForRequest(r *http.Request) bool {
	return featureflags.ProjectWorkbenchEnabled(h.workspaceFlagEvalContext(r), h.FeatureFlags)
}

func (h *Handler) requireProjectWorkbenchEnabled(w http.ResponseWriter, r *http.Request) bool {
	if !h.projectWorkbenchEnabledForRequest(r) {
		writeErrorCode(w, http.StatusForbidden, "feature_disabled", "project workbench is not enabled for this workspace")
		return false
	}
	return true
}

// projectChatViewer is the person whose own lead, chat and check-in a project
// response carries: the caller, or for a run in somebody's project chat the
// owner of that chat. Any other agent request gets nobody's.
func (h *Handler) projectChatViewer(r *http.Request, workspaceID pgtype.UUID) pgtype.UUID {
	userID := requestUserID(r)
	if ok, err := h.requestRepresentsUser(r, userID, workspaceID); err == nil && ok {
		return parseUUIDOrInvalid(userID)
	}
	if !isTaskTokenRequest(r) {
		return pgtype.UUID{}
	}
	task, err := h.Queries.GetAgentTask(r.Context(), parseUUIDOrInvalid(r.Header.Get("X-Task-ID")))
	if err != nil || !task.ChatSessionID.Valid {
		return pgtype.UUID{}
	}
	session, err := h.Queries.GetChatSession(r.Context(), task.ChatSessionID)
	if err != nil || !session.IsProjectMain || session.WorkspaceID != workspaceID {
		return pgtype.UUID{}
	}
	return session.CreatorID
}

func (h *Handler) fillProjectChat(r *http.Request, resp *ProjectResponse, project db.Project) {
	resps := []ProjectResponse{*resp}
	h.fillProjectChats(r, resps, []db.Project{project})
	*resp = resps[0]
}

// fillProjectChats gives each response the caller's own lead, chat and check-in
// (MUL-12129). Another member's never appear, not even when the lookup fails.
func (h *Handler) fillProjectChats(r *http.Request, resps []ProjectResponse, projects []db.Project) {
	if len(projects) == 0 {
		return
	}
	ctx, workspaceID := r.Context(), projects[0].WorkspaceID
	viewer := h.projectChatViewer(r, workspaceID)
	sessions, err := h.projectChatSessions(ctx, projects)
	var views []db.Project
	if err == nil {
		creators := make(map[pgtype.UUID]pgtype.UUID, len(sessions))
		for id, session := range sessions {
			creators[id] = session.CreatorID
		}
		views, err = service.ProjectChatsForUser(ctx, h.Queries, workspaceID, viewer, projects, creators)
	}
	if err != nil {
		slog.Warn("load project chats failed", append(logger.RequestAttrs(r), "error", err)...)
		for i := range resps {
			setProjectChatFields(&resps[i], service.WithoutProjectChat(projects[i]))
		}
		return
	}
	for i := range resps {
		setProjectChatFields(&resps[i], views[i])
		if !views[i].ChatSessionID.Valid {
			continue
		}
		resps[i].ChatSessionOwnerID = uuidToPtr(viewer)
		if session, ok := sessions[views[i].ChatSessionID]; ok {
			applyProjectChatBinding(&resps[i], session)
		}
	}
}

// projectChatSessions loads the original chats of the projects by session id.
func (h *Handler) projectChatSessions(ctx context.Context, projects []db.Project) (map[pgtype.UUID]db.ListChatSessionCreatorsRow, error) {
	var ids []pgtype.UUID
	for _, p := range projects {
		if p.ChatSessionID.Valid {
			ids = append(ids, p.ChatSessionID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := h.Queries.ListChatSessionCreators(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[pgtype.UUID]db.ListChatSessionCreatorsRow, len(rows))
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

func applyProjectChatBinding(resp *ProjectResponse, session db.ListChatSessionCreatorsRow) {
	resp.ChatSessionOwnerID = uuidToPtr(session.CreatorID)
	// A channel lead change did not authorize handing over the owner's private
	// history. Offer the existing owner-only activation picker until the owner
	// confirms a lead. Keep the stored session for the normal swap transaction.
	if resp.LeadAgentID != nil && *resp.LeadAgentID != uuidToString(session.AgentID) {
		resp.ChatSessionID = nil
	}
}

// broadcastProject is resp for everyone in the workspace. One payload reaches
// every member, so it leaves out the check-in, which is one person's. It keeps
// the ids of the original chat: installed mobile clients replace their cached
// project with this payload, and its owner would lose the chat until the next
// load.
func (h *Handler) broadcastProject(ctx context.Context, resp ProjectResponse, project db.Project) ProjectResponse {
	resp.ChatSessionOwnerID = nil
	setProjectChatFields(&resp, service.WithoutProjectChat(project))
	resp.LeadAgentID, resp.ChatSessionID = uuidToPtr(project.LeadAgentID), uuidToPtr(project.ChatSessionID)
	if sessions, err := h.projectChatSessions(ctx, []db.Project{project}); err == nil {
		if session, ok := sessions[project.ChatSessionID]; ok {
			applyProjectChatBinding(&resp, session)
		}
	}
	return resp
}

// truncateRunesWithEllipsis clips s to at most maxRunes Unicode code points so
// multi-byte UTF-8 text (e.g. CJK) is never split mid-sequence.
func truncateRunesWithEllipsis(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "..."
}

// EditProjectDescriptionRequest applies targeted old_string -> new_string edits
// to a project's description (Overview / Brief), preventing full-document
// overwrites when humans and Lead Agents co-edit (MUL-11612).
type EditProjectDescriptionRequest struct {
	Edits                       []collab.TextEdit `json:"edits"`
	ExpectedDescriptionRevision *int64            `json:"expected_description_revision,omitempty"`
}

func writeProjectDescriptionConflict(w http.ResponseWriter, expected, current int64, description string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":                         "project description revision conflict",
		"code":                          "revision_conflict",
		"expected_description_revision": expected,
		"current_description_revision":  current,
		"current_description":           description,
	})
}

// validateProjectLeadAgent verifies that rawAgentID identifies a non-archived
// agent in the workspace that the caller is permitted to invoke.
func (h *Handler) validateProjectLeadAgent(
	w http.ResponseWriter,
	r *http.Request,
	wsUUID pgtype.UUID,
	workspaceID, userID, rawAgentID string,
) (db.Agent, bool) {
	agentUUID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(rawAgentID), "lead_agent_id")
	if !ok {
		return db.Agent{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          agentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "lead agent not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load lead agent")
		}
		return db.Agent{}, false
	}
	if agent.ArchivedAt.Valid {
		writeError(w, http.StatusBadRequest, "lead agent is archived")
		return db.Agent{}, false
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if !h.canInvokeAgent(r.Context(), agent, actorType, actorID, h.invokeOriginatorFromRequest(r, actorType, actorID), workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return db.Agent{}, false
	}
	return agent, true
}

type projectWorkbenchBindingResult struct {
	Chat            service.ProjectChat
	Session         *db.ChatSession
	SessionCreated  bool
	SessionUpdated  bool
	NoticeMessage   *db.ChatMessage
	ReassignedTasks []db.AgentTaskQueue
	CancelledTasks  []db.AgentTaskQueue
	RestoredDrafts  []service.RestoredChatDraft
}

// bindOrSwapProjectLeadAgentTx attaches or hot-swaps one person's Lead Agent
// in a Project, and touches nobody else's (MUL-12129). It works
// inside the caller's transaction while isolating CLI resume pointers per
// (chat_session_id, agent_id) so the new Lead never resumes the previous Lead's
// provider session. Queued human follow-up tasks on the outgoing Lead are
// re-authorized and reassigned to the incoming Lead (or restored to draft when
// the incoming Lead has no runtime), while stale queued system tasks are
// cancelled so the outgoing Lead can never claim them after the swap.
func (h *Handler) bindOrSwapProjectLeadAgentTx(
	ctx context.Context,
	qtx *db.Queries,
	chat service.ProjectChat,
	agent db.Agent,
	creatorUserID pgtype.UUID,
	preparedSwap ...service.PreparedChatTaskEnqueue,
) (projectWorkbenchBindingResult, error) {
	var out projectWorkbenchBindingResult
	project := chat.Project

	// Private-project scope check: the Lead Agent's owner must be able to see
	// the private project (evaluated against the in-tx member list so a
	// simultaneous visibility/member update is honored).
	if project.Visibility == projectaccess.VisibilityPrivate && agent.OwnerID.Valid {
		hidden, err := projectaccess.ForPrincipals(ctx, qtx, project.WorkspaceID, agent.OwnerID)
		if err != nil {
			return out, fmt.Errorf("check lead agent project access: %w", err)
		}
		if !hidden.CanSeeProject(project.ID) {
			return out, errLeadAgentProjectAccessDenied
		}
	}

	if !project.ChatSessionID.Valid {
		if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, project.WorkspaceID); err != nil {
			return out, fmt.Errorf("lock workspace for project chat: %w", err)
		}
		session, err := qtx.CreateProjectMainChatSession(ctx, db.CreateProjectMainChatSessionParams{
			WorkspaceID: project.WorkspaceID,
			AgentID:     agent.ID,
			CreatorID:   creatorUserID,
			Title:       project.Title,
			ProjectID:   project.ID,
		})
		if err != nil {
			return out, fmt.Errorf("create project main chat session: %w", err)
		}
		if err := chat.SetLead(ctx, qtx, agent.ID, session.ID); err != nil {
			return out, fmt.Errorf("bind project lead agent: %w", err)
		}
		out.Chat = chat
		out.Session = &session
		out.SessionCreated = true
		return out, nil
	}

	if _, err := qtx.LockChatSessionForRuntimeBind(ctx, project.ChatSessionID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Prior session was deleted; create a fresh main chat session cleanly.
			chat.Project.ChatSessionID = pgtype.UUID{Valid: false}
			return h.bindOrSwapProjectLeadAgentTx(ctx, qtx, chat, agent, creatorUserID)
		}
		return out, fmt.Errorf("lock project chat session: %w", err)
	}
	session, err := qtx.GetChatSession(ctx, project.ChatSessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			chat.Project.ChatSessionID = pgtype.UUID{Valid: false}
			return h.bindOrSwapProjectLeadAgentTx(ctx, qtx, chat, agent, creatorUserID)
		}
		return out, fmt.Errorf("load project chat session: %w", err)
	}
	if session.CreatorID.Valid && creatorUserID.Valid && session.CreatorID != creatorUserID {
		return out, errProjectChatNotOwner
	}

	// If the main chat was archived when Lead Agent was previously cleared,
	// reactivate it on re-bind while preserving chat history and keeping
	// previously disabled check-in / cancelled wakeups turned off.
	if session.Status != "active" {
		reactivated, reactErr := qtx.SetChatSessionArchived(ctx, db.SetChatSessionArchivedParams{
			ID:       session.ID,
			Archived: false,
		})
		if reactErr != nil {
			return out, fmt.Errorf("restore archived project chat session: %w", reactErr)
		}
		session = reactivated
		out.SessionUpdated = true
	}

	if session.AgentID != agent.ID {
		oldAgentID := session.AgentID
		// Lock old and new agent rows in canonical UUID order AFTER chat_session
		// (project -> chat_session -> agent -> agent_task_queue) to serialize
		// queued task reassignment/cancellation with daemon claim and prevent
		// deadlocks under concurrent reverse swaps.
		firstAgent, secondAgent := oldAgentID, agent.ID
		if uuidToString(secondAgent) < uuidToString(firstAgent) {
			firstAgent, secondAgent = secondAgent, firstAgent
		}
		if _, err := qtx.GetAgentForClaimUpdate(ctx, firstAgent); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("lock agent for lead swap: %w", err)
		}
		if _, err := qtx.GetAgentForClaimUpdate(ctx, secondAgent); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("lock target agent for lead swap: %w", err)
		}

		// Persist the outgoing agent's resume pointer before clearing/restoring
		// for the incoming agent.
		if err := qtx.UpsertChatSessionAgentState(ctx, db.UpsertChatSessionAgentStateParams{
			ChatSessionID: session.ID,
			AgentID:       oldAgentID,
			RuntimeID:     session.RuntimeID,
			SessionID:     session.SessionID,
			WorkDir:       session.WorkDir,
		}); err != nil {
			return out, fmt.Errorf("save outgoing agent session state: %w", err)
		}

		nextRuntimeID := agent.RuntimeID
		var nextSessionID pgtype.Text
		var nextWorkDir pgtype.Text
		if prior, err := qtx.GetChatSessionAgentState(ctx, db.GetChatSessionAgentStateParams{
			ChatSessionID: session.ID,
			AgentID:       agent.ID,
		}); err == nil {
			if prior.RuntimeID.Valid {
				nextRuntimeID = prior.RuntimeID
			}
			nextSessionID = prior.SessionID
			nextWorkDir = prior.WorkDir
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("load incoming agent session state: %w", err)
		}

		updatedSession, err := qtx.UpdateChatSessionAgent(ctx, db.UpdateChatSessionAgentParams{
			ID:        session.ID,
			AgentID:   agent.ID,
			RuntimeID: nextRuntimeID,
			SessionID: nextSessionID,
			WorkDir:   nextWorkDir,
		})
		if err != nil {
			return out, fmt.Errorf("update project chat session agent: %w", err)
		}
		session = updatedSession
		out.SessionUpdated = true

		// Migrate any undelivered ('pending') mid-turn supplements on the
		// outgoing Lead's active turn(s) so the old Lead can never claim them
		// and user input is never stranded. Already-claimed ('delivering') and
		// 'delivered' supplements stay on the finishing turn to avoid duplicate
		// execution; if a 'delivering' supplement later rejects/ends unacked,
		// terminal settlement re-authorizes it for B or restores it to draft.
		hasPrepared := len(preparedSwap) > 0
		runningOld, err := qtx.LockRunningChatTasksForSessionByAgent(ctx, db.LockRunningChatTasksForSessionByAgentParams{
			ChatSessionID: session.ID,
			AgentID:       oldAgentID,
		})
		if err != nil {
			return out, fmt.Errorf("lock running tasks for outgoing lead: %w", err)
		}
		if len(runningOld) > 0 {
			runningIDs := make([]pgtype.UUID, 0, len(runningOld))
			for _, rt := range runningOld {
				runningIDs = append(runningIDs, rt.ID)
			}
			pendingSups, err := qtx.LockPendingChatTaskSupplementsByTasks(ctx, runningIDs)
			if err != nil {
				return out, fmt.Errorf("lock pending chat supplements for outgoing lead: %w", err)
			}
			for _, sup := range pendingSups {
				authorID := sup.AuthorID
				if !authorID.Valid {
					authorID = session.CreatorID
				}
				authorMatchesPrepared := !creatorUserID.Valid || !authorID.Valid || authorID == creatorUserID
				if agent.RuntimeID.Valid && hasPrepared && authorMatchesPrepared && h.TaskService != nil {
					next, err := service.CreateReauthorizedChatSupplementTaskTx(
						ctx, qtx, session.ID, agent.ID, agent.RuntimeID,
						authorID, sup.MessageID, preparedSwap[0],
					)
					if err != nil {
						return out, fmt.Errorf("migrate pending chat supplement to new lead: %w", err)
					}
					out.ReassignedTasks = append(out.ReassignedTasks, next)
					continue
				}
				dr, err := service.RestoreUndeliveredChatSupplementToDraftTx(
					ctx, qtx, session.ID, sup.TaskID, sup.MessageID, authorID,
				)
				if err != nil {
					return out, fmt.Errorf("restore pending chat supplement during lead swap: %w", err)
				}
				if dr != nil {
					out.RestoredDrafts = append(out.RestoredDrafts, *dr)
				}
			}
		}

		// Handle queued tasks left on the outgoing Lead so it can never claim
		// them after the swap: human follow-ups are re-authorized and migrated
		// to the incoming Lead (or safely returned to chat_draft_restore if the
		// incoming Lead has no runtime); queued system turns are cancelled.
		queuedOld, err := qtx.ListQueuedTasksForSessionByAgent(ctx, db.ListQueuedTasksForSessionByAgentParams{
			ChatSessionID: session.ID,
			AgentID:       oldAgentID,
		})
		if err != nil {
			return out, fmt.Errorf("list queued tasks for outgoing lead: %w", err)
		}
		for _, qTask := range queuedOld {
			isHumanFollowup := qTask.MessageKind == protocol.ChatMessageKindMessage && !qTask.AutopilotRunID.Valid
			authorMatchesPrepared := !creatorUserID.Valid || !qTask.InitiatorUserID.Valid || qTask.InitiatorUserID == creatorUserID
			if isHumanFollowup && agent.RuntimeID.Valid && hasPrepared && authorMatchesPrepared && h.TaskService != nil {
				reassigned, err := h.TaskService.ReassignQueuedChatTaskTx(
					ctx,
					qtx,
					qTask.ID,
					session.ID,
					agent.ID,
					agent.RuntimeID,
					preparedSwap[0],
				)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return out, fmt.Errorf("reassign queued follow-up to new lead: %w", err)
				}
				if err == nil {
					out.ReassignedTasks = append(out.ReassignedTasks, reassigned)
					continue
				}
			}
			cancelled, err := qtx.CancelPendingAgentTask(ctx, db.CancelPendingAgentTaskParams{
				ID:              qTask.ID,
				ChatSessionID:   session.ID,
				CancelledByType: pgtype.Text{String: "system", Valid: true},
			})
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return out, fmt.Errorf("cancel stale queued task during lead swap: %w", err)
			}
			inputTaskID := cancelled.ID
			if cancelled.ChatInputTaskID.Valid {
				inputTaskID = cancelled.ChatInputTaskID
			}
			if isHumanFollowup {
				// Preserve each unprocessed human message (including undelivered
				// supplements retained onto a network-retry input batch) as its
				// own FIFO draft restore so nothing is silently lost.
				msgs, msgErr := qtx.LockUserChatInputByTask(ctx, inputTaskID)
				if msgErr != nil {
					return out, fmt.Errorf("load queued user input for draft restore: %w", msgErr)
				}
				if len(msgs) > 0 {
					initiatorID := cancelled.InitiatorUserID
					if !initiatorID.Valid {
						initiatorID = session.CreatorID
					}
					delIDs := make([]pgtype.UUID, 0, len(msgs))
					for _, m := range msgs {
						detached, detachErr := qtx.DetachAttachmentsFromChatMessage(ctx, m.ID)
						if detachErr != nil {
							return out, fmt.Errorf("detach attachments for draft restore: %w", detachErr)
						}
						attIDs := make([]pgtype.UUID, 0, len(detached))
						for _, a := range detached {
							attIDs = append(attIDs, a.ID)
						}
						if _, drErr := qtx.CreateChatDraftRestore(ctx, db.CreateChatDraftRestoreParams{
							ID:            m.ID,
							ChatSessionID: session.ID,
							TaskID:        cancelled.ID,
							Content:       m.Content,
							AttachmentIds: attIDs,
							CreatedAt:     m.CreatedAt,
						}); drErr != nil {
							return out, fmt.Errorf("persist draft restore during lead swap: %w", drErr)
						}
						delIDs = append(delIDs, m.ID)
						out.RestoredDrafts = append(out.RestoredDrafts, service.RestoredChatDraft{
							ChatSessionID:   session.ID,
							TaskID:          cancelled.ID,
							MessageID:       m.ID,
							InitiatorUserID: initiatorID,
						})
					}
					if delErr := qtx.DeleteChatMessagesByID(ctx, delIDs); delErr != nil {
						return out, fmt.Errorf("remove restored queued input message: %w", delErr)
					}
				}
			} else {
				_ = qtx.DeleteHiddenSystemChatInputsForTask(ctx, inputTaskID)
			}
			out.CancelledTasks = append(out.CancelledTasks, cancelled)
		}
		if len(out.CancelledTasks) > 0 {
			if err := service.SettleTerminalTaskStateDeferredAutopilot(ctx, qtx, out.CancelledTasks...); err != nil {
				return out, fmt.Errorf("settle cancelled swap tasks: %w", err)
			}
		}

		noticeText := fmt.Sprintf("Switched Lead Agent to %s. Chat history and Overview remain intact.", agent.Name)
		notice, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
			ChatSessionID: session.ID,
			Role:          "assistant",
			Content:       noticeText,
			MessageKind:   pgtype.Text{String: protocol.ChatMessageKindProjectNotice, Valid: true},
		})
		if err != nil {
			return out, fmt.Errorf("insert lead swap notice: %w", err)
		}
		out.NoticeMessage = &notice
	}

	if err := chat.SetLead(ctx, qtx, agent.ID, session.ID); err != nil {
		return out, fmt.Errorf("update project lead agent: %w", err)
	}
	out.Chat = chat
	out.Session = &session
	return out, nil
}

func (h *Handler) publishProjectWorkbenchBindingEvents(workspaceID, userID string, res projectWorkbenchBindingResult) {
	if res.Session == nil {
		return
	}
	sessResp := chatSessionToResponse(*res.Session)
	ownerID := uuidToString(res.Session.CreatorID)
	if ownerID == "" {
		ownerID = userID
	}
	if res.SessionUpdated && h.TaskService != nil {
		bgCtx := context.Background()
		for _, t := range res.ReassignedTasks {
			h.TaskService.FinalizeAutomatedChatTurnEnqueue(bgCtx, t)
		}
		if len(res.CancelledTasks) > 0 {
			h.TaskService.BroadcastCancelledTasks(bgCtx, workspaceID, res.CancelledTasks)
		}
		if err := (&service.ChatWakeupService{Tasks: h.TaskService}).ReauthorizeForAgentSwap(bgCtx, res.Session.ID); err != nil {
			slog.Warn("reauthorize chat wakeups after lead agent swap failed",
				"chat_session_id", uuidToString(res.Session.ID),
				"error", err,
			)
		}
		// Pre-warm the fallback summary asynchronously after a Lead Agent swap
		// so the incoming Lead's cold-start claim never blocks on the assist
		// LLM (MUL-12506).
		h.TaskService.PrepareProjectChatFallbackSummaryAsync(res.Session.ID)
	} else if len(res.CancelledTasks) > 0 {
		for _, t := range res.CancelledTasks {
			h.publish(protocol.EventTaskCancelled, workspaceID, "system", "", map[string]any{
				"task_id":         uuidToString(t.ID),
				"agent_id":        uuidToString(t.AgentID),
				"chat_session_id": sessResp.ID,
				"status":          t.Status,
			})
		}
	}
	for _, dr := range res.RestoredDrafts {
		initiator := uuidToString(dr.InitiatorUserID)
		if initiator == "" {
			initiator = ownerID
		}
		h.publishChat(protocol.EventChatCancelFinalized, workspaceID, "system", ownerID, sessResp.ID, protocol.ChatCancelFinalizedPayload{
			Outcome:         protocol.ChatCancelOutcomeRestored,
			ChatSessionID:   sessResp.ID,
			TaskID:          uuidToString(dr.TaskID),
			InitiatorUserID: initiator,
			MessageID:       uuidToString(dr.MessageID),
		})
	}
	// Project main chats are isolated from the regular Agent Chat list, so we
	// deliberately do NOT broadcast EventChatSessionCreated / EventChatSessionUpdated
	// into the global chat sidebar cache. Only emit the in-thread notice message
	// so open Project Workbench views render lead-swap notices live.
	if res.NoticeMessage != nil {
		msgResp := chatMessageToResponse(*res.NoticeMessage, nil)
		h.publishChat(protocol.EventChatMessage, workspaceID, "agent", ownerID, sessResp.ID, map[string]any{
			"chat_session_id": sessResp.ID,
			"message":         msgResp,
		})
	}
}

// EditProjectDescription applies targeted old_string -> new_string edits to a
// project's Overview/Brief under row lock + optional description revision check.
func (h *Handler) EditProjectDescription(w http.ResponseWriter, r *http.Request) {
	if !h.requireProjectWorkbenchEnabled(w, r) || !h.allowCheckinWrite(w, r) {
		return
	}
	id := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	idUUID, ok := parseUUIDOrBadRequest(w, id, "project id")
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID: idUUID, WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return
	}

	var req EditProjectDescriptionRequest
	r.Body = http.MaxBytesReader(w, r.Body, docBodyMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Edits) == 0 || len(req.Edits) > docEditsMax {
		writeError(w, http.StatusBadRequest, "edits must contain between 1 and 100 edits")
		return
	}
	for i := range req.Edits {
		req.Edits[i].OldText = sanitizeNullBytes(req.Edits[i].OldText)
		req.Edits[i].NewText = sanitizeNullBytes(req.Edits[i].NewText)
		if !utf8.ValidString(req.Edits[i].OldText) || !utf8.ValidString(req.Edits[i].NewText) {
			writeError(w, http.StatusBadRequest, "edits must be valid UTF-8")
			return
		}
	}
	if req.ExpectedDescriptionRevision != nil && *req.ExpectedDescriptionRevision < 0 {
		writeError(w, http.StatusBadRequest, "expected_description_revision must be non-negative")
		return
	}

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	current, err := qtx.LockProjectForDescriptionUpdate(ctx, db.LockProjectForDescriptionUpdateParams{
		ID:          project.ID,
		WorkspaceID: project.WorkspaceID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "project not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to lock project")
		}
		return
	}
	if req.ExpectedDescriptionRevision != nil && current.DescriptionRevision != *req.ExpectedDescriptionRevision {
		writeProjectDescriptionConflict(w, *req.ExpectedDescriptionRevision, current.DescriptionRevision, current.Description.String)
		return
	}

	content, failure, err := applyIssueDescriptionEdits(current.Description.String, req.Edits)
	if failure != nil {
		writeIssueDescriptionEditFailed(w, failure, current.DescriptionRevision, current.Description.String)
		return
	}
	if err != nil {
		slog.Error("project description edit failed", append(logger.RequestAttrs(r), "project_id", id, "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to edit project description")
		return
	}
	if len(content) > docBodyMaxBytes {
		writeError(w, http.StatusBadRequest, "project description exceeds maximum size")
		return
	}

	updated, err := qtx.UpdateProjectDescription(ctx, db.UpdateProjectDescriptionParams{
		ID:          current.ID,
		WorkspaceID: current.WorkspaceID,
		Description: pgtype.Text{String: content, Valid: content != ""},
	})
	if err != nil {
		h.writeProjectWriteError(w, r, err, "update")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit project description edit")
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	resp := projectToResponse(updated)
	h.fillProjectIssueStats(ctx, &resp, updated)
	resp.ResourceCount = h.loadProjectResourceCount(ctx, updated.ID)
	h.fillProjectChat(r, &resp, updated)
	h.publish(protocol.EventProjectUpdated, workspaceID, actorType, actorID, map[string]any{"project": h.broadcastProject(ctx, resp, updated)})
	writeJSON(w, http.StatusOK, resp)
}

// A project check-in authorizes advice only. A subsequent confirmation is a
// separate chat turn with its own task token. Inspect the authenticated task,
// never a project ID or an agent-supplied flag in the write payload.
func (h *Handler) allowCheckinWrite(w http.ResponseWriter, r *http.Request) bool {
	if !isTaskTokenRequest(r) {
		return true
	}
	taskID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task id")
	if !ok {
		return false
	}
	advisory, err := h.Queries.IsProjectCheckinTask(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not verify check-in task")
		return false
	}
	if advisory {
		writeErrorCode(w, http.StatusForbidden, "checkin_advisory_only", "Propose this change in the check-in brief and wait for the user to confirm it.")
		return false
	}
	return true
}

// ProjectCheckin serves the owner's private status and the explicit Run now action.
func (h *Handler) ProjectCheckin(w http.ResponseWriter, r *http.Request) {
	if !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	ws, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	_, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: id, WorkspaceID: ws})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, id, http.StatusNotFound, "project not found") {
		return
	}
	svc := service.ProjectCheckinService{Tasks: h.TaskService, FeatureFlags: h.FeatureFlags}
	status, err := svc.ProjectCheckin(r.Context(), ws, id, user, r.Header.Get("Accept-Language"), r.Method == http.MethodPost, requestCookieLocale(r))
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, status)
	case errors.Is(err, service.ErrCheckinForbidden):
		writeErrorCode(w, http.StatusForbidden, "checkin_forbidden", err.Error())
	case errors.Is(err, service.ErrCheckinBusy):
		writeErrorCode(w, http.StatusConflict, "chat_busy", err.Error())
	case errors.Is(err, service.ErrCheckinOffline):
		writeErrorCode(w, http.StatusConflict, "lead_offline", err.Error())
	case errors.Is(err, service.ErrCheckinUnavailable):
		writeErrorCode(w, http.StatusConflict, "checkin_unavailable", err.Error())
	default:
		slog.Error("project check-in failed", "project_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "project check-in failed")
	}
}

// CompactProjectChatResponse is returned by POST /api/projects/{id}/chat/compact.
type CompactProjectChatResponse struct {
	Compacted      bool                 `json:"compacted"`
	AlreadyCompact bool                 `json:"already_compact"`
	SummaryUpdated bool                 `json:"summary_updated"`
	NoticeMessage  *ChatMessageResponse `json:"notice_message,omitempty"`
}

// CompactProjectChat lets the project chat owner manually fold earlier settled
// conversation into the rolling summary and rotate to a fresh underlying model
// session without breaking the visible chat timeline (MUL-11913).
func (h *Handler) CompactProjectChat(w http.ResponseWriter, r *http.Request) {
	if !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	ws, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: id, WorkspaceID: ws})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return
	}
	chat, err := service.ProjectChatForUser(r.Context(), h.Queries, project, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project chat")
		return
	}
	if !chat.IsOriginal() && !chat.Project.ChatSessionID.Valid {
		writeErrorCode(w, http.StatusForbidden, "chat_forbidden", "only the project chat owner can organize context")
		return
	}
	project = chat.Project
	if project.ArchivedAt.Valid || !project.ChatSessionID.Valid {
		writeErrorCode(w, http.StatusConflict, "chat_unavailable", "project chat is not active")
		return
	}
	session, err := h.Queries.GetChatSession(r.Context(), project.ChatSessionID)
	if err != nil || session.WorkspaceID != ws || !session.IsProjectMain || session.Status != "active" {
		writeErrorCode(w, http.StatusConflict, "chat_unavailable", "project chat is not active")
		return
	}
	if session.CreatorID != user {
		writeErrorCode(w, http.StatusForbidden, "chat_forbidden", "only the project chat owner can organize context")
		return
	}

	res, err := h.TaskService.CompactProjectChat(r.Context(), session.ID)
	switch {
	case err == nil:
		resp := CompactProjectChatResponse{
			Compacted:      res.Compacted,
			AlreadyCompact: res.AlreadyCompact,
			SummaryUpdated: res.SummaryUpdated,
		}
		if res.NoticeMessage != nil {
			msgResp := chatMessageToResponse(*res.NoticeMessage, nil)
			resp.NoticeMessage = &msgResp
		}
		writeJSON(w, http.StatusOK, resp)
	case errors.Is(err, service.ErrProjectChatBusy):
		writeErrorCode(w, http.StatusConflict, "chat_busy", err.Error())
	case errors.Is(err, service.ErrProjectChatUnavailable):
		writeErrorCode(w, http.StatusConflict, "chat_unavailable", err.Error())
	case errors.Is(err, service.ErrProjectChatSummaryIncomplete):
		writeErrorCode(w, http.StatusServiceUnavailable, "summary_incomplete", err.Error())
	default:
		slog.Error("project chat compact failed", "project_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to organize project chat context")
	}
}

// RecordProjectCheckinSilent lets the Lead Agent running a
// project check-in exit silently when nothing needs the user's attention.
func (h *Handler) RecordProjectCheckinSilent(w http.ResponseWriter, r *http.Request) {
	task, ok := h.chatTurnTask(w, r)
	if !ok {
		return
	}
	projectID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	svc := &service.ProjectCheckinService{Tasks: h.TaskService, FeatureFlags: h.FeatureFlags}
	updated, err := svc.RecordSilentCheckin(r.Context(), task, projectID, body.Note)
	if err != nil {
		if errors.Is(err, service.ErrProjectCheckinInput) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to record silent project check-in")
		return
	}
	resp := projectToResponse(updated)
	writeJSON(w, http.StatusOK, resp)
}

const (
	projectLeadHandoffMessageLimit       = 16
	projectLeadHandoffMaxChars           = 38000
	projectLeadHandoffMsgMaxRunes        = 2500
	projectLeadRollingRecentMessageLimit = 12
	// Must fit 12 full-length verbatim messages (12 * (2500 + ellipsis + label
	// + bounded attachment metadata <= 3020) = 36,240 <= 38,000) so the char
	// cap never drops turns right after the summary cursor and opens a middle
	// gap (MUL-12506).
	projectLeadRollingRecentMaxChars    = 38000
	projectLeadRollingRecentMsgMaxRunes = 2500
	projectIsolatedCheckinMsgMaxRunes   = 1500
)

func isMessageStrictlyAfterCursor(msgAt pgtype.Timestamptz, msgID pgtype.UUID, cursorAt pgtype.Timestamptz, cursorID pgtype.UUID) bool {
	if !cursorAt.Valid || !cursorID.Valid {
		return true
	}
	if !msgAt.Valid {
		return false
	}
	if msgAt.Time.After(cursorAt.Time) {
		return true
	}
	if msgAt.Time.Before(cursorAt.Time) {
		return false
	}
	return bytes.Compare(msgID.Bytes[:], cursorID.Bytes[:]) > 0
}

// buildProjectLeadHandoffPrefix builds the cold-start continuity context for a
// Project main chat whenever the claiming turn starts a fresh provider session
// (context-overflow / resume-unsafe recovery, manual context compaction, Lead
// Agent hot-swap, or isolated Project check-in).
//
// This runs inside the daemon claim path (which shares a tight ~3.75s build
// budget across batched tasks), so it NEVER calls or waits on the assist LLM.
// It reads only the persisted fallback summary + cursor, combines them with a
// generous recent verbatim window (excluding system notices, including
// attachment metadata), detects any unsummarized gap between the summary cursor
// and the verbatim tail, discloses that gap explicitly instead of claiming
// continuous coverage, and schedules non-blocking background catch-up when
// uncovered older messages exist (MUL-12506).
func (h *Handler) buildProjectLeadHandoffPrefix(
	ctx context.Context,
	cs db.ChatSession,
	excludeIDs []pgtype.UUID,
) string {
	rollingSummary := strings.TrimSpace(cs.RollingSummary.String)
	hasRollingSummary := cs.RollingSummary.Valid && rollingSummary != ""

	msgLimit := projectLeadHandoffMessageLimit
	perMsgMax := projectLeadHandoffMsgMaxRunes
	recentMaxChars := projectLeadHandoffMaxChars
	if hasRollingSummary {
		msgLimit = projectLeadRollingRecentMessageLimit
		perMsgMax = projectLeadRollingRecentMsgMaxRunes
		recentMaxChars = projectLeadRollingRecentMaxChars
	}

	fetchLimit := int32(msgLimit + len(excludeIDs) + 12)
	rows, err := h.Queries.ListRecentChatMessagesForHandoff(ctx, db.ListRecentChatMessagesForHandoffParams{
		ChatSessionID: cs.ID,
		Limit:         fetchLimit,
	})
	if err != nil {
		rows = nil
	}
	excluded := make(map[string]struct{}, len(excludeIDs))
	for _, id := range excludeIDs {
		if id.Valid {
			excluded[uuidToString(id)] = struct{}{}
		}
	}
	candidateIDs := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		if _, skip := excluded[uuidToString(row.ID)]; skip {
			continue
		}
		// Never let system notices (e.g. compaction dividers or Lead-switch
		// markers) crowd real user/Lead exchanges out of the verbatim window.
		if row.MessageKind == protocol.ChatMessageKindProjectNotice {
			continue
		}
		candidateIDs = append(candidateIDs, row.ID)
	}
	attsByMsg := make(map[pgtype.UUID][]db.Attachment)
	if len(candidateIDs) > 0 {
		if atts, attErr := h.Queries.ListAttachmentsByChatMessageIDs(ctx, db.ListAttachmentsByChatMessageIDsParams{
			Column1:     candidateIDs,
			WorkspaceID: cs.WorkspaceID,
		}); attErr == nil {
			for _, a := range atts {
				if a.ChatMessageID.Valid {
					attsByMsg[a.ChatMessageID] = append(attsByMsg[a.ChatMessageID], a)
				}
			}
		}
	}

	// Collect all non-empty real conversation messages from the fetched window
	// (newest-first) so we know both the selected verbatim tail and the
	// immediately preceding real message older than that tail (if any).
	realRows := make([]db.ListRecentChatMessagesForHandoffRow, 0, len(rows))
	for _, row := range rows {
		if _, skip := excluded[uuidToString(row.ID)]; skip {
			continue
		}
		if row.MessageKind == protocol.ChatMessageKindProjectNotice {
			continue
		}
		trimmed := strings.TrimSpace(row.Content)
		if trimmed == "" && len(attsByMsg[row.ID]) == 0 {
			continue
		}
		realRows = append(realRows, row)
	}
	if !hasRollingSummary && len(realRows) == 0 {
		return ""
	}

	// Build candidate lines newest-first so character budgets always preserve
	// the latest turns (the immediate follow-up context) rather than keeping
	// older turns and dropping the most recent ones (MUL-11913 review #1).
	selectedLines := make([]string, 0, min(len(realRows), msgLimit))
	selectedCount := 0
	totalRunes := 0
	for _, row := range realRows {
		if selectedCount >= msgLimit {
			break
		}
		label := "User"
		if row.Role == "assistant" {
			label = "Lead Agent"
			if !hasRollingSummary {
				label = "Previous Lead"
			}
		}
		snippet := truncateRunesWithEllipsis(strings.TrimSpace(row.Content), perMsgMax)
		attMeta := service.FormatChatMessageAttachmentMetadata(attsByMsg[row.ID])
		body := snippet
		if attMeta != "" {
			if body != "" {
				body += " " + attMeta
			} else {
				body = attMeta
			}
		}
		line := fmt.Sprintf("- %s: %s\n", label, body)
		lineRunes := utf8.RuneCountInString(line)
		if len(selectedLines) > 0 && totalRunes+lineRunes > recentMaxChars {
			break
		}
		selectedLines = append(selectedLines, line)
		selectedCount++
		totalRunes += lineRunes
	}

	// Detect whether any real settled message sits strictly before the oldest
	// verbatim turn AND strictly after the persisted summary cursor (or before
	// the verbatim turn when no summary exists). Because realRows is ordered
	// newest-first, realRows[selectedCount] (when present) is the exact
	// immediately-preceding real message before the verbatim tail.
	hasUncoveredGap := false
	if selectedCount > 0 {
		oldestIncluded := realRows[selectedCount-1]
		if selectedCount < len(realRows) {
			prevReal := realRows[selectedCount]
			if !hasRollingSummary || isMessageStrictlyAfterCursor(prevReal.CreatedAt, prevReal.ID, cs.RollingSummaryCursorAt, cs.RollingSummaryCursorID) {
				hasUncoveredGap = true
			}
		} else if len(rows) >= int(fetchLimit) {
			// Rare case: the fetch limit filled up with skipped notices/excluded
			// rows right before oldestIncluded, so probe once after the cursor.
			var cursorAt pgtype.Timestamptz
			var cursorID pgtype.UUID
			if hasRollingSummary {
				cursorAt = cs.RollingSummaryCursorAt
				cursorID = cs.RollingSummaryCursorID
			}
			if probeRows, probeErr := h.Queries.ListSettledChatMessagesAfterCursor(ctx, db.ListSettledChatMessagesAfterCursorParams{
				ChatSessionID: cs.ID,
				CursorAt:      cursorAt,
				CursorID:      cursorID,
				RowLimit:      32,
			}); probeErr == nil {
				for _, r := range probeRows {
					if _, skip := excluded[uuidToString(r.ID)]; skip {
						continue
					}
					if r.MessageKind == protocol.ChatMessageKindProjectNotice {
						continue
					}
					if r.ID != oldestIncluded.ID && !isMessageStrictlyAfterCursor(r.CreatedAt, r.ID, oldestIncluded.CreatedAt, oldestIncluded.ID) {
						hasUncoveredGap = true
					}
					break
				}
			}
		}
	}

	// Trigger non-blocking background catch-up whenever uncovered older
	// messages exist so subsequent cold starts inherit a complete summary
	// without ever delaying this claim (MUL-12506).
	if hasUncoveredGap && h.TaskService != nil {
		h.TaskService.PrepareProjectChatFallbackSummaryAsync(cs.ID)
	}

	// Reverse selected lines to chronological order.
	for i, j := 0, len(selectedLines)-1; i < j; i, j = i+1, j-1 {
		selectedLines[i], selectedLines[j] = selectedLines[j], selectedLines[i]
	}

	var b strings.Builder
	if hasRollingSummary {
		b.WriteString("[Project Conversation Rolling Summary — working recap, not authoritative]\n")
		b.WriteString(rollingSummary)
		if hasUncoveredGap {
			b.WriteString("\n[Warning: This summary is a non-authoritative recap and does NOT cover all earlier messages — there is an unsummarized gap between this summary and the recent verbatim turns below. Do not assume this recap is complete. Whenever earlier context, constraints, or attachments may be missing, whenever this recap conflicts with explicit records (Project Overview, issues, or recent verbatim turns), or when a high-impact action (merge, deploy, permissions, or scope override) is supported only by this summary, verify the original messages in this private chat with `multica chat search \"<keywords>\"` and `multica chat history --around <message_id>` (confirming member, target, action, and conditions) before acting. Full earlier messages remain stored in this session.]\n[End Rolling Summary]")
		} else {
			b.WriteString("\n[Note: This summary is a non-authoritative recap of turns older than the verbatim window below. Continue normally when your next step aligns with Project Overview and recent turns; whenever this recap conflicts with explicit records (Project Overview, issues, or recent verbatim turns), when earlier details or attachments are needed, or when a high-impact action (merge, deploy, permissions, or scope override) is supported only by this summary, verify the original messages in this private chat with `multica chat search \"<keywords>\"` and `multica chat history --around <message_id>` (confirming member, target, action, and conditions) before acting. Full earlier messages remain stored in this session.]\n[End Rolling Summary]")
		}
		if len(selectedLines) > 0 {
			b.WriteString("\n\n")
		}
	}
	if len(selectedLines) > 0 {
		if hasRollingSummary {
			b.WriteString("[Recent Conversation — latest turns verbatim]\n")
		} else {
			b.WriteString("[Project Lead Handoff Context — recent conversation in this Project before you took over]\n")
		}
		for _, line := range selectedLines {
			b.WriteString(line)
		}
		if hasRollingSummary {
			b.WriteString("[End Recent Conversation]")
		} else if hasUncoveredGap {
			b.WriteString("[Warning: Earlier messages before the recent turns above are NOT included in this handoff and have not been summarized yet. Use `multica chat search \"<keywords>\"` and `multica chat history --around <message_id>` to inspect missing earlier context, decisions, or constraints when needed. Full earlier messages remain stored in this private chat.]\n[End Handoff Context]")
		} else {
			b.WriteString("[Note: Full earlier messages remain stored in this private chat. When earlier context, constraints, or prior decisions may be missing from this excerpt, search with `multica chat search \"<keywords>\"` and inspect context with `multica chat history --around <message_id>`.]\n[End Handoff Context]")
		}
	}
	return b.String()
}

// buildProjectIsolatedCheckinPrefix returns a concise digest of any visible
// check-in briefs posted by isolated check-in runs since the Lead Agent's last
// main-session turn, so resuming the warm provider session never misses an
// actionable brief the user saw and may now be replying to (MUL-11913).
func (h *Handler) buildProjectIsolatedCheckinPrefix(
	ctx context.Context,
	chatSessionID pgtype.UUID,
	agentID pgtype.UUID,
) string {
	rows, err := h.Queries.ListIsolatedCheckinMessagesSinceLastMainTask(ctx, db.ListIsolatedCheckinMessagesSinceLastMainTaskParams{
		ChatSessionID: chatSessionID,
		AgentID:       agentID,
	})
	if err != nil || len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Recent Project Check-in Updates — posted to the user since your last turn]\n")
	wrote := false
	for _, row := range rows {
		trimmed := strings.TrimSpace(row.Content)
		if trimmed == "" {
			continue
		}
		fmt.Fprintf(&b, "- Lead (Check-in): %s\n", truncateRunesWithEllipsis(trimmed, projectIsolatedCheckinMsgMaxRunes))
		wrote = true
	}
	if !wrote {
		return ""
	}
	b.WriteString("[End Check-in Updates]")
	return b.String()
}

type projectKickoffTaskContext struct {
	ProjectKickoff bool   `json:"project_kickoff"`
	ProjectID      string `json:"project_id"`
}

// requestCookieLocale reads the web client's `multica-locale` cookie when
// present so users without a saved `"user".language` still get their active UI
// locale on HTTP-triggered project actions.
func requestCookieLocale(r *http.Request) string {
	if r == nil {
		return ""
	}
	c, err := r.Cookie("multica-locale")
	if err != nil || c == nil {
		return ""
	}
	decoded, err := url.QueryUnescape(strings.TrimSpace(c.Value))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(decoded)
}

// requestPreferredLocales returns the caller's HTTP locale hints in priority
// order (explicit `multica-locale` cookie before browser `Accept-Language`).
func requestPreferredLocales(r *http.Request) []string {
	if r == nil {
		return nil
	}
	var out []string
	if cookie := requestCookieLocale(r); cookie != "" {
		out = append(out, cookie)
	}
	if al := strings.TrimSpace(r.Header.Get("Accept-Language")); al != "" {
		out = append(out, al)
	}
	return out
}

// tryEnqueueProjectLeadKickoff best-effort enqueues a single, hidden,
// context-aware opening turn for a Project's newly bound Lead Agent (MUL-11612).
// Runs in its own short transaction after project commit so kickoff eligibility
// or transient errors can never fail or roll back project creation.
func (h *Handler) tryEnqueueProjectLeadKickoff(
	ctx context.Context,
	project db.Project,
	leadAgent db.Agent,
	session db.ChatSession,
	createdResources []db.ProjectResource,
	isLegacyAdoption bool,
	requestLocales ...string,
) {
	if h.TaskService == nil || !leadAgent.RuntimeID.Valid || project.ArchivedAt.Valid {
		return
	}
	wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		WorkspaceID: uuidToString(project.WorkspaceID),
	})
	if !featureflags.ProjectWorkbenchEnabled(wsCtx, h.FeatureFlags) {
		return
	}
	// Verify Lead Agent invocation permission AND private-project scope for
	// both the session creator and the Lead Agent's owner BEFORE reading any
	// private resources or issues into the opening prompt.
	allowed, err := h.TaskService.MemberMayInvokeAgent(ctx, leadAgent.ID, session.CreatorID)
	if err != nil || !allowed {
		return
	}
	if project.Visibility == projectaccess.VisibilityPrivate {
		principals := []pgtype.UUID{session.CreatorID}
		if leadAgent.OwnerID.Valid {
			principals = append(principals, leadAgent.OwnerID)
		}
		hidden, herr := projectaccess.ForPrincipals(ctx, h.Queries, project.WorkspaceID, principals...)
		if herr != nil || !hidden.CanSeeProject(project.ID) {
			return
		}
	}
	// Online-only gate: if the Lead Agent's runtime is offline, silently skip
	// kickoff so the workbench stays clean and no stale greeting fires hours later.
	rt, err := h.Queries.GetAgentRuntime(ctx, leadAgent.RuntimeID)
	if err != nil || rt.Status != "online" {
		return
	}

	resources := createdResources
	if isLegacyAdoption && len(resources) == 0 {
		if loaded, rerr := h.Queries.ListProjectResources(ctx, project.ID); rerr == nil {
			resources = loaded
		}
	}

	var existingIssues []db.ListIssuesRow
	issuePrefix := ""
	if isLegacyAdoption {
		if ws, werr := h.Queries.GetWorkspace(ctx, project.WorkspaceID); werr == nil {
			issuePrefix = ws.IssuePrefix
		}
		if issues, ierr := h.Queries.ListIssues(ctx, db.ListIssuesParams{
			WorkspaceID: project.WorkspaceID,
			ProjectID:   project.ID,
			Limit:       15,
		}); ierr == nil {
			existingIssues = issues
		}
	}

	localePrefs := make([]string, 0, 1+len(requestLocales))
	if session.CreatorID.Valid {
		if owner, uerr := h.Queries.GetUser(ctx, session.CreatorID); uerr == nil {
			if lang := strings.TrimSpace(owner.Language.String); lang != "" {
				localePrefs = append(localePrefs, lang)
			}
		}
	}
	localePrefs = append(localePrefs, requestLocales...)
	_, memberLanguageLabel := service.ResolveSupportedUILocale(localePrefs...)

	prompt := buildProjectLeadKickoffPrompt(project, resources, existingIssues, issuePrefix, isLegacyAdoption, memberLanguageLabel)
	ctxJSON, _ := json.Marshal(projectKickoffTaskContext{
		ProjectKickoff: true,
		ProjectID:      uuidToString(project.ID),
	})

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Warn("project lead kickoff: failed to begin tx", "project_id", uuidToString(project.ID), "error", err)
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	// Defense-in-depth single-shot check: never enqueue if a human message or
	// active turn already exists on this session.
	hasUserMsg, err := qtx.ChatSessionHasUserMessage(ctx, session.ID)
	if err != nil || hasUserMsg {
		return
	}
	hasActive, err := qtx.HasActiveChatTaskInSession(ctx, session.ID)
	if err != nil || hasActive {
		return
	}

	task, err := h.TaskService.EnqueueAutomatedChatTurnTx(ctx, qtx, service.AutomatedChatTurnParams{
		ChatSessionID: session.ID,
		RequesterID:   session.CreatorID,
		Content:       prompt,
		MessageKind:   protocol.ChatMessageKindProjectKickoff,
		TaskContext:   ctxJSON,
		// Match direct chat priority. A message sent before claim must stay
		// behind the opening turn just as it does after claim.
		Priority: 2,
	})
	if err != nil {
		slog.Warn("project lead kickoff skipped", "project_id", uuidToString(project.ID), "error", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Warn("project lead kickoff commit failed", "project_id", uuidToString(project.ID), "error", err)
		return
	}
	h.TaskService.FinalizeAutomatedChatTurnEnqueue(ctx, task)
}

func formatProjectResourceSummary(res db.ProjectResource) string {
	var ref map[string]any
	_ = json.Unmarshal(res.ResourceRef, &ref)
	label := strings.TrimSpace(res.Label.String)
	switch res.ResourceType {
	case "github_repo":
		url, _ := ref["url"].(string)
		branch, _ := ref["ref"].(string)
		if label != "" && url != "" {
			if branch != "" {
				return fmt.Sprintf("GitHub repo: %s (%s, ref: %s)", label, url, branch)
			}
			return fmt.Sprintf("GitHub repo: %s (%s)", label, url)
		}
		if url != "" {
			if branch != "" {
				return fmt.Sprintf("GitHub repo: %s (ref: %s)", url, branch)
			}
			return fmt.Sprintf("GitHub repo: %s", url)
		}
	case "local_directory":
		localPath, _ := ref["path"].(string)
		if label != "" && localPath != "" {
			return fmt.Sprintf("Local directory: %s (%s)", label, localPath)
		}
		if localPath != "" {
			return fmt.Sprintf("Local directory: %s", localPath)
		}
	}
	if label != "" {
		return fmt.Sprintf("%s: %s", res.ResourceType, label)
	}
	return res.ResourceType
}

// buildProjectLeadKickoffPrompt constructs a context-aware opening instruction
// covering all three scenarios:
//   - Legacy project first-time adoption with existing issues (status brief)
//   - New project with initial description and/or attached resources
//   - Title-only new project (ultra-concise warm icebreaker, Option A1)
func buildProjectLeadKickoffPrompt(
	project db.Project,
	resources []db.ProjectResource,
	existingIssues []db.ListIssuesRow,
	issuePrefix string,
	isLegacyAdoption bool,
	memberLanguageLabel string,
) string {
	if strings.TrimSpace(memberLanguageLabel) == "" {
		_, memberLanguageLabel = service.ResolveSupportedUILocale()
	}
	desc := strings.TrimSpace(project.Description.String)
	hasDesc := desc != ""
	hasResources := len(resources) > 0
	hasIssues := len(existingIssues) > 0

	var b strings.Builder
	fmt.Fprintf(&b, "[Project Lead Kickoff — %q]\n", project.Title)
	b.WriteString("You have just been assigned as the Lead Agent for this Project. Speak first to welcome the user proactively.\n\n")

	b.WriteString("Project Snapshot:\n")
	fmt.Fprintf(&b, "- Title: %s\n", project.Title)
	if hasDesc {
		clipped := truncateRunesWithEllipsis(desc, 2000)
		fmt.Fprintf(&b, "- Initial Overview / Context:\n%s\n", clipped)
	} else {
		b.WriteString("- Initial Overview / Context: (none provided yet)\n")
	}
	if hasResources {
		b.WriteString("- Attached Resources:\n")
		for _, res := range resources {
			fmt.Fprintf(&b, "  - %s\n", formatProjectResourceSummary(res))
		}
	}
	if hasIssues {
		fmt.Fprintf(&b, "- Existing Issues (%d shown):\n", len(existingIssues))
		for _, iss := range existingIssues {
			ident := fmt.Sprintf("#%d", iss.Number)
			if issuePrefix != "" {
				ident = fmt.Sprintf("%s-%d", issuePrefix, iss.Number)
			}
			fmt.Fprintf(&b, "  - [%s](mention://issue/%s) %s [%s]\n",
				ident, uuidToString(iss.ID), iss.Title, iss.Status)
		}
	}

	b.WriteString("\nOpening Discipline (strictly follow):\n")
	fmt.Fprintf(&b, "1. Respond in the member's UI language: %s — even if the project title, overview, resources, or existing issues are in another language. Keep exact project names, issue identifiers, and technical terms as written rather than translating them.\n", memberLanguageLabel)
	b.WriteString("2. READ-ONLY opening turn: do NOT create, update, or dispatch any issues, and do NOT modify the Project Overview yet. Wait for the user to confirm before taking write actions.\n")
	b.WriteString("3. Stay fast and lightweight: do NOT run deep repository scans or heavy shell commands during this opening greeting.\n")

	switch {
	case isLegacyAdoption && hasIssues:
		b.WriteString("4. Scenario (Existing Project Handover): Deliver a crisp status brief summarizing the current issues (in-progress, pending, or blocked — linking key issues via `[ID](mention://issue/<id>)`) and propose 2-3 prioritized next steps. Keep it scannable and concise.\n")
	case hasDesc || hasResources:
		b.WriteString("4. Scenario (New Project With Context): (a) Briefly reflect your understanding of the goal in 1-2 sentences; (b) propose 2-3 concrete next-step options (e.g. refining the Overview, breaking down the first batch of issues, or inspecting the attached repository); (c) ask at most 1 sharp clarifying question if a key prerequisite is unclear. Keep it crisp and natural — no boilerplate.\n")
	default:
		b.WriteString("4. Scenario (Title-Only New Project): Keep it ultra-concise (2-3 sentences max). Do NOT invent requirements or deliver generic capability lists. Anchor briefly on the project title and ask 1 focused opening question (e.g. the main outcome they want to achieve, or whether there is a repo/context to attach).\n")
	}
	return b.String()
}
