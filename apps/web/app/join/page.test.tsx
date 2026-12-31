import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "@multica/views/locales/en/common.json";
import enAuth from "@multica/views/locales/en/auth.json";
import enSettings from "@multica/views/locales/en/settings.json";
import enInvite from "@multica/views/locales/en/invite.json";
import { ApiError } from "@multica/core/api";
import type { ReactNode } from "react";

const TEST_RESOURCES = {
  en: { common: enCommon, auth: enAuth, settings: enSettings, invite: enInvite },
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
  mockGetShareLinkInfo,
  mockJoinByShareLink,
  mockListWorkspaces,
  mockPush,
  searchParamsState,
  authStateRef,
} = vi.hoisted(() => ({
  mockGetShareLinkInfo: vi.fn(),
  mockJoinByShareLink: vi.fn(),
  mockListWorkspaces: vi.fn(),
  mockPush: vi.fn(),
  searchParamsState: { params: new URLSearchParams() },
  authStateRef: {
    state: {
      user: null as null | { id: string; email: string },
      isLoading: false,
      refreshMe: vi.fn(),
    },
  },
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: mockPush, replace: vi.fn() }),
  usePathname: () => "/join",
  useSearchParams: () => searchParamsState.params,
}));

vi.mock("@multica/core/auth", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/auth")>(
    "@multica/core/auth",
  );
  const useAuthStore = Object.assign(
    (selector: (s: typeof authStateRef.state) => unknown) =>
      selector(authStateRef.state),
    { getState: () => authStateRef.state },
  );
  return { ...actual, useAuthStore };
});

vi.mock("@multica/core/api", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/api")>(
    "@multica/core/api",
  );
  return {
    ...actual,
    api: {
      getShareLinkInfo: mockGetShareLinkInfo,
      joinByShareLink: mockJoinByShareLink,
      listWorkspaces: mockListWorkspaces,
    },
  };
});

import JoinPage from "./page";

const TEST_INFO = {
  workspace_name: "Acme",
  workspace_slug: "acme",
  creator_name: "Alice",
  role: "member",
};

describe("JoinPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    searchParamsState.params = new URLSearchParams({ code: "abc123" });
    authStateRef.state.user = null;
    authStateRef.state.isLoading = false;
    authStateRef.state.refreshMe.mockResolvedValue(undefined);
    mockGetShareLinkInfo.mockResolvedValue(TEST_INFO);
    mockListWorkspaces.mockResolvedValue([]);
  });

  it("shows the workspace preview without joining", async () => {
    render(<JoinPage />, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(screen.getByText(/You're invited to Acme/)).toBeInTheDocument(),
    );
    expect(screen.getByText("Invited by Alice")).toBeInTheDocument();
    expect(mockJoinByShareLink).not.toHaveBeenCalled();
  });

  it("shows an Administrator badge when the link grants admin access", async () => {
    mockGetShareLinkInfo.mockResolvedValue({
      ...TEST_INFO,
      role: "admin",
    });

    render(<JoinPage />, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(
        screen.getByText("You'll join this workspace as"),
      ).toBeInTheDocument(),
    );
    expect(screen.getByText("Admin")).toBeInTheDocument();
  });

  it("shows a Member badge when the link grants member access", async () => {
    mockGetShareLinkInfo.mockResolvedValue({
      ...TEST_INFO,
      role: "member",
    });

    render(<JoinPage />, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(
        screen.getByText("You'll join this workspace as"),
      ).toBeInTheDocument(),
    );
    expect(screen.getByText("Member")).toBeInTheDocument();
  });

  it("shows an error when the link is invalid", async () => {
    mockGetShareLinkInfo.mockRejectedValue(new Error("not found"));

    render(<JoinPage />, { wrapper: createWrapper() });

    await waitFor(() =>
      expect(
        screen.getByText("This invite link is invalid or has expired."),
      ).toBeInTheDocument(),
    );
    expect(mockJoinByShareLink).not.toHaveBeenCalled();
  });

  it("sends unauthenticated users to login when they click join", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = null;
    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Sign in to join" }),
    );
    expect(mockPush).toHaveBeenCalledWith(
      "/login?next=" + encodeURIComponent("/join?code=abc123"),
    );
    expect(mockJoinByShareLink).not.toHaveBeenCalled();
  });

  it("joins only when an authenticated user clicks the button", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockResolvedValue({
      member: { id: "m1" },
      workspace_id: "ws1",
      workspace_slug: "acme",
    });

    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Join workspace" }),
    );
    await waitFor(() => expect(mockJoinByShareLink).toHaveBeenCalledTimes(1));
    // The join succeeded — the page should transition to the Joined state
    // (navigation happens after a short delay).
    await waitFor(() =>
      expect(screen.getByText("Joined!")).toBeInTheDocument(),
    );
  });

  // A new user is onboarded by the join itself. Entering the workspace with the
  // old local copy makes its layout send them back to onboarding (#11233).
  it.each([
    ["after joining", () => mockJoinByShareLink.mockResolvedValue({ workspace_id: "ws2", workspace_slug: "beta" })],
    ["when already a member", () => mockJoinByShareLink.mockRejectedValue(new Error("you are already a member of this workspace"))],
  ])("refreshes the user before entering the workspace %s", async (_case, answerJoin) => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    // Its own slug: an earlier test's delayed redirect to /acme can fire here.
    mockGetShareLinkInfo.mockResolvedValue({ ...TEST_INFO, workspace_slug: "beta" });
    answerJoin();
    let finishRefresh = () => {};
    authStateRef.state.refreshMe.mockReturnValue(
      new Promise<void>((resolve) => { finishRefresh = resolve; }),
    );
    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(await screen.findByRole("button", { name: "Join workspace" }));
    await waitFor(() => expect(authStateRef.state.refreshMe).toHaveBeenCalledOnce());
    expect(mockPush).not.toHaveBeenCalledWith("/beta/issues");

    finishRefresh();
    await waitFor(() => expect(mockPush).toHaveBeenCalledWith("/beta/issues"), { timeout: 3000 });
  });

  it("redirects to the first workspace when already a member", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockRejectedValue(
      new Error("you are already a member of this workspace"),
    );
    // The account's first workspace differs from the invited one — the page
    // must route to the workspace THIS invite points at (acme), not the first.
    mockListWorkspaces.mockResolvedValue([{ id: "ws0", slug: "other" }]);

    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Join workspace" }),
    );
    await waitFor(() => expect(mockPush).toHaveBeenCalledWith("/acme/issues"));
  });

  it("shows an error when join fails for another reason", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockRejectedValue(new Error("failed to join workspace"));

    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Join workspace" }),
    );
    await waitFor(() =>
      expect(screen.getByText("failed to join workspace")).toBeInTheDocument(),
    );
  });

  it("says to ask for a new link when the link no longer works", async () => {
    mockGetShareLinkInfo.mockRejectedValue(
      new ApiError("share link not found or expired", 404, "Not Found"),
    );

    render(<JoinPage />, { wrapper: createWrapper() });

    await screen.findByRole("heading", { name: "This invite link no longer works" });
    expect(screen.getByText("Ask the person who invited you for a new one.")).toBeInTheDocument();
  });

  it("does not call the link dead when the preview fails for another reason", async () => {
    mockGetShareLinkInfo.mockRejectedValue(new Error("network error"));

    render(<JoinPage />, { wrapper: createWrapper() });

    await screen.findByRole("heading", { name: "Couldn't open invitation" });
  });

  it.each([
    [
      "seat_capacity_full",
      "All purchased member seats are in use. Ask a workspace admin to add a seat before trying again.",
    ],
    [
      "seat_capacity_unavailable",
      "Member capacity could not be verified. Please try again.",
    ],
  ])("maps %s to a user-facing capacity message", async (code, message) => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockRejectedValue(
      new ApiError("server fallback", 409, "Conflict", { code }),
    );

    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Join workspace" }),
    );
    await waitFor(() => expect(screen.getByText(message)).toBeInTheDocument());
  });

  it("explains a join the workspace's guest limit refused", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockRejectedValue(
      new ApiError("server fallback", 403, "Forbidden", { code: "guest_limit_reached" }),
    );

    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Join workspace" }),
    );
    await waitFor(() =>
      expect(
        screen.getByText("This workspace has reached its guest limit. Ask an admin to remove a guest or revoke a pending guest invitation."),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByText("server fallback")).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Acme is full" })).not.toBeInTheDocument();
  });

  it("replaces the join action with the full state when the member limit refuses", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockRejectedValue(
      new ApiError("server fallback", 403, "Forbidden", { code: "member_limit_reached" }),
    );

    render(<JoinPage />, { wrapper: createWrapper() });

    await user.click(
      await screen.findByRole("button", { name: "Join workspace" }),
    );
    await waitFor(() =>
      expect(screen.getByRole("heading", { name: "Acme is full" })).toBeInTheDocument(),
    );
    expect(
      screen.getByText("Contact the person who invited you. This link works again once the workspace upgrades."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Join workspace" })).not.toBeInTheDocument();

    // A slot frees up (an invitation revoked): the same page joins on retry.
    mockJoinByShareLink.mockResolvedValue({ workspace_id: "ws-1", workspace_slug: "acme" });
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.getByText("Joined!")).toBeInTheDocument());
    expect(mockJoinByShareLink).toHaveBeenCalledTimes(2);
  });

  it("shows a retry's own failure instead of the earlier full state", async () => {
    const user = userEvent.setup();
    authStateRef.state.user = { id: "u1", email: "a@b.com" };
    mockJoinByShareLink.mockRejectedValueOnce(
      new ApiError("server fallback", 403, "Forbidden", { code: "member_limit_reached" }),
    );
    render(<JoinPage />, { wrapper: createWrapper() });
    await user.click(await screen.findByRole("button", { name: "Join workspace" }));
    await screen.findByRole("heading", { name: "Acme is full" });

    // The link was revoked in the meantime.
    mockJoinByShareLink.mockRejectedValueOnce(
      new ApiError("share link not found or expired", 404, "Not Found"),
    );
    await user.click(screen.getByRole("button", { name: "Try again" }));

    await screen.findByRole("heading", { name: "This invite link no longer works" });
    expect(screen.getByText("Ask the person who invited you for a new one.")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Acme is full" })).not.toBeInTheDocument();
  });
});
