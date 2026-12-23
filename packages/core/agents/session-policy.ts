// Shared per-agent session continuity policy, stored under
// `runtime_config.session_policy`. Mirrors
// server/internal/agentconfig/session_policy.go — keep both in lockstep.

export type AgentSessionPolicy = "auto" | "fresh" | "resume";

export const AGENT_SESSION_POLICY_FIELD = "session_policy";

/** Read the policy from a runtime_config payload; unknown values mean auto. */
export function parseAgentSessionPolicy(raw: unknown): AgentSessionPolicy {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return "auto";
  const value = (raw as Record<string, unknown>)[AGENT_SESSION_POLICY_FIELD];
  if (value === "fresh" || value === "resume" || value === "auto") {
    return value;
  }
  return "auto";
}

/**
 * Return a copy of runtime_config with session_policy set, preserving every
 * provider-specific key the caller already saved. auto removes the key so an
 * explicit reset leaves the default payload shape.
 */
export function withAgentSessionPolicy(
  raw: Record<string, unknown> | null | undefined,
  policy: AgentSessionPolicy,
): Record<string, unknown> {
  const next: Record<string, unknown> = { ...(raw ?? {}) };
  if (policy === "auto") {
    delete next[AGENT_SESSION_POLICY_FIELD];
  } else {
    next[AGENT_SESSION_POLICY_FIELD] = policy;
  }
  return next;
}
