import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api/errors";
import { configStore } from "@multica/core/config";
import { I18nProvider } from "@multica/core/i18n/react";
import { peekGoogleOAuthState } from "@multica/views/auth";
import enCommon from "@multica/views/locales/en/common.json";
import enAuth from "@multica/views/locales/en/auth.json";
import enSettings from "@multica/views/locales/en/settings.json";
import type { ReactNode } from "react";

const TEST_RESOURCES = {
  en: { common: enCommon, auth: enAuth, settings: enSettings },
};

function createWrapper() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return ({ children }: { children: ReactNode }) => (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    </I18nProvider>
  );
}

const {
  mockIssueCliToken,
  mockListWorkspaces,
  mockListMyInvitations,
  mockPush,
  mockReplace,
  searchParamsState,
  authStateRef,
} = vi.hoisted(() => ({
  mockIssueCliToken: vi.fn(),
  mockListWorkspaces: vi.fn(),
  mockListMyInvitations: vi.fn(),
  mockPush: vi.fn(),
  mockReplace: vi.fn(),
  searchParamsState: { params: new URLSearchParams() },
  authStateRef: {
    state: {
      sendCode: vi.fn(),
      verifyCode: vi.fn(),
      completeTwoFactor: vi.fn(),
      user: null as null | { id: string; email: string; onboarded_at?: string | null },
      isLoading: false,
    },
  },
}));

// Mock next/navigation — router spies are hoisted so tests can assert
// which navigation (if any) the page issued.
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: mockPush, replace: mockReplace }),
  usePathname: () => "/login",
  useSearchParams: () => searchParamsState.params,
}));

// Mock auth store — shared LoginPage uses getState().sendCode/verifyCode,
// web wrapper uses useAuthStore((s) => s.user/isLoading). Keep the real
// sanitizeNextUrl so the redirect-sanitization rules are exercised rather
// than silently drifting behind a mock reimplementation.
vi.mock("@multica/core/auth", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/auth")>(
      "@multica/core/auth",
    );
  const useAuthStore = Object.assign(
    (selector: (s: typeof authStateRef.state) => unknown) =>
      selector(authStateRef.state),
    { getState: () => authStateRef.state },
  );
  return { ...actual, useAuthStore };
});

// Mock auth-cookie
vi.mock("@/features/auth/auth-cookie", () => ({
  setLoggedInCookie: vi.fn(),
}));

// Mock api
vi.mock("@multica/core/api", () => ({
  api: {
    listWorkspaces: mockListWorkspaces,
    listMyInvitations: mockListMyInvitations,
    verifyCode: vi.fn(),
    setToken: vi.fn(),
    getMe: vi.fn().mockRejectedValue(new Error("unauthenticated")),
    issueCliToken: mockIssueCliToken,
  },
}));

import LoginPage from "./page";

describe("LoginPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    configStore.setState({
      configStatus: "ready",
      allowPrivateCliCallback: false,
      googleClientId: "",
    });
    searchParamsState.params = new URLSearchParams();
    authStateRef.state.user = null;
    authStateRef.state.isLoading = false;
    mockListWorkspaces.mockResolvedValue([]);
    mockListMyInvitations.mockResolvedValue([]);
  });

  it.each([null, { id: "u1", email: "test@multica.ai" }])(
    "blocks invalid CLI callbacks even with an existing session: %j",
    (user) => {
      searchParamsState.params = new URLSearchParams({
        cli_callback: "http://198.18.0.1:46233/callback",
        cli_state: "test-state",
        platform: "desktop",
      });
      authStateRef.state.user = user;
      render(<LoginPage />, { wrapper: createWrapper() });
      expect(screen.getByText("CLI authorization incomplete")).toBeInTheDocument();
      expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
      expect(mockIssueCliToken).not.toHaveBeenCalled();
      expect(mockPush).not.toHaveBeenCalled();
      expect(mockReplace).not.toHaveBeenCalled();
    },
  );

  it("blocks an explicitly empty CLI callback", () => {
    searchParamsState.params = new URLSearchParams({ cli_callback: "" });
    render(<LoginPage />, { wrapper: createWrapper() });
    expect(screen.getByText("CLI authorization incomplete")).toBeInTheDocument();
  });

  it.each([
    "http://10.evil.com/",
    "http://192.168.attacker.net/",
    "http://172.16.x.evil.com/",
    "http://192.168.1.50:9876/callback",
  ])("blocks disallowed CLI callback %s by default", (cb) => {
    searchParamsState.params = new URLSearchParams({ cli_callback: cb });
    render(<LoginPage />, { wrapper: createWrapper() });
    expect(screen.getByText("CLI authorization incomplete")).toBeInTheDocument();
  });

  it("waits while configStatus is idle before deciding an RFC 1918 CLI callback", () => {
    configStore.setState({
      configStatus: "idle",
      allowPrivateCliCallback: false,
    });
    searchParamsState.params = new URLSearchParams({
      cli_callback: "http://192.168.1.50:9876/callback",
    });
    render(<LoginPage />, { wrapper: createWrapper() });
    expect(screen.queryByText("CLI authorization incomplete")).not.toBeInTheDocument();
  });

  it("allows an RFC 1918 CLI callback when allowPrivateCliCallback is enabled", () => {
    configStore.setState({
      configStatus: "ready",
      allowPrivateCliCallback: true,
    });
    searchParamsState.params = new URLSearchParams({
      cli_callback: "http://192.168.1.50:9876/callback",
    });
    render(<LoginPage />, { wrapper: createWrapper() });
    expect(screen.queryByText("CLI authorization incomplete")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Email")).toBeInTheDocument();
  });

  it("forwards desktop_nonce in the multica:// deep link when already signed in", async () => {
    searchParamsState.params = new URLSearchParams({
      platform: "desktop",
      desktop_nonce: "nonce-xyz-123",
    });
    authStateRef.state.user = { id: "u1", email: "test@multica.ai" };
    mockIssueCliToken.mockImplementation(() =>
      Promise.resolve({ token: "handoff-jwt" }),
    );

    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: {
        ...originalLocation,
        set href(value: string) {
          hrefSetter(value);
        },
      },
    });

    try {
      render(<LoginPage />, { wrapper: createWrapper() });
      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith(
          "multica://auth/callback?token=handoff-jwt&nonce=nonce-xyz-123",
        );
      });
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });

  // Shared LoginPage behavior is canonical in
  // packages/views/auth/login-page.test.tsx. This wrapper suite only owns web
  // platform handoff and redirect behavior.

  // Regression: MUL-1080 — if the user is already authenticated on the web
  // and the Desktop app redirects them to /login?platform=desktop, the web
  // must exchange the cookie session for a bearer token and hand it off via
  // the multica:// deep link, not silently redirect to the workspace page.
  it("mints a token and deep-links to Desktop when already logged in with platform=desktop", async () => {
    searchParamsState.params = new URLSearchParams({ platform: "desktop" });
    authStateRef.state.user = { id: "u1", email: "test@multica.ai" };
    mockIssueCliToken.mockImplementation(() =>
      Promise.resolve({ token: "handoff-jwt" }),
    );

    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...originalLocation, set href(value: string) { hrefSetter(value); } },
    });

    try {
      render(<LoginPage />, { wrapper: createWrapper() });

      await waitFor(() => {
        expect(mockIssueCliToken).toHaveBeenCalledTimes(1);
      });
      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith(
          "multica://auth/callback?token=handoff-jwt",
        );
      });
      expect(
        await screen.findByRole("button", { name: "Open Multica Desktop" }),
      ).toBeInTheDocument();
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });

  // The second step of a form sign-in ends in the same store session a plain
  // email code does, so the Desktop handoff that watches for it still runs.
  it("hands off to Desktop once a form sign-in completes its second step", async () => {
    searchParamsState.params = new URLSearchParams({
      platform: "desktop",
      desktop_nonce: "nonce-1",
    });
    authStateRef.state.sendCode.mockResolvedValue(undefined);
    authStateRef.state.verifyCode.mockRejectedValue(
      new ApiError("two-step verification required", 403, "Forbidden", {
        code: "two_factor_required",
        challenge: "challenge-1",
        methods: ["totp", "recovery_code"],
        expires_in: 600,
      }),
    );
    authStateRef.state.completeTwoFactor.mockImplementation(async () => {
      authStateRef.state.user = { id: "u1", email: "test@multica.ai" };
      return authStateRef.state.user;
    });
    mockIssueCliToken.mockResolvedValue({ token: "handoff-jwt" });

    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...originalLocation, set href(value: string) { hrefSetter(value); } },
    });

    try {
      const { rerender } = render(<LoginPage />, { wrapper: createWrapper() });
      const user = userEvent.setup();
      await user.type(screen.getByLabelText("Email"), "test@multica.ai");
      await user.click(screen.getByRole("button", { name: "Continue" }));
      await screen.findByText("Check your email");
      await user.type(screen.getByRole("textbox", { hidden: true }), "123456");

      await user.type(await screen.findByLabelText("Authenticator code"), "654321");
      await waitFor(() => {
        expect(authStateRef.state.completeTwoFactor).toHaveBeenCalledWith("challenge-1", {
          method: "totp",
          code: "654321",
        });
      });
      // Nothing is handed to Desktop before there is a session.
      expect(mockIssueCliToken).not.toHaveBeenCalled();

      // The mocked store is not reactive; a real one re-renders the page here.
      rerender(<LoginPage />);

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith(
          "multica://auth/callback?token=handoff-jwt&nonce=nonce-1",
        );
      });
      expect(mockPush).not.toHaveBeenCalled();
      expect(mockReplace).not.toHaveBeenCalled();
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
      authStateRef.state.sendCode.mockReset();
      authStateRef.state.verifyCode.mockReset();
      authStateRef.state.completeTwoFactor.mockReset();
      mockIssueCliToken.mockReset();
      // input-otp leaves short selection-sync timers behind; let them fire
      // while this test still owns the jsdom window.
      await new Promise<void>((resolve) => setTimeout(resolve, 100));
    }
  });

  // Desktop sends the person here with method=passkey when the sign-in they
  // chose needs a passkey. A session this browser already has may belong to
  // another account than that passkey, so it is not handed over unasked.
  describe("Desktop sign-in with a passkey", () => {
    const hrefSetter = vi.fn();
    const originalLocation = window.location;

    beforeEach(() => {
      hrefSetter.mockReset();
      Object.defineProperty(window, "location", {
        configurable: true,
        value: { ...originalLocation, set href(value: string) { hrefSetter(value); } },
      });
      searchParamsState.params = new URLSearchParams({
        platform: "desktop",
        desktop_nonce: "nonce-pk",
        method: "passkey",
      });
      mockIssueCliToken.mockResolvedValue({ token: "handoff-jwt" });
      authStateRef.state.sendCode.mockResolvedValue(undefined);
    });

    afterEach(async () => {
      Object.defineProperty(window, "location", { configurable: true, value: originalLocation });
      authStateRef.state.sendCode.mockReset();
      authStateRef.state.verifyCode.mockReset();
      mockIssueCliToken.mockReset();
      // input-otp leaves short selection-sync timers behind; let them fire
      // while this test still owns the jsdom window.
      await new Promise<void>((resolve) => setTimeout(resolve, 100));
    });

    // Signs in through the form as `account`, the way a passkey or an email
    // code ends: the store holds the new session before onSuccess runs.
    async function signInAs(account: { id: string; email: string }) {
      authStateRef.state.verifyCode.mockImplementation(async () => {
        authStateRef.state.user = account;
      });
      const user = userEvent.setup();
      await user.type(screen.getByLabelText("Email"), account.email);
      await user.click(screen.getByRole("button", { name: "Continue" }));
      await screen.findByText("Check your email");
      await user.type(screen.getByRole("textbox", { hidden: true }), "123456");
    }

    it("shows whose session the browser has instead of handing it over", async () => {
      authStateRef.state.user = { id: "u-b", email: "b@multica.ai" };
      render(<LoginPage />, { wrapper: createWrapper() });

      expect(await screen.findByText("This browser is signed in as b@multica.ai.")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Use a different account" })).toBeInTheDocument();
      expect(mockIssueCliToken).not.toHaveBeenCalled();
      expect(hrefSetter).not.toHaveBeenCalled();

      await userEvent.setup().click(screen.getByRole("button", { name: "Continue with this account" }));

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith("multica://auth/callback?token=handoff-jwt&nonce=nonce-pk");
      });
      expect(mockIssueCliToken).toHaveBeenCalledTimes(1);
    });

    it("hands over the account the person signs in to after choosing a different one", async () => {
      authStateRef.state.user = { id: "u-b", email: "b@multica.ai" };
      render(<LoginPage />, { wrapper: createWrapper() });

      await userEvent.setup().click(await screen.findByRole("button", { name: "Use a different account" }));

      // The sign-in page, with the first session still untouched.
      expect(screen.getByLabelText("Email")).toBeInTheDocument();
      expect(mockIssueCliToken).not.toHaveBeenCalled();

      await signInAs({ id: "u-a", email: "a@multica.ai" });

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith("multica://auth/callback?token=handoff-jwt&nonce=nonce-pk");
      });
      // Asked for once, after the new sign-in: never for the session found
      // on arrival.
      expect(mockIssueCliToken).toHaveBeenCalledTimes(1);
      expect(authStateRef.state.user).toEqual({ id: "u-a", email: "a@multica.ai" });
      expect(mockPush).not.toHaveBeenCalled();
      expect(mockReplace).not.toHaveBeenCalled();
    });

    // The hand-off must not wait on the sign-in form reporting back: a
    // session for another account than the one found here was signed in to
    // on this page.
    it("hands over a different account signed in to here even when the form never reports back", async () => {
      authStateRef.state.user = { id: "u-b", email: "b@multica.ai" };
      mockListWorkspaces.mockRejectedValue(new Error("workspace list unavailable"));
      const { rerender } = render(<LoginPage />, { wrapper: createWrapper() });

      await userEvent.setup().click(await screen.findByRole("button", { name: "Use a different account" }));
      await signInAs({ id: "u-a", email: "a@multica.ai" });
      await waitFor(() => expect(mockListWorkspaces).toHaveBeenCalled());
      expect(mockIssueCliToken).not.toHaveBeenCalled();
      // The mocked store is not reactive; a real one re-renders the page here.
      rerender(<LoginPage />);

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith("multica://auth/callback?token=handoff-jwt&nonce=nonce-pk");
      });
      expect(mockIssueCliToken).toHaveBeenCalledTimes(1);
    });

    // Google sends the person away and back; on return the sign-in page still
    // has to know the session found here was turned down.
    it("sends Google back to the callback under the base path", async () => {
      vi.stubEnv("NEXT_PUBLIC_BASE_PATH", "/multica");
      try {
        configStore.setState({ googleClientId: "google-client-1" });
        authStateRef.state.user = { id: "u-b", email: "b@multica.ai" };
        render(<LoginPage />, { wrapper: createWrapper() });

        const user = userEvent.setup();
        await user.click(await screen.findByRole("button", { name: "Use a different account" }));
        await user.click(screen.getByRole("button", { name: "Continue with Google" }));

        const googleUrl = new URL(hrefSetter.mock.calls[0]![0] as string);
        expect(new URL(googleUrl.searchParams.get("redirect_uri")!).pathname).toBe(
          "/multica/auth/callback",
        );
      } finally {
        vi.unstubAllEnvs();
      }
    });

    it("keeps the passkey sign-in in the state sent through Google", async () => {
      configStore.setState({ googleClientId: "google-client-1" });
      authStateRef.state.user = { id: "u-b", email: "b@multica.ai" };
      render(<LoginPage />, { wrapper: createWrapper() });

      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: "Use a different account" }));
      await user.click(screen.getByRole("button", { name: "Continue with Google" }));

      expect(hrefSetter).toHaveBeenCalledTimes(1);
      const googleUrl = new URL(hrefSetter.mock.calls[0]![0] as string);
      expect(googleUrl.origin).toBe("https://accounts.google.com");
      expect(peekGoogleOAuthState(googleUrl.searchParams.get("state"))).toMatchObject({
        platform: "desktop",
        desktopNonce: "nonce-pk",
        desktopMethod: "passkey",
      });
      expect(mockIssueCliToken).not.toHaveBeenCalled();
    });

    it("hands over a sign-in made here without asking, when the browser had no session", async () => {
      const { rerender } = render(<LoginPage />, { wrapper: createWrapper() });

      await signInAs({ id: "u-a", email: "a@multica.ai" });
      await waitFor(() => expect(mockListWorkspaces).toHaveBeenCalled());
      // The mocked store is not reactive; a real one re-renders the page here.
      rerender(<LoginPage />);

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith("multica://auth/callback?token=handoff-jwt&nonce=nonce-pk");
      });
      expect(screen.queryByRole("button", { name: "Use a different account" })).not.toBeInTheDocument();
    });
  });

  // Regression: #5009 — the "already authenticated on arrival" effect used to
  // fire for fresh form logins too. verifyCode writes `user` while handleVerify
  // is still fetching the workspace list, so the effect read an empty cache and
  // raced handleSuccess with replace("/workspaces/new"); depending on the
  // interleaving the user could end up stuck on the create-workspace page
  // despite having workspaces.
  describe("post-login redirect ownership (#5009)", () => {
    const onboardedUser = {
      id: "u1",
      email: "test@multica.ai",
      onboarded_at: "2026-01-01T00:00:00Z",
    };

    it("does not redirect from the arrival effect when the user logs in via the form", async () => {
      // Auth settles as logged-out first — the page latches "any user from
      // now on came from the form".
      const wrapper = createWrapper();
      const { rerender } = render(<LoginPage />, { wrapper });
      // verifyCode set the user; the workspace list fetch is still in flight
      // (cache cold). The arrival effect must stay silent — handleSuccess
      // owns this navigation.
      authStateRef.state.user = onboardedUser;
      rerender(<LoginPage />);

      await act(async () => {});
      expect(mockReplace).not.toHaveBeenCalled();
      expect(mockPush).not.toHaveBeenCalled();
      expect(mockListWorkspaces).not.toHaveBeenCalled();
    });

    it("fetches the workspace list before redirecting a visitor who arrived authenticated", async () => {
      // Cold Query cache on a fresh page load: reading it would say "no
      // workspaces" and misroute to /workspaces/new. The effect must fetch.
      authStateRef.state.user = onboardedUser;
      mockListWorkspaces.mockResolvedValue([{ id: "ws-1", slug: "acme" }]);

      render(<LoginPage />, { wrapper: createWrapper() });

      await waitFor(() => {
        expect(mockReplace).toHaveBeenCalledWith("/acme/issues");
      });
      expect(mockListWorkspaces).toHaveBeenCalledTimes(1);
    });

    it("still honors ?next= for a visitor who arrived authenticated", async () => {
      searchParamsState.params = new URLSearchParams({
        next: "/invite/abc",
      });
      authStateRef.state.user = onboardedUser;

      render(<LoginPage />, { wrapper: createWrapper() });

      await waitFor(() => {
        expect(mockReplace).toHaveBeenCalledWith("/invite/abc");
      });
      expect(mockListWorkspaces).not.toHaveBeenCalled();
    });
  });

  describe("Desktop open link on sign-in page", () => {
    const originalNavigator = window.navigator;
    const originalLocation = window.location;

    afterEach(() => {
      window.localStorage.clear();
      Object.defineProperty(window, "navigator", {
        configurable: true,
        value: originalNavigator,
      });
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    });

    it("offers Open MUL-123 in Desktop for a supported detail next URL and confirms Desktop on click", async () => {
      const hrefSetter = vi.fn();
      Object.defineProperty(window, "navigator", {
        configurable: true,
        value: {
          platform: "MacIntel",
          userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/131.0.0.0",
          maxTouchPoints: 0,
        },
      });
      Object.defineProperty(window, "location", {
        configurable: true,
        value: {
          ...originalLocation,
          origin: "https://app.multica.ai",
          set href(v: string) {
            hrefSetter(v);
          },
        },
      });
      searchParamsState.params = new URLSearchParams({
        next: "/acme/issues/MUL-123#comment-c1",
      });

      render(<LoginPage />, { wrapper: createWrapper() });

      expect(await screen.findByText("Already have Desktop?")).toBeInTheDocument();
      const button = screen.getByRole("button", { name: "Open MUL-123 in Desktop" });
      await userEvent.setup().click(button);

      expect(hrefSetter).toHaveBeenCalledWith(
        `multica://open/issue?url=${encodeURIComponent("https://app.multica.ai/acme/issues/MUL-123#comment-c1")}`,
      );
      expect(window.localStorage.getItem("multica_desktop_confirmed")).toContain(
        '"os":"macos"',
      );
    });

    it("does not show the desktop open link on iPad or mobile browsers", async () => {
      Object.defineProperty(window, "navigator", {
        configurable: true,
        value: {
          platform: "MacIntel",
          userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
          maxTouchPoints: 5,
        },
      });
      searchParamsState.params = new URLSearchParams({
        next: "/acme/issues/MUL-123",
      });

      render(<LoginPage />, { wrapper: createWrapper() });
      await act(async () => {});

      expect(screen.queryByText("Already have Desktop?")).not.toBeInTheDocument();
      expect(screen.getByText("Prefer the desktop app?")).toBeInTheDocument();
    });

    it("records browser confirmation when Desktop starts web sign-in", async () => {
      Object.defineProperty(window, "navigator", {
        configurable: true,
        value: {
          platform: "MacIntel",
          userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/131.0.0.0",
          maxTouchPoints: 0,
        },
      });
      searchParamsState.params = new URLSearchParams({
        platform: "desktop",
        desktop_nonce: "nonce-confirm",
      });

      render(<LoginPage />, { wrapper: createWrapper() });

      await waitFor(() => {
        expect(window.localStorage.getItem("multica_desktop_confirmed")).toContain(
          '"source":"desktop_login"',
        );
      });
    });
  });
});
