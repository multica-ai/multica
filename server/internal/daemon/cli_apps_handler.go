package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type cliAppListItem struct {
	ToolkitSlug    string `json:"toolkit_slug"`
	ToolkitName    string `json:"toolkit_name"`
	Provider       string `json:"provider"`
	ServerName     string `json:"server_name"`
	AccountScope   string `json:"account_scope,omitempty"`
	Level          string `json:"level,omitempty"`
	AccountStatus  string `json:"account_status,omitempty"`
	MCPUnavailable bool   `json:"mcp_unavailable,omitempty"`
}

type cliAppActivateRequest struct {
	App string `json:"app"`
}

type cliAppActivateResponse struct {
	App        string            `json:"app"`
	BinaryPath string            `json:"binary_path"`
	Env        map[string]string `json:"env"`
}

type cliAppErrorResponse struct {
	Code           string `json:"code"`
	Error          string `json:"error"`
	MCPUnavailable bool   `json:"mcp_unavailable,omitempty"`
}

func writeCLIAppError(w http.ResponseWriter, status int, code, msg string, mcpUnavailable bool) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(cliAppErrorResponse{
		Code:           code,
		Error:          msg,
		MCPUnavailable: mcpUnavailable,
	})
}

func normalizeCLIAppSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "lark" || s == "lark-cli" || s == "larksuite" {
		return connectedapps.LarkAppSlug
	}
	return s
}

// cliAppsListHandler returns the active task's connected apps metadata without
// exposing any gateway tokens or credentials. Authenticated via the active
// task's MULTICA_TOKEN (which warm-pooled sessions refresh via MULTICA_TASK_ENV_FILE).
func (d *Daemon) cliAppsListHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		activeTask, authResult := d.activeRepoCheckoutTask(r)
		if authResult != repoCheckoutAuthOK {
			d.writeRepoCheckoutAuthError(w, authResult)
			return
		}
		items := make([]cliAppListItem, 0, len(activeTask.ConnectedApps))
		for _, app := range activeTask.ConnectedApps {
			name := strings.TrimSpace(app.ToolkitName)
			if name == "" {
				name = runtimeapps.DisplayNameForToolkitSlug(app.ToolkitSlug)
			}
			items = append(items, cliAppListItem{
				ToolkitSlug:    app.ToolkitSlug,
				ToolkitName:    name,
				Provider:       app.Provider,
				ServerName:     app.ServerName,
				AccountScope:   app.AccountScope,
				Level:          app.Level,
				AccountStatus:  app.AccountStatus,
				MCPUnavailable: app.MCPUnavailable,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"apps": items})
	}
}

// cliAppsActivateHandler lazily activates a CLI-backed Connected App (starting
// with Feishu / Lark) on its first real invocation inside an active task.
//
// Zero-call turns never hit this endpoint, avoiding CA generation, loopback
// port binding, binary probes/downloads, and Warm Session Pool eviction.
func (d *Daemon) cliAppsActivateHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		activeTask, bearerToken, authResult := d.activeRepoCheckoutTaskWithToken(r)
		if authResult != repoCheckoutAuthOK {
			d.writeRepoCheckoutAuthError(w, authResult)
			return
		}

		var req cliAppActivateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
			writeCLIAppError(w, http.StatusBadRequest, "invalid_request", "invalid activation request body", false)
			return
		}
		slug := normalizeCLIAppSlug(req.App)
		if slug == "" {
			writeCLIAppError(w, http.StatusBadRequest, "invalid_request", "app slug is required", false)
			return
		}
		if slug != connectedapps.LarkAppSlug {
			writeCLIAppError(w, http.StatusNotFound, "unsupported_cli_app", "unsupported CLI app: "+slug, false)
			return
		}

		var larkApp *runtimeapps.ConnectedApp
		for i := range activeTask.ConnectedApps {
			app := &activeTask.ConnectedApps[i]
			if app.Provider == connectedapps.CLIProvider && strings.EqualFold(app.ToolkitSlug, connectedapps.LarkAppSlug) {
				larkApp = app
				break
			}
		}
		if larkApp == nil {
			writeCLIAppError(
				w,
				http.StatusNotFound,
				"app_not_attached",
				"Feishu / Lark is not attached to this agent for this run. If a local `lark-cli` is installed on `PATH`, run it directly. If you want a managed Feishu / Lark connection, call apps_request_connection with app=\"feishu\" on multica_apps and end your turn.",
				false,
			)
			return
		}
		if larkApp.AccountStatus == "not_connected" {
			msg := "The Feishu / Lark account is not connected for the person who triggered this run. Call apps_request_connection with app=\"feishu\" on multica_apps and end your turn."
			if larkApp.MCPUnavailable {
				msg = "The Feishu / Lark account is not connected for the person who triggered this run. Ask them to connect Feishu / Lark in Multica and end your turn."
			}
			writeCLIAppError(w, http.StatusConflict, "account_not_connected", msg, larkApp.MCPUnavailable)
			return
		}
		if strings.TrimSpace(activeTask.AppsGatewayToken) == "" || strings.TrimSpace(larkApp.CLIAppID) == "" {
			writeCLIAppError(w, http.StatusServiceUnavailable, "proxy_unavailable", "Feishu / Lark proxy credentials are unavailable for this run.", larkApp.MCPUnavailable)
			return
		}

		proxyURL := strings.TrimSpace(larkApp.CLIProxyURL)
		if proxyURL == "" {
			base := strings.TrimRight(strings.TrimSpace(d.cfg.ServerBaseURL), "/")
			if base == "" {
				writeCLIAppError(w, http.StatusServiceUnavailable, "proxy_unavailable", "Multica server proxy URL is not configured for Feishu / Lark.", larkApp.MCPUnavailable)
				return
			}
			proxyURL = base + connectedapps.LarkProxyPath
		}

		// Tie binary installation/probing directly to the task's turn context so
		// task completion/cancellation immediately aborts in-flight activation.
		actCtx, actCancel := context.WithCancel(r.Context())
		defer actCancel()
		if activeTask.TaskCtx != nil {
			stopTaskWatch := context.AfterFunc(activeTask.TaskCtx, actCancel)
			defer stopTaskWatch()
		}

		res, ensureErr := d.larkInstaller().Ensure(actCtx, func(st protocol.CLIToolStatus) {
			if activeTask.RuntimeID != "" && d.client != nil {
				d.reportLarkCLIStatus(actCtx, activeTask.RuntimeID, st)
			}
		}, d.logger)
		if activeTask.TaskCtx != nil && activeTask.TaskCtx.Err() != nil {
			d.writeRepoCheckoutAuthError(w, repoCheckoutAuthUnknownCredential)
			return
		}
		if ensureErr != nil || strings.TrimSpace(res.Path) == "" {
			if d.logger != nil {
				d.logger.Warn("lazy lark-cli activation: binary unavailable", "task_id", activeTask.TaskID, "error", ensureErr)
			}
			writeCLIAppError(
				w,
				http.StatusServiceUnavailable,
				"binary_missing",
				"A compatible official lark-cli (>= v1.0.46) was not detected and could not be downloaded automatically on this runtime host. Do NOT run an unverified lark-cli from PATH. Ask the user to retry installation from the Feishu app / Runtime page, run `multica daemon ensure-lark-cli` (optionally with MULTICA_LARK_CLI_DOWNLOAD_BASE_URL), or set MULTICA_LARK_CLI_PATH.",
				larkApp.MCPUnavailable,
			)
			return
		}

		binding, stillActive, err := d.registerLarkProxyIfTaskActive(bearerToken, activeTask.TaskID, proxyURL, activeTask.AppsGatewayToken)
		if !stillActive {
			d.writeRepoCheckoutAuthError(w, repoCheckoutAuthUnknownCredential)
			return
		}
		if err != nil {
			if d.logger != nil {
				d.logger.Warn("lazy lark-cli activation: daemon proxy failed", "task_id", activeTask.TaskID, "error", err)
			}
			writeCLIAppError(w, http.StatusServiceUnavailable, "proxy_unavailable", "Multica could not start its local Feishu / Lark authentication proxy: "+err.Error(), larkApp.MCPUnavailable)
			return
		}

		env := map[string]string{
			"LARKSUITE_CLI_PROXY_ENABLE":      "1",
			"LARKSUITE_CLI_PROXY_ADDRESS":     binding.ProxyAddress,
			"LARKSUITE_CLI_CA_PATH":           binding.CACertPath,
			"LARKSUITE_CLI_USER_ACCESS_TOKEN": binding.PlaceholderToken,
			"LARKSUITE_CLI_APP_ID":            strings.TrimSpace(larkApp.CLIAppID),
			"LARKSUITE_CLI_BRAND":             connectedapps.NormalizeLarkBrand(larkApp.CLIBrand),
			"LARKSUITE_CLI_STRICT_MODE":       "user",
			"LARKSUITE_CLI_DEFAULT_AS":        "user",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cliAppActivateResponse{
			App:        connectedapps.LarkAppSlug,
			BinaryPath: res.Path,
			Env:        env,
		})
	}
}
