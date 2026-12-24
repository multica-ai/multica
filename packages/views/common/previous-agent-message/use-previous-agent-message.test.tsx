import { act, fireEvent, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { usePreviousAgentMessage, type AgentMessageSource } from "./use-previous-agent-message";

let frames = new Map<number, FrameRequestCallback>();
let nextFrameId = 1;
let now = 0;
let scroller: HTMLElement;
let top = 0;
/** Page offsets of the agent messages; `rendered` is what a virtual list has mounted. */
let offsets: Record<string, number>;
let rendered: Set<string>;
let elements: Record<string, HTMLElement>;

function run(count: number) {
  act(() => {
    for (let i = 0; i < count; i++) {
      now += 16;
      const due = [...frames.values()];
      frames.clear();
      for (const callback of due) callback(now);
    }
  });
}

const reveal = vi.fn();
const source: AgentMessageSource = {
  mounted: () => Object.keys(offsets).filter((k) => rendered.has(k)).map((key) => ({ key, element: elements[key]! })),
  find: (key) => (rendered.has(key) ? elements[key]! : null),
  earlier: () => {
    const key = Object.keys(offsets).findLast((k) => !rendered.has(k));
    return key ? { keys: [key], reveal: () => { reveal(key); rendered.add(key); } } : null;
  },
  topOffset: () => 10,
};

beforeEach(() => {
  frames = new Map();
  now = 0;
  top = 5000;
  reveal.mockClear();
  offsets = { a: 100, b: 1000, c: 2000, d: 3000 };
  rendered = new Set(["b", "c", "d"]);
  elements = Object.fromEntries(Object.keys(offsets).map((key) => {
    const el = document.createElement("div");
    el.getBoundingClientRect = () => ({ top: offsets[key]! - top }) as DOMRect;
    return [key, el];
  }));
  scroller = document.createElement("div");
  document.body.append(scroller);
  scroller.getBoundingClientRect = () => ({ top: 0 }) as DOMRect;
  Object.defineProperty(scroller, "scrollTop", { get: () => top, set: (v: number) => { top = Math.max(0, v); } });
  vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
    frames.set(nextFrameId, cb);
    return nextFrameId++;
  });
  vi.stubGlobal("cancelAnimationFrame", (id: number) => { frames.delete(id); });
  vi.spyOn(performance, "now").mockImplementation(() => now);
});

afterEach(() => {
  scroller.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("usePreviousAgentMessage", () => {
  const setup = () => {
    const view = renderHook(() => usePreviousAgentMessage(scroller, source));
    run(1);
    return view;
  };

  it("steps to each earlier message, rendering ones the list has not mounted", () => {
    const { result } = setup();
    for (const expected of [2990, 1990, 990, 90]) {
      expect(result.current.visible).toBe(true);
      act(() => result.current.jump());
      run(100);
      expect(Math.abs(top - expected)).toBeLessThanOrEqual(1);
    }
    expect(reveal).toHaveBeenCalledExactlyOnceWith("a");
    act(() => { scroller.dispatchEvent(new Event("scroll")); });
    run(1);
    expect(result.current.visible).toBe(false);
  });

  it("continues from the message it is heading for when pressed again", () => {
    const { result } = setup();
    act(() => result.current.jump());
    run(3);
    act(() => result.current.jump());
    run(100);
    expect(Math.abs(top - 1990)).toBeLessThanOrEqual(1);
  });

  it("follows its target when rows above it change height", () => {
    const { result } = setup();
    act(() => result.current.jump());
    run(5);
    offsets.d = 3400;
    run(100);
    expect(Math.abs(top - 3390)).toBeLessThanOrEqual(1);
  });

  it("stops as soon as the reader scrolls", () => {
    const { result } = setup();
    act(() => result.current.jump());
    run(3);
    fireEvent.wheel(scroller);
    const stopped = top;
    run(20);
    expect(top).toBe(stopped);
  });
});
