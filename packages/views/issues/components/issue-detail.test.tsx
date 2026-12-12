import {
  TEST_RESOURCES,
  mockViewport,
  mockSidebarPanel,
  mockLocalDirectoryHint,
  contentEditorMounts,
  descriptionSelectionAction,
  mockApiObj,
  scrollIntoViewIndexSpy,
  mockVirtualWindow,
  mockOpenModal,
  mockIssue,
  mockTimeline,
  READING_COLUMN_SELECTOR,
  createTestQueryClient,
  renderIssueDetail,
  hasHighlightedComment,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail } from "./issue-detail";
import { IssuePeekHost } from "./issue-peek";
import { useIssuePeekActions } from "../surface/peek-context";
import { describe, it, expect, vi, beforeEach, afterEach, onTestFinished } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Attachment, Issue, Label, TimelineEntry } from "@multica/core/types";
import { configStore } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueKeys, issueListOptions } from "@multica/core/issues/queries";
import { MAX_MARKDOWN_CHARS } from "../../rich-content/markdown-limit";
import { onIssueLabelsChanged, onIssueUpdated } from "@multica/core/issues/ws-updaters";
import { createQueryClient } from "@multica/core/query-client";
import { ApiError } from "@multica/core/api/client";
import { useAppearanceStore } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import { issueTextKey, setUnsavedIssueText } from "@multica/core/issues/stores/unsaved-issue-text-store";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { timelineJumpFor } from "./timeline-jump";
import { ScrollRestorationProvider, type ScrollRestorationAdapter } from "../../platform";

describe("IssueDetail (shared)", () => {
  beforeEach(() => {
    resetIssueDetailTestState();
  });

  it("passes the issue's agent assignment to the local-directory hint", async () => {
    const agent = { id: "agent-vue", name: "Vue developer", runtime_id: "runtime-vue" };
    mockApiObj.getIssue.mockResolvedValue({
      ...mockIssue,
      project_id: "proj-1",
      assignee_type: "agent",
      assignee_id: agent.id,
    });
    mockApiObj.getProject.mockResolvedValue({ id: "proj-1", name: "Demo" });
    mockApiObj.listAgents.mockResolvedValue([agent]);

    renderIssueDetail();

    await waitFor(() => expect(mockLocalDirectoryHint).toHaveBeenCalledWith({
      projectId: "proj-1",
      assignedAgent: agent,
    }));
  });

  it("counts comment files as deliverables, a re-upload once as v2, never the description's (MUL-7649)", async () => {
    const file = (id: string, over: Partial<Attachment>): Attachment => ({
      id,
      workspace_id: "ws-1",
      issue_id: "issue-1",
      comment_id: null,
      chat_session_id: null,
      chat_message_id: null,
      uploader_type: "agent",
      uploader_id: "agent-1",
      filename: "report.md",
      url: `https://cdn.example.test/${id}`,
      download_url: `https://cdn.example.test/${id}`,
      markdown_url: `https://cdn.example.test/${id}`,
      content_type: "text/markdown",
      size_bytes: 2048,
      created_at: "2026-01-16T00:00:00Z",
      ...over,
    });
    const brief = file("brief", { filename: "brief.pdf", content_type: "application/pdf", uploader_type: "member" });
    const v1 = file("report-v1", { comment_id: "comment-1" });
    const v2 = file("report-v2", { comment_id: "comment-2", created_at: "2026-01-17T00:00:00Z" });
    mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, description: "!file[brief.pdf](https://cdn.example.test/brief)" });
    mockApiObj.listAttachments.mockResolvedValue([brief, v1, v2]);
    mockApiObj.listTimeline.mockResolvedValue([
      { ...mockTimeline[0]!, attachments: [v1] },
      { ...mockTimeline[1]!, attachments: [v2] },
    ]);

    renderIssueDetail();

    const header = await screen.findByRole("button", { name: /^Deliverables/ });
    expect(screen.getByRole("button", { name: "report.md, version 2" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "View 1 deliverable" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "brief.pdf" })).toBeNull();
    fireEvent.click(header);
    expect(header).toHaveTextContent("1");
  });

  it("keeps images from comments outside the loaded history in deliverables", async () => {
    const image: Attachment = { id: "historical-chart", workspace_id: "ws-1", issue_id: "issue-1", comment_id: "older-comment",
      chat_session_id: null, chat_message_id: null, uploader_type: "agent", uploader_id: "agent-1",
      filename: "historical-chart.png", content_type: "image/png", size_bytes: 100,
      url: "/chart.png", download_url: "/chart.png", markdown_url: "/chart.png", created_at: "2026-01-01T00:00:00Z",
      comment_author_type: "agent", comment_author_id: "agent-1", comment_created_at: "2026-01-01T00:00:00Z" };
    mockApiObj.listTimeline.mockResolvedValue([]);
    // The issue attachment list alone supplies the historical file and its origin.
    mockApiObj.listAttachments.mockResolvedValue([image]);
    const root = {
      id: "older-root", issue_id: "issue-1", author_type: "agent", author_id: "agent-1",
      content: "Historical image discussion", type: "comment", parent_id: null,
      created_at: image.created_at, updated_at: image.created_at, reactions: [], attachments: [],
      resolved_at: null, resolved_by_type: null, resolved_by_id: null,
    };
    mockApiObj.listComments.mockResolvedValue([root, {
      ...root, id: "older-comment", parent_id: root.id,
      content: "Historical chart explanation", attachments: [image],
    }]);
    renderIssueDetail();
    expect(await screen.findByRole("button", { name: "historical-chart.png" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "View 1 deliverable" }));
    expect(await screen.findByTitle("historical-chart.png")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Show in comments" })).toBeInTheDocument();
    expect(mockApiObj.listComments).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Show in comments" }));
    await waitFor(() => expect(hasHighlightedComment(
      document.getElementById("comment-older-comment"),
    )).toBe(true));
    expect(mockApiObj.listComments).toHaveBeenCalledWith("issue-1", { thread: "older-comment" });
    expect(screen.getByText("Historical chart explanation")).toBeInTheDocument();
    expect(screen.queryByRole("dialog", { name: /deliverables$/ })).toBeNull();
  });

  it.each([100, 1200])("keeps a %i-pixel deliverable reply visible while the virtual list corrects its size", async (height) => {
    mockVirtualWindow.enabled = true;
    mockVirtualWindow.holdAtIndex = true;
    mockVirtualWindow.targetId = "image-reply";
    mockVirtualWindow.targetHeight = height;
    const history = Array.from({ length: 120 }, (_, index) => ({
      ...mockTimeline[0]!, id: `history-${index}`, parent_id: null, source_task_id: undefined,
      content: `Historical comment ${index}`,
      created_at: new Date(Date.UTC(2026, 0, 1, 0, index)).toISOString(),
    }));
    const root = history[115]!;
    const image: Attachment = { id: "deep-image", workspace_id: "ws-1", issue_id: "issue-1",
      comment_id: "image-reply", chat_session_id: null, chat_message_id: null,
      uploader_type: "agent", uploader_id: "agent-1", filename: "deep-image.png",
      content_type: "image/png", size_bytes: 100, url: "/image.png", download_url: "/image.png",
      markdown_url: "/image.png", created_at: root.created_at };
    mockApiObj.listTimeline.mockResolvedValue([...history, {
      ...root, id: "image-reply", parent_id: root.id, content: "Deep image explanation", attachments: [image],
    }]);
    mockApiObj.listTasksByIssue.mockResolvedValue([]);
    // A role query over the whole issue page recomputes jsdom styles and
    // accessible names for every button after each render (~100ms a query
    // locally), so find the rail button by its label and scope the dialog's.
    const showInComments = async () => {
      fireEvent.click(await screen.findByLabelText("View 1 deliverable"));
      const overview = await screen.findByRole("dialog", { name: /deliverables$/ });
      fireEvent.click(within(overview).getByRole("button", { name: "Show in comments" }));
    };
    renderIssueDetail();
    await showInComments();
    await waitFor(() => expect(hasHighlightedComment(
      document.getElementById("comment-image-reply"),
    )).toBe(true));
    await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 150)); });
    expect(mockVirtualWindow.scrollParent?.scrollTop).toBe(height === 100 ? 200 : 234);
    expect(document.querySelectorAll('[id^="comment-history-"]').length).toBeLessThanOrEqual(8);
    expect(mockApiObj.listComments).not.toHaveBeenCalled();
    const jumps = scrollIntoViewIndexSpy.mock.calls.length;
    await showInComments();
    await waitFor(() => expect(scrollIntoViewIndexSpy.mock.calls.length).toBeGreaterThan(jumps));
    // Mounting the full page over a 121-entry timeline ran up to 4s on loaded
    // CI shards, against the default 5s budget; nothing here times that work.
  }, 15_000);

  it("finds text in comments the timeline has not mounted, without mounting the history (MUL-9538)", async () => {
    mockVirtualWindow.enabled = true;
    const history = Array.from({ length: 40 }, (_, index) => ({
      ...mockTimeline[0]!, id: `history-${index}`, parent_id: null, source_task_id: undefined,
      content: index === 30 ? "The **needle** is in this one" : `Historical comment ${index}`,
      created_at: new Date(Date.UTC(2026, 0, 1, 0, index)).toISOString(),
    }));
    mockApiObj.listTimeline.mockResolvedValue(history);
    mockApiObj.listTasksByIssue.mockResolvedValue([]);
    // Find only answers in a visible page; jsdom lays nothing out.
    const rects = vi.spyOn(HTMLElement.prototype, "getClientRects")
      .mockReturnValue([new DOMRect(0, 0, 1, 1)] as unknown as DOMRectList);
    // jsdom's user agent names the host OS, which would make the find chord
    // Cmd+F on a Mac host.
    configureShortcutPlatform("linux");
    try {
      renderIssueDetail();
      await screen.findByText("Historical comment 0");

      fireEvent.keyDown(document, { key: "f", code: "KeyF", ctrlKey: true });
      fireEvent.change(await screen.findByRole("textbox", { name: "Find in issue..." }), { target: { value: "needle" } });

      // Counted from the comment's Markdown while it is not mounted.
      await waitFor(() => expect(screen.getByRole("search")).toHaveTextContent("1/1"));
      // Landing on it mounts that comment, not the history before it.
      await waitFor(() => expect(scrollIntoViewIndexSpy).toHaveBeenCalledWith(expect.objectContaining({ index: 30 })));
      await waitFor(() => expect(document.getElementById("comment-history-30")).not.toBeNull());
      expect(document.querySelectorAll('[id^="comment-history-"]').length).toBeLessThanOrEqual(8);
      expect(screen.getByTestId("virtuoso-mock")).toBeInTheDocument();
    } finally {
      rects.mockRestore();
      configureShortcutPlatform(null);
    }
  });

  it("opens source-context creation from both a root comment and a reply", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      { ...mockTimeline[0], id: "source-root", parent_id: null },
      { ...mockTimeline[1], id: "source-reply", parent_id: "source-root" },
    ]);
    const { container } = renderIssueDetail();
    await screen.findByText("Started working on this");

    const menuButton = (commentId: string) => Array.from(
      container.querySelectorAll<HTMLButtonElement>('button[aria-label="Comment actions"]'),
    )
      .find((button): button is HTMLButtonElement => button?.closest("[id^='comment-']")?.id === `comment-${commentId}`);
    await waitFor(() => expect(menuButton("source-root")).toBeTruthy());
    await waitFor(() => expect(menuButton("source-reply")).toBeTruthy());

    fireEvent.click(menuButton("source-root")!);
    const branchAction = await screen.findByText("Create sub-issue from here");
    expect(branchAction.closest('[role="menuitem"]')?.querySelector(".icon-message-square-plus")).toBeInTheDocument();
    fireEvent.click(branchAction);
    expect(mockOpenModal).toHaveBeenLastCalledWith("create-issue", expect.objectContaining({
      anchor_comment_id: "source-root",
      parent_issue_id: "issue-1",
    }));

    fireEvent.click(menuButton("source-reply")!);
    fireEvent.click(await screen.findByText("Create sub-issue from here"));
    expect(mockOpenModal).toHaveBeenLastCalledWith("create-issue", expect.objectContaining({
      anchor_comment_id: "source-reply",
      parent_issue_id: "issue-1",
    }));
  });

  it("does not offer source-context creation for system comments", async () => {
    mockApiObj.listTimeline.mockResolvedValue([{
      ...mockTimeline[0],
      id: "system-comment",
      comment_type: "system",
    }]);
    const { container } = renderIssueDetail();
    await screen.findByText("Started working on this");

    const menuButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>('button[aria-label="Comment actions"]'),
    ).find((button) => button.closest("[id^='comment-']")?.id === "comment-system-comment");
    expect(menuButton).toBeTruthy();
    fireEvent.click(menuButton!);

    expect(screen.queryByText("Create sub-issue from here")).not.toBeInTheDocument();
  });

  it("keeps an embedded host's sidebar closed while loading", () => {
    mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
    const queryClient = createTestQueryClient();
    const view = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" defaultSidebarOpen={false} />
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect(view.container.querySelector(".w-80.border-l")).toBeNull();
    view.unmount();
    queryClient.clear();
  });

  it("shows loading skeleton while data is loading", () => {
    // Make the API hang to keep loading state
    mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
    renderIssueDetail();

    expect(
      screen.getAllByRole("generic").some((el) => el.getAttribute("data-slot") === "skeleton"),
    ).toBe(true);
  });

  it("sizes the skeleton and the loaded column from the same reading container", async () => {
    // The column's cap is relative to its scroller (`cqi`), so both scrollers
    // have to be the container or the skeleton and the loaded column resolve
    // the same clamp against different widths and jump when content mounts.
    mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
    const loadingRender = renderIssueDetail();
    const skeletonColumn = loadingRender.container.querySelector(READING_COLUMN_SELECTOR);
    expect(skeletonColumn).toBeTruthy();
    expect(skeletonColumn!.parentElement).toHaveClass("@container");
    loadingRender.unmount();

    mockApiObj.getIssue.mockResolvedValue(mockIssue);
    const { container } = renderIssueDetail();
    await waitFor(() => {
      expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    });
    const column = container.querySelector(READING_COLUMN_SELECTOR);
    expect(column).toBeTruthy();
    expect(column!.parentElement).toHaveClass("@container");
  });

  it("gives the skeleton the same horizontal gutters as the loaded column", async () => {
    // The skeleton is the loaded column's stand-in, so a gutter change has to
    // land on both or the column jumps sideways at the moment the issue
    // arrives. Horizontal only: the loaded column also reserves the chat
    // launcher's corner at its bottom, which the skeleton has no scroll to
    // reach.
    const horizontalGutters = (el: Element | null) =>
      (el?.className ?? "")
        .split(/\s+/)
        .filter((cls) => /(^|:)px-/.test(cls))
        .sort();

    mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
    const loadingRender = renderIssueDetail();
    const skeletonGutters = horizontalGutters(
      loadingRender.container.querySelector(READING_COLUMN_SELECTOR),
    );
    loadingRender.unmount();

    mockApiObj.getIssue.mockResolvedValue(mockIssue);
    const { container } = renderIssueDetail();
    await waitFor(() => {
      expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    });

    // Non-empty guard: without it a renamed column class passes vacuously.
    expect(skeletonGutters.length).toBeGreaterThan(0);
    expect(skeletonGutters).toEqual(
      horizontalGutters(container.querySelector(READING_COLUMN_SELECTOR)),
    );
  });

  it("wires the description selection toolbar to annotation collection", async () => {
    renderIssueDetail();
    await screen.findByDisplayValue("Add JWT auth to the backend");
    expect(descriptionSelectionAction.current?.label).toBe("Add to comment");
    expect(descriptionSelectionAction.current?.onSelect).toBeTypeOf("function");
  });

  it("renders issue title and description after loading", async () => {
    renderIssueDetail();

    // The description is the one eager editor: keeping one renderer avoids the
    // layout jump caused by swapping a long react-markdown tree for ProseMirror.
    // Title and comment/reply composers remain readonly-first.
    expect(await screen.findByDisplayValue("Add JWT auth to the backend")).toBeInTheDocument();
    expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    expect(screen.queryByTestId("title-editor")).not.toBeInTheDocument();
    expect(screen.getAllByTestId("rich-text-editor")).toHaveLength(1);
    expect(contentEditorMounts.count).toBe(1);
  });

  it("shows a list row until the detail loads, without storing it as the detail", async () => {
    const sourceContext: NonNullable<Issue["source_context"]> = {
      id: "context-1",
      version: 1,
      usage: "read_only_historical_background",
      captured_at: "2026-08-21T12:00:00Z",
      display_state: "unchanged",
      source_issue_state: "unchanged",
      comment_thread_state: "unchanged",
      anchor_comment_state: "available",
      can_open_current_source: true,
      current_source: {
        issue_id: "source-issue",
        anchor_comment_id: "source-comment",
        identifier: "TES-7",
      },
      source_author_state: [],
      snapshot: {
        version: 1,
        captured_by_user_id: "user-1",
        captured_at: "2026-08-21T12:00:00Z",
        source_issue: {
          id: "source-issue",
          identifier: "TES-7",
          number: 7,
          title: "Source issue",
          description: "Source description",
          created_at: "2026-08-20T00:00:00Z",
          updated_at: "2026-08-21T00:00:00Z",
          revision: 2,
          attachments: [],
        },
        anchor_comment_id: "source-comment",
        comment_thread: [
          {
            id: "source-comment",
            parent_id: null,
            type: "comment",
            content: "Source comment",
            author: { type: "member", id: "user-1", name: "Test User" },
            created_at: "2026-08-21T01:00:00Z",
            updated_at: "2026-08-21T01:00:00Z",
            revision: 1,
            attachments: [],
          },
        ],
      },
    };
    const listRow: Issue = {
      ...mockIssue,
      parent_issue_id: "source-issue",
    };
    const authoritativeDetail: Issue = {
      ...listRow,
      source_context: sourceContext,
    };
    const parentIssue: Issue = {
      ...mockIssue,
      id: "source-issue",
      identifier: "TES-7",
      number: 7,
      title: "Source issue",
      parent_issue_id: null,
    };
    const queryClient = new QueryClient({
      defaultOptions: {
        queries: { retry: false, gcTime: 0, staleTime: Infinity },
        mutations: { retry: false },
      },
    });
    queryClient.setQueryData(issueListOptions("ws-1").queryKey, {
      byStatus: { started: { issues: [listRow], total: 1 } },
    });
    let answerDetail!: (issue: Issue) => void;
    const detailAnswer = new Promise<Issue>((resolve) => { answerDetail = resolve; });
    mockApiObj.getIssue.mockImplementation((issueId: string) =>
      issueId === "source-issue" ? Promise.resolve(parentIssue) : detailAnswer,
    );

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByDisplayValue("Add JWT auth to the backend")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Context snapshot" })).not.toBeInTheDocument();
    expect(queryClient.getQueryData(["issues", "ws-1", "detail", "issue-1"])).toBeUndefined();

    answerDetail(authoritativeDetail);
    const snapshotAction = await screen.findByRole("button", { name: "Context snapshot" });
    const summary = snapshotAction.closest<HTMLElement>('[data-slot="source-context-summary"]');
    expect(summary).toHaveTextContent("Sub-issue of");
    expect(within(summary!).getByRole("link", { name: "TES-7 Source issue" })).toBeInTheDocument();
    // The summary replaces the plain parent row rather than adding a second one.
    expect(screen.getAllByText("Sub-issue of")).toHaveLength(1);
    expect(screen.queryByText(/From TES-7/)).not.toBeInTheDocument();
    expect(mockApiObj.getIssue).toHaveBeenCalledWith("issue-1", { workspace: { workspaceId: "ws-1" } });
  });

  describe("reopening an issue already read (MUL-12113)", () => {
    const detailReads = () => mockApiObj.getIssue.mock.calls.filter(([id]) => id === "issue-1").length;

    /** Opens the issue, leaves it, and returns what opens it again. */
    async function readThenLeave() {
      // staleTime matches the app's client.
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } },
      });
      onTestFinished(() => queryClient.clear());
      const open = () =>
        render(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={queryClient}>
              <IssueDetail issueId="issue-1" />
            </QueryClientProvider>
          </I18nProvider>,
        );
      const { unmount } = open();
      await screen.findByDisplayValue("Add JWT auth to the backend");
      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      expect(detailReads()).toBe(1);
      unmount();
      return { queryClient, open };
    }

    it("shows what changed meanwhile without another request", async () => {
      const { queryClient, open } = await readThenLeave();
      onIssueUpdated(queryClient, "ws-1", {
        ...mockIssue,
        title: "Renamed elsewhere",
        description: "Rewritten elsewhere",
        revision: (mockIssue.revision ?? 0) + 1,
      });

      open();
      expect(await screen.findByDisplayValue("Rewritten elsewhere")).toBeInTheDocument();
      expect(screen.getByText("Renamed elsewhere")).toBeInTheDocument();
      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      expect(detailReads()).toBe(1);
    });

    it("reads it again once a reconnect or workspace switch invalidated it", async () => {
      const { queryClient, open } = await readThenLeave();
      await queryClient.invalidateQueries({ queryKey: ["issues", "ws-1"] });
      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, description: "Changed while offline" });

      open();
      expect(await screen.findByDisplayValue("Changed while offline")).toBeInTheDocument();
      expect(detailReads()).toBe(2);
    });
  });

  it("does not report an issue as deleted when only its list row was shown and the read fails", async () => {
    const onDelete = vi.fn();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(issueListOptions("ws-1").queryKey, {
      byStatus: { started: { issues: [mockIssue], total: 1 } },
    });
    mockApiObj.listIssues.mockResolvedValue({ issues: [mockIssue], total: 1 });
    let failRead!: (error: Error) => void;
    mockApiObj.getIssue.mockReturnValue(new Promise((_, reject) => { failRead = reject; }));

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" onDelete={onDelete} />
        </QueryClientProvider>
      </I18nProvider>,
    );
    await screen.findByDisplayValue("Add JWT auth to the backend");
    failRead(new ApiError("Server error", 500, "Internal Server Error"));

    expect(await screen.findByText("Could not load issue.")).toBeInTheDocument();
    expect(onDelete).not.toHaveBeenCalled();
  });

  it("names the parent from its list row without storing that row as the parent's detail", async () => {
    // A list row has no description. Under the parent's detail key it would be
    // read as a hydrated issue by the parent's page and hover card.
    const parentRow: Issue = {
      ...mockIssue,
      id: "parent-1",
      identifier: "TES-7",
      number: 7,
      title: "Parent issue",
      description: null,
    };
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(issueListOptions("ws-1").queryKey, {
      byStatus: { started: { issues: [parentRow], total: 1 } },
    });
    mockApiObj.listIssues.mockResolvedValue({ issues: [parentRow], total: 1 });
    mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, parent_issue_id: "parent-1" });

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect((await screen.findAllByRole("link", { name: /TES-7\s*Parent issue/ })).length).toBeGreaterThan(0);
    expect(queryClient.getQueryData(["issues", "ws-1", "detail", "parent-1"])).toBeUndefined();
    expect(mockApiObj.getIssue).not.toHaveBeenCalledWith("parent-1", expect.anything());
  });

  it("refreshes a parent it already holds in detail when the caches are invalidated", async () => {
    // The parent's page was open earlier, so its detail entry exists, and its
    // title changed while the socket was down. Reconnecting invalidates every
    // issue query; the parent link must follow, not keep the cached title.
    const parentRow: Issue = {
      ...mockIssue,
      id: "parent-1",
      identifier: "TES-7",
      number: 7,
      title: "Old parent title",
      description: null,
    };
    // staleTime matches the app's client: cached entries are only refetched
    // once they are invalidated, never just because a component mounted.
    const queryClient = new QueryClient({
      defaultOptions: {
        queries: { retry: false, gcTime: 0, staleTime: Infinity },
        mutations: { retry: false },
      },
    });
    queryClient.setQueryData(issueListOptions("ws-1").queryKey, {
      byStatus: { started: { issues: [parentRow], total: 1 } },
    });
    queryClient.setQueryData(["issues", "ws-1", "detail", "parent-1"], {
      ...parentRow,
      description: "Parent description",
    });
    let parentTitle = "Old parent title";
    mockApiObj.listIssues.mockImplementation(() =>
      Promise.resolve({ issues: [{ ...parentRow, title: parentTitle }], total: 1 }),
    );
    mockApiObj.getIssue.mockImplementation((issueId: string) =>
      Promise.resolve(
        issueId === "parent-1"
          ? { ...parentRow, title: parentTitle, description: "Parent description" }
          : { ...mockIssue, parent_issue_id: "parent-1" },
      ),
    );

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" />
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect((await screen.findAllByRole("link", { name: /TES-7\s*Old parent title/ })).length).toBeGreaterThan(0);

    parentTitle = "New parent title";
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["issues", "ws-1"] });
    });

    expect((await screen.findAllByRole("link", { name: /TES-7\s*New parent title/ })).length).toBeGreaterThan(0);
    expect(screen.queryByRole("link", { name: /Old parent title/ })).not.toBeInTheDocument();
  });

  it("does not request the issue list when nothing has loaded it (MUL-12118)", async () => {
    const parent: Issue = { ...mockIssue, id: "parent-1", identifier: "TES-7", number: 7, title: "Parent issue" };
    mockApiObj.getIssue.mockImplementation((issueId: string) =>
      Promise.resolve(issueId === "parent-1" ? parent : { ...mockIssue, parent_issue_id: "parent-1" }),
    );
    renderIssueDetail();

    expect((await screen.findAllByRole("link", { name: /TES-7\s*Parent issue/ })).length).toBeGreaterThan(0);
    expect(mockApiObj.listIssues).not.toHaveBeenCalled();
  });

  it("follows a parent named from a loaded list once a reconnect invalidated it", async () => {
    const parentRow: Issue = {
      ...mockIssue,
      id: "parent-1",
      identifier: "TES-7",
      number: 7,
      title: "Old parent title",
      description: null,
    };
    // staleTime matches the app's client.
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } },
    });
    onTestFinished(() => queryClient.clear());
    queryClient.setQueryData(issueListOptions("ws-1").queryKey, {
      byStatus: { started: { issues: [parentRow], total: 1 } },
    });
    mockApiObj.listIssues.mockResolvedValue({ issues: [{ ...parentRow, title: "New parent title" }], total: 1 });
    mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, parent_issue_id: "parent-1" });

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" />
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect((await screen.findAllByRole("link", { name: /TES-7\s*Old parent title/ })).length).toBeGreaterThan(0);

    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ["issues", "ws-1"] });
    });

    expect((await screen.findAllByRole("link", { name: /TES-7\s*New parent title/ })).length).toBeGreaterThan(0);
    expect(screen.queryByRole("link", { name: /Old parent title/ })).not.toBeInTheDocument();
  });

  it("opts the description editor into the unmount flush", async () => {
    // Closing the issue modal must save the description the user last saw —
    // ContentEditor drops pending debounced updates on unmount by default
    // (so cancelled comment drafts aren't resurrected), and only this
    // explicit opt-in keeps a paste-then-close from losing the image
    // markdown and its attachment_ids bind (MUL-3254). The flush behavior
    // itself is covered in content-editor.test.tsx; this pins the wiring.
    renderIssueDetail();

    const description = await screen.findByDisplayValue("Add JWT auth to the backend");
    expect(description).toHaveAttribute("data-flush-on-unmount", "true");
  });

  it("remounts the eager description on issue switch without carrying stale content", async () => {
    // The web route reuses IssueDetail across issues. The keyed description
    // editor must remount atomically for the new issue while the title remains
    // on its cheap stand-in.
    const queryClient = createTestQueryClient();
    const issue2 = {
      ...mockIssue,
      id: "issue-2",
      title: "Second issue",
      description: "Second description",
    };
    // The cache seed marks the data stale, so the query refetches in the
    // background — getIssue must answer per-id or the refetch would clobber
    // issue-2 with issue-1's payload.
    mockApiObj.getIssue.mockImplementation((issueId: string) =>
      Promise.resolve(issueId === "issue-2" ? issue2 : mockIssue),
    );
    // Pre-seed issue-2 so its first render skips the loading skeleton.
    queryClient.setQueryData(["issues", "ws-1", "detail", "issue-2"], issue2);
    const ui = (issueId: string) => (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId={issueId} />
        </QueryClientProvider>
      </I18nProvider>
    );
    const { rerender } = render(ui("issue-1"));

    await screen.findByDisplayValue("Add JWT auth to the backend");
    const mountsBeforeSwitch = contentEditorMounts.count;

    rerender(ui("issue-2"));

    expect(await screen.findByDisplayValue("Second description")).toBeInTheDocument();
    expect(screen.queryByDisplayValue("Add JWT auth to the backend")).not.toBeInTheDocument();
    expect(screen.queryByTestId("title-editor")).not.toBeInTheDocument();
    expect(contentEditorMounts.count).toBe(mountsBeforeSwitch + 1);
  });

  it("renders the identifier in the header as a link to the issue detail page", async () => {
    renderIssueDetail();

    // The title is right below, so the header names only the identifier.
    const leaf = await screen.findByRole("link", { name: "TES-1" });
    expect(leaf).toHaveAttribute("href", "/test/issues/TES-1");
  });

  it("omits the project breadcrumb segment when the issue has no project_id", async () => {
    // Default fixture has project_id: null.
    renderIssueDetail();

    // Leaf renders once loaded; a bare issue has no ancestor crumbs at all.
    await screen.findByRole("link", { name: "TES-1" });

    // Project is never fetched and no project crumb appears.
    expect(mockApiObj.getProject).not.toHaveBeenCalled();
    expect(screen.queryByText("Marketing site refresh")).not.toBeInTheDocument();
  });

  it("renders the project breadcrumb segment when the issue belongs to a project", async () => {
    mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, project_id: "p-1" });
    mockApiObj.getProject.mockResolvedValue({
      id: "p-1",
      workspace_id: "ws-1",
      title: "Marketing site refresh",
      description: null,
      icon: "🚀",
      status: "in_progress",
      priority: "none",
      lead_type: null,
      lead_id: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      issue_count: 0,
      done_count: 0,
      resource_count: 0,
    });

    renderIssueDetail();

    const projectLink = await screen.findByText("Marketing site refresh");
    // The whole project segment is a single AppLink pointing at the project
    // detail route under the active workspace slug.
    expect(projectLink.closest("a")).toHaveAttribute("href", "/test/projects/p-1");
  });

  it("renders properties sidebar with all core rows plus set optional rows", async () => {
    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText("Properties")).toBeInTheDocument();
    });

    // Core rows — always rendered regardless of whether the issue has a value.
    expect(screen.getByText("Status")).toBeInTheDocument();
    expect(screen.getByText("Assignee")).toBeInTheDocument();
    // Project is optional: the fixture has none, so its row waits in the add menu.
    expect(screen.queryByTestId("project-picker")).not.toBeInTheDocument();
    // priority="high" + due_date are set in the fixture, so both optional rows show.
    expect(screen.getByText("Priority")).toBeInTheDocument();
    expect(screen.getByText("Due date")).toBeInTheDocument();
    // No labels are attached in the fixture — the Labels optional row
    // must stay hidden by default.
    expect(screen.queryByText("Labels")).not.toBeInTheDocument();
    // Offered while there is anything left to add.
    expect(screen.getByRole("button", { name: "Add" })).toBeInTheDocument();
  });

  it("hides every optional property row when none are set", async () => {
    // Override the default fixture: nothing optional set.
    mockApiObj.getIssue.mockResolvedValue({
      ...mockIssue,
      priority: "none",
      start_date: null,
      due_date: null,
    });

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText("Properties")).toBeInTheDocument();
    });

    expect(screen.queryByText("Priority")).not.toBeInTheDocument();
    expect(screen.queryByText("Due date")).not.toBeInTheDocument();
    expect(screen.queryByText("Labels")).not.toBeInTheDocument();
    expect(screen.queryByTestId("project-picker")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toBeInTheDocument();
  });

  it("shows labels from the issue and holds custom property rows while their queries load", async () => {
    const label = { id: "l-1", workspace_id: "ws-1", name: "Needs design", color: "#8b5cf6" } as Label;
    mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, labels: [label], properties: { "p-1": "3.8.0" } });
    mockApiObj.listLabelsForIssue.mockReturnValue(new Promise(() => {}));
    let answer!: (value: unknown) => void;
    mockApiObj.listProperties.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
    const { container } = renderIssueDetail();

    const sidebar = () => container.querySelector<HTMLElement>('[data-issue-sidebar-section="properties"]')!;
    await waitFor(() => expect(within(sidebar()).getByText("Needs design")).toBeInTheDocument());
    const rows = () => within(sidebar()).getByText("Status").closest(".grid")!.childElementCount;
    const before = rows();
    await act(async () => {
      answer({ properties: [{ id: "p-1", workspace_id: "ws-1", name: "Release", type: "text", config: {}, position: 0, archived: false }], total: 1 });
    });
    expect(await within(sidebar()).findByText("Release")).toBeInTheDocument();
    expect(rows()).toBe(before);
  });

  describe("labels carried by the issue", () => {
    const design = { id: "l-1", workspace_id: "ws-1", name: "Needs design", color: "#8b5cf6" } as Label;
    const urgent = { id: "l-2", workspace_id: "ws-1", name: "Urgent", color: "#ef4444" } as Label;

    // The app's own client: labels stay fresh until an event says otherwise.
    function renderWithAppClient(queryClient = createQueryClient()) {
      onTestFinished(() => queryClient.clear());
      const { container } = render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" />
          </QueryClientProvider>
        </I18nProvider>,
      );
      const sidebar = () => within(container.querySelector<HTMLElement>('[data-issue-sidebar-section="properties"]')!);
      return { queryClient, sidebar };
    }

    it("shows them without a labels request and follows label events", async () => {
      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, labels: [design], revision: 3 });
      const { queryClient, sidebar } = renderWithAppClient();
      await waitFor(() => expect(sidebar().getByText("Needs design")).toBeInTheDocument());

      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, labels: [urgent], revision: 4 });
      act(() => onIssueLabelsChanged(queryClient, "ws-1", "issue-1", [urgent], 4));
      await waitFor(() => expect(sidebar().getByText("Urgent")).toBeInTheDocument());
      expect(sidebar().queryByText("Needs design")).not.toBeInTheDocument();

      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, labels: [], revision: 5 });
      act(() => onIssueLabelsChanged(queryClient, "ws-1", "issue-1", [], 5));
      await waitFor(() => expect(sidebar().queryByText("Urgent")).not.toBeInTheDocument());
      expect(mockApiObj.listLabelsForIssue).not.toHaveBeenCalled();
    });

    it("shows a list row's labels while the detail loads, then the detail's", async () => {
      let answer!: (issue: Issue) => void;
      mockApiObj.getIssue.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
      const queryClient = createQueryClient();
      queryClient.setQueryData(issueListOptions("ws-1").queryKey, {
        byStatus: { started: { issues: [{ ...mockIssue, labels: [design], revision: 3 }], total: 1 } },
      });
      const { sidebar } = renderWithAppClient(queryClient);
      await waitFor(() => expect(sidebar().getByText("Needs design")).toBeInTheDocument());

      await act(async () => answer({ ...mockIssue, labels: [urgent], revision: 4 }));
      await waitFor(() => expect(sidebar().getByText("Urgent")).toBeInTheDocument());
      expect(sidebar().queryByText("Needs design")).not.toBeInTheDocument();
      expect(mockApiObj.listLabelsForIssue).not.toHaveBeenCalled();
    });
  });

  it("shows the Project row once the issue has a project, and offers it otherwise", async () => {
    mockApiObj.getProject.mockResolvedValue({ id: "proj-1", name: "Demo" });
    mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, project_id: "proj-1" });
    const { unmount } = renderIssueDetail();
    expect(await screen.findByTestId("project-picker")).toBeInTheDocument();
    unmount();

    mockApiObj.getIssue.mockResolvedValue(mockIssue);
    renderIssueDetail();
    fireEvent.click(await screen.findByRole("button", { name: "Add" }));
    expect(await screen.findByRole("menuitem", { name: "Project" })).toBeInTheDocument();
  });

  it("keeps the Properties header free of add and settings buttons", async () => {
    renderIssueDetail();
    const disclosure = await screen.findByRole("button", { name: "Properties" });
    const header = disclosure.parentElement!;
    expect(within(header).queryByRole("button", { name: "Add" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Properties options" })).not.toBeInTheDocument();
    // Folding the section hides the add row with the rest of the grid.
    fireEvent.click(disclosure);
    expect(screen.queryByRole("button", { name: "Add" })).not.toBeInTheDocument();
  });

  it("adds an optional field from the add row and closes its menu", async () => {
    renderIssueDetail();
    fireEvent.click(await screen.findByRole("button", { name: "Add" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Start date" }));
    await waitFor(() => expect(screen.queryByRole("menuitem", { name: "Labels" })).not.toBeInTheDocument());
    expect(screen.getAllByText("Start date")[0]).toBeVisible();
  });

  it("uses a non-resizable layout with the sidebar sheet closed by default on mobile", async () => {
    mockViewport.isMobile = true;

    renderIssueDetail();

    await waitFor(() => {
      expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    });

    expect(screen.queryByTestId("panel-group")).not.toBeInTheDocument();
    expect(screen.queryByText("Properties")).not.toBeInTheDocument();
  });

  // The peek's close button lives in the host's trailing controls, so every
  // state the peek can show must carry them (review of #8886).
  function renderPeek(issueId = "issue-1") {
    const queryClient = createTestQueryClient();
    return render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail
            issueId={issueId}
            variant="peek"
            onDelete={() => {}}
            leadingAction={<span data-testid="peek-nav" />}
            trailingActions={<button type="button">Close preview</button>}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
  }

  it("keeps the peek's host controls and fallback open-full-page link while the issue is loading", () => {
    mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
    renderPeek();
    expect(screen.getByTestId("peek-nav")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Close preview" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open full page" })).toHaveAttribute(
      "href",
      "/test/issues/issue-1",
    );
  });

  it("keeps the peek's host controls and fallback open-full-page link when the issue read fails", async () => {
    mockApiObj.getIssue.mockRejectedValue(new ApiError("Server error", 500, "Internal Server Error"));
    renderPeek("issue-1");
    await waitFor(() => {
      expect(screen.getByText("Could not load issue.")).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "Close preview" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open full page" })).toHaveAttribute(
      "href",
      "/test/issues/issue-1",
    );
  });

  it("keeps the peek's host controls when the issue cannot be loaded", async () => {
    mockApiObj.getIssue.mockRejectedValue(new ApiError("Not found", 404, "Not Found"));
    renderPeek("nonexistent-id");
    await waitFor(() => {
      expect(
        screen.getByText("This issue does not exist or has been deleted in this workspace."),
      ).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "Close preview" })).toBeInTheDocument();
  });

  it("renders the peek variant as one column with property pills and host actions", async () => {
    const queryClient = createTestQueryClient();
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail
            issueId="issue-1"
            variant="peek"
            leadingAction={<span data-testid="peek-nav" />}
            trailingActions={<button type="button">Close preview</button>}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Implement authentication")).toBeInTheDocument();
    });

    // No resizable sidebar: the properties become pills under the title.
    expect(screen.queryByTestId("panel-group")).not.toBeInTheDocument();
    expect(screen.queryByText("Properties")).not.toBeInTheDocument();
    expect(screen.getByTestId("project-picker")).toBeInTheDocument();
    expect(screen.getByText("High")).toBeInTheDocument();
    // The host's controls replace the sidebar toggle.
    expect(screen.getByTestId("peek-nav")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Close preview" })).toBeInTheDocument();
    // The header leaf opens the full issue page via the compact identifier hover link
    // (accessible name includes both identifier and action, no duplicate fallback button once loaded,
    // and trailing arrow stays visible in narrow panes).
    const openLinks = screen.getAllByRole("link", { name: /Open full page/i });
    expect(openLinks).toHaveLength(1);
    const openFullPageLink = screen.getByRole("link", {
      name: `${mockIssue.identifier}: Open full page`,
    });
    expect(openFullPageLink).toHaveAttribute("href", `/test/issues/${mockIssue.identifier}`);
    expect(openFullPageLink).toHaveTextContent(mockIssue.identifier);
    expect(openFullPageLink).not.toHaveTextContent("Implement authentication");
    const arrowIcon = openFullPageLink.querySelector("svg");
    expect(arrowIcon).not.toBeNull();
    expect(arrowIcon?.getAttribute("class") ?? "").not.toContain("@max-[28rem]/issue-header:hidden");

    fireEvent.focus(openFullPageLink);
    await waitFor(() => {
      expect(document.querySelector("[data-slot=tooltip-content]")).toHaveTextContent("Open full page");
    });
  });

  it("reveals the header's clipped identifier and title on hover", async () => {
    const { container } = renderIssueDetail();
    await screen.findByText("Implement authentication");
    const scroller = container.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
    scroller.scrollTop = 200;
    fireEvent.scroll(scroller);

    const link = await screen.findByRole("link", { name: /TES-1\s*Implement authentication/ });
    // jsdom never lays out the header: model the clip the actions leave the leaf.
    const leaf = link.lastElementChild as HTMLElement;
    leaf.style.overflowX = "hidden";
    Object.defineProperties(leaf, {
      scrollWidth: { configurable: true, value: 320 },
      clientWidth: { configurable: true, value: 100 },
    });

    vi.useFakeTimers();
    try {
      fireEvent.pointerEnter(link, { pointerType: "mouse" });
      await act(async () => { vi.advanceTimersByTime(550); });
    } finally {
      vi.useRealTimers();
    }

    expect(document.querySelector("[data-slot=tooltip-content]"))
      .toHaveTextContent(`${mockIssue.identifier} ${mockIssue.title}`);
  });


  it("sends empty description when editor is cleared", async () => {
    renderIssueDetail();

    const editor = await screen.findByDisplayValue("Add JWT auth to the backend");
    fireEvent.change(editor, { target: { value: "" } });

    await waitFor(() => {
      expect(mockApiObj.updateIssue).toHaveBeenCalledWith(
        "issue-1",
        expect.objectContaining({
          description: "",
          description_base: "Add JWT auth to the backend",
        }),
      );
    });
  });

  // PanelDisclosure tests cover the exit animation. Here the closed notice
  // should unmount without waiting for jsdom to deliver animation frames.
  function skipNoticeAnimation() {
    const { reduceMotion } = useAppearanceStore.getState();
    onTestFinished(() => { useAppearanceStore.setState({ reduceMotion }); });
    useAppearanceStore.setState({ reduceMotion: true });
  }

  // Descriptions are last-write-wins (MUL-6971). The baseline still ships as
  // channel-media merge metadata, but a rejected save no longer opens a compare
  // panel — that panel fired on the editor's own autosave and wedged the
  // session, and the title/comment editors keep the compare flow they can
  // actually satisfy.
  it("keeps editing after a failed description save without a compare panel", async () => {
    skipNoticeAnimation();
    mockApiObj.updateIssue.mockRejectedValueOnce({
      body: { code: "revision_conflict" },
    });
    renderIssueDetail();

    const editor = await screen.findByDisplayValue("Add JWT auth to the backend");
    fireEvent.focus(editor);
    fireEvent.change(editor, { target: { value: "My local description" } });

    await waitFor(() =>
      expect(mockApiObj.updateIssue).toHaveBeenCalledWith(
        "issue-1",
        expect.objectContaining({
          description: "My local description",
          description_base: "Add JWT auth to the backend",
        }),
      ),
    );
    // The compare panel's own actions — still rendered for a title conflict,
    // so their absence is about the description, not a missing translation.
    expect(
      screen.queryByRole("button", { name: "Keep my version" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Use the latest version" }),
    ).not.toBeInTheDocument();
    expect(screen.getByDisplayValue("My local description")).toBeVisible();
    expect(await screen.findByTestId("issue-description-unsaved")).toHaveTextContent("Description not saved");

    // The save gate reopened: the next edit still reaches the server.
    mockApiObj.updateIssue.mockResolvedValueOnce({ ...mockIssue, description: "My next description", revision: 4 });
    fireEvent.change(editor, { target: { value: "My next description" } });
    await waitFor(() =>
      expect(mockApiObj.updateIssue).toHaveBeenLastCalledWith(
        "issue-1",
        expect.objectContaining({ description: "My next description" }),
      ),
    );
    await waitFor(() => expect(screen.queryByTestId("issue-description-unsaved")).not.toBeInTheDocument());
    expect(screen.getByDisplayValue("My next description")).toBeVisible();
  });

  it("shows a description that failed to save again on the next visit, until it is discarded", async () => {
    skipNoticeAnimation();
    mockApiObj.updateIssue.mockRejectedValueOnce(new Error("raw server text"));
    const { unmount } = renderIssueDetail();
    fireEvent.change(await screen.findByDisplayValue("Add JWT auth to the backend"), { target: { value: "My local description" } });
    await screen.findByTestId("issue-description-unsaved");
    expect(document.body).not.toHaveTextContent("raw server text");
    unmount();

    renderIssueDetail();
    expect(await screen.findByDisplayValue("My local description")).toBeVisible();
    fireEvent.click(within(screen.getByTestId("issue-description-unsaved")).getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(screen.queryByTestId("issue-description-unsaved")).not.toBeInTheDocument());
    expect(screen.queryByDisplayValue("My local description")).not.toBeInTheDocument();
    expect(mockApiObj.updateIssue).toHaveBeenCalledOnce();
  });

  it("still links the files of a description that failed to save, when it is edited after a reload", async () => {
    const image = "![](https://api.example.com/api/attachments/file-1/download)";
    setUnsavedIssueText(issueTextKey("test", "issue-1", "description"), {
      text: `Mine ${image}`, base: "Add JWT auth to the backend", attachmentIds: ["file-1"], failed: true,
    });
    mockApiObj.updateIssue.mockRejectedValue(new Error("boom"));
    renderIssueDetail();
    const editor = await screen.findByDisplayValue(`Mine ${image}`);

    fireEvent.change(editor, { target: { value: `Mine ${image} more` } });
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1));
    expect(mockApiObj.updateIssue.mock.calls[0]![1]).toMatchObject({ description: `Mine ${image} more`, attachment_ids: ["file-1"] });

    fireEvent.change(editor, { target: { value: "Mine, without it" } });
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2));
    expect(mockApiObj.updateIssue.mock.calls[1]![1].attachment_ids).toBeUndefined();
  });

  it("serializes description saves and rebases the queued draft on submitted content", async () => {
    let resolveFirst!: (issue: Issue) => void;
    const firstSave = new Promise<Issue>((resolve) => {
      resolveFirst = resolve;
    });
    mockApiObj.updateIssue
      .mockReturnValueOnce(firstSave)
      .mockResolvedValueOnce({
        ...mockIssue,
        description: "Second local description",
        revision: 5,
      });
    renderIssueDetail();

    const editor = await screen.findByDisplayValue("Add JWT auth to the backend");
    fireEvent.focus(editor);
    fireEvent.change(editor, { target: { value: "First local description" } });
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1));
    fireEvent.change(editor, { target: { value: "Second local description" } });
    expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveFirst({ ...mockIssue, description: "First local description", revision: 4 });
      await firstSave;
    });

    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2));
    expect(mockApiObj.updateIssue).toHaveBeenNthCalledWith(
      2,
      "issue-1",
      expect.objectContaining({
        description: "Second local description",
        description_base: "First local description",
      }),
    );
  });

  describe("a description edit queued when its issue leaves the screen", () => {
    const issue2: Issue = {
      ...mockIssue,
      id: "issue-2",
      identifier: "TES-2",
      description: "Second issue description",
    };

    // The page around the issue stays, as a list does around its side peek.
    async function leaveWithQueuedEdit(next: "nothing" | "issue-2") {
      const queryClient = createTestQueryClient();
      queryClient.setQueryData(["issues", "ws-1", "detail", "issue-2"], issue2);
      mockApiObj.getIssue.mockImplementation((issueId: string) =>
        Promise.resolve(issueId === "issue-2" ? issue2 : mockIssue),
      );
      let resolveFirst!: () => void;
      const firstSave = new Promise<Issue>((resolve) => {
        resolveFirst = () =>
          resolve({ ...mockIssue, description: "First local description", revision: 4 });
      });
      mockApiObj.updateIssue
        .mockReturnValueOnce(firstSave)
        .mockResolvedValue({ ...mockIssue, description: "Second local description", revision: 5 });
      const ui = (issueId: string | null) => (
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            {issueId && <IssueDetail issueId={issueId} />}
          </QueryClientProvider>
        </I18nProvider>
      );
      const { rerender } = render(ui("issue-1"));
      const editor = await screen.findByDisplayValue("Add JWT auth to the backend");
      fireEvent.change(editor, { target: { value: "First local description" } });
      await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1));
      fireEvent.change(editor, { target: { value: "Second local description" } });

      rerender(ui(next === "nothing" ? null : next));
      if (next === "issue-2") await screen.findByDisplayValue("Second issue description");
      expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1);

      const finishFirstSave = async () => {
        await act(async () => {
          resolveFirst();
          await firstSave;
          await new Promise((done) => setTimeout(done, 0));
        });
      };
      return { finishFirstSave, reopen: () => rerender(ui("issue-1")) };
    }

    it.each(["nothing", "issue-2"] as const)("is sent once, to that issue (then shows %s)", async (next) => {
      const { finishFirstSave } = await leaveWithQueuedEdit(next);
      await finishFirstSave();

      expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2);
      expect(mockApiObj.updateIssue).toHaveBeenLastCalledWith(
        "issue-1",
        expect.objectContaining({
          description: "Second local description",
          description_base: "First local description",
        }),
      );
    });

    it("is what the issue shows, and goes on from, when reopened before it is sent", async () => {
      const { finishFirstSave, reopen } = await leaveWithQueuedEdit("nothing");
      reopen();
      const editor = await screen.findByDisplayValue("Second local description");
      fireEvent.change(editor, { target: { value: "Second local description, continued" } });
      await finishFirstSave();

      expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2);
      expect(mockApiObj.updateIssue).toHaveBeenLastCalledWith(
        "issue-1",
        expect.objectContaining({
          description: "Second local description, continued",
          description_base: "First local description",
        }),
      );
    });

    it("is dropped once someone else is signed in", async () => {
      const { finishFirstSave } = await leaveWithQueuedEdit("nothing");
      const signedIn = vi.spyOn(useAuthStore, "getState").mockReturnValue({
        ...useAuthStore.getState(),
        user: { id: "someone-else" },
      } as ReturnType<typeof useAuthStore.getState>);
      try {
        await finishFirstSave();
        expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1);
      } finally {
        signedIn.mockRestore();
      }
    });
  });

  it("keeps saving the description after a title save overlapped one", async () => {
    // Leaving the page saves both at once; the back/forward cache can then
    // bring the same page back for more editing.
    let resolveDescription!: (issue: Issue) => void;
    const descriptionSave = new Promise<Issue>((resolve) => {
      resolveDescription = resolve;
    });
    mockApiObj.updateIssue
      .mockReturnValueOnce(descriptionSave)
      .mockResolvedValue({ ...mockIssue, title: "My local title", revision: 5 });
    renderIssueDetail();

    fireEvent.click(await screen.findByRole("button", { name: "Implement authentication" }));
    const title = await screen.findByTestId("title-editor");
    const description = await screen.findByDisplayValue("Add JWT auth to the backend");
    fireEvent.change(description, { target: { value: "First local description" } });
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1));
    fireEvent.change(title, { target: { value: "My local title" } });
    fireEvent.blur(title);
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2));
    await act(async () => {
      resolveDescription({ ...mockIssue, description: "First local description", revision: 4 });
      await descriptionSave;
    });

    fireEvent.change(description, { target: { value: "Second local description" } });

    await waitFor(() =>
      expect(mockApiObj.updateIssue).toHaveBeenLastCalledWith(
        "issue-1",
        expect.objectContaining({ description: "Second local description" }),
      ),
    );
  });

  it("ignores a late description callback after switching issues", async () => {
    const queryClient = createTestQueryClient();
    const issue2: Issue = {
      ...mockIssue,
      id: "issue-2",
      identifier: "TES-2",
      description: "Second issue description",
      revision: 8,
    };
    queryClient.setQueryData(["issues", "ws-1", "detail", "issue-2"], issue2);
    mockApiObj.getIssue.mockImplementation((issueId: string) =>
      Promise.resolve(issueId === "issue-2" ? issue2 : mockIssue),
    );

    let resolveFirst!: (issue: Issue) => void;
    const firstSave = new Promise<Issue>((resolve) => {
      resolveFirst = resolve;
    });
    mockApiObj.updateIssue
      .mockReturnValueOnce(firstSave)
      .mockResolvedValueOnce({ ...issue2, description: "Issue two draft", revision: 9 });

    const ui = (issueId: string) => (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId={issueId} />
        </QueryClientProvider>
      </I18nProvider>
    );
    const { rerender } = render(ui("issue-1"));

    const issueOneEditor = await screen.findByDisplayValue("Add JWT auth to the backend");
    fireEvent.focus(issueOneEditor);
    fireEvent.change(issueOneEditor, {
      target: { value: "Issue one draft" },
    });
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(1));

    rerender(ui("issue-2"));
    const issueTwoEditor = await screen.findByDisplayValue("Second issue description");
    fireEvent.focus(issueTwoEditor);
    fireEvent.change(issueTwoEditor, {
      target: { value: "Issue two draft" },
    });
    await waitFor(() => expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2));
    expect(mockApiObj.updateIssue).toHaveBeenNthCalledWith(
      2,
      "issue-2",
      expect.objectContaining({ description_base: "Second issue description" }),
    );

    await act(async () => {
      resolveFirst({ ...mockIssue, description: "Issue one draft", revision: 4 });
      await firstSave;
    });

    expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(2);
    expect(screen.getByDisplayValue("Issue two draft")).toBeVisible();
  });

  it("keeps a title draft visible when its captured content conflicts", async () => {
    mockApiObj.updateIssue.mockRejectedValueOnce({
      body: { code: "revision_conflict" },
    });
    renderIssueDetail();

    fireEvent.click(await screen.findByRole("button", { name: "Implement authentication" }));
    const editor = await screen.findByTestId("title-editor");
    fireEvent.change(editor, { target: { value: "My local title" } });
    fireEvent.blur(editor);

    await waitFor(() =>
      expect(mockApiObj.updateIssue).toHaveBeenCalledWith(
        "issue-1",
        expect.objectContaining({
          title: "My local title",
          title_base: "Implement authentication",
        }),
      ),
    );
    expect(
      await screen.findByText("The title was changed concurrently. Compare both versions."),
    ).toBeVisible();
    expect(screen.getAllByText("My local title").length).toBeGreaterThan(0);
    expect(screen.getByDisplayValue("My local title")).toBeVisible();
  });

  it("restores the server title when the user takes the latest version", async () => {
    mockApiObj.updateIssue.mockRejectedValueOnce({
      body: { code: "revision_conflict" },
    });
    renderIssueDetail();

    fireEvent.click(await screen.findByRole("button", { name: "Implement authentication" }));
    const editor = await screen.findByTestId("title-editor");
    fireEvent.change(editor, { target: { value: "My local title" } });
    fireEvent.blur(editor);

    expect(
      await screen.findByText("The title was changed concurrently. Compare both versions."),
    ).toBeVisible();
    const callsBeforeDiscard = mockApiObj.updateIssue.mock.calls.length;

    fireEvent.click(screen.getByRole("button", { name: "Use the latest version" }));

    await waitFor(() =>
      expect(
        screen.queryByText("The title was changed concurrently. Compare both versions."),
      ).not.toBeInTheDocument(),
    );
    expect(await screen.findByDisplayValue("Implement authentication")).toBeVisible();
    // Taking the server version is local-only: the server already holds it.
    expect(mockApiObj.updateIssue).toHaveBeenCalledTimes(callsBeforeDiscard);
  });

  it("returns to the issue title and description from the outline", async () => {
    // Destination behavior is covered by thread-minimap.test.tsx; this tests the scroller wiring.
    mockApiObj.listTimeline.mockResolvedValue([mockTimeline.find((entry) => entry.type === "comment")!]);
    const { container } = renderIssueDetail();
    const tick = await screen.findByRole("button", { name: "Issue description" });
    const scroller = container.querySelector<HTMLDivElement>("[data-tab-scroll-root]")!;
    scroller.scrollTop = 800;
    fireEvent.click(tick);
    expect(scroller.scrollTop).toBe(0);
  });

  it("publishes mentioned issues to an enclosing IssuePeekHost and yields its properties sidebar while peek is open", async () => {
    const MENTION_A = "019d61d5-0000-7000-8000-000000000101";
    const MENTION_B = "019d61d5-0000-7000-8000-000000000102";
    mockApiObj.getIssue.mockImplementation(async (id: string) => {
      if (id === MENTION_A) return { ...mockIssue, id: MENTION_A, identifier: "MUL-101", title: "Mentioned A", description: "" };
      if (id === MENTION_B) return { ...mockIssue, id: MENTION_B, identifier: "MUL-102", title: "Mentioned B", description: "" };
      return {
        ...mockIssue,
        description: `See [MUL-101](mention://issue/${MENTION_A}) and self [MUL-1](mention://issue/issue-1).`,
      };
    });
    mockApiObj.listTimeline.mockImplementation(async (id: string) => {
      if (id !== "issue-1") return [];
      return [
        {
          ...mockTimeline[0]!,
          id: "comment-mentions",
          type: "comment" as const,
          content: `Also check [MUL-102](mention://issue/${MENTION_B}).`,
        },
      ];
    });

    function TriggerPeekButton() {
      const peek = useIssuePeekActions();
      return (
        <button type="button" onClick={() => peek?.open(MENTION_A)}>
          open mention A
        </button>
      );
    }

    const queryClient = createTestQueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssuePeekHost scopeLabel="In this issue">
            <TriggerPeekButton />
            <IssueDetail issueId="issue-1" defaultSidebarOpen />
          </IssuePeekHost>
        </QueryClientProvider>
      </I18nProvider>,
    );

    await screen.findByRole("button", { name: "Implement authentication" });

    // Open the side peek on the first mentioned issue.
    fireEvent.click(screen.getByRole("button", { name: "open mention A" }));

    const peekPanel = await screen.findByRole("complementary", { name: "Issue preview" });
    await waitFor(() => expect(peekPanel).toHaveTextContent("In this issue1 / 2"));

    // Host properties sidebar yields to 0px while the peek owns the right slot.
    const hostGroup = container.querySelector<HTMLElement>(".group\\/preview > div");
    expect(hostGroup?.style.getPropertyValue("--preview-width")).toBe("0px");

    // Clicking "Toggle right sidebar" on the host closes the peek and restores properties.
    fireEvent.click(screen.getByRole("button", { name: "Toggle right sidebar" }));
    await waitFor(() => expect(screen.queryByRole("complementary", { name: "Issue preview" })).toBeNull());
    expect(hostGroup?.style.getPropertyValue("--preview-width")).toBe("");
  });

  it("registers zero identifier observers on huge plain-text comments and resolves bare identifiers reactively when peek opens", async () => {
    const MENTION_A = "019d61d5-0000-7000-8000-000000000201";
    const MENTION_B = "019d61d5-0000-7000-8000-000000000202";
    const hugeJson = JSON.stringify(
      Array.from({ length: 4000 }, (_, i) => ({
        id: i,
        identifier: `MUL-${i}`,
        title: "Machine-sized JSON comment export for observer count regression test",
      })),
    );
    expect(hugeJson.length).toBeGreaterThan(MAX_MARKDOWN_CHARS);

    mockApiObj.getIssue.mockImplementation(async (id: string) => {
      if (id === MENTION_A) return { ...mockIssue, id: MENTION_A, identifier: "MUL-201", title: "Mentioned A", description: "" };
      if (id === MENTION_B) return { ...mockIssue, id: MENTION_B, identifier: "MUL-202", title: "Mentioned B", description: "" };
      return {
        ...mockIssue,
        description: `See [MUL-201](mention://issue/${MENTION_A}) and bare MUL-202.`,
      };
    });
    mockApiObj.listTimeline.mockImplementation(async (id: string) => {
      if (id !== "issue-1") return [];
      return [
        {
          ...mockTimeline[0]!,
          id: "comment-huge-json",
          type: "comment" as const,
          content: hugeJson,
        },
      ];
    });

    function TriggerPeekButton() {
      const peek = useIssuePeekActions();
      return (
        <button type="button" onClick={() => peek?.open(MENTION_A)}>
          open mention A
        </button>
      );
    }

    const queryClient = createTestQueryClient();
    // Keep seeded identifier entries alive long enough to inspect their
    // observer count (createTestQueryClient defaults gcTime to 0, which
    // immediately evicts zero-observer queries).
    queryClient.setQueryDefaults([...issueKeys.all("ws-1"), "identifier"], { gcTime: 60_000 });
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssuePeekHost scopeLabel="In this issue">
            <TriggerPeekButton />
            <IssueDetail issueId="issue-1" defaultSidebarOpen />
          </IssuePeekHost>
        </QueryClientProvider>
      </I18nProvider>,
    );

    await screen.findByRole("button", { name: "Implement authentication" });

    // Before opening peek, zero identifier queries exist in QueryCache.
    const countIdentifierQueries = () =>
      queryClient
        .getQueryCache()
        .findAll({ queryKey: [...issueKeys.all("ws-1"), "identifier"] }).length;
    expect(countIdentifierQueries()).toBe(0);

    // Opening peek skips the huge plain-text comment and creates zero identifier observers.
    fireEvent.click(screen.getByRole("button", { name: "open mention A" }));
    const peekPanel = await screen.findByRole("complementary", { name: "Issue preview" });
    expect(countIdentifierQueries()).toBe(0);

    // Once RichContent resolves bare MUL-202 into cache, peek stepper updates to 1 / 2 without creating observers.
    act(() => {
      queryClient.setQueryData(issueKeys.identifier("ws-1", "MUL-202"), {
        ...mockIssue,
        id: MENTION_B,
        identifier: "MUL-202",
        title: "Mentioned B",
      });
    });
    await waitFor(() => expect(peekPanel).toHaveTextContent("In this issue1 / 2"));
    const cachedMul202 = queryClient.getQueryCache().find({
      queryKey: issueKeys.identifier("ws-1", "MUL-202"),
      exact: true,
    });
    expect(cachedMul202?.getObserversCount()).toBe(0);
    expect(countIdentifierQueries()).toBe(1);
  });

  describe("a collapsed sidebar (MUL-12117)", () => {
    const sidebarApi = {
      listIssueWakeups: vi.fn(),
      listIssuePullRequests: vi.fn(),
      listIssueEnvironments: vi.fn(),
      listPluginInstallations: vi.fn(),
    };
    const getPluginSurfaceLaunch = vi.fn();
    const expectSidebarRequests = (times: number) => {
      for (const [name, request] of Object.entries(sidebarApi)) expect(request, name).toHaveBeenCalledTimes(times);
    };

    beforeEach(() => {
      mockSidebarPanel.collapsed = true;
      mockApiObj.getIssue.mockImplementation((id: string) =>
        Promise.resolve({ ...mockIssue, id, title: `Title of ${id}` }));
      sidebarApi.listIssueWakeups.mockResolvedValue([]);
      sidebarApi.listIssuePullRequests.mockResolvedValue({ pull_requests: [] });
      sidebarApi.listIssueEnvironments.mockResolvedValue({ environments: [], pending_starts: [], failed_starts: [], configs: [] });
      sidebarApi.listPluginInstallations.mockResolvedValue({
        plugins: [{
          id: "installation-1",
          name: "Panel",
          package_version_id: "version-1",
          enabled: true,
          surfaces: [{ key: "panel", type: "issue_panel", name: "Panel", platforms: [] }],
        }],
      });
      getPluginSurfaceLaunch.mockResolvedValue(null);
      Object.assign(mockApiObj, sidebarApi, { getPluginSurfaceLaunch });
      configStore.getState().setFeatureFlags({ [PLUGINS_V1_FLAG]: true });
    });
    afterEach(() => {
      for (const name of [...Object.keys(sidebarApi), "getPluginSurfaceLaunch"]) Reflect.deleteProperty(mockApiObj, name);
      configStore.getState().setFeatureFlags({});
    });

    function renderDetail(props: Partial<React.ComponentProps<typeof IssueDetail>> = {}) {
      const queryClient = createTestQueryClient();
      const page = (issueId: string) => (
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId={issueId} defaultSidebarOpen={false} {...props} />
          </QueryClientProvider>
        </I18nProvider>
      );
      const { container, rerender } = render(page("issue-1"));
      return {
        sections: () => container.querySelector('[data-issue-sidebar-section="properties"]'),
        showIssue: (issueId: string) => rerender(page(issueId)),
      };
    }

    const loaded = (title: string) => waitFor(() => expect(screen.getByText(title)).toBeInTheDocument());

    function toggleSidebar() {
      fireEvent.click(screen.getByRole("button", { name: "Toggle right sidebar" }));
      mockSidebarPanel.collapsed = !mockSidebarPanel.collapsed;
    }

    it("loads nothing until its first expand, then once however often it is toggled", async () => {
      const { sections } = renderDetail();
      await loaded("Title of issue-1");
      expect(sections()).toBeNull();
      expectSidebarRequests(0);

      toggleSidebar();
      expect(sections()).not.toBeNull();
      await waitFor(() => expect(getPluginSurfaceLaunch).toHaveBeenCalledTimes(1));

      toggleSidebar();
      expect(sections()).not.toBeNull();
      toggleSidebar();
      expectSidebarRequests(1);
      expect(getPluginSurfaceLaunch).toHaveBeenCalledTimes(1);
    });

    it("requests no plugin launch while moving between issues, even after an earlier expand", async () => {
      const { sections, showIssue } = renderDetail();
      await loaded("Title of issue-1");
      toggleSidebar();
      await waitFor(() => expect(getPluginSurfaceLaunch).toHaveBeenCalledTimes(1));
      toggleSidebar();

      for (const id of ["issue-2", "issue-1", "issue-2"]) {
        showIssue(id);
        await loaded(`Title of ${id}`);
        expect(sections()).toBeNull();
      }
      expect(getPluginSurfaceLaunch).toHaveBeenCalledTimes(1);
      expectSidebarRequests(1);
    });

    it("waits for the sheet to open on a phone", async () => {
      mockViewport.isMobile = true;
      renderDetail({ defaultSidebarOpen: true });
      await loaded("Title of issue-1");
      expectSidebarRequests(0);

      toggleSidebar();
      await waitFor(() => expectSidebarRequests(1));
    });

    it("loads nothing for a peek, which has no sidebar", async () => {
      renderDetail({ variant: "peek", defaultSidebarOpen: true });
      await loaded("Title of issue-1");
      expectSidebarRequests(0);
    });
  });

  // Runs last in this file on purpose: a jump that scrolls the timeline queues
  // late renders and a follow loop that keep the jsdom event loop busy for a
  // moment, and the quick-jump tests above poll for a landing on a one-second
  // budget.
  describe("Jump to top shortcut", () => {
    /** jsdom has no layout: state the scroller's geometry, and read scrollTop back. */
    const geometry = (scroller: HTMLElement, start: number) => {
      let top = start;
      Object.defineProperty(scroller, "clientHeight", { configurable: true, value: 200 });
      Object.defineProperty(scroller, "scrollHeight", { configurable: true, value: 5000 });
      Object.defineProperty(scroller, "scrollTop", {
        configurable: true,
        get: () => top,
        set: (value: number) => {
          top = value;
        },
      });
      return () => top;
    };

    it("registers its timeline for the Jump to top shortcut, and releases it on unmount", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      const adapter: ScrollRestorationAdapter = { get: () => undefined };
      const { unmount } = render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={createTestQueryClient()}>
            <ScrollRestorationProvider adapter={adapter}>
              <IssueDetail issueId="issue-1" />
            </ScrollRestorationProvider>
          </QueryClientProvider>
        </I18nProvider>,
      );
      await screen.findByText("Started working on this");
      expect(timelineJumpFor("issue-1")).not.toBeNull();
      unmount();
      expect(timelineJumpFor("issue-1")).toBeNull();
    });

    it("takes the Jump to top shortcut to the very top while new comments wait, and leaves the filter alone", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      // A process event alongside the comments is what offers the timeline filter.
      mockApiObj.listTimeline.mockResolvedValue([
        {
          type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
          action: "created", details: {}, created_at: "2026-01-15T00:00:00Z",
        },
        ...mockTimeline,
      ] as TimelineEntry[]);
      const queryClient = createTestQueryClient();
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <ScrollRestorationProvider adapter={{ get: () => undefined }}>
              <IssueDetail issueId="issue-1" />
            </ScrollRestorationProvider>
          </QueryClientProvider>
        </I18nProvider>,
      );
      await screen.findByText("Started working on this");

      // The reader is more than a screen away from both ends.
      const scroller = document.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      const top = geometry(scroller, 2000);
      fireEvent.scroll(scroller);
      await screen.findByRole("button", { name: "Jump to latest" });

      // Four comments arrive while the reader is away.
      act(() => {
        queryClient.setQueryData<TimelineEntry[]>(["issues", "timeline", "issue-1"], (old) => [
          ...(old ?? []),
          ...[41, 42, 43, 44].map((n) => ({
            ...mockTimeline[0]!,
            id: `comment-${n}`,
            actor_id: "user-2",
            content: `Timeline entry ${n}`,
            created_at: `2026-01-19T00:0${n - 41}:00Z`,
          })),
        ]);
      });
      await screen.findByRole("button", { name: "4 new comments" });

      const activityTab = screen.getByRole("tab", { name: /Activity/i });
      fireEvent.click(activityTab);
      await waitFor(() => expect(activityTab).toHaveAttribute("aria-selected", "true"));

      act(() => timelineJumpFor("issue-1")!.top());

      // The very top. The filter the reader chose, and the comments the pill
      // counts, are the pill's business.
      expect(top()).toBe(0);
      expect(activityTab).toHaveAttribute("aria-selected", "true");
      expect(screen.getByRole("button", { name: "4 new comments" })).toBeInTheDocument();
    });

    it("stays at the top while the pill's jump is still following the bottom", async () => {
      mockApiObj.listTasksByIssue.mockResolvedValue([]);
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={createTestQueryClient()}>
            <ScrollRestorationProvider adapter={{ get: () => undefined }}>
              <IssueDetail issueId="issue-1" />
            </ScrollRestorationProvider>
          </QueryClientProvider>
        </I18nProvider>,
      );
      await screen.findByText("Started working on this");

      const scroller = document.querySelector<HTMLElement>("[data-tab-scroll-root]")!;
      const top = geometry(scroller, 2000);
      fireEvent.scroll(scroller);
      const pill = await screen.findByRole("button", { name: "Jump to latest" });

      // The pill pins the bottom and keeps following it for a moment.
      fireEvent.click(pill);
      expect(top()).toBe(4800);

      act(() => timelineJumpFor("issue-1")!.top());
      expect(top()).toBe(0);

      // Frames the follow window would have used to pull the reader back.
      await act(async () => {
        await new Promise((resolve) => window.setTimeout(resolve, 60));
      });
      expect(top()).toBe(0);
    });
  });
});
