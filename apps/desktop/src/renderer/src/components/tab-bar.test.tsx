import { afterAll, describe, expect, it, vi, beforeEach } from "vitest";
import type { ReactElement } from "react";
import {
  render as renderRtl,
  renderHook,
  fireEvent,
  waitFor,
  within,
  act,
  type RenderResult,
} from "@testing-library/react";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { I18nProvider } from "@multica/core/i18n/react";
import type { SupportedLocale } from "@multica/core/i18n";
import { RESOURCES } from "@multica/views/locales";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";

type MockTab = {
  id: string;
  url: string;
  title: string;
  pinned: boolean;
};

const state = vi.hoisted(() => ({
  activeWorkspaceSlug: "acme" as string | null,
  tabAttention: null as { tabId: string; sequence: number } | null,
  byWorkspace: {
    acme: {
      activeTabId: "tA",
      tabs: [
        { id: "tA", url: "/acme/issues", title: "Issues", pinned: false },
        { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
      ] as MockTab[],
    },
  } as Record<string, { activeTabId: string; tabs: MockTab[] }>,
  togglePin: vi.fn<(tabId: string) => void>(),
  closeTab: vi.fn<(tabId: string) => void>(),
  closeOtherTabs: vi.fn<(tabId: string) => void>(),
  closeTabsToRight: vi.fn<(tabId: string) => void>(),
  setActiveTab: vi.fn<(tabId: string) => void>(),
  moveTab: vi.fn<(from: number, to: number) => void>(),
  addTab: vi.fn<(path: string, title: string) => string>(),
  updateTab: vi.fn<(tabId: string, patch: { title?: string }) => void>(),
  rememberIssueIdentity: vi.fn<(tabId: string, uuid: string, identifier: string) => void>(),
  clearTabAttention: vi.fn<(sequence: number) => void>(),
  openEntityWindow: vi.fn(),
  openIssueWindow: vi.fn(),
}));

vi.mock("@/stores/tab-store", async (importOriginal) => {
  const { isIssueDraftPath } = await importOriginal<typeof import("@/stores/tab-store")>();
  const store = {
    get activeWorkspaceSlug() {
      return state.activeWorkspaceSlug;
    },
    get byWorkspace() {
      return state.byWorkspace;
    },
    get tabAttention() {
      return state.tabAttention;
    },
    togglePin: state.togglePin,
    closeTab: state.closeTab,
    closeOtherTabs: state.closeOtherTabs,
    closeTabsToRight: state.closeTabsToRight,
    setActiveTab: state.setActiveTab,
    moveTab: state.moveTab,
    addTab: state.addTab,
    updateTab: state.updateTab,
    rememberIssueIdentity: state.rememberIssueIdentity,
    clearTabAttention: state.clearTabAttention,
  };
  const useTabStore = Object.assign(
    (selector?: (s: typeof store) => unknown) =>
      selector ? selector(store) : store,
    { getState: () => store },
  );
  const useActiveGroup = () =>
    state.activeWorkspaceSlug
      ? (state.byWorkspace[state.activeWorkspaceSlug] ?? null)
      : null;
  return { useTabStore, useActiveGroup, isIssueDraftPath };
});

vi.mock("@multica/views/navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => ({
  // Spread the real module so pure helpers (parseTabSubject etc.) keep working.
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  paths: {
    workspace: (slug: string) => ({
      composeIssue: (id: string) => `/${slug}/compose/${id}`,
      issues: () => `/${slug}/issues`,
    }),
  },
}));

// The tab bar's presentation (URL/cache → visual + title) is covered by the
// views tab-presentation tests. Here we stub it so the strip-behavior tests
// (overflow, pin, close, context menu) don't need the whole query stack. By
// default `title` mirrors the persisted tab title (matching the real hook's
// fallback); a test can set `pres.title` to simulate a resolved title that
// differs, to exercise resolved-title persistence.
const pres = vi.hoisted(() => ({
  title: null as string | null,
  titleResolved: true,
  issueIdentity: undefined as { id: string; identifier: string } | undefined,
}));
vi.mock("@multica/views/layout", () => ({
  useTabPresentation: vi.fn((url: string, fallbackTitle?: string) => ({
    visual: { kind: "icon", icon: "ListTodo" },
    title: pres.title ?? fallbackTitle ?? "",
    titleResolved: pres.titleResolved,
    issueIdentity: url.includes("/issues/") ? pres.issueIdentity : undefined,
  })),
  ResourceLeadingVisual: ({ visual }: { visual: { kind: string; icon?: string } }) => (
    <span data-testid="tab-leading" data-visual-kind={visual.kind} data-icon={visual.icon} />
  ),
}));

// TabBar mounts useTabAttentionSync, which subscribes to WebSocket events;
// there is no WS provider in these tests.
vi.mock("@multica/core/realtime", () => ({ useWSEvent: vi.fn() }));

import { useTabAttentionStore } from "@/stores/tab-attention-store";
import { TabBar } from "./tab-bar";
import { useTabPresentation } from "@multica/views/layout";

function render(
  ui: ReactElement,
  locale: SupportedLocale = "en",
): RenderResult {
  return renderRtl(
    <I18nProvider locale={locale} resources={RESOURCES}>
      {ui}
    </I18nProvider>,
  );
}

function englishTabBar() {
  return (
    <I18nProvider locale="en" resources={RESOURCES}>
      <TabBar />
    </I18nProvider>
  );
}

function reset() {
  state.activeWorkspaceSlug = "acme";
  state.tabAttention = null;
  state.byWorkspace = {
    acme: {
      activeTabId: "tA",
      tabs: [
        { id: "tA", url: "/acme/issues", title: "Issues", pinned: false },
        { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
      ],
    },
  };
  state.togglePin.mockReset();
  state.closeTab.mockReset();
  state.closeOtherTabs.mockReset();
  state.closeTabsToRight.mockReset();
  state.setActiveTab.mockReset();
  state.moveTab.mockReset();
  state.addTab.mockReset();
  state.updateTab.mockReset();
  state.rememberIssueIdentity.mockReset();
  state.clearTabAttention.mockReset();
  state.openEntityWindow.mockReset();
  state.openIssueWindow.mockReset();
  pres.title = null;
  pres.titleResolved = true;
  pres.issueIdentity = undefined;
  vi.mocked(useTabPresentation).mockClear();
  useTabAttentionStore.setState({ attention: {} });
}

beforeEach(() => {
  reset();
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }));
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("desktopAPI", {
    openEntityWindow: state.openEntityWindow,
    openIssueWindow: state.openIssueWindow,
  });
});

afterAll(() => vi.unstubAllGlobals());

describe("TabBar hover action buttons", () => {
  it("renders a Pin button on every unpinned tab and an Unpin button on every pinned tab", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
    ];
    const { getAllByLabelText, container } = render(<TabBar />);
    const unpinButtons = getAllByLabelText("Unpin tab");
    const pinButtons = getAllByLabelText("Pin tab");
    expect(unpinButtons).toHaveLength(1);
    expect(pinButtons).toHaveLength(1);
    expect(unpinButtons[0].querySelector('[data-slot="pin-toggle-icon"]')).toHaveAttribute("data-pinned", "true");
    expect(pinButtons[0].querySelector('[data-slot="pin-toggle-icon"]')).toHaveAttribute("data-pinned", "false");
    expect(container.querySelector(".icon-pin-off")).toBeNull();
  });

  it("clicking the Pin button calls togglePin for the tab", () => {
    const { getAllByLabelText } = render(<TabBar />);
    const pinButtons = getAllByLabelText("Pin tab");
    fireEvent.click(pinButtons[1]); // click Pin on tB (Projects)
    expect(state.togglePin).toHaveBeenCalledWith("tB");
  });

  it("clicking the Unpin button on a pinned tab calls togglePin", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
    ];
    const { getByLabelText } = render(<TabBar />);
    fireEvent.click(getByLabelText("Unpin tab"));
    expect(state.togglePin).toHaveBeenCalledWith("tA");
  });

  it("hides the X close button on a pinned tab but keeps it on an unpinned tab", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
    ];
    const { queryAllByLabelText } = render(<TabBar />);
    // Only the unpinned tab exposes a Close affordance — pinned tab requires
    // explicit Unpin first (RFC §3 D3c FINAL).
    expect(queryAllByLabelText("Close tab")).toHaveLength(1);
  });

  it("keeps Pin and Close shown while the tab is pressed, not only on hover", () => {
    // In full screen on a secondary display, Electron fires an offset
    // pointermove right after pointerdown (electron/electron#55100), which
    // drops :hover before mouseup. :active survives it.
    const { container, getAllByLabelText } = render(<TabBar />);
    const actionClusters = container.querySelectorAll("[data-tab-actions]");
    expect(actionClusters).toHaveLength(2);
    for (const cluster of actionClusters) {
      expect(cluster).toHaveClass(
        "opacity-0",
        "group-hover:opacity-100",
        "group-active:opacity-100",
      );
    }
    for (const button of [
      ...getAllByLabelText("Pin tab"),
      ...getAllByLabelText("Close tab"),
    ]) {
      expect(button).toHaveClass(
        "pointer-events-none",
        "group-hover:pointer-events-auto",
        "group-active:pointer-events-auto",
      );
    }
  });

  it("stages title clearance around action visibility and resyncs when Close mounts", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Pinned Tab", pinned: true },
      { id: "tB", url: "/acme/projects", title: "Active Tab", pinned: false },
      { id: "tC", url: "/acme/agents", title: "Inactive Tab", pinned: false },
    ];
    state.byWorkspace.acme.activeTabId = "tB";
    const { getByLabelText, unmount } = render(<TabBar />);

    const pinnedTab = getByLabelText("Pinned Tab (pinned)");
    const activeTab = getByLabelText("Active Tab");
    const inactiveTab = getByLabelText("Inactive Tab");

    expect(pinnedTab.querySelector("[data-tab-title-slot]")).toHaveClass(
      "delay-75",
      "group-hover:delay-0",
      "group-active:delay-0",
      "group-hover:pr-3",
      "group-active:pr-3",
      "motion-reduce:transition-none",
    );
    expect(activeTab.querySelector("[data-tab-title-slot]")).toHaveClass(
      "delay-75",
      "group-hover:delay-0",
      "group-active:delay-0",
      "group-hover:pr-7",
      "group-active:pr-7",
      "motion-reduce:transition-none",
    );
    expect(inactiveTab.querySelector("[data-tab-title-slot]")).toHaveClass(
      "delay-75",
      "group-hover:delay-0",
      "group-active:delay-0",
      "group-hover:pr-7",
      "group-active:pr-7",
      "motion-reduce:transition-none",
    );

    // Actions wait for title clearance on hover-in, exit before title restores,
    // and paint no background-color gradient scrim over the title text.
    for (const tab of [pinnedTab, activeTab, inactiveTab]) {
      const actionCluster = tab.querySelector("[data-tab-actions]");
      expect(actionCluster).toBeTruthy();
      expect(actionCluster).toHaveClass(
        "delay-0",
        "group-hover:delay-75",
        "group-active:delay-75",
        "motion-reduce:transition-none",
      );
      expect(actionCluster).not.toHaveClass("bg-gradient-to-l");
    }
    unmount();

    // Sole unpinned tab -> adding a second tab mounts Close and remounts both
    // the title slot and action cluster together so pr-7/opacity stay in sync
    // whether the tab is still hovered or mid-hover-out toward the New Tab button.
    state.byWorkspace.acme.tabs = [
      { id: "tSolo", url: "/acme/issues", title: "Solo Tab", pinned: false },
    ];
    state.byWorkspace.acme.activeTabId = "tSolo";
    const solo = render(<TabBar />);
    const soloTabBefore = solo.getByLabelText("Solo Tab");
    const soloSlotBefore = soloTabBefore.querySelector("[data-tab-title-slot]");
    const soloActionsBefore = soloTabBefore.querySelector("[data-tab-actions]");
    expect(soloSlotBefore).toHaveClass("group-hover:pr-3", "group-active:pr-3");

    state.byWorkspace.acme.tabs = [
      { id: "tSolo", url: "/acme/issues", title: "Solo Tab", pinned: false },
      { id: "tSecond", url: "/acme/projects", title: "Second Tab", pinned: false },
    ];
    solo.rerender(englishTabBar());
    const soloTabAfter = solo.getByLabelText("Solo Tab");
    const soloSlotAfter = soloTabAfter.querySelector("[data-tab-title-slot]");
    const soloActionsAfter = soloTabAfter.querySelector("[data-tab-actions]");
    expect(soloSlotAfter).toHaveClass("group-hover:pr-7", "group-active:pr-7");
    expect(soloSlotAfter).not.toBe(soloSlotBefore);
    expect(soloActionsAfter).not.toBe(soloActionsBefore);
  });

  it("keeps the full title visible on a pinned tab (no icon-only collapse)", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
    ];
    const { getByLabelText } = render(<TabBar />);
    const pinnedTab = getByLabelText("Issues (pinned)");
    expect(within(pinnedTab).getByText("Issues")).toBeTruthy();
  });

  // MUL-4370: each tab renders the shared ResourceLeadingVisual keyed off its
  // URL. (Which visual/title a URL resolves to is covered by the views
  // tab-presentation tests; here we only assert the strip wires it in.)
  it("renders the resource leading visual for every tab", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/autopilots", title: "Autopilots", pinned: false },
      { id: "tB", url: "/acme/projects/proj-1", title: "Project", pinned: false },
    ];
    const { getByLabelText } = render(<TabBar />);
    expect(
      getByLabelText("Autopilots").querySelector('[data-testid="tab-leading"]'),
    ).toBeTruthy();
    expect(
      getByLabelText("Project").querySelector('[data-testid="tab-leading"]'),
    ).toBeTruthy();
  });

  // Pin is a secondary state, not an identity: a pinned tab keeps its resource
  // leading visual rather than collapsing to a Pin glyph (PRD).
  it("keeps the resource leading visual on a pinned tab (pin does not replace it)", () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
    ];
    const { getByLabelText } = render(<TabBar />);
    const pinnedTab = getByLabelText("Issues (pinned)");
    // The leading slot is the resource visual (size-3.5), not a Pin glyph. The
    // only Pin lives in the size-2.5 hover action button.
    expect(pinnedTab.querySelector('[data-testid="tab-leading"]')).toBeTruthy();
    expect(pinnedTab.querySelector(".icon-pin.size-3\\.5")).toBeNull();
  });
});

describe("TabBar title persistence", () => {
  it("remembers the identity of a restored background identifier tab", () => {
    const uuid = "01a08a00-0000-7000-8000-000000000001";
    pres.issueIdentity = { id: uuid, identifier: "ACM-1" };
    state.byWorkspace.acme.tabs[0] = {
      id: "tA", url: "/acme/issues/ACM-1", title: "ACM-1", pinned: false,
    };
    state.byWorkspace.acme.activeTabId = "tB";

    const { rerender } = render(<TabBar />);
    expect(state.rememberIssueIdentity).toHaveBeenCalledExactlyOnceWith("tA", uuid, "ACM-1");
    // A new result object for the same identity does not repeat the store write.
    pres.issueIdentity = { id: uuid, identifier: "ACM-1" };
    rerender(englishTabBar());
    expect(state.rememberIssueIdentity).toHaveBeenCalledTimes(1);
    expect(state.setActiveTab).not.toHaveBeenCalled();
  });

  it("loads tab identities and persists resolved titles for background tabs too", () => {
    pres.title = "MUL-1: Fixed";
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues/i1", title: "Issues", pinned: false },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
    ];
    state.byWorkspace.acme.activeTabId = "tA";
    render(<TabBar />);
    expect(state.updateTab).toHaveBeenCalledWith("tA", { title: "MUL-1: Fixed" });
    expect(state.updateTab).toHaveBeenCalledWith("tB", { title: "MUL-1: Fixed" });
    expect(state.updateTab).toHaveBeenCalledTimes(2);
    expect(useTabPresentation).toHaveBeenCalledWith("/acme/issues/i1", "Issues", { fetch: true });
  });

  it("does not persist loading placeholders for active or background tabs", () => {
    pres.title = "Issue";
    pres.titleResolved = false;
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues/i1", title: "Saved", pinned: false },
      { id: "tB", url: "/acme/issues/i2", title: "", pinned: false },
    ];
    render(<TabBar />);
    expect(state.updateTab).not.toHaveBeenCalled();
  });

  it("does not re-persist when the resolved title already matches (no loop)", () => {
    render(<TabBar />);
    expect(state.updateTab).not.toHaveBeenCalled();
  });
});

describe("TabBar background open of an open tab", () => {
  it("flashes the tab it landed on without activating it", () => {
    state.tabAttention = { tabId: "tB", sequence: 1 };
    const { container } = render(<TabBar />);

    const frame = container.querySelector('[data-tab-id="tB"]')!;
    expect(frame.querySelector("[data-tab-attention]")).not.toBeNull();
    expect(container.querySelectorAll("[data-tab-attention]")).toHaveLength(1);
    expect(state.setActiveTab).not.toHaveBeenCalled();
  });

  it("clears the signal once the flash has played", async () => {
    state.tabAttention = { tabId: "tB", sequence: 3 };
    render(<TabBar />);

    await waitFor(() => expect(state.clearTabAttention).toHaveBeenCalledWith(3), {
      timeout: 3000,
    });
  });

  it("shows a static highlight without fading under reduced motion and clears after a short hold", async () => {
    useAppearanceStore.getState().set({ reduceMotion: true });
    try {
      state.tabAttention = { tabId: "tB", sequence: 4 };
      const { container } = render(<TabBar />);

      const attention = container.querySelector<HTMLElement>("[data-tab-attention]");
      expect(attention).not.toBeNull();
      // Static span: no inline animated opacity style.
      expect(attention?.style.opacity).toBe("");

      await waitFor(() => expect(state.clearTabAttention).toHaveBeenCalledWith(4), {
        timeout: 1500,
      });
    } finally {
      useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
    }
  });
});

describe("TabBar overflow", () => {
  it("keeps tabs readable in a bounded horizontal scroller", () => {
    state.byWorkspace.acme.tabs = Array.from({ length: 8 }, (_, index) => ({
      id: `t${index}`,
      url: `/acme/tab-${index}`,
      title: `Tab ${index}`,
      pinned: index === 0,
    }));

    const { container, getByLabelText } = render(<TabBar />);
    const tabBar = container.firstElementChild;
    const tabScroller = container.querySelector("[data-tab-scroll-container]");

    expect(tabBar).toHaveClass("min-w-0", "max-w-full");
    expect(tabScroller).toHaveClass(
      "min-w-0",
      "no-scrollbar",
      "overflow-x-auto",
      "overflow-y-hidden",
    );
    expect(getByLabelText("Tab 1").closest("[data-tab-frame]")).toHaveClass(
      "w-56",
      "min-w-32",
    );

    const newTabButton = getByLabelText("New tab");
    expect(tabScroller).not.toContainElement(newTabButton);
    state.addTab.mockReturnValueOnce("new");
    fireEvent.click(newTabButton);
    expect(state.addTab).toHaveBeenCalledWith(expect.stringMatching(/^\/acme\/compose\/.+/), "");
    expect(state.setActiveTab).toHaveBeenCalledWith("new");
  });

  it("uses a directional mask instead of a visible scrollbar", async () => {
    const tabScroller = document.createElement("div");
    Object.defineProperties(tabScroller, {
      clientWidth: { configurable: true, value: 320 },
      scrollWidth: { configurable: true, value: 960 },
    });
    const tabScrollRef = { current: tabScroller };
    const { result } = renderHook(() =>
      useScrollFade(tabScrollRef, 24, "horizontal"),
    );

    tabScroller.scrollLeft = 0;
    fireEvent.scroll(tabScroller);

    await waitFor(() => {
      expect(result.current?.maskImage).toBe(
        "linear-gradient(to right, black 0%, black calc(100% - 24px), transparent 100%)",
      );
    });

    tabScroller.scrollLeft = 240;
    fireEvent.scroll(tabScroller);

    await waitFor(() => {
      expect(result.current?.maskImage).toBe(
        "linear-gradient(to right, transparent 0%, black 24px, black calc(100% - 24px), transparent 100%)",
      );
    });
  });

  it("scrolls only the tab strip when the active tab moves out of view", () => {
    state.byWorkspace.acme.tabs = Array.from({ length: 6 }, (_, index) => ({
      id: `t${index}`,
      url: `/acme/tab-${index}`,
      title: `Tab ${index}`,
      pinned: false,
    }));
    state.byWorkspace.acme.activeTabId = "t0";

    const { container, getByLabelText, rerender } = render(<TabBar />);
    const tabScroller = container.querySelector(
      "[data-tab-scroll-container]",
    ) as HTMLDivElement;
    const lastTab = getByLabelText("Tab 5");

    vi.spyOn(tabScroller, "getBoundingClientRect").mockReturnValue({
      left: 100,
      right: 420,
    } as DOMRect);
    vi.spyOn(lastTab, "getBoundingClientRect").mockReturnValue({
      left: 450,
      right: 578,
    } as DOMRect);
    Object.defineProperties(tabScroller, {
      clientWidth: { configurable: true, value: 320 },
      scrollWidth: { configurable: true, value: 960 },
    });
    tabScroller.scrollLeft = 40;

    state.byWorkspace.acme.activeTabId = "t5";
    rerender(englishTabBar());

    expect(tabScroller.scrollLeft).toBe(222);
  });

  it("smoothly reveals a newly added active tab", () => {
    state.byWorkspace.acme.tabs = Array.from({ length: 6 }, (_, index) => ({
      id: `t${index}`,
      url: `/acme/tab-${index}`,
      title: `Tab ${index}`,
      pinned: false,
    }));
    state.byWorkspace.acme.activeTabId = "t0";

    const rectSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        if (this.matches("[data-tab-scroll-container]")) {
          return { left: 100, right: 420 } as DOMRect;
        }
        if (this.matches('[data-tab-id="t6"]')) {
          return { left: 450, right: 578 } as DOMRect;
        }
        return { left: 120, right: 248 } as DOMRect;
      });

    const { container, getByLabelText, rerender } = render(<TabBar />);
    const tabScroller = container.querySelector(
      "[data-tab-scroll-container]",
    ) as HTMLDivElement;
    Object.defineProperties(tabScroller, {
      clientWidth: { configurable: true, value: 320 },
      scrollWidth: { configurable: true, value: 960 },
    });
    tabScroller.scrollLeft = 40;
    const scrollTo = vi.fn(({ left }: ScrollToOptions) => {
      if (typeof left === "number") tabScroller.scrollLeft = left;
    });
    Object.defineProperty(tabScroller, "scrollTo", {
      configurable: true,
      value: scrollTo,
    });

    state.byWorkspace.acme.tabs = [
      ...state.byWorkspace.acme.tabs,
      {
        id: "t6",
        url: "/acme/tab-6",
        title: "Tab 6",
        pinned: false,
      },
    ];
    state.byWorkspace.acme.activeTabId = "t6";
    rerender(englishTabBar());

    expect(getByLabelText("Tab 6")).toHaveAttribute(
      "data-tab-entering",
      "true",
    );
    expect(scrollTo).toHaveBeenCalledWith({ left: 222, behavior: "smooth" });
    rectSpy.mockRestore();
  });

  it("keeps background additions offscreen and acknowledges them at the edge", () => {
    state.byWorkspace.acme.tabs = Array.from({ length: 6 }, (_, index) => ({
      id: `t${index}`,
      url: `/acme/tab-${index}`,
      title: `Tab ${index}`,
      pinned: false,
    }));
    state.byWorkspace.acme.activeTabId = "t0";

    const rectSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        if (this.matches("[data-tab-scroll-container]")) {
          return { left: 100, right: 420 } as DOMRect;
        }
        if (this.matches('[data-tab-id="t6"]')) {
          return { left: 450, right: 578 } as DOMRect;
        }
        return { left: 120, right: 248 } as DOMRect;
      });

    const { container, rerender } = render(<TabBar />);
    const tabScroller = container.querySelector(
      "[data-tab-scroll-container]",
    ) as HTMLDivElement;
    Object.defineProperties(tabScroller, {
      clientWidth: { configurable: true, value: 320 },
      scrollWidth: { configurable: true, value: 960 },
    });
    tabScroller.scrollLeft = 40;
    const scrollTo = vi.fn();
    Object.defineProperty(tabScroller, "scrollTo", {
      configurable: true,
      value: scrollTo,
    });

    state.byWorkspace.acme.tabs = [
      ...state.byWorkspace.acme.tabs,
      {
        id: "t6",
        url: "/acme/tab-6",
        title: "Tab 6",
        pinned: false,
      },
    ];
    rerender(englishTabBar());

    expect(tabScroller.scrollLeft).toBe(40);
    expect(scrollTo).not.toHaveBeenCalled();
    expect(
      container.querySelector('[data-new-tab-edge-feedback="true"]'),
    ).toBeInTheDocument();
    rectSpy.mockRestore();
  });
});

describe("TabBar reordering", () => {
  it("lets a tab cross its neighbor and drop in the new position", async () => {
    const { container, getByLabelText } = render(<TabBar />);
    const tabStrip = container.querySelector("[data-tab-scroll-container]")!;
    // jsdom has no layout. Give the strip and each tab's subtree the
    // geometry of two adjacent tabs so dnd-kit's real collision logic runs.
    const rectSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        if (this === tabStrip) return new DOMRect(0, 0, 300, 40);
        const tab = this.closest("[data-tab-id]");
        if (tab) {
          const left = tab.getAttribute("data-tab-id") === "tA" ? 0 : 146;
          return new DOMRect(left, 0, 140, 40);
        }
        return new DOMRect();
      });

    try {
      fireEvent.pointerDown(getByLabelText("Issues"), {
        button: 0,
        pointerType: "mouse",
        isPrimary: true,
        clientX: 45,
        clientY: 20,
      });
      fireEvent.pointerMove(document, { clientX: 55, clientY: 20 });
      fireEvent.pointerMove(document, { clientX: 191, clientY: 20 });
      fireEvent.pointerUp(document, { clientX: 191, clientY: 20 });

      expect(state.moveTab).toHaveBeenCalledWith(0, 1);
    } finally {
      rectSpy.mockRestore();
      // dnd-kit keeps its document-level click blocker for 50ms after a drop.
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
  });
});

describe("TabBar click activation", () => {
  // electron/electron#55100: in macOS native full screen on a secondary
  // display, a press near the top of the window is followed by one pointermove
  // offset by that display's position, without the pointer moving.
  it("switches tabs when a press is followed by a far-off stray pointermove", () => {
    const { getByRole } = render(<TabBar />);
    const tab = getByRole("button", { name: "Projects" });

    fireEvent.pointerDown(tab, {
      button: 0,
      isPrimary: true,
      clientX: 300,
      clientY: 16,
    });
    fireEvent.pointerMove(document, { clientX: 708, clientY: 998 });
    fireEvent.pointerUp(document, { clientX: 300, clientY: 16 });
    fireEvent.click(tab);

    expect(state.setActiveTab).toHaveBeenCalledWith("tB");
  });
});

describe("TabBar context menu", () => {
  it("opens an issue-detail tab as a dedicated window", async () => {
    state.byWorkspace.acme.tabs = [
      {
        id: "tA",
        url: "/acme/issues/issue-1?comment=comment-1",
        title: "MUL-1: Fix tabs",
        pinned: false,
      },
    ];

    const { findByText, getByLabelText, queryByText } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText("MUL-1: Fix tabs"));
    expect(queryByText("Open in new tab")).toBeNull();
    fireEvent.click(await findByText("Open as new window"));

    expect(state.openEntityWindow).toHaveBeenCalledWith({
      path: "/acme/issues/issue-1?comment=comment-1",
      title: "MUL-1: Fix tabs",
    });
  });

  it("opens a doc-detail or doc-history tab in a new tab preserving its original URL", async () => {
    state.addTab.mockReturnValueOnce("tDocCopy").mockReturnValueOnce("tHistCopy");
    state.byWorkspace.acme.tabs = [
      {
        id: "tDoc",
        url: "/acme/docs/doc-1?thread=t-1",
        title: "Architecture",
        pinned: false,
      },
      {
        id: "tHist",
        url: "/acme/docs/doc-1/history",
        title: "History",
        pinned: false,
      },
    ];

    const { findByText, getByLabelText } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText("Architecture"));
    fireEvent.click(await findByText("Open in new tab"));

    expect(state.addTab).toHaveBeenCalledWith(
      "/acme/docs/doc-1?thread=t-1",
      "Architecture",
    );
    expect(state.setActiveTab).toHaveBeenCalledWith("tDocCopy");

    fireEvent.contextMenu(getByLabelText("History"));
    fireEvent.click(await findByText("Open in new tab"));

    expect(state.addTab).toHaveBeenCalledWith(
      "/acme/docs/doc-1/history",
      "History",
    );
    expect(state.setActiveTab).toHaveBeenCalledWith("tHistCopy");
  });

  it("opens a doc-detail or doc-history tab as a dedicated window", async () => {
    state.byWorkspace.acme.tabs = [
      {
        id: "tDoc",
        url: "/acme/docs/doc-1?thread=t-1",
        title: "Architecture",
        pinned: false,
      },
      {
        id: "tHist",
        url: "/acme/docs/doc-1/history",
        title: "History",
        pinned: false,
      },
    ];

    const { findByText, getByLabelText } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText("Architecture"));
    fireEvent.click(await findByText("Open as new window"));

    expect(state.openEntityWindow).toHaveBeenCalledWith({
      path: "/acme/docs/doc-1?thread=t-1",
      title: "Architecture",
    });

    state.openEntityWindow.mockClear();
    fireEvent.contextMenu(getByLabelText("History"));
    fireEvent.click(await findByText("Open as new window"));

    expect(state.openEntityWindow).toHaveBeenCalledWith({
      path: "/acme/docs/doc-1/history",
      title: "History",
    });
  });

  it.each([
    { url: "/acme/issues", title: "Issues" },
    { url: "/acme/docs", title: "Docs" },
    { url: "/acme/docs/folders/folder-1", title: "Specs" },
  ])("does not offer a dedicated window for non-entity tab $url", async ({ url, title }) => {
    state.byWorkspace.acme.tabs = [
      {
        id: "tA",
        url,
        title,
        pinned: false,
      },
    ];

    const { findByText, getByLabelText, queryByText } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText(title));
    const pinItem = await findByText("Pin tab");

    expect(pinItem.closest('[role="menuitem"]')?.querySelector('[data-slot="pin-toggle-icon"]')).toHaveAttribute(
      "data-pinned",
      "false",
    );
    expect(queryByText("Open in new tab")).toBeNull();
    expect(queryByText("Open as new window")).toBeNull();
  });

  it("renders the unified PinToggleIcon state in the pinned tab context menu", async () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
    ];

    const { findByText, getByLabelText } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText(/Issues/));
    const unpinItem = await findByText("Unpin tab");
    const menuItem = unpinItem.closest('[role="menuitem"]');

    expect(menuItem?.querySelector('[data-slot="pin-toggle-icon"]')).toHaveAttribute("data-pinned", "true");
    expect(menuItem?.querySelector(".icon-pin-off")).toBeNull();
  });

  it("closes other tabs from the context menu", async () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: true },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
      { id: "tC", url: "/acme/agents", title: "Agents", pinned: false },
    ];

    const { findByText, getByLabelText } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText("Projects"));
    fireEvent.click(await findByText("Close other tabs"));

    expect(state.closeOtherTabs).toHaveBeenCalledWith("tB");
  });

  it("closes the tabs to the right, and only offers it when one would close", async () => {
    state.byWorkspace.acme.tabs = [
      { id: "tA", url: "/acme/issues", title: "Issues", pinned: false },
      { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
      { id: "tC", url: "/acme/agents", title: "Agents", pinned: true },
    ];

    const { findByRole, getByLabelText, unmount } = render(<TabBar />);
    fireEvent.contextMenu(getByLabelText("Issues"));
    fireEvent.click(await findByRole("menuitem", { name: "Close tabs to the right" }));
    expect(state.closeTabsToRight).toHaveBeenCalledWith("tA");
    unmount();

    // Only a pinned tab sits to the right of Projects.
    const second = render(<TabBar />);
    fireEvent.contextMenu(second.getByLabelText("Projects"));
    expect(await second.findByRole("menuitem", { name: "Close tabs to the right" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });
});

describe("TabBar attention dot", () => {
  it("shows a dot on a tab whose run finished, and folds it into the tab's name", () => {
    useTabAttentionStore.getState().markTabAttention("tB");

    const { getByLabelText } = render(<TabBar />);

    const tab = getByLabelText("Projects — Updated");
    expect(tab.querySelector("[data-tab-attention]")).not.toBeNull();
    // The tab without attention carries neither dot nor suffix.
    const activeTab = getByLabelText("Issues");
    expect(activeTab.querySelector("[data-tab-attention]")).toBeNull();
  });

  it("clears the dot with the attention store", () => {
    useTabAttentionStore.getState().markTabAttention("tB");
    const { getByLabelText, queryByLabelText } = render(<TabBar />);
    expect(getByLabelText("Projects — Updated")).toBeTruthy();

    act(() => {
      useTabAttentionStore.getState().clearTabAttention("tB");
    });

    expect(getByLabelText("Projects")).toBeTruthy();
    expect(queryByLabelText("Projects — Updated")).toBeNull();
  });

  it("clears a tab's dot when that tab becomes the active one", () => {
    useTabAttentionStore.getState().markTabAttention("tB");
    const { getByLabelText, rerender } = render(<TabBar />);
    expect(getByLabelText("Projects — Updated")).toBeTruthy();

    // Activate tB the way the real store would, then rerender.
    state.byWorkspace.acme.activeTabId = "tB";
    rerender(englishTabBar());

    expect(getByLabelText("Projects")).toBeTruthy();
    expect(useTabAttentionStore.getState().attention).toEqual({});
  });
});

describe("TabBar locale", () => {
  const menus = {
    "zh-Hans": {
      pin: "固定标签页",
      unpin: "取消固定标签页",
      close: "关闭标签页",
      closeOthers: "关闭其他标签页",
      openWindow: "在新窗口打开",
      newTab: "新建标签页",
      pinned: "Issues（已固定）",
    },
    "zh-Hant": {
      pin: "固定標籤頁",
      unpin: "取消固定標籤頁",
      close: "關閉標籤頁",
      closeOthers: "關閉其他標籤頁",
      openWindow: "在新視窗開啟",
      newTab: "新建標籤頁",
      pinned: "Issues（已固定）",
    },
    ja: {
      pin: "タブをピン留め",
      unpin: "タブのピン留めを解除",
      close: "タブを閉じる",
      closeOthers: "他のタブを閉じる",
      openWindow: "新しいウィンドウで開く",
      newTab: "新しいタブ",
      pinned: "Issues（ピン留め）",
    },
    ko: {
      pin: "탭 고정",
      unpin: "탭 고정 해제",
      close: "탭 닫기",
      closeOthers: "다른 탭 닫기",
      openWindow: "새 창에서 열기",
      newTab: "새 탭",
      pinned: "Issues (고정됨)",
    },
    fr: {
      pin: "Épingler l'onglet",
      unpin: "Désépingler l'onglet",
      close: "Fermer l'onglet",
      closeOthers: "Fermer les autres onglets",
      openWindow: "Ouvrir dans une nouvelle fenêtre",
      newTab: "Nouvel onglet",
      pinned: "Issues (épinglé)",
    },
    es: {
      pin: "Fijar pestaña",
      unpin: "Dejar de fijar pestaña",
      close: "Cerrar pestaña",
      closeOthers: "Cerrar las demás pestañas",
      openWindow: "Abrir en ventana nueva",
      newTab: "Pestaña nueva",
      pinned: "Issues (fijada)",
    },
    ru: {
      pin: "Закрепить вкладку",
      unpin: "Открепить вкладку",
      close: "Закрыть вкладку",
      closeOthers: "Закрыть другие вкладки",
      openWindow: "Открыть в новом окне",
      newTab: "Новая вкладка",
      pinned: "Issues (закреплено)",
    },
    "pt-BR": {
      pin: "Fixar aba",
      unpin: "Desafixar aba",
      close: "Fechar aba",
      closeOthers: "Fechar outras abas",
      openWindow: "Abrir em nova janela",
      newTab: "Nova aba",
      pinned: "Issues (fixada)",
    },
  } as const satisfies Record<
    Exclude<SupportedLocale, "en">,
    {
      pin: string;
      unpin: string;
      close: string;
      closeOthers: string;
      openWindow: string;
      newTab: string;
      pinned: string;
    }
  >;

  for (const [locale, copy] of Object.entries(menus)) {
    it(`renders the tab menu in ${locale}, not English`, async () => {
      state.byWorkspace.acme.tabs = [
        {
          id: "tA",
          url: "/acme/issues/issue-1",
          title: "Issues",
          pinned: true,
        },
        { id: "tB", url: "/acme/projects", title: "Projects", pinned: false },
      ];

      const { findByText, getByLabelText, queryByText } = render(
        <TabBar />,
        locale as Exclude<SupportedLocale, "en">,
      );

      expect(getByLabelText(copy.newTab)).toBeInTheDocument();
      expect(getByLabelText(copy.pinned)).toBeInTheDocument();
      expect(getByLabelText(copy.unpin)).toBeInTheDocument();
      expect(getByLabelText(copy.pin)).toBeInTheDocument();

      fireEvent.contextMenu(getByLabelText("Projects"));
      expect(await findByText(copy.pin)).toBeInTheDocument();
      expect(await findByText(copy.close)).toBeInTheDocument();
      expect(await findByText(copy.closeOthers)).toBeInTheDocument();
      expect(queryByText("Pin tab")).toBeNull();
      expect(queryByText("Close tab")).toBeNull();
      expect(queryByText("Close other tabs")).toBeNull();

      fireEvent.contextMenu(getByLabelText(copy.pinned));
      expect(await findByText(copy.unpin)).toBeInTheDocument();
      expect(await findByText(copy.openWindow)).toBeInTheDocument();
      expect(queryByText("Unpin tab")).toBeNull();
      expect(queryByText("Open as new window")).toBeNull();
    });
  }
});
