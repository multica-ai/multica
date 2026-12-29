import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { toast } from "sonner";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { I18nProvider } from "@multica/core/i18n/react";
import { inboxKeys, inboxListOptions } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import type { InboxItem, InboxUnarchiveResult } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { getTestResources } from "../../test/i18n";
import { beginInboxUndoAction, dismissInboxUndo } from "./inbox-undo-toast";
import { useArchiveInboxBatchWithUndo, useArchiveInboxWithUndo, useRestoreArchivedInboxRow, useRestoreInbox } from "./use-leave-inbox-row";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));

const api = {
  archiveInbox: vi.fn(async (id: string) => ({ id })),
  unarchiveInbox: vi.fn(async (_id: string): Promise<InboxUnarchiveResult> => ({ archived: false, count: 1 })),
  listInbox: vi.fn(async (): Promise<InboxItem[]> => []),
  getInboxUnreadSummary: vi.fn(async () => []),
};

function item(id: string, overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id,
    workspace_id: "ws",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: null,
    title: id,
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

function makeNav(): NavigationAdapter & { push: ReturnType<typeof vi.fn<(path: string) => void>> } {
  return {
    push: vi.fn<(path: string) => void>(),
    replace: vi.fn<(path: string) => void>(),
    back: vi.fn<() => void>(),
    pathname: "/acme/inbox",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path: string) => path,
  };
}

function setup<T>(hook: () => T, items: InboxItem[] = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(inboxListOptions("ws").queryKey, items);
  const nav = makeNav();
  const resources = getTestResources();
  const wrapper = ({ children }: { children: ReactNode }) => (
    <I18nProvider locale="en" resources={resources}>
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>{children}</NavigationProvider>
      </QueryClientProvider>
    </I18nProvider>
  );
  const { result, unmount, rerender } = renderHook(hook, { wrapper });
  return { result, unmount, rerender, qc, nav };
}

const undoOf = () =>
  (vi.mocked(toast.success).mock.calls.at(-1)?.[1] as unknown as { action: { onClick: () => void } }).action;
const restoring = () => useInboxSelectionStore.getState().restoringRow;
const left = () => useInboxSelectionStore.getState().leftRowKeyByWorkspace.ws;

beforeEach(() => {
  vi.clearAllMocks();
  setApiInstance(api as unknown as ApiClient);
  useInboxSelectionStore.setState({
    heldRows: {},
    leftRowKeyByWorkspace: { ws: "issue-a" },
    lastClearedByWorkspace: {},
    transitionByWorkspace: {},
  });
});
afterEach(() => {
  dismissInboxUndo();
  cleanup();
});

it("does not report a successful restore for a closed question with no restored siblings", async () => {
  const response = { ...item("card", { type: "agent_question", archived: true, issue_id: "a" }), count: 0 };
  api.unarchiveInbox.mockResolvedValueOnce(response);
  const { result } = setup(useRestoreInbox);
  await act(async () => { await result.current("card"); });
  expect(toast.success).not.toHaveBeenCalled();
});

it("still confirms a closed question whose issue's other notifications came back", async () => {
  api.unarchiveInbox.mockResolvedValueOnce({ archived: true, count: 2 });
  const { result } = setup(useRestoreInbox);
  await act(async () => { expect(await result.current("card")).toBe(true); });
  expect(toast.success).toHaveBeenCalledTimes(1);
});

it("withdraws the Inbox Zero undo and stays put when nothing could be restored", async () => {
  const { result: archive, nav } = setup(useArchiveInboxWithUndo);
  await act(async () => { await archive.current("card", "issue-a", { returnHref: "/ws/inbox?issue=a" }); });
  useInboxSelectionStore.getState().recordLastCleared("ws", {
    kind: "archived", itemId: "card", key: "issue-a", label: "A", href: "/ws/inbox?issue=a", clearedAt: 0,
  });
  api.unarchiveInbox.mockResolvedValueOnce({ archived: true, count: 0 });
  await act(async () => undoOf().onClick());
  await waitFor(() => expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toBeUndefined());
  expect(nav.push).not.toHaveBeenCalled();
});

describe("useRestoreArchivedInboxRow", () => {
  const x = item("x", { issue_id: "issue-x", archived: true });
  const y = item("y", { issue_id: "issue-y", archived: true });
  const z = item("z", { issue_id: "issue-z", archived: true });

  function setupArchive(openKey: string | null = "issue-x") {
    let finish!: (result: InboxUnarchiveResult) => void;
    let fail!: (err: Error) => void;
    api.unarchiveInbox.mockImplementationOnce(
      () => new Promise((resolve, reject) => { finish = resolve; fail = reject; }),
    );
    const open = vi.fn();
    const props = { rows: [x, y, z], openKey, open };
    const view = setup(() => useRestoreArchivedInboxRow(props));
    return {
      ...view,
      open,
      props,
      restore: async (row = x) => { await act(async () => void view.result.current(row)); },
      settle: async (result: InboxUnarchiveResult) => { await act(async () => finish(result)); },
      reject: async () => { await act(async () => fail(new Error("offline"))); },
    };
  }

  beforeEach(() => useInboxSelectionStore.setState({ leftRowKeyByWorkspace: {}, restoringRow: null }));

  it("moves on only once the restore is confirmed", async () => {
    const view = setupArchive();
    await view.restore();
    expect(view.open).not.toHaveBeenCalled();
    // Holds the page on the row should a realtime refresh drop it first.
    expect(restoring()).toEqual({ wsId: "ws", key: "issue-x" });
    await view.settle({ archived: false, count: 1 });
    expect(view.open).toHaveBeenCalledExactlyOnceWith("issue-y");
  });

  it("stays put when nothing was restored", async () => {
    const view = setupArchive();
    await view.restore();
    await view.settle({ archived: true, count: 0 });
    expect(view.open).not.toHaveBeenCalled();
    expect(restoring()).toBeNull();
    expect(left()).toBeUndefined();
  });

  it("stays put when the restore fails", async () => {
    const view = setupArchive();
    await view.restore();
    await view.reject();
    expect(view.open).not.toHaveBeenCalled();
    expect(restoring()).toBeNull();
    expect(left()).toBeUndefined();
    expect(toast.error).toHaveBeenCalledWith("offline");
  });

  it("does not pull the user back after they opened another row", async () => {
    const view = setupArchive();
    await view.restore();
    view.props.openKey = "issue-z";
    view.rerender();
    await view.settle({ archived: false, count: 1 });
    expect(view.open).not.toHaveBeenCalled();
  });

  it.each([
    ["stays on the row", "ws", "issue-x", 1],
    ["leaves Archived", "ws", null, 0],
    ["opens another archived row", "ws", "issue-z", 0],
    ["switches to a workspace showing the same key", "ws-2", "issue-x", 0],
  ])("goes by the shell once this surface has unmounted: the user %s", async (_case, openWsId, openKey, moves) => {
    const view = setupArchive();
    await view.restore();
    view.unmount();
    // What `KeptRowsRelease` reports on navigation.
    useInboxSelectionStore.getState().releaseRestoringRow(openWsId, openKey);
    await view.settle({ archived: false, count: 1 });
    expect(view.open).toHaveBeenCalledTimes(moves);
    expect(restoring()).toBeNull();
  });

  it("still finds the next row when a realtime refresh already dropped this one", async () => {
    const view = setupArchive("issue-y");
    await view.restore(y);
    view.props.rows = [x, z];
    view.rerender();
    await view.settle({ archived: false, count: 1 });
    expect(view.open).toHaveBeenCalledExactlyOnceWith("issue-z");
  });

  it("leaves the open row alone when another row is restored, and asks once per row", async () => {
    const view = setupArchive("issue-z");
    await view.restore();
    await view.restore();
    expect(api.unarchiveInbox).toHaveBeenCalledTimes(1);
    expect(restoring()).toBeNull();
    expect(left()).toBeUndefined();
    await view.settle({ archived: false, count: 1 });
    expect(view.open).not.toHaveBeenCalled();
  });
});

describe("useArchiveInboxWithUndo", () => {
  it("returns the row it left when undone, so it can be kept in place again", async () => {
    const { result: archive, nav } = setup(useArchiveInboxWithUndo);
    await act(() => archive.current("n-a", "issue-a"));
    expect(left()).toBe("issue-a");

    await act(async () => undoOf().onClick());
    expect(left()).toBeUndefined();
    expect(api.unarchiveInbox).toHaveBeenCalledWith("n-a");
    expect(nav.push).not.toHaveBeenCalled();
  });

  it("refreshes the inbox list and focuses back on the restored row when returnHref is set", async () => {
    const { result: archive, qc, nav, unmount } = setup(useArchiveInboxWithUndo);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    await act(() => archive.current("n-a", "issue-a", { returnHref: "/acme/inbox?issue=issue-a" }));
    // Simulate the detail header unmounting after advancing to the next issue.
    unmount();

    await act(async () => undoOf().onClick());
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-a"));
    expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.list("ws") });
    expect(invalidate.mock.invocationCallOrder.at(-1)!).toBeLessThan(nav.push.mock.invocationCallOrder[0]!);
    expect(useInboxSelectionStore.getState().transitionByWorkspace.ws).toMatchObject({
      targetKey: "issue-a",
      direction: "prev",
    });
    expect(left()).toBeUndefined();
  });

  it("refetches an inactive inbox list cache before focusing back on the restored row", async () => {
    const { result: archive, qc, nav } = setup(useArchiveInboxWithUndo);
    // Populate an inactive query entry with a real queryFn (e.g. user left /inbox before clicking Undo).
    await qc.fetchQuery({ ...inboxListOptions("ws"), staleTime: 0 });
    api.listInbox.mockClear();
    api.listInbox.mockResolvedValueOnce([item("n-a", { issue_id: "issue-a" })]);

    await act(() => archive.current("n-a", "issue-a", { returnHref: "/acme/inbox?issue=issue-a" }));
    await act(async () => undoOf().onClick());
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-a"));
    expect(api.listInbox).toHaveBeenCalledTimes(1);
    expect(api.listInbox.mock.invocationCallOrder[0]!).toBeLessThan(nav.push.mock.invocationCallOrder[0]!);
  });

  it("does not navigate back when the refreshed live inbox list still omits the target row", async () => {
    const { result: archive, qc, nav } = setup(useArchiveInboxWithUndo);
    await qc.fetchQuery({ ...inboxListOptions("ws"), staleTime: 0 });
    api.listInbox.mockClear();
    api.listInbox.mockResolvedValueOnce([item("n-b", { issue_id: "issue-b" })]);

    await act(() => archive.current("n-a", "issue-a", { returnHref: "/acme/inbox?issue=issue-a" }));
    await act(async () => undoOf().onClick());
    await waitFor(() => expect(api.listInbox).toHaveBeenCalledTimes(1));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(nav.push).not.toHaveBeenCalled();
    expect(left()).toBeUndefined();
  });

  it("does not navigate back when unarchive fails", async () => {
    api.unarchiveInbox.mockRejectedValueOnce(new Error("Server error"));
    const { result: archive, nav } = setup(useArchiveInboxWithUndo);
    await act(() => archive.current("n-a", "issue-a", { returnHref: "/acme/inbox?issue=issue-a" }));

    await act(async () => undoOf().onClick());
    expect(toast.error).toHaveBeenCalledWith("Server error");
    expect(nav.push).not.toHaveBeenCalled();
    expect(left()).toBe("issue-a");
  });

  it("does not yank focus back if a newer inbox action starts while undo is in flight", async () => {
    let finishUnarchive!: (val: InboxUnarchiveResult) => void;
    api.unarchiveInbox.mockImplementationOnce(() => new Promise((resolve) => (finishUnarchive = resolve)));
    const { result: archive, nav } = setup(useArchiveInboxWithUndo);
    await act(() => archive.current("n-a", "issue-a", { returnHref: "/acme/inbox?issue=issue-a" }));

    act(() => undoOf().onClick());
    await waitFor(() => expect(api.unarchiveInbox).toHaveBeenCalledWith("n-a"));
    // User starts a newer inbox action before unarchive completes.
    beginInboxUndoAction();
    await act(async () => {
      finishUnarchive({ archived: false, count: 1 });
    });

    expect(left()).toBeUndefined();
    expect(nav.push).not.toHaveBeenCalled();
  });

  it("returns the row when the archive fails", async () => {
    api.archiveInbox.mockRejectedValueOnce(new Error("Offline"));
    const { result: archive } = setup(useArchiveInboxWithUndo);
    await act(() => archive.current("n-a", "issue-a"));
    expect(toast.error).toHaveBeenCalledWith("Offline");
    expect(left()).toBeUndefined();
  });
});

describe("useArchiveInboxBatchWithUndo", () => {
  const items = [
    item("n-a1", { issue_id: "issue-a" }),
    item("n-a2", { issue_id: "issue-a" }),
    item("n-b", { issue_id: "issue-b", read: false }),
    item("n-notice"),
  ];
  const isRead = (row: InboxItem) => row.read === true;

  it("says how many it archived, and its undo restores each row it took and refocuses the open row", async () => {
    const { result: archiveBatch, qc, nav } = setup(useArchiveInboxBatchWithUndo, items);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    await act(() =>
      archiveBatch.current(async () => ({ count: 3 }), isRead, "Failed", "issue-a", {
        returnHref: "/acme/inbox?issue=issue-a",
      }),
    );
    expect(toast.success).toHaveBeenCalledWith(
      "3 notifications archived",
      expect.objectContaining({ duration: 10_000, action: { label: "Undo", onClick: expect.any(Function) } }),
    );

    await act(async () => undoOf().onClick());
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-a"));
    expect(api.unarchiveInbox.mock.calls.map(([id]) => id)).toEqual(["n-a1", "n-notice"]);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.list("ws") });
    expect(useInboxSelectionStore.getState().transitionByWorkspace.ws).toMatchObject({
      targetKey: "issue-a",
      direction: "prev",
    });
    expect(left()).toBeUndefined();
  });

  it("stays quiet when there was nothing to archive", async () => {
    const { result: archiveBatch } = setup(useArchiveInboxBatchWithUndo, items);
    await act(() => archiveBatch.current(async () => ({ count: 0 }), isRead, "Failed", null));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("reports a failure and returns the open row it left", async () => {
    const { result: archiveBatch } = setup(useArchiveInboxBatchWithUndo, items);
    await act(() => archiveBatch.current(() => Promise.reject(new Error("")), isRead, "Failed", "issue-a"));
    expect(toast.error).toHaveBeenCalledWith("Failed");
    expect(left()).toBeUndefined();
  });
});
