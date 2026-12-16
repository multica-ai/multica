import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { inboxKeys } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import type { InboxItem, Issue, IssueStatus } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enInbox from "../../locales/en/inbox.json";
import enIssues from "../../locales/en/issues.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { hasInboxUndo, takeInboxUndo } from "./inbox-undo-toast";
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
}));

vi.mock("sonner", () => {
  let seq = 0;
  return {
    toast: {
      success: vi.fn(() => ++seq),
      error: vi.fn(),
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
    spies.undoMarkDone.mockResolvedValue(undefined);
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
        label: "MUL-A",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      idB = result.current({
        id: "n-b",
        issueId: "iss-b",
        prevStatus: "in_review",
        label: "MUL-B",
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
        label: "MUL-B",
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
        label: "MUL-A",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      spies.mutateCallbacks?.onSuccess?.(spies.mutateCalls[0]!, makeIssue("iss-a", "done", 4));
    });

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
        label: "MUL-A",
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
        label: "MUL-A",
        returnHref: "/acme/inbox?issue=iss-a",
      });
      spies.mutateCallbacks?.onPartialFailure?.(
        new Error("500"),
        spies.mutateCalls[0]!,
        makeIssue("iss-a", "done", 8),
      );
    });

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
});
