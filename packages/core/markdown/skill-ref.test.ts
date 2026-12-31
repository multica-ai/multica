// @vitest-environment node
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

  it.each([
    ["indented code", "    [$review](slash://skill/s1)"],
    ["tab-indented code", "\t[$review](slash://skill/s1)"],
    ["lazy blockquote continuation", "> Example\n[$review](slash://skill/s1)"],
    ["nested list code fence", "- Example\n\n  ```md\n  [$review](slash://skill/s1)\n  ```"],
    ["a longer backtick run within a code span", "`example `` [$review](slash://skill/s1) `"],
    ["escaped link opener", "\\[$review](slash://skill/s1)"],
    ["HTML comment", "<!-- [$review](slash://skill/s1) -->"],
  ])("ignores skill syntax in %s", (_context, markdown) => {
    expect(hasActiveSkillRef(markdown)).toBe(false);
    expect(hasActiveSkillRef(`${markdown}\n\nRun [$live](slash://skill/live)`)).toBe(true);
  });

  it("recognizes a real skill after escaped image punctuation", () => {
    expect(hasActiveSkillRef("\\![$review](slash://skill/s1)")).toBe(true);
  });

  it.each([
    "[$review][skill]\n\n[skill]: slash://skill/s1",
    "<slash://skill/s1>",
    "[review](slash://skill/s1)",
  ])("requires an explicit picker link (%s)", (markdown) => {
    expect(hasActiveSkillRef(markdown)).toBe(false);
  });
});
