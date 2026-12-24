import { fireEvent, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatMessage } from "@multica/core/types";
import { UNREAD_HOLD_MS, useHoldForUnread, useUnreadLanding, useUnreadOnOpen } from "./use-unread-landing";

const reply = (id: string) => ({ id, role: "assistant" }) as ChatMessage;

describe("useUnreadOnOpen", () => {
  const setup = (sessionId: string | null, count: number | null) =>
    renderHook(({ sessionId, count }) => useUnreadOnOpen(sessionId, count), { initialProps: { sessionId, count } });

  it("keeps the count from opening after the session is marked read", () => {
    const { result, rerender } = setup("a", 3);
    rerender({ sessionId: "a", count: 0 });
    expect(result.current).toBe(3);
  });

  it("ignores replies that arrive while the session is open", () => {
    const { result, rerender } = setup("a", 0);
    rerender({ sessionId: "a", count: 1 });
    expect(result.current).toBe(0);
  });

  it("waits for the session list, then takes its first answer", () => {
    const { result, rerender } = setup("a", null);
    expect(result.current).toBeNull();
    rerender({ sessionId: "a", count: 2 });
    rerender({ sessionId: "a", count: 0 });
    expect(result.current).toBe(2);
  });

  it("counts again for another session and for a reopened one", () => {
    const { result, rerender } = setup("a", 3);
    rerender({ sessionId: "b", count: 1 });
    expect(result.current).toBe(1);
    rerender({ sessionId: null as never, count: 0 });
    rerender({ sessionId: "b", count: 4 });
    expect(result.current).toBe(4);
  });
});

describe("useHoldForUnread", () => {
  const base = {
    sessionId: "a", unreadOnOpen: 2 as number | null, messages: [reply("1"), reply("2")],
    isFetching: false, hasOlder: false, olderFailed: false, fetchOlder: vi.fn(),
  };
  const setup = (props: Partial<typeof base>) =>
    renderHook((p: typeof base) => useHoldForUnread(p), { initialProps: { ...base, fetchOlder: vi.fn(), ...props } });

  it("holds while cached messages refresh, but never once the chat has shown", () => {
    const { result, rerender } = setup({ isFetching: true });
    expect(result.current).toBe(true);
    rerender(base);
    expect(result.current).toBe(false);
    rerender({ ...base, isFetching: true });
    expect(result.current).toBe(false);
  });

  it("holds again for a chat reopened after another one that never showed", () => {
    const { result, rerender } = setup({ isFetching: false });
    rerender({ ...base, sessionId: "b", isFetching: true });
    expect(result.current).toBe(true);
    rerender({ ...base, isFetching: true });
    expect(result.current).toBe(true);
  });

  it("does not delay a chat without unread replies", () => {
    expect(setup({ unreadOnOpen: 0, isFetching: true }).result.current).toBe(false);
  });

  it("loads older pages until the first unread reply is there, and gives up on failure", () => {
    const fetchOlder = vi.fn();
    const props = { ...base, unreadOnOpen: 5, hasOlder: true, fetchOlder };
    const { result, rerender } = setup(props);
    expect(result.current).toBe(true);
    expect(fetchOlder).toHaveBeenCalledTimes(1);
    rerender({ ...props, isFetching: true });
    rerender({ ...props, messages: [...base.messages, reply("3")] });
    expect(fetchOlder).toHaveBeenCalledTimes(2);
    rerender({ ...props, olderFailed: true });
    expect(result.current).toBe(false);
  });
});

describe("useUnreadLanding", () => {
  let scroller: HTMLElement;
  let metrics: { scrollTop: number; scrollHeight: number; clientHeight: number };
  const engage = vi.fn();

  beforeEach(() => {
    vi.useFakeTimers();
    engage.mockClear();
    metrics = { scrollTop: 100, scrollHeight: 5000, clientHeight: 600 };
    scroller = document.createElement("div");
    for (const key of ["scrollTop", "scrollHeight", "clientHeight"] as const) {
      Object.defineProperty(scroller, key, { get: () => metrics[key] });
    }
    document.body.append(scroller);
  });
  afterEach(() => {
    scroller.remove();
    vi.useRealTimers();
  });

  const setup = () => {
    let latched = false;
    const view = renderHook(
      ({ align, enabled }) => useUnreadLanding(scroller, { enabled, align, isLatched: () => latched, engage }),
      { initialProps: { align: vi.fn(), enabled: true } },
    );
    return { ...view, latch: () => { latched = true; } };
  };

  it("does not come back after the reader takes over, whatever arrives next", () => {
    const { rerender } = setup();
    vi.advanceTimersByTime(200);
    fireEvent.wheel(scroller);
    const align = vi.fn();
    rerender({ align, enabled: true });
    rerender({ align, enabled: false });
    rerender({ align, enabled: true });
    vi.advanceTimersByTime(UNREAD_HOLD_MS * 2);
    expect(align).not.toHaveBeenCalled();
  });

  it("uses the newest align without extending the deadline", () => {
    const { rerender } = setup();
    vi.advanceTimersByTime(UNREAD_HOLD_MS - 200);
    const align = vi.fn();
    rerender({ align, enabled: true });
    vi.advanceTimersByTime(150);
    expect(align).toHaveBeenCalled();
    vi.advanceTimersByTime(100);
    align.mockClear();
    vi.advanceTimersByTime(UNREAD_HOLD_MS);
    expect(align).not.toHaveBeenCalled();
  });

  it("stops for good once the list follows the live end", () => {
    const { rerender, latch } = setup();
    latch();
    vi.advanceTimersByTime(50);
    const align = vi.fn();
    rerender({ align, enabled: true });
    vi.advanceTimersByTime(UNREAD_HOLD_MS);
    expect(align).not.toHaveBeenCalled();
    expect(engage).not.toHaveBeenCalled();
  });

  it("resumes following only for a reader resting at the end", () => {
    setup();
    vi.advanceTimersByTime(UNREAD_HOLD_MS);
    expect(engage).not.toHaveBeenCalled();
    metrics = { scrollTop: 0, scrollHeight: 600, clientHeight: 600 };
    setup();
    fireEvent.pointerDown(scroller);
    vi.advanceTimersByTime(UNREAD_HOLD_MS);
    expect(engage).toHaveBeenCalledTimes(1);
  });
});
