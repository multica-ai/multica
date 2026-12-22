package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/agentsapiruntime"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
	var grant db.RecoverAgentsAPILeaderTokenParams
	if grant.WorkspaceID, err = util.ParseUUID(ws); err != nil {
		return "", err
	}
	if grant.RuntimeID, err = util.ParseUUID(runtimeID); err != nil {
		return "", err
	}
	if grant.TaskID, err = util.ParseUUID(taskID); err != nil {
		return "", err
	}
	if grant.IssueID, err = util.ParseUUID(issueID); err != nil {
		return "", err
	}
	grant.DaemonID = util.StrToText(managedDaemonID(agentsapiruntime.Provider, ws))
	grant.Revision = rev
	grant.TokenHash = auth.HashToken(token)
	rows, err := h.Queries.RecoverAgentsAPILeaderToken(ctx, grant)
	if err != nil || rows != 1 {
		return "", err
	}
	return token, nil
}
