package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/qoderruntime"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const qoderAPIURL = "https://api.qoder.com/api/v1/cloud"

// Managed connections may only reach Qoder's public regional APIs, preventing SSRF.
var qoderAPIURLs = map[string]bool{
	qoderAPIURL:                             true,
	"https://api.qoder.com.cn/api/v1/cloud": true,
}

func qoderBaseURL(raw string) (string, bool) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return qoderAPIURL, true
	}
	return base, qoderAPIURLs[base]
}

type qoderCatalogItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Only names and identifiers leave the server. Provider configurations may contain secrets.
func fetchQoderCatalog(ctx context.Context, baseURL, token, kind string) ([]qoderCatalogItem, error) {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	items := []qoderCatalogItem{}
	cursor := ""
	seen := map[string]bool{}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for page := 0; page < 10; page++ {
		query := url.Values{"limit": {"100"}}
		if cursor != "" {
			query.Set("after_id", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/"+kind+"?"+query.Encode(), nil)
		if err != nil {
			return nil, fmt.Errorf("invalid Qoder Cloud Agents catalog request")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("Qoder Cloud Agents connection failed")
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, fmt.Errorf("Qoder Cloud Agents catalog returned HTTP %d", res.StatusCode)
		}
		var result struct {
			Data []struct {
				ID         string  `json:"id"`
				Name       string  `json:"name"`
				ArchivedAt *string `json:"archived_at"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
		res.Body.Close()
		if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &result) != nil || result.Data == nil {
			return nil, fmt.Errorf("invalid Qoder Cloud Agents catalog response")
		}
		for _, item := range result.Data {
			prefix := "env_"
			if kind == "agents" {
				prefix = "agent_"
			}
			if !strings.HasPrefix(item.ID, prefix) {
				return nil, fmt.Errorf("invalid Qoder Cloud Agents catalog identity")
			}
			if item.ArchivedAt != nil || seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = item.ID
			}
			items = append(items, qoderCatalogItem{ID: item.ID, Name: name})
		}
		if !result.HasMore {
			return items, nil
		}
		if result.LastID == "" || result.LastID == cursor || len(result.Data) == 0 {
			return nil, fmt.Errorf("invalid Qoder Cloud Agents pagination")
		}
		cursor = result.LastID
	}
	return nil, fmt.Errorf("Qoder Cloud Agents catalog exceeds pagination limit")
}

func (h *Handler) ListQoderAgents(w http.ResponseWriter, r *http.Request) {
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	if h.QoderRateLimiter != nil && !h.QoderRateLimiter.Allow(r.Context(), "qoder-catalog:"+uuidToString(ws)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "Qoder Cloud Agents catalog request limit reached")
		return
	}

	cfg, _, _, _, err := h.readQoderSettings(r.Context(), uuidToString(ws))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, "configure a Qoder Cloud Agents connection first")
		return
	}
	if err != nil {
		writeError(w, 500, "cannot read Qoder Cloud Agents configuration")
		return
	}
	base, ok := qoderBaseURL(cfg.BaseURL)
	if !ok {
		writeError(w, 409, "unsupported Qoder Cloud Agents API URL")
		return
	}
	items, err := fetchQoderCatalog(r.Context(), base, cfg.QoderToken, "agents")
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (h *Handler) ListQoderEnvironments(w http.ResponseWriter, r *http.Request) {
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	if h.QoderRateLimiter != nil && !h.QoderRateLimiter.Allow(r.Context(), "qoder-catalog:"+uuidToString(ws)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "Qoder Cloud Agents catalog request limit reached")
		return
	}

	var input struct {
		Token   string `json:"qoder_token"`
		BaseURL string `json:"base_url"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil {
		writeError(w, 400, "invalid Qoder PAT request")
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		writeError(w, 400, "request must contain one JSON object")
		return
	}
	cfg, _, _, _, err := h.readQoderSettings(r.Context(), uuidToString(ws))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "cannot read Qoder Cloud Agents configuration")
		return
	}
	requested := input.BaseURL
	if strings.TrimSpace(requested) == "" {
		requested = cfg.BaseURL
	}
	base, ok := qoderBaseURL(requested)
	if !ok {
		writeError(w, 400, "unsupported Qoder Cloud Agents API URL")
		return
	}
	token := strings.TrimSpace(input.Token)
	if token == "" {
		token = cfg.QoderToken
	}
	if token == "" || strings.ContainsAny(token, "\r\n\t ") {
		writeError(w, 400, "Qoder PAT is required")
		return
	}
	items, err := fetchQoderCatalog(r.Context(), base, token, "environments")
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// qoderOverrides lists per-agent execution settings the Qoder bridge refuses
// at run time (see qoderruntime.prepare); saving them would create an agent
// that fails every task.
type qoderOverrides struct {
	skills, customEnv, customArgs     int
	memberEnv                         int
	mcpConfig                         json.RawMessage
	model, thinkingLevel, serviceTier string
}

func (o qoderOverrides) validate() error {
	mcp := strings.TrimSpace(string(o.mcpConfig))
	if o.skills > 0 || o.customEnv > 0 || o.customArgs > 0 || (mcp != "" && mcp != "null" && mcp != "{}") || o.model != "" || o.thinkingLevel != "" || o.serviceTier != "" {
		return fmt.Errorf("Qoder agents take skills, tools, credentials and model from the Qoder Agent; remove them from this agent")
	}
	// Squad member variables are layered onto the same claim payload as the
	// agent's own, so an agent that already carries them would fail every
	// member run at the bridge. The member env endpoint refuses to add them
	// once the agent is on Qoder, so the switch is the place to catch them.
	if o.memberEnv > 0 {
		return fmt.Errorf("Qoder agents take credentials from the Qoder Agent; remove this agent's squad member variables first")
	}
	return nil
}

// storedQoderOverrides reads an agent's saved execution settings, including
// the squad member variables it carries. Skills live in their own table and
// are counted by the caller when they matter.
func (h *Handler) storedQoderOverrides(ctx context.Context, agent db.Agent) (qoderOverrides, error) {
	env, err := h.agentCustomEnv(agent)
	if err != nil {
		return qoderOverrides{}, err
	}
	args, err := h.agentCustomArgs(agent)
	if err != nil {
		return qoderOverrides{}, err
	}
	mcpConfig, err := h.agentMcpConfig(agent)
	if err != nil {
		return qoderOverrides{}, err
	}
	members, err := h.Queries.ListSquadAgentMemberEnvsForAgent(ctx, db.ListSquadAgentMemberEnvsForAgentParams{
		MemberID:    agent.ID,
		WorkspaceID: agent.WorkspaceID,
	})
	if err != nil {
		return qoderOverrides{}, err
	}
	memberEnv := 0
	for _, member := range members {
		memberMap, err := h.squadMemberCustomEnv(member, agent.WorkspaceID)
		if err != nil {
			return qoderOverrides{}, err
		}
		memberEnv += len(memberMap)
	}
	return qoderOverrides{
		customEnv:     len(env),
		customArgs:    len(args),
		memberEnv:     memberEnv,
		mcpConfig:     mcpConfig,
		model:         agent.Model.String,
		thinkingLevel: agent.ThinkingLevel.String,
		serviceTier:   agent.ServiceTier.String,
	}, nil
}

// agentRunsOnQoder reports whether the agent's runtime is Qoder Cloud. An agent
// whose runtime does not exist is not on Qoder; a failed lookup is an error, so
// callers never mistake it for a runtime that accepts overrides. Pass
// transaction-bound queries when the caller holds a transaction.
func agentRunsOnQoder(ctx context.Context, q *db.Queries, agent db.Agent) (bool, error) {
	rt, err := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
		ID:          agent.RuntimeID,
		WorkspaceID: agent.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rt.Provider == "qoder_cloud", nil
}

// rejectQoderOverrides writes a 400 and reports true when the agent runs on
// Qoder and o would leave it with settings the bridge refuses at run time. It
// writes a 500 and reports true when the runtime cannot be looked up.
func (h *Handler) rejectQoderOverrides(w http.ResponseWriter, r *http.Request, agent db.Agent, o qoderOverrides) bool {
	onQoder, err := agentRunsOnQoder(r.Context(), h.Queries, agent)
	if err != nil {
		slog.Error("resolve agent runtime failed",
			append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to resolve agent runtime")
		return true
	}
	if !onQoder {
		return false
	}
	return rejectQoderOverridesForProvider(w, "qoder_cloud", o)
}

// rejectQoderOverridesForProvider is rejectQoderOverrides with the runtime
// provider already resolved. A caller that holds a transaction connection must
// use this: resolving the provider through h.Queries would borrow a second
// connection from the same pool while the first is still held, which
// deadlocks a single-connection pool and stalls under saturation.
func rejectQoderOverridesForProvider(w http.ResponseWriter, provider string, o qoderOverrides) bool {
	if provider != "qoder_cloud" {
		return false
	}
	if err := o.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return true
	}
	return false
}

func validateQoderAgentConfig(raw []byte) error {
	if _, err := qoderruntime.ParseAgentConfig(raw); err != nil {
		if strings.HasPrefix(err.Error(), "default repository") {
			return err
		}
		return fmt.Errorf("select an agent from Qoder Cloud Agents in the agent runtime configuration")
	}
	return nil
}
