// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isSlashPickableSkill } from "./slash-skills";

describe("isSlashPickableSkill", () => {
  it("offers enabled skills the viewer can open", () => {
    expect(isSlashPickableSkill({})).toBe(true);
    expect(isSlashPickableSkill({ enabled: true, restricted: false })).toBe(true);
  });

  it("leaves out disabled and restricted skills", () => {
    expect(isSlashPickableSkill({ enabled: false })).toBe(false);
    expect(isSlashPickableSkill({ restricted: true })).toBe(false);
  });
});
