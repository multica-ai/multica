package daemon

import (
	"encoding/json"
	"reflect"
)

// A run whose runtime cannot load a Multica-managed MCP set
// (agent.LoadsManagedMcp) must not receive the MCP servers Multica adds on its
// own: the Connected Apps gateway and per-app servers the server merged into
// the claimed mcp_config, and the daemon's plugin-hook server. Such a runtime
// either refuses to start with them or drops them while the brief still sends
// the agent to their tools (MUL-11297). The claim carries the configuration
// from before the Connected Apps merge (AgentData.McpConfigWithoutApps), so
// servers the user configured still reach the runtime, which keeps failing or
// warning about them as before.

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

// appsOverlayMcpServers names the servers in config that the Connected Apps
// merge put there: the ones withoutApps lacks or holds with another entry,
// since the overlay replaces a server the user configured under the same name.
func appsOverlayMcpServers(config, withoutApps json.RawMessage) []string {
	servers := func(raw json.RawMessage) map[string]any {
		var doc struct {
			McpServers map[string]any `json:"mcpServers"`
		}
		_ = json.Unmarshal(raw, &doc)
		return doc.McpServers
	}
	configured := servers(withoutApps)
	var names []string
	for name, entry := range servers(config) {
		if own, ok := configured[name]; !ok || !reflect.DeepEqual(own, entry) {
			names = append(names, name)
		}
	}
	return names
}
