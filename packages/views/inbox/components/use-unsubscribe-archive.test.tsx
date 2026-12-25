import { afterEach, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { createQueryClient } from "@multica/core/query-client";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { inboxKeys } from "@multica/core/inbox/queries";
import { I18nProvider } from "@multica/core/i18n/react";
import { toast } from "sonner";
import enInbox from "../../locales/en/inbox.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { dismissInboxUndo } from "./inbox-undo-toast";
import { useUnsubscribeArchive } from "./use-unsubscribe-archive";
import { useKeptOpenInboxRow } from "./use-kept-open-inbox-row";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import type { InboxItem } from "@multica/core/types";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-review" }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }));
afterEach(() => { dismissInboxUndo(); cleanup(); vi.clearAllMocks(); });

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

it.each(["failure", "undo"])("keeps the last row on a later side-effect archive after unsubscribe %s", async (outcome) => {
  useInboxSelectionStore.setState({ heldRows: {}, leftRowKeyByWorkspace: {} });
  const qc = createQueryClient();
  qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retryDelay: 0 } });
  const nav = makeNav();
  const row = { id: "notification-review", issue_id: "issue-review", archived: false } as InboxItem;
  const filters = {};
  const unarchiveInbox = vi.fn(async () => ({}));
  setApiInstance({
    unsubscribeFromIssue: vi.fn(async () => {
      if (outcome === "failure") throw new Error("unsubscribe failed");
    }),
    archiveInbox: vi.fn(async () => ({})),
    undoUnsubscribeFromIssue: vi.fn(async () => {}),
    unarchiveInbox,
    listSubscribedIssueIds: vi.fn(async () => []),
  } as unknown as ApiClient);
  const { result, rerender } = renderHook(({ rows }: { rows: InboxItem[] }) => ({
    unsubscribe: useUnsubscribeArchive(),
    list: useKeptOpenInboxRow("ws-review", "section", rows, rows, "issue-review", filters),
  }), {
    initialProps: { rows: [row] },
    wrapper: ({ children }) => <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { inbox: enInbox } }}>
        <NavigationProvider value={nav}>{children}</NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  });
  act(() => {
    result.current.unsubscribe({ id: row.id, issueId: row.issue_id! });
    useInboxSelectionStore.getState().leaveRow("ws-review", row.issue_id!);
  });
  if (outcome === "failure") {
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("unsubscribe failed"));
  } else {
    await waitFor(() => expect(toast.success).toHaveBeenCalledOnce());
    rerender({ rows: [] });
    const options = vi.mocked(toast.success).mock.calls[0]![1] as unknown as { action: { onClick: () => void } };
    await act(async () => options.action.onClick());
    await waitFor(() => expect(unarchiveInbox).toHaveBeenCalledWith(row.id));
    rerender({ rows: [row] });
  }
  rerender({ rows: [] });
  expect(result.current.list.kept?.reason).toBe("archived");
  expect(result.current.list.rows).toEqual([row]);
});

it.each([[false, false], [false, true], [true, false], [true, true]])("reports completion (navigation=%s, failure=%s)", async (navigate, fail) => {
  const qc = createQueryClient();
  qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retryDelay: 0 } });
  const nav = makeNav();
  let finish!: () => void;
  let reject!: (error: Error) => void;
  const request = new Promise<void>((resolve, rejectRequest) => { finish = resolve; reject = rejectRequest; });
  const unsubscribe = vi.fn(() => request);
  const archive = vi.fn(async () => ({}));
  setApiInstance({
    unsubscribeFromIssue: unsubscribe,
    archiveInbox: archive,
    listSubscribedIssueIds: vi.fn(async () => []),
  } as unknown as ApiClient);
  const { result, unmount } = renderHook(() => useUnsubscribeArchive(), {
    wrapper: ({ children }) => <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { inbox: enInbox } }}>
        <NavigationProvider value={nav}>{children}</NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  });
  act(() => result.current({ id: "notification-review", issueId: "issue-review" }));
  await waitFor(() => expect(unsubscribe).toHaveBeenCalled());
  if (navigate) unmount(); // IssueDetailRoute keys the containing IssuePeekHost by canonicalId.
  await act(async () => { if (fail) reject(new Error("request failed")); else finish(); });
  await waitFor(() => expect(qc.getMutationCache().getAll()[0]?.state.status).toBe(fail ? "error" : "success"));
  if (fail) {
    expect(archive).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalledOnce();
  } else {
    expect(archive).toHaveBeenCalledOnce();
    expect(toast.success).toHaveBeenCalledWith("Unsubscribed and archived", expect.objectContaining({
      description: undefined,
      action: expect.objectContaining({ label: "Undo" }),
    }));
  }
});

it("undoes from the toast after the page is gone by restoring and focusing the returned row", async () => {
  const qc = createQueryClient();
  qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retryDelay: 0 } });
  const nav = makeNav();
  const invalidate = vi.spyOn(qc, "invalidateQueries");
  const subscribeToIssue = vi.fn(async () => {});
  const undoUnsubscribeFromIssue = vi.fn(async () => {});
  const unarchiveInbox = vi.fn(async () => ({}));
  setApiInstance({
    unsubscribeFromIssue: vi.fn(async () => {}),
    archiveInbox: vi.fn(async () => ({})),
    subscribeToIssue,
    undoUnsubscribeFromIssue,
    unarchiveInbox,
    listSubscribedIssueIds: vi.fn(async () => []),
  } as unknown as ApiClient);
  const { result, unmount } = renderHook(() => useUnsubscribeArchive(), {
    wrapper: ({ children }) => <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { inbox: enInbox } }}>
        <NavigationProvider value={nav}>{children}</NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  });
  act(() =>
    result.current({
      id: "notification-review",
      issueId: "issue-review",
      returnHref: "/acme/inbox?issue=issue-review",
    }),
  );
  unmount();
  await waitFor(() => expect(toast.success).toHaveBeenCalledOnce());
  const options = vi.mocked(toast.success).mock.calls[0]![1] as unknown as { action: { onClick: () => void } };
  await act(async () => options.action.onClick());
  await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=issue-review"));
  expect(unarchiveInbox).toHaveBeenCalledWith("notification-review");
  expect(undoUnsubscribeFromIssue).toHaveBeenCalledWith("issue-review");
  expect(subscribeToIssue).not.toHaveBeenCalled();
  expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.list("ws-review") });
  expect(useInboxSelectionStore.getState().transitionByWorkspace["ws-review"]).toMatchObject({
    targetKey: "issue-review",
    direction: "prev",
  });
});

it("confirms subtree unsubscribe with a concise single-line toast", async () => {
  const qc = createQueryClient();
  qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retryDelay: 0 } });
  const nav = makeNav();
  setApiInstance({
    unsubscribeFromIssueSubtree: vi.fn(async () => ({})),
    archiveInbox: vi.fn(async () => ({})),
    listSubscribedIssueIds: vi.fn(async () => []),
  } as unknown as ApiClient);
  const { result } = renderHook(() => useUnsubscribeArchive(), {
    wrapper: ({ children }) => <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { inbox: enInbox } }}>
        <NavigationProvider value={nav}>{children}</NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  });
  act(() => result.current({ id: "notification-review", issueId: "issue-review" }, "subtree"));
  await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Unsubscribed with sub-issues"));
});
