/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ApiError, setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import {
  undoArchiveChatBatch,
  useArchiveAllChatSessions,
  useArchiveAllReadChatSessions,
  useBatchUnarchiveChatSessions,
  useConsumeChatDraftRestore,
  useCreateChatSession,
  useMarkAllChatSessionsRead,
  useSetChatSessionArchived,
  useSetChatSessionProject,
} from "./mutations";
import { chatKeys, chatSessionsOptions } from "./queries";
import type { ChatSession } from "../types";

const workspace = vi.hoisted(() => ({ id: "ws-1" }));
vi.mock("../hooks", () => ({
  useWorkspaceId: () => workspace.id,
}));

const WS_ID = "ws-1";

function makeSession(overrides: Partial<ChatSession> = {}): ChatSession {
  return {
    id: "s1",
    workspace_id: WS_ID,
    agent_id: "agent-1",
    creator_id: "user-1",
    title: "Session 1",
    status: "active",
    has_unread: true,
    unread_count: 2,
    created_at: "2026-07-10T00:00:00Z",
    updated_at: "2026-07-10T00:00:00Z",
    ...overrides,
  };
}

function createWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("useMarkAllChatSessionsRead", () => {
  let qc: QueryClient;
  let markAllChatSessionsRead: ReturnType<
    typeof vi.fn<() => Promise<{ count: number; ids: string[] }>>
  >;
  let markChatSessionRead: ReturnType<typeof vi.fn<(id: string) => Promise<void>>>;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    markAllChatSessionsRead = vi.fn();
    markChatSessionRead = vi.fn();
    setApiInstance({
      markAllChatSessionsRead,
      markChatSessionRead,
    } as unknown as ApiClient);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("calls the atomic batch endpoint and zeroes unread optimistically", async () => {
    markAllChatSessionsRead.mockResolvedValue({ count: 2, ids: ["s1", "s2"] });
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "s1", unread_count: 3 }),
      makeSession({ id: "s2", unread_count: 4 }),
      makeSession({ id: "s3", unread_count: 0, has_unread: false }),
    ]);

    const { result } = renderHook(() => useMarkAllChatSessionsRead(), {
      wrapper: createWrapper(qc),
    });
    await act(async () => {
      await result.current.mutateAsync(["s1", "s2"]);
    });

    expect(markAllChatSessionsRead).toHaveBeenCalledTimes(1);
    expect(markChatSessionRead).not.toHaveBeenCalled();
    const rows = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!;
    expect(rows.map((s) => s.unread_count)).toEqual([0, 0, 0]);
    expect(rows.every((s) => !s.has_unread)).toBe(true);
  });

  it("falls back to per-session reads on 404/405 and restores only failed rows", async () => {
    markAllChatSessionsRead.mockRejectedValue(
      new ApiError("Not Found", 404, "Not Found"),
    );
    markChatSessionRead.mockImplementation(async (id) => {
      if (id === "s1") throw new Error("boom");
    });
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "s1", unread_count: 2 }),
      makeSession({ id: "s2", unread_count: 5 }),
    ]);

    const { result } = renderHook(() => useMarkAllChatSessionsRead(), {
      wrapper: createWrapper(qc),
    });
    await act(async () => {
      await expect(result.current.mutateAsync(["s1", "s2"])).rejects.toThrow();
    });

    expect(markAllChatSessionsRead).toHaveBeenCalledTimes(1);
    expect(markChatSessionRead).toHaveBeenCalledTimes(2);
    const rows = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!;
    expect(rows.map((s) => [s.id, s.unread_count, s.has_unread])).toEqual([
      ["s1", 2, true],
      ["s2", 0, false],
    ]);
  });

  it("keeps unread when both batch read and refetch fail", async () => {
    const listChatSessions = vi.fn().mockRejectedValue(new Error("offline"));
    markAllChatSessionsRead.mockRejectedValue(new Error("offline"));
    setApiInstance({
      listChatSessions,
      markAllChatSessionsRead,
      markChatSessionRead,
    } as unknown as ApiClient);
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "s1", unread_count: 2 }),
    ]);

    const { result } = renderHook(
      () => {
        useQuery(chatSessionsOptions(WS_ID));
        return useMarkAllChatSessionsRead();
      },
      { wrapper: createWrapper(qc) },
    );
    await act(async () => {
      await expect(result.current.mutateAsync(["s1"])).rejects.toThrow();
    });
    await waitFor(() => {
      expect(listChatSessions).toHaveBeenCalled();
      expect(qc.isFetching()).toBe(0);
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.unread_count).toBe(2);
    expect(row.has_unread).toBe(true);
  });
});

describe("useSetChatSessionArchived", () => {
  let qc: QueryClient;
  let setChatSessionArchived: ReturnType<
    typeof vi.fn<(id: string, archived: boolean) => Promise<ChatSession>>
  >;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    setChatSessionArchived = vi.fn();
    setApiInstance({ setChatSessionArchived } as unknown as ApiClient);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  // MUL-4360: archiving must zero the row's unread locally so no badge (FAB,
  // sidebar Chat tab, chat-window header) keeps counting a just-archived
  // session in the frame before the refetch lands. Mirrors the backend, which
  // forces unread to 0 for archived rows in ListAllChatSessionsByCreator.
  it("optimistically zeroes unread when archiving", async () => {
    setChatSessionArchived.mockResolvedValue(
      makeSession({ status: "archived" }),
    );
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [makeSession()]);

    const { result } = renderHook(() => useSetChatSessionArchived(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ sessionId: "s1", archived: true });
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.status).toBe("archived");
    expect(row.unread_count).toBe(0);
    expect(row.has_unread).toBe(false);
    expect(row.archived_unread_count).toBe(2);
  });

  // Unarchive must NOT fabricate an unread count — the true state comes back
  // from the server refetch (last_read_at is untouched), so the optimistic
  // patch leaves the row's unread fields as-is.
  it("does not resurrect unread when unarchiving", async () => {
    setChatSessionArchived.mockResolvedValue(makeSession({ status: "active" }));
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ status: "archived", has_unread: false, unread_count: 0 }),
    ]);

    const { result } = renderHook(() => useSetChatSessionArchived(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ sessionId: "s1", archived: false });
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.status).toBe("active");
    expect(row.unread_count).toBe(0);
    expect(row.has_unread).toBe(false);
  });

  // On failure the optimistic patch (status + zeroed unread) rolls back whole.
  it("rolls back the unread patch when the request fails", async () => {
    setChatSessionArchived.mockRejectedValue(new Error("boom"));
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [makeSession()]);

    const { result } = renderHook(() => useSetChatSessionArchived(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await expect(
        result.current.mutateAsync({ sessionId: "s1", archived: true }),
      ).rejects.toThrow("boom");
    });

    const row = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!;
    expect(row.status).toBe("active");
    expect(row.unread_count).toBe(2);
    expect(row.has_unread).toBe(true);
  });
});

describe("useSetChatSessionProject", () => {
  let qc: QueryClient;
  let updateChatSession: ReturnType<
    typeof vi.fn<
      (
        id: string,
        data: { title: string } | { project_id: string | null },
      ) => Promise<ChatSession>
    >
  >;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    updateChatSession = vi.fn();
    setApiInstance({ updateChatSession } as unknown as ApiClient);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("optimistically removes the project from the existing session", async () => {
    updateChatSession.mockResolvedValue(makeSession({ project_id: null }));
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ project_id: "project-1" }),
    ]);

    const { result } = renderHook(() => useSetChatSessionProject(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ sessionId: "s1", projectId: null });
    });

    expect(updateChatSession).toHaveBeenCalledWith("s1", { project_id: null });
    expect(qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!.project_id).toBeNull();
  });

  it("rolls the project back when the update fails", async () => {
    updateChatSession.mockRejectedValue(new Error("boom"));
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ project_id: "project-1" }),
    ]);

    const { result } = renderHook(() => useSetChatSessionProject(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await expect(
        result.current.mutateAsync({ sessionId: "s1", projectId: null }),
      ).rejects.toThrow("boom");
    });

    expect(
      qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))![0]!.project_id,
    ).toBe("project-1");
  });
});

// The consume DELETE is the last step of a durable draft restore (#5219), and
// mutations are `retry: false` app-wide — a single dropped request would leave
// the row behind, to be re-offered later. The endpoint is idempotent, so this
// one retries instead of giving up on the first failure.
describe("useConsumeChatDraftRestore", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient();
  });

  afterEach(() => {
    vi.useRealTimers();
    qc.clear();
    vi.restoreAllMocks();
  });

  it("retries a lost consume until the server acknowledges it", async () => {
    const consumeChatDraftRestore = vi
      .fn<(sessionId: string, restoreId: string) => Promise<void>>()
      .mockRejectedValueOnce(new Error("network"))
      .mockResolvedValueOnce(undefined);
    setApiInstance({ consumeChatDraftRestore } as unknown as ApiClient);

    const onSuccess = vi.fn();
    const { result } = renderHook(() => useConsumeChatDraftRestore(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ sessionId: "s1", restoreId: "r1" }, { onSuccess });
    });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    expect(consumeChatDraftRestore).toHaveBeenCalledTimes(2);
    expect(onSuccess).toHaveBeenCalledTimes(1);
  });

  it("drops the row from the cache immediately so it is not re-offered", async () => {
    const consumeChatDraftRestore = vi.fn().mockResolvedValue(undefined);
    setApiInstance({ consumeChatDraftRestore } as unknown as ApiClient);
    qc.setQueryData(chatKeys.draftRestores("s1"), {
      restores: [
        { id: "r1", chat_session_id: "s1", content: "keep me" },
        { id: "r2", chat_session_id: "s1", content: "other" },
      ],
    });

    const { result } = renderHook(() => useConsumeChatDraftRestore(), {
      wrapper: createWrapper(qc),
    });
    act(() => {
      result.current.mutate({ sessionId: "s1", restoreId: "r1" });
    });

    const cached = qc.getQueryData(chatKeys.draftRestores("s1")) as {
      restores: { id: string }[];
    };
    expect(cached.restores.map((r) => r.id)).toEqual(["r2"]);
  });

  it("cancels in-flight draft-restores refetches and prunes the row again on success", async () => {
    const cancelSpy = vi.spyOn(qc, "cancelQueries");
    let resolveConsume!: () => void;
    const consumeChatDraftRestore = vi.fn(
      () => new Promise<void>((resolve) => { resolveConsume = resolve; }),
    );
    setApiInstance({ consumeChatDraftRestore } as unknown as ApiClient);
    qc.setQueryData(chatKeys.draftRestores("s1"), {
      restores: [{ id: "r1", chat_session_id: "s1", content: "queued edit" }],
    });

    const { result } = renderHook(() => useConsumeChatDraftRestore(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      result.current.mutate({ sessionId: "s1", restoreId: "r1" });
      await Promise.resolve();
    });

    expect(cancelSpy).toHaveBeenCalledWith({ queryKey: chatKeys.draftRestores("s1") });

    // Even if a stale cache write puts r1 back mid-flight, onSuccess prunes it
    // before the caller forgets appliedDraftRestoreIds.
    qc.setQueryData(chatKeys.draftRestores("s1"), {
      restores: [{ id: "r1", chat_session_id: "s1", content: "queued edit" }],
    });

    await act(async () => {
      resolveConsume();
    });

    const cached = qc.getQueryData(chatKeys.draftRestores("s1")) as {
      restores: { id: string }[];
    };
    expect(cached.restores).toEqual([]);
  });
});

// Desktop's floating chat keeps its controller mounted across a workspace
// switch, and a pending mutation adopts the options of later renders. The
// create — and the list refresh after it — must stay in the workspace the send
// started in.
describe("useCreateChatSession", () => {
  let qc: QueryClient;
  let createChatSession: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    workspace.id = "ws-1";
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    createChatSession = vi.fn();
    setApiInstance({ createChatSession } as unknown as ApiClient);
  });

  afterEach(() => {
    workspace.id = "ws-1";
    qc.clear();
    vi.restoreAllMocks();
  });

  it("keeps an in-flight create in the workspace it started in", async () => {
    let finish!: (session: ChatSession) => void;
    createChatSession.mockImplementation(
      () => new Promise<ChatSession>((resolve) => { finish = resolve; }),
    );
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result, rerender } = renderHook(() => useCreateChatSession(), {
      wrapper: createWrapper(qc),
    });

    let created!: Promise<ChatSession>;
    act(() => {
      created = result.current.mutateAsync({ workspaceId: "ws-1", agent_id: "agent-1" });
    });
    workspace.id = "ws-2";
    rerender();
    await waitFor(() => expect(createChatSession).toHaveBeenCalled());
    await act(async () => {
      finish(makeSession({ id: "new-session", has_unread: false, unread_count: 0 }));
      await created;
    });

    expect(createChatSession).toHaveBeenCalledWith(
      { agent_id: "agent-1" },
      { workspaceId: "ws-1" },
    );
    expect(invalidate).toHaveBeenCalledWith({ queryKey: chatKeys.sessions("ws-1") });
    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: chatKeys.sessions("ws-2") });
  });
});

describe("bulk archive and batch unarchive mutations", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("archiveAll optimistically skips protected sessions and reconciles server IDs", async () => {
    const archiveAllChatSessions = vi.fn().mockResolvedValue({
      count: 1,
      ids: ["eligible-1"],
    });
    setApiInstance({ archiveAllChatSessions } as unknown as ApiClient);
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "eligible-1", unread_count: 2, has_unread: true }),
      makeSession({ id: "eligible-2", unread_count: 0, has_unread: false }),
      makeSession({ id: "pinned-1", pinned: true, unread_count: 0, has_unread: false }),
      makeSession({ id: "running-1", unread_count: 0, has_unread: false }),
      makeSession({
        id: "bound-1",
        is_current_channel_route: true,
        unread_count: 0,
        has_unread: false,
      }),
    ]);

    const { result } = renderHook(() => useArchiveAllChatSessions(), {
      wrapper: createWrapper(qc),
    });
    let response: { count: number; ids: string[] } | undefined;
    await act(async () => {
      response = await result.current.mutateAsync({
        runningSessionIds: new Set(["running-1"]),
      });
    });

    expect(response).toEqual({ count: 1, ids: ["eligible-1"] });
    const rows = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!;
    const byId = new Map(rows.map((s) => [s.id, s]));
    expect(byId.get("eligible-1")?.status).toBe("archived");
    expect(byId.get("eligible-1")?.unread_count).toBe(0);
    expect(byId.get("eligible-1")?.archived_unread_count).toBe(2);
    // Server did not include eligible-2 (simulated race -> reverted to active).
    expect(byId.get("eligible-2")?.status).toBe("active");
    expect(byId.get("pinned-1")?.status).toBe("active");
    expect(byId.get("running-1")?.status).toBe("active");
    expect(byId.get("bound-1")?.status).toBe("active");
  });

  it("archiveAllRead archives only read non-protected sessions and rolls back on failure", async () => {
    const archiveAllReadChatSessions = vi.fn().mockRejectedValue(new Error("server down"));
    setApiInstance({ archiveAllReadChatSessions } as unknown as ApiClient);
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "read-1", unread_count: 0, has_unread: false }),
      makeSession({ id: "unread-1", unread_count: 3, has_unread: true }),
    ]);

    const { result } = renderHook(() => useArchiveAllReadChatSessions(), {
      wrapper: createWrapper(qc),
    });
    await act(async () => {
      await expect(result.current.mutateAsync(undefined)).rejects.toThrow("server down");
    });

    const rows = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!;
    expect(rows.map((s) => [s.id, s.status, s.unread_count])).toEqual([
      ["read-1", "active", 0],
      ["unread-1", "active", 3],
    ]);
  });

  it("undoArchiveChatBatch and useBatchUnarchiveChatSessions restore active status", async () => {
    const batchUnarchiveChatSessions = vi.fn().mockResolvedValue({
      count: 2,
      ids: ["s1", "s2"],
    });
    setApiInstance({ batchUnarchiveChatSessions } as unknown as ApiClient);
    qc.setQueryData<ChatSession[]>(chatKeys.sessions(WS_ID), [
      makeSession({ id: "s1", status: "archived", unread_count: 0, has_unread: false }),
      makeSession({ id: "s2", status: "archived", unread_count: 0, has_unread: false }),
      makeSession({ id: "s3", status: "archived", unread_count: 0, has_unread: false }),
    ]);

    const res = await undoArchiveChatBatch(qc, WS_ID, ["s1", "s2"]);
    expect(res).toEqual({ count: 2, ids: ["s1", "s2"] });
    expect(batchUnarchiveChatSessions).toHaveBeenCalledWith(["s1", "s2"]);
    const rows = qc.getQueryData<ChatSession[]>(chatKeys.sessions(WS_ID))!;
    expect(rows.map((s) => [s.id, s.status])).toEqual([
      ["s1", "active"],
      ["s2", "active"],
      ["s3", "archived"],
    ]);

    const { result } = renderHook(() => useBatchUnarchiveChatSessions(), {
      wrapper: createWrapper(qc),
    });
    await act(async () => {
      await result.current.mutateAsync(["s3"]);
    });
    expect(batchUnarchiveChatSessions).toHaveBeenCalledWith(["s3"]);
  });
});
