import type { ComponentProps, ReactNode } from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "@multica/views/locales";

const historyState = vi.hoisted(() => ({
  canGoBack: true,
  canGoForward: true,
  historyEntries: ["/acme/issues", "/acme/projects", "/acme/agents"],
  historyIndex: 1,
  browsingHistory: [
    { url: "/acme/settings", title: "Settings" },
    { url: "/acme/issues/issue-1", title: "MUL-1: Fix history" },
    { url: "/acme/projects", title: "Projects" },
  ],
  goBack: vi.fn(),
  goForward: vi.fn(),
  goToHistoryIndex: vi.fn(),
}));

const shellState = vi.hoisted(() => ({
  current: { toggleNav: () => {} } as { toggleNav: () => void } | null,
}));

vi.mock("@/hooks/use-tab-history", () => ({
  useTabHistory: () => historyState,
}));

vi.mock("@multica/views/layout", () => ({
  useTabPresentation: (url: string, fallbackTitle?: string) => ({
    visual: { kind: "icon", icon: "Inbox" },
    title: fallbackTitle ?? `Title ${url}`,
  }),
  ResourceLeadingVisual: () => <span aria-hidden />,
  useAppShell: () => shellState.current,
}));

vi.mock("@multica/ui/components/ui/sidebar", () => ({
  SidebarTrigger: (props: ComponentProps<"button">) => (
    <button type="button" aria-label="Toggle sidebar" {...props} />
  ),
}));

const { WINDOW_TOOLBAR_CLEARANCE, WindowToolbar, historyIndicesForMenu } =
  await import("./window-toolbar");

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={RESOURCES}>
      {children}
    </I18nProvider>
  );
}

function stubOs(os: string) {
  (
    window as unknown as { desktopAPI: { appInfo: { os: string } } }
  ).desktopAPI = { appInfo: { os } };
}

beforeEach(() => {
  historyState.canGoBack = true;
  historyState.canGoForward = true;
  historyState.historyEntries = [
    "/acme/issues",
    "/acme/projects",
    "/acme/agents",
  ];
  historyState.historyIndex = 1;
  historyState.browsingHistory = [
    { url: "/acme/settings", title: "Settings" },
    { url: "/acme/issues/issue-1", title: "MUL-1: Fix history" },
    { url: "/acme/projects", title: "Projects" },
  ];
  historyState.goBack.mockReset();
  historyState.goForward.mockReset();
  historyState.goToHistoryIndex.mockReset();
  shellState.current = { toggleNav: vi.fn() };
  stubOs("macos");
  vi.useFakeTimers();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("historyIndicesForMenu", () => {
  it("orders backward destinations from nearest to furthest", () => {
    expect(historyIndicesForMenu("back", 3, 5)).toEqual([2, 1, 0]);
  });

  it("orders forward destinations from nearest to furthest", () => {
    expect(historyIndicesForMenu("forward", 1, 5)).toEqual([2, 3, 4]);
  });

  it("bounds directional history to thirty entries", () => {
    expect(historyIndicesForMenu("back", 59, 60)).toHaveLength(30);
    expect(historyIndicesForMenu("forward", 0, 60)).toHaveLength(30);
  });
});

describe("WindowToolbar history controls", () => {
  it("left-aligns the controls past the traffic lights at a fixed width", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    const toolbar = document.querySelector('[data-slot="window-toolbar"]');
    expect(WINDOW_TOOLBAR_CLEARANCE).toBe(200);
    expect(toolbar).not.toHaveClass("justify-end");
    expect(toolbar).toHaveStyle({ paddingLeft: "88px", width: "200px" });
  });

  it("keeps the controls clear of the traffic lights after toggling the panel", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });
    fireEvent.click(screen.getByRole("button", { name: "Toggle sidebar" }));

    const toolbar = document.querySelector('[data-slot="window-toolbar"]');
    expect(toolbar).toHaveStyle({ paddingLeft: "88px", width: "200px" });
  });

  // Inside the shell the toggle routes through toggleNav, which collapses the
  // space panel or, in Inbox, Chat and Settings, the page's own list column.
  it("routes the panel toggle through the shell", () => {
    const toggleNav = vi.fn();
    shellState.current = { toggleNav };
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    const toggle = screen.getByRole("button", { name: "Toggle sidebar" });
    expect(toggle).toBeEnabled();
    fireEvent.click(toggle);
    expect(toggleNav).toHaveBeenCalledOnce();
  });

  it("orders Back, Forward, then the sidebar toggle with no separate History button", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    expect(
      screen.getAllByRole("button").map((button) => button.getAttribute("aria-label")),
    ).toEqual(["Go back", "Go forward", "Toggle sidebar"]);
    expect(screen.queryByRole("button", { name: "History" })).toBeNull();
  });

  it("disables Back and Forward in a fresh tab", () => {
    historyState.canGoBack = false;
    historyState.canGoForward = false;
    historyState.historyEntries = ["/acme/issues"];
    historyState.historyIndex = 0;

    render(<WindowToolbar />, { wrapper: I18nWrapper });

    expect(screen.getByRole("button", { name: "Go back" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Go forward" })).toBeDisabled();
  });

  it("keeps a normal Back click as one-step navigation", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    fireEvent.click(screen.getByRole("button", { name: "Go back" }));
    expect(historyState.goBack).toHaveBeenCalledOnce();
  });

  it("opens Back history on a sustained hold without also stepping back", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });
    const back = screen.getByRole("button", { name: "Go back" });

    fireEvent.pointerDown(back, { button: 0, clientX: 20, clientY: 20 });
    act(() => vi.advanceTimersByTime(2_000));
    expect(screen.getByText("Back history")).toBeInTheDocument();

    fireEvent.pointerUp(back, { button: 0, clientX: 20, clientY: 20 });
    fireEvent.click(back);
    expect(historyState.goBack).not.toHaveBeenCalled();
    expect(screen.getByText("Back history")).toBeInTheDocument();
  });

  it("offers the same menu from ArrowDown for keyboard users", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });
    const forward = screen.getByRole("button", { name: "Go forward" });

    fireEvent.keyDown(forward, { key: "ArrowDown" });
    expect(screen.getByText("Forward history")).toBeInTheDocument();
  });

  it("jumps to the selected Back history index", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });
    const back = screen.getByRole("button", { name: "Go back" });

    fireEvent.keyDown(back, { key: "ArrowDown" });
    fireEvent.click(
      screen.getByRole("menuitem", { name: "Title /acme/issues" }),
    );

    expect(historyState.goToHistoryIndex).toHaveBeenCalledWith(0);
  });

  it("restores focus to the toolbar button when its menu closes", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });
    const forward = screen.getByRole("button", { name: "Go forward" });
    forward.focus();

    fireEvent.keyDown(forward, { key: "ArrowDown" });
    act(() => vi.runOnlyPendingTimers());
    expect(screen.getAllByRole("menuitem")[0]).toHaveFocus();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    act(() => vi.runOnlyPendingTimers());

    expect(forward).toHaveFocus();
  });
});

// Windows has no traffic lights, so the toolbar reclaims the leading inset:
// the toggle centres on the 56px rail and Back starts at the rail's edge.
describe("WindowToolbar on Windows", () => {
  beforeEach(() => {
    stubOs("windows");
  });

  it("drops the traffic-light inset and narrows to the rail plus history", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    const toolbar = document.querySelector('[data-slot="window-toolbar"]');
    // 56 rail + 28 Back + 8 gap + 28 Forward = 120, so Forward's right edge is
    // where the tab bar picks up.
    expect(toolbar).toHaveStyle({ paddingLeft: "14px", width: "120px" });
  });

  it("puts the sidebar toggle before Back and Forward", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    expect(
      screen.getAllByRole("button").map((button) => button.getAttribute("aria-label")),
    ).toEqual(["Toggle sidebar", "Go back", "Go forward"]);
  });

  it("centres the toggle on the rail and starts Back at its edge", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    // (56 - 28) / 2 = 14 puts the toggle's centre on the rail's centre line.
    // Its 6px trailing margin plus the group's 8px gap then lands Back on 56.
    expect(screen.getByRole("button", { name: "Toggle sidebar" })).toHaveStyle({
      marginRight: "6px",
    });
    expect(
      screen.getByRole("button", { name: "Toggle sidebar" }).parentElement,
    ).toHaveClass("gap-2");
  });

  // jsdom drops the vendor-prefixed property from a style object, so the
  // no-drag region is not observable here. What is: the reorder must not lift
  // the toggle out of the no-drag group that also holds Back and Forward.
  it("keeps the toggle inside the non-draggable button group", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });

    const toolbar = document.querySelector('[data-slot="window-toolbar"]');
    const toggle = screen.getByRole("button", { name: "Toggle sidebar" });
    const back = screen.getByRole("button", { name: "Go back" });
    const group = toggle.parentElement;

    expect(group).not.toBe(toolbar);
    expect(group?.contains(back)).toBe(true);
    expect(group).toHaveClass("gap-2");
  });

  it("keeps the Back long-press history menu working after the reorder", () => {
    render(<WindowToolbar />, { wrapper: I18nWrapper });
    const back = screen.getByRole("button", { name: "Go back" });

    fireEvent.pointerDown(back, { button: 0, clientX: 60, clientY: 20 });
    act(() => vi.advanceTimersByTime(2_000));
    expect(screen.getByText("Back history")).toBeInTheDocument();
  });
});
