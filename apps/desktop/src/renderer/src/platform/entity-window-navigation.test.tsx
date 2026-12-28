import { describe, expect, it, vi, beforeEach } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "@multica/views/locales";
import {
  useNavigation,
  type NavigationAdapter,
} from "@multica/views/navigation";
import { EntityWindowNavigationProvider } from "./entity-window-navigation";

const APP_URL = "https://app.example";

const openExternal = vi.fn().mockResolvedValue(undefined);
const openEntityWindow = vi.fn().mockResolvedValue({ ok: true });
const openInMainWindow = vi.fn().mockResolvedValue({ ok: true });
const reportEntityWindowPath = vi.fn();
const setRendererRouteContext = vi.fn();
let entityNavigateListener: ((path: string) => void) | null = null;

beforeEach(() => {
  openExternal.mockClear();
  openEntityWindow.mockClear();
  openInMainWindow.mockReset().mockResolvedValue({ ok: true });
  reportEntityWindowPath.mockClear();
  setRendererRouteContext.mockClear();
  entityNavigateListener = null;

  Object.defineProperty(window, "desktopAPI", {
    configurable: true,
    value: {
      runtimeConfig: { ok: true, config: { appUrl: APP_URL } },
      openExternal,
      openEntityWindow,
      openIssueWindow: vi.fn(),
      openInMainWindow,
      reportEntityWindowPath,
      onEntityWindowNavigate: (cb: (path: string) => void) => {
        entityNavigateListener = cb;
        return () => {
          entityNavigateListener = null;
        };
      },
      setRendererRouteContext,
    },
  });
});

function CurrentLocation() {
  const location = useLocation();
  return (
    <span data-testid="path">
      {location.pathname}
      {location.search}
      {location.hash}
    </span>
  );
}

function renderDocWindow(initialEntry = "/acme/docs/doc-1") {
  let adapter: NavigationAdapter | null = null;
  function Probe() {
    adapter = useNavigation();
    return <CurrentLocation />;
  }
  render(
    <I18nProvider locale="en" resources={RESOURCES}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route
            path=":workspaceSlug/docs/:id"
            element={
              <EntityWindowNavigationProvider kind="doc">
                <Probe />
              </EntityWindowNavigationProvider>
            }
          />
          <Route
            path=":workspaceSlug/docs/:id/history"
            element={
              <EntityWindowNavigationProvider kind="doc">
                <Probe />
              </EntityWindowNavigationProvider>
            }
          />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
  return () => adapter!;
}

describe("EntityWindowNavigationProvider (doc)", () => {
  it("navigates between docs and doc history in place and reports the live path", () => {
    const adapter = renderDocWindow();
    expect(reportEntityWindowPath).toHaveBeenCalledWith("/acme/docs/doc-1");

    act(() => adapter().push("/acme/docs/doc-1/history"));
    expect(screen.getByTestId("path")).toHaveTextContent(
      "/acme/docs/doc-1/history",
    );
    expect(reportEntityWindowPath).toHaveBeenLastCalledWith(
      "/acme/docs/doc-1/history",
    );

    act(() => adapter().push("/acme/docs/doc-2?thread=t1"));
    expect(screen.getByTestId("path")).toHaveTextContent(
      "/acme/docs/doc-2?thread=t1",
    );
    expect(openInMainWindow).not.toHaveBeenCalled();
    expect(openExternal).not.toHaveBeenCalled();
  });

  it("hands breadcrumb folder, knowledge base root, and non-doc app routes to the main window", () => {
    const adapter = renderDocWindow();

    act(() => adapter().push("/acme/docs/folders/folder-1"));
    expect(openInMainWindow).toHaveBeenCalledWith("/acme/docs/folders/folder-1");

    act(() => adapter().push("/acme/docs"));
    expect(openInMainWindow).toHaveBeenCalledWith("/acme/docs");

    act(() => adapter().push("/acme/issues/MUL-9"));
    expect(openInMainWindow).toHaveBeenCalledWith("/acme/issues/MUL-9");

    expect(screen.getByTestId("path")).toHaveTextContent("/acme/docs/doc-1");
    expect(openExternal).not.toHaveBeenCalled();
  });

  it("opens another doc or issue in a dedicated window on modifier click or openInNewTab", () => {
    const adapter = renderDocWindow();

    act(() => adapter().openInNewTab?.("/acme/docs/doc-2", "Design Doc"));
    expect(openEntityWindow).toHaveBeenCalledWith({
      path: "/acme/docs/doc-2",
      title: "Design Doc",
    });

    act(() => {
      window.dispatchEvent(
        new CustomEvent("multica:navigate", {
          detail: { path: "/acme/issues/MUL-7", disposition: "background-tab" },
        }),
      );
    });
    expect(openEntityWindow).toHaveBeenCalledWith({
      path: "/acme/issues/MUL-7",
      title: "Issue",
    });
  });

  it("omits openDocInNewWindow so the detached doc menu hides Open in new window", () => {
    const adapter = renderDocWindow();
    expect(adapter().openDocInNewWindow).toBeUndefined();
    expect(adapter().openIssueInNewWindow).toBeUndefined();
  });

  it("applies in-window route updates sent by main when deduping an existing doc window", () => {
    renderDocWindow();

    act(() => entityNavigateListener?.("/acme/docs/doc-1?thread=t-9"));
    expect(screen.getByTestId("path")).toHaveTextContent(
      "/acme/docs/doc-1?thread=t-9",
    );

    // Non-doc paths pushed over the channel are ignored.
    act(() => entityNavigateListener?.("/acme/issues/MUL-1"));
    expect(screen.getByTestId("path")).toHaveTextContent(
      "/acme/docs/doc-1?thread=t-9",
    );
  });

  it("falls back to external browser if openInMainWindow fails", async () => {
    openInMainWindow.mockResolvedValueOnce({
      ok: false,
      reason: "invalid_request",
    });
    const adapter = renderDocWindow();

    await act(async () => {
      adapter().push("/acme/settings");
      await Promise.resolve();
    });

    expect(openExternal).toHaveBeenCalledWith(`${APP_URL}/acme/settings`);
  });
});
