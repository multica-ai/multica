package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/agentsapiruntime"
	"github.com/multica-ai/multica/server/internal/auth"
)

const (
	agentsAPIProviderID  = agentsapiruntime.Provider
	agentsAPIProductName = agentsapiruntime.ProductName
)

func agentsAPIConnectionName(name string) string {
	if name == "Apsara Agents API" || name == "Agents API" {
		return agentsAPIProductName
	}
	return name
}

var agentsAPIProvider = managedCloudProvider{
	name: agentsAPIProductName, daemonPrefix: "agents-api-managed-",
	catalogPath:    agentsAPICatalogPath,
	decodeCatalog:  decodeAgentsAPICatalog,
	responseError:  agentsAPIResponseError,
	maxConcurrency: agentsapiruntime.MaxConcurrencyLimit,
	maxRunTimeout:  1440,
	baseURL: func(raw string) (string, bool) {
		base, err := agentsapiruntime.ManagedBaseURL(raw)
		return base, err == nil
	},
	client:                  agentsapiruntime.ManagedHTTPClient,
	supportsWorkspaceSkills: true,
	publicOptions: func(cfg managedCloudSettings, view *managedCloudSettingsView) {
		view.PassTokenViaEnvironment = cfg.PassTokenViaEnvironment
	},
	decodeConnection: func(dec *json.Decoder) (managedCloudRequest, error) {
		var input struct {
			managedCloudConnectionFields
			Token                   string `json:"token"`
			PassTokenViaEnvironment bool   `json:"pass_token_via_environment"`
		}
		err := dec.Decode(&input)
		return managedCloudRequest{managedCloudConnectionFields: input.managedCloudConnectionFields, Token: input.Token, PassTokenViaEnvironment: input.PassTokenViaEnvironment}, err
	},
	decodeEnvironment: func(dec *json.Decoder) (string, string, error) {
		var input struct {
			BaseURL string `json:"base_url"`
			Token   string `json:"token"`
		}
		err := dec.Decode(&input)
		return input.BaseURL, input.Token, err
	},
	decodeSettings: func(raw []byte, cfg *managedCloudSettings) error {
		if err := json.Unmarshal(raw, cfg); err != nil {
			return err
		}
		cfg.Name = agentsAPIConnectionName(cfg.Name)
		return nil
	},
	applyOptions: func(cfg *managedCloudSettings, req managedCloudRequest) error {
		cfg.Name = agentsAPIConnectionName(cfg.Name)
		cfg.PassTokenViaEnvironment = req.PassTokenViaEnvironment
		return nil
	},
	encodeSettings: func(cfg managedCloudSettings) ([]byte, error) { return json.Marshal(cfg) },
	validateAgent:  func(raw []byte) error { _, err := agentsapiruntime.ParseAgentConfig(raw); return err },
	cancelSession:  agentsapiruntime.CancelRemoteSession,
}

func (h *Handler) GetAgentsAPIConnection(w http.ResponseWriter, r *http.Request) {
	h.getManagedCloudConnection(agentsapiruntime.Provider, w, r)
}

func (h *Handler) CheckAgentsAPIConnection(w http.ResponseWriter, r *http.Request) {
	h.checkManagedCloudConnection(agentsapiruntime.Provider, w, r)
}

func (h *Handler) SaveAgentsAPIConnection(w http.ResponseWriter, r *http.Request) {
	h.saveManagedCloudConnection(agentsapiruntime.Provider, w, r, false)
}

func (h *Handler) ResumeAgentsAPIConnection(w http.ResponseWriter, r *http.Request) {
	h.saveManagedCloudConnection(agentsapiruntime.Provider, w, r, true)
}

func (h *Handler) StopAgentsAPIConnection(w http.ResponseWriter, r *http.Request) {
	h.stopManagedCloudConnection(agentsapiruntime.Provider, w, r)
}

func (h *Handler) DisconnectAgentsAPIConnection(w http.ResponseWriter, r *http.Request) {
	h.disconnectManagedCloudConnection(agentsapiruntime.Provider, w, r)
}

func (h *Handler) ListAgentsAPIAgents(w http.ResponseWriter, r *http.Request) {
	h.listManagedCloudAgents(agentsapiruntime.Provider, w, r)
}

func (h *Handler) ListAgentsAPIEnvironments(w http.ResponseWriter, r *http.Request) {
	h.listSavedManagedCatalog(agentsapiruntime.Provider, "environments", w, r)
}

func (h *Handler) RunAgentsAPIConnections(ctx context.Context, pool *pgxpool.Pool, serverURL string) {
	h.runCloudAgentConnections(ctx, pool, serverURL, agentsapiruntime.Provider, 8192, h.newAgentsAPIBridge)
}

func (h *Handler) newAgentsAPIBridge(cfg managedCloudSettings, serverURL, ws string, rev int64, hooks managedBridgeHooks) (managedBridge, error) {
	sessionServerURL, _ := daemonSetupURLsFromEnv()
	if sessionServerURL == "" {
		sessionServerURL = serverURL
	}
	return agentsapiruntime.New(agentsapiruntime.Config{
		DaemonID:                managedDaemonID(agentsapiruntime.Provider, ws),
		MulticaURL:              serverURL,
		MulticaToken:            cfg.MulticaToken,
		WorkspaceID:             ws,
		SessionServerURL:        sessionServerURL,
		APIURL:                  cfg.BaseURL,
		APIToken:                cfg.Token,
		JournalEnvironmentID:    cfg.EnvironmentID,
		PassTokenViaEnvironment: cfg.PassTokenViaEnvironment,
		Name:                    cfg.Name,
		MaxConcurrency:          cfg.MaxConcurrency,
		RunTimeout:              time.Duration(cfg.RunTimeoutMinutes) * time.Minute,
		LoadState:               hooks.load,
		SaveState:               hooks.save,
		OnReady:                 hooks.ready,
		BeforeStep:              hooks.beforeStep,
		RecoverLeaderToken: func(ctx context.Context, runtimeID, taskID, issueID string) (string, error) {
			return h.recoverAgentsAPILeaderToken(ctx, ws, rev, runtimeID, taskID, issueID)
		},
		BeforeResume: func(ctx context.Context, sessionID string) error {
			return h.reclaimAgentsAPISessionCleanup(ctx, ws, rev, sessionID)
		},
		ReloadLimits: func(ctx context.Context) (int, time.Duration, error) {
			var encrypted string
			if err := h.DB.QueryRow(ctx, `SELECT config_encrypted FROM cloud_agent_connection WHERE provider=$3 AND workspace_id=$1 AND revision=$2 AND enabled`, ws, rev, agentsapiruntime.Provider).Scan(&encrypted); err != nil {
				return 0, 0, err
			}
			raw, err := h.openVCSSecret(encrypted)
			if err != nil {
				return 0, 0, err
			}
			var current managedCloudSettings
			if err := json.Unmarshal([]byte(raw), &current); err != nil {
				return 0, 0, err
			}
			current = current.withDefaults()
			return current.MaxConcurrency, time.Duration(current.RunTimeoutMinutes) * time.Minute, nil
		},
	}, nil)
}

func (h *Handler) recoverAgentsAPILeaderToken(ctx context.Context, ws string, rev int64, runtimeID, taskID, issueID string) (string, error) {
	token, err := auth.GenerateAgentTaskToken()
	if err != nil {
		return "", err
	}
	// Retain the original grant and expiry. A revoked grant, reassigned runtime,
	// changed leader, or disabled connection cannot authorize delivery.
	tag, err := h.DB.Exec(ctx, `INSERT INTO task_token(token_hash,task_id,agent_id,workspace_id,user_id,expires_at)
                SELECT $1,t.id,t.agent_id,rt.workspace_id,rt.owner_id,tt.expires_at
                FROM agent_task_queue t
                JOIN agent_runtime rt ON rt.id=t.runtime_id
                JOIN squad s ON s.id=t.squad_id AND s.workspace_id=rt.workspace_id AND s.leader_id=t.agent_id AND s.archived_at IS NULL
                JOIN cloud_agent_connection cc ON cc.workspace_id=rt.workspace_id AND cc.provider=rt.provider AND cc.enabled AND cc.owner_id=rt.owner_id AND cc.revision=$7
                JOIN task_token tt ON tt.task_id=t.id AND tt.agent_id=t.agent_id AND tt.workspace_id=rt.workspace_id AND tt.user_id=rt.owner_id
                WHERE rt.workspace_id=$2 AND rt.id=$3 AND t.id=$4 AND t.issue_id=$5 AND rt.daemon_id=$6
                AND rt.provider='agents_api' AND t.is_leader_task AND t.status='running' AND tt.expires_at>now()
                ORDER BY tt.expires_at LIMIT 1`, auth.HashToken(token), ws, runtimeID, taskID, issueID, managedDaemonID(agentsapiruntime.Provider, ws), rev)
	if err != nil || tag.RowsAffected() != 1 {
		return "", err
	}
	return token, nil
}
