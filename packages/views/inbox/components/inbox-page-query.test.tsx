import { useEffect, useState, type ReactNode } from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { EMPTY_INBOX_FILTERS, filterInboxItems, useInboxFilterStore, type InboxFilters } from "@multica/core/inbox/filter-store";
import { archivedInboxLookupOptions, inboxKeys, inboxListOptions } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import { onInboxIssueDeleted, onInboxListsInvalidate, patchInboxIssueProjection } from "@multica/core/inbox/ws-updaters";
import type { ArchivedInboxPage } from "@multica/core/types/inbox";
import type { InboxItem, InboxUnarchiveResult } from "@multica/core/types";
import { dismissInboxUndo } from "./inbox-undo-toast";
import { useArchiveInboxWithUndo, useLeaveInboxRow } from "./use-leave-inbox-row";
import { InboxPage } from "./inbox-page";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }));
let workspaceId = "workspace-1";
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => workspaceId }));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => false }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "workspace-1", slug: "acme" }),
  useWorkspaceSlug: () => "acme",
  useRequiredWorkspaceSlug: () => "acme",
  useWorkspacePaths: () => ({
    inbox: () => "/acme/inbox",
    issues: () => "/acme/issues",
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));

const detailUnmounted = vi.hoisted(() => vi.fn());
vi.mock("../../issues/components/issue-detail", () => ({
  IssueDetail: ({ issueId }: { issueId: string }) => {
    useEffect(() => () => detailUnmounted(issueId), [issueId]);
    return <div data-testid="detail">{issueId}</div>;
  },
  issueHighlightMementoKey: (issueId: string) => `highlight:${issueId}`,
}));
const replace = vi.fn();
const push = vi.fn();
let searchParams = new URLSearchParams();
let onNavigate: ((path: string) => void) | null = null;
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/inbox",
    searchParams,
    replace: (path: string) => {
      replace(path);
      onNavigate?.(path);
    },
    push: (path: string) => {
      push(path);
      onNavigate?.(path);
    },
  }),
  useReportNavigating: () => {},
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({ useIsCompact: () => true }));
let contextRowActions: { onAction: (id: string) => void } | null = null;
vi.mock("./inbox-list", () => ({
  InboxList: ({
    items,
    onSelect,
  }: {
    items: InboxItem[];
    onSelect: (item: InboxItem) => void;
  }) => (
    <div>{items.map((row) => (
      <div key={row.id}>
        <button data-read={row.read} onClick={() => onSelect(row)}>{row.id}</button>
        <button onClick={() => contextRowActions?.onAction(row.id)}>archive:{row.id}</button>
      </div>
    ))}</div>
  ),
}));
const filterMenuUnmounted = vi.hoisted(() => vi.fn());
vi.mock("./inbox-filter-menu", () => ({
  InboxFilterMenu: () => {
    useEffect(() => () => filterMenuUnmounted(), []);
    return <div data-testid="filter-menu" />;
  },
}));
vi.mock("./inbox-context-menu", () => ({
  InboxContextMenuProvider: ({
    actions,
    children,
  }: {
    actions: { onAction: (id: string) => void };
    children: ReactNode;
  }) => {
    contextRowActions = actions;
    return children;
  },
}));
vi.mock("./inbox-detail-label", () => ({ useTypeLabels: () => ({}) }));
vi.mock("../../i18n", () => {
  const t = () => "Inbox";
  return { useT: () => ({ t }), useLocale: () => "en" };
});

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-a", workspace_id: "workspace-1", recipient_type: "member",
    recipient_id: "member-1", actor_type: "agent", actor_id: "agent-1",
    type: "new_comment", severity: "info", issue_id: "issue-a",
    title: "Issue title", body: null, issue_status: "todo", issue_priority: "high",
    read: false, archived: false, created_at: "2026-06-15T08:00:00Z", details: null,
    ...overrides,
  };
}

let qc: QueryClient;
beforeEach(() => {
  workspaceId = "workspace-1";
  useInboxSelectionStore.setState({ lastResolvedKeyByWorkspace: {}, leftRowKeyByWorkspace: {}, restoringRow: null });
  qc = new QueryClient({ defaultOptions: {
    queries: { retry: false, staleTime: Infinity, gcTime: 0 },
    mutations: { retry: false },
  } });
  searchParams = new URLSearchParams();
  onNavigate = null;
  replace.mockClear();
  push.mockClear();
  vi.mocked(toast.success).mockClear();
  vi.mocked(toast.error).mockClear();
  detailUnmounted.mockClear();
  filterMenuUnmounted.mockClear();
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  useInboxFilterStore.getState().toggleUnreadOnly("workspace-1");
});
afterEach(() => { dismissInboxUndo(); onNavigate = null; cleanup(); qc.clear(); });

function renderPage() {
  return render(<QueryClientProvider client={qc}><InboxPage /></QueryClientProvider>);
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
const page = (items: InboxItem[]): ArchivedInboxPage => ({ items, hasMore: false, nextCursor: null });

it("stays in Inbox after a failed first load and opens the selection when retry succeeds", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  searchParams.set("issue", "issue-a");
  const listInbox = vi.fn()
    .mockRejectedValueOnce(new Error("Inbox unavailable"))
    .mockResolvedValue([item({ read: true })]);
  setApiInstance({ listInbox, markInboxRead: async () => item({ read: true }), getInboxUnreadSummary: async () => [] } as unknown as ApiClient);

  renderPage();
  await waitFor(() => expect(qc.getQueryState(inboxKeys.list("workspace-1"))?.status).toBe("error"));
  expect(replace).not.toHaveBeenCalled();

  await act(async () => { await qc.refetchQueries({ queryKey: inboxKeys.list("workspace-1") }); });
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  expect(replace).not.toHaveBeenCalled();
});

it("clears a remembered selection after leaving Inbox, archiving the read notification and evicting its cache", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  let rows = [item({ read: true })];
  setApiInstance({ listInbox: async () => rows, markInboxRead: async () => rows[0]!, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  const first = renderPage();
  fireEvent.click(await screen.findByText("inbox-a"));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  await waitFor(() => expect(qc.isMutating()).toBe(0));
  first.unmount();

  // Cmd+K archive-all-read outside Inbox, or an archive on another client.
  rows = [];
  qc.removeQueries({ queryKey: inboxKeys.list("workspace-1") });
  searchParams = new URLSearchParams("issue=issue-a");
  replace.mockClear();
  renderPage();

  await waitFor(() => expect(replace).toHaveBeenLastCalledWith("/acme/inbox"));
  expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-a");
});

it.each(["inbox", "archived"])("preserves an unknown shared link in %s", async (view) => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  searchParams = new URLSearchParams(view === "archived" ? "view=archived" : "");
  searchParams.set("issue", "shared-issue");
  setApiInstance({
    listInbox: async () => [],
    listArchivedInboxPage: async () => page([]),
    getInboxUnreadSummary: async () => [],
  } as unknown as ApiClient);
  renderPage();

  await waitFor(() => expect(replace).toHaveBeenLastCalledWith("/acme/issues/shared-issue"));
});

it("remembers workspace A after visiting workspace B and losing A's cached notifications", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  let rows = [item({ read: true })];
  setApiInstance({ listInbox: async () => rows, markInboxRead: async () => rows[0]!, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  const first = renderPage();
  fireEvent.click(await screen.findByText("inbox-a"));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  await waitFor(() => expect(qc.isMutating()).toBe(0));
  first.unmount();

  workspaceId = "workspace-2";
  rows = [item({ id: "inbox-b", issue_id: "issue-b", workspace_id: workspaceId, read: true })];
  const second = renderPage();
  fireEvent.click(await screen.findByText("inbox-b"));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-b");
  await waitFor(() => expect(qc.isMutating()).toBe(0));
  second.unmount();

  // Switching workspaces lets A's inactive query expire after ten minutes.
  qc.removeQueries({ queryKey: inboxKeys.list("workspace-1") });
  workspaceId = "workspace-1";
  rows = [];
  searchParams = new URLSearchParams("issue=issue-a");
  replace.mockClear();
  renderPage();

  await waitFor(() => expect(replace).toHaveBeenLastCalledWith("/acme/inbox"));
  expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-a");
});

it("does not reuse another workspace's recognition for an unknown shared link", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  let rows = [item({ read: true })];
  setApiInstance({ listInbox: async () => rows, markInboxRead: async () => rows[0]!, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  const first = renderPage();
  fireEvent.click(await screen.findByText("inbox-a"));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  await waitFor(() => expect(qc.isMutating()).toBe(0));
  first.unmount();

  workspaceId = "workspace-2";
  rows = [];
  searchParams = new URLSearchParams("issue=issue-a");
  replace.mockClear();
  renderPage();

  await waitFor(() => expect(replace).toHaveBeenLastCalledWith("/acme/issues/issue-a"));
});

it.each([false, true])("clears an older unread assignment when opening a read row via URL=%s", async (viaUrl) => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  if (viaUrl) searchParams.set("issue", "issue-a");
  let rows = [
    item({ id: "comment", read: true, created_at: "2026-06-15T08:01:00Z" }),
    item({ id: "assigned", type: "issue_assigned", severity: "action_required" }),
  ];
  const listInbox = vi.fn(async () => rows);
  const markInboxRead = vi.fn(async () => {
    rows = rows.map((row) => ({ ...row, read: true }));
    return rows[0]!;
  });
  setApiInstance({ listInbox, markInboxRead, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);

  renderPage();
  if (!viaUrl) fireEvent.click(await screen.findByText("comment"));

  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  await waitFor(() => expect(markInboxRead).toHaveBeenCalledExactlyOnceWith("comment"));
  await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(2));
  expect(qc.getQueryData<InboxItem[]>(inboxKeys.list("workspace-1"))?.every((row) => row.read)).toBe(true);
});

it("sends no read when moving between issues with nothing unread, and still reads one that arrives while open", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  let rows = [
    item({ read: true }),
    item({ id: "inbox-b", issue_id: "issue-b", read: true }),
  ];
  const markInboxRead = vi.fn(async (id: string) => {
    rows = rows.map((row) => ({ ...row, read: true }));
    return rows.find((row) => row.id === id)!;
  });
  setApiInstance({ listInbox: async () => rows, markInboxRead, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  const view = renderPage();
  await screen.findByText("inbox-a");
  const open = async (issue: string) => {
    searchParams = new URLSearchParams({ issue });
    view.rerender(<QueryClientProvider client={qc}><InboxPage /></QueryClientProvider>);
    await waitFor(() => expect(screen.getByTestId("detail")).toHaveTextContent(issue));
  };
  for (const issue of ["issue-a", "issue-b", "issue-a", "issue-b"]) await open(issue);
  expect(markInboxRead).not.toHaveBeenCalled();

  rows = [
    item({ id: "inbox-b2", issue_id: "issue-b", created_at: "2026-06-15T08:05:00Z" }),
    ...rows,
  ];
  await act(async () => { await onInboxListsInvalidate(qc, "workspace-1"); });
  await waitFor(() => expect(markInboxRead).toHaveBeenCalledExactlyOnceWith("inbox-b2"));
});

it("still reads an already-read notification opened from the archive", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  searchParams = new URLSearchParams("view=archived");
  qc.setQueryDefaults(inboxKeys.list("workspace-1"), { gcTime: Infinity });
  qc.setQueryData(inboxKeys.list("workspace-1"), [item({ id: "inbox-b", issue_id: "issue-b", read: true })]);
  const archived = item({ archived: true, read: true });
  const markInboxRead = vi.fn(async () => archived);
  setApiInstance({ listArchivedInboxPage: async () => page([archived]), markInboxRead,
    getInboxUnreadSummary: async () => [],
  } as unknown as ApiClient);
  renderPage();
  fireEvent.click(await screen.findByText("inbox-a"));
  await waitFor(() => expect(markInboxRead).toHaveBeenCalledExactlyOnceWith("inbox-a"));
});

function archivedFixture() {
  searchParams = new URLSearchParams("view=archived");
  const readGate = deferred<void>();
  const lookup = deferred<ArchivedInboxPage>();
  const a = item({ archived: true });
  let rows = [a, item({ id: "inbox-b", issue_id: "issue-b", archived: true })];
  const listArchivedInboxPage = vi.fn(async (filters: InboxFilters, options: { groupId?: string }) => {
    if (options.groupId === "issue-a") return lookup.promise;
    if (options.groupId) return page(rows.filter((row) => row.issue_id === options.groupId));
    return page(rows.filter((row) => !filters.unreadOnly || !row.read));
  });
  const markInboxRead = vi.fn(async (id: string) => {
    if (id === a.id) await readGate.promise;
    rows = rows.map((row) => row.id === id ? { ...row, read: true } : row);
    return rows.find((row) => row.id === id)!;
  });
  const unarchiveInbox = vi.fn(async () => {
    rows = rows.filter((row) => row.id !== a.id);
    return { ...a, read: true, archived: false };
  });
  setApiInstance({ listArchivedInboxPage, markInboxRead, unarchiveInbox,
    getInboxUnreadSummary: async () => [],
  } as unknown as ApiClient);
  return { a, readGate, lookup, listArchivedInboxPage, markInboxRead, unarchiveInbox,
    remove: () => { rows = rows.filter((row) => row.id !== a.id); },
  };
}

async function openArchived(fixture: ReturnType<typeof archivedFixture>, viaUrl = false) {
  if (viaUrl) searchParams.set("issue", "issue-a");
  renderPage();
  if (!viaUrl) fireEvent.click(await screen.findByText("inbox-a"));
  const detail = await screen.findByTestId("detail");
  await waitFor(() => expect(fixture.markInboxRead).toHaveBeenCalledWith("inbox-a"));
  await act(async () => fixture.readGate.resolve());
  await waitFor(() => expect(fixture.listArchivedInboxPage.mock.calls.some((call) => call[1].groupId === "issue-a")).toBe(true));
  return detail;
}

it("keeps an unread-filtered selection open after reading it", async () => {
  let rows = [item(), item({ id: "inbox-b", issue_id: "issue-b" })];
  const listInbox = vi.fn(async () => rows);
  const markInboxRead = vi.fn(async (id: string) => {
    rows = rows.map((row) => row.id === id ? { ...row, read: true } : row);
    return rows.find((row) => row.id === id)!;
  });
  setApiInstance({ listInbox, markInboxRead, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  renderPage();
  fireEvent.click(await screen.findByText("inbox-a"));
  await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(2));
  expect(screen.getByTestId("detail")).toHaveTextContent("issue-a");
  expect(replace).not.toHaveBeenLastCalledWith("/acme/inbox");
});

it.each(["click", "url"])("keeps the archived detail mounted through refetch and slow lookup after %s selection", async (selection) => {
  const fixture = archivedFixture();
  const detail = await openArchived(fixture, selection === "url");
  expect(screen.getByTestId("detail")).toBe(detail);
  expect(detailUnmounted).not.toHaveBeenCalled();
  await act(async () => fixture.lookup.resolve(page([{ ...fixture.a, read: true }])));
  expect(screen.getByTestId("detail")).toBe(detail);
  expect(detailUnmounted).not.toHaveBeenCalled();
  expect(replace).not.toHaveBeenCalledWith("/acme/inbox?view=archived");
});

describe("restoring the open archived row", () => {
  async function pressRestore() {
    useInboxFilterStore.setState({ filtersByWorkspace: {} });
    searchParams = new URLSearchParams("view=archived&issue=issue-a");
    let rows = [
      item({ read: true, archived: true }),
      item({ id: "inbox-b", issue_id: "issue-b", read: true, archived: true }),
    ];
    const answer = deferred<InboxUnarchiveResult>();
    const unarchiveInbox = vi.fn(() => answer.promise);
    const listArchivedInboxPage = vi.fn(async (_filters: unknown, options: { groupId?: string }) =>
      page(rows.filter((row) => !options.groupId || row.issue_id === options.groupId)));
    setApiInstance({ listArchivedInboxPage, unarchiveInbox, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
    renderPage();
    const detail = await screen.findByTestId("detail");
    fireEvent.keyDown(document, { key: "e" });
    await waitFor(() => expect(unarchiveInbox).toHaveBeenCalledWith("inbox-a"));
    return { detail, answer, listArchivedInboxPage, dropRow: () => { rows = rows.slice(1); } };
  }

  it("keeps the detail mounted when the server restores nothing", async () => {
    const { detail, answer, listArchivedInboxPage } = await pressRestore();
    expect(screen.getByTestId("detail")).toBe(detail);
    const asked = listArchivedInboxPage.mock.calls.length;
    await act(async () => answer.resolve({ archived: true, count: 0 }));
    await waitFor(() => expect(listArchivedInboxPage.mock.calls.length).toBeGreaterThan(asked));
    expect(screen.getByTestId("detail")).toBe(detail);
    expect(detailUnmounted).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it("opens the next row even when a realtime refresh drops this one before the answer", async () => {
    const { answer, dropRow } = await pressRestore();
    dropRow();
    await act(async () => { await qc.invalidateQueries({ queryKey: inboxKeys.all("workspace-1") }); });
    await waitFor(() => expect(screen.queryByTestId("detail")).toBeNull());
    // Long enough for the page to give up on a selection it cannot find.
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(replace).not.toHaveBeenCalled();
    await act(async () => answer.resolve({ archived: false, count: 1 }));
    expect(replace).toHaveBeenCalledExactlyOnceWith("/acme/inbox?view=archived&issue=issue-b");
  });
});

it("keeps an older archived notification open through auto-read when the lookup carries its type filter", async () => {
  searchParams = new URLSearchParams("view=archived");
  useInboxFilterStore.getState().toggleFilterValue("workspace-1", "type", "mention");
  const gate = deferred<void>();
  let rows = [
    item({ id: "newer-change", type: "status_changed", archived: true, read: false, issue_label_ids: [] }),
    item({ id: "older-mention", type: "mentioned", archived: true, issue_label_ids: [], created_at: "2026-06-15T07:00:00Z" }),
  ];
  const listArchivedInboxPage = vi.fn(async (filters: InboxFilters) =>
    page(filterInboxItems(rows, { ...EMPTY_INBOX_FILTERS, ...filters })));
  const markInboxRead = vi.fn(async (id: string) => {
    rows = rows.map((row) => row.id === id ? { ...row, read: true } : row);
    await gate.promise;
    return rows.find((row) => row.id === id)!;
  });
  setApiInstance({ listArchivedInboxPage, markInboxRead, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  renderPage();
  fireEvent.click(await screen.findByText("older-mention"));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  await waitFor(() => expect(markInboxRead).toHaveBeenCalledWith("older-mention"));
  await act(async () => gate.resolve());
  await waitFor(() => expect(listArchivedInboxPage.mock.calls.length).toBeGreaterThanOrEqual(3));
  await waitFor(() => expect(qc.isFetching()).toBe(0));
  expect(replace).not.toHaveBeenCalledWith("/acme/inbox?view=archived");
  expect(screen.getByTestId("detail")).toHaveTextContent("issue-a");
});

it("asks the lookup with the view's filters except unread, and clears a filtered-out deep link instead of redirecting", async () => {
  searchParams = new URLSearchParams("view=archived&issue=issue-a");
  useInboxFilterStore.getState().toggleFilterValue("workspace-1", "type", "mention");
  const rows = [item({ id: "comment-only", archived: true, issue_label_ids: [] })];
  const listArchivedInboxPage = vi.fn(async (filters: InboxFilters, options: { groupId?: string }) => {
    const matches = filterInboxItems(rows, { ...EMPTY_INBOX_FILTERS, ...filters });
    return page(options.groupId ? matches.filter((row) => row.issue_id === options.groupId) : matches);
  });
  setApiInstance({ listArchivedInboxPage, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  renderPage();

  await waitFor(() => expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=archived"));
  const lookups = listArchivedInboxPage.mock.calls.filter(([, options]) => options.groupId === "issue-a");
  expect(lookups[0]![0]).toMatchObject({ types: ["mention"], unreadOnly: false });
  expect(lookups.at(-1)![0]).toMatchObject({ types: [], unreadOnly: false });
  expect(replace).not.toHaveBeenCalledWith(expect.stringContaining("/issues/"));
});

it("keeps reading through lookup failure and clears a confirmed missing notification", async () => {
  const fixture = archivedFixture();
  const detail = await openArchived(fixture);
  await act(async () => fixture.lookup.reject(new Error("offline")));
  await waitFor(() => expect(qc.getQueryState(archivedInboxLookupOptions("workspace-1", "issue-a").queryKey)?.status).toBe("error"));
  expect(screen.getByTestId("detail")).toBe(detail);
  expect(detailUnmounted).not.toHaveBeenCalled();
  fixture.listArchivedInboxPage.mockImplementation(async () => page([]));
  await act(async () => { await qc.invalidateQueries({ queryKey: inboxKeys.archived("workspace-1") }); });
  await waitFor(() => expect(screen.queryByTestId("detail")).not.toBeInTheDocument());
  expect(screen.queryByText("inbox-a")).not.toBeInTheDocument();
  expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=archived");
});

it("removes a pinned archived notification when its issue is deleted", async () => {
  const fixture = archivedFixture();
  await openArchived(fixture);
  fixture.remove();
  fixture.listArchivedInboxPage.mockImplementation(async () => page([]));
  await act(async () => { await onInboxIssueDeleted(qc, "workspace-1", "issue-a"); });
  await waitFor(() => expect(screen.queryByTestId("detail")).not.toBeInTheDocument());
  expect(screen.queryByText("inbox-a")).not.toBeInTheDocument();
  expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=archived");
});

it.each(["status", "priority", "actor"] as const)("still applies the %s filter to a pinned archived row", async (filter) => {
  const fixture = archivedFixture();
  await openArchived(fixture);
  act(() => {
    const store = useInboxFilterStore.getState();
    if (filter === "status") {
      store.toggleStatusFilter("workspace-1", "todo");
      patchInboxIssueProjection(qc, "workspace-1", "issue-a", { status: "done" });
    } else if (filter === "priority") {
      store.togglePriorityFilter("workspace-1", "high");
      patchInboxIssueProjection(qc, "workspace-1", "issue-a", { priority: "low" });
    } else {
      store.toggleActorFilter("workspace-1", "agent:someone-else");
    }
  });
  await waitFor(() => expect(screen.queryByTestId("detail")).not.toBeInTheDocument());
  expect(screen.queryByText("inbox-a")).not.toBeInTheDocument();
  expect(replace).toHaveBeenLastCalledWith("/acme/inbox?view=archived");
});

it("keeps the archived list and its filter menu mounted while a new filter loads", async () => {
  searchParams = new URLSearchParams("view=archived");
  const next = deferred<ArchivedInboxPage>();
  const listArchivedInboxPage = vi.fn(async (filters: InboxFilters) =>
    filters.statuses.length ? next.promise : page([item({ archived: true })]));
  setApiInstance({ listArchivedInboxPage, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  renderPage();
  await screen.findByText("inbox-a");
  const menu = screen.getByTestId("filter-menu");
  act(() => useInboxFilterStore.getState().toggleStatusFilter("workspace-1", "todo"));
  await waitFor(() => expect(listArchivedInboxPage).toHaveBeenCalledTimes(2));
  expect(screen.getByTestId("filter-menu")).toBe(menu);
  expect(screen.getByText("inbox-a")).toBeInTheDocument();
  act(() => useInboxFilterStore.getState().toggleStatusFilter("workspace-1", "in_progress"));
  await act(async () => next.resolve(page([item({ archived: true })])));
  expect(screen.getByTestId("filter-menu")).toBe(menu);
  expect(filterMenuUnmounted).not.toHaveBeenCalled();
});

it("lets the open notification go once its issue is deleted, rather than keep it in place", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  useInboxSelectionStore.setState({ heldRows: {}, leftRowKeyByWorkspace: {} });
  searchParams = new URLSearchParams("issue=issue-a");
  let rows = [item({ read: true })];
  setApiInstance({ listInbox: async () => rows, getInboxUnreadSummary: async () => [] } as unknown as ApiClient);
  renderPage();
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  rows = [];
  await act(async () => { await onInboxIssueDeleted(qc, "workspace-1", "issue-a"); });
  await waitFor(() => expect(screen.queryByTestId("detail")).not.toBeInTheDocument());
  expect(replace).toHaveBeenLastCalledWith("/acme/inbox");
});

function DisabledInboxObserver() {
  useQuery({ ...inboxListOptions("workspace-1"), enabled: false });
  return null;
}

function renderRoutedInboxPage(
  initialUrl: string,
  {
    withDisabledObserver = false,
    archiveTarget,
  }: {
    withDisabledObserver?: boolean;
    archiveTarget?: { item: InboxItem; next: InboxItem | null };
  } = {},
) {
  let setRoute!: (url: string) => void;
  let currentUrl = initialUrl;

  function ArchiveControls() {
    const archiveWithUndo = useArchiveInboxWithUndo();
    const leave = useLeaveInboxRow();
    if (!archiveTarget) return null;
    const key = archiveTarget.item.issue_id ?? archiveTarget.item.id;
    return (
      <button
        type="button"
        onClick={() => {
          void archiveWithUndo(archiveTarget.item.id, key, {
            returnHref: `/acme/inbox?issue=${key}`,
          });
          leave(key, archiveTarget.next);
        }}
      >
        Archive open item
      </button>
    );
  }

  function Harness() {
    const [url, setUrl] = useState(initialUrl);
    setRoute = setUrl;
    currentUrl = url;
    const [pathname, search = ""] = url.split("?");
    searchParams = new URLSearchParams(search);
    onNavigate = (nextUrl: string) => setUrl(nextUrl);
    return (
      <QueryClientProvider client={qc}>
        {withDisabledObserver && <DisabledInboxObserver />}
        {pathname === "/acme/inbox" ? (
          <>
            <ArchiveControls />
            <InboxPage />
          </>
        ) : (
          <div data-testid="other-page">{pathname}</div>
        )}
      </QueryClientProvider>
    );
  }
  const view = render(<Harness />);
  return {
    ...view,
    navigate: (url: string) => act(() => setRoute(url)),
    currentUrl: () => currentUrl,
  };
}

it("stays in Inbox and selects A on Undo even when onInboxListsInvalidate replaces an in-flight list refresh", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  useInboxSelectionStore.setState({ heldRows: {}, leftRowKeyByWorkspace: {}, lastResolvedKeyByWorkspace: {} });
  const itemA = item({ id: "inbox-a", issue_id: "issue-a", read: true, created_at: "2026-06-15T09:00:00Z" });
  const itemB = item({ id: "inbox-b", issue_id: "issue-b", read: true, created_at: "2026-06-15T08:00:00Z" });
  let serverRows = [itemA, itemB];
  const pendingFetches: Array<ReturnType<typeof deferred<InboxItem[]>>> = [];
  let holdListFetches = false;

  const listInbox = vi.fn(() => {
    if (holdListFetches) {
      const next = deferred<InboxItem[]>();
      pendingFetches.push(next);
      return next.promise;
    }
    return Promise.resolve([...serverRows]);
  });
  setApiInstance({
    listInbox,
    archiveInbox: vi.fn(async () => {
      serverRows = [itemB];
      return { ...itemA, archived: true };
    }),
    unarchiveInbox: vi.fn(async () => {
      serverRows = [itemA, itemB];
      return { ...itemA, archived: false };
    }),
    markInboxRead: vi.fn(async (id: string) => (id === "inbox-a" ? itemA : itemB)),
    getInboxUnreadSummary: vi.fn(async () => []),
  } as unknown as ApiClient);

  const view = renderRoutedInboxPage("/acme/inbox?issue=issue-a", {
    archiveTarget: { item: itemA, next: itemB },
  });
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");

  // Archive A -> advances to B and settles list to [B].
  fireEvent.click(screen.getByRole("button", { name: "Archive open item" }));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-b");
  await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(1));
  await waitFor(() => expect(qc.getQueryData<InboxItem[]>(inboxKeys.list("workspace-1"))).toEqual([itemB]));

  // Hold subsequent list fetches so Undo's refresh stays in flight when WS invalidates.
  holdListFetches = true;
  push.mockClear();
  replace.mockClear();

  const undo = vi.mocked(toast.success).mock.calls.at(-1)?.[1] as unknown as {
    action: { onClick: () => void };
  };
  act(() => undo.action.onClick());

  // Wait until Undo's refresh fetch #1 is on the wire (after unarchive succeeds).
  await waitFor(() => expect(pendingFetches.length).toBeGreaterThanOrEqual(1));
  expect(push).not.toHaveBeenCalled();

  // Trigger WS `inbox:unarchived` -> cancels fetch #1 and starts replacement fetch #2.
  const countBeforeWs = pendingFetches.length;
  act(() => {
    void onInboxListsInvalidate(qc, "workspace-1");
  });
  await waitFor(() => expect(pendingFetches.length).toBeGreaterThan(countBeforeWs));
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });

  // Must NOT navigate back while the replacement fetch is still pending.
  expect(push).not.toHaveBeenCalled();
  expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-a");
  expect(view.currentUrl()).toBe("/acme/inbox?issue=issue-b");

  // Complete the replacement fetch with A restored -> now returns to A and stays in Inbox.
  await act(async () => {
    pendingFetches.at(-1)!.resolve([itemA, itemB]);
  });

  await waitFor(() => expect(view.currentUrl()).toBe("/acme/inbox?issue=issue-a"));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-a");
});

it("stays in Inbox and selects A on Undo after leaving Inbox while a disabled observer remains mounted", async () => {
  useInboxFilterStore.setState({ filtersByWorkspace: {} });
  useInboxSelectionStore.setState({ heldRows: {}, leftRowKeyByWorkspace: {}, lastResolvedKeyByWorkspace: {} });
  const itemA = item({ id: "inbox-a", issue_id: "issue-a", read: true, created_at: "2026-06-15T09:00:00Z" });
  const itemB = item({ id: "inbox-b", issue_id: "issue-b", read: true, created_at: "2026-06-15T08:00:00Z" });
  let serverRows = [itemA, itemB];

  const listInbox = vi.fn(async () => [...serverRows]);
  setApiInstance({
    listInbox,
    archiveInbox: vi.fn(async () => {
      serverRows = [itemB];
      return { ...itemA, archived: true };
    }),
    unarchiveInbox: vi.fn(async () => {
      serverRows = [itemA, itemB];
      return { ...itemA, archived: false };
    }),
    markInboxRead: vi.fn(async (id: string) => (id === "inbox-a" ? itemA : itemB)),
    getInboxUnreadSummary: vi.fn(async () => []),
  } as unknown as ApiClient);

  const view = renderRoutedInboxPage("/acme/inbox?issue=issue-a", {
    withDisabledObserver: true,
    archiveTarget: { item: itemA, next: itemB },
  });
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");

  // Archive A -> advances to B and settles list to [B].
  fireEvent.click(screen.getByRole("button", { name: "Archive open item" }));
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-b");
  await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(1));
  await waitFor(() => expect(qc.getQueryData<InboxItem[]>(inboxKeys.list("workspace-1"))).toEqual([itemB]));

  // Navigate away from Inbox, unmounting InboxPage while DisabledInboxObserver stays mounted.
  view.navigate("/acme/projects");
  expect(await screen.findByTestId("other-page")).toHaveTextContent("/acme/projects");

  const query = qc.getQueryCache().find({ queryKey: inboxKeys.list("workspace-1"), exact: true });
  expect(query?.getObserversCount()).toBeGreaterThan(0);
  expect(query?.isActive()).toBe(false);

  listInbox.mockClear();
  push.mockClear();
  replace.mockClear();

  const undo = vi.mocked(toast.success).mock.calls.at(-1)?.[1] as unknown as {
    action: { onClick: () => void };
  };
  await act(async () => undo.action.onClick());

  await waitFor(() => expect(view.currentUrl()).toBe("/acme/inbox?issue=issue-a"));
  const pushOrder = push.mock.invocationCallOrder[0]!;
  const fetchesBeforePush = listInbox.mock.invocationCallOrder.filter((order) => order < pushOrder);
  expect(fetchesBeforePush).toHaveLength(1);
  expect(await screen.findByTestId("detail")).toHaveTextContent("issue-a");
  expect(replace).not.toHaveBeenCalledWith("/acme/issues/issue-a");
});

