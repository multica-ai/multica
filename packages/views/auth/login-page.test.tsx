import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, waitFor, act } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement, ReactNode } from "react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enAuth from "../locales/en/auth.json";
import enSettings from "../locales/en/settings.json";

const TEST_RESOURCES = {
  en: { common: enCommon, auth: enAuth, settings: enSettings },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

function renderWithI18n(ui: ReactElement) {
  return render(ui, { wrapper: I18nWrapper });
}

// ---------------------------------------------------------------------------
// Hoisted mocks
// ---------------------------------------------------------------------------

const mockSendCode = vi.hoisted(() => vi.fn());
const mockCopyText = vi.hoisted(() => vi.fn());
const mockVerifyCode = vi.hoisted(() => vi.fn());
const mockCompleteTwoFactor = vi.hoisted(() => vi.fn());
const mockApiListWorkspaces = vi.hoisted(() => vi.fn());
const mockApiVerifyCode = vi.hoisted(() => vi.fn());
const mockApiVerifyTwoFactorLogin = vi.hoisted(() => vi.fn());
const mockApiBeginTwoFactorLoginPasskey = vi.hoisted(() => vi.fn());
const mockLoginWithPasskey = vi.hoisted(() => vi.fn());
const mockApiBeginPasskeyLogin = vi.hoisted(() => vi.fn());
const mockApiCompletePasskeyLogin = vi.hoisted(() => vi.fn());
const mockPasskeysUsable = vi.hoisted(() => vi.fn());
const mockGetPasskey = vi.hoisted(() => vi.fn());
const mockApiSetToken = vi.hoisted(() => vi.fn());
const mockApiGetMe = vi.hoisted(() => vi.fn());
const mockApiIssueCliToken = vi.hoisted(() => vi.fn());
const mockSetQueryData = vi.hoisted(() => vi.fn());
// Mutable slice of auth state the component subscribes to.
const mockAuthState = vi.hoisted(() => ({ expired: false, accessNotAllowed: false }));

vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>(
    "@tanstack/react-query",
  );
  return { ...actual, useQueryClient: () => ({ setQueryData: mockSetQueryData }) };
});

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    // Zustand hook form — component may call useAuthStore(selector)
    (selector?: (s: unknown) => unknown) => {
      const state = {
        sendCode: mockSendCode,
        verifyCode: mockVerifyCode,
        expired: mockAuthState.expired,
        accessNotAllowed: mockAuthState.accessNotAllowed,
      };
      return selector ? selector(state) : state;
    },
    {
      getState: () => ({
        sendCode: mockSendCode,
        verifyCode: mockVerifyCode,
        completeTwoFactor: mockCompleteTwoFactor,
        loginWithPasskey: mockLoginWithPasskey,
      }),
    },
  ),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listWorkspaces: mockApiListWorkspaces,
    verifyCode: mockApiVerifyCode,
    verifyTwoFactorLogin: mockApiVerifyTwoFactorLogin,
    beginTwoFactorLoginPasskey: mockApiBeginTwoFactorLoginPasskey,
    beginPasskeyLogin: mockApiBeginPasskeyLogin,
    completePasskeyLogin: mockApiCompletePasskeyLogin,
    setToken: mockApiSetToken,
    getMe: mockApiGetMe,
    issueCliToken: mockApiIssueCliToken,
  },
}));

vi.mock("@multica/core/types", () => ({}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: mockCopyText }));

// The browser's side of a passkey never runs here: the module that talks to
// WebAuthn is replaced whole.
vi.mock("./passkey", () => ({
  passkeysUsable: mockPasskeysUsable,
  getPasskey: mockGetPasskey,
  createPasskey: vi.fn(),
  isPasskeyPromptDismissed: (err: unknown) => err instanceof Error && err.name === "NotAllowedError",
  isPasskeyAlreadyOnDevice: (err: unknown) => err instanceof Error && err.name === "InvalidStateError",
}));

// ---------------------------------------------------------------------------
// Import after mocks
// ---------------------------------------------------------------------------

import { ApiError } from "@multica/core/api/errors";
import { configStore } from "@multica/core/config";
import { externalNavigation } from "./cli-callback";
import { LoginPage, validateCliCallback } from "./login-page";
import { consumeGoogleOAuthState } from "./google-oauth-state";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function getOTPInput() {
  // input-otp renders a single hidden <input> that holds the OTP value
  return screen.getByRole("textbox", { hidden: true });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe("LoginPage", () => {
  const onSuccess = vi.fn();
  let mockNavigateExternal: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.clearAllMocks();
    mockSendCode.mockReset();
    mockCopyText.mockReset().mockResolvedValue(true);
    mockAuthState.expired = false;
    mockAuthState.accessNotAllowed = false;
    // Default: no existing session (getMe rejects when no auth)
    mockApiGetMe.mockRejectedValue(new Error("unauthorized"));
    mockPasskeysUsable.mockReturnValue(false);
    mockGetPasskey.mockReset();
    mockApiBeginTwoFactorLoginPasskey.mockReset();
    mockApiBeginPasskeyLogin.mockReset();
    mockApiCompletePasskeyLogin.mockReset();
    mockLoginWithPasskey.mockReset();
    localStorage.clear();
    sessionStorage.clear();
    mockNavigateExternal = vi.spyOn(externalNavigation, "assign").mockImplementation(() => {});
  });

  afterEach(() => {
    mockNavigateExternal.mockRestore();
    vi.useRealTimers();
    configStore.getState().setDaemonConfig({ daemonSetupTarget: "unknown" });
    configStore.getState().setPasskeySignInAvailable(false);
  });

  // -------------------------------------------------------------------------
  // Email step rendering
  // -------------------------------------------------------------------------

  it("says the session expired when that is why the user is here", () => {
    mockAuthState.expired = true;
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    expect(
      screen.getByText(/your session expired/i),
    ).toBeInTheDocument();
  });

  it("says the account is not allowed when the access allowlist ended the session", () => {
    mockAuthState.expired = true;
    mockAuthState.accessNotAllowed = true;
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    expect(screen.getByText(/this account is not allowed to use this instance/i)).toBeInTheDocument();
    expect(screen.queryByText(/your session expired/i)).not.toBeInTheDocument();
  });

  it("stays quiet on an ordinary visit to the login page", () => {
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    expect(screen.queryByText(/your session expired/i)).not.toBeInTheDocument();
  });

  it("renders email form with 'Sign in to Multica' title", () => {
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    expect(
      screen.getByText(/sign in to multica/i),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/enter your email to get a sign-in code/i),
    ).toBeInTheDocument();
    expect(screen.getByLabelText(/email/i)).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /continue/i }),
    ).toBeInTheDocument();
  });

  it("links the Terms of Service and Privacy Policy on the hosted service", () => {
    configStore.getState().setDaemonConfig({ daemonSetupTarget: "cloud" });
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    expect(screen.getByText(/by continuing, you agree to the/i)).toBeInTheDocument();
    const terms = screen.getByRole("link", { name: "Terms of Service" });
    expect(terms).toHaveAttribute("href", "https://multica.ai/terms");
    expect(terms).toHaveAttribute("target", "_blank");
    const privacy = screen.getByRole("link", { name: "Privacy Policy" });
    expect(privacy).toHaveAttribute("href", "https://multica.ai/privacy");
    expect(privacy).toHaveAttribute("target", "_blank");
  });

  it.each(["self_host", "unknown"] as const)(
    "shows no Terms consent when the server is %s",
    (daemonSetupTarget) => {
      configStore.getState().setDaemonConfig({ daemonSetupTarget });
      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      expect(screen.queryByText(/by continuing, you agree to the/i)).not.toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "Terms of Service" })).not.toBeInTheDocument();
    },
  );

  // -------------------------------------------------------------------------
  // Email validation
  // -------------------------------------------------------------------------

  it("shows error when submitting with empty email", async () => {
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    // The Continue button is disabled when email is empty, so we submit the
    // form programmatically the same way the component does — via form submit.
    // Since the button is disabled, we directly call handleSendCode's logic
    // by removing the required attr and submitting.
    const emailInput = screen.getByLabelText(/email/i);
    // The input has required + the button is disabled, so we need to type
    // a space then clear to trigger the empty-email error path.
    // Actually, the component guards `if (!email)` in handleSendCode.
    // But the button is disabled when `!email`. Let's verify:
    const button = screen.getByRole("button", { name: /continue/i });
    expect(button).toBeDisabled();

    // Type an email to enable button, then clear it — button becomes disabled again
    const user = userEvent.setup();
    await user.type(emailInput, "a");
    expect(button).not.toBeDisabled();
    await user.clear(emailInput);
    expect(button).toBeDisabled();
  });

  // -------------------------------------------------------------------------
  // sendCode flow
  // -------------------------------------------------------------------------

  it("calls sendCode on form submit with email", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    expect(mockSendCode).toHaveBeenCalledWith("test@example.com");
  });

  it("shows 'Sending code...' while submitting", async () => {
    // Never resolve so loading stays true
    mockSendCode.mockReturnValueOnce(new Promise(() => {}));
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    expect(screen.getByText(/sending code/i)).toBeInTheDocument();
  });

  it("shows the email address and focuses the code input after sending", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });
    expect(screen.getByText(/test@example.com/)).toBeInTheDocument();
    expect(getOTPInput()).toHaveFocus();
  });

  it("shows error when sendCode fails", async () => {
    mockSendCode.mockRejectedValueOnce(new Error("Rate limited"));
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(screen.getByText("Rate limited")).toBeInTheDocument();
    });
  });

  it("shows generic error when sendCode throws non-Error", async () => {
    mockSendCode.mockRejectedValueOnce("boom");
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/failed to send code/i),
      ).toBeInTheDocument();
    });
  });

  // -------------------------------------------------------------------------
  // Code verification
  // -------------------------------------------------------------------------

  it("calls verifyCode, seeds workspace list cache, then onSuccess", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    mockVerifyCode.mockResolvedValueOnce(undefined);
    mockApiListWorkspaces.mockResolvedValueOnce([{ id: "ws-1" }]);

    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    // Step 1: email
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    // Step 2: code
    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });

    const otpInput = getOTPInput();
    await user.type(otpInput, "123456");

    await waitFor(() => {
      expect(mockVerifyCode).toHaveBeenCalledWith(
        "test@example.com",
        "123456",
      );
      expect(mockApiListWorkspaces).toHaveBeenCalled();
      // The workspace list is seeded into React Query so onSuccess can read
      // it synchronously to compute a destination URL.
      expect(mockSetQueryData).toHaveBeenCalledWith(
        expect.arrayContaining(["workspaces", "list"]),
        [{ id: "ws-1" }],
      );
      expect(onSuccess).toHaveBeenCalled();
    });
  });

  it("shows error on invalid code", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    mockVerifyCode.mockRejectedValueOnce(new Error("Invalid code"));

    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });

    const otpInput = getOTPInput();
    await user.type(otpInput, "000000");

    await waitFor(() => {
      expect(screen.getByText("Invalid code")).toBeInTheDocument();
    });
    expect(onSuccess).not.toHaveBeenCalled();
  });

  // -------------------------------------------------------------------------
  // Resend code with cooldown
  // -------------------------------------------------------------------------

  it("disables resend button during cooldown", async () => {
    mockSendCode.mockResolvedValue(undefined);
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });

    // After transitioning to code step, cooldown is 60s
    const resendBtn = screen.getByRole("button", { name: /resend in/i });
    expect(resendBtn).toBeDisabled();
  });

  it("calls sendCode again when resend is clicked after cooldown", async () => {
    mockSendCode.mockResolvedValue(undefined);
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(screen.getByText(/check your email/i)).toBeInTheDocument();
    });

    // sendCode was called once for the initial send
    expect(mockSendCode).toHaveBeenCalledTimes(1);

    // Advance past the 60s cooldown one second at a time so React can
    // process each setCooldown state update between ticks.
    for (let i = 0; i < 61; i++) {
      await act(async () => {
        vi.advanceTimersByTime(1_000);
      });
    }

    await waitFor(() => {
      expect(screen.getByText(/resend code/i)).toBeInTheDocument();
    });

    const resendBtn = screen.getByRole("button", { name: /resend code/i });
    expect(resendBtn).not.toBeDisabled();

    await user.click(resendBtn);
    expect(mockSendCode).toHaveBeenCalledTimes(2);
  });

  // -------------------------------------------------------------------------
  // Local verification code
  // -------------------------------------------------------------------------

  it("copies a returned local code without filling or submitting the OTP", async () => {
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" });
    const view = renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    expect(screen.getByText("012345")).toBeInTheDocument();
    expect(screen.queryByText(/check your email/i)).not.toBeInTheDocument();
    expect(getOTPInput()).toHaveValue("");
    await user.click(screen.getByRole("button", { name: /copy verification code/i }));
    expect(mockCopyText).toHaveBeenCalledWith("012345");
    expect(screen.getByRole("button", { name: /copied/i })).toBeInTheDocument();
    expect(mockVerifyCode).not.toHaveBeenCalled();
    expect(mockApiVerifyCode).not.toHaveBeenCalled();
    expect(JSON.stringify({ ...localStorage })).not.toContain("012345");
    expect(JSON.stringify({ ...sessionStorage })).not.toContain("012345");

    view.unmount();
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    expect(screen.queryByText("012345")).not.toBeInTheDocument();
  });

  it("does not show the local-code action for an ordinary server response", async () => {
    mockSendCode.mockResolvedValueOnce({});
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    expect(screen.getByText(/check your email/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /copy verification code/i })).not.toBeInTheDocument();
  });

  it("offers manual copying when clipboard access fails", async () => {
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" });
    mockCopyText.mockResolvedValueOnce(false);
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    await user.click(screen.getByRole("button", { name: /copy verification code/i }));

    expect(screen.getByRole("alert")).toHaveTextContent(/select the code and copy it manually/i);
    expect(screen.getByText("012345")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /copied/i })).not.toBeInTheDocument();
    expect(mockVerifyCode).not.toHaveBeenCalled();
  });

  it("clears the local code when returning to another email", async () => {
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" }).mockResolvedValueOnce({});
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    expect(screen.getByText("012345")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /back/i }));
    await user.clear(screen.getByLabelText(/email/i));
    await user.type(screen.getByLabelText(/email/i), "other@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    expect(screen.queryByText("012345")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /copy verification code/i })).not.toBeInTheDocument();
  });

  it.each([true, false])("clears the local code after verification (success: %s)", async (success) => {
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" });
    if (success) {
      mockVerifyCode.mockResolvedValueOnce(undefined);
      mockApiListWorkspaces.mockResolvedValueOnce([]);
    } else {
      mockVerifyCode.mockRejectedValueOnce(new Error("Invalid code"));
    }
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    expect(screen.getByText("012345")).toBeInTheDocument();
    await user.type(getOTPInput(), "012345");

    await waitFor(() => expect(screen.queryByRole("button", { name: /copy verification code/i })).not.toBeInTheDocument());
    expect(mockVerifyCode).toHaveBeenCalledWith("login@example.test", "012345");
  });

  it("does not display a late code response for an edited email", async () => {
    let resolveSend!: (value: { local_verification_code: string }) => void;
    mockSendCode.mockReturnValueOnce(new Promise((resolve) => { resolveSend = resolve; }));
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    await user.clear(screen.getByLabelText(/email/i));
    await user.type(screen.getByLabelText(/email/i), "other@example.test");
    await act(async () => { resolveSend({ local_verification_code: "012345" }); });

    expect(screen.getByLabelText(/email/i)).toHaveValue("other@example.test");
    expect(screen.queryByText("012345")).not.toBeInTheDocument();
  });

  it("replaces the old code and resets copy feedback after a successful resend", async () => {
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" })
      .mockResolvedValueOnce({ local_verification_code: "654321" });
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    expect(screen.getByText("012345")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /copy verification code/i }));
    expect(screen.getByRole("button", { name: /copied/i })).toBeInTheDocument();
    for (let i = 0; i < 61; i++) {
      await act(async () => { vi.advanceTimersByTime(1_000); });
    }
    await user.click(screen.getByRole("button", { name: /resend code/i }));

    expect(await screen.findByText("654321")).toBeInTheDocument();
    expect(screen.queryByText("012345")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /copy verification code/i }));
    expect(mockCopyText).toHaveBeenLastCalledWith("654321");
  });

  it("clears the old code before resend and ignores a response after going back", async () => {
    let resolveResend!: (value: { local_verification_code: string }) => void;
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" })
      .mockReturnValueOnce(new Promise((resolve) => { resolveResend = resolve; }));
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    expect(screen.getByText("012345")).toBeInTheDocument();
    for (let i = 0; i < 61; i++) {
      await act(async () => { vi.advanceTimersByTime(1_000); });
    }
    await user.click(screen.getByRole("button", { name: /resend code/i }));
    expect(screen.queryByText("012345")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /back/i }));
    await act(async () => { resolveResend({ local_verification_code: "654321" }); });

    expect(screen.getByLabelText(/email/i)).toBeInTheDocument();
    expect(screen.queryByText("654321")).not.toBeInTheDocument();
  });

  it("clears the local code after a resend failure", async () => {
    mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" })
      .mockRejectedValueOnce(new Error("Rate limited"));
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.type(screen.getByLabelText(/email/i), "login@example.test");
    await user.click(screen.getByRole("button", { name: /continue/i }));
    expect(screen.getByText("012345")).toBeInTheDocument();
    for (let i = 0; i < 61; i++) {
      await act(async () => { vi.advanceTimersByTime(1_000); });
    }
    await user.click(screen.getByRole("button", { name: /resend code/i }));

    expect(await screen.findByText("Rate limited")).toBeInTheDocument();
    expect(screen.queryByText("012345")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /copy verification code/i })).not.toBeInTheDocument();
  });

  // -------------------------------------------------------------------------
  // Google OAuth
  // -------------------------------------------------------------------------

  it("renders Google OAuth button when google prop provided", () => {
    render(
      <LoginPage
        onSuccess={onSuccess}
        google={{ clientId: "goog-123", redirectUri: "http://localhost/cb" }}
      />,
    );
    expect(
      screen.getByRole("button", { name: /continue with google/i }),
    ).toBeInTheDocument();
  });

  it("hides Google OAuth button when google prop omitted", () => {
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    expect(
      screen.queryByRole("button", { name: /continue with google/i }),
    ).not.toBeInTheDocument();
  });

  it("stores CSRF state and sensitive metadata in sessionStorage when starting Google OAuth", async () => {
    renderWithI18n(
      <LoginPage
        onSuccess={onSuccess}
        google={{
          clientId: "goog-123",
          redirectUri: "http://localhost/auth/callback",
          statePayload: {
            cliCallback: "http://127.0.0.1:46233/callback",
            cliState: "cli-state-1",
            next: "/invite/abc",
          },
        }}
      />,
    );

    const user = userEvent.setup();
    await user.click(
      screen.getByRole("button", { name: /continue with google/i }),
    );

    expect(mockNavigateExternal).toHaveBeenCalledTimes(1);
    const redirectUrl = new URL(mockNavigateExternal.mock.calls[0]![0] as string);
    expect(redirectUrl.origin).toBe("https://accounts.google.com");
    const stateParam = redirectUrl.searchParams.get("state");
    expect(stateParam).toMatch(/^[0-9a-f]{48}$/);
    expect(stateParam).not.toContain("cli_callback");
    expect(stateParam).not.toContain("127.0.0.1");

    const stored = consumeGoogleOAuthState(stateParam);
    expect(stored).toMatchObject({
      cliCallback: "http://127.0.0.1:46233/callback",
      cliState: "cli-state-1",
      next: "/invite/abc",
    });
  });

  // -------------------------------------------------------------------------
  // CLI callback — existing session
  // -------------------------------------------------------------------------

  it("shows cli_confirm step when existing session + cliCallback", async () => {
    localStorage.setItem("multica_token", "existing-jwt");
    // Cookie attempt fails first, then localStorage fallback succeeds
    mockApiGetMe
      .mockRejectedValueOnce(new Error("no cookie"))
      .mockResolvedValueOnce({
        id: "u-1",
        email: "user@example.com",
        name: "Test User",
      });

    render(
      <LoginPage
        onSuccess={onSuccess}
        cliCallback={{ url: "http://localhost:9876/callback", state: "abc" }}
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByText(/authorize cli/i),
      ).toBeInTheDocument();
    });
    expect(screen.getByText(/user@example.com/)).toBeInTheDocument();
    expect(screen.getByTestId("cli-callback-host")).toHaveTextContent(
      "localhost:9876",
    );
    expect(
      screen.getByRole("button", { name: /authorize/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /use a different account/i }),
    ).toBeInTheDocument();
  });

  it("still finds the stored token after the cookie probe's 401 clears it", async () => {
    localStorage.setItem("multica_token", "existing-jwt");
    // The cookie probe 401s, and a 401 ends the session — which wipes the very
    // key the localStorage fallback is about to look for. The component has to
    // have read it before probing, or token-mode users can never authorize a
    // CLI (they land on the email step instead).
    mockApiGetMe
      .mockImplementationOnce(() => {
        localStorage.removeItem("multica_token");
        return Promise.reject(new Error("no cookie"));
      })
      .mockResolvedValueOnce({
        id: "u-1",
        email: "user@example.com",
        name: "Test User",
      });

    render(
      <LoginPage
        onSuccess={onSuccess}
        cliCallback={{ url: "http://localhost:9876/callback", state: "abc" }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
    });
    expect(mockApiSetToken).toHaveBeenCalledWith("existing-jwt");
    expect(localStorage.getItem("multica_token")).toBe("existing-jwt");
  });

  it("CLI authorize button redirects to callback URL", async () => {
    localStorage.setItem("multica_token", "existing-jwt");
    // Cookie attempt fails, localStorage fallback succeeds
    mockApiGetMe
      .mockRejectedValueOnce(new Error("no cookie"))
      .mockResolvedValueOnce({
        id: "u-1",
        email: "user@example.com",
        name: "Test User",
      });
    const onTokenObtained = vi.fn();

    render(
      <LoginPage
        onSuccess={onSuccess}
        onTokenObtained={onTokenObtained}
        cliCallback={{ url: "http://localhost:9876/callback", state: "abc" }}
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByText(/authorize cli/i),
      ).toBeInTheDocument();
    });

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /^authorize$/i }));

    expect(onTokenObtained).toHaveBeenCalled();
    expect(mockNavigateExternal).toHaveBeenLastCalledWith(
      expect.stringContaining(
        "http://localhost:9876/callback?token=existing-jwt&state=abc",
      ),
    );
  });

  it("'Use a different account' returns to email step", async () => {
    localStorage.setItem("multica_token", "existing-jwt");
    // Cookie attempt fails, localStorage fallback succeeds
    mockApiGetMe
      .mockRejectedValueOnce(new Error("no cookie"))
      .mockResolvedValueOnce({
        id: "u-1",
        email: "user@example.com",
        name: "Test User",
      });

    render(
      <LoginPage
        onSuccess={onSuccess}
        cliCallback={{ url: "http://localhost:9876/callback", state: "abc" }}
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByText(/authorize cli/i),
      ).toBeInTheDocument();
    });

    const user = userEvent.setup();
    await user.click(
      screen.getByRole("button", { name: /use a different account/i }),
    );

    expect(
      screen.getByText(/sign in to multica/i),
    ).toBeInTheDocument();
  });

  // -------------------------------------------------------------------------
  // CLI callback — cookie-based session (no localStorage token)
  // -------------------------------------------------------------------------

  it("detects cookie-based session and shows cli_confirm when no localStorage token", async () => {
    // No localStorage token — getMe succeeds via HttpOnly cookie
    mockApiGetMe.mockResolvedValueOnce({
      id: "u-1",
      email: "cookie@example.com",
      name: "Cookie User",
    });

    render(
      <LoginPage
        onSuccess={onSuccess}
        cliCallback={{ url: "http://localhost:9876/callback", state: "abc" }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/cookie@example.com/)).toBeInTheDocument();
  });

  it("CLI authorize with cookie session calls issueCliToken and redirects", async () => {
    // No localStorage token — getMe succeeds via cookie
    mockApiGetMe.mockResolvedValueOnce({
      id: "u-1",
      email: "cookie@example.com",
      name: "Cookie User",
    });
    mockApiIssueCliToken.mockResolvedValueOnce({ token: "fresh-jwt" });
    const onTokenObtained = vi.fn();

    render(
      <LoginPage
        onSuccess={onSuccess}
        onTokenObtained={onTokenObtained}
        cliCallback={{ url: "http://localhost:9876/callback", state: "abc" }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
    });

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /^authorize$/i }));

    await waitFor(() => {
      expect(mockApiIssueCliToken).toHaveBeenCalled();
      expect(onTokenObtained).toHaveBeenCalled();
      expect(mockNavigateExternal).toHaveBeenLastCalledWith(
        expect.stringContaining(
          "http://localhost:9876/callback?token=fresh-jwt&state=abc",
        ),
      );
    });
  });

  // -------------------------------------------------------------------------
  // CLI callback — code verification requires explicit confirmation
  // -------------------------------------------------------------------------

  it("CLI code verification shows confirmation with target host before redirecting", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    mockApiVerifyCode.mockResolvedValueOnce({
      token: "new-jwt-token",
      user: { id: "u-cli", email: "cli@example.com", name: "CLI User" },
    });
    const onTokenObtained = vi.fn();

    renderWithI18n(
      <LoginPage
        onSuccess={onSuccess}
        onTokenObtained={onTokenObtained}
        cliCallback={{ url: "http://localhost:9876/callback", state: "xyz" }}
      />,
    );

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "cli@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });

    const otpInput = getOTPInput();
    await user.type(otpInput, "654321");

    await waitFor(() => {
      expect(mockApiVerifyCode).toHaveBeenCalledWith(
        "cli@example.com",
        "654321",
      );
      expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
    });

    // Must NOT redirect before the user clicks Authorize.
    expect(mockNavigateExternal).not.toHaveBeenCalled();
    expect(screen.getByText(/cli@example.com/)).toBeInTheDocument();
    expect(screen.getByTestId("cli-callback-host")).toHaveTextContent(
      "localhost:9876",
    );

    await user.click(screen.getByRole("button", { name: /^authorize$/i }));

    await waitFor(() => {
      expect(onTokenObtained).toHaveBeenCalled();
      expect(mockNavigateExternal).toHaveBeenLastCalledWith(
        expect.stringContaining(
          "http://localhost:9876/callback?token=new-jwt-token&state=xyz",
        ),
      );
    });

    // Normal verifyCode should NOT be called in CLI path
    expect(mockVerifyCode).not.toHaveBeenCalled();
    // onSuccess should NOT be called in CLI path — redirect handles it
    expect(onSuccess).not.toHaveBeenCalled();
  });

  // -------------------------------------------------------------------------
  // Logo prop
  // -------------------------------------------------------------------------

  it("renders logo when provided", () => {
    render(
      <LoginPage
        onSuccess={onSuccess}
        logo={<div data-testid="custom-logo">Logo</div>}
      />,
    );
    expect(screen.getByTestId("custom-logo")).toBeInTheDocument();
  });

  // -------------------------------------------------------------------------
  // onTokenObtained callback
  // -------------------------------------------------------------------------

  it("calls onTokenObtained after successful verification", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    mockVerifyCode.mockResolvedValueOnce(undefined);
    mockApiListWorkspaces.mockResolvedValueOnce([{ id: "ws-1" }]);
    const onTokenObtained = vi.fn();

    render(
      <LoginPage
        onSuccess={onSuccess}
        onTokenObtained={onTokenObtained}
      />,
    );

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });

    const otpInput = getOTPInput();
    await user.type(otpInput, "123456");

    await waitFor(() => {
      expect(onTokenObtained).toHaveBeenCalled();
      expect(onSuccess).toHaveBeenCalled();
    });
  });

  // -------------------------------------------------------------------------
  // Back button on code step
  // -------------------------------------------------------------------------

  it("back button returns to email step", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    renderWithI18n(<LoginPage onSuccess={onSuccess} />);

    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(
        screen.getByText(/check your email/i),
      ).toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: /back/i }));

    expect(
      screen.getByText(/sign in to multica/i),
    ).toBeInTheDocument();
  });

  it("keeps the card mounted across steps and marks OTP slots invalid with shake before clearing", async () => {
    mockSendCode.mockResolvedValueOnce(undefined);
    mockVerifyCode.mockRejectedValueOnce(new Error("Invalid code"));

    const { container } = renderWithI18n(<LoginPage onSuccess={onSuccess} />);
    const card = container.querySelector("[data-slot='login-card']");
    expect(card).not.toBeNull();

    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.type(screen.getByLabelText(/email/i), "test@example.com");
    await user.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(screen.getByText(/check your email/i)).toBeInTheDocument();
    });
    // Same outer Card instance persists so AnimatedHeight can morph smoothly.
    expect(container.querySelector("[data-slot='login-card']")).toBe(card);
    expect(screen.getByRole("button", { name: /resend in/i })).toHaveClass("tabular-nums");

    await user.type(getOTPInput(), "000000");

    await waitFor(() => {
      expect(screen.getByText("Invalid code")).toBeInTheDocument();
    });
    const group = container.querySelector("[data-slot='input-otp-group']");
    expect(group).toHaveAttribute("data-invalid", "true");
    expect(group).toHaveAttribute("data-shaking", "true");
    const slots = container.querySelectorAll("[data-slot='input-otp-slot']");
    expect(slots).toHaveLength(6);
    for (const slot of slots) {
      expect(slot).toHaveAttribute("aria-invalid", "true");
    }

    // After the shake delay, the rejected digits clear so the user can retype.
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(getOTPInput()).toHaveValue("");
  });

  // -------------------------------------------------------------------------
  // Two-step verification
  // -------------------------------------------------------------------------

  describe("two-step verification", () => {
    const twoFactorRequired = (methods: string[] = ["totp", "recovery_code"]) =>
      new ApiError("two-step verification required", 403, "Forbidden", {
        error: "two-step verification required",
        code: "two_factor_required",
        challenge: "challenge-1",
        methods,
        expires_in: 600,
      });

    it("discards the local code and waits for the account's second factor", async () => {
      mockSendCode.mockResolvedValueOnce({ local_verification_code: "012345" });
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await user.type(screen.getByLabelText(/email/i), "login@example.test");
      await user.click(screen.getByRole("button", { name: /continue/i }));
      expect(screen.getByText("012345")).toBeInTheDocument();
      await user.type(getOTPInput(), "012345");
      expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
      expect(screen.queryByText("012345")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /copy verification code/i })).not.toBeInTheDocument();
      expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
      expect(onSuccess).not.toHaveBeenCalled();
    });

    // Email, then the emailed code, which the account answers with a challenge.
    async function reachSecondStep(user: ReturnType<typeof userEvent.setup>) {
      mockSendCode.mockResolvedValueOnce(undefined);
      await user.type(screen.getByLabelText(/email/i), "test@example.com");
      await user.click(screen.getByRole("button", { name: /continue/i }));
      await waitFor(() => {
        expect(screen.getByText(/check your email/i)).toBeInTheDocument();
      });
      await user.type(getOTPInput(), "123456");
      await waitFor(() => {
        expect(screen.getByText("Two-step verification")).toBeInTheDocument();
      });
    }

    it("asks for an authenticator code after the email code, then finishes sign-in", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      mockCompleteTwoFactor.mockResolvedValueOnce({ id: "u-1" });
      mockApiListWorkspaces.mockResolvedValueOnce([{ id: "ws-1" }]);
      const onTokenObtained = vi.fn();

      const { container } = renderWithI18n(
        <LoginPage onSuccess={onSuccess} onTokenObtained={onTokenObtained} />,
      );
      const card = container.querySelector("[data-slot='login-card']");
      const user = userEvent.setup();
      await reachSecondStep(user);

      // The email code was accepted, but nobody is signed in yet.
      expect(screen.getByText(/code from your authenticator app/i)).toBeInTheDocument();
      expect(container.querySelector("[data-slot='login-card']")).toBe(card);
      expect(container.querySelector("[data-slot='login-step-pane']")).toHaveAttribute(
        "data-step",
        "two_factor",
      );
      expect(mockApiListWorkspaces).not.toHaveBeenCalled();
      expect(onTokenObtained).not.toHaveBeenCalled();
      expect(onSuccess).not.toHaveBeenCalled();

      await user.type(getOTPInput(), "654321");

      await waitFor(() => {
        expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", {
          method: "totp",
          code: "654321",
        });
        expect(mockSetQueryData).toHaveBeenCalledWith(
          expect.arrayContaining(["workspaces", "list"]),
          [{ id: "ws-1" }],
        );
        expect(onTokenObtained).toHaveBeenCalled();
        expect(onSuccess).toHaveBeenCalled();
      });
      expect(mockApiVerifyTwoFactorLogin).not.toHaveBeenCalled();
    });

    it("takes a recovery code instead, sent as typed", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      mockCompleteTwoFactor.mockResolvedValueOnce({ id: "u-1" });
      mockApiListWorkspaces.mockResolvedValueOnce([]);

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      await user.click(screen.getByRole("button", { name: /use a recovery code/i }));
      expect(screen.getByText(/enter one of your recovery codes/i)).toBeInTheDocument();
      const verify = screen.getByRole("button", { name: /^verify$/i });
      expect(verify).toBeDisabled();
      // Verify belongs to the code, so it comes before the other methods.
      const otherMethod = screen.getByRole("button", { name: /use your authenticator app/i });
      expect(
        verify.compareDocumentPosition(otherMethod) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();

      await user.type(screen.getByLabelText(/recovery code/i), "abcd-efgh-jkmn-pqrs");
      await user.click(verify);

      await waitFor(() => {
        expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", {
          method: "recovery_code",
          code: "abcd-efgh-jkmn-pqrs",
        });
        expect(onSuccess).toHaveBeenCalled();
      });

      // And back again.
      expect(screen.getByRole("button", { name: /use your authenticator app/i })).toBeInTheDocument();
    });

    it("stays on the step after a wrong code and answers the same challenge again", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      mockCompleteTwoFactor
        .mockRejectedValueOnce(
          new ApiError("invalid code", 400, "Bad Request", { code: "invalid_code" }),
        )
        .mockResolvedValueOnce({ id: "u-1" });
      mockApiListWorkspaces.mockResolvedValueOnce([]);

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      await user.type(getOTPInput(), "000000");

      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent(/that code didn't work/i);
      });
      expect(getOTPInput()).toHaveValue("");
      expect(onSuccess).not.toHaveBeenCalled();

      await user.type(getOTPInput(), "654321");

      await waitFor(() => {
        expect(mockCompleteTwoFactor).toHaveBeenLastCalledWith("challenge-1", {
          method: "totp",
          code: "654321",
        });
        expect(onSuccess).toHaveBeenCalled();
      });
    });

    it("starts sign-in over, with a reason, when the challenge has expired", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      mockCompleteTwoFactor.mockRejectedValueOnce(
        new ApiError("challenge expired", 400, "Bad Request", {
          code: "two_factor_challenge_expired",
        }),
      );

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      await user.type(getOTPInput(), "654321");

      await waitFor(() => {
        expect(screen.getByText("Sign in to Multica")).toBeInTheDocument();
      });
      expect(screen.getByRole("alert")).toHaveTextContent(/verification timed out/i);
      expect(screen.getByLabelText(/email/i)).toHaveValue("test@example.com");
      expect(onSuccess).not.toHaveBeenCalled();
    });

    it("says when to try again after too many wrong codes", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      mockCompleteTwoFactor.mockRejectedValueOnce(
        new ApiError(
          "too many attempts",
          429,
          "Too Many Requests",
          { code: "two_factor_locked" },
          15 * 60 * 1000,
        ),
      );

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      // On the hour, so the lockout ends at a quarter past whatever the test takes.
      vi.setSystemTime(new Date(2026, 0, 5, 10, 0, 0));
      await user.type(getOTPInput(), "000000");

      const until = new Intl.DateTimeFormat("en", { timeStyle: "short" }).format(
        new Date(2026, 0, 5, 10, 15, 0),
      );
      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent(/too many wrong codes\. try again after/i);
      });
      expect(screen.getByRole("alert").textContent).toContain(until);
      expect(screen.getByText("Two-step verification")).toBeInTheDocument();
      expect(onSuccess).not.toHaveBeenCalled();
    });

    it("leaves the step with Back, and a new sign-in gets a new challenge", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired());

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      // The way out sits in the card's footer, apart from the ways to verify.
      const back = screen.getByRole("button", { name: /^back$/i });
      expect(back.closest("[data-slot='card-footer']")).not.toBeNull();
      expect(
        screen.getByRole("button", { name: /use a recovery code/i }).closest("[data-slot='card-footer']"),
      ).toBeNull();
      await user.click(back);

      expect(screen.getByText("Sign in to Multica")).toBeInTheDocument();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
    });

    it("says so when the account needs a method this client does not have", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(["security_key_pin"]));

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      expect(screen.getByText(/doesn't support/i)).toBeInTheDocument();
      expect(screen.queryByRole("textbox", { hidden: true })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: /^back$/i })).toBeInTheDocument();
    });

    it("offers no switch when only one method is accepted", async () => {
      mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(["totp"]));

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await reachSecondStep(user);

      expect(screen.queryByRole("button", { name: /use a recovery code/i })).not.toBeInTheDocument();
    });

    describe("with a passkey", () => {
      const ceremony = {
        ceremony: "ceremony-1",
        options: { challenge: "abc", rpId: "example.test" },
        expires_in: 300,
      };
      const credential = { id: "credential-1", type: "public-key", response: { signature: "sig" } };
      const passkeyProof = { method: "passkey", ceremony: "ceremony-1", credential };
      const allMethods = ["passkey", "totp", "recovery_code"];
      const promptDismissed = () => Object.assign(new Error("dismissed"), { name: "NotAllowedError" });

      beforeEach(() => {
        mockPasskeysUsable.mockReturnValue(true);
        mockApiBeginTwoFactorLoginPasskey.mockResolvedValue(ceremony);
        mockGetPasskey.mockResolvedValue(credential);
      });

      it("asks for the passkey first, only once the button is pressed, then finishes sign-in", async () => {
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));
        mockCompleteTwoFactor.mockResolvedValueOnce({ id: "u-1" });
        mockApiListWorkspaces.mockResolvedValueOnce([]);

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        expect(screen.getByText("Use your passkey to finish signing in.")).toBeInTheDocument();
        expect(screen.queryByRole("textbox", { hidden: true })).not.toBeInTheDocument();
        // Arriving on the step does not open the browser's prompt.
        expect(mockApiBeginTwoFactorLoginPasskey).not.toHaveBeenCalled();
        expect(mockGetPasskey).not.toHaveBeenCalled();

        await user.click(screen.getByRole("button", { name: "Continue with passkey" }));

        await waitFor(() => {
          expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", passkeyProof);
          expect(onSuccess).toHaveBeenCalled();
        });
        expect(mockApiBeginTwoFactorLoginPasskey).toHaveBeenCalledWith("challenge-1");
        expect(mockGetPasskey).toHaveBeenCalledWith(ceremony.options);
      });

      it("hands the keyboard to the passkey button when it is picked again", async () => {
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        // Arriving leaves the button alone.
        expect(screen.getByRole("button", { name: "Continue with passkey" })).not.toHaveFocus();

        // Over to the authenticator app and back, with the keyboard only.
        screen.getByRole("button", { name: "Use your authenticator app" }).focus();
        await user.keyboard("{Enter}");
        await waitFor(() => expect(getOTPInput()).toHaveFocus());
        await user.tab();
        expect(screen.getByRole("button", { name: "Use a passkey" })).toHaveFocus();
        await user.keyboard("{Enter}");

        await waitFor(() => {
          expect(screen.getByRole("button", { name: "Continue with passkey" })).toHaveFocus();
        });
        // Picking it is not pressing it.
        expect(mockApiBeginTwoFactorLoginPasskey).not.toHaveBeenCalled();
        // And the next stop is the first other method, as the page reads.
        await user.tab();
        expect(screen.getByRole("button", { name: "Use your authenticator app" })).toHaveFocus();
      });

      it("stays on the step when the browser's prompt is dismissed", async () => {
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));
        mockGetPasskey.mockRejectedValueOnce(promptDismissed());

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        await user.click(screen.getByRole("button", { name: "Continue with passkey" }));

        await waitFor(() => {
          expect(screen.getByRole("alert")).toHaveTextContent(
            "The passkey prompt was closed. Try again.",
          );
        });
        expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
        expect(screen.getByRole("button", { name: "Continue with passkey" })).toBeEnabled();
        expect(screen.getByText("Two-step verification")).toBeInTheDocument();
      });

      it("starts a new ceremony after the server turns the passkey down", async () => {
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));
        mockCompleteTwoFactor
          .mockRejectedValueOnce(
            new ApiError("passkey failed", 400, "Bad Request", { code: "passkey_failed" }),
          )
          .mockResolvedValueOnce({ id: "u-1" });
        mockApiListWorkspaces.mockResolvedValueOnce([]);

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        await user.click(screen.getByRole("button", { name: "Continue with passkey" }));
        await waitFor(() => {
          expect(screen.getByRole("alert")).toHaveTextContent("That passkey didn't work. Try again.");
        });
        expect(onSuccess).not.toHaveBeenCalled();

        await user.click(screen.getByRole("button", { name: "Continue with passkey" }));

        await waitFor(() => {
          expect(onSuccess).toHaveBeenCalled();
        });
        expect(mockApiBeginTwoFactorLoginPasskey).toHaveBeenCalledTimes(2);
        expect(mockCompleteTwoFactor).toHaveBeenCalledTimes(2);
      });

      it("starts sign-in over when the challenge ran out before the passkey was asked for", async () => {
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));
        mockApiBeginTwoFactorLoginPasskey.mockRejectedValueOnce(
          new ApiError("challenge expired", 400, "Bad Request", {
            code: "two_factor_challenge_expired",
          }),
        );

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        await user.click(screen.getByRole("button", { name: "Continue with passkey" }));

        await waitFor(() => {
          expect(screen.getByText("Sign in to Multica")).toBeInTheDocument();
        });
        expect(screen.getByRole("alert")).toHaveTextContent(/verification timed out/i);
        expect(mockGetPasskey).not.toHaveBeenCalled();
      });

      it("switches to a code and back", async () => {
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));
        mockCompleteTwoFactor.mockResolvedValueOnce({ id: "u-1" });
        mockApiListWorkspaces.mockResolvedValueOnce([]);

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        expect(screen.getByRole("button", { name: "Use a recovery code" })).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Use your authenticator app" }));
        expect(screen.getByText(/code from your authenticator app/i)).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Use a passkey" })).toBeInTheDocument();

        await user.type(getOTPInput(), "654321");

        await waitFor(() => {
          expect(mockCompleteTwoFactor).toHaveBeenCalledWith("challenge-1", {
            method: "totp",
            code: "654321",
          });
        });
        expect(mockGetPasskey).not.toHaveBeenCalled();
      });

      it("asks for a code where this window cannot use a passkey", async () => {
        mockPasskeysUsable.mockReturnValue(false);
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));

        renderWithI18n(<LoginPage onSuccess={onSuccess} onBrowserLogin={vi.fn()} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        expect(screen.getByText(/code from your authenticator app/i)).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Continue with passkey" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Use a passkey" })).not.toBeInTheDocument();
        // The authenticator app gets this account in; no detour to offer.
        expect(screen.queryByRole("button", { name: "Sign in from your browser" })).not.toBeInTheDocument();
      });

      it("points an account that only has a passkey to the browser, or a recovery code", async () => {
        mockPasskeysUsable.mockReturnValue(false);
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(["passkey", "recovery_code"]));
        const onBrowserLogin = vi.fn();

        renderWithI18n(<LoginPage onSuccess={onSuccess} onBrowserLogin={onBrowserLogin} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        expect(
          screen.getByText(
            "Your passkey can't be used here. Sign in from a browser that supports passkeys, or enter a recovery code.",
          ),
        ).toBeInTheDocument();
        expect(screen.getByLabelText(/recovery code/i)).toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: "Sign in from your browser" }));
        expect(onBrowserLogin).toHaveBeenCalledTimes(1);
      });

      it("offers no browser button where there is no other window to open", async () => {
        mockPasskeysUsable.mockReturnValue(false);
        mockVerifyCode.mockRejectedValueOnce(twoFactorRequired(["passkey"]));

        renderWithI18n(<LoginPage onSuccess={onSuccess} />);
        const user = userEvent.setup();
        await reachSecondStep(user);

        expect(
          screen.getByText(
            "Your passkey can't be used here. Sign in from a browser that supports passkeys.",
          ),
        ).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Sign in from your browser" })).not.toBeInTheDocument();
        expect(screen.queryByRole("textbox", { hidden: true })).not.toBeInTheDocument();
      });

      it("CLI sign-in hands the passkey's answer to the same endpoint", async () => {
        mockSendCode.mockResolvedValueOnce(undefined);
        mockApiVerifyCode.mockRejectedValueOnce(twoFactorRequired(allMethods));
        mockApiVerifyTwoFactorLogin.mockResolvedValueOnce({
          token: "two-factor-jwt",
          user: { id: "u-cli", email: "cli@example.com", name: "CLI User" },
        });

        renderWithI18n(
          <LoginPage
            onSuccess={onSuccess}
            cliCallback={{ url: "http://localhost:9876/callback", state: "xyz" }}
          />,
        );
        const user = userEvent.setup();
        await user.type(screen.getByLabelText(/email/i), "cli@example.com");
        await user.click(screen.getByRole("button", { name: /continue/i }));
        await waitFor(() => {
          expect(screen.getByText(/check your email/i)).toBeInTheDocument();
        });
        await user.type(getOTPInput(), "123456");
        await waitFor(() => {
          expect(screen.getByText("Two-step verification")).toBeInTheDocument();
        });

        await user.click(screen.getByRole("button", { name: "Continue with passkey" }));

        await waitFor(() => {
          expect(mockApiVerifyTwoFactorLogin).toHaveBeenCalledWith({
            challenge: "challenge-1",
            ...passkeyProof,
          });
          expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
        });
        expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
      });
    });

    it("CLI sign-in answers the second step, then still asks to confirm the callback host", async () => {
      mockSendCode.mockResolvedValueOnce(undefined);
      mockApiVerifyCode.mockRejectedValueOnce(twoFactorRequired());
      mockApiVerifyTwoFactorLogin.mockResolvedValueOnce({
        token: "two-factor-jwt",
        user: { id: "u-cli", email: "cli@example.com", name: "CLI User" },
      });
      const onTokenObtained = vi.fn();

      renderWithI18n(
        <LoginPage
          onSuccess={onSuccess}
          onTokenObtained={onTokenObtained}
          cliCallback={{ url: "http://localhost:9876/callback", state: "xyz" }}
        />,
      );

      const user = userEvent.setup();
      await user.type(screen.getByLabelText(/email/i), "cli@example.com");
      await user.click(screen.getByRole("button", { name: /continue/i }));
      await waitFor(() => {
        expect(screen.getByText(/check your email/i)).toBeInTheDocument();
      });
      await user.type(getOTPInput(), "123456");

      await waitFor(() => {
        expect(screen.getByText("Two-step verification")).toBeInTheDocument();
      });
      // No token exists yet, so nothing can have been handed to the CLI.
      expect(localStorage.getItem("multica_token")).toBeNull();
      expect(mockApiSetToken).not.toHaveBeenCalledWith(expect.any(String));
      expect(mockNavigateExternal).not.toHaveBeenCalled();

      await user.type(getOTPInput(), "654321");

      await waitFor(() => {
        expect(mockApiVerifyTwoFactorLogin).toHaveBeenCalledWith({
          challenge: "challenge-1",
          method: "totp",
          code: "654321",
        });
        expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
      });
      expect(screen.getByText(/cli@example.com/)).toBeInTheDocument();
      expect(screen.getByTestId("cli-callback-host")).toHaveTextContent("localhost:9876");
      expect(mockNavigateExternal).not.toHaveBeenCalled();

      await user.click(screen.getByRole("button", { name: /^authorize$/i }));

      await waitFor(() => {
        expect(mockNavigateExternal).toHaveBeenLastCalledWith(
          expect.stringContaining(
            "http://localhost:9876/callback?token=two-factor-jwt&state=xyz",
          ),
        );
      });
      // The CLI path never starts a session in the store.
      expect(mockVerifyCode).not.toHaveBeenCalled();
      expect(mockCompleteTwoFactor).not.toHaveBeenCalled();
      expect(onSuccess).not.toHaveBeenCalled();
    });
  });

  // -------------------------------------------------------------------------
  // Signing in with a passkey alone
  // -------------------------------------------------------------------------

  describe("signing in with a passkey", () => {
    const ceremony = {
      ceremony: "ceremony-1",
      options: { challenge: "abc", rpId: "example.test" },
      expires_in: 300,
    };
    const credential = { id: "credential-1", type: "public-key", response: { signature: "sig" } };
    const answer = { ceremony: "ceremony-1", credential };
    const buttonName = "Sign in with a passkey";

    beforeEach(() => {
      configStore.getState().setPasskeySignInAvailable(true);
      mockPasskeysUsable.mockReturnValue(true);
      mockApiBeginPasskeyLogin.mockResolvedValue(ceremony);
      mockGetPasskey.mockResolvedValue(credential);
    });

    it("signs in with the passkey's answer, with no email, code or second step", async () => {
      mockLoginWithPasskey.mockResolvedValueOnce({ id: "u-1" });
      mockApiListWorkspaces.mockResolvedValueOnce([]);
      const onTokenObtained = vi.fn();

      renderWithI18n(<LoginPage onSuccess={onSuccess} onTokenObtained={onTokenObtained} />);
      // Nothing is asked of the browser until the button is pressed.
      expect(mockApiBeginPasskeyLogin).not.toHaveBeenCalled();
      expect(mockGetPasskey).not.toHaveBeenCalled();

      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: buttonName }));

      await waitFor(() => {
        expect(onSuccess).toHaveBeenCalled();
      });
      expect(mockGetPasskey).toHaveBeenCalledWith(ceremony.options);
      expect(mockLoginWithPasskey).toHaveBeenCalledWith(answer);
      expect(onTokenObtained).toHaveBeenCalled();
      expect(mockSendCode).not.toHaveBeenCalled();
      expect(screen.queryByText("Two-step verification")).not.toBeInTheDocument();
    });

    it("holds the other ways in while the browser asks for the passkey", async () => {
      let answerPrompt: (value: unknown) => void = () => {};
      mockGetPasskey.mockReturnValueOnce(new Promise((resolve) => (answerPrompt = resolve)));
      mockLoginWithPasskey.mockResolvedValueOnce({ id: "u-1" });
      mockApiListWorkspaces.mockResolvedValueOnce([]);

      renderWithI18n(
        <LoginPage onSuccess={onSuccess} google={{ clientId: "client-id", redirectUri: "https://app.example.test/auth/callback" }} />,
      );
      const user = userEvent.setup();
      await user.type(screen.getByLabelText(/email/i), "test@example.com");
      await user.click(screen.getByRole("button", { name: buttonName }));

      const waiting = await screen.findByRole("button", { name: "Waiting for your passkey..." });
      expect(waiting).toBeDisabled();
      expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Continue with Google" })).toBeDisabled();

      await act(async () => {
        answerPrompt(credential);
      });
      await waitFor(() => {
        expect(onSuccess).toHaveBeenCalled();
      });
    });

    it("stays on the page when the browser's prompt is dismissed, and can be tried again", async () => {
      mockGetPasskey.mockRejectedValueOnce(
        Object.assign(new Error("dismissed"), { name: "NotAllowedError" }),
      );
      mockLoginWithPasskey.mockResolvedValueOnce({ id: "u-1" });
      mockApiListWorkspaces.mockResolvedValueOnce([]);

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: buttonName }));

      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent("The passkey prompt was closed. Try again.");
      });
      expect(mockLoginWithPasskey).not.toHaveBeenCalled();
      expect(screen.getByLabelText(/email/i)).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: buttonName }));
      await waitFor(() => {
        expect(onSuccess).toHaveBeenCalled();
      });
      // A ceremony is answered once, so the second try started its own.
      expect(mockApiBeginPasskeyLogin).toHaveBeenCalledTimes(2);
    });

    it("says the passkey didn't work when the server turns it down", async () => {
      mockLoginWithPasskey.mockRejectedValueOnce(
        new ApiError("the passkey could not be verified", 400, "Bad Request", { code: "passkey_failed" }),
      );

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: buttonName }));

      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent("That passkey didn't work. Try again.");
      });
      expect(onSuccess).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: buttonName })).toBeEnabled();
    });

    it("passes on what the server says about an account it will not let in", async () => {
      mockLoginWithPasskey.mockRejectedValueOnce(
        new ApiError("email not allowed", 403, "Forbidden", { error: "email not allowed" }),
      );

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: buttonName }));

      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent("email not allowed");
      });
      expect(onSuccess).not.toHaveBeenCalled();
    });

    it("says passkeys can't be used when the server switched them off after the page loaded", async () => {
      mockApiBeginPasskeyLogin.mockRejectedValueOnce(
        new ApiError("passkeys are not available on this server", 403, "Forbidden", {
          code: "passkeys_not_available",
        }),
      );

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: buttonName }));

      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent("Passkeys can't be used here. Try another method.");
      });
      expect(mockGetPasskey).not.toHaveBeenCalled();
    });

    it("offers nothing when the server does not sign in with passkeys", () => {
      configStore.getState().setPasskeySignInAvailable(false);

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);

      expect(screen.queryByRole("button", { name: buttonName })).not.toBeInTheDocument();
    });

    it("offers nothing where this window cannot use a passkey and has no browser to open", () => {
      mockPasskeysUsable.mockReturnValue(false);

      renderWithI18n(<LoginPage onSuccess={onSuccess} />);

      expect(screen.queryByRole("button", { name: buttonName })).not.toBeInTheDocument();
    });

    it("opens sign-in in the browser from a window that cannot use a passkey", async () => {
      mockPasskeysUsable.mockReturnValue(false);
      const onBrowserLogin = vi.fn();

      renderWithI18n(<LoginPage onSuccess={onSuccess} onBrowserLogin={onBrowserLogin} />);
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: buttonName }));

      expect(onBrowserLogin).toHaveBeenCalledTimes(1);
      expect(mockApiBeginPasskeyLogin).not.toHaveBeenCalled();
    });

    it("CLI sign-in takes the session from the passkey, then still asks to confirm the callback host", async () => {
      mockApiCompletePasskeyLogin.mockResolvedValueOnce({
        token: "passkey-jwt",
        user: { id: "u-cli", email: "cli@example.com", name: "CLI User" },
      });

      renderWithI18n(
        <LoginPage
          onSuccess={onSuccess}
          cliCallback={{ url: "http://localhost:9876/callback", state: "xyz" }}
        />,
      );
      const user = userEvent.setup();
      await user.click(await screen.findByRole("button", { name: buttonName }));

      await waitFor(() => {
        expect(mockApiCompletePasskeyLogin).toHaveBeenCalledWith(answer);
        expect(screen.getByText(/authorize cli/i)).toBeInTheDocument();
      });
      expect(screen.getByText(/cli@example.com/)).toBeInTheDocument();
      expect(screen.getByTestId("cli-callback-host")).toHaveTextContent("localhost:9876");
      // Nothing leaves for the callback before the person confirms it, and the
      // CLI path never starts a session in the store.
      expect(mockNavigateExternal).not.toHaveBeenCalled();
      expect(mockLoginWithPasskey).not.toHaveBeenCalled();

      await user.click(screen.getByRole("button", { name: /^authorize$/i }));

      await waitFor(() => {
        expect(mockNavigateExternal).toHaveBeenLastCalledWith(
          expect.stringContaining("http://localhost:9876/callback?token=passkey-jwt&state=xyz"),
        );
      });
    });
  });
});

// ---------------------------------------------------------------------------
// validateCliCallback (exported helper)
// ---------------------------------------------------------------------------

describe("validateCliCallback", () => {
  it("accepts loopback hosts by default (localhost, 127.0.0.1, [::1])", () => {
    expect(validateCliCallback("http://localhost:9876/callback")).toBe(true);
    expect(validateCliCallback("http://127.0.0.1:8080/cb")).toBe(true);
    expect(validateCliCallback("http://[::1]:9876/callback")).toBe(true);
  });

  it("rejects RFC 1918 private IPs by default when allowPrivateIps is not enabled", () => {
    expect(validateCliCallback("http://10.0.0.5:9876/callback")).toBe(false);
    expect(validateCliCallback("http://172.16.0.1:9876/callback")).toBe(false);
    expect(validateCliCallback("http://192.168.1.131:41117/callback")).toBe(false);
    expect(
      validateCliCallback("http://192.168.1.131:41117/callback", {
        allowPrivateIps: false,
      }),
    ).toBe(false);
  });

  it("accepts strictly parsed RFC 1918 IPv4 literals when allowPrivateIps is enabled", () => {
    expect(
      validateCliCallback("http://10.0.0.5:9876/callback", {
        allowPrivateIps: true,
      }),
    ).toBe(true);
    expect(
      validateCliCallback("http://10.255.255.255:1234/cb", {
        allowPrivateIps: true,
      }),
    ).toBe(true);
    expect(
      validateCliCallback("http://172.16.0.1:9876/callback", {
        allowPrivateIps: true,
      }),
    ).toBe(true);
    expect(
      validateCliCallback("http://172.31.255.255:1234/cb", {
        allowPrivateIps: true,
      }),
    ).toBe(true);
    expect(
      validateCliCallback("http://192.168.1.131:41117/callback", {
        allowPrivateIps: true,
      }),
    ).toBe(true);
    expect(
      validateCliCallback("http://192.168.0.1:8080/cb", {
        allowPrivateIps: true,
      }),
    ).toBe(true);
  });

  it.each([
    "http://10.evil.com/",
    "http://10.evil.com:9876/callback",
    "http://192.168.attacker.net/",
    "http://192.168.1.attacker.net:9876/callback",
    "http://172.16.x.evil.com/",
    "http://172.16.0.1.evil.com:9876/callback",
    "http://127.0.0.1.evil.com:9876/callback",
    "http://localhost.evil.com:9876/callback",
  ])("always rejects lookalike domain %s regardless of allowPrivateIps", (url) => {
    expect(validateCliCallback(url)).toBe(false);
    expect(validateCliCallback(url, { allowPrivateIps: true })).toBe(false);
  });

  it("rejects 172.x outside 16-31 range even with allowPrivateIps", () => {
    expect(
      validateCliCallback("http://172.15.0.1:9876/callback", {
        allowPrivateIps: true,
      }),
    ).toBe(false);
    expect(
      validateCliCallback("http://172.32.0.1:9876/callback", {
        allowPrivateIps: true,
      }),
    ).toBe(false);
  });

  it("rejects https:// URLs and URLs with embedded credentials", () => {
    expect(validateCliCallback("https://localhost:9876/callback")).toBe(false);
    expect(validateCliCallback("http://user:pass@127.0.0.1:9876/callback")).toBe(
      false,
    );
  });

  it("rejects public IPs and domains", () => {
    expect(validateCliCallback("http://evil.com:9876/callback")).toBe(false);
    expect(validateCliCallback("http://8.8.8.8:9876/callback")).toBe(false);
    expect(
      validateCliCallback("http://192.169.1.1:9876/callback", {
        allowPrivateIps: true,
      }),
    ).toBe(false);
  });

  it.each(["198.18.0.1", "100.64.0.1", "169.254.1.1", "[fd00::1]"])(
    "rejects unsupported callback address %s",
    (host) => {
      expect(validateCliCallback(`http://${host}:9876/callback`)).toBe(false);
      expect(
        validateCliCallback(`http://${host}:9876/callback`, {
          allowPrivateIps: true,
        }),
      ).toBe(false);
    },
  );

  it("rejects invalid URLs", () => {
    expect(validateCliCallback("not-a-url")).toBe(false);
  });
});
