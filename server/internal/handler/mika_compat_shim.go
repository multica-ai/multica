package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/mikamigration"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// M1 legacy Desktop onboarding compatibility shim (MUL-11610).
//
// Pre-upgrade Desktop builds still call POST /api/agents/mika and
// POST /api/chat/sessions/{sessionId}/onboarding during onboarding and from
// the legacy Runtimes setup card. Both handlers now produce ordinary user
// agents (kind='user', system_key=NULL) and blank chat sessions with zero
// hidden kickoff or opening messages, so older Desktop builds finish smoothly
// without writing new legacy Mika state. Remove this file and both routes in
// M2 once older Desktop builds have updated.

const (
	mikaCompatDefaultName    = "Mika"
	mikaCompatMaxConcurrency = 3
)

var mikaCompatDescriptions = map[string]string{
	"en": "General-purpose workspace assistant. Turns goals into issues, coordinates work, and helps get things done.",
	"zh": "通用工作区助手。把目标拆解为任务、协调执行，并协助推进日常工作。",
	"ko": "범용 워크스페이스 어시스턴트입니다. 목표를 태스크로 구체화하고 작업을 조율하며 실행을 돕습니다.",
	"ja": "汎用ワークスペースアシスタント。目標をタスクに落とし込み、作業を調整して実行を支援します。",
}

type createMikaCompatRequest struct {
	RuntimeID    string `json:"runtime_id"`
	Language     string `json:"language"`
	Model        string `json:"model"`
	SessionTitle string `json:"session_title"`
}

type mikaCompatAgentResponse struct {
	AgentResponse
	OnboardingSession *ChatSessionResponse `json:"onboarding_session,omitempty"`
}

type startMikaCompatOnboardingResponse struct {
	Started bool `json:"started"`
}

// CreateMikaAgent is the M1 compatibility shim for POST /api/agents/mika.
// It creates (or reuses) a plain ordinary user agent with no system_key and
// opens an ordinary blank chat session for the caller.
func (h *Handler) CreateMikaAgent(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())

	var req createMikaCompatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	agent, created, ok := h.resolveMikaCompatAgent(w, r, workspaceID, userID, req)
	if !ok {
		return
	}
	h.writeMikaCompatAgentResponse(w, r, agent, workspaceID, userID, req.SessionTitle, created)
}

func (h *Handler) resolveMikaCompatAgent(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID, userID string,
	req createMikaCompatRequest,
) (db.Agent, bool, bool) {
	runtimeID, ok := parseUUIDOrBadRequest(w, req.RuntimeID, "runtime_id")
	if !ok {
		return db.Agent{}, false, false
	}
	wsUUID := parseUUID(workspaceID)

	if existing, err := h.Queries.GetActiveUserAgentByNameInWorkspace(r.Context(), db.GetActiveUserAgentByNameInWorkspaceParams{
		WorkspaceID: wsUUID,
		Name:        mikaCompatDefaultName,
	}); err == nil {
		actorType, actorID := h.resolveActor(r, userID, workspaceID)
		if !h.canInvokeAgent(r.Context(), existing, actorType, actorID, h.invokeOriginatorFromRequest(r, actorType, actorID), workspaceID) {
			h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
			return db.Agent{}, false, false
		}
		return existing, false, true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to look up workspace agent")
		return db.Agent{}, false, false
	}

	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return db.Agent{}, false, false
	}
	runtime, err := h.getAgentRuntime(r.Context(), obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if err != nil || uuidToString(runtime.WorkspaceID) != workspaceID {
		writeError(w, http.StatusBadRequest, "runtime not found in this workspace")
		return db.Agent{}, false, false
	}
	if !h.canUseRuntimeForAgent(r, member, runtime) {
		writeError(w, http.StatusForbidden, "you cannot bind an agent to this runtime")
		return db.Agent{}, false, false
	}

	existingAvatars, _ := h.Queries.ListActiveAgentAvatars(r.Context(), wsUUID)
	avatarURL, ok := h.newAgentAvatar(w, r, nil, existingAvatars)
	if !ok {
		return db.Agent{}, false, false
	}

	description, ok := mikaCompatDescriptions[req.Language]
	if !ok {
		description = mikaCompatDescriptions["en"]
	}
	instructions := mikamigration.ComposeGraduatedInstructions(mikaCompatDefaultName, "")

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start agent create transaction")
		return db.Agent{}, false, false
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	// Lock workspace before runtime to preserve global lock ordering against
	// workspace deletion and runtime access revocation.
	if _, err := qtx.LockWorkspaceForChatSessionCreate(r.Context(), wsUUID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "workspace not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to lock workspace")
		}
		return db.Agent{}, false, false
	}
	runtime, err = qtx.LockAgentRuntimeForAccessChange(r.Context(), runtimeID)
	if err != nil || runtime.WorkspaceID != wsUUID {
		writeError(w, http.StatusBadRequest, "runtime not found in this workspace")
		return db.Agent{}, false, false
	}
	if !h.canUseRuntimeForAgent(r, member, runtime) {
		writeError(w, http.StatusForbidden, "you cannot bind an agent to this runtime")
		return db.Agent{}, false, false
	}

	model := strings.TrimSpace(req.Model)
	created, err := qtx.CreateAgent(r.Context(), db.CreateAgentParams{
		WorkspaceID:          wsUUID,
		Name:                 mikaCompatDefaultName,
		Description:          description,
		Instructions:         instructions,
		AvatarUrl:            avatarURL,
		RuntimeMode:          runtime.RuntimeMode,
		RuntimeConfig:        []byte("{}"),
		RuntimeID:            runtime.ID,
		Visibility:           "workspace",
		PermissionMode:       pgtype.Text{String: permissionModePublicTo, Valid: true},
		MaxConcurrentTasks:   mikaCompatMaxConcurrency,
		OwnerID:              parseUUID(userID),
		CustomEnv:            []byte("{}"),
		CustomArgs:           []byte("[]"),
		ConversationStarters: []byte("[]"),
		Model:                pgtype.Text{String: model, Valid: model != ""},
	})
	if err != nil {
		if isAgentNameConflict(err) {
			_ = tx.Rollback(r.Context())
			existing, lookupErr := h.Queries.GetActiveUserAgentByNameInWorkspace(r.Context(), db.GetActiveUserAgentByNameInWorkspaceParams{
				WorkspaceID: wsUUID,
				Name:        mikaCompatDefaultName,
			})
			if lookupErr == nil {
				actorType, actorID := h.resolveActor(r, userID, workspaceID)
				if !h.canInvokeAgent(r.Context(), existing, actorType, actorID, h.invokeOriginatorFromRequest(r, actorType, actorID), workspaceID) {
					h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
					return db.Agent{}, false, false
				}
				return existing, false, true
			}
		}
		slog.Warn("legacy mika compat agent create failed", append(logger.RequestAttrs(r), "error", err, "workspace_id", workspaceID)...)
		writeError(w, http.StatusInternalServerError, "failed to create workspace agent")
		return db.Agent{}, false, false
	}
	if err := replaceInvocationTargetsWithQueries(r.Context(), qtx, created.ID, parseUUID(userID), []targetSpec{
		{targetType: invocationTargetWorkspace, targetID: wsUUID},
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save agent access")
		return db.Agent{}, false, false
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit agent create")
		return db.Agent{}, false, false
	}

	if runtime.Status == "online" {
		h.TaskService.ReconcileAgentStatus(r.Context(), created.ID)
		if refreshed, err := h.Queries.GetAgent(r.Context(), created.ID); err == nil {
			created = refreshed
		}
	}
	return created, true, true
}

func (h *Handler) writeMikaCompatAgentResponse(
	w http.ResponseWriter,
	r *http.Request,
	agent db.Agent,
	workspaceID, userID, sessionTitle string,
	created bool,
) {
	resp := h.agentToResponse(agent)
	if err := h.enrichAgentResponseWithTargets(r.Context(), &resp, agent.ID); err != nil {
		slog.Warn("legacy mika compat: load invocation targets failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
	}
	actorType, actorID := h.resolveActor(r, uuidToString(agent.OwnerID), workspaceID)
	if err := h.redactAgentSecretsForViewer(r, agent, actorType, userID, &resp); err != nil {
		slog.Warn("legacy mika compat: redact check failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if created {
		h.publish(protocol.EventAgentCreated, workspaceID, actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})
	}

	session, err := h.getOrCreateMikaCompatSession(r.Context(), agent, workspaceID, userID, sessionTitle)
	if err != nil {
		slog.Warn("legacy mika compat: get-or-create session failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to open agent conversation")
		return
	}
	sessionResp := chatSessionToResponse(session)
	out := mikaCompatAgentResponse{AgentResponse: resp, OnboardingSession: &sessionResp}

	if created {
		writeJSON(w, http.StatusCreated, out)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getOrCreateMikaCompatSession(
	ctx context.Context,
	agent db.Agent,
	workspaceID, userID, title string,
) (db.ChatSession, error) {
	wsUUID := parseUUID(workspaceID)
	creatorUUID := parseUUID(userID)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.ChatSession{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, wsUUID); err != nil {
		return db.ChatSession{}, err
	}
	if existing, err := qtx.GetOldestActiveChatSessionForCreatorAgent(ctx, db.GetOldestActiveChatSessionForCreatorAgentParams{
		WorkspaceID: wsUUID,
		CreatorID:   creatorUUID,
		AgentID:     agent.ID,
	}); err == nil {
		if err := tx.Commit(ctx); err != nil {
			return db.ChatSession{}, err
		}
		return existing, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return db.ChatSession{}, err
	}

	created, err := qtx.CreateChatSession(ctx, db.CreateChatSessionParams{
		ID:          dbid.NewV7(),
		WorkspaceID: wsUUID,
		AgentID:     agent.ID,
		CreatorID:   creatorUUID,
		Title:       strings.TrimSpace(title),
	})
	if err != nil {
		return db.ChatSession{}, err
	}
	created, err = qtx.MarkChatSessionExplicitlyCreated(ctx, created.ID)
	if err != nil {
		return db.ChatSession{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.ChatSession{}, err
	}
	return created, nil
}

// StartMikaOnboarding is the M1 compatibility shim for
// POST /api/chat/sessions/{sessionId}/onboarding. It validates session access
// and returns a clean no-op response without writing legacy kickoff or opening
// messages, so pre-upgrade Desktop clients land on a blank chat session.
func (h *Handler) StartMikaOnboarding(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	sessionID := chi.URLParam(r, "sessionId")

	if _, ok := h.gatePublicChatSessionForUser(w, r, userID, workspaceID, sessionID); !ok {
		return
	}
	writeJSON(w, http.StatusOK, startMikaCompatOnboardingResponse{Started: false})
}
