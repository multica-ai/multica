import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { configStore } from "@multica/core/config";
import { myPendingAppRequestsOptions } from "@multica/core/connected-apps";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { type InboxBarAction, noteInboxAutoArchive, noteInboxBarAction } from "@multica/core/inbox/auto-archive";
import { useInboxFilterStore } from "@multica/core/inbox/filter-store";
import { inboxListOptions, snoozedInboxOptions } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import { childIssuesOptions, issueDetailOptions, issueSubscribersOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Agent, AgentTask, AppRequest, InboxItem, Issue, SnoozedInboxIssue } from "@multica/core/types";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { renderWithI18n } from "../../../test/i18n";
import { AppShellProvider } from "../../../layout/app-shell-context";
import { NavigationProvider, type NavigationAdapter } from "../../../navigation";
import { takeInboxUndo } from "../../../inbox/components/inbox-undo-toast";
import { InboxArchivedBar } from "../../../inbox/components/inbox-bar";
import { IssueInboxBar, IssueInboxMoreMenuItems, IssueSnoozeBar } from "../issue-inbox-actions";

const state = vi.hoisted(() => ({
  archiveInbox: vi.fn(),
  unarchiveInbox: vi.fn(() => Promise.resolve({ archived: false, count: 1 })),
  markDoneArchive: vi.fn(),
  unsubscribeArchive: vi.fn(),
  isGuest: false,
  markRead: vi.fn<(id: string) => Promise<InboxItem>>(),
  markUnread: vi.fn<(id: string) => Promise<InboxItem>>(),
  snooze: vi.fn(() => Promise.resolve()),
  unsnooze: vi.fn(() => Promise.resolve()),
  snoozeIssue: vi.fn(() => Promise.resolve({ issue_id: "issue-1", item_id: "n-new", snoozed_until: "", count: 1, created: true })),
  unsnoozeIssue: vi.fn(() => Promise.resolve({ issue_id: "issue-1", count: 0, discarded: 1 })),
}));

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => state.isGuest }));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "member-1" } };
  return { useAuthStore: Object.assign((selector: (s: typeof state) => unknown) => selector(state), { getState: () => state }) };
});
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});
// Archive and read-state writes use the real mutations, so the tests see
// React Query drop per-call callbacks when navigation replaces the header.
vi.mock("@multica/core/inbox/mutations", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/inbox/mutations")>()),
  useMarkDoneArchiveInbox: () => ({ mutate: state.markDoneArchive }),
  undoMarkDoneArchiveInbox: vi.fn(),
  useUnsubscribeArchiveInbox: () => ({ mutate: state.unsubscribeArchive }),
  undoUnsubscribeArchiveInbox: vi.fn(),
  useSnoozeInbox: () => ({ mutateAsync: state.snooze }),
  useUnsnoozeInbox: () => ({ mutateAsync: state.unsnooze }),
  useSnoozeInboxIssue: () => ({ mutateAsync: state.snoozeIssue }),
  useUnsnoozeInboxIssue: () => ({ mutateAsync: state.unsnoozeIssue }),
  cachedInboxSnoozedUntil: () => null,
  cachedIssueSnoozedUntil: () => null,
}));

function item(overrides: Partial<InboxItem> & { id: string }): InboxItem {
  return {
    workspace_id: "ws",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: null,
    title: "Issue title",
    body: null,
    issue_status: "in_progress",
    issue_priority: "none",
    read: true,
    archived: false,
    created_at: "2026-11-10T08:00:00Z",
    details: null,
    ...overrides,
  };
}

const SNOOZED_AT = "2026-11-12T09:00:00Z";

const ROWS = [
  item({ id: "n-1", issue_id: "issue-1", created_at: "2026-11-12T08:00:00Z" }),
  item({ id: "n-2", issue_id: "issue-2", created_at: "2026-11-11T08:00:00Z", details: { comment_id: "c-9" } }),
];

/** Mirrors BreadcrumbHeader hosting IssueInboxBar + unified ⋯ dropdown. */
function HeaderHarness({ issueId }: { issueId: string }) {
  const [menuOpen, setMenuOpen] = useState(false);
  return (
    <header>
      <IssueInboxBar issueId={issueId} onOpenMoreMenu={() => setMenuOpen(true)} />
      <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
        <DropdownMenuTrigger render={<button type="button" aria-label="More actions">⋯</button>} />
        <DropdownMenuContent>
          <IssueInboxMoreMenuItems issueId={issueId} />
          <DropdownMenuItem>Copy link</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </header>
  );
}

function setup({
  rows = ROWS,
  issueId = "issue-1",
  snoozed = [],
  tasks = [],
  pendingAppRequests = [],
  v1Enabled = false,
  theirs = false,
  children = [],
}: {
  rows?: InboxItem[];
  issueId?: string;
  snoozed?: SnoozedInboxIssue[];
  tasks?: AgentTask[];
  pendingAppRequests?: AppRequest[];
  v1Enabled?: boolean;
  /** The viewer follows the issue, and someone else owns it. */
  theirs?: boolean;
  children?: Partial<Issue>[];
} = {}) {
  const nav: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/inbox",
    searchParams: new URLSearchParams({ issue: issueId }),
    hash: "",
    getShareableUrl: (path) => path,
  };
  setApiInstance({
    markInboxRead: state.markRead,
    markInboxUnread: state.markUnread,
    archiveInbox: state.archiveInbox,
    unarchiveInbox: state.unarchiveInbox,
    listInbox: async () => rows,
    listSnoozedInbox: async () => snoozed,
    getInboxUnreadSummary: async () => [],
    getAgentTaskSnapshot: async () => tasks,
    listChildIssues: async () => ({ issues: children }),
    listAppRequests: async () => ({ requests: pendingAppRequests, next_before: null }),
    getBaseUrl: () => "",
  } as unknown as ApiClient);
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } },
  });
  qc.setQueryData(inboxListOptions("ws").queryKey, rows);
  qc.setQueryData(snoozedInboxOptions("ws").queryKey, snoozed);
  qc.setQueryData(agentTaskSnapshotOptions("ws").queryKey, tasks);
  qc.setQueryData(myPendingAppRequestsOptions("ws").queryKey, pendingAppRequests);
  if (theirs) {
    qc.setQueryData(issueDetailOptions("ws", issueId).queryKey, {
      id: issueId,
      assignee_type: "member",
      assignee_id: "member-other",
    } as Issue);
    qc.setQueryData(agentListOptions("ws").queryKey, []);
    qc.setQueryData(issueSubscribersOptions(issueId).queryKey, [
      { issue_id: issueId, user_type: "member", user_id: "member-1", reason: "commenter", created_at: SNOOZED_AT },
    ]);
    qc.setQueryData(childIssuesOptions("ws", issueId).queryKey, children as Issue[]);
  }
  const page = (id: string | null) => {
    const content = id ? <HeaderHarness issueId={id} /> : <span>Next issue</span>;
    return (
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>
          {v1Enabled ? <AppShellProvider v1Enabled>{content}</AppShellProvider> : content}
        </NavigationProvider>
      </QueryClientProvider>
    );
  };
  const { rerender } = renderWithI18n(page(issueId));
  /** The route reaching another issue, which the same header then shows. */
  const arrive = (id: string) => rerender(page(id));
  /** The next page replacing this one, taking the header with it. */
  const leave = () => rerender(page(null));
  return Object.assign(nav, { arrive, leave, qc });
}

/** An archive request the test settles by hand, after the header is gone. */
function pendingArchive() {
  let settle!: { resolve: (item: InboxItem) => void; reject: (err: Error) => void };
  state.archiveInbox.mockImplementation(
    () => new Promise<InboxItem>((resolve, reject) => (settle = { resolve, reject })),
  );
  return {
    resolve: () => act(async () => settle.resolve(item({ id: "n-1", archived: true }))),
    reject: (err: Error) => act(async () => settle.reject(err)),
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  state.isGuest = false;
  state.archiveInbox.mockImplementation(async (id: string) => item({ id, archived: true }));
  state.markRead.mockImplementation(async (id: string) => item({ id, read: true }));
  state.markUnread.mockImplementation(async (id: string) => item({ id, read: false }));
  useInboxSelectionStore.setState({
    heldRows: {},
    leftRowKeyByWorkspace: {},
    lastClearedByWorkspace: {},
    manualUnreadIdByWorkspace: {},
  });
  useInboxFilterStore.getState().clearFilters("ws");
});
afterEach(() => {
  cleanup();
  // Mocked toasts never close, so the last one's undo would answer Z in the next test.
  takeInboxUndo();
});

describe("IssueInboxBar", () => {
  it.each([
    { read: true, action: "Mark as unread", method: "markUnread" as const },
    { read: false, action: "Mark as read", method: "markRead" as const },
  ])("reports $action failure after the header unmounts", async ({ read, action, method }) => {
    let reject!: (error: Error) => void;
    state[method].mockImplementation(() => new Promise<InboxItem>((_resolve, fail) => { reject = fail; }));
    const nav = setup({ rows: [{ ...ROWS[0]!, read }, ROWS[1]!] });
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: new RegExp(`^${action}`) }));
    await waitFor(() => expect(state[method]).toHaveBeenCalledWith("n-1"));
    nav.leave();
    expect(nav.qc.isMutating()).toBe(1);
    await act(async () => reject(new Error("Read state could not be saved")));
    expect(toast.error).toHaveBeenCalledExactlyOnceWith("Read state could not be saved");
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace.ws).toBeUndefined();
  });

  it("keeps the last row on a later side-effect archive after snooze fails", async () => {
    state.snooze.mockRejectedValueOnce(new Error("snooze failed"));
    const nav = setup({ rows: [ROWS[0]!] });
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    fireEvent.click(await screen.findByRole("menuitem", { name: /^An hour from now/ }));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("snooze failed"));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toBeUndefined();

    // Still reading the issue (now still in Inbox), a later side-effect archive keeps it.
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, []));
    expect(await screen.findByText("Archived")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Undo archive" })).toBeInTheDocument();
  });

  it("keeps the last row on a later side-effect archive after undoing snooze", async () => {
    const nav = setup({ rows: [ROWS[0]!] });
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    fireEvent.click(await screen.findByRole("menuitem", { name: /^An hour from now/ }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledOnce());
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, []));

    const options = vi.mocked(toast.success).mock.calls[0]![1] as unknown as { action: { onClick: () => void } };
    await act(async () => options.action.onClick());
    expect(state.unsnooze).toHaveBeenCalledWith({ id: "n-1", read: true });
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toBeUndefined();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[0]!]));
    expect(await screen.findByRole("button", { name: "Archive" })).toBeInTheDocument();

    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, []));
    expect(await screen.findByText("Archived")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Undo archive" })).toBeInTheDocument();
  });

  it("stays on the open issue until the next notification's issue arrives", async () => {
    const nav = setup();
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(state.archiveInbox).toHaveBeenLastCalledWith("n-1"));

    nav.arrive("issue-2");
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(state.archiveInbox).toHaveBeenLastCalledWith("n-2"));
  });

  it("stays out once the issue has left the Inbox", () => {
    setup({ rows: [ROWS[1]!] });
    expect(screen.queryByRole("button", { name: "Archive" })).toBeNull();
  });

  it("renders open triage actions with distinct hierarchy (icon-only ghost Snooze, labeled secondary Archive) and keeps Mark as done out of the bar", async () => {
    setup();
    const bar = document.querySelector<HTMLElement>("[data-inbox-bar]")!;
    expect(bar.querySelectorAll('[data-slot="button"][data-variant="default"]')).toHaveLength(0);
    expect(bar.querySelectorAll('[data-slot="button"][data-variant="outline"]')).toHaveLength(0);
    const archive = screen.getByRole("button", { name: "Archive" });
    const snooze = screen.getByRole("button", { name: "Snooze" });
    expect(screen.queryByRole("button", { name: "Mark as done & archive" })).toBeNull();

    expect(snooze).toHaveAttribute("data-variant", "ghost");
    expect(snooze).toHaveAttribute("data-size", "icon-sm");
    expect(snooze.textContent).toBe("");

    expect(archive).toHaveAttribute("data-variant", "secondary");
    expect(archive).toHaveAttribute("data-size", "sm");
    expect(archive).toHaveTextContent("Archive");

    expect(within(archive).queryByText("E")).toBeNull();
    expect(within(snooze).queryByText("H")).toBeNull();
    // No separate More or Mark as done button inside the bar: those live in the unified header ⋯ menu.
    expect(within(bar).getAllByRole("button")).toEqual([snooze, archive]);

    await act(async () => {
      fireEvent.pointerEnter(archive, { pointerType: "mouse" });
      fireEvent.mouseEnter(archive);
      fireEvent.mouseMove(archive);
    });
    await waitFor(() => {
      const tip = document.querySelector("[data-slot=tooltip-content]");
      expect(tip).toHaveTextContent("Archive");
      expect(tip).toHaveTextContent("E");
    });
  });

  it("moves on with Next as a quiet secondary action, without button-face keycaps", async () => {
    const nav = setup();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    const next = await screen.findByRole("button", { name: "Next" });
    expect(next).toHaveAttribute("data-variant", "secondary");
    const undo = screen.getByRole("button", { name: "Undo archive" });
    expect(undo).toHaveAttribute("data-variant", "ghost");
    expect(within(next).queryByText("E")).toBeNull();
    expect(within(undo).queryByText("Z")).toBeNull();
  });

  it("renders Move back to Inbox in archived view as a quiet secondary action", () => {
    const onRestore = vi.fn();
    renderWithI18n(<InboxArchivedBar onRestore={onRestore} />);
    const restore = screen.getByRole("button", { name: "Move back to Inbox" });
    expect(restore).toHaveAttribute("data-variant", "secondary");
    fireEvent.click(restore);
    expect(onRestore).toHaveBeenCalledTimes(1);
  });

  describe("after an action from the header archives the notification", () => {
    /** The header's action, then the server's archive of it as the user's own. */
    const actFromBar = (nav: ReturnType<typeof setup>, action: InboxBarAction) => {
      noteInboxBarAction("issue-1", action);
      noteInboxAutoArchive({ issue_id: "issue-1", reason: "actor_acted" });
      act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    };

    it("names the status it set and undoes the archive", async () => {
      const nav = setup();
      actFromBar(nav, { type: "status", status: "in_progress" });
      expect(await screen.findByText("Changed to In Progress · Returns to Inbox on new activity")).toBeInTheDocument();
      expect(nav.push).not.toHaveBeenCalled();

      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Undo archive" })));
      expect(state.unarchiveInbox).toHaveBeenCalledWith("n-1");
    });

    it("names the new assignee", async () => {
      const nav = setup();
      nav.qc.setQueryData(agentListOptions("ws").queryKey, [{ id: "agent-nova", name: "Nova" } as Agent]);
      actFromBar(nav, { type: "assignee", assignee: { type: "agent", id: "agent-nova" } });
      expect(await screen.findByText("Reassigned to Nova · Returns to Inbox on new activity")).toBeInTheDocument();
    });

    it("names the quick action it ran", async () => {
      const nav = setup();
      actFromBar(nav, { type: "quick_action", name: "Code Review" });
      expect(await screen.findByText("Ran Code Review · Returns to Inbox on new activity")).toBeInTheDocument();
    });

    it("names the status for Done too, over the status alone", async () => {
      const nav = setup({ rows: [{ ...ROWS[0]!, issue_status: "done" }, ROWS[1]!] });
      actFromBar(nav, { type: "status", status: "done" });
      expect(await screen.findByText("Changed to Done · Returns to Inbox on new activity")).toBeInTheDocument();
    });

    it("claims nothing when the archive came from elsewhere", async () => {
      const nav = setup();
      noteInboxBarAction("issue-1", { type: "status", status: "in_progress" });
      act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
      expect(await screen.findByText("Archived")).toBeInTheDocument();
    });
  });

  it("prepends Mark unread/read into the unified header More menu above Issue actions", async () => {
    state.markRead.mockClear();
    state.markUnread.mockClear();
    useInboxSelectionStore.setState({ manualUnreadIdByWorkspace: {} });
    setup();
    expect(screen.getByRole("button", { name: "Snooze" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Mark as unread" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    expect(await screen.findByText("Notification")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: /^Mark as unread/ }));
    await waitFor(() => expect(state.markUnread).toHaveBeenCalledWith("n-1"));
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace.ws).toBe("n-1");
    cleanup();

    setup({ rows: [{ ...ROWS[0]!, read: false }, ROWS[1]!] });
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Mark as read/ }));
    await waitFor(() => expect(state.markRead).toHaveBeenCalledWith("n-1"));
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace.ws).toBeUndefined();
  });

  it("clears the manual-unread guard and reports error if mark-unread rejects after the dropdown closes", async () => {
    let rejectUnread!: (err: Error) => void;
    state.markUnread.mockImplementationOnce(
      () => new Promise<InboxItem>((_, reject) => { rejectUnread = reject; }),
    );
    useInboxSelectionStore.setState({ manualUnreadIdByWorkspace: {} });
    setup();

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Mark as unread/ }));
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace.ws).toBe("n-1");

    await act(async () => rejectUnread(new Error("Mark unread rejected")));
    expect(useInboxSelectionStore.getState().manualUnreadIdByWorkspace.ws).toBeUndefined();
    expect(toast.error).toHaveBeenCalledWith("Mark unread rejected");
  });

  it("reports error if mark-read rejects after the dropdown closes", async () => {
    let rejectRead!: (err: Error) => void;
    state.markRead.mockImplementationOnce(
      () => new Promise<InboxItem>((_, reject) => { rejectRead = reject; }),
    );
    setup({ rows: [{ ...ROWS[0]!, read: false }, ROWS[1]!] });

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Mark as read/ }));
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    await act(async () => rejectRead(new Error("Mark read rejected")));
    expect(toast.error).toHaveBeenCalledWith("Mark read rejected");
  });

  it("snoozes and moves on to the next notification", async () => {
    const nav = setup();
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    fireEvent.click(await screen.findByRole("menuitem", { name: /^An hour from now/ }));
    expect(state.snooze).toHaveBeenCalledWith({ id: "n-1", until: expect.any(Date) });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
  });

  it("shows when a snoozed issue comes back, and brings it back with the shortcut", () => {
    const until = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    setup({
      rows: [ROWS[1]!],
      snoozed: [{ issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0 }],
    });
    expect(screen.getByRole("status")).toHaveTextContent(/^Back /);
    expect(screen.queryByRole("button", { name: "Archive" })).toBeNull();

    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    expect(state.unsnooze).toHaveBeenCalledWith({ id: "n-1" });
  });

  it("keeps when a snoozed issue comes back in the tooltip, for a narrow header", async () => {
    const until = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    setup({
      rows: [ROWS[1]!],
      snoozed: [{ issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0 }],
    });
    const label = within(screen.getByRole("status")).getByText(/^Back /);
    await act(async () => {
      fireEvent.pointerEnter(label.parentElement!, { pointerType: "mouse" });
      fireEvent.mouseEnter(label.parentElement!);
      fireEvent.mouseMove(label.parentElement!);
    });
    await waitFor(() =>
      expect(document.querySelector("[data-slot=tooltip-content]")).toHaveTextContent(label.textContent!),
    );
  });

  it("stays in place once the notification leaves the Inbox some other way, with undo and the next one", async () => {
    const nav = setup();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    expect(await screen.findByText("Archived")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Archive" })).toBeNull();
    expect(nav.push).not.toHaveBeenCalled();

    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Undo archive" })));
    expect(state.unarchiveInbox).toHaveBeenCalledWith("n-1");
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("says when an issue another window snoozed comes back, and brings it back with the shortcut", async () => {
    const nav = setup();
    const until = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    act(() => {
      nav.qc.setQueryData(snoozedInboxOptions("ws").queryKey, [
        { issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0 },
      ]);
      nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]);
    });

    expect(await screen.findByRole("status")).toHaveTextContent(/^Back /);
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    expect(state.unsnooze).toHaveBeenCalledWith(expect.objectContaining({ id: "n-1" }));
    expect(state.unarchiveInbox).not.toHaveBeenCalled();
  });

  it("undoes the settled archive with Z", async () => {
    const nav = setup();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    expect(await screen.findByText("Archived")).toBeInTheDocument();

    await act(async () => fireEvent.keyDown(document, { key: "z", code: "KeyZ" }));
    expect(state.unarchiveInbox).toHaveBeenCalledWith("n-1");
  });

  it("names the status that archived it, and opens the next one", async () => {
    const nav = setup({ rows: [{ ...ROWS[0]!, issue_status: "done" }, ROWS[1]!] });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    expect(await screen.findByText("Done · Returns to Inbox on new activity")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
  });

  it("moves on with E rather than archiving again", async () => {
    const nav = setup();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    await screen.findByText("Archived");
    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
    expect(state.archiveInbox).not.toHaveBeenCalled();
  });

  it("returns the row snoozing left once the issue is brought back early", () => {
    useInboxSelectionStore.setState({ leftRowKeyByWorkspace: { ws: "issue-1" } });
    const until = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    setup({
      rows: [ROWS[1]!],
      snoozed: [{ issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0 }],
    });
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    expect(state.unsnooze).toHaveBeenCalledWith({ id: "n-1" });
    expect(useInboxSelectionStore.getState().leftRowKeyByWorkspace.ws).toBeUndefined();
  });

  it("archives and moves on to the next notification", async () => {
    const nav = setup();
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
  });

  it("still confirms the archive, with an undo, after the next issue replaces this one", async () => {
    const archive = pendingArchive();
    const nav = setup();
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
    nav.leave();
    await archive.resolve();

    expect(toast.success).toHaveBeenCalledWith(
      "Notification archived",
      expect.objectContaining({ duration: 10_000, action: { label: "Undo", onClick: expect.any(Function) } }),
    );
    expect(toast.error).not.toHaveBeenCalled();
    const undo = vi.mocked(toast.success).mock.calls.at(-1)?.[1] as unknown as { action: { onClick: () => void } };
    await act(async () => undo.action.onClick());
    expect(state.unarchiveInbox).toHaveBeenCalledWith("n-1");
    await waitFor(() => expect(nav.push).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-1"));
  });

  it("still reports a failed archive after the next issue replaces this one", async () => {
    const archive = pendingArchive();
    const nav = setup();
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalled());
    nav.leave();
    await archive.reject(new Error("Archive rejected"));

    expect(toast.error).toHaveBeenCalledWith("Archive rejected");
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("moves to Inbox Zero and records undo context when archiving the last notification", async () => {
    const nav = setup({ rows: [{ ...ROWS[0]!, issue_identifier: "MUL-9790" }] });
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toMatchObject({
      kind: "archived",
      itemId: "n-1",
      key: "issue-1",
      label: "MUL-9790",
    });
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
  });

  it("says only that the last row was archived when it auto-archives in place, and moves to Inbox Zero on E", async () => {
    const until = new Date(Date.now() + 2 * 60 * 60 * 1000).toISOString();
    const nav = setup({
      rows: [{ ...ROWS[0]!, issue_identifier: "MUL-9790" }],
      snoozed: [{ issue_id: "issue-9", item_id: "n-9", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0 }],
    });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, []));

    const bar = await screen.findByRole("status");
    expect(bar).toHaveTextContent("Archived");
    expect(bar).not.toHaveTextContent("Inbox cleared");
    expect(bar).not.toHaveTextContent("snoozed");
    expect(within(bar).getAllByRole("button").map((button) => button.getAttribute("aria-label"))).toEqual(["Undo archive"]);

    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toMatchObject({
      kind: "archived",
      itemId: "n-1",
      label: "MUL-9790",
    });
  });

  it("moves on to the next notification the Work panel lists under its filters", () => {
    useInboxFilterStore.getState().toggleUnreadOnly("ws");
    const nav = setup({
      rows: [
        ROWS[0]!,
        ROWS[1]!,
        item({ id: "n-3", issue_id: "issue-3", read: false, created_at: "2026-11-10T08:00:00Z" }),
      ],
    });
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-3");
  });

  it("leaves the issue's status to its own control", () => {
    setup();
    expect(screen.queryByRole("button", { name: "Mark as done" })).toBeNull();
  });

  it("archives with the Inbox shortcut", async () => {
    setup();
    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
  });

  // Snooze, archive and unsubscribe share the header; each key does only its own.
  async function setupTheirs() {
    const nav = setup({ theirs: true });
    await waitFor(() => expect(nav.qc.isFetching()).toBe(0));
    return nav;
  }

  it("unsubscribes and moves on with Shift+E on someone else's issue", async () => {
    const nav = await setupTheirs();
    fireEvent.keyDown(document, { key: "E", code: "KeyE", shiftKey: true });
    expect(state.unsubscribeArchive).toHaveBeenCalledWith(
      expect.objectContaining({ id: "n-1", issueId: "issue-1", scope: "issue" }),
    );
    await act(async () => {});
    expect(state.archiveInbox).not.toHaveBeenCalled();
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
  });

  it("opens the unified header menu on Shift+E when the issue has sub-issues", async () => {
    const nav = setup({ theirs: true, children: [{ id: "c1" }, { id: "c2" }] });
    await waitFor(() => expect(nav.qc.isFetching()).toBe(0));
    fireEvent.keyDown(document, { key: "E", code: "KeyE", shiftKey: true });
    expect(await screen.findByText("This issue and its 2 sub-issues")).toBeInTheDocument();
    expect(state.unsubscribeArchive).not.toHaveBeenCalled();
  });

  it("opens the unified header menu directly on Unsubscribe & archive without flashing scope when no sub-issues exist (MUL-11438)", async () => {
    await setupTheirs();
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    expect(screen.getByRole("menuitem", { name: /^Unsubscribe & archive/ })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "This issue only" })).toBeNull();
  });

  it("still only archives with E there", async () => {
    await setupTheirs();
    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
    expect(state.unsubscribeArchive).not.toHaveBeenCalled();
  });

  it("still only snoozes with H there", async () => {
    await setupTheirs();
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    expect(await screen.findByRole("menuitem", { name: /^An hour from now/ })).toBeInTheDocument();
    expect(state.unsubscribeArchive).not.toHaveBeenCalled();
    expect(state.archiveInbox).not.toHaveBeenCalled();
  });

  it("offers no unsubscribe on an issue the viewer does not follow as a bystander", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    await screen.findByRole("menuitem", { name: /^Mark as unread/ });
    expect(screen.queryByRole("menuitem", { name: /Unsubscribe/ })).toBeNull();
  });

  it("names what its undo takes back, and says why in its tooltip rather than between the buttons", async () => {
    const nav = setup();
    noteInboxBarAction("issue-1", { type: "status", status: "in_review" });
    noteInboxAutoArchive({ issue_id: "issue-1", reason: "actor_acted" });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    const undo = await screen.findByRole("button", { name: "Undo archive" });
    const bar = document.querySelector<HTMLElement>("[data-inbox-bar]")!;
    const visible = [...bar.querySelectorAll("span")].filter((el) => !el.className.includes("sr-only"));
    expect(visible.some((el) => el.textContent === "Archived")).toBe(false);

    await act(async () => {
      fireEvent.pointerEnter(undo, { pointerType: "mouse" });
      fireEvent.mouseEnter(undo);
      fireEvent.mouseMove(undo);
    });
    await waitFor(() =>
      expect(document.querySelector("[data-slot=tooltip-content]")).toHaveTextContent(
        "Undo archiveChanged to In Review · Returns to Inbox on new activity",
      ),
    );
  });

  it("places settled unsubscribe inside the unified More menu, leaving the notification as it is", async () => {
    const nav = setup({ theirs: true });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    await screen.findByRole("button", { name: "Undo archive" });

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    expect(await screen.findByRole("menuitem", { name: "Unsubscribe from this issue" })).toBeInTheDocument();
    expect(screen.getByText("Notification")).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /Mark as/ })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: /archive/i })).toBeNull();
  });

  it("omits the Notification section from the unified More menu when settled and unsubscribing is not offered", async () => {
    const nav = setup();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    await screen.findByRole("button", { name: "Undo archive" });

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    expect(await screen.findByRole("menuitem", { name: "Copy link" })).toBeInTheDocument();
    expect(screen.queryByText("Notification")).toBeNull();
  });

  it("opens the way to bring a snoozed issue back or change its time from when it comes back", async () => {
    const until = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    setup({
      rows: [ROWS[1]!],
      snoozed: [{ issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0 }],
    });
    expect(screen.queryByRole("button", { name: "Change time" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /^Back / }));
    expect(await screen.findByRole("textbox", { name: "Change time" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: /^Bring back now/ }));
    expect(state.unsnooze).toHaveBeenCalledWith({ id: "n-1" });
  });

  it("reschedules and cancels a snoozed inbox reminder by issueId and clears its undo toast on H", async () => {
    const until = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    state.snoozeIssue.mockResolvedValue({
      issue_id: "issue-1",
      item_id: "n-1",
      snoozed_until: until,
      count: 1,
      created: false,
    });
    setup({
      rows: [ROWS[1]!],
      snoozed: [
        {
          issue_id: "issue-1",
          issue_identifier: "MUL-1",
          issue_title: "Standalone task",
          issue_status: "todo",
          item_id: "n-1",
          snoozed_until: until,
          snoozed_at: SNOOZED_AT,
          updates: 0,
          standalone: true,
        },
      ],
    });

    // Reschedule from the Snoozed inbox header -> uses issue-level endpoint so a
    // preceding cancel deleting n-1 cannot cause a 404.
    fireEvent.click(screen.getByRole("button", { name: /^Back / }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^In 3 hours/ }));
    await waitFor(() =>
      expect(state.snoozeIssue).toHaveBeenCalledWith(
        expect.objectContaining({ issueId: "issue-1", issueIdentifier: "MUL-1" }),
      ),
    );
    expect(state.snooze).not.toHaveBeenCalled();

    // Press H to bring back -> dismisses the reschedule Undo toast so Z does not re-snooze.
    fireEvent.keyDown(document, { key: "h", code: "KeyH" });
    await waitFor(() => expect(state.unsnooze).toHaveBeenCalledWith({ id: "n-1" }));
    fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    expect(state.snoozeIssue).toHaveBeenCalledTimes(1);

    // Cancel snooze uses issue-level discard.
    fireEvent.click(screen.getByRole("button", { name: /^Back / }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Cancel snooze" }));
    expect(state.unsnoozeIssue).toHaveBeenCalledWith({ issueId: "issue-1", discard: true });
  });
});

describe("IssueInboxBar once an action is undone", () => {
  it("keeps the row again after archiving the last row and undoing", async () => {
    const original = ROWS[0]!;
    const rows = [original];
    state.archiveInbox.mockImplementation(async () => {
      rows.splice(0);
      return { ...original, archived: true };
    });
    state.unarchiveInbox.mockImplementation(async () => { rows.push(original); return { archived: false, count: 1 }; });
    const nav = setup({ rows });
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
    const undo = vi.mocked(toast.success).mock.calls.at(-1)?.[1] as unknown as { action: { onClick: () => void } };
    await act(async () => undo.action.onClick());
    await waitFor(() => expect(nav.push).toHaveBeenLastCalledWith("/acme/inbox?issue=issue-1"));
    await screen.findByRole("button", { name: "Archive" });
    // The user continues reading the same issue; a later status change archives it.
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, []));
    expect(await screen.findByText("Archived")).toBeInTheDocument();
  });

  it("keeps the group up while handing off to the next notification", async () => {
    const nav = setup();
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
    expect(useInboxSelectionStore.getState().transitionByWorkspace.ws).toMatchObject({
      targetKey: "issue-2",
      direction: "next",
    });

    // Simulate the archive mutation removing the row from the Inbox cache before
    // the next issue's route mounts: the group stays up instead of blinking out.
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    expect(document.querySelector("[data-inbox-bar]")).not.toBeNull();
  });

  it("stays on the issue in place when completing an issue auto-archives it", async () => {
    const nav = setup();
    noteInboxBarAction("issue-1", { type: "status", status: "done" });
    noteInboxAutoArchive({ issue_id: "issue-1", reason: "issue_status_terminal" });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    expect(await screen.findByText("Changed to Done · Returns to Inbox on new activity")).toBeInTheDocument();
    expect(nav.push).not.toHaveBeenCalled();
    expect(toast.success).not.toHaveBeenCalled();
    expect(document.querySelector("[data-inbox-auto-advance-bar]")).toBeNull();
  });

  it("stays on the issue, leaving live agent status to the header, when triggering an agent archives it", async () => {
    const nav = setup();
    act(() => {
      nav.qc.setQueryData(agentListOptions("ws").queryKey, [{ id: "agent-1", name: "Emacs" } as Agent]);
      nav.qc.setQueryData(agentTaskSnapshotOptions("ws").queryKey, [
        { id: "task-1", issue_id: "issue-1", agent_id: "agent-1", status: "running" } as AgentTask,
      ]);
    });
    noteInboxAutoArchive({ issue_id: "issue-1", reason: "actor_acted", trigger: "agent_triggered" });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    const statusBar = await screen.findByRole("status");
    expect(statusBar).toHaveTextContent("Archived");
    expect(statusBar).toHaveTextContent("Agent triggered · Returns to Inbox on new activity");
    expect(statusBar).not.toHaveTextContent("Emacs is working");
    expect(screen.getByRole("button", { name: "Undo archive" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeInTheDocument();
    expect(nav.push).not.toHaveBeenCalled();

    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");
  });

  it("shows fallback agent-triggered copy before the agent snapshot updates", async () => {
    const nav = setup();
    noteInboxAutoArchive({ issue_id: "issue-1", reason: "actor_acted", trigger: "agent_triggered" });
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));

    expect(await screen.findByText("Agent triggered · Returns to Inbox on new activity")).toBeInTheDocument();
    expect(nav.push).not.toHaveBeenCalled();
  });
  beforeEach(() => {
    state.isGuest = false;
  });

  it("marks as done, archives, and advances to the next notification via the More menu and D shortcut", async () => {
    const nav = setup();
    expect(screen.queryByRole("button", { name: "Mark as done & archive" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Mark as done & archive/ }));
    expect(state.markDoneArchive).toHaveBeenCalledWith(
      expect.objectContaining({
        id: "n-1",
        issueId: "issue-1",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=issue-1",
      }),
    );
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-2");

    state.markDoneArchive.mockClear();
    (nav.push as ReturnType<typeof vi.fn>).mockClear();
    act(() => nav.qc.setQueryData(inboxListOptions("ws").queryKey, [ROWS[1]!]));
    nav.arrive("issue-2");
    fireEvent.keyDown(document, { key: "d", code: "KeyD" });
    expect(state.markDoneArchive).toHaveBeenCalledWith(
      expect.objectContaining({
        id: "n-2",
        issueId: "issue-2",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=issue-2",
      }),
    );
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toMatchObject({
      kind: "done_archived",
      itemId: "n-2",
      issueId: "issue-2",
      prevStatus: "in_progress",
    });
  });

  it.each(["done", "cancelled"] as const)(
    "hides Mark as done and ignores D when the issue is already %s",
    (terminalStatus) => {
      setup({ rows: [item({ id: "n-1", issue_id: "issue-1", issue_status: terminalStatus })] });
      expect(screen.queryByRole("button", { name: "Mark as done & archive" })).toBeNull();
      fireEvent.keyDown(document, { key: "d", code: "KeyD" });
      expect(state.markDoneArchive).not.toHaveBeenCalled();
    },
  );

  it("hides Mark as done and ignores D for guests", () => {
    state.isGuest = true;
    setup();
    expect(screen.queryByRole("button", { name: "Mark as done & archive" })).toBeNull();
    fireEvent.keyDown(document, { key: "d", code: "KeyD" });
    expect(state.markDoneArchive).not.toHaveBeenCalled();
  });

  it("hides Mark as done and ignores D for custom closed status even before status catalog loads", () => {
    const nav = setup({
      rows: [item({ id: "n-1", issue_id: "issue-1", issue_status: "wont_fix" })],
    });
    act(() => {
      nav.qc.setQueryData(issueDetailOptions("ws", "issue-1").queryKey, {
        id: "issue-1",
        status: "wont_fix",
        status_category: "closed",
      } as Issue);
    });
    expect(screen.queryByRole("button", { name: "Mark as done & archive" })).toBeNull();
    fireEvent.keyDown(document, { key: "d", code: "KeyD" });
    expect(state.markDoneArchive).not.toHaveBeenCalled();
  });

  it("offers Mark as done & archive separated from Mark as unread inside the unified header ⋯ menu when eligible", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    const markUnread = await screen.findByRole("menuitem", { name: /^Mark as unread/ });
    const menuItem = screen.getByRole("menuitem", { name: /Mark as done & archive/ });
    const separators = screen.getAllByRole("separator");
    expect(
      separators.some(
        (sep) =>
          Boolean(markUnread.compareDocumentPosition(sep) & Node.DOCUMENT_POSITION_FOLLOWING) &&
          Boolean(sep.compareDocumentPosition(menuItem) & Node.DOCUMENT_POSITION_FOLLOWING),
      ),
    ).toBe(true);
    fireEvent.click(menuItem);
    expect(state.markDoneArchive).toHaveBeenCalledWith(
      expect.objectContaining({
        id: "n-1",
        issueId: "issue-1",
        prevStatus: "in_progress",
      }),
    );
  });

  it("skips active Working rows when archiving a Needs me issue under Multica 1.0", async () => {
    const v1Rows = [
      item({ id: "n-1", issue_id: "issue-1", created_at: "2026-11-12T09:00:00Z" }),
      item({ id: "n-working", issue_id: "issue-working", type: "status_changed", created_at: "2026-11-12T08:00:00Z" }),
      item({ id: "n-3", issue_id: "issue-3", created_at: "2026-11-12T07:00:00Z" }),
    ];
    const nav = setup({
      rows: v1Rows,
      issueId: "issue-1",
      v1Enabled: true,
      tasks: [{ id: "task-1", issue_id: "issue-working", agent_id: "agent-1", status: "running" } as AgentTask],
    });

    fireEvent.keyDown(document, { key: "e", code: "KeyE" });

    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-3");
  });

  it("clears selection instead of jumping into Working when archiving the last Needs me issue under Multica 1.0", async () => {
    const v1Rows = [
      item({ id: "n-1", issue_id: "issue-1", created_at: "2026-11-12T09:00:00Z" }),
      item({ id: "n-working", issue_id: "issue-working", type: "status_changed", created_at: "2026-11-12T08:00:00Z" }),
    ];
    const nav = setup({
      rows: v1Rows,
      issueId: "issue-1",
      v1Enabled: true,
      tasks: [{ id: "task-1", issue_id: "issue-working", agent_id: "agent-1", status: "running" } as AgentTask],
    });

    fireEvent.keyDown(document, { key: "e", code: "KeyE" });

    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
  });

  it("advances to the next Needs me row after agent-triggered auto-archive under Multica 1.0", () => {
    const v1Rows = [
      item({ id: "n-1", issue_id: "issue-1", created_at: "2026-11-12T09:00:00Z" }),
      item({ id: "n-working", issue_id: "issue-working", type: "status_changed", created_at: "2026-11-12T08:00:00Z" }),
      item({ id: "n-3", issue_id: "issue-3", created_at: "2026-11-12T07:00:00Z" }),
    ];
    const nav = setup({
      rows: v1Rows,
      issueId: "issue-1",
      v1Enabled: true,
      tasks: [{ id: "task-1", issue_id: "issue-working", agent_id: "agent-1", status: "running" } as AgentTask],
    });

    // User replies on issue-1 and triggers an agent: backend auto-archives n-1 and queues a task on issue-1.
    act(() => {
      noteInboxAutoArchive({ issue_id: "issue-1", reason: "actor_acted", trigger: "agent_triggered" });
      nav.qc.setQueryData(inboxListOptions("ws").queryKey, v1Rows.slice(1));
      nav.qc.setQueryData(agentTaskSnapshotOptions("ws").queryKey, [
        { id: "task-1", issue_id: "issue-working", agent_id: "agent-1", status: "running" } as AgentTask,
        { id: "task-2", issue_id: "issue-1", agent_id: "agent-2", status: "queued" } as AgentTask,
      ]);
    });

    fireEvent.keyDown(document, { key: "e", code: "KeyE" });

    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-3");
  });

  it("advances in active-task order across actionable notifications when filtering agent=running under Multica 1.0", async () => {
    // Notification timestamps: A > B > C. Active task start times: B > subscribed-only D > A > C.
    const v1Rows = [
      item({ id: "n-a", issue_id: "issue-a", type: "status_changed", created_at: "2026-11-12T09:00:00Z" }),
      item({ id: "n-b", issue_id: "issue-b", type: "status_changed", created_at: "2026-11-12T08:00:00Z" }),
      item({ id: "n-c", issue_id: "issue-c", type: "status_changed", created_at: "2026-11-12T07:00:00Z" }),
    ];
    useInboxFilterStore.getState().setAgent("ws", "running");
    const nav = setup({
      rows: v1Rows,
      issueId: "issue-b",
      v1Enabled: true,
      tasks: [
        { id: "task-b", issue_id: "issue-b", agent_id: "agent-1", status: "running", started_at: "2026-11-12T10:30:00Z" } as AgentTask,
        { id: "task-d", issue_id: "issue-sub-only", agent_id: "agent-4", status: "running", started_at: "2026-11-12T10:25:00Z" } as AgentTask,
        { id: "task-a", issue_id: "issue-a", agent_id: "agent-2", status: "running", started_at: "2026-11-12T10:20:00Z" } as AgentTask,
        { id: "task-c", issue_id: "issue-c", agent_id: "agent-3", status: "running", started_at: "2026-11-12T10:10:00Z" } as AgentTask,
      ],
    });

    fireEvent.keyDown(document, { key: "e", code: "KeyE" });

    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-b"));
    // Must land on A (next on-screen actionable row), never skipping A to C or landing on subscribed-only D.
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-a");
  });

  it("advances to an active issue with an unanswered question beneath a newer update, then skips it once the question is archived", async () => {
    const questionRow = item({
      id: "n-q",
      issue_id: "issue-q",
      type: "agent_question",
      severity: "action_required",
      created_at: "2026-11-12T08:00:00Z",
    });
    const newerUpdateRow = item({
      id: "n-q-update",
      issue_id: "issue-q",
      type: "status_changed",
      created_at: "2026-11-12T08:30:00Z",
    });
    const tasks = [
      { id: "task-q", issue_id: "issue-q", agent_id: "agent-1", status: "running" } as AgentTask,
    ];

    // 1. While the earlier agent_question is still unarchived, E from issue-1 lands on issue-q.
    const navOpen = setup({
      rows: [
        item({ id: "n-1", issue_id: "issue-1", type: "mentioned", created_at: "2026-11-12T09:00:00Z" }),
        questionRow,
        newerUpdateRow,
        item({ id: "n-3", issue_id: "issue-3", type: "mentioned", created_at: "2026-11-12T07:00:00Z" }),
      ],
      issueId: "issue-1",
      v1Enabled: true,
      tasks,
    });
    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
    expect(navOpen.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-q");

    // 2. Once the question is archived (leaving only the newer update on the active issue), E skips issue-q to issue-3.
    cleanup();
    state.archiveInbox.mockClear();
    const navArchived = setup({
      rows: [
        item({ id: "n-1", issue_id: "issue-1", type: "mentioned", created_at: "2026-11-12T09:00:00Z" }),
        { ...questionRow, archived: true },
        newerUpdateRow,
        item({ id: "n-3", issue_id: "issue-3", type: "mentioned", created_at: "2026-11-12T07:00:00Z" }),
      ],
      issueId: "issue-1",
      v1Enabled: true,
      tasks,
    });
    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
    expect(navArchived.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-3");
  });

  it("advances to an active issue while any pending app request remains, then skips it after the last request is decided even when old notifications stay unarchived", async () => {
    const prevFlags = configStore.getState().featureFlags;
    configStore.setState({
      featureFlags: { ...prevFlags, [COMPOSIO_MCP_APPS_FLAG]: true },
    });
    const rows = [
      item({ id: "n-1", issue_id: "issue-1", type: "mentioned", created_at: "2026-11-12T09:00:00Z" }),
      item({
        id: "n-app-1",
        issue_id: "issue-app",
        type: "app_action_requested",
        severity: "action_required",
        created_at: "2026-11-12T08:00:00Z",
      }),
      item({
        id: "n-app-2",
        issue_id: "issue-app",
        type: "app_connect_requested",
        severity: "action_required",
        created_at: "2026-11-12T08:30:00Z",
      }),
      item({ id: "n-3", issue_id: "issue-3", type: "mentioned", created_at: "2026-11-12T07:00:00Z" }),
    ];
    const tasks = [
      { id: "task-app", issue_id: "issue-app", agent_id: "agent-1", status: "running" } as AgentTask,
    ];

    try {
      // 1. One pending request remains -> E lands on issue-app.
      const navPending = setup({
        rows,
        issueId: "issue-1",
        v1Enabled: true,
        tasks,
        pendingAppRequests: [
          { id: "req-2", issue_id: "issue-app", status: "pending", can_decide: true } as AppRequest,
        ],
      });
      fireEvent.keyDown(document, { key: "e", code: "KeyE" });
      await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
      expect(navPending.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-app");

      // 2. Last pending request decided while BOTH old app notifications remain unarchived -> E skips issue-app to issue-3.
      cleanup();
      state.archiveInbox.mockClear();
      const navDecided = setup({
        rows,
        issueId: "issue-1",
        v1Enabled: true,
        tasks,
        pendingAppRequests: [],
      });
      fireEvent.keyDown(document, { key: "e", code: "KeyE" });
      await waitFor(() => expect(state.archiveInbox).toHaveBeenCalledWith("n-1"));
      expect(navDecided.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-3");
    } finally {
      configStore.setState({ featureFlags: prevFlags });
    }
  });
  it("omits Undo archive when a settled agent_question has already been answered in the timeline", async () => {
    const questionItem = item({
      id: "n-q",
      issue_id: "issue-q",
      type: "agent_question",
      severity: "action_required",
      details: { comment_id: "c-q1" },
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    qc.setQueryData(inboxListOptions("ws").queryKey, [questionItem]);
    qc.setQueryData(snoozedInboxOptions("ws").queryKey, []);
    qc.setQueryData(issueTimelineOptions("issue-q").queryKey, [
      {
        type: "comment",
        id: "c-q1",
        actor_type: "agent",
        actor_id: "agent-1",
        content: "Question",
        parent_id: null,
        comment_type: "comment",
        reactions: [],
        attachments: [],
        created_at: "2026-11-12T08:00:00Z",
        updated_at: "2026-11-12T08:01:00Z",
        question_answered_at: "2026-11-12T08:01:00Z",
      },
    ]);
    const nav: NavigationAdapter = {
      push: vi.fn(),
      replace: vi.fn(),
      back: vi.fn(),
      pathname: "/acme/inbox",
      searchParams: new URLSearchParams({ issue: "issue-q" }),
      hash: "",
      getShareableUrl: (path) => path,
    };
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>
          <AppShellProvider v1Enabled>
            <IssueInboxBar issueId="issue-q" />
          </AppShellProvider>
        </NavigationProvider>
      </QueryClientProvider>,
    );
    // Question is answered and its inbox row is archived.
    act(() => {
      qc.setQueryData(inboxListOptions("ws").queryKey, []);
    });

    await waitFor(() => expect(screen.getByText("Archived")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Undo archive" })).toBeNull();

    // Pressing E to move on from the last closed question clears into Inbox Zero
    // with undo disabled so the empty state does not offer Undo or Z.
    fireEvent.keyDown(document, { key: "e", code: "KeyE" });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox");
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toMatchObject({
      kind: "archived",
      itemId: "n-q",
      undoable: false,
    });
  });
});

describe("IssueSnoozeBar (non-inbox issue header)", () => {
  const sampleIssue = {
    id: "issue-1",
    identifier: "MUL-1",
    title: "Standalone task",
    status: "todo",
  } as Issue;

  function renderBar(snoozed: SnoozedInboxIssue[] = []) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    qc.setQueryData(snoozedInboxOptions("ws").queryKey, snoozed);
    return renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueSnoozeBar issue={sampleIssue} />
      </QueryClientProvider>,
    );
  }

  it("renders nothing when the issue is not snoozed", () => {
    const { container } = renderBar([]);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the return-time pill and Cancel snooze for a standalone snooze", async () => {
    const until = new Date(Date.now() + 2 * 60 * 60 * 1000).toISOString();
    renderBar([{ issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 0, standalone: true }]);
    fireEvent.click(screen.getByRole("button", { name: /^Back / }));
    const cancelItem = await screen.findByRole("menuitem", { name: "Cancel snooze" });
    expect(screen.getByRole("menuitem", { name: "Bring back now" })).toBeInTheDocument();
    fireEvent.click(cancelItem);
    expect(state.unsnoozeIssue).toHaveBeenCalledWith({ issueId: "issue-1", discard: true });
  });

  it("omits Cancel snooze when the snooze holds real inbox notifications", async () => {
    const until = new Date(Date.now() + 2 * 60 * 60 * 1000).toISOString();
    renderBar([{ issue_id: "issue-1", item_id: "n-1", snoozed_until: until, snoozed_at: SNOOZED_AT, updates: 1, standalone: false }]);
    fireEvent.click(screen.getByRole("button", { name: /^Back / }));
    const bringBack = await screen.findByRole("menuitem", { name: "Bring back now" });
    expect(screen.queryByRole("menuitem", { name: "Cancel snooze" })).toBeNull();
    fireEvent.click(bringBack);
    expect(state.unsnoozeIssue).toHaveBeenCalledWith({ issueId: "issue-1" });
  });
});
