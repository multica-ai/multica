import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import type { User } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const mockUpdateMe = vi.hoisted(() => vi.fn());
const mockGetMyGitHubConnectURL = vi.hoisted(() => vi.fn());
const mockDisconnectMyGitHub = vi.hoisted(() => vi.fn());
const mockGetMe = vi.hoisted(() => vi.fn());
const mockOpenExternal = vi.hoisted(() => vi.fn());
const mockSetUser = vi.hoisted(() => vi.fn());

const userRef = vi.hoisted(() => ({
  current: {
    id: "user-1",
    name: "Alice",
    email: "alice@company.example",
    avatar_url: null,
    onboarded_at: null,
    onboarding_questionnaire: {},
    language: null,
    profile_description: "",
    timezone: null,
    github_login: null,
    github_noreply_email: null,
    git_name: null,
    git_email: null,
    created_at: "",
    updated_at: "",
  } as User,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: User; setUser: typeof mockSetUser }) => unknown) =>
    selector({ user: userRef.current, setUser: mockSetUser }),
}));
vi.mock("@multica/core/api", () => ({
  api: {
    updateMe: mockUpdateMe,
    getMyGitHubConnectURL: mockGetMyGitHubConnectURL,
    disconnectMyGitHub: mockDisconnectMyGitHub,
    getMe: mockGetMe,
  },
}));
const isDesktopRef = vi.hoisted(() => ({ current: false }));

vi.mock("../../platform", () => ({
  isDesktopShell: () => isDesktopRef.current,
  openExternal: mockOpenExternal,
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { GitIdentitySection } from "./git-identity-section";

const TEST_RESOURCES = { en: { common: enCommon, settings: enSettings } };

function Wrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

describe("GitIdentitySection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    isDesktopRef.current = false;
    userRef.current = {
      id: "user-1",
      name: "Alice",
      email: "alice@company.example",
      avatar_url: null,
      onboarded_at: null,
      onboarding_questionnaire: {},
      language: null,
      profile_description: "",
      timezone: null,
      github_login: null,
      github_noreply_email: null,
      git_name: null,
      git_email: null,
      created_at: "",
      updated_at: "",
    };
  });

  it("connects personal GitHub identity via OAuth URL", async () => {
    const user = userEvent.setup();
    mockGetMyGitHubConnectURL.mockResolvedValueOnce({
      configured: true,
      url: "https://github.com/login/oauth/authorize?client_id=abc&state=user:user-1",
    });

    render(<GitIdentitySection />, { wrapper: Wrapper });

    await user.click(screen.getByRole("button", { name: /Connect GitHub/i }));
    await waitFor(() => {
      expect(mockGetMyGitHubConnectURL).toHaveBeenCalledWith({ desktop: false });
      expect(mockOpenExternal).toHaveBeenCalledWith(
        "https://github.com/login/oauth/authorize?client_id=abc&state=user:user-1",
        { webTarget: "same-tab" },
      );
    });
  });

  it("shows linked GitHub handle, co-author trailer preview, and disconnects cleanly", async () => {
    const user = userEvent.setup();
    userRef.current = {
      ...userRef.current,
      github_login: "alice-dev",
      github_noreply_email: "42+alice-dev@users.noreply.github.com",
    };
    mockDisconnectMyGitHub.mockResolvedValueOnce({
      ...userRef.current,
      github_login: null,
      github_noreply_email: null,
    });

    render(<GitIdentitySection />, { wrapper: Wrapper });

    expect(screen.getByText(/@alice-dev/)).toBeInTheDocument();
    expect(
      screen.getByText("Co-authored-by: Alice <42+alice-dev@users.noreply.github.com>"),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Disconnect/i }));
    await waitFor(() => {
      expect(mockDisconnectMyGitHub).toHaveBeenCalled();
      expect(mockSetUser).toHaveBeenCalledWith(
        expect.objectContaining({ github_login: null, github_noreply_email: null }),
      );
    });
  });

  it("lets users configure manual Git name and email and saves on blur", async () => {
    const user = userEvent.setup();
    mockUpdateMe.mockResolvedValueOnce({
      ...userRef.current,
      git_name: "Alice Smith",
      git_email: "alice@git.internal",
    });

    render(<GitIdentitySection />, { wrapper: Wrapper });

    await user.click(screen.getByRole("button", { name: /Configure/i }));
    const nameInput = screen.getByLabelText(/Git commit name/i);
    const emailInput = screen.getByLabelText(/Git commit email/i);
    await user.type(nameInput, "Alice Smith");
    await user.type(emailInput, "alice@git.internal");
    await user.tab();

    await waitFor(() => {
      expect(mockUpdateMe).toHaveBeenCalledWith({
        git_name: "Alice Smith",
        git_email: "alice@git.internal",
      });
    });
    expect(
      screen.getByText("Co-authored-by: Alice Smith <alice@git.internal>"),
    ).toBeInTheDocument();
  });

  it("refreshes /api/me on window focus after starting Desktop GitHub connect", async () => {
    const user = userEvent.setup();
    isDesktopRef.current = true;
    mockGetMyGitHubConnectURL.mockResolvedValueOnce({
      configured: true,
      url: "https://github.com/login/oauth/authorize?client_id=abc&state=user:user-1.desktop-1",
    });
    mockGetMe.mockResolvedValueOnce({
      ...userRef.current,
      github_login: "alice-desktop",
      github_noreply_email: "99+alice-desktop@users.noreply.github.com",
    });

    render(<GitIdentitySection />, { wrapper: Wrapper });

    await user.click(screen.getByRole("button", { name: /Connect GitHub/i }));
    await waitFor(() => {
      expect(mockGetMyGitHubConnectURL).toHaveBeenCalledWith({ desktop: true });
    });

    window.dispatchEvent(new Event("focus"));
    await waitFor(() => {
      expect(mockGetMe).toHaveBeenCalled();
      expect(mockSetUser).toHaveBeenCalledWith(
        expect.objectContaining({ github_login: "alice-desktop" }),
      );
    });
  });
});
