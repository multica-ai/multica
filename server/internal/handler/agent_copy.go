package handler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The request is scoped to the destination so normal creation policies,
// billing and events always use that workspace. Never trust a previous preview.
func (h *Handler) agentCopySource(w http.ResponseWriter, r *http.Request) (db.Agent, bool) {
	target := h.resolveWorkspaceID(r)
	if r.Header.Get("X-Agent-ID") != "" || isMachineCredentialActor(r) || isTaskTokenRequest(r) {
		writeError(w, 403, "only users can copy agents")
		return db.Agent{}, false
	}
	if _, ok := h.requireWorkspaceRole(w, r, target, "workspace not found", "owner", "admin", "member"); !ok {
		return db.Agent{}, false
	}
	source, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("source_workspace_id"), "source workspace id")
	if !ok {
		return db.Agent{}, false
	}
	dest, ok := parseUUIDOrBadRequest(w, target, "workspace id")
	if !ok {
		return db.Agent{}, false
	}
	if source == dest {
		writeError(w, 400, "choose another workspace")
		return db.Agent{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "agent id")
	if !ok {
		return db.Agent{}, false
	}
	sourceID := uuidToString(source)
	member, ok := h.requireWorkspaceRole(w, r, sourceID, "agent not found", "owner", "admin", "member")
	if !ok {
		return db.Agent{}, false
	}
	a, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: id, WorkspaceID: source})
	if err != nil || a.ArchivedAt.Valid || a.SystemKey.String != "" {
		if err != nil && writeQueryCancellation(w, r, err) {
			return db.Agent{}, false
		}
		writeError(w, 404, "agent not found")
		return db.Agent{}, false
	}
	// Only the owner or an administrator can manage an agent. Both can
	// also read private agents; reuse the same membership for both checks.
	if !h.canManageAgentAsMember(w, r, a, member) {
		return db.Agent{}, false
	}
	if !memberAllowedToViewAgent(a, nil, requestUserID(r), member.Role) {
		writeError(w, 403, "agent access denied")
		return db.Agent{}, false
	}
	return a, true
}

// Project only portable values. Uploaded avatars, credentials, access lists
// and runtime overrides must not travel in the preview, even for the owner.
type agentCopyPreview struct {
	Version               string                     `json:"source_version,omitempty"`
	MaxConcurrentTasks    int32                      `json:"max_concurrent_tasks"`
	ToolDetailsVisibility string                     `json:"tool_details_visibility"`
	Name                  string                     `json:"name"`
	Description           string                     `json:"description"`
	Instructions          string                     `json:"instructions"`
	Avatar                string                     `json:"avatar_url,omitempty"`
	Starters              []AgentConversationStarter `json:"conversation_starters"`
	SkillNames            []string                   `json:"skill_names"`
	ThinkingLevel         string                     `json:"thinking_level"`
	ServiceTier           string                     `json:"service_tier"`
	Model                 string                     `json:"model"`
}

func (h *Handler) PreviewAgentCopy(w http.ResponseWriter, r *http.Request) {
	a, ok := h.agentCopySource(w, r)
	if !ok {
		return
	}
	if p, ok := buildAgentCopyPreview(w, r, h.Queries, a); ok {
		writeJSON(w, 200, p)
	}
}

// Hash only the portable snapshot. Activity, presence and credentials must
// neither invalidate a draft nor contribute to the client-visible fingerprint.
func buildAgentCopyPreview(w http.ResponseWriter, r *http.Request, q *db.Queries, a db.Agent) (agentCopyPreview, bool) {
	skills, err := q.ListAgentSkillSummaries(r.Context(), a.ID)
	if err != nil {
		writeError(w, 500, "failed to read agent skills")
		return agentCopyPreview{}, false
	}
	p := agentCopyPreview{Name: a.Name, Description: a.Description, Instructions: a.Instructions, Model: a.Model.String, ThinkingLevel: a.ThinkingLevel.String, ServiceTier: a.ServiceTier.String, SkillNames: []string{}}
	if strings.HasPrefix(a.AvatarUrl.String, agentEmojiAvatarPrefix) {
		p.Avatar = a.AvatarUrl.String
	}
	if len(a.ConversationStarters) > 0 {
		if err := json.Unmarshal(a.ConversationStarters, &p.Starters); err != nil {
			writeError(w, 500, "invalid conversation starters")
			return agentCopyPreview{}, false
		}
	}
	if p.Starters == nil {
		p.Starters = []AgentConversationStarter{}
	}
	for _, s := range skills {
		if s.Enabled && s.WorkspaceID == a.WorkspaceID {
			p.SkillNames = append(p.SkillNames, s.Name)
		}
	}
	p.MaxConcurrentTasks = a.MaxConcurrentTasks
	p.ToolDetailsVisibility = a.ToolDetailsVisibility
	data, err := json.Marshal(p)
	if err != nil {
		writeError(w, 500, "failed to encode agent preview")
		return agentCopyPreview{}, false
	}
	p.Version = fmt.Sprintf("%x", sha256.Sum256(data))
	return p, true
}

type agentCopyCheck struct {
	source  db.Agent
	version string
}

func (c *agentCopyCheck) validate(w http.ResponseWriter, r *http.Request, q *db.Queries) bool {
	current, err := q.GetAgentForUpdate(r.Context(), c.source.ID)
	if err != nil || current.WorkspaceID != c.source.WorkspaceID || current.ArchivedAt.Valid || current.SystemKey.String != "" {
		writeError(w, 404, "agent not found")
		return false
	}
	p, ok := buildAgentCopyPreview(w, r, q, current)
	if !ok {
		return false
	}
	if c.version != p.Version || current.OwnerID != c.source.OwnerID || current.MaxConcurrentTasks != c.source.MaxConcurrentTasks || current.ToolDetailsVisibility != c.source.ToolDetailsVisibility {
		writeErrorCode(w, http.StatusPreconditionFailed, "agent_copy_source_changed", "source configuration changed; restart the copy")
		return false
	}
	return true
}

func (h *Handler) CopyAgentToWorkspace(w http.ResponseWriter, r *http.Request) {
	a, ok := h.agentCopySource(w, r)
	if !ok {
		return
	}
	var req CreateAgentRequest
	fields, err := decodeJSONBodyWithRawFields(r.Body, &req)
	if err != nil {
		writeError(w, 400, "invalid request body")
		return
	}
	var version string
	if json.Unmarshal(fields["source_version"], &version) != nil || version == "" {
		writeError(w, 400, "source version required")
		return
	}
	delete(fields, "source_version")
	// Allow only editable destination fields. A Qoder selection is supplied by
	// the destination picker, never by the source runtime.
	for key := range fields {
		switch key {
		case "name", "description", "instructions", "conversation_starters", "avatar_url", "runtime_id", "model", "thinking_level", "service_tier", "permission_mode", "invocation_targets", "skill_ids":
		case "runtime_config":
			cfg, ok := req.RuntimeConfig.(map[string]any)
			if v, isString := cfg["qoder_agent_id"].(string); !ok || len(cfg) != 1 || !isString || v == "" {
				writeError(w, 400, "invalid runtime selection")
				return
			}
		default:
			writeError(w, 400, "unsupported agent copy field")
			return
		}
	}
	if validateAgentMaxConcurrentTasks(a.MaxConcurrentTasks) == nil {
		req.MaxConcurrentTasks = a.MaxConcurrentTasks
		fields["max_concurrent_tasks"], _ = json.Marshal(a.MaxConcurrentTasks)
	}
	req.Template = "workspace_copy"
	h.createAgent(w, r, h.resolveWorkspaceID(r), req, fields, &agentCopyCheck{source: a, version: version})
}
