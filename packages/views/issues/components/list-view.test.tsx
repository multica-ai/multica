import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, act, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useIssueSelectionStore } from "@multica/core/issues/stores/selection-store";
import { issueStatusKeys } from "@multica/core/issue-statuses/queries";
import { agentTaskSnapshotKeys } from "@multica/core/agents";
import { inboxKeys } from "@multica/core/inbox/queries";
import type { InboxItem, Issue, IssueStatus, IssueStatusEntry } from "@multica/core/types";
import { ListView } from "./list-view";
import { IssueContextMenuProvider } from "../actions";
import { ScrollRestorationProvider, type ScrollRestorationAdapter } from "../../platform";
import type { IssueStatusPagination } from "../surface/use-issue-status-branches";
import type { IssueCreateDefaults } from "../surface/types";
import enCommon from "../../locales/en/common.json";
import enIssues from "../../locales/en/issues.json";

const TEST_RESOURCES = { en: { common: enCommon, issues: enIssues } };

const mockToastInfo = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { info: mockToastInfo } }));

const workspace = vi.hoisted(() => ({ id: "ws-1" }));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => workspace.id,
}));

const mockGetAgentTaskSnapshot = vi.hoisted(() => vi.fn().mockResolvedValue([]));
const mockListInbox = vi.hoisted(() => vi.fn().mockResolvedValue([]));
vi.mock("@multica/core/api", () => ({
  api: { getAgentTaskSnapshot: mockGetAgentTaskSnapshot, listInbox: mockListInbox, getBaseUrl: () => "" },
  getApi: () => ({ getAgentTaskSnapshot: mockGetAgentTaskSnapshot, listInbox: mockListInbox }),
  setApiInstance: vi.fn(),
}));

vi.mock("@multica/core/paths", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/paths")>("@multica/core/paths");
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

vi.mock("../../navigation", () => ({
  AppLink: ({ children, href, ...props }: any) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  useNavigation: () => ({ push: vi.fn(), pathname: "/issues" }),
  resolveClickIntent: () => "push",
  useIntentNavigate: () => () => {},
  NavigationProvider: ({ children }: { children: React.ReactNode }) => children,
}));

const mockAuthUser = { id: "user-1", email: "test@test.com", name: "Test User" };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: any) => {
      const state = { user: mockAuthUser, isAuthenticated: true };
      return selector ? selector(state) : state;
    },
    { getState: () => ({ user: mockAuthUser, isAuthenticated: true }) },
  ),
  registerAuthStore: vi.fn(),
  createAuthStore: vi.fn(),
}));

// View store. `listCollapsedStatuses` is mutable so `toggleListCollapsed`
// models the real store: the accordion's expanded set is derived from it.
const mockViewState: {
  listGrouping: "status" | "none";
  sortBy: string;
  sortDirection: string;
  cardProperties: Record<string, boolean>;
  cardPropertyIds: string[];
  listCollapsedStatuses: IssueStatus[];
  toggleListCollapsed: (status: IssueStatus) => void;
  showStatus: (status: IssueStatus) => void;
  hiddenStatuses: IssueStatus[];
} = {
  listGrouping: "status",
  sortBy: "position",
  sortDirection: "asc",
  cardProperties: {},
  cardPropertyIds: [],
  listCollapsedStatuses: [],
  toggleListCollapsed: vi.fn((status: IssueStatus) => {
    mockViewState.listCollapsedStatuses =
      mockViewState.listCollapsedStatuses.includes(status)
        ? mockViewState.listCollapsedStatuses.filter((s) => s !== status)
        : [...mockViewState.listCollapsedStatuses, status];
  }),
  showStatus: vi.fn(),
  hiddenStatuses: ["cancelled"],
};

vi.mock("@multica/core/issues/stores/view-store-context", () => ({
  ViewStoreProvider: ({ children }: { children: React.ReactNode }) => children,
  useViewStore: (selector?: any) => (selector ? selector(mockViewState) : mockViewState),
  useViewStoreApi: () => ({
    getState: () => mockViewState,
    setState: vi.fn(),
    subscribe: vi.fn(),
  }),
}));

vi.mock("@multica/core/modals", () => ({
  useModalStore: Object.assign(
    () => ({ open: vi.fn() }),
    { getState: () => ({ open: vi.fn() }) },
  ),
}));

vi.mock("./priority-icon", () => ({
  PriorityIcon: () => <span data-testid="priority-icon" />,
}));

// Capture the DndContext callbacks so a test can drive dnd-kit's real
// lifecycle — including the cancel path, which never calls onDragEnd.
let lastOnDragStart: any = null;
let lastOnDragCancel: any = null;
let lastOnDragEnd: any = null;
let lastOnDragOver: any = null;
const stableSetNodeRef = () => {};

vi.mock("@dnd-kit/core", () => ({
  DndContext: ({ children, onDragStart, onDragCancel, onDragEnd, onDragOver }: any) => {
    lastOnDragStart = onDragStart;
    lastOnDragCancel = onDragCancel;
    lastOnDragEnd = onDragEnd;
    lastOnDragOver = onDragOver;
    return children;
  },
  DragOverlay: () => null,
  PointerSensor: class {},
  useSensor: () => ({}),
  useSensors: () => [],
  useDroppable: () => ({ setNodeRef: stableSetNodeRef, isOver: false }),
  pointerWithin: vi.fn(),
  closestCenter: vi.fn(),
}));

vi.mock("@dnd-kit/sortable", () => ({
  SortableContext: ({ children }: any) => children,
  verticalListSortingStrategy: {},
  arrayMove: <T,>(arr: T[]) => arr,
  useSortable: () => ({
    attributes: {},
    listeners: {},
    setNodeRef: vi.fn(),
    transform: null,
    transition: null,
    isDragging: false,
  }),
}));

vi.mock("@dnd-kit/utilities", () => ({
  CSS: { Transform: { toString: () => undefined } },
}));

// jsdom has no layout, so the real Virtuoso measures a 0-height viewport and
// renders nothing. Render rows inline so the panel's contents are assertable.
vi.mock("react-virtuoso", () => ({
  Virtuoso: ({ data, itemContent, defaultItemHeight, style }: any) => (
    <div data-testid="virtuoso-mock" data-estimated-height={defaultItemHeight} style={style}>
      {(data ?? []).map((item: any, i: number) => (
        <div key={i}>{itemContent(i, item)}</div>
      ))}
    </div>
  ),
}));

const ISSUES: Issue[] = [
  {
    id: "issue-1",
    identifier: "MUL-1",
    title: "First todo issue",
    status: "todo",
    priority: "none",
    position: 1,
    workspace_id: "ws-1",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  } as Issue,
  {
    id: "issue-2",
    identifier: "MUL-2",
    title: "Second todo issue",
    status: "todo",
    priority: "none",
    position: 2,
    workspace_id: "ws-1",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  } as Issue,
];

const emptyPage = {
  hasMore: false,
  isLoading: false,
  isFetching: false,
  isError: false,
  loadMore: vi.fn(),
  retry: vi.fn(),
};

const PAGINATION = {
  todo: { ...emptyPage, total: 2 },
  in_progress: { ...emptyPage, total: 1 },
  cancelled: { ...emptyPage, total: 1 },
} as unknown as IssueStatusPagination;

function renderListView(
  issues: Issue[] = ISSUES,
  visibleStatuses: IssueStatus[] = ["todo"],
  onMoveIssue: ((...args: any[]) => void) | undefined = vi.fn(),
  statuses: IssueStatusEntry[] = [],
  scrollAdapter: ScrollRestorationAdapter = { get: () => undefined },
  onCreateIssue?: (defaults: IssueCreateDefaults) => void,
  compact = false,
  pagination: IssueStatusPagination = PAGINATION,
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  queryClient.setQueryData(issueStatusKeys.list("ws-1"), { statuses });
  const tree = () => (
    <QueryClientProvider client={queryClient}>
      <I18nProvider resources={TEST_RESOURCES} locale="en">
        <IssueContextMenuProvider>
          <ScrollRestorationProvider adapter={scrollAdapter}>
            <ListView
              issues={issues}
              visibleStatuses={[...visibleStatuses]}
              statusPagination={pagination}
              compact={compact}
              onMoveIssue={onMoveIssue}
              onCreateIssue={onCreateIssue}
            />
          </ScrollRestorationProvider>
        </IssueContextMenuProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
  const view = render(tree());
  return { ...view, queryClient, refresh: () => view.rerender(tree()) };
}

const directMention: InboxItem = {
  id: "ask", type: "mentioned", workspace_id: "ws-1", issue_id: "issue-1",
  recipient_type: "member", recipient_id: "user-1", actor_type: "agent", actor_id: "agent-1",
  issue_status: "todo", severity: "info", read: true, archived: false,
  title: "Decision", body: null, created_at: "2026-01-01T10:00:00Z",
  details: { comment_id: "comment-1", mention_via: "member" },
};

describe("ListView reply cues", () => {
  beforeEach(() => {
    mockViewState.listGrouping = "status";
    mockListInbox.mockClear();
  });

  afterEach(() => {
    mockListInbox.mockReset().mockResolvedValue([]);
    mockGetAgentTaskSnapshot.mockResolvedValue([]);
  });

  it.each(["status", "none"] as const)("keeps a read mention for its recipient only (%s)", async (grouping) => {
    mockViewState.listGrouping = grouping;
    mockListInbox.mockResolvedValue([
      { ...directMention, id: "news", type: "new_comment", created_at: "2026-01-01T11:00:00Z" },
      { ...directMention, id: "theirs", recipient_id: "user-2", issue_id: "issue-2" },
      directMention,
    ]);
    const { queryClient, refresh } = renderListView(ISSUES, ["todo"], undefined, [], undefined, undefined, grouping === "none");
    const row = (title: string) => screen.getByText(title).closest('[data-slot="issue-list-row"]');
    await waitFor(() => expect(row(ISSUES[0]!.title)).toHaveTextContent("Needs you"));
    expect(row(ISSUES[1]!.title)).not.toHaveTextContent("Needs you");
    expect(mockListInbox).toHaveBeenCalledTimes(1);

    // Switch accounts without clearing the workspace cache.
    mockAuthUser.id = "user-2";
    try {
      refresh();
      expect(row(ISSUES[0]!.title)).not.toHaveTextContent("Needs you");
      expect(row(ISSUES[1]!.title)).toHaveTextContent("Needs you");
    } finally {
      mockAuthUser.id = "user-1";
    }
    refresh();
    queryClient.setQueryData(inboxKeys.list("ws-1"), [
      { ...directMention, settled_at: "2026-01-01T12:00:00Z" },
      { ...directMention, id: "other-ask", type: "issue_assigned" },
    ]);
    await waitFor(() => expect(row(ISSUES[0]!.title)).not.toHaveTextContent("Needs you"));
    queryClient.setQueryData(inboxKeys.list("ws-1"), [
      { ...directMention, id: "asked-again", created_at: "2026-01-01T13:00:00Z" },
      { ...directMention, settled_at: "2026-01-01T12:00:00Z" },
    ]);
    await waitFor(() => expect(row(ISSUES[0]!.title)).toHaveTextContent("Needs you"));
  });

  it("ignores broadcasts, unrelated asks and inactive or foreign notifications", async () => {
    const excluded: Partial<InboxItem>[] = [
      { details: { mention_via: "all", comment_id: "broadcast" } },
      { details: { mention_via: "squad", comment_id: "squad" } },
      { details: { mention_via: "member" } },
      { details: { ...directMention.details, squad_handoff: "true" } },
      { workspace_id: "ws-2" }, { recipient_type: "agent" }, { type: "agent_question" },
      { archived: true }, { snoozed_until: "2099-01-01T00:00:00Z" },
    ];
    mockListInbox.mockResolvedValue([
      ...excluded.map((patch, i) => ({ ...directMention, ...patch, id: String(i) })),
      { ...directMention, issue_id: "issue-2", read: false },
    ]);
    renderListView();
    expect(await screen.findByText("Needs you")).toBeInTheDocument();
    expect(screen.getByText(ISSUES[0]!.title).closest('[data-slot="issue-list-row"]')).not.toHaveTextContent("Needs you");
  });

  it("retains working and waiting cues until the viewer sends the agent back to work", async () => {
    const task = { id: "task", issue_id: "issue-1", agent_id: "agent-1", status: "running", created_at: "2026-01-01T11:00:00Z" };
    mockGetAgentTaskSnapshot.mockResolvedValue([task]);
    mockListInbox.mockResolvedValue([directMention]);
    const { queryClient } = renderListView([{ ...ISSUES[0]!, blocked_count: 2 }]);
    expect(await screen.findByText("Needs you")).toBeInTheDocument();
    expect(await screen.findByLabelText("Working")).toBeInTheDocument();
    expect(screen.getByText("Waiting on issues")).toBeInTheDocument();
    queryClient.setQueryData(agentTaskSnapshotKeys.list("ws-1"), [
      { ...task, attribution: { source: "direct_human", originator: { id: "user-1" } } },
    ]);
    await waitFor(() => expect(screen.queryByText("Needs you")).toBeNull());
    expect(screen.getByLabelText("Working")).toBeInTheDocument();
  });

  it("drops the previous workspace's cue before the next inbox resolves", async () => {
    mockListInbox.mockResolvedValueOnce([directMention]).mockResolvedValue([]);
    const { refresh } = renderListView();
    expect(await screen.findByText("Needs you")).toBeInTheDocument();
    workspace.id = "ws-2";
    try {
      refresh();
      expect(screen.queryByText("Needs you")).toBeNull();
      await waitFor(() => expect(mockListInbox).toHaveBeenCalledTimes(2));
    } finally {
      workspace.id = "ws-1";
    }
  });

  it("falls back once for the whole list when the active inbox is capped", async () => {
    const full = Array.from({ length: 2000 }, (_, i) => ({ ...directMention, id: String(i), type: "new_comment" }));
    mockListInbox.mockResolvedValueOnce(full).mockResolvedValue([directMention]);
    renderListView();
    expect(await screen.findByText("Needs you")).toBeInTheDocument();
    expect(mockListInbox).toHaveBeenCalledTimes(2);
    expect(mockListInbox).toHaveBeenLastCalledWith(expect.anything(), expect.objectContaining({ issueMentions: true }));
  });
});

describe("ListView status header collapse", () => {
  beforeEach(() => {
    mockViewState.listGrouping = "status";
    mockViewState.sortBy = "position";
    mockViewState.sortDirection = "asc";
    mockViewState.listCollapsedStatuses = [];
    mockViewState.cardProperties = { priority: true };
    vi.mocked(mockViewState.showStatus).mockClear();
    mockToastInfo.mockClear();
    lastOnDragStart = null;
    lastOnDragCancel = null;
    lastOnDragEnd = null;
  });

  it("honors the priority card-property toggle", () => {
    mockViewState.cardProperties = { priority: false };
    renderListView();

    expect(screen.queryByTestId("priority-icon")).not.toBeInTheDocument();
  });

  it.each([
    { grouping: "status", compact: false },
    { grouping: "none", compact: true },
  ] as const)("sizes inline identifiers across the whole list ($grouping, compact=$compact)", ({ grouping, compact }) => {
    mockViewState.listGrouping = grouping;
    const { container } = renderListView(
      [
        { ...ISSUES[0]!, identifier: "DEV-9999" },
        { ...ISSUES[1]!, identifier: "DEV-10000", status: "in_progress" },
      ],
      ["todo", "in_progress"], undefined, [], undefined, undefined, compact,
    );

    const list = container.querySelector<HTMLElement>('[data-tab-scroll-root="list"]')!;
    expect(list.style.getPropertyValue("--issue-identifier-sample")).toBe('"DEV-10000"');
    const statuses = list.querySelectorAll('[data-slot="issue-row-status"]');
    expect(statuses).toHaveLength(2);
    for (const status of statuses) {
      expect(status.previousElementSibling).toHaveClass("after:content-(--issue-identifier-sample)");
    }
  });

  it.each([32, 36, 48])("reserves token-sized rows before restoring scroll and hands %ipx rows to Virtuoso", (height) => {
    // jsdom has no layout engine or Tailwind compiler. Supply the resolved
    // row height, but inspect the real seed DOM at the restoration boundary.
    const styles = document.createElement("style");
    styles.textContent = `[class~="group/row"] { height: ${height}px; }`;
    document.head.append(styles);
    const issues = Array.from({ length: 100 }, (_, index) => ({
      ...ISSUES[0]!, id: `issue-${index}`, identifier: `MUL-${index}`, position: index,
    }));
    let seedRows = 0;
    let spacerHeight: string | undefined;
    const get = vi.fn(() => {
      const scroller = document.querySelector('[data-tab-scroll-root="list"]')!;
      seedRows = scroller.querySelectorAll('[class~="group/row"]').length;
      spacerHeight = scroller.querySelector<HTMLElement>('div[aria-hidden="true"][style*="height"]')?.style.height;
      return { top: 2400, height: 600 };
    });
    try {
      renderListView(issues, ["todo"], vi.fn(), [], { get });
      expect(get).toHaveBeenCalledWith("list");
      expect(seedRows).toBe(30);
      expect(spacerHeight).toBe("calc(70 * var(--issue-row-height))");
      const list = screen.getByTestId("virtuoso-mock");
      expect(list).toHaveAttribute("data-estimated-height", String(height));
      // The virtualizer's transient 30-row window cannot shrink the scroller.
      expect(list.style.minHeight).toBe("calc(100 * var(--issue-row-height))");
    } finally {
      styles.remove();
    }
  });

  it("explains why same-status reordering is ignored under an automatic sort", () => {
    mockViewState.sortBy = "created_at";
    renderListView();

    act(() => {
      lastOnDragStart({ active: { id: "issue-1" } });
      lastOnDragEnd({
        active: { id: "issue-1" },
        over: { id: "issue-2" },
      });
    });

    expect(mockToastInfo).toHaveBeenCalledWith(
      "Switch to Manual ordering to rearrange issues within a column.",
      { id: "issue-manual-reorder-hint" },
    );
  });

  it("collapses a status group when its header is clicked", async () => {
    const user = userEvent.setup();
    renderListView();

    const panel = document.querySelector("[data-slot='accordion-panel']");
    expect(panel?.className).toContain("transition-[height,opacity]");
    expect(panel?.className).toContain("duration-200");
    expect(panel?.className).toContain("data-ending-style:duration-150");

    const trigger = screen.getByRole("button", { expanded: true });
    await user.click(trigger);

    expect(mockViewState.listCollapsedStatuses).toEqual(["todo"]);
  });

  it("animates large virtualized status groups with a viewport-sized curtain height so tall viewports never jump on settle", () => {
    const origClientHeight = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      "clientHeight",
    );
    Object.defineProperty(HTMLElement.prototype, "clientHeight", {
      configurable: true,
      get() {
        return this.getAttribute?.("data-tab-scroll-root") === "list" ? 940 : 0;
      },
    });
    try {
      const manyIssues = Array.from({ length: 50 }, (_, index) => ({
        ...ISSUES[0]!,
        id: `issue-virt-${index}`,
        identifier: `MUL-${index + 100}`,
        position: index,
      }));
      const view = renderListView(manyIssues, ["todo"], vi.fn(), [], { get: () => undefined }, undefined, false, {
        todo: { ...emptyPage, total: 50 },
      } as unknown as IssueStatusPagination);

      const getPanel = () => document.querySelector<HTMLElement>("[data-slot='accordion-panel']");
      expect(getPanel()?.style.getPropertyValue("--accordion-panel-max-height")).toBe("");
      mockViewState.listCollapsedStatuses = ["todo"];
      view.refresh();
      mockViewState.listCollapsedStatuses = [];
      view.refresh();
      const panel = getPanel();
      expect(panel).not.toBeNull();
      expect(panel?.className).toContain("transition-[height,opacity]");
      expect(panel?.className).toContain(
        "h-[min(var(--accordion-panel-height),var(--accordion-panel-max-height))]",
      );
      // 940px visible scroll container at 36px rows => ceil(940/36) + 1 = 28 rows = 1008px (> 940px).
      expect(panel?.style.getPropertyValue("--accordion-panel-max-height")).toBe("1008px");
    } finally {
      if (origClientHeight) {
        Object.defineProperty(HTMLElement.prototype, "clientHeight", origClientHeight);
      } else {
        delete (HTMLElement.prototype as { clientHeight?: unknown }).clientHeight;
      }
    }
  });

  it("keeps collapsed non-empty groups visible in compact mode even when their rows are unloaded (MUL-11612)", async () => {
    const user = userEvent.setup();
    mockViewState.listCollapsedStatuses = ["todo"];
    const { container } = renderListView(
      [],
      ["backlog", "todo", "cancelled"],
      vi.fn(),
      [],
      { get: () => undefined },
      undefined,
      true,
    );

    // `backlog` has total 0 so compact mode hides it; `todo` (collapsed, 0 loaded rows,
    // total 2) and `cancelled` (total 1) stay rendered by server facet totals.
    const headers = Array.from(
      container.querySelectorAll<HTMLElement>('[data-slot="issue-group-header"]'),
    ).map((el) => el.dataset.status);
    expect(headers).toEqual(["todo", "cancelled"]);

    // Clicking the collapsed `todo` header expands it without toggling hidden `backlog`.
    const todoTrigger = container.querySelector<HTMLButtonElement>(
      '[data-status="todo"] button[aria-expanded]',
    );
    expect(todoTrigger).toHaveAttribute("aria-expanded", "false");
    await user.click(todoTrigger!);
    expect(mockViewState.listCollapsedStatuses).toEqual([]);
  });

  it("still collapses after a drag is cancelled instead of dropped", async () => {
    const user = userEvent.setup();
    renderListView();

    // dnd-kit fires onDragCancel — never onDragEnd — when the browser aborts
    // an active pointer drag. On touch that happens on every scroll gesture
    // that starts on a row: the drag activates past the 5px threshold, then
    // the browser takes the gesture over and fires pointercancel. A cancel
    // that leaves the drag lock engaged makes the header's collapse toggle a
    // permanent no-op (MUL-6240).
    expect(lastOnDragCancel).toBeTypeOf("function");
    act(() => {
      lastOnDragStart({ active: { id: "issue-1" } });
      lastOnDragCancel();
    });

    const trigger = screen.getByRole("button", { expanded: true });
    await user.click(trigger);

    expect(mockViewState.listCollapsedStatuses).toEqual(["todo"]);
  });

  it("names the header's add issue button after its tooltip", async () => {
    const user = userEvent.setup();
    const onCreateIssue = vi.fn();
    renderListView(ISSUES, ["todo"], vi.fn(), [], { get: () => undefined }, onCreateIssue);

    await user.click(screen.getByRole("button", { name: enIssues.list.add_issue_tooltip }));

    expect(onCreateIssue).toHaveBeenCalledWith({ status: "todo" });
  });

  it("backs the sticky status group header with an opaque page-canvas wrapper while keeping theme hooks on the header", () => {
    const { container } = renderListView();

    const header = container.querySelector('[data-slot="issue-group-header"]');
    expect(header).toHaveAttribute("data-mc", "issue-group-header");
    expect(header).toHaveAttribute("data-status", "todo");
    expect(header).toHaveClass("bg-issue-group-header", "rounded-issue-group-header");
    expect(header).not.toHaveClass("sticky");
    expect(header?.parentElement).toHaveClass("sticky", "top-0", "z-10", "bg-page-canvas");
  });

  it.each([
    { label: "draggable", onMoveIssue: vi.fn() },
    { label: "read-only", onMoveIssue: undefined },
  ])("reserves vertical scrollbar gutter without blocking horizontal scroll in $label mode", ({ onMoveIssue }) => {
    const { container } = renderListView(ISSUES, ["todo"], onMoveIssue);

    const scroller = container.querySelector<HTMLElement>('[data-tab-scroll-root="list"]');
    expect(scroller).toHaveClass("overflow-y-auto", "scrollbar-gutter-panel");
    expect(scroller).not.toHaveClass("overflow-x-hidden");
  });

  it.each([
    { label: "draggable", onMoveIssue: vi.fn() },
    { label: "read-only", onMoveIssue: undefined },
  ])("reserves stable scrollbar gutter in compact $label mode to prevent horizontal shift on expand (MUL-11745)", ({ onMoveIssue }) => {
    const { container } = renderListView(
      ISSUES,
      ["todo"],
      onMoveIssue,
      [],
      { get: () => undefined },
      undefined,
      true,
    );

    const scroller = container.querySelector<HTMLElement>('[data-tab-scroll-root="list"]');
    expect(scroller).toHaveClass("overflow-y-auto", "[scrollbar-gutter:stable]");
    expect(scroller).not.toHaveClass("overflow-x-hidden");
  });

  it("renders per-section row skeletons instead of an empty state while an expanded non-empty branch is loading (MUL-11745)", () => {
    const loadingPagination = {
      ...PAGINATION,
      done: { ...emptyPage, total: 6, isLoading: true, isFetching: true },
    } as unknown as IssueStatusPagination;

    const { container } = renderListView(
      [],
      ["done"],
      vi.fn(),
      [],
      { get: () => undefined },
      undefined,
      true,
      loadingPagination,
    );

    const loading = container.querySelector('[data-slot="issue-group-loading"]');
    expect(loading).not.toBeNull();
    expect(loading?.children).toHaveLength(6);
    expect(screen.queryByText(enIssues.list.empty_status)).not.toBeInTheDocument();
  });

  it("caps per-section loading skeletons for very large status groups", () => {
    const loadingPagination = {
      ...PAGINATION,
      done: { ...emptyPage, total: 120, isLoading: true, isFetching: true },
    } as unknown as IssueStatusPagination;

    const { container } = renderListView(
      [],
      ["done"],
      vi.fn(),
      [],
      { get: () => undefined },
      undefined,
      false,
      loadingPagination,
    );

    const loading = container.querySelector('[data-slot="issue-group-loading"]');
    expect(loading).not.toBeNull();
    expect(loading?.children).toHaveLength(10);
  });

  it("renders small groups directly without Virtuoso to avoid first-frame paddingBottom overshoot", () => {
    renderListView(ISSUES, ["todo"]);

    expect(screen.queryByTestId("virtuoso-mock")).not.toBeInTheDocument();
    expect(screen.getByText("First todo issue")).toBeInTheDocument();
    expect(screen.getByText("Second todo issue")).toBeInTheDocument();
  });
});

// Custom statuses remain visible in independent sections.
describe("ListView custom statuses", () => {
  it.each([false, true])("only allows dropping into an active custom status (archived=%s)", (archived) => {
    const onMove = vi.fn();
    const status = {
      key: "awaiting_response", name: "Awaiting Response", category: "started",
      is_system: false, archived_at: archived ? "2026-01-01" : null,
    } as IssueStatusEntry;
    mockViewState.sortBy = "position";
    mockViewState.listCollapsedStatuses = [];
    renderListView(ISSUES, ["todo", "awaiting_response"], onMove, [status]);
    act(() => lastOnDragStart({ active: { id: "issue-1" } }));
    act(() => lastOnDragOver({
      active: { id: "issue-1" },
      over: { id: "status:awaiting_response" },
    }));
    act(() => lastOnDragEnd({
      active: { id: "issue-1" },
      over: { id: "status:awaiting_response" },
    }));
    if (archived) expect(onMove).not.toHaveBeenCalled();
    else expect(onMove).toHaveBeenCalledWith("issue-1", expect.objectContaining({ status: "awaiting_response" }), expect.any(Function));
  });

  it("renders a custom-status issue in its own status section", () => {
    const custom = {
      ...ISSUES[0]!,
      id: "issue-custom",
      identifier: "MUL-3",
      title: "Waiting on the reporter",
      status: "awaiting_response",
      status_category: "started",
    } as Issue;

    renderListView([custom], ["awaiting_response"]);

    expect(screen.getByText("Waiting on the reporter")).toBeInTheDocument();
  });
});

describe("ListView live motion transitions", () => {
  function installMockWaapi() {
    const calls: Array<{
      slot: string | null;
      text: string;
      rowCountAtStart: number;
      keyframes: Keyframe[];
      finish: () => void;
    }> = [];
    const origAnimate = HTMLElement.prototype.animate;
    const origRect = HTMLElement.prototype.getBoundingClientRect;

    HTMLElement.prototype.getBoundingClientRect = function () {
      const slot = this.getAttribute("data-slot");
      let height = 36;
      if (slot === "animated-status-group") {
        const rows = this.querySelectorAll('[data-slot="issue-list-row"]').length;
        height = 40 + (rows > 0 ? rows * 36 : 64);
      } else if (slot === "animated-list-row") {
        height = this.querySelector('[data-slot="issue-list-row"]') ? 36 : 64;
      }
      return {
        x: 0,
        y: 0,
        top: 0,
        left: 0,
        right: 300,
        bottom: height,
        width: 300,
        height,
        toJSON: () => {},
      } as DOMRect;
    };

    HTMLElement.prototype.animate = function (keyframes) {
      const kf = Array.isArray(keyframes) ? (keyframes as Keyframe[]) : [];
      const anim: Partial<Animation> = {
        startTime: 0,
        onfinish: null,
        cancel: vi.fn(),
      };
      calls.push({
        slot: this.getAttribute("data-slot"),
        text: this.textContent ?? "",
        rowCountAtStart: this.querySelectorAll('[data-slot="issue-list-row"]').length,
        keyframes: kf,
        finish: () => {
          (anim.onfinish as ((ev?: unknown) => void) | null)?.();
        },
      });
      return anim as Animation;
    };

    return {
      calls,
      restore: () => {
        HTMLElement.prototype.animate = origAnimate;
        HTMLElement.prototype.getBoundingClientRect = origRect;
      },
    };
  }

  function renderTrackedListView(props: {
    issues: Issue[];
    visibleStatuses: IssueStatus[];
    statusPagination: IssueStatusPagination;
    compact?: boolean;
    querySignature?: string;
    isRefreshing?: boolean;
  }) {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    });
    queryClient.setQueryData(issueStatusKeys.list("ws-1"), { statuses: [] });
    const ui = (p: typeof props) => (
      <QueryClientProvider client={queryClient}>
        <I18nProvider resources={TEST_RESOURCES} locale="en">
          <IssueContextMenuProvider>
            <ScrollRestorationProvider adapter={{ get: () => undefined }}>
              <ListView
                issues={p.issues}
                visibleStatuses={p.visibleStatuses}
                statusPagination={p.statusPagination}
                compact={p.compact}
                querySignature={p.querySignature}
                isRefreshing={p.isRefreshing}
                onMoveIssue={vi.fn()}
              />
            </ScrollRestorationProvider>
          </IssueContextMenuProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    const view = render(ui(props));
    return {
      ...view,
      update: (next: typeof props) => view.rerender(ui(next)),
    };
  }

  beforeEach(() => {
    mockViewState.listGrouping = "status";
    mockViewState.sortBy = "position";
    mockViewState.sortDirection = "asc";
    mockViewState.listCollapsedStatuses = [];
    mockViewState.cardProperties = { priority: true };
  });

  it("mounts a compact 0->1 group with its first row immediately and measures actual row height instead of an empty placeholder", () => {
    const waapi = installMockWaapi();
    try {
      const onlyIssue = ISSUES[0]!;
      const view = renderTrackedListView({
        compact: true,
        visibleStatuses: ["todo", "in_progress"],
        issues: [onlyIssue],
        statusPagination: {
          todo: { ...emptyPage, total: 1, loaded: 1 },
          in_progress: { ...emptyPage, total: 0, loaded: 0 },
        } as unknown as IssueStatusPagination,
      });

      expect(screen.getByText("First todo issue")).toBeInTheDocument();
      expect(screen.queryByText(enIssues.list.empty_status)).not.toBeInTheDocument();

      const movedIssue = { ...onlyIssue, status: "in_progress" as IssueStatus };
      view.update({
        compact: true,
        visibleStatuses: ["todo", "in_progress"],
        issues: [movedIssue],
        statusPagination: {
          todo: { ...emptyPage, total: 0, loaded: 0 },
          in_progress: { ...emptyPage, total: 1, loaded: 1 },
        } as unknown as IssueStatusPagination,
      });

      // Compact 0->1 group must never flash "No issues in this status" on mount.
      expect(screen.queryByText(enIssues.list.empty_status)).not.toBeInTheDocument();

      const groupEnter = waapi.calls.find(
        (c) =>
          c.slot === "animated-status-group" &&
          c.keyframes[0]?.height === "0px",
      );
      expect(groupEnter).toBeDefined();
      expect(groupEnter!.rowCountAtStart).toBe(1);
      // 40px header + 36px first row = 76px (not 40px + 64px empty placeholder).
      expect(groupEnter!.keyframes[1]?.height).toBe("76px");

      const groupExit = waapi.calls.find(
        (c) =>
          c.slot === "animated-status-group" &&
          c.keyframes[1]?.height === "0px",
      );
      expect(groupExit).toBeDefined();
      expect(groupExit!.rowCountAtStart).toBe(1);
    } finally {
      waapi.restore();
    }
  });

  it("preserves the last leaving row's exit transition alongside empty-state entry in non-compact lists", () => {
    const waapi = installMockWaapi();
    try {
      const onlyIssue = ISSUES[0]!;
      const view = renderTrackedListView({
        compact: false,
        visibleStatuses: ["todo", "in_progress"],
        issues: [onlyIssue],
        statusPagination: {
          todo: { ...emptyPage, total: 1, loaded: 1 },
          in_progress: { ...emptyPage, total: 0, loaded: 0 },
        } as unknown as IssueStatusPagination,
      });

      waapi.calls.length = 0;

      const movedIssue = { ...onlyIssue, status: "in_progress" as IssueStatus };
      view.update({
        compact: false,
        visibleStatuses: ["todo", "in_progress"],
        issues: [movedIssue],
        statusPagination: {
          todo: { ...emptyPage, total: 0, loaded: 0 },
          in_progress: { ...emptyPage, total: 1, loaded: 1 },
        } as unknown as IssueStatusPagination,
      });

      // The last row leaving `todo` remains mounted as an exiting animated row
      // (with its exit WAAPI tween running) instead of snapping out immediately.
      const rowExit = waapi.calls.find(
        (c) =>
          c.slot === "animated-list-row" &&
          c.rowCountAtStart === 1 &&
          c.keyframes[0]?.height === "36px" &&
          c.keyframes[1]?.height === "0px",
      );
      expect(rowExit).toBeDefined();

      // And the empty-state placeholder inside `todo` animates in smoothly.
      const emptyEnter = waapi.calls.find(
        (c) =>
          c.slot === "animated-list-row" &&
          c.rowCountAtStart === 0 &&
          c.keyframes[0]?.height === "0px" &&
          c.keyframes[1]?.height === "64px",
      );
      expect(emptyEnter).toBeDefined();

      // Meanwhile `in_progress` collapses its empty placeholder and expands the new row.
      const emptyExit = waapi.calls.find(
        (c) =>
          c.slot === "animated-list-row" &&
          c.rowCountAtStart === 0 &&
          c.keyframes[0]?.height === "64px" &&
          c.keyframes[1]?.height === "0px",
      );
      expect(emptyExit).toBeDefined();

      const rowEnter = waapi.calls.find(
        (c) =>
          c.slot === "animated-list-row" &&
          c.rowCountAtStart === 1 &&
          c.keyframes[0]?.height === "0px" &&
          c.keyframes[1]?.height === "36px",
      );
      expect(rowEnter).toBeDefined();

      // Completing exits cleanly removes the exiting wrappers.
      act(() => {
        for (const call of waapi.calls) call.finish();
      });
      expect(
        view.container.querySelectorAll('[data-exiting="true"]'),
      ).toHaveLength(0);
    } finally {
      waapi.restore();
    }
  });

  it("stays completely silent when switching to a cached filter result with no loading state", () => {
    const waapi = installMockWaapi();
    try {
      const issueA = ISSUES[0]!;
      const issueB = ISSUES[1]!;
      const issueC = {
        ...ISSUES[0]!,
        id: "issue-3",
        identifier: "MUL-3",
        title: "Live arrival under filter B",
        position: 3,
      } as Issue;

      const view = renderTrackedListView({
        compact: false,
        querySignature: "filter-a",
        isRefreshing: false,
        visibleStatuses: ["todo"],
        issues: [issueA],
        statusPagination: {
          todo: { ...emptyPage, total: 1, loaded: 1 },
        } as unknown as IssueStatusPagination,
      });

      waapi.calls.length = 0;

      // Switch querySignature AND issues simultaneously (cached result B, no loading).
      view.update({
        compact: false,
        querySignature: "filter-b",
        isRefreshing: false,
        visibleStatuses: ["todo"],
        issues: [issueB],
        statusPagination: {
          todo: { ...emptyPage, total: 1, loaded: 1 },
        } as unknown as IssueStatusPagination,
      });

      expect(screen.getByText("Second todo issue")).toBeInTheDocument();
      expect(
        view.container.querySelectorAll('[data-slot="issue-row-arrival-highlight"]'),
      ).toHaveLength(0);
      expect(
        waapi.calls.filter((c) => c.slot === "animated-list-row"),
      ).toHaveLength(0);

      // A real live insert after settling on filter B still animates and highlights.
      view.update({
        compact: false,
        querySignature: "filter-b",
        isRefreshing: false,
        visibleStatuses: ["todo"],
        issues: [issueB, issueC],
        statusPagination: {
          todo: { ...emptyPage, total: 2, loaded: 2 },
        } as unknown as IssueStatusPagination,
      });

      expect(
        view.container.querySelectorAll('[data-slot="issue-row-arrival-highlight"]'),
      ).toHaveLength(1);
      expect(
        waapi.calls.some(
          (c) =>
            c.slot === "animated-list-row" &&
            c.keyframes[0]?.height === "0px" &&
            c.keyframes[1]?.height === "36px",
        ),
      ).toBe(true);
    } finally {
      waapi.restore();
    }
  });
});

describe("ListView vertical status ordering and header polish (MUL-11896)", () => {
  beforeEach(() => {
    useIssueSelectionStore.getState().clear();
    mockViewState.sortBy = "position";
    mockViewState.sortDirection = "asc";
    mockViewState.listCollapsedStatuses = [];
    mockViewState.cardProperties = { priority: true, assignee: true };
  });

  it("orders started and unstarted groups actionability-first while keeping done and closed at the bottom", () => {
    const customStatuses = [
      { key: "backlog", name: "Backlog", category: "unstarted", position: 1, is_system: true },
      { key: "todo", name: "Todo", category: "unstarted", position: 2, is_system: true },
      { key: "in_progress", name: "In Progress", category: "started", position: 1, is_system: true },
      { key: "in_review", name: "In Review", category: "started", position: 2, is_system: true },
      { key: "awaiting_decision", name: "Awaiting Decision", category: "started", position: 3, is_system: false },
      { key: "done", name: "Done", category: "done", position: 1, is_system: true },
      { key: "cancelled", name: "Cancelled", category: "closed", position: 1, is_system: true },
    ] as IssueStatusEntry[];

    const { container } = renderListView(
      [],
      ["backlog", "todo", "in_progress", "in_review", "awaiting_decision", "done", "cancelled"],
      vi.fn(),
      customStatuses,
    );

    const headers = Array.from(
      container.querySelectorAll<HTMLElement>('[data-slot="issue-group-header"]'),
    ).map((el) => el.dataset.status);

    expect(headers).toEqual([
      "awaiting_decision",
      "in_review",
      "in_progress",
      "todo",
      "backlog",
      "done",
      "cancelled",
    ]);
  });

  it("renders no group header checkbox and keeps themed group headers in compact mode", () => {
    const { container } = renderListView(
      ISSUES,
      ["todo", "in_progress"],
      vi.fn(),
      [],
      { get: () => undefined },
      vi.fn(),
      false,
      {
        todo: { ...emptyPage, total: 2, loaded: 2 },
        in_progress: { ...emptyPage, total: 0, loaded: 0 },
      } as unknown as IssueStatusPagination,
    );

    const todoHeader = container.querySelector('[data-slot="issue-group-header"][data-status="todo"]');
    const emptyHeader = container.querySelector('[data-slot="issue-group-header"][data-status="in_progress"]');

    expect(todoHeader?.querySelector('[data-slot="checkbox"]')).toBeNull();
    expect(emptyHeader?.querySelector('[data-slot="checkbox"]')).toBeNull();
    expect(todoHeader?.querySelector('[data-slot="issue-group-caret"]')).not.toBeNull();

    // Compact mode uses the same inset themed group header styling.
    const compactView = renderListView(
      ISSUES,
      ["todo"],
      vi.fn(),
      [],
      { get: () => undefined },
      vi.fn(),
      true,
      { todo: { ...emptyPage, total: 2, loaded: 2 } } as unknown as IssueStatusPagination,
    );
    const compactHeader = compactView.container.querySelector('[data-slot="issue-group-header"]');
    expect(compactHeader).toHaveClass("rounded-issue-group-header", "bg-issue-group-header");
    expect(compactHeader?.querySelector('[data-slot="checkbox"]')).toBeNull();
  });

  it.each([false, true])(
    "always toggles collapse and expand when clicking the disclosure caret without selecting issues (compact=%s)",
    async (compact) => {
      const user = userEvent.setup();
      // Start collapsed: clicking the caret itself must expand the group.
      mockViewState.listCollapsedStatuses = ["todo"];
      const collapsedView = renderListView(
        [],
        ["todo"],
        vi.fn(),
        [],
        { get: () => undefined },
        vi.fn(),
        compact,
        { todo: { ...emptyPage, total: 2, loaded: 0 } } as unknown as IssueStatusPagination,
      );

      const collapsedCaret = collapsedView.container.querySelector<SVGElement>(
        '[data-status="todo"] [data-slot="issue-group-caret"]',
      );
      expect(collapsedCaret).not.toBeNull();
      expect(collapsedCaret?.closest('button[aria-expanded="false"]')).not.toBeNull();
      await user.click(collapsedCaret!);
      expect(mockViewState.listCollapsedStatuses).toEqual([]);
      collapsedView.unmount();

      // Expanded with rows: hovering and clicking the caret always collapses
      // the group, and per-row checkboxes remain independently selectable.
      mockViewState.listCollapsedStatuses = [];
      const expandedView = renderListView(
        ISSUES,
        ["todo"],
        vi.fn(),
        [],
        { get: () => undefined },
        vi.fn(),
        compact,
        { todo: { ...emptyPage, total: 2, loaded: 2 } } as unknown as IssueStatusPagination,
      );

      const rowCheckboxes = expandedView.container.querySelectorAll<HTMLElement>(
        '[data-slot="issue-list-row"] [data-slot="checkbox"]',
      );
      expect(rowCheckboxes).toHaveLength(2);
      await user.click(rowCheckboxes[0]!);
      expect(
        expandedView.container.querySelectorAll('[data-slot="issue-list-row"][data-selected="true"]'),
      ).toHaveLength(1);

      const header = expandedView.container.querySelector<HTMLElement>(
        '[data-slot="issue-group-header"][data-status="todo"]',
      );
      expect(header?.querySelector('[data-slot="checkbox"]')).toBeNull();
      const expandedCaret = header?.querySelector<SVGElement>('[data-slot="issue-group-caret"]');
      expect(expandedCaret).not.toBeNull();
      expect(expandedCaret?.closest('button[aria-expanded="true"]')).not.toBeNull();

      await user.hover(header!);
      await user.click(expandedCaret!);
      expect(mockViewState.listCollapsedStatuses).toEqual(["todo"]);
      expect(
        expandedView.container.querySelectorAll('[data-slot="issue-list-row"][data-selected="true"]'),
      ).toHaveLength(1);
    },
  );

  it("renders a flat list without status headers or drag handlers when listGrouping is none", () => {
    lastOnDragStart = null;
    mockViewState.listGrouping = "none";
    mockViewState.sortBy = "updated_at";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const flatIssues: Issue[] = [
      { ...ISSUES[0]!, id: "i-1", identifier: "MUL-1", title: "In progress item", status: "in_progress" },
      { ...ISSUES[1]!, id: "i-2", identifier: "MUL-2", title: "Todo item", status: "todo" },
    ];
    const onLoadMore = vi.fn();
    const { container } = render(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <IssueContextMenuProvider>
            <ScrollRestorationProvider adapter={{ get: () => undefined }}>
              <ListView
                issues={flatIssues}
                visibleStatuses={["in_progress", "todo"]}
                flatPagination={{
                  total: 3,
                  loaded: 2,
                  hasMore: true,
                  isLoading: false,
                  isFetching: false,
                  isError: false,
                  loadMore: onLoadMore,
                  retry: vi.fn(),
                }}
                onMoveIssue={vi.fn()}
              />
            </ScrollRestorationProvider>
          </IssueContextMenuProvider>
        </I18nProvider>
      </QueryClientProvider>,
    );

    expect(container.querySelector('[data-slot="issue-flat-list"]')).not.toBeNull();
    expect(container.querySelector('[data-slot="issue-group-header"]')).toBeNull();
    expect(screen.getByText("In progress item")).toBeInTheDocument();
    expect(screen.getByText("Todo item")).toBeInTheDocument();
    const rows = container.querySelectorAll('[data-slot="issue-list-row"]');
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveAttribute("data-parity", "even");
    expect(rows[1]).toHaveAttribute("data-parity", "odd");
    expect(lastOnDragStart).toBeNull();
  });

  it("renders flat error retry footer when flatPagination fails with zero rows", () => {
    mockViewState.listGrouping = "none";
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const onRetry = vi.fn();
    render(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <IssueContextMenuProvider>
            <ScrollRestorationProvider adapter={{ get: () => undefined }}>
              <ListView
                issues={[]}
                visibleStatuses={["todo"]}
                flatPagination={{
                  total: 0,
                  loaded: 0,
                  hasMore: false,
                  isLoading: false,
                  isFetching: false,
                  isError: true,
                  loadMore: vi.fn(),
                  retry: onRetry,
                }}
              />
            </ScrollRestorationProvider>
          </IssueContextMenuProvider>
        </I18nProvider>
      </QueryClientProvider>,
    );

    const retryButton = screen.getByRole("button", { name: /Retry/i });
    fireEvent.click(retryButton);
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});
