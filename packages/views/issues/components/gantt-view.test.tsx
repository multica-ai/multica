import { createStore } from "zustand/vanilla";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));
import { describe, expect, it, vi, beforeAll, afterAll } from "vitest";
import { act, screen } from "@testing-library/react";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import {
  ScrollRestorationProvider,
  type ScrollRestorationAdapter,
} from "../../platform";
import { IssueContextMenuProvider } from "../actions";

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

vi.mock("../../navigation", () => ({
  AppLink: ({
    children,
    href,
    style,
  }: {
    children: React.ReactNode;
    href: string;
    style?: React.CSSProperties;
  }) => <a href={href} style={style}>{children}</a>,
  useNavigation: () => ({ push: vi.fn(), pathname: "/issues" }),
  resolveClickIntent: () => "push",
  useIntentNavigate: () => () => {},
  NavigationProvider: ({ children }: { children: React.ReactNode }) => children,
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

function renderGantt(
  locale: "en" | "zh-Hans",
  scroll: ScrollRestorationAdapter = { get: () => undefined },
) {
  const store = createStore<IssueViewState>()(viewStoreSlice);
  return renderWithI18n(
    <ViewStoreProvider store={store}>
      <ScrollRestorationProvider adapter={scroll}>
        <IssueContextMenuProvider>
          <GanttView issues={[ISSUE]} />
        </IssueContextMenuProvider>
      </ScrollRestorationProvider>
    </ViewStoreProvider>,
    { locale },
  );
}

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
    const { container } = renderGantt("en");

    expect(screen.getByText("Mar 2026")).toBeTruthy();
    expect(container.textContent ?? "").not.toMatch(/年/);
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
