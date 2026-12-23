import { useEffect, useState } from "react";
import { flushSync } from "react-dom";
import { renderToString } from "react-dom/server";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { LocaleBundleProps } from "./i18n/locale-bundle";

const installUserTimingCap = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/diagnostics", () => ({ installUserTimingCap }));
vi.mock("@multica/core/platform", () => ({
  CoreProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("@multica/core/i18n/browser", () => ({
  createBrowserCookieLocaleAdapter: () => ({}),
}));
vi.mock("@/platform/navigation", () => ({
  WebNavigationProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("@/platform/scroll-restoration", () => ({
  WebScrollRestorationProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("@/platform/user-locale-sync", () => ({ useUserLocaleSyncEnabled: () => false }));
vi.mock("@/components/i18n/locale-bundle", () => ({
  LocaleBundle: ({ children }: LocaleBundleProps) => children({}),
}));

import { WebProviders } from "./web-providers";

const tree = (
  <WebProviders locale="en">
    <span />
  </WebProviders>
);

afterEach(() => {
  vi.unstubAllEnvs();
  installUserTimingCap.mockClear();
});

describe("WebProviders user timing cap", () => {
  it("installs the cap in development", () => {
    vi.stubEnv("NODE_ENV", "development");
    render(tree);
    expect(installUserTimingCap).toHaveBeenCalledTimes(1);
  });

  it("does not install the cap in production", () => {
    vi.stubEnv("NODE_ENV", "production");
    render(tree);
    expect(installUserTimingCap).not.toHaveBeenCalled();
  });

  it("does not install the cap during server rendering", () => {
    vi.stubEnv("NODE_ENV", "development");
    renderToString(tree);
    expect(installUserTimingCap).not.toHaveBeenCalled();
  });
});

describe("WebProviders field save on leave", () => {
  // Next's router is an ancestor that listens in an effect and redraws at once.
  function Router({ children }: { children: React.ReactNode }) {
    const [left, setLeft] = useState(false);
    useEffect(() => {
      const onPopState = () => flushSync(() => setLeft(true));
      window.addEventListener("popstate", onPopState);
      return () => window.removeEventListener("popstate", onPopState);
    }, []);
    return left ? null : children;
  }

  it("saves the focused field before the router takes it away on browser back", () => {
    const onSave = vi.fn();
    render(
      <Router>
        <WebProviders locale="en">
          <input aria-label="Field" onBlur={(e) => onSave(e.currentTarget.value)} />
        </WebProviders>
      </Router>,
    );
    const field = screen.getByRole("textbox", { name: "Field" });
    field.focus();
    fireEvent.change(field, { target: { value: "2" } });

    act(() => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
  });
});
