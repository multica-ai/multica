import {
  TEST_RESOURCES,
  mockApiObj,
  mockOpenModal,
  scrollToIndexSpy,
  scrollIntoViewIndexSpy,
  mockVirtualWindow,
  mockIssue,
  mockTimeline,
  createTestQueryClient,
  renderIssueDetail,
  renderIssueDetailWithStatusCatalog,
  renderIssueDetailWithHighlight,
  COMMENT_HIGHLIGHTED_ATTR,
  hasHighlightedComment,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail, groupSubIssuesByStage } from "./issue-detail";
import { IssueSurfaceSelectionProvider, useCreateIssueSurfaceSelection } from "../surface/selection-context";
import { describe, it, expect, vi, beforeEach, afterEach, onTestFinished } from "vitest";
import { configStore } from "@multica/core/config";
import { memberListOptions } from "@multica/core/workspace/queries";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import type { AgentTask, Issue, IssueStatusEntry, Label, TimelineEntry } from "@multica/core/types";
import enIssues from "../../locales/en/issues.json";
import { issueKeys } from "@multica/core/issues/queries";
import { onIssueCreated, onIssueUpdated } from "@multica/core/issues/ws-updaters";
import { createQueryClient } from "@multica/core/query-client";
import { I18nProvider } from "@multica/core/i18n/react";
import { toast } from "sonner";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { DEFAULT_SUB_ISSUE_ROW_PROPERTIES, useSubIssueDisplayStore } from "@multica/core/issues/stores/sub-issue-display-store";
import { useSubIssuesCollapseStore } from "@multica/core/issues/stores/sub-issues-collapse-store";

describe("IssueDetail (sub-issues, subscriptions and timeline filters)", () => {
  beforeEach(() => {
    resetIssueDetailTestState();
  });

  describe("sub-issues list", () => {
    beforeEach(() => {
      useSubIssuesCollapseStore.setState({ collapsedIssueIds: new Set() });
      useSubIssueDisplayStore.setState({
        rowProperties: { ...DEFAULT_SUB_ISSUE_ROW_PROPERTIES },
        rowPropertyIds: [],
      });
    });

    const label = (id: string, name: string): Label => ({
      id,
      workspace_id: "ws-1",
      resource_type: "issue",
      name,
      color: "#3b82f6",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    });

    const subIssue = (overrides: Partial<Issue>): Issue => ({
      ...mockIssue,
      parent_issue_id: "issue-1",
      assignee_type: null,
      assignee_id: null,
      due_date: null,
      priority: "none",
      ...overrides,
    });

    const inlineChildren = () => within(document.querySelector<HTMLElement>('[class~="group/sub-issues"]')!);
    const findInlineChild = (title: string) => waitFor(() => inlineChildren().getByText(title));

    it("lists sub-issues in the main column only, with the system wakeup beside its heading", async () => {
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [subIssue({ id: "child-open", identifier: "TES-11", title: "Open destination", status: "todo" })],
      });
      mockApiObj.listIssueSystemWakeups.mockResolvedValue([{
        id: "rule", revision: 1, default_instruction: "Advance the next stage.", customized: false, paused_reason: null,
        rule: "child_done", workspace_default: true, enabled: true, instruction: "", staged: false, stage: null, total: 1, remaining: 1,
        waiting: ["TES-11"], target: { type: "agent", id: "agent-1", name: "Claude Agent" }, blocked: "",
      }]);
      const { container } = renderIssueDetail();
      await findInlineChild("Open destination");
      expect(container.querySelector('[data-issue-sidebar-section="sub_issues"]')).toBeNull();
      const section = container.querySelector<HTMLElement>('[class~="group/sub-issues"]')!;
      expect(await within(section).findByRole("button", { name: "Wakes Claude Agent when all finish" })).toBeInTheDocument();
    });

    it("jumps from the outline to the expanded sub-issues section without comments", async () => {
      // Preview/order behavior lives in thread-minimap.test.tsx; this tests the real section.
      mockApiObj.listTimeline.mockResolvedValue([]);
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [subIssue({ id: "child-1", title: "Child destination" })],
      });
      const { container } = renderIssueDetail();
      await findInlineChild("Child destination");
      const section = container.querySelector<HTMLDivElement>(".group\\/sub-issues")!;
      fireEvent.click(within(section).getByRole("button", { name: "Sub-issues" }));
      expect(within(section).queryByText("Child destination")).not.toBeInTheDocument();

      const scroller = container.querySelector<HTMLDivElement>("[data-tab-scroll-root]")!;
      scroller.scrollTop = 600;
      vi.spyOn(scroller, "getBoundingClientRect").mockReturnValue({ top: 100 } as DOMRect);
      vi.spyOn(section, "getBoundingClientRect").mockReturnValue({ top: -200 } as DOMRect);
      fireEvent.click(within(screen.getByRole("navigation", { name: "Quick navigation" }))
        .getByRole("button", { name: "Sub-issues" }));

      expect(await findInlineChild("Child destination")).toBeInTheDocument();
      await waitFor(() => expect(scroller.scrollTop).toBe(284));
    });

    it("hands the outline from the right-edge rail to the header popover below 576px (including 575.64px) and supports direct jump-to-bottom", async () => {
      mockApiObj.listTimeline.mockResolvedValue([]);
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [subIssue({ id: "child-1", title: "Child destination" })],
      });

      // Fractional 575.64px rounds to integer clientWidth 576, yet CSS `@xl`
      // (36rem = 576px) is still inactive; the rail must stay off until >= 576.00.
      let inlineSize = 575.64;
      let roundedClientWidth = 576;
      const callbacks = new Set<ResizeObserverCallback>();
      const OriginalResizeObserver = globalThis.ResizeObserver;
      class MockResizeObserver {
        cb: ResizeObserverCallback;
        constructor(cb: ResizeObserverCallback) {
          this.cb = cb;
        }
        observe(target: Element) {
          callbacks.add(this.cb);
          if (target.hasAttribute("data-tab-scroll-root")) {
            this.cb(
              [
                {
                  target,
                  contentBoxSize: [{ inlineSize, blockSize: 800 }],
                  contentRect: { width: inlineSize, height: 800 },
                } as unknown as ResizeObserverEntry,
              ],
              this as unknown as ResizeObserver,
            );
          }
        }
        unobserve() {}
        disconnect() {
          callbacks.delete(this.cb);
        }
      }
      globalThis.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver;
      const clientWidthSpy = vi
        .spyOn(HTMLElement.prototype, "clientWidth", "get")
        .mockImplementation(function (this: HTMLElement) {
          return this.hasAttribute("data-tab-scroll-root") ? roundedClientWidth : 0;
        });

      try {
        const { container } = renderIssueDetail();
        await findInlineChild("Child destination");

        // At 575.64px (even though integer clientWidth is 576): rail stays off, header trigger mounts.
        expect(container.querySelector("[data-thread-minimap]")).toBeNull();
        const headerBtn = container.querySelector<HTMLButtonElement>("[data-thread-outline-trigger]");
        expect(headerBtn).toBeTruthy();

        // Near bottom (148px remaining): Jump to bottom in header outline jumps directly to scroll end.
        const scroller = container.querySelector<HTMLDivElement>("[data-tab-scroll-root]")!;
        let scrollTop = 1052;
        Object.defineProperty(scroller, "clientHeight", { configurable: true, get: () => 800 });
        Object.defineProperty(scroller, "scrollHeight", { configurable: true, get: () => 2000 });
        Object.defineProperty(scroller, "scrollTop", {
          configurable: true,
          get: () => scrollTop,
          set: (v: number) => {
            scrollTop = v;
          },
        });
        fireEvent.scroll(scroller);

        fireEvent.click(headerBtn!);
        const nav = await screen.findByRole("navigation", { name: "Quick navigation" });
        expect(within(nav).getByRole("button", { name: "Sub-issues" })).toBeInTheDocument();

        const jumpBottomBtn = await screen.findByRole("button", { name: "Jump to bottom" });
        expect(jumpBottomBtn).toBeEnabled();
        fireEvent.click(jumpBottomBtn);
        expect(scrollTop).toBe(1200);

        // At exact 576.00px: rail returns, header button unmounts.
        inlineSize = 576;
        roundedClientWidth = 576;
        act(() => {
          callbacks.forEach((cb) =>
            cb(
              [
                {
                  target: scroller,
                  contentBoxSize: [{ inlineSize, blockSize: 800 }],
                  contentRect: { width: inlineSize, height: 800 },
                } as unknown as ResizeObserverEntry,
              ],
              {} as ResizeObserver,
            ),
          );
        });
        await waitFor(() => {
          expect(container.querySelector("[data-thread-minimap]")).toBeTruthy();
        });
        expect(container.querySelector("[data-thread-outline-trigger]")).toBeNull();
      } finally {
        clientWidthSpy.mockRestore();
        globalThis.ResizeObserver = OriginalResizeObserver;
      }
    });

    it("renders priority, labels, due date and nested progress on rows", async () => {
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Fix login flow",
            priority: "urgent",
            labels: [label("l1", "backend"), label("l2", "auth")],
            // Past date-only value → overdue styling on an open issue.
            due_date: "2020-01-01",
          }),
          subIssue({
            id: "child-2",
            number: 12,
            identifier: "TES-12",
            title: "Ship dashboards",
          }),
        ],
      });
      mockApiObj.getChildIssueProgress.mockResolvedValue({
        progress: [{ parent_issue_id: "child-1", done: 1, total: 3 }],
      });

      renderIssueDetail();

      await findInlineChild("Fix login flow");
      // Label chips ride inside the row link.
      expect(screen.getByText("backend")).toBeInTheDocument();
      expect(screen.getByText("auth")).toBeInTheDocument();
      // Nested own-children progress for child-1 only (header shows 0/2).
      expect(await screen.findByText("1/3")).toBeInTheDocument();
      // Overdue open issue renders its due date in the destructive tone.
      const due = screen.getByText("Jan 1");
      expect(due.closest("span")?.className).toContain("text-destructive");
      // Bare row shows no due date / no progress chip of its own.
      const bareRow = inlineChildren().getByText("Ship dashboards").closest("a");
      expect(bareRow?.textContent).not.toContain("/");
    });

    it("hides fields the user toggled off in the display preference", async () => {
      useSubIssueDisplayStore.setState({
        rowProperties: {
          ...DEFAULT_SUB_ISSUE_ROW_PROPERTIES,
          labels: false,
          dueDate: false,
        },
      });
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Fix login flow",
            labels: [label("l1", "backend")],
            due_date: "2020-01-01",
          }),
        ],
      });

      renderIssueDetail();

      await findInlineChild("Fix login flow");
      expect(screen.queryByText("backend")).not.toBeInTheDocument();
      expect(screen.queryByText("Jan 1")).not.toBeInTheDocument();
    });

    it("renders opted-in custom property chips on rows that carry a value", async () => {
      const estimate = {
        id: "prop-1",
        workspace_id: "ws-1",
        name: "Estimate",
        type: "text",
        config: {},
        position: 0,
        archived: false,
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      };
      mockApiObj.listProperties.mockResolvedValue({
        properties: [estimate],
        total: 1,
      });
      useSubIssueDisplayStore.setState({ rowPropertyIds: ["prop-1"] });
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Fix login flow",
            properties: { "prop-1": "Sprint 3" },
          }),
          subIssue({
            id: "child-2",
            number: 12,
            identifier: "TES-12",
            title: "Ship dashboards",
          }),
        ],
      });

      renderIssueDetail();

      await findInlineChild("Fix login flow");
      // Chip renders only on the row that has a value for the property.
      expect(await screen.findByText("Sprint 3")).toBeInTheDocument();
      expect(screen.getAllByText("Sprint 3")).toHaveLength(1);
    });

    it("drives the inline batch toolbar from row checkboxes inside a surface peek", async () => {
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({ id: "child-1", number: 11, identifier: "TES-11", title: "Fix login flow" }),
          subIssue({ id: "child-2", number: 12, identifier: "TES-12", title: "Ship dashboards" }),
        ],
      });
      function SurfaceHost() {
        const selection = useCreateIssueSurfaceSelection("surface");
        return (
          <IssueSurfaceSelectionProvider selection={selection}>
            <IssueDetail issueId="issue-1" />
          </IssueSurfaceSelectionProvider>
        );
      }
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={createTestQueryClient()}>
            <SurfaceHost />
          </QueryClientProvider>
        </I18nProvider>,
      );

      fireEvent.click(await screen.findByRole("checkbox", { name: "Select TES-11" }));
      expect(await screen.findByRole("toolbar", { name: "1 selected" })).toBeInTheDocument();

      fireEvent.click(screen.getByRole("checkbox", { name: "Select all sub-issues" }));
      expect(await screen.findByRole("toolbar", { name: "2 selected" })).toBeInTheDocument();
      expect(screen.getByRole("checkbox", { name: "Select TES-12" })).toBeChecked();
    });

    it("mutes the due date on done sub-issues even when past", async () => {
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Wrapped up",
            status: "done",
            due_date: "2020-01-01",
          }),
        ],
      });

      renderIssueDetail();

      await findInlineChild("Wrapped up");
      const due = screen.getByText("Jan 1");
      expect(due.closest("span")?.className).not.toContain("text-destructive");
      expect(due.closest("span")?.className).toContain("text-muted-foreground");
    });

    it("opens run-confirm modal instead of writing directly when assigning an agent on a sub-issue row", async () => {
      mockApiObj.listAgents.mockResolvedValue([
        {
          id: "agent-1",
          workspace_id: "ws-1",
          name: "Claude Agent",
          runtime_mode: "local",
          runtime_id: "rt-1",
          owner_id: "user-1",
          permission_mode: "private",
          archived_at: null,
        },
      ]);
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Run confirm target",
            status: "todo",
          }),
        ],
      });

      renderIssueDetail();

      const title = await findInlineChild("Run confirm target");
      const row = title.closest<HTMLElement>('[class~="group/row"]')!;
      // Row buttons: [status trigger, assignee trigger]
      const rowButtons = within(row).getAllByRole("button");
      fireEvent.click(rowButtons[rowButtons.length - 1]!);

      const agentItem = await waitFor(() => {
        const popover = document.querySelector<HTMLElement>('[data-slot="popover-content"]');
        if (!popover) throw new Error("assignee popover not open");
        return within(popover).getByText("Claude Agent");
      });
      fireEvent.click(agentItem);

      expect(mockOpenModal).toHaveBeenCalledWith("issue-run-confirm", {
        issueIds: ["child-1"],
        mode: "assign",
        assigneeType: "agent",
        assigneeId: "agent-1",
      });
      expect(mockApiObj.updateIssue).not.toHaveBeenCalled();
    });

    it("opens run-confirm modal when promoting an agent-owned parked sub-issue out of backlog", async () => {
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Parked sub-issue",
            status: "backlog",
            assignee_type: "agent",
            assignee_id: "agent-1",
          }),
        ],
      });

      const entries: IssueStatusEntry[] = [
        {
          id: "s-backlog",
          workspace_id: "ws-1",
          key: "backlog",
          name: "Backlog",
          description: "",
          category: "unstarted",
          color: "#9ca3af",
          icon: "circle-dashed",
          position: 0,
          is_system: true,
          archived_at: null,
          parks_agent: true,
          created_at: "",
          updated_at: "",
        },
        {
          id: "s-todo",
          workspace_id: "ws-1",
          key: "todo",
          name: "Todo",
          description: "",
          category: "unstarted",
          color: "#6b7280",
          icon: "circle",
          position: 1,
          is_system: true,
          archived_at: null,
          parks_agent: false,
          created_at: "",
          updated_at: "",
        },
      ];
      renderIssueDetailWithStatusCatalog(entries);

      const title = await findInlineChild("Parked sub-issue");
      const row = title.closest<HTMLElement>('[class~="group/row"]')!;
      const rowButtons = within(row).getAllByRole("button");
      fireEvent.click(rowButtons[0]!);

      fireEvent.click(await screen.findByText("Todo"));

      expect(mockOpenModal).toHaveBeenCalledWith("issue-run-confirm", {
        issueIds: ["child-1"],
        mode: "promote",
        status: "todo",
        assigneeType: "agent",
        assigneeId: "agent-1",
      });
      expect(mockApiObj.updateIssue).not.toHaveBeenCalled();
    });

    it("applies member assignment directly on a sub-issue row without opening run-confirm", async () => {
      const child = subIssue({
        id: "child-1",
        number: 11,
        identifier: "TES-11",
        title: "Human sub-issue",
        status: "todo",
      });
      mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
      mockApiObj.updateIssue.mockResolvedValue({
        ...child,
        assignee_type: "member",
        assignee_id: "user-1",
      });

      renderIssueDetail();

      const title = await findInlineChild("Human sub-issue");
      const row = title.closest<HTMLElement>('[class~="group/row"]')!;
      const rowButtons = within(row).getAllByRole("button");
      fireEvent.click(rowButtons[rowButtons.length - 1]!);

      const memberItem = await waitFor(() => {
        const popover = document.querySelector<HTMLElement>('[data-slot="popover-content"]');
        if (!popover) throw new Error("assignee popover not open");
        return within(popover).getByText("Test User");
      });
      fireEvent.click(memberItem);

      await waitFor(() =>
        expect(mockApiObj.updateIssue).toHaveBeenCalledWith("child-1", {
          assignee_type: "member",
          assignee_id: "user-1",
        }),
      );
      expect(mockOpenModal).not.toHaveBeenCalled();
    });

    it("renders sub-issue rows read-only for guests without checkbox or inline pickers", async () => {
      mockApiObj.listMembers.mockResolvedValue([
        { user_id: "user-1", name: "Test User", email: "test@test.com", role: "guest" },
      ]);
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [
          subIssue({
            id: "child-1",
            number: 11,
            identifier: "TES-11",
            title: "Read-only sub-issue",
            status: "in_progress",
            priority: "high",
            due_date: "2026-06-15",
            assignee_type: "member",
            assignee_id: "user-1",
          }),
        ],
      });

      renderIssueDetail();

      const title = await findInlineChild("Read-only sub-issue");
      const row = title.closest<HTMLElement>('[class~="group/row"]')!;

      // Read-only facts stay visible: identifier, due date, and avatar.
      expect(within(row).getByText("TES-11")).toBeInTheDocument();
      expect(within(row).getByText("Jun 15")).toBeInTheDocument();
      const avatar = within(row).getByTestId("actor-avatar");
      expect(avatar).toHaveTextContent("member:user-1");
      expect(avatar).toHaveAttribute("data-profile-link", "false");

      // Guests get no checkboxes or inline picker triggers on sub-issue rows.
      await waitFor(() => {
        expect(within(row).queryByRole("checkbox")).toBeNull();
        expect(within(row).queryAllByRole("button")).toHaveLength(0);
      });
      expect(screen.queryByRole("checkbox", { name: "Select all sub-issues" })).toBeNull();
    });
  });

  describe("task tree buttons", () => {
    const childIssueFixture = {
      ...mockIssue,
      id: "child-1",
      identifier: "TES-99",
      title: "Child Issue",
      parent_issue_id: "issue-1",
    };

    const treeFixture = {
      root_id: "parent-1",
      current_id: "issue-1",
      truncated: false,
      nodes: [
        {
          id: "parent-1",
          workspace_id: "ws-1",
          number: 1,
          identifier: "TES-1",
          title: "Parent Issue",
          status: "in_progress",
          status_category: "started",
          priority: "none",
          assignee_type: null,
          assignee_id: null,
          parent_issue_id: null,
          project_id: null,
          stage: null,
        },
        {
          id: "issue-1",
          workspace_id: "ws-1",
          number: 42,
          identifier: "TES-42",
          title: "Implement authentication",
          status: "todo",
          status_category: "unstarted",
          priority: "none",
          assignee_type: null,
          assignee_id: null,
          parent_issue_id: "parent-1",
          project_id: null,
          stage: null,
        },
        {
          id: "child-1",
          workspace_id: "ws-1",
          number: 99,
          identifier: "TES-99",
          title: "Child Issue",
          status: "todo",
          status_category: "unstarted",
          priority: "none",
          assignee_type: null,
          assignee_id: null,
          parent_issue_id: "issue-1",
          project_id: null,
          stage: null,
        },
      ],
    };

    const mockIssueWithParent = () => {
      mockApiObj.getIssue.mockImplementation(async (reqId: string) => {
        if (reqId === "parent-1") {
          return { ...mockIssue, id: "parent-1", identifier: "TES-1", title: "Parent Issue", parent_issue_id: null };
        }
        return { ...mockIssue, parent_issue_id: "parent-1" };
      });
    };

    beforeEach(() => {
      useSubIssuesCollapseStore.setState({ collapsedIssueIds: new Set() });
    });

    it("omits task tree button when issue has neither parent nor sub-issues", async () => {
      renderIssueDetail();
      await screen.findAllByText("Implement authentication");
      expect(screen.queryByRole("button", { name: "View issue tree" })).not.toBeInTheDocument();
    });

    it("offers the task tree next to the parent and in the sub-issues header, and opens it from both", async () => {
      mockIssueWithParent();
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [childIssueFixture],
      });
      mockApiObj.getIssueTree.mockResolvedValue(treeFixture);

      const { container } = renderIssueDetail();
      const buttons = await screen.findAllByRole("button", { name: "View issue tree" });
      expect(buttons).toHaveLength(2);

      const parentLine = screen.getByText("Sub-issue of").closest("a")!.parentElement!;
      const parentTreeBtn = within(parentLine).getByRole("button", { name: "View issue tree" });

      const inlineSection = container.querySelector<HTMLElement>('[class~="group/sub-issues"]')!;
      const inlineTreeBtn = within(inlineSection).getByRole("button", { name: "View issue tree" });
      const inlineDisplayBtn = within(inlineSection).getByRole("button", { name: "Display settings" });
      const inlineAddBtn = within(inlineSection).getByRole("button", { name: "Add sub-issue" });

      expect(
        inlineTreeBtn.compareDocumentPosition(inlineDisplayBtn) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(
        inlineDisplayBtn.compareDocumentPosition(inlineAddBtn) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();

      fireEvent.click(inlineTreeBtn);
      await waitFor(() => {
        expect(screen.getByRole("dialog", { name: "Issue tree" })).toBeInTheDocument();
      });
      expect(mockApiObj.getIssueTree).toHaveBeenCalledWith("issue-1", expect.objectContaining({ signal: expect.any(AbortSignal) }));
      expect(within(inlineSection).getByText("Child Issue")).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Issue tree" })).not.toBeInTheDocument();
      });

      fireEvent.click(parentTreeBtn);
      await waitFor(() => {
        expect(screen.getByRole("dialog", { name: "Issue tree" })).toBeInTheDocument();
      });
    });

    it("keeps the inline task tree button usable when the sub-issues list is collapsed", async () => {
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [childIssueFixture],
      });
      mockApiObj.getIssueTree.mockResolvedValue(treeFixture);

      const { container } = renderIssueDetail();
      const buttons = await screen.findAllByRole("button", { name: "View issue tree" });
      expect(buttons).toHaveLength(1);

      const inlineSection = container.querySelector<HTMLElement>('[class~="group/sub-issues"]')!;
      fireEvent.click(within(inlineSection).getByRole("button", { name: "Sub-issues" }));
      expect(within(inlineSection).queryByText("Child Issue")).not.toBeInTheDocument();

      const inlineTreeBtn = within(inlineSection).getByRole("button", { name: "View issue tree" });
      fireEvent.click(inlineTreeBtn);
      await waitFor(() => {
        expect(screen.getByRole("dialog", { name: "Issue tree" })).toBeInTheDocument();
      });
      expect(mockApiObj.getIssueTree).toHaveBeenCalledWith("issue-1", expect.objectContaining({ signal: expect.any(AbortSignal) }));
    });

    it("names the parent once, under the title, with the only task tree button when there are no sub-issues", async () => {
      mockIssueWithParent();

      const { container } = renderIssueDetail();
      expect(await screen.findAllByText("Parent Issue")).toHaveLength(1);
      const buttons = await screen.findAllByRole("button", { name: "View issue tree" });
      expect(buttons).toHaveLength(1);
      expect(buttons[0]!.parentElement).toContainElement(screen.getByText("Sub-issue of"));
      expect(container.querySelector('[class~="group/sub-issues"]')).toBeNull();
    });

    it("keeps the inline task tree button visible and interactive for guests", async () => {
      mockApiObj.listMembers.mockResolvedValue([
        { user_id: "user-1", name: "Test User", email: "test@test.com", role: "guest" },
      ]);
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [childIssueFixture],
      });
      mockApiObj.getIssueTree.mockResolvedValue(treeFixture);

      const { container } = renderIssueDetail();
      await waitFor(() => {
        expect(container.querySelector('[class~="group/sub-issues"]')).not.toBeNull();
      });
      const inlineSection = container.querySelector<HTMLElement>('[class~="group/sub-issues"]')!;
      const inlineTreeBtn = within(inlineSection).getByRole("button", { name: "View issue tree" });
      expect(within(inlineSection).getByRole("button", { name: "Display settings" })).toBeInTheDocument();
      expect(within(inlineSection).queryByRole("button", { name: "Add sub-issue" })).not.toBeInTheDocument();

      fireEvent.click(inlineTreeBtn);
      await waitFor(() => {
        expect(screen.getByRole("dialog", { name: "Issue tree" })).toBeInTheDocument();
      });
    });
  });

  // Deliberately drives the real Base UI DropdownMenu rather than a stub: the
  // bug these tests pin (MUL-5710) was a handler wired to `onSelect`, which
  // typechecks because Menu.Item's props extend the whole div attribute set,
  // then lands on the DOM as the native text-selection event and never fires.
  // Only the real menu reproduces that; any hand-rolled mock hides it.
  describe("unsubscribe menu", () => {
    const subscribedAsMember = [
      {
        issue_id: "issue-1",
        user_type: "member" as const,
        user_id: "user-1",
        reason: "manual" as const,
        created_at: "2026-01-01T00:00:00Z",
      },
    ];

    beforeEach(() => {
      mockApiObj.listIssueSubscribers.mockResolvedValue(subscribedAsMember);
      // The menu only exists when there is a sub-tree for its second item to
      // act on. A childless issue renders a direct button instead — covered
      // by the "no sub-issues" tests below (MUL-5714).
      mockApiObj.listChildIssues.mockResolvedValue({
        issues: [{ ...mockIssue, id: "child-1", parent_issue_id: "issue-1" }],
      });
    });

    // Base UI portals the popup onto document.body; RTL unmounts it, but wipe
    // the body too so a leftover portal can't duplicate menu item names.
    afterEach(() => {
      document.body.innerHTML = "";
    });

    async function openUnsubscribeMenu() {
      renderIssueDetail();
      fireEvent.click(await screen.findByText("Unsubscribe"));
      return screen.findByRole("menu");
    }

    it("unsubscribes the current member when the single-issue item is clicked", async () => {
      await openUnsubscribeMenu();

      fireEvent.click(
        screen.getByRole("menuitem", { name: "Unsubscribe from this issue" }),
      );

      await waitFor(() =>
        expect(mockApiObj.unsubscribeFromIssue).toHaveBeenCalledWith(
          "issue-1",
          "user-1",
          "member",
        ),
      );
      expect(mockApiObj.unsubscribeFromIssueSubtree).not.toHaveBeenCalled();
    });

    it("unsubscribes from the whole subtree when the subtree item is clicked", async () => {
      await openUnsubscribeMenu();

      fireEvent.click(
        screen.getByRole("menuitem", {
          name: "Unsubscribe from this issue and its sub-issues",
        }),
      );

      await waitFor(() =>
        expect(mockApiObj.unsubscribeFromIssueSubtree).toHaveBeenCalledWith(
          "issue-1",
          "user-1",
          "member",
        ),
      );
      expect(mockApiObj.unsubscribeFromIssue).not.toHaveBeenCalled();
    });

    it("still offers the menu while the child count is unknown", async () => {
      // Children never resolve, so the component cannot yet tell a childless
      // issue from one with a sub-tree. The menu is the safe answer: unlike
      // the direct button it never picks an opt-out scope for the user.
      mockApiObj.listChildIssues.mockReturnValue(new Promise(() => {}));
      renderIssueDetail();

      const control = await screen.findByText("Unsubscribe");

      expect(control.getAttribute("aria-haspopup")).toBe("menu");
    });
  });

  describe("while the sub-issue list is loading", () => {
    const subscribed = [{
      issue_id: "issue-1",
      user_type: "member" as const,
      user_id: "user-1",
      reason: "manual" as const,
      created_at: "2026-01-01T00:00:00Z",
    }];

    afterEach(() => {
      document.body.innerHTML = "";
    });

    it.each([
      ["Unsubscribe from this issue", "unsubscribeFromIssue", "unsubscribeFromIssueSubtree"],
      ["Unsubscribe from this issue and its sub-issues", "unsubscribeFromIssueSubtree", "unsubscribeFromIssue"],
    ] as const)("lets the reader choose %s", async (name, called, untouched) => {
      mockApiObj.listIssueSubscribers.mockResolvedValue(subscribed);
      mockApiObj.listChildIssues.mockReturnValue(new Promise(() => {}));
      renderIssueDetail();
      const control = await screen.findByText("Unsubscribe");
      expect(control).toBeVisible();
      fireEvent.click(control);
      fireEvent.click(await screen.findByRole("menuitem", { name }));
      await waitFor(() => expect(mockApiObj[called]).toHaveBeenCalledWith("issue-1", "user-1", "member"));
      expect(mockApiObj[untouched]).not.toHaveBeenCalled();
    });

    it("holds the height of a list whose count another surface already loaded", async () => {
      const child = { ...mockIssue, id: "child-1", identifier: "TES-2", title: "Late child", parent_issue_id: "issue-1" };
      let resolve!: (value: { issues: Issue[] }) => void;
      mockApiObj.listChildIssues.mockReturnValue(new Promise((done) => { resolve = done; }));
      const queryClient = createTestQueryClient();
      queryClient.setQueryData(issueKeys.childProgress("ws-1"), {
        progress: [{ parent_issue_id: "issue-1", done: 0, total: 1 }],
      });
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={queryClient}>
            <IssueDetail issueId="issue-1" />
          </QueryClientProvider>
        </I18nProvider>,
      );
      const placeholder = await screen.findByTestId("sub-issues-placeholder");
      expect(placeholder.lastElementChild!.lastElementChild).toHaveStyle({ height: "36px" });
      await act(async () => resolve({ issues: [child] }));
      expect(await screen.findByText("Late child")).toBeInTheDocument();
      expect(screen.queryByTestId("sub-issues-placeholder")).toBeNull();
    });

    it("holds the rows and stage headings the detail read announced, with nothing cached", async () => {
      mockApiObj.listIssueSubscribers.mockResolvedValue(subscribed);
      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, sub_issue_layout: { total: 5, groups: 3 } });
      mockApiObj.listChildIssues.mockReturnValue(new Promise(() => {}));
      renderIssueDetail();
      const list = (await screen.findByTestId("sub-issues-placeholder")).lastElementChild!;
      expect(list.children).toHaveLength(4);
      expect(list.lastElementChild).toHaveStyle({ height: "184px" });
      // The hint reserves space. It must not settle the opt-out scope.
      expect((await screen.findByText("Unsubscribe")).getAttribute("aria-haspopup")).toBe("menu");
    });

    it("does not take an announced zero for a settled answer", async () => {
      mockApiObj.listIssueSubscribers.mockResolvedValue(subscribed);
      mockApiObj.getIssue.mockResolvedValue({ ...mockIssue, sub_issue_layout: { total: 0, groups: 0 } });
      mockApiObj.listChildIssues.mockReturnValue(new Promise(() => {}));
      renderIssueDetail();
      expect((await screen.findByText("Unsubscribe")).getAttribute("aria-haspopup")).toBe("menu");
      expect(screen.queryByTestId("sub-issues-placeholder")).toBeNull();
    });
  });

  // The reported bug: on an issue with no sub-issues the only way to leave was
  // a menu whose second item pointed at a sub-tree that does not exist
  // (MUL-5714).
  describe("unsubscribe without sub-issues", () => {
    const subscribedAsMember = [
      {
        issue_id: "issue-1",
        user_type: "member" as const,
        user_id: "user-1",
        reason: "manual" as const,
        created_at: "2026-01-01T00:00:00Z",
      },
    ];

    beforeEach(() => {
      mockApiObj.listIssueSubscribers.mockResolvedValue(subscribedAsMember);
      mockApiObj.listChildIssues.mockResolvedValue({ issues: [] });
    });

    afterEach(() => {
      document.body.innerHTML = "";
    });

    // The label is the same either way, so aria-haspopup is what separates the
    // menu trigger from the plain button. The subscribers query resolves first,
    // so the control is briefly the trigger before the child count settles —
    // wait for the collapsed form rather than grabbing the first match.
    async function findDirectUnsubscribeButton() {
      return waitFor(() => {
        const el = screen.getByText("Unsubscribe");
        expect(el.getAttribute("aria-haspopup")).toBeNull();
        return el;
      });
    }

    it("unsubscribes in one click, with no menu", async () => {
      renderIssueDetail();

      fireEvent.click(await findDirectUnsubscribeButton());

      await waitFor(() =>
        expect(mockApiObj.unsubscribeFromIssue).toHaveBeenCalledWith(
          "issue-1",
          "user-1",
          "member",
        ),
      );
      expect(screen.queryByRole("menu")).toBeNull();
    });

    // Another client adds the first sub-issue. Most refetches wait for the
    // coalesced window (#12686), but the loaded empty list must not keep
    // answering "no sub-issues" meanwhile: the direct button would leave just
    // this issue without offering the sub-tree.
    it("offers the scope menu as soon as another client adds the first sub-issue", async () => {
      const { queryClient } = renderIssueDetail();
      await findDirectUnsubscribeButton();

      const child = { ...mockIssue, id: "child-1", parent_issue_id: "issue-1" };
      mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
      act(() => {
        onIssueCreated(queryClient, "ws-1", child);
      });

      await waitFor(() =>
        expect(screen.getByText("Unsubscribe").getAttribute("aria-haspopup")).toBe("menu"),
      );
    });

    it("keeps the scope menu when the first sub-issue is edited before the refresh", async () => {
      const { queryClient } = renderIssueDetail();
      await findDirectUnsubscribeButton();

      const child = { ...mockIssue, id: "child-1", parent_issue_id: "issue-1", revision: 1 };
      mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
      act(() => {
        queryClient.setQueryData(issueKeys.detail("ws-1", child.id), child);
        onIssueCreated(queryClient, "ws-1", child);
        // The update rewrites the parent's empty children list in place,
        // which must not settle it as "no sub-issues".
        onIssueUpdated(queryClient, "ws-1", { id: child.id, title: "renamed", revision: 2 });
      });

      await waitFor(() =>
        expect(screen.getByText("Unsubscribe").getAttribute("aria-haspopup")).toBe("menu"),
      );
      await new Promise((r) => setTimeout(r, 50));
      expect(screen.getByText("Unsubscribe").getAttribute("aria-haspopup")).toBe("menu");
    });

    // The scope choice, pinned. RemoveIssueSubscriber writes
    // opt_out_scope='issue'; the subtree route writes 'subtree', which also
    // blocks FUTURE children from re-subscribing the user. Collapsing the menu
    // must not quietly upgrade a one-issue opt-out into a whole-tree one
    // (server/pkg/db/queries/subscriber.sql).
    it("uses the root-only route, never the subtree one", async () => {
      renderIssueDetail();

      fireEvent.click(await findDirectUnsubscribeButton());

      await waitFor(() =>
        expect(mockApiObj.unsubscribeFromIssue).toHaveBeenCalled(),
      );
      expect(mockApiObj.unsubscribeFromIssueSubtree).not.toHaveBeenCalled();
    });

    it("sends one request for a rapid double-click", async () => {
      let release: (() => void) | undefined;
      mockApiObj.unsubscribeFromIssue.mockReturnValue(
        new Promise<void>((resolve) => {
          release = () => resolve();
        }),
      );
      renderIssueDetail();
      const button = await findDirectUnsubscribeButton();

      // Same tick, no await between. React Query flushes isPending in a
      // microtask, so `disabled` has not landed yet and the second click still
      // reaches an enabled button — the in-flight guard is what stops it. Two
      // overlapping toggles is the one case the mutation's whole-list snapshot
      // cannot survive: the second snapshots the first one's optimistic patch
      // and rolls back to it (MUL-5714).
      fireEvent.click(button);
      fireEvent.click(button);

      // Both handlers already ran synchronously; only the request dispatch is
      // async. So once any call has landed, the count is final.
      await waitFor(() =>
        expect(mockApiObj.unsubscribeFromIssue).toHaveBeenCalled(),
      );
      expect(mockApiObj.unsubscribeFromIssue).toHaveBeenCalledTimes(1);
      release?.();
    });

    it("disables the button while the toggle is in flight, then reports failure", async () => {
      let reject: ((err: Error) => void) | undefined;
      mockApiObj.unsubscribeFromIssue.mockReturnValue(
        new Promise<void>((_resolve, rej) => {
          reject = (err) => rej(err);
        }),
      );
      renderIssueDetail();
      const button = await findDirectUnsubscribeButton();

      fireEvent.click(button);

      await waitFor(() =>
        expect((button as HTMLButtonElement).disabled).toBe(true),
      );

      reject?.(new Error("boom"));

      // The optimistic patch rolls itself back, restoring the exact row the
      // user started from — without this message that is indistinguishable
      // from a button that never fired.
      await waitFor(() =>
        expect(toast.error).toHaveBeenCalledWith(
          enIssues.detail.subscription_update_failed,
        ),
      );
      await waitFor(() =>
        expect((button as HTMLButtonElement).disabled).toBe(false),
      );
    });
  });

  // Opening an issue again reuses its sub-issue list instead of refetching it
  // (MUL-12114), so the control answers from the cache unless that list was
  // marked outdated in the meantime.
  describe("unsubscribe when the issue is opened again", () => {
    const child = { ...mockIssue, id: "child-1", parent_issue_id: "issue-1", revision: 1 };
    const childrenKey = issueKeys.children("ws-1", "issue-1");
    const control = () => screen.findByText("Unsubscribe");

    beforeEach(() => {
      mockApiObj.listIssueSubscribers.mockResolvedValue([
        {
          issue_id: "issue-1",
          user_type: "member" as const,
          user_id: "user-1",
          reason: "manual" as const,
          created_at: "2026-01-01T00:00:00Z",
        },
      ]);
    });

    afterEach(() => {
      document.body.innerHTML = "";
    });

    /** Opens the issue with `children`, leaves it, and returns how to reopen it. */
    async function visit(children: Issue[]) {
      mockApiObj.listChildIssues.mockResolvedValue({ issues: children });
      const queryClient = createQueryClient();
      const open = () =>
        render(
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <QueryClientProvider client={queryClient}>
              <IssueDetail issueId="issue-1" />
            </QueryClientProvider>
          </I18nProvider>,
        );
      const { unmount } = open();
      await control();
      await waitFor(() => expect(queryClient.getQueryData(childrenKey)).toEqual(children));
      unmount();
      return { queryClient, open };
    }

    it("acts directly without sub-issues, with no new request", async () => {
      const { open } = await visit([]);
      open();
      expect((await control()).getAttribute("aria-haspopup")).toBeNull();
      expect(mockApiObj.listChildIssues).toHaveBeenCalledTimes(1);
    });

    it("offers the scope menu with sub-issues, with no new request", async () => {
      const { open } = await visit([child]);
      open();
      expect((await control()).getAttribute("aria-haspopup")).toBe("menu");
      expect(mockApiObj.listChildIssues).toHaveBeenCalledTimes(1);
    });

    it("offers the scope menu on an outdated empty list until the refetch settles it", async () => {
      const { queryClient, open } = await visit([]);
      let land = (_: { issues: Issue[] }) => {};
      mockApiObj.listChildIssues.mockReturnValue(new Promise((resolve) => { land = resolve; }));
      // A reconnect, then an update that rewrites the empty list in place.
      await queryClient.invalidateQueries({ queryKey: issueKeys.all("ws-1") });
      onIssueUpdated(queryClient, "ws-1", { id: child.id, title: "renamed", revision: 2 }, { parentChanged: false, prevParentIssueId: "issue-1" });

      open();
      expect((await control()).getAttribute("aria-haspopup")).toBe("menu");
      expect(mockApiObj.listChildIssues).toHaveBeenCalledTimes(2);

      act(() => land({ issues: [] }));
      await waitFor(() => expect(screen.getByText("Unsubscribe").getAttribute("aria-haspopup")).toBeNull());
    });
  });

  // Before the subscribers query resolves the hook's list defaults to empty,
  // which reads as "not subscribed" for everyone. Rendering that default
  // showed a Subscribe button to people who were already subscribed, and a
  // click landing in that window sent a subscribe instead of the unsubscribe
  // they meant (MUL-5714).
  describe("subscription inherited from the project", () => {
    beforeEach(() => {
      mockApiObj.listIssueSubscribers.mockResolvedValue([
        {
          issue_id: "issue-1",
          user_type: "member" as const,
          user_id: "user-1",
          reason: "project" as const,
          created_at: "2026-01-01T00:00:00Z",
        },
      ]);
      mockApiObj.listChildIssues.mockResolvedValue({ issues: [] });
    });

    afterEach(() => {
      document.body.innerHTML = "";
    });

    it("labels the project source and leaves only this issue", async () => {
      renderIssueDetail();

      expect(await screen.findByText("Via project")).toBeInTheDocument();
      const button = await waitFor(() => {
        const el = screen.getByText("Unsubscribe");
        expect(el.getAttribute("aria-haspopup")).toBeNull();
        return el;
      });
      fireEvent.click(button);

      await waitFor(() =>
        expect(mockApiObj.unsubscribeFromIssue).toHaveBeenCalledWith(
          "issue-1",
          "user-1",
          "member",
        ),
      );
      expect(mockApiObj.unsubscribeFromIssueSubtree).not.toHaveBeenCalled();
    });
  });

  describe("subscription state before the query resolves", () => {
    afterEach(() => {
      document.body.innerHTML = "";
    });

    it("renders no subscribe control while subscribers are loading", async () => {
      mockApiObj.listIssueSubscribers.mockReturnValue(new Promise(() => {}));
      renderIssueDetail();

      // Wait for the issue itself, so this asserts on a rendered page rather
      // than on the loading skeleton.
      await screen.findAllByText("Implement authentication");

      expect(screen.queryByText("Subscribe")).toBeNull();
      expect(screen.queryByText("Unsubscribe")).toBeNull();
    });

    it("renders Subscribe once the query says the user is not subscribed", async () => {
      mockApiObj.listIssueSubscribers.mockResolvedValue([]);
      renderIssueDetail();

      expect(await screen.findByText("Subscribe")).toBeTruthy();
    });
  });

  // Same cold-cache hazard as the Subscribe button, but worse to act on. Every
  // checkbox here is drawn from the subscribers list, so an unresolved query
  // renders everyone — including people who ARE subscribed — as unchecked.
  // Clicking one of those rows sends an explicit subscribe, which rewrites the
  // target's reason to 'manual' and clears any opt-out scope
  // (server/pkg/db/queries/subscriber.sql), discarding a delegated
  // subscription or a deliberate opt-out (MUL-5714).
  describe("subscriber picker before the query resolves", () => {
    // The picker sits next to the subscribe control in the Activity header.
    // Anchor on the heading, not on that control — the whole point of these
    // cases is that it is not rendered yet.
    async function openSubscriberPicker() {
      const heading = await screen.findByText("Activity");
      const header = heading.parentElement?.parentElement;
      const trigger = header?.querySelector('[data-trigger="popover"]');
      if (!trigger) throw new Error("subscriber picker trigger not found");
      fireEvent.click(trigger);
      return waitFor(() => {
        const content = document.querySelector('[data-slot="popover-content"]');
        if (!content) throw new Error("picker did not open");
        return content;
      });
    }

    function memberRow(content: Element) {
      const row = Array.from(
        content.querySelectorAll('[data-slot="command-item"]'),
      ).find((el) => el.textContent?.includes("Test User"));
      if (!row) throw new Error("member row not found");
      return row;
    }

    it("disables the rows while subscribers are loading", async () => {
      mockApiObj.listIssueSubscribers.mockReturnValue(new Promise(() => {}));
      renderIssueDetail();

      const row = memberRow(await openSubscriberPicker());

      expect(row.getAttribute("data-disabled")).toBe("true");

      fireEvent.click(row);

      expect(mockApiObj.subscribeToIssue).not.toHaveBeenCalled();
      expect(mockApiObj.unsubscribeFromIssue).not.toHaveBeenCalled();
    });

    it("disables the rows when the subscribers query failed", async () => {
      mockApiObj.listIssueSubscribers.mockRejectedValue(new Error("boom"));
      renderIssueDetail();

      const row = memberRow(await openSubscriberPicker());

      expect(row.getAttribute("data-disabled")).toBe("true");

      fireEvent.click(row);

      expect(mockApiObj.subscribeToIssue).not.toHaveBeenCalled();
      expect(mockApiObj.unsubscribeFromIssue).not.toHaveBeenCalled();
    });

    it("enables the rows once the query has a real answer", async () => {
      mockApiObj.listIssueSubscribers.mockResolvedValue([]);
      renderIssueDetail();
      // Wait for the resolved state before opening, so this is not just the
      // pending case passing by accident.
      await screen.findByText("Subscribe");

      const row = memberRow(await openSubscriberPicker());

      expect(row.getAttribute("data-disabled")).not.toBe("true");

      fireEvent.click(row);

      await waitFor(() =>
        expect(mockApiObj.subscribeToIssue).toHaveBeenCalledWith(
          "issue-1",
          "user-1",
          "member",
        ),
      );
    });
  });

  const member = {
    id: "member-1", user_id: "user-1", name: "Test User", email: "test@test.com",
    workspace_id: "ws-1", role: "member", avatar_url: null, created_at: "2026-01-01T00:00:00Z",
  } as const;

  it.each([
    ["a guest", [{ ...member, role: "guest" }], mockIssue],
    ["an unresolved role", [], mockIssue],
    ["membership in a different workspace", [{ ...member, workspace_id: "ws-2" }], mockIssue],
    ["an issue from the previous workspace", [member], { ...mockIssue, workspace_id: "ws-2" }],
  ] as const)("never requests a notification level for %s", async (_, members, issue) => {
    configStore.getState().setIssueNotifyLevelSupported(true);
    onTestFinished(() => configStore.getState().setIssueNotifyLevelSupported(false));
    mockApiObj.listMembers.mockResolvedValue(members);
    mockApiObj.getIssue.mockResolvedValue(issue);
    renderIssueDetail();

    // Wait for the Activity header, including its ordinary subscription action.
    expect(await screen.findByText("Subscribe")).toBeVisible();
    expect(mockApiObj.issueNotifyLevel).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: /^Notifications/ })).toBeNull();
  });

  it("shows a member's notification level and hides the cached setting on role loss", async () => {
    configStore.getState().setIssueNotifyLevelSupported(true);
    onTestFinished(() => configStore.getState().setIssueNotifyLevelSupported(false));
    mockApiObj.listMembers.mockResolvedValue([member]);
    const { queryClient } = renderIssueDetail();
    expect(await screen.findByRole("button", { name: /Notifications.*Mute/ })).toBeVisible();
    expect(mockApiObj.issueNotifyLevel).toHaveBeenCalledTimes(1);
    const guest = { ...member, role: "guest" } as const;
    mockApiObj.listMembers.mockResolvedValue([guest]);
    act(() => {
      queryClient.setQueryData(memberListOptions("ws-1").queryKey, [guest]);
    });
    await waitFor(() => expect(screen.queryByRole("button", { name: /^Notifications/ })).toBeNull());
    expect(mockApiObj.issueNotifyLevel).toHaveBeenCalledTimes(1);
  });

  // A guest changes only its own subscription (MUL-9869): it sees who follows
  // the issue, but gets no picker that would subscribe someone else.
  it("shows a guest the subscribers without the picker", async () => {
    mockApiObj.listMembers.mockResolvedValue([
      { user_id: "user-1", name: "Test User", email: "test@test.com", role: "guest" },
    ]);
    mockApiObj.listIssueSubscribers.mockResolvedValue([
      {
        issue_id: "issue-1",
        user_type: "agent" as const,
        user_id: "agent-1",
        reason: "manual" as const,
        created_at: "2026-01-01T00:00:00Z",
      },
    ]);
    renderIssueDetail();

    expect(await screen.findByText("Subscribe")).toBeTruthy();
    const header = (await screen.findByText("Activity")).parentElement?.parentElement;
    await waitFor(() => expect(header?.querySelector('[data-slot="avatar-group"]')).not.toBeNull());
    expect(header?.querySelector('[data-trigger="popover"]')).toBeNull();
    document.body.innerHTML = "";
  });

  it("keeps the initial assignment block before a later mention and its run (MUL-7632)", async () => {
    const assignment: AgentTask = {
      id: "initial-assignment", agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1",
      kind: "direct", status: "running", priority: 0,
      created_at: "2026-01-16T00:00:00Z", started_at: "2026-01-16T00:00:00Z",
      dispatched_at: null, completed_at: null, result: null, error: null, delivered_comment_ids: [],
    };
    mockApiObj.listTimeline.mockResolvedValue([]);
    mockApiObj.listTasksByIssue.mockResolvedValue([assignment]);
    const client = createTestQueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={client}>
          <IssueDetail issueId="issue-1" defaultSidebarOpen={false} />
        </QueryClientProvider>
      </I18nProvider>,
    );
    await waitFor(() => expect(container.querySelector('[data-run-slot-id="initial-assignment"]')).not.toBeNull());
    const initialSlot = container.querySelector('[data-run-slot-id="initial-assignment"]')!;
    const mention: TimelineEntry = {
      type: "comment", id: "later-mention", actor_type: "member", actor_id: "user-1",
      content: "Please handle the other task", parent_id: null, created_at: "2026-01-16T00:01:00Z",
    };
    const mentionedRun: AgentTask = {
      ...assignment, id: "mentioned-run", agent_id: "agent-2", trigger_comment_id: mention.id,
      created_at: "2026-01-16T00:01:01Z", delivered_comment_ids: [mention.id],
    };
    mockApiObj.listTimeline.mockResolvedValue([mention]);
    mockApiObj.listTasksByIssue.mockResolvedValue([assignment, mentionedRun]);
    act(() => {
      client.setQueryData(issueKeys.timeline("issue-1"), [mention]);
      client.setQueryData(issueKeys.tasks("issue-1"), [assignment, mentionedRun]);
    });
    await screen.findByText(mention.content!);
    await waitFor(() => expect(container.querySelector('[data-run-id="mentioned-run"]')).not.toBeNull());
    expect(container.querySelector('[data-run-slot-id="initial-assignment"]')).toBe(initialSlot);
    const mentionBlock = container.querySelector("#comment-later-mention")!;
    expect(initialSlot.compareDocumentPosition(mentionBlock) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(mentionBlock.querySelector('[data-run-id="mentioned-run"]')).not.toBeNull();
  });

  // MUL-7211 regression: a standalone run's published reply belongs at the
  // reply's own time. It used to render in the run's ENQUEUE slot while the
  // card showed the reply time, pushing it above every comment written while
  // the run worked. Ordering matrix lives in comment-runs.test.ts.
  it("renders an assignment run's reply after the comments it followed", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "comment", id: "midway", actor_type: "member", actor_id: "user-1",
        content: "Remember the E2E pass", parent_id: null,
        created_at: "2026-01-17T00:00:00Z", updated_at: "2026-01-17T00:00:00Z", comment_type: "comment",
      },
      {
        type: "comment", id: "run-reply", actor_type: "agent", actor_id: "agent-1",
        content: "step1 done", parent_id: null, source_task_id: "task-early",
        created_at: "2026-01-18T00:00:00Z", updated_at: "2026-01-18T00:00:00Z", comment_type: "comment",
      },
    ]);
    mockApiObj.listTasksByIssue.mockResolvedValue([{
      id: "task-early", agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1",
      kind: "issue", status: "completed", priority: 0,
      dispatched_at: "2026-01-16T00:00:00Z", started_at: "2026-01-16T00:00:00Z",
      completed_at: "2026-01-18T00:00:00Z", result: { comment: "step1 done" }, error: null,
      created_at: "2026-01-16T00:00:00Z", delivered_comment_ids: [],
    }]);

    const { container } = renderIssueDetail();
    await screen.findByText("Remember the E2E pass");
    await screen.findByText("step1 done");

    const rendered = Array.from(container.querySelectorAll("[id^='comment-']")).map((el) => el.id);
    expect(rendered.indexOf("comment-midway")).toBeLessThan(rendered.indexOf("comment-run-reply"));
  });

  // MUL-7548 regression: a comment-triggered run that posts several comments
  // used to render its latest one first — the run slot after the trigger held
  // only the latest, and the earlier ones followed it (or stayed top-level).
  // Each comment reads at its own time, so a reply written between two of the
  // run's comments stays between them (MUL-7628).
  it.each([
    { placement: "top-level", parentId: null },
    { placement: "in the trigger's thread", parentId: "confirm" },
  ])("renders every comment of a run in posting order when posted $placement", async ({ parentId }) => {
    const agentComment = (id: string, content: string, created_at: string): TimelineEntry => ({
      type: "comment", id, actor_type: "agent", actor_id: "agent-1", content, parent_id: parentId,
      source_task_id: "task-steps", created_at, updated_at: created_at, comment_type: "comment",
    });
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "comment", id: "confirm", actor_type: "member", actor_id: "user-1",
        content: "Confirmed", parent_id: null,
        created_at: "2026-01-17T00:00:00Z", updated_at: "2026-01-17T00:00:00Z", comment_type: "comment",
      },
      agentComment("step2", "Step 2 done", "2026-01-17T00:10:00Z"),
      {
        type: "comment", id: "aside", actor_type: "member", actor_id: "user-1",
        content: "Check the tests too", parent_id: "confirm",
        created_at: "2026-01-17T00:15:00Z", updated_at: "2026-01-17T00:15:00Z", comment_type: "comment",
      },
      agentComment("step3", "Step 3 done", "2026-01-17T00:20:00Z"),
    ]);
    mockApiObj.listTasksByIssue.mockResolvedValue([{
      id: "task-steps", agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1",
      kind: "issue", status: "running", priority: 0,
      dispatched_at: "2026-01-17T00:00:01Z", started_at: "2026-01-17T00:00:01Z",
      completed_at: null, result: null, error: null,
      created_at: "2026-01-17T00:00:01Z", trigger_comment_id: "confirm", delivered_comment_ids: ["confirm"],
    }]);

    const { container } = renderIssueDetail();
    await screen.findByText("Step 2 done");
    await screen.findByText("Step 3 done");

    const rendered = Array.from(container.querySelectorAll("[id^='comment-']")).map((el) => el.id)
      .filter((id) => ["comment-confirm", "comment-step2", "comment-aside", "comment-step3"].includes(id));
    expect(rendered).toEqual(["comment-confirm", "comment-step2", "comment-aside", "comment-step3"]);
  });

  // MUL-10549: a babysitter's scheduled checks that leave no comment fold
  // into one line instead of a card each.
  it("folds consecutive runs that left no comment into one line", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "comment", id: "ask", actor_type: "member", actor_id: "user-1",
        content: "Keep an eye on QA", parent_id: null,
        created_at: "2026-01-17T00:00:00Z", updated_at: "2026-01-17T00:00:00Z", comment_type: "comment",
      },
    ]);
    const quiet = (id: string, minute: number) => ({
      id, agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1", kind: "issue", status: "completed", priority: 0,
      dispatched_at: `2026-01-17T01:${minute}:00Z`, started_at: `2026-01-17T01:${minute}:00Z`,
      completed_at: `2026-01-17T01:${minute}:30Z`, result: null, error: null,
      created_at: `2026-01-17T01:${minute}:00Z`, delivered_comment_ids: [],
    });
    mockApiObj.listTasksByIssue.mockResolvedValue([quiet("check-1", 10), quiet("check-2", 40), quiet("check-3", 50)]);

    const { container } = renderIssueDetail();
    const fold = await screen.findByRole("button", { name: /ran 3 times without commenting/ });
    expect(fold).toHaveAttribute("aria-expanded", "false");
    expect(container.querySelector('[data-run-slot-id="check-1"]')).toBeNull();

    fireEvent.click(fold);
    expect(fold).toHaveAttribute("aria-expanded", "true");
    await waitFor(() => expect(container.querySelectorAll("[data-run-slot-id^='check-']")).toHaveLength(3));
  });

  // #12017 review: the run's row can leave the list while a header-chip jump is
  // still landing, because the run finished quietly and folded away or because
  // the reader switched filters. The jump must end there, not fire when the run
  // is shown again later.
  it.each(["folds away", "is filtered out"] as const)("drops a run jump whose run %s before it lands", async (kind) => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "comment", id: "ask", actor_type: "member", actor_id: "user-1",
        content: "Keep an eye on QA", parent_id: null,
        created_at: "2026-01-17T00:00:00Z", updated_at: "2026-01-17T00:00:00Z", comment_type: "comment",
      },
    ]);
    const quiet = (id: string, minute: number): AgentTask => ({
      id, agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1", status: "completed", priority: 0,
      dispatched_at: `2026-01-17T01:${minute}:00Z`, started_at: `2026-01-17T01:${minute}:00Z`,
      completed_at: `2026-01-17T01:${minute}:30Z`, result: null, error: null,
      created_at: `2026-01-17T01:${minute}:00Z`, delivered_comment_ids: [],
    });
    const live: AgentTask = { ...quiet("live", 50), status: "running", completed_at: null };
    mockApiObj.listTasksByIssue.mockResolvedValue([quiet("check-1", 10), quiet("check-2", 40), live]);
    const { container, queryClient } = renderIssueDetail();
    await waitFor(() => expect(container.querySelector('[data-run-slot-id="live"]')).not.toBeNull());

    fireEvent.click(screen.getByRole("button", { name: "Claude Agent is working" }));
    const goToRun = await screen.findByRole("button", { name: /Go to run/ });
    // Keep the landing frame queued while React Query delivers the task update.
    vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
    try {
      scrollToIndexSpy.mockClear();
      scrollIntoViewIndexSpy.mockClear();
      fireEvent.click(goToRun);

      if (kind === "folds away") {
        const completedTasks = [quiet("check-1", 10), quiet("check-2", 40), quiet("live", 50)];
        mockApiObj.listTasksByIssue.mockResolvedValue(completedTasks);
        act(() => queryClient.setQueryData(issueKeys.tasks("issue-1"), completedTasks));
      } else {
        fireEvent.click(screen.getByRole("tab", { name: /Activity/i }));
      }
      await waitFor(() => expect(container.querySelector('[data-run-slot-id="live"]')).toBeNull());
      act(() => { vi.advanceTimersToNextFrame(); });

      fireEvent.click(kind === "folds away"
        ? await screen.findByRole("button", { name: /ran 3 times without commenting/ })
        : screen.getByRole("tab", { name: /^All$/i }));
      await waitFor(() => expect(container.querySelector('[data-run-slot-id="live"]')).not.toBeNull());
      act(() => { vi.advanceTimersToNextFrame(); });
      expect(scrollToIndexSpy).not.toHaveBeenCalled();
      expect(scrollIntoViewIndexSpy).not.toHaveBeenCalled();
      expect(hasHighlightedComment(container)).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("folds only older non-focus long comments when auto-fold preference is enabled (MUL-10733)", async () => {
    const longMarkdown = (title: string) =>
      `## ${title}\n\n` + `${title} detailed analysis content. `.repeat(120);
    const entries: TimelineEntry[] = [
      {
        ...mockTimeline[0]!,
        id: "old-long",
        content: longMarkdown("Older report"),
        created_at: "2026-01-16T01:00:00Z",
        updated_at: "2026-01-16T01:00:00Z",
      },
      {
        ...mockTimeline[0]!,
        id: "pinned-long",
        content: longMarkdown("Pinned decision"),
        pinned_at: "2026-01-16T02:00:00Z",
        pinned_by_type: "member",
        pinned_by_id: "user-1",
        created_at: "2026-01-16T02:00:00Z",
        updated_at: "2026-01-16T02:00:00Z",
      },
      {
        ...mockTimeline[0]!,
        id: "linked-long",
        content: longMarkdown("Deep-linked review"),
        created_at: "2026-01-16T03:00:00Z",
        updated_at: "2026-01-16T03:00:00Z",
      },
      {
        ...mockTimeline[0]!,
        id: "latest-long",
        content: longMarkdown("Latest update"),
        created_at: "2026-01-16T04:00:00Z",
        updated_at: "2026-01-16T04:00:00Z",
      },
    ];
    mockApiObj.listTimeline.mockResolvedValue(entries);
    useCommentComposerStore.setState({ autoFoldLongComments: true });
    const heightSpy = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(1600);
    try {
      const { container } = renderIssueDetailWithHighlight("linked-long");
      await screen.findByText(/Latest update/);
      expect(container.querySelector('[data-comment-body-collapsed="old-long"]')).not.toBeNull();
      expect(container.querySelector('[data-comment-body-collapsed="pinned-long"]')).toBeNull();
      expect(container.querySelector('[data-comment-body-collapsed="linked-long"]')).toBeNull();
      expect(container.querySelector('[data-comment-body-collapsed="latest-long"]')).toBeNull();
    } finally {
      heightSpy.mockRestore();
    }
  });

  // MUL-10723: a single quiet run merges into adjacent activities as an inline
  // row instead of splitting the timeline with a standalone run card, and the
  // header filter toggles All / Comments / Activity cleanly.
  it("merges a single quiet run into the process track and filters comments vs activity", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
        action: "status_changed", details: { from: "todo", to: "in_progress" },
        created_at: "2026-01-17T00:00:00Z",
      },
      {
        type: "activity", id: "a2", actor_type: "member", actor_id: "user-1",
        action: "priority_changed", details: { from: "low", to: "high" },
        created_at: "2026-01-17T00:30:00Z",
      },
      {
        type: "comment", id: "c1", actor_type: "member", actor_id: "user-1",
        content: "Ready for decision", parent_id: null,
        created_at: "2026-01-17T01:00:00Z", updated_at: "2026-01-17T01:00:00Z", comment_type: "comment",
      },
    ] as TimelineEntry[]);
    mockApiObj.listTasksByIssue.mockResolvedValue([
      {
        id: "quiet-1", agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1", kind: "issue",
        status: "completed", priority: 0,
        dispatched_at: "2026-01-17T00:15:00Z", started_at: "2026-01-17T00:15:00Z",
        completed_at: "2026-01-17T00:16:00Z", result: null, error: null,
        created_at: "2026-01-17T00:15:00Z", delivered_comment_ids: [],
      },
    ]);

    const { container } = renderIssueDetail();

    // [a1, quiet-1, a2] precedes c1 -> folds into one semantic summary naming status + quiet run + total.
    const fold = await screen.findByRole("button", { name: /Status: In Progress.*1 quiet run.*3 activities/i });
    expect(fold).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByText("Ready for decision")).toBeInTheDocument();

    // Expanding renders quiet-1 as an inline quiet-row, not a standalone card.
    fireEvent.click(fold);
    await waitFor(() => expect(container.querySelector('[data-quiet-run-row][data-run-slot-id="quiet-1"]')).not.toBeNull());

    // Header filter: Comments hides process groups; Activity replaces full comment cards
    // with compact single-line timeline rows.
    fireEvent.click(screen.getByRole("tab", { name: /Comments/i }));
    await waitFor(() => expect(container.querySelector("[data-process-group]")).toBeNull());
    expect(screen.getByText("Ready for decision")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: /Activity/i }));
    await waitFor(() => expect(container.querySelector("#comment-c1")).toBeNull());
    expect(container.querySelector("[data-activity-stream]")).not.toBeNull();
    expect(container.querySelector("[data-process-group]")).toBeNull();
    expect(container.querySelector('[data-activity-comment-id="c1"]')).toHaveTextContent(/commented: Ready for decision/i);

    fireEvent.click(screen.getByRole("tab", { name: /^All$/i }));
    await waitFor(() => expect(container.querySelector("#comment-c1")).not.toBeNull());
    expect(container.querySelector('[data-activity-comment-id="c1"]')).toBeNull();
  });

  it("lets the reader switch timeline filters after a deep link has landed", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
        action: "created", details: {}, created_at: "2026-01-17T00:00:00Z",
      },
      {
        type: "comment", id: "c1", actor_type: "member", actor_id: "user-1",
        content: "Deep-linked target comment", parent_id: null,
        created_at: "2026-01-17T01:00:00Z", updated_at: "2026-01-17T01:00:00Z", comment_type: "comment",
      },
    ] as TimelineEntry[]);

    const onHighlightLanded = vi.fn();
    const queryClient = createTestQueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={queryClient}>
          <IssueDetail issueId="issue-1" highlightCommentId="c1" onHighlightLanded={onHighlightLanded} />
        </QueryClientProvider>
      </I18nProvider>,
    );

    await waitFor(() => expect(onHighlightLanded).toHaveBeenCalledTimes(1));

    const activityTab = screen.getByRole("tab", { name: /Activity/i });
    fireEvent.click(activityTab);
    await waitFor(() => expect(activityTab).toHaveAttribute("aria-selected", "true"));
    expect(container.querySelector("#comment-c1")).toBeNull();
    expect(container.querySelector('[data-activity-comment-id="c1"]')).not.toBeNull();
  });

  it("switches out of Activity filter and scrolls when jumping to a pinned comment", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
        action: "created", details: {}, created_at: "2026-01-17T00:00:00Z",
      },
      {
        type: "comment", id: "c-pinned", actor_type: "member", actor_id: "user-1",
        content: "Pinned decision summary", parent_id: null,
        pinned_at: "2026-01-18T00:00:00Z", pinned_by_type: "member", pinned_by_id: "user-1",
        created_at: "2026-01-17T01:00:00Z", updated_at: "2026-01-17T01:00:00Z", comment_type: "comment",
      },
    ] as TimelineEntry[]);

    const { container } = renderIssueDetail();
    await waitFor(() => expect(container.querySelector("#comment-c-pinned")).not.toBeNull());

    fireEvent.click(screen.getByRole("tab", { name: /Activity/i }));
    await waitFor(() => expect(container.querySelector("#comment-c-pinned")).toBeNull());
    scrollToIndexSpy.mockClear();

    const pinned = screen.getByRole("region", { name: "Pinned comments" });
    fireEvent.click(within(pinned).getByRole("button", { name: /Pinned decision summary/ }));

    await waitFor(() => expect(screen.getByRole("tab", { name: /^All$/i })).toHaveAttribute("aria-selected", "true"));
    await waitFor(() => expect(scrollToIndexSpy).toHaveBeenLastCalledWith({ index: 1, align: "start", offset: -16 }));
    await waitFor(() => expect(container.querySelector("#comment-c-pinned")).not.toBeNull());
  });

  it("renders more than 3 pinned comments and keeps Pin to top enabled on unpinned comments", async () => {
    const pinnedEntries: TimelineEntry[] = [1, 2, 3, 4].map((n) => ({
      type: "comment",
      id: `c-pinned-${n}`,
      actor_type: "member",
      actor_id: "user-1",
      content: `Pinned decision ${n}`,
      parent_id: null,
      pinned_at: `2026-01-18T0${n}:00:00Z`,
      pinned_by_type: "member",
      pinned_by_id: "user-1",
      created_at: `2026-01-17T0${n}:00:00Z`,
      updated_at: `2026-01-17T0${n}:00:00Z`,
      comment_type: "comment",
    }));
    const unpinnedEntry: TimelineEntry = {
      type: "comment",
      id: "c-unpinned-5",
      actor_type: "member",
      actor_id: "user-1",
      content: "Fifth comment ready to pin",
      parent_id: null,
      created_at: "2026-01-17T05:00:00Z",
      updated_at: "2026-01-17T05:00:00Z",
      comment_type: "comment",
    };
    mockApiObj.listTimeline.mockResolvedValue([...pinnedEntries, unpinnedEntry]);

    renderIssueDetail();
    const pinnedRegion = await screen.findByRole("region", { name: "Pinned comments" });
    expect(within(pinnedRegion).getAllByRole("button")).toHaveLength(4);
    for (let n = 1; n <= 4; n++) {
      expect(within(pinnedRegion).getByRole("button", { name: new RegExp(`Pinned decision ${n}`) })).toBeInTheDocument();
    }

    const actionButtons = screen.getAllByRole("button", { name: "Comment actions" });
    fireEvent.click(actionButtons[actionButtons.length - 1]!);
    const pinItem = await screen.findByRole("menuitem", { name: "Pin to top" });
    expect(pinItem).not.toHaveAttribute("aria-disabled", "true");
  });

  it("switches out of Activity filter and scrolls when jumping to an active run from the header chip", async () => {
    const activeTask: AgentTask = {
      id: "task-active-1", agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1",
      status: "running", priority: 0, created_at: "2026-01-17T01:00:00Z",
      started_at: "2026-01-17T01:00:01Z", dispatched_at: "2026-01-17T01:00:01Z",
      completed_at: null, result: null, error: null, delivered_comment_ids: [],
    };
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
        action: "created", details: {}, created_at: "2026-01-17T00:00:00Z",
      },
    ] as TimelineEntry[]);
    mockApiObj.listTasksByIssue.mockResolvedValue([activeTask]);

    const { container } = renderIssueDetail();
    await waitFor(() => expect(container.querySelector(`[data-run-slot-id="${activeTask.id}"]`)).not.toBeNull());

    fireEvent.click(screen.getByRole("tab", { name: /Activity/i }));
    await waitFor(() => expect(container.querySelector(`[data-run-slot-id="${activeTask.id}"]`)).toBeNull());
    scrollToIndexSpy.mockClear();

    fireEvent.click(screen.getByRole("button", { name: "Claude Agent is working" }));
    fireEvent.click(await screen.findByRole("button", { name: /Go to run/ }));

    await waitFor(() => expect(screen.getByRole("tab", { name: /^All$/i })).toHaveAttribute("aria-selected", "true"));
    await waitFor(() => expect(scrollToIndexSpy).toHaveBeenLastCalledWith({ index: 1, align: "start", offset: -16 }));
    await waitFor(() => expect(container.querySelector(`[data-run-slot-id="${activeTask.id}"]`)).not.toBeNull());
  });

  // MUL-10723 follow-up: switching to Activity flattens comment-separated
  // process blocks onto one continuous stream with zero secondary folding,
  // while still aggregating 2+ consecutive quiet-only runs.
  it("flattens comment-split process events in Activity filter without secondary folding and preserves quiet-run stretch aggregation", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
        action: "status_changed", details: { from: "todo", to: "in_progress" },
        created_at: "2026-01-17T00:00:00Z",
      },
      {
        type: "activity", id: "a2", actor_type: "member", actor_id: "user-1",
        action: "priority_changed", details: { from: "low", to: "high" },
        created_at: "2026-01-17T00:05:00Z",
      },
      {
        type: "activity", id: "a3", actor_type: "member", actor_id: "user-1",
        action: "description_updated", details: {},
        created_at: "2026-01-17T00:10:00Z",
      },
      {
        type: "comment", id: "c1", actor_type: "member", actor_id: "user-1",
        content: "Milestone discussion", parent_id: null,
        created_at: "2026-01-17T01:00:00Z", updated_at: "2026-01-17T01:00:00Z", comment_type: "comment",
      },
      {
        type: "activity", id: "a4", actor_type: "member", actor_id: "user-1",
        action: "due_date_changed", details: { to: "2026-02-01T00:00:00Z" },
        created_at: "2026-01-17T02:00:00Z",
      },
    ] as TimelineEntry[]);
    const quiet = (id: string, minute: number): AgentTask => ({
      id, agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1",
      status: "completed", priority: 0,
      dispatched_at: `2026-01-17T02:${minute}:00Z`, started_at: `2026-01-17T02:${minute}:00Z`,
      completed_at: `2026-01-17T02:${minute}:30Z`, result: null, error: null,
      created_at: `2026-01-17T02:${minute}:00Z`, delivered_comment_ids: [],
    });
    mockApiObj.listTasksByIssue.mockResolvedValue([quiet("q-1", 10), quiet("q-2", 20)]);

    const { container } = renderIssueDetail();

    // In All view, [a1, a2, a3] before c1 is collapsed into a process summary.
    expect(await screen.findByRole("button", { name: /3 activities/i })).toBeInTheDocument();
    expect(screen.queryByText(/changed priority/i)).not.toBeInTheDocument();

    // Switching to Activity flattens all process events directly without secondary group fold headers,
    // projects comments as compact timeline rows, and keeps 2 consecutive quiet-only runs aggregated.
    fireEvent.click(screen.getByRole("tab", { name: /Activity/i }));
    await waitFor(() => expect(container.querySelector("[data-activity-stream]")).not.toBeNull());
    expect(container.querySelector("#comment-c1")).toBeNull();
    expect(container.querySelector('[data-activity-comment-id="c1"]')).toHaveTextContent(/commented: Milestone discussion/i);
    expect(screen.queryByRole("button", { name: /3 activities/i })).not.toBeInTheDocument();
    expect(screen.getByText(/changed status/i)).toBeInTheDocument();
    expect(screen.getByText(/changed priority/i)).toBeInTheDocument();
    expect(screen.getByText(/updated the description/i)).toBeInTheDocument();
    expect(screen.getByText(/set due date to/i)).toBeInTheDocument();

    const quietFold = screen.getByRole("button", { name: /ran 2 times without commenting/i });
    expect(quietFold).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(quietFold);
    await waitFor(() => expect(container.querySelectorAll("[data-run-slot-id^='q-']")).toHaveLength(2));
  });

  it("projects comments and replies into Activity timeline, skips deleted/system comments, and jumps back to All on click", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      {
        type: "activity", id: "a1", actor_type: "member", actor_id: "user-1",
        action: "created", details: {}, created_at: "2026-01-17T00:00:00Z",
      },
      {
        type: "comment", id: "c-root", actor_type: "member", actor_id: "user-1",
        content: "**Ship Option A** with [PR #12371](https://example.com/pr/12371)", parent_id: null,
        created_at: "2026-01-17T00:10:00Z", updated_at: "2026-01-17T00:10:00Z", comment_type: "comment",
      },
      {
        type: "comment", id: "c-reply", actor_type: "agent", actor_id: "agent-1",
        content: "Implemented and pushed.", parent_id: "c-root",
        created_at: "2026-01-17T00:20:00Z", updated_at: "2026-01-17T00:20:00Z", comment_type: "comment",
      },
      {
        type: "comment", id: "c-deleted", actor_type: "member", actor_id: "user-1",
        content: "", parent_id: "c-root", deleted_at: "2026-01-17T00:25:00Z",
        created_at: "2026-01-17T00:22:00Z", updated_at: "2026-01-17T00:25:00Z", comment_type: "comment",
      },
      {
        type: "comment", id: "c-sys", actor_type: "agent", actor_id: "agent-1",
        content: "run failed", parent_id: "c-root", source_task_id: "task-fail-1",
        created_at: "2026-01-17T00:30:00Z", updated_at: "2026-01-17T00:30:00Z", comment_type: "system",
      },
    ] as TimelineEntry[]);

    const { container } = renderIssueDetail();
    await waitFor(() => expect(container.querySelector("#comment-c-root")).not.toBeNull());
    // All view has zero projected comment rows (no duplication).
    expect(container.querySelector("[data-activity-comment-id]")).toBeNull();

    // Activity tab count includes process events (1) + live non-system comments (2) = 3.
    const activityTab = screen.getByRole("tab", { name: /Activity\s*3/i });
    fireEvent.click(activityTab);
    await waitFor(() => expect(container.querySelector("[data-activity-stream]")).not.toBeNull());

    const rootRow = container.querySelector('[data-activity-comment-id="c-root"]');
    const replyRow = container.querySelector('[data-activity-comment-id="c-reply"]');
    expect(rootRow).toHaveTextContent(/commented: Ship Option A with PR 12371/i);
    expect(replyRow).toHaveTextContent(/replied: Implemented and pushed\./i);
    expect(container.querySelector('[data-activity-comment-id="c-deleted"]')).toBeNull();
    expect(container.querySelector('[data-activity-comment-id="c-sys"]')).toBeNull();

    // Clicking the compact comment row switches back to All and scrolls to the target comment.
    scrollToIndexSpy.mockClear();
    fireEvent.click(rootRow!);
    await waitFor(() => expect(screen.getByRole("tab", { name: /^All$/i })).toHaveAttribute("aria-selected", "true"));
    await waitFor(() => expect(scrollToIndexSpy).toHaveBeenLastCalledWith({ index: 1, align: "start", offset: -16 }));
    await waitFor(() => expect(container.querySelector("#comment-c-root")).not.toBeNull());

    // Clicking a projected reply row also switches back to All and scrolls to its thread.
    fireEvent.click(screen.getByRole("tab", { name: /Activity\s*3/i }));
    await waitFor(() => expect(container.querySelector('[data-activity-comment-id="c-reply"]')).not.toBeNull());
    scrollToIndexSpy.mockClear();
    fireEvent.click(container.querySelector('[data-activity-comment-id="c-reply"]')!);
    await waitFor(() => expect(screen.getByRole("tab", { name: /^All$/i })).toHaveAttribute("aria-selected", "true"));
    await waitFor(() => expect(scrollToIndexSpy).toHaveBeenLastCalledWith({ index: 1, align: "start", offset: -16 }));
    await waitFor(() => expect(container.querySelector("#comment-c-reply")).not.toBeNull());
  });

  function longActivityTimeline(): TimelineEntry[] {
    return [
      {
        type: "comment", id: "c-anchor", actor_type: "member", actor_id: "user-1",
        content: "Opening comment", parent_id: null,
        created_at: "2026-01-17T00:00:00Z", updated_at: "2026-01-17T00:00:00Z", comment_type: "comment",
      },
      // Alternate actions so coalescing preserves all 55 events.
      ...Array.from({ length: 55 }, (_, i): TimelineEntry => ({
        type: "activity",
        id: `act-${i + 1}`,
        actor_type: "member",
        actor_id: "user-1",
        action: i === 0 ? "created" : i % 2 === 1 ? "status_changed" : "priority_changed",
        details:
          i === 0
            ? {}
            : i % 2 === 1
              ? { from: "todo", to: "in_progress" }
              : { from: "low", to: "high" },
        created_at: new Date(Date.UTC(2026, 0, 17, 1, i, 0)).toISOString(),
      })),
    ];
  }

  it("shows the full Activity history as individual virtual rows and preserves the All tail fold", async () => {
    mockApiObj.listTimeline.mockResolvedValue(longActivityTimeline());
    const { container } = renderIssueDetail();
    await screen.findByText("Show 51 more activities");
    fireEvent.click(screen.getByRole("tab", { name: /Activity\s*56/i }));
    expect(screen.queryByRole("button", { name: /Show \d+ more activit/i })).not.toBeInTheDocument();
    const rows = container.querySelectorAll("[data-activity-stream] [data-item-index]");
    expect(rows).toHaveLength(56);
    expect(rows[0]).toHaveTextContent(/commented: Opening comment/i);
    expect(rows[1]).toHaveTextContent(/created this issue/i);
    expect(rows[55]).toHaveTextContent(/changed priority/i);
    fireEvent.click(screen.getByRole("tab", { name: /^All$/i }));
    expect(screen.getByText("Show 51 more activities")).toBeInTheDocument();
  });

  it.each([1, 2])("lands on an offscreen Activity row with %i quiet run(s)", async (count) => {
    mockVirtualWindow.enabled = true;
    mockApiObj.listTimeline.mockResolvedValue(longActivityTimeline());
    // Two runs between act-30 and act-31 share a row. Link to the last run
    // so neither the All group index nor the first run's ID is sufficient.
    const runs = Array.from({ length: count }, (_, i): AgentTask => ({
      id: `quiet-${i}`, agent_id: "agent-1", runtime_id: "rt-1", issue_id: "issue-1",
      status: "completed", priority: 0, result: null, error: null, delivered_comment_ids: [],
      created_at: "2026-01-17T01:29:01Z", started_at: null, dispatched_at: null,
      completed_at: `2026-01-17T01:29:${10 + i}Z`,
    }));
    mockApiObj.listTasksByIssue.mockResolvedValue(runs);
    const client = createTestQueryClient();
    const ui = (highlightCommentId?: string) => (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={client}>
          <IssueDetail issueId="issue-1" highlightCommentId={highlightCommentId} />
        </QueryClientProvider>
      </I18nProvider>
    );
    const { container, rerender } = render(ui());
    const activity = await screen.findByRole("tab", { name: new RegExp(`Activity\\s*${56 + count}`) });
    fireEvent.click(activity);
    expect(container.querySelectorAll("[data-item-index]")).toHaveLength(8);
    expect(container.querySelector("[data-quiet-run-row]")).toBeNull();
    const target = runs[count - 1]!.id;
    rerender(ui(target));
    await waitFor(() => expect(container.querySelector(`#comment-${target}`)).toHaveAttribute(COMMENT_HIGHLIGHTED_ATTR, "true"));
    expect(activity).toHaveAttribute("aria-selected", "true");
    expect(container.querySelector(`#comment-${target}`)?.closest("[data-item-index]")).toHaveAttribute("data-item-index", "31");
  });

  it("folds autopilot-generated descriptions by default and expands locally without saving", async () => {
    const autopilotIssue: Issue = {
      ...mockIssue,
      description: "Automated PR patrol SOP.\n\n---\n*Autopilot run triggered at 2026-12-09 09:00 UTC.*",
      autopilot_origin: {
        autopilot_id: "ap-42",
        autopilot_title: "PR risk patrol",
        trigger_source: "webhook",
        triggered_at: "2026-12-09T09:00:00Z",
        webhook_event: "pull_request.opened",
      },
    };
    mockApiObj.getIssue.mockResolvedValue(autopilotIssue);

    const { container } = renderIssueDetail();

    const expandButton = await screen.findByRole("button", { name: "Expand" });
    const block = container.querySelector('[data-slot="autopilot-description-block"]');
    expect(block).toHaveAttribute("data-open", "false");
    expect(screen.getByText("PR risk patrol")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Automation" })).toHaveAttribute(
      "href",
      "/test/autopilots/ap-42",
    );

    fireEvent.click(expandButton);
    expect(block).toHaveAttribute("data-open", "true");
    expect(screen.getByRole("button", { name: "Collapse" })).toBeInTheDocument();
    expect(mockApiObj.updateIssue).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Collapse" }));
    expect(block).toHaveAttribute("data-open", "false");
    expect(mockApiObj.updateIssue).not.toHaveBeenCalled();
  });

  it("renders regular non-autopilot issues without the autopilot collapse container", async () => {
    const { container } = renderIssueDetail();

    await screen.findByDisplayValue("Add JWT auth to the backend");
    expect(container.querySelector('[data-slot="autopilot-description-block"]')).toBeNull();
  });

  it("renders timeline filter counts and active tab without NumberFlow or layoutId projection", async () => {
    mockApiObj.listTimeline.mockResolvedValue([
      ...mockTimeline,
      {
        type: "activity",
        id: "activity-1",
        actor_type: "member",
        actor_id: "user-1",
        action: "status_changed",
        details: { from: "todo", to: "in_progress" },
        created_at: "2026-01-16T01:00:00Z",
      },
    ]);
    mockApiObj.listChildIssues.mockResolvedValue({
      issues: [
        { ...mockIssue, id: "child-1", identifier: "TES-2", title: "Subtask 1", parent_issue_id: "issue-1", status: "done" },
        { ...mockIssue, id: "child-2", identifier: "TES-3", title: "Subtask 2", parent_issue_id: "issue-1", status: "todo" },
      ],
    });
    const { container } = renderIssueDetail();

    const filter = await waitFor(() => {
      const el = container.querySelector<HTMLElement>("[data-timeline-filter]");
      expect(el).not.toBeNull();
      return el!;
    });

    expect(filter.querySelector("number-flow-react")).toBeNull();
    expect(filter.querySelector('[data-slot="timeline-filter-indicator"]')).toBeNull();
    const tabs = within(filter).getAllByRole("tab");
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(tabs[0]!.className).toContain("bg-surface");

    fireEvent.click(tabs[1]!);
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[1]!.className).toContain("bg-surface");

    const subIssues = await waitFor(() => {
      const el = container.querySelector<HTMLElement>(".group\\/sub-issues");
      expect(el).not.toBeNull();
      return el!;
    });
    expect(subIssues.querySelector("number-flow-react")).toBeNull();
    expect(within(subIssues).getByText("1/2")).toBeInTheDocument();
  });

});

describe("groupSubIssuesByStage", () => {
  const child = (id: string, stage: number | null): Issue => ({
    ...mockIssue,
    id,
    parent_issue_id: "parent-1",
    stage,
  });

  it("returns a single null-stage group when nothing is staged", () => {
    const groups = groupSubIssuesByStage([child("a", null), child("b", null)]);
    expect(groups).toHaveLength(1);
    expect(groups[0]?.stage).toBeNull();
    expect(groups[0]?.items.map((i) => i.id)).toEqual(["a", "b"]);
  });

  it("orders staged groups ascending with the unstaged group last", () => {
    const groups = groupSubIssuesByStage([
      child("s2", 2),
      child("u", null),
      child("s1a", 1),
      child("s1b", 1),
    ]);
    expect(groups.map((g) => g.stage)).toEqual([1, 2, null]);
    expect(groups[0]?.items.map((i) => i.id)).toEqual(["s1a", "s1b"]);
    expect(groups[2]?.items.map((i) => i.id)).toEqual(["u"]);
  });

  it("omits the unstaged group when every child is staged", () => {
    const groups = groupSubIssuesByStage([child("s1", 1), child("s2", 2)]);
    expect(groups.map((g) => g.stage)).toEqual([1, 2]);
  });
});
