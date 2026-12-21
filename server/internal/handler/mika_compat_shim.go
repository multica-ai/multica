package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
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

func isMikaCompatName(name string) bool {
	if name == mikaCompatDefaultName {
		return true
	}
	suffix, ok := strings.CutPrefix(name, mikaCompatDefaultName+" ")
	if !ok || suffix == "" {
		return false
	}
	n, err := strconv.Atoi(suffix)
	return err == nil && n >= 2
}

func nextAvailableMikaCompatName(existing []db.Agent) string {
	taken := make(map[string]struct{}, len(existing))
	for _, a := range existing {
		if !a.ArchivedAt.Valid {
			taken[a.Name] = struct{}{}
		}
	}
	if _, exists := taken[mikaCompatDefaultName]; !exists {
		return mikaCompatDefaultName
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s %d", mikaCompatDefaultName, i)
		if _, exists := taken[candidate]; !exists {
			return candidate
		}
	}
}

func isMikaCompatBootstrapAgent(a db.Agent, runtimeID pgtype.UUID, model string) bool {
	if a.ArchivedAt.Valid || a.Kind != "user" {
		return false
	}
	if !isMikaCompatName(a.Name) {
		return false
	}
	if !a.RuntimeID.Valid || a.RuntimeID != runtimeID {
		return false
	}
	if model != "" && a.Model.String != model {
		return false
	}
	// Only match agents whose instructions came from the compat shim or a
	// graduated Mika row — never hijack an unrelated custom agent that happens
	// to share the name "Mika".
	expectedHeader := fmt.Sprintf("You are %s, the Chief of Staff for a Multica workspace.", a.Name)
	return strings.HasPrefix(a.Instructions, expectedHeader)
}

// CreateMikaAgent is the M1 compatibility shim for POST /api/agents/mika.
// It enforces the same chat-owner gate as CreateChatSession, creates (or
// reuses a matching) ordinary user agent with no system_key, and opens (or
// reuses) a single blank chat session for the caller.
func (h *Handler) CreateMikaAgent(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	if !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return
	}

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

func (h *Handler) findReusableMikaCompatAgent(
	r *http.Request,
	agents []db.Agent,
	runtimeID pgtype.UUID,
	model, userID, workspaceID string,
) (db.Agent, bool) {
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	originator := h.invokeOriginatorFromRequest(r, actorType, actorID)
	for _, existing := range agents {
		if !isMikaCompatBootstrapAgent(existing, runtimeID, model) {
			continue
		}
		if h.canInvokeAgent(r.Context(), existing, actorType, actorID, originator, workspaceID) {
			return existing, true
		}
	}
	return db.Agent{}, false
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
	model := strings.TrimSpace(req.Model)

	// Fast path: reuse an existing workspace Mika compat/graduated agent on the
	// requested runtime when the caller is allowed to invoke it.
	if existingAgents, err := h.Queries.ListAgents(r.Context(), wsUUID); err == nil {
		if match, found := h.findReusableMikaCompatAgent(r, existingAgents, runtimeID, model, userID, workspaceID); found {
			return match, false, true
		}
	} else {
		writeError(w, http.StatusInternalServerError, "failed to look up workspace agents")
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

	createParams := db.CreateAgentParams{
		WorkspaceID:          wsUUID,
		Description:          description,
		AvatarUrl:            avatarURL,
		RuntimeMode:          runtime.RuntimeMode,
		RuntimeConfig:        []byte("{}"),
		RuntimeID:            runtime.ID,
		Visibility:           "workspace",
		PermissionMode:       pgtype.Text{String: permissionModePublicTo, Valid: true},
		MaxConcurrentTasks:   mikaCompatMaxConcurrency,
		OwnerID:              parseUUID(userID),
		ConversationStarters: []byte("[]"),
		Model:                pgtype.Text{String: model, Valid: model != ""},
	}
	if err := h.initEmptyAgentSecrets(wsUUID, &createParams); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt agent settings")
		return db.Agent{}, false, false
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start agent create transaction")
		return db.Agent{}, false, false
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	// Serialize concurrent compat bootstrap creations per workspace, then lock
	// workspace before runtime to preserve global lock ordering against
	// workspace deletion and runtime access revocation.
	if _, err := tx.Exec(r.Context(),
		"SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
		"mika-compat-agent:"+workspaceID,
	); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock workspace agent bootstrap")
		return db.Agent{}, false, false
	}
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

	lockedAgents, err := qtx.ListAgents(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to look up workspace agents")
		return db.Agent{}, false, false
	}
	if match, found := h.findReusableMikaCompatAgent(r, lockedAgents, runtimeID, model, userID, workspaceID); found {
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to commit agent lookup")
			return db.Agent{}, false, false
		}
		return match, false, true
	}

	agentName := nextAvailableMikaCompatName(lockedAgents)
	createParams.Name = agentName
	createParams.Instructions = mikamigration.ComposeGraduatedInstructions(agentName, "")
	createParams.RuntimeMode = runtime.RuntimeMode
	createParams.RuntimeID = runtime.ID

	created, err := qtx.CreateAgent(r.Context(), createParams)
	if err != nil {
		if isAgentNameConflict(err) {
			writeError(w, http.StatusConflict, "agent name conflict")
			return db.Agent{}, false, false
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

	session, sessionCreated, err := h.getOrCreateMikaCompatSession(r.Context(), agent, workspaceID, userID, sessionTitle)
	if err != nil {
		slog.Warn("legacy mika compat: get-or-create session failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to open agent conversation")
		return
	}
	if sessionCreated {
		resolvedSessionID := uuidToString(session.ID)
		h.publishChat(protocol.EventChatSessionCreated, workspaceID, "member", userID, resolvedSessionID, protocol.ChatSessionCreatedPayload{
			WorkspaceID:   workspaceID,
			ChatSessionID: resolvedSessionID,
			AgentID:       uuidToString(session.AgentID),
			CreatorID:     uuidToString(session.CreatorID),
			Title:         session.Title,
		})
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
) (db.ChatSession, bool, error) {
	wsUUID := parseUUID(workspaceID)
	creatorUUID := parseUUID(userID)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.ChatSession{}, false, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	// Serialize concurrent retries for the same (workspace, creator, agent) so
	// two simultaneous requests converge on a single blank session instead of
	// both passing the empty-session check under LockWorkspaceForChatSessionCreate's
	// shared FOR KEY SHARE lock.
	if _, err := tx.Exec(ctx,
		"SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
		emptyChatSessionReuseLockKey(workspaceID, userID, uuidToString(agent.ID)),
	); err != nil {
		return db.ChatSession{}, false, err
	}
	if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, wsUUID); err != nil {
		return db.ChatSession{}, false, err
	}
	if existing, err := qtx.GetOldestEmptyActiveChatSessionForCreatorAgent(ctx, db.GetOldestEmptyActiveChatSessionForCreatorAgentParams{
		WorkspaceID: wsUUID,
		CreatorID:   creatorUUID,
		AgentID:     agent.ID,
	}); err == nil {
		if err := tx.Commit(ctx); err != nil {
			return db.ChatSession{}, false, err
		}
		return existing, false, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return db.ChatSession{}, false, err
	}

	created, err := qtx.CreateChatSession(ctx, db.CreateChatSessionParams{
		ID:          dbid.NewV7(),
		WorkspaceID: wsUUID,
		AgentID:     agent.ID,
		CreatorID:   creatorUUID,
		Title:       strings.TrimSpace(title),
	})
	if err != nil {
		return db.ChatSession{}, false, err
	}
	created, err = qtx.MarkChatSessionExplicitlyCreated(ctx, created.ID)
	if err != nil {
		return db.ChatSession{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.ChatSession{}, false, err
	}
	return created, true, nil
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
