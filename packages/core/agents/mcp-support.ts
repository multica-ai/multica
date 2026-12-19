// The set of runtime providers whose backend reads `agent.mcp_config` and
// forwards MCP servers to the underlying CLI. The MCP config tab is hidden
// for every other provider so a user can't save a value the runtime will
// silently ignore. Keep this list in sync with the backends in
// `server/pkg/agent/` that read `ExecOptions.McpConfig`, plus providers whose
// per-task preparers in `server/internal/daemon/execenv/` materialise MCP
// config for CLIs that do not receive it through ExecOptions. The daemon
// keeps the same list in `server/pkg/agent/managed_mcp_support.go` to decide
// whether a run gets Multica's own MCP servers (Connected Apps, plugin hooks);
// a Go test fails when the two drift apart.
const MCP_SUPPORTED_PROVIDERS = new Set([
  "antigravity",
  "claude",
  "codebuddy",
  "codearts",
  "codex",
  "cursor",
  "grok",
  "hermes",
  "kimi",
  "reasonix",
  "dsh",
  "kiro",
  "opencode",
  "openclaw",
  "pi",
  "qoder",
  "qoderclicn",
  "qwen",
  "qwenpaw",
  "mcode",
  "devin",
  "traecli",
  "dim",
  "omp",
  "zcode",
]);

export function providerSupportsMcpConfig(provider: string | undefined | null): boolean {
  if (!provider) return false;
  return MCP_SUPPORTED_PROVIDERS.has(provider);
}

/**
 * Whether a server in the runtime's own MCP configuration beats a
 * same-named Multica server. Antigravity always loads
 * ~/.gemini/config/mcp_config.json, and its entry wins on overlap, so the
 * daemon skips the duplicate managed entry and logs/surfaces a non-blocking
 * warning while continuing with the runtime entry. For every other provider
 * the Multica server overrides the runtime one.
 */
export function providerRuntimeMcpWinsNameClash(
  provider: string | undefined | null,
): boolean {
  return provider === "antigravity";
}
