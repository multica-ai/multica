import { describe, it, expect, vi, beforeEach, afterAll } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SupportedLocale } from "@multica/core/i18n";
import { I18nProvider } from "@multica/core/i18n/react";
import { configStore } from "@multica/core/config";
import { paths } from "@multica/core/paths";
import { RESOURCES } from "@multica/views/locales";
import { ApiError } from "@multica/core/api";
import {
  createGoogleOAuthState,
  type GoogleOAuthStateMetadata,
} from "@multica/views/auth";

const {
  mockPush,
  mockRouter,
  mockSearchParams,
  mockLoginWithGoogle,
  mockCompleteTwoFactor,
  mockListWorkspaces,
  mockListMyInvitations,
  mockSetQueryData,
  mockQueryClient,
  mockPasskeysUsable,
  mockGetPasskey,
} = vi.hoisted(() => {
  const mockPush = vi.fn();
  const mockSetQueryData = vi.fn();
  return {
    mockPush,
    mockRouter: { push: mockPush },
    mockSearchParams: new URLSearchParams(),
    mockLoginWithGoogle: vi.fn(),
    mockCompleteTwoFactor: vi.fn(),
    mockListWorkspaces: vi.fn(),
    mockListMyInvitations: vi.fn(),
    mockSetQueryData,
    mockQueryClient: { setQueryData: mockSetQueryData },
    mockPasskeysUsable: vi.fn(() => false),
    mockGetPasskey: vi.fn(),
  };
});

// The browser's side of a passkey never runs here: the module that talks to
// WebAuthn is replaced whole.
vi.mock("@multica/views/auth/passkey", () => ({
  passkeysUsable: mockPasskeysUsable,
  getPasskey: mockGetPasskey,
  createPasskey: vi.fn(),
  isPasskeyPromptDismissed: (err: unknown) => err instanceof Error && err.name === "NotAllowedError",
  isPasskeyAlreadyOnDevice: (err: unknown) => err instanceof Error && err.name === "InvalidStateError",
}));

vi.mock("@multica/core/logger", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/logger")>(
      "@multica/core/logger",
    );
  return {
    ...actual,
    createLogger: () => ({
      debug: vi.fn(),
      info: vi.fn(),
      warn: vi.fn(),
      error: vi.fn(),
    }),
  };
});

const makeUser = (
  overrides: Partial<{
    email: string;
    onboarded_at: string | null;
    onboarding_questionnaire: Record<string, unknown>;
  }> = {},
) => ({
  id: "user-1",
  name: "Test",
  email: "test@multica.ai",
  avatar_url: null,
  onboarded_at: null,
  onboarding_questionnaire: { source: ["search"] },
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  ...overrides,
});

vi.mock("next/navigation", () => ({
  useRouter: () => mockRouter,
  useSearchParams: () => mockSearchParams,
}));

vi.mock("@tanstack/react-query", () => ({
  useQueryClient: () => mockQueryClient,
}));

// Preserve the real sanitizeNextUrl so the "drop unsafe ?next=" behavior is
// exercised rather than silently diverging from the source of truth.
vi.mock("@multica/core/auth", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/auth")>(
      "@multica/core/auth",
    );
  return {
    ...actual,
    useAuthStore: (selector: (s: unknown) => unknown) =>
      selector({
        loginWithGoogle: mockLoginWithGoogle,
        completeTwoFactor: mockCompleteTwoFactor,
      }),
  };
});

vi.mock("@multica/core/workspace/queries", () => ({
  workspaceKeys: {
    list: () => ["workspaces"],
    myInvitations: () => ["invitations", "mine"],
  },
}));

vi.mock("@multica/core/api", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/api")>(
    "@multica/core/api",
  );
  return {
    ...actual,
    api: {
      listWorkspaces: mockListWorkspaces,
      listMyInvitations: mockListMyInvitations,
      googleLogin: vi.fn(),
      verifyTwoFactorLogin: vi.fn(),
      beginTwoFactorLoginPasskey: vi.fn(),
    },
  };
});

import CallbackPage from "./page";

function renderCallback(locale: SupportedLocale = "en") {
  return render(
    <I18nProvider locale={locale} resources={RESOURCES}>
      <CallbackPage />
    </I18nProvider>,
  );
}

function seedOAuthState(metadata: GoogleOAuthStateMetadata = {}): string {
  const state = createGoogleOAuthState(metadata);
  mockSearchParams.set("state", state);
  return state;
}

describe("CallbackPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.sessionStorage.clear();
    configStore.setState({
      configStatus: "ready",
      allowPrivateCliCallback: false,
    });
    // Reset the source-backfill dismiss counter so a test that writes
    // it doesn't leak state into the next test (and the next test
    // doesn't inherit a cap-reached state from a previous run).
    for (let i = window.localStorage.length - 1; i >= 0; i--) {
      const k = window.localStorage.key(i);
      if (k && k.startsWith("multica.source_backfill.dismiss.")) {
        window.localStorage.removeItem(k);
      }
    }
    // Snapshot keys before deleting — forEach + delete skips entries because
    // the iteration index advances while the underlying list shrinks.
    Array.from(mockSearchParams.keys()).forEach((k) =>
      mockSearchParams.delete(k),
    );
    mockSearchParams.set("code", "test-code");
    seedOAuthState();
    mockLoginWithGoogle.mockResolvedValue(makeUser());
    mockListWorkspaces.mockResolvedValue([]);
    mockListMyInvitations.mockResolvedValue([]);
  });

  it("rejects callback when state is missing without calling /auth/google", async () => {
    const { api: mockedApi } = await import("@multica/core/api");
    mockSearchParams.delete("state");

    renderCallback("en");

    expect(
      await screen.findByText(/session state is missing or expired/i),
    ).toBeInTheDocument();
    expect(mockLoginWithGoogle).not.toHaveBeenCalled();
    expect(mockedApi.googleLogin).not.toHaveBeenCalled();
    expect(mockPush).not.toHaveBeenCalled();
  });

  it.each([
    "forged-random-state",
    "cli_callback:http://10.evil.com/",
    "cli_callback:http://127.0.0.1:46233/callback,cli_state:abc",
    "platform:desktop",
  ])(
    "rejects callback when state does not match sessionStorage (%s) without calling /auth/google",
    async (forgedState) => {
      const { api: mockedApi } = await import("@multica/core/api");
      mockSearchParams.set("state", forgedState);

      renderCallback("zh-Hans");

      expect(
        await screen.findByText(/登录状态校验失败/),
      ).toBeInTheDocument();
      expect(mockLoginWithGoogle).not.toHaveBeenCalled();
      expect(mockedApi.googleLogin).not.toHaveBeenCalled();
      expect(mockPush).not.toHaveBeenCalled();
    },
  );

  it("renders callback errors in the selected locale", async () => {
    mockSearchParams.delete("code");

    renderCallback("zh-Hans");

    expect(await screen.findByText("登录失败")).toBeInTheDocument();
    expect(screen.getByText("缺少授权码")).toBeInTheDocument();
    expect(screen.getByText("返回登录")).toBeInTheDocument();
  });

  it("shows access denied before checking for a missing authorization code", async () => {
    mockSearchParams.delete("code");
    mockSearchParams.set("error", "access_denied");

    renderCallback("zh-Hans");

    expect(await screen.findByText("访问被拒绝")).toBeInTheDocument();
    expect(screen.queryByText("缺少授权码")).not.toBeInTheDocument();
    expect(mockLoginWithGoogle).not.toHaveBeenCalled();
  });

  it("renders a localized generic failure instead of a raw English error", async () => {
    mockLoginWithGoogle.mockRejectedValue(
      new Error("upstream authentication failed"),
    );

    renderCallback("zh-Hans");

    expect(await screen.findByText("无法完成登录，请重试。")).toBeInTheDocument();
    expect(
      screen.queryByText("upstream authentication failed"),
    ).not.toBeInTheDocument();
  });

  it("localizes a stable login error code", async () => {
    mockLoginWithGoogle.mockRejectedValue(
      new ApiError("English fallback", 403, "Forbidden", {
        code: "signup_prohibited",
      }),
    );

    renderCallback("zh-Hans");

    expect(
      await screen.findByText("此自托管实例已禁止用户注册。"),
    ).toBeInTheDocument();
    expect(screen.queryByText("English fallback")).not.toBeInTheDocument();
  });

  it("preserves an actionable uncoded 4xx message from an older server", async () => {
    mockLoginWithGoogle.mockRejectedValue(
      new ApiError("legacy client error", 403, "Forbidden"),
    );

    renderCallback("zh-Hans");

    expect(await screen.findByText("legacy client error")).toBeInTheDocument();
  });

  it("retranslates a missing-email response without repeating the single-use code exchange", async () => {
    mockLoginWithGoogle.mockRejectedValue(
      new ApiError("Google did not provide an email address", 400, "Bad Request", {
        code: "google_account_no_email",
      }),
    );

    const view = renderCallback("zh-Hans");
    expect(
      await screen.findByText("Google 未提供本次登录所需的邮箱地址。"),
    ).toBeInTheDocument();

    view.rerender(
      <I18nProvider locale="ja" resources={RESOURCES}>
        <CallbackPage />
      </I18nProvider>,
    );

    expect(
      await screen.findByText("Googleから今回のログインに必要なメールアドレスが提供されませんでした。"),
    ).toBeInTheDocument();
    expect(mockLoginWithGoogle).toHaveBeenCalledTimes(1);
    expect(mockPush).not.toHaveBeenCalled();
  });

  // The response matrix lives in callback-error.test.ts; this covers page wiring.
  it("does not turn a provider failure into a user diagnosis even if it carries a known code", async () => {
    mockLoginWithGoogle.mockRejectedValue(
      new ApiError("internal provider detail", 502, "Bad Gateway", {
        code: "oauth_code_invalid",
      }),
    );

    renderCallback("zh-Hans");

    expect(await screen.findByText("无法完成登录，请重试。")).toBeInTheDocument();
    expect(screen.queryByText("internal provider detail")).not.toBeInTheDocument();
  });

  it.each<[string, GoogleOAuthStateMetadata]>([
    ["Desktop", { platform: "desktop", desktopNonce: "nonce-1" }],
    [
      "CLI",
      {
        cliCallback: "http://127.0.0.1:46233/callback",
        cliState: "test",
      },
    ],
  ])(
    "uses the same localized error handling for the %s callback",
    async (_flow, metadata) => {
      const { api: mockedApi } = await import("@multica/core/api");
      vi.mocked(mockedApi.googleLogin).mockRejectedValue(
        new ApiError("English fallback", 403, "Forbidden", {
          code: "signup_prohibited",
        }),
      );
      seedOAuthState(metadata);

      renderCallback("zh-Hans");

      expect(
        await screen.findByText("此自托管实例已禁止用户注册。"),
      ).toBeInTheDocument();
      expect(mockedApi.googleLogin).toHaveBeenCalledTimes(1);
      expect(mockLoginWithGoogle).not.toHaveBeenCalled();
      expect(mockPush).not.toHaveBeenCalled();
    },
  );

  it("unonboarded user honors a safe next= (e.g. /invite/{id}) so invitees aren't trapped", async () => {
    seedOAuthState({ next: "/invite/abc123" });
    renderCallback();
    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith("/invite/abc123");
    });
    expect(mockPush).not.toHaveBeenCalledWith(paths.onboarding());
    // nextUrl is a fast path — listMyInvitations should not be queried.
    expect(mockListMyInvitations).not.toHaveBeenCalled();
  });

  it("unonboarded user with no next= and no pending invitations lands on /onboarding", async () => {
    renderCallback();
    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith(paths.onboarding());
    });
    expect(mockListMyInvitations).toHaveBeenCalled();
  });

  it("unonboarded user with pending invitations lands on /invitations", async () => {
    mockListMyInvitations.mockResolvedValue([
      {
        id: "inv-1",
        workspace_id: "ws-1",
        workspace_name: "Acme",
        role: "member",
        status: "pending",
      },
    ]);
    renderCallback();
    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith(paths.invitations());
    });
    expect(mockPush).not.toHaveBeenCalledWith(paths.onboarding());
  });

  it("exchanges the code with the redirect URI under the base path", async () => {
    vi.stubEnv("NEXT_PUBLIC_BASE_PATH", "/multica");
    try {
      mockLoginWithGoogle.mockResolvedValue(makeUser({ onboarded_at: "2026-01-01T00:00:00Z" }));
      renderCallback();
      await waitFor(() =>
        expect(mockLoginWithGoogle).toHaveBeenCalledWith(
          expect.any(String),
          `${window.location.origin}/multica/auth/callback`,
        ),
      );
    } finally {
      vi.unstubAllEnvs();
    }
  });

  it("onboarded user with workspace lands in that workspace", async () => {
    mockLoginWithGoogle.mockResolvedValue(
      makeUser({ onboarded_at: "2026-01-01T00:00:00Z" }),
    );
    mockListWorkspaces.mockResolvedValue([
      {
        id: "ws-1",
        name: "Acme",
        slug: "acme",
        description: null,
        context: null,
        settings: {},
        repos: [],
        issue_prefix: "ACME",
        avatar_url: null,
        created_at: "",
        updated_at: "",
      },
    ]);
    renderCallback();
    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith(paths.workspace("acme").issues());
    });
    // Already-onboarded users skip the listMyInvitations check; new invites
    // surface in the sidebar instead of the wall.
    expect(mockListMyInvitations).not.toHaveBeenCalled();
  });

  it("onboarded user ignores unsafe next= targets and lands on the default destination", async () => {
    mockLoginWithGoogle.mockResolvedValue(
      makeUser({ onboarded_at: "2026-01-01T00:00:00Z" }),
    );
    seedOAuthState({ next: "https://evil.example" });

    renderCallback();

    await waitFor(() => {
      expect(mockPush).toHaveBeenCalled();
    });
    expect(mockPush).not.toHaveBeenCalledWith("https://evil.example");
  });

  it("onboarded user honors a safe next= target (e.g. /invite/{id})", async () => {
    mockLoginWithGoogle.mockResolvedValue(
      makeUser({ onboarded_at: "2026-01-01T00:00:00Z" }),
    );
    seedOAuthState({ next: "/invite/abc123" });

    renderCallback();

    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith("/invite/abc123");
    });
  });

  it("falls through to /onboarding when listMyInvitations errors", async () => {
    mockListMyInvitations.mockRejectedValue(new Error("network"));
    renderCallback();
    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith(paths.onboarding());
    });
  });

  it("shows CLI confirmation with target host after Google OAuth and only redirects on click", async () => {
    const { api: mockedApi } = await import("@multica/core/api");
    const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;

    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      writable: true,
      value: {
        ...originalLocation,
        set href(value: string) {
          hrefSetter(value);
        },
      },
    });

    try {
      seedOAuthState({
        cliCallback: "http://127.0.0.1:46233/callback",
        cliState: "abc123",
      });
      mockGoogleLogin.mockResolvedValue({
        token: "cli-jwt-token",
        user: makeUser({ email: "cli-user@multica.ai" }),
      });

      renderCallback();

      await waitFor(() => {
        expect(mockGoogleLogin).toHaveBeenCalledWith(
          "test-code",
          expect.stringContaining("/auth/callback"),
        );
      });

      expect(await screen.findByText("Authorize CLI")).toBeInTheDocument();
      expect(screen.getByText(/cli-user@multica\.ai/)).toBeInTheDocument();
      expect(screen.getByTestId("cli-callback-host")).toHaveTextContent(
        "127.0.0.1:46233",
      );
      // Must NOT auto-redirect before user confirmation!
      expect(hrefSetter).not.toHaveBeenCalled();

      fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

      expect(hrefSetter).toHaveBeenCalledWith(
        "http://127.0.0.1:46233/callback?token=cli-jwt-token&state=abc123",
      );
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });

  it("cancelling CLI confirmation after Google OAuth returns to login without sending token", async () => {
    const { api: mockedApi } = await import("@multica/core/api");
    const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      writable: true,
      value: {
        ...originalLocation,
        set href(value: string) {
          hrefSetter(value);
        },
      },
    });

    try {
      seedOAuthState({
        cliCallback: "http://127.0.0.1:46233/callback",
        cliState: "abc123",
      });
      mockGoogleLogin.mockResolvedValue({
        token: "cli-jwt-token",
        user: makeUser({ email: "cli-user@multica.ai" }),
      });

      renderCallback();
      expect(await screen.findByText("Authorize CLI")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

      expect(hrefSetter).not.toHaveBeenCalled();
      expect(mockPush).toHaveBeenCalledWith(paths.login());
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });

  it("includes desktopNonce in multica:// deep link for Desktop Google OAuth", async () => {
    const { api: mockedApi } = await import("@multica/core/api");
    const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      writable: true,
      value: {
        ...originalLocation,
        set href(value: string) {
          hrefSetter(value);
        },
      },
    });

    try {
      seedOAuthState({
        platform: "desktop",
        desktopNonce: "desktop-nonce-999",
      });
      mockGoogleLogin.mockResolvedValue({
        token: "desktop-jwt",
        user: makeUser(),
      });

      renderCallback();

      await waitFor(() => {
        expect(hrefSetter).toHaveBeenCalledWith(
          "multica://auth/callback?token=desktop-jwt&nonce=desktop-nonce-999",
        );
      });
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });

  it.each([
    "https://evil.com/callback",
    "http://10.evil.com/callback",
    "http://192.168.attacker.net/callback",
    "http://172.16.x.evil.com/callback",
    "http://192.168.1.10:46233/callback",
    "http://198.18.0.1:46233/callback",
    "",
  ])(
    "blocks an invalid CLI callback stored in OAuth state without calling /auth/google: %s",
    async (cliCallback) => {
      const { api: mockedApi } = await import("@multica/core/api");
      seedOAuthState({ cliCallback, cliState: "abc" });
      renderCallback();
      expect(
        await screen.findByText("CLI authorization incomplete"),
      ).toBeInTheDocument();
      expect(mockLoginWithGoogle).not.toHaveBeenCalled();
      expect(mockedApi.googleLogin).not.toHaveBeenCalled();
      expect(mockPush).not.toHaveBeenCalled();
    },
  );

  it("waits while configStatus is idle without consuming OAuth state, then succeeds once allowPrivateCliCallback loads", async () => {
    const { api: mockedApi } = await import("@multica/core/api");
    const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
    configStore.setState({
      configStatus: "idle",
      allowPrivateCliCallback: false,
    });
    seedOAuthState({
      cliCallback: "http://192.168.1.50:46233/callback",
      cliState: "lan-state",
    });
    mockGoogleLogin.mockResolvedValue({
      token: "lan-jwt",
      user: makeUser({ email: "lan@multica.ai" }),
    });

    renderCallback();
    expect(screen.queryByText("CLI authorization incomplete")).not.toBeInTheDocument();
    expect(mockGoogleLogin).not.toHaveBeenCalled();

    act(() => {
      configStore.setState({
        configStatus: "ready",
        allowPrivateCliCallback: true,
      });
    });

    expect(await screen.findByText("Authorize CLI")).toBeInTheDocument();
    expect(screen.getByTestId("cli-callback-host")).toHaveTextContent(
      "192.168.1.50:46233",
    );
  });

  it("allows an RFC 1918 CLI callback when allowPrivateCliCallback is enabled", async () => {
    const { api: mockedApi } = await import("@multica/core/api");
    const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
    act(() => {
      configStore.setState({
        configStatus: "ready",
        allowPrivateCliCallback: true,
      });
    });
    seedOAuthState({
      cliCallback: "http://192.168.1.50:46233/callback",
      cliState: "lan-state",
    });
    mockGoogleLogin.mockResolvedValue({
      token: "lan-jwt",
      user: makeUser({ email: "lan@multica.ai" }),
    });

    renderCallback();

    expect(await screen.findByText("Authorize CLI")).toBeInTheDocument();
    expect(screen.getByTestId("cli-callback-host")).toHaveTextContent(
      "192.168.1.50:46233",
    );
  });

  it("shows CLI confirmation even when state also contains platform:desktop", async () => {
    // cli_callback takes precedence over platform:desktop — the CLI flow
    // is a specific user intent that should not be derailed by desktop flag.
    const { api: mockedApi } = await import("@multica/core/api");
    const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;

    const hrefSetter = vi.fn();
    const originalLocation = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      writable: true,
      value: {
        ...originalLocation,
        set href(value: string) {
          hrefSetter(value);
        },
      },
    });

    try {
      seedOAuthState({
        platform: "desktop",
        cliCallback: "http://localhost:12345/callback",
        cliState: "mystate",
      });
      mockGoogleLogin.mockResolvedValue({
        token: "mixed-jwt",
        user: makeUser({ email: "mixed@multica.ai" }),
      });

      renderCallback();

      expect(await screen.findByText("Authorize CLI")).toBeInTheDocument();
      expect(screen.getByTestId("cli-callback-host")).toHaveTextContent(
        "localhost:12345",
      );
      expect(hrefSetter).not.toHaveBeenCalled();

      fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

      expect(hrefSetter).toHaveBeenCalledWith(
        "http://localhost:12345/callback?token=mixed-jwt&state=mystate",
      );
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });

  it("onboarded users with missing source land in the workspace; the source-backfill modal is mounted there", async () => {
    // Source attribution backfill is now an in-workspace modal — see
    // `<SourceBackfillModal />` mounted inside `DashboardLayout`. The
    // callback page is intentionally agnostic about it.
    mockLoginWithGoogle.mockResolvedValue(
      makeUser({
        onboarded_at: "2026-01-01T00:00:00Z",
        onboarding_questionnaire: {},
      }),
    );
    mockListWorkspaces.mockResolvedValue([
      {
        id: "ws-1",
        name: "Acme",
        slug: "acme",
        description: null,
        context: null,
        settings: {},
        repos: [],
        issue_prefix: "ACME",
        created_at: "",
        updated_at: "",
      },
    ]);
    renderCallback();
    await waitFor(() => {
      expect(mockPush).toHaveBeenCalledWith(paths.workspace("acme").issues());
    });
  });

  describe("two-step verification", () => {
    // input-otp leaves short selection-sync timers behind; let the last
    // test's fire before the jsdom environment is torn down.
    afterAll(() => new Promise<void>((resolve) => setTimeout(resolve, 100)));

    const twoFactorRequired = (methods: string[] = ["totp", "recovery_code"]) =>
      new ApiError("two-step verification required", 403, "Forbidden", {
        error: "two-step verification required",
        code: "two_factor_required",
        challenge: "challenge-1",
        methods,
        expires_in: 600,
      });

    beforeEach(() => {
      mockPasskeysUsable.mockReturnValue(false);
      mockGetPasskey.mockReset();
    });

    // The Google exchange passed, and the account asks for its second step.
    async function enterAuthenticatorCode(code: string) {
      expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
      await userEvent.setup().type(screen.getByLabelText("Authenticator code"), code);
    }

    async function withLocationSpy(run: (hrefSetter: ReturnType<typeof vi.fn>) => Promise<void>) {
      const hrefSetter = vi.fn();
      const originalLocation = window.location;
      Object.defineProperty(window, "location", {
        configurable: true,
        writable: true,
        value: {
          ...originalLocation,
          set href(value: string) {
            hrefSetter(value);
          },
        },
      });
      try {
        await run(hrefSetter);
      } finally {
        Object.defineProperty(window, "location", {
          configurable: true,
          value: originalLocation,
        });
      }
    }

    it("web sign-in answers the second step, then goes where it was headed", async () => {
      seedOAuthState({ next: "/invite/abc123" });
      mockLoginWithGoogle.mockRejectedValue(twoFactorRequired());
      mockCompleteTwoFactor.mockResolvedValue(makeUser({ onboarded_at: "2026-01-01T00:00:00Z" }));

      renderCallback();

      expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
      // No session yet: nothing is fetched and nothing navigates.
      expect(mockListWorkspaces).not.toHaveBeenCalled();
      expect(mockPush).not.toHaveBeenCalled();
      expect(screen.queryByText("Sign-in failed")).not.toBeInTheDocument();

      await enterAuthenticatorCode("654321");

      await waitFor(() => {
        expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", {
          method: "totp",
          code: "654321",
        });
        expect(mockPush).toHaveBeenCalledWith("/invite/abc123");
      });
      expect(mockSetQueryData).toHaveBeenCalledWith(["workspaces"], []);
      // The single-use Google code is not exchanged a second time.
      expect(mockLoginWithGoogle).toHaveBeenCalledTimes(1);
    });

    it("web sign-in takes a recovery code and lands on the default destination", async () => {
      mockLoginWithGoogle.mockRejectedValue(twoFactorRequired());
      mockCompleteTwoFactor.mockResolvedValue(makeUser());

      renderCallback();

      expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: "Use a recovery code" }));
      await user.type(screen.getByLabelText("Recovery code"), "abcd-efgh-jkmn-pqrs");
      await user.click(screen.getByRole("button", { name: "Verify" }));

      await waitFor(() => {
        expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", {
          method: "recovery_code",
          code: "abcd-efgh-jkmn-pqrs",
        });
        expect(mockPush).toHaveBeenCalledWith(paths.onboarding());
      });
    });

    it("web sign-in answers the second step with a passkey", async () => {
      const { api: mockedApi } = await import("@multica/core/api");
      const mockBeginPasskey = mockedApi.beginTwoFactorLoginPasskey as ReturnType<typeof vi.fn>;
      const ceremony = { ceremony: "ceremony-1", options: { challenge: "abc" }, expires_in: 300 };
      const credential = { id: "credential-1", type: "public-key" };
      mockPasskeysUsable.mockReturnValue(true);
      mockBeginPasskey.mockResolvedValue(ceremony);
      mockGetPasskey.mockResolvedValue(credential);
      mockLoginWithGoogle.mockRejectedValue(twoFactorRequired(["passkey", "totp", "recovery_code"]));
      mockCompleteTwoFactor.mockResolvedValue(makeUser());

      renderCallback();

      const button = await screen.findByRole("button", { name: "Continue with passkey" });
      // Arriving on the step does not open the browser's prompt.
      expect(mockBeginPasskey).not.toHaveBeenCalled();
      expect(mockGetPasskey).not.toHaveBeenCalled();

      await userEvent.setup().click(button);

      await waitFor(() => {
        expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", {
          method: "passkey",
          ceremony: "ceremony-1",
          credential,
        });
        expect(mockPush).toHaveBeenCalledWith(paths.onboarding());
      });
      expect(mockBeginPasskey).toHaveBeenCalledWith("challenge-1");
      expect(mockGetPasskey).toHaveBeenCalledWith(ceremony.options);
    });

    it("Desktop sign-in hands the passkey's answer on and opens the app with the token", async () => {
      const { api: mockedApi } = await import("@multica/core/api");
      const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
      const mockBeginPasskey = mockedApi.beginTwoFactorLoginPasskey as ReturnType<typeof vi.fn>;
      const mockVerifyTwoFactorLogin = mockedApi.verifyTwoFactorLogin as ReturnType<typeof vi.fn>;
      const ceremony = { ceremony: "ceremony-1", options: { challenge: "abc" }, expires_in: 300 };
      const credential = { id: "credential-1", type: "public-key" };

      await withLocationSpy(async (hrefSetter) => {
        seedOAuthState({ platform: "desktop", desktopNonce: "desktop-nonce-999" });
        mockPasskeysUsable.mockReturnValue(true);
        mockBeginPasskey.mockResolvedValue(ceremony);
        mockGetPasskey.mockResolvedValue(credential);
        mockGoogleLogin.mockRejectedValue(twoFactorRequired(["passkey", "recovery_code"]));
        mockVerifyTwoFactorLogin.mockResolvedValue({
          token: "two-factor-desktop-jwt",
          user: makeUser(),
        });

        renderCallback();
        await userEvent
          .setup()
          .click(await screen.findByRole("button", { name: "Continue with passkey" }));

        await waitFor(() => {
          expect(hrefSetter).toHaveBeenCalledWith(
            "multica://auth/callback?token=two-factor-desktop-jwt&nonce=desktop-nonce-999",
          );
        });
        expect(mockVerifyTwoFactorLogin).toHaveBeenCalledWith({
          challenge: "challenge-1",
          method: "passkey",
          ceremony: "ceremony-1",
          credential,
        });
        expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
      });
    });

    it("CLI sign-in answers the second step before the callback host is confirmed", async () => {
      const { api: mockedApi } = await import("@multica/core/api");
      const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
      const mockVerifyTwoFactorLogin = mockedApi.verifyTwoFactorLogin as ReturnType<typeof vi.fn>;

      await withLocationSpy(async (hrefSetter) => {
        seedOAuthState({
          cliCallback: "http://127.0.0.1:46233/callback",
          cliState: "abc123",
        });
        mockGoogleLogin.mockRejectedValue(twoFactorRequired());
        mockVerifyTwoFactorLogin.mockResolvedValue({
          token: "two-factor-cli-jwt",
          user: makeUser({ email: "cli-user@multica.ai" }),
        });

        renderCallback();
        await enterAuthenticatorCode("654321");

        expect(await screen.findByText("Authorize CLI")).toBeInTheDocument();
        expect(mockVerifyTwoFactorLogin).toHaveBeenCalledWith({
          challenge: "challenge-1",
          method: "totp",
          code: "654321",
        });
        expect(screen.getByText(/cli-user@multica\.ai/)).toBeInTheDocument();
        expect(screen.getByTestId("cli-callback-host")).toHaveTextContent("127.0.0.1:46233");
        expect(hrefSetter).not.toHaveBeenCalled();

        fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

        expect(hrefSetter).toHaveBeenCalledWith(
          "http://127.0.0.1:46233/callback?token=two-factor-cli-jwt&state=abc123",
        );
        // The CLI flow hands a token on; it does not start a web session.
        expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
        expect(mockPush).not.toHaveBeenCalled();
      });
    });

    it("Desktop sign-in answers the second step, then opens the app with the token", async () => {
      const { api: mockedApi } = await import("@multica/core/api");
      const mockGoogleLogin = mockedApi.googleLogin as ReturnType<typeof vi.fn>;
      const mockVerifyTwoFactorLogin = mockedApi.verifyTwoFactorLogin as ReturnType<typeof vi.fn>;

      await withLocationSpy(async (hrefSetter) => {
        seedOAuthState({ platform: "desktop", desktopNonce: "desktop-nonce-999" });
        mockGoogleLogin.mockRejectedValue(twoFactorRequired());
        mockVerifyTwoFactorLogin.mockResolvedValue({
          token: "two-factor-desktop-jwt",
          user: makeUser(),
        });

        renderCallback();

        expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
        expect(hrefSetter).not.toHaveBeenCalled();

        await enterAuthenticatorCode("654321");

        await waitFor(() => {
          expect(hrefSetter).toHaveBeenCalledWith(
            "multica://auth/callback?token=two-factor-desktop-jwt&nonce=desktop-nonce-999",
          );
        });
        expect(await screen.findByRole("button", { name: "Open Multica Desktop" })).toBeInTheDocument();
        expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
      });
    });

    it("keeps the step after a wrong code", async () => {
      mockLoginWithGoogle.mockRejectedValue(twoFactorRequired());
      mockCompleteTwoFactor.mockRejectedValue(
        new ApiError("invalid code", 400, "Bad Request", { code: "invalid_code" }),
      );

      renderCallback();
      await enterAuthenticatorCode("000000");

      expect(await screen.findByRole("alert")).toHaveTextContent("That code didn't work. Try again.");
      expect(screen.getByText("Two-step verification")).toBeInTheDocument();
      expect(mockPush).not.toHaveBeenCalled();
    });

    it("sends the person back to sign in when the challenge has expired", async () => {
      mockLoginWithGoogle.mockRejectedValue(twoFactorRequired());
      mockCompleteTwoFactor.mockRejectedValue(
        new ApiError("challenge expired", 400, "Bad Request", {
          code: "two_factor_challenge_expired",
        }),
      );

      renderCallback();
      await enterAuthenticatorCode("654321");

      expect(await screen.findByText("Verification timed out. Sign in again.")).toBeInTheDocument();
      expect(screen.getByText("Sign-in failed")).toBeInTheDocument();
      expect(screen.getByRole("link", { name: "Back to sign in" })).toHaveAttribute("href", paths.login());
      expect(screen.queryByText("Two-step verification")).not.toBeInTheDocument();
      expect(mockPush).not.toHaveBeenCalled();
    });

    it("Back leaves for the sign-in page without answering", async () => {
      mockLoginWithGoogle.mockRejectedValue(twoFactorRequired());

      renderCallback();
      expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Back" }));

      expect(mockPush).toHaveBeenCalledWith(paths.login());
      expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
    });

    // Signing in again has to end where this sign-in was headed, so the way
    // back to the sign-in page carries what the flow started with.
    describe.each([
      {
        flow: "an invitation link",
        state: { next: "/invite/abc123" },
        login: "/login?next=%2Finvite%2Fabc123",
      },
      {
        flow: "a CLI authorization",
        state: { cliCallback: "http://127.0.0.1:46233/callback", cliState: "abc123" },
        login: "/login?cli_callback=http%3A%2F%2F127.0.0.1%3A46233%2Fcallback&cli_state=abc123",
      },
      {
        flow: "a Desktop sign-in",
        state: { platform: "desktop" as const, desktopNonce: "desktop-nonce-999" },
        login: "/login?platform=desktop&desktop_nonce=desktop-nonce-999",
      },
      {
        // Dropping the method would let the sign-in page hand Desktop a
        // session the person had already turned down.
        flow: "a Desktop sign-in that asked for a passkey",
        state: {
          platform: "desktop" as const,
          desktopNonce: "desktop-nonce-999",
          desktopMethod: "passkey" as const,
        },
        login: "/login?platform=desktop&desktop_nonce=desktop-nonce-999&method=passkey",
      },
    ])("for $flow", ({ state, login }) => {
      const challengeExpired = () =>
        new ApiError("challenge expired", 400, "Bad Request", { code: "two_factor_challenge_expired" });

      beforeEach(async () => {
        seedOAuthState(state);
        const { api: mockedApi } = await import("@multica/core/api");
        // The web flow signs in through the store, the other two hand a token on.
        mockLoginWithGoogle.mockRejectedValue(twoFactorRequired());
        (mockedApi.googleLogin as ReturnType<typeof vi.fn>).mockRejectedValue(twoFactorRequired());
        mockCompleteTwoFactor.mockRejectedValue(challengeExpired());
        (mockedApi.verifyTwoFactorLogin as ReturnType<typeof vi.fn>).mockRejectedValue(challengeExpired());
      });

      it("Back returns to the sign-in page of the same flow", async () => {
        renderCallback();
        expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: "Back" }));

        expect(mockPush).toHaveBeenCalledWith(login);
      });

      it("a second step that timed out links back to the sign-in page of the same flow", async () => {
        renderCallback();
        await enterAuthenticatorCode("654321");

        expect(await screen.findByText("Verification timed out. Sign in again.")).toBeInTheDocument();
        expect(screen.getByRole("link", { name: "Back to sign in" })).toHaveAttribute("href", login);
        expect(mockPush).not.toHaveBeenCalled();
      });
    });
  });
});
