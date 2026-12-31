import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import { inboxKeys } from "@multica/core/inbox/queries";
import { onInboxSummaryInvalidate } from "@multica/core/inbox/ws-updaters";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { NavigationProvider } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { RailWorkspaces } from "./rail-workspaces";

type Ws = { id: string; name: string; slug: string; avatar_url: string | null; created_at: string; pinned_at?: string | null; workspace_position?: number | null };

const state = vi.hoisted(() => ({
  workspaces: [] as Ws[],
  invitations: [] as { id: string; workspace_id: string; workspace_name?: string; inviter_name?: string }[],
  summary: [] as { workspace_id: string; count: number }[] | undefined,
  getInboxUnreadSummary: vi.fn(),
  push: vi.fn(),
  setPinned: vi.fn(),
  workspaceCreationDisabled: false,
  openWorkspaceInNewWindow: undefined as undefined | Mock<(slug: string) => void>,
  workspacesInOtherWindows: undefined as undefined | (() => string[]),
}));

vi.mock("@multica/core/workspace/mutations", () => ({
  useSetWorkspacePinned: () => ({ mutate: state.setPinned }),
}));

vi.mock("@multica/core/config", () => ({
  useConfigStore: (selector: (s: { workspaceCreationDisabled: boolean }) => unknown) =>
    selector({ workspaceCreationDisabled: state.workspaceCreationDisabled }),
}));

vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      getInboxUnreadSummary: state.getInboxUnreadSummary,
      getBaseUrl: () => "http://127.0.0.1:8080",
    },
  };
});
vi.mock("@multica/ui/components/common/tooltip-hint", () => ({
  TooltipHint: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

const ws = (n: number): Ws => ({ id: `ws-${n}`, name: n === 1 ? "Active WS" : `WS ${n}`, slug: n === 1 ? "active" : `ws${n}`, avatar_url: null, created_at: "2026-01-01T00:00:00Z" });
const trigger = () => screen.getByRole("button", { name: "Switch workspace" });
const triggerHasDot = () => !!trigger().querySelector(".bg-brand");
const openMenu = async () => {
  fireEvent.click(trigger());
  return screen.findByRole("menu");
};

function renderSwitcher(variant: "tile" | "row" = "tile") {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  client.setQueryData(workspaceKeys.list(), state.workspaces);
  client.setQueryData(workspaceKeys.myInvitations(), state.invitations);
  client.setQueryData(inboxKeys.unreadSummary(), state.summary);
  const navigation = {
    push: state.push,
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/active/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path: string) => path,
    openInNewTab: state.openWorkspaceInNewWindow ? vi.fn() : undefined,
    openWorkspaceInNewWindow: state.openWorkspaceInNewWindow,
    workspacesInOtherWindows: state.workspacesInOtherWindows,
  };
  const view = renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="active">
        <NavigationProvider value={navigation}>
          <RailWorkspaces variant={variant} />
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { ...view, client };
}

beforeEach(() => {
  state.getInboxUnreadSummary.mockReset().mockResolvedValue([]);
  state.push.mockClear();
  state.workspaces = [ws(1), ws(2)];
  state.invitations = [];
  state.summary = [];
  state.setPinned.mockClear();
  state.workspaceCreationDisabled = false;
  state.openWorkspaceInNewWindow = undefined;
  state.workspacesInOtherWindows = undefined;
});

describe("RailWorkspaces", () => {
  it("shows only the current workspace on the rail, however many there are", async () => {
    state.workspaces = [ws(2), ws(3), ws(4), ws(5), ws(6), ws(1)];
    renderSwitcher();
    expect(screen.queryAllByRole("link")).toHaveLength(0);

    const menu = await openMenu();
    const items = within(menu).getAllByRole("menuitem").filter((el) => el.getAttribute("href") !== "/workspaces/new");
    expect(items.map((el) => el.textContent?.slice(1))).toEqual(["WS 2", "WS 3", "WS 4", "WS 5", "WS 6", "Active WS"]);
    expect(within(menu).getByRole("menuitem", { name: /Active WS$/ })).toHaveAttribute("aria-current", "page");
    expect(within(menu).getByRole("menuitem", { name: /WS 3$/ })).toHaveAttribute("href", "/ws3/issues");
  });

  it.each(["tile", "row"] as const)("keeps unread counts on the same workspaces after reordering the %s menu", async (variant) => {
    state.workspaces = [ws(1), ws(2), ws(3)];
    state.summary = [
      { workspace_id: "ws-3", count: 12 },
      { workspace_id: "ws-1", count: 5 },
      { workspace_id: "ws-2", count: 123 },
    ];
    const { client } = renderSwitcher(variant);
    const menu = await openMenu();
    const rows = () => within(menu).getAllByRole("menuitem").filter((item) => item.getAttribute("href")?.endsWith("/issues"));
    const paths = () => rows().map((item) => item.getAttribute("href"));
    expect(paths()).toEqual(["/active/issues", "/ws2/issues", "/ws3/issues"]);

    act(() => client.setQueryData(workspaceKeys.list(), [
      { ...ws(1), workspace_position: 2 },
      { ...ws(2), workspace_position: 0 },
      { ...ws(3), workspace_position: 1 },
    ]));
    await waitFor(() => expect(paths()).toEqual(["/ws2/issues", "/ws3/issues", "/active/issues"]));
    expect(within(rows()[0]!).getByLabelText("Inbox · Unread count 123")).toHaveProperty("data.valueAsString", "99+");
    expect(within(rows()[1]!).getByLabelText("Inbox · Unread count 12")).toBeInTheDocument();
    const current = rows()[2]!;
    expect(current).toHaveAttribute("aria-current", "page");
    expect(within(current).getByLabelText("Inbox · Unread count 5")).toBeInTheDocument();
    expect(state.getInboxUnreadSummary).not.toHaveBeenCalled();
  });

  it("marks pinned workspaces and offers a pin control without navigating", async () => {
    state.workspaces = [{ ...ws(2), pinned_at: "2026-04-01T00:00:00Z" }, ws(1), ws(3)];
    state.summary = [{ workspace_id: "ws-2", count: 1 }];
    renderSwitcher();
    const menu = await openMenu();
    const rows = within(menu).getAllByRole("menuitem").filter((item) => item.getAttribute("href")?.endsWith("/issues"));
    expect(rows.map((item) => item.getAttribute("href"))).toEqual(["/ws2/issues", "/active/issues", "/ws3/issues"]);
    const pinned = within(menu).getByRole("menuitem", { name: /WS 2/ });
    expect(within(pinned).getByLabelText("Inbox · Unread count 1")).toBeInTheDocument();
    expect(pinned.querySelector(".icon-pin.fill-current.text-brand")).toBeInTheDocument();
    const button = within(pinned).getByRole("button", { name: "Unpin workspace" });
    fireEvent.mouseOver(pinned);
    expect(fireEvent.click(button)).toBe(false);
    expect(state.setPinned).toHaveBeenCalledWith({ workspaceId: "ws-2", pinned: false });
    expect(within(screen.getByRole("menu")).getByRole("menuitem", { name: /WS 2/ })).toBeInTheDocument();
    expect(within(menu).getAllByRole("button", { name: "Pin workspace" })).toHaveLength(2);
  });

  it("keeps the current check and count alongside the pin and colors other unread pins", async () => {
    state.workspaces = [{ ...ws(1), pinned_at: "2026-03-01T00:00:00Z" }, { ...ws(2), pinned_at: "2026-02-01T00:00:00Z" }, ws(3)];
    state.summary = [{ workspace_id: "ws-1", count: 4 }, { workspace_id: "ws-3", count: 2 }];
    renderSwitcher();
    const menu = await openMenu();
    const current = within(menu).getByRole("menuitem", { name: /Active WS/ });
    expect(within(current).getByLabelText("Inbox · Unread count 4")).toBeInTheDocument();
    expect(current.querySelector(".icon-check")).toBeInTheDocument();
    expect(current.querySelector(".icon-pin.fill-current.text-muted-foreground")).toBeInTheDocument();
    const pinned = within(menu).getByRole("menuitem", { name: /WS 2/ });
    expect(pinned.querySelector(".icon-pin.fill-current.text-muted-foreground")).toBeInTheDocument();
    const unread = within(menu).getByRole("menuitem", { name: /WS 3/ });
    expect(within(unread).getByLabelText("Inbox · Unread count 2")).toBeInTheDocument();
    const button = within(unread).getByRole("button", { name: "Pin workspace" });
    expect(button).toHaveClass("text-brand");
    expect(button.querySelector(".fill-current")).toBeNull();
    fireEvent.mouseOver(unread);
    expect(button).toHaveClass("group-hover/workspace:opacity-100");
  });

  it.each(["tile", "row"] as const)("shows counts for the current and other workspaces in the %s menu", async (variant) => {
    state.workspaces = [ws(1), ws(2), ws(3), ws(4)];
    state.summary = [
      { workspace_id: "ws-2", count: 123 },
      { workspace_id: "ws-1", count: 5 },
      { workspace_id: "ws-3", count: 0 },
      { workspace_id: "former-workspace", count: 7 },
    ];
    renderSwitcher(variant);
    expect(triggerHasDot()).toBe(true);
    const menu = await openMenu();
    const current = within(menu).getByRole("menuitem", { name: /Active WS/ });
    expect(current).toHaveAttribute("aria-current", "page");
    expect(within(current).getByLabelText("Inbox · Unread count 5")).toBeInTheDocument();
    const other = within(menu).getByRole("menuitem", { name: /WS 2/ });
    const large = within(other).getByLabelText("Inbox · Unread count 123");
    expect(large).toHaveProperty("data.valueAsString", "99+");
    expect(within(menu).getAllByLabelText(/Unread count/)).toHaveLength(2);
    expect(state.getInboxUnreadSummary).not.toHaveBeenCalled();
  });

  it("clears the open menu and trigger when only a former workspace has unread", async () => {
    state.summary = undefined;
    const { client } = renderSwitcher();
    const menu = await openMenu();
    expect(within(menu).queryByLabelText(/Unread count/)).toBeNull();
    expect(state.getInboxUnreadSummary).toHaveBeenCalledTimes(1);

    state.getInboxUnreadSummary.mockResolvedValueOnce([{ workspace_id: "ws-2", count: 8 }]);
    await act(() => onInboxSummaryInvalidate(client));
    expect(await within(menu).findByLabelText("Inbox · Unread count 8")).toBeInTheDocument();
    expect(triggerHasDot()).toBe(true);

    state.getInboxUnreadSummary.mockResolvedValueOnce([
      { workspace_id: "ws-2", count: 0 },
      { workspace_id: "former-workspace", count: 9 },
    ]);
    await act(() => onInboxSummaryInvalidate(client));
    await waitFor(() => expect(within(menu).queryByLabelText(/Unread count/)).toBeNull());
    expect(triggerHasDot()).toBe(false);
    expect(state.getInboxUnreadSummary).toHaveBeenCalledTimes(3);
  });

  it("keeps the count, trigger dot and pin highlight through a failed refresh until a successful zero", async () => {
    state.workspaces = [{ ...ws(2), pinned_at: "2026-04-01T00:00:00Z" }, ws(1)];
    state.summary = [{ workspace_id: "ws-2", count: 6 }];
    const { client } = renderSwitcher();
    const menu = await openMenu();
    const pinned = within(menu).getByRole("menuitem", { name: /WS 2/ });
    const pin = within(pinned).getByRole("button", { name: "Unpin workspace" });
    const expectUnread = () => {
      expect(within(pinned).getByLabelText("Inbox · Unread count 6")).toBeInTheDocument();
      expect(triggerHasDot()).toBe(true);
      expect(pinned.querySelector(".icon-pin.fill-current.text-brand")).toBeInTheDocument();
      expect(pin).toHaveClass("text-brand");
    };
    expectUnread();

    const error = new Error("Unavailable");
    state.getInboxUnreadSummary.mockRejectedValueOnce(error);
    await act(async () => {
      await onInboxSummaryInvalidate(client);
      // Let React Query deliver the failed refetch to observers before checking unchanged UI.
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(client.getQueryState(inboxKeys.unreadSummary())?.error).toBe(error);
    expectUnread();

    state.getInboxUnreadSummary.mockResolvedValueOnce([{ workspace_id: "ws-2", count: 0 }]);
    await act(() => onInboxSummaryInvalidate(client));
    await waitFor(() => expect(within(menu).queryByLabelText(/Unread count/)).toBeNull());
    expect(triggerHasDot()).toBe(false);
    expect(pinned.querySelector(".icon-pin.fill-current.text-muted-foreground")).toBeInTheDocument();
    expect(pin).toHaveClass("text-muted-foreground");
  });

  it("shows no previous session's counts when the first summary request fails", async () => {
    state.summary = [{ workspace_id: "ws-2", count: 6 }];
    const first = renderSwitcher();
    expect(triggerHasDot()).toBe(true);
    first.unmount();

    state.summary = undefined;
    const error = new Error("Unavailable");
    state.getInboxUnreadSummary.mockRejectedValueOnce(error);
    const { client } = renderSwitcher();
    const menu = await openMenu();
    await waitFor(() => expect(client.getQueryState(inboxKeys.unreadSummary())?.error).toBe(error));
    expect(within(menu).queryByLabelText(/Unread count/)).toBeNull();
    expect(triggerHasDot()).toBe(false);
  });

  it("keeps the pin and workspace link keyboard-accessible alongside the count", async () => {
    const user = userEvent.setup();
    state.summary = [{ workspace_id: "ws-2", count: 3 }];
    renderSwitcher();
    act(() => trigger().focus());
    await user.keyboard("{ArrowDown}");
    const menu = await screen.findByRole("menu");
    const row = within(menu).getByRole("menuitem", { name: /WS 2/ });
    await user.keyboard("{ArrowDown}");
    expect(row).toHaveFocus();
    const pin = within(row).getByRole("button", { name: "Pin workspace" });
    act(() => pin.focus());
    expect(pin).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(state.setPinned).toHaveBeenCalledWith({ workspaceId: "ws-2", pinned: true });
    expect(state.push).not.toHaveBeenCalled();
    expect(within(row).getByLabelText("Inbox · Unread count 3")).toBeInTheDocument();
    act(() => row.focus());
    await user.keyboard("{Enter}");
    expect(state.push).toHaveBeenCalledWith("/ws2/issues");
  });

  it("does not dot the switcher for the current workspace or zero counts", () => {
    state.summary = [
      { workspace_id: "ws-1", count: 5 },
      { workspace_id: "ws-2", count: 0 },
    ];
    renderSwitcher();
    expect(triggerHasDot()).toBe(false);
  });

  it("links pending invitations to the invitations page and dots the switcher", async () => {
    state.invitations = [
      { id: "inv-1", workspace_id: "ws-8", workspace_name: "Copilot Hub" },
      { id: "inv-2", workspace_id: "ws-9", workspace_name: "Lumen Labs" },
    ];
    renderSwitcher();
    expect(triggerHasDot()).toBe(true);
    const menu = await openMenu();
    const entry = within(menu).getByRole("menuitem", { name: /Pending invitations/ });
    expect(entry).toHaveAttribute("href", "/invitations");
    expect(entry).toHaveTextContent("2");
    expect(within(menu).queryByText("Copilot Hub")).toBeNull();
  });

  it("offers no invitations entry when none are pending", async () => {
    renderSwitcher();
    const menu = await openMenu();
    expect(within(menu).queryByRole("menuitem", { name: /Pending invitations/ })).toBeNull();
  });

  it("offers workspace creation unless the instance disables it", async () => {
    const { unmount } = renderSwitcher();
    expect(within(await openMenu()).getByRole("menuitem", { name: "Create workspace" })).toBeInTheDocument();
    unmount();

    state.workspaceCreationDisabled = true;
    renderSwitcher();
    expect(within(await openMenu()).queryByRole("menuitem", { name: "Create workspace" })).toBeNull();
  });

  describe("new windows", () => {
    const row = (menu: HTMLElement, name: RegExp) => within(menu).getByRole("menuitem", { name });

    beforeEach(() => {
      state.openWorkspaceInNewWindow = vi.fn();
      state.workspaces = [ws(1), ws(2), ws(3)];
    });

    it("keeps pin and new-window actions separate without following the row link", async () => {
      renderSwitcher();
      const menu = await openMenu();
      const target = row(menu, /WS 3/);
      fireEvent.click(within(target).getByRole("button", { name: "Pin workspace" }));
      expect(state.setPinned).toHaveBeenCalledWith({ workspaceId: "ws-3", pinned: true });
      expect(state.openWorkspaceInNewWindow).not.toHaveBeenCalled();
      expect(menu).toBeInTheDocument();
      const button = within(target).getByRole("button", { name: "Open in new window" });
      const notPrevented = fireEvent.click(button);

      expect(state.openWorkspaceInNewWindow).toHaveBeenCalledWith("ws3");
      expect(notPrevented).toBe(false);
    });

    it("opens a workspace in a new window on shift-click", async () => {
      renderSwitcher();
      const menu = await openMenu();
      const target = row(menu, /WS 2/);
      const notPrevented = fireEvent.click(target, { shiftKey: true });

      expect(state.openWorkspaceInNewWindow).toHaveBeenCalledWith("ws2");
      expect(notPrevented).toBe(false);
    });

    it("leaves a plain or cmd+shift click to the row link", async () => {
      renderSwitcher();
      const menu = await openMenu();
      fireEvent.click(row(menu, /WS 2/));
      fireEvent.click(row(menu, /WS 2/), { shiftKey: true, metaKey: true });
      expect(state.openWorkspaceInNewWindow).not.toHaveBeenCalled();
    });

    it("marks a workspace another window shows instead of offering a new window for it", async () => {
      state.workspacesInOtherWindows = () => ["ws2"];
      renderSwitcher();
      const menu = await openMenu();

      const shown = row(menu, /WS 2/);
      expect(within(shown).getByText("Other window")).toBeInTheDocument();
      expect(within(row(menu, /WS 3/)).queryByText("Other window")).toBeNull();
      expect(within(shown).queryByRole("button", { name: "Open in new window" })).toBeNull();
      expect(within(row(menu, /WS 3/)).getByRole("button", { name: "Open in new window" })).toBeInTheDocument();
      fireEvent.click(shown, { shiftKey: true });
      expect(state.openWorkspaceInNewWindow).not.toHaveBeenCalled();
    });

    it("offers no new window for the current workspace", async () => {
      renderSwitcher();
      const menu = await openMenu();
      expect(within(row(menu, /Active WS/)).queryByRole("button", { name: "Open in new window" })).toBeNull();
    });

    it("offers no new windows on web", async () => {
      state.openWorkspaceInNewWindow = undefined;
      renderSwitcher();
      const menu = await openMenu();
      expect(within(menu).queryByRole("button", { name: "Open in new window" })).toBeNull();
    });
  });
});