import { cloneElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { issueKeys } from "@multica/core/issues/queries";
import type { SidebarIssuesRequest } from "@multica/core/issues/sidebar-list";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { issueUnreadOptions } from "@multica/core/issues/unread";
import { workspaceWaitingSummariesOptions, workspaceWakeupSummariesOptions } from "@multica/core/issues/wakeups";
import type { AgentTask, Issue, IssueUnread, IssueWaitingSummaryRow, IssueWakeupSummaryRow } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { IssueContextMenuProvider } from "../../issues/actions";
import { PanelBody } from "../panel-nav";
import { SidebarIssueList, TreeRow } from "./sidebar-tree";

vi.mock("../../issues/actions/issue-actions-menu-items", () => ({
  contextPrimitives: {},
  IssueActionsMenuItems: ({ issue, variant }: { issue: Issue; variant?: string }) => (
    <div>{`${variant} menu: ${issue.title}`}</div>
  ),
}));
const updateField = vi.hoisted(() => vi.fn());
vi.mock("../../issues/actions/use-issue-actions", () => ({ useIssueActions: () => ({ updateField }) }));
vi.mock("../../issues/components/pickers/status-picker", () => ({
  StatusPicker: ({
    open,
    onUpdate,
    trigger,
    triggerRender,
  }: {
    open: boolean;
    onUpdate: (updates: { status: string }) => void;
    trigger: ReactNode;
    triggerRender: React.ReactElement;
  }) => (
    <>
      {cloneElement(triggerRender, {}, trigger)}
      {open && (
        <button type="button" onClick={() => onUpdate({ status: "done" })}>
          Pick Done
        </button>
      )}
    </>
  ),
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));
vi.mock("../../navigation", () => ({
  useWarmRoute: () => undefined,
  AppLink: ({
    children,
    href,
    newTabTitle: _newTabTitle,
    ...props
  }: { children: ReactNode; href: string; newTabTitle?: string } & React.ComponentProps<"a">) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("../../issues/components/status-icon", () => ({ StatusIcon: () => <span /> }));
vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));
vi.mock("../../agents/components/agent-avatar-stack", () => ({
  AgentAvatarStack: ({ agentIds }: { agentIds: string[] }) => <span data-testid="agents">{agentIds.join(",")}</span>,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});

const SOURCE = "project:p1";
const PARAMS: SidebarIssuesRequest = {
  table: {
    scope: { kind: "project", project_id: "p1" },
    filters: {},
    sort: { field: "updated_at", direction: "desc" },
  },
};
const issues = (count: number): Issue[] =>
  Array.from({ length: count }, (_, i) => ({ id: `issue-${i + 1}`, identifier: `MUL-${i + 1}`, title: `Issue ${i + 1}`, status: "todo" }) as Issue);

function renderList({
  total = 18,
  params = PARAMS,
  tasks = [],
  unread = [],
  wakeups = [],
  waiting,
  onCollapse = vi.fn(),
}: {
  total?: number;
  params?: SidebarIssuesRequest | null;
  tasks?: Partial<AgentTask>[];
  unread?: IssueUnread[];
  wakeups?: Partial<IssueWakeupSummaryRow>[];
  waiting?: Partial<IssueWaitingSummaryRow>[] | null;
  onCollapse?: () => void;
} = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const all = issues(total);
  for (const limit of [5, 15, 25]) {
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, limit), { issues: all.slice(0, limit), total });
  }
  qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, tasks as AgentTask[]);
  qc.setQueryData(issueUnreadOptions("ws-1").queryKey, unread);
  qc.setQueryData(issueKeys.childProgress("ws-1"), { progress: [] });
  qc.setQueryData(workspaceWakeupSummariesOptions("ws-1").queryKey, wakeups as IssueWakeupSummaryRow[]);
  if (waiting !== undefined) {
    qc.setQueryData(
      workspaceWaitingSummariesOptions("ws-1").queryKey,
      waiting as IssueWaitingSummaryRow[] | null,
    );
  }
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <IssueContextMenuProvider variant="sidebar">
        <SidebarIssueList
          id="list"
          wsId="ws-1"
          source={SOURCE}
          params={params}
          activeIssueId="issue-2"
          onCollapse={onCollapse}
        />
      </IssueContextMenuProvider>
    </QueryClientProvider>,
  );
  return { onCollapse };
}

const rows = () => screen.getAllByRole("link");

describe("SidebarIssueList", () => {
  it("opens an unread issue on what its run left", () => {
    const run = { outcome: "completed", agent_id: "agent-1", created_at: "2026-11-03T10:00:00Z" };
    renderList({
      unread: [
        { ...run, issue_id: "issue-1", task_id: "task-1", comment_id: "comment-1" },
        { ...run, issue_id: "issue-3", outcome: "failed", task_id: "task-3", comment_id: null },
        { ...run, issue_id: "issue-4", outcome: "manual", agent_id: null, task_id: null, comment_id: null },
      ],
    });
    expect(rows().map((row) => row.getAttribute("href"))).toEqual([
      "/acme/issues/MUL-1#comment-comment-1",
      "/acme/issues/MUL-2",
      "/acme/issues/MUL-3#comment-task-3",
      "/acme/issues/MUL-4",
      "/acme/issues/MUL-5",
    ]);
  });

  it("loads more in steps, then shows less", () => {
    renderList();
    expect(rows()).toHaveLength(5);
    expect(screen.getByRole("link", { name: "Issue 2" })).toHaveAttribute("aria-current", "page");

    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(rows()).toHaveLength(15);
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(rows()).toHaveLength(18);
    expect(screen.getByRole("button", { name: "Show less" }).parentElement).toHaveAttribute(
      "data-slot",
      "panel-sticky-collapse",
    );

    fireEvent.click(screen.getByRole("button", { name: "Show less" }));
    expect(rows()).toHaveLength(5);
  });

  it("pulls scroll back into view when Show less collapses a scrolled list inside PanelBody", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const all = issues(18);
    for (const limit of [5, 15, 25]) {
      qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, limit), { issues: all.slice(0, limit), total: 18 });
    }
    qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, []);
    qc.setQueryData(issueUnreadOptions("ws-1").queryKey, []);
    qc.setQueryData(issueKeys.childProgress("ws-1"), { progress: [] });
    qc.setQueryData(workspaceWakeupSummariesOptions("ws-1").queryKey, []);

    const { container } = renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueContextMenuProvider variant="sidebar">
          <PanelBody>
            <SidebarIssueList
              id="list"
              wsId="ws-1"
              source={SOURCE}
              params={PARAMS}
              activeIssueId="issue-2"
              onCollapse={vi.fn()}
            />
          </PanelBody>
        </IssueContextMenuProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));

    const scroller = container.firstElementChild as HTMLElement;
    const list = container.querySelector<HTMLElement>("[data-sidebar-list]")!;
    const showLess = screen.getByRole("button", { name: "Show less" });
    expect(showLess.parentElement!.tagName).toBe("LI");
    expect(showLess.parentElement!.className).toContain("-ml-[9px]");

    scroller.scrollTop = 600;
    Object.defineProperty(scroller, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: 0, bottom: 300, height: 300, left: 0, right: 240, width: 240, x: 0, y: 0, toJSON: () => ({}) }),
    });
    Object.defineProperty(list, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: -400, bottom: -250, height: 150, left: 0, right: 240, width: 240, x: 0, y: -400, toJSON: () => ({}) }),
    });

    fireEvent.click(showLess);
    expect(rows()).toHaveLength(5);
    // nextTop = 600 + (-250 - 300) + 16 = 66
    expect(scroller.scrollTop).toBe(66);
  });

  it("waits for a cold first page before pulling scroll back on Show less", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const all = issues(18);
    for (const limit of [5, 15, 25]) {
      qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, limit), { issues: all.slice(0, limit), total: 18 });
    }
    qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, []);
    qc.setQueryData(issueUnreadOptions("ws-1").queryKey, []);
    qc.setQueryData(issueKeys.childProgress("ws-1"), { progress: [] });
    qc.setQueryData(workspaceWakeupSummariesOptions("ws-1").queryKey, []);
    let resolveFirstPage!: () => void;
    const firstPage = new Promise<void>((resolve) => {
      resolveFirstPage = resolve;
    });
    setApiInstance({
      listIssueTableRows: vi.fn(async () => {
        await firstPage;
        return { total: 18, rows: all.slice(0, 5).map((issue) => ({ issue })), next_cursor: "5" };
      }),
    } as unknown as ApiClient);

    const { container } = renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueContextMenuProvider variant="sidebar">
          <PanelBody>
            <SidebarIssueList
              id="list"
              wsId="ws-1"
              source={SOURCE}
              params={PARAMS}
              activeIssueId="issue-2"
              onCollapse={vi.fn()}
            />
          </PanelBody>
        </IssueContextMenuProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    // The first page was dropped from the cache while the list sat expanded.
    qc.removeQueries({ queryKey: issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5), exact: true });

    const scroller = container.firstElementChild as HTMLElement;
    const list = container.querySelector<HTMLElement>("[data-sidebar-list]")!;
    scroller.scrollTop = 600;
    Object.defineProperty(scroller, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: 0, bottom: 300, height: 300, left: 0, right: 240, width: 240, x: 0, y: 0, toJSON: () => ({}) }),
    });
    // While the expanded rows linger as placeholder data, the list still runs
    // far past the panel; measuring now would scroll toward its old end.
    let listRect = { top: -400, bottom: 500 };
    Object.defineProperty(list, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ ...listRect, height: listRect.bottom - listRect.top, left: 0, right: 240, width: 240, x: 0, y: listRect.top, toJSON: () => ({}) }),
    });

    fireEvent.click(screen.getByRole("button", { name: "Show less" }));
    expect(rows()).toHaveLength(18);
    expect(scroller.scrollTop).toBe(600);

    listRect = { top: -400, bottom: -250 };
    await act(async () => {
      resolveFirstPage();
    });
    await waitFor(() => expect(rows()).toHaveLength(5));
    // nextTop = 600 + (-250 - 300) + 16 = 66
    expect(scroller.scrollTop).toBe(66);
    expect(screen.getByRole("button", { name: "Load more" })).toBeInTheDocument();
  });

  it("offers neither control when everything fits", () => {
    renderList({ total: 4 });
    expect(rows()).toHaveLength(4);
    expect(screen.queryByRole("button", { name: /Load more|Show less/ })).toBeNull();
  });

  it("shows the empty state when the settings match nothing", () => {
    renderList({ params: null });
    expect(screen.getByText("No issues")).toBeInTheDocument();
  });

  it("marks issues an agent is working on or queued for", () => {
    renderList({
      tasks: [
        { id: "t1", issue_id: "issue-1", agent_id: "a1", status: "running" },
        { id: "t2", issue_id: "issue-3", agent_id: "a2", status: "queued" },
      ],
    });
    const working = screen.getByRole("link", { name: /^Issue 1/ });
    expect(working).toHaveTextContent("Working");
    expect(working.querySelector(".shimmer-text")).not.toBeNull();
    const queued = screen.getByRole("link", { name: /^Issue 3/ });
    expect(queued).toHaveTextContent("Queued");
    expect(queued.querySelector(".shimmer-text")).toBeNull();
    expect(screen.getByRole("link", { name: "Issue 2" }).querySelector("[data-testid=agents]")).toBeNull();
  });

  it("shows an unread result while another agent still runs on the issue", () => {
    renderList({
      tasks: [{ id: "t2", issue_id: "issue-1", agent_id: "a2", status: "running" }],
      unread: [
        { issue_id: "issue-1", outcome: "completed", agent_id: "a1", task_id: "t1", created_at: new Date().toISOString(), comment_id: null },
      ],
    });
    const row = screen.getByRole("link", { name: /^Issue 1/ });
    expect(row.querySelector(".bg-brand")).not.toBeNull();
    // The row still says who is running.
    expect(row.querySelector("[data-testid=agents]")).not.toBeNull();
    expect(row).toHaveTextContent("Working");
    expect(row.querySelector(".shimmer-text")).not.toBeNull();
  });

  it("shows the unread dot next to the waiting badge", () => {
    const future = new Date(Date.now() + 60 * 60 * 1000).toISOString();
    const past = new Date(Date.now() - 60 * 1000).toISOString();
    renderList({
      total: 3,
      unread: [
        { issue_id: "issue-2", outcome: "completed", agent_id: "a1", task_id: "t2", created_at: past, comment_id: null },
        { issue_id: "issue-3", outcome: "completed", agent_id: "a1", task_id: "t3", created_at: past, comment_id: null },
      ],
      wakeups: [
        ...["issue-1", "issue-2"].map((issue_id) => ({
          id: `w-${issue_id}`,
          issue_id,
          agent_id: "a1",
          agent_name: "Agent A",
          kind: "event" as const,
          mode: "once" as const,
          event_types: [],
          expires_at: future,
          condition: { type: "pull_request" as const, event: "checks_finished" as const },
          active_count: 1,
          event_count: 1,
        })),
        {
          id: "w-3",
          issue_id: "issue-3",
          agent_id: "a1",
          agent_name: "Agent A",
          kind: "event",
          mode: "continuous",
          event_types: ["comment.created"],
          expires_at: future,
          active_count: 1,
          event_count: 1,
        },
      ],
    });

    // Both wait for the same thing; issue-2 also has a result the viewer has not read.
    const waitingRow = screen.getByRole("link", { name: /Issue 1/ });
    expect(waitingRow.querySelector(".bg-brand")).toBeNull();
    expect(waitingRow.querySelector("span.text-foreground")).toBeNull();
    const waitLabel = waitingRow.querySelector("[role=img]")?.getAttribute("aria-label");
    expect(waitLabel).toBeTruthy();
    const resultRow = screen.getByRole("link", { name: /Issue 2/ });
    expect(within(resultRow).getByRole("img", { name: waitLabel! })).toBeInTheDocument();
    expect(resultRow.querySelector(".bg-brand")).not.toBeNull();
    expect(resultRow.querySelector("span.text-foreground")).not.toBeNull();

    // issue-3 only has a continuous listener wakeup: keeps normal unread dot.
    const unreadRow = screen.getByRole("link", { name: /Issue 3/ });
    expect(unreadRow.querySelector(".bg-brand")).not.toBeNull();
    expect(within(unreadRow).queryByRole("img", { name: waitLabel! })).toBeNull();
  });

  it("clears the waiting badge automatically when its wakeup expires", () => {
    vi.useFakeTimers();
    try {
      const expiresSoon = new Date(Date.now() + 5_000).toISOString();
      renderList({
        total: 1,
        wakeups: [
          {
            id: "w-exp",
            issue_id: "issue-1",
            agent_id: "a1",
            agent_name: "Agent A",
            kind: "event",
            mode: "once",
            event_types: [],
            expires_at: expiresSoon,
            condition: { type: "pull_request", event: "checks_finished" },
            active_count: 1,
            event_count: 1,
          },
        ],
      });

      const row = screen.getByRole("link", { name: /Issue 1/ });
      expect(row.querySelector("[role=img]")).not.toBeNull();

      act(() => {
        vi.advanceTimersByTime(5_100);
      });
      expect(row.querySelector("[role=img]")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("treats one-shot at wakeups and enabled agent condition wakeups (even past 24h) as waiting", () => {
    vi.useFakeTimers();
    try {
      const now = Date.now();
      const soon = new Date(now + 5_000).toISOString();
      const freshCreatedAt = new Date(now - 60 * 60 * 1000).toISOString();
      const agedCreatedAt = new Date(now - 25 * 60 * 60 * 1000).toISOString();
      renderList({
        total: 4,
        wakeups: [
          {
            id: "w-at",
            issue_id: "issue-1",
            agent_id: "a1",
            agent_name: "Agent A",
            kind: "at",
            mode: "once",
            event_types: [],
            next_fire_at: soon,
            expires_at: null,
            active_count: 1,
            event_count: 0,
          },
          {
            id: "w-agent-cond-fresh",
            issue_id: "issue-3",
            agent_id: "a1",
            agent_name: "Agent A",
            kind: "event",
            mode: "once",
            event_types: [],
            expires_at: null,
            condition: { type: "pull_request", event: "checks_finished" },
            created_by_agent: true,
            created_at: freshCreatedAt,
            active_count: 1,
            event_count: 1,
          },
          {
            id: "w-agent-cond-aged",
            issue_id: "issue-4",
            agent_id: "a1",
            agent_name: "Agent A",
            kind: "event",
            mode: "once",
            event_types: [],
            expires_at: null,
            condition: { type: "pull_request", event: "checks_finished" },
            created_by_agent: true,
            created_at: agedCreatedAt,
            active_count: 1,
            event_count: 1,
          },
        ],
      });

      const atRow = screen.getByRole("link", { name: /Issue 1/ });
      expect(atRow.querySelector("[role=img]")).not.toBeNull();

      const freshCondRow = screen.getByRole("link", { name: /Issue 3/ });
      expect(freshCondRow.querySelector("[role=img]")).not.toBeNull();

      // Enabled deadline-less agent condition wakeup past 24h stays waiting (no artificial 24h cutoff).
      const agedCondRow = screen.getByRole("link", { name: /Issue 4/ });
      expect(agedCondRow.querySelector("[role=img]")).not.toBeNull();

      // Once the kind="at" next_fire_at passes, its waiting badge clears automatically.
      act(() => {
        vi.advanceTimersByTime(5_100);
      });
      expect(atRow.querySelector("[role=img]")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("reads dedicated waiting summaries for 4th+ continuation wakeups, child_done, and blockers_done", () => {
    renderList({
      total: 4,
      // Top-3 preview cache has zero rows for these issues (e.g. parent/blocked system rules or 4th+ wakeup).
      wakeups: [],
      waiting: [
        {
          id: "w-4th",
          issue_id: "issue-1",
          waiting_source: "self",
          agent_id: "a1",
          agent_name: "Agent A",
          kind: "event",
          mode: "once",
          event_types: [],
          expires_at: null,
          condition: { type: "pull_request", event: "checks_finished" },
          created_by_agent: true,
        },
        {
          id: "w-child",
          issue_id: "issue-3",
          waiting_source: "child_done",
          agent_id: "",
          agent_name: "",
          kind: "event",
          mode: "continuous",
          event_types: ["issue.status_changed"],
          expires_at: null,
          condition: { type: "children_done" },
        },
        {
          id: "w-blocker",
          issue_id: "issue-4",
          waiting_source: "blockers_done",
          agent_id: "",
          agent_name: "",
          kind: "event",
          mode: "continuous",
          event_types: ["issue.status_changed"],
          expires_at: null,
          condition: null,
        },
      ],
    });

    const fourthRow = screen.getByRole("link", { name: /Issue 1/ });
    expect(fourthRow.querySelector("[role=img]")).toHaveAttribute("aria-label", "Waiting for CI");

    const parentRow = screen.getByRole("link", { name: /Issue 3/ });
    expect(parentRow.querySelector("[role=img]")).toHaveAttribute("aria-label", "Waiting for sub-issues");

    const blockedRow = screen.getByRole("link", { name: /Issue 4/ });
    expect(blockedRow.querySelector("[role=img]")).toHaveAttribute("aria-label", "Waiting for blockers");
  });

  it("keeps waiting across overlapping one-shot continuations until waiting_until expires", () => {
    vi.useFakeTimers();
    try {
      const now = Date.now();
      const soon = new Date(now + 5_000).toISOString();
      const later = new Date(now + 60_000).toISOString();
      renderList({
        total: 2,
        wakeups: [],
        waiting: [
          {
            id: "w-soon",
            issue_id: "issue-1",
            waiting_source: "self",
            agent_id: "a1",
            agent_name: "Agent A",
            kind: "at",
            mode: "once",
            event_types: [],
            next_fire_at: soon,
            expires_at: null,
            waiting_until: later,
          },
          {
            id: "w-unbounded",
            issue_id: "issue-2",
            waiting_source: "self",
            agent_id: "a1",
            agent_name: "Agent A",
            kind: "at",
            mode: "once",
            event_types: [],
            next_fire_at: soon,
            expires_at: null,
            waiting_until: null,
          },
        ],
      });

      const boundedRow = screen.getByRole("link", { name: /Issue 1/ });
      const unboundedRow = screen.getByRole("link", { name: /Issue 2/ });
      expect(boundedRow.querySelector("[role=img]")).not.toBeNull();
      expect(unboundedRow.querySelector("[role=img]")).not.toBeNull();

      // Passing the first wakeup's next_fire_at must NOT drop either badge.
      act(() => {
        vi.advanceTimersByTime(5_100);
      });
      expect(boundedRow.querySelector("[role=img]")).not.toBeNull();
      expect(unboundedRow.querySelector("[role=img]")).not.toBeNull();

      // Once waiting_until passes, the bounded issue clears while the unbounded one stays waiting.
      act(() => {
        vi.advanceTimersByTime(55_000);
      });
      expect(boundedRow.querySelector("[role=img]")).toBeNull();
      expect(unboundedRow.querySelector("[role=img]")).not.toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  for (const dedicated of [false, true]) {
    it(`keeps waiting when an overlapping preview wakeup outlives a partial waiting row (dedicated=${dedicated})`, () => {
      vi.useFakeTimers();
      try {
        const now = Date.now();
        const soon = new Date(now + 5_000).toISOString();
        const later = new Date(now + 3_600_000).toISOString();
        const wakeups = [soon, later].map((next_fire_at, i) => ({
          id: `w${i}`,
          issue_id: "issue-1",
          agent_id: "a1",
          agent_name: "Agent A",
          kind: "at" as const,
          mode: "once" as const,
          event_types: [],
          next_fire_at,
          active_count: 2,
          event_count: 0,
        }));
        renderList({
          total: 1,
          wakeups,
          waiting: dedicated ? [{ ...wakeups[0], waiting_source: "self" }] : null,
        });
        const row = screen.getByRole("link", { name: /Issue 1/ });
        expect(row.querySelector("[role=img]")).not.toBeNull();

        act(() => {
          vi.advanceTimersByTime(5_100);
        });
        expect(row.querySelector("[role=img] svg")).not.toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });
  }

  for (const dedicated of [false, true]) {
    it(`refreshes the waiting label away from the expired first continuation (dedicated=${dedicated})`, () => {
      vi.useFakeTimers();
      try {
        const now = Date.now();
        const soon = new Date(now + 5_000).toISOString();
        const later = new Date(now + 3_600_000).toISOString();
        const wakeups = [soon, later].map((next_fire_at, i) => ({
          id: `w${i}`,
          issue_id: "issue-1",
          agent_id: `a${i}`,
          agent_name: i === 0 ? "First agent" : "Second agent",
          kind: "at" as const,
          mode: "once" as const,
          event_types: [],
          next_fire_at,
          active_count: 2,
          event_count: 0,
        }));
        renderList({
          total: 1,
          wakeups,
          waiting: dedicated ? [{ ...wakeups[0], waiting_source: "self", waiting_until: later }] : null,
        });
        const row = screen.getByRole("link", { name: /Issue 1/ });
        expect(row.querySelector("[role=img]")?.getAttribute("aria-label")).toContain("First agent");

        act(() => {
          vi.advanceTimersByTime(5_100);
        });
        expect(row.querySelector("[role=img]")?.getAttribute("aria-label")).not.toContain("First agent");
        expect(row.querySelector("[role=img]")?.getAttribute("aria-label")).toContain("Second agent");
      } finally {
        vi.useRealTimers();
      }
    });
  }

  it("collapses the row from the keyboard", () => {
    const { onCollapse } = renderList();
    fireEvent.keyDown(rows()[0]!, { key: "ArrowLeft" });
    expect(onCollapse).toHaveBeenCalled();
  });

  it("opens the sidebar issue menu on right-click and keeps the row lit while it is open", async () => {
    renderList();
    const row = screen.getByRole("link", { name: "Issue 3" }).parentElement!;
    const selected = screen.getByRole("link", { name: "Issue 2" }).parentElement!;
    fireEvent.contextMenu(row);

    expect(await screen.findByText("sidebar menu: Issue 3")).toBeInTheDocument();
    expect(row).toHaveAttribute("data-popup-open");
    expect(row.className).toContain("data-popup-open:bg-surface-hover");
    // The selected row keeps its own fill.
    expect(selected.className).not.toContain("data-popup-open:");
  });

  it("changes the status from the row's status icon without opening the issue", () => {
    updateField.mockReset();
    renderList({ total: 1 });
    const status = screen.getByRole("button", { name: "Todo" });
    expect(status.closest("a")).toBeNull();

    fireEvent.click(status);
    fireEvent.click(screen.getByRole("button", { name: "Pick Done" }));
    expect(updateField).toHaveBeenCalledWith({ status: "done" });
  });

  it("groups sub-issues under their parent and shows completion progress", async () => {
    useSidebarTreeStore.setState({ expanded: [] });
    const parent = { ...issues(1)[0]!, id: "parent", identifier: "MUL-10", title: "Parent task" };
    const child = {
      ...issues(1)[0]!,
      id: "child",
      identifier: "MUL-11",
      title: "Child task",
      parent_issue_id: parent.id,
      status: "done",
    };
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5), {
      issues: [parent],
      total: 2,
      directChildCounts: { [parent.id]: 1 },
      hasMore: false,
    });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5, parent.id), {
      issues: [child],
      total: 0,
      directChildCounts: {},
      hasMore: false,
    });
    qc.setQueryData(issueKeys.childProgress("ws-1"), {
      progress: [{ parent_issue_id: parent.id, done: 1, total: 2 }],
    });
    qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, []);
    qc.setQueryData(issueUnreadOptions("ws-1").queryKey, []);
    qc.setQueryData(workspaceWakeupSummariesOptions("ws-1").queryKey, []);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueContextMenuProvider variant="sidebar">
          <SidebarIssueList
            id="tree"
            wsId="ws-1"
            source={SOURCE}
            params={PARAMS}
            activeIssueId={parent.id}
            onCollapse={vi.fn()}
          />
        </IssueContextMenuProvider>
      </QueryClientProvider>,
    );

    expect(screen.getByRole("link", { name: /^Parent task/ })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Child task" })).not.toBeInTheDocument();
    expect(screen.getByRole("img", { name: "1/2 completed" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Expand MUL-10/ }));
    expect(screen.getByRole("button", { name: /Collapse MUL-10/ })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("link", { name: "Child task" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Child task" }).closest("ul")).toHaveClass("ml-2");

    fireEvent.click(screen.getByRole("button", { name: /Collapse MUL-10/ }));
    await waitFor(() => expect(screen.queryByRole("link", { name: "Child task" })).not.toBeInTheDocument());
  });

  it("reveals the ancestor branch when the open issue is a sub-issue", async () => {
    useSidebarTreeStore.setState({ expanded: [] });
    const parent = { ...issues(1)[0]!, id: "parent", identifier: "MUL-20", title: "Parent task" };
    const child = {
      ...issues(1)[0]!,
      id: "child",
      identifier: "MUL-21",
      title: "Deep-linked child",
      parent_issue_id: parent.id,
    };
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5), {
      issues: [parent],
      total: 2,
      directChildCounts: { [parent.id]: 1 },
      hasMore: false,
    });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5, parent.id), {
      issues: [],
      total: 0,
      directChildCounts: {},
      hasMore: false,
    });
    qc.setQueryData(issueKeys.detail("ws-1", parent.id), parent);
    qc.setQueryData(issueKeys.detail("ws-1", child.id), child);
    qc.setQueryData(issueKeys.childProgress("ws-1"), { progress: [] });
    qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, []);
    qc.setQueryData(issueUnreadOptions("ws-1").queryKey, []);
    qc.setQueryData(workspaceWakeupSummariesOptions("ws-1").queryKey, []);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueContextMenuProvider variant="sidebar">
          <SidebarIssueList
            id="tree"
            wsId="ws-1"
            source={SOURCE}
            params={PARAMS}
            activeIssueId={child.id}
            ownsOpen={() => true}
            onCollapse={vi.fn()}
          />
        </IssueContextMenuProvider>
      </QueryClientProvider>,
    );

    await waitFor(() =>
      expect(screen.getByRole("button", { name: /Collapse MUL-20/ })).toHaveAttribute("aria-expanded", "true"),
    );
    expect(screen.getByRole("link", { name: "Deep-linked child" })).toHaveAttribute("aria-current", "page");
  });

  it("reveals every collapsed branch on the path to a deeply nested issue", async () => {
    useSidebarTreeStore.setState({ expanded: [] });
    const root = { ...issues(1)[0]!, id: "root", identifier: "MUL-30", title: "Root task" };
    const middle = {
      ...issues(1)[0]!,
      id: "middle",
      identifier: "MUL-31",
      title: "Middle task",
      parent_issue_id: root.id,
    };
    const leaf = {
      ...issues(1)[0]!,
      id: "leaf",
      identifier: "MUL-32",
      title: "Deeply nested task",
      parent_issue_id: middle.id,
    };
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5), {
      issues: [root],
      total: 3,
      directChildCounts: { [root.id]: 1 },
      hasMore: false,
    });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5, root.id), {
      issues: [middle],
      total: 0,
      directChildCounts: { [middle.id]: 1 },
      hasMore: false,
    });
    qc.setQueryData(issueKeys.sidebar("ws-1", SOURCE, PARAMS, 5, middle.id), {
      issues: [leaf],
      total: 0,
      directChildCounts: {},
      hasMore: false,
    });
    qc.setQueryData(issueKeys.detail("ws-1", root.id), root);
    qc.setQueryData(issueKeys.detail("ws-1", middle.id), middle);
    qc.setQueryData(issueKeys.detail("ws-1", leaf.id), leaf);
    qc.setQueryData(issueKeys.childProgress("ws-1"), { progress: [] });
    qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, []);
    qc.setQueryData(issueUnreadOptions("ws-1").queryKey, []);
    qc.setQueryData(workspaceWakeupSummariesOptions("ws-1").queryKey, []);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueContextMenuProvider variant="sidebar">
          <SidebarIssueList
            id="tree"
            wsId="ws-1"
            source={SOURCE}
            params={PARAMS}
            activeIssueId={leaf.id}
            ownsOpen={() => true}
            onCollapse={vi.fn()}
          />
        </IssueContextMenuProvider>
      </QueryClientProvider>,
    );

    await waitFor(() =>
      expect(screen.getByRole("link", { name: "Deeply nested task" })).toHaveAttribute("aria-current", "page"),
    );
    expect(screen.getByRole("button", { name: /Collapse MUL-30/ })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: /Collapse MUL-31/ })).toHaveAttribute("aria-expanded", "true");
  });
});

// jsdom does not lay out the sidebar: model clipping at the existing label.
function clipLabel(el: HTMLElement) {
  el.style.overflowX = "hidden";
  Object.defineProperties(el, {
    scrollWidth: { configurable: true, value: 320 },
    clientWidth: { configurable: true, value: 100 },
  });
}

describe("sidebar title disclosure", () => {
  it("reveals a clipped project title on keyboard focus without replacing the link", async () => {
    const label = "A project title longer than the sidebar";
    renderWithI18n(<TreeRow href="/acme/projects/p1" label={label} icon={<span />} active={false} />);
    const link = screen.getByRole("link", { name: label });
    clipLabel(link);
    await act(async () => link.focus());
    expect(document.querySelector("[data-slot=tooltip-content]")).toHaveTextContent(label);
    expect(screen.getByRole("link", { name: label })).toBe(link);
    expect(link).toHaveAttribute("href", "/acme/projects/p1");
    await act(async () => link.blur());
    await waitFor(() => expect(document.querySelector("[data-slot=tooltip-content]")).toBeNull());
  });

  it("shows no tooltip on a clipped issue title", async () => {
    renderList();
    const link = screen.getByRole("link", { name: "Issue 1" });
    clipLabel(screen.getByText("Issue 1"));
    vi.useFakeTimers();
    try {
      fireEvent.pointerEnter(link, { pointerType: "mouse" });
      await act(async () => { vi.advanceTimersByTime(550); });
    } finally {
      vi.useRealTimers();
    }
    expect(document.querySelector("[data-slot=tooltip-content]")).toBeNull();
    expect(link).toHaveAttribute("href", "/acme/issues/MUL-1");
  });
});
