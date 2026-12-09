import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { CollapsibleCommentBody } from "./collapsible-comment-body";
import { useCommentBodyFoldStore, useCommentComposerStore } from "@multica/core/issues/stores";

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => false,
}));

const LONG_CJK_CONTENT = "## 结论\n\n" + "这是一段用于测试长评论自动折叠的中文报告正文。".repeat(140);
const SHORT_CONTENT = "Short reply with no fold.";

function mockScrollHeight(height: number) {
  return vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(height);
}

beforeEach(() => {
  useCommentComposerStore.setState({ autoFoldLongComments: false });
});

afterEach(() => {
  vi.restoreAllMocks();
  useCommentBodyFoldStore.getState().reset();
  useCommentComposerStore.setState({ autoFoldLongComments: false });
});

describe("CollapsibleCommentBody", () => {
  it("stays expanded by default when auto-fold preference is off, while keeping reading mode eligible", () => {
    mockScrollHeight(1600);
    const onOverflowChange = vi.fn();
    const onReaderEligibleChange = vi.fn();

    const { container } = renderWithI18n(
      <CollapsibleCommentBody
        commentId="c-pref-off"
        content={LONG_CJK_CONTENT}
        onOpenReader={vi.fn()}
        onOverflowChange={onOverflowChange}
        onReaderEligibleChange={onReaderEligibleChange}
      >
        <div>Long content</div>
      </CollapsibleCommentBody>,
    );

    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();
    expect(screen.queryByRole("button", { name: /Show all/i })).toBeNull();
    expect(onOverflowChange).toHaveBeenLastCalledWith(true);
    expect(onReaderEligibleChange).toHaveBeenLastCalledWith(true);
  });

  it("does not collapse comments at or below the 1200px trigger even when auto-fold is enabled", () => {
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    mockScrollHeight(960);
    const onOverflowChange = vi.fn();
    const onReaderEligibleChange = vi.fn();

    const { container } = renderWithI18n(
      <CollapsibleCommentBody
        commentId="c-medium"
        content={SHORT_CONTENT}
        onOpenReader={vi.fn()}
        onOverflowChange={onOverflowChange}
        onReaderEligibleChange={onReaderEligibleChange}
      >
        <div>Medium content</div>
      </CollapsibleCommentBody>,
    );

    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();
    expect(screen.queryByRole("button", { name: /Show all/i })).toBeNull();
    expect(onOverflowChange).toHaveBeenLastCalledWith(false);
    // Still tall enough (> 640px) to offer Reading mode in the header
    expect(onReaderEligibleChange).toHaveBeenLastCalledWith(true);
  });

  it("folds comments taller than 1200px down to 600px when enabled, expands on click, and collapses back", () => {
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    mockScrollHeight(1600);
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
    const clamped = container.querySelector<HTMLElement>('[data-comment-body-collapsed="c-long"]');
    expect(clamped).not.toBeNull();
    expect(clamped?.style.maxHeight).toBe("600px");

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

  it("exempts focus comments (latest, deep-link, pinned) unless manually collapsed", () => {
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    mockScrollHeight(1800);

    const { container, rerender } = renderWithI18n(
      <CollapsibleCommentBody
        commentId="c-latest"
        content={LONG_CJK_CONTENT}
        exemptFromAutoFold
      >
        <div>Latest long comment</div>
      </CollapsibleCommentBody>,
    );

    expect(container.querySelector("[data-comment-body-collapsed]")).toBeNull();

    // User can still manually fold it back via sticky header
    useCommentBodyFoldStore.getState().collapse("c-latest");
    rerender(
      <CollapsibleCommentBody
        commentId="c-latest"
        content={LONG_CJK_CONTENT}
        exemptFromAutoFold
      >
        <div>Latest long comment</div>
      </CollapsibleCommentBody>,
    );
    expect(container.querySelector('[data-comment-body-collapsed="c-latest"]')).not.toBeNull();
  });

  it("exempts comments with active draft annotations unless manually collapsed, and honors store expand()", () => {
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    mockScrollHeight(1600);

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
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    mockScrollHeight(1800);

    const { container, rerender } = renderWithI18n(
      <CollapsibleCommentBody commentId="c-instant" content={LONG_CJK_CONTENT}>
        <div>Long content</div>
      </CollapsibleCommentBody>,
    );

    const clamped = container.querySelector<HTMLElement>('[data-comment-body-collapsed="c-instant"]');
    expect(clamped?.style.maxHeight).toBe("600px");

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

  it("animates maxHeight down from scrollHeight to clampPx when collapsing back", () => {
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    mockScrollHeight(1600);
    const rafQueue: FrameRequestCallback[] = [];
    vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => {
      rafQueue.push(cb);
      return rafQueue.length;
    });

    const { container } = renderWithI18n(
      <CollapsibleCommentBody commentId="c-collapse-anim" content={LONG_CJK_CONTENT}>
        <div>Long content</div>
      </CollapsibleCommentBody>,
    );

    // Expand first and finish transition
    fireEvent.click(screen.getByRole("button", { name: /Show all/i }));
    const wrapper = container.querySelector<HTMLElement>(".transition-\\[max-height\\]")!;
    expect(wrapper.style.maxHeight).toBe("1600px");
    fireEvent.transitionEnd(wrapper, { propertyName: "max-height" });
    expect(wrapper.style.maxHeight).toBe("");

    // Trigger collapse: starts at measured scrollHeight with transition disabled
    act(() => {
      useCommentBodyFoldStore.getState().collapse("c-collapse-anim");
    });
    expect(wrapper.style.maxHeight).toBe("1600px");
    expect(wrapper.style.transition).toBe("none");

    // Next frame eases down to clampPx (600px)
    act(() => {
      rafQueue.splice(0).forEach((cb) => cb(16));
    });
    expect(wrapper.style.maxHeight).toBe("600px");
    expect(wrapper.style.transition).toBe("");
  });
});
