import type { ChatSession } from "@multica/core/types";

// Never guess the primary thread from recency, pinning, or the current URL.
// The server resolves the first visit and concurrent opens on other devices.
export function agentMainHref(base: string, agentId: string, sessions: readonly ChatSession[] = []) {
  const main = sessions.find((s) =>
    s.agent_id === agentId && s.is_agent_main && s.status === "active" &&
    !s.project_id && !s.is_project_main && !s.channel_source,
  );
  return main
    ? `${base}?session=${encodeURIComponent(main.id)}`
    : `${base}?main=${encodeURIComponent(agentId)}`;
}
