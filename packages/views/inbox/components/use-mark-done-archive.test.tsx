import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { MarkDoneUndoUnarchiveError } from "@multica/core/inbox/mutations";
import { inboxKeys } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import type { InboxItem, Issue, IssueStatus } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enInbox from "../../locales/en/inbox.json";
import enIssues from "../../locales/en/issues.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { hasInboxUndo, takeInboxUndo } from "./inbox-undo-toast";
import { useInboxSnooze } from "./use-inbox-snooze";
import { useArchiveInboxWithUndo } from "./use-leave-inbox-row";
import { useUnsubscribeArchive } from "./use-unsubscribe-archive";
import {
  canMarkInboxIssueDone,
  executeMarkDoneUndo,
  resetMarkDoneCoordinatorForTests,
  useMarkDoneArchive,
} from "./use-mark-done-archive";

const spies = vi.hoisted(() => ({
  mutateCallbacks: null as {
    onSuccess?: (vars: Record<string, unknown>, issue: Issue) => void;
    onPartialFailure?: (err: unknown, vars: Record<string, unknown>, issue: Issue) => void;
    onError?: (err: unknown, vars: Record<string, unknown>) => void;
  } | null,
  mutateCalls: [] as Array<Record<string, unknown>>,
  undoMarkDone: vi.fn((..._args: unknown[]) => Promise.resolve()),
  archiveAsync: vi.fn((..._args: unknown[]) => Promise.resolve()),
  unarchiveAsync: vi.fn((..._args: unknown[]) => Promise.resolve({ archived: false, count: 1 })),
  snoozeAsync: vi.fn((..._args: unknown[]) => Promise.resolve()),
  unsnoozeAsync: vi.fn((..._args: unknown[]) => Promise.resolve()),
  unsubCallbacks: null as {
    onSuccess?: (vars: Record<string, unknown>) => void;
    onError?: (err: unknown, vars: Record<string, unknown>) => void;
  } | null,
  unsubCalls: [] as Array<Record<string, unknown>>,
  undoUnsub: vi.fn((..._args: unknown[]) => Promise.resolve()),
}));

vi.mock("sonner", () => {
  let seq = 0;
  return {
    toast: {
      success: vi.fn(() => ++seq),
      error: vi.fn(() => ++seq),
      dismiss: vi.fn(),
    },
  };
});
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => false }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    statuses: [],
    activeStatuses: [],
    categoryOf: (k: string) => k,
    colorOf: () => null,
    iconOf: () => null,
    labelOf: (k: string) => k,
    entryOf: () => undefined,
    inCategory: () => [],
    isLoaded: true,
    isPending: false,
    isError: false,
    retry: () => {},
    hasCustomStatuses: false,
  }),
}));
vi.mock("@multica/core/inbox/mutations", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/inbox/mutations")>()),
  useArchiveInbox: () => ({
    mutateAsync: (...args: unknown[]) => spies.archiveAsync(...args),
  }),
  useUnarchiveInbox: () => ({
    mutateAsync: (...args: unknown[]) => spies.unarchiveAsync(...args),
  }),
  useSnoozeInbox: () => ({
    mutateAsync: (...args: unknown[]) => spies.snoozeAsync(...args),
  }),
  useUnsnoozeInbox: () => ({
    mutateAsync: (...args: unknown[]) => spies.unsnoozeAsync(...args),
  }),
  useUnsubscribeArchiveInbox: (callbacks: typeof spies.unsubCallbacks) => {
    spies.unsubCallbacks = callbacks;
    return {
      mutate: (vars: Record<string, unknown>) => {
        spies.unsubCalls.push(vars);
      },
    };
  },
  undoUnsubscribeArchiveInbox: (...args: unknown[]) => spies.undoUnsub(...args),
  useMarkDoneArchiveInbox: (callbacks: typeof spies.mutateCallbacks) => {
    spies.mutateCallbacks = callbacks;
    return {
      mutate: (vars: Record<string, unknown>) => {
        spies.mutateCalls.push(vars);
      },
    };
  },
  undoMarkDoneArchiveInbox: (...args: unknown[]) => spies.undoMarkDone(...args),
}));

const RESOURCES = { en: { inbox: enInbox, issues: enIssues } };

function makeNav(): NavigationAdapter & { push: ReturnType<typeof vi.fn<(path: string) => void>> } {
  return {
    push: vi.fn<(path: string) => void>(),
    replace: vi.fn<(path: string) => void>(),
    back: vi.fn<() => void>(),
    pathname: "/acme/inbox",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p: string) => p,
    openInNewTab: vi.fn<(path: string) => void>(),
  };
}

function makeIssue(id: string, status: IssueStatus, revision: number): Issue {
  return {
    id,
    workspace_id: "ws",
    identifier: `MUL-${id}`,
    number: 1,
    title: `Title ${id}`,
    status,
    priority: "none",
    position: 0,
    revision,
    created_at: "2026-11-10T08:00:00Z",
    updated_at: "2026-11-10T08:00:00Z",
  } as Issue;
}

describe("canMarkInboxIssueDone (fail-closed custom status guard)", () => {
  const baseItem = (status: IssueStatus): Pick<InboxItem, "issue_id" | "issue_status" | "archived"> => ({
    issue_id: "iss-1",
    issue_status: status,
    archived: false,
  });

  const unloadedCatalog = {
    isLoaded: false,
    entryOf: () => undefined,
    categoryOf: () => "unstarted" as const,
  };

  it("blocks custom closed status using issue.status_category even while /api/issue-statuses is unloaded", () => {
    expect(
      canMarkInboxIssueDone({
        guest: false,
        item: baseItem("wont_fix"),
        issue: { status: "wont_fix", status_category: "closed" },
        catalog: unloadedCatalog,
      }),
    ).toBe(false);
  });

  it("fails closed when a custom status has neither server status_category nor loaded catalog entry", () => {
    expect(
      canMarkInboxIssueDone({
        guest: false,
        item: baseItem("wont_fix"),
        issue: undefined,
        catalog: unloadedCatalog,
      }),
    ).toBe(false);
  });

  it("allows built-in non-terminal statuses even before the catalog loads", () => {
    expect(
      canMarkInboxIssueDone({
        guest: false,
        item: baseItem("in_progress"),
        issue: undefined,
        catalog: unloadedCatalog,
      }),
    ).toBe(true);
  });

  it("allows custom non-terminal status once catalog resolves it as started", () => {
    expect(
      canMarkInboxIssueDone({
        guest: false,
        item: baseItem("awaiting_decision"),
        issue: undefined,
        catalog: {
          isLoaded: true,
          entryOf: (k) => (k === "awaiting_decision" ? ({ key: k } as never) : undefined),
          categoryOf: () => "started",
        },
      }),
    ).toBe(true);
  });
});

describe("useMarkDoneArchive & executeMarkDoneUndo coordinator", () => {
  let qc: QueryClient;
  let nav: ReturnType<typeof makeNav>;

  beforeEach(() => {
    resetMarkDoneCoordinatorForTests();
    takeInboxUndo();
    vi.clearAllMocks();
    spies.mutateCalls = [];
    spies.mutateCallbacks = null;
    spies.unsubCalls = [];
    spies.unsubCallbacks = null;
    spies.undoMarkDone.mockResolvedValue(undefined);
    spies.archiveAsync.mockResolvedValue(undefined);
    spies.unarchiveAsync.mockResolvedValue({ archived: false, count: 1 });
    spies.snoozeAsync.mockResolvedValue(undefined);
    spies.unsnoozeAsync.mockResolvedValue(undefined);
    spies.undoUnsub.mockResolvedValue(undefined);
    useInboxSelectionStore.setState({
      lastClearedByWorkspace: {},
      leftRowKeyByWorkspace: {},
      transitionByWorkspace: {},
    });
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    nav = makeNav();
  });

  afterEach(() => {
    takeInboxUndo();
  });

  const renderMarkDone = () => {
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <NavigationProvider value={nav}>{children}</NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    return renderHook(() => useMarkDoneArchive(), { wrapper });
  };

  it("keeps Undo bound to the latest user action when an older response returns last (out-of-order)", async () => {
    const { result } = renderMarkDone();

    let idA!: number;
    let idB!: number;
    act(() => {
      idA = result.current({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      idB = result.current({
        id: "n-b",
        issueId: "iss-b",
        prevStatus: "in_review",
        returnHref: "/acme/inbox?issue=iss-b",
      });
    });

    // B finishes first, then A finishes last.
    act(() => {
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[1]!, makeIssue("iss-b", "done", 12));
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 7));
    });

    expect(idB).toBeGreaterThan(idA);
    expect(hasInboxUndo()).toBe(true);

    // Pressing Z must undo B (revision 12), NOT A.
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });

    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(1));
    expect(spies.undoMarkDone).toHaveBeenCalledWith(qc, "ws", {
      id: "n-b",
      issueId: "iss-b",
      prevStatus: "in_review",
      expectedRevision: 12,
      unarchive: true,
    });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=iss-b");
  });

  it("waits for an in-flight write before undoing and deduplicates Toast vs Inbox Zero undo", async () => {
    const { result } = renderMarkDone();

    let actionId!: number;
    act(() => {
      actionId = result.current({
        id: "n-b",
        issueId: "iss-b",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=iss-b",
      });
    });

    // User immediately triggers Inbox Zero undo while the forward write is still in-flight.
    const undoPromise = executeMarkDoneUndo({
      qc,
      wsId: "ws",
      actionId,
      itemId: "n-b",
      issueId: "iss-b",
      prevStatus: "in_progress",
      returnHref: "/acme/inbox?issue=iss-b",
      push: nav.push,
      conflictMessage: "Conflict",
      fallbackErrorMessage: "Failed",
    });

    // Must wait until forward write finishes.
    await Promise.resolve();
    expect(spies.undoMarkDone).not.toHaveBeenCalled();

    // Forward write settles with revision 9.
    act(() => {
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-b", "done", 9));
    });

    // Because undo already started, the late onSuccess must NOT pop a duplicate toast.
    expect(hasInboxUndo()).toBe(false);

    await undoPromise;
    expect(spies.undoMarkDone).toHaveBeenCalledTimes(1);
    expect(spies.undoMarkDone).toHaveBeenCalledWith(qc, "ws", {
      id: "n-b",
      issueId: "iss-b",
      prevStatus: "in_progress",
      expectedRevision: 9,
      unarchive: true,
    });

    // Calling undo a second time for the same actionId is a no-op.
    const second = await executeMarkDoneUndo({
      qc,
      wsId: "ws",
      actionId,
      itemId: "n-b",
      issueId: "iss-b",
      prevStatus: "in_progress",
      returnHref: "/acme/inbox?issue=iss-b",
      push: nav.push,
      conflictMessage: "Conflict",
      fallbackErrorMessage: "Failed",
    });
    expect(second).toBe(false);
    expect(spies.undoMarkDone).toHaveBeenCalledTimes(1);
  });

  it("navigates back to the restored item after refreshing the inbox list on Toast Undo", async () => {
    const { result } = renderMarkDone();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    act(() => {
      result.current({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "todo",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 4));
    });

    expect(toast.success).toHaveBeenCalledWith(
      "Done and archived",
      expect.objectContaining({
        description: undefined,
        action: expect.objectContaining({ label: "Undo" }),
      }),
    );

    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });

    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=iss-a"));
    expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.list("ws") });
    expect(useInboxSelectionStore.getState().transitionByWorkspace.ws?.direction).toBe("prev");
  });

  it("shows conflict message and clears stale undo when another window modified the issue", async () => {
    spies.undoMarkDone.mockRejectedValueOnce(
      new ApiError("Conflict", 409, "Conflict", { code: "revision_conflict" }),
    );
    const { result } = renderMarkDone();

    let actionId!: number;
    act(() => {
      actionId = result.current({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      useInboxSelectionStore.getState().recordLastCleared("ws", {
        kind: "done_archived",
        actionId,
        itemId: "n-a",
        issueId: "iss-a",
        prevStatus: "in_progress",
        key: "iss-a",
        label: "MUL-A",
        href: "/acme/inbox?issue=iss-a",
        clearedAt: Date.now(),
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 5));
    });

    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        "This issue changed elsewhere — refreshed to the latest state",
      ),
    );
    expect(nav.push).not.toHaveBeenCalled();
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toBeUndefined();
  });

  it("keeps status-only Undo available when updateIssue succeeded but archiveInbox failed", async () => {
    const { result } = renderMarkDone();

    act(() => {
      result.current({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "in_review",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      spies.mutateCallbacks?.onPartialFailure?.(
        new Error("500"),
        spies.mutateCalls[0]!,
        makeIssue("iss-a", "done", 8),
      );
    });

    expect(toast.success).toHaveBeenCalledWith(
      "Done, but couldn't archive",
      expect.objectContaining({
        description: undefined,
        action: expect.objectContaining({ label: "Undo" }),
      }),
    );

    expect(hasInboxUndo()).toBe(true);
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });

    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(1));
    expect(spies.undoMarkDone).toHaveBeenCalledWith(qc, "ws", {
      id: "n-a",
      issueId: "iss-a",
      prevStatus: "in_review",
      expectedRevision: 8,
      unarchive: false,
    });
  });

  it("keeps Z bound to B when Archive (E) on A resolves after Mark done (D) on B", async () => {
    let resolveArchiveA!: () => void;
    spies.archiveAsync.mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          resolveArchiveA = resolve;
        }),
    );

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <NavigationProvider value={nav}>{children}</NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    const { result } = renderHook(
      () => ({
        archive: useArchiveInboxWithUndo(),
        markDone: useMarkDoneArchive(),
      }),
      { wrapper },
    );

    // 1. User presses E on A (slow archive request still in flight).
    let archivePromise!: Promise<unknown>;
    act(() => {
      archivePromise = result.current.archive("n-a", "iss-a");
    });

    // 2. User presses D on B and B settles first.
    act(() => {
      result.current.markDone({
        id: "n-b",
        issueId: "iss-b",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=iss-b",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-b", "done", 14));
    });

    // 3. A's delayed archive response finally arrives — must NOT hijack Z from B.
    await act(async () => {
      resolveArchiveA();
      await archivePromise;
    });

    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });

    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(1));
    expect(spies.undoMarkDone).toHaveBeenCalledWith(qc, "ws", {
      id: "n-b",
      issueId: "iss-b",
      prevStatus: "in_progress",
      expectedRevision: 14,
      unarchive: true,
    });
    expect(spies.unarchiveAsync).not.toHaveBeenCalled();
  });

  it("records status-revert progress when unarchive fails during Undo so retry skips status update instead of 409", async () => {
    spies.undoMarkDone
      .mockRejectedValueOnce(new MarkDoneUndoUnarchiveError(new Error("500 unarchive failed")))
      .mockResolvedValueOnce(undefined);

    const { result } = renderMarkDone();
    let actionId!: number;
    act(() => {
      actionId = result.current({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      useInboxSelectionStore.getState().recordLastCleared("ws", {
        kind: "done_archived",
        actionId,
        itemId: "n-a",
        issueId: "iss-a",
        prevStatus: "in_progress",
        key: "iss-a",
        label: "MUL-A",
        href: "/acme/inbox?issue=iss-a",
        clearedAt: Date.now(),
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 19));
    });

    // First undo attempt: status reverted (rev 19 -> 20), unarchive returned 500.
    const first = await executeMarkDoneUndo({
      qc,
      wsId: "ws",
      actionId,
      itemId: "n-a",
      issueId: "iss-a",
      prevStatus: "in_progress",
      returnHref: "/acme/inbox?issue=iss-a",
      push: nav.push,
      conflictMessage: "Conflict",
      fallbackErrorMessage: "Failed",
    });
    expect(first).toBe(false);
    expect(toast.error).toHaveBeenCalledWith("500 unarchive failed");
    // Undo entry stays available for retry.
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toBeDefined();

    // Second undo attempt: skips status update (`revertStatus: false`), only unarchives.
    const second = await executeMarkDoneUndo({
      qc,
      wsId: "ws",
      actionId,
      itemId: "n-a",
      issueId: "iss-a",
      prevStatus: "in_progress",
      returnHref: "/acme/inbox?issue=iss-a",
      push: nav.push,
      conflictMessage: "Conflict",
      fallbackErrorMessage: "Failed",
    });
    expect(second).toBe(true);
    expect(spies.undoMarkDone).toHaveBeenNthCalledWith(1, qc, "ws", {
      id: "n-a",
      issueId: "iss-a",
      prevStatus: "in_progress",
      expectedRevision: 19,
      unarchive: true,
    });
    expect(spies.undoMarkDone).toHaveBeenNthCalledWith(2, qc, "ws", {
      id: "n-a",
      issueId: "iss-a",
      prevStatus: "in_progress",
      expectedRevision: 19,
      revertStatus: false,
      unarchive: true,
    });
    expect(useInboxSelectionStore.getState().lastClearedByWorkspace.ws).toBeUndefined();
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=iss-a");
  });

  it("dismisses A's mark-done toast immediately when B starts Snooze (H) or Unsubscribe (Shift+E), and drops late A responses in reverse order", async () => {
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <NavigationProvider value={nav}>{children}</NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    const { result } = renderHook(
      () => ({
        markDone: useMarkDoneArchive(),
        snooze: useInboxSnooze().snooze,
        unsub: useUnsubscribeArchive(),
      }),
      { wrapper },
    );

    // Direction 1a: D on A completes (toast visible), then H on B starts (delayed).
    // A's toast must close immediately so Z cannot revert A while B is in-flight.
    let resolveSnoozeB!: () => void;
    spies.snoozeAsync.mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          resolveSnoozeB = resolve;
        }),
    );
    act(() => {
      result.current.markDone({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "todo",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 3));
    });
    expect(hasInboxUndo()).toBe(true);

    act(() => {
      result.current.snooze({ id: "n-b", issue_id: "iss-b" }, new Date(Date.now() + 3_600_000));
    });
    expect(hasInboxUndo()).toBe(false);
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });
    expect(spies.undoMarkDone).not.toHaveBeenCalled();

    // Direction 1b: D on A completes, then Shift+E on B starts (delayed).
    await act(async () => {
      resolveSnoozeB();
    });
    act(() => {
      result.current.markDone({
        id: "n-a2",
        issueId: "iss-a2",
        prevStatus: "todo",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[1]!, makeIssue("iss-a2", "done", 4));
    });
    expect(hasInboxUndo()).toBe(true);

    act(() => {
      result.current.unsub({ id: "n-b2", issueId: "iss-b2" }, "issue");
    });
    expect(hasInboxUndo()).toBe(false);
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });
    expect(spies.undoMarkDone).not.toHaveBeenCalled();

    // Direction 2a: H on A (delayed) -> D on B (fast) -> A resolves last; Z undoes B.
    let resolveSnoozeA!: () => void;
    spies.snoozeAsync.mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          resolveSnoozeA = resolve;
        }),
    );
    act(() => {
      result.current.snooze({ id: "n-sa", issue_id: "iss-sa" }, new Date(Date.now() + 3_600_000));
      result.current.markDone({
        id: "n-db",
        issueId: "iss-db",
        prevStatus: "in_progress",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[2]!, makeIssue("iss-db", "done", 15));
    });
    await act(async () => {
      resolveSnoozeA();
    });
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });
    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(1));
    expect(spies.undoMarkDone).toHaveBeenLastCalledWith(qc, "ws", {
      id: "n-db",
      issueId: "iss-db",
      prevStatus: "in_progress",
      expectedRevision: 15,
      unarchive: true,
    });
    expect(spies.unsnoozeAsync).not.toHaveBeenCalled();

    // Direction 2b: Shift+E on A (delayed) -> D on B (fast) -> A resolves last; Z undoes B.
    act(() => {
      result.current.unsub({ id: "n-ua", issueId: "iss-ua" }, "issue");
      result.current.markDone({
        id: "n-db2",
        issueId: "iss-db2",
        prevStatus: "in_review",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[3]!, makeIssue("iss-db2", "done", 16));
      // A's delayed unsubscribe finishes after B
      spies.unsubCallbacks?.onSuccess?.(spies.unsubCalls.at(-1)!);
    });
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });
    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(2));
    expect(spies.undoMarkDone).toHaveBeenLastCalledWith(qc, "ws", {
      id: "n-db2",
      issueId: "iss-db2",
      prevStatus: "in_review",
      expectedRevision: 16,
      unarchive: true,
    });
    expect(spies.undoUnsub).not.toHaveBeenCalled();
  });

  it("offers a retryable error toast and Z shortcut when Toast Undo fails during unarchive (non-Inbox-Zero)", async () => {
    spies.undoMarkDone
      .mockRejectedValueOnce(new MarkDoneUndoUnarchiveError(new Error("500 unarchive failed")))
      .mockResolvedValueOnce(undefined);

    const { result } = renderMarkDone();
    act(() => {
      result.current({
        id: "n-a",
        issueId: "iss-a",
        prevStatus: "in_progress",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 21));
    });

    // First Z from Toast Undo: status reverts, unarchive returns 500 -> error toast keeps Z retryable.
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });
    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(1));
    expect(hasInboxUndo()).toBe(true);
    expect(toast.error).toHaveBeenCalledWith(
      "500 unarchive failed",
      expect.objectContaining({
        action: expect.objectContaining({ label: "Retry" }),
      }),
    );

    // Second Z retries ONLY unarchive (`revertStatus: false`) and navigates back to A.
    await act(async () => {
      fireEvent.keyDown(document, { key: "z", code: "KeyZ" });
    });
    await waitFor(() => expect(spies.undoMarkDone).toHaveBeenCalledTimes(2));
    expect(spies.undoMarkDone).toHaveBeenNthCalledWith(2, qc, "ws", {
      id: "n-a",
      issueId: "iss-a",
      prevStatus: "in_progress",
      expectedRevision: 21,
      revertStatus: false,
      unarchive: true,
    });
    expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=iss-a");
  });
});
