import { createStore } from "zustand/vanilla";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));
import { describe, expect, it, vi, beforeAll, afterAll } from "vitest";
import userEvent from "@testing-library/user-event";
import { useAppearanceStore } from "@multica/core/appearance";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import type { Issue } from "@multica/core/types";
import { toDateOnly } from "@multica/core/issues/date";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import {
  ScrollRestorationProvider,
  type ScrollRestorationAdapter,
} from "../../platform";
import { IssueContextMenuProvider } from "../actions";
import { IssuePeekActionsContext, IssuePeekIdContext } from "../surface/peek-context";

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: [] }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

// The row's start / due range lives in a tooltip. This test is about how the
// dates are formatted, not about hover timing, so render the content inline.
vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => children,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => render,
  TooltipContent: ({ children }: { children: React.ReactNode }) => children,
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

import { GanttView } from "./gantt-view";

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => path,
};

const ISSUE = {
  id: "issue-1",
  identifier: "MUL-1",
  number: 1,
  title: "Ship the thing",
  description: "",
  status: "todo",
  priority: "medium",
  workspace_id: "workspace-1",
  project_id: null,
  parent_issue_id: null,
  assignee_id: null,
  assignee_type: null,
  creator_id: "user-1",
  creator_type: "member",
  labels: [],
  position: 0,
  stage: null,
  start_date: "2026-03-02",
  due_date: "2026-03-06",
  created_at: "2026-03-01T00:00:00Z",
  updated_at: "2026-03-01T00:00:00Z",
} as unknown as Issue;

function ganttTree(
  issues: Issue[],
  scroll: ScrollRestorationAdapter = { get: () => undefined },
  store = createStore<IssueViewState>()(viewStoreSlice),
) {
  return (
    <ViewStoreProvider store={store}>
      <ScrollRestorationProvider adapter={scroll}>
        <IssueContextMenuProvider>
          <NavigationProvider value={navigation}>
            <GanttView issues={issues} />
          </NavigationProvider>
        </IssueContextMenuProvider>
      </ScrollRestorationProvider>
    </ViewStoreProvider>
  );
}

function renderGantt(
  locale: "en" | "zh-Hans",
  scroll: ScrollRestorationAdapter = { get: () => undefined },
) {
  return renderWithI18n(ganttTree([ISSUE], scroll), { locale });
}

describe("GanttView sub-issues", () => {
  const laptop = {
    ...ISSUE, id: "laptop", identifier: "TCK-01", title: "New Laptop Rollout",
    start_date: "2026-12-05", due_date: "2026-12-20",
  };
  const server = {
    ...ISSUE, id: "server", identifier: "TCK-02", title: "Windows Server Upgrades",
    start_date: "2026-12-18", due_date: "2026-12-25",
  };
  const image = {
    ...ISSUE, id: "image", identifier: "TCK-03", title: "Image new laptop devices",
    parent_issue_id: "laptop", start_date: "2026-12-05", due_date: "2026-12-08",
  };

  it("preserves nested folds and single-date markers across sorting and parent toggles", async () => {
    const store = createStore<IssueViewState>()(viewStoreSlice);
    // Motion restores the viewport after measuring auto height. jsdom has no layout.
    const scrollTo = vi.spyOn(window, "scrollTo").mockImplementation(() => {});
    const leaf = {
      ...image, id: "pilot", identifier: "TCK-04", title: "Pilot",
      parent_issue_id: image.id, start_date: null,
    };
    const { container, unmount } = renderWithI18n(
      ganttTree([leaf, image, server, laptop, image], undefined, store),
    );
    const ids = () => Array.from(
      container.querySelectorAll<HTMLElement>("[data-peek-target]"),
      (row) => row.dataset.peekTarget,
    );
    try {
      expect(ids()).toEqual(["server", "laptop", "image", "pilot"]);
      expect(container.querySelector('a[href$="TCK-04"][style*=left]')).toHaveClass("rotate-45");
      fireEvent.click(screen.getByRole("button", { name: /Collapse TCK-03/ }));
      await waitFor(() => expect(ids()).toEqual(["server", "laptop", "image"]));
      fireEvent.click(screen.getByRole("button", { name: /Collapse TCK-01/ }));
      await waitFor(() => expect(ids()).toEqual(["server", "laptop"]));
      act(() => store.setState({ sortBy: "title", sortDirection: "asc" }));
      fireEvent.click(screen.getByRole("button", { name: /Expand TCK-01/ }));
      expect(ids()).toEqual(["laptop", "image", "server"]);
      fireEvent.click(screen.getByRole("button", { name: /Expand TCK-03/ }));
      expect(ids()).toEqual(["laptop", "image", "pilot", "server"]);
    } finally {
      unmount();
      scrollTo.mockRestore();
    }
  });

  it("groups the project schedule and keeps links and peek order in sync with keyboard toggles", async () => {
    const user = userEvent.setup();
    const peek = { open: vi.fn(), toggle: vi.fn(), close: vi.fn(), publishColumns: vi.fn() };
    const store = createStore<IssueViewState>()(viewStoreSlice);
    useAppearanceStore.getState().set({ reduceMotion: true });
    const renderSchedule = (issues: Issue[]) => (
      <IssuePeekActionsContext.Provider value={peek}>
        {ganttTree(issues, undefined, store)}
      </IssuePeekActionsContext.Provider>
    );
    const { container, rerender, unmount } = renderWithI18n(renderSchedule([laptop, server, image]));
    function expectRows(issues: Issue[]) {
      const ids = issues.map((issue) => issue.id);
      const rows = Array.from(container.querySelectorAll<HTMLElement>("[data-peek-target]"));
      expect(rows.map((row) => row.dataset.peekTarget)).toEqual(ids);
      expect(peek.publishColumns).toHaveBeenLastCalledWith([ids]);
      for (const [index, row] of rows.entries()) {
        const links = row.querySelectorAll("a");
        expect(links).toHaveLength(2);
        expect(links[0]!.href).toContain(issues[index]!.identifier);
        expect(links[1]!.href).toBe(links[0]!.href);
      }
    }

    try {
      expectRows([laptop, image, server]);
      const toggle = screen.getByRole("button", { name: /Collapse TCK-01/ });
      expect(toggle.closest("a")).toBeNull();
      toggle.focus();
      await user.keyboard("{Enter}");
      expect(toggle).toHaveFocus();
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      expectRows([laptop, server]);
      await user.click(screen.getByRole("button", { name: "Month" }));
      expectRows([laptop, server]);
      toggle.focus();
      await user.keyboard(" ");
      expectRows([laptop, image, server]);
      expect(toggle).toHaveAttribute("aria-expanded", "true");
      await user.click(toggle);
      rerender(renderSchedule([server, image]));
      expectRows([server, image]);
      expect(container.querySelector("button[aria-expanded]")).toBeNull();
      expect(peek.open).not.toHaveBeenCalled();
      expect(navigation.push).not.toHaveBeenCalled();
      fireEvent.click(screen.getByText("TCK-03"));
      expect(navigation.push).toHaveBeenCalledWith("/acme/issues/TCK-03");
      fireEvent.click(container.querySelector('a[href$="TCK-03"][style*=left]')!, { shiftKey: true });
      expect(peek.toggle).toHaveBeenCalledWith("image");
    } finally {
      unmount();
      useAppearanceStore.getState().set({ reduceMotion: false });
    }
  });
});

describe("GanttView scroll restoration", () => {
  function scroller() {
    return document.querySelector<HTMLElement>('[data-tab-scroll-root="gantt"]')!;
  }

  it("brings both axes back instead of jumping to today", () => {
    const { unmount } = renderGantt("en", {
      get: (key) => (key === "gantt" ? { top: 240, left: 90, height: 900 } : undefined),
    });

    expect(scroller().scrollTop).toBe(240);
    expect(scroller().scrollLeft).toBe(90);
    unmount();
  });

  it("still opens on today when nothing was saved sideways", () => {
    const { unmount } = renderGantt("en", {
      get: (key) => (key === "gantt" ? { top: 240, height: 900 } : undefined),
    });

    expect(scroller().scrollTop).toBe(240);
    expect(scroller().scrollLeft).toBeGreaterThan(0);
    unmount();
  });
});

describe("GanttView date localization", () => {
  beforeAll(() => {
    // The browser speaks English while the UI does not. Dates must follow the
    // UI language, not this — see useLocale in packages/views/i18n.
    vi.stubGlobal("navigator", {
      ...globalThis.navigator,
      language: "en-US",
      languages: ["en-US"],
    });
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-03-04T12:00:00Z"));
  });

  afterAll(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("formats axis dates in the UI language, not the browser's", () => {
    const { container, unmount } = renderGantt("zh-Hans");

    expect(screen.getByText("2026年3月")).toBeTruthy();
    // Nothing may fall back to the browser language.
    expect(container.textContent ?? "").not.toMatch(/Mar\b/);

    unmount();
  });

  it("formats the row's start / due range in the UI language", () => {
    const { unmount } = renderGantt("zh-Hans");

    const range = screen.getByText(/2026年3月2日/);
    expect(range.textContent).toContain("2026年3月6日");

    unmount();
  });

  it("still formats in English when the UI is English", () => {
    const { container, unmount } = renderGantt("en");

    expect(screen.getByText("Mar 2026")).toBeTruthy();
    expect(container.textContent ?? "").not.toMatch(/年/);
    unmount();
  });
});

describe("GanttView today", () => {
  it("moves both markers past a fixed date at local midnight", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 2, 2, 23, 59, 59));
    const { container, unmount } = renderGantt("en");
    try {
      // The bar starts on March 2. Measure relative to it because the
      // visible range may itself move when the calendar rolls over.
      function offsets() {
        const bar = container.querySelector<HTMLElement>("a[style*=left]")!;
        const markers = container.querySelectorAll<HTMLElement>("div.w-px[class*='bg-brand']");
        return Array.from(markers, (line) => parseFloat(line.style.left) - parseFloat(bar.style.left));
      }

      const scroller = container.querySelector<HTMLElement>('[data-tab-scroll-root="gantt"]')!;
      const marker = container.querySelector<HTMLElement>("div.w-px.bg-brand")!;
      expect(scroller.scrollLeft).toBeLessThanOrEqual(parseFloat(marker.style.left));
      scroller.scrollLeft = 500;
      fireEvent.scroll(scroller);
      expect(offsets()).toEqual([0, 0]);
      act(() => vi.advanceTimersByTime(1000));
      expect(offsets()).toEqual([14, 14]);
      expect(scroller.scrollLeft).toBe(486);
      act(() => vi.advanceTimersByTime(new Date(2026, 2, 4).getTime() - Date.now()));
      expect(offsets()).toEqual([28, 28]);
      vi.setSystemTime(new Date(2026, 2, 6, 10));
      act(() => {
        document.dispatchEvent(new Event("visibilitychange"));
      });
      expect(offsets()).toEqual([56, 56]);

      // These days last 23 and 25 hours in America/Los_Angeles.
      for (const month of [2, 10]) {
        const date = month === 2 ? 8 : 1;
        vi.setSystemTime(new Date(2026, month, date));
        act(() => {
          document.dispatchEvent(new Event("visibilitychange"));
        });
        const before = offsets();
        const next = new Date(2026, month, date + 1);
        act(() => vi.advanceTimersByTime(next.getTime() - Date.now() - 1));
        expect(offsets()).toEqual(before);
        act(() => vi.advanceTimersByTime(1));
        expect(offsets()).toEqual(before.map((x) => x + 14));
      }
    } finally {
      unmount();
      vi.useRealTimers();
    }
  });
});

describe("GanttView keeps the dates in view", () => {
  // jsdom has no layout: give the scroller a width and clamp scrollLeft the
  // way a browser does as soon as the content gets narrower.
  function withBrowserScroll(scroller: HTMLElement) {
    let left = scroller.scrollLeft;
    const max = () => {
      const axis = scroller.firstElementChild!.firstElementChild!.lastElementChild as HTMLElement;
      return Math.max(0, 320 + parseFloat(axis.style.width) - 800);
    };
    Object.defineProperty(scroller, "clientWidth", { configurable: true, value: 800 });
    Object.defineProperty(scroller, "scrollLeft", {
      configurable: true,
      get: () => (left = Math.min(left, max())),
      set: (value: number) => {
        left = Math.max(0, Math.min(value, max()));
      },
    });
  }

  function issueOn(n: number, day: Date, status = "todo"): Issue {
    const date = toDateOnly(day);
    return {
      ...ISSUE,
      id: `issue-${n}`,
      identifier: `MUL-${n}`,
      number: n,
      status,
      start_date: date,
      due_date: date,
    } as Issue;
  }

  function scroller() {
    return document.querySelector<HTMLElement>('[data-tab-scroll-root="gantt"]')!;
  }

  // Where the bar sits inside the visible part of the scroller.
  function onScreen(identifier: string) {
    const bar = document.querySelector<HTMLElement>(`a[href$="${identifier}"][style*=left]`)!;
    return 320 + parseFloat(bar.style.left) - scroller().scrollLeft;
  }

  it("keeps today's bar in place when hiding an early issue shortens the axis", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 2, 4, 12));
    const today = issueOn(2, new Date(2026, 2, 4));
    const early = issueOn(3, new Date(2026, 2, 4 - 100), "done");
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.getState().setGanttZoom("day");
    const { rerender, unmount } = renderWithI18n(
      ganttTree([today, early], undefined, store),
    );
    try {
      withBrowserScroll(scroller());
      scroller().scrollLeft = parseFloat(
        document.querySelector<HTMLElement>('a[href$="MUL-2"][style*=left]')!.style.left,
      ) - 240;
      fireEvent.scroll(scroller());
      const before = onScreen("MUL-2");
      expect(before).toBe(560);

      // The axis now starts 79 days later and is too short for the old
      // offset, which the browser clamps before the view can shift it.
      rerender(ganttTree([today], undefined, store));
      expect(scroller().scrollLeft).toBe(660);
      expect(onScreen("MUL-2")).toBe(before);

      rerender(ganttTree([today, early], undefined, store));
      expect(onScreen("MUL-2")).toBe(before);
    } finally {
      unmount();
      vi.useRealTimers();
    }
  });

  it("opens on today again after the view was empty", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 2, 4, 12));
    const today = issueOn(2, new Date(2026, 2, 4));
    const early = issueOn(3, new Date(2026, 2, 4 - 100));
    const store = createStore<IssueViewState>()(viewStoreSlice);
    const { rerender, unmount } = renderWithI18n(ganttTree([early], undefined, store));
    try {
      expect(scroller().scrollLeft).toBeGreaterThan(0);

      rerender(ganttTree([], undefined, store));
      expect(scroller()).toBeNull();

      rerender(ganttTree([today], undefined, store));
      const marker = document.querySelector<HTMLElement>("div.w-px.bg-brand")!;
      // Same landing as a first mount. jsdom reports no width, so today sits
      // right at the edge of the sticky issue column.
      expect(scroller().scrollLeft).toBeGreaterThan(0);
      expect(parseFloat(marker.style.left) - scroller().scrollLeft).toBe(0);
    } finally {
      unmount();
      vi.useRealTimers();
    }
  });
});

describe("GanttView side peek", () => {
  it("highlights the peeked row with a clean brand tint and no colored left border bar", () => {
    const { container, unmount } = renderWithI18n(
      <IssuePeekIdContext.Provider value={ISSUE.id}>
        {ganttTree([ISSUE])}
      </IssuePeekIdContext.Provider>,
      { locale: "en" },
    );
    try {
      const row = container.querySelector(`[data-peek-target="${ISSUE.id}"]`);
      expect(row).toHaveAttribute("data-peeked");
      expect(row?.className).toContain("bg-brand/8");
      const stickyLabel = row?.querySelector(".sticky");
      expect(stickyLabel?.className).toContain("bg-[color-mix(in_oklab,var(--brand)_8%,var(--background))]");
      expect(stickyLabel?.className).not.toContain("inset_2px_0_0");
    } finally {
      unmount();
    }
  });
});
