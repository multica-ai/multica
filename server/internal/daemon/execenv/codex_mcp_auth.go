package execenv

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// Codex resolves all of its MCP OAuth state against CODEX_HOME, and every task
// has its own. That splits the state three ways (codex-rs/rmcp-client/oauth):
//
//   - Where the OS keyring stores logins directly (macOS, Linux with a secret
//     service) the entry is keyed by server name and URL only, so every home
//     sees it.
//   - Where there is no keyring, logins live in CODEX_HOME/.credentials.json,
//     which a new task home does not have.
//   - On Windows they live in CODEX_HOME/secrets, encrypted with a key derived
//     from the CODEX_HOME path, so sharing the file would not help either. In its
//     default "auto" mode Codex reads .credentials.json when that store has no
//     login for a server, and then refreshes the login there.
//
// The locks that serialize token refreshes are in CODEX_HOME too, so tasks
// sharing one login, whichever store holds it, spend the same single-use
// refresh token and sign each other out.
//
// Tasks therefore share one credentials file per agent and one lock directory
// per machine. Codex opens the credentials file with O_NOFOLLOW and rewrites it
// in place, which rules out a symlink and makes a hard link work.
//
// The file always holds a placeholder entry. Codex deletes the file when its
// last entry goes, which would leave the logged-out tokens readable through the
// links of existing tasks; with an entry left it rewrites the file they share.
const (
	// codexMcpAuthRoot holds one Codex home per agent for MCP logins. It lives
	// under WorkspacesRoot, on the same volume as the task homes, so they can
	// hard-link to it. The dot prefix keeps the GC's workspace walk out of it.
	codexMcpAuthRoot        = ".codex-mcp-auth"
	codexMcpCredentialsFile = ".credentials.json"
	codexMcpOAuthLocksDir   = "mcp-oauth-locks"
	// codexMcpCredentialsSeed has the fields Codex requires of an entry. Its
	// empty URL matches no server.
	codexMcpCredentialsSeed = `{"multica-placeholder":{"server_name":"multica-placeholder","server_url":"","client_id":"","access_token":""}}`
)

var (
	// ErrCodexMcpServerNotConfigured means the task's config.toml has no server
	// of that name an OAuth login applies to: a Codex plugin brought it, or it
	// authenticates with a static token.
	ErrCodexMcpServerNotConfigured = errors.New("no MCP server of that name takes a login in the task's Codex config")
	// ErrCodexMcpLoginNotShareable means the user pinned the keyring store on a
	// machine where Codex ties keyring logins to one CODEX_HOME.
	ErrCodexMcpLoginNotShareable = errors.New(`mcp_oauth_credentials_store = "keyring" ties MCP logins to one CODEX_HOME`)
)

// CodexMcpAuthHome returns the agent's Codex home for MCP logins on this
// machine, or "" when there is no agent to key on.
func CodexMcpAuthHome(workspacesRoot, agentID string) string {
	agent := sanitizePathSegment(agentID)
	if workspacesRoot == "" || agent == "" {
		return ""
	}
	return filepath.Join(workspacesRoot, codexMcpAuthRoot, agent)
}

// codexMcpOAuthConfig is the part of config.toml that decides where Codex
// keeps MCP logins.
type codexMcpOAuthConfig struct {
	Store    string `toml:"mcp_oauth_credentials_store"`
	Features struct {
		SecretAuthStorage *bool `toml:"secret_auth_storage"`
	} `toml:"features"`
}

// encryptsPerHome reports whether Codex's keyring store is the encrypted file
// tied to one CODEX_HOME rather than the OS keyring itself.
func (c codexMcpOAuthConfig) encryptsPerHome(goos string) bool {
	if c.Features.SecretAuthStorage != nil {
		return *c.Features.SecretAuthStorage
	}
	return resolveGOOS(goos) == "windows"
}

// prepareCodexMcpAuth joins a task's Codex home to the agent's MCP logins and
// to the machine's refresh locks. Failures leave the logins task-local.
func prepareCodexMcpAuth(codexHome, sharedHome, authHome string, logger *slog.Logger) {
	locks := filepath.Join(sharedHome, codexMcpOAuthLocksDir)
	if err := ensureCodexDirLink(filepath.Join(codexHome, codexMcpOAuthLocksDir), locks); err != nil {
		logger.Warn("execenv: share codex mcp refresh locks failed; concurrent runs may sign each other out", "error", err)
	}
	if authHome == "" {
		return
	}
	if err := linkCodexMcpCredentials(codexHome, authHome, locks); err != nil {
		logger.Warn("execenv: share codex mcp logins failed; MCP logins stay task-local", "auth_home", authHome, "error", err)
	}
}

// codexMcpAuthMu serializes changes to the login homes between this daemon's
// tasks: an agent's first tasks can start together and all create its home.
var codexMcpAuthMu sync.Mutex

func linkCodexMcpCredentials(codexHome, authHome, locks string) error {
	codexMcpAuthMu.Lock()
	defer codexMcpAuthMu.Unlock()
	if err := os.MkdirAll(authHome, 0o700); err != nil {
		return fmt.Errorf("create codex mcp auth home: %w", err)
	}
	if err := ensureCodexDirLink(filepath.Join(authHome, codexMcpOAuthLocksDir), locks); err != nil {
		return err
	}
	store := filepath.Join(authHome, codexMcpCredentialsFile)
	if err := ensureCodexMcpCredentials(store); err != nil {
		return err
	}
	dst := filepath.Join(codexHome, codexMcpCredentialsFile)
	if codexMcpCredentialsLinked(codexHome, authHome) {
		return nil
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove stale codex mcp credentials: %w", err)
	}
	if err := os.Link(store, dst); err != nil {
		return fmt.Errorf("link codex mcp credentials: %w", err)
	}
	return nil
}

// ensureCodexMcpCredentials creates a credentials file without logins. It
// appears with its content in place: Codex fails to parse an empty one.
func ensureCodexMcpCredentials(store string) error {
	if _, err := os.Lstat(store); err == nil {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(store), ".credentials-*")
	if err != nil {
		return fmt.Errorf("create codex mcp credentials: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(codexMcpCredentialsSeed)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Link(tmp.Name(), store)
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create codex mcp credentials: %w", err)
	}
	return nil
}

func codexMcpCredentialsLinked(codexHome, authHome string) bool {
	task, err := os.Lstat(filepath.Join(codexHome, codexMcpCredentialsFile))
	if err != nil {
		return false
	}
	store, err := os.Lstat(filepath.Join(authHome, codexMcpCredentialsFile))
	return err == nil && os.SameFile(task, store)
}

// CodexMcpLoginServers returns the names that can still use a login in this
// task. A nil result means the config could not be checked.
func CodexMcpLoginServers(codexHome string) map[string]bool {
	var config struct {
		Servers map[string]map[string]any `toml:"mcp_servers"`
	}
	data, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil || toml.Unmarshal(data, &config) != nil {
		return nil
	}
	servers := make(map[string]bool)
	for name, server := range config.Servers {
		enabled, set := server["enabled"].(bool)
		if (!set || enabled) && codexMcpServerTakesLogin(server) {
			servers[name] = true
		}
	}
	return servers
}

// PrepareCodexMcpLogin makes authHome a Codex home from which `codex mcp login
// <server>` saves a login the agent's runs read. A task's own home is no place
// to log in from: it is removed with the task. Only the servers a run asked a
// login for are carried over: the task's other servers can hold credentials
// that must not outlive it, such as the token in a session proxy URL.
//
// Where Codex encrypts logins per CODEX_HOME, the login home alone uses the file
// store, which every run falls back to. unencrypted reports that the login will
// be saved in that file, which the user should know before logging in.
func PrepareCodexMcpLogin(codexHome, authHome, server, goos string) (unencrypted bool, err error) {
	data, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return false, fmt.Errorf("read codex config: %w", err)
	}
	var task map[string]any
	if err := toml.Unmarshal(data, &task); err != nil {
		return false, fmt.Errorf("parse codex config: %w", err)
	}
	var oauth codexMcpOAuthConfig
	if err := toml.Unmarshal(data, &oauth); err != nil {
		return false, fmt.Errorf("parse codex config: %w", err)
	}

	all, _ := task["mcp_servers"].(map[string]any)
	serverConfig, _ := all[server].(map[string]any)
	if !codexMcpServerTakesLogin(serverConfig) {
		return false, ErrCodexMcpServerNotConfigured
	}
	if authHome == "" {
		return false, errors.New("no codex mcp auth home for this agent")
	}
	store := oauth.Store
	if oauth.encryptsPerHome(goos) {
		if store == "keyring" {
			return false, ErrCodexMcpLoginNotShareable
		}
		store = "file"
	}
	if store == "file" && !codexMcpCredentialsLinked(codexHome, authHome) {
		return false, errors.New("the task does not share the agent's codex mcp credentials")
	}

	codexMcpAuthMu.Lock()
	defer codexMcpAuthMu.Unlock()
	loginConfig := filepath.Join(authHome, "config.toml")
	// Keep the servers of earlier notices, whose commands are still valid. An
	// unreadable file is simply replaced.
	var previous struct {
		Servers map[string]any `toml:"mcp_servers"`
	}
	if data, err := os.ReadFile(loginConfig); err == nil {
		_ = toml.Unmarshal(data, &previous)
	}
	servers := map[string]any{}
	maps.Copy(servers, previous.Servers)
	servers[server] = serverConfig

	login := map[string]any{"mcp_servers": servers}
	if store != "" {
		login["mcp_oauth_credentials_store"] = store
	}
	for _, key := range []string{"mcp_oauth_callback_port", "mcp_oauth_callback_url"} {
		if v, ok := task[key]; ok {
			login[key] = v
		}
	}
	if v := oauth.Features.SecretAuthStorage; v != nil {
		login["features"] = map[string]any{"secret_auth_storage": *v}
	}
	out, err := toml.Marshal(login)
	if err != nil {
		return false, fmt.Errorf("render codex mcp login config: %w", err)
	}
	return store == "file", writeFileAtomic(loginConfig, out, 0o600)
}

// codexMcpServerTakesLogin reports whether Codex would use an OAuth login for a
// server: a remote one without a bearer token or Authorization header.
func codexMcpServerTakesLogin(server map[string]any) bool {
	if url, _ := server["url"].(string); url == "" {
		return false
	}
	if _, ok := server["bearer_token_env_var"]; ok {
		return false
	}
	for _, key := range []string{"http_headers", "env_http_headers"} {
		headers, _ := server[key].(map[string]any)
		for name := range headers {
			if strings.EqualFold(name, "authorization") {
				return false
			}
		}
	}
	return true
}
