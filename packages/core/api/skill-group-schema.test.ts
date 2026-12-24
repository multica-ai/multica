// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "./schema";
import {
  AssignSkillGroupResponseSchema,
  EMPTY_ASSIGN_SKILL_GROUP_RESPONSE,
  EMPTY_SKILL_GROUP,
  EMPTY_SKILL_GROUP_LIST_RESPONSE,
  EMPTY_SKILL_SUMMARY,
  SkillGroupListResponseSchema,
  SkillGroupSchema,
  SkillSummarySchema,
} from "./schemas";

describe("skill group schemas", () => {
  it("defaults missing or malformed group_id on SkillSummarySchema to null", () => {
    const legacy = parseWithFallback(
      { id: "sk-1", workspace_id: "ws-1", name: "review" },
      SkillSummarySchema,
      EMPTY_SKILL_SUMMARY,
      { endpoint: "GET /api/skills" },
    );
    expect(legacy.group_id).toBeNull();

    const malformed = parseWithFallback(
      { id: "sk-2", workspace_id: "ws-1", name: "review", group_id: 12345 },
      SkillSummarySchema,
      EMPTY_SKILL_SUMMARY,
      { endpoint: "GET /api/skills" },
    );
    expect(malformed.group_id).toBeNull();

    const grouped = parseWithFallback(
      { id: "sk-3", workspace_id: "ws-1", name: "review", group_id: "grp-1" },
      SkillSummarySchema,
      EMPTY_SKILL_SUMMARY,
      { endpoint: "GET /api/skills" },
    );
    expect(grouped.group_id).toBe("grp-1");
  });

  it("parses valid and leniently falls back on malformed SkillGroup payloads", () => {
    const valid = parseWithFallback(
      {
        id: "grp-1",
        workspace_id: "ws-1",
        name: "Code Review",
        description: "Review helpers",
        position: 2,
        created_by: "user-1",
        created_at: "2026-12-24T00:00:00Z",
        updated_at: "2026-12-24T00:00:00Z",
        unknown_future_field: "kept-loose",
      },
      SkillGroupSchema,
      EMPTY_SKILL_GROUP,
      { endpoint: "GET /api/skill-groups" },
    );
    expect(valid.id).toBe("grp-1");
    expect(valid.name).toBe("Code Review");
    expect(valid.position).toBe(2);

    const partial = parseWithFallback(
      { id: "grp-2", name: "Deploy", position: "not-a-number" },
      SkillGroupSchema,
      EMPTY_SKILL_GROUP,
      { endpoint: "GET /api/skill-groups" },
    );
    expect(partial.id).toBe("grp-2");
    expect(partial.name).toBe("Deploy");
    expect(partial.position).toBe(0);
    expect(partial.description).toBe("");
    expect(partial.created_by).toBeNull();

    const broken = parseWithFallback(null, SkillGroupSchema, EMPTY_SKILL_GROUP, {
      endpoint: "GET /api/skill-groups",
    });
    expect(broken).toEqual(EMPTY_SKILL_GROUP);
  });

  it("handles malformed SkillGroupListResponse and AssignSkillGroupResponse", () => {
    const listFallback = parseWithFallback(
      { groups: "not-an-array" },
      SkillGroupListResponseSchema,
      EMPTY_SKILL_GROUP_LIST_RESPONSE,
      { endpoint: "GET /api/skill-groups" },
    );
    expect(listFallback.groups).toEqual([]);

    const assign = parseWithFallback(
      { group_id: "grp-1", updated_skill_ids: ["sk-1", "sk-2"] },
      AssignSkillGroupResponseSchema,
      EMPTY_ASSIGN_SKILL_GROUP_RESPONSE,
      { endpoint: "POST /api/skill-groups/assign" },
    );
    expect(assign).toEqual({ group_id: "grp-1", updated_skill_ids: ["sk-1", "sk-2"] });

    const assignMalformed = parseWithFallback(
      { group_id: 99, updated_skill_ids: null },
      AssignSkillGroupResponseSchema,
      EMPTY_ASSIGN_SKILL_GROUP_RESPONSE,
      { endpoint: "POST /api/skill-groups/assign" },
    );
    expect(assignMalformed).toEqual({ group_id: null, updated_skill_ids: [] });
  });
});
