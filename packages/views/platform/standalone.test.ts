import { afterEach, describe, expect, it, vi } from "vitest";
import { isIosStandalonePwa, isStandalonePwa } from "./standalone";

function stubMatchMedia(matches: boolean) {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: matches && query === "(display-mode: standalone)",
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
}

afterEach(() => {
  vi.unstubAllGlobals();
  delete (navigator as unknown as Record<string, unknown>).standalone;
  delete (window as unknown as Record<string, unknown>).desktopAPI;
});

describe("isStandalonePwa", () => {
  it("is false in a plain browser tab", () => {
    stubMatchMedia(false);
    expect(isStandalonePwa()).toBe(false);
  });

  it("follows the display-mode media query", () => {
    stubMatchMedia(true);
    expect(isStandalonePwa()).toBe(true);
  });

  it("follows iOS Safari's navigator.standalone", () => {
    stubMatchMedia(false);
    Object.defineProperty(navigator, "standalone", {
      value: true,
      configurable: true,
    });
    expect(isStandalonePwa()).toBe(true);
  });

  it("is false inside the desktop shell, which has its own window frame", () => {
    stubMatchMedia(true);
    (window as unknown as { desktopAPI: object }).desktopAPI = {};
    expect(isStandalonePwa()).toBe(false);
  });
});

describe("isIosStandalonePwa", () => {
  function stubNavigator(standalone: boolean, maxTouchPoints: number) {
    Object.defineProperty(navigator, "standalone", {
      value: standalone,
      configurable: true,
    });
    Object.defineProperty(navigator, "maxTouchPoints", {
      value: maxTouchPoints,
      configurable: true,
    });
  }

  afterEach(() => {
    delete (navigator as unknown as Record<string, unknown>).maxTouchPoints;
  });

  it("is false in an installed app outside iOS, which only matches the display mode", () => {
    stubMatchMedia(true);
    expect(isIosStandalonePwa()).toBe(false);
  });

  it("is true in an iPhone or iPad home-screen app", () => {
    stubMatchMedia(false);
    stubNavigator(true, 5);
    expect(isIosStandalonePwa()).toBe(true);
  });

  it("is false in a macOS Safari web app, which sets navigator.standalone but has no touch", () => {
    stubMatchMedia(false);
    stubNavigator(true, 0);
    expect(isIosStandalonePwa()).toBe(false);
  });
});
