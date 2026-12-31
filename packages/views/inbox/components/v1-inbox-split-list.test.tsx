import type { ReactNode, RefObject } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQueryClient } from "@tanstack/react-query";
import type { InboxListHandle, InboxListSection } from "./inbox-list";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { RESOURCES } from "../../locales";
import { NavigationProvider } from "../../navigation";
import { InboxContextMenuProvider } from "./inbox-context-menu";
import { V1InboxSplitList } from "./v1-inbox-split-list";
import { InboxRowTime, InboxTimeSamples, useInboxTimeSamples, useTimeAgo } from "./inbox-row-time";
import type { V1InboxWorkingEntry } from "./v1-inbox-sections";

const revealRow = vi.hoisted(() => vi.fn());
const scrollToSection = vi.hoisted(() => vi.fn());
const prefState = vi.hoisted(() => ({
  userId: "u-1",
  remoteByUserWs: new Map<string, Record<string, unknown>>(),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: prefState.userId } }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/issue-views/preferences", () => ({
  issueViewPreferenceOptions: (wsId: string, scope: { scope_type: string }) => ({
    queryKey: ["issue-view-prefs", wsId, scope.scope_type, prefState.userId],
    queryFn: async () => {
      const saved = prefState.remoteByUserWs.get(`${prefState.userId}:${wsId}`);
      return {
        scope_type: scope.scope_type,
        scope_id: null,
        prefs: saved ?? { hidden: [], order: [] },
        updated_at: saved ? "2026-12-23T00:00:00Z" : "",
      };
    },
  }),
  useUpdateIssueViewPreference: (wsId: string, scope: { scope_type: string }) => {
    const qc = useQueryClient();
    return (prefs: Record<string, unknown>) => {
      prefState.remoteByUserWs.set(`${prefState.userId}:${wsId}`, prefs);
      qc.setQueryData(["issue-view-prefs", wsId, scope.scope_type, prefState.userId], {
        scope_type: scope.scope_type,
        scope_id: null,
        prefs,
        updated_at: "2026-12-23T00:00:00Z",
      });
    };
  },
}));

vi.mock("./inbox-list", () => ({
  InboxList: ({
    items,
    compact,
    section,
    onSelect,
    emptyLabel,
    emptyAction,
    emptyContent,
    listRef,
  }: {
    items: InboxItem[];
    compact?: boolean;
    section?: InboxListSection;
    onSelect: (item: InboxItem) => void;
    emptyLabel?: string;
    emptyAction?: ReactNode;
    emptyContent?: ReactNode;
    listRef?: RefObject<InboxListHandle | null>;
  }) => {
    if (listRef) listRef.current = { revealRow, scrollToSection };
    if (items.length === 0 && emptyContent) {
      return <div data-testid="mock-needs-me-list">{emptyContent}</div>;
    }
    if (items.length === 0 && (emptyLabel || emptyAction)) {
      return (
        <div data-testid="mock-needs-me-list">
          {emptyLabel && <p>{emptyLabel}</p>}
          {emptyAction}
        </div>
      );
    }
    return (
      <div
        data-testid="mock-needs-me-list"
        data-compact={compact}
        onScroll={(e) => section?.onBelowChange?.(e.currentTarget.scrollTop === 0)}
      >
        {items.map((item, index) => (
          <div key={item.id}>
            {index === section?.at && section.header}
            <button type="button" onClick={() => onSelect(item)}>
              {item.title}
            </button>
          </div>
        ))}
      </div>
    );
  },
}));

vi.mock("../../common/task-transcript/task-transcript-dialog", () => ({
  TaskTranscriptDialog: ({ task }: { task: { id: string } }) => <div role="dialog">{task.id}</div>,
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Atlas" }),
}));

vi.mock("@multica/core/issues/queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issues/queries")>()),
  issueDetailOptions: (_wsId: string, issueId: string) => ({
    queryKey: ["issue", issueId],
    queryFn: async () => ({
      id: issueId,
      identifier: "DEV-5",
      title: "Queued after auto-archive",
      status: "in_progress",
    }),
    initialData: {
      id: issueId,
      identifier: "DEV-5",
      title: "Queued after auto-archive",
      status: "in_progress",
    },
  }),
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: () => "in_progress",
    colorOf: () => null,
    iconOf: () => null,
  }),
}));

vi.mock("../../issues/utils/status-label", () => ({
  useStatusLabel: () => () => "In Progress",
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorType, actorId }: { actorType: string; actorId: string }) => (
    <span
      data-testid="working-avatar"
      data-actor-type={actorType}
      data-actor-id={actorId}
    />
  ),
}));

const indicatorPropsSpy = vi.hoisted(() => vi.fn());
vi.mock("../../issues/components/issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: (props: Record<string, unknown>) => {
    indicatorPropsSpy(props);
    return <span data-testid="working-activity-indicator" />;
  },
}));

vi.mock("../../issues/components/status-icon", () => ({
  StatusIcon: () => <span data-testid="working-status-icon" />,
}));

function makeItem(overrides: Partial<InboxItem>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "u-1",
    actor_type: null,
    actor_id: null,
    type: "issue_assigned",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue title",
    body: null,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-12-22T00:00:00Z",
    details: null,
    ...overrides,
  };
}

const navAdapter = {
  pathname: "/acme/inbox",
  searchParams: new URLSearchParams(),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  openInNewTab: vi.fn(),
  getShareableUrl: (href: string) => href,
};

function wrap(ui: ReactNode, qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <WorkspaceSlugProvider slug="acme">
          <NavigationProvider value={navAdapter}>{ui}</NavigationProvider>
        </WorkspaceSlugProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
}

describe("V1InboxSplitList", () => {
  beforeEach(() => {
    prefState.userId = "u-1";
    prefState.remoteByUserWs.clear();
    revealRow.mockClear();
    indicatorPropsSpy.mockClear();
  });

  it("applies notification density to Needs me and Updates only in the saved workspace", async () => {
    prefState.remoteByUserWs.set("u-1:ws-1", { inboxNotificationsCompact: true });
    const qc = new QueryClient();
    const list = (wsId: string) => wrap(
      <V1InboxSplitList
        wsId={wsId}
        needsMeItems={[makeItem({ id: "ask", issue_id: "a" })]}
        updateItems={[makeItem({ id: "update", issue_id: "b" })]}
        workingEntries={[]}
        selectedKey=""
        onSelect={vi.fn()}
        onSelectIssue={vi.fn()}
      />,
      qc,
    );
    const { rerender } = render(list("ws-1"));
    const compact = () => screen.getByTestId("mock-needs-me-list").getAttribute("data-compact");
    await waitFor(() => expect(compact()).toBe("true"));
    rerender(list("ws-2"));
    await waitFor(() => expect(compact()).toBe("false"));
  });

  it("renders Needs me items on top, persists manual Working collapse across refresh, and isolates across accounts", async () => {
    const onSelect = vi.fn();
    const onSelectIssue = vi.fn();
    const needsMe = [makeItem({ id: "nm-1", issue_id: "iss-1", title: "Needs review" })];
    const workingItem = makeItem({ id: "wk-1", issue_id: "iss-2", title: "Agent running" });
    const workingEntries: V1InboxWorkingEntry[] = [
      { kind: "inbox", key: "iss-2", issueId: "iss-2", item: workingItem },
      {
        kind: "issue",
        key: "iss-queued",
        issueId: "iss-queued",
        agentId: "agent-1",
        status: "queued",
        createdAt: "2026-12-22T01:00:00Z",
      },
    ];

    const qc1 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const first = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMe}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />,
        qc1,
      ),
    );

    await waitFor(() =>
      expect(qc1.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    expect(screen.getByText("Needs review")).toBeTruthy();
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByText("Agent running")).toBeTruthy();
    expect(screen.getByText("Queued after auto-archive")).toBeTruthy();
    // Default density is compact single-line (Plan A).
    expect(
      screen.getByText("Agent running").closest('[data-mc="inbox-item"]')?.getAttribute("data-working-density"),
    ).toBe("compact");

    fireEvent.click(screen.getByText("Agent running"));
    expect(onSelect).toHaveBeenCalledWith(workingItem);

    fireEvent.click(screen.getByText("Queued after auto-archive"));
    expect(onSelectIssue).toHaveBeenCalledWith("iss-queued");

    // Manual collapse writes to u-1's personal preference doc
    fireEvent.click(screen.getByRole("button", { name: /Working/ }));
    await waitFor(() => expect(screen.queryByText("Agent running")).toBeNull());
    expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingCollapsed).toBe(true);

    // Full reload (unmount + fresh QueryClient) for u-1 restores the collapsed state
    first.unmount();
    const qcReload = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const reloaded = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMe}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />,
        qcReload,
      ),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /Working/ }).getAttribute("aria-expanded")).toBe(
        "false",
      ),
    );
    expect(screen.queryByText("Agent running")).toBeNull();
    reloaded.unmount();

    // Switching to another account u-2 on the same workspace does NOT inherit u-1's collapse
    prefState.userId = "u-2";
    const qcOtherUser = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMe}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />,
        qcOtherUser,
      ),
    );
    await waitFor(() =>
      expect(
        qcOtherUser.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-2"])?.status,
      ).toBe("success"),
    );
    expect(screen.getByRole("button", { name: /Working/ }).getAttribute("aria-expanded")).toBe(
      "true",
    );
    expect(screen.getByText("Agent running")).toBeTruthy();
  });

  it("auto-expands Working when entering a selected Working row, then allows manual collapse while selected", async () => {
    prefState.remoteByUserWs.set("u-1:ws-1", { inboxWorkingCollapsed: true });
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "inbox",
        key: "iss-2",
        issueId: "iss-2",
        item: makeItem({ id: "wk-1", issue_id: "iss-2", title: "Agent running" }),
      },
      {
        kind: "issue",
        key: "iss-queued",
        issueId: "iss-queued",
        agentId: "agent-1",
        status: "queued",
        createdAt: "2026-12-22T01:00:00Z",
        issueTitle: "Queued task",
        issueIdentifier: "DEV-5",
      },
    ];

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { rerender } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey="iss-2"
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    const toggle = screen.getByRole("button", { name: /Working/ });
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(toggle.getAttribute("aria-controls")).toBeTruthy();
    expect(screen.getByText("Nothing waiting on you")).toBeTruthy();
    expect(
      screen.getByText("Agent running").closest('[data-mc="inbox-item"]')?.getAttribute("data-selected"),
    ).toBe("true");

    // Clicking the header while a Working row is selected must collapse the shelf and persist it.
    fireEvent.click(toggle);
    await waitFor(() => expect(toggle.getAttribute("aria-expanded")).toBe("false"));
    expect(screen.queryByText("Agent running")).toBeNull();
    expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingCollapsed).toBe(true);

    // Navigating to another Working row re-expands the shelf automatically.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey="iss-queued"
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    expect(screen.getByRole("button", { name: /Working/ }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Queued after auto-archive")).toBeTruthy();
  });

  it("navigates across Needs me and Working in display order with ArrowDown/ArrowUp without intercepting detail inputs", () => {
    const onSelect = vi.fn();
    const onSelectIssue = vi.fn();
    const needsMe = [
      makeItem({ id: "nm-1", issue_id: "iss-1", title: "Needs review 1" }),
      makeItem({ id: "nm-2", issue_id: "iss-2", title: "Needs review 2" }),
    ];
    const workingItem = makeItem({ id: "wk-1", issue_id: "iss-3", title: "Agent running" });
    const workingEntries: V1InboxWorkingEntry[] = [
      { kind: "inbox", key: "iss-3", issueId: "iss-3", item: workingItem },
      {
        kind: "issue",
        key: "iss-4",
        issueId: "iss-4",
        agentId: "agent-1",
        status: "queued",
        createdAt: "2026-12-22T01:00:00Z",
        issueTitle: "Queued task",
        issueIdentifier: "DEV-5",
      },
    ];

    const { container, rerender } = render(
      wrap(
        <div>
          <V1InboxSplitList
            wsId="ws-1"
            needsMeItems={needsMe}
            workingEntries={workingEntries}
            selectedKey="iss-2"
            onSelect={onSelect}
            onSelectIssue={onSelectIssue}
          />
          <textarea data-testid="detail-input" />
        </div>,
      ),
    );

    const splitList = container.querySelector('[data-slot="v1-inbox-split-list"]') as HTMLElement;
    expect(splitList).not.toBeNull();

    // ArrowDown from the last Needs me row steps into the first Working row.
    fireEvent.keyDown(splitList, { key: "ArrowDown" });
    expect(onSelect).toHaveBeenCalledWith(workingItem);

    // Rerender with iss-3 selected, then ArrowDown into subscribed queued issue iss-4.
    onSelect.mockClear();
    rerender(
      wrap(
        <div>
          <V1InboxSplitList
            wsId="ws-1"
            needsMeItems={needsMe}
            workingEntries={workingEntries}
            selectedKey="iss-3"
            onSelect={onSelect}
            onSelectIssue={onSelectIssue}
          />
          <textarea data-testid="detail-input" />
        </div>,
      ),
    );
    fireEvent.keyDown(splitList, { key: "ArrowDown" });
    expect(onSelectIssue).toHaveBeenCalledWith("iss-4");

    // ArrowUp from Working[0] steps back to Needs me[1] and scrolls Virtuoso to index 1.
    onSelect.mockClear();
    revealRow.mockClear();
    fireEvent.keyDown(splitList, { key: "ArrowUp" });
    expect(revealRow).toHaveBeenCalledWith(1, undefined);
    expect(onSelect).toHaveBeenCalledWith(needsMe[1]);

    // Arrow keys inside the sibling detail textarea must not be intercepted.
    onSelect.mockClear();
    onSelectIssue.mockClear();
    const detailInput = screen.getByTestId("detail-input");
    fireEvent.keyDown(detailInput, { key: "ArrowDown" });
    expect(onSelect).not.toHaveBeenCalled();
    expect(onSelectIssue).not.toHaveBeenCalled();
  });

  it("lists updates below Needs me under their own heading, and arrow keys run through both", () => {
    const onSelect = vi.fn();
    const mention = makeItem({ id: "nm-1", issue_id: "iss-1", title: "Please merge" });
    const news = makeItem({ id: "up-1", issue_id: "iss-2", title: "Finished answer" });
    const readNews = makeItem({ id: "up-2", issue_id: "iss-3", title: "Read answer", read: true });
    const list = (needsMeItems: InboxItem[]) =>
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMeItems}
          updateItems={[news, readNews]}
          workingEntries={[]}
          selectedKey="iss-1"
          onSelect={onSelect}
          onSelectIssue={vi.fn()}
        />,
      );
    const { container, rerender } = render(list([mention]));

    const heading = container.querySelector('[data-slot="v1-inbox-updates"]') as HTMLElement;
    // Only the unread one counts.
    expect(heading.textContent).toMatch(/^Updates.*1$/);
    const follows = (a: Element, b: Element) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    expect(follows(screen.getByText("Please merge"), heading)).toBe(true);
    expect(follows(heading, screen.getByText("Finished answer"))).toBe(true);
    expect(screen.queryByText("Nothing waiting on you")).toBeNull();

    fireEvent.keyDown(container.querySelector('[data-slot="v1-inbox-split-list"]')!, { key: "ArrowDown" });
    expect(onSelect).toHaveBeenLastCalledWith(news);

    // No extra row should push Updates down while the last request exits.
    rerender(list([]));
    expect(screen.queryByText("Nothing waiting on you")).toBeNull();
    expect(container.querySelector('[data-slot="v1-inbox-updates"]')).toHaveTextContent(/^Updates.*1$/);
  });

  it("jumps to offscreen Updates without opening or reading the preview", async () => {
    const onSelect = vi.fn();
    const latest = makeItem({ id: "up", issue_id: "news", type: "new_comment", title: "New reply" });
    const list = (read: boolean) => wrap(
      <V1InboxSplitList
        wsId="ws-1"
        needsMeItems={[makeItem({})]}
        updateItems={[
          makeItem({ id: "seen", issue_id: "seen", title: "Already read", read: true }),
          { ...latest, read },
        ]}
        workingEntries={[]}
        selectedKey="issue-1"
        onSelect={onSelect}
        onSelectIssue={vi.fn()}
      />,
    );
    const { rerender } = render(list(true));
    const scroller = screen.getByTestId("mock-needs-me-list");
    const button = () => screen.queryByRole("button", { name: /Updates.*New reply/ });
    fireEvent.scroll(scroller);
    expect(button()).toBeNull();
    rerender(list(false));
    expect(button()).toHaveTextContent(/Updates.*1.*New reply/);
    fireEvent.click(button()!);
    expect(scrollToSection).toHaveBeenCalledOnce();
    expect(onSelect).not.toHaveBeenCalled();
    fireEvent.scroll(scroller, { target: { scrollTop: 500 } });
    await waitFor(() => expect(button()).toBeNull());
  });

  it("keeps Working anchored to the bottom when Needs me is empty and shows calm caught-up empty state", () => {
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "issue",
        key: "iss-queued",
        issueId: "iss-queued",
        agentId: "agent-1",
        status: "running",
        createdAt: "2026-12-22T01:00:00Z",
        issueTitle: "Background task",
        issueIdentifier: "DEV-5",
      },
    ];

    const { container, rerender } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    const needsMePane = container.querySelector('[data-slot="v1-inbox-needs-me"]') as HTMLElement;
    const workingPresence = container.querySelector('[data-slot="v1-inbox-working-presence"]') as HTMLElement;
    expect(needsMePane.className).toContain("flex-1");
    expect(workingPresence.className).toContain("shrink-0");
    expect(workingPresence.className).not.toContain("flex-1");
    expect(screen.getByText("Nothing waiting on you")).toBeTruthy();
    expect(screen.getByText("Questions, mentions and failures show up here")).toBeTruthy();

    // Explicit running-only filter hides Needs me and lets Working fill the list.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey=""
          workingOnlyFilter
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );
    expect(container.querySelector('[data-slot="v1-inbox-needs-me"]')).toBeNull();
    const filteredWorking = container.querySelector('[data-slot="v1-inbox-working-presence"]') as HTMLElement;
    expect(filteredWorking.className).toContain("flex-1");
  });

  it("hides the Working shelf when there are no active working entries without unmounting the split shell", () => {
    const needsMe = [makeItem({ id: "nm-1", issue_id: "iss-1", title: "Needs review" })];

    const { container } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMe}
          workingEntries={[]}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    expect(container.querySelector('[data-slot="v1-inbox-split-list"]')).not.toBeNull();
    expect(screen.getByText("Needs review")).toBeTruthy();
    expect(screen.queryByText("Working")).toBeNull();
  });

  it("unmounts all exiting Working rows cleanly on a burst clear without leaving stuck presence nodes", async () => {
    const workingEntries: V1InboxWorkingEntry[] = Array.from({ length: 7 }, (_, idx) => ({
      kind: "inbox",
      key: `iss-${idx + 1}`,
      issueId: `iss-${idx + 1}`,
      item: makeItem({ id: `wk-${idx + 1}`, issue_id: `iss-${idx + 1}`, title: `Task ${idx + 1}` }),
    }));

    const { rerender } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    expect(screen.getByText("Task 1")).toBeTruthy();
    expect(screen.getByText("Task 7")).toBeTruthy();

    // Clearing >5 items in one snapshot hits the burst guard (allowExit=false).
    // Every exiting row must still unmount cleanly via useEffect safeToRemove.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[]}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    await waitFor(() => {
      expect(screen.queryByText("Task 1")).toBeNull();
      expect(screen.queryByText("Task 7")).toBeNull();
      expect(screen.queryByText("Working")).toBeNull();
    });
  });

  it("preserves emptyLabel and Clear filters action when running-only filter matches zero rows", () => {
    const onClear = vi.fn();
    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[]}
          selectedKey=""
          workingOnlyFilter
          emptyLabel="No notifications match your filters"
          emptyAction={
            <button type="button" onClick={onClear}>
              Clear filters
            </button>
          }
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    expect(screen.getByText("No notifications match your filters")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it("keeps Working collapsed when the currently selected Needs me issue moves into Working, while deep-link hydration still expands", async () => {
    prefState.remoteByUserWs.set("u-1:ws-1", { inboxWorkingCollapsed: true });
    const needsMeItem = makeItem({ id: "nm-1", issue_id: "iss-1", title: "Active triage" });
    const existingWorking: V1InboxWorkingEntry = {
      kind: "issue",
      key: "iss-2",
      issueId: "iss-2",
      agentId: "agent-1",
      status: "running",
      createdAt: "2026-12-22T01:00:00Z",
      issueTitle: "Already working",
      issueIdentifier: "DEV-2",
    };

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { rerender } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[needsMeItem]}
          workingEntries={[existingWorking]}
          selectedKey="iss-1"
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    const toggle = screen.getByRole("button", { name: /Working/ });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");

    // The already-selected issue iss-1 moves from Needs me into Working:
    // the collapsed shelf must NOT pop open and interrupt the user.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[
            { kind: "inbox", key: "iss-1", issueId: "iss-1", item: needsMeItem },
            existingWorking,
          ]}
          selectedKey="iss-1"
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    expect(screen.getByRole("button", { name: /Working/ }).getAttribute("aria-expanded")).toBe(
      "false",
    );

    // Switching selection explicitly to another Working row (e.g. keyboard nav) auto-expands.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[
            { kind: "inbox", key: "iss-1", issueId: "iss-1", item: needsMeItem },
            existingWorking,
          ]}
          selectedKey="iss-2"
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    expect(screen.getByRole("button", { name: /Working/ }).getAttribute("aria-expanded")).toBe(
      "true",
    );

    // Deep-linking to a Working row whose snapshot hydrates asynchronously still auto-expands.
    const qcDeepLink = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const deepLink = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[]}
          selectedKey="iss-2"
          isHydrating
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qcDeepLink,
      ),
    );
    await waitFor(() =>
      expect(
        qcDeepLink.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status,
      ).toBe("success"),
    );
    deepLink.rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[existingWorking]}
          selectedKey="iss-2"
          isHydrating={false}
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qcDeepLink,
      ),
    );
    const deepLinkToggles = screen.getAllByRole("button", { name: /Working/ });
    expect(deepLinkToggles[deepLinkToggles.length - 1]?.getAttribute("aria-expanded")).toBe("true");
  });

  it("does not trigger Working shelf entrance or arrival highlights while initial working data hydrates", () => {
    const needsMeItem = makeItem({ id: "nm-1", issue_id: "iss-1", title: "Needs review" });
    const existingWorking: V1InboxWorkingEntry = {
      kind: "issue",
      key: "iss-2",
      issueId: "iss-2",
      agentId: "agent-1",
      status: "running",
      createdAt: "2026-12-22T01:00:00Z",
      issueTitle: "Already running",
      issueIdentifier: "DEV-2",
    };

    const { container, rerender } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[needsMeItem]}
          workingEntries={[]}
          selectedKey=""
          isHydrating
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    // Initial working snapshot finishes loading -> must settle silently with no arrival wash.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[needsMeItem]}
          workingEntries={[existingWorking]}
          selectedKey=""
          isHydrating={false}
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
      ),
    );

    expect(container.querySelector('[data-slot="v1-inbox-arrival-highlight"]')).toBeNull();
    expect(container.querySelector('[data-slot="v1-inbox-working-pulse"]')).toBeNull();
  });

  it("sizes times across sections using the displayed Working task time", () => {
    const now = Date.now();
    const recent = makeItem({ created_at: new Date(now - 180_000).toISOString() });
    const old = makeItem({ created_at: new Date(now - 1234 * 86_400_000).toISOString() });
    const entry: V1InboxWorkingEntry = {
      kind: "inbox",
      key: "iss-1",
      issueId: "iss-1",
      item: recent,
      taskCreatedAt: new Date(now - 2345 * 86_400_000).toISOString(),
    };
    const { result, rerender } = renderHook(
      (compact: boolean) => useInboxTimeSamples([recent], [old], compact ? undefined : [entry]),
      { initialProps: true, wrapper: ({ children }) => wrap(children) },
    );
    expect(result.current.split("\n")).toEqual(["59m", "23h", "1234d"]);
    rerender(false);
    expect(result.current.split("\n")).toEqual(["59m", "23h", "2345d"]);
  });

  it("keeps the time column stable on arrival and after a read update past one minute", () => {
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const existing = makeItem({ created_at: new Date(now - 31 * 60_000).toISOString() });
    const incoming = makeItem({ id: "new", created_at: new Date(now).toISOString() });

    function Rows({ items }: { items: InboxItem[] }) {
      const samples = useInboxTimeSamples(items);
      const timeAgo = useTimeAgo();
      return (
        <InboxTimeSamples value={samples}>
          {items.map((item) => <InboxRowTime key={item.id} createdAt={item.created_at} />)}
          <span>{timeAgo(items[0]!.created_at)}</span>
        </InboxTimeSamples>
      );
    }

    try {
      const { rerender, container } = render(wrap(<Rows items={[existing]} />));
      const column = () => Array.from(container.querySelectorAll("[data-time-samples]"));
      const samples = column()[0]!.getAttribute("data-time-samples");
      rerender(wrap(<Rows items={[incoming, existing]} />));
      expect(screen.getByText("just now")).toBeTruthy();
      expect(column().map((el) => el.textContent)).toEqual(["1m", "31m"]);
      for (const el of column()) expect(el).toHaveAttribute("data-time-samples", samples);

      clock.mockReturnValue(now + 61_000);
      rerender(wrap(<Rows items={[{ ...incoming, read: true }, existing]} />));
      expect(column().map((el) => el.textContent)).toEqual(["1m", "32m"]);
      for (const el of column()) expect(el).toHaveAttribute("data-time-samples", samples);
    } finally {
      clock.mockRestore();
    }
  });

  it("toggles Compact view and Show all workspace via the Working settings popover, deduping standard-row agent avatars", async () => {
    const workingItem = makeItem({
      id: "wk-1",
      issue_id: "iss-1",
      title: "My live inbox task",
      actor_type: "member",
      actor_id: "user-human",
    });
    const workingEntries: V1InboxWorkingEntry[] = [
      { kind: "inbox", key: "iss-1", issueId: "iss-1", item: workingItem, agentId: "agent-1", status: "running" },
      {
        kind: "issue",
        key: "iss-2",
        issueId: "iss-2",
        agentId: "agent-2",
        issueTitle: "My subscribed task",
        issueIdentifier: "DEV-2",
        status: "queued",
        createdAt: "2026-12-22T01:00:00Z",
        scope: "mine",
      },
      {
        kind: "issue",
        key: "iss-3",
        issueId: "iss-3",
        agentId: "agent-3",
        issueTitle: "Teammate active task",
        issueIdentifier: "DEV-3",
        status: "running",
        createdAt: "2026-12-22T02:00:00Z",
        scope: "workspace",
      },
    ];

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    // Compact mode is on by default, and workspace-other entries render under the divider.
    expect(container.querySelector("[data-time-samples]")).toBeNull();
    expect(container.querySelector('[data-slot="v1-inbox-working"]')?.getAttribute("data-working-density")).toBe("compact");
    expect(screen.getByText("Queued")).toBeTruthy();
    expect(container.querySelector('[data-slot="v1-inbox-working-workspace-divider"]')).toHaveTextContent(
      "Workspace others · 1",
    );

    // Open settings popover without collapsing the Working shelf
    fireEvent.click(screen.getByRole("button", { name: "Display settings" }));
    expect(await screen.findByText("Working view")).toBeTruthy();
    expect(screen.getByRole("button", { name: /Working/ }).getAttribute("aria-expanded")).toBe("true");

    // Toggle Compact view OFF -> switches to standard 2-row mode and dedupes agent avatar on V1WorkingIssueRow
    const compactSwitch = screen.getByRole("switch", { name: /Compact view/ });
    expect(compactSwitch.getAttribute("aria-checked")).toBe("true");
    fireEvent.click(compactSwitch);

    await waitFor(() =>
      expect(container.querySelector('[data-slot="v1-inbox-working"]')?.getAttribute("data-working-density")).toBe(
        "standard",
      ),
    );
    expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingCompact).toBe(false);
    const standardInboxRow = screen.getByTestId("working-row-iss-1");
    expect(standardInboxRow.querySelector("[data-time-samples]")).toHaveClass("text-right", "tabular-nums");
    // Standard mode renders the active agent's avatar (not the stale notification actor) and dedupes it.
    const standardInboxAvatar = standardInboxRow.querySelector('[data-testid="working-avatar"]');
    expect(standardInboxAvatar?.getAttribute("data-actor-type")).toBe("agent");
    expect(standardInboxAvatar?.getAttribute("data-actor-id")).toBe("agent-1");
    expect(indicatorPropsSpy).toHaveBeenCalledWith(
      expect.objectContaining({ issueId: "iss-1", dedupeActorId: "agent-1", hoverCard: false }),
    );
    expect(indicatorPropsSpy).toHaveBeenCalledWith(
      expect.objectContaining({ issueId: "iss-2", dedupeActorId: "agent-2", hoverCard: false }),
    );

    // Toggle Show all workspace ON -> persists workspace scope and displays the "All" badge
    const workspaceSwitch = screen.getByRole("switch", { name: /Show all workspace/ });
    expect(workspaceSwitch.getAttribute("aria-checked")).toBe("false");
    fireEvent.click(workspaceSwitch);

    await waitFor(() =>
      expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingScope).toBe("workspace"),
    );
    expect(container.querySelector('[data-slot="v1-inbox-working-scope-badge"]')).toHaveTextContent("All");

    // Toggle Show count in sidebar OFF -> persists preference without hiding the Working shelf itself
    const sidebarCountSwitch = screen.getByRole("switch", { name: /Show count in sidebar/ });
    expect(sidebarCountSwitch.getAttribute("aria-checked")).toBe("true");
    fireEvent.click(sidebarCountSwitch);

    await waitFor(() =>
      expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingShowInSidebar).toBe(false),
    );
    expect(container.querySelector('[data-slot="v1-inbox-working"]')).not.toBeNull();
  });

  it("hides the Show all workspace toggle for guests while keeping Compact view", async () => {
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "inbox",
        key: "iss-1",
        issueId: "iss-1",
        item: makeItem({ id: "wk-1", issue_id: "iss-1", title: "Shared guest issue" }),
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey=""
          isGuest
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "Display settings" }));
    expect(await screen.findByText("Compact view")).toBeTruthy();
    expect(screen.queryByText("Show all workspace")).toBeNull();
    expect(screen.queryByText("Show count in sidebar")).toBeNull();
  });

  it("omits action-required badges and inline archive while preserving touch row menu and top-level issue_identifier tooltip in compact mode", () => {
    const onSelect = vi.fn();
    const onSelectIssue = vi.fn();
    const onAction = vi.fn();

    const questionItem = makeItem({
      id: "wk-question",
      issue_id: "iss-question",
      issue_identifier: "MUL-11947",
      type: "agent_question",
      title: "Agent needs confirmation",
      actor_type: "member",
      actor_id: "user-human",
      details: null,
      read: false,
    });
    const commentItem = makeItem({
      id: "wk-comment",
      issue_id: "iss-comment",
      issue_identifier: "MUL-11948",
      type: "new_comment",
      title: "Ordinary running inbox item",
      details: null,
      read: true,
    });
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "inbox",
        key: "iss-question",
        issueId: "iss-question",
        item: questionItem,
        agentId: "agent-1",
        status: "running",
      },
      {
        kind: "inbox",
        key: "iss-comment",
        issueId: "iss-comment",
        item: commentItem,
        agentId: "agent-2",
        status: "running",
      },
      {
        kind: "issue",
        key: "iss-team",
        issueId: "iss-team",
        agentId: "agent-3",
        issueTitle: "Teammate active task",
        issueIdentifier: "DEV-3",
        status: "running",
        createdAt: "2026-12-22T02:00:00Z",
        scope: "workspace",
      },
    ];

    navAdapter.openInNewTab.mockClear();
    const { container } = render(
      wrap(
        <InboxContextMenuProvider
          view="inbox"
          actions={{
            onMarkRead: vi.fn(),
            onMarkUnread: vi.fn(),
            onAction,
            onMarkDone: vi.fn(),
            canMarkDone: () => false,
            onDelete: vi.fn(),
            onUnsubscribeArchive: vi.fn(),
            canUnsubscribe: () => false,
          }}
        >
          <V1InboxSplitList
            wsId="ws-1"
            needsMeItems={[]}
            workingEntries={workingEntries}
            selectedKey=""
            onSelect={onSelect}
            onSelectIssue={onSelectIssue}
          />
        </InboxContextMenuProvider>,
      ),
    );

    const questionRow = screen
      .getByText("Agent needs confirmation")
      .closest('[data-mc="inbox-item"]') as HTMLElement;
    const commentRow = screen
      .getByText("Ordinary running inbox item")
      .closest('[data-mc="inbox-item"]') as HTMLElement;
    const teamRow = container.querySelector(
      '[data-mc="inbox-item"][data-working-scope="workspace"]',
    ) as HTMLElement;
    expect(teamRow).not.toBeNull();

    // Compact mode renders the active agent's avatar even when the underlying inbox item had a member actor.
    const questionAvatar = questionRow.querySelector('[data-testid="working-avatar"]');
    expect(questionAvatar?.getAttribute("data-actor-type")).toBe("agent");
    expect(questionAvatar?.getAttribute("data-actor-id")).toBe("agent-1");

    // 1. Working rows never display contradictory "Waiting for your ..." pills (those items belong in Needs me).
    expect(
      questionRow.querySelector('[data-slot="v1-compact-action-required"]'),
    ).toBeNull();
    expect(
      commentRow.querySelector('[data-slot="v1-compact-action-required"]'),
    ).toBeNull();
    expect(screen.queryByText("Waiting for your answer")).toBeNull();

    // 3. Hover title uses top-level `item.issue_identifier` ("MUL-11947 · Full title").
    expect(questionRow.getAttribute("title")).toBe("MUL-11947 · Agent needs confirmation");
    expect(commentRow.getAttribute("title")).toBe("MUL-11948 · Ordinary running inbox item");
    expect(teamRow.getAttribute("title")).toBe("DEV-5 · Queued after auto-archive");

    // 2. Working rows omit the misleading inline hover Archive button (archiving keeps a
    //    subscribed running issue in Working), while keeping the touch `⋯` menu on inbox rows only.
    expect(questionRow.querySelector('button[aria-label="Archive"]')).toBeNull();
    expect(commentRow.querySelector('button[aria-label="Archive"]')).toBeNull();
    const menuTrigger = questionRow.querySelector(
      'button[aria-label="Notification actions"]',
    ) as HTMLElement;
    expect(menuTrigger).not.toBeNull();

    // Pure workspace-other issue rows must not render Archive or Notification actions controls.
    expect(teamRow.querySelector('button[aria-label="Archive"]')).toBeNull();
    expect(teamRow.querySelector('button[aria-label="Notification actions"]')).toBeNull();

    // Opening the touch `⋯` menu does not select the row.
    fireEvent.click(menuTrigger);
    expect(onSelect).not.toHaveBeenCalled();

    // Modifier-click opens the issue in a new tab without selecting the row.
    fireEvent.click(questionRow, { metaKey: true });
    expect(navAdapter.openInNewTab).toHaveBeenCalledWith("/acme/issues/MUL-11947");
    expect(onSelect).not.toHaveBeenCalled();

    fireEvent.click(teamRow, { metaKey: true });
    expect(navAdapter.openInNewTab).toHaveBeenCalledWith("/acme/issues/DEV-5");
    expect(onSelectIssue).not.toHaveBeenCalled();
  });

  it("folds and unfolds Workspace others via its divider, persists preference, skips folded rows on arrow keys, and auto-expands for deep-linked selections", async () => {
    const onSelect = vi.fn();
    const onSelectIssue = vi.fn();
    const myItem = makeItem({ id: "wk-mine", issue_id: "iss-mine", title: "My running task" });
    const workingEntries: V1InboxWorkingEntry[] = [
      { kind: "inbox", key: "iss-mine", issueId: "iss-mine", item: myItem, agentId: "agent-1", status: "running" },
      {
        kind: "issue",
        key: "iss-other-1",
        issueId: "iss-other-1",
        agentId: "agent-2",
        issueTitle: "Teammate task one",
        issueIdentifier: "DEV-11",
        status: "running",
        createdAt: "2026-12-22T02:00:00Z",
        scope: "workspace",
      },
      {
        kind: "issue",
        key: "iss-other-2",
        issueId: "iss-other-2",
        agentId: "agent-3",
        issueTitle: "Teammate task two",
        issueIdentifier: "DEV-12",
        status: "running",
        createdAt: "2026-12-22T01:00:00Z",
        scope: "workspace",
      },
    ];

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container, rerender } = render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey="iss-mine"
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />,
        qc,
      ),
    );
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    const othersTrigger = screen.getByRole("button", { name: /Workspace others · 2/ });
    expect(othersTrigger.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByTestId("working-row-iss-mine")).toBeTruthy();
    expect(screen.getByTestId("working-row-iss-other-1")).toBeTruthy();

    // Collapse Workspace others -> personal rows stay visible, others hide, preference persists.
    fireEvent.click(othersTrigger);
    await waitFor(() =>
      expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingOthersCollapsed).toBe(true),
    );
    expect(othersTrigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByTestId("working-row-iss-mine")).toBeTruthy();
    expect(screen.queryByTestId("working-row-iss-other-1")).toBeNull();

    // ArrowDown from the last personal row stays put and does not jump into folded Workspace others.
    const splitList = container.querySelector('[data-slot="v1-inbox-split-list"]') as HTMLElement;
    fireEvent.keyDown(splitList, { key: "ArrowDown" });
    expect(onSelectIssue).not.toHaveBeenCalled();

    // Deep-linking to a Workspace others issue temporarily auto-expands the subgroup without flipping saved pref.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey="iss-other-1"
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />,
        qc,
      ),
    );
    expect(othersTrigger.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByTestId("working-row-iss-other-1")).toBeTruthy();
    expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingOthersCollapsed).toBe(true);

    // Leaving the workspace-other selection folds it back to the persisted collapsed state.
    rerender(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey="iss-mine"
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />,
        qc,
      ),
    );
    expect(othersTrigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByTestId("working-row-iss-other-1")).toBeNull();

    // Manually expanding again persists inboxWorkingOthersCollapsed: false and allows ArrowDown traversal.
    fireEvent.click(othersTrigger);
    await waitFor(() =>
      expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingOthersCollapsed).toBe(false),
    );
    expect(othersTrigger.getAttribute("aria-expanded")).toBe("true");
    fireEvent.keyDown(splitList, { key: "ArrowDown" });
    expect(onSelectIssue).toHaveBeenCalledWith("iss-other-1");
  });

  it("keeps Workspace others collapsible even when the user has zero personal working entries", async () => {
    prefState.remoteByUserWs.set("u-1:ws-1", { inboxWorkingOthersCollapsed: true });
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "issue",
        key: "iss-other-only",
        issueId: "iss-other-only",
        agentId: "agent-2",
        issueTitle: "Only teammate task",
        issueIdentifier: "DEV-20",
        status: "running",
        createdAt: "2026-12-22T02:00:00Z",
        scope: "workspace",
      },
    ];

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
        />,
        qc,
      ),
    );
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar", "u-1"])?.status).toBe(
        "success",
      ),
    );

    const othersTrigger = screen.getByRole("button", { name: /Workspace others · 1/ });
    expect(othersTrigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByTestId("working-row-iss-other-only")).toBeNull();

    fireEvent.click(othersTrigger);
    await waitFor(() =>
      expect(prefState.remoteByUserWs.get("u-1:ws-1")?.inboxWorkingOthersCollapsed).toBe(false),
    );
    expect(screen.getByTestId("working-row-iss-other-only")).toBeTruthy();
  });

  it.each([
    ["inbox", "touch"],
    ["issue", "right-click"],
    ["issue", "keyboard"],
  ] as const)("opens the transcript on a Working %s row by %s", async (kind, input) => {
    const onSelect = vi.fn();
    const onSelectIssue = vi.fn();
    const onMarkRead = vi.fn();
    const base = { key: "issue-1", issueId: "issue-1", agentId: "agent-1", status: "running" as const };
    prefState.remoteByUserWs.set("u-1:ws-1", { inboxWorkingCompact: kind === "inbox" });
    const entry: V1InboxWorkingEntry = kind === "inbox"
      ? { ...base, kind, item: makeItem({}) }
      : { ...base, kind, issueTitle: "Active issue", createdAt: "2026-12-23T00:00:00Z" };
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, [
      {
        id: "00000000-0000-4000-8000-000000000001", issue_id: "issue-1", agent_id: "agent-1",
        runtime_id: "runtime", status: "running", priority: 0, created_at: "2026-12-23T00:00:00Z",
        started_at: "2026-12-23T00:00:01Z", dispatched_at: null, completed_at: null, error: null, result: null,
      },
    ]);
    render(wrap(
      <InboxContextMenuProvider
        wsId="ws-1"
        view="inbox"
        actions={{ onMarkRead, onMarkUnread: vi.fn(), onAction: vi.fn(), onDelete: vi.fn() }}
      >
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={[entry]}
          selectedKey=""
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
        />
      </InboxContextMenuProvider>, qc,
    ));
    await waitFor(() => expect(screen.getByTestId("working-row-issue-1")).toHaveAttribute(
      "data-working-density", kind === "inbox" ? "compact" : "standard",
    ));
    const row = screen.getByTestId("working-row-issue-1");
    navAdapter.push.mockClear();
    navAdapter.openInNewTab.mockClear();
    if (input === "touch") fireEvent.click(row.querySelector("button")!);
    else if (input === "keyboard") fireEvent.keyDown(row, { key: "F10", shiftKey: true });
    else fireEvent.contextMenu(row);
    const action = await screen.findByRole("menuitem", { name: "View transcript" });
    if (kind === "issue") expect(screen.getAllByRole("menuitem")).toHaveLength(1);
    fireEvent.click(action);
    expect(await screen.findByRole("dialog")).toHaveTextContent("00000000-0000-4000-8000-000000000001");
    expect(onSelect).not.toHaveBeenCalled();
    expect(onSelectIssue).not.toHaveBeenCalled();
    expect(onMarkRead).not.toHaveBeenCalled();
    expect(navAdapter.push).not.toHaveBeenCalled();
    expect(navAdapter.openInNewTab).not.toHaveBeenCalled();
    expect(row).toHaveAttribute("data-selected", "false");
    if (kind === "inbox") expect(row).toHaveAttribute("data-read", "false");
    fireEvent.click(row);
    expect(kind === "inbox" ? onSelect : onSelectIssue).toHaveBeenCalledTimes(1);
  });

  it("suppresses unread dot and live actions while preserving Open in new tab on settled Working rows", async () => {
    const settledItem = makeItem({
      id: "wk-settled-q",
      issue_id: "iss-settled",
      issue_identifier: "MUL-12017",
      type: "agent_question",
      title: "Answered question now working",
      read: false,
    });
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "inbox",
        key: "iss-settled",
        issueId: "iss-settled",
        item: settledItem,
        agentId: "agent-1",
        status: "running",
      },
    ];

    navAdapter.openInNewTab.mockClear();
    render(
      wrap(
        <InboxContextMenuProvider
          view="inbox"
          actions={{
            onMarkRead: vi.fn(),
            onMarkUnread: vi.fn(),
            onAction: vi.fn(),
            onMarkDone: vi.fn(),
            canMarkDone: () => false,
            onDelete: vi.fn(),
            onUnsubscribeArchive: vi.fn(),
            canUnsubscribe: () => false,
          }}
        >
          <V1InboxSplitList
            wsId="ws-1"
            needsMeItems={[]}
            workingEntries={workingEntries}
            selectedKey="iss-settled"
            keptRow={{
              itemId: "wk-settled-q",
              label: "Archived · Leaves the Inbox when you move on",
              settled: true,
            }}
            onSelect={vi.fn()}
            onSelectIssue={vi.fn()}
          />
        </InboxContextMenuProvider>,
      ),
    );

    const row = screen.getByTestId("working-row-iss-settled");
    expect(row.querySelector('[data-mc="unread-dot"]')).toBeNull();
    expect(row.textContent).not.toContain("Waiting for your answer");

    // Right-click menu keeps Open in new tab and hides live actions.
    fireEvent.contextMenu(row);
    const openMenuItem = await screen.findByText("Open in new tab");
    expect(screen.queryByText("Mark as read")).toBeNull();
    expect(screen.queryByText("Archive")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
    fireEvent.click(openMenuItem);
    expect(navAdapter.openInNewTab).toHaveBeenCalledWith(
      "/acme/issues/MUL-12017",
      undefined,
      { activate: true },
    );

    // Compact touch menu preserves Open in new tab without live mutations.
    const menuTrigger = row.querySelector('button[aria-label="Notification actions"]');
    expect(menuTrigger).not.toBeNull();
    fireEvent.click(menuTrigger!);
    expect(await screen.findByRole("menuitem", { name: "Open in new tab" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Archive" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull();
  });
});
