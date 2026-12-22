// @vitest-environment node
import { describe, expect, it } from "vitest";
import { DOC_READING_GUTTER, ISSUE_READING_GUTTER, READING_COLUMN } from "./reading-column";
import { OBJECT_PAGE_BODY } from "./object-page";
import { CHAT_GUTTER } from "../chat/components/chat-column";

describe("reading column & gutter invariants", () => {
  it("keeps issue detail side gutters strictly symmetric and compensates for scrollbar gutter", () => {
    expect(ISSUE_READING_GUTTER).toContain(
      "md:[--issue-minimap-clearance:max(0px,calc(2.125rem-var(--sb-gutter,0px)))]",
    );
    expect(ISSUE_READING_GUTTER).toContain(
      "md:[--issue-sb-comp:max(0px,calc(0.625rem-var(--sb-gutter,0px)))]",
    );
    const tokens = ISSUE_READING_GUTTER.split(/\s+/).filter(Boolean);
    // No one-sided pl-/pr- overrides: left and right margins must always match.
    expect(tokens.filter((cls) => /(^|:)(pl|pr)-/.test(cls))).toHaveLength(0);
    // Base (<@xl, where the rail hides for the header button) + @xl + @4xl.
    const pxTokens = tokens.filter((cls) => /(^|:)px-/.test(cls));
    expect(pxTokens).toHaveLength(3);
    expect(pxTokens[0]).toBe("px-[var(--space-sm,0.75rem)]");
    expect(pxTokens[1]).toContain("@xl:px-[max(var(--issue-minimap-clearance,0px),");
    expect(pxTokens[2]).toContain("@4xl:px-[max(var(--issue-minimap-clearance,0px),");
  });

  it("preserves Standard < Wide < Full usable width in both 10px classic and 0px overlay scrollbar modes", () => {
    const evalDesktop = (sbGutter: number) => {
      const clearance = Math.max(0, 34 - sbGutter);
      const sbComp = Math.max(0, 10 - sbGutter);
      const bump = 6;
      const compactPad = (g: number) => Math.max(clearance, g, Math.min(36 + sbComp, g + bump + sbComp));
      const desktopPad = (g: number) => Math.max(clearance, g, Math.min(56, g + sbComp));
      return { compactPad, desktopPad };
    };

    for (const sbGutter of [10, 0]) {
      const { compactPad, desktopPad } = evalDesktop(sbGutter);
      // @xl (776px pane): Standard 684 < Wide 696 < Full 708 in BOTH gutter modes
      const xlUsable = [36, 24, 12].map((g) => 776 - 2 * (sbGutter + compactPad(g)));
      expect(xlUsable).toEqual([684, 696, 708]);
      // @4xl (960px pane): Standard 784 < Wide 876 < Full 892 in BOTH gutter modes
      const stdDesktop = 896 - 2 * desktopPad(56);
      const wideDesktop = 960 - 2 * (sbGutter + desktopPad(32));
      const fullDesktop = 960 - 2 * (sbGutter + desktopPad(16));
      expect([stdDesktop, wideDesktop, fullDesktop]).toEqual([784, 876, 892]);
      // Custom theme overrides larger than default stay untouched
      expect(compactPad(48)).toBe(48);
      expect(desktopPad(64)).toBe(64);
    }
  });

  it("exposes --reading-gutter-compact on narrow panes across Issue, Docs, Chat, and Object pages", () => {
    expect(ISSUE_READING_GUTTER).toContain("--reading-gutter-compact");
    expect(DOC_READING_GUTTER).toContain("--reading-gutter-compact");
    expect(CHAT_GUTTER).toContain("--reading-gutter-compact");
    expect(OBJECT_PAGE_BODY).toContain("--reading-gutter-compact");
  });

  it("shares --content-max-width and wires --detail-section-gap on object pages", () => {
    expect(READING_COLUMN).toContain("--content-max-width");
    expect(OBJECT_PAGE_BODY).toContain("--object-page-max-width");
    expect(OBJECT_PAGE_BODY).toContain("space-y-[var(--detail-section-gap,2rem)]");
  });
});
