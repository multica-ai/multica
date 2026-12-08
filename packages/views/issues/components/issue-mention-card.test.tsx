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
  IssuePeekIdContext,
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
  }: {
    fallbackLabel?: string;
    children?: ReactNode;
  }) => (
    <span
      data-testid="issue-chip"
      data-current={children !== undefined ? "true" : "false"}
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
      // The peek grows out of the chip that was clicked.
      expect(peek.toggle).toHaveBeenCalledWith("issue-1", {
        origin: expect.objectContaining({ width: expect.any(Number), height: expect.any(Number) }),
      });
      expect(push).not.toHaveBeenCalled();
      expect(openInNewTab).not.toHaveBeenCalled();
    });

    it("marks the chip while its issue is the peeked one", () => {
      renderWithI18n(
        <NavigationProvider value={makeAdapter()}>
          <IssuePeekActionsContext.Provider value={makePeek()}>
            <IssuePeekIdContext.Provider value="issue-1">
              <IssueMentionCard issueId="issue-1" fallbackLabel="MUL-7" />
              <IssueMentionCard issueId="issue-2" fallbackLabel="MUL-8" />
            </IssuePeekIdContext.Provider>
          </IssuePeekActionsContext.Provider>
        </NavigationProvider>,
      );

      const [open, other] = screen.getAllByRole("link");
      expect(open).toHaveAttribute("data-peeked");
      expect(other).not.toHaveAttribute("data-peeked");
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
