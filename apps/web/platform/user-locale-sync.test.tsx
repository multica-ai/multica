import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHook } from "@testing-library/react";

const route = vi.hoisted(() => ({ pathname: null as string | null }));

vi.mock("next/navigation", () => ({
  usePathname: () => route.pathname,
}));

import { useUserLocaleSyncEnabled } from "./user-locale-sync";

describe("useUserLocaleSyncEnabled", () => {
  beforeEach(() => {
    route.pathname = null;
  });

  it("waits for the callback to finish before resuming locale synchronization", () => {
    const { result, rerender } = renderHook(useUserLocaleSyncEnabled);
    expect(result.current).toBe(false);

    route.pathname = "/auth/callback";
    rerender();
    expect(result.current).toBe(false);

    route.pathname = "/onboarding";
    rerender();
    expect(result.current).toBe(true);
  });

  it("also pauses on a callback path with a trailing slash", () => {
    route.pathname = "/auth/callback/";

    const { result } = renderHook(useUserLocaleSyncEnabled);

    expect(result.current).toBe(false);
  });

  it.each([
    "/zh/changelog",
    "/zh/changelog/",
    "/zh",
    "/zh/",
    "/ja/about",
    "/ko/download",
    "/zh/usecases/auto-data-analysis",
  ])("disables locale synchronization on localized marketing route %s", (pathname) => {
    route.pathname = pathname;

    const { result } = renderHook(useUserLocaleSyncEnabled);

    expect(result.current).toBe(false);
  });

  it.each(["/", "/changelog", "/about"])(
    "disables locale synchronization on unprefixed marketing route %s",
    (pathname) => {
      route.pathname = pathname;

      const { result } = renderHook(useUserLocaleSyncEnabled);

      expect(result.current).toBe(false);
    },
  );

  it.each(["/onboarding", "/login", "/acme/issues", "/zh/issues"])(
    "enables locale synchronization on app route %s",
    (pathname) => {
      route.pathname = pathname;

      const { result } = renderHook(useUserLocaleSyncEnabled);

      expect(result.current).toBe(true);
    },
  );

  it("re-enables locale synchronization when navigating from a marketing page to an app route", () => {
    route.pathname = "/zh/changelog";
    const { result, rerender } = renderHook(useUserLocaleSyncEnabled);
    expect(result.current).toBe(false);

    route.pathname = "/acme/issues";
    rerender();
    expect(result.current).toBe(true);
  });
});
