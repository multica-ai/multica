import type { AgentSkillSummary } from "../types";

/**
 * Whether a composer's `/` menu may offer one of an agent's skills: it must
 * be enabled on the agent, and the viewer must be able to open it. A
 * restricted skill still runs with the agent, but can't be picked by hand.
 */
export function isSlashPickableSkill(skill: Pick<AgentSkillSummary, "enabled" | "restricted">): boolean {
  return skill.enabled !== false && !skill.restricted;
}
