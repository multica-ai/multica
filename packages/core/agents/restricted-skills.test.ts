// @vitest-environment node
import { describe, expect, it } from "vitest";
import { restrictedSkillCount } from "./restricted-skills";

describe("restrictedSkillCount", () => {
  it("reads the server count", () => {
    expect(restrictedSkillCount({ restricted_skill_count: 3 })).toBe(3);
    expect(restrictedSkillCount({ restricted_skill_count: 0 })).toBe(0);
  });

  it("defaults to 0 when an older server omits it", () => {
    expect(restrictedSkillCount({})).toBe(0);
  });

  it.each([null, -1, 1.5, "2", Number.NaN])("treats malformed %j as 0", (value) => {
    expect(
      restrictedSkillCount({ restricted_skill_count: value as unknown as number }),
    ).toBe(0);
  });
});
