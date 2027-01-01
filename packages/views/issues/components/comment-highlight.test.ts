// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  COMMENT_HIGHLIGHT_DURATION_MS,
  commentHighlightBlockClass,
  commentHighlightCardClass,
  commentHighlightClass,
  commentHighlightQuietRowClass,
  commentHighlightStandaloneClass,
} from "./comment-highlight";

describe("comment-highlight", () => {
  it("uses a crisp 1000ms hold and on-ladder 150ms/260ms opacity transitions", () => {
    expect(COMMENT_HIGHLIGHT_DURATION_MS).toBe(1000);
    for (const cls of [
      commentHighlightClass,
      commentHighlightStandaloneClass,
      commentHighlightQuietRowClass,
    ]) {
      expect(cls).toContain("data-[comment-highlighted=true]:before:duration-150");
      expect(cls).toContain("before:duration-260");
      expect(cls).not.toContain("before:duration-500");
      expect(cls).toContain("motion-reduce:before:transition-none");
    }
  });

  it("renders the card hairline border as an inset overlay inside an isolated stacking context", () => {
    expect(commentHighlightCardClass).toContain("isolate");
    expect(commentHighlightCardClass).toContain("border-0");
    expect(commentHighlightCardClass).toContain("after:rounded-[inherit]");
    expect(commentHighlightCardClass).toContain("after:border-surface-border");
    expect(commentHighlightCardClass).not.toContain("overflow-clip-margin");
  });

  it("renders a closed 1px perimeter outline flush with card sides and top/bottom dividers for thread replies", () => {
    expect(commentHighlightClass).toContain("before:inset-x-0");
    expect(commentHighlightClass).toContain("before:-top-px");
    expect(commentHighlightClass).toContain("before:-bottom-px");
    expect(commentHighlightClass).toContain("before:border");
    expect(commentHighlightClass).toContain("before:border-brand/45");
    expect(commentHighlightClass).toContain("dark:before:border-brand/55");
    expect(commentHighlightClass).not.toContain("before:w-0.5");
    expect(commentHighlightClass).not.toContain("before:rounded-t-card");
    expect(commentHighlightClass).not.toContain("before:rounded-b-card");
    expect(commentHighlightClass).toContain("motion-reduce:before:transition-none");
  });

  it("follows card corners only on top/bottom edges and aligns cleanly to dividers on interior edges", () => {
    const rootTop = commentHighlightBlockClass({ topEdge: true, bottomEdge: false });
    expect(rootTop).toContain("before:inset-x-0");
    expect(rootTop).toContain("before:top-0");
    expect(rootTop).toContain("before:rounded-t-card");
    expect(rootTop).toContain("before:-bottom-px");
    expect(rootTop).not.toContain("before:rounded-b-card");

    const rootCollapsed = commentHighlightBlockClass({ topEdge: true, bottomEdge: true });
    expect(rootCollapsed).toContain("before:top-0");
    expect(rootCollapsed).toContain("before:rounded-t-card");
    expect(rootCollapsed).toContain("before:bottom-0");
    expect(rootCollapsed).toContain("before:rounded-b-card");

    const bottomRow = commentHighlightBlockClass({ hasTopDivider: true, bottomEdge: true });
    expect(bottomRow).toContain("before:-top-px");
    expect(bottomRow).toContain("before:bottom-0");
    expect(bottomRow).toContain("before:rounded-b-card");
    expect(bottomRow).not.toContain("before:rounded-t-card");

    const rootBelowCollapseBar = commentHighlightBlockClass({ topEdge: false, bottomEdge: false });
    expect(rootBelowCollapseBar).toContain("before:top-0");
    expect(rootBelowCollapseBar).toContain("before:-bottom-px");
    expect(rootBelowCollapseBar).not.toContain("before:-top-px");
    expect(rootBelowCollapseBar).not.toContain("before:rounded-t-card");
    expect(rootBelowCollapseBar).not.toContain("before:rounded-b-card");
  });

  it("renders a full 1px perimeter outline for whole cards, standalone run cards, and quiet rows", () => {
    expect(commentHighlightStandaloneClass).toContain("before:inset-0");
    expect(commentHighlightStandaloneClass).toContain("before:rounded-[inherit]");
    expect(commentHighlightStandaloneClass).toContain("before:border");
    expect(commentHighlightStandaloneClass).toContain("before:border-brand/45");
    expect(commentHighlightStandaloneClass).toContain("dark:before:border-brand/55");
    expect(commentHighlightStandaloneClass).not.toContain("before:w-0.5");

    expect(commentHighlightQuietRowClass).toContain("isolate");
    expect(commentHighlightQuietRowClass).toContain("before:-inset-x-2");
    expect(commentHighlightQuietRowClass).toContain("before:-inset-y-1");
    expect(commentHighlightQuietRowClass).toContain("before:rounded-md");
    expect(commentHighlightQuietRowClass).toContain("before:border");
    expect(commentHighlightQuietRowClass).toContain("before:border-brand/40");
    expect(commentHighlightQuietRowClass).toContain("dark:before:border-brand/50");
    expect(commentHighlightQuietRowClass).toContain("motion-reduce:before:transition-none");
  });
});
