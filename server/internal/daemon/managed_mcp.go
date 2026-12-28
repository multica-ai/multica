package daemon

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
