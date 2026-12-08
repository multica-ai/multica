// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import {
  applyTitleBarOverlay,
  parseTitleBarOverlayColors,
  windowTitleBarOptions,
} from "./title-bar-overlay";

describe("windowTitleBarOptions", () => {
  it("gives Windows an overlay as tall as the window's top chrome", () => {
    expect(windowTitleBarOptions(40, "win32")).toEqual({
      titleBarStyle: "hidden",
      titleBarOverlay: { color: "#00000000", symbolColor: "#ffffff", height: 40 },
    });
    expect(windowTitleBarOptions(48, "win32")).toMatchObject({
      titleBarOverlay: { height: 48 },
    });
  });

  it("leaves the strip behind the caption buttons transparent", () => {
    // An opaque strip paints over whatever the app draws under the buttons,
    // including a modal's shadow.
    expect(windowTitleBarOptions(40, "win32").titleBarOverlay).toMatchObject({
      color: "#00000000",
    });
  });

  it("keeps the macOS traffic lights centred on that row", () => {
    expect(windowTitleBarOptions(40, "darwin")).toEqual({
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 13 },
    });
    expect(windowTitleBarOptions(48, "darwin")).toEqual({
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 17 },
    });
  });

  it("leaves Linux on the platform default frame", () => {
    const options = windowTitleBarOptions(40, "linux");
    expect(options.titleBarOverlay).toBeUndefined();
  });
});

describe("parseTitleBarOverlayColors", () => {
  it("accepts a pair of hex colors", () => {
    expect(
      parseTitleBarOverlayColors({ color: "#F5F5F4", symbolColor: "#0b0b0c" }),
    ).toEqual({ color: "#F5F5F4", symbolColor: "#0b0b0c" });
  });

  it("accepts a transparent strip color", () => {
    expect(
      parseTitleBarOverlayColors({ color: "#00000000", symbolColor: "#ffffff" }),
    ).toEqual({ color: "#00000000", symbolColor: "#ffffff" });
  });

  it("rejects anything Electron's setTitleBarOverlay would not take", () => {
    expect(parseTitleBarOverlayColors(null)).toBeNull();
    expect(parseTitleBarOverlayColors("#fff")).toBeNull();
    expect(parseTitleBarOverlayColors({ color: "red", symbolColor: "#ffffff" })).toBeNull();
    expect(parseTitleBarOverlayColors({ color: "#ffffff" })).toBeNull();
    expect(parseTitleBarOverlayColors({ color: "#fffff", symbolColor: "#ffffff" })).toBeNull();
    expect(parseTitleBarOverlayColors({ color: "#gggggg", symbolColor: "#ffffff" })).toBeNull();
    expect(
      parseTitleBarOverlayColors({ color: "#ffffff", symbolColor: "#ffffff", height: 40 }),
    ).toEqual({ color: "#ffffff", symbolColor: "#ffffff" });
  });
});

describe("applyTitleBarOverlay", () => {
  const overlay = { color: "#000000", symbolColor: "#ffffff" };

  it("repaints the sender's window on Windows", () => {
    const win = { isDestroyed: () => false, setTitleBarOverlay: vi.fn() };
    applyTitleBarOverlay(win, overlay, "win32");
    expect(win.setTitleBarOverlay).toHaveBeenCalledWith(overlay);
  });

  it("does nothing off Windows, without a window, or once it is destroyed", () => {
    const win = { isDestroyed: () => false, setTitleBarOverlay: vi.fn() };
    applyTitleBarOverlay(win, overlay, "darwin");
    applyTitleBarOverlay(win, overlay, "linux");
    applyTitleBarOverlay(null, overlay, "win32");
    const destroyed = { isDestroyed: () => true, setTitleBarOverlay: vi.fn() };
    applyTitleBarOverlay(destroyed, overlay, "win32");
    expect(win.setTitleBarOverlay).not.toHaveBeenCalled();
    expect(destroyed.setTitleBarOverlay).not.toHaveBeenCalled();
  });
});
