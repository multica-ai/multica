package agent

import "strings"

// handleMcpStartupStatus reports the MCP servers whose tools are missing from
// this thread. Codex starts the turn without them and says so only in this
// notification.
func (c *codexClient) handleMcpStartupStatus(params map[string]any) {
	if status, _ := params["status"].(string); status != "failed" {
		return
	}
	server, _ := params["name"].(string)
	message, _ := params["error"].(string)
	c.cfg.Logger.Warn("codex MCP server unavailable", "task_id", c.cfg.TaskID,
		"server", server, "error", sanitizeCodexDiagnostic(message))
	// Only an expired login has a structured reason; one that was never made
	// is told apart by its message.
	if reason, _ := params["failureReason"].(string); reason != "reauthenticationRequired" &&
		!strings.Contains(message, "MCP server is not logged in") {
		return
	}
	// The process keeps running without these tools after someone logs in.
	c.mcpLoginMissing.Store(true)
	if c.mcpLoginNotice == nil || c.onMessage == nil {
		return
	}
	if notice := c.mcpLoginNotice(server); notice != "" {
		c.onMessage(Message{Type: MessageNotice, Content: notice})
	}
}
