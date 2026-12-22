import { describe, expect, it } from "vitest";
import {
  commentHighlightBlockClass,
  commentHighlightCardClass,
  commentHighlightClass,
  commentHighlightQuietRowClass,
  commentHighlightStandaloneClass,
} from "./comment-highlight";

describe("comment-highlight", () => {
  it("expands bordered card clip region by 1px so child left borders cover the card edge", () => {
    expect(commentHighlightCardClass).toBe("[overflow-clip-margin:1px]");
  });

  it("renders a flush 2px left border aligned to the top divider for standard thread replies", () => {
    expect(commentHighlightClass).toContain("before:-left-px");
    expect(commentHighlightClass).toContain("before:border-l-2");
    expect(commentHighlightClass).toContain("before:-top-px");
    expect(commentHighlightClass).toContain("before:bottom-0");
    expect(commentHighlightClass).not.toContain("before:rounded-tl-card");
    expect(commentHighlightClass).not.toContain("before:rounded-bl-card");
    expect(commentHighlightClass).toContain("motion-reduce:before:transition-none");
  });

  it("follows top-left and bottom-left card corners when a root block sits on the card edges", () => {
    const rootTop = commentHighlightBlockClass({ topEdge: true, bottomEdge: false });
    expect(rootTop).toContain("before:-top-px before:rounded-tl-card");
    expect(rootTop).toContain("before:bottom-0");
    expect(rootTop).not.toContain("before:rounded-bl-card");

    const rootCollapsed = commentHighlightBlockClass({ topEdge: true, bottomEdge: true });
    expect(rootCollapsed).toContain("before:-top-px before:rounded-tl-card");
    expect(rootCollapsed).toContain("before:-bottom-px before:rounded-bl-card");

    const rootBelowCollapseBar = commentHighlightBlockClass({ topEdge: false, bottomEdge: false });
    expect(rootBelowCollapseBar).toContain("before:top-0");
    expect(rootBelowCollapseBar).not.toContain("before:-top-px");
    expect(rootBelowCollapseBar).not.toContain("before:rounded-tl-card");
  });

  it("covers both left corners on standalone run cards and slims quiet rows to 2px", () => {
    expect(commentHighlightStandaloneClass).toContain("before:-left-px");
    expect(commentHighlightStandaloneClass).toContain("before:-inset-y-px");
    expect(commentHighlightStandaloneClass).toContain("before:rounded-l-xl");
    expect(commentHighlightStandaloneClass).toContain("before:border-l-2");

    expect(commentHighlightQuietRowClass).toContain("before:w-0.5");
    expect(commentHighlightQuietRowClass).toContain("before:rounded-full");
    expect(commentHighlightQuietRowClass).toContain("motion-reduce:before:transition-none");
  });
});
