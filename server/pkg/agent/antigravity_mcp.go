package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// antigravityMcpPluginName names the plugin that carries an agent's MCP
// servers. agy discovers plugins under `.agents/plugins/<name>/` in every
// workspace directory, including directories added with --add-dir, and loads
// the servers listed in the plugin's mcp_config.json. agy prefixes each tool
// with `mcp_<plugin>_<server>_` inside a 64-character limit, so the name is short.
const antigravityMcpPluginName = "multica"

// antigravityMcpMinVersion is the oldest agy verified to load stdio and
// Streamable HTTP servers from a plugin in an --add-dir directory, to start
// stdio servers in the configured cwd, and to keep the servers when a
// conversation resumes.
const antigravityMcpMinVersion = "1.5.27"

// antigravityMcpServer is one entry of agy's mcp_config.json. A stdio server
// sets Command; a remote server sets ServerURL and speaks Streamable HTTP.
// agy starts a plugin's stdio server in the plugin directory unless Cwd is set.
type antigravityMcpServer struct {
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Cwd       string            `json:"cwd,omitempty"`
	ServerURL string            `json:"serverUrl,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// buildAntigravityMcpServers converts the agent's mcp_config (Claude-style
// `{"mcpServers": {...}}`) into agy's server map. A stdio server runs in its
// own cwd when the entry sets one, else in the task's working directory.
// Entries agy cannot run are logged and skipped: an entry with neither command
// nor url, and a legacy SSE server, which agy does not support.
//
// NOTE: agy has no flag that turns off its user-level MCP servers and
// plugins, so an explicitly empty managed config ({"mcpServers": {}}) adds no
// servers and leaves those in place.
func buildAntigravityMcpServers(raw json.RawMessage, cwd string, logger *slog.Logger) (map[string]antigravityMcpServer, error) {
	trimmed := bytes.TrimSpace(raw)
	if !hasManagedMcpConfig(trimmed) {
		return nil, nil
	}
	var parsed struct {
		McpServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return nil, fmt.Errorf("parse mcp_config json: %w", err)
	}
	if len(parsed.McpServers) == 0 {
		warnNonCanonicalMcpConfigKey(trimmed, logger)
		return nil, nil
	}

	servers := make(map[string]antigravityMcpServer, len(parsed.McpServers))
	for name, entryRaw := range parsed.McpServers {
		var entry struct {
			Type    string            `json:"type"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Cwd     string            `json:"cwd"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(entryRaw, &entry); err != nil {
			warnSkippedAntigravityMcpServer(logger, name, fmt.Sprintf("parse entry: %v", err))
			continue
		}
		command := strings.TrimSpace(entry.Command)
		url := strings.TrimSpace(entry.URL)
		switch {
		case command != "":
			serverCwd := strings.TrimSpace(entry.Cwd)
			if serverCwd == "" {
				serverCwd = cwd
			}
			servers[name] = antigravityMcpServer{Command: command, Args: entry.Args, Env: entry.Env, Cwd: serverCwd}
		case url != "" && strings.EqualFold(strings.TrimSpace(entry.Type), "sse"):
			warnSkippedAntigravityMcpServer(logger, name, "agy supports Streamable HTTP servers, not legacy SSE")
		case url != "":
			servers[name] = antigravityMcpServer{ServerURL: url, Headers: entry.Headers}
		default:
			warnSkippedAntigravityMcpServer(logger, name, "entry has neither command nor url")
		}
	}
	return servers, nil
}

func warnSkippedAntigravityMcpServer(logger *slog.Logger, name, reason string) {
	if logger != nil {
		logger.Warn("skipping mcp_config entry for agy", "name", name, "reason", reason)
	}
}

// validateAntigravityMcpVersion fails a run that has MCP servers to deliver
// when the detected agy is older than antigravityMcpMinVersion or unknown.
func validateAntigravityMcpVersion(detected string) error {
	version, err := parseSemver(detected)
	if err != nil {
		return fmt.Errorf("antigravity MCP requires agy %s or later; could not verify detected version %q; upgrade agy or remove the MCP configuration", antigravityMcpMinVersion, detected)
	}
	minimum, _ := parseSemver(antigravityMcpMinVersion)
	if version.lessThan(minimum) {
		return fmt.Errorf("antigravity MCP requires agy %s or later (detected %s); upgrade agy or remove the MCP configuration", antigravityMcpMinVersion, detected)
	}
	return nil
}

// writeAntigravityMcpPlugin writes the servers as an agy plugin in a private
// temp directory and returns that directory, which the run passes to agy with
// --add-dir. The plugin stays outside the task's working directory, so the
// server credentials never land in a repository the run may commit. It
// returns "" when there are no servers to deliver.
func writeAntigravityMcpPlugin(servers map[string]antigravityMcpServer) (string, error) {
	if len(servers) == 0 {
		return "", nil
	}
	config, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return "", fmt.Errorf("encode agy mcp_config: %w", err)
	}
	manifest, err := json.Marshal(map[string]string{"name": antigravityMcpPluginName})
	if err != nil {
		return "", fmt.Errorf("encode agy plugin manifest: %w", err)
	}

	root, err := os.MkdirTemp("", "multica-agy-mcp-*")
	if err != nil {
		return "", fmt.Errorf("create agy mcp dir: %w", err)
	}
	pluginDir := filepath.Join(root, ".agents", "plugins", antigravityMcpPluginName)
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		_ = os.RemoveAll(root)
		return "", fmt.Errorf("create agy mcp plugin dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), manifest, 0o600); err != nil {
		_ = os.RemoveAll(root)
		return "", fmt.Errorf("write agy plugin manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "mcp_config.json"), config, 0o600); err != nil {
		_ = os.RemoveAll(root)
		return "", fmt.Errorf("write agy mcp_config: %w", err)
	}
	return root, nil
}
