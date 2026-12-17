import { describe, expect, it } from "vitest";
import { buildSkillPickerItems } from "./skill-suggestion";

describe("buildSkillPickerItems", () => {
  const targetSkills = [
    { id: "s1", name: "pr-review", description: "Code review workflow", enabled: true },
    { id: "s2", name: "disabled-skill", description: "Hidden because disabled", enabled: false },
    { id: "s3", name: "restricted-skill", description: "Hidden because restricted", enabled: true, restricted: true },
  ];

  const workspaceSkills = [
    { id: "s1", name: "pr-review", description: "Code review workflow" },
    { id: "s4", name: "ui-design-mocks", description: "Interactive UI prototypes" },
    { id: "s5", name: "发布检查", description: "发版前生产安全核验" },
  ];

  it("groups target-agent enabled skills first and deduplicates workspace ephemeral skills", () => {
    const items = buildSkillPickerItems(targetSkills, workspaceSkills, "");
    expect(items.map((i) => `${i.group}:${i.id}`)).toEqual([
      "agent:s1",
      "workspace:s4",
      "workspace:s5",
    ]);
  });

  it("supports substring, description, and Chinese pinyin matching across both groups", () => {
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "mock").map((i) => i.id)).toEqual(["s4"]);
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "fbjc").map((i) => i.id)).toEqual(["s5"]);
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "prototype").map((i) => i.id)).toEqual(["s4"]);
  });
});
