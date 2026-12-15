package agent

import (
	"bytes"
	"encoding/json"
)

// hasManagedMcpConfig preserves the API's three-state MCP semantics. Only SQL
// NULL / JSON null mean "inherit the runtime configuration"; any object,
// including an explicitly empty one, is a managed set and enables strict mode.
func hasManagedMcpConfig(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// ProviderRejectsManagedMcpConfig reports whether the provider's backend
// refuses to start when ExecOptions.McpConfig carries any managed MCP set
// (see droid.go and amp.go). Callers that add MCP servers on the platform's
// own behalf, such as the per-task Connected Apps gateway overlay, must skip
// those providers; otherwise every run fails before the CLI launches.
func ProviderRejectsManagedMcpConfig(provider string) bool {
	switch provider {
	case "droid", "amp":
		return true
	default:
		return false
	}
}
