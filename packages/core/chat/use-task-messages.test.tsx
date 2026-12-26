// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { WSContext, type WSContextValue } from "../realtime/context";
import type { TaskMessagePayload } from "../types/events";
import { chatKeys, TASK_MESSAGES_SETTLE_MS, taskMessagesOptions, useTaskMessages } from "./queries";

vi.mock("../api", () => ({ api: { listTaskMessages: vi.fn() } }));
afterEach(() => { cleanup(); vi.clearAllMocks(); focusManager.setFocused(undefined); });
const id = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";
const msg = (seq: number): TaskMessagePayload => ({ task_id: id, issue_id: "issue", type: "text", content: `part${seq}`, seq });
const liveRun = { id, completed_at: null };
const endedRun = { id, completed_at: "2026-09-07T00:01:00Z" };
const refocusWindow = () => act(async () => { focusManager.setFocused(false); focusManager.setFocused(true); });

describe("useTaskMessages", () => {
  it("completes an ended run's log when opened, then reuses it until invalidated", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    // Written while the run was live, so its tail may be missing.
    client.setQueryData(chatKeys.taskMessages(id), [msg(1)], { updatedAt: Date.parse(endedRun.completed_at) });
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2)]);
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const open = (enabled: boolean) => renderHook(({ enabled }) => useTaskMessages(endedRun, false, enabled), {
      wrapper, initialProps: { enabled },
    });
    const { result, rerender, unmount } = open(false);
    expect(api.listTaskMessages).not.toHaveBeenCalled();
    rerender({ enabled: true });
    await waitFor(() => expect(result.current.data).toHaveLength(2));
    expect(api.listTaskMessages).toHaveBeenCalledTimes(1);

    rerender({ enabled: false });
    rerender({ enabled: true });
    await refocusWindow();
    unmount();
    const reopened = open(true);
    await refocusWindow();
    expect(reopened.result.current.data).toHaveLength(2);
    expect(api.listTaskMessages).toHaveBeenCalledTimes(1);

    // A reconnect invalidates every timeline; a collapsed one waits to be opened.
    reopened.rerender({ enabled: false });
    await act(async () => { await client.invalidateQueries({ queryKey: chatKeys.taskMessagesAll() }); });
    expect(api.listTaskMessages).toHaveBeenCalledTimes(1);
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2), msg(3)]);
    reopened.rerender({ enabled: true });
    await waitFor(() => expect(reopened.result.current.data).toHaveLength(3));
    expect(api.listTaskMessages).toHaveBeenCalledTimes(2);
    client.clear();
  });

  it("recovers the tail of a run that ended while collapsed, including messages reported after it ended", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const endedAt = Date.now();
    const justEnded = { id, completed_at: new Date(endedAt).toISOString() };
    const clock = vi.spyOn(Date, "now");
    try {
      vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1)]);
      const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
      const { result, rerender } = renderHook(
        ({ live, enabled }) => useTaskMessages(live ? liveRun : justEnded, live, enabled),
        { wrapper, initialProps: { live: true, enabled: true } },
      );
      await waitFor(() => expect(result.current.data).toHaveLength(1));
      rerender({ live: false, enabled: false });
      expect(api.listTaskMessages).toHaveBeenCalledTimes(1);

      vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2)]);
      rerender({ live: false, enabled: true });
      await waitFor(() => expect(result.current.data).toHaveLength(2));

      // A cancelled run's daemon reports its last messages after the run ended.
      vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2), msg(3)]);
      clock.mockReturnValue(endedAt + TASK_MESSAGES_SETTLE_MS);
      await refocusWindow();
      await waitFor(() => expect(result.current.data).toHaveLength(3));
      expect(api.listTaskMessages).toHaveBeenCalledTimes(3);

      await refocusWindow();
      rerender({ live: false, enabled: false });
      rerender({ live: false, enabled: true });
      await act(async () => {});
      expect(api.listTaskMessages).toHaveBeenCalledTimes(3);
    } finally {
      clock.mockRestore();
      client.clear();
    }
  });

  it("refetches a live run on every mount and window focus", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1)]);
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const { unmount } = renderHook(() => useTaskMessages(liveRun, true), { wrapper });
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(api.listTaskMessages).toHaveBeenCalledTimes(1);
    await refocusWindow();
    expect(api.listTaskMessages).toHaveBeenCalledTimes(2);
    unmount();
    renderHook(() => useTaskMessages(liveRun, true), { wrapper });
    await waitFor(() => expect(api.listTaskMessages).toHaveBeenCalledTimes(3));
    client.clear();
  });

  it("backfills cached live data without dropping concurrent WS events and recovers the terminal tail", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryDefaults(chatKeys.taskMessages(id), { structuralSharing: taskMessagesOptions(id).structuralSharing });
    client.setQueryData(chatKeys.taskMessages(id), [msg(1)]);
    let resolve!: (messages: TaskMessagePayload[]) => void;
    vi.mocked(api.listTaskMessages).mockImplementationOnce(() => new Promise((done) => { resolve = done; }));
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const { result, rerender } = renderHook(({ live }) => { const query = useTaskMessages(live ? liveRun : endedRun, live); return { data: query.data }; }, { wrapper, initialProps: { live: true } });
    await waitFor(() => expect(api.listTaskMessages).toHaveBeenCalledTimes(1));
    act(() => client.setQueryData(chatKeys.taskMessages(id), [msg(1), msg(3)]));
    await act(async () => resolve([msg(1), msg(2)]));
    await waitFor(() => expect(result.current.data?.map((row) => row.seq)).toEqual([1, 2, 3]));
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2), msg(3), msg(4)]);
    rerender({ live: false });
    await waitFor(() => expect(result.current.data?.map((row) => row.seq)).toEqual([1, 2, 3, 4]));
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2), msg(3), msg(4), msg(5)]);
    await act(async () => { await client.invalidateQueries({ queryKey: chatKeys.taskMessagesAll() }); });
    await waitFor(() => expect(result.current.data).toHaveLength(5));
    client.clear();
  });

  it("subscribes to a live run and refetches each time the subscription is confirmed", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1)]);
    const acks = new Map<string, () => void>();
    const subscribeTask = vi.fn((taskId: string, onSubscribed: () => void) => {
      acks.set(taskId, onSubscribed);
      return () => { acks.delete(taskId); };
    });
    const ws = { subscribeTask } as unknown as WSContextValue;
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}><WSContext value={ws}>{children}</WSContext></QueryClientProvider>
    );
    const { result, rerender } = renderHook(({ live }) => useTaskMessages(live ? liveRun : endedRun, live), { wrapper, initialProps: { live: true } });
    await waitFor(() => expect(result.current.data).toHaveLength(1));
    expect(subscribeTask).toHaveBeenCalledTimes(1);
    expect(subscribeTask).toHaveBeenCalledWith(id, expect.any(Function));

    // A frame written before the subscription took effect was never sent here.
    vi.mocked(api.listTaskMessages).mockResolvedValue([msg(1), msg(2)]);
    act(() => acks.get(id)!());
    await waitFor(() => expect(result.current.data).toHaveLength(2));

    rerender({ live: false });
    expect(acks.has(id)).toBe(false);
    expect(subscribeTask).toHaveBeenCalledTimes(1);
    client.clear();
  });
});
