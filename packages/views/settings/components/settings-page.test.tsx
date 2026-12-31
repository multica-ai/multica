import { fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { configStore } from "@multica/core/config";
import { useV1LayoutOverrideStore } from "@multica/core/navigation";
import {
  BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
  PLUGINS_V1_FLAG,
} from "@multica/core/feature-flags";
import { renderWithI18n } from "../../test/i18n";
import { ScrollRestorationProvider } from "../../platform";

// This file tests the settings SHELL — the chrome around the tabs — so every
// tab panel is stubbed out. Their contents have their own test files. Profile
// and Messaging keep the real SettingsTab, which is what feeds the page header.
const stub = vi.hoisted(() => (name: string) => () => ({
  [name]: () => <div>{name}</div>,
}));
const tabs = vi.hoisted(() => ({ channelDetail: false }));
vi.mock("./account-tab", async () => {
  const { SettingsTab } = await import("./settings-layout");
  return {
    AccountTab: () => (
      <SettingsTab
        title="Profile"
        description="How you appear to your team."
        scope="account"
        actions={<button type="button">Sign out</button>}
      >
        <div>AccountTab</div>
      </SettingsTab>
    ),
  };
});
vi.mock("./channels-tab", async () => {
  const { SettingsTab } = await import("./settings-layout");
  return {
    ChannelsTab: () =>
      tabs.channelDetail ? (
        <SettingsTab title="Slack" scope="workspace" breadcrumb={<nav>Messaging</nav>}>
          <div>SlackDetail</div>
        </SettingsTab>
      ) : (
        <SettingsTab title="Messaging" scope="workspace">
          <div>ChannelsTab</div>
        </SettingsTab>
      ),
  };
});
vi.mock("./preferences-tab", stub("PreferencesTab"));
vi.mock("./developer-access-tab", stub("DeveloperAccessTab"));
vi.mock("./workspace-tab", stub("WorkspaceTab"));
vi.mock("./members-tab", stub("MembersTab"));
vi.mock("./code-tab", stub("CodeTab"));
vi.mock("./notifications-tab", stub("NotificationsTab"));
vi.mock("./taxonomy-tab", stub("TaxonomyTab"));
vi.mock("../../workflows/workflows-tab", stub("WorkflowsTab"));
vi.mock("./quick-actions-tab", stub("QuickActionsTab"));
vi.mock("../../links/components/links-section", stub("LinksSection"));
vi.mock("./keyboard-shortcuts-tab", stub("KeyboardShortcutsTab"));
vi.mock("./voice-input-tab", stub("VoiceInputTab"));
vi.mock("./plugins-tab", stub("PluginsTab"));
vi.mock("./mcp-tab", stub("McpTab"));
vi.mock("./billing-tab", stub("BillingTab"));
// The search index reads cached notification preferences; the shell has none.
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: undefined }),
}));

const refetchRole = vi.hoisted(() => vi.fn(() => Promise.resolve()));
const shell = vi.hoisted(() => ({
  appsAvailable: false,
  role: "owner" as "owner" | "admin" | "member" | "guest" | null,
  roleLoading: false,
  roleError: false,
  roleFetching: false,
  v1Enabled: false,
}));
vi.mock("../../common/use-composio-available", () => ({
  useComposioAvailable: () => shell.appsAvailable,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: "ws-1",
    name: "Acme",
    feature_flags: shell.v1Enabled ? { multica_v1: true } : {},
  }),
  useWorkspacePaths: () => ({ autopilots: () => "/acme/autopilots", apps: () => "/acme/apps" }),
}));
vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    role: shell.role,
    isLoading: shell.roleLoading,
    isError: shell.roleError,
    isFetching: shell.roleFetching,
    refetch: refetchRole,
  }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1", name: "Ada Lovelace", avatar_url: null } };
  const useAuthStore = Object.assign(
    (selector?: (s: typeof state) => unknown) =>
      selector ? selector(state) : state,
    { getState: () => state },
  );
  return { useAuthStore };
});

const replace = vi.fn();
const push = vi.fn();
const navigationState = { search: "" };
vi.mock("../../navigation/context", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../navigation/context")>()),
  useNavigation: () => ({
    searchParams: new URLSearchParams(navigationState.search),
    hash: "",
    pathname: "/acme/settings",
    replace,
    push,
  }),
}));

// Compact by default: that is the width where the nav is a sheet and this
// trigger is the only way to reach it.
const layout = { compact: true };
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => layout.compact,
  useIsCompact: () => layout.compact,
}));

import { SettingsPage } from "./settings-page";

function NavStateProbe() {
  const { openMobile } = useSidebar();
  return <div data-testid="nav-open">{String(openMobile)}</div>;
}

function trigger() {
  return screen.getByRole("button", { name: "Toggle left sidebar" });
}

function nav() {
  return screen.getByRole("navigation", { name: "Settings" });
}

beforeEach(() => {
  layout.compact = true;
  navigationState.search = "";
  shell.appsAvailable = false;
  shell.role = "owner";
  shell.roleLoading = false;
  shell.roleError = false;
  shell.roleFetching = false;
  refetchRole.mockClear();
  shell.v1Enabled = false;
  tabs.channelDetail = false;
  configStore.getState().setFeatureFlags({});
  replace.mockClear();
  push.mockClear();
});

describe("SettingsPage nav trigger", () => {
  it("opens the nav from settings at compact widths", () => {
    // At compact widths the nav is a sheet, so without this control a touch
    // user who lands here has no way back to it at all — the keyboard
    // shortcut is not an answer on a tablet.
    renderWithI18n(
      <SidebarProvider>
        <NavStateProbe />
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(screen.getByTestId("nav-open").textContent).toBe("false");

    fireEvent.click(trigger());

    expect(screen.getByTestId("nav-open").textContent).toBe("true");
  });

  it("hides the trigger only where the nav is a permanent column", () => {
    // The nav is in-flow from `lg` up, so the control is CSS-gated rather than
    // unmounted — jsdom applies no stylesheet, hence the class assertion.
    renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(trigger().className).toContain("lg:hidden");
  });

  it("still renders standalone, without a sidebar around it", () => {
    // Desktop mounts settings inside its own shell; the trigger has to no-op
    // rather than throw when there is no SidebarProvider above it.
    renderWithI18n(<SettingsPage />);

    expect(
      screen.queryByRole("button", { name: "Toggle left sidebar" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Settings" })).toBeInTheDocument();
  });
});

describe("SettingsPage header", () => {
  it("still mounts the workspace quick-links editor at the existing settings URL", () => {
    navigationState.search = "tab=links";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("LinksSection")).toBeInTheDocument();
  });

  function pageHeader() {
    return within(screen.getByRole("banner"));
  }

  it.each([
    { search: "", label: "Profile" },
    { search: "tab=preferences", label: "Preferences" },
    { search: "tab=shortcuts", label: "Shortcuts" },
    { search: "tab=access", label: "Developer access" },
    { search: "tab=tokens", label: "Developer access" },
    { search: "tab=multica-mcp", label: "Developer access" },
    { search: "tab=members", label: "Members" },
    { search: "tab=taxonomy", label: "Labels & properties" },
    { search: "tab=labels", label: "Labels & properties" },
    { search: "tab=properties", label: "Labels & properties" },
    { search: "tab=channels", label: "Messaging" },
    { search: "tab=mcp", label: "Shared MCP tools" },
  ])("marks the $label nav item active for ?$search", ({ search, label }) => {
    navigationState.search = search;
    renderWithI18n(<SettingsPage />);

    expect(within(nav()).getByRole("link", { name: label })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("renders the page display title, description, and actions cleanly inside the reading column", () => {
    renderWithI18n(<SettingsPage />);

    expect(screen.getByRole("heading", { level: 2, name: "Profile" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign out" })).toBeInTheDocument();
    expect(screen.getByText("How you appear to your team.")).toBeInTheDocument();
    // Scope pill is hidden when the page's scope already matches its sidebar group.
    expect(screen.queryByText("Account · synced")).toBeNull();
    // Top chrome stays quiet until scrolled or in a drill-in detail page.
    expect(pageHeader().queryByRole("heading", { level: 2 })).toBeNull();
  });

  it("shows a detail page as a trail back to its section in the top chrome", () => {
    navigationState.search = "tab=channels&integration=slack";
    tabs.channelDetail = true;
    renderWithI18n(<SettingsPage />);

    const header = pageHeader();
    const title = within(header.getByRole("heading", { level: 2 }));
    expect(title.getByText("Slack")).toHaveAttribute("aria-current", "page");
    const back = title.getByRole("link", { name: "Messaging" });
    expect(back.getAttribute("href")).toContain("tab=channels");
    expect(back.getAttribute("href")).not.toContain("integration");
    expect(header.getByText("Acme workspace")).toBeInTheDocument();
    expect(screen.queryByText("Messaging", { selector: "nav" })).toBeNull();
  });
});

describe("SettingsPage scroll restoration", () => {
  // Every settings page shares the route, so one page's offset must not land
  // on another when the content remounts.
  it("gives each page its own saved offset", () => {
    const get = vi.fn((key: string) =>
      key === "settings:members:" ? { top: 360, height: 1400 } : undefined,
    );
    navigationState.search = "tab=members";
    const { rerender } = renderWithI18n(
      <ScrollRestorationProvider adapter={{ get }}>
        <SettingsPage />
      </ScrollRestorationProvider>,
    );

    const members = screen.getByText("MembersTab").closest<HTMLElement>("[data-tab-scroll-root]")!;
    expect(members.getAttribute("data-tab-scroll-root")).toBe("settings:members:");
    expect(members.scrollTop).toBe(360);

    navigationState.search = "tab=labels";
    rerender(
      <ScrollRestorationProvider adapter={{ get }}>
        <SettingsPage />
      </ScrollRestorationProvider>,
    );
    const taxonomy = screen.getByText("TaxonomyTab").closest<HTMLElement>("[data-tab-scroll-root]")!;
    expect(taxonomy.getAttribute("data-tab-scroll-root")).toBe("settings:taxonomy:");
    expect(taxonomy.scrollTop).toBe(0);
  });

  it("reserves symmetrical scrollbar gutters so switching between long and short tab views does not jump page width", () => {
    renderWithI18n(<SettingsPage />);

    const scrollRoot = screen
      .getByText("AccountTab")
      .closest<HTMLElement>("[data-tab-scroll-root]")!;
    expect(scrollRoot.className).toContain("[scrollbar-gutter:stable_both-edges]");

    const nav = screen.getByRole("navigation", { name: "Settings" });
    expect(nav).toHaveClass("overflow-x-hidden", "overflow-y-auto", "scrollbar-gutter-panel");
  });
});

describe("SettingsPage Plugin feature flag", () => {
  it("hides Plugins and falls back from a direct tab URL when disabled", () => {
    navigationState.search = "tab=plugins";

    renderWithI18n(<SettingsPage />);

    expect(
      screen.queryByRole("link", { name: "Plugins" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("PluginsTab")).not.toBeInTheDocument();
    expect(screen.getByText("AccountTab")).toBeInTheDocument();
  });

  it("shows and mounts Plugins when explicitly enabled", () => {
    navigationState.search = "tab=plugins";
    configStore.getState().setFeatureFlags({ [PLUGINS_V1_FLAG]: true });

    renderWithI18n(<SettingsPage />);

    expect(screen.getByRole("link", { name: "Plugins" })).toBeInTheDocument();
    expect(screen.getByText("PluginsTab")).toBeInTheDocument();
  });
});

describe("SettingsPage workflows", () => {
  it("mounts workflows without feature flag configuration", () => {
    navigationState.search = "tab=workflows";

    renderWithI18n(<SettingsPage />);

    expect(screen.getByText("WorkflowsTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Workflows & statuses" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.queryByRole("link", { name: "Issue statuses" })).not.toBeInTheDocument();
  });

  it("opens old status catalog links in workflows", () => {
    navigationState.search = "tab=issue-statuses";

    renderWithI18n(<SettingsPage />);

    expect(screen.getByText("WorkflowsTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Workflows & statuses" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("sends old wakeup default links to the issue wakeups list", () => {
    navigationState.search = "tab=wakeups";

    renderWithI18n(<SettingsPage />);

    expect(replace).toHaveBeenCalledWith("/acme/autopilots?tab=wakeups");
  });
});

describe("SettingsPage workspace subscription feature flag", () => {
  it("hides Billing and falls back to Workspace General from a direct URL", () => {
    navigationState.search = "tab=billing";

    renderWithI18n(<SettingsPage />);

    expect(
      screen.queryByRole("link", { name: "Billing" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("BillingTab")).not.toBeInTheDocument();
    expect(screen.getByText("WorkspaceTab")).toBeInTheDocument();
  });

  it("shows and mounts Billing only when explicitly enabled", () => {
    navigationState.search = "tab=billing";
    configStore.getState().setFeatureFlags({
      [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
    });

    renderWithI18n(<SettingsPage />);

    expect(screen.getByRole("link", { name: "Billing" })).toBeInTheDocument();
    expect(screen.getByText("BillingTab")).toBeInTheDocument();
  });

  it("does not mount Billing for a guest, even before the role is known", () => {
    navigationState.search = "tab=billing";
    configStore.getState().setFeatureFlags({
      [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
    });
    shell.role = null;
    shell.roleLoading = true;

    const { rerender } = renderWithI18n(<SettingsPage />);
    expect(screen.queryByText("BillingTab")).not.toBeInTheDocument();

    shell.role = "guest";
    shell.roleLoading = false;
    rerender(<SettingsPage />);
    expect(screen.queryByText("BillingTab")).not.toBeInTheDocument();
  });

  it("shows a retryable load error instead of mounting workspace tabs when the initial member read fails", async () => {
    navigationState.search = "tab=members";
    shell.role = null;
    shell.roleLoading = false;
    shell.roleError = true;

    renderWithI18n(<SettingsPage />);

    expect(screen.queryByText("MembersTab")).not.toBeInTheDocument();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Couldn't load members.");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(refetchRole).toHaveBeenCalledTimes(1);
    await screen.findByRole("button", { name: "Retry" });
  });

  it("keeps TaxonomyTab mounted when the initial member read fails", () => {
    navigationState.search = "tab=taxonomy";
    shell.role = null;
    shell.roleLoading = false;
    shell.roleError = true;

    renderWithI18n(<SettingsPage />);

    expect(screen.getByText("TaxonomyTab")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("SettingsPage information architecture", () => {
  it("lists pages under Personal and the active workspace with clean subgroups", () => {
    renderWithI18n(<SettingsPage />);
    const sections = within(nav()).getAllByRole("region");
    expect(sections.map((section) => within(section).getByRole("heading").textContent)).toEqual([
      "Personal",
      "Acme",
      "Issues",
      "Integrations",
    ]);
    const personal = within(nav()).getByRole("region", { name: "Personal" });
    expect(within(personal).getByRole("link", { name: "Preferences" })).toBeInTheDocument();
    expect(within(personal).getByRole("link", { name: "Developer access" })).toBeInTheDocument();

    const workspace = within(nav()).getByRole("region", { name: "Acme" });
    expect(within(workspace).getByRole("link", { name: "General" })).toBeInTheDocument();
    expect(within(workspace).getByRole("link", { name: "Members" })).toBeInTheDocument();

    const issues = within(nav()).getByRole("region", { name: "Issues" });
    expect(within(issues).getByRole("link", { name: "Workflows & statuses" })).toBeInTheDocument();
    expect(within(issues).getByRole("link", { name: "Labels & properties" })).toBeInTheDocument();

    const integrations = within(nav()).getByRole("region", { name: "Integrations" });
    for (const name of ["Code", "Messaging", "Shared MCP tools"]) {
      expect(within(integrations).getByRole("link", { name })).toBeInTheDocument();
    }
  });

  it("opens legacy tokens, multica-mcp, labels, and properties links in their merged pages", () => {
    navigationState.search = "tab=tokens";
    const first = renderWithI18n(<SettingsPage />);
    expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
    first.unmount();

    navigationState.search = "tab=multica-mcp";
    const second = renderWithI18n(<SettingsPage />);
    expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
    second.unmount();

    navigationState.search = "tab=properties";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("TaxonomyTab")).toBeInTheDocument();
  });

  it("keeps retired pages out of navigation", () => {
    renderWithI18n(<SettingsPage />);
    expect(
      within(nav()).queryByRole("link", {
        name: /^(Issue|Chat|GitHub|Labs|Integrations|Repositories|Wakeups)$/,
      }),
    ).not.toBeInTheDocument();
  });

  it("opens old issue bookmarks in preferences", () => {
    navigationState.search = "tab=issue";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("PreferencesTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Preferences" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("opens the GitHub App return URL on the Code page", () => {
    navigationState.search = "tab=repositories&github_connected=1";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("CodeTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Code" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("keeps accounts out of settings, sending old links to the Apps page's Accounts", () => {
    shell.appsAvailable = true;
    const first = renderWithI18n(<SettingsPage />);
    expect(within(nav()).queryByRole("link", { name: /Accounts|Connected apps/ })).toBeNull();
    first.unmount();

    navigationState.search = "tab=accounts";
    const second = renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?tab=accounts");
    second.unmount();

    navigationState.search = "tab=connected-accounts";
    renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?tab=accounts");
  });

  it("sends the retired Apps tab and team connect returns to the Apps page", () => {
    shell.appsAvailable = true;
    navigationState.search = "tab=apps";
    const first = renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps");
    first.unmount();

    navigationState.search = "tab=apps&connected=notion&scope=team";
    renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?connected=notion");
  });

  it("sends a personal connect return to the Apps page's Accounts", () => {
    navigationState.search = "tab=apps&connected=notion";
    renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?tab=accounts&connected=notion");
  });

  it("marks pages a member can only view", () => {
    shell.role = "member";
    renderWithI18n(<SettingsPage />);
    const general = screen.getByRole("link", { name: /^General/ });
    expect(
      within(general).getByLabelText("Only owners and admins can change this"),
    ).toBeInTheDocument();
    // Labels & properties and Developer access stay available to every member, so they carry no lock.
    const taxonomy = screen.getByRole("link", { name: "Labels & properties" });
    expect(within(taxonomy).queryByLabelText(/Only owners/)).toBeNull();
    const access = screen.getByRole("link", { name: "Developer access" });
    expect(within(access).queryByLabelText(/Only owners/)).toBeNull();
  });

  it("places platform settings in a device group", () => {
    renderWithI18n(
      <SettingsPage
        extraDeviceTabs={[
          {
            value: "updates",
            label: "Updates",
            icon: () => null,
            content: <div>Device updates</div>,
          },
        ]}
      />,
    );
    const device = screen.getByRole("region", { name: "This device" });
    expect(
      within(device).getByRole("link", { name: "Updates" }),
    ).toBeInTheDocument();
  });

  it("navigates from the compact selector and clears the old detail", () => {
    navigationState.search = "tab=channels&integration=slack&keep=1";
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("combobox", { name: "Go to settings page" }),
      { target: { value: "preferences" } },
    );
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=preferences&keep=1");
  });
});

describe("SettingsPage search", () => {
  it("finds settings inside pages and opens the one chosen", () => {
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });

    fireEvent.change(input, { target: { value: "time zone" } });

    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Time zone/ });
    expect(option).toHaveTextContent("Personal › Preferences");

    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=preferences&section=timezone",
    );
  });

  it("opens the highlighted result from the keyboard and clears on Escape", () => {
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });

    fireEvent.change(input, { target: { value: "slack" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=channels&section=slack",
    );

    fireEvent.keyDown(input, { key: "Escape" });
    expect(input).toHaveValue("");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("finds the issue-opening preference by the name of its options", () => {
    renderWithI18n(<SettingsPage />);
    fireEvent.change(screen.getByRole("searchbox", { name: "Search settings" }), {
      target: { value: "side preview" },
    });
    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Opening issues/ });
    expect(within(results).getAllByRole("option")).toHaveLength(1);
    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=preferences&section=issue-opening",
    );
  });

  it("does not offer pages hidden by feature flags", () => {
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search settings" }),
      { target: { value: "plugins" } },
    );
    expect(screen.getByText("No matching settings")).toBeInTheDocument();
  });

  it("hides owner-only and manager-only anchors from plain members", () => {
    shell.role = "member";
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });
    for (const query of ["Delete workspace", "Private projects", "Share links"]) {
      fireEvent.change(input, { target: { value: query } });
      expect(screen.getByText("No matching settings")).toBeInTheDocument();
    }
    fireEvent.change(input, { target: { value: "Pending invitations" } });
    expect(screen.getByRole("option", { name: /Pending invitations/ })).toBeInTheDocument();
  });
});

describe("SettingsPage search for platform-specific preferences", () => {
  // The row only renders on web with the Notification API, so search must
  // follow the same rule or a result opens the page and finds nothing.
  class FakeNotification {
    static permission: NotificationPermission = "default";
  }

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function search(value: string) {
    fireEvent.change(screen.getByRole("searchbox", { name: "Search settings" }), {
      target: { value },
    });
  }

  it("links desktop searches for the new-tab target to its preference", () => {
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    renderWithI18n(<SettingsPage />);
    search("new tab");
    fireEvent.click(screen.getByRole("option", { name: /New tabs open/ }));
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=preferences&section=new-tab");
  });

  it("does not offer the desktop new-tab preference on web", () => {
    renderWithI18n(<SettingsPage />);
    search("new tab");
    expect(screen.queryByRole("option", { name: /New tabs open/ })).toBeNull();
  });

  it("offers it on web when the Notification API exists", () => {
    vi.stubGlobal("Notification", FakeNotification);
    renderWithI18n(<SettingsPage />);
    search("browser");
    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Browser notifications/ });
    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=notifications&section=browser",
    );
  });

  it.each(["browser", "notifi"])("leaves it out on desktop when searching %s", (query) => {
    // Electron exposes Notification too; the desktop shell alone rules it out.
    vi.stubGlobal("Notification", FakeNotification);
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    renderWithI18n(<SettingsPage />);
    search(query);
    expect(
      screen.queryByRole("option", { name: /Browser notifications/ }),
    ).not.toBeInTheDocument();
  });

  it("offers browser setup guidance even when the Notification API is missing", () => {
    vi.stubGlobal("Notification", undefined);
    renderWithI18n(<SettingsPage />);
    search("browser");
    expect(
      screen.queryByRole("option", { name: /Browser notifications/ }),
    ).toBeInTheDocument();
  });

  it("keeps the other notification results on desktop", () => {
    vi.stubGlobal("Notification", FakeNotification);
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    renderWithI18n(<SettingsPage />);
    search("notifi");
    const results = screen.getByRole("listbox", { name: "Search settings" });
    expect(
      within(results).getByRole("option", { name: /Show system notifications/ }),
    ).toBeInTheDocument();
  });
});

describe("SettingsPage under multica_v1", () => {
  it("unmounts the inner ListColumn and its resize handle on wide screens so only the outer sidebar handle exists", () => {
    shell.v1Enabled = true;
    layout.compact = false;
    const { container } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(container.querySelector("[data-slot='list-column']")).toBeNull();
    expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(0);
  });

  it("keeps the narrow-screen navigation select without mounting a resize handle on compact screens", () => {
    shell.v1Enabled = true;
    layout.compact = true;
    const { container } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(screen.getByRole("combobox", { name: "Go to settings page" })).toBeInTheDocument();
    expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(0);
  });

  it("restores the inner ListColumn on wide screens when the user opted into classic layout under multica_v1", () => {
    shell.v1Enabled = true;
    layout.compact = false;
    useV1LayoutOverrideStore.setState({ classicByUserId: { "user-1": true } });
    const { container, unmount } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );
    try {
      expect(container.querySelector("[data-slot='list-column']")).not.toBeNull();
      expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(1);
    } finally {
      unmount();
      useV1LayoutOverrideStore.setState({ classicByUserId: {} });
    }
  });

  it("control: keeps the inner ListColumn and its resize handle on wide screens when multica_v1 is off", () => {
    shell.v1Enabled = false;
    layout.compact = false;
    const { container } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(container.querySelector("[data-slot='list-column']")).not.toBeNull();
    expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(1);
  });
});
