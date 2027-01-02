// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { readNavPreviewStyle, useNavPreviewStore, useNavPreviewStyle } from "./nav-preview";

const open = (search: string) => window.history.replaceState(null, "", `/acme/issues${search}`);

describe("navigation preview style", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
    window.localStorage.clear();
    open("");
  });

  it("opens the linked style, then keeps it for the session", () => {
    expect(readNavPreviewStyle()).toBeNull();
    open("?nav=b");
    expect(readNavPreviewStyle()).toBe("b");
    open("");
    expect(readNavPreviewStyle()).toBe("b");
    open("?nav=unknown");
    expect(readNavPreviewStyle()).toBe("b");
  });

  it("switches without leaving a lasting preference, and stays off where a build does not opt in", () => {
    const on = renderHook(() => useNavPreviewStyle("1"));
    const off = renderHook(() => useNavPreviewStyle(undefined));
    const startsOnB = renderHook(() => useNavPreviewStyle("b"));
    expect([on.result.current, startsOnB.result.current]).toEqual(["fused", "b"]);
    act(() => useNavPreviewStore.getState().setStyle("g"));
    expect(startsOnB.result.current).toBe("g");
    act(() => useNavPreviewStore.getState().setStyle("b"));
    expect(on.result.current).toBe("b");
    expect(off.result.current).toBeNull();
    expect(readNavPreviewStyle()).toBe("b");
    expect(window.localStorage).toHaveLength(0);
  });
});
