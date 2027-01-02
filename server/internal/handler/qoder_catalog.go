package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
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

// qoderModel is the non-sensitive subset of a Qoder model catalog entry that
// the UI needs to offer model, effort and context-window overrides.
type qoderModel struct {
	ID                      string   `json:"id"`
	DisplayName             string   `json:"display_name"`
	Efforts                 []string `json:"efforts"`
	DefaultEffort           string   `json:"default_effort,omitempty"`
	AvailableContextWindows []int    `json:"available_context_windows"`
	DefaultContextWindow    int      `json:"default_context_window,omitempty"`
	MaxInputTokens          int      `json:"max_input_tokens,omitempty"`
}

// fetchQoderModels reads GET /models. The response carries provider pricing and
// routing details, so only the fields above are decoded and returned.
func fetchQoderModels(ctx context.Context, baseURL, token string) ([]qoderModel, error) {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	models := []qoderModel{}
	seen := map[string]bool{}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for page := 0; page < 10; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
		if err != nil {
			return nil, fmt.Errorf("invalid Qoder Cloud Agents model request")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("Qoder Cloud Agents connection failed")
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, fmt.Errorf("Qoder Cloud Agents model catalog returned HTTP %d", res.StatusCode)
		}
		var result struct {
			Data []struct {
				ID                      string   `json:"id"`
				DisplayName             string   `json:"display_name"`
				IsEnabled               *bool    `json:"is_enabled"`
				Efforts                 []string `json:"efforts"`
				DefaultEffort           string   `json:"default_effort"`
				AvailableContextWindows []int    `json:"available_context_windows"`
				DefaultContextWindow    int      `json:"default_context_window"`
				MaxInputTokens          int      `json:"max_input_tokens"`
			} `json:"data"`
			HasMore bool `json:"has_more"`
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
		res.Body.Close()
		if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &result) != nil || result.Data == nil {
			return nil, fmt.Errorf("invalid Qoder Cloud Agents model catalog response")
		}
		for _, item := range result.Data {
			id := strings.TrimSpace(item.ID)
			if id == "" || len(id) > 128 || seen[id] || (item.IsEnabled != nil && !*item.IsEnabled) {
				continue
			}
			seen[id] = true
			name := strings.TrimSpace(item.DisplayName)
			if name == "" {
				name = id
			}
			models = append(models, qoderModel{
				ID:                      id,
				DisplayName:             name,
				Efforts:                 append([]string(nil), item.Efforts...),
				DefaultEffort:           item.DefaultEffort,
				AvailableContextWindows: append([]int(nil), item.AvailableContextWindows...),
				DefaultContextWindow:    item.DefaultContextWindow,
				MaxInputTokens:          item.MaxInputTokens,
			})
		}
		if !result.HasMore {
			return models, nil
		}
		// The public API currently returns models in one page; a future
		// paginated response without a cursor cannot be followed safely.
		return nil, fmt.Errorf("invalid Qoder Cloud Agents model pagination")
	}
	return nil, fmt.Errorf("Qoder Cloud Agents model catalog exceeds pagination limit")
}

// qoderModelsFetcher is replaceable in tests.
var qoderModelsFetcher = fetchQoderModels

const qoderModelsCacheTTL = 60 * time.Second

type qoderModelsCacheEntry struct {
	models    []qoderModel
	expiresAt time.Time
}

var qoderModelsCache = struct {
	sync.Mutex
	entries map[string]qoderModelsCacheEntry
}{entries: map[string]qoderModelsCacheEntry{}}

// cachedQoderModels keeps the GET /models round trip off every form render.
// The key includes a digest of the PAT so two workspaces that share a base URL
// never read each other's catalog.
func cachedQoderModels(ctx context.Context, ws, base, token string) ([]qoderModel, error) {
	sum := sha256.Sum256([]byte(token))
	key := ws + "|" + base + "|" + hex.EncodeToString(sum[:8])
	qoderModelsCache.Lock()
	entry, ok := qoderModelsCache.entries[key]
	qoderModelsCache.Unlock()
	if ok && time.Now().Before(entry.expiresAt) {
		return entry.models, nil
	}
	models, err := qoderModelsFetcher(ctx, base, token)
	if err != nil {
		return nil, err
	}
	qoderModelsCache.Lock()
	qoderModelsCache.entries[key] = qoderModelsCacheEntry{models: models, expiresAt: time.Now().Add(qoderModelsCacheTTL)}
	qoderModelsCache.Unlock()
	return models, nil
}

func (h *Handler) ListQoderModels(w http.ResponseWriter, r *http.Request) {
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
	models, err := cachedQoderModels(r.Context(), uuidToString(ws), base, cfg.QoderToken)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": models})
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
// that fails every task. Model, thinking level and context window are handled
// as session-level overrides and are validated against the Qoder catalog.
type qoderOverrides struct {
	skills, customEnv, customArgs int
	mcpConfig                     json.RawMessage
	serviceTier                   string
}

func (o qoderOverrides) validate() error {
	mcp := strings.TrimSpace(string(o.mcpConfig))
	if o.skills > 0 || o.customEnv > 0 || o.customArgs > 0 || (mcp != "" && mcp != "null" && mcp != "{}") || o.serviceTier != "" {
		return fmt.Errorf("Qoder agents take skills, tools and credentials from the Qoder Agent; remove them from this agent")
	}
	return nil
}

// qoderContextWindow reads the session-level context override stored in
// runtime_config. A missing or null value means "follow the Qoder Agent".
func qoderContextWindow(raw any) (int, error) {
	if raw == nil {
		return 0, nil
	}
	encoded, err := json.Marshal(raw)
	if rawJSON, ok := raw.(json.RawMessage); ok {
		encoded, err = rawJSON, nil
	}
	if rawBytes, ok := raw.([]byte); ok {
		encoded, err = rawBytes, nil
	}
	if err != nil {
		return 0, fmt.Errorf("invalid Qoder context window")
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &cfg); err != nil {
		return 0, fmt.Errorf("invalid Qoder context window")
	}
	rawWindow, ok := cfg["qoder_context_window"]
	if !ok {
		return 0, nil
	}
	trimmed := strings.TrimSpace(string(rawWindow))
	if trimmed == "" || trimmed == "null" {
		return 0, nil
	}
	// A JSON string is not a numeric context window even when it contains
	// digits; Go's json.Number would otherwise accept it.
	if trimmed[0] == '"' {
		return 0, fmt.Errorf("invalid Qoder context window")
	}
	var value json.Number
	if err := json.Unmarshal(rawWindow, &value); err != nil {
		return 0, fmt.Errorf("invalid Qoder context window")
	}
	window, err := value.Int64()
	if err != nil || window <= 0 || window > 10_000_000 {
		return 0, fmt.Errorf("invalid Qoder context window")
	}
	return int(window), nil
}

// validateQoderModelSelection checks the saved model/effort/context against
// the live Qoder catalog. Values are optional; an empty selection follows the
// Qoder Agent defaults and needs no catalog round trip.
func (h *Handler) validateQoderModelSelection(ctx context.Context, ws, model, effort string, contextWindow int) (int, error) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)
	if model == "" {
		if effort != "" || contextWindow != 0 {
			return http.StatusBadRequest, fmt.Errorf("select a Qoder model before setting its effort or context window")
		}
		return 0, nil
	}
	cfg, _, _, _, err := h.readQoderSettings(ctx, ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return 409, fmt.Errorf("configure a Qoder Cloud Agents connection first")
	}
	if err != nil {
		return 500, fmt.Errorf("cannot read Qoder Cloud Agents configuration")
	}
	base, ok := qoderBaseURL(cfg.BaseURL)
	if !ok {
		return 409, fmt.Errorf("unsupported Qoder Cloud Agents API URL")
	}
	models, err := cachedQoderModels(ctx, ws, base, cfg.QoderToken)
	if err != nil {
		return http.StatusBadGateway, err
	}
	var selected *qoderModel
	for i := range models {
		if models[i].ID == model {
			selected = &models[i]
			break
		}
	}
	if selected == nil {
		return http.StatusBadRequest, fmt.Errorf("Qoder model %q is not available to this account", model)
	}
	if effort != "" {
		found := false
		for _, candidate := range selected.Efforts {
			if candidate == effort {
				found = true
				break
			}
		}
		if !found {
			return http.StatusBadRequest, fmt.Errorf("Qoder model %q does not support effort %q", model, effort)
		}
	}
	if contextWindow != 0 {
		found := false
		for _, candidate := range selected.AvailableContextWindows {
			if candidate == contextWindow {
				found = true
				break
			}
		}
		if !found {
			return http.StatusBadRequest, fmt.Errorf("Qoder model %q does not support context window %d", model, contextWindow)
		}
	}
	return 0, nil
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
		customEnv:   len(env),
		customArgs:  len(args),
		mcpConfig:   mcpConfig,
		serviceTier: agent.ServiceTier.String,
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
		if strings.HasPrefix(err.Error(), "default repository") {
			return err
		}
		return fmt.Errorf("select an agent from Qoder Cloud Agents in the agent runtime configuration")
	}
	return nil
}
