package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/multica-ai/multica/server/internal/connectedapps"
)

// A run whose runtime cannot load a Multica-managed MCP set
// (agent.LoadsManagedMcp) must not receive the MCP servers Multica adds on its
// own: the Connected Apps gateway and per-app servers the server merged into
// the claimed mcp_config, and the daemon's plugin-hook server. Such a runtime
// either refuses to start with them or drops them while the brief still sends
// the agent to their tools (MUL-11297). Servers the user configured stay, so a
// run that asks for MCP the runtime cannot load still fails or warns as before.

// markAppsWithoutManagedMcp returns a copy of apps marked MCPUnavailable, so
// the brief lists MCP apps as unavailable and keeps CLI apps off the gateway.
func markAppsWithoutManagedMcp(apps []ConnectedAppData) []ConnectedAppData {
	if len(apps) == 0 {
		return apps
	}
	marked := make([]ConnectedAppData, len(apps))
	for i, app := range apps {
		app.MCPUnavailable = true
		marked[i] = app
	}
	return marked
}

// stripConnectedAppMcpServers removes the Connected Apps gateway and the server
// of every MCP-served app in apps from cfg, and returns the removed names,
// sorted. When nothing is removed cfg is returned unchanged, so an explicit
// empty set keeps its meaning. When the removal leaves no server and no other
// key, the result is nil: the run has no managed MCP.
func stripConnectedAppMcpServers(cfg json.RawMessage, apps []ConnectedAppData) (json.RawMessage, []string, error) {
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

	added := map[string]bool{connectedapps.GatewayServerName: true}
	for _, app := range apps {
		if app.Provider != connectedapps.CLIProvider && app.ServerName != "" {
			added[app.ServerName] = true
		}
	}
	var removed []string
	for name := range servers {
		if added[name] {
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
