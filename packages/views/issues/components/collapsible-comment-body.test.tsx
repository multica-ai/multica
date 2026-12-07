import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { CollapsibleCommentBody } from "./collapsible-comment-body";
import { useCommentBodyFoldStore } from "@multica/core/issues/stores";

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => false,
}));

const LONG_CJK_CONTENT = "## 结论\n\n" + "这是一段用于测试长评论自动折叠的中文报告正文。".repeat(80);
const SHORT_CONTENT = "Short reply with no fold.";

function mockScrollHeight(height: number) {
  return vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(height);
}

afterEach(() => {
  vi.restoreAllMocks();
  useCommentBodyFoldStore.getState().reset();
});

describe("CollapsibleCommentBody", () => {
  it("does not collapse comments at or below the 640px trigger", () => {
    mockScrollHeight(520);
    const onOverflowChange = vi.fn();
    const { container } = renderWithI18n(
      <CollapsibleCommentBody
        commentId="c-short"
        content={SHORT_CONTENT}
        onOpenReader={vi.fn()}
        onOverflowChange={onOverflowChange}
      >
        <div>{SHORT_CONTENT}</div>
      </CollapsibleCommentBody>,
    );

    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();
    expect(screen.queryByRole("button", { name: /Show all/i })).toBeNull();
    expect(onOverflowChange).toHaveBeenLastCalledWith(false);
  });

  it("folds comments taller than 640px, expands on click, and collapses back", () => {
    mockScrollHeight(1200);
    const onOpenReader = vi.fn();
    const onOverflowChange = vi.fn();

    const { container } = renderWithI18n(
      <CollapsibleCommentBody
        commentId="c-long"
        content={LONG_CJK_CONTENT}
        onOpenReader={onOpenReader}
        onOverflowChange={onOverflowChange}
      >
        <div>Long content</div>
      </CollapsibleCommentBody>,
    );

    expect(onOverflowChange).toHaveBeenLastCalledWith(true);
    expect(container.querySelector('[data-comment-body-collapsed="c-long"]')).not.toBeNull();

    // Reading mode button in fold pill works directly
    fireEvent.click(screen.getByRole("button", { name: "Reading mode" }));
    expect(onOpenReader).toHaveBeenCalledTimes(1);

    // Expanding clears data-comment-body-collapsed cleanly without adding an extra bottom bar
    fireEvent.click(screen.getByRole("button", { name: /Show all/i }));
    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();
    expect(screen.queryByRole("button", { name: "Collapse" })).toBeNull();

    // Collapsing back via store (driven by the sticky header button) re-folds the body
    useCommentBodyFoldStore.getState().collapse("c-long");
    expect(useCommentBodyFoldStore.getState().manuallyCollapsedIds.has("c-long")).toBe(true);
  });

  it("exempts comments with active draft annotations unless manually collapsed, and honors store expand()", () => {
    mockScrollHeight(1200);

    const { container, rerender } = renderWithI18n(
      <CollapsibleCommentBody
        commentId="c-ann"
        content={LONG_CJK_CONTENT}
        hasDraftAnnotations
      >
        <div>Annotated long content</div>
      </CollapsibleCommentBody>,
    );

    // Exempt while draft annotations exist
    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();

    // User manually collapses it (via sticky header)
    useCommentBodyFoldStore.getState().collapse("c-ann");
    rerender(
      <CollapsibleCommentBody
        commentId="c-ann"
        content={LONG_CJK_CONTENT}
        hasDraftAnnotations
      >
        <div>Annotated long content</div>
      </CollapsibleCommentBody>,
    );
    expect(container.querySelector('[data-comment-body-collapsed="c-ann"]')).not.toBeNull();

    // Programmatic expand (e.g. Cmd+F hit or annotation jump) overrides manual collapse
    useCommentBodyFoldStore.getState().expand("c-ann", { instant: true });
    expect(useCommentBodyFoldStore.getState().expandedIds.has("c-ann")).toBe(true);
    expect(useCommentBodyFoldStore.getState().instantExpandedIds.has("c-ann")).toBe(true);
    expect(useCommentBodyFoldStore.getState().manuallyCollapsedIds.has("c-ann")).toBe(false);
  });

  it("clears maxHeight immediately when expanded with { instant: true } so scroll targets are never clipped", () => {
    mockScrollHeight(1400);

    const { container, rerender } = renderWithI18n(
      <CollapsibleCommentBody commentId="c-instant" content={LONG_CJK_CONTENT}>
        <div>Long content</div>
      </CollapsibleCommentBody>,
    );

    const clamped = container.querySelector<HTMLElement>('[data-comment-body-collapsed="c-instant"]');
    expect(clamped?.style.maxHeight).toBe("440px");

    useCommentBodyFoldStore.getState().expand("c-instant", { instant: true });
    rerender(
      <CollapsibleCommentBody commentId="c-instant" content={LONG_CJK_CONTENT}>
        <div>Long content</div>
      </CollapsibleCommentBody>,
    );

    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();
    expect(clamped?.style.maxHeight).toBe("");
    expect(clamped?.className).not.toContain("overflow-hidden");
  });
});
