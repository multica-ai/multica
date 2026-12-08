import type { ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import enAuth from "@multica/views/locales/en/auth.json";

const state = vi.hoisted(() => ({
  auth: {
    isLoading: false,
    retryAuthentication: vi.fn(),
    loginWithToken: vi.fn(),
    status: "authenticated" as "authenticating" | "authenticated" | "unauthenticated" | "recovering",
    user: { id: "user-a", email: "alice@example.com", name: "Alice" } as {
      id: string;
      email: string;
      name: string;
    } | null,
  },
  onAuthTokenCb: null as ((token: string) => void | Promise<void>) | null,
  onAuthCallbackRejectedCb: null as ((reason: string) => void | Promise<void>) | null,
  authListeners: new Set<(auth: unknown) => void>(),
  toastError: vi.fn(),
  getMeWithToken: vi.fn(),
  listWorkspaces: vi.fn(),
  syncDaemonOnLogin: vi.fn(),
  queryClientClear: vi.fn(),
  queryClientSetQueryData: vi.fn(),
}));

const tabStore = vi.hoisted(() => ({
  activeWorkspaceSlug: "acme" as string | null,
  byWorkspace: {},
  closeActiveTab: vi.fn(),
  reset: vi.fn(),
  switchWorkspace: vi.fn(),
  validateWorkspaceSlugs: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQueryClient: () => ({
    clear: state.queryClientClear,
    setQueryData: state.queryClientSetQueryData,
  }),
}));

vi.mock("@multica/core/platform", () => ({
  CoreProvider: ({ children }: { children: ReactNode }) => (
    <I18nProvider locale="en" resources={{ en: { auth: enAuth } }}>
      {children}
    </I18nProvider>
  ),
  setCurrentWorkspace: vi.fn(),
}));

vi.mock("@multica/core/i18n", () => ({
  pickLocale: () => "en",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (auth: typeof state.auth) => unknown) => selector(state.auth),
    {
      getState: () => state.auth,
      subscribe: (listener: (auth: unknown) => void) => {
        state.authListeners.add(listener);
        return () => state.authListeners.delete(listener);
      },
    },
  ),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  workspaceKeys: { list: () => ["workspace-list"] },
}));

vi.mock("@multica/core/workspace", () => ({
  useWorkspaceList: () => ({
    isFetching: false,
    ready: true,
    refetch: vi.fn(),
    unavailable: false,
    workspaces: [{ id: "ws-1", slug: "acme" }],
  }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getMeWithToken: state.getMeWithToken,
    listMyInvitations: vi.fn(),
    listWorkspaces: state.listWorkspaces,
  },
}));

vi.mock("@multica/core/paths", () => ({
  useHasOnboarded: () => true,
}));

vi.mock("@multica/core/analytics", () => ({ captureEvent: vi.fn() }));
vi.mock("@multica/ui/components/common/theme-provider", () => ({
  ThemeProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  useTheme: () => ({ theme: "system" }),
}));
vi.mock("@multica/ui/components/common/multica-icon", () => ({
  MulticaIcon: () => <div data-testid="app-loading" />,
}));
vi.mock("@multica/ui/components/ui/sonner", () => ({ Toaster: () => null }));
vi.mock("sonner", () => ({ toast: { error: state.toastError } }));
vi.mock("@multica/views/locales", () => ({ RESOURCES: { en: { auth: enAuth } } }));

vi.mock("./pages/login", () => ({
  DesktopLoginPage: () => <div data-testid="login-page" />,
}));
vi.mock("./pages/auth-recovery", () => ({
  DesktopAuthRecoveryPage: () => <div data-testid="auth-recovery" />,
}));
vi.mock("./components/desktop-layout", () => ({
  DesktopShell: () => <div data-testid="desktop-shell" />,
}));
vi.mock("./components/update-notification", () => ({
  UpdateNotification: () => null,
}));
vi.mock("./components/issue-window", () => ({
  IssueWindow: () => <div data-testid="issue-window" />,
}));

vi.mock("./stores/tab-store", () => ({
  useTabStore: Object.assign(
    (selector: (value: typeof tabStore) => unknown) => selector(tabStore),
    { getState: () => tabStore },
  ),
}));
vi.mock("./stores/window-overlay-store", () => ({
  useWindowOverlayStore: {
    getState: () => ({ close: vi.fn(), open: vi.fn(), overlay: null }),
  },
}));

vi.mock("./hooks/use-open-settings-shortcut", () => ({
  useOpenSettingsShortcut: () => {},
}));
vi.mock("./hooks/use-tab-selection-shortcut", () => ({
  useTabSelectionShortcut: () => {},
}));
vi.mock("./platform/daemon-ipc-bridge", () => ({
  useDaemonIPCBridge: () => {},
}));
vi.mock("./platform/daemon-login-sync", () => ({
  syncDaemonOnLogin: state.syncDaemonOnLogin,
}));
vi.mock("./platform/i18n-adapter", () => ({
  createDesktopLocaleAdapter: () => ({
    getSystemPreferences: () => ["en"],
    getUserChoice: () => null,
    persist: vi.fn(),
  }),
}));
vi.mock("./platform/client-usage-reporter", () => ({
  DesktopClientUsageReporter: () => null,
}));
vi.mock("./platform/diagnostic-route-reporter", () => ({
  DiagnosticRouteReporter: () => null,
}));
vi.mock("./freeze-flush", () => ({ flushFreezeBreadcrumb: vi.fn() }));
vi.mock("./platform/auth-session-bridge", () => ({
  DesktopAuthSessionBridge: () => null,
}));
vi.mock("./platform/session-teardown", () => ({
  tearDownOnLogout: vi.fn(),
  tearDownOnSessionExpiry: vi.fn(),
}));

const { default: App } = await import("./App");

describe("App deep-link auth confirmation", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    localStorage.setItem("multica_token", "alice-token");
    state.auth.isLoading = false;
    state.auth.status = "authenticated";
    state.auth.user = {
      id: "user-a",
      email: "alice@example.com",
      name: "Alice",
    };
    state.onAuthTokenCb = null;
    state.onAuthCallbackRejectedCb = null;
    state.authListeners.clear();
    state.listWorkspaces.mockResolvedValue([{ id: "ws-2", slug: "bob-ws" }]);
    state.auth.loginWithToken.mockResolvedValue({
      id: "user-b",
      email: "bob@example.com",
      name: "Bob",
    });

    Object.assign(window, {
      daemonAPI: {
        clearToken: vi.fn(),
        restart: vi.fn(),
        setTargetApiUrl: vi.fn(),
        stop: vi.fn(),
        syncToken: vi.fn(),
        autoStart: vi.fn(),
      },
      desktopAPI: {
        ackFreeze: vi.fn(),
        appInfo: { os: "macos", version: "0.5.1" },
        closeWindow: vi.fn(),
        getLastFreeze: vi.fn(),
        onAuthToken: (cb: (token: string) => void | Promise<void>) => {
          state.onAuthTokenCb = cb;
          return () => {
            state.onAuthTokenCb = null;
          };
        },
        onAuthCallbackRejected: (cb: (reason: string) => void | Promise<void>) => {
          state.onAuthCallbackRejectedCb = cb;
          return () => {
            state.onAuthCallbackRejectedCb = null;
          };
        },
        onCloseActiveTab: () => () => {},
        onContextMenu: () => () => {},
        onInviteOpen: () => () => {},
        onIssueOpen: () => () => {},
        onSystemLocaleChanged: () => () => {},
        reportAuthSession: vi.fn(),
        runtimeConfig: {
          config: {
            apiUrl: "http://localhost:8080",
            wsUrl: "ws://localhost:8080",
            appUrl: "http://localhost:3000",
          },
          ok: true,
        },
        startBrowserLogin: vi.fn(),
        systemLocale: "en",
        windowContext: { kind: "main" },
      },
    });
  });

  it("prompts before switching accounts when already signed in and leaves session + daemon unchanged on cancel", async () => {
    state.getMeWithToken.mockResolvedValueOnce({
      id: "user-b",
      email: "bob@example.com",
      name: "Bob",
    });

    render(<App />);
    // Initial login sync runs once for Alice.
    await waitFor(() => {
      expect(state.syncDaemonOnLogin).toHaveBeenCalledTimes(1);
    });
    state.syncDaemonOnLogin.mockClear();

    await act(async () => {
      await state.onAuthTokenCb?.("bob-token");
    });

    expect(state.getMeWithToken).toHaveBeenCalledWith("bob-token");
    expect(state.auth.loginWithToken).not.toHaveBeenCalled();
    expect(state.syncDaemonOnLogin).not.toHaveBeenCalled();
    expect(localStorage.getItem("multica_token")).toBe("alice-token");

    expect(await screen.findByText("Switch account?")).toBeInTheDocument();
    expect(screen.getByTestId("account-switch-target-email")).toHaveTextContent(
      "bob@example.com",
    );
    expect(screen.getByText(/alice@example\.com/)).toBeInTheDocument();

    fireEvent.click(
      screen.getByRole("button", { name: "Keep current account" }),
    );

    await waitFor(() => {
      expect(screen.queryByText("Switch account?")).not.toBeInTheDocument();
    });
    expect(state.auth.loginWithToken).not.toHaveBeenCalled();
    expect(state.syncDaemonOnLogin).not.toHaveBeenCalled();
    expect(localStorage.getItem("multica_token")).toBe("alice-token");
  });

  it("switches account only after explicit user confirmation", async () => {
    state.getMeWithToken.mockResolvedValueOnce({
      id: "user-b",
      email: "bob@example.com",
      name: "Bob",
    });

    render(<App />);
    await waitFor(() => {
      expect(state.syncDaemonOnLogin).toHaveBeenCalledTimes(1);
    });
    state.syncDaemonOnLogin.mockClear();

    await act(async () => {
      await state.onAuthTokenCb?.("bob-token");
    });

    expect(await screen.findByText("Switch account?")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Switch account" }));

    await waitFor(() => {
      expect(state.auth.loginWithToken).toHaveBeenCalledWith("bob-token");
      expect(tabStore.reset).toHaveBeenCalled();
      expect(state.queryClientClear).toHaveBeenCalled();
      expect(state.listWorkspaces).toHaveBeenCalled();
    });
  });

  it("ignores a deep-link token for the already signed-in account without prompting", async () => {
    state.getMeWithToken.mockResolvedValueOnce({
      id: "user-a",
      email: "alice@example.com",
      name: "Alice",
    });

    render(<App />);
    await waitFor(() => {
      expect(state.syncDaemonOnLogin).toHaveBeenCalledTimes(1);
    });
    state.syncDaemonOnLogin.mockClear();

    await act(async () => {
      await state.onAuthTokenCb?.("alice-refreshed-token");
    });

    expect(screen.queryByText("Switch account?")).not.toBeInTheDocument();
    expect(state.auth.loginWithToken).not.toHaveBeenCalled();
    expect(state.syncDaemonOnLogin).not.toHaveBeenCalled();
  });

  it("ignores an invalid deep-link token while signed in without disturbing the current session", async () => {
    state.getMeWithToken.mockRejectedValueOnce(new Error("401 unauthorized"));

    render(<App />);
    await waitFor(() => {
      expect(state.syncDaemonOnLogin).toHaveBeenCalledTimes(1);
    });
    state.syncDaemonOnLogin.mockClear();

    await act(async () => {
      await state.onAuthTokenCb?.("invalid-token");
    });

    expect(screen.queryByText("Switch account?")).not.toBeInTheDocument();
    expect(state.auth.loginWithToken).not.toHaveBeenCalled();
    expect(localStorage.getItem("multica_token")).toBe("alice-token");
  });

  it("logs in directly without confirmation when Desktop is signed out", async () => {
    localStorage.clear();
    state.auth.status = "unauthenticated";
    state.auth.user = null;

    render(<App />);

    await act(async () => {
      await state.onAuthTokenCb?.("fresh-login-token");
    });

    expect(state.getMeWithToken).not.toHaveBeenCalled();
    expect(state.auth.loginWithToken).toHaveBeenCalledWith("fresh-login-token");
    expect(screen.queryByText("Switch account?")).not.toBeInTheDocument();
  });

  it("explains a refused sign-in link on the login page", async () => {
    localStorage.clear();
    state.auth.status = "unauthenticated";
    state.auth.user = null;

    render(<App />);

    await act(async () => {
      await state.onAuthCallbackRejectedCb?.("missing_nonce");
    });

    expect(state.toastError).toHaveBeenCalledWith(
      enAuth.desktop.callback_rejected.missing_nonce,
      { id: "desktop-auth-callback-rejected" },
    );
  });

  it("drops a refused sign-in link quietly while signed in", async () => {
    render(<App />);
    await waitFor(() => {
      expect(state.syncDaemonOnLogin).toHaveBeenCalledTimes(1);
    });

    await act(async () => {
      await state.onAuthCallbackRejectedCb?.("stale");
    });

    expect(state.toastError).not.toHaveBeenCalled();
  });

  it("waits for a cold start to restore the session before explaining a refused link", async () => {
    state.auth.status = "authenticating";
    const signedIn = state.auth.user;
    state.auth.user = null;

    render(<App />);

    let handled: void | Promise<void> = undefined;
    act(() => {
      handled = state.onAuthCallbackRejectedCb?.("stale");
    });
    expect(state.toastError).not.toHaveBeenCalled();

    await act(async () => {
      state.auth.status = "authenticated";
      state.auth.user = signedIn;
      state.authListeners.forEach((listener) => listener(state.auth));
      await handled;
    });

    expect(state.toastError).not.toHaveBeenCalled();
  });
});
