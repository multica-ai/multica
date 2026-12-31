package agent

import (
	"sort"
	"strings"
)

// filterACPMcpServersForTurn is filterACPMcpServersByCapability plus a note
// for the turn's prompt naming the servers it dropped. The brief is written
// before the handshake, so it can still point the agent at tools a dropped
// server would have provided, such as the Connected Apps gateway (MUL-11297).
func filterACPMcpServersForTurn(servers []any, caps acpMcpTransportCapabilities, backend string, cfg Config) ([]any, string) {
	filtered := filterACPMcpServersByCapability(servers, caps, backend, cfg)
	return filtered, droppedMcpServersNotice(servers, filtered)
}

// droppedMcpServersNotice names the servers in before that are missing from
// after, or returns "" when none are.
func droppedMcpServersNotice(before, after []any) string {
	kept := map[string]bool{}
	for _, raw := range after {
		if entry, ok := raw.(map[string]any); ok {
			if name, _ := entry["name"].(string); name != "" {
				kept[name] = true
			}
		}
	}
	var dropped []string
	for _, raw := range before {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := entry["name"].(string); name != "" && !kept[name] {
			dropped = append(dropped, name)
		}
	}
	return mcpServersUnavailableNotice(dropped)
}

// mcpServersUnavailableNotice tells the agent which MCP servers this run could
// not load, or returns "" when names is empty.
func mcpServersUnavailableNotice(names []string) string {
	if len(names) == 0 {
		return ""
	}
	dropped := make([]string, 0, len(names))
	for _, name := range names {
		dropped = append(dropped, "`"+strings.ReplaceAll(name, "`", "")+"`")
	}
	sort.Strings(dropped)
	return "\n\nThis runtime could not load these MCP servers in this run: " + strings.Join(dropped, ", ") +
		". Their tools are unavailable, even where the instructions above name them. " +
		"If the task needs one, say so in your reply instead of trying to reach it.\n"
}
