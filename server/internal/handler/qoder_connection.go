package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/qoderruntime"
)

const qoderProviderID = qoderruntime.Provider

var qoderProvider = managedCloudProvider{
	name: "Qoder Cloud Agents", daemonPrefix: "qoder-managed-",
	catalogPath:    qoderCatalogPath,
	decodeCatalog:  decodeQoderCatalog,
	responseError:  qoderResponseError,
	maxConcurrency: qoderruntime.MaxConcurrencyLimit,
	maxRunTimeout:  240,
	baseURL:        qoderBaseURL,
	client: func(context.Context, string) (*http.Client, error) {
		return &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
	},
	publicOptions: func(cfg managedCloudSettings, view *managedCloudSettingsView) {
		for repo := range cfg.GitHubTokens {
			view.Repositories = append(view.Repositories, repo)
		}
		sort.Strings(view.Repositories)
	},
	decodeConnection: func(dec *json.Decoder) (managedCloudRequest, error) {
		var input struct {
			managedCloudConnectionFields
			QoderToken   string            `json:"qoder_token"`
			GitHubTokens map[string]string `json:"github_tokens"`
		}
		err := dec.Decode(&input)
		return managedCloudRequest{managedCloudConnectionFields: input.managedCloudConnectionFields, Token: input.QoderToken, GitHubTokens: input.GitHubTokens}, err
	},
	decodeEnvironment: func(dec *json.Decoder) (string, string, error) {
		var input struct {
			BaseURL    string `json:"base_url"`
			QoderToken string `json:"qoder_token"`
		}
		err := dec.Decode(&input)
		return input.BaseURL, input.QoderToken, err
	},
	decodeSettings: func(raw []byte, cfg *managedCloudSettings) error {
		var saved struct {
			managedCloudSettings
			QoderToken string `json:"qoder_token"`
		}
		if err := json.Unmarshal(raw, &saved); err != nil {
			return err
		}
		*cfg = saved.managedCloudSettings
		cfg.Token = saved.QoderToken
		return nil
	},
	applyOptions: applyQoderOptions,
	encodeSettings: func(cfg managedCloudSettings) ([]byte, error) {
		// Keep Qoder's own persisted key readable by its existing installations.
		token := cfg.Token
		cfg.Token = ""
		return json.Marshal(struct {
			managedCloudSettings
			QoderToken string `json:"qoder_token,omitempty"`
		}{cfg, token})
	},
	validateAgent: func(raw []byte) error {
		if _, err := qoderruntime.ParseAgentConfig(raw); err != nil {
			if strings.HasPrefix(err.Error(), "default repository") {
				return err
			}
			return fmt.Errorf("select an agent from Qoder Cloud Agents in the agent runtime configuration")
		}
		return nil
	},
	cancelSession: qoderruntime.CancelRemoteSession,
}

func applyQoderOptions(cfg *managedCloudSettings, req managedCloudRequest) error {
	if req.GitHubTokens != nil {
		next := map[string]string{}
		for raw, token := range req.GitHubTokens {
			key, err := qoderruntime.RepositoryKey(raw)
			if err != nil {
				return fmt.Errorf("invalid GitHub repository URL")
			}
			if _, exists := next[key]; exists {
				return fmt.Errorf("duplicate repository binding")
			}
			if token == "" {
				token = cfg.GitHubTokens[key]
			}
			if strings.TrimSpace(token) == "" || strings.ContainsAny(strings.TrimSpace(token), "\r\n\t ") {
				return fmt.Errorf("GitHub token is required for each repository")
			}
			next[key] = strings.TrimSpace(token)
		}
		cfg.GitHubTokens = next
	}
	return nil
}

func (h *Handler) GetQoderConnection(w http.ResponseWriter, r *http.Request) {
	h.getManagedCloudConnection(qoderruntime.Provider, w, r)
}

func (h *Handler) CheckQoderConnection(w http.ResponseWriter, r *http.Request) {
	h.checkManagedCloudConnection(qoderruntime.Provider, w, r)
}

func (h *Handler) SaveQoderConnection(w http.ResponseWriter, r *http.Request) {
	h.saveManagedCloudConnection(qoderruntime.Provider, w, r, false)
}

func (h *Handler) ResumeQoderConnection(w http.ResponseWriter, r *http.Request) {
	h.saveManagedCloudConnection(qoderruntime.Provider, w, r, true)
}

// qoderTaskSignals feeds a managed bridge the task_available hints that wake a
// daemon over its WebSocket. The daemon hub hears enqueues on every API node
// through the realtime relay, so the bridge need not poll claim while idle.
func (h *Handler) qoderTaskSignals() func(string) (<-chan struct{}, func()) {
	if h.DaemonHub == nil {
		return nil
	}
	return h.DaemonHub.WatchTaskAvailable
}

func (h *Handler) StopQoderConnection(w http.ResponseWriter, r *http.Request) {
	h.stopManagedCloudConnection(qoderruntime.Provider, w, r)
}

func (h *Handler) DisconnectQoderConnection(w http.ResponseWriter, r *http.Request) {
	h.disconnectManagedCloudConnection(qoderruntime.Provider, w, r)
}

func (h *Handler) ListQoderAgents(w http.ResponseWriter, r *http.Request) {
	h.listManagedCloudAgents(qoderruntime.Provider, w, r)
}

func (h *Handler) ListQoderEnvironments(w http.ResponseWriter, r *http.Request) {
	h.listManagedCloudEnvironments(qoderruntime.Provider, w, r)
}

func (h *Handler) RunQoderConnections(ctx context.Context, pool *pgxpool.Pool, serverURL string) {
	h.runCloudAgentConnections(ctx, pool, serverURL, qoderruntime.Provider, 8191, h.newQoderBridge)
}

func (h *Handler) newQoderBridge(cfg managedCloudSettings, serverURL, ws string, _ int64, hooks managedBridgeHooks) (managedBridge, error) {
	return qoderruntime.New(qoderruntime.Config{
		DaemonID:       managedDaemonID(qoderruntime.Provider, ws),
		MulticaURL:     serverURL,
		MulticaToken:   cfg.MulticaToken,
		WorkspaceID:    ws,
		QoderURL:       cfg.BaseURL,
		QoderToken:     cfg.Token,
		EnvironmentID:  cfg.EnvironmentID,
		Name:           cfg.Name,
		MaxConcurrency: cfg.MaxConcurrency,
		RunTimeout:     time.Duration(cfg.RunTimeoutMinutes) * time.Minute,
		GitHubTokens:   cfg.GitHubTokens,
		LoadState:      hooks.load,
		SaveState:      hooks.save,
		OnReady:        hooks.ready,
		BeforeStep:     hooks.beforeStep,
		TaskSignals:    h.qoderTaskSignals(),
		GitHubAppToken: func(ctx context.Context, owner, repo string) (string, int64, error) {
			return h.issueQoderRepositoryToken(ctx, ws, owner, repo)
		},
	}, nil)
}
