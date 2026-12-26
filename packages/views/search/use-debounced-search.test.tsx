import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const index = vi.hoisted(() => ({
  isLocalSearchReady: vi.fn(() => true),
  searchIssues: vi.fn(),
  searchProjects: vi.fn(),
  searchDocs: vi.fn(),
  searchChats: vi.fn(),
}));
const workspace = vi.hoisted(() => ({ current: { id: "w1", issue_prefix: "MUL" } as { id: string; issue_prefix: string } }));
vi.mock("@multica/core/search-index", () => index);
vi.mock("@multica/core/paths", () => ({ useCurrentWorkspace: () => workspace.current }));

import { useDocSearch } from "./use-doc-search";
import { useChatSearch } from "./use-chat-search";
import { SEARCH_DEBOUNCE_MS } from "./use-debounced-search";
import { useServerSearch } from "./use-server-search";

const issue = { id: "i1", identifier: "MUL-1", title: "Rotate keys" };

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  workspace.current = { id: "w1", issue_prefix: "MUL" };
  index.isLocalSearchReady.mockReturnValue(true);
  index.searchIssues.mockResolvedValue({ issues: [issue], total: 1 });
  index.searchProjects.mockResolvedValue({ projects: [], total: 0 });
});
afterEach(() => vi.useRealTimers());

describe("palette content search", () => {
  it("debounces chat requests and ignores a superseded response even if it arrives last", async () => {
    const previous = Promise.withResolvers<{ chats: { id: string }[] }>();
    index.searchChats.mockReturnValueOnce(previous.promise).mockResolvedValueOnce({ chats: [{ id: "new" }] });
    const { result, rerender } = renderHook((q) => useChatSearch(q, true), { initialProps: "a" });
    rerender("alpha");
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    expect(index.searchChats).toHaveBeenCalledTimes(1);
    const [params] = index.searchChats.mock.calls[0]!;
    expect(params).toMatchObject({ q: "alpha", limit: 10 });
    rerender("beta");
    expect(params.signal.aborted).toBe(true);
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    await act(async () => previous.resolve({ chats: [{ id: "old" }] }));
    expect(result.current).toEqual({ query: "beta", chats: [{ id: "new" }] });
  });

  it("returns the same object until its own results change", async () => {
    index.searchChats.mockResolvedValue({ chats: [{ id: "c1" }] });
    const { result, rerender } = renderHook((q) => useChatSearch(q, true), { initialProps: "" });
    const empty = result.current;
    rerender("  ");
    expect(result.current).toBe(empty);
    rerender("a");
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    const hits = result.current;
    // A re-render that changes nothing, then one that keeps these hits while
    // the next query is still debouncing.
    rerender("a");
    expect(result.current).toBe(hits);
    rerender("al");
    expect(result.current).toBe(hits);
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    expect(result.current).not.toBe(hits);
    expect(result.current).toEqual({ query: "al", chats: [{ id: "c1" }] });
  });

  it("drops the previous workspace's hits on switch and ignores its request that lands late", async () => {
    const late = Promise.withResolvers<{ chats: { id: string }[] }>();
    index.searchChats
      .mockResolvedValueOnce({ chats: [{ id: "w1 hit" }] })
      .mockReturnValueOnce(late.promise)
      .mockResolvedValueOnce({ chats: [{ id: "w2 hit" }] });
    const { result, rerender } = renderHook((q) => useChatSearch(q, true), { initialProps: "a" });
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    expect(result.current).toEqual({ query: "a", chats: [{ id: "w1 hit" }] });
    rerender("ab");
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    const [inFlight] = index.searchChats.mock.calls[1]!;
    expect(inFlight).toMatchObject({ q: "ab" });

    workspace.current = { id: "w2", issue_prefix: "MUL" };
    rerender("ab");
    expect(inFlight.signal.aborted).toBe(true);
    expect(result.current).toEqual({ query: "", chats: [] });
    await act(() => vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS));
    await act(async () => late.resolve({ chats: [{ id: "w1 late" }] }));
    expect(result.current).toEqual({ query: "ab", chats: [{ id: "w2 hit" }] });
  });

  it("shows local issue results without waiting for a doc search that never returns", async () => {
    index.searchDocs.mockReturnValue(new Promise(() => {}));
    const { result } = renderHook(({ q }) => ({ server: useServerSearch(q, { projects: true }), docs: useDocSearch(q, true) }), {
      initialProps: { q: "rot" },
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS + 50);
    });
    expect(result.current.server.results).toMatchObject({ query: "rot", issues: [issue] });
    expect(result.current.server.stale).toBe(false);
    expect(result.current.docs.docs).toEqual([]);
  });

  it("sends one doc request for a burst of keystrokes, for the final query", async () => {
    index.searchDocs.mockResolvedValue({ docs: [{ id: "d1", title: "Runbook" }] });
    const { result, rerender } = renderHook(({ q }) => useDocSearch(q, true), { initialProps: { q: "r" } });
    for (const q of ["ro", "rot", "rota"]) {
      rerender({ q });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(50);
      });
    }
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
    });
    expect(index.searchDocs).toHaveBeenCalledTimes(1);
    expect(index.searchDocs).toHaveBeenCalledWith(expect.objectContaining({ q: "rota", limit: 10 }));
    expect(result.current).toEqual({ query: "rota", docs: [{ id: "d1", title: "Runbook" }] });
  });

  it("does not search docs in a scoped search", async () => {
    renderHook(() => useDocSearch("rota", false));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS * 2);
    });
    expect(index.searchDocs).not.toHaveBeenCalled();
  });
});
