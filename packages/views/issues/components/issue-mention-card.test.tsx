import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { renderWithI18n } from "../../test/i18n";
import { IssueMentionCard } from "./issue-mention-card";
import { NavigationProvider } from "../../navigation";
import type { NavigationAdapter } from "../../navigation";
import {
  CurrentIssueRenderContextProvider,
  type CurrentIssueRenderContextValue,
} from "../current-issue-render-context";
import {
  IssuePeekActionsContext,
  IssuePeekAnchorContext,
  IssuePeekAnchorScope,
  IssuePeekIdContext,
  IssuePeekPreferPlainClickContext,
  type IssuePeekActions,
} from "../surface/peek-context";

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));

vi.mock("./issue-chip", () => ({
  useChipIssue: () => undefined,
  IssueChip: ({
    fallbackLabel,
    children,
    className,
    selected,
  }: {
    fallbackLabel?: string;
    children?: ReactNode;
    className?: string;
    selected?: boolean;
  }) => (
    <span
      data-testid="issue-chip"
      data-current={children !== undefined ? "true" : "false"}
      data-selected={selected ? "true" : "false"}
      className={className}
    >
      {children ?? fallbackLabel ?? "chip"}
    </span>
  ),
}));

function makeAdapter(
  overrides: Partial<NavigationAdapter> = {},
): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => p,
    ...overrides,
  };
}

function makePeek(): IssuePeekActions {
  return { open: vi.fn(), toggle: vi.fn(), close: vi.fn(), publishColumns: vi.fn() };
}

function renderCard(
  adapter: NavigationAdapter,
  context?: CurrentIssueRenderContextValue,
  issueId = "issue-1",
  peek?: IssuePeekActions,
) {
  let card = (
    <IssueMentionCard issueId={issueId} fallbackLabel="MUL-7" />
  );
  if (context) {
    card = (
      <CurrentIssueRenderContextProvider value={context}>
        {card}
      </CurrentIssueRenderContextProvider>
    );
  }
  if (peek) {
    card = (
      <IssuePeekActionsContext.Provider value={peek}>{card}</IssuePeekActionsContext.Provider>
    );
  }
  return renderWithI18n(
    <NavigationProvider value={adapter}>{card}</NavigationProvider>,
  );
}

describe("IssueMentionCard", () => {
  it("renders a real anchor with no target — a chip click navigates in place", () => {
    renderCard(makeAdapter());
    const anchor = screen.getByTestId("issue-chip").closest("a");
    expect(anchor).toHaveAttribute("href", "/acme/issues/issue-1");
    expect(anchor).not.toHaveAttribute("target");
  });

  it("plain click pushes in place", () => {
    const push = vi.fn();
    const openInNewTab = vi.fn();
    renderCard(makeAdapter({ push, openInNewTab }));

    fireEvent.click(screen.getByTestId("issue-chip"));
    expect(push).toHaveBeenCalledWith("/acme/issues/issue-1");
    expect(openInNewTab).not.toHaveBeenCalled();
  });

  it("cmd-click opens a background tab labeled with the issue identifier (desktop)", () => {
    const push = vi.fn();
    const openInNewTab = vi.fn();
    renderCard(makeAdapter({ push, openInNewTab }));

    fireEvent.click(screen.getByTestId("issue-chip"), { metaKey: true });
    expect(openInNewTab).toHaveBeenCalledWith("/acme/issues/issue-1", "MUL-7");
    expect(push).not.toHaveBeenCalled();
  });

  // The real IssueHoverCard is deliberately not mocked: the point of these two
  // is that mentions get the card for real, and that wrapping the link in a
  // trigger did not cost the link anything. Neither opens the card — the card's
  // own contents are covered in issue-hover-card.test.tsx, and hovering here
  // would only duplicate that file's query and avatar mocks.
  it("wraps the mention in a real hover-card trigger", () => {
    renderCard(makeAdapter());

    const trigger = screen
      .getByTestId("issue-chip")
      .closest('[data-trigger="hover-card"]');
    expect(trigger).toBeInTheDocument();
    // A span, not the trigger's default anchor: the link is inside it, and
    // nested anchors would break both the DOM and the assertions above.
    expect(trigger?.tagName).toBe("SPAN");
  });

  it("keeps the chip a navigable link inside the trigger", () => {
    const push = vi.fn();
    renderCard(makeAdapter({ push }));

    const anchor = screen.getByTestId("issue-chip").closest("a");
    expect(anchor).toHaveAttribute("href", "/acme/issues/issue-1");
    expect(
      anchor?.closest('[data-trigger="hover-card"]'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("issue-chip"));
    expect(push).toHaveBeenCalledWith("/acme/issues/issue-1");
  });

  it("cmd-click without an adapter (web) is left to the browser's native background-tab handling", () => {
    const push = vi.fn();
    renderCard(makeAdapter({ push }));

    const defaultNotPrevented = fireEvent.click(
      screen.getByTestId("issue-chip"),
      { metaKey: true },
    );
    expect(defaultNotPrevented).toBe(true);
    expect(push).not.toHaveBeenCalled();
  });

  it("uses current-issue content when the resolved target matches the current issue id", () => {
    renderCard(makeAdapter(), { id: "issue-1", identifier: "MUL-7" });

    expect(screen.getByTestId("issue-chip")).toHaveAttribute("data-current", "true");
    expect(screen.getByTestId("issue-chip")).toHaveTextContent("This issue · MUL-7");
  });

  it("does not infer current-issue context from the visible fallback label", () => {
    renderCard(makeAdapter(), { id: "issue-2", identifier: "MUL-7" });

    expect(screen.getByTestId("issue-chip")).toHaveAttribute("data-current", "false");
  });

  describe("inside a peek host", () => {
    it("shift-click opens the mentioned issue in the side peek instead of navigating", () => {
      const push = vi.fn();
      const openInNewTab = vi.fn();
      const peek = makePeek();
      renderCard(makeAdapter({ push, openInNewTab }), undefined, "issue-1", peek);

      const defaultNotPrevented = fireEvent.click(screen.getByTestId("issue-chip"), {
        shiftKey: true,
      });
      expect(defaultNotPrevented).toBe(false);
      // The peek grows out of the chip that was clicked and anchors only that chip.
      expect(peek.toggle).toHaveBeenCalledWith("issue-1", {
        origin: expect.objectContaining({ width: expect.any(Number), height: expect.any(Number) }),
        anchorId: expect.any(String),
      });
      expect(push).not.toHaveBeenCalled();
      expect(openInNewTab).not.toHaveBeenCalled();
    });

    it("highlights only the single anchored mention with neutral styling, never sibling mentions or non-anchored peeks", () => {
      const { rerender } = renderWithI18n(
        <NavigationProvider value={makeAdapter()}>
          <IssuePeekActionsContext.Provider value={makePeek()}>
            <IssuePeekIdContext.Provider value="issue-1">
              <IssuePeekAnchorContext.Provider value={null}>
                <IssuePeekAnchorScope scope="msg-1">
                  <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="10" />
                </IssuePeekAnchorScope>
                <IssuePeekAnchorScope scope="msg-2">
                  <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="10" />
                </IssuePeekAnchorScope>
              </IssuePeekAnchorContext.Provider>
            </IssuePeekIdContext.Provider>
          </IssuePeekActionsContext.Provider>
        </NavigationProvider>,
      );

      // Opened from a non-mention trigger (e.g. right-pane issue list): zero mentions highlight.
      let [first, second] = screen.getAllByRole("link");
      expect(first).not.toHaveAttribute("data-peeked");
      expect(second).not.toHaveAttribute("data-peeked");

      // Anchored to the second mention: ONLY the second highlights, with neutral restrained styling.
      rerender(
        <NavigationProvider value={makeAdapter()}>
          <IssuePeekActionsContext.Provider value={makePeek()}>
            <IssuePeekIdContext.Provider value="issue-1">
              <IssuePeekAnchorContext.Provider value="msg-2:10">
                <IssuePeekAnchorScope scope="msg-1">
                  <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="10" />
                </IssuePeekAnchorScope>
                <IssuePeekAnchorScope scope="msg-2">
                  <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="10" />
                </IssuePeekAnchorScope>
              </IssuePeekAnchorContext.Provider>
            </IssuePeekIdContext.Provider>
          </IssuePeekActionsContext.Provider>
        </NavigationProvider>,
      );

      [first, second] = screen.getAllByRole("link");
      const [firstChip, secondChip] = screen.getAllByTestId("issue-chip");
      expect(first).not.toHaveAttribute("data-peeked");
      expect(firstChip).toHaveAttribute("data-selected", "false");
      expect(second).toHaveAttribute("data-peeked");
      expect(secondChip).toHaveAttribute("data-selected", "true");
      expect(secondChip).toHaveClass("border-foreground/35", "bg-surface-selected");
      expect(secondChip!.className).not.toContain("ring-");
      expect(secondChip!.className).not.toContain("brand");
    });

    it("never highlights a self-referencing mention, keeps plain click from stealing chat anchor, and preserves unanchored Shift+Click toggle", () => {
      const peek = makePeek();
      renderWithI18n(
        <NavigationProvider value={makeAdapter()}>
          <CurrentIssueRenderContextProvider value={{ id: "issue-1", identifier: "MUL-7" }}>
            <IssuePeekActionsContext.Provider value={peek}>
              <IssuePeekIdContext.Provider value="issue-1">
                <IssuePeekAnchorContext.Provider value="msg-1:0">
                  <IssuePeekPreferPlainClickContext.Provider value={true}>
                    <IssuePeekAnchorScope scope="msg-1">
                      <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="0" />
                    </IssuePeekAnchorScope>
                  </IssuePeekPreferPlainClickContext.Provider>
                </IssuePeekAnchorContext.Provider>
              </IssuePeekIdContext.Provider>
            </IssuePeekActionsContext.Provider>
          </CurrentIssueRenderContextProvider>
        </NavigationProvider>,
      );

      const link = screen.getByRole("link");
      const chip = screen.getByTestId("issue-chip");
      expect(link).not.toHaveAttribute("data-peeked");
      expect(chip).toHaveAttribute("data-selected", "false");

      // Plain clicking a self-reference inside split-pane detail does not clobber the active chat anchor.
      fireEvent.click(chip);
      expect(peek.open).not.toHaveBeenCalled();
      expect(peek.toggle).not.toHaveBeenCalled();

      // Shift+Clicking a self-reference toggles the side peek without anchoring any mention highlight.
      const defaultNotPrevented = fireEvent.click(chip, { shiftKey: true });
      expect(defaultNotPrevented).toBe(false);
      expect(peek.toggle).toHaveBeenCalledTimes(1);
      expect(peek.toggle).toHaveBeenCalledWith("issue-1", {
        origin: expect.objectContaining({ width: expect.any(Number), height: expect.any(Number) }),
      });
      const toggleOptions = vi.mocked(peek.toggle).mock.calls[0]?.[1];
      expect(toggleOptions).not.toHaveProperty("anchorId");
      expect(link).not.toHaveAttribute("data-peeked");
    });

    it("passes distinct stable anchorIds across same-issue mentions in preferPlainClick mode", () => {
      const peek = makePeek();
      renderWithI18n(
        <NavigationProvider value={makeAdapter()}>
          <IssuePeekActionsContext.Provider value={peek}>
            <IssuePeekPreferPlainClickContext.Provider value={true}>
              <IssuePeekAnchorScope scope="task:1">
                <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="5" />
                <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" anchorKey="42" />
              </IssuePeekAnchorScope>
            </IssuePeekPreferPlainClickContext.Provider>
          </IssuePeekActionsContext.Provider>
        </NavigationProvider>,
      );

      const [firstChip, secondChip] = screen.getAllByTestId("issue-chip");
      fireEvent.click(firstChip!);
      fireEvent.click(secondChip!);
      expect(peek.open).toHaveBeenNthCalledWith(
        1,
        "issue-1",
        expect.objectContaining({ anchorId: "task:1:5" }),
      );
      expect(peek.open).toHaveBeenNthCalledWith(
        2,
        "issue-1",
        expect.objectContaining({ anchorId: "task:1:42" }),
      );
    });

    it("keeps shift-mousedown from extending the text selection", () => {
      renderCard(makeAdapter(), undefined, "issue-1", makePeek());

      expect(
        fireEvent.mouseDown(screen.getByTestId("issue-chip"), { shiftKey: true }),
      ).toBe(false);
      expect(fireEvent.mouseDown(screen.getByTestId("issue-chip"))).toBe(true);
    });

    it("plain click still navigates to the issue page", () => {
      const push = vi.fn();
      const peek = makePeek();
      renderCard(makeAdapter({ push }), undefined, "issue-1", peek);

      fireEvent.click(screen.getByTestId("issue-chip"));
      expect(push).toHaveBeenCalledWith("/acme/issues/issue-1");
      expect(peek.toggle).not.toHaveBeenCalled();
    });

    it("cmd+shift-click still opens a tab, not the peek", () => {
      const openInNewTab = vi.fn();
      const peek = makePeek();
      renderCard(makeAdapter({ openInNewTab }), undefined, "issue-1", peek);

      fireEvent.click(screen.getByTestId("issue-chip"), { shiftKey: true, metaKey: true });
      expect(openInNewTab).toHaveBeenCalled();
      expect(peek.toggle).not.toHaveBeenCalled();
    });
  });

  it("shift-click outside a peek host keeps the browser's own handling (web)", () => {
    const push = vi.fn();
    renderCard(makeAdapter({ push }));

    const defaultNotPrevented = fireEvent.click(screen.getByTestId("issue-chip"), {
      shiftKey: true,
    });
    expect(defaultNotPrevented).toBe(true);
    expect(push).not.toHaveBeenCalled();
  });
});
