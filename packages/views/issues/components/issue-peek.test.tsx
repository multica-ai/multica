import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { use, useEffect, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { issueKeys } from "@multica/core/issues/queries";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { useModalStore } from "@multica/core/modals";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { AppLink, NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  IssuePeekAnchorScope,
  useIsIssuePeekAnchor,
  useIsIssuePeeked,
  useIssuePeekActions,
  useIssuePeekAnchorId,
  useIssuePeekLinkProps,
  type IssuePeekColumns,
} from "../surface/peek-context";
import { ChatPreviewDockContext } from "../../editor/preview-dock";
import {
  DOCKED_PEEK_WIDTH,
  useIssueOpeningStore,
} from "@multica/core/issues/stores/issue-opening-store";
import { CurrentIssueRenderContextProvider } from "../current-issue-render-context";
import { IssueMentionCard } from "./issue-mention-card";
import { IssuePeekHost } from "./issue-peek";
import { IssueDetailRoute } from "./issue-detail-route";

const viewer = vi.hoisted(() => ({ guest: false }));

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => viewer.guest }));

vi.mock("@multica/core/api", () => ({
  api: {
    getIssue: vi.fn(async (id: string) => ({ id, identifier: `MUL-${id}` })),
    listTimeline: vi.fn(async () => []),
    listTasksByIssue: vi.fn(async () => []),
    listChildIssues: vi.fn(async () => ({ issues: [] })),
  },
  ApiError: class extends Error {},
}));

const detailMounts = vi.fn();

// The panel's job is hosting; IssueDetail itself is covered by its own suite.
vi.mock("./issue-detail", () => ({
  IssueDetail: ({
    issueId,
    variant,
    leadingAction,
    trailingActions,
    onDelete,
  }: {
    issueId: string;
    variant: string;
    leadingAction: ReactNode;
    trailingActions: ReactNode;
    onDelete: () => void;
  }) => {
    useEffect(() => {
      detailMounts(issueId);
    }, [issueId]);
    const selfAnchorActive = useIsIssuePeekAnchor("msg-2:10");
    if (variant !== "peek") return <FakeCard id="i-4" />;
    if (issueId === "boom") throw new Error("Could not render this issue");
    return (
    <div data-testid="detail" data-variant={variant} data-self-anchor-active={String(selfAnchorActive)}>
      {issueId}
      {leadingAction}
      {trailingActions}
      <button type="button" onClick={onDelete}>
        delete
      </button>
    </div>
    );
  },
}));

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://app.example${path}`,
};

const COLUMNS: IssuePeekColumns = [["i-1", "i-2", "i-3"], ["i-4"]];

/** Stands in for the board: publishes columns and renders peekable cards. */
function FakeBoard({ columns = COLUMNS }: { columns?: IssuePeekColumns }) {
  const peek = useIssuePeekActions();
  useEffect(() => {
    peek?.publishColumns(columns);
  }, [peek, columns]);
  // One container per column, like the board: moving a card between columns
  // remounts its element.
  return (
    <>
      {columns.map((column, c) => (
        <div key={c}>
          {column.map((id) => (
            <FakeCard key={id} id={id} />
          ))}
        </div>
      ))}
    </>
  );
}

function FakeCard({ id }: { id: string }) {
  const peek = useIssuePeekActions();
  const peeked = useIsIssuePeeked(id);
  return (
    <button
      type="button"
      data-peek-target={id}
      data-peeked={peeked ? "" : undefined}
      onClick={() => peek?.toggle(id)}
    >
      {`card ${id}`}
    </button>
  );
}

let qc: QueryClient;

function renderHost(columns: IssuePeekColumns = COLUMNS) {
  const ui = (cols: IssuePeekColumns) => (
    <QueryClientProvider client={qc}>
      <NavigationProvider value={navigation}>
        <IssuePeekHost>
          <FakeBoard columns={cols} />
        </IssuePeekHost>
      </NavigationProvider>
    </QueryClientProvider>
  );
  const result = renderWithI18n(ui(columns));
  return { ...result, setColumns: (cols: IssuePeekColumns) => result.rerender(ui(cols)) };
}

const panel = () => screen.queryByRole("complementary", { name: "Issue preview" });
// Closing plays a short exit animation before the panel unmounts.
const waitForClosed = () => waitFor(() => expect(panel()).toBeNull());
const openCard = (id: string) => fireEvent.click(screen.getByText(`card ${id}`));

describe("full-page issue navigation", () => {
  const issues = [1, 2, 3, 4].map((n) => ({ id: `i-${n}`, identifier: `MUL-${n}` }) as Issue);
  const visible = [["i-3", "i-1"], ["i-4"]];
  const path = (n: number) => `/acme/issues/MUL-${n}`;
  const press = (key: string, init: KeyboardEventInit = {}, target: Element = document.body) =>
    fireEvent.keyDown(target, { key, ...init });

  function Link() {
    const props = useIssuePeekLinkProps(issues[2]!);
    return <AppLink href={path(3)} {...props}>Open page</AppLink>;
  }

  function setup(initial?: number) {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
    for (const issue of issues) {
      client.setQueryData(issueKeys.detail("ws-1", issue.id), issue);
      client.setQueryData(issueKeys.detail("ws-1", issue.identifier), issue);
    }
    const ui = (n?: number) => (
      <QueryClientProvider client={client}>
        <NavigationProvider value={{ ...navigation, pathname: n ? path(n) : "/acme/issues" }}>
          {n ? <IssueDetailRoute routeId={`MUL-${n}`} /> : (
            <IssuePeekHost pageIssues={issues}>
              <FakeBoard columns={visible} />
              <Link />
            </IssuePeekHost>
          )}
        </NavigationProvider>
      </QueryClientProvider>
    );
    const { rerender } = renderWithI18n(ui(initial));
    if (!initial) {
      fireEvent.click(screen.getByText("Open page"));
      expect(navigation.push).toHaveBeenCalledWith(path(3));
      rerender(ui(3));
    }
    return (n?: number) => rerender(ui(n));
  }

  afterEach(() => {
    vi.clearAllMocks();
    useActiveIssueViewStore.setState({ pageOrder: null });
    useModalStore.getState().close();
  });

  it("steps in displayed order, skipping filtered rows and stopping at both column ends", () => {
    const visit = setup();
    expect(press("k")).toBe(true);
    expect(press("j")).toBe(false);
    expect(navigation.replace).toHaveBeenCalledWith(path(1));
    visit(1);
    expect(press("j")).toBe(true);
    expect(press("k")).toBe(false);
    expect(navigation.replace).toHaveBeenLastCalledWith(path(3));
    expect(navigation.replace).toHaveBeenCalledTimes(2);
    expect(navigation.push).toHaveBeenCalledTimes(1);
  });

  it("does not inherit an order on a direct visit or after unrelated navigation", () => {
    const visit = setup(3);
    expect(press("j")).toBe(true);
    visit();
    fireEvent.click(screen.getByText("Open page"));
    visit(3);
    visit(1);
    visit(3);
    expect(press("j")).toBe(true);
    expect(navigation.replace).not.toHaveBeenCalled();
  });

  it("yields to a preview over the page even when the preview has no next issue", () => {
    setup();
    openCard("i-4");
    expect(panel()).not.toBeNull();
    press("j");
    expect(navigation.replace).not.toHaveBeenCalled();
    press("Escape");
    press("j");
    expect(navigation.replace).toHaveBeenCalledWith(path(1));
  });

  it("leaves editing, composition, modifiers, repeats, menus and dialogs alone", () => {
    setup();
    for (const flag of ["ctrlKey", "metaKey", "altKey", "shiftKey", "repeat", "isComposing"]) {
      expect(press("j", { [flag]: true })).toBe(true);
    }
    expect(press("j", { keyCode: 229 })).toBe(true);
    expect(press("ArrowDown")).toBe(true);
    const controls = document.createElement("div");
    controls.innerHTML = `
      <input><textarea></textarea><div contenteditable="true"><b></b></div>
      <div role="menu"></div><div role="dialog"></div>
    `;
    document.body.appendChild(controls);
    for (const target of controls.querySelectorAll("input, textarea, b, [role]")) {
      expect(press("j", {}, target)).toBe(true);
    }
    controls.setAttribute("data-preview-fullscreen", "");
    expect(press("j")).toBe(true);
    controls.remove();
    useModalStore.getState().open("create-issue");
    expect(press("j")).toBe(true);
    expect(navigation.replace).not.toHaveBeenCalled();
  });
});

describe("IssuePeekHost", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    viewer.guest = false;
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
  });

  it("opens the peeked issue as a peek-variant detail and marks its card", () => {
    renderHost();
    expect(panel()).toBeNull();

    openCard("i-2");

    expect(panel()).not.toBeNull();
    expect(screen.getByTestId("detail")).toHaveAttribute("data-variant", "peek");
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    expect(screen.getByText("card i-2")).toHaveAttribute("data-peeked");
    expect(screen.getByText("card i-1")).not.toHaveAttribute("data-peeked");
  });

  it("switches to another card, and closes when the peeked card is toggled again", async () => {
    renderHost();
    openCard("i-1");
    openCard("i-4");
    expect(screen.getByTestId("detail")).toHaveTextContent("i-4");

    openCard("i-4");
    await waitForClosed();
  });

  it("shows the position in the column and steps with J / K", () => {
    renderHost();
    openCard("i-2");
    expect(panel()).toHaveTextContent("2 / 3");

    fireEvent.keyDown(document.body, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-3");
    expect(panel()).toHaveTextContent("3 / 3");
    // Past the end of the column J does nothing.
    fireEvent.keyDown(document.body, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-3");

    fireEvent.keyDown(document.body, { key: "k" });
    fireEvent.keyDown(document.body, { key: "k" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
  });

  it("disables the step buttons at the ends of the column", () => {
    renderHost();
    openCard("i-1");
    expect(screen.getByRole("button", { name: "Previous issue" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Next issue" }));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
  });

  it("closes on Escape, but not while typing or inside a popup", async () => {
    renderHost();
    openCard("i-1");

    const input = document.createElement("input");
    document.body.appendChild(input);
    fireEvent.keyDown(input, { key: "Escape" });
    expect(panel()).not.toBeNull();

    const menu = document.createElement("div");
    menu.setAttribute("role", "menu");
    document.body.appendChild(menu);
    fireEvent.keyDown(menu, { key: "Escape" });
    expect(panel()).not.toBeNull();

    fireEvent.keyDown(document.body, { key: "Escape" });
    await waitForClosed();

    input.remove();
    menu.remove();
  });

  it("ignores J / K typed into an editor", () => {
    renderHost();
    openCard("i-1");
    const editor = document.createElement("div");
    editor.setAttribute("contenteditable", "true");
    document.body.appendChild(editor);
    fireEvent.keyDown(editor, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
    editor.remove();
  });

  it("closes from the close button, and advances or closes when the issue is deleted", async () => {
    const { setColumns } = renderHost();
    openCard("i-1");
    fireEvent.click(screen.getByRole("button", { name: "Close preview" }));
    await waitForClosed();

    // Deleting an issue with a next neighbour lands on nextId.
    openCard("i-1");
    fireEvent.click(screen.getByRole("button", { name: "delete" }));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");

    // Deleting the last issue in a column falls back to prevId.
    openCard("i-3");
    fireEvent.click(screen.getByRole("button", { name: "delete" }));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");

    // Deleting the sole issue in a column closes the preview panel.
    openCard("i-4");
    fireEvent.click(screen.getByRole("button", { name: "delete" }));
    await waitForClosed();

    // Even if the list/board cache prunes the deleted row before onDelete fires,
    // deletion still lands on the surviving nextId (or prevId if nextId is also gone).
    openCard("i-2");
    act(() => setColumns([["i-1", "i-3"], ["i-4"]]));
    fireEvent.click(screen.getByRole("button", { name: "delete" }));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-3");

    // When all previously known neighbours were also removed, the panel closes
    // instead of opening a stale/deleted id.
    act(() => setColumns([[], ["i-4"]]));
    fireEvent.click(screen.getByRole("button", { name: "delete" }));
    await waitForClosed();
  });

  it("leaves opening the full issue page to IssueDetail's peek header without rendering a duplicate trailing link", () => {
    renderHost();
    openCard("i-3");
    expect(screen.getByTestId("detail")).toHaveAttribute("data-variant", "peek");
    expect(screen.queryByRole("link", { name: "Open full page" })).toBeNull();
    expect(screen.getByRole("button", { name: "Close preview" })).toBeInTheDocument();
  });

  it("stays open when the view changes, stepping in the new view's order", () => {
    const { setColumns } = renderHost();
    openCard("i-2");
    // e.g. board → list: one column in display order.
    act(() => setColumns([["i-4", "i-2", "i-1", "i-3"]]));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    expect(panel()).toHaveTextContent("2 / 4");
    fireEvent.keyDown(document.body, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
  });

  it("brings the peeked card back into view when it moves to another column", () => {
    const scrollIntoView = vi.fn();
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = scrollIntoView;
    try {
      // i-4 is alone in its column; the column to its right is empty.
      const { setColumns } = renderHost([["i-1", "i-2", "i-3"], ["i-4"], []]);
      openCard("i-4");
      expect(scrollIntoView.mock.contexts.at(-1)).toBe(screen.getByText("card i-4"));

      // Its status changes: it lands alone in the empty column. Its neighbours
      // (none on either side) are unchanged, but its element is a new one.
      scrollIntoView.mockClear();
      act(() => setColumns([["i-1", "i-2", "i-3"], [], ["i-4"]]));
      expect(scrollIntoView).toHaveBeenCalledTimes(1);
      expect(scrollIntoView.mock.contexts[0]).toBe(screen.getByText("card i-4"));

      // A reorder elsewhere leaves its element in place: no scroll.
      scrollIntoView.mockClear();
      act(() => setColumns([["i-3", "i-2", "i-1"], [], ["i-4"]]));
      expect(scrollIntoView).not.toHaveBeenCalled();
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("keeps a way to close and open the full issue page when the issue fails to render", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    qc.setQueryData(issueKeys.detail("ws-1", "boom"), { id: "boom", identifier: "MUL-3" } as Issue);
    renderHost([["i-1", "boom"]]);
    openCard("boom");
    expect(panel()).toHaveTextContent("Could not render this issue");
    expect(screen.getByRole("link", { name: "MUL-3: Open full page" })).toHaveAttribute(
      "href",
      "/acme/issues/MUL-3",
    );
    fireEvent.click(screen.getByRole("button", { name: "Close preview" }));
    await waitForClosed();
    vi.mocked(console.error).mockRestore();
  });

  it("steps across columns with H / L, keeping the row where it can", () => {
    renderHost([["a1", "a2", "a3"], [], ["c1"], ["d1", "d2", "d3"]]);
    openCard("a3");
    // The empty column is skipped; the short one clamps to its last card.
    fireEvent.keyDown(document.body, { key: "l" });
    expect(screen.getByTestId("detail")).toHaveTextContent("c1");
    fireEvent.keyDown(document.body, { key: "l" });
    expect(screen.getByTestId("detail")).toHaveTextContent("d1");
    fireEvent.keyDown(document.body, { key: "j" });
    fireEvent.keyDown(document.body, { key: "h" });
    expect(screen.getByTestId("detail")).toHaveTextContent("c1");
    fireEvent.keyDown(document.body, { key: "h" });
    expect(screen.getByTestId("detail")).toHaveTextContent("a1");
  });

  it("keeps H / L at the board's outer columns, but not where there is one column", () => {
    renderHost([["a1"], ["b1"]]);
    openCard("b1");
    expect(fireEvent.keyDown(document.body, { key: "l" })).toBe(false);
    expect(fireEvent.keyDown(document.body, { key: "h" })).toBe(false);
    expect(screen.getByTestId("detail")).toHaveTextContent("a1");
    expect(fireEvent.keyDown(document.body, { key: "h" })).toBe(false);
  });

  it("leaves L to the issue shortcuts in a single-column list", () => {
    renderHost([["i-1", "i-2"]]);
    openCard("i-1");
    expect(fireEvent.keyDown(document.body, { key: "l" })).toBe(true);
  });

  it("steps with the arrow keys, unless the reader clicked into the panel", () => {
    renderHost();
    openCard("i-1");
    expect(fireEvent.keyDown(document.body, { key: "ArrowDown" })).toBe(false);
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    fireEvent.keyDown(document.body, { key: "ArrowRight" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-4");
    fireEvent.keyDown(document.body, { key: "ArrowLeft" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");

    // After a click inside the panel the arrows scroll it instead.
    fireEvent.pointerDown(screen.getByTestId("detail"));
    expect(fireEvent.keyDown(document.body, { key: "ArrowDown" })).toBe(true);
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
    // J still steps, and a click back on the view hands the arrows back.
    fireEvent.keyDown(document.body, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    fireEvent.pointerDown(screen.getByText("card i-4"));
    fireEvent.keyDown(document.body, { key: "ArrowDown" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-3");
  });

  it("peeks the card under the pointer on Space, and closes it on a second Space", async () => {
    renderHost();
    fireEvent.pointerOver(screen.getByText("card i-3"));
    expect(fireEvent.keyDown(document.body, { key: " " })).toBe(false);
    expect(screen.getByTestId("detail")).toHaveTextContent("i-3");

    fireEvent.keyDown(document.body, { key: " " });
    await waitForClosed();
  });

  it("leaves Space alone with no card under the pointer, or a control focused", () => {
    renderHost();
    fireEvent.keyDown(document.body, { key: " " });
    expect(panel()).toBeNull();

    // Focus on a control keeps Space for that control, even over a card.
    fireEvent.pointerOver(screen.getByText("card i-3"));
    const button = document.createElement("button");
    document.body.appendChild(button);
    expect(fireEvent.keyDown(button, { key: " " })).toBe(true);
    expect(panel()).toBeNull();
    button.remove();

    // Leaving the view forgets the hovered card.
    // (FakeBoard renders its cards straight into the host wrapper.)
    fireEvent.pointerLeave(screen.getByText("card i-3").parentElement!);
    fireEvent.keyDown(document.body, { key: " " });
    expect(panel()).toBeNull();
  });

  it("opens and closes a side peek via Shift+Click on a self-referencing mention without ever highlighting it", async () => {
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={navigation}>
          <IssuePeekHost>
            <CurrentIssueRenderContextProvider value={{ id: "i-1", identifier: "MUL-1" }}>
              <IssuePeekAnchorScope scope="detail-body">
                <IssueMentionCard issueId="i-1" fallbackLabel="MUL-1" anchorKey="0" />
              </IssuePeekAnchorScope>
            </CurrentIssueRenderContextProvider>
          </IssuePeekHost>
        </NavigationProvider>
      </QueryClientProvider>,
    );

    const selfLink = screen.getByRole("link");
    expect(panel()).toBeNull();
    expect(selfLink).not.toHaveAttribute("data-peeked");

    // First Shift+Click opens the side peek for the same issue; self-reference stays unhighlighted.
    fireEvent.click(selfLink, { shiftKey: true });
    expect(panel()).not.toBeNull();
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
    expect(selfLink).not.toHaveAttribute("data-peeked");

    // Second Shift+Click closes the side peek; self-reference remains unhighlighted.
    fireEvent.click(selfLink, { shiftKey: true });
    await waitForClosed();
    expect(selfLink).not.toHaveAttribute("data-peeked");
  });
});

// Before the prefetch suite: it runs fake timers, which leave Motion's frame
// loop stuck for the rest of the file, and these tests wait out exit animations.
describe("IssuePeekHost docked", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    useIssueOpeningStore.setState({ dockedPeekWidth: DOCKED_PEEK_WIDTH.default });
  });

  function renderDocked(columns: IssuePeekColumns = [["i-1", "i-2", "i-3"]], scopeLabel = "In this chat") {
    return renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={navigation}>
          <IssuePeekHost scopeLabel={scopeLabel}>
            <FakeBoard columns={columns} />
          </IssuePeekHost>
        </NavigationProvider>
      </QueryClientProvider>,
    );
  }
  const content = () => screen.getByText("card i-1").parentElement!.parentElement!;
  const dockWidth = () => content().parentElement!.style.getPropertyValue("--issue-peek-dock-width");

  it("docks beside the content, which gives up the panel's width", async () => {
    renderDocked();
    expect(content()).toHaveStyle({ marginRight: "0px" });

    openCard("i-2");

    expect(dockWidth()).toBe(`${DOCKED_PEEK_WIDTH.default}px`);
    expect(panel()!.className).toContain("w-(--issue-peek-dock-render-width)");
    expect(content().style.marginRight).toContain("var(--issue-peek-dock-width)");
    // The scope names what J / K step through.
    expect(panel()).toHaveTextContent("In this chat2 / 3");

    openCard("i-2");
    await waitForClosed();
    expect(content()).toHaveStyle({ marginRight: "0px" });
  });

  it("never takes more than leaves the content its room", () => {
    renderDocked();
    openCard("i-2");
    expect(content().style.marginRight).toBe("min(var(--issue-peek-dock-width), calc(100% - 360px))");
    expect(panel()!.className).toContain("w-(--issue-peek-dock-render-width)");
  });

  it("falls back to a flush overlay drawer with click-outside dismiss in a host too narrow for two columns", async () => {
    const measured = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        const width = this.hasAttribute("data-peek-layout") ? 700 : 0;
        return { width, height: 0, top: 0, left: 0, right: width, bottom: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
      });
    try {
      renderDocked();
      openCard("i-2");
      expect(content().getAttribute("data-peek-layout") ?? content().parentElement?.getAttribute("data-peek-layout")).toBe("drawer");
      expect(panel()!.className).not.toContain("dock-render-width");
      expect(panel()!.className).toContain("inset-y-0");
      expect(panel()!.className).not.toContain("rounded-xl");
      expect(panel()!.className).not.toContain("above-chat-launcher");

      const backdrop = screen.getByTestId("issue-peek-backdrop");
      fireEvent.click(backdrop);
      await waitForClosed();
    } finally {
      measured.mockRestore();
    }
  });

  it("hides the step buttons and counter when there is only one issue in context", () => {
    renderDocked([["i-1"]], "In this issue");
    openCard("i-1");
    expect(panel()).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Previous issue" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Next issue" })).toBeNull();
    expect(panel()).not.toHaveTextContent("1 / 1");
    expect(panel()).not.toHaveAttribute("data-issue-peek-nav");
  });

  it("marks data-issue-peek-nav when multiple issues are published for stepping", () => {
    renderDocked([["i-1", "i-2"]], "In this issue");
    openCard("i-1");
    expect(panel()).toHaveAttribute("data-issue-peek-nav");
    expect(screen.getByRole("button", { name: "Previous issue" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Next issue" })).toBeEnabled();
    expect(panel()).toHaveTextContent("In this issue1 / 2");
  });

  it("highlights only the first matching mention when stepping via keyboard or arrows with highlightStepMention enabled", () => {
    function MentionHost() {
      const peek = useIssuePeekActions();
      useEffect(() => {
        peek?.publishColumns([["i-1", "i-2"]]);
      }, [peek]);
      return (
        <div>
          <IssuePeekAnchorScope scope="description">
            <IssueMentionCard issueId="i-1" fallbackLabel="MUL-1" anchorKey="0" />
            <IssueMentionCard issueId="i-2" fallbackLabel="MUL-2" anchorKey="20" />
          </IssuePeekAnchorScope>
          <IssuePeekAnchorScope scope="comment-1">
            <IssueMentionCard issueId="i-2" fallbackLabel="MUL-2" anchorKey="5" />
          </IssuePeekAnchorScope>
        </div>
      );
    }

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={navigation}>
          <IssuePeekHost scopeLabel="In this issue" highlightStepMention>
            <MentionHost />
          </IssuePeekHost>
        </NavigationProvider>
      </QueryClientProvider>,
    );

    const links = screen.getAllByRole("link");
    const firstM1 = links[0]!;
    const firstM2 = links[1]!;
    const duplicateM2 = links[2]!;

    // Shift+Click first mention -> highlights firstM1.
    fireEvent.click(firstM1, { shiftKey: true });
    expect(firstM1).toHaveAttribute("data-peeked");
    expect(firstM2).not.toHaveAttribute("data-peeked");
    expect(duplicateM2).not.toHaveAttribute("data-peeked");

    // Step with keyboard J -> highlights ONLY the first mention of i-2, not the duplicate.
    fireEvent.keyDown(document.body, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    expect(firstM1).not.toHaveAttribute("data-peeked");
    expect(firstM2).toHaveAttribute("data-peeked");
    expect(duplicateM2).not.toHaveAttribute("data-peeked");

    // Step back with header Previous button -> highlights firstM1 again.
    fireEvent.click(screen.getByRole("button", { name: "Previous issue" }));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
    expect(firstM1).toHaveAttribute("data-peeked");
    expect(firstM2).not.toHaveAttribute("data-peeked");
    expect(duplicateM2).not.toHaveAttribute("data-peeked");

    // Step forward with header Next button -> highlights ONLY firstM2 again.
    fireEvent.click(screen.getByRole("button", { name: "Next issue" }));
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    expect(firstM1).not.toHaveAttribute("data-peeked");
    expect(firstM2).toHaveAttribute("data-peeked");
    expect(duplicateM2).not.toHaveAttribute("data-peeked");
  });

  it("uses flush overlay drawer below the 768px compact breakpoint even when the host is >= 740px wide", () => {
    const originalWidth = window.innerWidth;
    Object.defineProperty(window, "innerWidth", { value: 760, configurable: true, writable: true });
    const measured = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        const width = this.hasAttribute("data-peek-layout") ? 760 : 0;
        return { width, height: 0, top: 0, left: 0, right: width, bottom: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
      });
    try {
      renderDocked();
      openCard("i-2");
      expect(content().getAttribute("data-peek-layout") ?? content().parentElement?.getAttribute("data-peek-layout")).toBe("drawer");
      expect(screen.getByTestId("issue-peek-backdrop")).toBeInTheDocument();
    } finally {
      measured.mockRestore();
      Object.defineProperty(window, "innerWidth", { value: originalWidth, configurable: true, writable: true });
    }
  });

  it("resizes from the divider with the arrow keys and remembers the width", () => {
    renderDocked();
    openCard("i-1");
    const divider = screen.getByRole("separator", { name: "Resize preview" });

    fireEvent.keyDown(divider, { key: "ArrowLeft" });

    const widened = DOCKED_PEEK_WIDTH.default + 16;
    expect(useIssueOpeningStore.getState().dockedPeekWidth).toBe(widened);
    expect(dockWidth()).toBe(`${widened}px`);
    // The arrow sized the panel; it did not step to another issue.
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
  });

  it("anchors only the clicked chat mention, moves anchor without remounting detail, and clears on J/K, Esc, collapse, or inside detail", async () => {
    function FakeMention({
      id,
      scope,
      label,
    }: {
      id: string;
      scope: string;
      label: string;
    }) {
      return (
        <IssuePeekAnchorScope scope={scope}>
          <FakeMentionInner id={id} label={label} />
        </IssuePeekAnchorScope>
      );
    }

    function FakeMentionInner({ id, label }: { id: string; label: string }) {
      const peek = useIssuePeekActions();
      const anchorId = useIssuePeekAnchorId("10");
      const anchored = useIsIssuePeekAnchor(anchorId);
      return (
        <button
          type="button"
          data-peeked={anchored ? "" : undefined}
          onClick={() => peek?.toggle(id, { anchorId })}
        >
          {label}
        </button>
      );
    }

    function DockCollapseButton() {
      const dock = use(ChatPreviewDockContext);
      return (
        <button type="button" onClick={() => dock?.toggle()}>
          toggle dock
        </button>
      );
    }

    function ChatFeed() {
      const peek = useIssuePeekActions();
      useEffect(() => {
        peek?.publishColumns([["i-1", "i-2"]]);
      }, [peek]);
      return (
        <div>
          <DockCollapseButton />
          <FakeMention id="i-1" scope="msg-1" label="mention-1" />
          <FakeMention id="i-1" scope="msg-2" label="mention-2" />
          <FakeMention id="i-2" scope="msg-3" label="mention-3" />
        </div>
      );
    }

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={navigation}>
          <IssuePeekHost scopeLabel="In this chat">
            <ChatFeed />
          </IssuePeekHost>
        </NavigationProvider>
      </QueryClientProvider>,
    );

    const m1 = screen.getByRole("button", { name: "mention-1" });
    const m2 = screen.getByRole("button", { name: "mention-2" });
    const m3 = screen.getByRole("button", { name: "mention-3" });

    // Click second occurrence of i-1 -> only m2 highlights; detail clears anchor context inside itself.
    fireEvent.click(m2);
    expect(screen.getByTestId("detail")).toHaveTextContent("i-1");
    expect(screen.getByTestId("detail")).toHaveAttribute("data-self-anchor-active", "false");
    expect(m2).toHaveAttribute("data-peeked");
    expect(m1).not.toHaveAttribute("data-peeked");
    expect(detailMounts).toHaveBeenCalledTimes(1);

    // Click first occurrence of the SAME issue -> moves anchor to m1 without closing or remounting detail.
    fireEvent.click(m1);
    expect(panel()).not.toBeNull();
    expect(m1).toHaveAttribute("data-peeked");
    expect(m2).not.toHaveAttribute("data-peeked");
    expect(detailMounts).toHaveBeenCalledTimes(1);

    // Collapsing the dock immediately extinguishes the anchor; expanding restores it.
    fireEvent.click(screen.getByRole("button", { name: "toggle dock" }));
    expect(m1).not.toHaveAttribute("data-peeked");
    fireEvent.click(screen.getByRole("button", { name: "toggle dock" }));
    expect(m1).toHaveAttribute("data-peeked");

    // Stepping with J opens i-2 from keyboard (no mention anchor) -> prose mentions stay quiet.
    fireEvent.keyDown(document.body, { key: "j" });
    expect(screen.getByTestId("detail")).toHaveTextContent("i-2");
    expect(m1).not.toHaveAttribute("data-peeked");
    expect(m2).not.toHaveAttribute("data-peeked");
    expect(m3).not.toHaveAttribute("data-peeked");

    // Re-anchor m3, then toggle m3 again -> closes peek and extinguishes anchor.
    fireEvent.click(m3);
    expect(m3).toHaveAttribute("data-peeked");
    fireEvent.click(m3);
    await waitForClosed();
    expect(m3).not.toHaveAttribute("data-peeked");
  });
});

describe("IssuePeekHost adjacent prefetch", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    viewer.guest = false;
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    viewer.guest = false;
  });

  it("warms nextId then prevId once idle, and skips already-cached neighbours on J/K step", async () => {
    renderHost([["i-1", "i-2", "i-3", "i-4"], ["i-5"]]);
    openCard("i-2");
    expect(api.getIssue).not.toHaveBeenCalled();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });

    expect(vi.mocked(api.getIssue).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);
    expect(vi.mocked(api.listTimeline).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);
    expect(vi.mocked(api.listTasksByIssue).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);
    expect(vi.mocked(api.listChildIssues).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);

    // Step to i-3: its prevId (i-2) is not yet cached, and its nextId (i-4) warms first.
    // Pre-seed i-2 as already warm (as if IssueDetail loaded it) to verify no duplicate fetch.
    qc.setQueryData(issueKeys.detail("ws-1", "i-2"), { id: "i-2", identifier: "MUL-i-2" } as Issue);
    qc.setQueryData(issueKeys.timeline("i-2"), []);
    qc.setQueryData(issueKeys.tasks("i-2"), []);
    qc.setQueryData(issueKeys.children("ws-1", "i-2"), []);

    vi.clearAllMocks();
    fireEvent.keyDown(document.body, { key: "j" });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });

    expect(vi.mocked(api.getIssue).mock.calls.map(([id]) => id)).toEqual(["i-4"]);
    expect(vi.mocked(api.listTimeline).mock.calls.map(([id]) => id)).toEqual(["i-4"]);
  });

  it("cancels pending prefetch when stepping quickly before idle", async () => {
    renderHost([["i-1", "i-2", "i-3", "i-4"]]);
    openCard("i-1");
    fireEvent.keyDown(document.body, { key: "j" });
    fireEvent.keyDown(document.body, { key: "j" });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });

    // Ended on i-3: warms i-4 (next) and i-2 (prev), never i-1.
    expect(vi.mocked(api.getIssue).mock.calls.map(([id]) => id)).toEqual(["i-4", "i-2"]);
  });

  it("omits runs prefetch for guests", async () => {
    viewer.guest = true;
    renderHost([["i-1", "i-2", "i-3"]]);
    openCard("i-2");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });

    expect(vi.mocked(api.getIssue).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);
    expect(vi.mocked(api.listTimeline).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);
    expect(vi.mocked(api.listChildIssues).mock.calls.map(([id]) => id)).toEqual(["i-3", "i-1"]);
    expect(api.listTasksByIssue).not.toHaveBeenCalled();
  });

  it("does not re-run prefetch on unrelated column reorders that preserve neighbours", async () => {
    const { setColumns } = renderHost([["i-1", "i-2", "i-3"], ["i-4", "i-5"]]);
    openCard("i-2");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });
    expect(api.getIssue).toHaveBeenCalledTimes(2);

    vi.clearAllMocks();
    act(() => setColumns([["i-1", "i-2", "i-3"], ["i-5", "i-4"]]));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });

    expect(api.getIssue).not.toHaveBeenCalled();
  });
});
