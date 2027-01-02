import {
  TEST_RESOURCES,
  contentEditorMounts,
  mockApiObj,
  scrollIntoViewIndexSpy,
  scrollToIndexSpy,
  mockVirtualWindow,
  mockIssue,
  mockTimeline,
  createTestQueryClient,
  renderIssueDetail,
  renderIssueDetailWithHighlight,
  COMMENT_HIGHLIGHTED_ATTR,
  hasHighlightedComment,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail } from "./issue-detail";
import { COMMENT_HIGHLIGHT_DURATION_MS } from "./comment-highlight";
import { ScrollRestorationProvider, type ScrollRestorationAdapter } from "../../platform";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import type { AgentTask, Attachment, Issue, TimelineEntry } from "@multica/core/types";
import { issueKeys } from "@multica/core/issues/queries";
import { configStore } from "@multica/core/config";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { I18nProvider } from "@multica/core/i18n/react";
import { useResolvedExpandStore } from "@multica/core/issues/stores/resolved-expand-store";
import { useCommentCollapseStore } from "@multica/core/issues/stores";

const holdTimelinePositionSpy = vi.hoisted(() => vi.fn(() => () => {}));
vi.mock("../utils/hold-timeline-position", () => ({ holdTimelinePosition: holdTimelinePositionSpy }));

describe("IssueDetail (comment navigation)", () => {
  beforeEach(() => {
    holdTimelinePositionSpy.mockClear();
    resetIssueDetailTestState();
  });

  describe("highlightCommentId scroll-to-comment", () => {
    it.each([
      { kind: "root", delayedViewport: false, lateScrollReset: false },
      { kind: "reply", delayedViewport: false, lateScrollReset: false },
      { kind: "root", delayedViewport: true, lateScrollReset: false },
      { kind: "reply", delayedViewport: false, lateScrollReset: true },
      { kind: "reply", delayedViewport: false, lateScrollReset: false, offscreenViewport: true },
      { kind: "reply", delayedViewport: false, lateScrollReset: false, offscreenViewport: true, contentSettlesAbove: true },
      { kind: "reply", delayedViewport: false, lateScrollReset: false, pendingSizeCorrection: true },
      { kind: "reply", delayedViewport: false, lateScrollReset: false, holdAtIndex: true },
    ])("keeps long history virtualized for a $kind (late viewport: $delayedViewport, late scroll: $lateScrollReset, below fold: $offscreenViewport, settling above: $contentSettlesAbove)", async ({ kind, delayedViewport, lateScrollReset, offscreenViewport, contentSettlesAbove, pendingSizeCorrection, holdAtIndex }) => {
      mockVirtualWindow.holdAtIndex = !!holdAtIndex;
      mockVirtualWindow.pendingSizeCorrection = !!pendingSizeCorrection;
      mockVirtualWindow.enabled = true;
      mockVirtualWindow.delayedViewport = delayedViewport;
      mockVirtualWindow.offscreenViewport = !!offscreenViewport;
      mockVirtualWindow.contentSettlesAbove = !!contentSettlesAbove;
      mockVirtualWindow.lateScrollReset = lateScrollReset;
      const history = Array.from({ length: 120 }, (_, index) => ({
        ...mockTimeline[0]!,
        id: `history-${index}`,
        parent_id: null,
        source_task_id: undefined,
        content: `Historical comment ${index}`,
        created_at: new Date(Date.UTC(2026, 0, 1, 0, index)).toISOString(),
      }));
      const root = history[115]!;
      const target = kind === "root" ? root : {
        ...root,
        id: "deep-reply",
        parent_id: root.id,
        content: "Offscreen reply target",
      };
      mockVirtualWindow.targetId = target.id;
      mockApiObj.listTimeline.mockResolvedValue(kind === "root" ? history : [...history, target]);
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      renderIssueDetailWithHighlight(target.id);

      // Wait phase by phase: page boot (issue + timeline queries, first
      // commit), the jump mounting the target row, then the landing frames.
      // On a loaded runner the three together outrun one waitFor's budget.
      await screen.findByTestId("virtuoso-mock");
      await waitFor(() => expect(document.getElementById(`comment-${target.id}`)).not.toBeNull());
      await waitFor(() => expect(hasHighlightedComment(
        document.getElementById(`comment-${target.id}`),
      )).toBe(true));
      if (lateScrollReset || holdAtIndex) {
        await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 150)); });
        expect(mockVirtualWindow.scrollParent?.scrollTop).toBe(200);
      }
      expect(screen.queryByTestId("virtuoso-mock")).not.toBeNull();
      expect(document.querySelectorAll('[id^="comment-history-"]').length).toBeLessThanOrEqual(8);
      expect(document.getElementById("comment-history-0")).toBeNull();
      expect(scrollIntoViewIndexSpy).toHaveBeenCalledWith(expect.objectContaining({ index: 115 }));
    });

    it("waits for run grouping before consuming the comment landing", async () => {
      let finishTasks!: (tasks: AgentTask[]) => void;
      mockApiObj.listTasksByIssue.mockReturnValue(new Promise<AgentTask[]>((resolve) => { finishTasks = resolve; }));
      renderIssueDetailWithHighlight("comment-2");
      await waitFor(() => expect(document.getElementById("comment-comment-2")).not.toBeNull());
      await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 60)); });
      const landedBeforeGrouping = hasHighlightedComment(document.getElementById("comment-comment-2"));
      await act(async () => { finishTasks([]); });
      await waitFor(() => expect(hasHighlightedComment(document.getElementById("comment-comment-2"))).toBe(true));
      expect(landedBeforeGrouping).toBe(false);
    });

    describe("on a route that already recorded the landing", () => {
      function renderOverLandedRoute(props: Partial<React.ComponentProps<typeof IssueDetail>> = {}) {
        mockApiObj.listTasksByIssue.mockResolvedValue([]);
        const viewState = new Map([["highlight:issue-1", "comment-2"]]);
        const adapter: ScrollRestorationAdapter = {
          get: () => undefined,
          getViewState: (key) => viewState.get(key),
          setViewState: (key, value) => {
            if (value === undefined) viewState.delete(key);
            else viewState.set(key, value);
          },
        };
        render(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={createTestQueryClient()}>
              <ScrollRestorationProvider adapter={adapter}>
                <IssueDetail issueId="issue-1" highlightCommentId="comment-2" {...props} />
              </ScrollRestorationProvider>
            </QueryClientProvider>
          </I18nProvider>,
        );
      }

      it("does not replay it when the view merely remounts", async () => {
        renderOverLandedRoute();
        await waitFor(() => expect(document.getElementById("comment-comment-2")).not.toBeNull());
        await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 100)); });
        expect(hasHighlightedComment(document.getElementById("comment-comment-2"))).toBe(false);
      });

      // MUL-9492: a Work panel click on another page cannot clear the issue
      // route's record before it navigates there.
      it("lands a pending request anyway and reports it", async () => {
        const onHighlightLanded = vi.fn();
        renderOverLandedRoute({ highlightRequestToken: 3, highlightRequestPending: true, onHighlightLanded });
        await waitFor(() => expect(hasHighlightedComment(document.getElementById("comment-comment-2"))).toBe(true));
        expect(onHighlightLanded).toHaveBeenCalledTimes(1);
      });
    });

    // MUL-9959: the reading position is the comment at the viewport's centre,
    // found as its nearest `[id^="comment-"]` ancestor. The root comment's
    // body sat in between with id `comment-body-<id>`, so a reader in the
    // middle of a comment's text saved "body-<id>", which matches no comment,
    // and the tab came back at the top.
    it("saves the reading position against the comment whose body is at the viewport's centre", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      const anchors: string[] = [];
      const adapter: ScrollRestorationAdapter = {
        get: () => undefined,
        getViewState: () => undefined,
        setViewState: (key, value) => {
          if (key === "timeline-anchor:main:issue-1" && value) anchors.push(value);
        },
      };
      const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        return this.hasAttribute("data-tab-scroll-root") ? new DOMRect(0, 0, 400, 200) : new DOMRect(0, 0, 0, 0);
      });
      const hadElementFromPoint = "elementFromPoint" in document;
      const originalElementFromPoint = document.elementFromPoint;
      let centre: Element | null = null;
      document.elementFromPoint = () => centre;
      try {
        render(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={createTestQueryClient()}>
              <ScrollRestorationProvider adapter={adapter}>
                <IssueDetail issueId="issue-1" />
              </ScrollRestorationProvider>
            </QueryClientProvider>
          </I18nProvider>,
        );
        centre = await screen.findByText("Started working on this");
        fireEvent.scroll(centre.closest("[data-tab-scroll-root]")!);
        await waitFor(() => expect(anchors.length).toBeGreaterThan(0));
        expect(JSON.parse(anchors.at(-1)!)).toMatchObject({ commentId: "comment-1" });
      } finally {
        rect.mockRestore();
        if (hadElementFromPoint) document.elementFromPoint = originalElementFromPoint;
        else delete (document as { elementFromPoint?: unknown }).elementFromPoint;
      }
    });

    // MUL-9959: the timeline's Virtuoso took the page's saved offset as its
    // `initialScrollTop`, which it counts from the list's top, so a reader in
    // the description came back a description's height further down.
    it("returns to the saved offset of a page scrolled in the description", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      const adapter: ScrollRestorationAdapter = {
        get: (key) => (key === "main:issue-1" ? { top: 300, height: 2000 } : undefined),
      };
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={createTestQueryClient()}>
            <ScrollRestorationProvider adapter={adapter}>
              <IssueDetail issueId="issue-1" />
            </ScrollRestorationProvider>
          </QueryClientProvider>
        </I18nProvider>,
      );
      const comment = await screen.findByText("Started working on this");
      await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 200)); });
      expect(comment.closest<HTMLElement>("[data-tab-scroll-root]")!.scrollTop).toBe(300);
    });

    it("restarts a comment landing that a timeline update cancels while it is still aligning", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      // The anchor keeps moving for 300ms, like reply heights settling, so the
      // alignment loop is still running when the update arrives.
      let driftStart = 0;
      const drift = () => {
        driftStart ||= performance.now();
        return Math.min(performance.now() - driftStart, 300);
      };
      // The update lands between two frames of the alignment loop, after its
      // second measurement of the mounted anchor. Timing it from the test
      // instead raced the loop on slow CI runners.
      let interrupt: (() => void) | null = null;
      let alignedReads = 0;
      let interrupted = false;
      const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        const container = this.closest<HTMLElement>("[data-tab-scroll-root]");
        if (this === container) return new DOMRect(0, 0, 400, 200);
        if (this.id === "comment-comment-2" && container) {
          if (this.dataset.virtualThreadMounted !== "false" && ++alignedReads === 2 && interrupt) {
            const update = interrupt;
            setTimeout(() => {
              update();
              interrupted = true;
            }, 0);
          }
          return new DOMRect(0, 250 + drift() - container.scrollTop, 400, 100);
        }
        return new DOMRect(0, 0, 0, 0);
      });
      try {
        const { queryClient } = renderIssueDetailWithHighlight("comment-2");
        interrupt = () =>
          act(() => {
            queryClient.setQueryData<TimelineEntry[]>(["issues", "timeline", "issue-1"], (old) => [
              ...(old ?? []),
              { ...mockTimeline[0]!, id: "comment-late", content: "Arrived mid-landing", created_at: "2026-01-18T00:00:00Z" },
            ]);
          });
        await waitFor(() => expect(hasHighlightedComment(document.getElementById("comment-comment-2"))).toBe(true));
        await waitFor(() => expect(interrupted).toBe(true));
        const container = document.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
        // 250 + 300 drift - 16 top gap: where the comment sits once settled.
        await waitFor(() => expect(container.scrollTop).toBe(534), { timeout: 2000 });
      } finally {
        rect.mockRestore();
      }
    });

    it("does not restart a comment landing after the user scrolls away and another thread receives a reply", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      let driftStart = 0;
      const drift = () => {
        driftStart ||= performance.now();
        return Math.min(performance.now() - driftStart, 300);
      };
      let userScrolled = false;
      const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        const container = this.closest<HTMLElement>("[data-tab-scroll-root]");
        if (this === container) return new DOMRect(0, 0, 400, 200);
        if (this.id === "comment-comment-2" && container) {
          return new DOMRect(0, 250 + drift() - container.scrollTop, 400, 100);
        }
        return new DOMRect(0, 0, 0, 0);
      });
      try {
        const { queryClient } = renderIssueDetailWithHighlight("comment-2");
        await waitFor(() => expect(hasHighlightedComment(document.getElementById("comment-comment-2"))).toBe(true));
        const container = document.querySelector<HTMLElement>("[data-tab-scroll-root]")!;

        // User scrolls up to read/annotate an earlier thread before landing settles.
        container.scrollTop = 40;
        container.dispatchEvent(new Event("wheel"));
        userScrolled = true;

        // An agent posts a new reply in another thread, rebuilding timeline items.
        act(() => {
          queryClient.setQueryData<TimelineEntry[]>(["issues", "timeline", "issue-1"], (old) => [
            ...(old ?? []),
            {
              ...mockTimeline[0]!,
              id: "agent-reply-other-thread",
              parent_id: "comment-2",
              actor_type: "agent",
              actor_id: "agent-1",
              content: "Fast agent reply in thread 2",
              created_at: "2026-01-18T00:00:00Z",
            },
          ]);
        });
        await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 120)); });
        expect(userScrolled).toBe(true);
        expect(container.scrollTop).toBe(40);
      } finally {
        rect.mockRestore();
      }
    });

    it("folds an assignment reply with its resolved parent and unfolds that thread for a notification", async () => {
      const run: AgentTask = { id: "ba2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
        kind: "direct", status: "completed", priority: 0, created_at: "2026-01-16T00:00:00Z", started_at: null, dispatched_at: null,
        completed_at: "2026-01-16T00:01:00Z", result: null, error: null, delivered_comment_ids: [] };
      const root = { ...mockTimeline[0]!, resolved_at: "2026-01-17T00:00:00Z" };
      const target = { ...mockTimeline[1]!, id: "assigned-reply", parent_id: root.id, source_task_id: run.id,
        content: "Assignment reply in the resolved discussion" };
      mockApiObj.listTimeline.mockResolvedValue([root, target]);
      mockApiObj.listTasksByIssue.mockResolvedValue([run]);
      const client = createTestQueryClient();
      const { container, rerender } = render(<I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={client}>
          <IssueDetail issueId="issue-1" />
        </QueryClientProvider>
      </I18nProvider>);
      await screen.findByRole("button", { name: /2 resolved comments/ });
      expect(container.querySelector(`#comment-${target.id}`)).toBeNull();

      rerender(<I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={client}>
          <IssueDetail issueId="issue-1" highlightCommentId={target.id} />
        </QueryClientProvider>
      </I18nProvider>);
      await waitFor(() => expect(container.querySelector(`#comment-${target.id}`))
        .toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true"));
      expect(container.querySelector(`#comment-${root.id}`))
        .toContainElement(container.querySelector(`#comment-${target.id}`) as HTMLElement);
      expect(screen.getAllByText(target.content)).toHaveLength(1);
      expect(container.querySelectorAll(`[data-run-id="${run.id}"]`)).toHaveLength(1);
      expect(within(container.querySelector(`#comment-${target.id}`) as HTMLElement)
        .getByRole("button", { name: "Open full log" })).toBeInTheDocument();
    });

    it.each(["root", "reply"])("unfolds an assignment run with a resolved %s when a notification targets a hidden reply", async (resolved) => {
      const run: AgentTask = { id: "ba2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
        status: "completed", priority: 0, created_at: "2026-01-16T00:00:00Z", started_at: null, dispatched_at: null,
        completed_at: "2026-01-16T00:01:00Z", result: null, error: null, delivered_comment_ids: [] };
      const root = { ...mockTimeline[1]!, id: "assigned-answer", parent_id: null, source_task_id: run.id,
        content: "Assignment answer", resolved_at: resolved === "root" ? "2026-01-17T00:00:00Z" : null };
      const target = { ...mockTimeline[0]!, id: "hidden-target", parent_id: root.id, content: "Hidden notification target" };
      const resolution = { ...target, id: "resolution", content: "Resolved reply", resolved_at: "2026-01-17T00:00:00Z" };
      mockApiObj.listTimeline.mockResolvedValue([root, target, ...(resolved === "reply" ? [resolution] : [])]);
      mockApiObj.listTasksByIssue.mockResolvedValue([run]);
      renderIssueDetailWithHighlight(target.id);
      await waitFor(() => expect(document.getElementById(`comment-${target.id}`)).not.toBeNull());
      await waitFor(() => expect(document.getElementById(`comment-${target.id}`)).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true"));
    });
    it("lands on the reply above a deleted one when a notification targets it", async () => {
      // A deleted reply renders nothing (#8296 keeps its row only so its own
      // replies keep a parent), so the id the notification carries has no
      // anchor left. The landing rule's matrix lives in
      // packages/core/issues/comment-deletion.test.ts.
      const root = { ...mockTimeline[0]!, id: "thread-root", parent_id: null };
      const previous = { ...mockTimeline[1]!, id: "reply-before", parent_id: root.id,
        content: "Still here", created_at: "2026-01-18T00:00:00Z" };
      const target = { ...mockTimeline[1]!, id: "deleted-reply", parent_id: root.id,
        content: "", deleted_at: "2026-01-19T00:00:00Z", created_at: "2026-01-19T00:00:00Z" };
      const kept = { ...mockTimeline[1]!, id: "reply-under-deleted", parent_id: target.id,
        content: "Kept below it", created_at: "2026-01-20T00:00:00Z" };
      mockApiObj.listTimeline.mockResolvedValue([root, previous, target, kept]);
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      renderIssueDetailWithHighlight(target.id);

      await waitFor(() => expect(
        hasHighlightedComment(document.getElementById(`comment-${previous.id}`)),
      ).toBe(true));
      // The tombstone itself never renders, so nothing waits on its anchor.
      expect(document.getElementById(`comment-${target.id}`)).toBeNull();
      await waitFor(() => expect(holdTimelinePositionSpy).toHaveBeenCalledWith(
        expect.any(HTMLElement), expect.any(HTMLElement), previous.id,
      ));
    });

    it("scrolls to the highlighted comment after both issue and timeline finish loading", async () => {
      renderIssueDetailWithHighlight("comment-2");

      // Wait for the requested row to mount before checking its highlight.
      await waitFor(() => {
        expect(
          document.getElementById("comment-comment-2"),
        ).not.toBeNull();
      });

      // The deep-link effect lands on AND highlights the target comment: it
      // drives the timeline container's scrollTop directly (jsdom has no
      // layout, so the scroll itself isn't observable here) and applies the
      // brand highlight background. Assert the user-facing highlight.
      await waitFor(() => {
        expect(
          hasHighlightedComment(document.getElementById("comment-comment-2")),
        ).toBe(true);
      });
    });

    it("holds a landed comment in place while the rows above it mount (MUL-11965)", async () => {
      renderIssueDetailWithHighlight("comment-2");
      await waitFor(() => {
        expect(hasHighlightedComment(document.getElementById("comment-comment-2"))).toBe(true);
      });
      await waitFor(() => expect(holdTimelinePositionSpy).toHaveBeenCalledTimes(1));
      expect(holdTimelinePositionSpy).toHaveBeenCalledWith(expect.any(HTMLElement), expect.any(HTMLElement), "comment-2");
    });

    it.each([false, true])("keeps the reading position when child activity arrives late (row measured: %s)", async (measured) => {
      const child = { ...mockIssue, id: "child", parent_issue_id: mockIssue.id, identifier: "TES-2" };
      mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
      let finish!: (events: unknown[]) => void;
      mockApiObj.listChildActivity.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
      renderIssueDetail();
      await screen.findByText(mockTimeline[1]!.content!);
      const scroller = document.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      scroller.scrollTop = 400;
      expect(holdTimelinePositionSpy).not.toHaveBeenCalled();
      // Virtuoso still reports the old range during the layout effect.
      const bounds = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        if (this === scroller) return new DOMRect(0, 0, 400, 200);
        if (measured && this.dataset.itemIndex === "1") return new DOMRect(0, 70, 400, 120);
        return new DOMRect();
      });
      try {
        finish([{
          id: "child:created", issue_id: child.id, action: "created", actor_type: "member",
          actor_id: "user-1", created_at: "2026-01-16T12:00:00Z",
        }]);
        await screen.findByRole("button", { name: /Sub-issue activity/ });
        if (measured) {
          await waitFor(() => expect(scrollToIndexSpy).toHaveBeenCalledWith(expect.objectContaining({ index: 2, offset: -70 })));
        } else {
          expect(holdTimelinePositionSpy).toHaveBeenCalledWith(scroller, expect.any(HTMLElement));
        }
        expect(scrollIntoViewIndexSpy).not.toHaveBeenCalled();
      } finally {
        bounds.mockRestore();
      }
    });

    it("leaves the scroll alone on a page opened without a comment", async () => {
      renderIssueDetail();
      await waitFor(() => expect(document.getElementById("comment-comment-2")).not.toBeNull());
      // Past the frame and the timer that settle such a page.
      await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
      expect(holdTimelinePositionSpy).not.toHaveBeenCalled();
    });

    it("clears the landed comment highlight after COMMENT_HIGHLIGHT_DURATION_MS", async () => {
      const client = createTestQueryClient();
      const { rerender } = render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={client}>
            <IssueDetail issueId="issue-1" />
          </QueryClientProvider>
        </I18nProvider>,
      );

      await waitFor(() => {
        expect(document.getElementById("comment-comment-2")).not.toBeNull();
      });

      vi.useFakeTimers();
      try {
        rerender(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={client}>
              <IssueDetail issueId="issue-1" highlightCommentId="comment-2" />
            </QueryClientProvider>
          </I18nProvider>,
        );

        await act(async () => {
          vi.advanceTimersByTime(16);
        });
        expect(
          hasHighlightedComment(document.getElementById("comment-comment-2")),
        ).toBe(true);

        await act(async () => {
          vi.advanceTimersByTime(COMMENT_HIGHLIGHT_DURATION_MS - 1);
        });
        expect(
          hasHighlightedComment(document.getElementById("comment-comment-2")),
        ).toBe(true);

        await act(async () => {
          vi.advanceTimersByTime(1);
        });
        expect(
          hasHighlightedComment(document.getElementById("comment-comment-2")),
        ).toBe(false);
      } finally {
        vi.useRealTimers();
      }
    });

    it("highlights only the target root comment, not the whole thread", async () => {
      mockApiObj.listTimeline.mockResolvedValue([
        {
          type: "comment",
          id: "comment-root",
          actor_type: "member",
          actor_id: "user-1",
          content: "Root target",
          parent_id: null,
          created_at: "2026-01-18T00:00:00Z",
          updated_at: "2026-01-18T00:00:00Z",
          comment_type: "comment",
        } as TimelineEntry,
        {
          type: "comment",
          id: "reply-under-root",
          actor_type: "member",
          actor_id: "user-1",
          content: "Reply should stay neutral",
          parent_id: "comment-root",
          created_at: "2026-01-18T01:00:00Z",
          updated_at: "2026-01-18T01:00:00Z",
          comment_type: "comment",
        } as TimelineEntry,
      ]);

      renderIssueDetailWithHighlight("comment-root");

      await waitFor(() => {
        expect(document.getElementById("comment-comment-root")).not.toBeNull();
      });
      await waitFor(() => {
        expect(
          hasHighlightedComment(document.getElementById("comment-comment-root")),
        ).toBe(true);
      });

      const reply = document.getElementById("comment-reply-under-root");
      expect(reply).not.toBeNull();
      expect(hasHighlightedComment(reply)).toBe(false);

      // Multi-reply thread highlights only the root block, not the whole Card.
      const rootWrap = document.getElementById("comment-comment-root")!;
      const card = rootWrap.querySelector<HTMLElement>('[data-mc="comment"]')!;
      const rootBlock = rootWrap.querySelector<HTMLElement>("[data-comment-block]")!;
      expect(card).not.toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
      expect(rootBlock).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
    });

    it("highlights the whole Card for a standalone single comment with no replies", async () => {
      mockApiObj.listTimeline.mockResolvedValue([
        {
          type: "comment",
          id: "comment-solo",
          actor_type: "member",
          actor_id: "user-1",
          content: "Standalone comment",
          parent_id: null,
          created_at: "2026-01-18T00:00:00Z",
          updated_at: "2026-01-18T00:00:00Z",
          comment_type: "comment",
        } as TimelineEntry,
      ]);

      renderIssueDetailWithHighlight("comment-solo");

      await waitFor(() => {
        expect(hasHighlightedComment(document.getElementById("comment-comment-solo"))).toBe(true);
      });

      const soloWrap = document.getElementById("comment-comment-solo")!;
      const card = soloWrap.querySelector<HTMLElement>('[data-mc="comment"]')!;
      const rootBlock = soloWrap.querySelector<HTMLElement>("[data-comment-block]")!;
      expect(card).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
      expect(rootBlock).not.toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
    });

    it("lands on a run that left no comment by its task id", async () => {
      const taskId = "7c1f3a9e-2b4d-4e8a-9f60-0a1b2c3d4e5f";
      const task: AgentTask = {
        id: taskId, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
        status: "failed", priority: 0, created_at: "2026-01-18T00:00:00Z",
        started_at: "2026-01-18T00:00:01Z", dispatched_at: "2026-01-18T00:00:01Z",
        completed_at: "2026-01-18T00:05:00Z", result: null, error: "go test timed out",
        delivered_comment_ids: [],
      };
      mockApiObj.listTasksByIssue.mockResolvedValue([task]);

      renderIssueDetailWithHighlight(taskId);

      await waitFor(() => {
        expect(hasHighlightedComment(document.getElementById(`comment-${taskId}`))).toBe(true);
      });
    });

    it.each([
      ["an open thread", "open"],
      ["a thread whose root is resolved", "root"],
      ["a thread a later reply resolved", "reply"],
    ])("unfolds and lands on a run that left no comment in %s", async (_case, fold) => {
      const taskId = "7c1f3a9e-2b4d-4e8a-9f60-0a1b2c3d4e5f";
      const root = { ...mockTimeline[0]!, id: "run-thread-root", parent_id: null,
        resolved_at: fold === "root" ? "2026-01-19T00:00:00Z" : null };
      const trigger = { ...mockTimeline[0]!, id: "run-trigger", parent_id: root.id,
        content: "Please run this check", created_at: "2026-01-18T00:00:00Z" };
      const resolution = { ...trigger, id: "run-resolution", content: "Resolved",
        resolved_at: "2026-01-19T00:00:00Z", created_at: "2026-01-19T00:00:00Z" };
      const task: AgentTask = {
        id: taskId, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
        status: "failed", priority: 0, created_at: "2026-01-18T00:00:00Z",
        started_at: "2026-01-18T00:00:01Z", dispatched_at: "2026-01-18T00:00:01Z",
        completed_at: "2026-01-18T00:05:00Z", result: null, error: "go test timed out",
        trigger_comment_id: trigger.id, delivered_comment_ids: [trigger.id],
      };
      mockApiObj.listTimeline.mockResolvedValue([root, trigger, ...(fold === "reply" ? [resolution] : [])]);
      mockApiObj.listTasksByIssue.mockResolvedValue([task]);

      renderIssueDetailWithHighlight(taskId);

      await waitFor(() => {
        expect(hasHighlightedComment(document.getElementById(`comment-${taskId}`))).toBe(true);
      });
    });

    it("still scrolls when the timeline is ready before the issue (regression for inbox click)", async () => {
      // Reproduces the inbox-click race: timeline data is in the cache
      // before the issue resolves. While loading is true, IssueDetail
      // renders the loading skeleton (the timeline never mounts), so no
      // scroll/highlight can fire. After the issue resolves, the timeline
      // mounts and the deep-link effect lands on + highlights the comment.
      let resolveIssue: (value: Issue) => void = () => {};
      const issuePromise = new Promise<Issue>((resolve) => {
        resolveIssue = resolve;
      });
      mockApiObj.getIssue.mockReturnValue(issuePromise);

      renderIssueDetailWithHighlight("comment-2", "issue-1", { seedTimeline: true });

      expect(
        document.getElementById("comment-comment-2"),
      ).toBeNull();
      // Nothing highlighted while the loading skeleton is up.
      expect(hasHighlightedComment(document)).toBe(false);

      resolveIssue(mockIssue);

      await waitFor(() => {
        expect(
          document.getElementById("comment-comment-2"),
        ).not.toBeNull();
      });
      await waitFor(() => {
        expect(
          hasHighlightedComment(document.getElementById("comment-comment-2")),
        ).toBe(true);
      });
    });

    describe("desktop Inbox landing", () => {
      beforeEach(() => {
        vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
      });
      afterEach(() => {
        vi.unstubAllGlobals();
      });

      function renderCachedLanding(description: string, children: Issue[] = []) {
        const queryClient = createTestQueryClient();
        const issue = { ...mockIssue, description };
        mockApiObj.getIssue.mockResolvedValue(issue);
        mockApiObj.listChildIssues.mockResolvedValue({ issues: children });
        queryClient.setQueryData(issueKeys.detail("ws-1", "issue-1"), issue);
        queryClient.setQueryData(issueKeys.timeline("issue-1"), mockTimeline);
        queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
        queryClient.setQueryData(issueKeys.children("ws-1", "issue-1"), children);
        return render(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={queryClient}>
              <IssueDetail issueId="issue-1" highlightCommentId="comment-2" />
            </QueryClientProvider>
          </I18nProvider>,
        );
      }

      it.each(["", "Add JWT auth to the backend"])(
        "keeps the editor, composer and sidebar mounted through the jump (description: %j)",
        async (description) => {
          const { container } = renderCachedLanding(description);
          const editor = screen.getByTestId("rich-text-editor");
          const composer = screen.getByTestId("comment-composer-shell");
          const properties = container.querySelector<HTMLElement>('[data-issue-sidebar-section="properties"]')!;
          expect(editor).toHaveValue(description);
          expect(properties).toBeInTheDocument();
          expect(within(properties).getByText("Priority")).toBeInTheDocument();
          expect(within(properties).getByText("Due date")).toBeInTheDocument();

          await waitFor(() => expect(
            hasHighlightedComment(document.getElementById("comment-comment-2")),
          ).toBe(true));
          await waitFor(() => expect(contentEditorMounts.count).toBe(1));
          expect(screen.getByTestId("rich-text-editor")).toBe(editor);
          expect(screen.getByTestId("comment-composer-shell")).toBe(composer);
          expect(properties).toBeInTheDocument();
        },
      );

      it("renders visible sub-issues before the first paint when the timeline fits", () => {
        const height = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(800);
        const bounds = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 600, 36));
        try {
          const child = { ...mockIssue, id: "child-1", parent_issue_id: "issue-1", title: "Visible child" };
          const { container } = renderCachedLanding("", [child]);
          const section = container.querySelector<HTMLElement>('[class~="group/sub-issues"]')!;
          expect(within(section).getByText("Visible child")).toBeInTheDocument();
        } finally {
          height.mockRestore();
          bounds.mockRestore();
        }
      });
    });

    it("holds the composer back until a landing on cached data puts its target on screen (MUL-9538)", async () => {
      const queryClient = createTestQueryClient();
      queryClient.setQueryData(issueKeys.detail("ws-1", "issue-1"), mockIssue);
      queryClient.setQueryData(issueKeys.timeline("issue-1"), mockTimeline);
      queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" highlightCommentId="comment-2" />
          </QueryClientProvider>
        </I18nProvider>,
      );

      // The landing frame renders the target, not the composer below it.
      expect(document.getElementById("comment-comment-2")).not.toBeNull();
      expect(screen.queryByTestId("comment-composer-shell")).toBeNull();

      await waitFor(() => expect(
        hasHighlightedComment(document.getElementById("comment-comment-2")),
      ).toBe(true));
      expect(await screen.findByTestId("comment-composer-shell")).toBeInTheDocument();
    });

    it("holds the composer for an Inbox landing whose comment arrives a render later (MUL-9538)", async () => {
      const queryClient = createTestQueryClient();
      queryClient.setQueryData(issueKeys.detail("ws-1", "issue-1"), mockIssue);
      queryClient.setQueryData(issueKeys.timeline("issue-1"), mockTimeline);
      queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
      const page = (highlightCommentId?: string) => (
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" highlightRequestPending highlightCommentId={highlightCommentId} />
          </QueryClientProvider>
        </I18nProvider>
      );
      // Web reads the comment from the URL fragment, which the router writes
      // after the page's first render.
      const { rerender } = render(page());
      expect(screen.queryByTestId("comment-composer-shell")).toBeNull();
      rerender(page("comment-2"));
      expect(screen.queryByTestId("comment-composer-shell")).toBeNull();

      await waitFor(() => expect(
        hasHighlightedComment(document.getElementById("comment-comment-2")),
      ).toBe(true));
      expect(await screen.findByTestId("comment-composer-shell")).toBeInTheDocument();
    });

    it("lets the composer in at once when an Inbox landing names no comment", async () => {
      const queryClient = createTestQueryClient();
      queryClient.setQueryData(issueKeys.detail("ws-1", "issue-1"), mockIssue);
      queryClient.setQueryData(issueKeys.timeline("issue-1"), mockTimeline);
      queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
      vi.useFakeTimers();
      try {
        render(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={queryClient}>
              <IssueDetail issueId="issue-1" highlightRequestPending />
            </QueryClientProvider>
          </I18nProvider>,
        );
        expect(screen.queryByTestId("comment-composer-shell")).toBeNull();
        // A few frames, well before the hold's upper bound. The clock is fake
        // because rendering the composer can itself outlast a real deadline.
        await act(async () => { await vi.advanceTimersByTimeAsync(50); });
        expect(screen.getByTestId("comment-composer-shell")).toBeInTheDocument();
      } finally {
        vi.useRealTimers();
      }
    });

    it.each(["wheel", "input"])("yields to %s while the deep link is waiting for data", async (intent) => {
      let resolve!: (items: TimelineEntry[]) => void;
      mockApiObj.listTimeline.mockReturnValue(new Promise<TimelineEntry[]>((done) => { resolve = done; }));
      renderIssueDetailWithHighlight("comment-2");
      const editor = await screen.findByTestId("rich-text-editor");
      const container = editor.closest<HTMLElement>("[data-tab-scroll-root]")!;
      container.scrollTop = 120;
      if (intent === "wheel") fireEvent.wheel(container);
      else fireEvent.keyDown(editor, { key: "a" });
      await act(async () => resolve(mockTimeline));
      await waitFor(() => expect(document.getElementById("comment-comment-2")).not.toBeNull());
      expect(hasHighlightedComment(document)).toBe(false);
      expect(container.scrollTop).toBe(120);
      expect(scrollIntoViewIndexSpy).not.toHaveBeenCalled();
    });

    // The place saved on an earlier visit is the fallback for a link whose
    // comment is gone. A reader who took over has already chosen a place.
    it.each(["wheel", "input"])("does not return to an earlier reading position after %s takes over a pending deep link", async (intent) => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      let resolve!: (items: TimelineEntry[]) => void;
      mockApiObj.listTimeline.mockReturnValue(new Promise<TimelineEntry[]>((done) => { resolve = done; }));
      const viewState = new Map([["timeline-anchor:main:issue-1", JSON.stringify({ commentId: "comment-1", offset: 40 })]]);
      const adapter: ScrollRestorationAdapter = {
        get: () => undefined,
        getViewState: (key) => viewState.get(key),
        setViewState: (key, value) => {
          if (value === undefined) viewState.delete(key);
          else viewState.set(key, value);
        },
      };
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={createTestQueryClient()}>
            <ScrollRestorationProvider adapter={adapter}>
              <IssueDetail issueId="issue-1" highlightCommentId="comment-2" />
            </ScrollRestorationProvider>
          </QueryClientProvider>
        </I18nProvider>,
      );
      const editor = await screen.findByTestId("rich-text-editor");
      const container = editor.closest<HTMLElement>("[data-tab-scroll-root]")!;
      container.scrollTop = 120;
      if (intent === "wheel") fireEvent.wheel(container);
      else fireEvent.keyDown(editor, { key: "a" });
      await act(async () => resolve(mockTimeline));
      await waitFor(() => expect(document.getElementById("comment-comment-2")).not.toBeNull());
      // Long enough for a landing to request its row and align to it.
      await act(async () => { await new Promise((done) => window.setTimeout(done, 200)); });
      expect(container.scrollTop).toBe(120);
      expect(scrollIntoViewIndexSpy).not.toHaveBeenCalled();
      expect(hasHighlightedComment(document)).toBe(false);
    });

    it("keeps the reader's place on a plain open whose timeline arrives after they scrolled", async () => {
      let resolve!: (items: TimelineEntry[]) => void;
      mockApiObj.listTimeline.mockReturnValue(new Promise<TimelineEntry[]>((done) => { resolve = done; }));
      renderIssueDetail();
      const editor = await screen.findByTestId("rich-text-editor");
      const container = editor.closest<HTMLElement>("[data-tab-scroll-root]")!;
      fireEvent.wheel(container);
      container.scrollTop = 120;
      await act(async () => resolve(mockTimeline));
      await waitFor(() => expect(document.getElementById("comment-comment-2")).not.toBeNull());
      expect(container.scrollTop).toBe(120);
    });

    it("renders the composer while a deep link's timeline is still loading", async () => {
      mockApiObj.listTimeline.mockReturnValue(new Promise(() => {}));
      renderIssueDetailWithHighlight("comment-2");
      expect(await screen.findByTestId("comment-composer-shell")).toBeInTheDocument();
    });

    it("auto-expands a folded resolved thread when deep-link target is a reply inside it", async () => {
      // Seed a timeline where comment-3 is resolved (so it renders as a
      // resolved-bar by default) and has a reply, reply-1, whose id is the
      // deep-link target. The reply is not in the flat items array — only
      // the resolved-bar root is. The effect must detect this, expand the
      // thread, then on re-run scroll to the reply's id="comment-reply-1" node.
      const timelineWithResolvedThread: TimelineEntry[] = [
        ...mockTimeline,
        {
          type: "comment",
          id: "comment-3",
          actor_type: "member",
          actor_id: "user-1",
          content: "Resolved root",
          parent_id: null,
          created_at: "2026-01-18T00:00:00Z",
          updated_at: "2026-01-18T00:00:00Z",
          comment_type: "comment",
          resolved_at: "2026-01-19T00:00:00Z",
        } as TimelineEntry,
        {
          type: "comment",
          id: "reply-1",
          actor_type: "member",
          actor_id: "user-1",
          content: "Reply inside resolved thread",
          parent_id: "comment-3",
          created_at: "2026-01-18T01:00:00Z",
          updated_at: "2026-01-18T01:00:00Z",
          comment_type: "comment",
        } as TimelineEntry,
      ];
      mockApiObj.listTimeline.mockResolvedValue(timelineWithResolvedThread);

      const queryClient = createTestQueryClient();
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" highlightCommentId="reply-1" />
          </QueryClientProvider>
        </I18nProvider>,
      );

      // After expansion, the reply must appear in the DOM (inside the now
      // -unfolded CommentCard) and the deep-link effect must land on + highlight
      // it with the left accent bar while keeping the card surface untinted.
      await waitFor(() => {
        expect(
          document.getElementById("comment-reply-1"),
        ).not.toBeNull();
      });
      await waitFor(() => {
        const replyEl = document.getElementById("comment-reply-1");
        expect(replyEl).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
        expect(replyEl?.className).not.toContain("color-mix");
        const stickyHeader = replyEl?.querySelector("[data-comment-sticky-header]");
        expect(stickyHeader).toHaveClass("bg-card");
        expect(stickyHeader?.className).toContain("after:top-full");
      });
    });
  });

  it("keeps a reply resolved from the lower part of a tall thread in view (#12463)", async () => {
    const reply = (n: number) => ({
      type: "comment", id: `r${n}`, actor_type: "member", actor_id: "user-1",
      content: `Reply ${n}`, parent_id: "comment-1",
      created_at: `2026-01-16T0${n}:00:00Z`, updated_at: `2026-01-16T0${n}:00:00Z`, comment_type: "comment",
    } as TimelineEntry);
    mockApiObj.listTimeline.mockResolvedValue([...mockTimeline, reply(1), reply(2), reply(3)]);
    // The settle refetch must see the resolution, as the server would.
    mockApiObj.resolveComment.mockImplementationOnce(async () => {
      mockApiObj.listTimeline.mockResolvedValue([
        ...mockTimeline, reply(1), reply(2), { ...reply(3), resolved_at: "2026-01-17T00:00:00Z" },
      ]);
      return {};
    });
    // Its own issue id: the page saves its scroll offset per issue on unmount.
    renderIssueDetail("issue-resolve-anchor");
    await waitFor(() => expect(document.getElementById("comment-r3")).not.toBeNull());

    // Each earlier reply is 500px tall; once they fold behind the bar, Reply 3
    // moves up by 1000px in the content.
    const container = document.getElementById("comment-r3")!.closest<HTMLElement>("[data-tab-scroll-root]")!;
    const nativeRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this === container) return new DOMRect(0, 0, 400, 800);
      if (this.id === "comment-r3") {
        const folded = !document.getElementById("comment-r1");
        return new DOMRect(0, 5200 + (folded ? 0 : 1000) - container.scrollTop, 400, 300);
      }
      return nativeRect.call(this);
    });
    try {
      container.scrollTop = 5800; // Reply 3 sits 400px below the viewport top
      fireEvent.click(within(document.getElementById("comment-r3")!).getByRole("button", { name: "Comment actions" }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Resolve thread with comment" }));

      await waitFor(() => expect(document.getElementById("comment-r1")).toBeNull());
      expect(mockApiObj.resolveComment).toHaveBeenCalledWith("r3");
      // Still 400px below the viewport top, not 600px above it.
      expect(container.scrollTop).toBe(4800);
    } finally {
      rectSpy.mockRestore();
    }
  });

  it("marks a reply-resolved thread as resolved on the quick-jump rail", async () => {
    // A resolution on a REPLY leaves the thread expanded, so it flattens to a
    // plain `comment` item, not a `resolved-bar`. The rail must still read it
    // as resolved — proof the flag comes from deriveThreadResolution and not
    // from the fold state.
    mockApiObj.listTimeline.mockResolvedValue([
      ...mockTimeline,
      {
        type: "comment",
        id: "reply-1",
        actor_type: "member",
        actor_id: "user-1",
        content: "That fixed it",
        parent_id: "comment-1",
        created_at: "2026-01-18T00:00:00Z",
        updated_at: "2026-01-18T00:00:00Z",
        comment_type: "comment",
        resolved_at: "2026-01-19T00:00:00Z",
      } as TimelineEntry,
    ]);

    renderIssueDetail();

    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Started working on this (resolved)" }),
      ).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "I can help with this" })).toBeInTheDocument();
  });

  describe("quick-jump rail replies", () => {
    it.each(["reply", "run", "cancelled reply"] as const)("handles a cold virtualized %s jump", async (kind) => {
      const issueId = `cold-jump-${kind.replace(" ", "-")}`;
      const root = { ...mockTimeline[0]!, resolved_at: "2026-01-18T00:00:00Z" };
      const replies = Array.from({ length: 32 }, (_, index) => ({
        ...root, resolved_at: null, id: `${issueId}-reply-${index}`, parent_id: root.id,
        content: `Cold reply ${index}`, created_at: new Date(Date.UTC(2026, 0, 17, 0, index)).toISOString(),
      }));
      const reply = replies[30]!;
      const task: AgentTask = {
        id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: issueId,
        status: "running", priority: 0, created_at: reply.created_at,
        started_at: reply.created_at, dispatched_at: null, completed_at: null, result: null, error: null,
        trigger_comment_id: reply.id, delivered_comment_ids: [reply.id],
      };
      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, id: issueId });
      mockApiObj.listTimeline.mockResolvedValue([root, ...replies]);
      mockApiObj.listTasksByIssue.mockResolvedValue(kind === "run" ? [task] : []);
      useResolvedExpandStore.getState().setExpanded(issueId, root.id, true);

      const anchorId = `comment-${kind === "run" ? task.id : reply.id}`;
      let mountAnchor: (() => void) | undefined;
      vi.stubGlobal("IntersectionObserver", class {
        constructor(private callback: IntersectionObserverCallback) {}
        observe(node: Element) {
          if (node.id === anchorId) {
            mountAnchor = () => this.callback([{ isIntersecting: true } as IntersectionObserverEntry], this as unknown as IntersectionObserver);
          }
        }
        disconnect() {}
      });
      const rowTop = 100;
      const headerHeight = 36;
      let anchorTop = 9_800;
      const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        const scroller = this.closest<HTMLElement>("[data-tab-scroll-root]");
        if (this === scroller) return new DOMRect(0, 0, 700, 200);
        if (this.id === anchorId && scroller) return new DOMRect(0, anchorTop - scroller.scrollTop, 700, 320);
        if (this.hasAttribute("data-item-index") && scroller) return new DOMRect(0, rowTop - scroller.scrollTop, 700, 10_500);
        return new DOMRect();
      });
      const waitForFrames = () => act(async () => {
        for (let frame = 0; frame < 4; frame++) {
          await new Promise(requestAnimationFrame);
        }
      });
      try {
        const { container } = renderIssueDetail(issueId);
        await waitFor(() => expect(mountAnchor).toBeDefined());
        const anchor = document.getElementById(anchorId)!;
        const scroller = anchor.closest<HTMLElement>("[data-tab-scroll-root]")!;
        const stickyBar = container.querySelector("[data-thread-sticky-bar]")!;
        Object.defineProperty(stickyBar, "offsetHeight", { value: headerHeight });
        expect(anchor).toHaveAttribute("data-virtual-thread-mounted", "false");

        if (kind === "run") {
          fireEvent.click(screen.getByRole("button", { name: "Claude Agent is working" }));
          fireEvent.click(await screen.findByRole("button", { name: /Go to run/ }));
        } else {
          const rail = screen.getByRole("navigation", { name: "Quick navigation" });
          act(() => within(rail).getByRole("button", { name: "Started working on this (resolved)" }).focus());
          fireEvent.click(within(rail.closest<HTMLElement>("[data-thread-minimap]")!).getByRole("button", { name: "Show 32 replies" }), { detail: 0 });
          fireEvent.click(within(rail).getByRole("button", { name: /: Cold reply 30$/ }));
        }
        await waitFor(() => expect(scroller.scrollTop).toBe(anchorTop - headerHeight - 16));
        // Keep the placeholder around long enough that matching its position
        // for a couple of frames cannot count as a successful landing.
        await waitForFrames();
        if (kind === "cancelled reply") {
          fireEvent.wheel(scroller, { deltaY: -120 });
          scroller.scrollTop = 40;
          await waitForFrames();
          expect(scroller.scrollTop).toBe(40);
          return;
        }
        act(() => mountAnchor!());
        // A preceding reply resizes as the target mounts. Virtuoso replays
        // its last requested offset from the thread root on that size change.
        anchorTop += 240;
        scroller.scrollTop = rowTop + scrollToIndexSpy.mock.lastCall![0].offset;
        await waitFor(() => expect(anchor.getBoundingClientRect().top).toBe(headerHeight + 16));
        await waitForFrames();
        expect(anchor).toHaveAttribute("data-virtual-thread-mounted", "true");
        expect(anchor.getBoundingClientRect().top).toBe(headerHeight + 16);
        expect(hasHighlightedComment(anchor)).toBe(true);
      } finally {
        rect.mockRestore();
        vi.unstubAllGlobals();
      }
    });

    it("unfolds a resolved thread and lands on the reply picked from the rail", async () => {
      mockApiObj.listTimeline.mockResolvedValue([
        ...mockTimeline,
        {
          type: "comment",
          id: "comment-3",
          actor_type: "member",
          actor_id: "user-1",
          content: "Resolved root",
          parent_id: null,
          created_at: "2026-01-18T00:00:00Z",
          updated_at: "2026-01-18T00:00:00Z",
          comment_type: "comment",
          resolved_at: "2026-01-19T00:00:00Z",
        } as TimelineEntry,
        {
          type: "comment",
          id: "reply-1",
          actor_type: "member",
          actor_id: "user-1",
          content: "Reply inside resolved thread",
          parent_id: "comment-3",
          created_at: "2026-01-18T01:00:00Z",
          updated_at: "2026-01-18T01:00:00Z",
          comment_type: "comment",
        } as TimelineEntry,
      ]);

      renderIssueDetail();

      const nav = await screen.findByRole("navigation", { name: "Quick navigation" });
      expect(document.getElementById("comment-reply-1")).toBeNull();
      expect(within(nav).queryByRole("button", { name: /: Reply inside resolved thread$/ })).toBeNull();
      act(() => within(nav).getByRole("button", { name: "Resolved root (resolved)" }).focus());
      fireEvent.click(
        within(nav.closest("[data-thread-minimap]")!).getByRole("button", { name: "Show 1 reply" }),
        { detail: 0 },
      );
      fireEvent.click(within(nav).getByRole("button", { name: /: Reply inside resolved thread$/ }));

      await waitFor(() => {
        expect(document.getElementById("comment-reply-1")).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
      });
      expect(useResolvedExpandStore.getState().expandedByIssue["issue-1"]?.has("comment-3")).toBe(true);
    });

    // "Show in comments" for a file shares the rail's path, so a file posted
    // in a reply is reachable whatever hides that reply (MUL-7649).
    it("reopens a collapsed thread when a file's reply is located from the overview", async () => {
      useCommentCollapseStore.setState({ collapsedByIssue: { "issue-1": ["comment-1"] } });
      const csv: Attachment = {
        id: "csv",
        workspace_id: "ws-1",
        issue_id: "issue-1",
        comment_id: "reply-2",
        chat_session_id: null,
        chat_message_id: null,
        uploader_type: "agent",
        uploader_id: "agent-1",
        filename: "latency.csv",
        url: "https://cdn.example.test/csv",
        download_url: "https://cdn.example.test/csv",
        markdown_url: "https://cdn.example.test/csv",
        content_type: "text/csv",
        size_bytes: 2048,
        created_at: "2026-01-16T01:00:00Z",
      };
      mockApiObj.listTimeline.mockResolvedValue([
        ...mockTimeline,
        {
          type: "comment",
          id: "reply-2",
          actor_type: "member",
          actor_id: "user-1",
          content: "Latency numbers attached",
          parent_id: "comment-1",
          created_at: "2026-01-16T01:00:00Z",
          updated_at: "2026-01-16T01:00:00Z",
          comment_type: "comment",
          attachments: [csv],
        } as TimelineEntry,
      ]);

      renderIssueDetail();

      fireEvent.click(await screen.findByRole("button", { name: "View 1 deliverable" }));
      const overview = await screen.findByRole("dialog", { name: /deliverables$/ });
      expect(document.getElementById("comment-reply-2")).toBeNull();
      fireEvent.click(within(overview).getByRole("button", { name: "Show in comments" }));

      await waitFor(() => {
        expect(document.getElementById("comment-reply-2")).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
      });
      expect(useCommentCollapseStore.getState().isCollapsed("issue-1", "comment-1")).toBe(false);
    });

    it("unfolds a resolved thread when a file on its root is located from the overview", async () => {
      const pdf: Attachment = {
        id: "pdf",
        workspace_id: "ws-1",
        issue_id: "issue-1",
        comment_id: "comment-3",
        chat_session_id: null,
        chat_message_id: null,
        uploader_type: "member",
        uploader_id: "user-1",
        filename: "spec.pdf",
        url: "https://cdn.example.test/pdf",
        download_url: "https://cdn.example.test/pdf",
        markdown_url: "https://cdn.example.test/pdf",
        content_type: "application/pdf",
        size_bytes: 2048,
        created_at: "2026-01-18T00:00:00Z",
      };
      mockApiObj.listTimeline.mockResolvedValue([
        ...mockTimeline,
        {
          type: "comment",
          id: "comment-3",
          actor_type: "member",
          actor_id: "user-1",
          content: "Spec attached",
          parent_id: null,
          created_at: "2026-01-18T00:00:00Z",
          updated_at: "2026-01-18T00:00:00Z",
          comment_type: "comment",
          resolved_at: "2026-01-19T00:00:00Z",
          attachments: [pdf],
        } as TimelineEntry,
      ]);

      renderIssueDetail();

      fireEvent.click(await screen.findByRole("button", { name: "View 1 deliverable" }));
      const overview = await screen.findByRole("dialog", { name: /deliverables$/ });
      fireEvent.click(within(overview).getByRole("button", { name: "Show in comments" }));

      await waitFor(() => {
        expect(useResolvedExpandStore.getState().expandedByIssue["issue-1"]?.has("comment-3")).toBe(true);
      });
      await waitFor(() => {
        expect(hasHighlightedComment(document.getElementById("comment-comment-3"))).toBe(true);
      });
    });

    it("reopens a thread the reader collapsed before landing on its reply", async () => {
      useCommentCollapseStore.setState({ collapsedByIssue: { "issue-1": ["comment-1"] } });
      mockApiObj.listTimeline.mockResolvedValue([
        ...mockTimeline,
        {
          type: "comment",
          id: "reply-2",
          actor_type: "member",
          actor_id: "user-1",
          content: "Pushed a fix",
          parent_id: "comment-1",
          created_at: "2026-01-16T01:00:00Z",
          updated_at: "2026-01-16T01:00:00Z",
          comment_type: "comment",
        } as TimelineEntry,
      ]);

      renderIssueDetail();

      const nav = await screen.findByRole("navigation", { name: "Quick navigation" });
      expect(document.getElementById("comment-reply-2")).toBeNull();
      fireEvent.click(within(nav).getByRole("button", { name: /: Pushed a fix$/ }));

      await waitFor(() => {
        expect(document.getElementById("comment-reply-2")).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
      });
      expect(useCommentCollapseStore.getState().isCollapsed("issue-1", "comment-1")).toBe(false);
    });
  });

  it("auto-folds middle agent handoffs while keeping root, human mentions, and settled tail visible, and supports bar/header toggles", async () => {
    const AGENT_A = "11111111-1111-4111-8111-111111111111";
    const AGENT_B = "22222222-2222-4222-8222-222222222222";
    const HUMAN_1 = "33333333-3333-4333-8333-333333333333";
    const root: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "root-dispatch",
      actor_type: "agent",
      actor_id: AGENT_A,
      parent_id: null,
      content: `[@Agent 2](mention://agent/${AGENT_B}) Start Phase 1 proposal.`,
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
    };
    const handoff1: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "handoff-1",
      actor_type: "agent",
      actor_id: AGENT_B,
      parent_id: root.id,
      content: `PR #101 ready. [@Agent 1](mention://agent/${AGENT_A}) please review.`,
      created_at: "2026-01-16T00:02:00Z",
      updated_at: "2026-01-16T00:02:00Z",
    };
    const handoff2: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "handoff-2",
      actor_type: "agent",
      actor_id: AGENT_A,
      parent_id: root.id,
      content: `Request changes on PR #101. [@Agent 2](mention://agent/${AGENT_B}) fix edge case.`,
      created_at: "2026-01-16T00:05:00Z",
      updated_at: "2026-01-16T00:05:00Z",
    };
    const midHumanMention: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "mid-human-mention",
      actor_type: "agent",
      actor_id: AGENT_B,
      parent_id: root.id,
      content: `Need product sign-off from [@User](mention://member/${HUMAN_1}) before continuing.`,
      created_at: "2026-01-16T00:08:00Z",
      updated_at: "2026-01-16T00:08:00Z",
    };
    const handoff3: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "handoff-3",
      actor_type: "agent",
      actor_id: AGENT_B,
      parent_id: root.id,
      content: `Updated fix pushed. [@Agent 1](mention://agent/${AGENT_A}) re-review.`,
      created_at: "2026-01-16T00:11:00Z",
      updated_at: "2026-01-16T00:11:00Z",
    };
    const settledTail: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "settled-tail",
      actor_type: "agent",
      actor_id: AGENT_A,
      parent_id: root.id,
      content: `LGTM — ready for merge [@User](mention://member/${HUMAN_1}).`,
      created_at: "2026-01-16T00:14:00Z",
      updated_at: "2026-01-16T00:14:00Z",
    };
    mockApiObj.listTimeline.mockResolvedValue([root, handoff1, handoff2, midHumanMention, handoff3, settledTail]);

    const { container } = renderIssueDetail();
    // Root, mid-turn @human anchor, and settled tail are visible by default.
    await screen.findByText(/Start Phase 1 proposal/);
    expect(screen.getByText(/Need product sign-off/)).toBeInTheDocument();
    expect(screen.getByText(/LGTM — ready for merge/)).toBeInTheDocument();
    // Intermediate agent handoffs are folded into 2 bars (split by midHumanMention).
    expect(screen.queryByText(/PR #101 ready/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Request changes on PR #101/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Updated fix pushed/)).not.toBeInTheDocument();
    const foldBars = container.querySelectorAll<HTMLButtonElement>("[data-handoff-fold-bar] button");
    expect(foldBars).toHaveLength(2);

    // Header toggle shows total folded handoff count (3) and expands all in one click.
    const headerToggle = container.querySelector<HTMLButtonElement>("[data-handoff-toggle-all]");
    expect(headerToggle).not.toBeNull();
    expect(headerToggle!.textContent).toContain("3");
    fireEvent.click(headerToggle!);

    await screen.findByText(/PR #101 ready/);
    expect(screen.getByText(/Request changes on PR #101/)).toBeInTheDocument();
    expect(screen.getByText(/Updated fix pushed/)).toBeInTheDocument();
    expect(container.querySelectorAll("[data-handoff-collapse-bar]")).toHaveLength(2);

    // Clicking header toggle again re-folds all handoffs.
    fireEvent.click(container.querySelector<HTMLButtonElement>("[data-handoff-toggle-all]")!);
    await waitFor(() => {
      expect(screen.queryByText(/PR #101 ready/)).not.toBeInTheDocument();
      expect(screen.queryByText(/Updated fix pushed/)).not.toBeInTheDocument();
    });
  });

  it("auto-expands a folded handoff group when deep-linked via highlightCommentId", async () => {
    const AGENT_A = "11111111-1111-4111-8111-111111111111";
    const AGENT_B = "22222222-2222-4222-8222-222222222222";
    const root: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "root-dl",
      actor_type: "agent",
      actor_id: AGENT_A,
      parent_id: null,
      content: `[@Agent 2](mention://agent/${AGENT_B}) Start work.`,
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
    };
    const foldedTarget: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "folded-target",
      actor_type: "agent",
      actor_id: AGENT_B,
      parent_id: root.id,
      content: `Deep linked handoff payload [@Agent 1](mention://agent/${AGENT_A}).`,
      created_at: "2026-01-16T00:03:00Z",
      updated_at: "2026-01-16T00:03:00Z",
    };
    const tail: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "tail-dl",
      actor_type: "agent",
      actor_id: AGENT_A,
      parent_id: root.id,
      content: "Final wrap-up.",
      created_at: "2026-01-16T00:06:00Z",
      updated_at: "2026-01-16T00:06:00Z",
    };
    mockApiObj.listTimeline.mockResolvedValue([root, foldedTarget, tail]);

    renderIssueDetailWithHighlight(foldedTarget.id);
    await screen.findByText(/Deep linked handoff payload/);
  });

  it("deep-linking to the 2nd of 3 consecutive handoffs keeps one collapse bar instead of splitting the group", async () => {
    const AGENT_A = "11111111-1111-4111-8111-111111111111";
    const AGENT_B = "22222222-2222-4222-8222-222222222222";
    const root: TimelineEntry = {
      ...mockTimeline[0]!,
      id: "root-three",
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
    };
    const h1: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "h-1",
      parent_id: root.id,
      actor_id: AGENT_A,
      handoff_foldable: true,
      content: "First handoff step",
      created_at: "2026-01-16T00:01:00Z",
      updated_at: "2026-01-16T00:01:00Z",
    };
    const h2: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "h-2",
      parent_id: root.id,
      actor_id: AGENT_B,
      handoff_foldable: true,
      content: "Second handoff target",
      created_at: "2026-01-16T00:02:00Z",
      updated_at: "2026-01-16T00:02:00Z",
    };
    const h3: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "h-3",
      parent_id: root.id,
      actor_id: AGENT_A,
      handoff_foldable: true,
      content: "Third handoff step",
      created_at: "2026-01-16T00:03:00Z",
      updated_at: "2026-01-16T00:03:00Z",
    };
    const tail: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "h-tail",
      parent_id: root.id,
      actor_id: AGENT_B,
      handoff_foldable: false,
      content: "Final summary",
      created_at: "2026-01-16T00:04:00Z",
      updated_at: "2026-01-16T00:04:00Z",
    };
    mockApiObj.listTimeline.mockResolvedValue([root, h1, h2, h3, tail]);

    const { container } = renderIssueDetailWithHighlight(h2.id);
    await screen.findByText(/Second handoff target/);
    expect(screen.getByText(/First handoff step/)).toBeInTheDocument();
    expect(screen.getByText(/Third handoff step/)).toBeInTheDocument();
    expect(container.querySelectorAll("[data-handoff-collapse-bar]")).toHaveLength(1);
  });

  it("keeps top-level dispatch visible when its downstream agent run is active or failed without a text reply", async () => {
    const AGENT_A = "11111111-1111-4111-8111-111111111111";
    const AGENT_B = "22222222-2222-4222-8222-222222222222";
    const AGENT_C = "33333333-3333-4333-8333-333333333333";
    const humanRoot: TimelineEntry = {
      ...mockTimeline[0]!,
      id: "top-human",
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
    };
    const dispatchTop: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "top-dispatch",
      parent_id: null,
      actor_id: AGENT_A,
      handoff_foldable: true,
      content: `[@Agent C](mention://agent/${AGENT_C}) run integration checks`,
      created_at: "2026-01-16T00:01:00Z",
      updated_at: "2026-01-16T00:01:00Z",
    };
    const laterReport: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "top-later-report",
      parent_id: null,
      actor_id: AGENT_B,
      handoff_foldable: false,
      content: "Independent top-level report",
      created_at: "2026-01-16T00:02:00Z",
      updated_at: "2026-01-16T00:02:00Z",
    };
    const activeRunC: AgentTask = {
      id: "ba2e8d1c-7f9b-4e2a-9c1d-123456789ac1",
      agent_id: AGENT_C,
      runtime_id: "runtime-1",
      issue_id: "issue-1",
      status: "running",
      priority: 0,
      created_at: "2026-01-16T00:01:05Z",
      started_at: "2026-01-16T00:01:06Z",
      dispatched_at: "2026-01-16T00:01:05Z",
      completed_at: null,
      result: null,
      error: null,
      trigger_comment_id: dispatchTop.id,
    };
    mockApiObj.listTimeline.mockResolvedValue([humanRoot, dispatchTop, laterReport]);
    mockApiObj.listTasksByIssue.mockResolvedValue([activeRunC]);

    const { container } = renderIssueDetail();
    await screen.findByText(/run integration checks/);
    await waitFor(() => {
      expect(container.querySelector(`[data-run-id="${activeRunC.id}"]`)).not.toBeNull();
    });
    expect(container.querySelector("[data-top-level-handoff-fold]")).toBeNull();
  });

  it("keeps neighboring expanded handoffs open and matches exact hidden count after unpinning a middle comment", async () => {
    const AGENT_A = "11111111-1111-4111-8111-111111111111";
    const AGENT_B = "22222222-2222-4222-8222-222222222222";
    const root: TimelineEntry = {
      ...mockTimeline[0]!,
      id: "root-unpin",
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
    };
    const h1: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "u-1",
      parent_id: root.id,
      actor_id: AGENT_A,
      handoff_foldable: true,
      content: "Left handoff visible",
      created_at: "2026-01-16T00:01:00Z",
      updated_at: "2026-01-16T00:01:00Z",
    };
    const h2Pinned: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "u-2",
      parent_id: root.id,
      actor_id: AGENT_B,
      handoff_foldable: true,
      pinned_at: "2026-01-16T00:02:00Z",
      content: "Middle pinned handoff",
      created_at: "2026-01-16T00:02:00Z",
      updated_at: "2026-01-16T00:02:00Z",
    };
    const h3: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "u-3",
      parent_id: root.id,
      actor_id: AGENT_A,
      handoff_foldable: true,
      content: "Right handoff visible",
      created_at: "2026-01-16T00:03:00Z",
      updated_at: "2026-01-16T00:03:00Z",
    };
    const tail: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "u-tail",
      parent_id: root.id,
      actor_id: AGENT_B,
      handoff_foldable: false,
      content: "Done",
      created_at: "2026-01-16T00:04:00Z",
      updated_at: "2026-01-16T00:04:00Z",
    };
    mockApiObj.listTimeline.mockResolvedValue([root, h1, h2Pinned, h3, tail]);

    const { container, queryClient } = renderIssueDetail();
    await screen.findAllByText(/Middle pinned handoff/);
    const foldBars = container.querySelectorAll<HTMLButtonElement>("[data-handoff-fold-bar] button");
    expect(foldBars).toHaveLength(2);
    fireEvent.click(foldBars[0]!);
    fireEvent.click(foldBars[1]!);
    await screen.findByText(/Left handoff visible/);
    expect(screen.getByText(/Right handoff visible/)).toBeInTheDocument();

    // Unpin middle comment: left & right must STAY expanded, only middle folds (header count === 1).
    const updatedTimeline = [root, h1, { ...h2Pinned, pinned_at: null }, h3, tail];
    mockApiObj.listTimeline.mockResolvedValue(updatedTimeline);
    act(() => {
      queryClient.setQueryData(issueKeys.timeline("issue-1"), updatedTimeline);
    });

    await waitFor(() => {
      expect(screen.queryByText(/Middle pinned handoff/)).not.toBeInTheDocument();
    });
    expect(screen.getByText(/Left handoff visible/)).toBeInTheDocument();
    expect(screen.getByText(/Right handoff visible/)).toBeInTheDocument();
    expect(container.querySelectorAll("[data-handoff-fold-bar]")).toHaveLength(1);
    expect(container.querySelector("[data-handoff-toggle-all]")?.textContent).toContain("1");
  });

  it("shows top-level handoff collapse bar when expanded and expands folded handoffs inside a resolved thread from Activity", async () => {
    const AGENT_A = "11111111-1111-4111-8111-111111111111";
    const AGENT_B = "22222222-2222-4222-8222-222222222222";
    const firstHuman: TimelineEntry = {
      ...mockTimeline[0]!,
      id: "top-first",
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
    };
    const topHandoff: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "top-h1",
      parent_id: null,
      actor_id: AGENT_A,
      handoff_foldable: true,
      content: "Standalone top-level handoff body",
      created_at: "2026-01-16T00:01:00Z",
      updated_at: "2026-01-16T00:01:00Z",
    };
    const finalTop: TimelineEntry = {
      ...mockTimeline[1]!,
      id: "top-final",
      parent_id: null,
      actor_id: AGENT_B,
      handoff_foldable: false,
      content: "Top-level final report",
      created_at: "2026-01-16T00:02:00Z",
      updated_at: "2026-01-16T00:02:00Z",
    };
    mockApiObj.listTimeline.mockResolvedValue([firstHuman, topHandoff, finalTop]);

    const { container } = renderIssueDetail();
    await screen.findByText(/Top-level final report/);
    const topFold = container.querySelector<HTMLButtonElement>("[data-top-level-handoff-fold] button");
    expect(topFold).not.toBeNull();
    fireEvent.click(topFold!);

    await screen.findByText(/Standalone top-level handoff body/);
    const topCollapse = container.querySelector<HTMLButtonElement>("[data-top-level-handoff-collapse] button");
    expect(topCollapse).not.toBeNull();
    fireEvent.click(topCollapse!);
    await waitFor(() => {
      expect(screen.queryByText(/Standalone top-level handoff body/)).not.toBeInTheDocument();
    });
  });

  it("scrolls directly to the open question card inside a long root comment when clicking the dock pill", async () => {
    const longQuestion: TimelineEntry = {
      type: "comment",
      id: "q-long-root",
      actor_type: "agent",
      actor_id: "agent-1",
      actor_name: "Lambda",
      content: "Long proposal before question card",
      parent_id: null,
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
      comment_type: "comment",
      question: {
        text: Array.from({ length: 20 }, (_, i) => `Paragraph ${i + 1} of a long proposal.`).join("\n\n"),
        questions: [
          {
            id: "choice",
            type: "single",
            title: "Pick a direction",
            allow_other: true,
            options: [
              { id: "a", label: "Option A", recommended: true },
              { id: "b", label: "Option B" },
            ],
          },
        ],
      },
    };
    mockApiObj.listTimeline.mockResolvedValue([longQuestion]);

    const nativeRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.hasAttribute("data-tab-scroll-root")) {
        return new DOMRect(0, 0, 1280, 768);
      }
      if (this.hasAttribute("data-issue-composer")) {
        return new DOMRect(0, 677, 1280, 91);
      }
      if (this.hasAttribute("data-comment-sticky-header")) {
        return new DOMRect(0, 0, 760, 44);
      }
      if (this.getAttribute("data-open-question-id") === "q-long-root") {
        const scrollTop = this.closest<HTMLElement>("[data-tab-scroll-root]")?.scrollTop ?? 0;
        return new DOMRect(0, 1231 - scrollTop, 760, 219);
      }
      return nativeRect.call(this);
    });

    try {
      const { container } = renderIssueDetail("issue-question-long-root");
      await waitFor(() => {
        expect(container.querySelector('[data-open-question-id="q-long-root"]')).not.toBeNull();
      });

      const pill = await screen.findByTestId("issue-question-dock-pill");
      expect(pill.getAttribute("data-direction")).toBe("below");
      fireEvent.click(pill);

      // Aligns the question card itself directly below the 44px sticky header + 16px breathing room.
      const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      await waitFor(() => {
        expect(scroller.scrollTop).toBe(1171);
      });
    } finally {
      rectSpy.mockRestore();
    }
  });

  it("keeps the dock pill visible when an open question card is occluded by the sticky composer and jumps it into view", async () => {
    const occludedQuestion: TimelineEntry = {
      type: "comment",
      id: "q-occluded",
      actor_type: "agent",
      actor_id: "agent-1",
      actor_name: "Lambda",
      content: "Proposal whose card sits behind the sticky composer",
      parent_id: null,
      created_at: "2026-01-16T00:00:00Z",
      updated_at: "2026-01-16T00:00:00Z",
      comment_type: "comment",
      question: {
        text: "Context before occluded card.",
        questions: [
          {
            id: "choice",
            type: "single",
            title: "Approve?",
            allow_other: true,
            options: [
              { id: "a", label: "Yes", recommended: true },
              { id: "b", label: "No" },
            ],
          },
        ],
      },
    };
    mockApiObj.listTimeline.mockResolvedValue([occludedQuestion]);

    const nativeRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.hasAttribute("data-tab-scroll-root")) {
        return new DOMRect(0, 0, 1280, 768);
      }
      // Sticky composer starts at y=677; question card sits at y=707..914 (completely behind it).
      if (this.hasAttribute("data-issue-composer")) {
        return new DOMRect(0, 677, 1280, 91);
      }
      if (this.hasAttribute("data-comment-sticky-header")) {
        return new DOMRect(0, 0, 760, 44);
      }
      if (this.getAttribute("data-open-question-id") === "q-occluded") {
        const scrollTop = this.closest<HTMLElement>("[data-tab-scroll-root]")?.scrollTop ?? 0;
        return new DOMRect(0, 707 - scrollTop, 760, 207);
      }
      return nativeRect.call(this);
    });

    try {
      const { container } = renderIssueDetail("issue-question-occluded");
      const pill = await screen.findByTestId("issue-question-dock-pill");
      expect(pill.getAttribute("data-direction")).toBe("below");
      fireEvent.click(pill);

      const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      await waitFor(() => {
        expect(scroller.scrollTop).toBe(647);
      });
    } finally {
      rectSpy.mockRestore();
    }
  });

  it("expands a collapsed thread and aligns directly to a nested reply question card when clicking the dock pill", async () => {
    useCommentCollapseStore.setState({ collapsedByIssue: { "issue-question-nested": ["comment-1"] } });
    const nestedQuestion: TimelineEntry = {
      type: "comment",
      id: "q-nested",
      actor_type: "agent",
      actor_id: "agent-1",
      actor_name: "Lambda",
      content: "Nested reply question",
      parent_id: "comment-1",
      created_at: "2026-01-16T01:00:00Z",
      updated_at: "2026-01-16T01:00:00Z",
      comment_type: "comment",
      question: {
        text: "Long nested reply context before the card.",
        questions: [
          {
            id: "choice",
            type: "single",
            title: "Confirm nested choice",
            allow_other: true,
            options: [
              { id: "a", label: "Yes", recommended: true },
              { id: "b", label: "No" },
            ],
          },
        ],
      },
    };
    mockApiObj.listTimeline.mockResolvedValue([mockTimeline[0]!, nestedQuestion]);

    const nativeRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.hasAttribute("data-tab-scroll-root")) {
        return new DOMRect(0, 0, 1280, 768);
      }
      if (this.hasAttribute("data-issue-composer")) {
        return new DOMRect(0, 677, 1280, 91);
      }
      if (this.hasAttribute("data-comment-sticky-header")) {
        return new DOMRect(0, 0, 760, 44);
      }
      if (this.getAttribute("data-open-question-id") === "q-nested") {
        const scrollTop = this.closest<HTMLElement>("[data-tab-scroll-root]")?.scrollTop ?? 0;
        return new DOMRect(0, 960 - scrollTop, 760, 220);
      }
      return nativeRect.call(this);
    });

    try {
      const { container } = renderIssueDetail("issue-question-nested");
      const pill = await screen.findByTestId("issue-question-dock-pill");
      expect(container.querySelector('[data-open-question-id="q-nested"]')).toBeNull();

      fireEvent.click(pill);

      await waitFor(() => {
        expect(container.querySelector('[data-open-question-id="q-nested"]')).not.toBeNull();
      });
      expect(useCommentCollapseStore.getState().isCollapsed("issue-question-nested", "comment-1")).toBe(false);

      const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      await waitFor(() => {
        expect(scroller.scrollTop).toBe(900);
      });
    } finally {
      rectSpy.mockRestore();
    }
  });

  it.each(["root", "nested"] as const)(
    "keeps a %s open question card visible and hides the pill after switching from Activity and Virtuoso re-measures rows",
    async (kind) => {
    const activityEntry: TimelineEntry = {
      type: "activity",
      id: "act-1",
      actor_type: "member",
      actor_id: "user-1",
      action: "status_changed",
      details: { from: "todo", to: "in_progress" },
      created_at: "2026-01-16T00:00:00Z",
    };
    const rootStarter: TimelineEntry = {
      type: "comment",
      id: "thread-root",
      actor_type: "member",
      actor_id: "user-1",
      content: "Thread root before nested reply question",
      parent_id: null,
      created_at: "2026-01-16T00:00:30Z",
      updated_at: "2026-01-16T00:00:30Z",
      comment_type: "comment",
    };
    const longQuestion: TimelineEntry = {
      type: "comment",
      id: `q-from-activity-${kind}`,
      actor_type: "agent",
      actor_id: "agent-1",
      actor_name: "Lambda",
      content: "Long proposal before question card",
      parent_id: kind === "nested" ? rootStarter.id : null,
      created_at: "2026-01-16T00:01:00Z",
      updated_at: "2026-01-16T00:01:00Z",
      comment_type: "comment",
      question: {
        text: Array.from({ length: 20 }, (_, i) => `Paragraph ${i + 1} of a long proposal.`).join("\n\n"),
        questions: [
          {
            id: "choice",
            type: "single",
            title: "Pick a direction",
            allow_other: true,
            options: [
              { id: "a", label: "Option A", recommended: true },
              { id: "b", label: "Option B" },
            ],
          },
        ],
      },
    };
    const trailingComments: TimelineEntry[] = Array.from({ length: 12 }, (_, i) => ({
      type: "comment",
      id: `trailing-${i + 1}`,
      actor_type: "member",
      actor_id: "user-1",
      content: `Trailing comment ${i + 1}`,
      parent_id: null,
      created_at: new Date(Date.UTC(2026, 0, 16, 0, i + 2)).toISOString(),
      updated_at: new Date(Date.UTC(2026, 0, 16, 0, i + 2)).toISOString(),
      comment_type: "comment",
    }));
    mockApiObj.listTimeline.mockResolvedValue(
      kind === "nested"
        ? [activityEntry, rootStarter, longQuestion, ...trailingComments]
        : [activityEntry, longQuestion, ...trailingComments],
    );

    const rowTop = 450;
    const cardOffsetInRow = 1175;
    const observers = new Set<{ cb: IntersectionObserverCallback; targets: Set<Element> }>();
    const originalIO = globalThis.IntersectionObserver;
    class TrackingIO implements IntersectionObserver {
      readonly root: Element | Document | null;
      readonly rootMargin: string;
      readonly scrollMargin = "0px";
      readonly thresholds: ReadonlyArray<number> = [0];
      private record: { cb: IntersectionObserverCallback; targets: Set<Element> };
      constructor(cb: IntersectionObserverCallback, options?: IntersectionObserverInit) {
        this.root = options?.root ?? null;
        this.rootMargin = options?.rootMargin ?? "0px";
        this.record = { cb, targets: new Set() };
        observers.add(this.record);
      }
      observe(target: Element) { this.record.targets.add(target); }
      unobserve(target: Element) { this.record.targets.delete(target); }
      disconnect() { this.record.targets.clear(); observers.delete(this.record); }
      takeRecords(): IntersectionObserverEntry[] { return []; }
    }
    globalThis.IntersectionObserver = TrackingIO as unknown as typeof IntersectionObserver;

    const nativeRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.hasAttribute("data-tab-scroll-root")) {
        return new DOMRect(0, 56, 1280, 712);
      }
      if (this.hasAttribute("data-issue-composer")) {
        return new DOMRect(0, 677, 1280, 91);
      }
      if (this.hasAttribute("data-comment-sticky-header")) {
        return new DOMRect(0, 56, 760, 44);
      }
      if (this.hasAttribute("data-item-index") && this.querySelector(`[data-open-question-id="${longQuestion.id}"]`)) {
        const scrollTop = this.closest<HTMLElement>("[data-tab-scroll-root]")?.scrollTop ?? 0;
        return new DOMRect(0, 56 + rowTop - scrollTop, 760, 1500);
      }
      if (this.getAttribute("data-open-question-id") === longQuestion.id) {
        const scrollTop = this.closest<HTMLElement>("[data-tab-scroll-root]")?.scrollTop ?? 0;
        return new DOMRect(0, 56 + rowTop + cardOffsetInRow - scrollTop, 760, 207);
      }
      return nativeRect.call(this);
    });

    try {
      const { container } = renderIssueDetail(`issue-question-from-activity-${kind}`);
      // Switch to Activity filter so the question comment unmounts.
      fireEvent.click(await screen.findByRole("tab", { name: /^Activity/ }));
      await waitFor(() => {
        expect(container.querySelector(`[data-open-question-id="${longQuestion.id}"]`)).toBeNull();
      });

      const pill = await screen.findByTestId("issue-question-dock-pill");
      scrollToIndexSpy.mockClear();
      fireEvent.click(pill);

      const card = await waitFor(() => {
        const el = container.querySelector<HTMLElement>(`[data-open-question-id="${longQuestion.id}"]`);
        expect(el).not.toBeNull();
        return el!;
      });

      // Wait for scrollToTimelineComment to sync the card's intra-row offset to Virtuoso.
      await waitFor(() => {
        expect(scrollToIndexSpy).toHaveBeenCalledWith(
          expect.objectContaining({ align: "start", offset: 1115 }),
        );
      });
      const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      const lastCall = scrollToIndexSpy.mock.calls.at(-1)![0] as { offset?: number };

      // Simulate Virtuoso re-measuring the 12 trailing comments after landing and
      // replaying its last recorded scrollToIndex location.
      act(() => {
        scroller.scrollTop = rowTop + (lastCall.offset ?? 0);
        const cr = new DOMRect(0, 56, 1280, 621);
        const nr = card.getBoundingClientRect();
        const overlap = Math.max(0, Math.min(nr.bottom, cr.bottom) - Math.max(nr.top, cr.top));
        for (const rec of observers) {
          if (!rec.targets.has(card)) continue;
          rec.cb(
            [
              {
                target: card,
                isIntersecting: overlap > 0,
                intersectionRatio: overlap / nr.height,
                boundingClientRect: nr,
                intersectionRect: new DOMRect(0, Math.max(nr.top, cr.top), nr.width, overlap),
                rootBounds: cr,
                time: 0,
              } as IntersectionObserverEntry,
            ],
            {} as IntersectionObserver,
          );
        }
      });

      // Card remains framed below the sticky header and above the sticky composer, and pill is hidden.
      const cardRect = card.getBoundingClientRect();
      expect(cardRect.top).toBe(116);
      expect(cardRect.bottom).toBeLessThan(677);
      await waitFor(() => {
        expect(screen.queryByTestId("issue-question-dock-pill")).toBeNull();
      });
    } finally {
      rectSpy.mockRestore();
      globalThis.IntersectionObserver = originalIO;
    }
  });

  it("lands on an app request once the timeline above it is in, and again only when asked", async () => {
    const request = {
      id: "request-1", kind: "connect", status: "pending", agent_id: "agent-1", issue_id: "issue-1",
      chat_session_id: null, approver_user_id: "user-1", account_scope: "personal", toolkit_slug: "notion",
      tool_slug: "", action_class: "read", summary: "Needs Notion", error: null, reason: null, redacted: false,
      expires_at: "2099-01-01T00:00:00Z", decided_by: null, decided_at: null, created_at: "2026-01-01T00:00:00Z",
    };
    Object.assign(mockApiObj, { listAppRequests: vi.fn().mockResolvedValue({ requests: [request] }) });
    configStore.getState().setFeatureFlags({ [COMPOSIO_MCP_APPS_FLAG]: true });
    let resolveTimeline: (entries: TimelineEntry[]) => void = () => {};
    mockApiObj.listTimeline.mockReturnValue(new Promise((resolve) => { resolveTimeline = resolve; }));

    const nativeRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.hasAttribute("data-tab-scroll-root")) return new DOMRect(0, 0, 1280, 768);
      if (this.hasAttribute("data-app-request")) {
        const scrollTop = this.closest<HTMLElement>("[data-tab-scroll-root]")?.scrollTop ?? 0;
        return new DOMRect(0, 2016 - scrollTop, 760, 130);
      }
      return nativeRect.call(this);
    });
    try {
      const queryClient = createTestQueryClient();
      const page = (token: number) => (
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" highlightAppRequestId="request-1" highlightRequestToken={token} />
          </QueryClientProvider>
        </I18nProvider>
      );
      const { container, rerender } = render(page(0));
      await waitFor(() => expect(container.querySelector('[data-app-request="request-1"]')).not.toBeNull());
      const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      expect(scroller.scrollTop).toBe(0);

      await act(async () => resolveTimeline(mockTimeline));
      await waitFor(() => expect(scroller.scrollTop).toBeGreaterThan(1900));

      // The reader moves away; a new comment must not pull them back.
      fireEvent.wheel(scroller);
      scroller.scrollTop = 100;
      act(() => {
        queryClient.setQueryData(issueKeys.timeline("issue-1"), [
          ...mockTimeline,
          { ...mockTimeline[0]!, id: "comment-late", content: "Arrived while reading" },
        ]);
      });
      await screen.findByText("Arrived while reading");
      expect(scroller.scrollTop).toBe(100);

      rerender(page(1));
      await waitFor(() => expect(scroller.scrollTop).toBeGreaterThan(1900));
    } finally {
      rectSpy.mockRestore();
      configStore.getState().setFeatureFlags({});
    }
  });
});
