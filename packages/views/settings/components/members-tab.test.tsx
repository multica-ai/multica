import { useSyncExternalStore, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { configStore } from "@multica/core/config";
import {
  BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
  BULK_MEMBER_PROVISIONING_FLAG,
  WORKSPACE_GUESTS_FLAG,
} from "@multica/core/feature-flags";
import { formatExpectedDate } from "../../test/expected-date";
import { renderWithI18n } from "../../test/i18n";

const mockCreateMember = vi.hoisted(() => vi.fn());
const mockCreateShareLink = vi.hoisted(() => vi.fn());
const refetchMembers = vi.hoisted(() => vi.fn());
const refetchInvitations = vi.hoisted(() => vi.fn());
const refetchShareLinks = vi.hoisted(() => vi.fn());
const mockRevokeInvitation = vi.hoisted(() => vi.fn());
const mockUpdateMember = vi.hoisted(() => vi.fn());
const mockProvisionMembers = vi.hoisted(() => vi.fn());
const workspace = vi.hoisted(() => ({ id: "ws-1", name: "Acme", slug: "acme" }));
// The URL the settings router holds; `setSearch` stands in for navigation.
const url = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  const state = { search: "" };
  return {
    get: () => state.search,
    set: (search: string) => {
      state.search = search;
      listeners.forEach((listener) => listener());
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
});
const data = vi.hoisted(() => ({
  members: [] as Array<Record<string, unknown>>,
  invitations: [] as Array<Record<string, unknown>>,
  shareLinks: [] as Array<Record<string, unknown>>,
  summary: null as Record<string, unknown> | null,
  memberLimit: null as Record<string, unknown> | null,
  guestLimit: null as Record<string, unknown> | null,
  features: null as Record<string, unknown> | null,
  projects: [] as Array<Record<string, unknown>>,
  membersLoaded: true,
  membersError: false as boolean | Error,
  membersFetching: false,
  invitationsLoaded: true,
  invitationsError: false as boolean | Error,
  invitationsFetching: false,
  shareLinksLoaded: true,
  shareLinksError: false as boolean | Error,
  shareLinksFetching: false,
}));
const mockInvalidateQueries = vi.hoisted(() => vi.fn(() => Promise.resolve()));
const mockStartTrial = vi.hoisted(() => vi.fn());

vi.mock("@tanstack/react-query", () => ({
  queryOptions: <T,>(opts: T) => opts,
  useQuery: (opts: { queryKey: unknown[] }) => {
    const key = JSON.stringify(opts.queryKey);
    if (key.includes('"guest-limit"')) return { data: data.guestLimit };
    if (key.includes("workspace-features")) return { data: data.features ?? data.summary };
    if (key.includes('"limit"')) return { data: data.memberLimit };
    if (key.includes("invitations")) {
      const isError = Boolean(data.invitationsError);
      return {
        data: data.invitationsLoaded ? data.invitations : undefined,
        isPending: !data.invitationsLoaded && !isError,
        isError,
        error: data.invitationsError instanceof Error ? data.invitationsError : isError ? new Error("failed") : null,
        isFetching: data.invitationsFetching,
        isSuccess: data.invitationsLoaded && !isError,
        refetch: refetchInvitations,
      };
    }
    if (key.includes("share-links")) {
      const isError = Boolean(data.shareLinksError);
      return {
        data: data.shareLinksLoaded ? data.shareLinks : undefined,
        isPending: !data.shareLinksLoaded && !isError,
        isError,
        error: data.shareLinksError instanceof Error ? data.shareLinksError : isError ? new Error("failed") : null,
        isFetching: data.shareLinksFetching,
        isSuccess: data.shareLinksLoaded && !isError,
        refetch: refetchShareLinks,
      };
    }
    if (key.includes("members")) {
      const isError = Boolean(data.membersError);
      return {
        data: data.membersLoaded ? data.members : undefined,
        isPending: !data.membersLoaded && !isError,
        isError,
        error: data.membersError instanceof Error ? data.membersError : isError ? new Error("failed") : null,
        isFetching: data.membersFetching,
        isSuccess: data.membersLoaded && !isError,
        refetch: refetchMembers,
      };
    }
    if (key.includes("projects")) return { data: data.projects };
    return { data: data.summary };
  },
  useQueryClient: () => ({
    invalidateQueries: mockInvalidateQueries,
    fetchQuery: vi.fn(),
  }),
}));
vi.mock("@multica/core/billing", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/billing")>()),
  usePreviewWorkspaceSeatPurchase: () => ({ mutateAsync: vi.fn() }),
  usePurchaseWorkspaceSeats: () => ({ mutateAsync: vi.fn() }),
  useStartWorkspaceTrial: () => ({ mutateAsync: mockStartTrial, isPending: false }),
  workspaceSubscriptionSummaryOptions: (wsId: string) => ({
    queryKey: ["billing", wsId, "summary"],
  }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => workspace.id }));
const copy = vi.hoisted(() => vi.fn());
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copy }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => workspace,
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    createMember: mockCreateMember,
    createShareLink: mockCreateShareLink,
    revokeInvitation: mockRevokeInvitation,
    updateMember: mockUpdateMember,
    provisionMembers: mockProvisionMembers,
  },
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  const useAuthStore = Object.assign(
    (selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state),
    { getState: () => state },
  );
  return { useAuthStore };
});
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => <span /> }));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
  useOptionalNavigation: () => {
    const search = useSyncExternalStore(url.subscribe, url.get);
    const go = (href: string) => url.set(href.split("?")[1] ?? "");
    return {
      getShareableUrl: (path: string) => "https://app.example" + path,
      pathname: "/acme/settings",
      searchParams: new URLSearchParams(search),
      push: go,
      replace: go,
    };
  },
}));
vi.mock("sonner", () => ({ toast: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() }) }));

import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { readUpgradeInvite, saveUpgradeInvite } from "@multica/core/billing";
import { MembersTab } from "./members-tab";

const member = (id: string, name: string, role: string) => ({
  id: `m-${id}`,
  user_id: id,
  workspace_id: "ws-1",
  role,
  name,
  email: `${name.toLowerCase().split(" ")[0]}@acme.dev`,
  avatar_url: null,
  created_at: "2025-01-08T00:00:00Z",
});

beforeEach(() => {
  vi.clearAllMocks();
  Object.assign(workspace, { id: "ws-1", name: "Acme", slug: "acme" });
  // clearAllMocks keeps implementations; a rejection set by one test must not
  // leak into the next.
  mockCreateMember.mockReset();
  mockCreateShareLink.mockReset();
  mockRevokeInvitation.mockReset();
  mockUpdateMember.mockReset();
  mockStartTrial.mockReset();
  url.set("tab=members");
  data.members = [
    member("user-1", "Ada Lovelace", "owner"),
    member("user-2", "Grace Hopper", "admin"),
    member("user-3", "Alan Turing", "member"),
  ];
  data.invitations = [
    {
      id: "inv-1",
      workspace_id: "ws-1",
      inviter_id: "user-1",
      invitee_email: "linus@acme.dev",
      invitee_user_id: null,
      role: "member",
      status: "pending",
      created_at: "2025-03-01T00:00:00Z",
      updated_at: "2025-03-01T00:00:00Z",
      expires_at: new Date(Date.now() + 7 * 86_400_000).toISOString(),
    },
  ];
  copy.mockResolvedValue(true);
  mockCreateMember.mockImplementation(async (_, request) => ({
    ...data.invitations[0],
    id: "inv-2",
    invitee_email: request.email,
    role: request.role,
  }));
  data.shareLinks = [];
  data.summary = null;
  data.memberLimit = null;
  data.guestLimit = null;
  data.features = null;
  data.projects = [];
  data.membersLoaded = true;
  data.membersError = false;
  data.membersFetching = false;
  data.invitationsLoaded = true;
  data.invitationsError = false;
  data.invitationsFetching = false;
  data.shareLinksLoaded = true;
  data.shareLinksError = false;
  data.shareLinksFetching = false;
  localStorage.clear();
  configStore.getState().setFeatureFlags({});
});

describe("MembersTab", () => {
  it("does not transfer a provisioning draft between workspaces", async () => {
    configStore.getState().setFeatureFlags({ [BULK_MEMBER_PROVISIONING_FLAG]: true });
    data.members[0] = member("user-1", "Ada Lovelace", "owner");
    const user = userEvent.setup();
    const { rerender } = renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Provision members" }));
    await user.type(screen.getByRole("textbox", { name: "Email addresses" }), "seed@example.test");

    Object.assign(workspace, { id: "ws-2", name: "Studio", slug: "studio" });
    data.members[0] = { ...data.members[0], workspace_id: workspace.id };
    rerender(<MembersTab />);

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Provision members" }));
    expect(screen.getByRole("textbox", { name: "Email addresses" })).toHaveValue("");
    expect(mockProvisionMembers).not.toHaveBeenCalled();
  });

  it.each(["member", "admin", "owner"])("only exposes provisioning to a flagged owner, not %s by default", async (role) => {
    data.members[0] = member("user-1", "Ada Lovelace", role);
    const { rerender } = renderWithI18n(<MembersTab />);
    expect(screen.queryByRole("button", { name: "Provision members" })).toBeNull();
    act(() => configStore.getState().setFeatureFlags({ [BULK_MEMBER_PROVISIONING_FLAG]: true }));
    rerender(<MembersTab />);
    if (role === "owner") {
      await userEvent.click(screen.getByRole("button", { name: "Provision members" }));
      expect(screen.getByRole("dialog", { name: "Provision seed members" })).toBeInTheDocument();
    } else {
      expect(screen.queryByRole("button", { name: "Provision members" })).toBeNull();
    }
  });

  it("refreshes the member limit after provisioning", async () => {
    data.members[0] = member("user-1", "Ada Lovelace", "owner");
    configStore.getState().setFeatureFlags({ [BULK_MEMBER_PROVISIONING_FLAG]: true });
    mockProvisionMembers.mockResolvedValue({
      summary: { total: 1, created: 1, added: 0, already_member: 0, duplicate: 0, invalid: 0, failed: 0 },
      results: [{ email: "seed@example.test", role: "member", status: "created" }],
    });
    renderWithI18n(<MembersTab />);

    await userEvent.click(screen.getByRole("button", { name: "Provision members" }));
    const dialog = screen.getByRole("dialog", { name: "Provision seed members" });
    await userEvent.type(within(dialog).getByRole("textbox"), "seed@example.test");
    await userEvent.click(within(dialog).getByRole("button", { name: "Provision members" }));

    await waitFor(() =>
      expect(mockInvalidateQueries).toHaveBeenCalledWith({
        queryKey: ["workspaces", "ws-1", "members", "limit"],
      }),
    );
  });

  it("lists members with their role and marks the current user", () => {
    renderWithI18n(<MembersTab />);

    expect(screen.getByRole("tab", { name: /Members\s*3/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("You")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Actions for Grace Hopper" })).toBeInTheDocument();
    // Nobody manages their own membership from this list.
    expect(screen.queryByRole("button", { name: "Actions for Ada Lovelace" })).toBeNull();
  });

  it("filters members by name or email", () => {
    renderWithI18n(<MembersTab />);
    const search = screen.getByRole("searchbox", { name: "Search name or email" });

    fireEvent.change(search, { target: { value: "grace@" } });
    expect(screen.getByText("Grace Hopper")).toBeInTheDocument();
    expect(screen.queryByText("Alan Turing")).toBeNull();

    fireEvent.change(search, { target: { value: "nobody" } });
    expect(screen.getByText("No members match this search.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Clear search" }));
    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("Alan Turing")).toBeInTheDocument();
  });

  it("shows when each pending invitation was sent and expires", async () => {
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);

    await user.click(screen.getByRole("tab", { name: /Pending invitations\s*1/ }));
    expect(screen.getByText("linus@acme.dev")).toBeInTheDocument();
    expect(screen.getByText(/Sent .* · Expires /)).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Revoke invitation for linus@acme.dev" }),
    ).toBeInTheDocument();
  });

  it("keeps the open list in the URL and follows it while on the page", async () => {
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);

    await user.click(screen.getByRole("tab", { name: /Pending invitations\s*1/ }));
    expect(url.get()).toBe("tab=members&section=invitations");

    // A search result or back/forward changes the URL without remounting.
    act(() => url.set("tab=members&section=links"));
    expect(screen.getByRole("tab", { name: /General links\s*0/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    act(() => url.set("tab=members"));
    expect(screen.getByRole("tab", { name: /Members\s*3/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("opens the tab a deep link names", () => {
    url.set("tab=members&section=links");
    renderWithI18n(<MembersTab />);
    expect(screen.getByRole("tab", { name: /General links\s*0/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByText("No general links yet.")).toBeInTheDocument();
  });

  it("copies the created invitation in place and starts another with a clean form", async () => {
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);

    await user.click(screen.getByRole("button", { name: "Invite member" }));
    const dialog = await screen.findByRole("dialog", { name: "Invite member" });
    await user.type(within(dialog).getByRole("textbox", { name: "Email" }), "new@acme.dev");
    await user.click(within(dialog).getByRole("button", { name: "Invite" }));

    await waitFor(() =>
      expect(mockCreateMember).toHaveBeenCalledWith("ws-1", {
        email: "new@acme.dev",
        role: "member",
      }),
    );
    expect(await screen.findByRole("dialog", { name: "Invitation created" })).toBe(dialog);
    expect(within(dialog).getByText("new@acme.dev")).toBeInTheDocument();
    expect(copy).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Copy personal link" }));
    expect(copy).toHaveBeenCalledWith("https://app.example/invite/inv-2");
    expect(await within(dialog).findByRole("button", { name: "Copied" })).toBeEnabled();
    await user.click(within(dialog).getByRole("button", { name: "Invite another" }));
    expect(within(dialog).getByRole("textbox", { name: "Email" })).toHaveValue("");
    expect(mockCreateMember).toHaveBeenCalledTimes(1);
  });

  it("recovers a pending link even when the workspace is full without upgrading or sending", async () => {
    data.memberLimit = { action: "enforce", limit: 4, members: 3, pendingInvitations: 1 };
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Invite member" }));
    await user.type(await screen.findByRole("textbox", { name: "Email" }), "LINUS@acme.dev");
    await user.click(screen.getByRole("button", { name: "View invitation" }));
    await user.click(screen.getByRole("button", { name: "Copy personal link" }));
    expect(copy).toHaveBeenCalledWith("https://app.example/invite/inv-1");
    expect(mockCreateMember).not.toHaveBeenCalled();
    expect(mockStartTrial).not.toHaveBeenCalled();
    expect(localStorage.getItem("multica:upgrade_invite:acme")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("allows a fresh invitation when a cached pending row has expired", async () => {
    data.invitations[0]!.expires_at = "2025-03-08T00:00:00Z";
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Invite member" }));
    await user.type(await screen.findByRole("textbox", { name: "Email" }), "linus@acme.dev");
    expect(screen.getByRole("button", { name: "Invite" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "View invitation" })).toBeNull();
  });

  it("recovers the original link after a concurrent invitation without changing its role", async () => {
    mockCreateMember.mockRejectedValueOnce(new ApiError("Conflict", 409, "Conflict"));
    refetchInvitations.mockResolvedValueOnce({
      data: [{ ...data.invitations[0], invitee_email: "new@acme.dev", role: "admin" }],
    });
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Invite member" }));
    await user.type(await screen.findByRole("textbox", { name: "Email" }), "new@acme.dev");
    await user.click(screen.getByRole("button", { name: "Invite" }));
    const dialog = await screen.findByRole("dialog", { name: "Invitation pending" });
    expect(dialog).toHaveTextContent("Admin");
    await user.click(within(dialog).getByRole("button", { name: "Copy personal link" }));
    expect(copy).toHaveBeenCalledWith("https://app.example/invite/inv-1");
    expect(mockCreateMember).toHaveBeenCalledTimes(1);
  });

  it("offers manual copy of the same personal URL when the clipboard is unavailable", async () => {
    copy.mockResolvedValueOnce(false);
    url.set("tab=members&section=invitations");
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Copy link" }));
    const input = await screen.findByRole("textbox", { name: "Copy link" });
    expect(input).toHaveValue("https://app.example/invite/inv-1");
    expect(input).toHaveAttribute("readonly");
    expect(mockCreateMember).not.toHaveBeenCalled();
  });

  it("distinguishes replacing a general link from copying a personal one", async () => {
    data.shareLinks = [{ id: "link", code: "group", role: "member", use_count: 0 }];
    url.set("tab=members&section=links");
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Copy link" }));
    expect(copy).toHaveBeenCalledWith("https://app.example/join?code=group");
    await user.click(screen.getByRole("button", { name: "Replace general link" }));
    expect(await screen.findByText(/old general link will stop working/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Confirm replacement" })).toBeEnabled();
  });

  it("creates general links with the limits the dialog shows", async () => {
    url.set("tab=members&section=links");
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);
    await user.click(screen.getByRole("button", { name: "Create general link" }));
    const dialog = await screen.findByRole("dialog", { name: "Create general link" });
    expect(dialog).toHaveTextContent("until it expires, 100 people have joined, or you revoke it");

    const expiry = within(dialog).getByRole("combobox", { name: "Expires after" });
    expect(expiry).toHaveTextContent("7 days");
    await user.click(expiry);
    // Every link ends, so there is no "never" to pick.
    expect((await screen.findAllByRole("option")).map((option) => option.textContent)).toEqual([
      "24 hours",
      "7 days",
      "30 days",
    ]);
    await user.click(screen.getByRole("option", { name: "7 days" }));

    await user.click(within(dialog).getByRole("button", { name: "Generate" }));
    expect(mockCreateShareLink).toHaveBeenCalledWith("ws-1", {
      role: "member",
      expires_in: 168,
      max_uses: 100,
    });
  });

  it("keeps the invite dialog open when sending fails", async () => {
    mockCreateMember.mockRejectedValue(new Error("nope"));
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);

    await user.click(screen.getByRole("button", { name: "Invite member" }));
    const dialog = await screen.findByRole("dialog", { name: "Invite member" });
    await user.type(within(dialog).getByRole("textbox", { name: "Email" }), "new@acme.dev");
    await user.click(within(dialog).getByRole("button", { name: "Invite" }));

    await waitFor(() => expect(mockCreateMember).toHaveBeenCalled());
    expect(screen.getByRole("dialog", { name: "Invite member" })).toBeInTheDocument();
  });

  it("links seat usage to billing when subscriptions are on", () => {
    configStore
      .getState()
      .setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
    data.summary = { seatCapacity: { used: 3, reserved: 1, purchased: 5 } };
    renderWithI18n(<MembersTab />);

    expect(screen.getByText(/4 of 5 seats used/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Manage seats" })).toHaveAttribute(
      "href",
      "/acme/settings?tab=billing",
    );
  });

  it("tells a manager a removed member's paid seat stops being billed at the renewal", async () => {
    configStore
      .getState()
      .setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
    const currentPeriodEnd = "2027-01-04T00:00:00Z";
    data.summary = {
      entitlement: { currentPeriodEnd },
      seatCapacity: { used: 3, reserved: 1, purchased: 5 },
    };
    const user = userEvent.setup();
    renderWithI18n(<MembersTab />);

    await user.click(screen.getByRole("button", { name: "Actions for Alan Turing" }));
    await user.click(await screen.findByRole("menuitem", { name: /Remove from workspace/ }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent(
      `Their paid seat stays available to someone else until ${formatExpectedDate(currentPeriodEnd)} and is no longer billed after that.`,
    );
  });

  describe("member limit", () => {
    const LIMIT_KEY = ["workspaces", "ws-1", "members", "limit"];
    const enableBilling = () =>
      configStore.getState().setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
    const openInvite = async (user: ReturnType<typeof userEvent.setup>, email = "sarah@acme.dev") => {
      await user.click(screen.getByRole("button", { name: "Invite member" }));
      const dialog = await screen.findByRole("dialog", { name: "Invite member" });
      await user.type(within(dialog).getByRole("textbox", { name: "Email" }), email);
      return dialog;
    };

    it("turns a full enforced limit into upgrade and invite, holding the invitation for that checkout", async () => {
      enableBilling();
      data.memberLimit = { action: "enforce", limit: 5, members: 4, pendingInvitations: 1 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "This plan allows up to 5 members. The workspace is full.",
      );
      expect(within(dialog).getByRole("alert")).toHaveTextContent("Pending invitations take a slot too (1 now)");
      expect(within(dialog).getByText("5 / 5 members")).toBeInTheDocument();
      expect(within(dialog).queryByRole("button", { name: "Invite" })).toBeNull();

      await user.click(within(dialog).getByRole("button", { name: "Upgrade and invite" }));

      expect(mockCreateMember).not.toHaveBeenCalled();
      const params = new URLSearchParams(url.get());
      expect(params.get("tab")).toBe("billing");
      expect(params.get("upgrade")).toBe("pro");
      const token = params.get("held_invite");
      expect(token).toBeTruthy();
      expect(readUpgradeInvite("acme", token!)).toMatchObject({ email: "sarah@acme.dev", role: "member", checkout: null });
    });

    it.each([
      ["not-an-email", "Enter a valid email address."],
      ["ada@acme.dev", "ada@acme.dev is already a member of this workspace."],
    ])("does not start an upgrade for %s, which could not be invited after paying", async (email, message) => {
      enableBilling();
      data.memberLimit = { action: "enforce", limit: 5, members: 4, pendingInvitations: 1 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user, email);
      await user.click(within(dialog).getByRole("button", { name: "Upgrade and invite" }));

      expect(toast.error).toHaveBeenCalledWith(message);
      expect(new URLSearchParams(url.get()).get("tab")).toBe("members");
      expect(localStorage.getItem("multica:upgrade_invite:acme")).toBeNull();
      expect(screen.getByRole("dialog", { name: "Invite member" })).toBeInTheDocument();
    });

    it("waits for the invitation list before an upgrade can buy a seat", async () => {
      enableBilling();
      data.memberLimit = { action: "enforce", limit: 5, members: 4, pendingInvitations: 1 };
      data.invitationsLoaded = false;
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user, "linus@acme.dev");
      const upgrade = within(dialog).getByRole("button", { name: "Upgrade and invite" });
      expect(upgrade).toBeDisabled();
      await user.click(upgrade);
      await user.keyboard("{Enter}");

      expect(new URLSearchParams(url.get()).get("tab")).toBe("members");
      expect(localStorage.getItem("multica:upgrade_invite:acme")).toBeNull();
    });

    it("offers no upgrade when Billing is off, only ways to free a slot", async () => {
      data.memberLimit = { action: "enforce", limit: 5, members: 5, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "Revoke a pending invitation or remove a member to free a slot.",
      );
      expect(within(dialog).queryByRole("button", { name: "Upgrade and invite" })).toBeNull();
      expect(within(dialog).getByRole("button", { name: "Invite" })).toBeDisabled();
    });

    it("tells a workspace over its limit how many slots are taken, not to remove one member", async () => {
      enableBilling();
      data.memberLimit = { action: "enforce", limit: 2, members: 5, pendingInvitations: 1 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      const alert = within(dialog).getByRole("alert");
      expect(alert).toHaveTextContent("6 of 2 member slots are taken, pending invitations included.");
      expect(alert).toHaveTextContent("until fewer than 2 are taken");
      expect(alert).not.toHaveTextContent("remove a member first");
      expect(within(dialog).getByRole("button", { name: "Upgrade and invite" })).toBeEnabled();
    });

    it("tells a workspace over its limit how many slots to free when Billing is off", async () => {
      data.memberLimit = { action: "enforce", limit: 2, members: 4, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "4 of 2 member slots are taken, pending invitations included. Remove members or revoke invitations until fewer than 2 are taken.",
      );
      expect(within(dialog).queryByRole("button", { name: "Upgrade and invite" })).toBeNull();
    });

    it("stays out of the way while the limit is only observed", async () => {
      enableBilling();
      data.memberLimit = { action: "observe", limit: 5, members: 6, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      expect(within(dialog).queryByRole("alert")).toBeNull();
      expect(within(dialog).queryByText(/members$/)).toBeNull();
      await user.click(within(dialog).getByRole("button", { name: "Invite" }));
      await waitFor(() => expect(mockCreateMember).toHaveBeenCalled());
    });

    describe("when the workspace may still start its Business trial", () => {
      const offerTrial = () => {
        enableBilling();
        data.memberLimit = { action: "enforce", limit: 2, members: 2, pendingInvitations: 0 };
        data.summary = { availableActions: { checkout: true, startTrial: true } };
      };

      it("offers the trial first and keeps Pro one click away", async () => {
        offerTrial();
        const user = userEvent.setup();
        renderWithI18n(<MembersTab />);

        const dialog = await openInvite(user);
        const alert = within(dialog).getByRole("alert");
        expect(alert).toHaveTextContent("This plan allows up to 2 members. The workspace is full.");
        expect(alert).toHaveTextContent("Try Business free for 14 days and keep inviting, with no card.");
        expect(within(dialog).queryByRole("button", { name: "Upgrade and invite" })).toBeNull();

        await user.click(within(alert).getByRole("button", { name: "Upgrade to Pro instead" }));
        expect(mockStartTrial).not.toHaveBeenCalled();
        const params = new URLSearchParams(url.get());
        expect(params.get("tab")).toBe("billing");
        expect(params.get("upgrade")).toBe("pro");
      });

      it("starts the trial, then sends the invitation", async () => {
        offerTrial();
        mockStartTrial.mockResolvedValue({});
        const user = userEvent.setup();
        renderWithI18n(<MembersTab />);

        const dialog = await openInvite(user);
        await user.click(within(dialog).getByRole("button", { name: "Start trial and invite" }));

        await waitFor(() =>
          expect(mockCreateMember).toHaveBeenCalledWith("ws-1", { email: "sarah@acme.dev", role: "member" }),
        );
        expect(await screen.findByRole("button", { name: "Copy personal link" })).toBeEnabled();
        expect(mockStartTrial).toHaveBeenCalledWith("member_limit");
        expect(mockStartTrial.mock.invocationCallOrder[0]).toBeLessThan(
          mockCreateMember.mock.invocationCallOrder[0]!,
        );
        expect(new URLSearchParams(url.get()).get("tab")).toBe("members");
        await waitFor(() => expect(screen.queryByRole("dialog", { name: "Invite member" })).toBeNull());
      });

      it("starts no trial for an invitation that could not be sent", async () => {
        offerTrial();
        const user = userEvent.setup();
        renderWithI18n(<MembersTab />);

        const dialog = await openInvite(user, "ada@acme.dev");
        await user.click(within(dialog).getByRole("button", { name: "Start trial and invite" }));

        expect(toast.error).toHaveBeenCalledWith("ada@acme.dev is already a member of this workspace.");
        expect(mockStartTrial).not.toHaveBeenCalled();
        expect(mockCreateMember).not.toHaveBeenCalled();
      });

      it("does not send an invitation on a stale trial offer", async () => {
        offerTrial();
        mockStartTrial.mockRejectedValue(new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" }));
        const user = userEvent.setup();
        renderWithI18n(<MembersTab />);

        const dialog = await openInvite(user);
        await user.click(within(dialog).getByRole("button", { name: "Start trial and invite" }));

        await waitFor(() => expect(toast).toHaveBeenCalledWith("This workspace can't start a trial", expect.anything()));
        expect(mockCreateMember).not.toHaveBeenCalled();
        expect(within(dialog).getByDisplayValue("sarah@acme.dev")).toBeInTheDocument();
      });

      it("keeps the invitation when the trial does not start", async () => {
        offerTrial();
        mockStartTrial.mockRejectedValue(new Error("network"));
        const user = userEvent.setup();
        renderWithI18n(<MembersTab />);

        const dialog = await openInvite(user);
        await user.click(within(dialog).getByRole("button", { name: "Start trial and invite" }));

        await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Couldn't start the trial. Try again."));
        expect(mockCreateMember).not.toHaveBeenCalled();
        expect(screen.getByRole("dialog", { name: "Invite member" })).toBeInTheDocument();
      });
    });

    it("sends the held invitation Billing hands back and consumes only that one", async () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "admin" });
      const other = saveUpgradeInvite("acme", { email: "omar@acme.dev", role: "member" });
      url.set(`tab=members&invite=resume&held_invite=${token}`);
      renderWithI18n(<MembersTab />);

      await waitFor(() =>
        expect(mockCreateMember).toHaveBeenCalledWith("ws-1", {
          email: "sarah@acme.dev",
          role: "admin",
        }),
      );
      await waitFor(() => expect(readUpgradeInvite("acme", token)).toBeNull());
      expect(mockCreateMember).toHaveBeenCalledTimes(1);
      expect(await screen.findByRole("button", { name: "Copy personal link" })).toBeEnabled();
      // Another tab's held invitation is still waiting on its own checkout.
      expect(readUpgradeInvite("acme", other)).not.toBeNull();
      const params = new URLSearchParams(url.get());
      expect(params.has("invite")).toBe(false);
      expect(params.has("held_invite")).toBe(false);
    });

    // Right after the upgrade the server may still refuse on the Free policy
    // it re-read moments before payment; the send retries past that window.
    it("retries a held invitation the stale Free policy refused, then consumes it", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        mockCreateMember.mockRejectedValueOnce(new ApiError("full", 403, "Forbidden", { code: "member_limit_reached" }));
        const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
        url.set(`tab=members&invite=resume&held_invite=${token}`);
        renderWithI18n(<MembersTab />);

        await waitFor(() => expect(mockCreateMember).toHaveBeenCalledTimes(1));
        expect(readUpgradeInvite("acme", token)).not.toBeNull();
        await vi.advanceTimersByTimeAsync(6_000);
        await waitFor(() => expect(mockCreateMember).toHaveBeenCalledTimes(2));
        await waitFor(() => expect(readUpgradeInvite("acme", token)).toBeNull());
        expect(toast.error).not.toHaveBeenCalled();
      } finally {
        vi.useRealTimers();
      }
    });

    it("keeps a held invitation that still cannot be sent, prefilled for another try", async () => {
      mockCreateMember.mockRejectedValue(new Error("nope"));
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
      url.set(`tab=members&invite=resume&held_invite=${token}`);
      renderWithI18n(<MembersTab />);

      await waitFor(() => expect(mockCreateMember).toHaveBeenCalled());
      const dialog = screen.getByRole("dialog", { name: "Invite member" });
      expect(within(dialog).getByRole("textbox", { name: "Email" })).toHaveValue("sarah@acme.dev");
      expect(readUpgradeInvite("acme", token)).not.toBeNull();
    });

    it("sends a full workspace with a lapsed subscription to Billing, holding nothing", async () => {
      enableBilling();
      data.summary = { availableActions: { checkout: false } };
      data.memberLimit = { action: "enforce", limit: 5, members: 5, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "The workspace's subscription needs attention. Restore it in Billing to add members",
      );
      expect(within(dialog).queryByRole("button", { name: "Upgrade and invite" })).toBeNull();
      await user.click(within(dialog).getByRole("button", { name: "Open Billing" }));

      const params = new URLSearchParams(url.get());
      expect(params.get("tab")).toBe("billing");
      expect(params.has("upgrade")).toBe(false);
      expect(localStorage.getItem("multica:upgrade_invite:acme")).toBeNull();
    });

    it("refreshes the limit once a revoked invitation frees its slot", async () => {
      mockRevokeInvitation.mockResolvedValue(undefined);
      url.set("tab=members&section=invitations");
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      await user.click(screen.getByRole("button", { name: "Revoke invitation for linus@acme.dev" }));
      await user.click(await screen.findByRole("button", { name: "Revoke invitation" }));

      await waitFor(() => expect(mockRevokeInvitation).toHaveBeenCalledWith("ws-1", "inv-1"));
      await waitFor(() => expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: LIMIT_KEY }));
    });

    it("refetches the limit when the server refuses a member past it", async () => {
      mockCreateMember.mockRejectedValue(
        new ApiError("full", 403, "Forbidden", { code: "member_limit_reached" }),
      );
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openInvite(user);
      await user.click(within(dialog).getByRole("button", { name: "Invite" }));

      await waitFor(() =>
        expect(toast.error).toHaveBeenCalledWith(
          "The workspace is full. Upgrade to invite more members.",
        ),
      );
      expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: LIMIT_KEY });
      expect(screen.getByRole("dialog", { name: "Invite member" })).toBeInTheDocument();
    });
  });

  describe("guest limit", () => {
    const GUEST_LIMIT_KEY = ["workspaces", "ws-1", "members", "guest-limit"];
    const enableGuests = (billing = true) =>
      configStore.getState().setFeatureFlags({
        [WORKSPACE_GUESTS_FLAG]: true,
        ...(billing ? { [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true } : {}),
      });
    const openGuestInvite = async (user: ReturnType<typeof userEvent.setup>) => {
      await user.click(screen.getByRole("button", { name: "Invite member" }));
      const dialog = await screen.findByRole("dialog", { name: "Invite member" });
      await user.type(within(dialog).getByRole("textbox", { name: "Email" }), "guest@partner.dev");
      await user.click(within(dialog).getByRole("radio", { name: /^Guest/ }));
      await user.click(within(dialog).getByRole("button", { name: "Add project..." }));
      await user.click(await screen.findByRole("menuitem", { name: /Launch/ }));
      return dialog;
    };

    beforeEach(() => {
      data.projects = [{ id: "p-1", title: "Launch", icon: null, archived_at: null }];
    });

    it("marks guests as a paid option instead of a free one when the plan has none", async () => {
      enableGuests();
      data.features = { features: { guests: "locked" }, limits: { dashboardHistoryDays: null } };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      await user.click(screen.getByRole("button", { name: "Invite member" }));
      const dialog = await screen.findByRole("dialog", { name: "Invite member" });
      const guest = within(dialog).getByRole("radio", { name: /^Guest/ });
      expect(guest).toHaveAccessibleName(expect.stringContaining("Business"));
      expect(guest).not.toHaveAccessibleName(expect.stringContaining("Pro"));
      expect(within(dialog).queryByText("Free · no seat")).toBeNull();
    });

    it("refuses a guest invitation once an enforced limit is full and explains how to free a slot", async () => {
      enableGuests();
      data.guestLimit = { action: "enforce", limit: 10, guests: 8, pendingInvitations: 2 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openGuestInvite(user);
      const alert = within(dialog).getByRole("alert");
      expect(alert).toHaveTextContent("Guest limit reached");
      expect(alert).toHaveTextContent("This workspace has reached its limit of 10 guests");
      expect(within(dialog).getByText("10 / 10 guests")).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Invite guest" })).toBeDisabled();

      // Billing has nothing that raises the guest limit, so no button points there.
      expect(alert).toHaveTextContent("Revoke a pending guest invitation or remove a guest to free a slot.");
      expect(within(alert).queryByRole("button", { name: "Open Billing" })).toBeNull();
      expect(mockCreateMember).not.toHaveBeenCalled();
    });

    it("leaves member invitations alone when only the guest limit is full", async () => {
      enableGuests();
      data.guestLimit = { action: "enforce", limit: 10, guests: 10, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      await user.click(screen.getByRole("button", { name: "Invite member" }));
      const dialog = await screen.findByRole("dialog", { name: "Invite member" });
      await user.type(within(dialog).getByRole("textbox", { name: "Email" }), "new@acme.dev");
      expect(within(dialog).queryByRole("alert")).toBeNull();
      expect(within(dialog).queryByText(/guests$/)).toBeNull();
      await user.click(within(dialog).getByRole("button", { name: "Invite" }));
      await waitFor(() => expect(mockCreateMember).toHaveBeenCalled());
    });

    it("shows the usage and lets a guest in while the limit has room", async () => {
      enableGuests();
      data.guestLimit = { action: "enforce", limit: 10, guests: 7, pendingInvitations: 1 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      expect(screen.getByText("8 / 10 guests")).toBeInTheDocument();
      const dialog = await openGuestInvite(user);
      expect(within(dialog).queryByRole("alert")).toBeNull();
      expect(within(dialog).getByText("8 / 10 guests")).toBeInTheDocument();
      await user.click(within(dialog).getByRole("button", { name: "Invite guest" }));

      await waitFor(() =>
        expect(mockCreateMember).toHaveBeenCalledWith("ws-1", {
          email: "guest@partner.dev",
          role: "guest",
          project_ids: ["p-1"],
        }),
      );
      expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: GUEST_LIMIT_KEY });
    });

    it("only explains how to free a slot when Billing is off", async () => {
      enableGuests(false);
      data.guestLimit = { action: "enforce", limit: 10, guests: 10, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openGuestInvite(user);
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "Revoke a pending guest invitation or remove a guest to free a slot.",
      );
      expect(within(dialog).queryByRole("button", { name: "Open Billing" })).toBeNull();
      expect(within(dialog).getByRole("button", { name: "Invite guest" })).toBeDisabled();
    });

    it("stays out of the way while the limit is only observed", async () => {
      enableGuests();
      data.guestLimit = { action: "observe", limit: 10, guests: 12, pendingInvitations: 0 };
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openGuestInvite(user);
      expect(within(dialog).queryByRole("alert")).toBeNull();
      expect(within(dialog).queryByText(/guests$/)).toBeNull();
      await user.click(within(dialog).getByRole("button", { name: "Invite guest" }));
      await waitFor(() => expect(mockCreateMember).toHaveBeenCalled());
    });

    it("refetches the limit when the server refuses a guest past it", async () => {
      enableGuests();
      mockCreateMember.mockRejectedValue(
        new ApiError("full", 403, "Forbidden", { code: "guest_limit_reached" }),
      );
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const dialog = await openGuestInvite(user);
      await user.click(within(dialog).getByRole("button", { name: "Invite guest" }));

      await waitFor(() =>
        expect(toast.error).toHaveBeenCalledWith(
          "This workspace has reached its guest limit. Revoke a pending guest invitation or remove a guest first.",
        ),
      );
      expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: GUEST_LIMIT_KEY });
      expect(screen.getByRole("dialog", { name: "Invite member" })).toBeInTheDocument();
    });

    it("explains a make-guest the limit refuses", async () => {
      enableGuests();
      mockUpdateMember.mockRejectedValue(
        new ApiError("full", 403, "Forbidden", { code: "guest_limit_reached" }),
      );
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      await user.click(screen.getByRole("button", { name: "Actions for Alan Turing" }));
      await user.click(await screen.findByRole("menuitem", { name: /Guest/ }));
      const dialog = await screen.findByRole("dialog", { name: "Make Alan Turing a guest?" });
      await user.click(within(dialog).getByRole("button", { name: "Add project..." }));
      await user.click(await screen.findByRole("menuitem", { name: /Launch/ }));
      await user.click(within(dialog).getByRole("button", { name: "Make guest" }));

      await waitFor(() =>
        expect(mockUpdateMember).toHaveBeenCalledWith("ws-1", "m-user-3", {
          role: "guest",
          project_ids: ["p-1"],
        }),
      );
      await waitFor(() =>
        expect(toast.error).toHaveBeenCalledWith(
          "This workspace has reached its guest limit. Revoke a pending guest invitation or remove a guest first.",
        ),
      );
      expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: GUEST_LIMIT_KEY });
    });
  });

  it("gives members a read-only view without invite or share-link controls", () => {
    data.members = [
      member("user-1", "Ada Lovelace", "member"),
      member("user-2", "Grace Hopper", "owner"),
    ];
    renderWithI18n(<MembersTab />);

    expect(screen.getByRole("note")).toHaveTextContent("Ask Grace Hopper");
    fireEvent.click(screen.getByRole("tab", { name: /Pending invitations/ }));
    expect(screen.queryByRole("button", { name: "Copy link" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Invite member" })).toBeNull();
    expect(screen.queryByRole("tab", { name: /General links/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Actions for/ })).toBeNull();
  });

  describe("loading and error states", () => {
    it("shows a matching skeleton and omits fake zero counts while general links are loading", () => {
      data.shareLinksLoaded = false;
      url.set("tab=members&section=links");
      renderWithI18n(<MembersTab />);

      const tab = screen.getByRole("tab", { name: "General links" });
      expect(tab).toHaveAttribute("aria-selected", "true");
      expect(tab).not.toHaveTextContent(/\d/);
      expect(screen.getByRole("status", { name: "Loading general links" })).toBeInTheDocument();
      expect(screen.queryByText("No general links yet.")).toBeNull();
      expect(screen.queryByRole("button", { name: /Create general link|Replace general link/ })).toBeNull();
    });

    it("shows load error with retry for uncached general links while preserving the replace warning", async () => {
      data.shareLinksLoaded = false;
      data.shareLinksError = true;
      url.set("tab=members&section=links");
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const tab = screen.getByRole("tab", { name: "General links" });
      expect(tab).not.toHaveTextContent(/\d/);
      expect(screen.queryByText("No general links yet.")).toBeNull();

      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Couldn't load general links.");
      await user.click(within(alert).getByRole("button", { name: "Retry" }));
      expect(refetchShareLinks).toHaveBeenCalledTimes(1);

      // Even when the read failed, creating a link must warn about replacing an unknown existing link.
      await user.click(screen.getByRole("button", { name: "Replace general link" }));
      expect(await screen.findByText(/old general link will stop working/)).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Confirm replacement" })).toBeEnabled();
    });

    it("keeps the replacement warning while the open dialog refetches an uncached general-links list", async () => {
      data.shareLinksLoaded = false;
      data.shareLinksError = true;
      url.set("tab=members&section=links");
      const user = userEvent.setup();
      const { rerender } = renderWithI18n(<MembersTab />);

      await user.click(screen.getByRole("button", { name: "Replace general link" }));
      const dialog = await screen.findByRole("dialog", { name: "Replace general link" });
      expect(within(dialog).getByText(/old general link will stop working/)).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Confirm replacement" })).toBeEnabled();

      // Simulate TanStack Query starting a refetch while data is still undefined:
      // isError clears to false while the list remains unknown.
      data.shareLinksLoaded = false;
      data.shareLinksError = false;
      data.shareLinksFetching = true;
      rerender(<MembersTab />);

      expect(screen.getByRole("dialog", { name: "Replace general link" })).toBe(dialog);
      expect(within(dialog).getByText(/old general link will stop working/)).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Confirm replacement" })).toBeEnabled();
      expect(within(dialog).queryByRole("button", { name: "Generate" })).toBeNull();

      // Only once a confirmed empty list resolves may the dialog switch to unwarned creation.
      data.shareLinksLoaded = true;
      data.shareLinks = [];
      data.shareLinksFetching = false;
      rerender(<MembersTab />);

      expect(screen.getByRole("dialog", { name: "Create general link" })).toBe(dialog);
      expect(within(dialog).queryByText(/old general link will stop working/)).toBeNull();
      expect(within(dialog).getByRole("button", { name: "Generate" })).toBeEnabled();
    });

    it("distinguishes 403 permission loss on general links from transient load failures", () => {
      data.shareLinksLoaded = false;
      data.shareLinksError = new ApiError("Forbidden", 403, "Forbidden");
      url.set("tab=members&section=links");
      renderWithI18n(<MembersTab />);

      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Only workspace owners and admins can view general links.");
      expect(within(alert).queryByRole("button", { name: "Retry" })).toBeNull();
      expect(screen.queryByRole("button", { name: /Create general link|Replace general link/ })).toBeNull();
    });

    it("keeps cached general links visible and reports refresh failure with retry", async () => {
      data.shareLinks = [{ id: "link-1", code: "group", role: "member", use_count: 2 }];
      data.shareLinksLoaded = true;
      data.shareLinksError = true;
      url.set("tab=members&section=links");
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      expect(screen.getByRole("tab", { name: /General links\s*1/ })).toBeInTheDocument();
      expect(screen.getByText("https://app.example/join?code=group")).toBeInTheDocument();
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Couldn't refresh general links. Showing the last loaded list.");
      await user.click(within(alert).getByRole("button", { name: "Retry" }));
      expect(refetchShareLinks).toHaveBeenCalledTimes(1);
    });

    it("keeps replacement warning when a cached empty general-links refresh fails", async () => {
      data.shareLinks = [];
      data.shareLinksLoaded = true;
      data.shareLinksError = true;
      url.set("tab=members&section=links");
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      expect(screen.getByRole("alert")).toHaveTextContent("Couldn't refresh general links.");
      expect(screen.getByText("No general links yet.")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Replace general link" }));
      expect(await screen.findByText(/old general link will stop working/)).toBeInTheDocument();
    });

    it("shows skeleton while pending invitations load and omits fake zero count", () => {
      data.invitationsLoaded = false;
      url.set("tab=members&section=invitations");
      renderWithI18n(<MembersTab />);

      const tab = screen.getByRole("tab", { name: "Pending invitations" });
      expect(tab).not.toHaveTextContent(/\d/);
      expect(screen.getByRole("status", { name: "Loading pending invitations" })).toBeInTheDocument();
      expect(screen.queryByText("No pending invitations.")).toBeNull();
    });

    it("shows load error with retry for uncached pending invitations", async () => {
      data.invitationsLoaded = false;
      data.invitationsError = true;
      url.set("tab=members&section=invitations");
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const tab = screen.getByRole("tab", { name: "Pending invitations" });
      expect(tab).not.toHaveTextContent(/\d/);
      expect(screen.queryByText("No pending invitations.")).toBeNull();
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Couldn't load pending invitations.");
      await user.click(within(alert).getByRole("button", { name: "Retry" }));
      expect(refetchInvitations).toHaveBeenCalledTimes(1);
    });

    it("keeps cached pending invitations visible when a refresh fails", async () => {
      data.invitationsLoaded = true;
      data.invitationsError = true;
      url.set("tab=members&section=invitations");
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      expect(screen.getByRole("tab", { name: /Pending invitations\s*1/ })).toBeInTheDocument();
      expect(screen.getByText("linus@acme.dev")).toBeInTheDocument();
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Couldn't refresh pending invitations. Showing the last loaded list.");
      await user.click(within(alert).getByRole("button", { name: "Retry" }));
      expect(refetchInvitations).toHaveBeenCalledTimes(1);
    });

    it("shows confirmed empty state for pending invitations when loaded empty", () => {
      data.invitations = [];
      url.set("tab=members&section=invitations");
      renderWithI18n(<MembersTab />);

      expect(screen.getByRole("tab", { name: /Pending invitations\s*0/ })).toBeInTheDocument();
      expect(screen.getByText("No pending invitations.")).toBeInTheDocument();
    });

    it("shows skeleton while members load and omits fake zero counts", () => {
      data.membersLoaded = false;
      renderWithI18n(<MembersTab />);

      const tab = screen.getByRole("tab", { name: "Members" });
      expect(tab).not.toHaveTextContent(/\d/);
      expect(screen.getByRole("status", { name: "Loading members" })).toBeInTheDocument();
      expect(screen.queryByText("No members found.")).toBeNull();
    });

    it("shows load error with retry for uncached members even when a search query is typed", async () => {
      data.membersLoaded = false;
      data.membersError = true;
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      const tab = screen.getByRole("tab", { name: "Members" });
      expect(tab).not.toHaveTextContent(/\d/);
      fireEvent.change(screen.getByRole("searchbox", { name: "Search name or email" }), {
        target: { value: "ada" },
      });
      expect(screen.queryByText("No members match this search.")).toBeNull();
      expect(screen.queryByText("No members found.")).toBeNull();
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Couldn't load members.");
      await user.click(within(alert).getByRole("button", { name: "Retry" }));
      expect(refetchMembers).toHaveBeenCalledTimes(1);
    });

    it("keeps cached members visible when a refresh fails", async () => {
      data.membersLoaded = true;
      data.membersError = true;
      const user = userEvent.setup();
      renderWithI18n(<MembersTab />);

      expect(screen.getByRole("tab", { name: /Members\s*3/ })).toBeInTheDocument();
      expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Couldn't refresh members. Showing the last loaded list.");
      await user.click(within(alert).getByRole("button", { name: "Retry" }));
      expect(refetchMembers).toHaveBeenCalledTimes(1);
    });
  });
});
