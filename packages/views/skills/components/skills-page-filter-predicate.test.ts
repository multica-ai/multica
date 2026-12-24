// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { SkillListFilters } from "@multica/core/skills/stores";
import type { Agent, Label, SkillSummary } from "@multica/core/types";
import {
  UNGROUPED_SKILL_GROUP_ID,
  matchesSkillSearch,
  rowMatchesFilters,
  type SkillRow,
} from "./skill-list-filter";
import type { SkillGroup } from "@multica/core/types";

function makeSkill(overrides: Partial<SkillSummary> = {}): SkillSummary {
  return {
    id: "skill-1",
    workspace_id: "ws-1",
    name: "review-helper",
    description: "",
    config: {},
    created_by: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeLabel(id: string, name = id): Label {
  return {
    id,
    workspace_id: "ws-1",
    resource_type: "skill",
    name,
    color: "#3b82f6",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

function makeRow(
  skillOverrides: Partial<SkillSummary> = {},
  rowOverrides: Partial<SkillRow> = {},
): SkillRow {
  return {
    skill: makeSkill(skillOverrides),
    agents: [],
    creator: null,
    runtime: null,
    originType: "manual",
    canEdit: true,
    ...rowOverrides,
  };
}

const EMPTY_FILTERS: SkillListFilters = {
  usage: [],
  origins: [],
  agents: [],
  creators: [],
  labels: [],
  groups: [],
};

function withLabels(filters: SkillListFilters, ...ids: string[]): SkillListFilters {
  return { ...filters, labels: ids };
}

describe("matchesSkillSearch", () => {
  const reviewer = makeRow({ name: "PR Reviewer", description: "Reviews pull requests" });
  const chinese = makeRow({ name: "审核助手", description: "代码审查" });

  it.each([
    [reviewer, "", true],
    [reviewer, "   ", true],
    [reviewer, "  REVIEWER ", true],
    [reviewer, "pull requests", true],
    [reviewer, "deploy", false],
    [makeRow(), "pull", false],
    [chinese, "审核", true],
    [chinese, "shenhe", true],
    [chinese, "shzs", true],
    [chinese, "daima", true],
    [chinese, "fabu", false],
  ])("case %#", (row, query, expected) => {
    expect(matchesSkillSearch(row, query)).toBe(expected);
  });
});

describe("rowMatchesFilters — labels dimension", () => {
  const noFilters = EMPTY_FILTERS;

  it("empty labels filter is inactive (all rows pass)", () => {
    const unlabeled = makeRow();
    const labeled = makeRow({ labels: [makeLabel("lab-1")] });
    const empty = makeRow({ labels: [] });
    expect(rowMatchesFilters(unlabeled, noFilters)).toBe(true);
    expect(rowMatchesFilters(labeled, noFilters)).toBe(true);
    expect(rowMatchesFilters(empty, noFilters)).toBe(true);
  });

  it("missing labels fail when a labels filter is on", () => {
    const unlabeled = makeRow();
    expect(rowMatchesFilters(unlabeled, withLabels(noFilters, "lab-1"))).toBe(
      false,
    );
  });

  it("empty labels fail when a labels filter is on", () => {
    const empty = makeRow({ labels: [] });
    expect(rowMatchesFilters(empty, withLabels(noFilters, "lab-1"))).toBe(
      false,
    );
  });

  it("multi-select labels filter is OR-combined", () => {
    const a = makeRow({ labels: [makeLabel("lab-a")] });
    const b = makeRow({ labels: [makeLabel("lab-b")] });
    const neither = makeRow({ labels: [makeLabel("lab-c")] });
    const filters = withLabels(noFilters, "lab-a", "lab-b");
    expect(rowMatchesFilters(a, filters)).toBe(true);
    expect(rowMatchesFilters(b, filters)).toBe(true);
    expect(rowMatchesFilters(neither, filters)).toBe(false);
  });

  it("labels + usage filter: both must pass (AND)", () => {
    const used = makeRow(
      { labels: [makeLabel("lab-1")] },
      { agents: [{ id: "agent-1" } as Agent] },
    );
    const unused = makeRow({ labels: [makeLabel("lab-1")] }, { agents: [] });
    const filters: SkillListFilters = {
      ...noFilters,
      labels: ["lab-1"],
      usage: ["used"],
    };
    expect(rowMatchesFilters(used, filters)).toBe(true);
    expect(rowMatchesFilters(unused, filters)).toBe(false);
  });
});

function makeGroup(id: string, name = id): SkillGroup {
  return {
    id,
    workspace_id: "ws-1",
    name,
    description: "",
    position: 0,
    created_by: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

describe("rowMatchesFilters — groups dimension", () => {
  const noFilters = EMPTY_FILTERS;

  it("empty groups filter passes grouped and ungrouped rows", () => {
    const grouped = makeRow({ group_id: "g-1" }, { group: makeGroup("g-1") });
    const ungrouped = makeRow({ group_id: null }, { group: null });
    expect(rowMatchesFilters(grouped, noFilters)).toBe(true);
    expect(rowMatchesFilters(ungrouped, noFilters)).toBe(true);
  });

  it("matches selected group IDs with OR semantics", () => {
    const g1 = makeRow({ group_id: "g-1" }, { group: makeGroup("g-1") });
    const g2 = makeRow({ group_id: "g-2" }, { group: makeGroup("g-2") });
    const g3 = makeRow({ group_id: "g-3" }, { group: makeGroup("g-3") });
    const ungrouped = makeRow({ group_id: null }, { group: null });
    const filters: SkillListFilters = { ...noFilters, groups: ["g-1", "g-2"] };
    expect(rowMatchesFilters(g1, filters)).toBe(true);
    expect(rowMatchesFilters(g2, filters)).toBe(true);
    expect(rowMatchesFilters(g3, filters)).toBe(false);
    expect(rowMatchesFilters(ungrouped, filters)).toBe(false);
  });

  it("treats null group and dangling group_id as ungrouped", () => {
    const ungrouped = makeRow({ group_id: null }, { group: null });
    const dangling = makeRow({ group_id: "deleted-group" }, { group: null });
    const grouped = makeRow({ group_id: "g-1" }, { group: makeGroup("g-1") });
    const filters: SkillListFilters = {
      ...noFilters,
      groups: [UNGROUPED_SKILL_GROUP_ID],
    };
    expect(rowMatchesFilters(ungrouped, filters)).toBe(true);
    expect(rowMatchesFilters(dangling, filters)).toBe(true);
    expect(rowMatchesFilters(grouped, filters)).toBe(false);
  });

  it("combines groups with labels via AND", () => {
    const match = makeRow(
      { group_id: "g-1", labels: [makeLabel("lab-1")] },
      { group: makeGroup("g-1") },
    );
    const wrongLabel = makeRow(
      { group_id: "g-1", labels: [makeLabel("lab-2")] },
      { group: makeGroup("g-1") },
    );
    const filters: SkillListFilters = {
      ...noFilters,
      groups: ["g-1"],
      labels: ["lab-1"],
    };
    expect(rowMatchesFilters(match, filters)).toBe(true);
    expect(rowMatchesFilters(wrongLabel, filters)).toBe(false);
  });
});
