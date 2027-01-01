import { Suspense, type ReactNode } from "react";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "@multica/views/locales/en/common.json";
import {
  DESKTOP_AUTO_OPEN_STORAGE_KEY,
  DESKTOP_CONFIRMATION_TTL_MS,
  DESKTOP_CONFIRMED_STORAGE_KEY,
  confirmDesktopInstallation,
  getConfirmedDesktop,
  getDesktopAutoOpenPreference,
  recordCanonicalPathRewrite,
  resetCanonicalPathRewritesForTests,
  setDesktopAutoOpenPreference,
  useDesktopHandoffNoticeStore,
} from "@multica/core/desktop-handoff";
import { useSessionPromptStore } from "@multica/core/session-prompt";

const state = vi.hoisted(() => ({
  user: {
    id: "user-1",
    onboarded_at: "2026-01-01T00:00:00Z",
  } as { id: string; onboarded_at: string | null } | null,
  isAuthLoading: false,
  loggedOut: false,
  accessNotAllowed: false,
  pathname: "/acme/issues/MUL-123",
  replace: vi.fn(),
  listRecentDesktopClients: vi.fn(),
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ replace: state.replace }),
  usePathname: () => state.pathname,
}));

vi.mock("@multica/core/auth", () => {
  const getState = () => ({
    user: state.user,
    isLoading: state.isAuthLoading,
    loggedOut: state.loggedOut,
    accessNotAllowed: state.accessNotAllowed,
  });
  return {
    useAuthStore: Object.assign(
      (selector: (auth: ReturnType<typeof getState>) => unknown) =>
        selector(getState()),
      { getState },
    ),
  };
});

vi.mock("@multica/core/api", () => ({
  api: {
    listRecentDesktopClients: state.listRecentDesktopClients,
  },
}));

vi.mock("@multica/core/workspace", () => ({
  workspaceBySlugOptions: (slug: string) => ({
    queryKey: ["workspace-by-slug", slug],
    queryFn: async () => ({ id: "ws-acme", slug }),
  }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    WorkspaceSlugProvider: ({ children }: { children: ReactNode }) => (
      <>{children}</>
    ),
    useWorkspacePaths: () => ({ chat: () => "/acme/chat" }),
    paths: {
      ...actual.paths,
      login: () => "/login",
      onboarding: () => "/onboarding",
    },
  };
});

vi.mock("@multica/core/platform", () => ({
  setCurrentWorkspace: vi.fn(),
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (s: { isOpen: boolean; floatingChatEnabled: boolean }) => unknown) =>
    selector({ isOpen: false, floatingChatEnabled: true }),
}));

vi.mock("@multica/views/navigation", () => ({
  useNavigation: () => ({ pathname: state.pathname }),
}));

vi.mock("@multica/views/workspace/no-access-page", () => ({
  NoAccessPage: () => <div data-testid="no-access" />,
}));

vi.mock("@multica/views/workspace/use-workspace-seen", () => ({
  useWorkspaceSeen: () => false,
}));

vi.mock("@multica/views/layout", () => ({
  AppShellSkeleton: () => <div data-testid="workspace-loading" />,
}));

import WorkspaceLayout from "@/app/[workspaceSlug]/layout";
import { DashboardDesktopHandoffCard } from "@/components/desktop-handoff-card";
import {
  HANDLED_SESSION_STORAGE_KEY,
  resetInitialAppEntryForTests,
} from "./desktop-handoff";

const CHROME_MAC_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
const SAFARI_MAC_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15";
const FIREFOX_MAC_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0";
const FEISHU_MAC_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Lark/7.10.0";

const originalLocation = window.location;
const originalNavigator = window.navigator;
const originalReferrerDesc = Object.getOwnPropertyDescriptor(
  Document.prototype,
  "referrer",
);
const originalVisibilityDesc = Object.getOwnPropertyDescriptor(
  Document.prototype,
  "visibilityState",
);
const originalGetEntriesByType = performance.getEntriesByType;

let hrefSetter = vi.fn();
let replaceStateSpy = vi.spyOn(window.history, "replaceState");

function setEnvironment({
  path = "/acme/issues/MUL-123#comment-c1",
  referrer = "",
  navigationType = "navigate",
  visibilityState = "visible",
  platform = "MacIntel",
  userAgent = CHROME_MAC_UA,
  maxTouchPoints = 0,
}: {
  path?: string;
  referrer?: string;
  navigationType?: string;
  visibilityState?: DocumentVisibilityState;
  platform?: string;
  userAgent?: string;
  maxTouchPoints?: number;
} = {}) {
  const url = new URL(path, "https://app.multica.ai");
  state.pathname = url.pathname;
  hrefSetter = vi.fn();
  Object.defineProperty(window, "location", {
    configurable: true,
    value: {
      origin: url.origin,
      pathname: url.pathname,
      search: url.search,
      hash: url.hash,
      get href() {
        return url.href;
      },
      set href(next: string) {
        hrefSetter(next);
      },
    },
  });
  Object.defineProperty(window, "navigator", {
    configurable: true,
    value: {
      platform,
      userAgent,
      maxTouchPoints,
    },
  });
  Object.defineProperty(document, "referrer", {
    configurable: true,
    get: () => referrer,
  });
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => visibilityState,
  });
  performance.getEntriesByType = vi.fn((type: string) =>
    type === "navigation" ? ([{ type: navigationType }] as unknown as PerformanceEntryList) : [],
  );
}

function makeParams(workspaceSlug = "acme") {
  return Object.assign(Promise.resolve({ workspaceSlug }), {
    status: "fulfilled",
    value: { workspaceSlug },
  });
}

function workspaceTree(qc: QueryClient, slug = "acme") {
  return (
    <I18nProvider locale="en" resources={{ en: { common: enCommon } }}>
      <QueryClientProvider client={qc}>
        <Suspense fallback={null}>
          <WorkspaceLayout params={makeParams(slug)}>
            <div data-testid="page-body" />
            <DashboardDesktopHandoffCard />
          </WorkspaceLayout>
        </Suspense>
      </QueryClientProvider>
    </I18nProvider>
  );
}

function renderWorkspaceWithCard(slug = "acme") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  const result = render(workspaceTree(qc, slug));
  return {
    ...result,
    rerenderSameTree: () => result.rerender(workspaceTree(qc, slug)),
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  resetInitialAppEntryForTests();
  resetCanonicalPathRewritesForTests();
  window.sessionStorage.clear();
  window.localStorage.clear();
  useDesktopHandoffNoticeStore.getState().dismiss();
  useSessionPromptStore.setState({
    prompted: false,
    deckDealt: false,
    surveyPending: false,
    activeDialogs: [],
    updatePending: false,
    updateExiting: false,
    corner: null,
    cornerStack: [],
  });
  state.user = { id: "user-1", onboarded_at: "2026-01-01T00:00:00Z" };
  state.isAuthLoading = false;
  state.loggedOut = false;
  state.accessNotAllowed = false;
  state.listRecentDesktopClients.mockResolvedValue({
    clients: [
      {
        os: "macos",
        version: "0.18.0",
        last_active_at: new Date().toISOString(),
      },
    ],
  });
  replaceStateSpy = vi.spyOn(window.history, "replaceState").mockImplementation(() => {});
  setEnvironment();
});

afterEach(() => {
  vi.unstubAllEnvs();
  cleanup();
  document.body.querySelectorAll("iframe").forEach((el) => el.remove());
  replaceStateSpy.mockRestore();
  Object.defineProperty(window, "location", {
    configurable: true,
    value: originalLocation,
  });
  Object.defineProperty(window, "navigator", {
    configurable: true,
    value: originalNavigator,
  });
  if (originalReferrerDesc) {
    Object.defineProperty(Document.prototype, "referrer", originalReferrerDesc);
  }
  if (originalVisibilityDesc) {
    Object.defineProperty(
      Document.prototype,
      "visibilityState",
      originalVisibilityDesc,
    );
  }
  performance.getEntriesByType = originalGetEntriesByType;
});

describe("Desktop auto-handoff", () => {
  it("auto-opens Desktop preserving comment hash and renders the bottom-right card for a recent desktop user", async () => {
    renderWorkspaceWithCard();

    await waitFor(() => {
      expect(hrefSetter).toHaveBeenCalledWith(
        `multica://open/issue?url=${encodeURIComponent("https://app.multica.ai/acme/issues/MUL-123#comment-c1")}`,
      );
    });
    expect(await screen.findByText("Opening in Desktop")).toBeInTheDocument();
    expect(
      screen.getByText("Nothing happened? Try again, or keep viewing on the web."),
    ).toBeInTheDocument();

    // Clicking "Try again" re-launches and confirms Desktop in localStorage.
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(hrefSetter).toHaveBeenCalledTimes(2);
    expect(window.localStorage.getItem(DESKTOP_CONFIRMED_STORAGE_KEY)).toBeTruthy();

    // Clicking "Don't open automatically" disables auto-open and hides the card.
    await user.click(
      screen.getByRole("button", { name: "Don't open automatically" }),
    );
    expect(getDesktopAutoOpenPreference()).toBe(false);
    expect(window.localStorage.getItem(DESKTOP_AUTO_OPEN_STORAGE_KEY)).toBe("false");
    expect(screen.queryByText("Opening in Desktop")).not.toBeInTheDocument();
  });

  it("auto-opens chat, project, and doc detail links when desktop version supports them", async () => {
    for (const [path, kind] of [
      ["/acme/chat?session=s-42", "chat"],
      ["/acme/projects/proj-9?tab=activity", "project"],
      ["/acme/docs/doc-7#comment-c3", "doc"],
    ] as const) {
      cleanup();
      resetInitialAppEntryForTests();
      window.sessionStorage.clear();
      useDesktopHandoffNoticeStore.getState().dismiss();
      setEnvironment({ path });

      renderWorkspaceWithCard();

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith(
          `multica://open/${kind}?url=${encodeURIComponent(`https://app.multica.ai${path}`)}`,
        );
      });
    }
  });

  it("stays silent when the user disabled auto-open", async () => {
    setDesktopAutoOpenPreference(false);
    renderWorkspaceWithCard();
    await act(async () => {});

    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(hrefSetter).not.toHaveBeenCalled();
    expect(screen.queryByText("Opening in Desktop")).not.toBeInTheDocument();
  });

  it("stays silent when user has no recent desktop usage on the same OS or is on mobile/iPad", async () => {
    // Different OS (Windows desktop usage, macOS browser)
    state.listRecentDesktopClients.mockResolvedValue({
      clients: [
        { os: "windows", version: "0.18.0", last_active_at: new Date().toISOString() },
      ],
    });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));
    expect(hrefSetter).not.toHaveBeenCalled();

    // iPad pretending to be MacIntel with multi-touch
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    setEnvironment({ maxTouchPoints: 5 });
    renderWorkspaceWithCard();
    await act(async () => {});
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it("auto-opens when logged out if this browser has confirmed Desktop, and bounces to /login?next=...", async () => {
    state.user = null;
    confirmDesktopInstallation({ os: "macos", kind: "issue", source: "open_click" });
    renderWorkspaceWithCard();

    await waitFor(() => {
      expect(hrefSetter).toHaveBeenCalledWith(
        `multica://open/issue?url=${encodeURIComponent("https://app.multica.ai/acme/issues/MUL-123#comment-c1")}`,
      );
    });
    expect(state.replace).toHaveBeenCalledWith(
      `/login?next=${encodeURIComponent("/acme/issues/MUL-123#comment-c1")}`,
    );
    expect(useDesktopHandoffNoticeStore.getState().notice?.deepLinkUrl).toContain(
      "multica://open/issue?",
    );
  });

  it("keeps the base path in the Desktop link and out of the login return path", async () => {
    vi.stubEnv("NEXT_PUBLIC_BASE_PATH", "/multica");
    setEnvironment({ path: "/multica/acme/issues/MUL-123#comment-c1" });
    state.pathname = "/acme/issues/MUL-123";
    state.user = null;
    confirmDesktopInstallation({ os: "macos", kind: "issue", source: "open_click" });
    renderWorkspaceWithCard();

    await waitFor(() => {
      expect(hrefSetter).toHaveBeenCalledWith(
        `multica://open/issue?url=${encodeURIComponent("https://app.multica.ai/multica/acme/issues/MUL-123#comment-c1")}`,
      );
    });
    expect(state.replace).toHaveBeenCalledWith(
      `/login?next=${encodeURIComponent("/acme/issues/MUL-123#comment-c1")}`,
    );
  });

  it("redirects logged-out unconfirmed visitor to /login?next=... without jumping, and marks tab handled so post-login return stays on web", async () => {
    state.user = null;
    setEnvironment({ path: "/acme/issues/MUL-123?view=activity#comment-c1" });
    renderWorkspaceWithCard();

    await waitFor(() => {
      expect(state.replace).toHaveBeenCalledWith(
        `/login?next=${encodeURIComponent("/acme/issues/MUL-123?view=activity#comment-c1")}`,
      );
    });
    expect(hrefSetter).not.toHaveBeenCalled();
    expect(window.sessionStorage.getItem(HANDLED_SESSION_STORAGE_KEY)).toBe("1");

    // Simulate returning to the original link after web sign-in (even across OAuth full reload)
    cleanup();
    resetInitialAppEntryForTests();
    state.user = { id: "user-1", onboarded_at: "2026-01-01T00:00:00Z" };
    renderWorkspaceWithCard();
    await act(async () => {});
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it("does not carry ?next= when user explicitly signed out", async () => {
    state.user = null;
    state.loggedOut = true;
    confirmDesktopInstallation({ os: "macos", kind: "issue", source: "open_click" });
    renderWorkspaceWithCard();

    await waitFor(() => {
      expect(state.replace).toHaveBeenCalledWith("/login");
    });
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it.each([
    ["reload", { navigationType: "reload" }],
    ["back/forward", { navigationType: "back_forward" }],
    ["in-app new tab (same-origin referrer)", { referrer: "https://app.multica.ai/acme/issues" }],
    ["hidden tab", { visibilityState: "hidden" as DocumentVisibilityState }],
    ["list page", { path: "/acme/issues" }],
  ])("does not auto-open on %s", async (_label, env) => {
    setEnvironment(env);
    renderWorkspaceWithCard();
    await act(async () => {});
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it("skips auto-open and strips the one-time open_in_web param", async () => {
    setEnvironment({ path: "/acme/issues/MUL-123?view=activity&open_in_web=1#comment-c1" });
    renderWorkspaceWithCard();
    await act(async () => {});

    expect(replaceStateSpy).toHaveBeenCalledWith(
      null,
      "",
      "/acme/issues/MUL-123?view=activity#comment-c1",
    );
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it("strips open_in_web without dropping the base path from the address bar", async () => {
    vi.stubEnv("NEXT_PUBLIC_BASE_PATH", "/multica");
    setEnvironment({ path: "/multica/acme/issues/MUL-123?open_in_web=1" });
    state.pathname = "/acme/issues/MUL-123";
    renderWorkspaceWithCard();

    await waitFor(() =>
      expect(replaceStateSpy.mock.calls.map((call) => call[2])).toContain(
        "/multica/acme/issues/MUL-123",
      ),
    );
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it("does not auto-open when desktop version is too old or unknown", async () => {
    // 0.17.4 does not support project/doc deep links
    state.listRecentDesktopClients.mockResolvedValue({
      clients: [
        { os: "macos", version: "0.17.4", last_active_at: new Date().toISOString() },
      ],
    });
    setEnvironment({ path: "/acme/projects/proj-1" });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));
    expect(hrefSetter).not.toHaveBeenCalled();

    // Unknown version never auto-opens even for issues
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    state.listRecentDesktopClients.mockResolvedValue({
      clients: [
        { os: "macos", version: "unknown", last_active_at: new Date().toISOString() },
      ],
    });
    setEnvironment({ path: "/acme/issues/MUL-123" });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));
    expect(hrefSetter).not.toHaveBeenCalled();
  });

  it.each([
    ["Safari", SAFARI_MAC_UA],
    ["Firefox", FIREFOX_MAC_UA],
    ["Feishu WebView", FEISHU_MAC_UA],
  ])("shows a confirmation prompt card on first visit in %s, then auto-opens after clicking Open in Desktop", async (_name, userAgent) => {
    const user = userEvent.setup();
    setEnvironment({ userAgent });
    renderWorkspaceWithCard();

    await screen.findByText(enCommon.desktop_handoff.prompt_title);
    expect(
      screen.getByText(enCommon.desktop_handoff.prompt_body),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: enCommon.desktop_handoff.open_in_desktop }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: enCommon.desktop_handoff.dont_ask_again }),
    ).toBeInTheDocument();

    // Merely showing the prompt card neither launches Desktop nor confirms it.
    expect(hrefSetter).not.toHaveBeenCalled();
    expect(document.body.querySelector("iframe")).toBeNull();
    expect(getConfirmedDesktop("macos")).toBeNull();

    // Clicking "Open in Desktop" confirms this browser, swaps the card in place
    // to "Opening in Desktop", and launches Desktop.
    await user.click(
      screen.getByRole("button", { name: enCommon.desktop_handoff.open_in_desktop }),
    );
    expect(getConfirmedDesktop("macos")).toMatchObject({
      os: "macos",
      version: "0.18.0",
      source: "open_click",
    });
    expect(
      screen.getByText(enCommon.desktop_handoff.opening_title),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(enCommon.desktop_handoff.prompt_title),
    ).not.toBeInTheDocument();
    if (userAgent === FIREFOX_MAC_UA) {
      const iframe = document.body.querySelector("iframe");
      expect(iframe?.getAttribute("src")).toContain("multica://open/issue?");
      expect(hrefSetter).not.toHaveBeenCalled();
    } else {
      expect(hrefSetter).toHaveBeenCalledWith(
        expect.stringContaining("multica://open/issue?"),
      );
    }

    // Second external link in a fresh tab now auto-opens without prompting.
    cleanup();
    document.body.querySelectorAll("iframe").forEach((el) => el.remove());
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    useDesktopHandoffNoticeStore.getState().dismiss();
    setEnvironment({ userAgent, path: "/acme/issues/MUL-456#comment-c9" });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));

    await screen.findByText(enCommon.desktop_handoff.opening_title);
    expect(
      screen.queryByText(enCommon.desktop_handoff.prompt_title),
    ).not.toBeInTheDocument();
    if (userAgent === FIREFOX_MAC_UA) {
      await waitFor(() => {
        const iframe = document.body.querySelector("iframe");
        expect(iframe?.getAttribute("src")).toContain("MUL-456");
      });
      expect(hrefSetter).not.toHaveBeenCalled();
    } else {
      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith(
          expect.stringContaining("MUL-456"),
        );
      });
    }
  });

  it("prompt card Don't ask again disables auto-open (re-enableable in Preferences) without confirming Desktop", async () => {
    const user = userEvent.setup();
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();

    await screen.findByText(enCommon.desktop_handoff.prompt_title);
    await user.click(
      screen.getByRole("button", { name: enCommon.desktop_handoff.dont_ask_again }),
    );

    expect(
      screen.queryByText(enCommon.desktop_handoff.prompt_title),
    ).not.toBeInTheDocument();
    expect(getDesktopAutoOpenPreference()).toBe(false);
    expect(getConfirmedDesktop("macos")).toBeNull();
    expect(hrefSetter).not.toHaveBeenCalled();

    // Next external visit stays silent while disabled.
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();
    await act(async () => {});
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(
      screen.queryByText(enCommon.desktop_handoff.prompt_title),
    ).not.toBeInTheDocument();

    // Re-enabling in Preferences restores the prompt on the next external link.
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    setDesktopAutoOpenPreference(true);
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();
    await screen.findByText(enCommon.desktop_handoff.prompt_title);
  });

  it("prompt card Close button dismisses only this time without confirming or disabling auto-open", async () => {
    const user = userEvent.setup();
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();

    await screen.findByText(enCommon.desktop_handoff.prompt_title);
    await user.click(
      screen.getByRole("button", { name: enCommon.desktop_handoff.close }),
    );

    expect(
      screen.queryByText(enCommon.desktop_handoff.prompt_title),
    ).not.toBeInTheDocument();
    expect(getDesktopAutoOpenPreference()).toBe(true);
    expect(getConfirmedDesktop("macos")).toBeNull();

    // Next external visit in a new tab shows the prompt card again.
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();
    await screen.findByText(enCommon.desktop_handoff.prompt_title);
  });

  it("does not show the prompt card on reload, in-app new tab, outdated Desktop version, or no recent Desktop usage", async () => {
    // Reload
    setEnvironment({ userAgent: SAFARI_MAC_UA, navigationType: "reload" });
    renderWorkspaceWithCard();
    await act(async () => {});
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(screen.queryByText(enCommon.desktop_handoff.prompt_title)).not.toBeInTheDocument();

    // In-app new tab (same-origin referrer)
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    setEnvironment({
      userAgent: SAFARI_MAC_UA,
      referrer: "https://app.multica.ai/acme/issues",
    });
    renderWorkspaceWithCard();
    await act(async () => {});
    expect(state.listRecentDesktopClients).not.toHaveBeenCalled();
    expect(screen.queryByText(enCommon.desktop_handoff.prompt_title)).not.toBeInTheDocument();

    // Outdated Desktop version (0.17.4 on project link)
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    state.listRecentDesktopClients.mockResolvedValue({
      clients: [
        { os: "macos", version: "0.17.4", last_active_at: new Date().toISOString() },
      ],
    });
    setEnvironment({ userAgent: SAFARI_MAC_UA, path: "/acme/projects/proj-1" });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(enCommon.desktop_handoff.prompt_title)).not.toBeInTheDocument();

    // Never used Desktop
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    state.listRecentDesktopClients.mockResolvedValue({ clients: [] });
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(enCommon.desktop_handoff.prompt_title)).not.toBeInTheDocument();

    // Desktop last used >30 days ago
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    window.sessionStorage.clear();
    state.listRecentDesktopClients.mockResolvedValue({
      clients: [
        {
          os: "macos",
          version: "0.18.0",
          last_active_at: new Date(
            Date.now() - DESKTOP_CONFIRMATION_TTL_MS - 60_000,
          ).toISOString(),
        },
      ],
    });
    setEnvironment({ userAgent: SAFARI_MAC_UA });
    renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(enCommon.desktop_handoff.prompt_title)).not.toBeInTheDocument();
  });

  it("keeps the prompt card across UUID/lowercase canonical rewrites and dismisses when navigating to another issue", async () => {
    const uuidPath = "/acme/issues/cb240efb-154c-42a8-ae92-42b02676feca";
    setEnvironment({ userAgent: SAFARI_MAC_UA, path: `${uuidPath}#comment-c5` });
    const view = renderWorkspaceWithCard();

    await screen.findByText(enCommon.desktop_handoff.prompt_title);

    // UUID canonicalizes to MUL-123: prompt card stays open.
    recordCanonicalPathRewrite(uuidPath, "/acme/issues/MUL-123");
    state.pathname = "/acme/issues/MUL-123";
    view.rerenderSameTree();
    expect(
      screen.getByText(enCommon.desktop_handoff.prompt_title),
    ).toBeInTheDocument();

    // Navigating to a different issue dismisses the prompt card.
    state.pathname = "/acme/issues/MUL-456";
    view.rerenderSameTree();
    await waitFor(() => {
      expect(
        screen.queryByText(enCommon.desktop_handoff.prompt_title),
      ).not.toBeInTheDocument();
    });

    // Lowercase identifier rewritten to canonical case also keeps the prompt card.
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    resetCanonicalPathRewritesForTests();
    window.sessionStorage.clear();
    setEnvironment({ userAgent: SAFARI_MAC_UA, path: "/acme/issues/mul-123#comment-c6" });
    const view2 = renderWorkspaceWithCard();
    await screen.findByText(enCommon.desktop_handoff.prompt_title);

    state.pathname = "/acme/issues/MUL-123";
    view2.rerenderSameTree();
    expect(
      screen.getByText(enCommon.desktop_handoff.prompt_title),
    ).toBeInTheDocument();
  });

  it("keeps the corner card visible when a UUID or lowercase issue URL is canonicalized, and dismisses on navigating to another issue", async () => {
    const uuidPath = "/acme/issues/cb240efb-154c-42a8-ae92-42b02676feca";
    setEnvironment({ path: `${uuidPath}#comment-c1` });
    const view = renderWorkspaceWithCard();

    await screen.findByText(enCommon.desktop_handoff.opening_title);
    expect(hrefSetter).toHaveBeenCalledTimes(1);

    // Issue loads and canonicalizes UUID → MUL-123: card stays open.
    recordCanonicalPathRewrite(uuidPath, "/acme/issues/MUL-123");
    state.pathname = "/acme/issues/MUL-123";
    view.rerenderSameTree();
    expect(
      screen.getByText(enCommon.desktop_handoff.opening_title),
    ).toBeInTheDocument();

    // Navigating to a different issue dismisses the card.
    state.pathname = "/acme/issues/MUL-456";
    view.rerenderSameTree();
    await waitFor(() => {
      expect(
        screen.queryByText(enCommon.desktop_handoff.opening_title),
      ).not.toBeInTheDocument();
    });

    // Lowercase identifier rewritten to canonical case also keeps the card visible.
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    resetCanonicalPathRewritesForTests();
    window.sessionStorage.clear();
    setEnvironment({ path: "/acme/issues/mul-123#comment-c2" });
    const view2 = renderWorkspaceWithCard();
    await screen.findByText(enCommon.desktop_handoff.opening_title);

    state.pathname = "/acme/issues/MUL-123";
    view2.rerenderSameTree();
    expect(
      screen.getByText(enCommon.desktop_handoff.opening_title),
    ).toBeInTheDocument();
  });

  it("still auto-opens when a UUID URL canonicalizes before /api/me/desktop-clients resolves, and aborts if the user moves to another issue", async () => {
    const uuidPath = "/acme/issues/cb240efb-154c-42a8-ae92-42b02676feca";
    let resolveClients!: (value: {
      clients: { os: string; version: string; last_active_at: string }[];
    }) => void;
    state.listRecentDesktopClients.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveClients = resolve;
        }),
    );

    setEnvironment({ path: `${uuidPath}#comment-c7` });
    const view = renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));

    // Issue canonicalizes while desktop-clients request is still in flight.
    recordCanonicalPathRewrite(uuidPath, "/acme/issues/MUL-123");
    setEnvironment({ path: "/acme/issues/MUL-123#comment-c7" });
    view.rerenderSameTree();

    await act(async () => {
      resolveClients({
        clients: [
          { os: "macos", version: "0.18.0", last_active_at: new Date().toISOString() },
        ],
      });
    });

    await waitFor(() => {
      expect(hrefSetter).toHaveBeenCalledWith(
        `multica://open/issue?url=${encodeURIComponent("https://app.multica.ai/acme/issues/MUL-123#comment-c7")}`,
      );
    });
    expect(
      screen.getByText(enCommon.desktop_handoff.opening_title),
    ).toBeInTheDocument();

    // Navigating to a different issue while in flight aborts handoff.
    cleanup();
    vi.clearAllMocks();
    resetInitialAppEntryForTests();
    resetCanonicalPathRewritesForTests();
    window.sessionStorage.clear();
    let resolveSecond!: (value: {
      clients: { os: string; version: string; last_active_at: string }[];
    }) => void;
    state.listRecentDesktopClients.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveSecond = resolve;
        }),
    );
    setEnvironment({ path: `${uuidPath}#comment-c7` });
    const view2 = renderWorkspaceWithCard();
    await waitFor(() => expect(state.listRecentDesktopClients).toHaveBeenCalledTimes(1));

    recordCanonicalPathRewrite(uuidPath, "/acme/issues/MUL-123");
    setEnvironment({ path: "/acme/issues/MUL-456" });
    view2.rerenderSameTree();

    await act(async () => {
      resolveSecond({
        clients: [
          { os: "macos", version: "0.18.0", last_active_at: new Date().toISOString() },
        ],
      });
    });
    expect(hrefSetter).not.toHaveBeenCalled();
    expect(
      screen.queryByText(enCommon.desktop_handoff.opening_title),
    ).not.toBeInTheDocument();
  });

  it("renews Safari browser confirmation on day 29 so day 31 still auto-opens while Desktop stays active", async () => {
    const day = 24 * 60 * 60 * 1000;
    const t0 = Date.UTC(2026, 0, 1, 12, 0, 0);
    const nowSpy = vi.spyOn(Date, "now");

    try {
      // Day 0: user confirms Desktop in Safari.
      nowSpy.mockReturnValue(t0);
      confirmDesktopInstallation(
        { os: "macos", version: "0.17.4", kind: "issue", source: "open_click" },
        t0,
      );

      // Day 29: signed-in external visit in Safari with unchanged Desktop version
      // auto-opens and renews confirmedAt to day 29.
      const day29 = t0 + 29 * day;
      nowSpy.mockReturnValue(day29);
      state.listRecentDesktopClients.mockResolvedValue({
        clients: [
          {
            os: "macos",
            version: "0.17.4",
            last_active_at: new Date(day29 - 60_000).toISOString(),
          },
        ],
      });
      setEnvironment({ userAgent: SAFARI_MAC_UA });
      renderWorkspaceWithCard();
      await waitFor(() => expect(hrefSetter).toHaveBeenCalledTimes(1));
      expect(getConfirmedDesktop("macos", day29)?.confirmedAt).toBe(day29);

      // Day 31: still within 30 days of the day-29 renewal, so Safari keeps auto-opening.
      cleanup();
      vi.clearAllMocks();
      resetInitialAppEntryForTests();
      window.sessionStorage.clear();
      const day31 = t0 + 31 * day;
      nowSpy.mockReturnValue(day31);
      state.listRecentDesktopClients.mockResolvedValue({
        clients: [
          {
            os: "macos",
            version: "0.17.4",
            last_active_at: new Date(day31 - 60_000).toISOString(),
          },
        ],
      });
      setEnvironment({ userAgent: SAFARI_MAC_UA });
      renderWorkspaceWithCard();
      await waitFor(() => expect(hrefSetter).toHaveBeenCalledTimes(1));
      expect(getConfirmedDesktop("macos", day31)?.confirmedAt).toBe(day31);

      // Expires cleanly 30 days after the last renewal if untouched.
      expect(
        getConfirmedDesktop("macos", day31 + DESKTOP_CONFIRMATION_TTL_MS + 1),
      ).toBeNull();
    } finally {
      nowSpy.mockRestore();
    }
  });
});
