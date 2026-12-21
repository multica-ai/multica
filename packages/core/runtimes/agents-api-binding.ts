export function agentsApiAgentId(config: unknown): string {
  if (!config || typeof config !== "object" || !("agent_id" in config)) return "";
  return typeof config.agent_id === "string" ? config.agent_id : "";
}

export function agentsApiEnvironmentId(config: unknown): string {
  if (!config || typeof config !== "object" || !("environment_id" in config)) return "";
  return typeof config.environment_id === "string" ? config.environment_id : "";
}
