import { z } from "zod";
import type { Agent } from "../types";

// Agent payloads are not schema-parsed as a whole, so this one field is read
// through its own schema: older servers omit it and a malformed value must
// never render as a negative or fractional count.
const RestrictedSkillCountSchema = z.number().int().nonnegative().catch(0);

/** Bound skills the viewer cannot see (left out of `agent.skills`). */
export function restrictedSkillCount(
  agent: Pick<Agent, "restricted_skill_count">,
): number {
  return RestrictedSkillCountSchema.parse(agent.restricted_skill_count);
}
