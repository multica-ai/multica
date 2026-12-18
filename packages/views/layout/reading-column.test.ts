// @vitest-environment node
import { describe, expect, it } from "vitest";
import { DOC_READING_GUTTER, ISSUE_READING_GUTTER, READING_COLUMN } from "./reading-column";
import { OBJECT_PAGE_BODY } from "./object-page";
import { CHAT_GUTTER } from "../chat/components/chat-column";

describe("reading column & gutter invariants", () => {
  it("always reserves desktop right-edge minimap clearance across every issue container tier", () => {
    expect(ISSUE_READING_GUTTER).toContain("md:[--issue-minimap-clearance:2.25rem]");
    // Base (<576px narrow desktop split), @xl (~730px split), and @4xl (wide) all enforce the right clearance floor.
    const prTokens = ISSUE_READING_GUTTER.split(" ").filter((cls) => /(^|:)pr-/.test(cls));
    expect(prTokens).toHaveLength(3);
    for (const token of prTokens) {
      expect(token).toContain("max(var(--issue-minimap-clearance,0px),");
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
