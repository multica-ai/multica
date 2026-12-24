import type {
  Agent,
  AgentRuntime,
  MemberWithUser,
  SkillGroup,
  SkillSummary,
} from "@multica/core/types";
import type { SkillListFilters } from "@multica/core/skills/stores";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import type { OriginInfo } from "../lib/origin";

export const UNGROUPED_SKILL_GROUP_ID = "__ungrouped__";

export interface SkillRow {
  skill: SkillSummary;
  agents: Agent[];
  creator: MemberWithUser | null;
  runtime: AgentRuntime | null;
  originType: OriginInfo["type"];
  canEdit: boolean;
  /** Resolved workspace skill group, or null when ungrouped / dangling group_id. */
  group?: SkillGroup | null;
}

export function matchesSkillSearch(row: SkillRow, search: string): boolean {
  const query = search.trim().toLowerCase();
  if (!query) return true;
  const { name, description } = row.skill;
  return (
    name.toLowerCase().includes(query) ||
    matchesPinyin(name, query) ||
    (!!description &&
      (description.toLowerCase().includes(query) ||
        matchesPinyin(description, query)))
  );
}

/**
 * Pure row-filter predicate: returns true if the row matches all active
 * filter dimensions. Empty arrays are inactive. Label and group matching are
 * OR-within-dimension, matching Issue list semantics.
 */
export function rowMatchesFilters(
  row: SkillRow,
  filters: SkillListFilters,
): boolean {
  if (filters.usage.length > 0) {
    const usage = row.agents.length > 0 ? "used" : "unused";
    if (!filters.usage.includes(usage)) return false;
  }
  if (
    filters.origins.length > 0 &&
    !filters.origins.includes(row.originType)
  ) {
    return false;
  }
  if (
    filters.agents.length > 0 &&
    !row.agents.some((a) => filters.agents.includes(a.id))
  ) {
    return false;
  }
  if (
    filters.creators.length > 0 &&
    (!row.skill.created_by ||
      !filters.creators.includes(row.skill.created_by))
  ) {
    return false;
  }
  if (filters.labels.length > 0) {
    const labels = row.skill.labels;
    if (!labels || labels.length === 0) return false;
    if (!labels.some((l) => filters.labels.includes(l.id))) return false;
  }
  if (filters.groups && filters.groups.length > 0) {
    // Prefer the resolved group so dangling group_ids match UNGROUPED.
    const effectiveGroupId =
      row.group !== undefined
        ? row.group?.id ?? null
        : row.skill.group_id ?? null;
    const key = effectiveGroupId ?? UNGROUPED_SKILL_GROUP_ID;
    if (!filters.groups.includes(key)) return false;
  }
  return true;
}
