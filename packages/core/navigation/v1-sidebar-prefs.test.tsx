// @vitest-environment jsdom
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { IssueViewPreferenceDoc } from "../issue-views/preferences";
import { useV1SidebarActions, useV1SidebarPrefs } from "./v1-sidebar-prefs";

const mockState = vi.hoisted(() => ({
  userId: "user-a" as string | null,
  remoteByUser: new Map<string, { prefs: IssueViewPreferenceDoc; updated_at: string }>(),
  puts: [] as Array<{ userId: string | null; prefs: IssueViewPreferenceDoc; changed_keys?: string[] }>,
}));

vi.mock("../auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: mockState.userId ? { id: mockState.userId } : null }),
}));

vi.mock("../paths/hooks", () => ({
  useWorkspaceSlug: () => "acme",
}));

vi.mock("../api", () => ({
  api: {
    getIssueViewPreference: async () => {
      const saved = mockState.userId ? mockState.remoteByUser.get(mockState.userId) : undefined;
      return {
        scope_type: "v1_sidebar",
        scope_id: null,
        prefs: saved?.prefs ?? { hidden: [], order: [] },
        updated_at: saved?.updated_at ?? "",
      };
    },
    putIssueViewPreference: async (input: { prefs: IssueViewPreferenceDoc; changed_keys?: string[] }) => {
      mockState.puts.push({ userId: mockState.userId, prefs: input.prefs, changed_keys: input.changed_keys });
      const now = "2026-12-23T00:00:00Z";
      if (mockState.userId) {
        mockState.remoteByUser.set(mockState.userId, { prefs: input.prefs, updated_at: now });
      }
      return {
        scope_type: "v1_sidebar",
        scope_id: null,
        prefs: input.prefs,
        updated_at: now,
      };
    },
  },
}));

function makeWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("useV1SidebarPrefs / useV1SidebarActions account isolation", () => {
  beforeEach(() => {
    mockState.userId = "user-a";
    mockState.remoteByUser.clear();
    mockState.puts = [];
  });

  it("never leaks User A's sidebar projects into User B's first save on the same device and workspace", async () => {
    const qcA = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA = renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1"),
        actions: useV1SidebarActions("ws-1", { projects: true }),
      }),
      { wrapper: makeWrapper(qcA) },
    );

    await waitFor(() => expect(hookA.result.current.prefs.loaded).toBe(true));

    // User A adds a project to the sidebar
    await act(async () => {
      hookA.result.current.actions.addProject("proj-secret-a");
    });
    await waitFor(() => expect(mockState.puts).toHaveLength(1));
    expect(mockState.puts[0]?.prefs.addedProjectIds).toEqual(["proj-secret-a"]);

    // User A logs out; React Query cache is cleared; User B logs in with empty remote prefs
    hookA.unmount();
    qcA.clear();
    mockState.userId = "user-b";

    const qcB = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookB = renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1"),
        actions: useV1SidebarActions("ws-1", { projects: true }),
      }),
      { wrapper: makeWrapper(qcB) },
    );

    await waitFor(() => expect(hookB.result.current.prefs.loaded).toBe(true));
    expect(hookB.result.current.prefs.addedProjectIds).toEqual([]);

    // User B hides Docs once — must NOT upload User A's proj-secret-a
    await act(async () => {
      hookB.result.current.actions.setTopItemVisible("docs", false);
    });
    await waitFor(() => expect(mockState.puts).toHaveLength(2));
    expect(mockState.puts[1]?.userId).toBe("user-b");
    expect(mockState.puts[1]?.prefs.showDocs).toBe(false);
    expect(mockState.puts[1]?.prefs.addedProjectIds).toEqual([]);
    expect(mockState.puts[1]?.prefs.projectOrder).toEqual([]);
  });

  it("composes rapid back-to-back layout toggles cleanly on a single account", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1"),
        actions: useV1SidebarActions("ws-1", { projects: true }),
      }),
      { wrapper: makeWrapper(qc) },
    );

    await waitFor(() => expect(result.current.prefs.loaded).toBe(true));

    await act(async () => {
      result.current.actions.setTopItemVisible("docs", false);
      result.current.actions.setTopItemVisible("automation", false);
    });

    await waitFor(() => expect(mockState.puts).toHaveLength(2));
    expect(mockState.puts[1]?.prefs.showDocs).toBe(false);
    expect(mockState.puts[1]?.prefs.showAutomation).toBe(false);
    // Even on a sidebar never saved before, each write claims only its own
    // setting, so it cannot undo what another tab just changed.
    expect(mockState.puts.map((put) => put.changed_keys)).toEqual([["showDocs"], ["showAutomation"]]);
  });

  it("persists inboxWorkingCollapsed across refresh for User A and isolates it from User B on the same workspace", async () => {
    const qcA1 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA1 = renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1"),
        actions: useV1SidebarActions("ws-1", { projects: true }),
      }),
      { wrapper: makeWrapper(qcA1) },
    );
    await waitFor(() => expect(hookA1.result.current.prefs.loaded).toBe(true));
    expect(hookA1.result.current.prefs.inboxWorkingCollapsed).toBe(false);

    // User A manually collapses the Inbox Working shelf
    await act(async () => {
      hookA1.result.current.actions.setInboxWorkingCollapsed(true);
    });
    await waitFor(() => expect(mockState.puts).toHaveLength(1));
    expect(mockState.puts[0]?.prefs.inboxWorkingCollapsed).toBe(true);

    // Full page refresh for User A (unmount + brand-new QueryClient) restores collapsed state
    hookA1.unmount();
    qcA1.clear();
    const qcA2 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA2 = renderHook(() => useV1SidebarPrefs("ws-1"), { wrapper: makeWrapper(qcA2) });
    await waitFor(() => expect(hookA2.result.current.loaded).toBe(true));
    expect(hookA2.result.current.inboxWorkingCollapsed).toBe(true);
    hookA2.unmount();
    qcA2.clear();

    // User B signs in on the same device & workspace with no saved prefs -> defaults expanded (false)
    mockState.userId = "user-b";
    const qcB = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookB = renderHook(() => useV1SidebarPrefs("ws-1"), { wrapper: makeWrapper(qcB) });
    await waitFor(() => expect(hookB.result.current.loaded).toBe(true));
    expect(hookB.result.current.inboxWorkingCollapsed).toBe(false);
  });

  it("persists independent notification and Working densities across refresh and isolates across users", async () => {
    const qcA1 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA1 = renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1"),
        actions: useV1SidebarActions("ws-1", { projects: true }),
      }),
      { wrapper: makeWrapper(qcA1) },
    );
    await waitFor(() => expect(hookA1.result.current.prefs.loaded).toBe(true));
    expect(hookA1.result.current.prefs.inboxNotificationsCompact).toBe(false);
    expect(hookA1.result.current.prefs.inboxWorkingCompact).toBe(true);
    expect(hookA1.result.current.prefs.inboxWorkingScope).toBe("mine");
    expect(hookA1.result.current.prefs.inboxWorkingShowInSidebar).toBe(true);

    await act(async () => {
      hookA1.result.current.actions.setInboxNotificationsCompact(true);
      hookA1.result.current.actions.setInboxWorkingCompact(false);
      hookA1.result.current.actions.setInboxWorkingScope("workspace");
      hookA1.result.current.actions.setInboxWorkingShowInSidebar(false);
    });
    await waitFor(() => expect(mockState.puts).toHaveLength(4));
    expect(mockState.puts[0]?.prefs.inboxWorkingCompact).toBe(true);
    expect(mockState.puts[3]?.prefs.inboxWorkingCompact).toBe(false);
    expect(mockState.puts[3]?.prefs.inboxWorkingScope).toBe("workspace");
    expect(mockState.puts[3]?.prefs.inboxWorkingShowInSidebar).toBe(false);

    // Full reload for User A restores all working preferences
    hookA1.unmount();
    qcA1.clear();
    const qcA2 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA2 = renderHook(() => useV1SidebarPrefs("ws-1"), { wrapper: makeWrapper(qcA2) });
    await waitFor(() => expect(hookA2.result.current.loaded).toBe(true));
    expect(hookA2.result.current.inboxNotificationsCompact).toBe(true);
    expect(hookA2.result.current.inboxWorkingCompact).toBe(false);
    expect(hookA2.result.current.inboxWorkingScope).toBe("workspace");
    expect(hookA2.result.current.inboxWorkingShowInSidebar).toBe(false);
    hookA2.unmount();
    qcA2.clear();

    // User B on the same workspace retains defaults
    mockState.userId = "user-b";
    const qcB = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookB = renderHook(() => useV1SidebarPrefs("ws-1"), { wrapper: makeWrapper(qcB) });
    await waitFor(() => expect(hookB.result.current.loaded).toBe(true));
    expect(hookB.result.current.inboxNotificationsCompact).toBe(false);
    expect(hookB.result.current.inboxWorkingCompact).toBe(true);
    expect(hookB.result.current.inboxWorkingScope).toBe("mine");
    expect(hookB.result.current.inboxWorkingShowInSidebar).toBe(true);
  });

  it("persists inboxWorkingOthersCollapsed across refresh and isolates across users", async () => {
    const qcA1 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA1 = renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1"),
        actions: useV1SidebarActions("ws-1", { projects: true }),
      }),
      { wrapper: makeWrapper(qcA1) },
    );
    await waitFor(() => expect(hookA1.result.current.prefs.loaded).toBe(true));
    expect(hookA1.result.current.prefs.inboxWorkingOthersCollapsed).toBe(false);

    await act(async () => {
      hookA1.result.current.actions.setInboxWorkingOthersCollapsed(true);
    });
    await waitFor(() => expect(mockState.puts).toHaveLength(1));
    expect(mockState.puts[0]?.prefs.inboxWorkingOthersCollapsed).toBe(true);

    hookA1.unmount();
    qcA1.clear();
    const qcA2 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookA2 = renderHook(() => useV1SidebarPrefs("ws-1"), { wrapper: makeWrapper(qcA2) });
    await waitFor(() => expect(hookA2.result.current.loaded).toBe(true));
    expect(hookA2.result.current.inboxWorkingOthersCollapsed).toBe(true);
    hookA2.unmount();
    qcA2.clear();

    mockState.userId = "user-b";
    const qcB = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const hookB = renderHook(() => useV1SidebarPrefs("ws-1"), { wrapper: makeWrapper(qcB) });
    await waitFor(() => expect(hookB.result.current.loaded).toBe(true));
    expect(hookB.result.current.inboxWorkingOthersCollapsed).toBe(false);
  });
});
