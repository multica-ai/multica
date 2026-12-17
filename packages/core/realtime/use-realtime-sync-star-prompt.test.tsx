/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { WSClient } from "../api/ws-client";
import { issueKeys } from "../issues/queries";
import { getCleanTaskCount, useStarPromptStore } from "../star-prompt";
import type { Issue } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

const authState = vi.hoisted(() => ({ user: { id: "user-b" } }));

vi.mock("../auth", () => ({
  useAuthStore: Object.assign(() => ({}), {
    getState: () => authState,
    subscribe: () => () => {},
    setState: () => {},
  }),
}));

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
  const handlers: Record<string, ((p: unknown) => void)[]> = {};
  const anyHandlers: ((msg: { type: string; payload: unknown }) => void)[] = [];
  const ws = {
    on: vi.fn((event: string, handler: (p: unknown) => void) => {
      handlers[event] ??= [];
      handlers[event].push(handler);
      return () => {};
    }),
    onAny: vi.fn((handler: (msg: { type: string; payload: unknown }) => void) => {
      anyHandlers.push(handler);
      return () => {};
    }),
    onReconnect: vi.fn(() => () => {}),
  } as unknown as WSClient;
  return {
    ws,
    emit(type: string, payload: unknown) {
      for (const h of handlers[type] ?? []) h(payload);
      for (const h of anyHandlers) h({ type, payload });
    },
  };
}

const stores = {
  authStore: Object.assign(() => ({}), {
    getState: () => authState,
    subscribe: () => () => {},
    setState: () => {},
    destroy: () => {},
  }),
} as unknown as RealtimeSyncStores;

describe("useRealtimeSync — star prompt ownership scoping", () => {
  let qc: QueryClient;

  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    authState.user = { id: "user-b" };
    useStarPromptStore.setState({ moment: null });
    window.localStorage.removeItem("multica.star_prompt.clean_tasks.user-b");
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    window.localStorage.removeItem("multica.star_prompt.clean_tasks.user-b");
  });

  it("ignores workspace-broadcast chat task:completed so bystander users are never credited", () => {
    const { ws, emit } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper });

    act(() => {
      emit("task:completed", {
        task_id: "t-a1",
        agent_id: "agent-1",
        issue_id: "",
        chat_session_id: "session-owned-by-a",
        status: "completed",
      });
      emit("task:completed", {
        task_id: "t-a2",
        agent_id: "agent-1",
        issue_id: "",
        chat_session_id: "session-owned-by-a",
        status: "completed",
      });
      emit("task:completed", {
        task_id: "t-a3",
        agent_id: "agent-1",
        issue_id: "",
        chat_session_id: "session-owned-by-a",
        status: "completed",
      });
    });

    expect(getCleanTaskCount("user-b")).toBe(0);
    expect(useStarPromptStore.getState().moment).toBeNull();
  });

  it("counts creator-private chat:done meaningful replies and skips no_response / onboarding_kickoff", () => {
    const { ws, emit } = createRecordingWs();
    renderHook(() => useRealtimeSync(ws, stores), { wrapper });

    act(() => {
      emit("chat:done", {
        chat_session_id: "my-session",
        task_id: "chat-t1",
        message_kind: "message",
        notification: { workspace_id: "ws-1", title: "Reply" },
      });
      emit("chat:done", {
        chat_session_id: "my-session",
        task_id: "chat-t2",
        message_kind: "no_response",
        notification: { workspace_id: "ws-1", title: "Reply" },
      });
      emit("chat:done", {
        chat_session_id: "my-session",
        task_id: "chat-t3",
        message_kind: "onboarding_kickoff",
        notification: { workspace_id: "ws-1", title: "Reply" },
      });
    });

    expect(getCleanTaskCount("user-b")).toBe(1);
    expect(useStarPromptStore.getState().moment).toMatchObject({
      wsId: "ws-1",
      source: "task_completed",
      taskId: "chat-t1",
      completedCount: 1,
    });
  });

  it("counts issue task:completed only when the current user owns/requested the issue, not a teammate's run on a shared agent", () => {
    const { ws, emit } = createRecordingWs();
    // user-b owns the shared agent, but issue-other belongs to user-a.
    qc.setQueryData(workspaceKeys.agents("ws-1"), [{ id: "shared-agent", owner_id: "user-b" }]);
    qc.setQueryData(issueKeys.detail("ws-1", "issue-other"), {
      id: "issue-other",
      creator_id: "user-a",
      requester_id: "user-a",
    } as Partial<Issue>);
    qc.setQueryData(issueKeys.detail("ws-1", "issue-mine"), {
      id: "issue-mine",
      creator_id: "user-b",
      requester_id: "user-b",
    } as Partial<Issue>);

    renderHook(() => useRealtimeSync(ws, stores), { wrapper });

    act(() => {
      emit("task:completed", {
        task_id: "t-other",
        agent_id: "shared-agent",
        issue_id: "issue-other",
        status: "completed",
      });
      emit("task:completed", {
        task_id: "t-mine",
        agent_id: "shared-agent",
        issue_id: "issue-mine",
        status: "completed",
      });
    });

    expect(getCleanTaskCount("user-b")).toBe(1);
    expect(useStarPromptStore.getState().moment).toMatchObject({
      wsId: "ws-1",
      source: "task_completed",
      issueId: "issue-mine",
      completedCount: 1,
    });
  });
});
