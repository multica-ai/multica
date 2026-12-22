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
  it("renders the card hairline border as an inset overlay so sticky headers never break corner arcs", () => {
    expect(commentHighlightCardClass).toContain("border-0");
    expect(commentHighlightCardClass).toContain("after:rounded-[inherit]");
    expect(commentHighlightCardClass).toContain("after:border-surface-border");
    expect(commentHighlightCardClass).not.toContain("overflow-clip-margin");
  });

  it("renders a flush 2px left border aligned to the top divider for standard thread replies", () => {
    expect(commentHighlightClass).toContain("before:left-0");
    expect(commentHighlightClass).toContain("before:border-l-2");
    expect(commentHighlightClass).toContain("before:-top-px");
    expect(commentHighlightClass).toContain("before:bottom-0");
    expect(commentHighlightClass).not.toContain("before:rounded-tl-card");
    expect(commentHighlightClass).not.toContain("before:rounded-bl-card");
    expect(commentHighlightClass).toContain("motion-reduce:before:transition-none");
  });

  it("follows top-left and bottom-left card corners when a root block sits on the card edges", () => {
    const rootTop = commentHighlightBlockClass({ topEdge: true, bottomEdge: false });
    expect(rootTop).toContain("before:top-0 before:rounded-tl-card");
    expect(rootTop).toContain("before:bottom-0");
    expect(rootTop).not.toContain("before:rounded-bl-card");

    const rootCollapsed = commentHighlightBlockClass({ topEdge: true, bottomEdge: true });
    expect(rootCollapsed).toContain("before:top-0 before:rounded-tl-card");
    expect(rootCollapsed).toContain("before:bottom-0 before:rounded-bl-card");

    const rootBelowCollapseBar = commentHighlightBlockClass({ topEdge: false, bottomEdge: false });
    expect(rootBelowCollapseBar).toContain("before:top-0");
    expect(rootBelowCollapseBar).not.toContain("before:-top-px");
    expect(rootBelowCollapseBar).not.toContain("before:rounded-tl-card");
  });

  it("covers both left corners on standalone run cards and slims quiet rows to 2px", () => {
    expect(commentHighlightStandaloneClass).toContain("before:left-0");
    expect(commentHighlightStandaloneClass).toContain("before:inset-y-0");
    expect(commentHighlightStandaloneClass).toContain("before:rounded-l-xl");
    expect(commentHighlightStandaloneClass).toContain("before:border-l-2");

    expect(commentHighlightQuietRowClass).toContain("before:w-0.5");
    expect(commentHighlightQuietRowClass).toContain("before:rounded-full");
    expect(commentHighlightQuietRowClass).toContain("motion-reduce:before:transition-none");
  });
});
