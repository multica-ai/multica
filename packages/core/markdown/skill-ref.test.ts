import { describe, expect, it } from "vitest";
import { hasActiveSkillRef } from "./skill-ref";

describe("hasActiveSkillRef", () => {
  it("detects active legacy slash and dollar skill links", () => {
    expect(hasActiveSkillRef("Please run [/review](slash://skill/s1)")).toBe(true);
    expect(hasActiveSkillRef("Please run [$review](slash://skill/s1)")).toBe(true);
  });

  it("ignores skill links inside blockquotes, inline code, fenced code blocks, and images", () => {
    expect(hasActiveSkillRef("> [/review](slash://skill/s1)")).toBe(false);
    expect(hasActiveSkillRef("  > [$review](slash://skill/s1)")).toBe(false);
    expect(hasActiveSkillRef("`[/review](slash://skill/s1)`")).toBe(false);
    expect(hasActiveSkillRef("``[$review](slash://skill/s1)``")).toBe(false);
    expect(hasActiveSkillRef("```md\n[/review](slash://skill/s1)\n```")).toBe(false);
    expect(hasActiveSkillRef("~~~\n[$review](slash://skill/s1)\n~~~")).toBe(false);
    expect(hasActiveSkillRef("![/review](slash://skill/s1)")).toBe(false);
  });

  it("returns true when an active link coexists with quoted/code links", () => {
    expect(
      hasActiveSkillRef("> [/quoted](slash://skill/q)\n\nRun [/live](slash://skill/live)"),
    ).toBe(true);
  });
});
