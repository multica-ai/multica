/**
 * @vitest-environment jsdom
 */
import { focusManager, QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { WSClient } from "../api/ws-client";
import { useShowsProjectActivity } from "../projects/activity-refresh";
import { projectKeys, projectListOptions } from "../projects/queries";
import type { Project } from "../types";
import { COALESCED_REFRESH_WINDOW_MS } from "./coalesced-refresh";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

vi.mock("../platform/workspace-storage", () => ({
  getCurrentWsId: () => "ws-1",
  getCurrentSlug: () => "test-ws",
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));

vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

function createRecordingWs() {
  const handlers: Record<string, (p: unknown) => void> = {};
  const anyHandlers: ((msg: { type: string; payload: unknown }) => void)[] = [];
  const ws = {
    on: vi.fn((event: string, handler: (p: unknown) => void) => {
      handlers[event] = handler;
      return () => {};
    }),
    onAny: vi.fn((handler: (msg: { type: string; payload: unknown }) => void) => {
      anyHandlers.push(handler);
      return () => {};
    }),
    onReconnect: vi.fn(() => () => {}),
  } as unknown as WSClient;
  return { ws, handlers, anyHandlers };
}

const stores = {
  authStore: Object.assign(() => ({}), {
    getState: () => ({ user: { id: "u1" } }),
    subscribe: () => () => {},
    setState: () => {},
    destroy: () => {},
  }),
} as unknown as RealtimeSyncStores;

const project = (last_activity_at: string) =>
  ({
    id: "project-1",
    workspace_id: "ws-1",
    title: "Launch",
    status: "in_progress",
    priority: "high",
    created_at: "2026-11-01T00:00:00Z",
    updated_at: "2026-11-01T00:00:00Z",
    last_activity_at,
  }) as Project;

describe("useRealtimeSync — project recent activity", () => {
  let qc: QueryClient;
  let listProjects: ReturnType<typeof vi.fn>;

  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );

  // The project list is mounted as the sidebar keeps it; `shown` stands for a
  // sidebar ordered by recent activity.
  function mount(shown: boolean) {
    const { ws, handlers, anyHandlers } = createRecordingWs();
    const view = renderHook(
      ({ shown }: { shown: boolean }) => {
        useRealtimeSync(ws, stores);
        const list = useQuery(projectListOptions("ws-1"));
        useShowsProjectActivity("ws-1", shown);
        return list;
      },
      { initialProps: { shown }, wrapper },
    );
    return { ...view, handlers, anyHandlers };
  }

  // Every event that advances an issue's activity, none carrying the project.
  function emitIssueActivity(handlers: Record<string, (p: unknown) => void>) {
    act(() => {
      handlers["comment:created"]?.({ comment: { id: "c1", issue_id: "issue-1" } });
      handlers["comment:updated"]?.({ comment: { id: "c1", issue_id: "issue-1" } });
      handlers["comment:deleted"]?.({ issue_id: "issue-1" });
      handlers["issue_labels:changed"]?.({ issue_id: "issue-1", labels: [] });
      handlers["issue_properties:changed"]?.({ issue_id: "issue-1", properties: {} });
      handlers["issue_metadata:changed"]?.({ issue_id: "issue-1", metadata: {} });
    });
  }

  async function advance(ms: number) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }

  async function setPageVisible(visible: boolean) {
    await act(async () => {
      focusManager.setFocused(visible);
    });
  }

  // Mounts the list as the Projects page does.
  function openProjectsPage() {
    return renderHook(
      () => {
        const list = useQuery(projectListOptions("ws-1"));
        useShowsProjectActivity("ws-1");
        return list;
      },
      { wrapper },
    );
  }

  const isInvalidated = () => qc.getQueryState(projectKeys.list("ws-1"))?.isInvalidated;

  const cachedActivity = () =>
    qc.getQueryData<{ projects: Project[] }>(projectKeys.list("ws-1"))?.projects[0]?.last_activity_at;

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
    qc.setQueryData(projectKeys.list("ws-1"), { projects: [project("2026-11-10T00:00:00Z")], total: 1 });
    listProjects = vi.fn().mockResolvedValue({ projects: [project("2026-11-15T03:00:00Z")], total: 1 });
    setApiInstance({ listProjects } as unknown as ApiClient);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  it("refetches the project list once per burst of issue activity while a view shows it", async () => {
    const { handlers } = mount(true);

    emitIssueActivity(handlers);
    await advance(200);
    emitIssueActivity(handlers);
    await advance(200);
    expect(listProjects).not.toHaveBeenCalled();

    await advance(COALESCED_REFRESH_WINDOW_MS);
    expect(listProjects).toHaveBeenCalledTimes(1);
    expect(cachedActivity()).toBe("2026-11-15T03:00:00Z");
  });

  it("leaves the list alone while no view shows project activity, and refetches it once one opens", async () => {
    const { handlers } = mount(false);

    emitIssueActivity(handlers);
    await advance(2_000);
    expect(listProjects).not.toHaveBeenCalled();
    expect(isInvalidated()).toBe(false);

    // Hover cards, pickers and issue pages mount the list without reading its activity.
    const hoverCard = renderHook(() => useQuery(projectListOptions("ws-1")), { wrapper });
    await advance(0);
    hoverCard.unmount();
    expect(listProjects).not.toHaveBeenCalled();
    expect(cachedActivity()).toBe("2026-11-10T00:00:00Z");

    openProjectsPage();
    await advance(0);
    expect(listProjects).toHaveBeenCalledTimes(1);
    expect(cachedActivity()).toBe("2026-11-15T03:00:00Z");
  });

  it("loads the list once when the Projects page opens on an empty cache after activity", async () => {
    qc.removeQueries({ queryKey: projectKeys.list("ws-1") });
    const { ws, handlers } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper });
    emitIssueActivity(handlers);

    openProjectsPage();
    await advance(0);
    expect(listProjects).toHaveBeenCalledTimes(1);
  });

  it("refetches once when a mounted view starts showing activity, and stops when it no longer does", async () => {
    const { handlers, rerender } = mount(false);
    emitIssueActivity(handlers);
    await advance(2_000);
    expect(listProjects).not.toHaveBeenCalled();

    // The sidebar switches to ordering projects by recent activity.
    rerender({ shown: true });
    await advance(0);
    expect(listProjects).toHaveBeenCalledTimes(1);
    expect(cachedActivity()).toBe("2026-11-15T03:00:00Z");

    rerender({ shown: false });
    emitIssueActivity(handlers);
    await advance(2_000);
    expect(listProjects).toHaveBeenCalledTimes(1);

    rerender({ shown: true });
    await advance(0);
    expect(listProjects).toHaveBeenCalledTimes(2);

    // Nothing moved since: showing it again asks for nothing.
    rerender({ shown: false });
    rerender({ shown: true });
    await advance(2_000);
    expect(listProjects).toHaveBeenCalledTimes(2);
  });

  it("holds the refresh while the page is hidden and refetches once when it is shown", async () => {
    const { handlers } = mount(true);
    await setPageVisible(false);
    for (let i = 0; i < 5; i++) {
      emitIssueActivity(handlers);
      await advance(1_000);
    }
    expect(listProjects).not.toHaveBeenCalled();

    await setPageVisible(true);
    await advance(0);
    expect(listProjects).toHaveBeenCalledTimes(1);
    await advance(2_000);
    expect(listProjects).toHaveBeenCalledTimes(1);
  });

  it("refreshes project progress when a label is deleted", async () => {
    const { anyHandlers } = mount(false);
    const progressKey = projectKeys.progress("ws-1", "project-1");
    qc.setQueryData(progressKey, { by_label: [] });

    act(() => {
      for (const handler of anyHandlers) handler({ type: "label:deleted", payload: { label_id: "label-1" } });
    });
    await advance(200);

    expect(qc.getQueryState(progressKey)?.isInvalidated).toBe(true);
  });

  it("leaves the project list alone on non-status, non-project issue:updated edits until an activity view opens", async () => {
    const { handlers } = mount(false);
    const fullIssue = {
      id: "issue-1",
      workspace_id: "ws-1",
      project_id: "project-1",
      status: "in_progress",
      title: "Edited title",
      description: "Edited description",
      revision: 2,
    };

    act(() => {
      handlers["issue:updated"]?.({
        issue: fullIssue,
        status_changed: false,
        project_changed: false,
        assignee_changed: false,
        parent_changed: false,
      });
    });
    await advance(2_000);
    expect(listProjects).not.toHaveBeenCalled();
    expect(isInvalidated()).toBe(false);

    openProjectsPage();
    await advance(0);
    expect(listProjects).toHaveBeenCalledTimes(1);
    expect(cachedActivity()).toBe("2026-11-15T03:00:00Z");
  });
});
