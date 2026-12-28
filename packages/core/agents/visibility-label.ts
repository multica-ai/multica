import type { AgentVisibility } from "../types";

/**
 * Tooltip suitable for read-only badges on hover / list rows. Worded for an
 * EXISTING agent, where `visibility` is the lossy two-state projection of the
 * permission model: `private` covers both a truly owner-only agent and one
 * shared with specific people, so the copy names the owner's grants rather
 * than promising either extreme. It must not claim workspace admins can
 * assign — admins keep management + view access, not invocation.
 */
export const VISIBILITY_TOOLTIP: Record<AgentVisibility, string> = {
  workspace: "Workspace — all members can assign",
  private: "Personal — only the owner and people they allow can assign",
};
