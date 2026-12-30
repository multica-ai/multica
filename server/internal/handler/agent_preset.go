package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Agent presets. See internal/service/agent_preset.go for the merge rules.
//
// Who may do what:
//   - Any workspace member may list and read presets.
//   - Only a workspace owner or admin may create, edit or delete one: a preset
//     shapes every agent that inherits from it or allows it.
//   - Binding presets to an agent (its base, and the run presets it allows) is
//     an agent-management action: the agent's owner or a workspace admin.
//   - Selecting a run preset on an issue or a chat session is open to whoever
//     may edit it, but the preset only applies when the agent that claims the
//     run allows it. That allow list is how an owner keeps control.
//   - On a machine whose runs need a second factor, changing what its agents
//     get from presets needs a running verification, like changing the agents
//     themselves (verifyAgentUpdate). Selecting an allowed run preset does not:
//     its settings were verified, and the run itself is still held.

const (
	agentPresetBindingBase = "base"
	agentPresetBindingRun  = "run"
)

// AgentPresetResponse is one preset.
type AgentPresetResponse struct {
	ID          string                 `json:"id"`
	WorkspaceID string                 `json:"workspace_id"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	ParentID    *string                `json:"parent_id"`
	Settings    service.PresetSettings `json:"settings"`
	CreatedAt   string                 `json:"created_at"`
	UpdatedAt   string                 `json:"updated_at"`
}

func agentPresetToResponse(p db.AgentPreset) AgentPresetResponse {
	settings, _ := service.ParsePresetSettings(p.Settings)
	if settings.CustomArgs == nil {
		settings.CustomArgs = []string{}
	}
	return AgentPresetResponse{
		ID:          uuidToString(p.ID),
		WorkspaceID: uuidToString(p.WorkspaceID),
		Name:        p.Name,
		Description: p.Description,
		ParentID:    uuidToPtr(p.ParentID),
		Settings:    settings,
		CreatedAt:   timestampToString(p.CreatedAt),
		UpdatedAt:   timestampToString(p.UpdatedAt),
	}
}

// AgentPresetRequest creates or replaces a preset.
type AgentPresetRequest struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	ParentID    *string         `json:"parent_id"`
	Settings    json.RawMessage `json:"settings"`
}

func (h *Handler) requirePresetWorkspace(w http.ResponseWriter, r *http.Request, roles ...string) (pgtype.UUID, db.Member, bool) {
	if _, ok := requireUserID(w, r); !ok {
		return pgtype.UUID{}, db.Member{}, false
	}
	workspaceID := h.resolveWorkspaceID(r)
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id is required")
		return pgtype.UUID{}, db.Member{}, false
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return pgtype.UUID{}, db.Member{}, false
	}
	member, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", roles...)
	if !ok {
		return pgtype.UUID{}, db.Member{}, false
	}
	return wsUUID, member, true
}

func (h *Handler) ListAgentPresets(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requirePresetWorkspace(w, r, "owner", "admin", "member")
	if !ok {
		return
	}
	presets, err := h.Queries.ListAgentPresets(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list presets")
		return
	}
	out := make([]AgentPresetResponse, 0, len(presets))
	for _, p := range presets {
		out = append(out, agentPresetToResponse(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"presets": out})
}

// loadPresetRef resolves a preset by UUID or by name within the workspace.
func (h *Handler) loadPresetRef(r *http.Request, wsUUID pgtype.UUID, ref string) (db.AgentPreset, error) {
	ref = strings.TrimSpace(ref)
	if id, err := parseUUIDStrict(ref); err == nil {
		return h.Queries.GetAgentPresetInWorkspace(r.Context(), db.GetAgentPresetInWorkspaceParams{ID: id, WorkspaceID: wsUUID})
	}
	return h.Queries.GetAgentPresetByName(r.Context(), db.GetAgentPresetByNameParams{WorkspaceID: wsUUID, Name: ref})
}

func (h *Handler) GetAgentPreset(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requirePresetWorkspace(w, r, "owner", "admin", "member")
	if !ok {
		return
	}
	p, err := h.loadPresetRef(r, wsUUID, chi.URLParam(r, "presetId"))
	if err != nil {
		writePresetLoadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, agentPresetToResponse(p))
}

func writePresetLoadError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "preset not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "failed to load preset")
}

// validatePresetRequest checks the request and returns the parsed parent and
// the canonical settings document to store.
func (h *Handler) validatePresetRequest(w http.ResponseWriter, r *http.Request, wsUUID pgtype.UUID, selfID pgtype.UUID, req AgentPresetRequest) (pgtype.UUID, []byte, bool) {
	if err := service.ValidatePresetName(req.Name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return pgtype.UUID{}, nil, false
	}
	if len([]rune(req.Description)) > service.MaxPresetDescriptionRunes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("description must be at most %d characters", service.MaxPresetDescriptionRunes))
		return pgtype.UUID{}, nil, false
	}
	settings, err := service.ParsePresetSettings(req.Settings)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return pgtype.UUID{}, nil, false
	}
	stored, err := json.Marshal(settings)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode settings")
		return pgtype.UUID{}, nil, false
	}
	var parent pgtype.UUID
	if req.ParentID != nil && strings.TrimSpace(*req.ParentID) != "" {
		p, err := h.loadPresetRef(r, wsUUID, *req.ParentID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "parent preset not found")
				return pgtype.UUID{}, nil, false
			}
			writeError(w, http.StatusInternalServerError, "failed to load parent preset")
			return pgtype.UUID{}, nil, false
		}
		parent = p.ID
		// The parent's own chain must be sound, must not pass through the
		// preset being edited, and must leave room for this preset.
		chain, err := service.LoadPresetChain(r.Context(), h.Queries, wsUUID, parent)
		if err != nil {
			if errors.Is(err, service.ErrPresetCycle) || errors.Is(err, service.ErrPresetTooDeep) || errors.Is(err, service.ErrPresetMissing) {
				writeError(w, http.StatusBadRequest, "parent preset: "+err.Error())
				return pgtype.UUID{}, nil, false
			}
			writeError(w, http.StatusInternalServerError, "failed to load parent preset chain")
			return pgtype.UUID{}, nil, false
		}
		if selfID.Valid {
			for _, ancestor := range chain {
				if ancestor.ID == selfID {
					writeError(w, http.StatusBadRequest, service.ErrPresetCycle.Error())
					return pgtype.UUID{}, nil, false
				}
			}
		}
		if len(chain)+1 > service.MaxPresetDepth {
			writeError(w, http.StatusBadRequest, service.ErrPresetTooDeep.Error())
			return pgtype.UUID{}, nil, false
		}
	}
	return parent, stored, true
}

func (h *Handler) CreateAgentPreset(w http.ResponseWriter, r *http.Request) {
	wsUUID, member, ok := h.requirePresetWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	var req AgentPresetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	parent, stored, ok := h.validatePresetRequest(w, r, wsUUID, pgtype.UUID{}, req)
	if !ok {
		return
	}
	p, err := h.Queries.CreateAgentPreset(r.Context(), db.CreateAgentPresetParams{
		WorkspaceID: wsUUID,
		Name:        req.Name,
		Description: req.Description,
		Settings:    stored,
		ParentID:    parent,
		CreatedBy:   member.UserID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a preset with this name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create preset")
		return
	}
	writeJSON(w, http.StatusCreated, agentPresetToResponse(p))
}

func (h *Handler) UpdateAgentPreset(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requirePresetWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	existing, err := h.loadPresetRef(r, wsUUID, chi.URLParam(r, "presetId"))
	if err != nil {
		writePresetLoadError(w, err)
		return
	}
	var req AgentPresetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	parent, stored, ok := h.validatePresetRequest(w, r, wsUUID, existing.ID, req)
	if !ok {
		return
	}
	if parent.Valid && parent == existing.ID {
		writeError(w, http.StatusBadRequest, service.ErrPresetCycle.Error())
		return
	}
	if !h.verifyPresetUpdate(w, r, existing, parent, stored) {
		return
	}
	p, err := h.Queries.UpdateAgentPreset(r.Context(), db.UpdateAgentPresetParams{
		ID:          existing.ID,
		WorkspaceID: wsUUID,
		Name:        req.Name,
		Description: req.Description,
		Settings:    stored,
		ParentID:    parent,
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a preset with this name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update preset")
		return
	}
	writeJSON(w, http.StatusOK, agentPresetToResponse(p))
}

// verifyPresetUpdate guards a preset edit that changes what runs do on a
// protected machine: it reaches every agent bound to the preset or to one that
// extends it. A new name or description changes no run.
func (h *Handler) verifyPresetUpdate(w http.ResponseWriter, r *http.Request, existing db.AgentPreset, parent pgtype.UUID, settings []byte) bool {
	if !h.runVerificationEnabled(r) || (parent == existing.ParentID && sameJSON(settings, existing.Settings)) {
		return true
	}
	runtimeIDs, err := h.Queries.ListRuntimeIDsForAgentPreset(r.Context(), db.ListRuntimeIDsForAgentPresetParams{
		PresetID: existing.ID, WorkspaceID: existing.WorkspaceID,
	})
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return false
	}
	return h.requireMachineGrant(w, r, runtimeIDs...)
}

func (h *Handler) DeleteAgentPreset(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requirePresetWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	existing, err := h.loadPresetRef(r, wsUUID, chi.URLParam(r, "presetId"))
	if err != nil {
		writePresetLoadError(w, err)
		return
	}
	deps, err := h.Queries.CountAgentPresetDependents(r.Context(), db.CountAgentPresetDependentsParams{WorkspaceID: wsUUID, ParentID: existing.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check preset usage")
		return
	}
	if deps.ChildPresets > 0 || deps.Bindings > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("preset is still in use by %d preset(s) and %d agent binding(s); remove those first", deps.ChildPresets, deps.Bindings))
		return
	}
	if err := h.Queries.DeleteAgentPreset(r.Context(), db.DeleteAgentPresetParams{ID: existing.ID, WorkspaceID: wsUUID}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete preset")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AgentPresetsResponse is an agent's preset bindings and the settings a run
// of the agent resolves to without a run preset.
type AgentPresetsResponse struct {
	Base       *AgentPresetResponse     `json:"base"`
	RunPresets []AgentPresetResponse    `json:"run_presets"`
	Effective  service.ResolvedSettings `json:"effective"`
}

// SetAgentPresetsRequest replaces an agent's bindings.
type SetAgentPresetsRequest struct {
	BasePresetID *string  `json:"base_preset_id"`
	RunPresetIDs []string `json:"run_preset_ids"`
}

func (h *Handler) GetAgentPresets(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	h.writeAgentPresets(w, r, agent)
}

func (h *Handler) writeAgentPresets(w http.ResponseWriter, r *http.Request, agent db.Agent) {
	bindings, err := h.Queries.ListAgentPresetBindings(r.Context(), agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent presets")
		return
	}
	resp := AgentPresetsResponse{RunPresets: []AgentPresetResponse{}}
	var layers []service.SettingsLayer
	for _, b := range bindings {
		p, err := h.Queries.GetAgentPresetInWorkspace(r.Context(), db.GetAgentPresetInWorkspaceParams{ID: b.PresetID, WorkspaceID: agent.WorkspaceID})
		if err != nil {
			continue
		}
		pr := agentPresetToResponse(p)
		switch b.Kind {
		case agentPresetBindingBase:
			resp.Base = &pr
			if chain, err := service.LoadPresetChain(r.Context(), h.Queries, agent.WorkspaceID, p.ID); err == nil {
				layers = append(layers, service.PresetChainLayers(chain, service.SettingsSourceBasePrefix)...)
			}
		case agentPresetBindingRun:
			resp.RunPresets = append(resp.RunPresets, pr)
		}
	}
	// The agent's own args are shown masked, as on the agent resource: a
	// credential in them is never echoed here.
	customArgs, err := h.agentCustomArgs(agent)
	if err != nil {
		customArgs = []string{}
	}
	masked, _ := agentsecret.MaskArgs(customArgs)
	layers = append(layers, service.AgentSettingsLayer(agent, masked))
	resp.Effective = service.ResolveAgentSettings(layers)
	writeJSON(w, http.StatusOK, resp)
}

type presetBinding struct {
	id   pgtype.UUID
	kind string
}

// verifyPresetBindings guards a change of the presets an agent on a protected
// machine inherits from or allows. Sending the same bindings again is free.
func (h *Handler) verifyPresetBindings(w http.ResponseWriter, r *http.Request, agent db.Agent, want []presetBinding) bool {
	if !h.runVerificationEnabled(r) || !agent.RuntimeID.Valid {
		return true
	}
	stored, err := h.Queries.ListAgentPresetBindings(r.Context(), agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent presets")
		return false
	}
	same := len(stored) == len(want) && !slices.ContainsFunc(stored, func(b db.AgentPresetBinding) bool {
		return !slices.Contains(want, presetBinding{id: b.PresetID, kind: b.Kind})
	})
	return same || h.requireMachineGrant(w, r, agent.RuntimeID)
}

func (h *Handler) SetAgentPresets(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}
	// System agents are server-owned execution carriers; their settings come
	// from the server, not from workspace presets.
	if agent.Kind == "system" {
		writeError(w, http.StatusBadRequest, "presets cannot be bound to a system agent")
		return
	}
	var req SetAgentPresetsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var want []presetBinding
	if req.BasePresetID != nil && strings.TrimSpace(*req.BasePresetID) != "" {
		p, err := h.loadPresetRef(r, agent.WorkspaceID, *req.BasePresetID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "base preset not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load base preset")
			return
		}
		if _, err := service.LoadPresetChain(r.Context(), h.Queries, agent.WorkspaceID, p.ID); err != nil {
			writeError(w, http.StatusBadRequest, "base preset: "+err.Error())
			return
		}
		want = append(want, presetBinding{id: p.ID, kind: agentPresetBindingBase})
	}
	seen := map[[16]byte]bool{}
	for _, ref := range req.RunPresetIDs {
		p, err := h.loadPresetRef(r, agent.WorkspaceID, ref)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("run preset %q not found", ref))
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load run preset")
			return
		}
		if seen[p.ID.Bytes] {
			continue
		}
		seen[p.ID.Bytes] = true
		want = append(want, presetBinding{id: p.ID, kind: agentPresetBindingRun})
	}
	if !h.verifyPresetBindings(w, r, agent, want) {
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	if err := qtx.DeleteAgentPresetBindings(r.Context(), agent.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to clear agent presets")
		return
	}
	for _, b := range want {
		if err := qtx.AddAgentPresetBinding(r.Context(), db.AddAgentPresetBindingParams{
			AgentID:     agent.ID,
			PresetID:    b.id,
			Kind:        b.kind,
			WorkspaceID: agent.WorkspaceID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to bind preset")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit")
		return
	}
	h.writeAgentPresets(w, r, agent)
}

// RunPresetRequest selects (or, with null or "", clears) the run preset of an
// issue or chat session.
type RunPresetRequest struct {
	PresetID *string `json:"preset_id"`
}

// RunPresetResponse reports the selection.
type RunPresetResponse struct {
	Preset *AgentPresetResponse `json:"preset"`
}

// checkRunPresetAllowed refuses a selection the given agent does not allow,
// naming the presets it does. An invalid agent ID (unassigned issue) passes:
// the check happens again at claim.
func (h *Handler) checkRunPresetAllowed(w http.ResponseWriter, r *http.Request, agentID pgtype.UUID, preset db.AgentPreset) bool {
	if !agentID.Valid {
		return true
	}
	bindings, err := h.Queries.ListAgentPresetBindings(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent presets")
		return false
	}
	var allowed []string
	for _, b := range bindings {
		if b.Kind != agentPresetBindingRun {
			continue
		}
		if b.PresetID == preset.ID {
			return true
		}
		if p, err := h.Queries.GetAgentPresetInWorkspace(r.Context(), db.GetAgentPresetInWorkspaceParams{ID: b.PresetID, WorkspaceID: preset.WorkspaceID}); err == nil {
			allowed = append(allowed, p.Name)
		}
	}
	if len(allowed) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("the assigned agent allows no run presets; its owner can allow %q first", preset.Name))
	} else {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("the assigned agent does not allow run preset %q; it allows: %s", preset.Name, strings.Join(allowed, ", ")))
	}
	return false
}

func (h *Handler) GetIssueRunPreset(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	row, err := h.Queries.GetIssueRunPreset(r.Context(), issue.ID)
	h.writeRunPresetSelection(w, r, issue.WorkspaceID, row.PresetID, err)
}

func (h *Handler) writeRunPresetSelection(w http.ResponseWriter, r *http.Request, wsUUID, presetID pgtype.UUID, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, RunPresetResponse{})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load run preset")
		return
	}
	p, err := h.Queries.GetAgentPresetInWorkspace(r.Context(), db.GetAgentPresetInWorkspaceParams{ID: presetID, WorkspaceID: wsUUID})
	if err != nil {
		writeJSON(w, http.StatusOK, RunPresetResponse{})
		return
	}
	pr := agentPresetToResponse(p)
	writeJSON(w, http.StatusOK, RunPresetResponse{Preset: &pr})
}

func (h *Handler) SetIssueRunPreset(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	var req RunPresetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.PresetID == nil || strings.TrimSpace(*req.PresetID) == "" {
		if err := h.Queries.ClearIssueRunPreset(r.Context(), db.ClearIssueRunPresetParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to clear run preset")
			return
		}
		writeJSON(w, http.StatusOK, RunPresetResponse{})
		return
	}
	if !h.applyIssueRunPresetUpdate(w, r, issue, req.PresetID, issue.AssigneeType, issue.AssigneeID) {
		return
	}
	row, err := h.Queries.GetIssueRunPreset(r.Context(), issue.ID)
	h.writeRunPresetSelection(w, r, issue.WorkspaceID, row.PresetID, err)
}

func (h *Handler) GetChatSessionRunPreset(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, ctxWorkspaceID(r.Context()), chi.URLParam(r, "sessionId"))
	if !ok {
		return
	}
	row, err := h.Queries.GetChatSessionRunPreset(r.Context(), session.ID)
	h.writeRunPresetSelection(w, r, session.WorkspaceID, row.PresetID, err)
}

func (h *Handler) SetChatSessionRunPreset(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, ctxWorkspaceID(r.Context()), chi.URLParam(r, "sessionId"))
	if !ok {
		return
	}
	var req RunPresetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.PresetID == nil || strings.TrimSpace(*req.PresetID) == "" {
		if err := h.Queries.ClearChatSessionRunPreset(r.Context(), db.ClearChatSessionRunPresetParams{ChatSessionID: session.ID, WorkspaceID: session.WorkspaceID}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to clear run preset")
			return
		}
		writeJSON(w, http.StatusOK, RunPresetResponse{})
		return
	}
	p, err := h.loadPresetRef(r, session.WorkspaceID, *req.PresetID)
	if err != nil {
		writePresetLoadError(w, err)
		return
	}
	if !h.checkRunPresetAllowed(w, r, session.AgentID, p) {
		return
	}
	if _, err := h.Queries.SetChatSessionRunPreset(r.Context(), db.SetChatSessionRunPresetParams{
		ChatSessionID: session.ID,
		WorkspaceID:   session.WorkspaceID,
		PresetID:      p.ID,
		SetBy:         parseUUIDOrInvalid(userID),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to set run preset")
		return
	}
	pr := agentPresetToResponse(p)
	writeJSON(w, http.StatusOK, RunPresetResponse{Preset: &pr})
}

// resolveRunPresetForAssignee resolves an optional run preset reference for a
// new issue and checks that the assignee allows it. It returns an invalid UUID
// when no preset was given.
func (h *Handler) resolveRunPresetForAssignee(w http.ResponseWriter, r *http.Request, wsUUID pgtype.UUID, ref *string, assigneeType pgtype.Text, assigneeID pgtype.UUID) (pgtype.UUID, bool) {
	if ref == nil || strings.TrimSpace(*ref) == "" {
		return pgtype.UUID{}, true
	}
	p, err := h.loadPresetRef(r, wsUUID, *ref)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "run preset not found")
			return pgtype.UUID{}, false
		}
		writeError(w, http.StatusInternalServerError, "failed to load run preset")
		return pgtype.UUID{}, false
	}
	var agentID pgtype.UUID
	if assigneeType.Valid && assigneeType.String == "agent" {
		agentID = assigneeID
	}
	if !h.checkRunPresetAllowed(w, r, agentID, p) {
		return pgtype.UUID{}, false
	}
	return p.ID, true
}

// applyIssueRunPresetUpdate sets or clears an issue's run preset as part of an
// issue update.
func (h *Handler) applyIssueRunPresetUpdate(w http.ResponseWriter, r *http.Request, issue db.Issue, ref *string, assigneeType pgtype.Text, assigneeID pgtype.UUID) bool {
	if ref == nil || strings.TrimSpace(*ref) == "" {
		if err := h.Queries.ClearIssueRunPreset(r.Context(), db.ClearIssueRunPresetParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to clear run preset")
			return false
		}
		return true
	}
	presetID, ok := h.resolveRunPresetForAssignee(w, r, issue.WorkspaceID, ref, assigneeType, assigneeID)
	if !ok {
		return false
	}
	if _, err := h.Queries.SetIssueRunPreset(r.Context(), db.SetIssueRunPresetParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		PresetID:    presetID,
		SetBy:       parseUUIDOrInvalid(requestUserID(r)),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to set run preset")
		return false
	}
	return true
}
