import type { ReactElement } from "react";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import type { AgentTask, AppRequest, InboxItem, IssueWaitingSummaryRow } from "@multica/core/types";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { AppShellProvider } from "../../layout/app-shell-context";
import { CollapsedNavTrigger } from "../../layout/page-header";
import { useInboxFilterStore } from "@multica/core/inbox/filter-store";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import { useCommandBarContextStore } from "@multica/core/command-bar";
import { InboxPage } from "./inbox-page";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));


// The page runs two queries — the active list and the archived one. They are
// told apart by the queryKey their options carry, so each test can stock the
// two lists independently.
const listData: {
  active: InboxItem[];
  archived: InboxItem[];
  lookup?: InboxItem[];
  tasks: AgentTask[];
  subscribed: string[];
  waiting: IssueWaitingSummaryRow[];
  pendingAppRequests: AppRequest[];
  v1Prefs?: Record<string, unknown>;
  tasksLoading?: boolean;
  subscribedLoading?: boolean;
  waitingLoading?: boolean;
  waitingFailed?: boolean;
} = {
  active: [],
  archived: [],
  tasks: [],
  subscribed: [],
  waiting: [],
  pendingAppRequests: [],
};

const NO_SNOOZED: never[] = [];
// React Query keeps the catalog and refetch stable between renders.
const statusQuery = { data: [], refetch: vi.fn(), isError: false, isLoading: false };
const queryCalls: Array<{ queryKey: readonly unknown[]; enabled?: boolean }> = [];
const lookupState = { isLoading: false, isError: false, refetch: vi.fn() };
// The active list as a read that failed before anything loaded, and is
// possibly being tried again.
const activeFailure = { failed: false, retrying: false, refetch: vi.fn() };
const queryClient = vi.hoisted(() => {
  // The sidebar document a collapse toggle builds on: loaded, never saved.
  const sidebarQuery = { state: { status: "success", data: undefined, dataUpdatedAt: 0 } };
  return {
    setQueryData: vi.fn(),
    getQueryData: vi.fn(),
    getQueryCache: () => ({ find: () => sidebarQuery }),
  };
});
vi.mock("@tanstack/react-query", () => ({
  // A preference save compares the old and new documents with it.
  hashKey: (key: unknown) => JSON.stringify(key),
  queryOptions: (options: unknown) => options,
  useQueryClient: () => queryClient,
  useMutation: () => ({ mutate: vi.fn(), mutateAsync: vi.fn(async () => undefined) }),
  useQuery: (options: { queryKey: readonly unknown[]; enabled?: boolean }) => {
    queryCalls.push(options);
    if (options.queryKey.includes("issue-statuses")) return statusQuery;
    return ({
    data: options.queryKey.includes("archived")
      ? { items: listData.lookup ?? listData.archived, hasMore: false, nextCursor: null }
      : options.queryKey.includes("issue-view-prefs")
        ? {
            scope_type: "v1_sidebar",
            scope_id: null,
            prefs: listData.v1Prefs ?? {},
            updated_at: listData.v1Prefs ? "2026-12-23T00:00:00Z" : "",
          }
      : options.queryKey.includes("agent-task-snapshot") ? listData.tasks
      : options.queryKey.includes("issue-subscribed") ? listData.subscribed
      : options.queryKey.includes("issue-waiting-summaries") ? listData.waiting
      : options.queryKey.includes("connected-apps") ? listData.pendingAppRequests
      : options.queryKey.includes("working-agents") ? []
      : options.queryKey.includes("snoozed") ? NO_SNOOZED
      : options.queryKey[0] === "inbox" ? listData.active
      : undefined,
    isLoading:
      (options.queryKey.includes("agent-task-snapshot") && !!listData.tasksLoading) ||
      (options.queryKey.includes("issue-subscribed") && !!listData.subscribedLoading) ||
      (options.queryKey.includes("issue-waiting-summaries") && !!listData.waitingLoading),
    isError: false,
    refetch: vi.fn(),
    ...(options.queryKey.includes("lookup") ? lookupState : {}),
    ...(options.queryKey.includes("issue-waiting-summaries") && listData.waitingFailed
      ? { data: undefined, isError: true, isFetching: false, errorUpdateCount: 1 }
      : {}),
    ...(options.queryKey.at(-1) === "list" && activeFailure.failed
      ? activeFailure.retrying
        ? { data: undefined, isError: false, isLoading: true, isFetching: true, errorUpdateCount: 1, refetch: activeFailure.refetch }
        : { data: undefined, isError: true, isFetching: false, errorUpdateCount: 1, refetch: activeFailure.refetch }
      : {}),
  }); },
  useInfiniteQuery: (options: { queryKey: readonly unknown[]; enabled?: boolean }) => {
    queryCalls.push(options);
    return ({
    data: { pages: [{ items: listData.archived, hasMore: false, nextCursor: null }] },
    isLoading: false, isError: false, hasNextPage: false,
    isFetchingNextPage: false, isFetchNextPageError: false,
    fetchNextPage: vi.fn(), refetch: vi.fn(),
  }); },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

const permission = vi.hoisted(() => ({ guest: false }));
vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => permission.guest,
  useCurrentMember: () => ({ role: "member" }),
}));

vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));

vi.mock("@multica/core/paths", () => ({
  spaceForPath: () => "work",
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useCurrentWorkspace: () => ({ id: "workspace-1", slug: "acme" }),
  useWorkspaceSlug: () => "acme",
  paths: {
    workspace: (slug: string) => ({
      issueDetail: (ref: string) => `/${slug}/issues/${ref}`,
    }),
  },
  useWorkspacePaths: () => ({
    inbox: () => "/acme/inbox",
    issues: () => "/acme/issues",
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));

const modalState: { modal: string | null; open: ReturnType<typeof vi.fn> } = {
  modal: null,
  open: vi.fn(),
};
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => modalState },
}));

vi.mock("@multica/core/issues/stores/draft-store", () => ({
  useIssueDraftStore: { getState: () => ({ setDraft: vi.fn() }) },
}));

vi.mock("@multica/core/inbox/queries", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/inbox/queries")>(
    "@multica/core/inbox/queries",
  );
  return {
    inboxListOptions: () => ({ queryKey: ["inbox", "workspace-1", "list"] }),
    archivedInboxPagesOptions: () => ({ queryKey: ["inbox", "workspace-1", "archived", "pages"] }),
    archivedInboxLookupOptions: () => ({ queryKey: ["inbox", "workspace-1", "archived", "lookup"] }),
    snoozedInboxOptions: () => ({ queryKey: ["inbox", "workspace-1", "snoozed"] }),
    deduplicateInboxItems: actual.deduplicateInboxItems,
    deduplicateArchivedInboxItems: actual.deduplicateArchivedInboxItems,
    useInboxUnreadCount: () => 2,
    isInboxRowKnownRead: () => false,
    findSnoozedInboxIssue: (rows: Array<{ issue_id: string }> | undefined, issueId: string | null) =>
      rows?.find((row) => row.issue_id === issueId),
  };
});

// Stable spies: the auto-mark-read effect keys on the mutate identity, so a
// fresh `vi.fn()` per render would make the effect's deps churn.
const markReadMutate = vi.fn();
const markUnreadMutate = vi.fn();
const archiveMutate = vi.fn();
const unarchiveMutate = vi.fn();
const retrySourceContextMutateAsync = vi.fn();

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

vi.mock("../../issues/components/issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: () => <span data-testid="working-activity-indicator" />,
}));

vi.mock("@multica/core/inbox/mutations", () => {
  const mutation = () => ({ mutate: vi.fn(), mutateAsync: vi.fn(() => Promise.resolve()) });
  // The shared archive handlers await the request; settle it through the spy's callbacks.
  const settled = (spy: typeof archiveMutate) => (id: string) =>
    new Promise<void>((resolve, reject) => spy(id, { onSuccess: resolve, onError: reject }));
  return {
    useMarkInboxRead: () => ({ mutate: markReadMutate }),
    useMarkInboxUnread: () => ({ mutate: markUnreadMutate }),
    useArchiveInbox: () => ({ mutate: archiveMutate, mutateAsync: settled(archiveMutate) }),
    useUnarchiveInbox: () => ({
      mutate: unarchiveMutate,
      mutateAsync: (id: string) => new Promise((resolve, reject) => unarchiveMutate(id, {
        onSuccess: (result = { archived: false, count: 1 }) => resolve(result),
        onError: reject,
      })),
    }),
    useSnoozeInbox: mutation,
    useUnsnoozeInbox: mutation,
    cachedInboxSnoozedUntil: () => null,
    useMarkAllInboxRead: mutation,
    useArchiveAllInbox: mutation,
    useArchiveAllReadInbox: mutation,
    useArchiveCompletedInbox: mutation,
    MarkDoneUndoUnarchiveError: class MarkDoneUndoUnarchiveError extends Error {},
    useMarkDoneArchiveInbox: mutation,
    undoMarkDoneArchiveInbox: vi.fn(),
    useUnsubscribeArchiveInbox: mutation,
    undoUnsubscribeArchiveInbox: vi.fn(),
    useRetrySourceContextQuickCreate: () => ({
      mutateAsync: retrySourceContextMutateAsync,
      isPending: false,
    }),
  };
});

// Render-time capture of the props IssueDetail receives, so tests can assert
// what the page threads into it (highlight replay token) without standing up
// the real detail.
const issueDetailProps = vi.hoisted(
  () => [] as Array<Record<string, unknown>>,
);
vi.mock("../../issues/components/issue-detail", () => ({
  IssueDetail: (props: Record<string, unknown>) => {
    issueDetailProps.push(props);
    return <div data-testid="issue-detail">{String(props.issueId)}</div>;
  },
  issueHighlightMementoKey: (issueId: string) => `highlight:${issueId}`,
}));

const replace = vi.fn();
const push = vi.fn();
let searchParams = new URLSearchParams();

vi.mock("../../navigation", () => ({
  useNavigation: () => ({ searchParams, replace, push }),
  useOptionalNavigation: () => ({ searchParams, replace, push, getShareableUrl: (href: string) => href }),
  useAppOrigin: () => "https://app.multica.test",
  resolveClickIntent: () => "push",
  // Real hook: reports the detail-pane swap to the shell's progress bar.
  // Nothing here renders that bar, and the page reads nothing back from it.
  useReportNavigating: () => {},
}));

// Drive the layout from a viewport width so a test can name the device it
// cares about instead of a boolean, and the two breakpoints stay in one place.
// Phone-width by default: only there does the page keep its own list. From
// the compact breakpoint up it shows the detail of the notification picked in
// the Work panel, so desktop tests open one through the URL.
const PHONE = 390;
// iPhone Duo's inner screen: 669px wide held upright, 951px held sideways.
const FOLD_INNER_PORTRAIT = 669;
const FOLD_INNER_LANDSCAPE = 951;
const TABLET = 768;
const DESKTOP = 1440;
const layout = { width: PHONE };
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => layout.width < 768,
  useIsCompact: () => layout.width < 768,
}));
vi.mock("./inbox-list", () => ({
  InboxList: ({
    items,
    view,
    onSelect,
    emptyLabel,
    emptyAction,
  }: {
    items: InboxItem[];
    view: string;
    onSelect: (item: InboxItem) => void;
    emptyLabel?: string;
    emptyAction?: React.ReactNode;
  }) => (
    <div data-testid="list" data-view={view}>
      {items.map((i) => (
        <button key={i.id} data-testid="row" onClick={() => onSelect(i)}>
          {i.id}
        </button>
      ))}
      {items.length === 0 && emptyLabel && <p>{emptyLabel}</p>}
      {items.length === 0 && emptyAction}
    </div>
  ),
}));
vi.mock("./inbox-filter-menu", () => ({
  InboxFilterMenu: () => <button type="button">Filter inbox</button>,
}));
vi.mock("./inbox-filter-options", () => ({
  InboxFilterChipsBar: ({ filters }: { filters: { types: string[]; agent: string | null } }) => (
    <div data-testid="filter-chips" data-types={filters.types.join(",")} data-agent={filters.agent ?? ""} />
  ),
}));

// Capture the row actions the page hands the context menu, so the read/unread
// handlers can be driven without standing up Base UI's menu.
let rowActions: {
  onMarkRead: (id: string) => void;
  onMarkUnread: (id: string) => void;
  onAction: (id: string) => void;
} | null = null;
vi.mock("./inbox-context-menu", () => ({
  useInboxContextMenu: () => null,
  useInboxRowActions: () => null,
  InboxContextMenuProvider: ({
    actions,
    children,
  }: {
    actions: NonNullable<typeof rowActions>;
    children: React.ReactNode;
  }) => {
    rowActions = actions;
    return children;
  },
}));
vi.mock("./inbox-detail-label", () => ({ useTypeLabels: () => ({}) }));
vi.mock("./autopilot-quota-notice", () => ({
  AutopilotQuotaNotice: () => <h2>Autopilot allowance</h2>,
}));
const archiveAllDialogProps = vi.hoisted(() => ({ count: -1, open: false }));
vi.mock("./inbox-archive-all-dialog", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./inbox-archive-all-dialog")>();
  return {
    ...actual,
    InboxArchiveAllDialog: (props: React.ComponentProps<typeof actual.InboxArchiveAllDialog>) => {
      archiveAllDialogProps.count = props.count;
      archiveAllDialogProps.open = props.open;
      return actual.InboxArchiveAllDialog(props);
    },
  };
});
vi.mock("../../i18n", () => ({ useT: () => ({ t: () => "Inbox" }), useLocale: () => "en" }));

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "workspace-1",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue title",
    body: null,
    issue_status: null,
    issue_priority: null,
    read: true,
    archived: false,
    created_at: "2026-06-15T08:00:00Z",
    details: null,
    ...overrides,
  };
}

function reset() {
  useInboxSelectionStore.setState({
    lastResolvedKeyByWorkspace: {},
    transitionByWorkspace: {},
    heldRows: {},
    leftRowKeyByWorkspace: {},
    keptWorkingIssueKeyByWorkspace: {},
    lastClearedByWorkspace: {},
    manualUnreadIdByWorkspace: {},
  });
  archiveAllDialogProps.count = -1;
  archiveAllDialogProps.open = false;
  listData.active = [];
  listData.archived = [];
  listData.lookup = undefined;
  listData.tasks = [];
  listData.subscribed = [];
  listData.waiting = [];
  listData.pendingAppRequests = [];
  listData.tasksLoading = false;
  listData.subscribedLoading = false;
  listData.waitingLoading = false;
  listData.waitingFailed = false;
  permission.guest = false;
  lookupState.isLoading = false;
  lookupState.isError = false;
  lookupState.refetch.mockClear();
  activeFailure.failed = false;
  activeFailure.retrying = false;
  activeFailure.refetch.mockClear();
  queryCalls.length = 0;
  searchParams = new URLSearchParams();
  replace.mockClear();
  push.mockClear();
  markReadMutate.mockReset();
  markUnreadMutate.mockClear();
  archiveMutate.mockClear();
  unarchiveMutate.mockClear();
  retrySourceContextMutateAsync.mockReset();
  retrySourceContextMutateAsync.mockResolvedValue({});
  modalState.modal = null;
  vi.mocked(toast.success).mockClear();
  vi.mocked(toast.error).mockClear();
  rowActions = null;
  issueDetailProps.length = 0;
  layout.width = PHONE;
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
}

function inboxCommands() {
  const entry = useCommandBarContextStore.getState().entries.find((e) => e.context.kind === "inbox");
  if (entry?.context.kind !== "inbox") throw new Error("the Inbox registered no command bar context");
  return entry.context;
}

describe("InboxPage", () => {
  it("chooses a fresh anchor after returning to the list and reopening the same issue", () => {
    reset();
    layout.width = PHONE;
    searchParams = new URLSearchParams("issue=issue-1");
    listData.active = [
      item({ id: "n1", read: false, created_at: "2026-11-15T08:00:00Z", details: { comment_id: "c1" } }),
      item({ id: "n2", read: false, created_at: "2026-11-15T08:02:00Z", details: { comment_id: "c2" } }),
    ];
    markReadMutate.mockImplementation(() => {
      listData.active = listData.active.map((current) => ({ ...current, read: true }));
    });
    const { rerender } = render(<InboxPage />);
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c1");
    rerender(<InboxPage />);
    // Back on the list: the system back gesture, or the nav sheet's link to it.
    searchParams = new URLSearchParams();
    rerender(<InboxPage />);
    expect(screen.queryByTestId("issue-detail")).toBeNull();
    fireEvent.click(screen.getByTestId("row"));
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c2");
  });

  it("keeps the selected landing when opening the phone inbox auto-marks the issue read", () => {
    reset();
    layout.width = PHONE;
    searchParams = new URLSearchParams("issue=issue-1");
    listData.active = [
      item({ id: "n1", read: false, created_at: "2026-11-15T08:00:00Z", details: { comment_id: "c1" } }),
      item({ id: "n2", read: false, created_at: "2026-11-15T08:01:00Z", details: { comment_id: "c2" } }),
      item({ id: "n3", read: false, created_at: "2026-11-15T08:02:00Z", details: { comment_id: "c3" } }),
    ];
    markReadMutate.mockImplementation(() => {
      listData.active = listData.active.map((current) => ({ ...current, read: true }));
    });
    const { rerender } = render(<InboxPage />);
    expect(markReadMutate).toHaveBeenCalledWith("n3", expect.anything());
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c1");
    rerender(<InboxPage />);
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c1");
  });

  it("picks the landing again when the Work panel's row is clicked again", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("view=archived&issue=issue-1");
    listData.archived = [
      item({ id: "n1", archived: true, read: false, created_at: "2026-11-15T08:00:00Z", details: { comment_id: "c1" } }),
      item({ id: "n2", archived: true, read: false, created_at: "2026-11-15T08:02:00Z", details: { comment_id: "c2" } }),
    ];
    markReadMutate.mockImplementation(() => {
      listData.archived = listData.archived.map((current) => ({ ...current, read: true }));
    });
    const { rerender } = render(<InboxPage />);
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c1");
    rerender(<InboxPage />);
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c1");

    // Everything is read by now, so a fresh click opens at the newest comment.
    act(() => useInboxSelectionStore.getState().requestLanding("issue-1"));
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBe("c2");
  });

  it("keeps an archived notification open on desktop when filters change in the sidebar", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("view=archived&issue=issue-9");
    listData.archived = [item({ id: "archived-1", issue_id: "issue-9", type: "new_comment", archived: true })];
    render(<InboxPage />);
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-9");

    act(() => useInboxFilterStore.getState().toggleFilterValue("workspace-1", "type", "mention"));

    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-9");
    expect(replace).not.toHaveBeenCalled();
  });

  it("opens a notification the Work panel offered despite a type filter", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=quick-failed");
    listData.active = [item({ id: "quick-failed", issue_id: null, type: "quick_create_failed", title: "Review quick-create failure" })];
    useInboxFilterStore.getState().toggleFilterValue("workspace-1", "type", "mentions");
    render(<InboxPage />);
    expect(replace).not.toHaveBeenCalledWith("/acme/inbox");
    // A failed quick-create's heading is fixed copy, so its
    // own recovery action is what shows this notification's detail is open.
    expect(screen.getByTestId("quick-create-resubmit")).toBeInTheDocument();
  });

  it("replays the comment landing, and holds the detail's memento off, until the issue lands", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("view=archived&issue=issue-1");
    listData.archived = [item({ archived: true, details: { comment_id: "comment-1" } })];
    render(<InboxPage />);
    const firstToken = issueDetailProps.at(-1)?.highlightRequestToken;
    act(() => useInboxSelectionStore.getState().requestLanding("issue-1"));
    expect(issueDetailProps.at(-1)?.highlightRequestToken).not.toBe(firstToken);
    expect(issueDetailProps.at(-1)?.highlightRequestPending).toBe(true);

    act(() => (issueDetailProps.at(-1)?.onHighlightLanded as () => void)());
    expect(issueDetailProps.at(-1)?.highlightRequestPending).toBe(false);
  });

  // Only the phone's page lists notifications; on desktop the Work panel does.
  it.each([false, true])("enabling idle closes an already busy notification with unread pin=%s", (unreadOnly) => {
    reset();
    layout.width = PHONE;
    searchParams = new URLSearchParams("issue=busy-issue");
    listData.active = [item({ id: "busy-row", issue_id: "busy-issue", read: !unreadOnly })];
    listData.tasks = [{ id: "task-a", agent_id: "agent-1", issue_id: "busy-issue", status: "running" }] as AgentTask[];
    if (unreadOnly) useInboxFilterStore.getState().toggleUnreadOnly("workspace-1");
    markReadMutate.mockImplementation(() => {
      listData.active = listData.active.map((current) => ({ ...current, read: true }));
    });
    const { rerender } = render(<InboxPage />);
    rerender(<InboxPage />);
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("busy-issue");

    act(() => useInboxFilterStore.getState().setAgent("workspace-1", "idle"));

    expect(screen.queryByTestId("issue-detail")).toBeNull();
    expect(replace).toHaveBeenLastCalledWith("/acme/inbox");
  });

  it("enabling unread closes a read notification pinned by idle", () => {
    reset();
    layout.width = PHONE;
    searchParams = new URLSearchParams("issue=idle-issue");
    listData.active = [item({ id: "read-row", issue_id: "idle-issue", read: true })];
    useInboxFilterStore.getState().setAgent("workspace-1", "idle");
    render(<InboxPage />);
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("idle-issue");

    act(() => useInboxFilterStore.getState().toggleUnreadOnly("workspace-1"));

    expect(screen.queryByTestId("issue-detail")).toBeNull();
  });

  it("re-enabling idle evaluates current activity after disabling it", () => {
    reset();
    layout.width = PHONE;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [item({ id: "was-idle", issue_id: "issue-a", read: true })];
    useInboxFilterStore.getState().setAgent("workspace-1", "idle");
    const { rerender } = render(<InboxPage />);
    act(() => useInboxFilterStore.getState().setAgent("workspace-1", "idle"));
    listData.tasks = [{ id: "task-a", agent_id: "agent-1", issue_id: "issue-a", status: "running" }] as AgentTask[];
    rerender(<InboxPage />);
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-a");

    act(() => useInboxFilterStore.getState().setAgent("workspace-1", "idle"));

    expect(screen.queryByTestId("issue-detail")).toBeNull();
  });

  // The Work panel's Inbox section is the list from the compact breakpoint up.
  it("shows no list of its own on desktop, only a prompt until a notification is picked", () => {
    reset();
    layout.width = DESKTOP;
    listData.active = [item({ id: "inbox-a", issue_id: "issue-a" })];

    const { container } = render(<InboxPage />);

    expect(screen.queryByTestId("list")).toBeNull();
    expect(container.querySelector("[data-slot='list-column']")).toBeNull();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Inbox");
    expect(screen.queryByTestId("issue-detail")).toBeNull();
  });

  // A list that never loaded is not an empty Inbox (MUL-9635).
  it.each([
    ["a phone", PHONE],
    ["desktop", DESKTOP],
  ])("on %s, offers another try when the Inbox could not load, not an empty Inbox", (_device, width) => {
    reset();
    layout.width = width;
    activeFailure.failed = true;

    render(<InboxPage />);

    const alert = screen.getByRole("alert");
    expect(screen.queryByTestId("list")).toBeNull();
    fireEvent.click(within(alert).getByRole("button"));
    expect(activeFailure.refetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["a phone", PHONE],
    ["desktop", DESKTOP],
  ])("on %s, keeps the load error while it is tried again", (_device, width) => {
    reset();
    layout.width = width;
    activeFailure.failed = true;
    activeFailure.retrying = true;
    searchParams = new URLSearchParams("issue=issue-1");

    render(<InboxPage />);

    expect(within(screen.getByRole("alert")).getByRole("button")).toBeDisabled();
    // Still unknown, so the open notification is not sent to its issue page.
    expect(replace).not.toHaveBeenCalled();
  });

  // Every tab lists in the Work panel's Inbox section.
  it("shows no list of its own on desktop for the archive either", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("view=archived");
    listData.archived = [item({ id: "archived-1", archived: true })];

    const { container } = render(<InboxPage />);

    expect(screen.queryByTestId("list")).toBeNull();
    expect(container.querySelector("[data-slot='list-column']")).toBeNull();
  });

  it("hands the detail the open notification, and leaves the way back to the list beside it", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("view=archived&issue=issue-9");
    listData.archived = [item({ id: "archived-1", issue_id: "issue-9", archived: true })];
    const host = () => issueDetailProps.at(-1)?.inbox as { crumb?: unknown; item?: InboxItem } | undefined;
    const { unmount } = render(<InboxPage />);
    expect(host()).toBeDefined();
    expect(host()?.crumb).toBeUndefined();
    // Archived, so the issue's own notification actions stay out of it.
    expect(host()?.item).toBeUndefined();
    unmount();

    reset();
    searchParams = new URLSearchParams("issue=issue-1");
    listData.active = [item()];
    render(<InboxPage />);
    expect(host()?.crumb).toBeUndefined();
    expect(host()?.item?.id).toBe("inbox-1");
  });

  it("shows the active list by default", () => {
    reset();
    listData.active = [item({ id: "active-1" })];
    listData.archived = [item({ id: "archived-1", archived: true })];

    render(<InboxPage />);

    expect(screen.getByTestId("list").dataset.view).toBe("inbox");
    expect(screen.getByTestId("row").textContent).toBe("active-1");
  });

  it("filters the list by status and priority together", () => {
    reset();
    listData.active = [
      item({
        id: "todo-high",
        issue_id: "issue-1",
        issue_status: "todo",
        issue_priority: "high",
      }),
      item({
        id: "done-low",
        issue_id: "issue-2",
        issue_status: "done",
        issue_priority: "low",
      }),
      item({ id: "system", issue_id: null }),
    ];
    const filters = useInboxFilterStore.getState();
    filters.toggleStatusFilter("workspace-1", "done");
    filters.togglePriorityFilter("workspace-1", "low");

    render(<InboxPage />);

    expect(screen.getAllByTestId("row")).toHaveLength(1);
    expect(screen.getByTestId("row")).toHaveTextContent("done-low");
  });

  it("hides read notifications while the unread filter is on", () => {
    reset();
    listData.active = [
      item({ id: "unread-row", issue_id: "issue-1", read: false }),
      item({ id: "read-row", issue_id: "issue-2", read: true }),
    ];
    useInboxFilterStore.getState().toggleUnreadOnly("workspace-1");

    render(<InboxPage />);

    expect(screen.getAllByTestId("row")).toHaveLength(1);
    expect(screen.getByTestId("row")).toHaveTextContent("unread-row");
  });

  it("filters by the actor the row carries", () => {
    reset();
    listData.active = [
      item({ id: "from-alice", issue_id: "issue-1", actor_type: "member", actor_id: "alice" }),
      item({ id: "from-bob", issue_id: "issue-2", actor_type: "agent", actor_id: "bob" }),
    ];
    useInboxFilterStore.getState().toggleActorFilter("workspace-1", "member:alice");

    render(<InboxPage />);

    expect(screen.getAllByTestId("row")).toHaveLength(1);
    expect(screen.getByTestId("row")).toHaveTextContent("from-alice");
  });

  it("matches a type on any notification of an issue and shows the newest match", () => {
    reset();
    listData.active = [
      item({ id: "newest-comment", issue_id: "issue-1", type: "new_comment", created_at: "2026-06-15T09:00:00Z" }),
      item({ id: "older-mention", issue_id: "issue-1", type: "mentioned", created_at: "2026-06-15T08:00:00Z" }),
      item({ id: "other-comment", issue_id: "issue-2", type: "new_comment" }),
    ];
    useInboxFilterStore.getState().toggleFilterValue("workspace-1", "type", "mention");

    render(<InboxPage />);

    expect(screen.getAllByTestId("row")).toHaveLength(1);
    expect(screen.getByTestId("row")).toHaveTextContent("older-mention");
    expect(screen.getByTestId("filter-chips").dataset.types).toBe("mention");
  });

  it("keeps a type filtered out with is not", () => {
    reset();
    listData.active = [
      item({ id: "mention", issue_id: "issue-1", type: "mentioned" }),
      item({ id: "comment", issue_id: "issue-2", type: "new_comment" }),
    ];
    const filters = useInboxFilterStore.getState();
    filters.toggleFilterValue("workspace-1", "type", "mention");
    filters.setFilterNegated("workspace-1", "type", true);

    render(<InboxPage />);

    expect(screen.getAllByTestId("row")).toHaveLength(1);
    expect(screen.getByTestId("row")).toHaveTextContent("comment");
  });

  it("hides issues an agent is running or queued on while the idle filter is on", () => {
    reset();
    listData.active = [
      item({ id: "running", issue_id: "issue-1" }),
      item({ id: "queued", issue_id: "issue-2" }),
      item({ id: "finished", issue_id: "issue-3" }),
      item({ id: "untouched", issue_id: "issue-4" }),
    ];
    listData.tasks = [
      { id: "task-1", agent_id: "agent-1", issue_id: "issue-1", status: "running" },
      { id: "task-2", agent_id: "agent-1", issue_id: "issue-2", status: "queued" },
      { id: "task-3", agent_id: "agent-1", issue_id: "issue-3", status: "completed" },
    ] as AgentTask[];
    useInboxFilterStore.getState().setAgent("workspace-1", "idle");

    render(<InboxPage />);

    expect(screen.getAllByTestId("row").map((row) => row.textContent)).toEqual([
      "finished",
      "untouched",
    ]);
  });

  it("offers to clear filters when they hide every notification", () => {
    reset();
    listData.active = [
      item({
        id: "todo-high",
        issue_status: "todo",
        issue_priority: "high",
      }),
    ];
    useInboxFilterStore
      .getState()
      .togglePriorityFilter("workspace-1", "urgent");

    render(<InboxPage />);

    expect(screen.queryByTestId("row")).toBeNull();
    // The test's `useT` names every control "Inbox"; the header's batch menu
    // shares the name, so skip the menu trigger.
    const clearFilters = screen
      .getAllByRole("button", { name: "Inbox" })
      .find((button) => !button.hasAttribute("aria-haspopup"));
    fireEvent.click(clearFilters!);
    expect(screen.getByTestId("row")).toHaveTextContent("todo-high");
  });

  it("ignores a priority filter when a legacy response omits the projection", () => {
    reset();
    const legacyItem = item({
      id: "legacy-todo",
      issue_status: "todo",
    });
    delete legacyItem.issue_priority;
    listData.active = [legacyItem];
    useInboxFilterStore
      .getState()
      .togglePriorityFilter("workspace-1", "urgent");

    render(<InboxPage />);

    expect(screen.getByTestId("row")).toHaveTextContent("legacy-todo");
  });

  it("only enables the current inbox view's list", () => {
    reset();
    const main = render(<InboxPage />);
    expect(queryCalls.find((q) => q.queryKey.includes("list"))?.enabled).toBe(true);
    expect(queryCalls.find((q) => q.queryKey.includes("pages"))?.enabled).toBe(false);
    main.unmount();
    reset();
    searchParams = new URLSearchParams("view=archived");
    render(<InboxPage />);
    expect(queryCalls.find((q) => q.queryKey.includes("list"))?.enabled).toBe(false);
    expect(queryCalls.find((q) => q.queryKey.includes("pages"))?.enabled).toBe(true);
  });

  it("opens a deep-linked archive group outside the loaded pages with its comment anchor", () => {
    reset();
    searchParams = new URLSearchParams("view=archived&issue=old-issue");
    listData.archived = [item({ id: "recent", archived: true })];
    listData.lookup = [item({ id: "older", issue_id: "old-issue", archived: true, details: { comment_id: "old-comment" } })];
    render(<InboxPage />);
    expect(replace).not.toHaveBeenCalled();
    expect(issueDetailProps.at(-1)).toMatchObject({ issueId: "old-issue", highlightCommentId: "old-comment" });
    expect(queryCalls.find((q) => q.queryKey.includes("lookup"))?.enabled).toBe(true);
  });

  describe("archive deep links", () => {
    function setupLookup() {
      reset();
      searchParams = new URLSearchParams("view=archived&issue=old-issue");
      listData.archived = [item({ id: "recent", issue_id: "recent-issue", archived: true })];
      listData.lookup = [];
    }

    it("keeps loaded rows visible while resolving the selection, then opens its detail", () => {
      setupLookup();
      lookupState.isLoading = true;
      const { rerender } = render(<InboxPage />);
      expect(screen.getByTestId("row")).toHaveTextContent("recent");
      expect(replace).not.toHaveBeenCalled();
      expect(issueDetailProps).toHaveLength(0);

      lookupState.isLoading = false;
      listData.lookup = [item({ id: "older", issue_id: "old-issue", archived: true })];
      rerender(<InboxPage />);
      expect(issueDetailProps.at(-1)).toMatchObject({ issueId: "old-issue" });
      expect(replace).not.toHaveBeenCalled();
    });

    it("keeps the list usable on lookup failure and retries only the lookup", () => {
      setupLookup();
      lookupState.isError = true;
      render(<InboxPage />);
      expect(screen.getByTestId("row")).toHaveTextContent("recent");
      expect(replace).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole("alert").querySelector("button")!);
      expect(lookupState.refetch).toHaveBeenCalledTimes(1);

      fireEvent.click(screen.getByTestId("row"));
      expect(issueDetailProps.at(-1)).toMatchObject({ issueId: "recent-issue" });
      expect(screen.queryByRole("alert")).toBeNull();
    });

    it("only falls back to the issue after the lookup confirms the group is absent", () => {
      setupLookup();
      lookupState.isLoading = true;
      const { rerender } = render(<InboxPage />);
      expect(replace).not.toHaveBeenCalled();
      lookupState.isLoading = false;
      rerender(<InboxPage />);
      expect(replace).toHaveBeenCalledWith("/acme/issues/old-issue");
    });
  });

  it("renders the archived list when the URL asks for it", () => {
    // ?view=archived is what makes a refresh, a back/forward step, or a mobile
    // detail-back land in the archive instead of the main inbox.
    reset();
    searchParams = new URLSearchParams("view=archived");
    listData.active = [item({ id: "active-1" })];
    listData.archived = [item({ id: "archived-1", archived: true })];

    render(<InboxPage />);

    expect(screen.getByTestId("list").dataset.view).toBe("archived");
    expect(screen.getByTestId("row").textContent).toBe("archived-1");
  });

  it("switches between the tabs from a phone's header", () => {
    reset();
    listData.active = [item({ id: "active-1", issue_id: "issue-1" })];
    listData.archived = [item({ id: "archived-1", archived: true })];
    render(<InboxPage />);

    // The test's `useT` labels every tab "Inbox", so they are located by order.
    const [inboxTab, snoozedTab, archivedTab] = screen.getAllByRole("tab");
    expect(inboxTab).toHaveAttribute("aria-selected", "true");
    fireEvent.click(archivedTab!);
    expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=archived");
    expect(screen.getByTestId("list").dataset.view).toBe("archived");

    fireEvent.click(snoozedTab!);
    expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=snoozed");
    expect(screen.queryByTestId("list")).toBeNull();
  });

  it("hides the batch-actions menu in the archived view", () => {
    // Every batch action archives from the MAIN inbox; offering them over the
    // archived list would read as "archive all of these" and do the opposite.
    reset();
    listData.archived = [item({ id: "archived-1", archived: true })];
    const batchMenu = '[aria-haspopup="menu"]';
    const { container: mainView } = render(<InboxPage />);
    expect(mainView.querySelector(batchMenu)).not.toBeNull();

    searchParams = new URLSearchParams("view=archived");
    const { container: archivedView } = render(<InboxPage />);
    expect(archivedView.querySelector(batchMenu)).toBeNull();
  });

  it("ignores a carried-over idle selection in the archive", () => {
    reset();
    searchParams = new URLSearchParams("view=archived");
    listData.archived = [item({ id: "archived-busy", issue_id: "issue-1", archived: true })];
    listData.tasks = [
      { id: "task-1", agent_id: "agent-1", issue_id: "issue-1", status: "running" },
    ] as AgentTask[];
    useInboxFilterStore.getState().setAgent("workspace-1", "idle");

    render(<InboxPage />);

    expect(screen.getByTestId("row")).toHaveTextContent("archived-busy");
    expect(screen.getByTestId("filter-chips").dataset.agent).toBe("");
  });

  it("keeps the archive open when it is empty", () => {
    reset();
    searchParams = new URLSearchParams("view=archived");
    listData.archived = [];
    render(<InboxPage />);
    expect(replace).not.toHaveBeenCalled();
    expect(screen.getByTestId("list").dataset.view).toBe("archived");
  });

  it("keeps its own detail pane from reading the inbox, so a row marked unread stays unread", () => {
    // The detail reads an issue's notifications when it is opened anywhere
    // else (MUL-8588). Here the page reads the row it selected itself, and a
    // row the reader marks unread while it is open must not be read again.
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-1");
    listData.active = [item()];

    render(<InboxPage />);
    expect(issueDetailProps.at(-1)).toMatchObject({ readsInbox: false });
  });

  it("keeps the archived view in the URL when selecting an item there", () => {
    // A bare `?issue=` write would silently drop the user back to the main
    // inbox on the next refresh — both pieces of state travel together.
    reset();
    searchParams = new URLSearchParams("view=archived");
    listData.archived = [
      item({ id: "archived-1", issue_id: "issue-9", archived: true }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(push).toHaveBeenCalledWith("/acme/inbox?view=archived&issue=issue-9");
  });

  // The phone detail's header holds the nav trigger, not a way back, so the
  // opening has to be a history entry for the back gesture to return to the list.
  it("opens a phone row as a history entry with a bare issue param", () => {
    reset();
    listData.active = [item({ id: "active-1", issue_id: "issue-3" })];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(push).toHaveBeenCalledWith("/acme/inbox?issue=issue-3");
    expect(replace).not.toHaveBeenCalled();
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-3");
  });

  it("hands a phone issue detail the nav trigger for every state it draws", () => {
    reset();
    searchParams = new URLSearchParams("issue=issue-1");
    listData.active = [item()];
    const { unmount } = render(<InboxPage />);
    // The loading and not-found states draw only this slot, so it carries the
    // nav, never a way back that would lock the nav sheet out (MUL-10233).
    expect((issueDetailProps.at(-1)?.leadingAction as ReactElement).type).toBe(CollapsedNavTrigger);
    unmount();

    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-1");
    listData.active = [item()];
    render(<InboxPage />);
    expect(issueDetailProps.at(-1)?.leadingAction).toBeUndefined();
  });

  // `InboxItem.issue_id` is nullable: a quick-create outcome is a notification,
  // not an issue, so `IssueDetail` never renders for it — and `IssueDetail` is
  // what carries the nav trigger in its own header on a phone. This branch has
  // to supply its own header or opening one of these is a dead end.
  it("keeps the nav reachable for a notification with no issue", () => {
    reset();
    listData.active = [
      item({ id: "inbox-note", issue_id: null, type: "quick_create_failed" }),
    ];

    render(
      <SidebarProvider>
        <InboxPage />
      </SidebarProvider>,
    );
    fireEvent.click(screen.getByTestId("row"));

    // Mobile swaps the list out for the detail, so the row is gone…
    expect(screen.queryByTestId("row")).toBeNull();

    // …and the header this branch adds keeps the way to the nav sheet.
    const header = document.querySelector("[data-mc='page-header']");
    expect(header?.querySelector("[data-sidebar='trigger']")).not.toBeNull();
  });

  it("retries a failed quick-create with its original source context", async () => {
    reset();
    listData.active = [
      item({
        id: "source-context-failure",
        issue_id: null,
        type: "quick_create_failed",
        details: {
          task_id: "task-1",
          source_context_id: "context-1",
          original_prompt: "make a child",
        },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));
    fireEvent.click(screen.getByTestId("retry-source-context"));

    await act(async () => undefined);
    expect(retrySourceContextMutateAsync).toHaveBeenCalledWith("task-1");
    expect(toast.success).toHaveBeenCalledTimes(1);
  });

  // A plain failure is resubmitted through the dialog; one with
  // a source context keeps the in-place retry instead of losing that context.
  it("offers resubmit for a plain failed quick-create, filling the prompt back in", () => {
    reset();
    modalState.open.mockReset();
    const prompt = "Login page is blank on Safari 18 ".repeat(10).trim();
    listData.active = [
      item({
        id: "plain-failure",
        issue_id: null,
        type: "quick_create_failed",
        body: "codex app-server no progress timeout after 1m0s; codex stderr: ERROR codex_app_server: boom",
        details: { task_id: "task-1", agent_id: "agent-1", original_prompt: prompt, source_context_id: "" },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(screen.queryByTestId("retry-source-context")).toBeNull();
    // The heading is fixed copy, not the prompt.
    expect(screen.getByRole("heading", { level: 2 }).textContent).not.toContain("Safari");
    // The raw error is folded away, not printed as the body.
    expect(screen.queryByText(/no progress timeout/)).toBeNull();

    fireEvent.click(screen.getByTestId("quick-create-resubmit"));
    expect(modalState.open).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: prompt,
      assignee_type: "agent",
      assignee_id: "agent-1",
    });
  });

  it("keeps only the in-place retry for a failure with a source context", () => {
    reset();
    listData.active = [
      item({
        id: "source-context-failure",
        issue_id: null,
        type: "quick_create_failed",
        details: { task_id: "task-1", source_context_id: "context-1", original_prompt: "make a child" },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(screen.getByTestId("retry-source-context")).toBeTruthy();
    expect(screen.queryByTestId("quick-create-resubmit")).toBeNull();
  });

  it("offers resubmit and full-form recovery for a cancelled quick-create without showing an error", () => {
    reset();
    modalState.open.mockReset();
    const prompt = "Cancelled prompt to restore";
    listData.active = [
      item({
        id: "plain-cancelled",
        issue_id: null,
        type: "quick_create_cancelled",
        severity: "info",
        body: "Issue creation was cancelled. Your original input is saved below.",
        details: { task_id: "task-cancel-1", agent_id: "agent-1", original_prompt: prompt, source_context_id: "" },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(screen.queryByTestId("retry-source-context")).toBeNull();
    expect(screen.queryByTestId("quick-create-cancelled-technical")).toBeNull();
    expect(screen.getByText(prompt)).toBeTruthy();

    fireEvent.click(screen.getByTestId("quick-create-resubmit"));
    expect(modalState.open).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: prompt,
      assignee_type: "agent",
      assignee_id: "agent-1",
    });
  });

  it("retries a cancelled quick-create with its original source context", async () => {
    reset();
    listData.active = [
      item({
        id: "source-context-cancelled",
        issue_id: null,
        type: "quick_create_cancelled",
        details: { task_id: "task-cancel-2", source_context_id: "context-2", original_prompt: "make a cancelled child" },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));
    expect(screen.queryByTestId("quick-create-resubmit")).toBeNull();
    fireEvent.click(screen.getByTestId("retry-source-context"));

    await act(async () => undefined);
    expect(retrySourceContextMutateAsync).toHaveBeenCalledWith("task-cancel-2");
    expect(toast.success).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId("retry-source-context")).toBeNull();
    expect(screen.getByTestId("quick-create-resubmit")).toBeTruthy();
  });

  it("degrades retry-with-context to resubmit when backend returns source_context_retry_unavailable", async () => {
    reset();
    modalState.open.mockReset();
    retrySourceContextMutateAsync.mockRejectedValueOnce(
      new ApiError("conflict", 409, "Conflict", {
        code: "source_context_retry_unavailable",
        error: "This context can no longer be retried.",
      }),
    );
    listData.active = [
      item({
        id: "source-context-unavailable",
        issue_id: null,
        type: "quick_create_cancelled",
        details: {
          task_id: "task-cancel-409",
          source_context_id: "context-409",
          original_prompt: "retry expired child",
          agent_id: "agent-9",
        },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));
    fireEvent.click(screen.getByTestId("retry-source-context"));

    await act(async () => undefined);
    expect(toast.error).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId("retry-source-context")).toBeNull();

    fireEvent.click(screen.getByTestId("quick-create-resubmit"));
    expect(modalState.open).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: "retry expired child",
      assignee_type: "agent",
      assignee_id: "agent-9",
    });
  });

  it("shows resubmit directly when source_context_retry_available is false", () => {
    reset();
    modalState.open.mockReset();
    listData.active = [
      item({
        id: "source-context-already-expired",
        issue_id: null,
        type: "quick_create_cancelled",
        source_context_retry_available: false,
        details: {
          task_id: "task-cancel-expired",
          source_context_id: "context-expired",
          original_prompt: "expired context child",
          agent_id: "agent-3",
        },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(screen.queryByTestId("retry-source-context")).toBeNull();
    fireEvent.click(screen.getByTestId("quick-create-resubmit"));
    expect(modalState.open).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: "expired context child",
      assignee_type: "agent",
      assignee_id: "agent-3",
    });
  });

  it("keeps retry-with-context on transient retry errors", async () => {
    reset();
    retrySourceContextMutateAsync.mockRejectedValueOnce(new Error("network timeout"));
    listData.active = [
      item({
        id: "source-context-transient",
        issue_id: null,
        type: "quick_create_failed",
        details: {
          task_id: "task-transient",
          source_context_id: "context-transient",
          original_prompt: "transient retry",
        },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));
    fireEvent.click(screen.getByTestId("retry-source-context"));

    await act(async () => undefined);
    expect(toast.error).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("retry-source-context")).toBeTruthy();
    expect(screen.queryByTestId("quick-create-resubmit")).toBeNull();
  });

  it("renders attachment file cards in detail original input while preserving raw prompt for recovery", () => {
    reset();
    modalState.open.mockReset();
    const rawPrompt =
      "Please check the attached file\n\n!file[release-notes.txt](https://files.example.test/api/attachments/019876ea-9a91-7f21-a5c8-5d95e79f4e11/download)";
    listData.active = [
      item({
        id: "cancelled-with-attachment",
        issue_id: null,
        type: "quick_create_cancelled",
        details: {
          task_id: "task-att-1",
          agent_id: "agent-7",
          original_prompt: rawPrompt,
          source_context_id: "",
        },
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    const originalInput = screen.getByTestId("quick-create-original-input");
    expect(originalInput.textContent).toContain("Please check the attached file");
    expect(originalInput.textContent).toContain("release-notes.txt");
    expect(originalInput.textContent).not.toContain("!file[");
    expect(originalInput.textContent).not.toContain("/api/attachments/");

    fireEvent.click(screen.getByTestId("quick-create-resubmit"));
    expect(modalState.open).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: rawPrompt,
      assignee_type: "agent",
      assignee_id: "agent-7",
    });
  });

  it("lets the autopilot quota notice own its heading", () => {
    reset();
    listData.active = [
      item({
        id: "autopilot-quota",
        issue_id: null,
        type: "autopilot_quota_exceeded",
      }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "Autopilot allowance",
    ]);
  });

  it("marks the opened notification read", () => {
    reset();
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: false }),
    ];

    render(<InboxPage />);
    fireEvent.click(screen.getByTestId("row"));

    expect(markReadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
  });

  it("keeps an unread-filtered notification open after it is marked read", () => {
    // Opening a row marks it read. With the unread filter on, that would drop
    // the row before its detail renders and clear the selection, so the click
    // looked like it only made the notification disappear.
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: false }),
    ];
    useInboxFilterStore.getState().toggleUnreadOnly("workspace-1");
    markReadMutate.mockImplementation((id: string) => {
      listData.active = listData.active.map((current) =>
        current.id === id ? { ...current, read: true } : current,
      );
    });

    const { rerender } = render(<InboxPage />);
    rerender(<InboxPage />);

    expect(markReadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-a");
    expect(replace).not.toHaveBeenCalledWith("/acme/inbox");
  });

  it("keeps an idle-filtered notification open after an agent starts on it", () => {
    // Replying from the detail can start an agent on the open issue. With the
    // idle filter on, that would drop the row the user is working in.
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: true }),
      item({ id: "inbox-b", issue_id: "issue-b", read: true }),
    ];
    useInboxFilterStore.getState().setAgent("workspace-1", "idle");

    const { rerender } = render(<InboxPage />);
    rerender(<InboxPage />);
    listData.tasks = [
      { id: "task-a", agent_id: "agent-1", issue_id: "issue-a", status: "queued" },
    ] as AgentTask[];
    rerender(<InboxPage />);

    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-a");
    expect(replace).not.toHaveBeenCalledWith("/acme/inbox");
  });

  it("keeps a phone's open notification in place once it is archived some other way", () => {
    reset();
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a" }),
      item({ id: "inbox-b", issue_id: "issue-b" }),
    ];
    const { rerender } = render(<InboxPage />);

    listData.active = [item({ id: "inbox-b", issue_id: "issue-b" })];
    rerender(<InboxPage />);

    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-a");
    expect(replace).not.toHaveBeenCalledWith("/acme/inbox");
  });

  it("keeps an explicitly unread row unread while it stays open", () => {
    // Without the guard the auto-read effect fires on the very next commit and
    // silently undoes the user's "mark as unread" — the action looks like a
    // no-op.
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: false }),
    ];

    const { rerender } = render(<InboxPage />);
    markReadMutate.mockClear();

    act(() => inboxCommands().markUnread("inbox-a"));
    rerender(<InboxPage />);

    expect(markUnreadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
    expect(markReadMutate).not.toHaveBeenCalled();
  });

  it("marks a parked row read again once it is re-opened", () => {
    // The guard is scoped to the row while it stays selected. Coming back to it
    // later is a fresh open and must behave like any other.
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: false }),
      item({ id: "inbox-b", issue_id: "issue-b", read: false }),
    ];

    const { rerender } = render(<InboxPage />);
    act(() => inboxCommands().markUnread("inbox-a"));

    searchParams = new URLSearchParams("issue=issue-b");
    rerender(<InboxPage />);
    markReadMutate.mockClear();
    searchParams = new URLSearchParams("issue=issue-a");
    rerender(<InboxPage />);

    expect(markReadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
  });

  it("folds to a single column on a foldable's inner screen held upright", () => {
    // Below the compact breakpoint the list and detail cannot share the
    // width: opening a row replaces the list.
    reset();
    layout.width = FOLD_INNER_PORTRAIT;
    listData.active = [item({ id: "inbox-a", issue_id: "issue-a" })];

    render(<InboxPage />);
    expect(screen.queryByTestId("list")).not.toBeNull();

    fireEvent.click(screen.getByTestId("row"));

    expect(screen.queryByTestId("list")).toBeNull();
  });

  it.each([TABLET, FOLD_INNER_LANDSCAPE])("hands the list to the Work panel at %spx", (width) => {
    // 768px is the first width with the Work panel beside the page, so the
    // page shows the notification picked there and keeps no list of its own.
    reset();
    layout.width = width;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [item({ id: "inbox-a", issue_id: "issue-a" })];

    render(<InboxPage />);

    expect(screen.queryByTestId("list")).toBeNull();
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-a");
  });

  // Phone width, where the page's own list carries the row actions.
  function renderWithActiveItem() {
    reset();
    listData.active = [item({ id: "inbox-a", issue_id: "issue-a" })];
    return render(<InboxPage />);
  }

  // An issue's own bar takes E for its notification; the page keeps it for a
  // notification with no issue, and for the archive.
  function renderWithOpenItem() {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=inbox-a");
    listData.active = [item({ id: "inbox-a", issue_id: null, type: "quick_create_failed" })];
    return render(<InboxPage />);
  }

  describe("archive shortcut", () => {
    function pressArchiveKey(target: Element | Document = document) {
      fireEvent.keyDown(target, { key: "e" });
    }

    function typeArchiveKeyInto(element: Element) {
      document.body.appendChild(element);
      pressArchiveKey(element);
      element.remove();
    }

    it("archives the open notification", () => {
      renderWithOpenItem();
      pressArchiveKey();

      expect(archiveMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
    });

    it("restores the open notification while reading the archive", () => {
      reset();
      layout.width = DESKTOP;
      searchParams = new URLSearchParams("view=archived&issue=issue-9");
      listData.archived = [
        item({ id: "archived-1", issue_id: "issue-9", archived: true }),
      ];

      render(<InboxPage />);
      pressArchiveKey();

      expect(unarchiveMutate).toHaveBeenCalledWith("archived-1", expect.anything());
      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("keeps the open archived question when E restores nothing", async () => {
      reset();
      layout.width = DESKTOP;
      searchParams = new URLSearchParams("view=archived&issue=issue-x");
      listData.archived = [
        item({ id: "a1", issue_id: "issue-x", type: "agent_question", archived: true }),
        item({ id: "a2", issue_id: "issue-y", archived: true }),
      ];
      render(<InboxPage />);
      replace.mockClear();
      pressArchiveKey();
      expect(unarchiveMutate).toHaveBeenCalledWith("a1", expect.anything());
      await act(async () => {
        unarchiveMutate.mock.calls.at(-1)![1].onSuccess({ archived: true, count: 0 });
      });
      expect(replace).not.toHaveBeenCalled();
    });

    it("leaves the selection on the next notification", () => {
      reset();
      layout.width = DESKTOP;
      searchParams = new URLSearchParams("issue=inbox-a");
      listData.active = [
        item({ id: "inbox-a", issue_id: null, type: "quick_create_failed" }),
        item({ id: "inbox-b", issue_id: "issue-b" }),
      ];

      render(<InboxPage />);
      replace.mockClear();
      pressArchiveKey();

      expect(replace).toHaveBeenCalledWith("/acme/inbox?issue=issue-b");
    });

    it("does not fire while typing in an editable control", () => {
      renderWithOpenItem();

      typeArchiveKeyInto(document.createElement("input"));
      typeArchiveKeyInto(document.createElement("textarea"));
      const richText = document.createElement("div");
      richText.setAttribute("contenteditable", "true");
      typeArchiveKeyInto(richText);

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("stands down while a dialog is open", () => {
      renderWithOpenItem();
      modalState.modal = "create-issue";
      pressArchiveKey();

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    // Keypresses in portaled popups still reach the page listener, where `e`
    // is typeahead, not archive.
    it.each([
      ["menu", "menuitem"],
      ["dialog", "button"],
      ["listbox", "option"],
    ])("stands down while a portaled %s owns the keyboard", (layerRole, itemRole) => {
      renderWithOpenItem();

      const layer = document.createElement("div");
      layer.setAttribute("role", layerRole);
      const focused = document.createElement("div");
      focused.setAttribute("role", itemRole);
      layer.appendChild(focused);
      document.body.appendChild(layer);
      pressArchiveKey(focused);
      layer.remove();

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("stands down while a modal layer holds the page inert", () => {
      // Base UI marks everything outside a modal popup `data-base-ui-inert`,
      // even when focus never left the page.
      const { container } = renderWithOpenItem();
      container.firstElementChild?.setAttribute("data-base-ui-inert", "");
      pressArchiveKey();

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("ignores an auto-repeated key", () => {
      renderWithOpenItem();
      fireEvent.keyDown(document, { key: "e", repeat: true });

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("ignores a press a nearer handler already consumed", () => {
      renderWithOpenItem();

      const consumer = document.createElement("button");
      consumer.addEventListener("keydown", (event) => event.preventDefault());
      document.body.appendChild(consumer);
      pressArchiveKey(consumer);
      consumer.remove();

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("leaves an issue's notification to the issue's own bar", () => {
      reset();
      layout.width = DESKTOP;
      searchParams = new URLSearchParams("issue=issue-a");
      listData.active = [item({ id: "inbox-a", issue_id: "issue-a" })];
      render(<InboxPage />);
      pressArchiveKey();

      expect(archiveMutate).not.toHaveBeenCalled();
    });

    it("does nothing when no notification is open", () => {
      renderWithActiveItem();
      pressArchiveKey();

      expect(archiveMutate).not.toHaveBeenCalled();
    });
  });

  // Toasts live in the shared handlers, so every archive surface reports alike.
  describe("archive feedback", () => {
    type MutateOptions = {
      onSuccess?: () => void;
      onError?: (err: unknown) => void;
    };

    async function settle(
      spy: typeof archiveMutate,
      outcome: "success" | "error",
      err: unknown = new Error("boom"),
    ) {
      const options = spy.mock.calls.at(-1)?.[1] as MutateOptions | undefined;
      await act(async () => {
        if (outcome === "success") options?.onSuccess?.();
        else options?.onError?.(err);
      });
    }

    it("confirms an archive from the row action, with an undo", async () => {
      renderWithActiveItem();
      act(() => rowActions?.onAction("inbox-a"));
      await settle(archiveMutate, "success");
      expect(toast.success).toHaveBeenCalledWith(
        "Inbox",
        expect.objectContaining({ duration: 10_000, action: { label: "Inbox", onClick: expect.any(Function) } }),
      );

      expect(toast.success).toHaveBeenCalledTimes(1);
    });

    it("confirms an archive driven by the shortcut", async () => {
      renderWithOpenItem();
      fireEvent.keyDown(document, { key: "e" });
      await settle(archiveMutate, "success");

      expect(toast.success).toHaveBeenCalledTimes(1);
    });

    it("confirms a restore", async () => {
      reset();
      searchParams = new URLSearchParams("view=archived");
      listData.archived = [
        item({ id: "archived-1", issue_id: "issue-9", archived: true }),
      ];

      render(<InboxPage />);
      act(() => rowActions?.onAction("archived-1"));
      await settle(unarchiveMutate, "success");

      expect(toast.success).toHaveBeenCalledTimes(1);
    });

    it("reports a failed archive as a failure only", async () => {
      renderWithActiveItem();
      act(() => rowActions?.onAction("inbox-a"));
      await settle(archiveMutate, "error");

      expect(toast.error).toHaveBeenCalledTimes(1);
      expect(toast.success).not.toHaveBeenCalled();
    });
  });

  it("does not swallow a deep link to an issue that is not in the archive", () => {
    // ?view=archived&issue=X with an empty archive: the drain effect and the
    // unresolved-selection fallback both want to navigate. The fallback must
    // win, or the deep link silently lands on an empty inbox instead of X.
    reset();
    searchParams = new URLSearchParams("view=archived&issue=issue-404");
    listData.archived = [];

    render(<InboxPage />);

    expect(replace).toHaveBeenCalledWith("/acme/issues/issue-404");
    expect(replace).not.toHaveBeenCalledWith("/acme/inbox");
  });

  it("steps through notifications with J and K shortcuts on desktop", () => {
    reset();
    layout.width = DESKTOP;
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", created_at: "2026-04-03T00:00:00Z" }),
      item({ id: "inbox-b", issue_id: "issue-b", created_at: "2026-04-02T00:00:00Z" }),
      item({ id: "inbox-c", issue_id: "issue-c", created_at: "2026-04-01T00:00:00Z" }),
    ];

    render(<InboxPage />);

    // Nothing selected yet: J opens the first notification.
    fireEvent.keyDown(document, { key: "j", code: "KeyJ" });
    expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-a");

    // J advances to the next row; K moves back to the previous row — instant,
    // without queuing directional slide transitions (motion.md).
    fireEvent.keyDown(document, { key: "j", code: "KeyJ" });
    expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-b");
    expect(useInboxSelectionStore.getState().transitionByWorkspace["workspace-1"]).toBeUndefined();

    fireEvent.keyDown(document, { key: "k", code: "KeyK" });
    expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-a");
    expect(useInboxSelectionStore.getState().transitionByWorkspace["workspace-1"]).toBeUndefined();

    // Clamps at the start of the list.
    replace.mockClear();
    fireEvent.keyDown(document, { key: "k", code: "KeyK" });
    expect(replace).not.toHaveBeenCalled();
  });

  it("toggles unread and read on the open notification with U without auto-read reverting it", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: true }),
    ];

    const { rerender } = render(<InboxPage />);
    markReadMutate.mockClear();

    fireEvent.keyDown(document, { key: "u", code: "KeyU" });
    expect(markUnreadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace["workspace-1"]).toBe("inbox-a");

    listData.active = [item({ id: "inbox-a", issue_id: "issue-a", read: false })];
    rerender(<InboxPage />);
    expect(markReadMutate).not.toHaveBeenCalled();

    // Pressing U again marks it back read and releases the guard.
    fireEvent.keyDown(document, { key: "u", code: "KeyU" });
    expect(markReadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace["workspace-1"]).toBeUndefined();
  });

  it("clears the manual-unread guard on unmount so reopening the notification marks it read again", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [item({ id: "inbox-a", issue_id: "issue-a", read: true })];

    const first = render(<InboxPage />);
    markReadMutate.mockClear();

    fireEvent.keyDown(document, { key: "u", code: "KeyU" });
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace["workspace-1"]).toBe("inbox-a");

    // Navigate away from the Inbox page.
    first.unmount();
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace["workspace-1"]).toBeUndefined();

    // Reopening the same unread notification later should auto-mark it read.
    listData.active = [item({ id: "inbox-a", issue_id: "issue-a", read: false })];
    render(<InboxPage />);
    expect(markReadMutate).toHaveBeenCalledWith("inbox-a", expect.anything());
  });

  it("passes the unfiltered active count to the archive-all dialog when compact filters are active", () => {
    reset();
    layout.width = PHONE;
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", read: false }),
      item({ id: "inbox-b", issue_id: "issue-b", read: true }),
      item({ id: "inbox-c", issue_id: "issue-c", read: true }),
    ];
    useInboxFilterStore.getState().toggleUnreadOnly("workspace-1");

    render(<InboxPage />);
    // Only the 1 unread row is listed under the filter, but archive-all affects all 3 active rows.
    expect(screen.getAllByTestId("row")).toHaveLength(1);
    expect(archiveAllDialogProps.count).toBe(3);
  });

  it("renders the wide-screen notification list beside detail under Multica 1.0 so all notifications stay selectable", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-a");
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", title: "First notification", read: false }),
      item({ id: "inbox-b", issue_id: "issue-b", title: "Second notification", read: false }),
    ];

    const { container } = render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    expect(container.querySelector('[data-slot="v1-inbox-split"]')).not.toBeNull();
    const rows = screen.getAllByTestId("row");
    expect(rows).toHaveLength(2);
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-a");

    fireEvent.click(rows[1]!);
    expect(replace).toHaveBeenCalledWith(expect.stringContaining("issue=issue-b"));
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-b");
  });

  it("stays in Inbox when an open subscribed queued issue finishes before a new notification arrives", () => {
    reset();
    layout.width = DESKTOP;
    listData.subscribed = ["issue-queued"];
    listData.tasksLoading = false;
    listData.subscribedLoading = false;
    listData.tasks = [
      {
        id: "task-q1",
        issue_id: "issue-queued",
        agent_id: "agent-1",
        status: "queued",
        issue_title: "Queued subscribed issue",
        issue_identifier: "DEV-5",
      },
    ] as AgentTask[];
    searchParams = new URLSearchParams("issue=issue-queued");

    const { rerender } = render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    expect(replace).not.toHaveBeenCalled();
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-queued");

    // Task completes and drops from the snapshot before any new inbox notification lands.
    listData.tasks = [];
    listData.subscribed = [];
    listData.waiting = [];
    listData.pendingAppRequests = [];
    listData.tasksLoading = false;
    listData.subscribedLoading = false;
    listData.waitingLoading = false;
    rerender(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    // Must keep the issue open in Inbox without clearing selection or redirecting to /acme/issues/issue-queued.
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-queued");
    expect(replace).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-queued");
    listData.subscribed = [];
  });

  it("waits for agent task snapshot and subscriptions before redirecting an unmatched Multica 1.0 deep link", () => {
    reset();
    layout.width = DESKTOP;
    listData.subscribed = [];
    listData.tasks = [];
  listData.subscribed = [];
  listData.waiting = [];
  listData.pendingAppRequests = [];
  listData.tasksLoading = false;
  listData.subscribedLoading = false;
  listData.waitingLoading = false;
    listData.tasksLoading = true;
    listData.subscribedLoading = false;
    searchParams = new URLSearchParams("issue=issue-queued");

    const { rerender } = render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    // While the agent task snapshot is still loading, do not redirect away.
    expect(replace).not.toHaveBeenCalled();

    // Once loaded with the queued subscribed task, stay in Inbox.
    listData.tasksLoading = false;
    listData.subscribed = ["issue-queued"];
    listData.tasks = [
      {
        id: "task-q1",
        issue_id: "issue-queued",
        agent_id: "agent-1",
        status: "queued",
        issue_title: "Queued subscribed issue",
        issue_identifier: "DEV-5",
      },
    ] as AgentTask[];
    rerender(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );
    expect(replace).not.toHaveBeenCalled();
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-queued");

    // A genuinely unknown deep link still redirects to the issue page once data settles.
    searchParams = new URLSearchParams("issue=issue-unknown");
    rerender(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );
    expect(replace).toHaveBeenCalledWith("/acme/issues/issue-unknown");
    listData.subscribed = [];
    listData.tasks = [];
    listData.tasksLoading = false;
    listData.subscribedLoading = false;
  });

  it("exposes Working view settings in the Inbox more menu even when 0 personal issues are working", () => {
    reset();
    layout.width = DESKTOP;
    listData.subscribed = [];
    listData.tasks = [
      {
        id: "task-team-1",
        issue_id: "issue-team-1",
        agent_id: "agent-1",
        status: "running",
        issue_title: "Teammate running issue",
        issue_identifier: "DEV-99",
      },
    ] as AgentTask[];

    const { container } = render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    // With 0 personal working issues under default "mine" scope, Working shelf stays hidden.
    expect(screen.queryByText("Teammate running issue")).toBeNull();

    // Opening the Inbox top-right ⋯ menu groups compact toggles together and exposes Working view settings.
    const moreTrigger = container.querySelector('[data-trigger="dropdown-menu"]') as HTMLElement;
    expect(moreTrigger).not.toBeNull();
    fireEvent.click(moreTrigger);
    const groups = Array.from(document.querySelectorAll('[data-slot="dropdown-menu-group"]'));
    expect(groups).toHaveLength(2);
    expect(groups[0]?.querySelector('[data-slot="dropdown-menu-label"]')).not.toBeNull();
    expect(groups[1]?.querySelector('[data-slot="dropdown-menu-label"]')).not.toBeNull();

    const notifications = groups[0]?.querySelector('[data-slot="v1-inbox-menu-notifications-compact"]');
    const compactItem = groups[0]?.querySelector('[data-slot="v1-inbox-menu-working-compact"]');
    const workspaceItem = groups[1]?.querySelector('[data-slot="v1-inbox-menu-working-workspace"]');
    const sidebarCountItem = groups[1]?.querySelector('[data-slot="v1-inbox-menu-working-sidebar"]');
    expect(notifications?.getAttribute("aria-checked")).toBe("false");
    expect(compactItem?.getAttribute("aria-checked")).toBe("true");
    expect(workspaceItem?.getAttribute("aria-checked")).toBe("false");
    expect(sidebarCountItem?.getAttribute("aria-checked")).toBe("true");

    listData.tasks = [];
  });

  it("shows only the Compact view group in the Inbox more menu for guests", () => {
    reset();
    layout.width = DESKTOP;
    permission.guest = true;

    const { container } = render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    const moreTrigger = container.querySelector('[data-trigger="dropdown-menu"]') as HTMLElement;
    expect(moreTrigger).not.toBeNull();
    fireEvent.click(moreTrigger);

    const groups = Array.from(document.querySelectorAll('[data-slot="dropdown-menu-group"]'));
    expect(groups).toHaveLength(1);
    expect(groups[0]?.querySelector('[data-slot="dropdown-menu-label"]')).not.toBeNull();
    expect(groups[0]?.querySelector('[data-slot="v1-inbox-menu-notifications-compact"]')).not.toBeNull();
    expect(groups[0]?.querySelector('[data-slot="v1-inbox-menu-working-compact"]')).not.toBeNull();
    expect(document.querySelector('[data-slot="v1-inbox-menu-working-workspace"]')).toBeNull();
    expect(document.querySelector('[data-slot="v1-inbox-menu-working-sidebar"]')).toBeNull();
  });

  it("clears selection instead of jumping into Working when archiving the last Needs me row from the V1 list", () => {
    reset();
    layout.width = DESKTOP;
    searchParams = new URLSearchParams("issue=issue-needs");
    listData.active = [
      item({ id: "inbox-needs", issue_id: "issue-needs", title: "Needs me item", read: false }),
      item({ id: "inbox-working", issue_id: "issue-working", type: "status_changed", title: "Unarchived working item", read: true }),
    ];
    listData.tasks = [
      {
        id: "task-w1",
        issue_id: "issue-working",
        agent_id: "agent-1",
        status: "running",
        issue_title: "Unarchived working item",
        issue_identifier: "DEV-9",
      },
    ] as AgentTask[];

    render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    act(() => {
      rowActions!.onAction("inbox-needs");
    });

    expect(archiveMutate).toHaveBeenCalledWith("inbox-needs", expect.any(Object));
    expect(replace).toHaveBeenCalledWith("/acme/inbox");
    expect(replace).not.toHaveBeenCalledWith(expect.stringContaining("issue=issue-working"));
  });

  it("advances in active-task order across actionable notifications when archiving from the V1 list menu under agent=running", () => {
    reset();
    layout.width = DESKTOP;
    useInboxFilterStore.getState().setAgent("workspace-1", "running");
    searchParams = new URLSearchParams("issue=issue-b");
    // Notification timestamps: A > B > C. Active task start times: B > subscribed-only D > A > C.
    listData.active = [
      item({ id: "inbox-a", issue_id: "issue-a", type: "status_changed", title: "Task A", created_at: "2026-12-22T09:00:00Z" }),
      item({ id: "inbox-b", issue_id: "issue-b", type: "status_changed", title: "Task B", created_at: "2026-12-22T08:00:00Z" }),
      item({ id: "inbox-c", issue_id: "issue-c", type: "status_changed", title: "Task C", created_at: "2026-12-22T07:00:00Z" }),
    ];
    listData.subscribed = ["issue-sub-only"];
    listData.tasks = [
      { id: "task-b", issue_id: "issue-b", agent_id: "agent-1", status: "running", started_at: "2026-12-22T10:30:00Z", issue_title: "Task B" } as AgentTask,
      { id: "task-d", issue_id: "issue-sub-only", agent_id: "agent-4", status: "running", started_at: "2026-12-22T10:25:00Z", issue_title: "Subscribed only D" } as AgentTask,
      { id: "task-a", issue_id: "issue-a", agent_id: "agent-2", status: "running", started_at: "2026-12-22T10:20:00Z", issue_title: "Task A" } as AgentTask,
      { id: "task-c", issue_id: "issue-c", agent_id: "agent-3", status: "running", started_at: "2026-12-22T10:10:00Z", issue_title: "Task C" } as AgentTask,
    ];

    render(
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>,
    );

    act(() => {
      rowActions!.onAction("inbox-b");
    });

    expect(archiveMutate).toHaveBeenCalledWith("inbox-b", expect.any(Object));
    // Must land on A (next on-screen actionable notification), never skipping A to C or selecting D.
    expect(replace).toHaveBeenCalledWith(expect.stringContaining("issue=issue-a"));
    expect(replace).not.toHaveBeenCalledWith(expect.stringContaining("issue=issue-c"));
    expect(replace).not.toHaveBeenCalledWith(expect.stringContaining("issue=issue-sub-only"));

    listData.subscribed = [];
    listData.tasks = [];
  });

  it("shares effective Workspace others visibility between J/K shortcuts and the list when folded, auto-expanded by deep-link, or manually re-collapsed", () => {
    const setupData = () => {
      reset();
      layout.width = DESKTOP;
      listData.v1Prefs = {
        inboxWorkingScope: "workspace",
        inboxWorkingOthersCollapsed: true,
      };
      listData.active = [
        item({ id: "inbox-mine", issue_id: "issue-mine", title: "My running task", read: true }),
      ];
      listData.tasks = [
        {
          id: "task-mine",
          issue_id: "issue-mine",
          agent_id: "agent-1",
          status: "running",
          started_at: "2026-12-23T10:00:00Z",
          issue_title: "My running task",
        } as AgentTask,
        {
          id: "task-other-a",
          issue_id: "issue-other-a",
          agent_id: "agent-2",
          status: "running",
          started_at: "2026-12-23T10:10:00Z",
          issue_title: "Teammate task A",
        } as AgentTask,
        {
          id: "task-other-b",
          issue_id: "issue-other-b",
          agent_id: "agent-3",
          status: "running",
          started_at: "2026-12-23T10:05:00Z",
          issue_title: "Teammate task B",
        } as AgentTask,
      ];
    };

    try {
      // 1. Folded and selected on personal row: J stays on personal row and skips folded others.
      setupData();
      searchParams = new URLSearchParams("issue=issue-mine");
      const first = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      fireEvent.keyDown(document, { key: "j", code: "KeyJ" });
      expect(replace).not.toHaveBeenCalledWith(expect.stringContaining("issue=issue-other-a"));
      first.unmount();

      // 2. Deep-linked to Teammate A while persisted collapsed: auto-expands so J advances to B.
      setupData();
      searchParams = new URLSearchParams("issue=issue-other-a");
      const second = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      const dividerA = second.container.querySelector(
        '[data-slot="v1-inbox-working-workspace-divider"]',
      ) as HTMLElement;
      expect(dividerA.getAttribute("aria-expanded")).toBe("true");
      fireEvent.keyDown(document, { key: "j", code: "KeyJ" });
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-other-b");
      // Manually collapsing while on Teammate B hides rows and makes J/K skip hidden others.
      fireEvent.click(dividerA);
      expect(dividerA.getAttribute("aria-expanded")).toBe("false");
      fireEvent.keyDown(document, { key: "k", code: "KeyK" });
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-mine");
      replace.mockClear();
      fireEvent.keyDown(document, { key: "j", code: "KeyJ" });
      expect(replace).not.toHaveBeenCalled();
      second.unmount();

      // 3. Deep-linked to Teammate B while persisted collapsed: auto-expands so K steps back to A,
      //    then K steps to personal row and re-folds Workspace others so J skips hidden rows again.
      setupData();
      searchParams = new URLSearchParams("issue=issue-other-b");
      const third = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      const dividerB = third.container.querySelector(
        '[data-slot="v1-inbox-working-workspace-divider"]',
      ) as HTMLElement;
      expect(dividerB.getAttribute("aria-expanded")).toBe("true");
      fireEvent.keyDown(document, { key: "k", code: "KeyK" });
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-other-a");
      fireEvent.keyDown(document, { key: "k", code: "KeyK" });
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-mine");
      expect(dividerB.getAttribute("aria-expanded")).toBe("false");
      replace.mockClear();
      fireEvent.keyDown(document, { key: "j", code: "KeyJ" });
      expect(replace).not.toHaveBeenCalled();
      third.unmount();
    } finally {
      listData.v1Prefs = undefined;
      listData.tasks = [];
    }
  });

  it("keeps an active agent_question in Needs me instead of Working and avoids duplicating it when subscribed or workspace-scoped", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingCompact: true,
    };
    listData.active = [
      item({
        id: "inbox-question",
        issue_id: "issue-question",
        type: "agent_question",
        severity: "action_required",
        title: "Personal question still wrapping up",
        read: false,
      }),
      item({
        id: "inbox-working",
        issue_id: "issue-working",
        type: "status_changed",
        title: "Ordinary active issue",
        read: true,
      }),
    ];
    listData.tasks = [
      {
        id: "task-question",
        issue_id: "issue-question",
        agent_id: "agent-1",
        status: "running",
        started_at: "2026-12-23T10:10:00Z",
        issue_title: "Personal question still wrapping up",
      } as AgentTask,
      {
        id: "task-working",
        issue_id: "issue-working",
        agent_id: "agent-2",
        status: "running",
        started_at: "2026-12-23T10:05:00Z",
        issue_title: "Ordinary active issue",
      } as AgentTask,
    ];

    try {
      const { container } = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      const needsMePane = container.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement;
      const workingShelf = container.querySelector('[data-slot="v1-inbox-working"]') as HTMLElement;
      expect(needsMePane).not.toBeNull();
      expect(workingShelf).not.toBeNull();

      // The active agent_question renders inside Needs me (mocked InboxList prints item.id), never inside Working.
      expect(needsMePane.textContent).toContain("inbox-question");
      expect(needsMePane.textContent).not.toContain("inbox-working");
      expect(workingShelf.textContent).not.toContain("Personal question still wrapping up");
      expect(workingShelf.textContent).not.toContain("Waiting for your");

      // The ordinary active issue stays in Working, and issue-question is not duplicated there.
      expect(workingShelf.textContent).toContain("Ordinary active issue");
      expect(container.querySelector('[data-testid="working-row-issue-question"]')).toBeNull();
      expect(container.querySelector('[data-testid="working-row-issue-working"]')).not.toBeNull();
    } finally {
      listData.v1Prefs = undefined;
      listData.tasks = [];
    }
  });

  it("lists a mention in Needs me and a finished result below it while other agents run, and counts only the mention", () => {
    reset();
    layout.width = DESKTOP;
    listData.active = [
      item({ id: "inbox-result", issue_id: "issue-result", type: "new_comment", actor_type: "agent", title: "First answer", read: false }),
      item({ id: "inbox-mention", issue_id: "issue-mention", type: "mentioned", actor_type: "agent", title: "Please merge", read: false }),
    ];
    listData.tasks = ["issue-result", "issue-mention"].map(
      (issue_id) => ({ id: `task-${issue_id}`, issue_id, agent_id: "agent-2", status: "running" }) as AgentTask,
    );

    try {
      const { container } = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      const needsMePane = container.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement;
      expect([...needsMePane.querySelectorAll('[data-testid="row"]')].map((row) => row.textContent)).toEqual([
        "inbox-mention",
        "inbox-result",
      ]);
      expect(container.querySelector('[data-slot="v1-inbox-working"]')).toBeNull();
      expect(container.querySelector('[data-inbox-tab="inbox"]')?.textContent).toContain("1");
    } finally {
      listData.tasks = [];
    }
  });

  it.each([DESKTOP, PHONE])("only marks Needs me clear when Updates remain and no request is hidden at width %s", (width) => {
    reset();
    layout.width = width;
    const update = item({ id: "news", issue_id: "result", read: false });
    const request = item({ id: "request", issue_id: "ask", type: "mentioned", read: true });
    const page = () => (
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>
    );
    listData.active = [request, update];
    const { container, rerender } = render(page());
    const tab = container.querySelector('[data-inbox-tab="inbox"]')!;

    // A read mention still needs a response, even when filtered out.
    expect(tab).not.toHaveAttribute("aria-description");
    act(() => useInboxFilterStore.getState().toggleUnreadOnly("workspace-1"));
    expect(tab).not.toHaveAttribute("aria-description");
    act(() => useInboxFilterStore.getState().toggleUnreadOnly("workspace-1"));

    listData.active = [update];
    rerender(page());
    expect(tab).toHaveAttribute("aria-description");
    listData.active = [];
    rerender(page());
    expect(tab).not.toHaveAttribute("aria-description");
  });

  it("keeps a result where it was opened, and moves it to Working once the reader leaves", () => {
    reset();
    layout.width = DESKTOP;
    const result = item({ id: "inbox-result", issue_id: "issue-result", type: "new_comment", actor_type: "agent", read: false });
    const other = item({ id: "inbox-other", issue_id: "issue-other", type: "mentioned", actor_type: "member", read: true });
    listData.active = [result, other];
    listData.tasks = [
      { id: "task-1", issue_id: "issue-result", agent_id: "agent-2", status: "running", issue_title: "Running on" } as AgentTask,
    ];
    const page = () => (
      <SidebarProvider>
        <AppShellProvider v1Enabled>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>
    );
    const upper = () => document.querySelector('[data-slot="v1-inbox-needs-me"]')?.textContent ?? "";
    const working = () => document.querySelector('[data-slot="v1-inbox-working"]');

    try {
      searchParams = new URLSearchParams("issue=issue-result");
      const view = render(page());
      expect(markReadMutate).toHaveBeenCalledWith("inbox-result", expect.anything());

      listData.active = [{ ...result, read: true }, other];
      view.rerender(page());
      expect(upper()).toContain("inbox-result");
      expect(working()).toBeNull();

      act(() => (screen.getByText("inbox-other") as HTMLElement).click());
      expect(upper()).not.toContain("inbox-result");
      expect(working()).not.toBeNull();
    } finally {
      listData.tasks = [];
      searchParams = new URLSearchParams();
    }
  });

  it("keeps an active issue in Needs me when a newer update arrives after an unanswered question, then returns it to Working once the question is archived", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingCompact: true,
    };
    const questionRow = item({
      id: "inbox-question",
      issue_id: "issue-question",
      type: "agent_question",
      severity: "action_required",
      title: "Question with a later update",
      read: false,
      archived: false,
      created_at: "2026-12-23T10:00:00Z",
    });
    const newerUpdateRow = item({
      id: "inbox-followup",
      issue_id: "issue-question",
      type: "status_changed",
      title: "Question with a later update",
      read: false,
      archived: false,
      created_at: "2026-12-23T10:05:00Z",
    });
    listData.tasks = [
      {
        id: "task-question",
        issue_id: "issue-question",
        agent_id: "agent-1",
        status: "running",
        started_at: "2026-12-23T09:59:00Z",
        issue_title: "Question with a later update",
      } as AgentTask,
    ];

    try {
      // Phase 1: Question + newer update on the same active issue.
      // Grouping collapses the issue to `inbox-followup`, yet it must stay in Needs me with unread=1 and Working=0.
      listData.active = [questionRow, newerUpdateRow];
      const first = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      const needsMePane = first.container.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement;
      expect(needsMePane.textContent).toContain("inbox-followup");
      expect(first.container.querySelector('[data-slot="v1-inbox-working"]')).toBeNull();
      const firstNeedsMeTab = first.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement;
      expect(firstNeedsMeTab.textContent).toContain("1");
      first.unmount();

      // Phase 2: The question is archived while the newer update & running task remain.
      // Now the issue moves back to Working, and Needs me unread drops to 0.
      listData.active = [{ ...questionRow, archived: true }, newerUpdateRow];
      const second = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      const workingShelf = second.container.querySelector('[data-slot="v1-inbox-working"]') as HTMLElement;
      expect(workingShelf).not.toBeNull();
      expect(second.container.querySelector('[data-testid="working-row-issue-question"]')).not.toBeNull();
      const secondNeedsMeTab = second.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement;
      expect(secondNeedsMeTab.textContent).not.toContain("1");
      second.unmount();
    } finally {
      listData.v1Prefs = undefined;
      listData.tasks = [];
    }
  });

  it("checks myPendingAppRequests so multi-request issues return to Working only after the last request is decided while keeping old notifications unarchived", () => {
    reset();
    layout.width = DESKTOP;
    const prevFlags = configStore.getState().featureFlags;
    configStore.setState({
      featureFlags: { ...prevFlags, [COMPOSIO_MCP_APPS_FLAG]: true },
    });
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingCompact: true,
    };
    const appRow1 = item({
      id: "inbox-app-1",
      issue_id: "issue-app",
      type: "app_action_requested",
      severity: "action_required",
      title: "App confirmation issue",
      read: false,
      archived: false,
      created_at: "2026-12-23T10:00:00Z",
      details: { request_id: "req-1" },
    });
    const appRow2 = item({
      id: "inbox-app-2",
      issue_id: "issue-app",
      type: "app_connect_requested",
      severity: "action_required",
      title: "App confirmation issue",
      read: false,
      archived: false,
      created_at: "2026-12-23T10:02:00Z",
      details: { request_id: "req-2" },
    });
    listData.active = [appRow1, appRow2];
    listData.tasks = [
      {
        id: "task-app",
        issue_id: "issue-app",
        agent_id: "agent-1",
        status: "running",
        started_at: "2026-12-23T10:03:00Z",
        issue_title: "App confirmation issue",
      } as AgentTask,
    ];

    try {
      // 1. Two pending requests on the same active issue -> stays in Needs me (unread=1, Working absent).
      listData.pendingAppRequests = [
        { id: "req-1", issue_id: "issue-app", status: "pending", can_decide: true } as AppRequest,
        { id: "req-2", issue_id: "issue-app", status: "pending", can_decide: true } as AppRequest,
      ];
      const first = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      expect(
        (first.container.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement).textContent,
      ).toContain("inbox-app-2");
      expect(first.container.querySelector('[data-slot="v1-inbox-working"]')).toBeNull();
      expect(
        (first.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).toContain("1");
      first.unmount();

      // 2. First request approved, second still pending (both old notifications still unarchived) -> STILL in Needs me.
      listData.pendingAppRequests = [
        { id: "req-2", issue_id: "issue-app", status: "pending", can_decide: true } as AppRequest,
      ];
      const second = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      expect(
        (second.container.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement).textContent,
      ).toContain("inbox-app-2");
      expect(second.container.querySelector('[data-slot="v1-inbox-working"]')).toBeNull();
      second.unmount();

      // 3. Last request approved -> pending list empty, BOTH old app notifications remain unarchived -> moves back to Working.
      listData.pendingAppRequests = [];
      const third = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      expect(third.container.querySelector('[data-slot="v1-inbox-working"]')).not.toBeNull();
      expect(third.container.querySelector('[data-testid="working-row-issue-app"]')).not.toBeNull();
      expect(
        (third.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).not.toContain("1");
      third.unmount();
    } finally {
      configStore.setState({ featureFlags: prevFlags });
      listData.v1Prefs = undefined;
      listData.tasks = [];
      listData.pendingAppRequests = [];
    }
  });

  it("keeps the Needs me tab unread badge consistent across inbox, snoozed, and archived tabs for both grouped questions and decided app requests", () => {
    const prevFlags = configStore.getState().featureFlags;
    configStore.setState({
      featureFlags: { ...prevFlags, [COMPOSIO_MCP_APPS_FLAG]: true },
    });

    try {
      // Case 1: Active issue with unanswered agent_question + newer unread comment -> Needs me unread stays 1 on all 3 tabs.
      reset();
      layout.width = DESKTOP;
      listData.active = [
        item({
          id: "inbox-q",
          issue_id: "issue-q",
          type: "agent_question",
          severity: "action_required",
          read: false,
          archived: false,
          created_at: "2026-12-23T10:00:00Z",
        }),
        item({
          id: "inbox-q-comment",
          issue_id: "issue-q",
          type: "new_comment",
          read: false,
          archived: false,
          created_at: "2026-12-23T10:05:00Z",
        }),
      ];
      listData.tasks = [
        { id: "task-q", issue_id: "issue-q", agent_id: "agent-1", status: "running" } as AgentTask,
      ];
      listData.pendingAppRequests = [];

      const qView = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      expect(
        (qView.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).toContain("1");
      fireEvent.click(qView.container.querySelector('[data-inbox-tab="snoozed"]') as HTMLElement);
      expect(
        (qView.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).toContain("1");
      fireEvent.click(qView.container.querySelector('[data-inbox-tab="archived"]') as HTMLElement);
      expect(
        (qView.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).toContain("1");
      qView.unmount();

      // Case 2: Active issue whose app request is already decided while the old app_action_requested row stays unread -> Needs me unread stays 0 on all 3 tabs.
      reset();
      layout.width = DESKTOP;
      listData.active = [
        item({
          id: "inbox-app-old",
          issue_id: "issue-app",
          type: "app_action_requested",
          severity: "action_required",
          read: false,
          archived: false,
          created_at: "2026-12-23T10:00:00Z",
        }),
      ];
      listData.tasks = [
        { id: "task-app", issue_id: "issue-app", agent_id: "agent-1", status: "running" } as AgentTask,
      ];
      listData.pendingAppRequests = [];

      const appView = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      expect(
        (appView.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).not.toContain("1");
      fireEvent.click(appView.container.querySelector('[data-inbox-tab="snoozed"]') as HTMLElement);
      expect(
        (appView.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).not.toContain("1");
      fireEvent.click(appView.container.querySelector('[data-inbox-tab="archived"]') as HTMLElement);
      expect(
        (appView.container.querySelector('[data-inbox-tab="inbox"]') as HTMLElement).textContent,
      ).not.toContain("1");
      appView.unmount();
    } finally {
      configStore.setState({ featureFlags: prevFlags });
      listData.tasks = [];
      listData.pendingAppRequests = [];
    }
  });

  describe("the Waiting tab (Multica 1.0)", () => {
    const waitOn = (issueId: string, overrides: Partial<IssueWaitingSummaryRow> = {}): IssueWaitingSummaryRow => ({
      id: `w-${issueId}`,
      issue_id: issueId,
      waiting_source: "self",
      agent_id: "agent-1",
      agent_name: "Atlas",
      kind: "event",
      mode: "once",
      event_types: [],
      filter_task_id: null,
      filter_agent_name: null,
      filter_actor_type: null,
      filter_actor_id: null,
      filter_actor_name: null,
      interval_seconds: null,
      cron_expression: null,
      timezone: "UTC",
      next_fire_at: null,
      expires_at: null,
      condition: { type: "pull_request", event: "checks_finished" },
      created_by_agent: true,
      created_at: "2026-12-23T10:00:00Z",
      waiting_until: null,
      issue_title: `Waiting ${issueId}`,
      issue_identifier: `DEV-${issueId}`,
      issue_status: "in_review",
      ...overrides,
    });
    const running = (issueId: string) =>
      ({ id: `t-${issueId}`, issue_id: issueId, agent_id: "agent-1", status: "running", issue_title: `Run ${issueId}` }) as AgentTask;
    const page = (v1Enabled = true) => (
      <SidebarProvider>
        <AppShellProvider v1Enabled={v1Enabled}>
          <InboxPage />
        </AppShellProvider>
      </SidebarProvider>
    );
    const tab = (id: string) => document.querySelector(`[data-inbox-tab="${id}"]`) as HTMLElement | null;
    const waitingRows = () =>
      [...document.querySelectorAll('[data-slot="v1-inbox-waiting"] li > [role="button"]')].map((row) => row.textContent);
    const openTab = () => tab("waiting")!.click();

    beforeEach(() => {
      reset();
      layout.width = DESKTOP;
      listData.waitingFailed = false;
      permission.guest = false;
    });
    afterEach(() => {
      listData.waitingFailed = false;
      permission.guest = false;
      listData.v1Prefs = undefined;
      listData.tasks = [];
      listData.waiting = [];
      listData.subscribed = [];
    });

    it("lists a waiting issue there and nowhere else, and keeps a waiting mention in Needs me", () => {
      listData.subscribed = ["iss-ci", "iss-mention", "iss-run"];
      listData.tasks = [running("iss-run")];
      listData.active = [
        item({ id: "n-mention", issue_id: "iss-mention", type: "mentioned", actor_type: "member" }),
        item({ id: "n-status", issue_id: "iss-status", type: "status_changed", actor_type: "agent", read: false }),
      ];
      listData.waiting = [waitOn("iss-ci"), waitOn("iss-mention"), waitOn("iss-status", { created_at: "2026-12-23T09:00:00Z" })];
      render(page());

      const needsMe = document.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement;
      expect(within(needsMe).getByText("n-mention")).toBeTruthy();
      expect(within(needsMe).queryByText("n-status")).toBeNull();
      expect([...document.querySelectorAll('[data-testid^="working-row-"]')].map((row) => row.getAttribute("data-testid"))).toEqual([
        "working-row-iss-run",
      ]);
      expect(tab("waiting")).toHaveTextContent("2");
      expect(tab("inbox")).not.toHaveTextContent("1");

      act(openTab);
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=waiting");
      expect(waitingRows()).toEqual([
        expect.stringContaining("Waiting iss-ci"),
        expect.stringContaining("Waiting iss-status"),
      ]);
      expect(tab("inbox")).not.toHaveTextContent("1");
    });

    it("shows a finished result once while the issue waits, then lists the wait", () => {
      const result = item({ id: "n-result", issue_id: "iss-ci", type: "new_comment", actor_type: "agent", read: false });
      listData.subscribed = ["iss-ci"];
      listData.active = [result];
      listData.waiting = [waitOn("iss-ci")];
      const view = render(page());
      const needsMe = () => document.querySelector('[data-slot="v1-inbox-needs-me"]')?.textContent ?? "";
      expect(needsMe()).toContain("n-result");
      expect(tab("inbox")).not.toHaveTextContent("1");
      expect(tab("waiting")).not.toHaveTextContent("1");

      // Read, elsewhere or here: there is nothing left to tell.
      listData.active = [{ ...result, read: true }];
      view.rerender(page());
      expect(needsMe()).not.toContain("n-result");
      expect(tab("waiting")).toHaveTextContent("1");
      act(openTab);
      expect(waitingRows()).toEqual([expect.stringContaining("Waiting iss-ci")]);
    });

    it("lists a report whose request still waits only there, however unread", () => {
      listData.subscribed = ["iss-ci"];
      listData.active = [
        item({
          id: "n-approved",
          issue_id: "iss-ci",
          type: "new_comment",
          actor_type: "agent",
          read: false,
          details: { squad_result: "true", request_waiting: "true" },
        }),
      ];
      listData.waiting = [waitOn("iss-ci")];
      const view = render(page());
      expect(document.querySelector('[data-slot="v1-inbox-needs-me"]')?.textContent).not.toContain("n-approved");
      expect(tab("inbox")).not.toHaveTextContent("1");
      expect(tab("waiting")).toHaveTextContent("1");

      // The wait ended without a run: the report is all there is to show.
      listData.waiting = [];
      view.rerender(page());
      expect(document.querySelector('[data-slot="v1-inbox-needs-me"]')?.textContent).toContain("n-approved");
    });

    it("keeps both counts the same on every tab and under a filter", () => {
      listData.active = [
        item({ id: "n-status", issue_id: "iss-status", type: "status_changed", actor_type: "agent", read: false }),
        item({ id: "n-new", issue_id: "iss-new", type: "mentioned", actor_type: "member", read: false }),
      ];
      listData.waiting = [waitOn("iss-status")];
      useInboxFilterStore.getState().setAgent("workspace-1", "running");
      render(page());
      for (const id of ["inbox", "waiting", "snoozed", "archived"]) {
        act(() => tab(id)!.click());
        expect(tab("waiting"), id).toHaveTextContent("1");
        expect(tab("inbox"), id).toHaveTextContent("1");
      }
    });

    it("opens the issue itself, which reads its notifications, and keeps it open when its agent resumes", () => {
      listData.subscribed = ["iss-ci", "iss-merge"];
      listData.waiting = [waitOn("iss-ci"), waitOn("iss-merge", { created_at: "2026-12-23T09:00:00Z" })];
      searchParams = new URLSearchParams("view=waiting");
      const view = render(page());

      act(() => (document.querySelector('[data-slot="v1-inbox-waiting"] li > [role="button"]') as HTMLElement).click());
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=waiting&issue=iss-ci");
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-ci");
      expect(issueDetailProps.at(-1)?.readsInbox).toBe(true);
      replace.mockClear();

      listData.tasks = [running("iss-ci")];
      view.rerender(page());
      expect(waitingRows()).toEqual([expect.stringContaining("Waiting iss-merge")]);
      expect(tab("waiting")).toHaveTextContent("1");
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-ci");
      expect(replace).not.toHaveBeenCalled();
    });

    it("sends a link to a waiting issue here, once its waits have loaded", () => {
      listData.subscribed = ["iss-ci"];
      listData.waitingLoading = true;
      searchParams = new URLSearchParams("issue=iss-ci");
      const view = render(page());
      expect(replace).not.toHaveBeenCalled();

      listData.waitingLoading = false;
      listData.waiting = [waitOn("iss-ci")];
      view.rerender(page());
      expect(replace.mock.calls).toEqual([["/acme/inbox?view=waiting&issue=iss-ci"]]);
      expect(tab("waiting")).toHaveAttribute("aria-selected", "true");
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-ci");
    });

    it.each([
      ["have loaded", false],
      ["load after the page", true],
    ])("opens a link on a phone whose filter hides the waiting issue, when its waits %s", (_, late) => {
      layout.width = PHONE;
      listData.active = [item({ id: "n-status", issue_id: "iss-status", type: "status_changed", actor_type: "agent" })];
      listData.waiting = [waitOn("iss-status")];
      listData.waitingLoading = late;
      useInboxFilterStore.getState().setAgent("workspace-1", "running");
      searchParams = new URLSearchParams("issue=iss-status");
      const view = render(page());
      if (late) {
        expect(replace).not.toHaveBeenCalled();
        listData.waitingLoading = false;
        view.rerender(page());
      }
      expect(replace.mock.calls).toEqual([["/acme/inbox?view=waiting&issue=iss-status"]]);
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-status");
    });

    it("still lets go of a link its filter hides when the issue is not waiting", () => {
      layout.width = PHONE;
      listData.active = [item({ id: "n-status", issue_id: "iss-status", type: "status_changed", actor_type: "agent" })];
      listData.waitingLoading = true;
      useInboxFilterStore.getState().setAgent("workspace-1", "running");
      searchParams = new URLSearchParams("issue=iss-status");
      const view = render(page());
      listData.waitingLoading = false;
      view.rerender(page());
      expect(replace.mock.calls).toEqual([["/acme/inbox"]]);
    });

    it("acts on a waiting issue's notification and leaves the issue open", () => {
      listData.subscribed = ["iss-status", "iss-ci"];
      listData.active = [
        item({ id: "n-status", issue_id: "iss-status", type: "status_changed", actor_type: "agent" }),
        item({ id: "n-new", issue_id: "iss-new", type: "mentioned", actor_type: "member" }),
      ];
      listData.waiting = [waitOn("iss-status"), waitOn("iss-ci", { created_at: "2026-12-23T09:00:00Z" })];
      searchParams = new URLSearchParams("view=waiting&issue=iss-status");
      render(page());

      act(() => rowActions!.onMarkUnread("n-status"));
      expect(markUnreadMutate).toHaveBeenCalledWith("n-status", expect.anything());
      act(() => rowActions!.onAction("n-status"));
      expect(archiveMutate).toHaveBeenCalledTimes(1);
      fireEvent.keyDown(document, { key: "u" });
      expect(markUnreadMutate).toHaveBeenCalledTimes(2);
      fireEvent.keyDown(document, { key: "e" });
      expect(archiveMutate).toHaveBeenCalledTimes(2);
      expect(archiveMutate.mock.calls.map(([id]) => id)).toEqual(["n-status", "n-status"]);
      expect(inboxCommands().item?.id).toBe("n-status");

      expect(replace).not.toHaveBeenCalled();
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-status");
    });

    it("has no notification to act on for a waiting issue without one", () => {
      listData.subscribed = ["iss-ci"];
      listData.active = [item({ id: "n-new", issue_id: "iss-new", type: "mentioned", actor_type: "member" })];
      listData.waiting = [waitOn("iss-ci")];
      searchParams = new URLSearchParams("view=waiting&issue=iss-ci");
      render(page());
      fireEvent.keyDown(document, { key: "u" });
      fireEvent.keyDown(document, { key: "e" });
      expect(markUnreadMutate).not.toHaveBeenCalled();
      expect(archiveMutate).not.toHaveBeenCalled();
      expect(inboxCommands().item).toBeNull();
    });

    it("does not switch tabs under a reader whose open task starts waiting", () => {
      listData.subscribed = ["iss-run"];
      listData.tasks = [running("iss-run")];
      const view = render(page());
      fireEvent.click(screen.getByTestId("working-row-iss-run"));
      replace.mockClear();

      listData.tasks = [];
      listData.waiting = [waitOn("iss-run")];
      view.rerender(page());
      expect(screen.queryByTestId("working-row-iss-run")).not.toBeInTheDocument();
      expect(tab("waiting")).toHaveTextContent("1");
      expect(tab("inbox")).toHaveAttribute("aria-selected", "true");
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-run");
      expect(replace).not.toHaveBeenCalled();
    });

    it("leaves out teammates' waits, also while Working shows the whole workspace", () => {
      listData.v1Prefs = { inboxWorkingScope: "workspace", inboxWorkingOthersCollapsed: false };
      listData.tasks = [running("iss-other-run")];
      listData.waiting = [waitOn("iss-other")];
      const view = render(page());
      expect(screen.getByTestId("working-row-iss-other-run")).toBeInTheDocument();
      expect(tab("waiting")).not.toHaveTextContent("1");
      act(openTab);
      expect(waitingRows()).toEqual([]);

      listData.subscribed = ["iss-ci"];
      listData.waiting = [waitOn("iss-other"), waitOn("iss-ci")];
      view.rerender(page());
      expect(waitingRows()).toEqual([expect.stringContaining("Waiting iss-ci")]);
      expect(tab("waiting")).toHaveTextContent("1");
    });

    describe("a teammate's task open from Working", () => {
      const readTeammatesTask = () => {
        listData.v1Prefs = { inboxWorkingScope: "workspace", inboxWorkingOthersCollapsed: false };
        listData.tasks = [running("iss-other")];
        const view = render(page());
        fireEvent.click(screen.getByTestId("working-row-iss-other"));
        expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=iss-other");
        replace.mockClear();
        listData.tasks = [];
        listData.waiting = [waitOn("iss-other")];
        return view;
      };

      it("stays open on its tab when it starts waiting", () => {
        const view = readTeammatesTask();
        view.rerender(page());
        expect(screen.queryByTestId("working-row-iss-other")).not.toBeInTheDocument();
        expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-other");
        expect(tab("inbox")).toHaveAttribute("aria-selected", "true");
        expect(tab("waiting")).not.toHaveTextContent("1");
        expect(replace).not.toHaveBeenCalled();
      });

      it("closes when it is deleted before the waits refresh", () => {
        const view = readTeammatesTask();
        view.rerender(page());
        act(() => useInboxSelectionStore.getState().forgetRows("workspace-1", ["iss-other"]));
        expect(screen.queryByTestId("issue-detail")).not.toBeInTheDocument();
        expect(replace.mock.calls).toEqual([["/acme/inbox"]]);
      });

      it("opens on its issue page when the reader comes back to it", () => {
        readTeammatesTask().unmount();
        searchParams = new URLSearchParams("issue=iss-other");
        render(page());
        expect(replace.mock.calls).toEqual([["/acme/issues/iss-other"]]);
      });
    });

    it.each([DESKTOP, PHONE])("sends a link to a teammate's waiting issue to its issue page (%ipx)", (width) => {
      layout.width = width;
      listData.v1Prefs = { inboxWorkingScope: "workspace" };
      listData.waiting = [waitOn("iss-other")];
      searchParams = new URLSearchParams("issue=iss-other");
      render(page());
      expect(replace.mock.calls).toEqual([["/acme/issues/iss-other"]]);
    });

    it("keeps a teammate's waiting issue open from a link that names this tab", () => {
      listData.v1Prefs = { inboxWorkingScope: "workspace" };
      listData.waiting = [waitOn("iss-other")];
      searchParams = new URLSearchParams("view=waiting&issue=iss-other");
      render(page());
      expect(waitingRows()).toEqual([]);
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("iss-other");
      expect(replace).not.toHaveBeenCalled();
    });

    it("offers a retry rather than an empty list when the waits cannot load", () => {
      listData.waitingFailed = true;
      searchParams = new URLSearchParams("view=waiting");
      render(page());
      expect(document.querySelector('[data-slot="v1-inbox-waiting"]')).toBeNull();
      expect(document.querySelectorAll('[data-slot="empty"]')).toHaveLength(0);
      expect(tab("waiting")).toHaveAttribute("aria-selected", "true");
    });

    it("does not exist without Multica 1.0, or for guests", () => {
      searchParams = new URLSearchParams("view=waiting");
      permission.guest = true;
      const guest = render(page());
      expect(tab("waiting")).toBeNull();
      expect(tab("inbox")).toHaveAttribute("aria-selected", "true");
      guest.unmount();

      permission.guest = false;
      layout.width = PHONE;
      render(page(false));
      expect(tab("waiting")).toBeNull();
      expect(tab("inbox")).toHaveAttribute("aria-selected", "true");
    });
  });

  it("keeps reading a workspace teammate's Working task after it finishes and leaves Working, until the user navigates away", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingOthersCollapsed: false,
    };
    listData.active = [
      item({ id: "inbox-needs", issue_id: "issue-needs", title: "Needs me item", read: false }),
    ];
    listData.tasks = [
      {
        id: "task-other",
        issue_id: "issue-other",
        agent_id: "agent-2",
        status: "running",
        started_at: "2026-12-23T10:10:00Z",
        issue_title: "Teammate task",
        issue_identifier: "MUL-99",
      } as AgentTask,
    ];

    try {
      const view = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      // Click the teammate's running task in Working.
      fireEvent.click(screen.getByTestId("working-row-issue-other"));
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-other");
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-other");
      replace.mockClear();

      // The teammate's task finishes: it leaves the live Working shelf, with no inbox notification for the viewer.
      listData.tasks = [];
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      // Left Working list removes the finished entry, while the right detail stays open without clearing or redirecting.
      expect(screen.queryByTestId("working-row-issue-other")).not.toBeInTheDocument();
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-other");
      expect(replace).not.toHaveBeenCalled();

      // Moving to another item releases the retained working issue cleanly.
      fireEvent.click(screen.getByRole("button", { name: "inbox-needs" }));
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-needs");
      expect(useInboxSelectionStore.getState().keptWorkingIssueKeyByWorkspace["workspace-1"]).toBeUndefined();
    } finally {
      listData.v1Prefs = undefined;
      listData.tasks = [];
    }
  });

  it("keeps reading a subscribed Working task without a live notification across completion and seamlessly hands off when a new notification arrives", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "mine",
    };
    listData.subscribed = ["issue-sub"];
    listData.tasks = [
      {
        id: "task-sub",
        issue_id: "issue-sub",
        agent_id: "agent-1",
        status: "running",
        started_at: "2026-12-23T10:15:00Z",
        issue_title: "Subscribed task",
        issue_identifier: "MUL-101",
      } as AgentTask,
    ];

    try {
      const view = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      fireEvent.click(screen.getByTestId("working-row-issue-sub"));
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-sub");
      replace.mockClear();

      // Task finishes before any inbox:new notification arrives (or silently without one).
      listData.tasks = [];
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(screen.queryByTestId("working-row-issue-sub")).not.toBeInTheDocument();
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-sub");
      expect(replace).not.toHaveBeenCalled();

      // A follow-up notification arrives for the same issue: detail stays on issue-sub and hands off retention to inbox rows.
      listData.active = [
        item({ id: "inbox-sub-new", issue_id: "issue-sub", title: "Subscribed task", read: false }),
      ];
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-sub");
      expect(replace).not.toHaveBeenCalled();
      expect(useInboxSelectionStore.getState().keptWorkingIssueKeyByWorkspace["workspace-1"]).toBeUndefined();
    } finally {
      listData.v1Prefs = undefined;
      listData.subscribed = [];
      listData.tasks = [];
    }
  });

  it("closes a retained finished Working task when the issue is deleted via forgetRows, without redirecting to a 404", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingOthersCollapsed: false,
    };
    listData.tasks = [
      {
        id: "task-other",
        issue_id: "issue-other",
        agent_id: "agent-2",
        status: "running",
        started_at: "2026-12-23T10:10:00Z",
        issue_title: "Teammate task",
      } as AgentTask,
    ];

    try {
      const view = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      fireEvent.click(screen.getByTestId("working-row-issue-other"));
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-other");

      listData.tasks = [];
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-other");
      replace.mockClear();

      // Realtime issue:deleted calls forgetRows(wsId, [issueId]).
      act(() => {
        useInboxSelectionStore.getState().forgetRows("workspace-1", ["issue-other"]);
      });

      expect(screen.queryByTestId("issue-detail")).not.toBeInTheDocument();
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox");
      expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-other");
    } finally {
      listData.v1Prefs = undefined;
      listData.tasks = [];
    }
  });

  it("does not re-hold a deleted Working task when forgetRows arrives before the agent task snapshot refreshes", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingOthersCollapsed: false,
    };
    listData.tasks = [
      {
        id: "task-other",
        issue_id: "issue-other",
        agent_id: "agent-2",
        status: "running",
        started_at: "2026-12-23T10:10:00Z",
        issue_title: "Teammate task",
      } as AgentTask,
    ];

    try {
      const view = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      fireEvent.click(screen.getByTestId("working-row-issue-other"));
      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-other");
      expect(useInboxSelectionStore.getState().keptWorkingIssueKeyByWorkspace["workspace-1"]).toBe(
        "issue-other",
      );
      replace.mockClear();

      // Realtime issue:deleted arrives while `listData.tasks` still carries the deleted issue.
      act(() => {
        useInboxSelectionStore.getState().forgetRows("workspace-1", ["issue-other"]);
      });
      // Must NOT re-hold the deleted issue just because the stale task snapshot still lists it.
      expect(
        useInboxSelectionStore.getState().keptWorkingIssueKeyByWorkspace["workspace-1"],
      ).toBeUndefined();

      // Once the task snapshot refreshes and removes the deleted issue, detail closes cleanly.
      listData.tasks = [];
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(screen.queryByTestId("issue-detail")).not.toBeInTheDocument();
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox");
      expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-other");
    } finally {
      listData.v1Prefs = undefined;
      listData.tasks = [];
    }
  });

  it("does not hold an inbox-backed Working issue when its issue is deleted before the task snapshot refreshes", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
      inboxWorkingOthersCollapsed: false,
    };
    listData.active = [
      item({ id: "inbox-running", issue_id: "issue-running", title: "Running inbox issue", read: true }),
    ];
    listData.tasks = [
      {
        id: "task-running",
        issue_id: "issue-running",
        agent_id: "agent-1",
        status: "running",
        started_at: "2026-12-23T10:10:00Z",
        issue_title: "Running inbox issue",
      } as AgentTask,
    ];
    searchParams = new URLSearchParams("issue=issue-running");

    try {
      const view = render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-running");
      replace.mockClear();

      // onInboxIssueDeleted prunes the inbox row and forgets held rows while the task snapshot is still stale.
      listData.active = [];
      act(() => {
        useInboxSelectionStore.getState().forgetRows("workspace-1", ["issue-running"]);
      });
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(
        useInboxSelectionStore.getState().keptWorkingIssueKeyByWorkspace["workspace-1"],
      ).toBeUndefined();

      // Task snapshot refreshes afterwards -> detail closes and returns to /acme/inbox.
      listData.tasks = [];
      view.rerender(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(screen.queryByTestId("issue-detail")).not.toBeInTheDocument();
      expect(replace).toHaveBeenLastCalledWith("/acme/inbox");
      expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-running");
    } finally {
      listData.v1Prefs = undefined;
      listData.active = [];
      listData.tasks = [];
    }
  });

  it("still redirects a fresh deep link for an already-finished non-inbox Working issue to its issue detail page", () => {
    reset();
    layout.width = DESKTOP;
    listData.v1Prefs = {
      inboxWorkingScope: "workspace",
    };
    searchParams = new URLSearchParams("issue=issue-already-done");

    try {
      render(
        <SidebarProvider>
          <AppShellProvider v1Enabled>
            <InboxPage />
          </AppShellProvider>
        </SidebarProvider>,
      );

      expect(replace).toHaveBeenCalledWith("/acme/issues/issue-already-done");
    } finally {
      listData.v1Prefs = undefined;
    }
  });
});

// Multica 1.0: a row opens at the notification it shows (MUL-12153).
describe("InboxPage opening a Multica 1.0 row", () => {
  const at = (minute: number) => `2026-12-23T10:0${minute}:00Z`;
  const comment = (id: string, minute: number, over: Partial<InboxItem> = {}) =>
    item({ id, read: false, created_at: at(minute), details: { comment_id: `c-${id}` }, ...over });
  const page = () => (
    <SidebarProvider>
      <AppShellProvider v1Enabled>
        <InboxPage />
      </AppShellProvider>
    </SidebarProvider>
  );
  const target = () => {
    const props = issueDetailProps.at(-1);
    return props?.highlightAppRequestId ?? props?.highlightCommentId;
  };
  const readAll = () => {
    listData.active = listData.active.map((current) => ({ ...current, read: true }));
  };

  beforeEach(() => {
    reset();
    layout.width = DESKTOP;
    configStore.setState({ featureFlags: { [COMPOSIO_MCP_APPS_FLAG]: true } });
  });
  afterEach(() => {
    searchParams = new URLSearchParams();
    configStore.setState({ featureFlags: {} });
    reset();
  });

  it.each<[string, () => InboxItem[], string | undefined]>([
    ["a question asked after an unread comment", () => [comment("a", 1), comment("b", 2, { type: "agent_question" })], "c-b"],
    ["a question with a later comment", () => [comment("a", 1, { type: "agent_question" }), comment("b", 2)], "c-a"],
    ["a mention after an unread comment", () => [comment("a", 1), comment("b", 2, { type: "mentioned" })], "c-b"],
    ["a failed run after an unread comment", () => [comment("a", 1), comment("b", 2, { type: "task_failed", details: { task_id: "run-b" } })], "run-b"],
    ["the newest of two updates", () => [comment("a", 1), comment("b", 2)], "c-b"],
    ["a reaction", () => [comment("a", 1), comment("b", 2, { type: "reaction_added" })], "c-b"],
    ["a status change, without borrowing a comment", () => [comment("a", 1), comment("b", 2, { type: "status_changed", details: null })], undefined],
  ])("lands on %s, the same before and after reading", (_name, items, expected) => {
    listData.active = items();
    const view = render(page());
    fireEvent.click(screen.getByTestId("row"));
    expect(screen.getByTestId("issue-detail")).toBeInTheDocument();
    expect(target()).toBe(expected);
    readAll();
    view.rerender(page());
    expect(target()).toBe(expected);
    const token = issueDetailProps.at(-1)?.highlightRequestToken;
    fireEvent.click(screen.getByTestId("row"));
    expect(issueDetailProps.at(-1)?.highlightRequestToken).not.toBe(token);
    expect(target()).toBe(expected);
  });

  it("lands on what the filter left", () => {
    listData.active = [comment("a", 1), comment("b", 2, { type: "mentioned" }), comment("c", 3)];
    useInboxFilterStore.getState().toggleFilterValue("workspace-1", "type", "mention");
    render(page());
    fireEvent.click(screen.getByTestId("row"));
    expect(target()).toBe("c-b");
    readAll();
    fireEvent.click(screen.getByTestId("row"));
    expect(target()).toBe("c-b");
  });

  it("lands on a pending approval under a later comment, and reads the issue through its newest row", () => {
    listData.active = [
      comment("approval", 1, { type: "app_action_requested", details: { request_id: "request-1" } }),
      comment("b", 2),
    ];
    listData.pendingAppRequests = [{ id: "request-1", issue_id: "issue-1", status: "pending", can_decide: true } as AppRequest];
    render(page());
    fireEvent.click(screen.getByTestId("row"));
    expect(issueDetailProps.at(-1)?.highlightAppRequestId).toBe("request-1");
    expect(issueDetailProps.at(-1)?.highlightCommentId).toBeUndefined();
    expect(markReadMutate).toHaveBeenCalledWith("b", expect.anything());
  });

  it("stays where the reader is when something new arrives on the open issue", () => {
    listData.active = [comment("a", 1)];
    const view = render(page());
    fireEvent.click(screen.getByTestId("row"));
    expect(target()).toBe("c-a");
    const token = issueDetailProps.at(-1)?.highlightRequestToken;

    listData.active = [...listData.active, comment("q", 3, { type: "agent_question" })];
    view.rerender(page());
    expect(target()).toBe("c-a");
    listData.active = [...listData.active, comment("p", 4, { type: "app_action_requested", details: { request_id: "request-1" } })];
    listData.pendingAppRequests = [{ id: "request-1", issue_id: "issue-1", status: "pending", can_decide: true } as AppRequest];
    view.rerender(page());
    expect(target()).toBe("c-a");
    expect(issueDetailProps.at(-1)?.highlightRequestToken).toBe(token);
  });

  it("opens a Working row as the issue, and stays there when its result arrives", () => {
    listData.active = [comment("a", 1, { read: true })];
    listData.tasks = [{ id: "t", issue_id: "issue-1", agent_id: "agent-1", status: "running", issue_title: "Busy" } as AgentTask];
    const view = render(page());
    fireEvent.click(screen.getByTestId("working-row-issue-1"));
    expect(screen.getByTestId("issue-detail")).toBeInTheDocument();
    expect(target()).toBeUndefined();
    listData.active = [...listData.active, comment("b", 2)];
    listData.tasks = [];
    view.rerender(page());
    expect(target()).toBeUndefined();
  });

  it("stays put when a followed running issue gets its first notification", () => {
    listData.subscribed = ["issue-1"];
    listData.tasks = [{ id: "t", issue_id: "issue-1", agent_id: "agent-1", status: "running", issue_title: "Busy" } as AgentTask];
    const view = render(page());
    fireEvent.keyDown(document, { key: "j" });
    expect(screen.getByTestId("issue-detail")).toHaveTextContent("issue-1");
    listData.active = [comment("a", 1)];
    listData.tasks = [];
    view.rerender(page());
    expect(target()).toBeUndefined();
  });

  it("waits to land until it knows what the row shows", () => {
    listData.active = [comment("a", 1, { type: "mentioned" }), comment("b", 2)];
    listData.tasksLoading = true;
    searchParams = new URLSearchParams("issue=issue-1");
    const view = render(page());
    expect(target()).toBeUndefined();
    listData.tasksLoading = false;
    view.rerender(page());
    expect(target()).toBe("c-a");
  });

  it("opens an archived row at its own place only", () => {
    searchParams = new URLSearchParams("view=archived&issue=issue-1");
    listData.archived = [
      item({ archived: true, type: "status_changed", details: { comment_id: "c-other" }, comment_id_borrowed: true }),
    ];
    const view = render(page());
    expect(screen.getByTestId("issue-detail")).toBeInTheDocument();
    expect(target()).toBeUndefined();
    view.unmount();
    listData.archived = [item({ archived: true, type: "mentioned", details: { comment_id: "c-own" } })];
    render(page());
    expect(target()).toBe("c-own");
  });
});
