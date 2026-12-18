import {
  TEST_RESOURCES,
  contentEditorMounts,
  mockApiObj,
  scrollIntoViewIndexSpy,
  mockVirtualWindow,
  mockIssue,
  mockTimeline,
  createTestQueryClient,
  renderIssueDetail,
  renderIssueDetailWithHighlight,
  highlightedCommentBackgroundClass,
  hasHighlightedCommentBackground,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail } from "./issue-detail";
import { ScrollRestorationProvider, type ScrollRestorationAdapter } from "../../platform";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import type { AgentTask, Attachment, Issue, TimelineEntry } from "@multica/core/types";
import { issueKeys } from "@multica/core/issues/queries";
import { I18nProvider } from "@multica/core/i18n/react";
import { useResolvedExpandStore } from "@multica/core/issues/stores/resolved-expand-store";
import { useCommentCollapseStore } from "@multica/core/issues/stores";

describe("IssueDetail (comment navigation)", () => {
  beforeEach(() => {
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
      await waitFor(() => expect(hasHighlightedCommentBackground(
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
      const landedBeforeGrouping = hasHighlightedCommentBackground(document.getElementById("comment-comment-2"));
      await act(async () => { finishTasks([]); });
      await waitFor(() => expect(hasHighlightedCommentBackground(document.getElementById("comment-comment-2"))).toBe(true));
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
        expect(hasHighlightedCommentBackground(document.getElementById("comment-comment-2"))).toBe(false);
      });

      // MUL-9492: a Work panel click on another page cannot clear the issue
      // route's record before it navigates there.
      it("lands a pending request anyway and reports it", async () => {
        const onHighlightLanded = vi.fn();
        renderOverLandedRoute({ highlightRequestToken: 3, highlightRequestPending: true, onHighlightLanded });
        await waitFor(() => expect(hasHighlightedCommentBackground(document.getElementById("comment-comment-2"))).toBe(true));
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
        await waitFor(() => expect(hasHighlightedCommentBackground(document.getElementById("comment-comment-2"))).toBe(true));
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
        await waitFor(() => expect(hasHighlightedCommentBackground(document.getElementById("comment-comment-2"))).toBe(true));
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
        .toHaveClass(highlightedCommentBackgroundClass));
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
      await waitFor(() => expect(document.getElementById(`comment-${target.id}`)).toHaveClass(highlightedCommentBackgroundClass));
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
        hasHighlightedCommentBackground(document.getElementById(`comment-${previous.id}`)),
      ).toBe(true));
      // The tombstone itself never renders, so nothing waits on its anchor.
      expect(document.getElementById(`comment-${target.id}`)).toBeNull();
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
          hasHighlightedCommentBackground(document.getElementById("comment-comment-2")),
        ).toBe(true);
      });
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
          hasHighlightedCommentBackground(document.getElementById("comment-comment-root")),
        ).toBe(true);
      });

      const reply = document.getElementById("comment-reply-under-root");
      expect(reply).not.toBeNull();
      expect(hasHighlightedCommentBackground(reply)).toBe(false);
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
        expect(hasHighlightedCommentBackground(document.getElementById(`comment-${taskId}`))).toBe(true);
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
        expect(hasHighlightedCommentBackground(document.getElementById(`comment-${taskId}`))).toBe(true);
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
      expect(hasHighlightedCommentBackground(document)).toBe(false);

      resolveIssue(mockIssue);

      await waitFor(() => {
        expect(
          document.getElementById("comment-comment-2"),
        ).not.toBeNull();
      });
      await waitFor(() => {
        expect(
          hasHighlightedCommentBackground(document.getElementById("comment-comment-2")),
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
            hasHighlightedCommentBackground(document.getElementById("comment-comment-2")),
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
        hasHighlightedCommentBackground(document.getElementById("comment-comment-2")),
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
        hasHighlightedCommentBackground(document.getElementById("comment-comment-2")),
      ).toBe(true));
      expect(await screen.findByTestId("comment-composer-shell")).toBeInTheDocument();
    });

    it("lets the composer in at once when an Inbox landing names no comment", async () => {
      const queryClient = createTestQueryClient();
      queryClient.setQueryData(issueKeys.detail("ws-1", "issue-1"), mockIssue);
      queryClient.setQueryData(issueKeys.timeline("issue-1"), mockTimeline);
      queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" highlightRequestPending />
          </QueryClientProvider>
        </I18nProvider>,
      );
      // Within a frame, well before the hold's upper bound.
      expect(await screen.findByTestId("comment-composer-shell", {}, { timeout: 200 })).toBeInTheDocument();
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
      // it. The reply highlight renders as a computed bg tint on its row (see
      // CommentCard's reply branch), so assert the row carries the brand tint.
      await waitFor(() => {
        expect(
          document.getElementById("comment-reply-1"),
        ).not.toBeNull();
      });
      await waitFor(() => {
        expect(
          document.getElementById("comment-reply-1")?.className,
        ).toContain("bg-[color-mix(in_srgb,var(--card)_95%,var(--brand)_5%)]");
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
    const highlightTint = "bg-[color-mix(in_srgb,var(--card)_95%,var(--brand)_5%)]";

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
        expect(document.getElementById("comment-reply-1")?.className).toContain(highlightTint);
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
        expect(document.getElementById("comment-reply-2")?.className).toContain(highlightTint);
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
        expect(hasHighlightedCommentBackground(document.getElementById("comment-comment-3"))).toBe(true);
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
        expect(document.getElementById("comment-reply-2")?.className).toContain(highlightTint);
      });
      expect(useCommentCollapseStore.getState().isCollapsed("issue-1", "comment-1")).toBe(false);
    });
  });

});
