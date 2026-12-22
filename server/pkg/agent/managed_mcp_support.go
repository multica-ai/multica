package agent

// managedMcpSupport classifies every agent type and built-in runtime identity
// by whether its backend delivers a Multica-managed MCP set
// (ExecOptions.McpConfig) to the CLI. Every provider is listed on purpose, so
// a new one cannot fall through to a default; TestManagedMcpSupportCoversEveryProvider
// enforces that, and TestManagedMcpSupportMatchesFrontend keeps the supported
// set in step with packages/core/agents/mcp-support.ts, which hides the MCP tab
// for the rest.
var managedMcpSupport = map[string]bool{
	"antigravity": true, // from agy 1.5.31, see LoadsManagedMcp
	"claude":      true,
	"codearts":    true,
	"codebuddy":   true,
	"codex":       true,
	"cursor":      true,
	"devin":       true,
	"dim":         true,
	"dsh":         true,
	"grok":        true,
	"hermes":      true,
	"kimi":        true,
	"kiro":        true,
	"mcode":       true,
	"omp":         true,
	"openclaw":    true,
	"opencode":    true, // except OpenCode 2.x on `opencode run`, see LoadsManagedMcp
	"pi":          true,
	"qoder":       true,
	"qoderclicn":  true,
	"qwen":        true,
	"qwenpaw":     true,
	"reasonix":    true,
	"traecli":     true,
	"zcode":       true,

	"amp":      false, // refuses to start with a managed set
	"command":  false, // non-LLM script runner; has no MCP channel
	"copilot":  false, // has no MCP channel; the set is dropped
	"deveco":   false, // reads MCP only from DEVECO_CONFIG_CONTENT, not wired yet
	"droid":    false, // refuses to start with a managed set
	"muse":     false, // has no MCP channel; the set is dropped
	"museapp":  false, // remote worker; the set is dropped
	"zeroclaw": false, // its ACP server never reads params.mcpServers
}

// LoadsManagedMcp reports whether a run of agentType, launched with cfg and
// opts, delivers a Multica-managed MCP set to its CLI.
//
// The daemon asks before it adds MCP servers of its own to a run (the
// Connected Apps gateway, per-app servers, plugin-hook tools). A runtime that
// cannot load them either refuses to start (droid, amp, OpenCode 2.x on the
// run transport, agy before 1.5.31) or drops them while the brief still points
// the agent at their tools. An unknown agent type reports false.
func LoadsManagedMcp(agentType string, cfg Config, opts ExecOptions) bool {
	if agentType == "antigravity" {
		return antigravitySupportsManagedMcp(cfg)
	}
	if agentType == "opencode" && opencodeUsesV2Contract(cfg) {
		// 2.x takes MCP servers only over ACP; the run transport refuses
		// them (ErrOpenCodeV2MCPUnsupported).
		useACP, _ := opencodeUsesACP(cfg, opts)
		return useACP
	}
	return managedMcpSupport[agentType]
}
