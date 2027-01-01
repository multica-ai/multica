package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type managedCloudCatalogItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type managedCatalogPage struct {
	items []managedCloudCatalogItem
	more  bool
	next  string
}

type managedCloudResponseError struct {
	status  int
	code    string
	message string
}

func (e *managedCloudResponseError) Error() string { return e.message }

func writeManagedCloudError(w http.ResponseWriter, fallbackStatus int, err error) {
	var mapped *managedCloudResponseError
	if errors.As(err, &mapped) {
		writeErrorCode(w, mapped.status, mapped.code, mapped.message)
		return
	}
	writeError(w, fallbackStatus, err.Error())
}

// Only names and identifiers leave the server. Provider configurations may contain secrets.
func fetchManagedCloudCatalog(ctx context.Context, provider string, baseURL, token, kind string) ([]managedCloudCatalogItem, error) {
	name := managedCloudDisplayName(provider)
	definition, ok := managedCloudProviders[provider]
	if !ok {
		return nil, fmt.Errorf("unsupported managed cloud provider %q", provider)
	}
	client, err := definition.client(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	items := []managedCloudCatalogItem{}
	cursor := ""
	seen := map[string]bool{}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for page := 0; page < 10; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+definition.catalogPath(kind, cursor), nil)
		if err != nil {
			return nil, fmt.Errorf("invalid %s catalog request", name)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s connection failed", name)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, definition.responseError("catalog", res.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
		res.Body.Close()
		if err != nil || len(raw) > 2<<20 {
			return nil, fmt.Errorf("invalid %s catalog response", name)
		}
		result, err := definition.decodeCatalog(kind, raw)
		if err != nil {
			return nil, err
		}
		for _, item := range result.items {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			item.Name = strings.TrimSpace(item.Name)
			if item.Name == "" {
				item.Name = item.ID
			}
			items = append(items, item)
		}
		if !result.more {
			return items, nil
		}
		if result.next == "" || result.next == cursor {
			return nil, fmt.Errorf("invalid %s pagination", name)
		}
		cursor = result.next
	}
	return nil, fmt.Errorf("%s catalog exceeds pagination limit", name)
}

func (h *Handler) listManagedCloudAgents(provider string, w http.ResponseWriter, r *http.Request) {
	h.listSavedManagedCatalog(provider, "agents", w, r)
}
func (h *Handler) listSavedManagedCatalog(provider, kind string, w http.ResponseWriter, r *http.Request) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	if h.ManagedCloudRateLimiter != nil && !h.ManagedCloudRateLimiter.Allow(r.Context(), provider+"-catalog:"+uuidToString(ws)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("%s catalog request limit reached", name))
		return
	}

	cfg, _, _, _, err := h.readManagedCloudSettings(r.Context(), provider, uuidToString(ws))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && cfg.Token == "") {
		writeError(w, 409, fmt.Sprintf("configure a %s connection first", name))
		return
	}
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot read %s configuration", name))
		return
	}
	base, ok := managedCloudProviders[provider].baseURL(cfg.BaseURL)
	if !ok {
		writeError(w, 409, fmt.Sprintf("unsupported API URL for %s", name))
		return
	}
	items, err := fetchManagedCloudCatalog(r.Context(), provider, base, cfg.Token, kind)
	if err != nil {
		writeManagedCloudError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (h *Handler) listManagedCloudEnvironments(provider string, w http.ResponseWriter, r *http.Request) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	if h.ManagedCloudRateLimiter != nil && !h.ManagedCloudRateLimiter.Allow(r.Context(), provider+"-catalog:"+uuidToString(ws)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("%s catalog request limit reached", name))
		return
	}

	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	requested, submittedToken, err := managedCloudProviders[provider].decodeEnvironment(dec)
	if err != nil {
		writeError(w, 400, "invalid personal access token request")
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		writeError(w, 400, "request must contain one JSON object")
		return
	}
	cfg, _, _, _, err := h.readManagedCloudSettings(r.Context(), provider, uuidToString(ws))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, fmt.Sprintf("cannot read %s configuration", name))
		return
	}
	if strings.TrimSpace(requested) == "" {
		requested = cfg.BaseURL
	}
	base, ok := managedCloudProviders[provider].baseURL(requested)
	if !ok {
		writeError(w, 400, fmt.Sprintf("unsupported API URL for %s", name))
		return
	}
	token := strings.TrimSpace(submittedToken)
	if token == "" {
		if provider == agentsAPIProviderID && base != cfg.BaseURL {
			writeError(w, 400, "enter a new token when changing the ContextDB Agents API URL")
			return
		}
		token = cfg.Token
	}
	if token == "" || strings.ContainsAny(token, "\r\n\t ") {
		writeError(w, 400, "personal access token is required")
		return
	}
	items, err := fetchManagedCloudCatalog(r.Context(), provider, base, token, "environments")
	if err != nil {
		writeManagedCloudError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// Managed runtimes apply these settings on the remote agent.
type managedCloudOverrides struct {
	skills, customEnv, customArgs     int
	mcpConfig                         json.RawMessage
	model, thinkingLevel, serviceTier string
}

func (o managedCloudOverrides) validate(provider string) error {
	mcp := strings.TrimSpace(string(o.mcpConfig))
	if o.skills > 0 && !managedCloudProviders[provider].supportsWorkspaceSkills {
		return fmt.Errorf("configure skills on the %s Agent", managedCloudDisplayName(provider))
	}
	if o.customEnv > 0 || o.customArgs > 0 || (mcp != "" && mcp != "null" && mcp != "{}") || o.model != "" || o.thinkingLevel != "" || o.serviceTier != "" {
		return fmt.Errorf("configure execution settings, tools, credentials and model on the %s Agent", managedCloudDisplayName(provider))
	}
	return nil
}

// storedManagedCloudOverrides reads an agent's saved execution settings. Skills live
// in their own table and are counted by the caller when they matter.
func (h *Handler) storedManagedCloudOverrides(agent db.Agent) (managedCloudOverrides, error) {
	env, err := h.agentCustomEnv(agent)
	if err != nil {
		return managedCloudOverrides{}, err
	}
	args, err := h.agentCustomArgs(agent)
	if err != nil {
		return managedCloudOverrides{}, err
	}
	mcpConfig, err := h.agentMcpConfig(agent)
	if err != nil {
		return managedCloudOverrides{}, err
	}
	return managedCloudOverrides{
		customEnv:     len(env),
		customArgs:    len(args),
		mcpConfig:     mcpConfig,
		model:         agent.Model.String,
		thinkingLevel: agent.ThinkingLevel.String,
		serviceTier:   agent.ServiceTier.String,
	}, nil
}

// Missing runtimes have no provider. Use transaction-bound queries when a transaction is open.
func lookupAgentRuntimeProvider(ctx context.Context, q *db.Queries, agent db.Agent) (string, error) {
	rt, err := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
		ID:          agent.RuntimeID,
		WorkspaceID: agent.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return rt.Provider, nil
}

// Refuse local settings the selected remote runtime cannot apply.
func (h *Handler) rejectManagedCloudOverrides(w http.ResponseWriter, r *http.Request, agent db.Agent, o managedCloudOverrides) bool {
	provider, err := lookupAgentRuntimeProvider(r.Context(), h.Queries, agent)
	if err != nil {
		slog.Error("resolve agent runtime failed",
			append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to resolve agent runtime")
		return true
	}
	if !isManagedCloudProvider(provider) {
		return false
	}
	if err := o.validate(provider); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return true
	}
	return false
}
