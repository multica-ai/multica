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
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type managedCloudSettings struct {
	Name                    string                    `json:"name"`
	BaseURL                 string                    `json:"base_url"`
	EnvironmentID           string                    `json:"environment_id"`
	Token                   string                    `json:"token,omitempty"`
	GitHubTokens            map[string]string         `json:"github_tokens,omitempty"`
	MulticaToken            string                    `json:"multica_token,omitempty"`
	PassTokenViaEnvironment bool                      `json:"pass_token_via_environment,omitempty"`
	MaxConcurrency          int                       `json:"max_concurrency,omitempty"`
	RunTimeoutMinutes       int                       `json:"run_timeout_minutes,omitempty"`
	AgentsAPICleanup        []agentsAPICleanupSession `json:"agents_api_cleanup,omitempty"`
}

const (
	defaultManagedCloudConcurrency = 3
	defaultManagedCloudRunTimeout  = 60
)

// withDefaults fills limits for connections saved before they were configurable.
func (s managedCloudSettings) withDefaults() managedCloudSettings {
	if s.MaxConcurrency == 0 {
		s.MaxConcurrency = defaultManagedCloudConcurrency
	}
	if s.RunTimeoutMinutes == 0 {
		s.RunTimeoutMinutes = defaultManagedCloudRunTimeout
	}
	return s
}

type managedCloudSettingsView struct {
	Configured              bool     `json:"configured"`
	Available               bool     `json:"available"`
	Name                    string   `json:"name"`
	BaseURL                 string   `json:"base_url"`
	EnvironmentID           string   `json:"environment_id,omitempty"`
	HasToken                bool     `json:"has_token"`
	PassTokenViaEnvironment bool     `json:"pass_token_via_environment"`
	Repositories            []string `json:"repositories"`
	Enabled                 bool     `json:"enabled"`
	Status                  string   `json:"status"`
	LastError               string   `json:"last_error"`
	MaxConcurrency          int      `json:"max_concurrency"`
	RunTimeoutMinutes       int      `json:"run_timeout_minutes"`
	ActiveRuns              int      `json:"active_runs"`
	QueuedRuns              int      `json:"queued_runs"`
}

func (h *Handler) readManagedCloudSettings(ctx context.Context, provider string, ws string) (managedCloudSettings, bool, string, string, error) {
	name := managedCloudDisplayName(provider)
	var encrypted, status, lastError string
	var enabled bool
	err := h.DB.QueryRow(ctx, `SELECT config_encrypted, enabled, status, last_error FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1`, ws, provider).Scan(&encrypted, &enabled, &status, &lastError)
	if err != nil {
		return managedCloudSettings{}, false, "", "", err
	}
	raw, err := h.openVCSSecret(encrypted)
	if err != nil {
		return managedCloudSettings{}, false, "", "", fmt.Errorf("cannot decrypt %s configuration", name)
	}
	var cfg managedCloudSettings
	err = managedCloudProviders[provider].decodeSettings([]byte(raw), &cfg)
	return cfg.withDefaults(), enabled, status, lastError, err
}

func (h *Handler) getManagedCloudConnection(provider string, w http.ResponseWriter, r *http.Request) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	view := managedCloudSettingsView{Available: h.VCSSecretBox != nil, Repositories: []string{}}
	if !view.Available {
		writeJSON(w, 200, view)
		return
	}
	cfg, enabled, status, lastError, err := h.readManagedCloudSettings(r.Context(), provider, uuidToString(ws))
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, view)
		return
	}
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot read %s configuration", name))
		return
	}
	// Runtime status is authoritative; last_seen_at is not a heartbeat clock for online rows.
	var online bool
	_ = h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM agent_runtime WHERE workspace_id=$1 AND provider=$2 AND status='online')`, ws, provider).Scan(&online)
	if status == "online" && enabled && !online {
		status = "offline"
	}
	view.Configured = true
	view.Name = cfg.Name
	view.BaseURL = cfg.BaseURL
	if provider != agentsAPIProviderID {
		view.EnvironmentID = cfg.EnvironmentID
	}
	view.HasToken = cfg.Token != ""
	view.Enabled = enabled
	view.Status = status
	view.LastError = lastError
	view.MaxConcurrency = cfg.MaxConcurrency
	view.RunTimeoutMinutes = cfg.RunTimeoutMinutes
	_ = h.DB.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE t.status IN ('dispatched','running')), count(*) FILTER (WHERE t.status='queued') FROM agent_task_queue t JOIN agent_runtime rt ON rt.id=t.runtime_id WHERE rt.workspace_id=$1 AND rt.provider=$2 AND t.status IN ('queued','dispatched','running')`, ws, provider).Scan(&view.ActiveRuns, &view.QueuedRuns)
	managedCloudProviders[provider].publicOptions(cfg, &view)
	writeJSON(w, 200, view)
}

type managedCloudConnectionFields struct {
	Name              string `json:"name"`
	BaseURL           string `json:"base_url"`
	EnvironmentID     string `json:"environment_id"`
	MaxConcurrency    int    `json:"max_concurrency"`
	RunTimeoutMinutes int    `json:"run_timeout_minutes"`
}

type managedCloudRequest struct {
	managedCloudConnectionFields
	Token                   string
	GitHubTokens            map[string]string
	PassTokenViaEnvironment bool
}

func (h *Handler) managedCloudInput(provider string, w http.ResponseWriter, r *http.Request, ws string) (managedCloudSettings, bool, bool) {
	name := managedCloudDisplayName(provider)
	var cfg managedCloudSettings
	if h.VCSSecretBox == nil {
		writeError(w, 503, fmt.Sprintf("%s requires MULTICA_VCS_SECRET_KEY on the server", name))
		return cfg, false, false
	}
	definition := managedCloudProviders[provider]
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	req, err := definition.decodeConnection(decoder)
	if err != nil {
		writeError(w, 400, fmt.Sprintf("invalid %s configuration", name))
		return cfg, false, false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		writeError(w, 400, "configuration must contain one JSON object")
		return cfg, false, false
	}
	cfg, _, _, _, err = h.readManagedCloudSettings(r.Context(), provider, ws)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, fmt.Sprintf("cannot read %s configuration", name))
		return cfg, false, false
	}
	cfg.Name = strings.TrimSpace(req.Name)
	submittedToken := req.Token
	base, validURL := definition.baseURL(req.BaseURL)
	if !validURL || strings.TrimSpace(req.BaseURL) == "" || cfg.Name == "" {
		writeError(w, 400, "name and valid API URL are required")
		return cfg, false, false
	}
	if provider == agentsAPIProviderID && cfg.BaseURL != "" && cfg.BaseURL != base && strings.TrimSpace(submittedToken) == "" {
		writeError(w, 400, "enter a new credential when changing the ContextDB Agents API URL")
		return cfg, false, false
	}
	cfg.BaseURL = base
	if provider != agentsAPIProviderID {
		cfg.EnvironmentID = strings.TrimSpace(req.EnvironmentID)
		if cfg.EnvironmentID == "" {
			writeError(w, 400, "environment is required")
			return cfg, false, false
		}
	}
	if req.MaxConcurrency != 0 {
		cfg.MaxConcurrency = req.MaxConcurrency
	}
	if req.RunTimeoutMinutes != 0 {
		cfg.RunTimeoutMinutes = req.RunTimeoutMinutes
	}
	cfg = cfg.withDefaults()
	maxConcurrency := definition.maxConcurrency
	if cfg.MaxConcurrency < 1 || cfg.MaxConcurrency > maxConcurrency {
		writeError(w, 400, fmt.Sprintf("concurrency must be between 1 and %d", maxConcurrency))
		return cfg, false, false
	}
	if cfg.RunTimeoutMinutes < 5 || cfg.RunTimeoutMinutes > definition.maxRunTimeout {
		writeError(w, 400, fmt.Sprintf("run timeout must be between 5 and %d minutes", definition.maxRunTimeout))
		return cfg, false, false
	}
	if submittedToken != "" {
		cfg.Token = strings.TrimSpace(submittedToken)
	}
	if cfg.Token == "" || strings.ContainsAny(cfg.Token, "\r\n\t ") {
		writeError(w, 400, "a connection credential is required")
		return cfg, false, false
	}
	if err := definition.applyOptions(&cfg, req); err != nil {
		writeError(w, 400, err.Error())
		return cfg, false, false
	}
	return cfg, req.MaxConcurrency != 0 || req.RunTimeoutMinutes != 0, true
}

func agentsAPILimitsOnly(previous, next managedCloudSettings) bool {
	// Compare only editable settings. The running bridge maintains credentials and cleanup state.
	// Apply explicitly submitted limits to the latest snapshot.
	return previous.Name == next.Name &&
		previous.BaseURL == next.BaseURL &&
		previous.EnvironmentID == next.EnvironmentID &&
		previous.Token == next.Token &&
		previous.PassTokenViaEnvironment == next.PassTokenViaEnvironment
}

func (h *Handler) checkManagedCloudConnection(provider string, w http.ResponseWriter, r *http.Request) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	cfg, _, ok := h.managedCloudInput(provider, w, r, uuidToString(ws))
	if !ok {
		return
	}
	if provider == agentsAPIProviderID {
		if _, err := fetchManagedCloudCatalog(r.Context(), provider, cfg.BaseURL, cfg.Token, "agents"); err != nil {
			writeManagedCloudError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	client, err := managedCloudProviders[provider].client(r.Context(), cfg.BaseURL)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	for path, expectedID := range map[string]string{"/environments/" + url.PathEscape(cfg.EnvironmentID): cfg.EnvironmentID} {
		req, err := http.NewRequestWithContext(r.Context(), "GET", cfg.BaseURL+path, nil)
		if err != nil {
			writeError(w, 400, fmt.Sprintf("invalid %s resource", name))
			return
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		res, err := client.Do(req)
		if err != nil {
			writeError(w, 502, fmt.Sprintf("%s connection failed", name))
			return
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			writeManagedCloudError(w, http.StatusBadRequest, managedCloudProviders[provider].responseError("access check", res.StatusCode))
			return
		}
		var resource struct {
			ID string `json:"id"`
		}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&resource)
		res.Body.Close()
		if err != nil || resource.ID != expectedID {
			writeError(w, 502, fmt.Sprintf("invalid %s resource response", name))
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (h *Handler) saveManagedCloudConnection(provider string, w http.ResponseWriter, r *http.Request, resume bool) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	user, ok := requireUserID(w, r)
	if !ok {
		return
	}
	cfg, limitsSubmitted, ok := h.managedCloudInput(provider, w, r, uuidToString(ws))
	if !ok {
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot save %s configuration", name))
		return
	}
	defer tx.Rollback(r.Context())
	// Serialize writes even before a connection exists.
	if _, err = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 19))`, uuidToString(ws)); err != nil {
		writeError(w, 500, fmt.Sprintf("cannot lock %s configuration", name))
		return
	}
	var journal, savedConfig string
	if err := tx.QueryRow(r.Context(), `SELECT journal_encrypted,config_encrypted FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1`, ws, provider).Scan(&journal, &savedConfig); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "cannot read execution state")
		return
	}
	if !resume && limitsSubmitted && provider == agentsAPIProviderID && savedConfig != "" {
		raw, err := h.openVCSSecret(savedConfig)
		if err != nil {
			writeError(w, 500, "cannot read previous ContextDB Agents API configuration")
			return
		}
		var previous managedCloudSettings
		if err := json.Unmarshal([]byte(raw), &previous); err != nil {
			writeError(w, 500, "cannot read previous ContextDB Agents API configuration")
			return
		}
		previous = previous.withDefaults()
		cfg = cfg.withDefaults()
		if agentsAPILimitsOnly(previous, cfg) {
			// A limits update preserves credentials, connection revision and active runs.
			// The bridge picks up the new limits on its next poll.
			previous.MaxConcurrency = cfg.MaxConcurrency
			previous.RunTimeoutMinutes = cfg.RunTimeoutMinutes
			next, err := json.Marshal(previous)
			if err != nil {
				writeError(w, 500, "cannot save ContextDB Agents API execution settings")
				return
			}
			sealed, err := h.sealVCSSecret(string(next))
			if err != nil {
				writeError(w, 500, "cannot save ContextDB Agents API execution settings")
				return
			}
			tag, err := tx.Exec(r.Context(), `UPDATE cloud_agent_connection SET config_encrypted=$3,updated_at=now() WHERE provider=$2 AND workspace_id=$1 AND config_encrypted=$4`, ws, provider, sealed, savedConfig)
			if err != nil || tag.RowsAffected() != 1 {
				writeError(w, 500, "cannot save ContextDB Agents API execution settings")
				return
			}
			if err := tx.Commit(r.Context()); err != nil {
				writeError(w, 500, "cannot save ContextDB Agents API execution settings")
				return
			}
			h.getManagedCloudConnection(provider, w, r)
			return
		}
	}
	var busy bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1 AND busy_until>now())`, ws, provider).Scan(&busy); err != nil {
		writeError(w, 500, fmt.Sprintf("cannot check %s connection", name))
		return
	}
	if busy {
		writeError(w, 409, fmt.Sprintf("%s is synchronizing; retry shortly", name))
		return
	}
	var state struct {
		Run     json.RawMessage   `json:"run"`
		Runs    []json.RawMessage `json:"runs"`
		Cleanup []string          `json:"cleanup"`
	}
	if journal != "" {
		raw, err := h.openVCSSecret(journal)
		if err != nil {
			writeError(w, 500, "cannot read execution state")
			return
		}
		if json.Unmarshal([]byte(raw), &state) != nil {
			writeError(w, 500, "cannot read execution state")
			return
		}
		if len(state.Runs) > 0 || (len(state.Run) > 0 && string(state.Run) != "null") ||
			(provider != agentsAPIProviderID && len(state.Cleanup) > 0) {
			writeError(w, 409, fmt.Sprintf("wait for %s execution cleanup before changing configuration", name))
			return
		}
	}
	var revokedHash string
	_ = tx.QueryRow(r.Context(), `SELECT d.token_hash FROM daemon_token d JOIN cloud_agent_connection c ON c.token_id=d.id AND c.provider=$2 WHERE c.workspace_id=$1`, ws, provider).Scan(&revokedHash)
	var active bool
	err = tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM agent_task_queue t JOIN agent_runtime rt ON rt.id=t.runtime_id WHERE rt.workspace_id=$1 AND rt.provider=$2 AND t.status IN ('running','dispatched'))`, ws, provider).Scan(&active)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot check active %s tasks", name))
		return
	}
	if active {
		writeError(w, 409, fmt.Sprintf("wait for active %s tasks to finish before changing configuration", name))
		return
	}
	if provider == agentsAPIProviderID && savedConfig != "" {
		raw, err := h.openVCSSecret(savedConfig)
		var previous managedCloudSettings
		if err != nil || json.Unmarshal([]byte(raw), &previous) != nil {
			writeError(w, 500, "cannot read previous ContextDB Agents API configuration")
			return
		}
		// Keep the original endpoint, credentials and outstanding cleanup records across edits.
		cfg.AgentsAPICleanup = append([]agentsAPICleanupSession{}, previous.AgentsAPICleanup...)
		for _, sessionID := range state.Cleanup {
			cfg.AgentsAPICleanup = append(cfg.AgentsAPICleanup, agentsAPICleanupSession{
				BaseURL: previous.BaseURL, Token: previous.Token, SessionID: sessionID,
			})
		}
	}
	rawToken, err := auth.GenerateDaemonToken()
	if err != nil {
		writeError(w, 500, "cannot generate service credential")
		return
	}
	q := h.Queries.WithTx(tx)
	pat, err := q.CreateDaemonToken(r.Context(), db.CreateDaemonTokenParams{WorkspaceID: ws, DaemonID: managedDaemonID(provider, uuidToString(ws)), TokenHash: auth.HashToken(rawToken), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}})
	if err != nil {
		writeError(w, 500, "cannot create service credential")
		return
	}
	cfg.MulticaToken = rawToken
	raw, err := managedCloudProviders[provider].encodeSettings(cfg)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot encode %s configuration", name))
		return
	}
	encrypted, err := h.sealVCSSecret(string(raw))
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot encrypt %s configuration", name))
		return
	}
	_, err = tx.Exec(r.Context(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1)`, ws, provider)
	if err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO cloud_agent_connection(workspace_id,provider,owner_id,token_id,config_encrypted) VALUES($1,$6,$2,$3,$4) ON CONFLICT(workspace_id,provider) DO UPDATE SET owner_id=excluded.owner_id,token_id=excluded.token_id,config_encrypted=excluded.config_encrypted,enabled=($5 OR cloud_agent_connection.enabled),journal_encrypted='',revision=cloud_agent_connection.revision+1,status=CASE WHEN $5 OR cloud_agent_connection.enabled THEN 'starting' ELSE cloud_agent_connection.status END,last_error='',updated_at=now()`, ws, parseUUID(user), pat.ID, encrypted, resume, provider)
	}
	if err == nil && provider == qoderProviderID {
		err = q.ResumeQoderSessionCleanup(r.Context(), ws)
	}
	if err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, 500, fmt.Sprintf("cannot save %s configuration", name))
		return
	}
	h.DaemonTokenCache.Invalidate(r.Context(), revokedHash)
	h.getManagedCloudConnection(provider, w, r)
}

type managedBridge interface {
	Run(context.Context) error
}

type managedBridgeHooks struct {
	load       func(context.Context) ([]byte, error)
	save       func(context.Context, []byte) error
	ready      func(context.Context, string) error
	beforeStep func(context.Context) (func(), error)
}

type managedBridgeFactory func(cfg managedCloudSettings, serverURL, ws string, rev int64, hooks managedBridgeHooks) (managedBridge, error)

func (h *Handler) runCloudAgentConnections(ctx context.Context, pool *pgxpool.Pool, serverURL, provider string, lockID int, newBridge managedBridgeFactory) {
	if h.VCSSecretBox == nil {
		return
	}
	for ctx.Err() == nil {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.WarnContext(ctx, "managed cloud supervisor database connection unavailable", "provider", provider, "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}
		var locked bool
		err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(71243, $1)`, lockID).Scan(&locked)
		if err == nil && locked {
			h.runManagedCloudSupervisor(ctx, conn, serverURL, provider, newBridge)
		}
		if locked {
			_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(71243,$1)`, lockID)
		}
		conn.Release()
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

type managedCloudRun struct {
	revision int64
	cancel   context.CancelFunc
	done     chan error
}

func (h *Handler) runManagedCloudSupervisor(ctx context.Context, conn *pgxpool.Conn, serverURL, provider string, newBridge managedBridgeFactory) {
	runs := map[string]managedCloudRun{}
	retryAt := map[string]time.Time{}
	failures := map[string]int{}
	defer func() {
		for _, run := range runs {
			run.cancel()
			<-run.done
		}
	}()
	for ctx.Err() == nil {
		_, _ = conn.Exec(ctx, `UPDATE daemon_token d SET expires_at=now()+interval '1 hour' FROM cloud_agent_connection c JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id WHERE c.provider=$1 AND d.id=c.token_id AND c.enabled=true AND m.role IN ('owner','admin') AND d.expires_at<now()+interval '30 minutes'`, provider)
		revoked, revokeErr := conn.Query(ctx, `DELETE FROM daemon_token d USING cloud_agent_connection c WHERE c.provider=$1 AND d.id=c.token_id AND (NOT c.enabled OR NOT EXISTS(SELECT 1 FROM member m WHERE m.workspace_id=c.workspace_id AND m.user_id=c.owner_id AND m.role IN ('owner','admin'))) RETURNING d.token_hash`, provider)
		if revokeErr != nil {
			return
		}
		for revoked.Next() {
			var hash string
			if revoked.Scan(&hash) == nil {
				h.DaemonTokenCache.Invalidate(ctx, hash)
			}
		}
		revoked.Close()
		rows, err := conn.Query(ctx, `SELECT c.workspace_id::text,c.revision FROM cloud_agent_connection c JOIN workspace w ON w.id=c.workspace_id JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id WHERE c.provider=$1 AND c.enabled=true AND m.role IN ('owner','admin')`, provider)
		if err != nil {
			return
		}
		desired := map[string]int64{}
		for rows.Next() {
			var ws string
			var rev int64
			if rows.Scan(&ws, &rev) != nil {
				rows.Close()
				return
			}
			desired[ws] = rev
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return
		}
		retryLater := map[string]bool{}
		for ws, run := range runs {
			if desired[ws] != run.revision {
				run.cancel()
				<-run.done
				delete(runs, ws)
				continue
			}
			select {
			case err := <-run.done:
				message := "execution service stopped; retrying"
				if err != nil {
					slog.WarnContext(ctx, "managed cloud bridge stopped", "provider", provider, "workspace_id", ws, "error", err)
					message = "remote execution unavailable; retrying"
				}
				_, _ = conn.Exec(ctx, `UPDATE cloud_agent_connection SET status='error',last_error=$2 WHERE provider=$3 AND workspace_id=$1`, ws, message, provider)
				delete(runs, ws)
				retryLater[ws] = true
				failures[ws]++
				delay := 10 * time.Second << min(failures[ws]-1, 5)
				retryAt[ws] = time.Now().Add(delay)
			default:
			}
		}
		if provider == agentsAPIProviderID {
			for ws := range desired {
				cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = h.cleanupPendingAgentsAPIConnection(cleanupCtx, ws)
				cancel()
			}
		}
		h.cleanupInactiveManagedCloud(ctx, provider)
		if provider == qoderProviderID {
			h.drainQoderSessionCleanup(ctx)
		}
		for ws, rev := range desired {
			if retryLater[ws] || time.Now().Before(retryAt[ws]) {
				continue
			}
			if _, ok := runs[ws]; ok {
				continue
			}
			cfg, _, _, _, err := h.readManagedCloudSettings(ctx, provider, ws)
			if err != nil {
				continue
			}
			hooks := managedBridgeHooks{
				load: func(loadCtx context.Context) ([]byte, error) {
					var encrypted string
					if err := h.DB.QueryRow(loadCtx, `SELECT journal_encrypted FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1 AND revision=$3`, ws, provider, rev).Scan(&encrypted); err != nil {
						return nil, err
					}
					if encrypted == "" {
						return nil, nil
					}
					raw, err := h.openVCSSecret(encrypted)
					return []byte(raw), err
				},
				save: func(saveCtx context.Context, raw []byte) error {
					encrypted, err := h.sealVCSSecret(string(raw))
					if err != nil {
						return err
					}
					// A retired bridge must never overwrite its replacement's journal.
					tag, err := h.DB.Exec(saveCtx, `UPDATE cloud_agent_connection SET journal_encrypted=$2 WHERE provider=$3 AND workspace_id=$1 AND revision=$4`, ws, encrypted, provider, rev)
					if err == nil && tag.RowsAffected() == 0 {
						return context.Canceled
					}
					return err
				},
				ready: func(readyCtx context.Context, runtimeID string) error {
					return h.managedCloudReady(readyCtx, provider, ws, rev, runtimeID)
				},
				beforeStep: func(stepCtx context.Context) (func(), error) {
					return h.acquireManagedCloudStep(stepCtx, provider, ws, rev)
				},
			}
			bridge, err := newBridge(cfg, serverURL, ws, rev, hooks)
			if err != nil {
				_, _ = conn.Exec(ctx, `UPDATE cloud_agent_connection SET status='error',last_error='invalid execution configuration' WHERE provider=$2 AND workspace_id=$1`, ws, provider)
				continue
			}
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			runs[ws] = managedCloudRun{rev, cancel, done}
			_, _ = conn.Exec(ctx, `UPDATE cloud_agent_connection SET status='starting',last_error='' WHERE provider=$2 AND workspace_id=$1`, ws, provider)
			go func() { done <- bridge.Run(runCtx) }()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// Pause an idle connection without discarding its secrets.
// Active work must be cancelled through the task API before stopping service.
func (h *Handler) stopManagedCloudConnection(provider string, w http.ResponseWriter, r *http.Request) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot stop %s runtime", name))
		return
	}
	defer tx.Rollback(r.Context())
	_, err = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,19))`, uuidToString(ws))
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot lock %s configuration", name))
		return
	}
	var busy bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1 AND busy_until>now())`, ws, provider).Scan(&busy); err != nil {
		writeError(w, 500, fmt.Sprintf("cannot check %s connection", name))
		return
	}
	if busy {
		writeError(w, 409, fmt.Sprintf("%s is synchronizing; retry shortly", name))
		return
	}
	var revokedHash string
	_ = tx.QueryRow(r.Context(), `SELECT d.token_hash FROM daemon_token d JOIN cloud_agent_connection c ON c.token_id=d.id AND c.provider=$2 WHERE c.workspace_id=$1`, ws, provider).Scan(&revokedHash)
	var active bool
	err = tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM agent_task_queue t JOIN agent_runtime rt ON rt.id=t.runtime_id WHERE rt.workspace_id=$1 AND rt.provider=$2 AND t.status IN ('running','dispatched'))`, ws, provider).Scan(&active)
	if err != nil {
		writeError(w, 500, fmt.Sprintf("cannot check active %s tasks", name))
		return
	}
	if active {
		writeError(w, 409, fmt.Sprintf("wait for or cancel active %s tasks before stopping", name))
		return
	}
	_, err = tx.Exec(r.Context(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1)`, ws, provider)
	if err != nil {
		writeError(w, 500, "cannot revoke runtime credential")
		return
	}
	_, err = tx.Exec(r.Context(), `UPDATE cloud_agent_connection SET enabled=false,revision=revision+1,status='stopped',last_error='' WHERE provider=$2 AND workspace_id=$1`, ws, provider)
	if err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, 500, fmt.Sprintf("cannot stop %s runtime", name))
		return
	}
	h.DaemonTokenCache.Invalidate(r.Context(), revokedHash)
	h.getManagedCloudConnection(provider, w, r)
}

func (h *Handler) managedCloudReady(ctx context.Context, provider string, ws string, revision int64, runtimeID string) error {
	tag, err := h.DB.Exec(ctx, `UPDATE agent_runtime rt SET visibility='public',owner_id=c.owner_id FROM cloud_agent_connection c WHERE rt.id=$1 AND rt.workspace_id=$2 AND rt.provider=$3 AND c.workspace_id=rt.workspace_id AND c.provider=rt.provider AND c.revision=$4`, runtimeID, ws, provider, revision)
	if err != nil {
		return fmt.Errorf("cannot publish managed runtime")
	}
	if tag.RowsAffected() == 0 {
		return context.Canceled
	}
	_, err = h.DB.Exec(ctx, `UPDATE cloud_agent_connection SET status='online',last_error='' WHERE provider=$3 AND workspace_id=$1 AND revision=$2`, ws, revision, provider)
	return err
}

func (h *Handler) managedCloudCredentialAllowed(r *http.Request, ws, daemonID string) (bool, error) {
	provider := managedDaemonProvider(daemonID)
	// Prefer the hash DaemonAuth recorded for the authenticating token: a WS
	// RPC replays the request in-process without an Authorization header
	// (MUL-8154). Fall back to the header for callers outside DaemonAuth.
	tokenHash := middleware.DaemonTokenHashFromContext(r.Context())
	if tokenHash == "" {
		raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if raw == "" {
			return false, nil
		}
		tokenHash = auth.HashToken(raw)
	}
	var allowed bool
	err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM cloud_agent_connection c JOIN daemon_token d ON d.id=c.token_id JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id WHERE c.provider=$4 AND c.workspace_id=$1 AND c.enabled AND d.daemon_id=$2 AND d.token_hash=$3 AND d.expires_at>now() AND m.role IN ('owner','admin'))`, ws, daemonID, tokenHash, provider).Scan(&allowed)
	return allowed, err
}

func (h *Handler) acquireManagedCloudStep(stepCtx context.Context, provider string, ws string, rev int64) (func(), error) {
	tx, err := h.TxStarter.Begin(stepCtx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(stepCtx)
	release := func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = h.DB.Exec(releaseCtx, `UPDATE cloud_agent_connection SET busy_until=NULL WHERE provider=$3 AND workspace_id=$1 AND revision=$2`, ws, rev, provider)
	}
	if _, err = tx.Exec(stepCtx, `SELECT pg_advisory_xact_lock(hashtextextended($1,19))`, ws); err != nil {
		return nil, err
	}
	var valid bool
	err = tx.QueryRow(stepCtx, `SELECT EXISTS(SELECT 1 FROM cloud_agent_connection c JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id WHERE c.provider=$3 AND c.workspace_id=$1 AND c.revision=$2 AND c.enabled=true AND m.role IN ('owner','admin') AND (c.busy_until IS NULL OR c.busy_until<now()))`, ws, rev, provider).Scan(&valid)
	if err != nil {
		return nil, err
	}
	if !valid {
		return nil, context.Canceled
	}
	if _, err := tx.Exec(stepCtx, `UPDATE cloud_agent_connection SET busy_until=now()+interval '45 seconds' WHERE provider=$3 AND workspace_id=$1 AND revision=$2`, ws, rev, provider); err != nil {
		return nil, err
	}
	if err := tx.Commit(stepCtx); err != nil {
		return nil, err
	}
	return release, nil
}
