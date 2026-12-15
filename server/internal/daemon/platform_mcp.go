package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/multica-ai/multica/server/internal/connectedapps"
)

// Multica adds MCP servers of its own to a run: the Connected Apps gateway and
// per-app servers (merged into the claim's mcp_config by the server) and the
// local plugin-hook server. Droid and Amp cannot load a Multica-managed MCP set
// and refuse to start when they receive one, so for those providers the daemon
// removes what Multica added. Servers the user configured are kept, so a run
// that asks for MCP the provider cannot load still fails loudly.

// pluginHookMCPServerName is the MCP server name the plugin-hook tools are
// mounted under.
const pluginHookMCPServerName = "multica-plugins"

// providerRejectsManagedMcp reports whether the provider's backend refuses to
// start when ExecOptions.McpConfig carries any managed MCP set (see
// server/pkg/agent/droid.go and amp.go).
func providerRejectsManagedMcp(provider string) bool {
	switch provider {
	case "droid", "amp":
		return true
	default:
		return false
	}
}

// connectedAppsWithoutMCP keeps the connected apps a run can reach without an
// MCP server (native CLI apps such as Feishu / Lark).
func connectedAppsWithoutMCP(apps []ConnectedAppData) []ConnectedAppData {
	var kept []ConnectedAppData
	for _, app := range apps {
		if app.Provider == connectedapps.CLIProvider {
			kept = append(kept, app)
		}
	}
	return kept
}

// stripPlatformMcpServers removes the MCP servers Multica added to a run from
// cfg: the Connected Apps gateway, the server of every MCP-served connected
// app in apps, and the plugin-hook server. It returns the removed server
// names, sorted. When nothing is removed cfg is returned unchanged, so an
// explicit empty set keeps its meaning. When the removal leaves nothing, the
// result is nil, meaning no managed MCP for this run.
func stripPlatformMcpServers(cfg json.RawMessage, apps []ConnectedAppData) (json.RawMessage, []string, error) {
	trimmed := bytes.TrimSpace(cfg)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return cfg, nil, nil
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &document); err != nil {
		return cfg, nil, fmt.Errorf("parse MCP config: %w", err)
	}
	rawServers, ok := document["mcpServers"]
	if !ok {
		return cfg, nil, nil
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(rawServers, &servers); err != nil {
		return cfg, nil, fmt.Errorf("parse MCP config mcpServers: %w", err)
	}

	platform := map[string]bool{
		connectedapps.GatewayServerName: true,
		pluginHookMCPServerName:         true,
	}
	for _, app := range apps {
		if app.Provider != connectedapps.CLIProvider && app.ServerName != "" {
			platform[app.ServerName] = true
		}
	}
	var removed []string
	for name := range servers {
		if platform[name] {
			removed = append(removed, name)
			delete(servers, name)
		}
	}
	if len(removed) == 0 {
		return cfg, nil, nil
	}
	sort.Strings(removed)

	if len(servers) == 0 {
		delete(document, "mcpServers")
	} else {
		encoded, err := json.Marshal(servers)
		if err != nil {
			return cfg, nil, fmt.Errorf("marshal MCP config mcpServers: %w", err)
		}
		document["mcpServers"] = encoded
	}
	if len(document) == 0 {
		return nil, removed, nil
	}
	out, err := json.Marshal(document)
	if err != nil {
		return cfg, nil, fmt.Errorf("marshal MCP config: %w", err)
	}
	return out, removed, nil
}
