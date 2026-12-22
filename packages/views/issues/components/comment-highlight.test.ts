// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  commentHighlightBlockClass,
  commentHighlightCardClass,
  commentHighlightClass,
  commentHighlightQuietRowClass,
  commentHighlightStandaloneClass,
} from "./comment-highlight";

describe("comment-highlight", () => {
  it("renders the card hairline border as an inset overlay inside an isolated stacking context", () => {
    expect(commentHighlightCardClass).toContain("isolate");
    expect(commentHighlightCardClass).toContain("border-0");
    expect(commentHighlightCardClass).toContain("after:rounded-[inherit]");
    expect(commentHighlightCardClass).toContain("after:border-surface-border");
    expect(commentHighlightCardClass).not.toContain("overflow-clip-margin");
  });

  it("renders a flush straight 2px left border aligned to the top divider for standard thread replies", () => {
    expect(commentHighlightClass).toContain("before:left-0");
    expect(commentHighlightClass).toContain("before:w-0.5");
    expect(commentHighlightClass).toContain("before:-top-px");
    expect(commentHighlightClass).toContain("before:bottom-0");
    expect(commentHighlightClass).not.toContain("before:rounded-tl-card");
    expect(commentHighlightClass).not.toContain("before:rounded-bl-card");
    expect(commentHighlightClass).toContain("motion-reduce:before:transition-none");
  });

  it("keeps first and last card-edge highlights straight by stopping cleanly at the corner radius", () => {
    const rootTop = commentHighlightBlockClass({ topEdge: true, bottomEdge: false });
    expect(rootTop).toContain("before:top-[var(--radius-card)]");
    expect(rootTop).toContain("before:bottom-0");
    expect(rootTop).not.toContain("before:rounded-tl-card");
    expect(rootTop).not.toContain("before:rounded-bl-card");

    const rootCollapsed = commentHighlightBlockClass({ topEdge: true, bottomEdge: true });
    expect(rootCollapsed).toContain("before:top-[var(--radius-card)]");
    expect(rootCollapsed).toContain("before:bottom-[var(--radius-card)]");
    expect(rootCollapsed).not.toContain("before:rounded-tl-card");
    expect(rootCollapsed).not.toContain("before:rounded-bl-card");

    const bottomRow = commentHighlightBlockClass({ hasTopDivider: true, bottomEdge: true });
    expect(bottomRow).toContain("before:-top-px");
    expect(bottomRow).toContain("before:bottom-[var(--radius-card)]");
    expect(bottomRow).not.toContain("before:rounded-bl-card");

    const rootBelowCollapseBar = commentHighlightBlockClass({ topEdge: false, bottomEdge: false });
    expect(rootBelowCollapseBar).toContain("before:top-0");
    expect(rootBelowCollapseBar).not.toContain("before:-top-px");
    expect(rootBelowCollapseBar).not.toContain("before:top-[var(--radius-card)]");
  });

  it("keeps standalone run cards straight between corners and slims quiet rows to 2px", () => {
    expect(commentHighlightStandaloneClass).toContain("before:left-0");
    expect(commentHighlightStandaloneClass).toContain("before:w-0.5");
    expect(commentHighlightStandaloneClass).toContain("before:inset-y-[var(--radius-xl)]");
    expect(commentHighlightStandaloneClass).not.toContain("before:rounded-l-xl");

    expect(commentHighlightQuietRowClass).toContain("isolate");
    expect(commentHighlightQuietRowClass).toContain("before:w-0.5");
    expect(commentHighlightQuietRowClass).toContain("before:rounded-full");
    expect(commentHighlightQuietRowClass).toContain("motion-reduce:before:transition-none");
  });
});
