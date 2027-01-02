import {
  TEST_RESOURCES,
  createTestQueryClient,
  hasHighlightedComment,
  mockApiObj,
  mockIssue,
  mockTimeline,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail } from "./issue-detail";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { toast } from "sonner";
import type { TimelineEntry } from "@multica/core/types";
import {
  ScrollRestorationProvider,
  type ScrollRestorationAdapter,
  type ScrollRestorationEntry,
} from "../../platform";

let issueCounter = 0;
function nextIssueId(label: string) {
  issueCounter += 1;
  return `plain-open-${issueCounter}-${label}`;
}

type ScrollerMetrics = {
  scrollHeight: number;
  clientHeight: number;
};

let activeMetrics: ScrollerMetrics = { scrollHeight: 3000, clientHeight: 600 };
const scrollTopByEl = new WeakMap<HTMLElement, number>();
let scrollTopWrites: number[] = [];

const originalClientHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientHeight");
const originalScrollHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollHeight");
const originalScrollTop = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollTop");

function isIssueDetailScroller(el: unknown): el is HTMLElement {
  return (
    el instanceof HTMLElement &&
    (el.hasAttribute("data-tab-scroll-root") ||
      (typeof el.className === "string" && el.className.includes("[scrollbar-gutter:stable_both-edges]")))
  );
}

function installScrollRootMetrics() {
  Object.defineProperty(HTMLElement.prototype, "clientHeight", {
    configurable: true,
    get() {
      if (isIssueDetailScroller(this)) {
        return activeMetrics.clientHeight;
      }
      return originalClientHeight?.get ? originalClientHeight.get.call(this) : 0;
    },
  });
  Object.defineProperty(HTMLElement.prototype, "scrollHeight", {
    configurable: true,
    get() {
      if (isIssueDetailScroller(this)) {
        return activeMetrics.scrollHeight;
      }
      return originalScrollHeight?.get ? originalScrollHeight.get.call(this) : 0;
    },
  });
  Object.defineProperty(HTMLElement.prototype, "scrollTop", {
    configurable: true,
    get() {
      if (isIssueDetailScroller(this)) {
        return scrollTopByEl.get(this) ?? 0;
      }
      return originalScrollTop?.get ? originalScrollTop.get.call(this) : 0;
    },
    set(value: number) {
      if (isIssueDetailScroller(this)) {
        const max = Math.max(0, activeMetrics.scrollHeight - activeMetrics.clientHeight);
        const clamped = Math.max(0, Math.min(value, max));
        scrollTopByEl.set(this, clamped);
        scrollTopWrites.push(clamped);
        return;
      }
      if (originalScrollTop?.set) {
        originalScrollTop.set.call(this, value);
      }
    },
  });
}

function restoreScrollRootMetrics() {
  if (originalClientHeight) Object.defineProperty(HTMLElement.prototype, "clientHeight", originalClientHeight);
  if (originalScrollHeight) Object.defineProperty(HTMLElement.prototype, "scrollHeight", originalScrollHeight);
  if (originalScrollTop) Object.defineProperty(HTMLElement.prototype, "scrollTop", originalScrollTop);
}

function getScroller(): HTMLElement {
  const el =
    document.querySelector<HTMLElement>("[data-tab-scroll-root]") ??
    Array.from(document.querySelectorAll<HTMLElement>("div")).find(isIssueDetailScroller) ??
    null;
  expect(el).toBeTruthy();
  return el!;
}

function createMemoryAdapter(initial?: {
  offsets?: Record<string, ScrollRestorationEntry>;
  viewState?: Record<string, string>;
}): ScrollRestorationAdapter {
  const offsets = new Map<string, ScrollRestorationEntry>(Object.entries(initial?.offsets ?? {}));
  const viewState = new Map<string, string>(Object.entries(initial?.viewState ?? {}));
  return {
    get: (key) => offsets.get(key),
    getViewState: (key) => viewState.get(key),
    setViewState: (key, value) => {
      if (value === undefined) viewState.delete(key);
      else viewState.set(key, value);
    },
  };
}

function renderWithProviders(
  props: React.ComponentProps<typeof IssueDetail>,
  adapter?: ScrollRestorationAdapter,
) {
  const queryClient = createTestQueryClient();
  const wrap = (nextProps: React.ComponentProps<typeof IssueDetail>) => {
    const content = (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail {...nextProps} />
        </QueryClientProvider>
      </I18nProvider>
    );
    return adapter ? (
      <ScrollRestorationProvider adapter={adapter}>{content}</ScrollRestorationProvider>
    ) : (
      content
    );
  };
  const result = render(wrap(props));
  return {
    ...result,
    queryClient,
    rerenderWith: (nextProps: React.ComponentProps<typeof IssueDetail>) =>
      result.rerender(wrap(nextProps)),
  };
}

describe("IssueDetail plain-open scroll to latest", () => {
  beforeEach(() => {
    resetIssueDetailTestState();
    (toast as unknown as { info?: ReturnType<typeof vi.fn> }).info = vi.fn();
    activeMetrics = { scrollHeight: 3000, clientHeight: 600 };
    scrollTopWrites = [];
    installScrollRootMetrics();
    mockApiObj.getIssue.mockImplementation(async (id: string) => ({
      ...mockIssue,
      id,
      identifier: `MUL-${id.slice(-4)}`,
    }));
  });

  afterEach(() => {
    restoreScrollRootMetrics();
    vi.restoreAllMocks();
  });

  it("lands at the bottom once on a plain open with long content and follows late tail growth until reader scrolls", async () => {
    const issueId = nextIssueId("long");
    renderWithProviders({ issueId });

    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller = getScroller();
    await waitFor(() => {
      expect(scroller.scrollTop).toBe(2400);
    });

    // Late tail content (e.g. measured comment / image) grows scrollHeight inside follow window.
    activeMetrics.scrollHeight = 3600;
    await waitFor(() => {
      expect(scroller.scrollTop).toBe(3000);
    });

    // Once the reader scrolls manually, the bottom-follow loop yields immediately.
    fireEvent.wheel(scroller);
    scroller.scrollTop = 900;
    fireEvent.scroll(scroller);
    activeMetrics.scrollHeight = 4200;
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller.scrollTop).toBe(900);
  });

  it("does not re-jump to bottom when switching timeline filters or receiving new comments", async () => {
    const issueId = nextIssueId("no-rejump");
    const timelineWithActivity: TimelineEntry[] = [
      {
        type: "activity",
        id: "act-1",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "todo", to: "in_progress" },
        created_at: "2026-01-15T12:00:00Z",
      } as TimelineEntry,
      ...mockTimeline,
    ];
    mockApiObj.listTimeline.mockResolvedValue(timelineWithActivity);
    const { queryClient } = renderWithProviders({ issueId });

    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller = getScroller();
    await waitFor(() => {
      expect(scroller.scrollTop).toBe(2400);
    });

    // Reader scrolls up to read earlier discussion.
    fireEvent.wheel(scroller);
    scroller.scrollTop = 420;
    fireEvent.scroll(scroller);

    // Switch timeline filter: All -> Comments -> All.
    const commentsTab = screen.getByRole("tab", { name: /Comments/i });
    fireEvent.click(commentsTab);
    const allTab = screen.getByRole("tab", { name: /All/i });
    fireEvent.click(allTab);

    // Simulate a new live comment arriving in the timeline cache.
    const nextComment: TimelineEntry = {
      type: "comment",
      id: "comment-live-3",
      actor_type: "agent",
      actor_id: "agent-1",
      content: "Fresh live reply",
      parent_id: null,
      created_at: "2026-01-18T00:00:00Z",
      updated_at: "2026-01-18T00:00:00Z",
      comment_type: "comment",
    };
    mockApiObj.listTimeline.mockResolvedValue([...timelineWithActivity, nextComment]);
    act(() => {
      queryClient.setQueryData(["issues", "timeline", issueId], [...timelineWithActivity, nextComment]);
    });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-live-3")).not.toBeNull();
    });
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller.scrollTop).toBe(420);
  });

  it("scrolls to bottom on a plain open with a long description and zero comments", async () => {
    const issueId = nextIssueId("long-desc-no-comments");
    activeMetrics = { scrollHeight: 2200, clientHeight: 600 };
    mockApiObj.listTimeline.mockResolvedValue([]);
    renderWithProviders({ issueId });

    await screen.findByTestId("rich-text-editor");
    const scroller = getScroller();
    await waitFor(() => {
      expect(scroller.scrollTop).toBe(1600);
    });
  });

  it("skips scrolling on short content that fits within one viewport without jitter", async () => {
    const issueId = nextIssueId("short");
    activeMetrics = { scrollHeight: 520, clientHeight: 600 };
    renderWithProviders({ issueId });

    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller = getScroller();
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller.scrollTop).toBe(0);
    // Plain-open must not start a follow loop; if content later grows, scrollTop stays untouched.
    activeMetrics.scrollHeight = 1400;
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller.scrollTop).toBe(0);
    expect(scrollTopWrites.every((v) => v === 0)).toBe(true);
  });

  it("keeps the reader's position when they scroll before the timeline finishes loading", async () => {
    const issueId = nextIssueId("user-scroll-early");
    let resolveTimeline!: (entries: TimelineEntry[]) => void;
    mockApiObj.listTimeline.mockReturnValue(
      new Promise<TimelineEntry[]>((done) => {
        resolveTimeline = done;
      }),
    );
    renderWithProviders({ issueId });

    await screen.findByTestId("rich-text-editor");
    const scroller = getScroller();
    fireEvent.wheel(scroller);
    scroller.scrollTop = 320;
    fireEvent.scroll(scroller);

    await act(async () => {
      resolveTimeline(mockTimeline);
    });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 80));
    });
    expect(scroller.scrollTop).toBe(320);
  });

  it("does not jump to bottom on a comment deep link even after the highlight settles", async () => {
    const issueId = nextIssueId("deep-link");
    const adapter = createMemoryAdapter();
    renderWithProviders({ issueId, highlightCommentId: "comment-1" }, adapter);

    await waitFor(() => {
      expect(hasHighlightedComment(document.getElementById("comment-comment-1"))).toBe(true);
    });
    const scroller = getScroller();
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 80));
    });
    // Must stay off the bottom (2400) after highlight lands and writes view state.
    expect(scroller.scrollTop).not.toBe(2400);
  });

  it("does not jump to bottom when an inbox highlight landing is pending", async () => {
    const issueId = nextIssueId("inbox-pending");
    renderWithProviders({ issueId, highlightRequestPending: true });

    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller = getScroller();
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 80));
    });
    expect(scroller.scrollTop).toBe(0);
  });

  it("does not jump to bottom when highlightAppRequestId is present", async () => {
    const appReqIssueId = nextIssueId("app-req");
    renderWithProviders({ issueId: appReqIssueId, highlightAppRequestId: "req-1" });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller = getScroller();
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller.scrollTop).toBe(0);
  });

  it("restores saved scroll offset from ScrollRestorationProvider instead of jumping to bottom", async () => {
    const issueId = nextIssueId("restored-memento");
    const adapter = createMemoryAdapter({
      offsets: {
        [`main:${issueId}`]: { top: 750, height: 3000 },
      },
    });
    renderWithProviders({ issueId }, adapter);

    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller = getScroller();
    await waitFor(() => {
      expect(scroller.scrollTop).toBe(750);
    });
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller.scrollTop).toBe(750);
  });

  it("does not jump to bottom when a semantic reading anchor is restoring the visit", async () => {
    const issueId = nextIssueId("reading-anchor");
    const adapter = createMemoryAdapter({
      viewState: {
        [`timeline-anchor:main:${issueId}`]: JSON.stringify({ commentId: "comment-1", offset: 24 }),
      },
    });
    renderWithProviders({ issueId }, adapter);

    await waitFor(() => {
      expect(document.getElementById("comment-comment-1")).not.toBeNull();
    });
    const scroller = getScroller();
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 80));
    });
    // Reading anchor owns scroll; must not be yanked to bottom (2400).
    expect(scroller.scrollTop).not.toBe(2400);
  });

  it("restores previous position on revisit via useIssueDetailScrollRestore (mid-page and top)", async () => {
    const issueMid = nextIssueId("revisit-mid");
    const first = renderWithProviders({ issueId: issueMid });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller1 = getScroller();
    await waitFor(() => {
      expect(scroller1.scrollTop).toBe(2400);
    });

    // Reader scrolls to mid-page and navigates away.
    fireEvent.wheel(scroller1);
    scroller1.scrollTop = 640;
    fireEvent.scroll(scroller1);
    first.unmount();

    // Returning restores 640 instead of jumping back to 2400.
    const second = renderWithProviders({ issueId: issueMid });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scroller2 = getScroller();
    await waitFor(() => {
      expect(scroller2.scrollTop).toBe(640);
    });
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(scroller2.scrollTop).toBe(640);
    second.unmount();

    // Now test returning after scrolling all the way back to top (0).
    const issueTop = nextIssueId("revisit-top");
    const visit1 = renderWithProviders({ issueId: issueTop });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const s1 = getScroller();
    await waitFor(() => {
      expect(s1.scrollTop).toBe(2400);
    });
    fireEvent.wheel(s1);
    s1.scrollTop = 0;
    fireEvent.scroll(s1);
    visit1.unmount();

    const visit2 = renderWithProviders({ issueId: issueTop });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const s2 = getScroller();
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(s2.scrollTop).toBe(0);
    visit2.unmount();
  });

  it("lands at bottom on side peek plain open even if full page was visited, and skips short peek", async () => {
    const issueId = nextIssueId("peek-long");
    const full = renderWithProviders({ issueId });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const fullScroller = getScroller();
    await waitFor(() => {
      expect(fullScroller.scrollTop).toBe(2400);
    });
    fireEvent.wheel(fullScroller);
    fullScroller.scrollTop = 300;
    fireEvent.scroll(fullScroller);
    full.unmount();

    // Peek does not inherit full page's saved scroll position; long peek lands at bottom.
    const peek = renderWithProviders({ issueId, variant: "peek" });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const peekScroller = getScroller();
    await waitFor(() => {
      expect(peekScroller.scrollTop).toBe(2400);
    });
    peek.unmount();

    // Short peek does not scroll.
    const shortPeekId = nextIssueId("peek-short");
    activeMetrics = { scrollHeight: 500, clientHeight: 600 };
    scrollTopWrites = [];
    renderWithProviders({ issueId: shortPeekId, variant: "peek" });
    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    expect(getScroller().scrollTop).toBe(0);
    expect(scrollTopWrites.every((v) => v === 0)).toBe(true);
  });

  it("cancels active bottom-follow and jumps once for the new issue when switching issueId in-place", async () => {
    const issueA = nextIssueId("switch-a");
    const issueB = nextIssueId("switch-b");
    const { queryClient, rerenderWith } = renderWithProviders({ issueId: issueA });

    await waitFor(() => {
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
    });
    const scrollerA = getScroller();
    await waitFor(() => {
      expect(scrollerA.scrollTop).toBe(2400);
    });

    // Pre-seed issue B in cache so switching issueId reuses the scroll container in-place.
    queryClient.setQueryData(["issues", "ws-1", "detail", issueB], {
      ...mockIssue,
      id: issueB,
      identifier: "MUL-SWB",
    });
    queryClient.setQueryData(["issues", "timeline", issueB], mockTimeline);

    // Switch to issue B (short content) while issue A's 2000ms follow loop is still active.
    activeMetrics = { scrollHeight: 500, clientHeight: 600 };
    rerenderWith({ issueId: issueB });
    await waitFor(() => {
      expect(getScroller().scrollTop).toBe(0);
    });
    // Even if scrollHeight grows afterward, issue A's cancelled follow loop must not pull issue B down.
    activeMetrics.scrollHeight = 1600;
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 60));
    });
    expect(getScroller().scrollTop).toBe(0);
  });

  it("cancels active bottom-follow immediately when a same-issue comment highlight arrives inside the follow window", async () => {
    const issueId = nextIssueId("same-issue-comment-highlight");
    const adapter = createMemoryAdapter();
    const { rerenderWith } = renderWithProviders({ issueId }, adapter);

    await waitFor(() => {
      expect(getScroller().scrollTop).toBe(2400);
    });

    // External highlight takes over the same issue while the 2000ms follow loop is still running.
    rerenderWith({ issueId, highlightCommentId: "comment-1", highlightRequestToken: 3 });
    await waitFor(() => {
      expect(hasHighlightedComment(document.getElementById("comment-comment-1"))).toBe(true);
    });

    const scroller = getScroller();
    scroller.scrollTop = 480;
    const writesBefore = scrollTopWrites.length;
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 100));
    });
    expect(scrollTopWrites.slice(writesBefore)).not.toContain(2400);
    expect(scroller.scrollTop).not.toBe(2400);
  });

  it("cancels active bottom-follow immediately when a same-issue app request highlight arrives inside the follow window", async () => {
    const appIssueId = nextIssueId("same-issue-app-req");
    const { rerenderWith } = renderWithProviders({ issueId: appIssueId }, createMemoryAdapter());
    await waitFor(() => {
      expect(getScroller().scrollTop).toBe(2400);
    });

    rerenderWith({ issueId: appIssueId, highlightAppRequestId: "req-1", highlightRequestToken: 2 });
    const scroller = getScroller();
    scroller.scrollTop = 720;
    const writesBefore = scrollTopWrites.length;
    await act(async () => {
      await new Promise((r) => window.setTimeout(r, 100));
    });
    expect(scrollTopWrites.slice(writesBefore)).not.toContain(2400);
    expect(scroller.scrollTop).toBe(720);
  });
});
