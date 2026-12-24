import {
  TEST_RESOURCES,
  mockViewport,
  readonlyContentRenders,
  mockApiObj,
  scrollIntoViewSpy,
  scrollToIndexSpy,
  mockIssue,
  mockTimeline,
  createTestQueryClient,
  renderIssueDetail,
  renderIssueDetailWithStatusCatalog,
  renderIssueDetailWithHighlight,
  COMMENT_HIGHLIGHTED_ATTR,
  hasHighlightedComment,
  threadRow,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail } from "./issue-detail";
import { InboxArchiveButton, InboxOpenBar } from "../../inbox/components/inbox-bar";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import type { AgentTask, InboxItem, IssueStatusEntry, TimelineEntry } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enInbox from "../../locales/en/inbox.json";
import enIssues from "../../locales/en/issues.json";
import { issueKeys } from "@multica/core/issues/queries";
import { I18nProvider } from "@multica/core/i18n/react";
import { ApiError } from "@multica/core/api/client";
import { useResolvedExpandStore } from "@multica/core/issues/stores/resolved-expand-store";
import { useCommentCollapseStore, useCommentComposerStore } from "@multica/core/issues/stores";
import { useAppearanceStore } from "@multica/core/appearance";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";

describe("IssueDetail (inbox and activity)", () => {
  beforeEach(() => {
    resetIssueDetailTestState();
  });

  describe("Inbox bar", () => {
    const inboxItem: InboxItem = {
      id: "n-1",
      workspace_id: "ws-1",
      recipient_type: "member",
      recipient_id: "user-1",
      actor_type: "member",
      actor_id: "user-1",
      type: "new_comment",
      severity: "info",
      issue_id: "issue-1",
      title: "Implement authentication",
      body: "Ready for review.",
      issue_status: "in_progress",
      issue_priority: "none",
      read: true,
      archived: false,
      created_at: "2026-01-15T00:00:00Z",
      details: null,
    };
    function renderWithArchive(
      onArchive: () => void = () => {},
      {
        item = inboxItem as InboxItem | null,
        defaultSidebarOpen = false,
        menuItems,
      }: {
        item?: InboxItem | null;
        defaultSidebarOpen?: boolean;
        menuItems?: () => React.ReactNode;
      } = {},
    ) {
      const queryClient = createTestQueryClient();
      return render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail
              issueId="issue-1"
              defaultSidebarOpen={defaultSidebarOpen}
              inbox={{
                item: item ?? undefined,
                bar: () =>
                  item ? (
                    <InboxOpenBar>
                      <InboxArchiveButton onClick={onArchive} />
                    </InboxOpenBar>
                  ) : null,
                menuItems,
              }}
            />
          </QueryClientProvider>
        </I18nProvider>,
      );
    }

    /** Lays the title out at `bottom`, in a page whose top edge is at 48px. */
    function scrollTitleTo(container: HTMLElement, bottom: number) {
      const scrollEl = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      const titleEl = container.querySelector<HTMLElement>('[data-mc="issue-title"]')!.parentElement!;
      scrollEl.getBoundingClientRect = () => new DOMRect(0, 48, 900, 482);
      titleEl.getBoundingClientRect = () => new DOMRect(0, bottom - 72, 600, 72);
      fireEvent.scroll(scrollEl);
    }

    it("opens the issue page from the compact identifier link, revealing the title only once H1 leaves the viewport, with no Inbox crumb", async () => {
      const { container } = renderWithArchive();

      const openLink = await screen.findByRole("link", { name: enIssues.detail.open_issue_page });
      const header = container.querySelector("header")!;
      expect(openLink.closest("header")).toBe(header);
      expect(openLink).toHaveAttribute("href", "/test/issues/TES-1");
      expect(openLink).toHaveClass("overflow-hidden");
      expect(openLink).toHaveTextContent("TES-1");
      expect(openLink).not.toHaveTextContent("Implement authentication");
      expect(screen.queryByRole("button", { name: enIssues.detail.open_issue_page })).not.toBeInTheDocument();
      expect(container.querySelector('header a[href="/test/inbox"]')).toBeNull();

      // A two-line title still 47px in view is not repeated in the header.
      scrollTitleTo(container, 95);
      expect(openLink).not.toHaveTextContent("Implement authentication");

      scrollTitleTo(container, 46);
      await waitFor(() => expect(openLink).toHaveTextContent("Implement authentication"));

      scrollTitleTo(container, 120);
      await waitFor(() => expect(openLink).not.toHaveTextContent("Implement authentication"));
    });

    it("leaves the issue page without either", async () => {
      renderIssueDetail();

      await screen.findByRole("button", { name: enCommon.more_actions });
      expect(screen.queryByRole("button", { name: enIssues.detail.open_issue_page })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: enInbox.context_menu.archive })).not.toBeInTheDocument();
    });

    it.each(["a closed sidebar", "a phone"])(
      "keeps status and assignee on the page with %s: under the title, then in the header",
      async (where) => {
        mockViewport.isMobile = where === "a phone";
        const { container } = renderIssueDetail();
        const toggle = await screen.findByRole("button", { name: enIssues.detail.sidebar_tooltip });
        const inline = () => container.querySelector<HTMLElement>('[data-testid="issue-inline-meta"]');
        const inHeader = () => container.querySelector<HTMLElement>('header [data-testid="issue-header-actions"]');
        if (!mockViewport.isMobile) {
          expect(inline()).toBeNull();
          fireEvent.click(toggle);
        }
        await waitFor(() => expect(inline()).not.toBeNull());
        expect(inline()!.closest("header")).toBeNull();
        expect(within(inline()!).getByText(enIssues.status.in_progress)).toBeInTheDocument();
        expect(inHeader()).toBeNull();

        scrollTitleTo(container, 40);
        await waitFor(() => expect(inHeader()).not.toBeNull());
        expect(within(inHeader()!).getByText(enIssues.status.in_progress)).toBeInTheDocument();

        scrollTitleTo(container, 120);
        await waitFor(() => expect(inHeader()).toBeNull());
      },
    );

    it("leaves status and assignee to the sidebar while it is open", async () => {
      const { container } = renderIssueDetail();
      await screen.findByRole("button", { name: enIssues.detail.sidebar_tooltip });
      scrollTitleTo(container, 40);
      await waitFor(() => expect(screen.getByRole("link", { name: /TES-1\s*Implement authentication/ })).toBeInTheDocument());
      expect(container.querySelector('[data-testid="issue-inline-meta"]')).toBeNull();
      expect(container.querySelector('[data-testid="issue-header-actions"]')).toBeNull();
    });

    it("leaves a phone's Inbox header to the notification: status and assignee stay under the title", async () => {
      mockViewport.isMobile = true;
      const { container } = renderWithArchive();
      const archive = await screen.findByRole("button", { name: enInbox.context_menu.archive });
      await waitFor(() => expect(container.querySelector('[data-testid="issue-inline-meta"]')).not.toBeNull());
      scrollTitleTo(container, 40);
      await waitFor(() => expect(within(container.querySelector("header")!).getByText("Implement authentication")).toBeInTheDocument());
      expect(archive).toBeInTheDocument();
      expect(container.querySelector('[data-testid="issue-header-actions"]')).toBeNull();
    });

    it("keeps Inbox triage actions in the header and places status and assignee inline below the title", async () => {
      const { container } = renderWithArchive();

      const archive = await screen.findByRole("button", { name: enInbox.context_menu.archive });
      const header = container.querySelector("header")!;
      expect(archive.closest("header")).toBe(header);
      const bar = archive.closest<HTMLElement>("[data-inbox-bar]")!;
      expect(bar.closest("[data-composer-dock]")).toBeNull();
      expect(within(bar).queryByText(enInbox.labels.commented)).toBeNull();

      expect(container.querySelector('[data-testid="issue-header-actions"]')).toBeNull();
      const inlineMeta = container.querySelector<HTMLElement>('[data-testid="issue-inline-meta"]')!;
      expect(inlineMeta).not.toBeNull();
      expect(inlineMeta.closest("header")).toBeNull();
      expect(within(inlineMeta).getByText(enIssues.status.in_progress)).toBeInTheDocument();
      const titleEl = container.querySelector<HTMLElement>('[data-mc="issue-title"]')!;
      expect(titleEl.compareDocumentPosition(inlineMeta) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Mark as done" })).not.toBeInTheDocument();
    });

    it("omits duplicate inline metadata while the properties sidebar is open, keeping Inbox actions in the header", async () => {
      const { container } = renderWithArchive(() => {}, { defaultSidebarOpen: true });

      const archive = await screen.findByRole("button", { name: enInbox.context_menu.archive });
      expect(archive.closest("header")).not.toBeNull();
      expect(container.querySelector('[data-testid="issue-inline-meta"]')).toBeNull();

      fireEvent.click(screen.getByRole("button", { name: enIssues.detail.sidebar_tooltip }));
      await waitFor(() => expect(container.querySelector('[data-testid="issue-inline-meta"]')).not.toBeNull());
    });

    it("prepends inbox menu items into the header's single More actions menu", async () => {
      renderWithArchive(() => {}, {
        menuItems: () => <div role="menuitem">Mark as unread</div>,
      });

      const moreButtons = await screen.findAllByRole("button", { name: enCommon.more_actions });
      expect(moreButtons).toHaveLength(1);
      fireEvent.click(moreButtons[0]!);
      expect(await screen.findByRole("menuitem", { name: "Mark as unread" })).toBeInTheDocument();
    });

    it("keeps normal composer spacing on mobile without reserving room for a floating inbox bar", async () => {
      mockViewport.isMobile = true;
      const { container } = renderWithArchive();

      const archive = await screen.findByRole("button", { name: enInbox.context_menu.archive });
      expect(archive.closest("header")).not.toBeNull();
      const composer = container.querySelector("[data-mc='comment-composer']")?.closest("[data-issue-composer]");
      expect(composer).toHaveClass("mt-4");
      expect(composer).not.toHaveClass("sticky");
      expect(container.querySelector("[data-composer-dock] [data-inbox-bar]")).toBeNull();
    });

    it("archives the notification without changing the issue's status", async () => {
      const onArchive = vi.fn();
      renderWithArchive(onArchive);

      fireEvent.click(await screen.findByRole("button", { name: enInbox.context_menu.archive }));
      expect(onArchive).toHaveBeenCalledTimes(1);
      expect(mockApiObj.updateIssue).not.toHaveBeenCalled();
    });

    it("shows no bar for a notification already archived", async () => {
      renderWithArchive(() => {}, { item: null });

      await screen.findByRole("button", { name: enCommon.more_actions });
      expect(screen.queryByRole("button", { name: enInbox.context_menu.archive })).not.toBeInTheDocument();
    });

    describe("advancing to the next notification", () => {
      const entering = (container: HTMLElement) => container.querySelector("[class*='animate-inbox-enter']");
      async function advance() {
        useInboxSelectionStore.getState().recordTransition("ws-1", "issue-1", "next");
        const view = renderWithArchive();
        await screen.findByRole("button", { name: enCommon.more_actions });
        await waitFor(() => expect(useInboxSelectionStore.getState().transitionByWorkspace["ws-1"]).toBeUndefined());
        return view;
      }
      afterEach(() => {
        useAppearanceStore.getState().reset();
        vi.unstubAllGlobals();
      });

      it("slides the issue in from the direction of travel", async () => {
        const { container } = await advance();
        expect(entering(container)).toHaveClass("animate-inbox-enter-next");
      });

      it("shows the issue at once with the Appearance Reduce motion switch", async () => {
        useAppearanceStore.getState().set({ reduceMotion: true });
        const { container } = await advance();
        expect(entering(container)).toBeNull();
      });

      it("shows the issue at once with the system reduced-motion setting", async () => {
        vi.stubGlobal("matchMedia", vi.fn((query: string) => ({
          matches: query === "(prefers-reduced-motion: reduce)",
          addEventListener: vi.fn(),
          removeEventListener: vi.fn(),
        })));
        const { container } = await advance();
        expect(entering(container)).toBeNull();
      });
    });

    it("keeps pinning in the more-actions menu rather than the header", async () => {
      mockApiObj.listPins.mockResolvedValue([
        {
          id: "pin-1",
          workspace_id: "ws-1",
          user_id: "user-1",
          item_type: "issue",
          item_id: "issue-1",
          position: 0,
          created_at: "2026-01-15T00:00:00Z",
        },
      ]);
      renderIssueDetail();

      fireEvent.click(await screen.findByRole("button", { name: enCommon.more_actions }));
      expect(
        await screen.findByRole("menuitem", { name: enIssues.actions.unpin_from_sidebar }),
      ).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: enIssues.actions.unpin_from_sidebar }),
      ).not.toBeInTheDocument();
    });
  });

  it("pins the comment composer to the scroll viewport on a wide screen", async () => {
    const { container } = renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    });

    // `bottom-0` is unique to the composer wrapper — the sticky affordances
    // inside the timeline (comment headers, resolve bars) all pin to `top-0`.
    expect(container.querySelector(".sticky.bottom-0")).not.toBeNull();
  });

  it("lets the composer ride the end of the timeline on mobile", async () => {
    // A pinned composer on a phone sits on the chat launcher's corner at every
    // scroll position, and the part it covers is its own send button.
    mockViewport.isMobile = true;

    const { container } = renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    });

    expect(container.querySelector(".sticky.bottom-0")).toBeNull();
  });

  it("reveals a newly posted top-level comment without double scrollToIndex jumps and preserves pending card DOM identity", async () => {
    let resolveCreate!: (value: unknown) => void;
    mockApiObj.createComment.mockImplementation(
      () => new Promise((resolve) => { resolveCreate = resolve; }),
    );
    const { container } = renderIssueDetail();

    await screen.findByText("Implement authentication");
    const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
    let currentScrollTop = 0;
    Object.defineProperty(scroller, "scrollTop", {
      get: () => currentScrollTop,
      set: (v: number) => { currentScrollTop = v; },
      configurable: true,
    });
    scroller.getBoundingClientRect = () => new DOMRect(0, 0, 800, 600);
    const composerWrap = container.querySelector<HTMLElement>("[data-issue-composer]")!;
    composerWrap.getBoundingClientRect = () => new DOMRect(0, 500, 800, 100);

    fireEvent.click(screen.getByTestId("comment-composer-shell"));
    const editor = await screen.findByPlaceholderText("Leave a comment...");
    fireEvent.change(editor, { target: { value: "A new update" } });
    const composer = editor.closest<HTMLElement>('[data-mc="comment-composer"]')!;
    fireEvent.click(within(composer).getByRole("button", { name: "Send" }));

    const pendingCard = await waitFor(() => {
      const card = container.querySelector<HTMLElement>('[data-mc="comment"][data-optimistic-status="pending"]');
      expect(card).not.toBeNull();
      return card!;
    });
    expect(within(pendingCard).getByTestId("pending-reply-placeholder")).toBeInTheDocument();
    // Mounted comment uses direct geometry rather than Virtuoso's double scrollToIndex.
    expect(scrollToIndexSpy).not.toHaveBeenCalled();
    expect(scrollIntoViewSpy).not.toHaveBeenCalled();

    // Server confirmation keeps the exact Card DOM node mounted (stable key)
    // and activates the real reply composer in place.
    await act(async () => {
      resolveCreate({
        id: "comment-new",
        issue_id: "issue-1",
        content: "A new update",
        author_type: "member",
        author_id: "user-1",
        parent_id: null,
        type: "comment",
        created_at: "2026-08-13T00:00:00Z",
        updated_at: "2026-08-13T00:00:00Z",
      });
    });

    await waitFor(() => {
      expect(container.querySelector("#comment-comment-new")).not.toBeNull();
    });
    const confirmedCard = container.querySelector<HTMLElement>('#comment-comment-new [data-mc="comment"]');
    expect(confirmedCard).toBe(pendingCard);
    expect(within(confirmedCard!).queryByTestId("pending-reply-placeholder")).toBeNull();
    expect(within(confirmedCard!).getByTestId("reply-composer-shell")).toBeInTheDocument();
    expect(scrollToIndexSpy).not.toHaveBeenCalled();
  });

  it("keeps the viewport still when posting a reply in an already-visible thread", async () => {
    mockApiObj.createComment.mockResolvedValue({
      id: "reply-new",
      issue_id: "issue-1",
      content: "Inline visible reply",
      author_type: "member",
      author_id: "user-1",
      parent_id: mockTimeline[0]!.id,
      type: "comment",
      created_at: "2026-08-13T00:00:00Z",
      updated_at: "2026-08-13T00:00:00Z",
    });
    const { container } = renderIssueDetail();

    await screen.findByText("Implement authentication");
    const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
    const composerWrap = container.querySelector<HTMLElement>("[data-issue-composer]")!;
    const rootCard = container.querySelector<HTMLElement>(`#comment-${mockTimeline[0]!.id}`)!;
    const origGetRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this === scroller) return new DOMRect(0, 0, 800, 700);
      if (this === composerWrap) return new DOMRect(0, 600, 800, 100);
      if (this === rootCard) return new DOMRect(0, 40, 700, 260);
      if (this.id.startsWith("comment-pending-") || this.id === "comment-reply-new") {
        return new DOMRect(0, 180, 700, 80);
      }
      return origGetRect.call(this);
    });

    try {
      fireEvent.click(within(rootCard).getByTestId("reply-composer-shell"));
      const replyEditor = await within(rootCard).findByPlaceholderText("Leave a reply...");
      fireEvent.change(replyEditor, { target: { value: "Inline visible reply" } });

      // Attach scrollTop spy right before Send so prior test scroll-restore
      // retries have already settled.
      let currentScrollTop = 420;
      const scrollWrites: number[] = [];
      Object.defineProperty(scroller, "scrollTop", {
        get: () => currentScrollTop,
        set: (v: number) => {
          scrollWrites.push(v);
          currentScrollTop = v;
        },
        configurable: true,
      });

      try {
        fireEvent.click(within(rootCard).getByRole("button", { name: "Send" }));

        await screen.findByText("Inline visible reply");
        expect(scrollWrites).toEqual([]);
        expect(currentScrollTop).toBe(420);
        expect(scrollToIndexSpy).not.toHaveBeenCalled();
      } finally {
        currentScrollTop = 0;
      }
    } finally {
      rectSpy.mockRestore();
    }
  });

  it("keeps a trailing activity block expanded in the current session when posting a top-level comment below it", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      mockTimeline[0]!,
      {
        type: "activity",
        id: "act-1",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "todo", to: "in_progress" },
        created_at: "2026-08-12T10:00:00Z",
      },
      {
        type: "activity",
        id: "act-2",
        actor_type: "member",
        actor_id: "user-1",
        action: "priority_changed",
        details: { from: "none", to: "high" },
        created_at: "2026-08-12T10:05:00Z",
      },
      {
        type: "activity",
        id: "act-3",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "in_progress", to: "in_review" },
        created_at: "2026-08-12T10:10:00Z",
      },
    ]);
    mockApiObj.createComment.mockResolvedValue({
      id: "comment-after-activities",
      issue_id: "issue-1",
      content: "Following up after status updates",
      author_type: "member",
      author_id: "user-1",
      parent_id: null,
      type: "comment",
      created_at: "2026-08-13T00:00:00Z",
      updated_at: "2026-08-13T00:00:00Z",
    });

    renderIssueDetail();
    // All 3 trailing activities are expanded before sending.
    await screen.findByText(/changed priority/i);
    expect(screen.queryByRole("button", { name: /3 activities/i })).toBeNull();

    fireEvent.click(screen.getByTestId("comment-composer-shell"));
    const editor = await screen.findByPlaceholderText("Leave a comment...");
    fireEvent.change(editor, { target: { value: "Following up after status updates" } });
    const composer = editor.closest<HTMLElement>('[data-mc="comment-composer"]')!;
    fireEvent.click(within(composer).getByRole("button", { name: "Send" }));

    await screen.findByText("Following up after status updates");
    // The previously trailing 3-activity block remains expanded with all 3 rows
    // visible AND surfaces the summary header so the user can manually fold and
    // re-expand it.
    expect(screen.getByText(/changed priority/i)).toBeInTheDocument();
    const toggleBtn = screen.getByRole("button", { name: /3 activities/i });
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");

    fireEvent.click(toggleBtn);
    expect(screen.getByRole("button", { name: /3 activities/i })).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByText(/changed priority/i)).toBeNull());

    fireEvent.click(screen.getByRole("button", { name: /3 activities/i }));
    expect(screen.getByText(/changed priority/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /3 activities/i })).toHaveAttribute("aria-expanded", "true");
  });

  it("preserves the 4-row visible window on a 6-activity trailing block when posting below it and allows Show more + collapse/re-expand", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      mockTimeline[0]!,
      { type: "activity", id: "act-1", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "backlog", to: "todo" }, created_at: "2026-08-12T10:00:00Z" },
      { type: "activity", id: "act-2", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "none", to: "low" }, created_at: "2026-08-12T10:05:00Z" },
      { type: "activity", id: "act-3", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "todo", to: "in_progress" }, created_at: "2026-08-12T10:10:00Z" },
      { type: "activity", id: "act-4", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "low", to: "high" }, created_at: "2026-08-12T10:15:00Z" },
      { type: "activity", id: "act-5", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "in_progress", to: "in_review" }, created_at: "2026-08-12T10:20:00Z" },
      { type: "activity", id: "act-6", actor_type: "member", actor_id: "user-1", action: "due_date_changed", details: { to: "2026-09-01T00:00:00Z" }, created_at: "2026-08-12T10:25:00Z" },
    ]);
    mockApiObj.createComment.mockResolvedValue({
      id: "comment-after-six-activities",
      issue_id: "issue-1",
      content: "Following up after 6 updates",
      author_type: "member",
      author_id: "user-1",
      parent_id: null,
      type: "comment",
      created_at: "2026-08-13T00:00:00Z",
      updated_at: "2026-08-13T00:00:00Z",
    });

    renderIssueDetail();
    // Before send: truncated to 4 recent rows behind "Show 2 more activities".
    await screen.findByText("Show 2 more activities");
    expect(screen.getByText(/from Todo to In Progress/i)).toBeInTheDocument();
    expect(screen.queryByText(/from Backlog to Todo/i)).toBeNull();

    fireEvent.click(screen.getByTestId("comment-composer-shell"));
    const editor = await screen.findByPlaceholderText("Leave a comment...");
    fireEvent.change(editor, { target: { value: "Following up after 6 updates" } });
    const composer = editor.closest<HTMLElement>('[data-mc="comment-composer"]')!;
    fireEvent.click(within(composer).getByRole("button", { name: "Send" }));

    await screen.findByText("Following up after 6 updates");
    // Exact same 4-row window and "Show 2 more activities" control remain intact
    // (no collapse to 0 and no sudden expansion to all 6).
    expect(screen.getByText("Show 2 more activities")).toBeInTheDocument();
    expect(screen.getByText(/from Todo to In Progress/i)).toBeInTheDocument();
    expect(screen.queryByText(/from Backlog to Todo/i)).toBeNull();

    // Expanding older rows surfaces the summary header for manual collapse/re-expand.
    fireEvent.click(screen.getByText("Show 2 more activities"));
    expect(screen.getByText(/from Backlog to Todo/i)).toBeInTheDocument();
    const toggleBtn = screen.getByRole("button", { name: /6 activities/i });
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");

    fireEvent.click(toggleBtn);
    expect(screen.getByRole("button", { name: /6 activities/i })).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByText(/from Backlog to Todo/i)).toBeNull());

    fireEvent.click(screen.getByRole("button", { name: /6 activities/i }));
    expect(screen.getByText(/from Backlog to Todo/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /6 activities/i })).toHaveAttribute("aria-expanded", "true");
  });

  it("does not auto-collapse the previous latest long comment when posting below it with autoFoldLongComments enabled", async () => {
    const prevAutoFold = useCommentComposerStore.getState().autoFoldLongComments;
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    try {
      const longBody = Array.from({ length: 30 }, (_, i) => `Paragraph ${i + 1}: ${"long content ".repeat(12)}`).join("\n\n");
      mockApiObj.listTimeline.mockResolvedValue([
        {
          ...mockTimeline[0]!,
          id: "comment-long-latest",
          content: longBody,
          created_at: "2026-08-12T10:00:00Z",
        },
      ]);
      mockApiObj.createComment.mockResolvedValue({
        id: "comment-after-long",
        issue_id: "issue-1",
        content: "Sounds good!",
        author_type: "member",
        author_id: "user-1",
        parent_id: null,
        type: "comment",
        created_at: "2026-08-13T00:00:00Z",
        updated_at: "2026-08-13T00:00:00Z",
      });

      const { container } = renderIssueDetail();
      await screen.findByText(/Paragraph 1:/);
      expect(container.querySelector('[data-comment-body-collapsed="comment-long-latest"]')).toBeNull();

      fireEvent.click(screen.getByTestId("comment-composer-shell"));
      const editor = await screen.findByPlaceholderText("Leave a comment...");
      fireEvent.change(editor, { target: { value: "Sounds good!" } });
      const composer = editor.closest<HTMLElement>('[data-mc="comment-composer"]')!;
      fireEvent.click(within(composer).getByRole("button", { name: "Send" }));

      await screen.findByText("Sounds good!");
      // The long comment the user just read remains expanded during this session.
      expect(container.querySelector('[data-comment-body-collapsed="comment-long-latest"]')).toBeNull();
    } finally {
      useCommentComposerStore.setState({ autoFoldLongComments: prevAutoFold });
    }
  });

  it("keeps metadata collapsed by default when the bag has keys", async () => {
    mockApiObj.getIssue.mockResolvedValue({
      ...mockIssue,
      metadata: {
        pr_url: "https://example.com/pr/1",
        pipeline_status: "running",
      },
    });

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /^Metadata\b/ })).toBeInTheDocument();
    });

    // Keys stay hidden until the section is expanded.
    expect(screen.queryByText("pr_url")).not.toBeInTheDocument();
    expect(screen.queryByText("pipeline_status")).not.toBeInTheDocument();
  });

  it("expands metadata inline from the shared sidebar header", async () => {
    mockApiObj.getIssue.mockResolvedValue({
      ...mockIssue,
      metadata: { pipeline_status: "running" },
    });
    renderIssueDetail();
    fireEvent.click(await screen.findByRole("button", { name: /^Metadata\b/ }));
    expect(screen.getByText("pipeline_status")).toBeVisible();
    expect(screen.getByText("running")).toBeVisible();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("hides the Metadata button entirely when the bag is empty", async () => {
    // Default fixture already has metadata: {}, asserted explicitly here.
    renderIssueDetail();

    await screen.findByTestId("issue-sidebar-footer");

    expect(screen.queryByRole("button", { name: /^Metadata\b/ })).not.toBeInTheDocument();
  });

  // Mapping edge cases live in comment-runs.test.ts; this verifies the shipped
  // IssueDetail -> CommentCard -> metadata card wiring as server caches change.
  it("keeps execution in an agent block before and after its persisted reply arrives", async () => {
    const taskId = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";
    const task: AgentTask = {
      id: taskId, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "queued", priority: 0, created_at: "2026-01-16T00:00:00Z",
      started_at: null, dispatched_at: null, completed_at: null, result: null, error: null,
      trigger_comment_id: "comment-1", delivered_comment_ids: [],
    };
    const root = mockTimeline[0]!;
    mockApiObj.listTimeline.mockResolvedValue([]);
    mockApiObj.listTasksByIssue.mockResolvedValue([task]);
    mockApiObj.listTaskMessages.mockResolvedValue([
      { task_id: taskId, issue_id: "issue-1", seq: 1, type: "tool_use", tool: "exec_command", input: { command: "pnpm test" } },
    ]);
    const client = createTestQueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={client}>
          <IssueDetail issueId="issue-1" defaultSidebarOpen={false} />
        </QueryClientProvider>
      </I18nProvider>,
    );
    await waitFor(() => expect(client.getQueryData(issueKeys.tasks("issue-1"))).toEqual([task]));
    await waitFor(() => expect(client.getQueryData(issueKeys.timeline("issue-1"))).toEqual([]));
    expect(container.querySelector(`[data-run-id="${taskId}"]`)).toBeNull();
    mockApiObj.listTimeline.mockResolvedValue([root]);
    act(() => client.setQueryData(issueKeys.timeline("issue-1"), [root]));
    await screen.findByText("Waiting for an available agent.");
    const userBlock = container.querySelector(`#root-comment-body-${root.id}`)!.parentElement!;
    const agentBlock = container.querySelector(`[data-run-comment-id="${taskId}"]`)!;
    expect(agentBlock).not.toBeNull();
    expect(userBlock.contains(agentBlock)).toBe(false);
    expect(threadRow(agentBlock).parentElement).toBe(userBlock.parentElement);
    expect(agentBlock.querySelector(`[data-run-id="${taskId}"]`)).not.toBeNull();
    const running: AgentTask = { ...task, status: "running", started_at: task.created_at, delivered_comment_ids: [root.id] };
    act(() => client.setQueryData(issueKeys.tasks("issue-1"), [running]));
    await screen.findByText("pnpm test");
    expect(container.querySelector(`[data-run-comment-id="${taskId}"]`)).toBe(agentBlock);
    expect(userBlock.querySelector("[data-run-id]")).toBeNull();

    fireEvent.click(within(agentBlock as HTMLElement).getByRole("button", { name: /View activity/ }));
    await within(agentBlock as HTMLElement).findByRole("button", { name: "Open full log" });

    const reply: TimelineEntry = {
      ...mockTimeline[1]!, id: "run-reply", parent_id: root.id, source_task_id: taskId,
      content: "Review complete. The navigation is ready.",
    };
    const completed: AgentTask = { ...running, status: "completed", completed_at: "2026-01-16T00:01:00Z" };
    mockApiObj.listTasksByIssue.mockResolvedValue([running]);
    mockApiObj.listTimeline.mockResolvedValue([root, reply]);
    act(() => {
      client.setQueryData(issueKeys.timeline("issue-1"), [root, reply]);
    });
    const body = await screen.findByText(reply.content!);
    const replyRow = container.querySelector("#comment-run-reply")!;
    await waitFor(() => expect(within(replyRow as HTMLElement).getByRole("button", { name: "Open full log" })).toBeInTheDocument());
    expect(within(replyRow as HTMLElement).queryByText("Completed")).not.toBeInTheDocument();
    const run = replyRow.querySelector(`[data-run-id="${taskId}"]`)!;
    expect(run.querySelector('[data-slot="card"]')).toBeNull();
    expect(container.querySelectorAll(`[data-run-id="${taskId}"]`)).toHaveLength(1);
    expect(run.contains(body)).toBe(false);
    expect(replyRow.contains(body)).toBe(true);
    expect(container.querySelector(`[data-run-comment-id="${taskId}"]`)).toBeNull();
    expect(userBlock.querySelector("[data-run-id]")).toBeNull();
    expect(within(replyRow as HTMLElement).queryByRole("button", { name: /View activity/ })).not.toBeInTheDocument();
    expect(within(run as HTMLElement).queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    const logButton = within(run as HTMLElement).getByRole("button", { name: "Open full log" });
    expect(logButton.closest("[data-comment-block]")?.querySelector("[data-run-summary-row]")).toBeNull();
    mockApiObj.listTasksByIssue.mockResolvedValue([completed]);
    act(() => client.setQueryData(issueKeys.tasks("issue-1"), [completed]));
    await waitFor(() => expect(within(run as HTMLElement).queryByRole("button", { name: "Stop" })).not.toBeInTheDocument());
    expect(within(run as HTMLElement).getByRole("button", { name: "Open full log" })).toBe(logButton);
    fireEvent.click(within(run as HTMLElement).getByRole("button", { name: "Open full log" }));
    await screen.findByRole("dialog");
    expect(mockApiObj.listTaskMessages).toHaveBeenCalledWith(taskId);
  });

  it("opens a run's log from its earlier comment without making that comment the run's jump target", async () => {
    const taskId = "5b3f9e2d-8a0c-4f3b-8d2e-23456789abcd";
    const task: AgentTask = {
      id: taskId, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "completed", priority: 0, created_at: "2026-01-16T00:00:00Z",
      started_at: "2026-01-16T00:00:00Z", dispatched_at: "2026-01-16T00:00:00Z", completed_at: "2026-01-16T00:03:00Z",
      result: null, error: null, trigger_comment_id: "comment-1", delivered_comment_ids: ["comment-1"],
    };
    const root = mockTimeline[0]!;
    const early: TimelineEntry = { ...mockTimeline[1]!, id: "run-early", parent_id: root.id, source_task_id: taskId,
      content: "Found the cause.", created_at: "2026-01-16T00:01:00Z" };
    const late: TimelineEntry = { ...mockTimeline[1]!, id: "run-late", parent_id: root.id, source_task_id: taskId,
      content: "Fix is ready.", created_at: "2026-01-16T00:02:00Z" };
    mockApiObj.listTimeline.mockResolvedValue([root, early, late]);
    mockApiObj.listTasksByIssue.mockResolvedValue([task]);
    mockApiObj.listTaskMessages.mockResolvedValue([]);
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={createTestQueryClient()}>
          <IssueDetail issueId="issue-1" defaultSidebarOpen={false} />
        </QueryClientProvider>
      </I18nProvider>,
    );
    await screen.findByText(late.content!);
    const earlyRow = container.querySelector("#comment-run-early") as HTMLElement;
    const lateRow = container.querySelector("#comment-run-late") as HTMLElement;
    await waitFor(() => expect(within(lateRow).getByRole("button", { name: "Open full log" })).toBeInTheDocument());
    const earlyLog = within(earlyRow).getByRole("button", { name: "Open full log" });
    expect(container.querySelectorAll(`[data-run-id="${taskId}"]`)).toHaveLength(1);
    expect(lateRow.querySelector(`[data-run-id="${taskId}"]`)).not.toBeNull();
    expect(mockApiObj.listTaskMessages).not.toHaveBeenCalledWith(taskId);
    fireEvent.click(earlyLog);
    await screen.findByRole("dialog");
    expect(mockApiObj.listTaskMessages).toHaveBeenCalledWith(taskId);
  });

  it("places one coalesced queued block after the batch's latest reply", async () => {
    const root = mockTimeline[0]!;
    const first = { ...mockTimeline[1]!, id: "queued-first", parent_id: root.id,
      content: "First queued instruction", created_at: "2026-01-16T00:00:01Z" };
    const latest = { ...first, id: "queued-latest", content: "Latest queued instruction",
      created_at: "2026-01-16T00:00:02Z" };
    const task: AgentTask = {
      id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789abd", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "queued", priority: 0, created_at: root.created_at,
      started_at: null, dispatched_at: null, completed_at: null, result: null, error: null,
      trigger_comment_id: latest.id, coalesced_comment_ids: [first.id], delivered_comment_ids: [],
    };
    mockApiObj.listTimeline.mockResolvedValue([root, first, latest]);
    mockApiObj.listTasksByIssue.mockResolvedValue([task]);
    const { container } = renderIssueDetail();

    await screen.findByText("Waiting for an available agent.");
    const run = container.querySelector(`[data-run-comment-id="${task.id}"]`)!;
    expect(run).not.toBeNull();
    const latestComment = container.querySelector(`#comment-${latest.id}`);
    const firstComment = container.querySelector(`#comment-${first.id}`);
    expect(latestComment).not.toBeNull();
    expect(firstComment).not.toBeNull();
    expect(threadRow(latestComment!).nextElementSibling).toBe(threadRow(run));
    expect(threadRow(firstComment!).nextElementSibling).not.toBe(threadRow(run));
  });

  it("keeps the running block after its delivered comment and one queued block after later replies", async () => {
    const root = mockTimeline[0]!;
    const first = { ...mockTimeline[1]!, id: "successor-first", parent_id: root.id,
      content: "First successor instruction", created_at: "2026-01-16T00:00:01Z" };
    const latest = { ...first, id: "successor-latest", content: "Latest successor instruction",
      created_at: "2026-01-16T00:00:02Z" };
    const running: AgentTask = {
      id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789ab0", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "running", priority: 0, created_at: root.created_at,
      started_at: root.created_at, dispatched_at: root.created_at, completed_at: null, result: null, error: null,
      trigger_comment_id: root.id, delivered_comment_ids: [root.id],
    };
    const queued: AgentTask = {
      ...running,
      id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789ab1",
      status: "queued", started_at: null, dispatched_at: null,
      trigger_comment_id: latest.id, coalesced_comment_ids: [first.id], delivered_comment_ids: [],
    };
    mockApiObj.listTimeline.mockResolvedValue([root, first, latest]);
    mockApiObj.listTasksByIssue.mockResolvedValue([running, queued]);
    const { container } = renderIssueDetail();

    await waitFor(() => {
      expect(container.querySelector(`[data-run-comment-id="${running.id}"]`)).not.toBeNull();
      expect(container.querySelector(`[data-run-comment-id="${queued.id}"]`)).not.toBeNull();
    });
    const rootContent = container.querySelector(`[data-comment-content="${root.id}"]`);
    const runningBlock = container.querySelector(`[data-run-comment-id="${running.id}"]`);
    const firstComment = container.querySelector(`#comment-${first.id}`);
    const latestComment = container.querySelector(`#comment-${latest.id}`);
    const queuedBlock = container.querySelector(`[data-run-comment-id="${queued.id}"]`);
    expect(rootContent).not.toBeNull();
    expect(runningBlock).not.toBeNull();
    expect(firstComment).not.toBeNull();
    expect(latestComment).not.toBeNull();
    expect(queuedBlock).not.toBeNull();
    expect(rootContent!.compareDocumentPosition(runningBlock!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(runningBlock!.compareDocumentPosition(firstComment!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(firstComment!.compareDocumentPosition(latestComment!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(threadRow(latestComment!).nextElementSibling).toBe(threadRow(queuedBlock!));
    expect(container.querySelectorAll(`[data-run-comment-id="${queued.id}"]`)).toHaveLength(1);
  });

  it.each([null, "comment-1"])("shows an assignment reply once in its run slot when posted under %s", async (parentId) => {
    const task: AgentTask = {
      id: "ba2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "queued", priority: 0, created_at: "2026-01-16T00:00:00Z",
      started_at: null, dispatched_at: null, completed_at: null, result: null, error: null,
      delivered_comment_ids: [],
    };
    const existing = { ...mockTimeline[0]!, id: "comment-1" };
    mockApiObj.listTimeline.mockResolvedValue([existing]);
    mockApiObj.listTasksByIssue.mockResolvedValue([task]);
    mockApiObj.listTaskMessages.mockResolvedValue([
      { task_id: task.id, issue_id: "issue-1", seq: 1, type: "tool_use", tool: "exec_command", input: { command: "pnpm test" } },
    ]);
    const queryClient = createTestQueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" defaultSidebarOpen={false} />
        </QueryClientProvider>
      </I18nProvider>,
    );
    await screen.findByText("Waiting for an available agent.");
    expect(container.querySelector(`[data-run-comment-id="${task.id}"]`)).not.toBeNull();
    const assignmentSlot = container.querySelector(`[data-run-slot-id="${task.id}"]`);
    const running: AgentTask = { ...task, status: "running", started_at: task.created_at };
    act(() => queryClient.setQueryData(issueKeys.tasks("issue-1"), [running]));
    await screen.findByText("pnpm test");
    expect(container.querySelectorAll(`[data-run-id="${task.id}"]`)).toHaveLength(1);
    const reply: TimelineEntry = {
      ...mockTimeline[1]!, id: "assignment-reply", parent_id: parentId, source_task_id: task.id,
      content: "Assignment complete.", created_at: "2026-01-16T00:01:00Z",
    };
    const completed: AgentTask = { ...running, status: "completed", completed_at: reply.created_at };
    mockApiObj.listTasksByIssue.mockResolvedValue([running]);
    mockApiObj.listTimeline.mockResolvedValue([existing, reply]);
    act(() => {
      queryClient.setQueryData(issueKeys.timeline("issue-1"), [existing, reply]);
    });
    await waitFor(() => expect(screen.getAllByText(reply.content!)).toHaveLength(1));
    await waitFor(() => expect(container.querySelector(`[data-run-comment-id="${task.id}"]`)).toBeNull());
    const replyBlock = container.querySelector("#comment-assignment-reply")!;
    const parentBlock = container.querySelector("#comment-comment-1")!;
    if (parentId) {
      expect(parentBlock).toContainElement(replyBlock as HTMLElement);
      expect(parentBlock.querySelector(`[data-run-slot-id="${task.id}"]`)).not.toBeNull();
    } else {
      expect(parentBlock).not.toContainElement(replyBlock as HTMLElement);
      expect(container.querySelector(`[data-run-slot-id="${task.id}"]`)).toBe(assignmentSlot);
    }
    expect(replyBlock.querySelector(`[data-run-id="${task.id}"]`)).not.toBeNull();
    expect(container.querySelectorAll(`[data-run-id="${task.id}"]`)).toHaveLength(1);
    const headerLog = within(replyBlock as HTMLElement).getByRole("button", { name: "Open full log" });
    expect(replyBlock.querySelector("[data-run-summary-row]")).toBeNull();
    expect(within(replyBlock as HTMLElement).queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    mockApiObj.listTasksByIssue.mockResolvedValue([completed]);
    act(() => queryClient.setQueryData(issueKeys.tasks("issue-1"), [completed]));
    await waitFor(() => expect(within(replyBlock as HTMLElement).queryByRole("button", { name: "Stop" })).not.toBeInTheDocument());
    expect(within(replyBlock as HTMLElement).getByRole("button", { name: "Open full log" })).toBe(headerLog);
  });

  it("keeps each queued run after its request and moves it in place to its reply's time", async () => {
    const root = mockTimeline[0]!;
    const second = { ...root, id: "request-two", parent_id: root.id, content: "Second request", created_at: "2026-01-16T00:00:02Z" };
    const third = { ...root, id: "request-three", parent_id: root.id, content: "Third request", created_at: "2026-01-16T00:00:04Z" };
    const tasks: AgentTask[] = [root, second, third].map((trigger, index) => ({
      id: `ba2e8d1c-7f9b-4e2a-9c1d-123456789ab${index}`, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "queued", priority: 0, created_at: trigger.created_at,
      started_at: null, dispatched_at: null, completed_at: null, result: null, error: null,
      trigger_comment_id: trigger.id, delivered_comment_ids: [],
    }));
    let timeline = [root, second, third];
    mockApiObj.listTimeline.mockResolvedValue(timeline);
    mockApiObj.listTasksByIssue.mockResolvedValue(tasks);
    const client = createTestQueryClient();
    const { container } = render(<I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={client}><IssueDetail issueId="issue-1" defaultSidebarOpen={false} /></QueryClientProvider>
    </I18nProvider>);
    await waitFor(() => expect(container.querySelectorAll('[data-run-slot-id]')).toHaveLength(3));
    const slots = tasks.map((task) => container.querySelector(`[data-run-slot-id="${task.id}"]`)!);
    const [secondRow, thirdRow] = [second, third].map((request) => container.querySelector(`#comment-${request.id}`)!);
    expect(threadRow(secondRow!).previousElementSibling).toBe(threadRow(slots[0]!));
    expect(threadRow(secondRow!).nextElementSibling).toBe(threadRow(slots[1]!));
    expect(threadRow(thirdRow!).nextElementSibling).toBe(threadRow(slots[2]!));
    fireEvent.click(within(slots[0] as HTMLElement).getByRole("button", { name: /View activity/ }));
    await within(slots[0] as HTMLElement).findByText("No activity recorded yet.");
    for (const index of [0, 1]) {
      const reply: TimelineEntry = { ...mockTimeline[1]!, id: `answer-${index}`, parent_id: index === 0 ? null : root.id,
        source_task_id: tasks[index]!.id, content: `Answer ${index}`, created_at: `2026-01-16T00:01:0${index}Z` };
      tasks[index] = { ...tasks[index]!, status: "completed", completed_at: reply.created_at,
        delivered_comment_ids: [tasks[index]!.trigger_comment_id!] };
      timeline = [...timeline, reply];
      mockApiObj.listTasksByIssue.mockResolvedValue([...tasks]);
      mockApiObj.listTimeline.mockResolvedValue(timeline);
      act(() => {
        client.setQueryData(issueKeys.tasks("issue-1"), [...tasks]);
        client.setQueryData(issueKeys.timeline("issue-1"), timeline);
      });
      await screen.findByText(reply.content!);
      expect(container.querySelector(`[data-run-slot-id="${tasks[index]!.id}"]`)).toBe(slots[index]);
      expect(slots[index]!.textContent).toContain(reply.content);
      expect(container.querySelectorAll(`[data-run-id="${tasks[index]!.id}"]`)).toHaveLength(1);
    }
    expect(within(slots[0] as HTMLElement).getByRole("button", { name: "Open full log" })).toBeInTheDocument();
    expect(within(slots[0] as HTMLElement).queryByRole("button", { name: /View activity/ })).not.toBeInTheDocument();
    // Answers land at their own time, after the requests; the queued run
    // stays with its request.
    expect(threadRow(thirdRow!).nextElementSibling).toBe(threadRow(slots[2]!));
    expect(threadRow(slots[2]!).nextElementSibling).toBe(threadRow(slots[0]!));
    expect(threadRow(slots[0]!).nextElementSibling).toBe(threadRow(slots[1]!));
    expect(container.querySelector(`[data-run-slot-id="${tasks[2]!.id}"]`)).toBe(slots[2]);
    expect(within(slots[2] as HTMLElement).getByText("Waiting for an available agent.")).toBeInTheDocument();
  });

  it("keeps a downstream run in the thread after its triggering agent reply is projected there", async () => {
    const root = mockTimeline[0]!;
    const first: AgentTask = { id: "ba2e8d1c-7f9b-4e2a-9c1d-123456789ab0", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "completed", priority: 0, created_at: root.created_at, started_at: root.created_at, dispatched_at: null,
      completed_at: "2026-01-16T00:01:00Z", result: null, error: null, trigger_comment_id: root.id };
    const answer = { ...mockTimeline[1]!, id: "answer-a", parent_id: null, source_task_id: first.id, content: "Agent A response" };
    const second: AgentTask = { ...first, id: "ba2e8d1c-7f9b-4e2a-9c1d-123456789ab1", agent_id: "agent-2", status: "queued",
      started_at: null, completed_at: null, trigger_comment_id: answer.id };
    mockApiObj.listTimeline.mockResolvedValue([root, answer]);
    mockApiObj.listTasksByIssue.mockResolvedValue([first, second]);
    const { container } = renderIssueDetail();
    await waitFor(() => expect(container.querySelectorAll(`[data-run-id="${second.id}"]`)).toHaveLength(1));
    expect(container.querySelector(`#comment-${root.id}`)?.querySelector(`[data-run-id="${second.id}"]`)).not.toBeNull();
    // Intermediate agent reply triggering a downstream agent run is auto-folded by default; clicking the fold bar reveals it.
    const foldBar = container.querySelector<HTMLButtonElement>("[data-handoff-fold-bar] button");
    expect(foldBar).not.toBeNull();
    fireEvent.click(foldBar!);
    await screen.findByText(answer.content);
  });

  // MUL-7628: Elon was asked first but replied last; his review used to render
  // under the request, above the rest of the thread.
  it("orders thread replies by send time and quotes the request a late reply answers", async () => {
    const root = mockTimeline[0]!;
    const request = (id: string, content: string, created_at: string): TimelineEntry =>
      ({ ...root, id, parent_id: root.id, content, created_at, updated_at: created_at });
    const askElon = request("ask-elon", "Review the code", "2026-01-16T00:15:32Z");
    const askSteve = request("ask-steve", "CI is failing", "2026-01-16T00:15:41Z");
    const run = (id: string, trigger: TimelineEntry): AgentTask => ({
      id, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1", status: "completed", priority: 0,
      created_at: trigger.created_at, started_at: trigger.created_at, dispatched_at: trigger.created_at,
      completed_at: "2026-01-16T00:40:00Z", result: null, error: null,
      trigger_comment_id: trigger.id, delivered_comment_ids: [trigger.id],
    });
    const elon = run("ba2e8d1c-7f9b-4e2a-9c1d-123456789ab0", askElon);
    const steve = run("ba2e8d1c-7f9b-4e2a-9c1d-123456789ab1", askSteve);
    const answer = (id: string, task: AgentTask, content: string, created_at: string): TimelineEntry =>
      ({ ...mockTimeline[1]!, id, parent_id: root.id, source_task_id: task.id, content, created_at, updated_at: created_at });
    mockApiObj.listTimeline.mockResolvedValue([root, askElon, askSteve,
      answer("steve-fixed", steve, "Fixed the CI failure", "2026-01-16T00:23:41Z"),
      answer("elon-review", elon, "Review complete", "2026-01-16T00:32:29Z"),
      request("follow-up", "Fix it, then ask for another review", "2026-01-16T00:35:05Z")]);
    mockApiObj.listTasksByIssue.mockResolvedValue([elon, steve]);
    const { container } = renderIssueDetail();

    await screen.findByText("Review complete");
    const order = ["ask-elon", "ask-steve", "steve-fixed", "elon-review", "follow-up"].map((id) => `comment-${id}`);
    expect(Array.from(container.querySelectorAll("[id]"), (element) => element.id).filter((id) => order.includes(id)))
      .toEqual(order);
    const review = container.querySelector("#comment-elon-review") as HTMLElement;
    const quote = within(review).getByRole("button", { name: "Replying to Test User: Review the code" });
    expect(within(container.querySelector("#comment-steve-fixed") as HTMLElement).queryByText(/Replying to/)).toBeNull();
    fireEvent.click(quote);
    expect(container.querySelector("#comment-ask-elon")).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");
  });

  it.each(["failed", "cancelled"] as const)("keeps a %s run outside the user reply that triggered it", async (status) => {
    const root = mockTimeline[0]!;
    const trigger = { ...root, id: "user-reply", parent_id: root.id, content: "Please try this task" };
    const task: AgentTask = {
      id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status, priority: 0, created_at: "2026-01-16T00:00:00Z",
      started_at: null, dispatched_at: null, completed_at: "2026-01-16T00:01:00Z", result: null, error: null,
      trigger_comment_id: trigger.id, delivered_comment_ids: [],
    };
    mockApiObj.listTimeline.mockResolvedValue([root, trigger]);
    mockApiObj.listTasksByIssue.mockResolvedValue([task]);
    const { container } = renderIssueDetail();
    await screen.findByText(trigger.content);
    await waitFor(() => expect(container.querySelector(`[data-run-comment-id="${task.id}"]`)).not.toBeNull());
    const userReply = container.querySelector("#comment-user-reply")!;
    const agentBlock = container.querySelector(`[data-run-comment-id="${task.id}"]`)!;
    expect(userReply.contains(agentBlock)).toBe(false);
    expect(threadRow(userReply).nextElementSibling).toBe(threadRow(agentBlock));
    expect(within(agentBlock as HTMLElement).getByRole("button", { name: "Retry run" })).toBeInTheDocument();
    expect(container.querySelectorAll(`[data-run-id="${task.id}"]`)).toHaveLength(1);
  });

  it("jumps from a header chip row to the run's block in its thread", async () => {
    const root = mockTimeline[0]!;
    const task: AgentTask = {
      id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "running", priority: 0, created_at: "2026-01-16T00:00:00Z",
      started_at: "2026-01-16T00:00:00Z", dispatched_at: null, completed_at: null, result: null, error: null,
      trigger_comment_id: root.id, delivered_comment_ids: [root.id],
    };
    mockApiObj.listTimeline.mockResolvedValue([root]);
    mockApiObj.listTasksByIssue.mockResolvedValue([task]);
    const { container } = renderIssueDetail();
    await waitFor(() => expect(container.querySelector(`[data-run-slot-id="${task.id}"]`)).not.toBeNull());
    const block = container.querySelector(`[data-run-slot-id="${task.id}"]`)!;
    expect(block).not.toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true");

    fireEvent.click(screen.getByRole("button", { name: "Claude Agent is working" }));
    fireEvent.click(await screen.findByRole("button", { name: /Go to run/ }));

    expect(scrollToIndexSpy).toHaveBeenLastCalledWith({ index: expect.any(Number), align: "start", offset: -16 });
    await waitFor(() => expect(block).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true"));
  });

  describe("jumping from a pinned row (MUL-10636)", () => {
    const pin = { pinned_at: "2026-01-19T00:00:00Z", pinned_by_type: "member", pinned_by_id: "user-1" } as const;

    it("unfolds a resolved reply of a run that had no input", async () => {
      const taskId = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";
      const answer: TimelineEntry = {
        ...mockTimeline[1]!, id: "run-answer", content: "Pinned run answer", source_task_id: taskId,
        resolved_at: "2026-01-18T00:00:00Z", ...pin,
      };
      const task: AgentTask = {
        id: taskId, agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
        status: "completed", priority: 0, created_at: "2026-01-16T00:00:00Z",
        started_at: "2026-01-16T00:00:01Z", dispatched_at: "2026-01-16T00:00:01Z",
        completed_at: "2026-01-17T00:00:00Z", result: null, error: null,
        delivered_comment_ids: [],
      };
      mockApiObj.listTimeline.mockResolvedValue([mockTimeline[0]!, answer]);
      mockApiObj.listTasksByIssue.mockResolvedValue([task]);
      const { container } = renderIssueDetail();

      await screen.findByRole("button", { name: /1 resolved comment from/ });
      expect(container.querySelector(`#root-comment-body-${answer.id}`)).toBeNull();

      const pinned = screen.getByRole("region", { name: "Pinned comments" });
      fireEvent.click(within(pinned).getByRole("button", { name: /Pinned run answer/ }));

      expect(useResolvedExpandStore.getState().expandedByIssue["issue-1"]?.has(answer.id)).toBe(true);
      await waitFor(() => expect(container.querySelector(`#root-comment-body-${answer.id}`)).not.toBeNull());
    });

    it("opens a root the reader collapsed", async () => {
      const root = { ...mockTimeline[0]!, ...pin };
      mockApiObj.listTimeline.mockResolvedValue([root, mockTimeline[1]!]);
      useCommentCollapseStore.setState({ collapsedByIssue: { "issue-1": [root.id] } });
      renderIssueDetail();

      const pinned = await screen.findByRole("region", { name: "Pinned comments" });
      fireEvent.click(within(pinned).getByRole("button", { name: /Started working on this/ }));

      expect(useCommentCollapseStore.getState().isCollapsed("issue-1", root.id)).toBe(false);
    });
  });

  describe("a run's failure notice (MUL-7692)", () => {
    const failedRun = (overrides: Partial<AgentTask> = {}): AgentTask => ({
      id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc", agent_id: "agent-1", runtime_id: "runtime-1", issue_id: "issue-1",
      status: "failed", failure_reason: "cancelled", error: "task cancelled by server", priority: 0,
      created_at: "2026-01-18T00:00:00Z", dispatched_at: "2026-01-18T00:00:01Z", started_at: "2026-01-18T00:00:02Z",
      completed_at: "2026-01-18T00:12:58Z", result: null, ...overrides,
    });
    const notice = (task: AgentTask, parent_id: string | null): TimelineEntry => ({
      type: "comment", id: "failure-notice", actor_type: "agent", actor_id: "agent-1", content: "task cancelled by server",
      parent_id, created_at: "2026-01-18T00:12:58Z", updated_at: "2026-01-18T00:12:58Z", comment_type: "system",
      source_task_id: task.id,
    });
    const expectStatedOnce = (slot: HTMLElement) => {
      expect(within(slot).getByText("Cancelled by the system")).toBeInTheDocument();
      expect(within(slot).queryByText("task cancelled by server")).not.toBeInTheDocument();
      expect(within(slot).queryByText("Failed")).not.toBeInTheDocument();
      // Once in the timeline. The sidebar's execution log lists the latest
      // runs with their own row actions, which is a separate surface.
      const timelineRetries = screen
        .getAllByRole("button", { name: "Retry run" })
        .filter((button) => !button.closest(".\\@container\\/execution-log"));
      expect(timelineRetries).toHaveLength(1);
    };

    it("renders the run block in the notice's thread slot and retries that run", async () => {
      const root = mockTimeline[0]!;
      const trigger = { ...root, id: "user-reply", parent_id: root.id, content: "Please try this task" };
      const task = failedRun({ trigger_comment_id: trigger.id, delivered_comment_ids: [trigger.id] });
      mockApiObj.listTimeline.mockResolvedValue([root, trigger, notice(task, trigger.id)]);
      mockApiObj.listTasksByIssue.mockResolvedValue([task]);
      const { container } = renderIssueDetail();

      await waitFor(() => expect(container.querySelector("#comment-failure-notice [data-run-id]")).not.toBeNull());
      const slot = container.querySelector("#comment-failure-notice") as HTMLElement;
      expect(slot.getAttribute("data-run-comment-id")).toBe(task.id);
      expectStatedOnce(slot);
      fireEvent.click(within(slot).getByRole("button", { name: "Retry run" }));
      fireEvent.click(await screen.findByRole("button", { name: "Resume if possible" }));
      await waitFor(() => expect(mockApiObj.rerunIssue).toHaveBeenCalledWith("issue-1", task.id));
    });

    it("renders a top-level notice as the run block", async () => {
      const task = failedRun();
      mockApiObj.listTimeline.mockResolvedValue([...mockTimeline, notice(task, null)]);
      mockApiObj.listTasksByIssue.mockResolvedValue([task]);
      const { container } = renderIssueDetail();

      await waitFor(() => expect(container.querySelector(`[data-run-comment-id="${task.id}"]`)).not.toBeNull());
      expectStatedOnce(container.querySelector("#comment-failure-notice") as HTMLElement);
    });

    it("keeps a replied-to notice as its thread, without the raw body", async () => {
      const task = failedRun();
      const reply: TimelineEntry = { ...mockTimeline[0]!, id: "reply-to-notice", parent_id: "failure-notice",
        content: "Retrying after the deploy", created_at: "2026-01-18T00:20:00Z", updated_at: "2026-01-18T00:20:00Z" };
      mockApiObj.listTimeline.mockResolvedValue([...mockTimeline, notice(task, null), reply]);
      mockApiObj.listTasksByIssue.mockResolvedValue([task]);
      const { container } = renderIssueDetail();

      await screen.findByText("Retrying after the deploy");
      await waitFor(() => expect(container.querySelector(`#comment-failure-notice [data-run-id="${task.id}"]`)).not.toBeNull());
      expectStatedOnce(container.querySelector("#comment-failure-notice") as HTMLElement);
    });

    // A task_failed notification names the task (MUL-9340); the run renders
    // under its notice's id when it left one, and under the task id otherwise.
    describe("lands a failed run's notification", () => {
      const taskId = failedRun().id;

      it.each(["failure-notice", taskId])("in a thread with a notice, through %s", async (target) => {
        const root = mockTimeline[0]!;
        const task = failedRun({ trigger_comment_id: root.id, delivered_comment_ids: [root.id] });
        mockApiObj.listTimeline.mockResolvedValue([root, notice(task, root.id)]);
        mockApiObj.listTasksByIssue.mockResolvedValue([task]);
        const { container } = renderIssueDetailWithHighlight(target);

        await waitFor(() => expect(container.querySelector("#comment-failure-notice [data-run-id]")).not.toBeNull());
        await waitFor(() => expect(hasHighlightedComment(container.querySelector("#comment-failure-notice"))).toBe(true));
      });

      it("in a thread without a notice, through the task id", async () => {
        const root = mockTimeline[0]!;
        const task = failedRun({ trigger_comment_id: root.id, delivered_comment_ids: [root.id] });
        mockApiObj.listTimeline.mockResolvedValue([root]);
        mockApiObj.listTasksByIssue.mockResolvedValue([task]);
        const { container } = renderIssueDetailWithHighlight(task.id);

        await waitFor(() => expect(container.querySelector(`#comment-${task.id}`)).not.toBeNull());
        await waitFor(() => expect(hasHighlightedComment(container.querySelector(`#comment-${task.id}`))).toBe(true));
      });

      it("at the top level with a notice, through the task id", async () => {
        const task = failedRun();
        mockApiObj.listTimeline.mockResolvedValue([...mockTimeline, notice(task, null)]);
        mockApiObj.listTasksByIssue.mockResolvedValue([task]);
        const { container } = renderIssueDetailWithHighlight(task.id);

        await waitFor(() => expect(container.querySelector(`#comment-failure-notice [data-run-comment-id="${task.id}"]`)).not.toBeNull());
        await waitFor(() => expect(hasHighlightedComment(container.querySelector("#comment-failure-notice"))).toBe(true));
      });

      it("at the top level without a notice, through the task id", async () => {
        const task = failedRun();
        mockApiObj.listTasksByIssue.mockResolvedValue([task]);
        const { container } = renderIssueDetailWithHighlight(task.id);

        await waitFor(() => expect(container.querySelector(`#comment-${task.id}`)).not.toBeNull());
        await waitFor(() => expect(hasHighlightedComment(container.querySelector(`#comment-${task.id}`))).toBe(true));
      });
    });
  });

  // Creator and dates are one line under every section, not a section.
  it("closes the sidebar with a one-line creation footer after the sections", async () => {
    mockApiObj.listTasksByIssue.mockResolvedValue([
      {
        id: "task-past",
        agent_id: "agent-1",
        runtime_id: "runtime-1",
        issue_id: "issue-1",
        status: "completed",
        priority: 0,
        dispatched_at: null,
        started_at: "2026-06-08T08:00:00Z",
        completed_at: "2026-06-08T08:05:00Z",
        result: null,
        error: null,
        created_at: "2026-06-08T08:00:00Z",
        trigger_summary: "Started from comment",
      },
    ]);

    renderIssueDetail();

    const executionLog = await screen.findByText("Execution log");
    const footer = await screen.findByTestId("issue-sidebar-footer");
    expect(footer).toHaveTextContent(/^Created by Test User · Jan 1[45]$/);
    expect(screen.queryByText("Details")).not.toBeInTheDocument();
    expect(
      executionLog.compareDocumentPosition(footer) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("keeps an unsaved comment mounted when the primary background refresh fails", async () => {
    const queryClient = createTestQueryClient();
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" />
        </QueryClientProvider>
      </I18nProvider>,
    );
    await screen.findByText("Implement authentication");
    fireEvent.click(screen.getByTestId("comment-composer-shell"));
    const editor = await screen.findByPlaceholderText("Leave a comment...");
    fireEvent.change(editor, { target: { value: "Unsaved synthetic comment" } });
    mockApiObj.getIssue.mockRejectedValue(new ApiError("unavailable", 503, "Unavailable"));
    await act(async () => {
      await queryClient.refetchQueries({ queryKey: issueKeys.detail("ws-1", "issue-1"), exact: true });
    });
    expect(queryClient.getQueryState(issueKeys.detail("ws-1", "issue-1"))?.status).toBe("error");
    expect(editor).toBeInTheDocument();
    expect(editor).toHaveValue("Unsaved synthetic comment");
    expect(screen.queryByText("Could not load issue.")).not.toBeInTheDocument();
  });

  it("shows 'not found' message when issue does not exist", async () => {
    mockApiObj.getIssue.mockRejectedValue(new ApiError("Not found", 404, "Not Found"));

    renderIssueDetail("nonexistent-id");

    await waitFor(() => {
      expect(
        screen.getByText("This issue does not exist or has been deleted in this workspace."),
      ).toBeInTheDocument();
    });
  });

  it("shows 'Back' button when issue is not found and no onDelete prop", async () => {
    mockApiObj.getIssue.mockRejectedValue(new ApiError("Not found", 404, "Not Found"));

    renderIssueDetail("nonexistent-id");

    await waitFor(() => {
      expect(screen.getByText("Back")).toBeInTheDocument();
    });
  });

  it("renders comments from timeline", async () => {
    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText("Started working on this")).toBeInTheDocument();
    });

    expect(screen.getByText("I can help with this")).toBeInTheDocument();
  });

  // Comment cards are memoized so page state that has nothing to do with the
  // timeline does not re-render every comment on a long issue. Any handler the
  // page hands to the cards must keep its identity across such renders.
  it("does not re-render comment cards when unrelated page state changes", async () => {
    renderIssueDetail();
    await screen.findByText("I can help with this");
    const properties = await screen.findByRole("button", { name: "Properties" });

    const commentBodies = new Set(mockTimeline.map((entry) => entry.content));
    const cardRenders = () =>
      readonlyContentRenders.filter((content) => commentBodies.has(content)).length;
    const before = cardRenders();

    fireEvent.click(properties);

    expect(cardRenders()).toBe(before);
  });

  it("prefers timeline identity when the actor is absent from the member directory", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "comment",
        id: "former-member-comment",
        actor_type: "member",
        actor_id: "former-user-1",
        actor_name: "Former Member",
        actor_avatar_url: "https://profiles.example.com/former.png",
        content: "Authored before leaving",
        parent_id: null,
        created_at: "2026-01-18T00:00:00Z",
        updated_at: "2026-01-18T00:00:00Z",
        comment_type: "comment",
      },
    ]);

    renderIssueDetail();

    await screen.findByText("Authored before leaving");
    expect(screen.getByText("Former Member")).toBeInTheDocument();
  });

  it("reruns the source task from an agent failure comment", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      ...mockTimeline,
      {
        type: "comment",
        id: "comment-failed-task",
        actor_type: "agent",
        actor_id: "agent-1",
        content: "API Error: 500 Internal server error",
        parent_id: null,
        created_at: "2026-01-18T00:00:00Z",
        updated_at: "2026-01-18T00:00:00Z",
        comment_type: "system",
        source_task_id: "task-failed",
      },
    ]);

    renderIssueDetail();

    await screen.findByText("API Error: 500 Internal server error");
    fireEvent.click(screen.getByRole("button", { name: "Retry run" }));
    fireEvent.click(await screen.findByRole("button", { name: "Resume if possible" }));

    await waitFor(() => {
      expect(mockApiObj.rerunIssue).toHaveBeenCalledWith("issue-1", "task-failed");
    });
  });

  it("does not show retry for child-done system comments", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      ...mockTimeline,
      {
        type: "comment",
        id: "comment-child-done",
        actor_type: "system",
        actor_id: "00000000-0000-0000-0000-000000000000",
        content: "Sub-issue MUL-123 is done.",
        parent_id: null,
        created_at: "2026-01-18T00:00:00Z",
        updated_at: "2026-01-18T00:00:00Z",
        comment_type: "system",
      },
    ]);

    renderIssueDetail();

    await screen.findByText("Sub-issue MUL-123 is done.");
    expect(screen.queryByRole("button", { name: "Retry run" })).not.toBeInTheDocument();
  });

  it("does not show retry for successful agent task comments", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      ...mockTimeline,
      {
        type: "comment",
        id: "comment-successful-task",
        actor_type: "agent",
        actor_id: "agent-1",
        content: "Finished the requested work.",
        parent_id: null,
        created_at: "2026-01-18T00:00:00Z",
        updated_at: "2026-01-18T00:00:00Z",
        comment_type: "comment",
        source_task_id: "task-success",
      },
    ]);

    renderIssueDetail();

    await screen.findByText("Finished the requested work.");
    expect(screen.queryByRole("button", { name: "Retry run" })).not.toBeInTheDocument();
  });

  it("does not show retry for agent system comments without a source task", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      ...mockTimeline,
      {
        type: "comment",
        id: "comment-agent-system",
        actor_type: "agent",
        actor_id: "agent-1",
        content: "System coordination update.",
        parent_id: null,
        created_at: "2026-01-18T00:00:00Z",
        updated_at: "2026-01-18T00:00:00Z",
        comment_type: "system",
      },
    ]);

    renderIssueDetail();

    await screen.findByText("System coordination update.");
    expect(screen.queryByRole("button", { name: "Retry run" })).not.toBeInTheDocument();
  });

  describe("an issue an agent created for a member (#7995)", () => {
    const created = (actorType: "agent" | "member", actorId: string): TimelineEntry => ({
      type: "activity",
      id: "act-created",
      actor_type: actorType,
      actor_id: actorId,
      action: "created",
      details: {},
      created_at: "2026-01-15T00:00:00Z",
    });

    it("names the requester in the created entry and under the creator", async () => {
      mockApiObj.getIssue.mockResolvedValue({
        ...mockIssue,
        creator_type: "agent",
        creator_id: "agent-1",
        requester_id: "user-1",
      });
      mockApiObj.listTimeline.mockResolvedValue([created("agent", "agent-1")]);

      renderIssueDetail();

      expect(await screen.findByText("created this issue on behalf of Test User")).toBeInTheDocument();
      expect(await screen.findByTestId("issue-sidebar-footer")).toHaveTextContent(/^Created by Claude Agent for Test User · Jan 1[45]$/);
      expect(screen.queryByText("Requested by")).not.toBeInTheDocument();
    });

    it.each([
      { creatorType: "agent", creatorId: "agent-1", requesterId: null },
      { creatorType: "agent", creatorId: "agent-1", requesterId: undefined },
      { creatorType: "member", creatorId: "user-1", requesterId: "user-1" },
    ] as const)("keeps plain creation for $creatorType with requester $requesterId", async ({ creatorType, creatorId, requesterId }) => {
      mockApiObj.getIssue.mockResolvedValue({
        ...mockIssue,
        creator_type: creatorType,
        creator_id: creatorId,
        requester_id: requesterId,
      });
      mockApiObj.listTimeline.mockResolvedValue([created(creatorType, creatorId)]);

      renderIssueDetail();

      expect(await screen.findByText("created this issue")).toBeInTheDocument();
      expect(await screen.findByTestId("issue-sidebar-footer")).not.toHaveTextContent(" for ");
      expect(screen.queryByText("Requested by")).not.toBeInTheDocument();
    });

    it("uses the existing member-name fallback when the requester is unavailable", async () => {
      mockApiObj.getIssue.mockResolvedValue({
        ...mockIssue,
        creator_type: "agent",
        creator_id: "agent-1",
        requester_id: "former-member",
      });
      mockApiObj.listTimeline.mockResolvedValue([created("agent", "agent-1")]);

      renderIssueDetail();

      expect(await screen.findByText("created this issue on behalf of Unknown")).toBeInTheDocument();
      expect(await screen.findByTestId("issue-sidebar-footer")).toHaveTextContent("for Unknown");
    });
  });

  it("keeps 1–2 older activities expanded directly and collapses 3+ into a semantic summary", async () => {
    // Timeline shape:
    //   [activities: created]                                           ← 1 activity (never folded)
    //   [comment-0]
    //   [activities: status_changed, priority_changed, title_changed]   ← 3 activities (older, folds)
    //   [comment-1]
    //   [activities: due_date_changed]                                  ← trailing (expanded)
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-created",
        actor_type: "member",
        actor_id: "user-1",
        action: "created",
        details: {},
        created_at: "2026-01-15T00:00:00Z",
      },
      {
        type: "comment",
        id: "comment-0",
        actor_type: "member",
        actor_id: "user-1",
        content: "Opening note",
        parent_id: null,
        created_at: "2026-01-15T12:00:00Z",
        updated_at: "2026-01-15T12:00:00Z",
        comment_type: "comment",
      },
      {
        type: "activity",
        id: "act-1",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "todo", to: "in_progress" },
        created_at: "2026-01-16T00:00:00Z",
      },
      {
        type: "activity",
        id: "act-2",
        actor_type: "member",
        actor_id: "user-1",
        action: "priority_changed",
        details: { from: "low", to: "high" },
        created_at: "2026-01-16T01:00:00Z",
      },
      {
        type: "activity",
        id: "act-2b",
        actor_type: "member",
        actor_id: "user-1",
        action: "description_updated",
        details: {},
        created_at: "2026-01-16T02:00:00Z",
      },
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "user-1",
        content: "Talking it through",
        parent_id: null,
        created_at: "2026-01-17T00:00:00Z",
        updated_at: "2026-01-17T00:00:00Z",
        comment_type: "comment",
      },
      {
        type: "activity",
        id: "act-3",
        actor_type: "member",
        actor_id: "user-1",
        action: "due_date_changed",
        details: { to: "2026-02-01T00:00:00Z" },
        created_at: "2026-01-18T00:00:00Z",
      },
    ] as TimelineEntry[]);

    renderIssueDetail();

    // Single creation activity and trailing activity render directly without collapse headers.
    await waitFor(() => {
      expect(screen.getByText(/set due date to/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/created this issue/i)).toBeInTheDocument();
    expect(screen.queryByText("1 activity")).not.toBeInTheDocument();

    // Older 3-activity block folds with a semantic summary (status highlight + total count).
    const summaryButton = screen.getByRole("button", { name: /Status: In Progress.*3 activities/i });
    expect(summaryButton).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(/changed status/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/changed priority/i)).not.toBeInTheDocument();

    // Clicking the summary expands all entries in place.
    fireEvent.click(summaryButton);
    await waitFor(() => {
      expect(screen.getByText(/changed status/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/changed priority/i)).toBeInTheDocument();
    expect(screen.getByText(/updated the description/i)).toBeInTheDocument();
  });

  it("keeps a non-trailing 3+ block collapsed even when it holds a squad handoff", async () => {
    // A handoff is posted as a comment that names the next owner, and the
    // header shows who holds the issue now, so an older 3+ block with a handoff
    // folds like any other (#11908, MUL-10723).
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-handoff",
        actor_type: "agent",
        actor_id: "agent-1",
        action: "squad_handoff",
        details: { kind: "member", to_type: "member", to_id: "user-1" },
        created_at: "2026-01-16T00:00:00Z",
      },
      {
        type: "activity",
        id: "act-status",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "todo", to: "in_progress" },
        created_at: "2026-01-16T01:00:00Z",
      },
      {
        type: "activity",
        id: "act-desc",
        actor_type: "member",
        actor_id: "user-1",
        action: "description_updated",
        details: {},
        created_at: "2026-01-16T02:00:00Z",
      },
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "user-1",
        content: "Talking it through",
        parent_id: null,
        created_at: "2026-01-17T00:00:00Z",
        updated_at: "2026-01-17T00:00:00Z",
        comment_type: "comment",
      },
      {
        type: "activity",
        id: "act-due",
        actor_type: "member",
        actor_id: "user-1",
        action: "due_date_changed",
        details: { to: "2026-02-01T00:00:00Z" },
        created_at: "2026-01-18T00:00:00Z",
      },
    ] as TimelineEntry[]);

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText(/set due date to/i)).toBeInTheDocument();
    });
    const summaryButton = screen.getByRole("button", { name: /3 activities/i });
    expect(summaryButton).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(/handed off to/i)).not.toBeInTheDocument();

    fireEvent.click(summaryButton);
    await waitFor(() => {
      expect(screen.getByText(/handed off to/i)).toBeInTheDocument();
    });
  });

  // Duplicate marks (MUL-7349) name another issue; the identifier is a link
  // to it, and a mark removed because its original was deleted is plain text.
  it("links a duplicate mark to the issue it names", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-dup-marked",
        actor_type: "member",
        actor_id: "user-1",
        action: "duplicate_marked",
        details: { original_id: "issue-9", original_identifier: "MUL-9" },
        created_at: "2026-01-16T00:00:00Z",
      },
      {
        type: "activity",
        id: "act-dup-unmarked",
        actor_type: "member",
        actor_id: "user-1",
        action: "duplicate_unmarked",
        details: { original_id: "issue-8", original_identifier: "MUL-8", reason: "original_deleted" },
        created_at: "2026-01-16T00:00:30Z",
      },
      {
        type: "activity",
        id: "act-dup-reopened",
        actor_type: "member",
        actor_id: "user-1",
        action: "duplicate_unmarked",
        details: { original_id: "issue-9", original_identifier: "MUL-9", to: "todo" },
        created_at: "2026-01-16T00:01:00Z",
      },
    ]);
    renderIssueDetail();

    const links = await screen.findAllByRole("link", { name: "MUL-9" });
    expect(links[0]?.getAttribute("href")).toBe("/test/issues/issue-9");
    expect(screen.getByText(/^marked this issue as a duplicate of/i)).toBeInTheDocument();
    expect(screen.getByText(/removed the duplicate mark \(MUL-8 was deleted\)/i)).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "MUL-8" })).not.toBeInTheDocument();
    // Reopening replaces the status row, so the unmarked row says where it went.
    expect(screen.getByText(/and moved it to Todo/i)).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "MUL-9" })).toHaveLength(2);
  });

  // MUL-7429: an automatic status change says why, and the per-issue switch
  // shows on the timeline.
  it("explains PR merge automation activity", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-pr-done",
        actor_type: "system",
        actor_id: null,
        action: "status_changed",
        details: { from: "in_progress", to: "done", source: "pr_automation", pull_requests: "#12, #19" },
        created_at: "2026-01-18T00:00:00Z",
      },
      {
        type: "activity",
        id: "act-pr-off",
        actor_type: "member",
        actor_id: "user-1",
        action: "pr_auto_complete_changed",
        details: { disabled: true },
        created_at: "2026-01-18T01:00:00Z",
      },
    ] as unknown as TimelineEntry[]);

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText(/after every linked PR merged \(#12, #19\)/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/set this issue to keep its status when PRs merge/i)).toBeInTheDocument();
  });

  // MUL-7680: the child-done system rule's comment is the woken agent's
  // instruction; people read one timeline line that can reveal it.
  it("renders activity rows with unknown status values without crashing", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-unknown-status",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "todo", to: "mystery_status" },
        created_at: "2026-01-18T00:00:00Z",
      },
    ] as TimelineEntry[]);

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText(/from Todo to mystery_status/i)).toBeInTheDocument();
    });
  });

  // -------------------------------------------------------------------------
  // MUL-6413 — the activity glyph is per CATEGORY, so a move into a custom
  // status drew the icon of the built-in it sits beside: "In Review → Awaiting
  // Response" repainted identically and read as though nothing had moved.
  // Colour is what carries a custom status's own identity.
  // -------------------------------------------------------------------------

  const IN_REVIEW_BUILT_IN: IssueStatusEntry = {
    id: "in_review",
    workspace_id: "ws-1",
    key: "in_review",
    name: "In Review",
    description: "",
    category: "started",
    color: "#8b5cf6",
    is_system: true,
    position: 0,
    archived_at: null,
    created_at: "",
    updated_at: "",
  };

  const AWAITING_RESPONSE: IssueStatusEntry = {
    ...IN_REVIEW_BUILT_IN,
    id: "awaiting_response",
    key: "awaiting_response",
    name: "Awaiting Response",
    color: "#ff0000",
    is_system: false,
    position: 1,
  };

  function statusChangeIcon(to: string): SVGElement {
    const row = screen.getByText(new RegExp(`to ${to}$`, "i")).closest("div")
      ?.parentElement;
    const icon = row?.querySelector("svg");
    if (!icon) throw new Error(`no status glyph for the "${to}" activity row`);
    return icon;
  }

  it("paints a status-change activity in the custom status's own colour", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-custom-status",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "in_review", to: "awaiting_response" },
        created_at: "2026-01-18T00:00:00Z",
      },
    ] as TimelineEntry[]);

    renderIssueDetailWithStatusCatalog([IN_REVIEW_BUILT_IN, AWAITING_RESPONSE]);

    await waitFor(() => {
      expect(
        screen.getByText(/from In Review to Awaiting Response/i),
      ).toBeInTheDocument();
    });
    expect(statusChangeIcon("Awaiting Response").style.color).toBe("var(--palette-red, #ff0000)");
  });

  it("leaves a built-in status-change activity on its semantic token colour", async () => {
    // The catalog seeds a colour for the built-ins too, but those are theme
    // tokens in the UI — painting the seeded hex would hard-code one theme.
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity",
        id: "act-built-in-status",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "in_progress", to: "in_review" },
        created_at: "2026-01-18T00:00:00Z",
      },
    ] as TimelineEntry[]);

    renderIssueDetailWithStatusCatalog([IN_REVIEW_BUILT_IN, AWAITING_RESPONSE]);

    await waitFor(() => {
      expect(screen.getByText(/from In Progress to In Review/i)).toBeInTheDocument();
    });
    const icon = statusChangeIcon("In Review");
    expect(icon.style.color).toBe("");
    expect(icon.getAttribute("class")).toContain("text-status-in-review");
  });

  it("truncates the trailing activity block to the most recent 4 entries with a show-more toggle", async () => {
    // 10 activities, all in the trailing block (no comment after them, so it's
    // the trailing block by definition). Alternating action types so the
    // 2-minute coalesce window never merges consecutive entries — we end up
    // with 10 distinct rows.
    const trailingBlock: TimelineEntry[] = [
      { type: "activity", id: "act-1", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "todo", to: "in_progress" }, created_at: "2026-01-18T00:00:00Z" },
      { type: "activity", id: "act-2", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "low", to: "medium" }, created_at: "2026-01-18T00:01:00Z" },
      { type: "activity", id: "act-3", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "in_progress", to: "in_review" }, created_at: "2026-01-18T00:02:00Z" },
      { type: "activity", id: "act-4", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "medium", to: "high" }, created_at: "2026-01-18T00:03:00Z" },
      { type: "activity", id: "act-5", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "in_review", to: "done" }, created_at: "2026-01-18T00:04:00Z" },
      { type: "activity", id: "act-6", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "high", to: "urgent" }, created_at: "2026-01-18T00:05:00Z" },
      { type: "activity", id: "act-7", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "done", to: "blocked" }, created_at: "2026-01-18T00:06:00Z" },
      { type: "activity", id: "act-8", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "urgent", to: "low" }, created_at: "2026-01-18T00:07:00Z" },
      { type: "activity", id: "act-9", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "blocked", to: "todo" }, created_at: "2026-01-18T00:08:00Z" },
      { type: "activity", id: "act-10", actor_type: "member", actor_id: "user-1", action: "due_date_changed", details: { to: "2026-02-01T00:00:00Z" }, created_at: "2026-01-18T00:09:00Z" },
    ] as TimelineEntry[];
    mockApiObj.listTimeline.mockResolvedValue(trailingBlock);

    renderIssueDetail();

    // In the truncated default state the collapse header stays hidden —
    // "Show 6 more activities" is the only fold control.
    await waitFor(() => {
      expect(screen.getByText("Show 6 more activities")).toBeInTheDocument();
    });
    expect(screen.queryByText("10 activities")).not.toBeInTheDocument();

    // Only the 4 most recent entries (act-7..act-10) are rendered by default.
    expect(screen.getByText(/from Done to Blocked/i)).toBeInTheDocument(); // act-7
    expect(screen.getByText(/set due date to/i)).toBeInTheDocument(); // act-10
    expect(screen.queryByText(/from Todo to In Progress/i)).not.toBeInTheDocument(); // act-1
    expect(screen.queryByText(/from High to Urgent/i)).not.toBeInTheDocument(); // act-6

    // Clicking the toggle reveals the older entries in place and brings the
    // semantic summary header back so the user can fold the block.
    fireEvent.click(screen.getByText("Show 6 more activities"));
    await waitFor(() => {
      expect(screen.getByText(/from Todo to In Progress/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/from Low to Medium/i)).toBeInTheDocument();
    expect(screen.getByText(/set due date to/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /10 activities/i })).toBeInTheDocument();
    expect(screen.queryByText(/Show \d+ more activit/i)).not.toBeInTheDocument();
  });

  it("shows a short trailing block (4 or fewer entries) directly with no header or show-more toggle", async () => {
    const trailingBlock: TimelineEntry[] = [
      { type: "activity", id: "act-1", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "todo", to: "in_progress" }, created_at: "2026-01-18T00:00:00Z" },
      { type: "activity", id: "act-2", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "low", to: "high" }, created_at: "2026-01-18T00:01:00Z" },
      { type: "activity", id: "act-3", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "in_progress", to: "in_review" }, created_at: "2026-01-18T00:02:00Z" },
      { type: "activity", id: "act-4", actor_type: "member", actor_id: "user-1", action: "due_date_changed", details: { to: "2026-02-01T00:00:00Z" }, created_at: "2026-01-18T00:03:00Z" },
    ] as TimelineEntry[];
    mockApiObj.listTimeline.mockResolvedValue(trailingBlock);

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText(/set due date to/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/from Todo to In Progress/i)).toBeInTheDocument();
    expect(screen.getByText(/from Low to High/i)).toBeInTheDocument();
    expect(screen.getByText(/from In Progress to In Review/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /4 activities/i })).not.toBeInTheDocument();
    expect(screen.queryByText(/Show \d+ more activit/i)).not.toBeInTheDocument();
  });

  it("expanding a non-trailing block shows every entry — only the trailing block truncates older ones", async () => {
    // Non-trailing block (10 activities) + comment + trailing block (1 activity).
    // Manually expanding the older block must reveal all 10 entries — the
    // truncate-to-8 rule applies only to the trailing block.
    const timeline: TimelineEntry[] = [
      { type: "activity", id: "old-1", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "backlog", to: "todo" }, created_at: "2026-01-16T00:00:00Z" },
      { type: "activity", id: "old-2", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "none", to: "low" }, created_at: "2026-01-16T00:01:00Z" },
      { type: "activity", id: "old-3", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "todo", to: "in_progress" }, created_at: "2026-01-16T00:02:00Z" },
      { type: "activity", id: "old-4", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "low", to: "medium" }, created_at: "2026-01-16T00:03:00Z" },
      { type: "activity", id: "old-5", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "in_progress", to: "in_review" }, created_at: "2026-01-16T00:04:00Z" },
      { type: "activity", id: "old-6", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "medium", to: "high" }, created_at: "2026-01-16T00:05:00Z" },
      { type: "activity", id: "old-7", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "in_review", to: "done" }, created_at: "2026-01-16T00:06:00Z" },
      { type: "activity", id: "old-8", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "high", to: "urgent" }, created_at: "2026-01-16T00:07:00Z" },
      { type: "activity", id: "old-9", actor_type: "member", actor_id: "user-1", action: "status_changed", details: { from: "done", to: "blocked" }, created_at: "2026-01-16T00:08:00Z" },
      { type: "activity", id: "old-10", actor_type: "member", actor_id: "user-1", action: "priority_changed", details: { from: "urgent", to: "low" }, created_at: "2026-01-16T00:09:00Z" },
      {
        type: "comment", id: "comment-mid", actor_type: "member", actor_id: "user-1",
        content: "Splitting the blocks", parent_id: null,
        created_at: "2026-01-17T00:00:00Z", updated_at: "2026-01-17T00:00:00Z",
        comment_type: "comment",
      },
      { type: "activity", id: "last-1", actor_type: "member", actor_id: "user-1", action: "due_date_changed", details: { to: "2026-02-01T00:00:00Z" }, created_at: "2026-01-18T00:00:00Z" },
    ] as TimelineEntry[];
    mockApiObj.listTimeline.mockResolvedValue(timeline);

    renderIssueDetail();

    // The older block defaults to collapsed; its summary reports 10.
    await waitFor(() => {
      expect(screen.getByText("10 activities")).toBeInTheDocument();
    });
    // None of the older entries are rendered before expansion.
    expect(screen.queryByText(/from Backlog to Todo/i)).not.toBeInTheDocument();

    // Expand the older block by clicking its summary line.
    fireEvent.click(screen.getByText("10 activities"));

    // Every one of the 10 entries should now be visible — even though the
    // block has more than 8 entries, the truncate-to-8 rule does not apply
    // to non-trailing blocks, so no "Show N more activities" line appears.
    await waitFor(() => {
      expect(screen.getByText(/from Backlog to Todo/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/from No priority to Low/i)).toBeInTheDocument();
    expect(screen.getByText(/from Todo to In Progress/i)).toBeInTheDocument();
    expect(screen.getByText(/from Low to Medium/i)).toBeInTheDocument();
    expect(screen.getByText(/from In Progress to In Review/i)).toBeInTheDocument();
    expect(screen.getByText(/from Medium to High/i)).toBeInTheDocument();
    expect(screen.getByText(/from In Review to Done/i)).toBeInTheDocument();
    expect(screen.getByText(/from High to Urgent/i)).toBeInTheDocument();
    expect(screen.getByText(/from Done to Blocked/i)).toBeInTheDocument();
    expect(screen.getByText(/from Urgent to Low/i)).toBeInTheDocument();
    expect(screen.queryByText(/Show \d+ more activit/i)).not.toBeInTheDocument();
  });

  it("does not mount offscreen reply bodies in a long discussion", async () => {
    vi.stubGlobal("IntersectionObserver", class {
      observe() {} unobserve() {} disconnect() {}
    });
    const root = { ...mockTimeline[0]!, id: "long-thread-root", parent_id: null, content: "Long discussion root" };
    const replies = Array.from({ length: 200 }, (_, index) => ({
      ...root, id: `offscreen-reply-${index}`, parent_id: root.id, content: `Offscreen body ${index}`,
    }));
    mockApiObj.listTimeline.mockResolvedValue([root, ...replies]);
    mockApiObj.listTasksByIssue.mockResolvedValue([]);
    try {
      renderIssueDetail();
      await screen.findByText("Long discussion root");
      expect(document.getElementById("comment-offscreen-reply-199")).not.toBeNull();
      expect(screen.queryByText("Offscreen body 199")).toBeNull();
      expect(readonlyContentRenders.filter((body) => body.startsWith("Offscreen body"))).toHaveLength(0);
    } finally { vi.unstubAllGlobals(); }
  });

});
