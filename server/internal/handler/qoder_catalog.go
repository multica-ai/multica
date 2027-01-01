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
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/featureflags"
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

// qoderEnvironmentItem is the member-visible environment catalog shape. Only
// identifiers, names and availability metadata leave the server; provider
// configuration may contain secrets.
type qoderEnvironmentItem struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	ArchivedAt *string `json:"archived_at"`
	Type       string  `json:"type"`
}

type qoderCatalogEntry struct {
	ID         string
	Name       string
	ArchivedAt *string
	Type       string
}

// Only names and identifiers leave the server. Provider configurations may contain secrets.
func fetchQoderCatalog(ctx context.Context, baseURL, token, kind string) ([]qoderCatalogItem, error) {
	entries, err := fetchQoderCatalogEntries(ctx, baseURL, token, kind)
	if err != nil {
		return nil, err
	}
	items := make([]qoderCatalogItem, 0, len(entries))
	for _, entry := range entries {
		if entry.ArchivedAt != nil {
			continue
		}
		items = append(items, qoderCatalogItem{ID: entry.ID, Name: entry.Name})
	}
	return items, nil
}

// fetchQoderEnvironments keeps archived environments so callers can explain
// why a saved selection is no longer usable. Usable cloud environments sort
// first; self-hosted and archived entries follow so pickers lead with choices
// that can actually take a run.
func fetchQoderEnvironments(ctx context.Context, baseURL, token string) ([]qoderEnvironmentItem, error) {
	entries, err := fetchQoderCatalogEntries(ctx, baseURL, token, "environments")
	if err != nil {
		return nil, err
	}
	items := make([]qoderEnvironmentItem, 0, len(entries))
	for _, entry := range entries {
		envType := strings.TrimSpace(entry.Type)
		if envType == "" {
			envType = "cloud"
		}
		archivedAt := entry.ArchivedAt
		if archivedAt != nil && strings.TrimSpace(*archivedAt) == "" {
			archivedAt = nil
		}
		items = append(items, qoderEnvironmentItem{ID: entry.ID, Name: entry.Name, ArchivedAt: archivedAt, Type: envType})
	}
	slices.SortStableFunc(items, func(a, b qoderEnvironmentItem) int {
		return qoderEnvironmentUsabilityRank(a) - qoderEnvironmentUsabilityRank(b)
	})
	return items, nil
}

// qoderEnvironmentUsabilityRank orders the member environment picker: cloud
// environments first, then self-hosted (repositories unsupported), then
// archived environments.
func qoderEnvironmentUsabilityRank(item qoderEnvironmentItem) int {
	switch {
	case item.ArchivedAt != nil:
		return 2
	case item.Type == "self_hosted":
		return 1
	default:
		return 0
	}
}

func fetchQoderCatalogEntries(ctx context.Context, baseURL, token, kind string) ([]qoderCatalogEntry, error) {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	items := []qoderCatalogEntry{}
	cursor := ""
	seen := map[string]bool{}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for page := 0; page < 10; page++ {
		query := url.Values{"limit": {"100"}}
		if cursor != "" {
			query.Set("after_id", cursor)
		}
		if kind == "environments" {
			// Qoder omits archived environments unless asked; keep them so the
			// UI and save-time validation can tell an archived choice apart.
			query.Set("include_archived", "true")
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
				// Qoder reports type "environment" for every environment; the
				// cloud/self_hosted flavour lives in config.type.
				Config struct {
					Type string `json:"type"`
				} `json:"config"`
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
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = item.ID
			}
			entryType := ""
			if kind == "environments" {
				entryType = strings.TrimSpace(item.Config.Type)
			}
			items = append(items, qoderCatalogEntry{ID: item.ID, Name: name, ArchivedAt: item.ArchivedAt, Type: entryType})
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

// ListQoderWorkspaceEnvironments lists Qoder environments visible to the
// workspace's saved PAT so members can pick one for an agent. Temporary PATs
// are not accepted here; the connection's stored credential is used.
func (h *Handler) ListQoderWorkspaceEnvironments(w http.ResponseWriter, r *http.Request) {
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
	items, err := fetchQoderEnvironments(r.Context(), base, cfg.QoderToken)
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
	mcpConfig                         json.RawMessage
	model, thinkingLevel, serviceTier string
}

func (o qoderOverrides) validate() error {
	mcp := strings.TrimSpace(string(o.mcpConfig))
	if o.skills > 0 || o.customEnv > 0 || o.customArgs > 0 || (mcp != "" && mcp != "null" && mcp != "{}") || o.model != "" || o.thinkingLevel != "" || o.serviceTier != "" {
		return fmt.Errorf("Qoder agents take skills, tools, credentials and model from the Qoder Agent; remove them from this agent")
	}
	return nil
}

// storedQoderOverrides reads an agent's saved execution settings. Skills live
// in their own table and are counted by the caller when they matter.
func (h *Handler) storedQoderOverrides(agent db.Agent) (qoderOverrides, error) {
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
	return qoderOverrides{
		customEnv:     len(env),
		customArgs:    len(args),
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
	if err := o.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return true
	}
	return false
}

func validateQoderAgentConfig(raw []byte) error {
	if _, err := qoderruntime.ParseAgentConfig(raw); err != nil {
		if strings.HasPrefix(err.Error(), "default repository") || strings.Contains(err.Error(), "environment") {
			return err
		}
		return fmt.Errorf("select an agent from Qoder Cloud Agents in the agent runtime configuration")
	}
	return nil
}

// rejectUnavailableQoderEnvironment checks an agent's environment override
// against the workspace's stored Qoder catalog. previousRaw is the runtime
// configuration that was saved before this request; when the environment is
// unchanged the selection is not revalidated so unrelated edits still save
// when a catalog read would fail. Definitive rejections write a 400.
func (h *Handler) rejectUnavailableQoderEnvironment(w http.ResponseWriter, r *http.Request, workspaceID string, raw, previousRaw []byte) bool {
	if !h.qoderAgentEnvironmentsEnabled(r.Context()) {
		return false
	}
	cfg, err := qoderruntime.ParseAgentConfig(raw)
	if err != nil || cfg.EnvironmentID == "" {
		return false
	}
	if len(previousRaw) > 0 {
		if previous, err := qoderruntime.ParseAgentConfig(previousRaw); err == nil && previous.EnvironmentID == cfg.EnvironmentID {
			return false
		}
	}
	if err := h.checkQoderEnvironmentForAgent(r.Context(), workspaceID, cfg.EnvironmentID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return true
	}
	return false
}

// validateQoderEnvironmentSelection rejects an environment the bridge cannot
// use: missing from the connection's catalog, archived, or self-hosted (which
// does not support the repository resources Multica mounts).
func validateQoderEnvironmentSelection(items []qoderEnvironmentItem, envID string) error {
	for _, item := range items {
		if item.ID != envID {
			continue
		}
		if item.ArchivedAt != nil {
			return fmt.Errorf("Qoder environment %s is archived; choose another environment", envID)
		}
		if item.Type == "self_hosted" {
			return fmt.Errorf("Qoder environment %s is self-hosted and cannot mount repositories; choose a cloud environment", envID)
		}
		return nil
	}
	return fmt.Errorf("Qoder environment %s is not available to this workspace's Qoder connection; choose another environment", envID)
}

// checkQoderEnvironmentForAgent validates a non-empty environment selection
// against the workspace connection's catalog on a best-effort basis: a Qoder
// outage must not block saving agents. Definitive rejections (unknown,
// archived or self-hosted environments) are returned to the caller.
func (h *Handler) checkQoderEnvironmentForAgent(ctx context.Context, workspaceID, envID string) error {
	if envID == "" {
		return nil
	}
	cfg, _, _, _, err := h.readQoderSettings(ctx, workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		slog.WarnContext(ctx, "cannot read Qoder configuration to validate agent environment", "workspace_id", workspaceID, "error", err)
		return nil
	}
	base, ok := qoderBaseURL(cfg.BaseURL)
	if !ok {
		return nil
	}
	items, err := fetchQoderEnvironments(ctx, base, cfg.QoderToken)
	if err != nil {
		slog.WarnContext(ctx, "cannot read Qoder environments to validate agent environment", "workspace_id", workspaceID, "error", err)
		return nil
	}
	return validateQoderEnvironmentSelection(items, envID)
}

func (h *Handler) qoderAgentEnvironmentsEnabled(ctx context.Context) bool {
	return featureflags.QoderAgentEnvironmentEnabled(ctx, h.FeatureFlags)
}
