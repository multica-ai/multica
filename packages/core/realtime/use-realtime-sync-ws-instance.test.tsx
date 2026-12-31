/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, QueryObserver, useQuery, focusManager, onlineManager, type InvalidateQueryFilters, type QueryKey } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import type { WSClient } from "../api/ws-client";
import { replayRealtimeEvent } from "../api/realtime-observer";
import { projectResourceKeys, projectResourcesOptions } from "../projects/resource-queries";
import type { ProjectResource } from "../types/project";
import { COALESCED_REFRESH_WINDOW_MS } from "./coalesced-refresh";
import { EMPTY_ISSUE_VIEW_PREFERENCE } from "../api/schemas";
import { defaultStorage } from "../platform/storage";
import { childIssuesOptions, issueKeys } from "../issues/queries";
import { issueSystemWakeupsOptions, issueWakeupsOptions } from "../issues/wakeups";
import { chatKeys } from "../chat/queries";
import { docKeys } from "../docs/queries";
import { inboxKeys } from "../inbox/queries";
import { autopilotKeys } from "../autopilots/queries";
import { runtimeKeys, runtimeListOptions } from "../runtimes/queries";
import { runVerificationKeys } from "../run-verification";
import { agentActivityKeys, agentRunCountsKeys, agentTaskSnapshotKeys, agentTaskSnapshotOptions, agentTasksOptions, taskUsageKeys, workspaceWorkingAgentsKeys, workspaceWorkingAgentsOptions } from "../agents/queries";
import { agentListOptions, myInvitationListOptions, workspaceKeys } from "../workspace/queries";
import { issueStatusKeys } from "../issue-statuses/queries";
import { issueWorkflowKeys } from "../issue-workflows/queries";
import { issueViewKeys } from "../issue-views/queries";
import { issueViewPrefKeys } from "../issue-views/preferences";
import { useGitHubConnectionStore } from "../github/connection-store";
import {
  markWorkspaceDeletePending,
  unmarkWorkspaceDeletePending,
} from "../workspace/pending-delete";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { AgentTask, Invitation, Issue, IssueTableQuerySpec } from "../types";
import { createQueryClient } from "../query-client";
import { getCurrentWsId } from "../platform/workspace-storage";
import { forgetLocalSearchIndex } from "../search-index/instance";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

vi.mock("../search-index/instance", () => ({
  forgetLocalSearchIndex: vi.fn(async () => undefined),
}));

vi.mock("../platform/workspace-storage", () => ({
  getCurrentWsId: vi.fn(() => "ws-1"),
  getCurrentSlug: () => "test-ws",
  // Draft stores are now loaded transitively (storage-cleanup → register-all-drafts)
  // so their persist wiring must resolve against this mock.
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));

vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

function createMockWs(): WSClient {
  return {
    on: vi.fn(() => () => {}),
    onAny: vi.fn(() => () => {}),
    onReconnect: vi.fn(() => () => {}),
  } as unknown as WSClient;
}

function createStores(): RealtimeSyncStores {
  return {
    authStore: Object.assign(() => ({}), {
      getState: () => ({ user: { id: "u1" } }),
      subscribe: () => () => {},
      setState: () => {},
      destroy: () => {},
    }),
  } as unknown as RealtimeSyncStores;
}

function createWrapper(qc: QueryClient) {
  // Named function (not arrow) so react/display-name lint rule passes —
  // anonymous render-fn components break that rule even in test files.
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("useRealtimeSync — ws instance change", () => {
  let qc: QueryClient;
  let stores: RealtimeSyncStores;
  let invalidateSpy: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    stores = createStores();
    invalidateSpy = vi.spyOn(qc, "invalidateQueries");
  });

  it("receives a GitHub handoff without a settings-page subscriber and removes its listener on teardown", () => {
    const ws = createMockWs();
    const unsubscribe = vi.fn();
    vi.mocked(ws.on).mockImplementation((event) =>
      event === "github_installation:created" ? unsubscribe : () => {},
    );
    const { unmount } = renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const handler = vi.mocked(ws.on).mock.calls.find(([name]) => name === "github_installation:created")?.[1];
    expect(handler).toBeDefined();
    useGitHubConnectionStore.getState().begin("ws-1", "own-connection");
    act(() => handler!({ installation: { id: "install-1", workspace_id: "ws-1" }, connection_id: "own-connection" }));
    expect(useGitHubConnectionStore.getState().connection?.installationID).toBe("install-1");
    unmount();
    expect(unsubscribe).toHaveBeenCalled();
    useGitHubConnectionStore.getState().reset();
  });

  it("skips invalidation on first non-null ws instance", () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });

    // The main effect calls invalidateQueries for its own setup, but the
    // ws-instance-change effect should NOT have fired invalidation.
    // The only invalidateQueries calls should come from the main effect's
    // event handlers, not from the instance-change effect.
    // We verify by checking that no call was made with workspaceKeys.list()
    // pattern from the instance-change path (it logs a specific message).
    // Simpler: count calls — first mount with a ws should not trigger the
    // workspace-scoped bulk invalidation.
    expect(invalidateSpy).not.toHaveBeenCalled();
  });

  it("does not invalidate when ws goes from instance to null", () => {
    const ws1 = createMockWs();
    const { rerender } = renderHook(
      ({ ws }) => useRealtimeSync(ws, stores),
      { initialProps: { ws: ws1 as WSClient | null }, wrapper: createWrapper(qc) },
    );

    invalidateSpy.mockClear();
    rerender({ ws: null });

    expect(invalidateSpy).not.toHaveBeenCalled();
  });

  it("invalidates exactly once when a new ws instance appears after null gap", async () => {
    const ws1 = createMockWs();
    const { rerender } = renderHook(
      ({ ws }) => useRealtimeSync(ws, stores),
      { initialProps: { ws: ws1 as WSClient | null }, wrapper: createWrapper(qc) },
    );

    // Simulate workspace switch: ws -> null -> new ws
    invalidateSpy.mockClear();
    rerender({ ws: null });
    expect(invalidateSpy).not.toHaveBeenCalled();

    const ws2 = createMockWs();
    rerender({ ws: ws2 });

    // Should have called invalidateQueries immediately for non-coalesced keys
    // (issueKeys.all without its projections + Table projections + sidebar
    // issue lists + inbox list/archived/snoozed + agentTaskSnapshot +
    // workspaceWorkingAgents + chat sessions + the rest of chatKeys.all + 5
    // per-issue prefixes + 6 per-chat prefixes + 1 workspaceKeys.list() + 1
    // cross-workspace inbox unread summary + 1 issue unread marks + 1
    // subscribed issue ids + 1 account invitation list = 24 calls). Workspace catalog, list, and aggregate queries go
    // through the coalesced refresh instead.
    //
    // Awaited rather than counted synchronously: the inbox unread summary
    // refresh cancels any in-flight request before invalidating (see
    // onInboxSummaryInvalidate), so that one lands after the synchronous ones.
    await waitFor(() => expect(invalidateSpy).toHaveBeenCalledTimes(24));
  });

  it("shows a sub-issue created while another workspace was active when its parent is opened again", async () => {
    const listed = { id: "c1", parent_issue_id: "parent", title: "Listed", revision: 1 } as Issue;
    const missed = { id: "c2", parent_issue_id: "parent", title: "Missed", revision: 1 } as Issue;
    const listChildIssues = vi.fn(async () => ({ issues: [listed] }));
    setApiInstance({ listChildIssues } as unknown as ApiClient);
    qc = createQueryClient();
    const wrapper = createWrapper(qc);
    const openParent = () => renderHook(() => useQuery(childIssuesOptions("ws-1", "parent")), { wrapper });
    const { rerender } = renderHook(({ ws }) => useRealtimeSync(ws, stores), {
      initialProps: { ws: createMockWs() as WSClient | null },
      wrapper,
    });
    const before = openParent();
    await waitFor(() => expect(before.result.current.data).toEqual([listed]));
    before.unmount();

    // No event reaches this client for the sub-issue created meanwhile.
    rerender({ ws: null });
    listChildIssues.mockResolvedValue({ issues: [listed, missed] });
    const ws = createMockWs();
    rerender({ ws });
    // Back in the workspace, an edit of the listed sub-issue patches the list.
    const onUpdated = vi.mocked(ws.on).mock.calls.find(([name]) => name === "issue:updated")![1];
    act(() => onUpdated({
      issue: { ...listed, title: "Renamed", revision: 2 },
      parent_changed: false,
      prev_parent_issue_id: "parent",
    }));

    const after = openParent();
    await waitFor(() => expect(after.result.current.data).toEqual([listed, missed]));
    expect(listChildIssues).toHaveBeenCalledTimes(2);
  });

  it("does not re-invalidate when rerendered with the same ws instance", () => {
    const ws1 = createMockWs();
    const { rerender } = renderHook(
      ({ ws }) => useRealtimeSync(ws, stores),
      { initialProps: { ws: ws1 as WSClient | null }, wrapper: createWrapper(qc) },
    );

    invalidateSpy.mockClear();
    // Rerender with same instance
    rerender({ ws: ws1 });

    expect(invalidateSpy).not.toHaveBeenCalled();
  });

  it("invalidates chat, pins, labels, and invitations queries on ws instance change", async () => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    try {
      const coalescedKeys = [
        ["labels", "ws-1"],
        ["workspaces", "ws-1", "invitations"],
        issueStatusKeys.all("ws-1"),
        issueViewKeys.all("ws-1"),
        issueViewPrefKeys.all("ws-1"),
      ] as const;
      for (const key of coalescedKeys) qc.setQueryData(key, []);

      const ws1 = createMockWs();
      const { rerender } = renderHook(
        ({ ws }) => useRealtimeSync(ws, stores),
        { initialProps: { ws: ws1 as WSClient | null }, wrapper: createWrapper(qc) },
      );

      invalidateSpy.mockClear();
      rerender({ ws: null });

      const ws2 = createMockWs();
      rerender({ ws: ws2 });

      const calls = invalidateSpy.mock.calls.map((call: [{ queryKey?: unknown }, ...unknown[]]) => call[0].queryKey);
      expect(calls).toContainEqual(["chat", "ws-1"]);
      expect(calls).toContainEqual(workspaceKeys.myInvitations());

      // Workspace catalog/list queries refresh through the coalesced window.
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      for (const key of coalescedKeys) {
        expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
      }
    } finally {
      focusManager.setFocused(undefined);
      vi.useRealTimers();
    }
  });

  it("follows saved views and the member's own preferences changed elsewhere", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];

    onAny({ type: "issue_view:changed", payload: { view_id: "v1", action: "created" } } as never);
    onAny({ type: "issue_view_preference:changed", payload: { scope_type: "sidebar_projects", scope_id: "u1" } } as never);
    await new Promise((resolve) => setTimeout(resolve, 120));

    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueViewKeys.all("ws-1") });
    expect(invalidateSpy).toHaveBeenCalledWith(expect.objectContaining({ queryKey: issueViewPrefKeys.all("ws-1") }));
  });

  it("refreshes every preference document except one with a write still in flight here", async () => {
    const projectsKey = issueViewPrefKeys.scope("ws-1", { scope_type: "sidebar_projects" });
    const sidebarKey = issueViewPrefKeys.scope("ws-1", { scope_type: "sidebar" });
    qc.setQueryData(projectsKey, EMPTY_ISSUE_VIEW_PREFERENCE);
    qc.setQueryData(sidebarKey, EMPTY_ISSUE_VIEW_PREFERENCE);
    const write = qc.getMutationCache().build(qc, { mutationKey: projectsKey, mutationFn: () => new Promise(() => {}) });
    void write.execute(undefined);
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];

    onAny({ type: "issue_view_preference:changed", payload: { scope_type: "sidebar", scope_id: "u1" } } as never);
    await new Promise((resolve) => setTimeout(resolve, 120));

    expect(qc.getQueryState(sidebarKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(projectsKey)?.isInvalidated).toBe(false);
  });

  it("shows resources added by another client while the project stays open", async () => {
    const ws = createMockWs();
    const rows: ProjectResource[] = [];
    const listProjectResources = vi.fn(async () => ({ resources: [...rows], total: rows.length }));
    setApiInstance({ listProjectResources } as unknown as ApiClient);
    const otherProject = projectResourceKeys.list("ws-1", "other-project");
    qc.setQueryData(otherProject, { resources: [], total: 0 });

    const { result } = renderHook(() => {
      useRealtimeSync(ws, stores);
      return useQuery({ ...projectResourcesOptions("ws-1", "project-1"), staleTime: Infinity });
    }, { wrapper: createWrapper(qc) });
    await waitFor(() => expect(result.current.data).toEqual([]));

    act(() => {
      for (const id of ["repo-a", "repo-b", "repo-c"]) {
        const resource: ProjectResource = {
          id, label: id, project_id: "project-1", workspace_id: "ws-1",
          resource_type: "github_repo", resource_ref: { url: `https://example.org/org/${id}.git` },
          position: rows.length, created_at: "2026-01-01T00:00:00Z", created_by: null,
        };
        rows.push(resource);
        replayRealtimeEvent({
          type: "project_resource:created",
          actor_id: "u1", actor_type: "member",
          payload: { project_id: resource.project_id, resource },
        });
      }
    });

    await waitFor(() => expect(result.current.data).toEqual(rows), { timeout: 3_000 });
    expect(listProjectResources.mock.calls).toHaveLength(2);
    expect(qc.getQueryState(otherProject)?.isInvalidated).toBe(false);
  });

  it.each([
    { type: "project_resource:updated", payload: { project_id: "project-1", resource: { id: "repo-a" } } },
    { type: "project_resource:deleted", payload: { project_id: "project-1", resource_id: "repo-a" } },
  ] as const)("refreshes only that project's resources after $type from another client", async ({ type, payload }) => {
    vi.useFakeTimers();
    try {
      const ws = createMockWs();
      const project = projectResourceKeys.list("ws-1", "project-1");
      const otherProject = projectResourceKeys.list("ws-1", "other-project");
      qc.setQueryData(project, { resources: [], total: 0 });
      qc.setQueryData(otherProject, { resources: [], total: 0 });
      renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
      const handler = vi.mocked(ws.on).mock.calls.find(([name]) => name === type)?.[1];
      expect(handler).toBeDefined();

      handler!(payload);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);

      expect(qc.getQueryState(project)?.isInvalidated).toBe(true);
      expect(qc.getQueryState(otherProject)?.isInvalidated).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it.each(["project:created","project:updated", "project:deleted"])("refreshes workflow usage after %s", (type) => {
    vi.useFakeTimers();
    try {
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
      const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
      invalidateSpy.mockClear();

      onAny({ type, payload: {} } as never);
      vi.advanceTimersByTime(100);

      expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueWorkflowKeys.all("ws-1") });
      expect(invalidateSpy).not.toHaveBeenCalledWith({ queryKey: issueWorkflowKeys.all("ws-2") });
      // A deleted project takes its scoped saved views with it.
      expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueViewKeys.all("ws-1") });
    } finally {
      vi.useRealTimers();
    }
  });

  it("refreshes the skill catalog and agent list/details after a remote skill deletion", async () => {
    vi.useFakeTimers();
    try {
      const keys = [
        workspaceKeys.skills("ws-1"),
        workspaceKeys.agents("ws-1"),
        workspaceKeys.agent("ws-1", "agent-1"),
      ];
      for (const key of keys) qc.setQueryData(key, []);
      qc.setQueryData(workspaceKeys.agents("ws-2"), []);
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
      const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];

      onAny({ type: "skill:deleted", payload: { skill_id: "skill-1" } } as never);
      // A following catalog event must not swallow the deletion's agent refresh.
      onAny({ type: "skill:updated", payload: { skill_id: "skill-2" } } as never);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);

      for (const key of keys) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
      expect(qc.getQueryState(workspaceKeys.agents("ws-2"))?.isInvalidated).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("refreshes agent list/details after a remote skill update", async () => {
    vi.useFakeTimers();
    try {
      const keys = [workspaceKeys.agents("ws-1"), workspaceKeys.agent("ws-1", "agent-1")];
      for (const key of keys) qc.setQueryData(key, []);
      qc.setQueryData(workspaceKeys.agents("ws-2"), []);
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
      const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];

      // A visibility change rewrites the agent's embedded skill summaries.
      onAny({ type: "skill:updated", payload: { skill_id: "skill-1" } } as never);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);

      for (const key of keys) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
      expect(qc.getQueryState(workspaceKeys.agents("ws-2"))?.isInvalidated).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("invalidates agent projections when a daemon changes liveness", async () => {
    vi.useFakeTimers();
    try {
      const affected = [
        runtimeKeys.list("ws-1"),
        runtimeKeys.listMine("ws-1"),
        workspaceKeys.agents("ws-1"),
        workspaceKeys.agent("ws-1", "agent-1"),
      ];
      const untouched = [runtimeKeys.list("ws-2"), workspaceKeys.agents("ws-2")];
      for (const key of [...affected, ...untouched]) qc.setQueryData(key, []);
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, stores), {
        wrapper: createWrapper(qc),
      });
      const onAny = vi.mocked(ws.onAny).mock.calls[0]?.[0];
      expect(onAny).toBeDefined();

      onAny!({ type: "daemon:register", payload: {} } as never);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);

      for (const key of affected) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
      for (const key of untouched) expect(qc.getQueryState(key)?.isInvalidated).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("refreshes held runs for the events that change them, not for every run", async () => {
    vi.useFakeTimers();
    try {
      const key = runVerificationKeys.all("ws-1");
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
      const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
      const refreshedBy = async (type: string, payload: object) => {
        qc.setQueryData(key, { available: true, machines: [], held_runs: [{ task_id: "held" }] });
        onAny({ type, payload } as never);
        await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
        return qc.getQueryState(key)?.isInvalidated;
      };

      expect(await refreshedBy("task:queued", { task_id: "other", status: "queued" })).toBe(false);
      expect(await refreshedBy("task:completed", { task_id: "other", status: "completed" })).toBe(false);
      // A run was just held, one was started or cancelled, and the machine's setting changed.
      expect(await refreshedBy("task:queued", { task_id: "other", status: "deferred" })).toBe(true);
      expect(await refreshedBy("task:queued", { task_id: "held", status: "queued" })).toBe(true);
      expect(await refreshedBy("task:cancelled", { task_id: "held", status: "cancelled" })).toBe(true);
      expect(await refreshedBy("daemon:register", {})).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("invalidates per-issue caches (no wsId in key) on ws instance change", () => {
    // These keys are not under the ["issues", wsId] prefix, so they need
    // their own invalidation on recovery — otherwise events missed while
    // disconnected leave them stale forever (staleTime: Infinity, #3953).
    const ws1 = createMockWs();
    const { rerender } = renderHook(
      ({ ws }) => useRealtimeSync(ws, stores),
      { initialProps: { ws: ws1 as WSClient | null }, wrapper: createWrapper(qc) },
    );

    invalidateSpy.mockClear();
    rerender({ ws: null });

    const ws2 = createMockWs();
    rerender({ ws: ws2 });

    const calls = invalidateSpy.mock.calls.map((call: [{ queryKey?: unknown }, ...unknown[]]) => call[0].queryKey);
    expect(calls).toContainEqual(["issues", "timeline"]);
    expect(calls).toContainEqual(["issues", "subscribers"]);
    expect(calls).toContainEqual(["issues", "usage"]);
    expect(calls).toContainEqual(["issues", "attachments"]);
    expect(calls).toContainEqual(["issues", "tasks"]);
  });

  it.each([false, true])("refreshes chat history once on task completion (chat:done delivered: %s)", async (doneDelivered) => {
    const ws = createMockWs();
    const sessionId = "chat-1";
    const taskId = "task-1";
    const pendingKey = chatKeys.pendingTask(sessionId);
    const messagesKey = chatKeys.messages(sessionId);
    const reply = { id: "reply-1", task_id: taskId, role: "assistant", content: "Done" };
    qc.setQueryData(pendingKey, { task_id: taskId, status: "running" });
    qc.setQueryData(messagesKey, []);
    const loadMessages = vi.fn(async () => [reply]);
    const observer = new QueryObserver(qc, {
      queryKey: messagesKey,
      queryFn: loadMessages,
      staleTime: Infinity,
    });
    const unsubscribe = observer.subscribe(() => {});
    try {
      renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
      if (doneDelivered) {
        const done = vi.mocked(ws.on).mock.calls.find(([event]) => event === "chat:done")?.[1];
        expect(done).toBeDefined();
        await act(async () => {
          done!({
            task_id: taskId, chat_session_id: sessionId, message_id: reply.id,
            content: reply.content, created_at: "2026-11-19T12:00:00Z",
          });
        });
        await waitFor(() => expect(observer.getCurrentResult().fetchStatus).toBe("idle"));
      }
      const handler = vi.mocked(ws.on).mock.calls.find(([event]) => event === "task:completed")?.[1];
      expect(handler).toBeDefined();
      await act(async () => { handler!({ task_id: taskId, chat_session_id: sessionId }); });
      expect(qc.getQueryData(pendingKey)).toEqual({});
      await waitFor(() => expect(observer.getCurrentResult().data).toEqual([reply]));
      expect(loadMessages).toHaveBeenCalledTimes(1);
    } finally {
      unsubscribe();
    }
  });

  it("invalidates per-chat-session caches (no wsId in key) on ws instance change", () => {
    // These keys are not under the ["chat", wsId] prefix, so they need their
    // own recovery invalidation when reconnecting after missed chat/task events.
    const ws1 = createMockWs();
    const { rerender } = renderHook(
      ({ ws }) => useRealtimeSync(ws, stores),
      { initialProps: { ws: ws1 as WSClient | null }, wrapper: createWrapper(qc) },
    );

    invalidateSpy.mockClear();
    rerender({ ws: null });

    const ws2 = createMockWs();
    rerender({ ws: ws2 });

    const calls = invalidateSpy.mock.calls.map((call: [{ queryKey?: unknown }, ...unknown[]]) => call[0].queryKey);
    expect(calls).toContainEqual(["chat", "messages"]);
    expect(calls).toContainEqual(["chat", "messages-page"]);
    expect(calls).toContainEqual(["chat", "pending-task"]);
    expect(calls).toContainEqual(["task-messages"]);
  });

  function subtreeEvents() {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const rows = [
      { id: "run", issue_id: "child", issue_title: "Old title" },
      { id: "other-run", issue_id: "other", issue_title: "Other title" },
    ] as AgentTask[];
    qc.setQueryData(issueKeys.tasks("parent"), rows);
    qc.setQueryData(issueKeys.subtreeTasks("parent"), rows);
    qc.setQueryData(issueKeys.subtreeTasks("another-parent"), rows);
    return (event: string, payload: unknown) => {
      const handler = vi.mocked(ws.on).mock.calls.find(([name]) => name === event)?.[1];
      expect(handler).toBeDefined();
      handler!(payload as never);
    };
  }

  it.each([
    { status_changed: true, issue: { id: "child", status: "in_progress" } },
    { assignee_changed: true, issue: { id: "child" } },
    { priority_changed: true, issue: { id: "child" } },
    { parent_changed: false, issue: { id: "child", parent_issue_id: "parent" } },
  ])("does not refetch subtree history for an unrelated issue update: %j", (payload) => {
    const emit = subtreeEvents();
    emit("issue:updated", payload);
    expect(qc.getQueryState(issueKeys.subtreeTasks("parent"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.tasks("parent"))?.isInvalidated).toBe(false);
  });

  it("refetches the issue's subscribers on a reassignment, which can change their delivery tier", () => {
    const emit = subtreeEvents();
    qc.setQueryData(issueKeys.subscribers("child"), []);
    qc.setQueryData(issueKeys.subscribers("other"), []);
    emit("issue:updated", { priority_changed: true, issue: { id: "child" } });
    expect(qc.getQueryState(issueKeys.subscribers("child"))?.isInvalidated).toBe(false);
    emit("issue:updated", { assignee_changed: true, issue: { id: "child" } });
    expect(qc.getQueryState(issueKeys.subscribers("child"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.subscribers("other"))?.isInvalidated).toBe(false);
  });

  it("patches matching owning-issue titles across subtree caches without refetching", () => {
    const emit = subtreeEvents();
    const fetchRuns = vi.fn(async () => []);
    const observer = new QueryObserver(qc, {
      queryKey: issueKeys.subtreeTasks("parent"), queryFn: fetchRuns, staleTime: Infinity,
    });
    const unsubscribe = observer.subscribe(() => {});
    try {
      emit("issue:updated", { issue: { id: "child", title: "New title" }, title_changed: true });
      for (const root of ["parent", "another-parent"]) {
        expect(qc.getQueryData(issueKeys.subtreeTasks(root))).toMatchObject([
          { issue_id: "child", issue_title: "New title" },
          { issue_id: "other", issue_title: "Other title" },
        ]);
        expect(qc.getQueryState(issueKeys.subtreeTasks(root))?.isInvalidated).toBe(false);
      }
      expect(qc.getQueryData<AgentTask[]>(issueKeys.tasks("parent"))?.[0]?.issue_title).toBe("Old title");
      expect(fetchRuns).not.toHaveBeenCalled();
    } finally {
      unsubscribe();
    }
  });

  it.each(["issue:updated", "issue:deleted"])("invalidates subtree history for a hierarchy change: %s", (event) => {
    const emit = subtreeEvents();
    emit(event, { issue: { id: "child", parent_issue_id: "new-parent" }, parent_changed: true, prev_parent_issue_id: "parent", issue_id: "child" });
    expect(qc.getQueryState(issueKeys.subtreeTasks("parent"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.subtreeTasks("another-parent"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.tasks("parent"))?.isInvalidated).toBe(false);
  });

  // Blocker and stage refreshes: use-realtime-sync-issue-relations.test.tsx.

  it("does not invalidate subtree history when an issue is created", () => {
    const emit = subtreeEvents();
    emit("issue:created", { issue: { id: "child", parent_issue_id: "parent" } });
    expect(qc.getQueryState(issueKeys.subtreeTasks("parent"))?.isInvalidated).toBe(false);
  });

  it("invalidates per-chat-session caches after an established ws reconnects", () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]?.[0];
    expect(reconnect).toBeDefined();

    invalidateSpy.mockClear();
    reconnect!();

    const calls = invalidateSpy.mock.calls.map((call: [{ queryKey?: unknown }, ...unknown[]]) => call[0].queryKey);
    expect(calls).toContainEqual(chatKeys.messagesAll());
    expect(calls).toContainEqual(chatKeys.messagesPageAll());
    expect(calls).toContainEqual(chatKeys.pendingTaskAll());
  });

  it.each(["ws-1", null])(
    "refreshes fresh account invitations on WebSocket reconnect with current workspace %s",
    async (wsId) => {
      vi.mocked(getCurrentWsId).mockReturnValue(wsId);
      const invitation: Invitation = {
        id: "concluded-invitation",
        workspace_id: "ws-2",
        inviter_id: "u2",
        invitee_email: "me@example.com",
        invitee_user_id: "u1",
        role: "member",
        status: "pending",
        created_at: "",
        updated_at: "",
        expires_at: "",
      };
      let rows = [invitation];
      const listMyInvitations = vi.fn(async () => rows);
      setApiInstance({ listMyInvitations } as unknown as ApiClient);
      const observer = new QueryObserver(qc, myInvitationListOptions());
      const unsubscribe = observer.subscribe(() => {});
      const ws = createMockWs();
      const hook = renderHook(() => useRealtimeSync(ws, stores), {
        wrapper: createWrapper(qc),
      });

      try {
        await waitFor(() => expect(observer.getCurrentResult().data).toEqual(rows));
        expect(listMyInvitations).toHaveBeenCalledTimes(1);
        expect(observer.getCurrentResult().isStale).toBe(false);

        rows = [{ ...invitation, id: "new-pending-invitation" }];
        const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]?.[0];
        expect(reconnect).toBeDefined();
        // Only the socket reconnects: no focus, visibility, or online event.
        await act(async () => { reconnect!(); });

        await waitFor(() => expect(observer.getCurrentResult().data).toEqual(rows));
        expect(listMyInvitations).toHaveBeenCalledTimes(2);
      } finally {
        hook.unmount();
        unsubscribe();
        qc.clear();
        vi.mocked(getCurrentWsId).mockReturnValue("ws-1");
      }
    },
  );

  it("invalidates one issue attachment cache after detached channel media binds", () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const attachmentChanged = vi
      .mocked(ws.on)
      .mock.calls.find(([event]) => event === "issue_attachments:changed")?.[1];
    expect(attachmentChanged).toBeDefined();

    (attachmentChanged as (payload: unknown) => void)({ issue_id: "issue-1" });

    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: issueKeys.attachments("issue-1"),
    });
  });
  it("refetches the status catalog after an admin changes it elsewhere", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]?.[0];
    expect(onAny).toBeDefined();

    onAny!({ type: "issue_status:changed", payload: { action: "created" } } as never);
    await new Promise((resolve) => setTimeout(resolve, 120));

    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: issueStatusKeys.all("ws-1"),
    });
    const groupRefresh = invalidateSpy.mock.calls.find(([options]: [InvalidateQueryFilters?]) => options?.predicate);
    expect(groupRefresh?.[0]?.queryKey).toEqual([...issueKeys.tableAll("ws-1"), "groups"]);
    const predicate = groupRefresh![0]!.predicate!;
    expect(predicate({ queryKey: ["issues", "ws-1", "table-query", "groups", {}, { kind: "status" }] } as never)).toBe(true);
    expect(predicate({ queryKey: ["issues", "ws-1", "table-query", "groups", {}, { kind: "assignee" }] } as never)).toBe(false);
    // Deliberately NOT the issue caches. A row stores the status KEY; its name,
    // color and category are resolved from the catalog at render time, so no
    // cached issue field can go stale here. Dragging every board and list along
    // would turn one admin rename into a workspace-wide refetch storm on every
    // connected client. (MUL-6458)
    expect(invalidateSpy).not.toHaveBeenCalledWith({
      queryKey: issueKeys.all("ws-1"),
    });
  });

  it("ignores removed DingTalk group-route events", () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]?.[0];
    expect(onAny).toBeDefined();

    onAny!({ type: "dingtalk_group_route:updated", payload: {} } as never);

    expect(invalidateSpy).not.toHaveBeenCalled();
  });

  it("invalidates the current workspace chat list when a channel creates a session", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const sessionCreated = vi
      .mocked(ws.on)
      .mock.calls.find(([event]) => event === "chat:session_created")?.[1];
    expect(sessionCreated).toBeDefined();

    (sessionCreated as (payload: unknown) => void)({
      workspace_id: "ws-1",
      chat_session_id: "channel-session-1",
    });

    await waitFor(() => {
      expect(invalidateSpy).toHaveBeenCalledWith({
        queryKey: chatKeys.sessions("ws-1"),
      });
    });

		invalidateSpy.mockClear();
		(sessionCreated as (payload: unknown) => void)({
			workspace_id: "ws-2",
			chat_session_id: "other-workspace-session",
		});
		expect(invalidateSpy).not.toHaveBeenCalled();
  });

  it("keeps a session created while the receiving tab's first list request is in flight", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const sessionCreated = vi
      .mocked(ws.on)
      .mock.calls.find(([event]) => event === "chat:session_created")?.[1];
    expect(sessionCreated).toBeDefined();

    const key = chatKeys.sessions("ws-1");
    let finishFirst!: (rows: { id: string; title: string }[]) => void;
    const first = new Promise<{ id: string; title: string }[]>((resolve) => {
      finishFirst = resolve;
    });
    let fetches = 0;
    const observer = new QueryObserver(qc, {
      queryKey: key,
      staleTime: Infinity,
      queryFn: () => {
        fetches += 1;
        if (fetches === 1) return first;
        return Promise.resolve([{ id: "session-hello", title: "hello" }]);
      },
    });
    const unsubscribe = observer.subscribe(() => {});
    try {
      (sessionCreated as (payload: unknown) => void)({
        workspace_id: "ws-1",
        chat_session_id: "session-hello",
      });
      finishFirst([]);
      await waitFor(() => {
        expect(qc.getQueryData<{ id: string; title: string }[]>(key)).toEqual([
          { id: "session-hello", title: "hello" },
        ]);
      });
      expect(fetches).toBeGreaterThan(1);
    } finally {
      unsubscribe();
    }
  });
});

describe("useRealtimeSync — agent and runtime lists (MUL-11292)", () => {
  let qc: QueryClient;
  let stores: RealtimeSyncStores;

  beforeEach(() => {
    // Like the app's client (createQueryClient): these lists do not refetch
    // on window focus, so nothing but realtime sync refreshes them on show.
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } } });
    stores = createStores();
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  function mountRealtime() {
    vi.useFakeTimers();
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];
    return {
      emit: (type: string, payload: unknown = {}) => onAny({ type, payload } as never),
      reconnect,
    };
  }

  // Both stay mounted for the whole workspace session in every open tab.
  function observeLists() {
    const agentsFn = vi.fn(async () => []);
    const runtimesFn = vi.fn(async () => []);
    qc.setQueryData(workspaceKeys.agents("ws-1"), []);
    qc.setQueryData(runtimeKeys.list("ws-1"), []);
    const unsubscribes = [
      new QueryObserver(qc, { ...agentListOptions("ws-1"), queryFn: agentsFn }).subscribe(() => {}),
      new QueryObserver(qc, { ...runtimeListOptions("ws-1"), queryFn: runtimesFn }).subscribe(() => {}),
    ];
    return { agentsFn, runtimesFn, unsubscribe: () => unsubscribes.forEach((unsubscribe) => unsubscribe()) };
  }

  async function setPageVisible(visible: boolean) {
    await act(async () => {
      focusManager.setFocused(visible);
    });
  }

  it("refreshes each list once for the daemon and agent events of one window", async () => {
    const { emit } = mountRealtime();
    const { agentsFn, runtimesFn, unsubscribe } = observeLists();
    for (const type of ["daemon:register", "agent:status", "daemon:register", "agent:updated", "daemon:register"]) {
      emit(type);
      await vi.advanceTimersByTimeAsync(200);
    }
    await vi.advanceTimersByTimeAsync(2_000);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(runtimesFn).toHaveBeenCalledTimes(1);

    // An agent event alone leaves the runtime list alone.
    emit("agent:status");
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(agentsFn).toHaveBeenCalledTimes(2);
    expect(runtimesFn).toHaveBeenCalledTimes(1);
    unsubscribe();
  });

  it("holds both lists while the page is hidden and refreshes each once when it is shown", async () => {
    const { emit } = mountRealtime();
    const { agentsFn, runtimesFn, unsubscribe } = observeLists();
    await setPageVisible(false);
    for (let i = 0; i < 10; i++) {
      emit(i % 2 ? "agent:status" : "daemon:register");
      await vi.advanceTimersByTimeAsync(1_000);
    }
    expect(agentsFn).not.toHaveBeenCalled();
    expect(runtimesFn).not.toHaveBeenCalled();

    await setPageVisible(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(runtimesFn).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(runtimesFn).toHaveBeenCalledTimes(1);
    unsubscribe();
  });

  it("refreshes both lists after a reconnect, holding the refresh until a hidden page is shown", async () => {
    const { reconnect } = mountRealtime();
    const { agentsFn, runtimesFn, unsubscribe } = observeLists();
    await act(async () => {
      await reconnect();
    });
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(runtimesFn).toHaveBeenCalledTimes(1);

    await setPageVisible(false);
    await act(async () => {
      await reconnect();
    });
    await vi.advanceTimersByTimeAsync(2_000);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(runtimesFn).toHaveBeenCalledTimes(1);

    await setPageVisible(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(agentsFn).toHaveBeenCalledTimes(2);
    expect(runtimesFn).toHaveBeenCalledTimes(2);
    unsubscribe();
  });

  it("patches status_only agent:status events in place without refetching the agent list", async () => {
    const { emit } = mountRealtime();
    const initialAgent = {
      id: "agent-1",
      workspace_id: "ws-1",
      runtime_id: "rt-1",
      name: "Builder",
      description: "",
      instructions: "Keep me",
      avatar_url: null,
      runtime_mode: "cloud" as const,
      runtime_config: {},
      custom_args: [],
      visibility: "workspace" as const,
      permission_mode: "public_to" as const,
      invocation_targets: [{ target_type: "workspace" as const, target_id: null }],
      model: "",
      status: "idle" as const,
      max_concurrent_tasks: 2,
      owner_id: "user-1",
      skills: [{ id: "s-1", name: "lint", description: "" }],
      runtime_availability: "online" as const,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-18T10:00:00Z",
      archived_at: null,
      archived_by: null,
    };
    const agentsFn = vi.fn(async () => [initialAgent]);
    const detailFn = vi.fn(async () => initialAgent);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [initialAgent]);
    qc.setQueryData(workspaceKeys.agent("ws-1", "agent-1"), initialAgent);
    const unsubscribes = [
      new QueryObserver(qc, { ...agentListOptions("ws-1"), queryFn: agentsFn }).subscribe(() => {}),
      new QueryObserver(qc, { queryKey: workspaceKeys.agent("ws-1", "agent-1"), queryFn: detailFn }).subscribe(() => {}),
    ];

    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:01:00Z" },
    });
    await vi.advanceTimersByTimeAsync(2_000);
    expect(agentsFn).not.toHaveBeenCalled();
    expect(detailFn).not.toHaveBeenCalled();
    expect(qc.getQueryData<typeof initialAgent[]>(workspaceKeys.agents("ws-1"))?.[0]).toMatchObject({
      id: "agent-1",
      status: "working",
      updated_at: "2026-12-18T10:01:00Z",
      instructions: "Keep me",
      runtime_availability: "online",
    });
    expect(qc.getQueryData<typeof initialAgent>(workspaceKeys.agent("ws-1", "agent-1"))?.status).toBe("working");

    // Also skips refetch when a status_only event lands while hidden and the page is later shown.
    await setPageVisible(false);
    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-1", status: "idle", updated_at: "2026-12-18T10:02:00Z" },
    });
    await setPageVisible(true);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(agentsFn).not.toHaveBeenCalled();
    expect(qc.getQueryData<typeof initialAgent[]>(workspaceKeys.agents("ws-1"))?.[0]?.status).toBe("idle");

    // Unknown agent id in a status_only event still falls back to a coalesced refetch.
    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-new", status: "working", updated_at: "2026-12-18T10:03:00Z" },
    });
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    unsubscribes.forEach((unsubscribe) => unsubscribe());
  });

  it("preserves a pending daemon:register coalesced refresh when a status_only event arrives", async () => {
    const { emit } = mountRealtime();
    const initialAgent = {
      id: "agent-1",
      workspace_id: "ws-1",
      runtime_id: "rt-1",
      name: "Builder",
      description: "",
      instructions: "",
      avatar_url: null,
      runtime_mode: "cloud" as const,
      runtime_config: {},
      custom_args: [],
      visibility: "workspace" as const,
      permission_mode: "public_to" as const,
      invocation_targets: [{ target_type: "workspace" as const, target_id: null }],
      model: "",
      status: "idle" as const,
      max_concurrent_tasks: 2,
      owner_id: "user-1",
      skills: [],
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-18T10:00:00Z",
      archived_at: null,
      archived_by: null,
    };
    const agentsFn = vi.fn(async () => [initialAgent]);
    const runtimesFn = vi.fn(async () => []);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [initialAgent]);
    qc.setQueryData(runtimeKeys.list("ws-1"), []);
    const unsubscribes = [
      new QueryObserver(qc, { ...agentListOptions("ws-1"), queryFn: agentsFn }).subscribe(() => {}),
      new QueryObserver(qc, { ...runtimeListOptions("ws-1"), queryFn: runtimesFn }).subscribe(() => {}),
    ];

    emit("daemon:register");
    await vi.advanceTimersByTimeAsync(200);
    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:01:00Z" },
    });
    // Patched immediately without waiting for the daemon:register flush.
    expect(qc.getQueryData<typeof initialAgent[]>(workspaceKeys.agents("ws-1"))?.[0]?.status).toBe("working");

    // The earlier daemon:register mark still flushes after the coalescing window.
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(runtimesFn).toHaveBeenCalledTimes(1);
    unsubscribes.forEach((unsubscribe) => unsubscribe());
  });

  it("falls back to coalesced refresh on same-second reverse-order status_only events", async () => {
    const { emit } = mountRealtime();
    const initialAgent = {
      id: "agent-1",
      workspace_id: "ws-1",
      runtime_id: "rt-1",
      name: "Builder",
      description: "",
      instructions: "Keep me",
      avatar_url: null,
      runtime_mode: "cloud" as const,
      runtime_config: {},
      custom_args: [],
      visibility: "workspace" as const,
      permission_mode: "public_to" as const,
      invocation_targets: [{ target_type: "workspace" as const, target_id: null }],
      model: "",
      status: "idle" as const,
      max_concurrent_tasks: 2,
      owner_id: "user-1",
      skills: [],
      runtime_availability: "online" as const,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-18T10:00:00Z",
      archived_at: null,
      archived_by: null,
    };
    const authoritativeAgent = {
      ...initialAgent,
      status: "idle" as const,
      updated_at: "2026-12-18T10:00:05Z",
    };
    const agentsFn = vi.fn(async () => [authoritativeAgent]);
    const detailFn = vi.fn(async () => authoritativeAgent);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [initialAgent]);
    qc.setQueryData(workspaceKeys.agent("ws-1", "agent-1"), initialAgent);
    const unsubscribes = [
      new QueryObserver(qc, { ...agentListOptions("ws-1"), queryFn: agentsFn }).subscribe(() => {}),
      new QueryObserver(qc, { queryKey: workspaceKeys.agent("ws-1", "agent-1"), queryFn: detailFn }).subscribe(() => {}),
    ];

    // Run starts and ends within the same second; `idle` arrives before `working`.
    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-1", status: "idle", updated_at: "2026-12-18T10:00:05Z" },
    });
    expect(agentsFn).not.toHaveBeenCalled();
    expect(detailFn).not.toHaveBeenCalled();

    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:00:05Z" },
    });
    // Must not get stuck on `working`, and must schedule coalesced refresh for both list and detail.
    expect(qc.getQueryData<typeof initialAgent[]>(workspaceKeys.agents("ws-1"))?.[0]?.status).toBe("idle");
    expect(qc.getQueryData<typeof initialAgent>(workspaceKeys.agent("ws-1", "agent-1"))?.status).toBe("idle");

    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(agentsFn).toHaveBeenCalledTimes(1);
    expect(detailFn).toHaveBeenCalledTimes(1);
    expect(qc.getQueryData<typeof initialAgent[]>(workspaceKeys.agents("ws-1"))?.[0]?.status).toBe("idle");
    expect(qc.getQueryData<typeof initialAgent>(workspaceKeys.agent("ws-1", "agent-1"))?.status).toBe("idle");
    unsubscribes.forEach((unsubscribe) => unsubscribe());
  });

  it("keeps the 30s availability poll on schedule while status_only events continuously patch another agent", async () => {
    vi.setSystemTime(new Date("2026-12-18T10:00:00.000Z"));
    const { emit } = mountRealtime();
    const agentA = {
      id: "agent-a",
      workspace_id: "ws-1",
      runtime_id: "rt-a",
      name: "Unstable Agent",
      description: "",
      instructions: "",
      avatar_url: null,
      runtime_mode: "local" as const,
      runtime_config: {},
      custom_args: [],
      visibility: "workspace" as const,
      permission_mode: "public_to" as const,
      invocation_targets: [{ target_type: "workspace" as const, target_id: null }],
      model: "",
      status: "idle" as const,
      max_concurrent_tasks: 2,
      owner_id: "user-1",
      skills: [],
      runtime_availability: "unstable" as const,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-18T10:00:00Z",
      archived_at: null,
      archived_by: null,
    };
    const agentB = {
      ...agentA,
      id: "agent-b",
      runtime_id: "rt-b",
      name: "Active Agent",
      runtime_availability: "online" as const,
    };
    let fetchCount = 0;
    const agentsFn = vi.fn(async () => {
      fetchCount += 1;
      if (fetchCount === 1) return [agentA, agentB];
      return [{ ...agentA, runtime_availability: "offline" as const }, agentB];
    });

    const unsubscribe = new QueryObserver(qc, {
      ...agentListOptions("ws-1"),
      queryFn: agentsFn,
    }).subscribe(() => {});

    // Initial server fetch at t = 0.
    await vi.advanceTimersByTimeAsync(0);
    expect(agentsFn).toHaveBeenCalledTimes(1);

    // Agent B changes status at t = 20s; this must NOT reset the 30s poll to t = 50s.
    await vi.advanceTimersByTimeAsync(20_000);
    emit("agent:status", {
      status_only: true,
      agent: { id: "agent-b", status: "working", updated_at: "2026-12-18T10:00:20Z" },
    });
    expect(qc.getQueryData<typeof agentA[]>(workspaceKeys.agents("ws-1"))?.[1]?.status).toBe("working");
    expect(agentsFn).toHaveBeenCalledTimes(1);

    // At t = 30s, the poll fires on time and observes agent A aged to offline.
    await vi.advanceTimersByTimeAsync(10_000);
    expect(agentsFn).toHaveBeenCalledTimes(2);
    expect(qc.getQueryData<typeof agentA[]>(workspaceKeys.agents("ws-1"))?.[0]?.runtime_availability).toBe("offline");
    unsubscribe();
  });
});

describe("useRealtimeSync — queued chat promotion", () => {
  it("refetches the transcript when a queued prompt starts running", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const ws = createMockWs();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: createWrapper(qc),
    });
    const dispatch = vi
      .mocked(ws.on)
      .mock.calls.find(([event]) => event === "task:dispatch")?.[1];
    expect(dispatch).toBeDefined();

    invalidate.mockClear();
    (dispatch as (payload: unknown) => void)({
      task_id: "task-follow-up",
      chat_session_id: "session-1",
    });

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messages("session-1"),
    });
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: chatKeys.messagesPage("session-1"),
    });
  });
});

describe("useRealtimeSync — comment folded into a queued run", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("refreshes the issue's runs so the queued block moves under the folded comment", async () => {
    vi.useFakeTimers();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    qc.setQueryData(issueKeys.tasks("issue-1"), []);
    qc.setQueryData(issueKeys.tasks("unrelated-issue"), []);
    qc.setQueryData(issueKeys.subtreeTasks("parent"), [{ id: "task-1" }]);
    qc.setQueryData(issueKeys.subtreeTasks("unrelated-parent"), [{ id: "other-task" }]);

    onAny({
      type: "task:coalesced",
      payload: { task_id: "task-1", agent_id: "agent-1", issue_id: "issue-1", status: "queued" },
    } as never);
    await vi.advanceTimersByTimeAsync(1_000);

    expect(qc.getQueryState(issueKeys.tasks("issue-1"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.tasks("unrelated-issue"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.subtreeTasks("parent"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.subtreeTasks("unrelated-parent"))?.isInvalidated).toBe(false);
  });
});

describe("useRealtimeSync — live usage", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("refreshes open run and usage queries without a task lifecycle change", async () => {
    vi.useFakeTimers();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const keys = [issueKeys.tasks("issue-1"), issueKeys.usage("issue-1")];
    for (const key of keys) qc.setQueryData(key, []);

    onAny({ type: "task:usage", payload: { task_id: "task-1" } });
    await vi.advanceTimersByTimeAsync(1_000);

    for (const key of keys) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
  });

  it("refreshes only the reporting run's transcript usage", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    qc.setQueryData(taskUsageKeys.detail("ws-1", "task-1"), []);
    qc.setQueryData(taskUsageKeys.detail("ws-1", "task-2"), []);

    onAny({ type: "task:usage", payload: { task_id: "task-1" } });

    expect(qc.getQueryState(taskUsageKeys.detail("ws-1", "task-1"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(taskUsageKeys.detail("ws-1", "task-2"))?.isInvalidated).toBe(false);
  });

  it("leaves working-agent membership, run history and lifecycle aggregates alone", async () => {
    vi.useFakeTimers();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const keys = [
      agentTaskSnapshotKeys.list("ws-1"),
      workspaceWorkingAgentsKeys.list("ws-1", "issue"),
      agentActivityKeys.last30d("ws-1"),
      agentRunCountsKeys.last30d("ws-1"),
      // The agent Activity tab's run history shows no usage.
      agentTasksOptions("ws-1", "agent-1").queryKey,
    ];
    for (const key of keys) qc.setQueryData(key, []);

    onAny({ type: "task:usage", payload: { task_id: "task-1", issue_id: "issue-1" } });
    await vi.advanceTimersByTimeAsync(2_000);

    for (const key of keys) expect(qc.getQueryState(key)?.isInvalidated).toBe(false);
  });
});

describe("useRealtimeSync — agent run history", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  function mountRealtime() {
    vi.useFakeTimers();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const history = (agentId: string) => agentTasksOptions("ws-1", agentId).queryKey;
    qc.setQueryData(history("agent-1"), { pages: [], pageParams: [] });
    qc.setQueryData(history("agent-2"), { pages: [], pageParams: [] });
    const invalidated = (key: QueryKey) => qc.getQueryState(key)?.isInvalidated;
    return { qc, onAny, history, invalidated };
  }

  it("refreshes only the history of the agent whose run changed", async () => {
    const { onAny, history, invalidated } = mountRealtime();

    onAny({
      type: "task:completed",
      payload: { task_id: "task-1", agent_id: "agent-1", issue_id: "issue-1", status: "completed" },
    } as never);
    await vi.advanceTimersByTimeAsync(1_000);

    expect(invalidated(history("agent-1"))).toBe(true);
    expect(invalidated(history("agent-2"))).toBe(false);
  });

  it("refreshes every agent's history for an event without an agent id", async () => {
    const { onAny, history, invalidated } = mountRealtime();

    onAny({ type: "task:completed", payload: { task_id: "task-1", issue_id: "issue-1" } } as never);
    await vi.advanceTimersByTimeAsync(1_000);

    expect(invalidated(history("agent-1"))).toBe(true);
    expect(invalidated(history("agent-2"))).toBe(true);
  });

  it("refreshes neither history nor lifecycle aggregates on run progress", async () => {
    const { qc, onAny, history, invalidated } = mountRealtime();
    const aggregates = [agentActivityKeys.last30d("ws-1"), agentRunCountsKeys.last30d("ws-1")];
    for (const key of aggregates) qc.setQueryData(key, []);

    onAny({
      type: "task:progress",
      payload: { task_id: "task-1", summary: "Reading files", step: 1, total: 3 },
    } as never);
    await vi.advanceTimersByTimeAsync(2_000);

    for (const key of [history("agent-1"), ...aggregates]) expect(invalidated(key)).toBe(false);
  });
});

describe("useRealtimeSync — Table server membership invalidation", () => {
  let qc: QueryClient;
  let stores: RealtimeSyncStores;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    stores = createStores();
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    vi.mocked(getCurrentWsId).mockReturnValue("ws-1");
    vi.useRealTimers();
  });

  const spec: IssueTableQuerySpec = {
    scope: { kind: "workspace" },
    filters: {},
    sort: { field: "position", direction: "asc" },
  };
  const workingFacet = (wsId = "ws-1") => issueKeys.tableFacets(wsId, {
    query: spec, facets: [{ kind: "working_agents" }],
  });

  function mountRealtime() {
    vi.useFakeTimers();
    const ws = createMockWs();
    const hook = renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];
    return { ...hook, emit: (type: string) => onAny({ type, payload: {} } as never), reconnect };
  }

  it("only invalidates working facets and queries whose membership depends on working state", async () => {
    const { emit } = mountRealtime();
    const untouched: QueryKey[] = [workingFacet("ws-2"), agentTaskSnapshotKeys.list("ws-2")];
    const affected: QueryKey[] = [workingFacet(), workspaceWorkingAgentsKeys.list("ws-1", "issue"), agentTaskSnapshotKeys.list("ws-1")];
    // Test both server membership forms, including an explicit empty id set,
    // across rows, descriptors and ordinary facets such as status counts.
    const filterCases: IssueTableQuerySpec["filters"][] = [{}, { working_only: false }, { idle_only: false }, { idle_only: true }, { working_only: true }, { working_issue_ids: [] }, { working_issue_ids: ["i1"] }];
    for (const filters of filterCases) {
      const query = { ...spec, filters };
      const keys = [
        issueKeys.tableRows("ws-1", query, { kind: "none" }, null, false, null),
        issueKeys.tableGroups("ws-1", query, { kind: "status" }),
        issueKeys.tableFacets("ws-1", { query, facets: [{ kind: "status" }] }),
      ];
      (filters.working_only || filters.idle_only || filters.working_issue_ids ? affected : untouched).push(...keys);
    }
    // A saved view's sidebar preview filters on working_only server-side.
    affected.push(issueKeys.sidebar("ws-1", "view:v1", { table: { ...spec, filters: { working_only: true } } }, 5));
    affected.push(issueKeys.sidebar("ws-1", "view:idle", { table: { ...spec, filters: { idle_only: true } } }, 5));
    untouched.push(issueKeys.sidebar("ws-1", "view:v2", { table: spec }, 5));
    untouched.push(issueKeys.sidebar("ws-1", "project:p1", { table: { ...spec, scope: { kind: "project", project_id: "p1" } } }, 5));
    for (const key of [...untouched, ...affected]) qc.setQueryData(key, []);
    emit("task:completed");
    await vi.advanceTimersByTimeAsync(1_000);
    for (const key of affected) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
    for (const key of untouched) expect(qc.getQueryState(key)?.isInvalidated).toBe(false);
  });

  it.each(["facet", "snapshot"])("coalesces a continuous lifecycle stream for the %s and clears the final completed run", async (kind) => {
    const { emit } = mountRealtime();
    const queryKey = kind === "facet" ? workingFacet() : agentTaskSnapshotKeys.list("ws-1");
    let count = 1;
    const queryFn = vi.fn(async () => count);
    qc.setQueryData(queryKey, count);
    const observer = new QueryObserver(qc, { queryKey, queryFn });
    const unsubscribe = observer.subscribe(() => {});
    for (let i = 0; i < 20; i++) {
      emit(i % 2 ? "agent:updated" : "task:started");
      await vi.advanceTimersByTimeAsync(200);
    }
    expect(queryFn).toHaveBeenCalledTimes(4);
    count = 0;
    emit("task:completed");
    await vi.advanceTimersByTimeAsync(1_000);
    expect(queryFn).toHaveBeenCalledTimes(5);
    expect(observer.getCurrentResult().data).toBe(0);
    unsubscribe();
  });

  it.each(["facet", "projection"])("restarts an in-flight first %s request after completion instead of accepting its stale response", async (kind) => {
    const { emit } = mountRealtime();
    const queryKey = kind === "facet" ? workingFacet() : workspaceWorkingAgentsKeys.list("ws-1", "issue");
    let finishFirst!: (value: number) => void;
    const queryFn = vi.fn(async () => 0).mockImplementationOnce(() => new Promise<number>((resolve) => { finishFirst = resolve; }));
    const observer = new QueryObserver(qc, { queryKey, queryFn });
    const unsubscribe = observer.subscribe(() => {});
    emit("task:completed");
    await vi.advanceTimersByTimeAsync(1_000);
    expect(queryFn).toHaveBeenCalledTimes(2);
    expect(observer.getCurrentResult().data).toBe(0);
    finishFirst(1);
    await vi.advanceTimersByTimeAsync(0);
    expect(observer.getCurrentResult().data).toBe(0);
    unsubscribe();
  });

  it.each(["task:started", "task:completed"])("preserves %s received while the first Idle activity snapshot is loading", async (event) => {
    const { emit } = mountRealtime();
    const task = { id: "t1", issue_id: "i1", agent_id: "a1", status: "running" } as AgentTask;
    const before = event === "task:started" ? [] : [task];
    const after = event === "task:started" ? [task] : [];
    let finishFirst!: (tasks: AgentTask[]) => void;
    const queryFn = vi.fn(async () => after).mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));
    const observer = new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn });
    const unsubscribe = observer.subscribe(() => {});
    try {
      emit(event);
      await vi.advanceTimersByTimeAsync(1_000);
      finishFirst(before);
      await vi.advanceTimersByTimeAsync(60_000);
      expect(observer.getCurrentResult().data).toEqual(after);
      expect(queryFn).toHaveBeenCalledTimes(2);
    } finally {
      unsubscribe();
    }
  });

  it.each(["facet", "snapshot"])("lets slow %s refreshes finish and performs a trailing refresh for events received in flight", async (kind) => {
    const { emit } = mountRealtime();
    const queryKey = kind === "facet" ? workingFacet() : agentTaskSnapshotKeys.list("ws-1");
    let finishSlow!: (value: number) => void;
    const queryFn = vi.fn(async () => 0).mockImplementationOnce(() => new Promise<number>((resolve) => { finishSlow = resolve; }));
    qc.setQueryData(queryKey, 1);
    const observer = new QueryObserver(qc, { queryKey, queryFn });
    const unsubscribe = observer.subscribe(() => {});
    emit("task:started");
    await vi.advanceTimersByTimeAsync(1_000);
    for (let i = 0; i < 10; i++) {
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(200);
    }
    expect(queryFn).toHaveBeenCalledTimes(1);
    finishSlow(1);
    await vi.advanceTimersByTimeAsync(1_000);
    expect(queryFn).toHaveBeenCalledTimes(2);
    expect(observer.getCurrentResult().data).toBe(0);
    unsubscribe();
  });

  describe("while the page is hidden", () => {
    afterEach(() => {
      focusManager.setFocused(undefined);
      onlineManager.setOnline(true);
    });

    async function setPageVisible(visible: boolean) {
      await act(async () => {
        focusManager.setFocused(visible);
      });
    }

    it.each(["facet", "snapshot"])("defers every event to one %s refresh when the page is shown", async (kind) => {
      const { emit } = mountRealtime();
      const queryKey = kind === "facet" ? workingFacet() : agentTaskSnapshotKeys.list("ws-1");
      let count = 1;
      const queryFn = vi.fn(async () => count);
      qc.setQueryData(queryKey, count);
      const observer = new QueryObserver(qc, { queryKey, queryFn });
      const unsubscribe = observer.subscribe(() => {});
      await setPageVisible(false);
      for (let i = 0; i < 10; i++) {
        emit(i % 2 ? "agent:updated" : "task:started");
        await vi.advanceTimersByTimeAsync(1_000);
      }
      count = 0;
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(5_000);
      expect(queryFn).not.toHaveBeenCalled();

      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(0);
      expect(queryFn).toHaveBeenCalledTimes(1);
      expect(observer.getCurrentResult().data).toBe(0);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).toHaveBeenCalledTimes(1);
      unsubscribe();
    });

    it("holds a batch whose page is hidden before its timer fires", async () => {
      const { emit } = mountRealtime();
      const queryFn = vi.fn(async () => 0);
      qc.setQueryData(workingFacet(), 1);
      const observer = new QueryObserver(qc, { queryKey: workingFacet(), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(500);
      await setPageVisible(false);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).not.toHaveBeenCalled();

      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(0);
      expect(queryFn).toHaveBeenCalledTimes(1);
      expect(observer.getCurrentResult().data).toBe(0);
      unsubscribe();
    });

    it("shares one snapshot request with the focus refetch once its stale time has passed", async () => {
      const { emit } = mountRealtime();
      let tasks: AgentTask[] = [];
      const queryFn = vi.fn(async () => tasks);
      const observer = new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      await vi.advanceTimersByTimeAsync(0);
      expect(queryFn).toHaveBeenCalledTimes(1);
      await setPageVisible(false);
      await vi.advanceTimersByTimeAsync(60_000);
      tasks = [{ id: "t1", issue_id: "i1", agent_id: "a1", status: "running" } as AgentTask];
      emit("task:started");
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).toHaveBeenCalledTimes(1);

      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).toHaveBeenCalledTimes(2);
      expect(observer.getCurrentResult().data).toEqual(tasks);
      unsubscribe();
    });

    it("does not let a request from before a held event answer the refresh on show", async () => {
      const { emit } = mountRealtime();
      let finishFirst!: (value: number) => void;
      const queryFn = vi.fn(async () => 0).mockImplementationOnce(() => new Promise<number>((resolve) => { finishFirst = resolve; }));
      const observer = new QueryObserver(qc, { queryKey: workingFacet(), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      expect(queryFn).toHaveBeenCalledTimes(1);
      await setPageVisible(false);
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(2_000);

      await setPageVisible(true);
      finishFirst(1);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).toHaveBeenCalledTimes(2);
      expect(observer.getCurrentResult().data).toBe(0);
      unsubscribe();
    });

    it("holds the presence refresh of a reconnect until the page is shown", async () => {
      const { reconnect } = mountRealtime();
      const snapshotFn = vi.fn(async () => [] as AgentTask[]);
      const workingFn = vi.fn(async () => []);
      const snapshot = new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn: snapshotFn });
      const working = new QueryObserver(qc, { queryKey: workspaceWorkingAgentsKeys.list("ws-1", "issue"), queryFn: workingFn, staleTime: 30_000, refetchOnWindowFocus: true });
      const unsubscribes = [snapshot.subscribe(() => {}), working.subscribe(() => {})];
      await vi.advanceTimersByTimeAsync(0);
      await setPageVisible(false);
      await act(async () => {
        await reconnect();
      });
      await vi.advanceTimersByTimeAsync(2_000);
      expect(snapshotFn).toHaveBeenCalledTimes(1);
      expect(workingFn).toHaveBeenCalledTimes(1);

      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(0);
      expect(snapshotFn).toHaveBeenCalledTimes(2);
      expect(workingFn).toHaveBeenCalledTimes(2);
      unsubscribes.forEach((unsubscribe) => unsubscribe());
    });

    it("makes one snapshot request when the page is shown again before a queued refresh fires", async () => {
      const { emit } = mountRealtime();
      let tasks: AgentTask[] = [];
      const queryFn = vi.fn(async () => tasks);
      const observer = new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      await vi.advanceTimersByTimeAsync(60_000);
      expect(queryFn).toHaveBeenCalledTimes(1);
      tasks = [{ id: "t1", issue_id: "i1", agent_id: "a1", status: "running" } as AgentTask];
      emit("task:started");
      await vi.advanceTimersByTimeAsync(500);
      await setPageVisible(false);
      await vi.advanceTimersByTimeAsync(400);

      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).toHaveBeenCalledTimes(2);
      expect(observer.getCurrentResult().data).toEqual(tasks);
      unsubscribe();
    });

    it("does not refetch working-agent queries when the browser comes back online while hidden", async () => {
      const { emit } = mountRealtime();
      const snapshotFn = vi.fn(async () => [] as AgentTask[]);
      const workingFn = vi.fn(async () => []);
      const facetFn = vi.fn(async () => 0);
      const observers = [
        new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn: snapshotFn }),
        new QueryObserver(qc, { ...workspaceWorkingAgentsOptions("ws-1", "issue"), queryFn: workingFn }),
        new QueryObserver(qc, { queryKey: workingFacet(), queryFn: facetFn }),
      ];
      const unsubscribes = observers.map((observer) => observer.subscribe(() => {}));
      await vi.advanceTimersByTimeAsync(60_000);
      await setPageVisible(false);
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(2_000);
      await act(async () => {
        onlineManager.setOnline(false);
        onlineManager.setOnline(true);
      });
      await vi.advanceTimersByTimeAsync(2_000);
      for (const fn of [snapshotFn, workingFn, facetFn]) expect(fn).toHaveBeenCalledTimes(1);

      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(2_000);
      for (const fn of [snapshotFn, workingFn, facetFn]) expect(fn).toHaveBeenCalledTimes(2);
      unsubscribes.forEach((unsubscribe) => unsubscribe());
    });

    it("still refetches stale presence when the browser comes back online while shown", async () => {
      mountRealtime();
      const queryFn = vi.fn(async () => [] as AgentTask[]);
      const observer = new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      await vi.advanceTimersByTimeAsync(60_000);
      await act(async () => {
        onlineManager.setOnline(false);
        onlineManager.setOnline(true);
      });
      await vi.advanceTimersByTimeAsync(0);
      expect(queryFn).toHaveBeenCalledTimes(2);
      unsubscribe();
    });

    it("does not let a slow request from a visible refresh hold back an event received while hidden", async () => {
      const { emit } = mountRealtime();
      const task = { id: "t1", issue_id: "i1", agent_id: "a1", status: "running" } as AgentTask;
      let running = false;
      const snapshotFn = vi.fn(async () => (running ? [task] : []));
      let finishSlowFacet!: (value: number) => void;
      const facetFn = vi.fn(async (): Promise<number> => (running ? 1 : 0));
      qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
      qc.setQueryData(workingFacet(), 0);
      const snapshot = new QueryObserver(qc, { ...agentTaskSnapshotOptions("ws-1"), queryFn: snapshotFn });
      const facet = new QueryObserver(qc, { queryKey: workingFacet(), queryFn: facetFn });
      const unsubscribes = [snapshot.subscribe(() => {}), facet.subscribe(() => {})];
      running = true;
      facetFn.mockImplementationOnce(() => new Promise<number>((resolve) => { finishSlowFacet = resolve; }));
      emit("task:started");
      await vi.advanceTimersByTimeAsync(1_000);
      expect(snapshot.getCurrentResult().data).toEqual([task]);

      running = false;
      await setPageVisible(false);
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(500);
      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(snapshot.getCurrentResult().data).toEqual([]);
      expect(facet.getCurrentResult().data).toBe(0);

      finishSlowFacet(1);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(facet.getCurrentResult().data).toBe(0);
      expect(snapshotFn).toHaveBeenCalledTimes(2);
      expect(facetFn).toHaveBeenCalledTimes(2);
      unsubscribes.forEach((unsubscribe) => unsubscribe());
    });

    it("keeps serializing a continuous stream while the page stays visible", async () => {
      const { emit } = mountRealtime();
      let finishSlow!: (value: number) => void;
      const queryFn = vi.fn(async () => 0).mockImplementationOnce(() => new Promise<number>((resolve) => { finishSlow = resolve; }));
      qc.setQueryData(workingFacet(), 1);
      const observer = new QueryObserver(qc, { queryKey: workingFacet(), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      emit("task:started");
      await vi.advanceTimersByTimeAsync(1_000);
      emit("task:completed");
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).toHaveBeenCalledTimes(1);
      finishSlow(1);
      await vi.advanceTimersByTimeAsync(1_000);
      expect(queryFn).toHaveBeenCalledTimes(2);
      expect(observer.getCurrentResult().data).toBe(0);
      unsubscribe();
    });

    it("makes no request on show when no event arrived while hidden", async () => {
      mountRealtime();
      const queryFn = vi.fn(async () => 0);
      qc.setQueryData(workingFacet(), 1);
      const observer = new QueryObserver(qc, { queryKey: workingFacet(), queryFn });
      const unsubscribe = observer.subscribe(() => {});
      await setPageVisible(false);
      await setPageVisible(true);
      await vi.advanceTimersByTimeAsync(2_000);
      expect(queryFn).not.toHaveBeenCalled();
      unsubscribe();
    });
  });

  it("ignores progress/messages and discards a queued refresh on unmount", async () => {
    const { emit, unmount } = mountRealtime();
    qc.setQueryData(workingFacet(), []);
    qc.setQueryData(workspaceWorkingAgentsKeys.list("ws-1", "issue"), []);
    emit("task:progress");
    emit("task:message");
    await vi.advanceTimersByTimeAsync(2_000);
    expect(qc.getQueryState(workingFacet())?.isInvalidated).toBe(false);
    expect(qc.getQueryState(workspaceWorkingAgentsKeys.list("ws-1", "issue"))?.isInvalidated).toBe(false);
    emit("task:completed");
    unmount();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(qc.getQueryState(workingFacet())?.isInvalidated).toBe(false);
  });

  it("keeps a queued refresh scoped to the workspace that received it", async () => {
    const { emit } = mountRealtime();
    qc.setQueryData(workingFacet(), []);
    qc.setQueryData(workingFacet("ws-2"), []);
    emit("task:completed");
    vi.mocked(getCurrentWsId).mockReturnValue("ws-2");
    await vi.advanceTimersByTimeAsync(1_000);
    expect(qc.getQueryState(workingFacet())?.isInvalidated).toBe(true);
    expect(qc.getQueryState(workingFacet("ws-2"))?.isInvalidated).toBe(false);
  });

  it("refreshes project-scoped working-agents caches when an issue moves between projects", async () => {
    vi.useFakeTimers();
    try {
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, stores), {
        wrapper: createWrapper(qc),
      });
      const issueUpdated = vi
        .mocked(ws.on)
        .mock.calls.find(([event]) => event === "issue:updated")?.[1];
      expect(issueUpdated).toBeDefined();

      const projectAKey = workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-a");
      const projectBKey = workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-b");
      qc.setQueryData(projectAKey, []);
      qc.setQueryData(projectBKey, []);

      // Non-project edits do not churn project working-agent caches.
      act(() => {
        issueUpdated!({
          issue: { id: "issue-1", project_id: "proj-a", title: "Renamed" },
          title_changed: true,
          project_changed: false,
        });
      });
      await vi.advanceTimersByTimeAsync(1_000);
      expect(qc.getQueryState(projectAKey)?.isInvalidated).toBe(false);
      expect(qc.getQueryState(projectBKey)?.isInvalidated).toBe(false);

      // Moving the issue from proj-a to proj-b refreshes both project caches.
      act(() => {
        issueUpdated!({
          issue: { id: "issue-1", project_id: "proj-b", title: "Renamed" },
          project_changed: true,
        });
      });
      await vi.advanceTimersByTimeAsync(1_000);
      expect(qc.getQueryState(projectAKey)?.isInvalidated).toBe(true);
      expect(qc.getQueryState(projectBKey)?.isInvalidated).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not schedule a trailing refresh after unmounting during a slow request", async () => {
    const { emit, unmount } = mountRealtime();
    let finish!: (value: number) => void;
    const queryFn = vi.fn(() => new Promise<number>((resolve) => { finish = resolve; }));
    qc.setQueryData(workingFacet(), 1);
    const observer = new QueryObserver(qc, { queryKey: workingFacet(), queryFn });
    const unsubscribe = observer.subscribe(() => {});
    emit("task:started");
    await vi.advanceTimersByTimeAsync(1_000);
    emit("task:completed");
    unmount();
    finish(0);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(queryFn).toHaveBeenCalledTimes(1);
    unsubscribe();
  });

  it("invalidates Table queries after a property definition changes", () => {
    const ws = createMockWs();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const propertyUpdated = vi
      .mocked(ws.on)
      .mock.calls.find(([event]) => event === "property:updated")?.[1];
    expect(propertyUpdated).toBeDefined();

    (propertyUpdated as (payload: unknown) => void)({});

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: issueKeys.tableAll("ws-1"),
    });
  });

  it("refreshes subscribed-filtered queries only for the viewer's own subscription", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    const handler = (event: string) =>
      vi.mocked(ws.on).mock.calls.find(([name]) => name === event)?.[1] as (payload: unknown) => void;
    const rows = [...issueKeys.tableAll("ws-1"), "rows", { filters: { relations: ["subscribed"] } }];
    const isStale = () => qc.getQueryState(rows)?.isInvalidated;

    qc.setQueryData(rows, {});
    handler("subscriber:added")({ issue_id: "i-1", user_type: "member", user_id: "someone-else", reason: "manual" });
    handler("subscriber:added")({ issue_id: "i-1", user_type: "agent", user_id: "u1", reason: "manual" });
    expect(isStale()).toBe(false);

    handler("subscriber:added")({ issue_id: "i-1", user_type: "member", user_id: "u1", reason: "manual" });
    await waitFor(() => expect(isStale()).toBe(true));

    qc.setQueryData(rows, {});
    handler("subscriber:removed")({ issue_id: "i-1", user_type: "member", user_id: "u1" });
    await waitFor(() => expect(isStale()).toBe(true));
  });
});

describe("useRealtimeSync — workspace:deleted self-initiated suppression", () => {
  let qc: QueryClient;
  let stores: RealtimeSyncStores;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    stores = createStores();
  });

  afterEach(() => {
    unmarkWorkspaceDeletePending("ws-2");
    localStorage.clear();
    vi.mocked(forgetLocalSearchIndex).mockClear();
  });

  // getCurrentWsId is mocked to "ws-1" at module level, so deleting "ws-2"
  // never enters the relocate branch — these tests only exercise the
  // storage-cleanup path, which is the observable difference between a
  // handled and a suppressed event.
  const dispatchWorkspaceDeleted = (ws: WSClient, workspaceId: string) => {
    const call = vi
      .mocked(ws.on)
      .mock.calls.find(([event]) => event === "workspace:deleted");
    expect(call).toBeDefined();
    (call![1] as (p: unknown) => void)({ workspace_id: workspaceId });
  };

  it("ignores the event for a delete this client initiated", () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    qc.setQueryData(workspaceKeys.list(), [{ id: "ws-2", slug: "delete-me" }]);
    defaultStorage.setItem("multica_issue_draft:delete-me", "draft");

    markWorkspaceDeletePending("ws-2");
    dispatchWorkspaceDeleted(ws, "ws-2");

    // useDeleteWorkspace.onSuccess owns cleanup for self-initiated deletes;
    // the handler must not have touched storage.
    expect(defaultStorage.getItem("multica_issue_draft:delete-me")).toBe("draft");
    expect(forgetLocalSearchIndex).not.toHaveBeenCalled();
  });

  it("still cleans up for a delete initiated elsewhere", () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: createWrapper(qc),
    });
    qc.setQueryData(workspaceKeys.list(), [{ id: "ws-2", slug: "delete-me" }]);
    defaultStorage.setItem("multica_issue_draft:delete-me", "draft");

    dispatchWorkspaceDeleted(ws, "ws-2");

    expect(defaultStorage.getItem("multica_issue_draft:delete-me")).toBeNull();
    // Not the current workspace, but its local search copy must still go.
    expect(forgetLocalSearchIndex).toHaveBeenCalledWith("ws-2");
  });
});

describe("useRealtimeSync — member:removed", () => {
  afterEach(() => {
    vi.mocked(forgetLocalSearchIndex).mockClear();
  });

  const dispatchMemberRemoved = (ws: WSClient, payload: Record<string, string>) => {
    const call = vi.mocked(ws.on).mock.calls.find(([event]) => event === "member:removed");
    expect(call).toBeDefined();
    (call![1] as (p: unknown) => void)(payload);
  };

  it("destroys the local search copy when this user is removed", async () => {
    setApiInstance({ listWorkspaces: vi.fn().mockResolvedValue([]) } as unknown as ApiClient);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });

    dispatchMemberRemoved(ws, { member_id: "m2", user_id: "someone-else", workspace_id: "ws-1" });
    expect(forgetLocalSearchIndex).not.toHaveBeenCalled();

    dispatchMemberRemoved(ws, { member_id: "m1", user_id: "u1", workspace_id: "ws-1" });
    expect(forgetLocalSearchIndex).toHaveBeenCalledWith("ws-1");
    // Let the relocate lookup settle before the test tears down.
    await waitFor(() => expect(qc.getQueryData(workspaceKeys.list())).toEqual([]));
  });
});

describe("deliverable inventory freshness", () => {
  it.each(["comment:created", "comment:updated", "comment:deleted"])("refreshes only the affected issue on %s", (event) => {
    const qc = new QueryClient({ defaultOptions: {queries:{retry:false,staleTime:Infinity}} });
    const ws=createMockWs();
    renderHook(()=>useRealtimeSync(ws,createStores()),{wrapper:createWrapper(qc)});
    qc.setQueryData(issueKeys.attachments("affected"),[]);
    qc.setQueryData(issueKeys.attachments("unrelated"),[]);
    const listener=vi.mocked(ws.on).mock.calls.find(([name])=>name===event)?.[1];
    act(()=>listener?.({comment:{issue_id:"affected"},issue_id:"affected"} as never));
    expect(qc.getQueryState(issueKeys.attachments("affected"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.attachments("unrelated"))?.isInvalidated).toBe(false);
    qc.clear();
  });

  it.each(["activity:created", "reaction:added", "reaction:removed", "comment:resolved"])("leaves the file inventory alone on %s", (event) => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    qc.setQueryData(issueKeys.attachments("affected"), []);
    const listener = vi.mocked(ws.on).mock.calls.find(([name]) => name === event)?.[1];
    act(() => listener?.({ comment: { issue_id: "affected" }, issue_id: "affected" } as never));
    expect(qc.getQueryState(issueKeys.attachments("affected"))?.isInvalidated).toBe(false);
    qc.clear();
  });
});

describe("useRealtimeSync — issue-wakeup-summaries freshness", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());
  // These refresh together once the coalesced window ends.
  const windowPassed = () => vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 100);

  it("invalidates wakeup and waiting summaries on wakeup activity, issue_unread:changed, and issue task events", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const handler = (event: string) =>
      vi.mocked(ws.on).mock.calls.find(([name]) => name === event)?.[1] as (payload: unknown) => void;
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const key = ["issue-wakeup-summaries", "ws-1"] as const;
    const waitingKey = ["issue-waiting-summaries", "ws-1"] as const;
    const isStale = () => qc.getQueryState(key)?.isInvalidated;
    const isWaitingStale = () => qc.getQueryState(waitingKey)?.isInvalidated;

    qc.setQueryData(key, []);
    qc.setQueryData(waitingKey, []);
    act(() => handler("activity:created")({ issue_id: "i-1", entry: { action: "description_updated" } }));
    await windowPassed();
    expect(isStale()).toBe(false);
    expect(isWaitingStale()).toBe(false);

    act(() => handler("activity:created")({ issue_id: "i-1", entry: { action: "wakeup_created" } }));
    await windowPassed();
    expect(isStale()).toBe(true);
    expect(isWaitingStale()).toBe(true);

    qc.setQueryData(key, []);
    qc.setQueryData(waitingKey, []);
    act(() => handler("issue_unread:changed")({ workspace_id: "ws-1" }));
    await windowPassed();
    expect(isStale()).toBe(true);
    expect(isWaitingStale()).toBe(true);

    qc.setQueryData(key, []);
    qc.setQueryData(waitingKey, []);
    act(() => onAny({ type: "task:completed", payload: { task_id: "t-1", issue_id: "i-1", agent_id: "a-1" } } as never));
    await windowPassed();
    expect(isStale()).toBe(true);
    expect(isWaitingStale()).toBe(true);

    qc.setQueryData(waitingKey, []);
    act(() => onAny({ type: "task:started", payload: { task_id: "t-2", issue_id: "i-child", agent_id: "a-1" } } as never));
    await windowPassed();
    expect(isWaitingStale()).toBe(true);

    qc.clear();
  });

  it("refreshes wakeup summaries when a listed issue changes status, and waiting summaries on status/parent/blocker edits", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const handler = vi.mocked(ws.on).mock.calls.find(([name]) => name === "issue:updated")?.[1] as (
      payload: unknown,
    ) => void;
    const key = ["issue-wakeup-summaries", "ws-1"] as const;
    const waitingKey = ["issue-waiting-summaries", "ws-1"] as const;
    const isStale = () => qc.getQueryState(key)?.isInvalidated;
    const isWaitingStale = () => qc.getQueryState(waitingKey)?.isInvalidated;
    qc.setQueryData(key, [{ issue_id: "waiting", id: "w-1", active_count: 1, event_count: 1 }]);
    qc.setQueryData(waitingKey, []);

    // An edit neither list shows leaves both alone.
    act(() => handler({ issue: { id: "waiting", priority: "high" }, priority_changed: true }));
    await windowPassed();
    expect(isStale()).toBe(false);
    expect(isWaitingStale()).toBe(false);

    // Status change on another issue (e.g. a child or blocker) refreshes waiting summaries.
    act(() => handler({ issue: { id: "other", status: "done" }, status_changed: true }));
    await windowPassed();
    expect(isWaitingStale()).toBe(true);
    expect(isStale()).toBe(false);

    qc.setQueryData(waitingKey, []);
    act(() => handler({ issue: { id: "waiting", status: "done" }, status_changed: true }));
    await windowPassed();
    expect(isStale()).toBe(true);
    expect(isWaitingStale()).toBe(true);
    qc.clear();
  });
});

describe("useRealtimeSync — per-issue wakeup freshness", () => {
  const setup = () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const handler = (event: string) =>
      vi.mocked(ws.on).mock.calls.find(([name]) => name === event)?.[1] as (payload: unknown) => void;
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    const keys = (issueId: string) => [
      issueWakeupsOptions("ws-1", issueId).queryKey,
      issueSystemWakeupsOptions("ws-1", issueId).queryKey,
    ];
    const seed = (...issueIds: string[]) => {
      for (const id of issueIds) for (const key of keys(id)) qc.setQueryData(key, []);
    };
    const stale = (key: QueryKey) => qc.getQueryState(key)?.isInvalidated;
    return { qc, handler, onAny, keys, seed, stale };
  };

  it("refreshes only the affected issue's wakeups on wakeup activity", async () => {
    const { qc, handler, keys, seed, stale } = setup();
    seed("i-1", "i-2");

    act(() => handler("activity:created")({ issue_id: "i-1", entry: { action: "description_updated" } }));
    await new Promise((r) => setTimeout(r, 350));
    expect(keys("i-1").map(stale)).toEqual([false, false]);

    act(() => handler("activity:created")({ issue_id: "i-1", entry: { action: "wakeup_disabled" } }));
    await waitFor(() => expect(keys("i-1").map(stale)).toEqual([true, true]));
    expect(keys("i-2").map(stale)).toEqual([false, false]);
    qc.clear();
  });

  it("refreshes the issue's wakeups when one of its runs ends", async () => {
    const { qc, onAny, keys, seed, stale } = setup();
    seed("i-1");
    act(() => onAny({ type: "task:completed", payload: { task_id: "t-1", issue_id: "i-1", agent_id: "a-1" } } as never));
    await waitFor(() => expect(keys("i-1").map(stale)).toEqual([true, true]));
    qc.clear();
  });

  it("refreshes the parent's sub-issue rule when a sub-issue changes", async () => {
    const { qc, handler, seed, stale } = setup();
    const system = (id: string) => issueSystemWakeupsOptions("ws-1", id).queryKey;
    const rules = (id: string) => issueWakeupsOptions("ws-1", id).queryKey;
    seed("parent", "old-parent", "child");

    act(() => handler("issue:updated")({ issue: { id: "child", parent_issue_id: "parent" }, title_changed: true }));
    await new Promise((r) => setTimeout(r, 350));
    expect([system("parent"), system("child")].map(stale)).toEqual([false, false]);

    act(() => handler("issue:updated")({ issue: { id: "child", parent_issue_id: "parent" }, status_changed: true }));
    await waitFor(() => expect(stale(system("parent"))).toBe(true));
    expect(stale(rules("parent"))).toBe(false);

    seed("parent");
    act(() =>
      handler("issue:updated")({
        issue: { id: "child", parent_issue_id: "parent" },
        parent_changed: true,
        prev_parent_issue_id: "old-parent",
      }),
    );
    await waitFor(() => expect([system("parent"), system("old-parent")].map(stale)).toEqual([true, true]));

    seed("parent");
    act(() => handler("issue:created")({ issue: { id: "new-child", parent_issue_id: "parent" } }));
    await waitFor(() => expect(stale(system("parent"))).toBe(true));
    qc.clear();
  });
});

describe("useRealtimeSync — hidden reconnect deferral", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  it("defers non-issue workspace catalog and aggregate refetches on WS reconnect while hidden and refreshes them on focus and visible reconnect", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const entries = [
      { name: "members", key: workspaceKeys.members("ws-1") },
      { name: "squads", key: workspaceKeys.squads("ws-1") },
      { name: "skills", key: workspaceKeys.skills("ws-1") },
      { name: "invitations", key: workspaceKeys.invitations("ws-1") },
      { name: "projects", key: ["projects", "ws-1", "list"] as const },
      { name: "autopilots", key: ["autopilots", "ws-1", "list"] as const },
      { name: "agentActivity30d", key: agentActivityKeys.last30d("ws-1") },
      { name: "agentRunCounts30d", key: agentRunCountsKeys.last30d("ws-1") },
      { name: "labels", key: ["labels", "ws-1", "list"] as const },
      { name: "properties", key: ["properties", "ws-1", "list"] as const },
      { name: "issueStatuses", key: issueStatusKeys.all("ws-1") },
      { name: "issueWorkflows", key: ["issue-workflows", "ws-1", "list"] as const },
      { name: "issueViews", key: issueViewKeys.all("ws-1") },
      { name: "issueViewPrefs", key: issueViewPrefKeys.all("ws-1") },
      { name: "docs", key: docKeys.tree("ws-1") },
      { name: "wakeupSummaries", key: ["issue-wakeup-summaries", "ws-1"] as const },
      { name: "waitingSummaries", key: ["issue-waiting-summaries", "ws-1"] as const },
      { name: "pausedWakeups", key: ["issue-wakeup-paused", "ws-1"] as const },
      { name: "workspaceWakeups", key: ["workspace-wakeups", "ws-1", {}] as const },
      { name: "issueWakeups", key: issueWakeupsOptions("ws-1", "i-1").queryKey },
      { name: "issueSystemWakeups", key: issueSystemWakeupsOptions("ws-1", "i-1").queryKey },
    ].map((entry) => {
      const fn = vi.fn(async () => []);
      qc.setQueryData(entry.key, []);
      const unsubscribe = new QueryObserver(qc, { queryKey: entry.key, queryFn: fn }).subscribe(() => {});
      return { ...entry, fn, unsubscribe };
    });

    try {
      // Hidden tab reconnect: 0 HTTP refetches while hidden.
      act(() => {
        focusManager.setFocused(false);
      });
      act(() => {
        reconnect();
      });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      for (const entry of entries) {
        expect(entry.fn, `${entry.name} should not refetch while hidden`).not.toHaveBeenCalled();
      }

      // Returning to focus flushes every deferred workspace query once.
      act(() => {
        focusManager.setFocused(true);
      });
      await vi.advanceTimersByTimeAsync(0);
      for (const entry of entries) {
        expect(entry.fn, `${entry.name} should catch up once on focus`).toHaveBeenCalledTimes(1);
      }

      // Visible reconnect still refreshes all of them within the coalesced window.
      act(() => {
        reconnect();
      });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      for (const entry of entries) {
        expect(entry.fn, `${entry.name} should refresh on visible reconnect`).toHaveBeenCalledTimes(2);
      }
    } finally {
      entries.forEach((entry) => entry.unsubscribe());
    }
  });

  it("defers issue, chat, and invitation refetches on a hidden reconnect, and refetches at once on a visible one", async () => {
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const observe = (queryKey: QueryKey) => {
      const fn = vi.fn(async () => []);
      qc.setQueryData(queryKey, []);
      const unsubscribe = new QueryObserver(qc, { queryKey, queryFn: fn }).subscribe(() => {});
      return { name: queryKey.join("/"), fn, unsubscribe };
    };
    const deferred = [
      workspaceKeys.myInvitations(),
      issueKeys.timeline("i-1"),
      issueKeys.subscribers("i-1"),
      issueKeys.usage("i-1"),
      issueKeys.attachments("i-1"),
      issueKeys.tasks("i-1"),
      chatKeys.pendingTasks("ws-1"),
      chatKeys.pendingTasksHasAny("ws-1"),
      chatKeys.myWakeups("ws-1"),
      chatKeys.pinnedAgents("ws-1"),
      chatKeys.messages("s-1"),
      chatKeys.messagesPage("s-1"),
      chatKeys.pendingTask("s-1"),
      chatKeys.draftRestores("s-1"),
      chatKeys.wakeups("s-1"),
      chatKeys.taskMessages("t-1"),
    ].map(observe);
    // The desktop dock badge counts these while the window is minimized.
    const badge = [chatKeys.sessions("ws-1"), inboxKeys.unreadSummary()].map(observe);
    const expectCalls = (entries: typeof deferred, times: number, when: string) => {
      for (const { name, fn } of entries) expect(fn, `${name} ${when}`).toHaveBeenCalledTimes(times);
    };

    try {
      act(() => focusManager.setFocused(false));
      act(() => { reconnect(); });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      expectCalls(deferred, 0, "while hidden");
      expectCalls(badge, 1, "while hidden");

      act(() => focusManager.setFocused(true));
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      expectCalls(deferred, 1, "once shown");
      expectCalls(badge, 1, "once shown");

      act(() => { reconnect(); });
      await vi.advanceTimersByTimeAsync(0);
      expectCalls(deferred, 2, "on a visible reconnect");
      expectCalls(badge, 2, "on a visible reconnect");
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      expectCalls(deferred, 2, "after a visible reconnect");
    } finally {
      [...deferred, ...badge].forEach(({ unsubscribe }) => unsubscribe());
    }
  });

  describe("boards, issue lists, and sidebar counts", () => {
    const spec: IssueTableQuerySpec = {
      scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" },
    };
    const listKeys: QueryKey[] = [
      issueKeys.tableRows("ws-1", spec, { kind: "none" }, null, false, null),
      issueKeys.tableGroups("ws-1", spec, { kind: "status" }),
      issueKeys.tableFacets("ws-1", { query: spec, facets: [{ kind: "status" }] }),
      issueKeys.sidebar("ws-1", "view:v1", { table: spec }, 5),
    ];
    const otherIssueKeys: QueryKey[] = [issueKeys.detail("ws-1", "i-1"), issueKeys.children("ws-1", "i-1")];
    const unsubscribes: (() => void)[] = [];
    const observe = (queryKey: QueryKey) => {
      const fn = vi.fn(async () => []);
      qc.setQueryData(queryKey, []);
      unsubscribes.push(new QueryObserver(qc, { queryKey, queryFn: fn }).subscribe(() => {}));
      return fn;
    };
    const calls = (fns: ReturnType<typeof observe>[]) => fns.map((fn) => fn.mock.calls.length);
    const mount = () => {
      const ws = createMockWs();
      renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
      return {
        reconnect: vi.mocked(ws.onReconnect).mock.calls[0]![0],
        revoke: vi.mocked(ws.on).mock.calls.find(([name]) => name === "project:access_revoked")![1],
      };
    };

    afterEach(() => unsubscribes.splice(0).forEach((unsubscribe) => unsubscribe()));

    it("waits for a hidden page to be shown, then refetches each once however often it reconnected", async () => {
      const { reconnect } = mount();
      const lists = listKeys.map(observe);
      const others = otherIssueKeys.map(observe);

      act(() => focusManager.setFocused(false));
      for (let i = 1; i <= 3; i += 1) {
        act(() => { reconnect(); });
        await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
        expect(calls(lists)).toEqual([0, 0, 0, 0]);
        // Issue details and sub-issues are not deferred.
        expect(calls(others)).toEqual([i, i]);
      }

      act(() => focusManager.setFocused(true));
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
      expect(calls(lists)).toEqual([1, 1, 1, 1]);
      expect(calls(others)).toEqual([3, 3]);
    });

    it("refetches at once, and only once, on a page that is shown", async () => {
      const { reconnect } = mount();
      const fns = [...listKeys, ...otherIssueKeys].map(observe);

      act(() => { reconnect(); });
      await vi.advanceTimersByTimeAsync(0);
      expect(calls(fns)).toEqual([1, 1, 1, 1, 1, 1]);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
      expect(calls(fns)).toEqual([1, 1, 1, 1, 1, 1]);
    });

    it("refetches at once on a hidden page when the member loses access to a project", async () => {
      const { reconnect, revoke } = mount();
      const lists = listKeys.map(observe);

      act(() => focusManager.setFocused(false));
      act(() => { reconnect(); });
      act(() => revoke({ project_id: "p1" }));
      await vi.advanceTimersByTimeAsync(0);
      expect(calls(lists)).toEqual([1, 1, 1, 1]);

      // That refetch also answers the reconnect before it.
      act(() => focusManager.setFocused(true));
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
      expect(calls(lists)).toEqual([1, 1, 1, 1]);
    });

    it("does not cancel a first load that a hidden reconnect lands on", async () => {
      const { reconnect } = mount();
      let answer!: (rows: string[]) => void;
      const fn = vi.fn(() => new Promise<string[]>((resolve) => { answer = resolve; }));
      const result = qc.fetchQuery({ queryKey: listKeys[0]!, queryFn: fn });

      act(() => focusManager.setFocused(false));
      act(() => { reconnect(); });
      act(() => focusManager.setFocused(true));
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
      answer(["row"]);

      await expect(result).resolves.toEqual(["row"]);
      expect(fn).toHaveBeenCalledTimes(1);
    });
  });

  it("lets a caller awaiting a first load across a reconnect get its answer", async () => {
    // A CSV export awaits the property and member lists with fetchQuery. If
    // their first load straddles a reconnect, the coalesced refresh must not
    // cancel that request out from under the export.
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const pending = [workspaceKeys.members("ws-1"), ["properties", "ws-1", "list"] as const].map((queryKey) => {
      let resolve!: (value: string[]) => void;
      const fn = vi.fn(() => new Promise<string[]>((r) => { resolve = r; }));
      const result = qc.fetchQuery({ queryKey, queryFn: fn });
      return { fn, result, resolve: (value: string[]) => resolve(value) };
    });

    act(() => {
      reconnect();
    });
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    pending.forEach((p, i) => p.resolve([`row-${i}`]));

    await expect(pending[0]!.result).resolves.toEqual(["row-0"]);
    await expect(pending[1]!.result).resolves.toEqual(["row-1"]);
    for (const p of pending) expect(p.fn).toHaveBeenCalledTimes(1);
  });

  it("does not cancel a schedule check in flight, and leaves cached cron previews alone", async () => {
    // Saving an autopilot validates its cron through the preview endpoint and
    // only blocks on a 400. A reconnect must not turn that 400 into a
    // cancellation, which the save would treat as "accepted".
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const rejection = Object.assign(new Error("invalid cron"), { status: 400 });
    let reject!: (err: unknown) => void;
    const check = qc.fetchQuery({
      queryKey: autopilotKeys.cronPreview("ws-1", "bad", "UTC"),
      queryFn: () => new Promise((_, r) => { reject = r; }),
    });
    const checkSettled = check.then(() => "resolved", (err: unknown) => err);

    // A preview already on screen depends only on its own expression, so no
    // missed event can change it; the autopilot list beside it still refreshes.
    const previewKey = autopilotKeys.cronPreview("ws-1", "0 9 * * *", "UTC");
    const listKey = autopilotKeys.list("ws-1");
    const previewFn = vi.fn(async () => ({ next_runs: [] }));
    const listFn = vi.fn(async () => []);
    qc.setQueryData(previewKey, { next_runs: [] });
    qc.setQueryData(listKey, []);
    const observers = [
      new QueryObserver(qc, { queryKey: previewKey, queryFn: previewFn }).subscribe(() => {}),
      new QueryObserver(qc, { queryKey: listKey, queryFn: listFn }).subscribe(() => {}),
    ];

    try {
      act(() => {
        reconnect();
      });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
      reject(rejection);

      await expect(checkSettled).resolves.toBe(rejection);
      expect(previewFn).not.toHaveBeenCalled();
      expect(listFn).toHaveBeenCalledTimes(1);
    } finally {
      observers.forEach((unsubscribe) => unsubscribe());
    }
  });

  it.each([
    { name: "member list", queryKey: workspaceKeys.members("ws-1") },
    { name: "issue timeline", queryKey: issueKeys.timeline("i-1") },
  ])("lets a first load of the $name whose retry is paused on a hidden page finish after a reconnect", async ({ queryKey }) => {
    // The first read (an export awaits the member list) fails and the user
    // switches away, so its retry is paused. A reconnect while hidden must not queue a
    // refresh that cancels that read once the page is shown again.
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const fn = vi
      .fn<() => Promise<string[]>>()
      .mockRejectedValueOnce(new Error("network"))
      .mockResolvedValueOnce(["member-1"]);
    const settled = qc
      .fetchQuery({ queryKey, queryFn: fn, retry: 1, retryDelay: 50 })
      .then((value) => value, (err: unknown) => err);
    await vi.advanceTimersByTimeAsync(0);
    expect(fn).toHaveBeenCalledTimes(1);

    act(() => {
      focusManager.setFocused(false);
    });
    await vi.advanceTimersByTimeAsync(50);
    expect(qc.getQueryState(queryKey)?.fetchStatus).toBe("paused");

    act(() => {
      reconnect();
    });
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    act(() => {
      focusManager.setFocused(true);
    });
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);

    await expect(settled).resolves.toEqual(["member-1"]);
  });

  it("refetches a runtime list whose first response straddles a reconnect", async () => {
    // The first request read the list before a new runtime registered during
    // the disconnect. The runtime list never goes stale and does not refetch
    // on focus, so that old answer must be followed by a refetch (#12821).
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const queryKey = runtimeKeys.list("ws-1");
    let resolveOld!: (value: string[]) => void;
    const fn = vi
      .fn<() => Promise<string[]>>()
      .mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }))
      .mockResolvedValue(["runtime-old", "runtime-new"]);
    const unsubscribe = new QueryObserver(qc, { queryKey, queryFn: fn }).subscribe(() => {});

    try {
      await vi.advanceTimersByTimeAsync(0);
      expect(fn).toHaveBeenCalledTimes(1);
      act(() => {
        reconnect();
      });
      resolveOld(["runtime-old"]);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);

      expect(qc.getQueryData(queryKey)).toEqual(["runtime-old", "runtime-new"]);
    } finally {
      unsubscribe();
    }
  });

  it("recovers a cron preview whose first request failed once the socket reconnects", async () => {
    // A server restart answers the first preview with a 503. Nothing else
    // retries it, so the reconnect is what brings the next-run times back.
    const ws = createMockWs();
    renderHook(() => useRealtimeSync(ws, createStores()), { wrapper: createWrapper(qc) });
    const reconnect = vi.mocked(ws.onReconnect).mock.calls[0]![0];

    const queryKey = autopilotKeys.cronPreview("ws-1", "0 9 * * *", "UTC");
    const preview = { next_runs: ["2026-12-21T09:00:00Z"] };
    const fn = vi
      .fn<() => Promise<typeof preview>>()
      .mockRejectedValueOnce(Object.assign(new Error("unavailable"), { status: 503 }))
      .mockResolvedValue(preview);
    const unsubscribe = new QueryObserver(qc, { queryKey, queryFn: fn }).subscribe(() => {});

    try {
      await vi.advanceTimersByTimeAsync(0);
      expect(qc.getQueryState(queryKey)?.status).toBe("error");
      act(() => {
        reconnect();
      });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);

      expect(fn).toHaveBeenCalledTimes(2);
      expect(qc.getQueryData(queryKey)).toEqual(preview);
    } finally {
      unsubscribe();
    }
  });
});

describe("useRealtimeSync — coalesced 30d agent activity and run-count refreshes", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  function mountRealtime() {
    const ws = createMockWs();
    const stores = createStores();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    return {
      emit: (type: string, payload: unknown = {}) =>
        act(() => {
          onAny({ type, payload } as never);
        }),
    };
  }

  it("skips non-mutating intermediate task states, narrows task:queued and task:dispatch to run counts, coalesces terminal bursts, and defers while hidden", async () => {
    const { emit } = mountRealtime();
    const activityKey = agentActivityKeys.last30d("ws-1");
    const runCountsKey = agentRunCountsKeys.last30d("ws-1");
    const activityFn = vi.fn(async () => []);
    const runCountsFn = vi.fn(async () => []);
    qc.setQueryData(activityKey, []);
    qc.setQueryData(runCountsKey, []);
    const unsubActivity = new QueryObserver(qc, { queryKey: activityKey, queryFn: activityFn }).subscribe(() => {});
    const unsubRunCounts = new QueryObserver(qc, { queryKey: runCountsKey, queryFn: runCountsFn }).subscribe(() => {});

    try {
      // Non-mutating intermediate states must not refetch either 30d aggregate.
      for (const type of ["task:running", "task:waiting_local_directory", "task:coalesced"]) {
        emit(type, { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" });
      }
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 200);
      expect(activityFn).not.toHaveBeenCalled();
      expect(runCountsFn).not.toHaveBeenCalled();

      // A task created without task:queued (quick-create, autopilot run_only)
      // first surfaces at claim: task:dispatch refreshes only run counts.
      emit("task:dispatch", { task_id: "t-0", agent_id: "a-1", issue_id: "i-0" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(activityFn).not.toHaveBeenCalled();
      expect(runCountsFn).toHaveBeenCalledTimes(1);

      // task:queued refreshes only run counts (not completed_at-anchored activity).
      emit("task:queued", { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(activityFn).not.toHaveBeenCalled();
      expect(runCountsFn).toHaveBeenCalledTimes(2);

      // Burst of terminal events within 1s coalesces into 1 refetch each.
      emit("task:completed", { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" });
      emit("task:failed", { task_id: "t-2", agent_id: "a-2", issue_id: "i-2" });
      emit("task:cancelled", { task_id: "t-3", agent_id: "a-3", issue_id: "i-3" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(activityFn).toHaveBeenCalledTimes(1);
      expect(runCountsFn).toHaveBeenCalledTimes(3);

      // Hidden tab does zero refetches until focus returns.
      act(() => {
        focusManager.setFocused(false);
      });
      emit("task:queued", { task_id: "t-4", agent_id: "a-1", issue_id: "i-1" });
      emit("task:completed", { task_id: "t-4", agent_id: "a-1", issue_id: "i-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      expect(activityFn).toHaveBeenCalledTimes(1);
      expect(runCountsFn).toHaveBeenCalledTimes(3);

      act(() => {
        focusManager.setFocused(true);
      });
      await vi.advanceTimersByTimeAsync(0);
      expect(activityFn).toHaveBeenCalledTimes(2);
      expect(runCountsFn).toHaveBeenCalledTimes(4);
    } finally {
      unsubActivity();
      unsubRunCounts();
    }
  });
});

describe("useRealtimeSync — coalesced squad member-status refreshes", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  function mountRealtime() {
    const ws = createMockWs();
    const stores = createStores();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    return {
      emit: (type: string, payload: unknown = {}) =>
        act(() => {
          onAny({ type, payload } as never);
        }),
    };
  }

  it("coalesces squad member-status refetches across daemon, agent, and task events, defers while hidden, and leaves the static squad list alone", async () => {
    const { emit } = mountRealtime();
    const memberStatusKey = workspaceKeys.squadMemberStatus("ws-1", "squad-1");
    const squadsListKey = workspaceKeys.squads("ws-1");
    const memberStatusFn = vi.fn(async () => []);
    const squadsListFn = vi.fn(async () => []);
    qc.setQueryData(memberStatusKey, []);
    qc.setQueryData(squadsListKey, []);
    const unsubStatus = new QueryObserver(qc, { queryKey: memberStatusKey, queryFn: memberStatusFn }).subscribe(() => {});
    const unsubList = new QueryObserver(qc, { queryKey: squadsListKey, queryFn: squadsListFn }).subscribe(() => {});

    try {
      // Mixed daemon + agent + task lifecycle events within 1s coalesce into 1 refetch.
      emit("daemon:register", { runtime_id: "rt-1" });
      emit("agent:status", { agent: { id: "a-1", status: "working" } });
      emit("task:dispatch", { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" });
      emit("task:completed", { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(memberStatusFn).toHaveBeenCalledTimes(1);
      expect(squadsListFn).not.toHaveBeenCalled();

      // task:usage must not trigger squad member-status refreshes.
      emit("task:usage", { task_id: "t-2", issue_id: "i-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 200);
      expect(memberStatusFn).toHaveBeenCalledTimes(1);

      // Hidden tab performs 0 refetches and catches up once when shown.
      act(() => {
        focusManager.setFocused(false);
      });
      emit("daemon:register", { runtime_id: "rt-1" });
      emit("agent:status", { agent: { id: "a-1", status: "idle" } });
      emit("task:completed", { task_id: "t-3", agent_id: "a-1", issue_id: "i-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      expect(memberStatusFn).toHaveBeenCalledTimes(1);

      act(() => {
        focusManager.setFocused(true);
      });
      await vi.advanceTimersByTimeAsync(0);
      expect(memberStatusFn).toHaveBeenCalledTimes(2);
      expect(squadsListFn).not.toHaveBeenCalled();
    } finally {
      unsubStatus();
      unsubList();
    }
  });
});

describe("useRealtimeSync — scoped and coalesced commentTriggerPreview refreshes", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  function mountRealtime() {
    const ws = createMockWs();
    const stores = createStores();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper: createWrapper(qc) });
    const onAny = vi.mocked(ws.onAny).mock.calls[0]![0];
    return {
      emit: (type: string, payload: unknown = {}) =>
        act(() => {
          onAny({ type, payload } as never);
        }),
    };
  }

  it("ignores other issues and chat tasks, coalesces same-issue refreshes, defers while hidden, and falls back when issue_id is omitted", async () => {
    const { emit } = mountRealtime();
    const keyA = [...issueKeys.commentTriggerPreview("issue-a"), "sig-a"] as const;
    const keyB = [...issueKeys.commentTriggerPreview("issue-b"), "sig-b"] as const;
    const fnA = vi.fn(async () => ({ triggers: [] }));
    const fnB = vi.fn(async () => ({ triggers: [] }));
    qc.setQueryData(keyA, { triggers: [] });
    qc.setQueryData(keyB, { triggers: [] });
    const unsubA = new QueryObserver(qc, { queryKey: keyA, queryFn: fnA }).subscribe(() => {});
    const unsubB = new QueryObserver(qc, { queryKey: keyB, queryFn: fnB }).subscribe(() => {});

    try {
      // Tasks for another issue or pure chat sessions must not refetch issue-a.
      emit("task:queued", { task_id: "t-b", issue_id: "issue-b" });
      emit("task:completed", { task_id: "t-b", issue_id: "issue-b" });
      emit("task:queued", { task_id: "t-chat", chat_session_id: "chat-1" });
      emit("task:completed", { task_id: "t-chat", chat_session_id: "chat-1" });
      emit("task:usage", { task_id: "t-a", issue_id: "issue-a" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 200);
      expect(fnA).not.toHaveBeenCalled();
      expect(fnB).toHaveBeenCalledTimes(1);

      // Burst of task events on issue-a coalesces into a single refetch.
      emit("task:queued", { task_id: "t-a1", issue_id: "issue-a" });
      emit("task:dispatch", { task_id: "t-a1", issue_id: "issue-a" });
      emit("task:completed", { task_id: "t-a1", issue_id: "issue-a" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(fnA).toHaveBeenCalledTimes(1);
      expect(fnB).toHaveBeenCalledTimes(1);

      // Hidden tab does zero refetches until focus returns.
      act(() => {
        focusManager.setFocused(false);
      });
      emit("task:queued", { task_id: "t-a2", issue_id: "issue-a" });
      emit("task:completed", { task_id: "t-a2", issue_id: "issue-a" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 3);
      expect(fnA).toHaveBeenCalledTimes(1);

      act(() => {
        focusManager.setFocused(true);
      });
      await vi.advanceTimersByTimeAsync(0);
      expect(fnA).toHaveBeenCalledTimes(2);
      expect(fnB).toHaveBeenCalledTimes(1);

      // Legacy / unscoped non-chat task event missing issue_id falls back to all previews.
      emit("task:completed", { task_id: "t-legacy" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(fnA).toHaveBeenCalledTimes(3);
      expect(fnB).toHaveBeenCalledTimes(2);
    } finally {
      unsubA();
      unsubB();
    }
  });

  it("refreshes open comment trigger previews when an agent is archived or restored, even though its chat cancellations carry no issue_id", async () => {
    const { emit } = mountRealtime();
    const keyA = [...issueKeys.commentTriggerPreview("issue-a"), "sig-a"] as const;
    const fnA = vi.fn(async () => ({ triggers: [] }));
    qc.setQueryData(keyA, { triggers: [] });
    const unsubA = new QueryObserver(qc, { queryKey: keyA, queryFn: fnA }).subscribe(() => {});

    try {
      // Archive cancellation event for a chat task: empty issue_id, chat scope.
      emit("task:cancelled", { task_id: "t-chat", agent_id: "agent-1", issue_id: "", chat_session_id: "chat-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 200);
      expect(fnA).not.toHaveBeenCalled();

      // agent:status fires on every run start/end and must not refresh previews.
      emit("agent:status", { agent_id: "agent-1", status: "idle" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 200);
      expect(fnA).not.toHaveBeenCalled();

      emit("agent:archived", { agent_id: "agent-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(fnA).toHaveBeenCalledTimes(1);

      emit("agent:restored", { agent_id: "agent-1" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(fnA).toHaveBeenCalledTimes(2);
    } finally {
      unsubA();
    }
  });

  it("refreshes open comment trigger previews when a runtime teardown unbinds an agent, but not on ordinary agent:status", async () => {
    const { emit } = mountRealtime();
    const keyX = [...issueKeys.commentTriggerPreview("issue-x"), "sig-x"] as const;
    const fnX = vi.fn(async () => ({ triggers: [] }));
    qc.setQueryData(keyX, { triggers: [] });
    const unsubX = new QueryObserver(qc, { queryKey: keyX, queryFn: fnX }).subscribe(() => {});

    try {
      // The teardown cancels the agent's task on another issue: X is untouched.
      emit("task:cancelled", { task_id: "t-y", agent_id: "agent-1", issue_id: "issue-y" });
      // Ordinary status flips, and payloads without runtime_bound, do not refresh.
      emit("agent:status", { agent: { id: "agent-1", status: "idle", runtime_bound: true } });
      emit("agent:status", { agent: { id: "agent-1", status: "working" } });
      emit("agent:status", { agent_id: "agent-1", status: "idle" });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS + 200);
      expect(fnX).not.toHaveBeenCalled();

      emit("agent:status", { agent: { id: "agent-1", status: "idle", runtime_bound: false } });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      expect(fnX).toHaveBeenCalledTimes(1);
    } finally {
      unsubX();
    }
  });
});
