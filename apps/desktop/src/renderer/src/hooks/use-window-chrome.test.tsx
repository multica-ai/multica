import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  NO_TRAFFIC_LIGHT_CLEARANCE,
  TRAFFIC_LIGHT_CLEARANCE,
  WINDOW_TOOLBAR_CLEARANCE,
  resolveWindowChromeGeometry,
  useWindowChrome,
} from "./use-window-chrome";

describe("resolveWindowChromeGeometry", () => {
  it("reserves 88px traffic-light clearance on macOS when windowed", () => {
    expect(resolveWindowChromeGeometry("macos", false)).toEqual({
      toolbarLeadingInset: TRAFFIC_LIGHT_CLEARANCE,
      toolbarWidth: WINDOW_TOOLBAR_CLEARANCE,
      hasTrafficLights: true,
      hasTitleBarOverlay: false,
      rendererOwnsTitleBar: true,
      issueTitleBarLeadingInset: TRAFFIC_LIGHT_CLEARANCE,
    });
  });

  it("collapses traffic-light clearance in macOS native fullscreen", () => {
    expect(resolveWindowChromeGeometry("macos", true)).toEqual({
      toolbarLeadingInset: NO_TRAFFIC_LIGHT_CLEARANCE,
      toolbarWidth: 124,
      hasTrafficLights: false,
      hasTitleBarOverlay: false,
      rendererOwnsTitleBar: false,
      issueTitleBarLeadingInset: null,
    });
  });

  it("removes left traffic-light hole, keeps issue PageHeader normal, and enables titleBarOverlay on Windows when windowed", () => {
    expect(resolveWindowChromeGeometry("windows", false)).toEqual({
      toolbarLeadingInset: NO_TRAFFIC_LIGHT_CLEARANCE,
      toolbarWidth: 124,
      hasTrafficLights: false,
      hasTitleBarOverlay: true,
      rendererOwnsTitleBar: true,
      issueTitleBarLeadingInset: null,
    });
  });

  it("disables titleBarOverlay in Windows fullscreen", () => {
    expect(resolveWindowChromeGeometry("windows", true)).toEqual({
      toolbarLeadingInset: NO_TRAFFIC_LIGHT_CLEARANCE,
      toolbarWidth: 124,
      hasTrafficLights: false,
      hasTitleBarOverlay: false,
      rendererOwnsTitleBar: false,
      issueTitleBarLeadingInset: null,
    });
  });

  it("uses native frame with no traffic-light hole on Linux", () => {
    expect(resolveWindowChromeGeometry("linux", false)).toEqual({
      toolbarLeadingInset: NO_TRAFFIC_LIGHT_CLEARANCE,
      toolbarWidth: 124,
      hasTrafficLights: false,
      hasTitleBarOverlay: false,
      rendererOwnsTitleBar: false,
      issueTitleBarLeadingInset: null,
    });
  });
});

describe("useWindowChrome", () => {
  afterEach(() => {
    delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
  });

  function ChromeProbe() {
    const chrome = useWindowChrome();
    return (
      <div
        data-testid="chrome-probe"
        data-leading={chrome.toolbarLeadingInset}
        data-width={chrome.toolbarWidth}
      />
    );
  }

  it("re-syncs fullscreen state after subscribing in case it changed before mount", () => {
    let calls = 0;
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "0.14.1", os: "macos" },
        isFullScreen: () => {
          calls += 1;
          return calls > 1;
        },
        onFullScreenChanged: () => () => {},
      },
    });

    render(<ChromeProbe />);
    expect(screen.getByTestId("chrome-probe")).toHaveAttribute("data-leading", "12");
    expect(screen.getByTestId("chrome-probe")).toHaveAttribute("data-width", "124");
  });
});

describe("index.html pre-paint theme guard", () => {
  const htmlPath = resolve(__dirname, "../../index.html");
  const html = readFileSync(htmlPath, "utf8");
  const inlineScriptMatch = html.match(/<script>([\s\S]*?)<\/script>/);

  afterEach(() => {
    document.documentElement.className = "";
    document.documentElement.style.colorScheme = "";
    delete document.documentElement.dataset.windowKind;
    localStorage.clear();
    vi.restoreAllMocks();
  });

  function runPrePaintScript() {
    expect(inlineScriptMatch?.[1]).toBeTruthy();
    new Function(inlineScriptMatch![1])();
  }

  it("applies dark class before React mounts when persisted theme is dark", () => {
    localStorage.setItem("theme", "dark");
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn(() => ({ matches: false })),
    });

    runPrePaintScript();

    expect(document.documentElement.classList.contains("dark")).toBe(true);
    expect(document.documentElement.style.colorScheme).toBe("dark");
  });

  it("follows system dark preference when theme is system or unset", () => {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn(() => ({ matches: true })),
    });

    runPrePaintScript();

    expect(document.documentElement.classList.contains("dark")).toBe(true);
    expect(document.documentElement.style.colorScheme).toBe("dark");
  });

  it("respects explicit light theme even when system prefers dark", () => {
    localStorage.setItem("theme", "light");
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn(() => ({ matches: true })),
    });

    runPrePaintScript();

    expect(document.documentElement.classList.contains("dark")).toBe(false);
    expect(document.documentElement.style.colorScheme).toBe("light");
  });

  it("marks dedicated issue windows so pre-paint CSS matches --page-canvas", () => {
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { windowContext: { kind: "issue" } },
    });

    runPrePaintScript();

    expect(document.documentElement.dataset.windowKind).toBe("issue");
  });
});
