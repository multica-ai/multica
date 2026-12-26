import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor, fireEvent, within } from "@testing-library/react";
import {
  QueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";

const {
  auth,
  navigate,
  logout,
  refreshMe,
  setUser,
  acceptInvitation,
  declineInvitation,
  getInvitation,
  markOnboardingComplete,
  updateMe,
  listMyInvitations,
  listWorkspaces,
} = vi.hoisted(() => {
  const auth = { user: null as { onboarded_at: string | null; name?: string; email?: string; feature_flags?: Record<string, boolean> } | null };
  return {
    auth,
    navigate: vi.fn(),
    logout: vi.fn(),
    refreshMe: vi.fn(),
    setUser: vi.fn((user: { onboarded_at: string | null }) => {
      auth.user = user;
    }),
    acceptInvitation: vi.fn(),
    declineInvitation: vi.fn(),
    getInvitation: vi.fn(),
    markOnboardingComplete: vi.fn(),
    updateMe: vi.fn(),
    listMyInvitations: vi.fn(),
    listWorkspaces: vi.fn(),
  };
});

const ONBOARDED = { onboarded_at: "2026-11-10T00:00:00Z" };

// Mocked at the context module rather than the barrel so <AppLink> stays the
// real component and its click contract is what the test exercises.
vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: navigate, replace: navigate }),
}));

vi.mock("../auth", () => ({
  useLogout: () => logout,
}));

vi.mock("../platform", () => ({
  DragStrip: () => null,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: (s: unknown) => unknown) => {
      const state = { user: auth.user, refreshMe, setUser };
      return selector ? selector(state) : state;
    },
    {
      getState: () => ({ user: auth.user, refreshMe, setUser }),
    },
  ),
}));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    getBaseUrl: () => "http://127.0.0.1:8080",
    acceptInvitation,
    declineInvitation,
    getInvitation,
    markOnboardingComplete,
    updateMe,
    listMyInvitations,
    listWorkspaces,
  },
}));

import { ApiError } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enOnboarding from "../locales/en/onboarding.json";
import enInvite from "../locales/en/invite.json";
import zhInvite from "../locales/zh-Hans/invite.json";
import { InvitationsPage, type InvitationsPageProps } from "./invitations-page";

const TEST_RESOURCES = { en: { common: enCommon, invite: enInvite, onboarding: enOnboarding }, "zh-Hans": { invite: zhInvite } };

function renderPage(props: InvitationsPageProps = {}, locale: "en" | "zh-Hans" = "en") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <I18nProvider locale={locale} resources={TEST_RESOURCES}>
      <QueryClientProvider client={client}>
        <InvitationsPage {...props} />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

const mkInvite = (id: string, wsId: string, wsName: string, overrides = {}) => ({
  id,
  workspace_id: wsId,
  inviter_id: "u-2",
  invitee_email: "x@example.com",
  invitee_user_id: null,
  role: "member" as const,
  status: "pending" as const,
  created_at: "",
  updated_at: "",
  expires_at: "2999-01-01T00:00:00Z",
  workspace_name: wsName,
  inviter_name: "Alice",
  ...overrides,
});

const mkWs = (id: string, slug: string) => ({
  id,
  name: slug,
  slug,
  description: null,
  context: null,
  settings: {},
  repos: [],
  issue_prefix: slug.toUpperCase(),
  avatar_url: null,
  created_at: "",
  updated_at: "",
});

const row = (name: string) => screen.getByText(name).closest("li")!;

describe("InvitationsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    auth.user = { onboarded_at: null };
    refreshMe.mockImplementation(async () => {
      auth.user = ONBOARDED;
    });
    acceptInvitation.mockResolvedValue({});
    declineInvitation.mockResolvedValue(undefined);
    markOnboardingComplete.mockResolvedValue(ONBOARDED);
    listWorkspaces.mockResolvedValue([]);
  });

  it("lists every pending invitation with its own actions and a skip link", async () => {
    listMyInvitations.mockResolvedValue([
      mkInvite("inv-1", "ws-1", "Acme"),
      mkInvite("inv-2", "ws-2", "Beta Corp"),
    ]);
    renderPage();
    await waitFor(() => screen.getByText("Acme"));
    expect(within(row("Acme")).getByRole("button", { name: "Join" })).toBeInTheDocument();
    expect(within(row("Beta Corp")).getByRole("button", { name: "Decline" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("link", { name: /skip/i }));
    expect(navigate).toHaveBeenCalledWith("/onboarding");
    expect(acceptInvitation).not.toHaveBeenCalled();
  });

  it("joining a row accepts it, marks onboarded, and enters that workspace", async () => {
    listMyInvitations.mockResolvedValue([
      mkInvite("inv-1", "ws-1", "Acme"),
      mkInvite("inv-2", "ws-2", "Beta"),
    ]);
    listWorkspaces.mockResolvedValue([mkWs("ws-1", "acme"), mkWs("ws-2", "beta")]);
    renderPage();
    await waitFor(() => screen.getByText("Beta"));

    fireEvent.click(within(row("Beta")).getByRole("button", { name: "Join" }));

    await waitFor(() => {
      expect(acceptInvitation).toHaveBeenCalledWith("inv-2");
      expect(markOnboardingComplete).toHaveBeenCalledWith({
        completion_path: "invite_accept",
        workspace_id: "ws-2",
      });
      expect(navigate).toHaveBeenCalledWith("/beta/issues");
    });
    expect(acceptInvitation).toHaveBeenCalledTimes(1);
    expect(auth.user?.onboarded_at).toBe(ONBOARDED.onboarded_at);
  });

  // The workspace layout sends an un-onboarded local user back to onboarding,
  // so the store must hold the onboarded user before navigating.
  it("onboards the local user from the mark response, without a separate refresh", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme")]);
    listWorkspaces.mockResolvedValue([mkWs("ws-1", "acme")]);
    refreshMe.mockRejectedValue(new Error("network"));
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/issues"));
    expect(auth.user?.onboarded_at).toBe(ONBOARDED.onboarded_at);
    expect(refreshMe).not.toHaveBeenCalled();
  });

  it("falls back to refreshing the user when recording onboarding fails", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme")]);
    listWorkspaces.mockResolvedValue([mkWs("ws-1", "acme")]);
    markOnboardingComplete.mockRejectedValue(new Error("boom"));
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/issues"));
    expect(refreshMe).toHaveBeenCalled();
    expect(auth.user?.onboarded_at).toBe(ONBOARDED.onboarded_at);
    expect(screen.queryByText("boom")).toBeNull();
  });

  it("declining a row drops it and keeps the user on the page", async () => {
    listMyInvitations
      .mockResolvedValueOnce([mkInvite("inv-1", "ws-1", "Acme"), mkInvite("inv-2", "ws-2", "Beta")])
      .mockResolvedValue([mkInvite("inv-2", "ws-2", "Beta")]);
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Decline" }));

    await waitFor(() => expect(screen.queryByText("Acme")).toBeNull());
    expect(declineInvitation).toHaveBeenCalledWith("inv-1");
    expect(screen.getByText("Beta")).toBeInTheDocument();
    expect(navigate).not.toHaveBeenCalled();
  });

  // The invitation was concluded on another surface while this row was on
  // screen: show why, and refetch so the stale row drops.
  it("a failed join surfaces the error and refetches the pending list", async () => {
    listMyInvitations
      .mockResolvedValueOnce([mkInvite("inv-1", "ws-1", "Acme"), mkInvite("inv-2", "ws-2", "Beta")])
      .mockResolvedValue([mkInvite("inv-2", "ws-2", "Beta")]);
    acceptInvitation.mockRejectedValue(new Error("invitation is not pending"));
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() => expect(screen.getByText("invitation is not pending")).toBeInTheDocument());
    await waitFor(() => expect(screen.queryByText("Acme")).toBeNull());
    expect(navigate).not.toHaveBeenCalled();
    expect(markOnboardingComplete).not.toHaveBeenCalled();
  });

  it("explains a join the workspace's member limit refused", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme")]);
    acceptInvitation.mockRejectedValue(
      new ApiError("server fallback", 403, "Forbidden", { code: "member_limit_reached" }),
    );
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() =>
      expect(
        screen.getByText(
          "Acme is full. Ask the person who invited you; you can join once the workspace upgrades.",
        ),
      ).toBeInTheDocument(),
    );
    expect(navigate).not.toHaveBeenCalled();
  });

  it("identifies a guest and explains how to join when the plan no longer includes guests", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme", { role: "guest" })]);
    acceptInvitation.mockRejectedValue(
      new ApiError("server fallback", 403, "Forbidden", { code: "feature_locked", feature: "guests" }),
    );
    renderPage({}, "zh-Hans");
    await screen.findByText("Alice 邀请你以访客身份加入");
    fireEvent.click(within(row("Acme")).getByRole("button", { name: "加入" }));

    await screen.findByText("Acme 需要恢复 Business 套餐才能添加访客。请联系邀请你的人。");
    expect(screen.queryByText("server fallback")).toBeNull();
    expect(navigate).not.toHaveBeenCalled();
    expect(markOnboardingComplete).not.toHaveBeenCalled();
  });

  it("explains a join the workspace's guest limit refused", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme", { role: "guest" })]);
    acceptInvitation.mockRejectedValue(
      new ApiError("server fallback", 403, "Forbidden", { code: "guest_limit_reached" }),
    );
    renderPage();
    await screen.findByText("Alice invited you as a guest");

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() =>
      expect(
        screen.getByText("Acme has reached its guest limit. Ask an admin to remove a guest or revoke a pending guest invitation."),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByText("server fallback")).toBeNull();
    expect(navigate).not.toHaveBeenCalled();
  });

  it("pins and highlights the linked invitation for an onboarded user", async () => {
    auth.user = { onboarded_at: "2026-01-01T00:00:00Z" };
    const linked = mkInvite("inv-2", "ws-2", "Beta");
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme"), linked]);
    getInvitation.mockResolvedValue(linked);
    listWorkspaces.mockResolvedValue([mkWs("ws-0", "home"), mkWs("ws-2", "beta")]);
    renderPage({ invitationId: "inv-2", onBack: vi.fn() });
    await waitFor(() => screen.getByText("Beta"));

    const items = screen.getAllByRole("listitem");
    expect(within(items[0]!).getByText("Beta")).toBeInTheDocument();
    expect(items[0]).toHaveAttribute("aria-current", "true");
    expect(items[1]).not.toHaveAttribute("aria-current");
    expect(screen.getByRole("button", { name: "Back" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /skip/i })).toBeNull();

    fireEvent.click(within(items[0]!).getByRole("button", { name: "Join" }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/beta/issues"));
  });

  // The layout tour must not follow the invited flow, whatever the account's age.
  it("records the invited flow for an already onboarded user before entering", async () => {
    auth.user = { onboarded_at: "2026-01-01T00:00:00Z" };
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme")]);
    listWorkspaces.mockResolvedValue([mkWs("ws-1", "acme")]);
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/issues"));
    expect(markOnboardingComplete).toHaveBeenCalledWith({
      completion_path: "invite_accept",
      workspace_id: "ws-1",
    });
    expect(setUser.mock.invocationCallOrder[0]!).toBeLessThan(navigate.mock.invocationCallOrder[0]!);
  });

  it("lets an already onboarded user in when recording the invited flow fails", async () => {
    auth.user = { onboarded_at: "2026-01-01T00:00:00Z" };
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme")]);
    listWorkspaces.mockResolvedValue([mkWs("ws-1", "acme")]);
    markOnboardingComplete.mockRejectedValue(new Error("boom"));
    refreshMe.mockRejectedValue(new Error("network"));
    renderPage();
    await waitFor(() => screen.getByText("Acme"));

    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));

    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/issues"));
  });

  it("explains a linked invitation that can no longer be joined above the others", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme")]);
    getInvitation.mockResolvedValue(mkInvite("inv-9", "ws-9", "Gone", { status: "declined" }));
    renderPage({ invitationId: "inv-9" });

    await waitFor(() =>
      expect(screen.getByText("This invitation has already been declined.")).toBeInTheDocument(),
    );
    expect(screen.getByText("Acme")).toBeInTheDocument();
  });

  it("asks for the invited account without revealing the recipient on a forbidden link", async () => {
    listMyInvitations.mockResolvedValue([]);
    getInvitation.mockRejectedValue(new ApiError("Private details", 403, "Forbidden"));
    renderPage({ invitationId: "inv-9" });
    expect(await screen.findByText(/Sign in with the invited account/)).toBeInTheDocument();
    expect(screen.queryByText("Private details")).toBeNull();
    expect(screen.queryByRole("button", { name: "Join" })).toBeNull();
  });

  it("sends an onboarded user with nothing left to join back to the dashboard", async () => {
    auth.user = { onboarded_at: "2026-01-01T00:00:00Z" };
    listMyInvitations.mockResolvedValue([]);
    getInvitation.mockRejectedValue(new Error("invitation does not belong to you"));
    listWorkspaces.mockResolvedValue([mkWs("ws-0", "home")]);
    renderPage({ invitationId: "inv-9" });

    await waitFor(() =>
      expect(screen.getByText(/doesn't belong to your account/)).toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Go to workspace" })).toHaveAttribute(
        "href",
        "/home/issues",
      ),
    );
  });

  it("empty list falls through to onboarding via Continue button", async () => {
    listMyInvitations.mockResolvedValue([]);
    renderPage();

    await waitFor(() =>
      screen.getByRole("button", { name: /continue to setup/i }),
    );
    fireEvent.click(screen.getByRole("button", { name: /continue to setup/i }));
    expect(navigate).toHaveBeenCalledWith("/onboarding");
  });
});

describe("InvitationsPage in Multica 1.0", () => {
  const V1 = { feature_flags: { multica_v1: true } };
  beforeEach(() => {
    vi.clearAllMocks();
    auth.user = { onboarded_at: null, name: "lin", email: "lin@example.com", ...V1 };
    acceptInvitation.mockResolvedValue({});
    declineInvitation.mockResolvedValue(undefined);
    markOnboardingComplete.mockResolvedValue(ONBOARDED);
    updateMe.mockImplementation(async ({ name }: { name: string }) => ({ ...auth.user, name }));
    listWorkspaces.mockResolvedValue([{ ...mkWs("ws-1", "acme"), ...V1 }]);
  });

  it("asks for the name in the card, saves it before joining, and opens the project list", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme", V1)]);
    renderPage();
    const name = await screen.findByRole("textbox");
    expect(name).toHaveValue("lin");
    fireEvent.change(name, { target: { value: " " } });
    expect(screen.getByRole("button", { name: /Join/ })).toBeDisabled();
    fireEvent.change(name, { target: { value: "Lin Xia" } });
    fireEvent.click(screen.getByRole("button", { name: /Join/ }));

    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/projects"));
    expect(updateMe).toHaveBeenCalledWith({ name: "Lin Xia" });
    expect(updateMe.mock.invocationCallOrder[0]!).toBeLessThan(acceptInvitation.mock.invocationCallOrder[0]!);
  });

  it("does not join when the name could not be saved", async () => {
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme", V1)]);
    updateMe.mockRejectedValue(new Error("offline"));
    renderPage();
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "Lin" } });
    fireEvent.click(screen.getByRole("button", { name: /Join/ }));
    await screen.findByRole("alert");
    expect(acceptInvitation).not.toHaveBeenCalled();
  });

  it("does not ask an onboarded person again, and lets them decline", async () => {
    auth.user = { ...ONBOARDED, name: "Lin", ...V1 };
    listMyInvitations.mockResolvedValue([mkInvite("inv-1", "ws-1", "Acme", V1)]);
    renderPage();
    await screen.findByText("Acme");
    expect(screen.queryByRole("textbox")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Decline" }));
    await waitFor(() => expect(declineInvitation).toHaveBeenCalledWith("inv-1"));
  });

  it("joins one of several and keeps the rest", async () => {
    listMyInvitations.mockResolvedValue([
      mkInvite("inv-1", "ws-1", "Acme", V1),
      mkInvite("inv-2", "ws-2", "Beta", V1),
    ]);
    renderPage();
    await screen.findByText("You have 2 invitations");
    fireEvent.click(within(row("Acme")).getByRole("button", { name: "Join" }));
    await waitFor(() => expect(acceptInvitation).toHaveBeenCalledWith("inv-1"));
    expect(acceptInvitation).toHaveBeenCalledTimes(1);
    expect(declineInvitation).not.toHaveBeenCalled();
  });

  it("keeps the last invitation visible after it leaves the pending list", async () => {
    listMyInvitations.mockResolvedValueOnce([mkInvite("inv-1", "ws-1", "Acme", V1)]).mockResolvedValue([]);
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: /Join/ }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/projects"));
    await waitFor(() => expect(listMyInvitations).toHaveBeenCalledTimes(2));
    expect(screen.getByText("Acme")).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toBeDisabled();
    expect(screen.queryByText(/open the invitation/)).toBeNull();
  });

  it("keeps the card as it was while the joined workspace opens", async () => {
    const both = [mkInvite("inv-1", "ws-1", "Acme", V1), mkInvite("inv-2", "ws-2", "Beta", V1)];
    listMyInvitations.mockResolvedValueOnce(both).mockResolvedValue([both[1]]);
    renderPage();
    fireEvent.click(within(await screen.findByText("Acme").then(() => row("Acme"))).getByRole("button", { name: "Join" }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith("/acme/projects"));
    await waitFor(() => expect(listMyInvitations).toHaveBeenCalledTimes(2));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(screen.getByText("You have 2 invitations")).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toBeInTheDocument();
    for (const button of screen.getAllByRole("button", { name: "Join" })) expect(button).toBeDisabled();
  });

  it("offers to switch accounts for a forbidden link without exposing the invitee", async () => {
    listMyInvitations.mockResolvedValue([]);
    getInvitation.mockRejectedValue(new ApiError("invited@example.com", 403, "Forbidden"));
    renderPage({ invitationId: "inv-x" });

    expect(await screen.findByText(/Sign in with the invited account/)).toBeInTheDocument();
    expect(screen.getByText("lin@example.com")).toBeInTheDocument();
    expect(screen.queryByText(/invited@example.com/)).toBeNull();
    expect(screen.queryByRole("button", { name: /Join/ })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /Use another account/ }));
    expect(logout).toHaveBeenCalled();
  });

  it("says who is signed in when the link cannot be used", async () => {
    listMyInvitations.mockResolvedValue([]);
    getInvitation.mockRejectedValue(new ApiError("not found", 404, "Not Found"));
    renderPage({ invitationId: "inv-x" });
    await screen.findByText("This account can\u2019t open the invitation");
    expect(screen.getByText("lin@example.com")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Use another account/ }));
    expect(logout).toHaveBeenCalled();
  });
});
