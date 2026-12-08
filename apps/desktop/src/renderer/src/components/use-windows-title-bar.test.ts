import { afterEach, describe, expect, it, vi } from "vitest";
import { parseTitleBarOverlayColors } from "../../../main/title-bar-overlay";
import {
  TRANSPARENT_OVERLAY_COLOR,
  captionInset,
  hexFromRgba,
  toSrgbHex,
} from "./use-windows-title-bar";

afterEach(() => {
  vi.restoreAllMocks();
});

describe("captionInset", () => {
  it("measures what the caption buttons leave of the window width", () => {
    expect(captionInset({ x: 1120, width: 138 }, 1280)).toBe(22);
  });

  it("is zero when the overlay API is absent or the buttons sit flush right", () => {
    expect(captionInset(null, 1280)).toBe(0);
    expect(captionInset({ x: 1142, width: 138 }, 1280)).toBe(0);
  });

  it("never goes negative on a rect wider than the window", () => {
    expect(captionInset({ x: 0, width: 2000 }, 1280)).toBe(0);
  });
});

describe("hexFromRgba", () => {
  it("writes sRGB bytes as a six-digit hex color", () => {
    expect(hexFromRgba(18, 52, 86, 255)).toBe("#123456");
    expect(hexFromRgba(0, 0, 0, 255)).toBe("#000000");
  });

  it("rejects a read that painted nothing", () => {
    expect(hexFromRgba(0, 0, 0, 0)).toBeNull();
  });
});

describe("toSrgbHex", () => {
  it("returns null when no canvas can rasterize the color", () => {
    // jsdom has no canvas backend, which is exactly the environment where the
    // renderer must leave the caption symbols at their initial color.
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);
    expect(toSrgbHex("oklch(0.155 0.005 285.823)")).toBeNull();
    expect(toSrgbHex("")).toBeNull();
  });
});

describe("TRANSPARENT_OVERLAY_COLOR", () => {
  it("is a fully transparent hex color the overlay accepts", () => {
    expect(TRANSPARENT_OVERLAY_COLOR).toBe("#00000000");
    expect(parseTitleBarOverlayColors({
      color: TRANSPARENT_OVERLAY_COLOR,
      symbolColor: "#ffffff",
    })).not.toBeNull();
  });
});
