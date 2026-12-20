import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { isCoarsePointer, isMobileViewport, useIsCoarsePointer } from "./use-mobile";

const originalMatchMedia = window.matchMedia;
const originalInnerWidth = window.innerWidth;

function mockMatchMedia(initialCoarse: boolean) {
  let coarse = initialCoarse;
  const listeners = new Set<(e: MediaQueryListEvent) => void>();

  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => {
      const isCoarseQuery = query === "(pointer: coarse)";
      return {
        get matches() {
          return isCoarseQuery ? coarse : false;
        },
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: (_type: string, listener: EventListenerOrEventListenerObject) => {
          if (isCoarseQuery && typeof listener === "function") {
            listeners.add(listener as (e: MediaQueryListEvent) => void);
          }
        },
        removeEventListener: (_type: string, listener: EventListenerOrEventListenerObject) => {
          if (isCoarseQuery && typeof listener === "function") {
            listeners.delete(listener as (e: MediaQueryListEvent) => void);
          }
        },
        dispatchEvent: () => false,
      } as MediaQueryList;
    },
  });

  return {
    setCoarse(next: boolean) {
      coarse = next;
      const event = { matches: next, media: "(pointer: coarse)" } as MediaQueryListEvent;
      for (const listener of listeners) listener(event);
    },
  };
}

afterEach(() => {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    writable: true,
    value: originalInnerWidth,
  });
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: originalMatchMedia,
  });
});

describe("isMobileViewport", () => {
  it("matches the 768px breakpoint", () => {
    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 767 });
    expect(isMobileViewport()).toBe(true);

    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 768 });
    expect(isMobileViewport()).toBe(false);
  });
});

describe("isCoarsePointer / useIsCoarsePointer", () => {
  it("returns false when matchMedia is unavailable", () => {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: undefined,
    });
    expect(isCoarsePointer()).toBe(false);
    const { result } = renderHook(() => useIsCoarsePointer());
    expect(result.current).toBe(false);
  });

  it("reads the current (pointer: coarse) media query and reacts to changes", () => {
    const media = mockMatchMedia(false);
    expect(isCoarsePointer()).toBe(false);

    const { result } = renderHook(() => useIsCoarsePointer());
    expect(result.current).toBe(false);

    act(() => media.setCoarse(true));
    expect(isCoarsePointer()).toBe(true);
    expect(result.current).toBe(true);

    act(() => media.setCoarse(false));
    expect(result.current).toBe(false);
  });
});
