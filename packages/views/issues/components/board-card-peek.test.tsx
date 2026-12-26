import { useIssueOpeningStore } from "@multica/core/issues/stores/issue-opening-store";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DndContext } from "@dnd-kit/core";
import { SortableContext } from "@dnd-kit/sortable";
import type { Issue } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  IssuePeekActionsContext,
  IssuePeekIdContext,
  type IssuePeekActions,
} from "../surface/peek-context";
import { DraggableBoardCard } from "./board-card";

const linked = vi.hoisted(() => ({ show: false, press: vi.fn(), menu: vi.fn(), standalone: vi.fn() }));
vi.mock("../../platform/standalone", () => ({ isIosStandalonePwa: linked.standalone }));

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: ({ select }: { select?: unknown }) => ({
    data: linked.show && select
      ? [{ id: "pr", number: 42, state: "open", html_url: "https://github.com/org/repo/pull/42" }]
      : [],
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/properties", () => ({
  propertyListOptions: () => ({ queryKey: ["properties"] }),
}));

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));

vi.mock("@multica/core/issues/stores/view-store-context", () => ({
  useViewStore: (selector: (state: unknown) => unknown) =>
    selector({
      viewMode: "board",
      grouping: "status",
      swimlaneGrouping: "assignee",
      cardProperties: { pullRequests: linked.show },
      cardPropertyIds: [],
    }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Someone" }),
}));

vi.mock("../../i18n", () => ({
  useLocale: () => "en",
  useT: () => ({ t: () => "Translated" }),
  useTimeAgo: () => () => "now",
}));

vi.mock("../actions", () => ({
  IssueActionsContextMenu: ({ children }: { children: ReactNode }) => (
    <div onContextMenu={linked.menu} onPointerDown={linked.press}>{children}</div>
  ),
}));

vi.mock("./issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: () => null,
}));

vi.mock("./custom-status-chip", () => ({
  CustomStatusChip: () => null,
  useIsCustomStatus: () => false,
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

const peek: IssuePeekActions = {
  open: vi.fn(),
  toggle: vi.fn(),
  close: vi.fn(),
  publishColumns: vi.fn(),
};

const issue = {
  id: "issue-1",
  identifier: "MUL-1",
  title: "Peekable card",
  description: null,
  status: "todo",
  priority: "none",
  assignee_type: null,
  assignee_id: null,
  labels: [],
  properties: {},
  start_date: null,
  due_date: null,
  updated_at: "2026-09-27T00:00:00Z",
} as unknown as Issue;

function renderCard({ withPeek = true, peekedId = null as string | null } = {}) {
  const card = (
    <DndContext>
      <SortableContext items={[issue.id]}>
        <DraggableBoardCard issue={issue} />
      </SortableContext>
    </DndContext>
  );
  return render(
    <NavigationProvider value={navigation}>
      {withPeek ? (
        <IssuePeekActionsContext.Provider value={peek}>
          <IssuePeekIdContext.Provider value={peekedId}>{card}</IssuePeekIdContext.Provider>
        </IssuePeekActionsContext.Provider>
      ) : (
        card
      )}
    </NavigationProvider>,
  );
}

const link = () => screen.getByRole("link");
const cardRoot = (container: HTMLElement) =>
  container.querySelector<HTMLElement>('[data-peek-target="issue-1"]')!;

describe("DraggableBoardCard side peek", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    linked.show = false;
    useIssueOpeningStore.setState({ openMode: "page" });
  });

  it("keeps the PR address available to the native link menu without activating the card", () => {
    linked.show = true;
    const { container } = renderCard();
    const chip = screen.getByTestId("issue-pull-request-chip");
    expect(chip.tagName).toBe("A");
    expect(chip).toHaveAttribute("href", "https://github.com/org/repo/pull/42");
    expect(chip.parentElement?.closest("a")).toBeNull();
    const card = cardRoot(container);
    expect(fireEvent.pointerDown(chip, { pointerType: "touch" })).toBe(true);
    linked.standalone.mockReturnValueOnce(true);
    expect(fireEvent.contextMenu(chip)).toBe(true);
    fireEvent.keyDown(chip, { key: " " });
    expect(fireEvent.click(chip)).toBe(true);
    expect(linked.press).not.toHaveBeenCalled();
    expect(linked.menu).not.toHaveBeenCalled();
    expect(peek.toggle).not.toHaveBeenCalled();
    expect(navigation.push).not.toHaveBeenCalled();
    expect(card.querySelector(":scope > a")).toHaveAttribute("href", "/acme/issues/MUL-1");

    // Outside standalone iOS, right-click still opens the issue menu.
    fireEvent.contextMenu(chip);
    expect(linked.menu).toHaveBeenCalledTimes(1);
  });

  it("opens the peek on Shift+Click instead of navigating", () => {
    renderCard();
    expect(fireEvent.click(link(), { shiftKey: true })).toBe(false);
    expect(peek.toggle).toHaveBeenCalledWith("issue-1");
    expect(navigation.push).not.toHaveBeenCalled();
  });

  it("still navigates on a plain click", () => {
    renderCard();
    fireEvent.click(link());
    expect(navigation.push).toHaveBeenCalledWith("/acme/issues/MUL-1");
    expect(peek.toggle).not.toHaveBeenCalled();
  });

  it("leaves Cmd/Ctrl+Shift+Click to the new-tab behavior", () => {
    renderCard();
    fireEvent.click(link(), { shiftKey: true, metaKey: true });
    fireEvent.click(link(), { shiftKey: true, ctrlKey: true });
    expect(peek.toggle).not.toHaveBeenCalled();
  });

  it("peeks the focused card on Space", () => {
    const { container } = renderCard();
    expect(fireEvent.keyDown(cardRoot(container), { key: " " })).toBe(false);
    fireEvent.keyDown(link(), { key: " " });
    expect(peek.toggle).toHaveBeenCalledTimes(2);
  });

  it("reacts immediately to the preference and keeps repeated plain clicks open", () => {
    renderCard();
    act(() => useIssueOpeningStore.getState().setOpenMode("peek"));
    fireEvent.click(link());
    fireEvent.click(link());
    expect(peek.open).toHaveBeenCalledTimes(2);
    expect(peek.open).toHaveBeenCalledWith("issue-1");
    expect(peek.toggle).not.toHaveBeenCalled();
    expect(navigation.push).not.toHaveBeenCalled();
    act(() => useIssueOpeningStore.getState().setOpenMode("page"));
    fireEvent.click(link());
    expect(navigation.push).toHaveBeenCalledWith("/acme/issues/MUL-1");
  });

  it("opens the full page in place on Shift+Click when the preference is peek", () => {
    useIssueOpeningStore.getState().setOpenMode("peek");
    renderCard();
    // Handled here, not left to the browser (a new window on web).
    expect(fireEvent.click(link(), { shiftKey: true })).toBe(false);
    expect(navigation.push).toHaveBeenCalledWith("/acme/issues/MUL-1");
    expect(peek.open).not.toHaveBeenCalled();
    expect(peek.toggle).not.toHaveBeenCalled();
  });

  it("still navigates without a peek host when the preference is peek", () => {
    useIssueOpeningStore.getState().setOpenMode("peek");
    renderCard({ withPeek: false });
    fireEvent.click(link());
    expect(navigation.push).toHaveBeenCalledWith("/acme/issues/MUL-1");
    expect(peek.open).not.toHaveBeenCalled();
  });

  it("marks the peeked card", () => {
    const { container } = renderCard({ peekedId: "issue-1" });
    expect(cardRoot(container)).toHaveAttribute("data-peeked");
  });

  it("keeps the browser's shift-click outside a peek host", () => {
    renderCard({ withPeek: false });
    // No handler claims the gesture: AppLink leaves it to the browser.
    expect(fireEvent.click(link(), { shiftKey: true })).toBe(true);
    expect(navigation.push).not.toHaveBeenCalled();
  });
});
