// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  WINDOW_CONTROLS_TRAILING_INSET,
  windowControlsPaddingRight,
} from "./window-title-bar";

describe("window controls trailing inset (MUL-11286)", () => {
  it("measures the overlay's right edge and resolves to 0 without one", () => {
    // Without Window Controls Overlay the env() fallbacks give
    // 100vw - 0px - 100vw = 0, so browser tabs and macOS keep their layout.
    expect(WINDOW_CONTROLS_TRAILING_INSET).toBe(
      "max(0px, calc(100vw - env(titlebar-area-x, 0px) - env(titlebar-area-width, 100vw)))",
    );
  });

  it("adds the inset to the row's own padding", () => {
    expect(windowControlsPaddingRight("0.5rem")).toBe(
      `calc(0.5rem + ${WINDOW_CONTROLS_TRAILING_INSET})`,
    );
  });
});
