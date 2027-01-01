/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, renderHook, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueStatusKeys } from "@multica/core/issue-statuses/queries";
import type { Issue, IssueStatus } from "@multica/core/types";
import {
  LIST_MOTION_BURST_LIMIT,
  LIST_VIRTUALIZE_THRESHOLD,
  listRowMotionKey,
  selectPlainAnimatedStatuses,
  useListLiveMotion,
} from "./list-motion";
import { ListView } from "./list-view";
import { IssueContextMenuProvider } from "../actions";
import { ScrollRestorationProvider } from "../../platform";
import type { IssueStatusPagination } from "../surface/use-issue-status-branches";
import enCommon from "../../locales/en/common.json";
import enIssues from "../../locales/en/issues.json";

const TEST_RESOURCES = { en: { common: enCommon, issues: enIssues } };

const reducedMotionMock = vi.hoisted(() => ({ value: false }));
vi.mock("@multica/core/appearance", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/appearance")>(
    "@multica/core/appearance",
  );
  return {
    ...actual,
    useReducedMotion: () => reducedMotionMock.value,
    prefersReducedMotion: () => reducedMotionMock.value,
  };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/api", () => ({
  api: { getAgentTaskSnapshot: vi.fn().mockResolvedValue([]) },
  getApi: () => ({ getAgentTaskSnapshot: vi.fn().mockResolvedValue([]) }),
  setApiInstance: vi.fn(),
}));

vi.mock("@multica/core/paths", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/paths")>("@multica/core/paths");
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

vi.mock("../../navigation", () => ({
  AppLink: ({ children, href, ...props }: any) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  useNavigation: () => ({ push: vi.fn(), pathname: "/issues" }),
  resolveClickIntent: () => "push",
  useIntentNavigate: () => () => {},
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: any) => {
      const state = { user: { id: "user-1", email: "test@test.com", name: "Test User" }, isAuthenticated: true };
      return selector ? selector(state) : state;
    },
    { getState: () => ({ user: { id: "user-1", email: "test@test.com", name: "Test User" }, isAuthenticated: true }) },
  ),
}));

const mockViewState = {
  sortBy: "position",
  sortDirection: "asc",
  cardProperties: {},
  cardPropertyIds: [],
  listCollapsedStatuses: [] as IssueStatus[],
  toggleListCollapsed: vi.fn(),
  showStatus: vi.fn(),
  hiddenStatuses: ["cancelled"] as IssueStatus[],
};

vi.mock("@multica/core/issues/stores/view-store-context", () => ({
  useViewStore: (selector?: any) => (selector ? selector(mockViewState) : mockViewState),
  useViewStoreApi: () => ({ getState: () => mockViewState, setState: vi.fn(), subscribe: vi.fn() }),
}));

vi.mock("@multica/core/modals", () => ({
  useModalStore: Object.assign(() => ({ open: vi.fn() }), { getState: () => ({ open: vi.fn() }) }),
}));

vi.mock("react-virtuoso", () => ({
  Virtuoso: ({ data, itemContent }: any) => (
    <div data-testid="virtuoso-mock">
      {(data ?? []).map((item: any, i: number) => (
        <div key={item.id}>{itemContent(i, item)}</div>
      ))}
    </div>
  ),
}));

function makePage(overrides: Partial<IssueStatusPagination[IssueStatus]> = {}) {
  return {
    total: 0,
    loaded: 0,
    hasMore: false,
    isLoading: false,
    isFetching: false,
    isError: false,
    loadMore: vi.fn(),
    retry: vi.fn(),
    ...overrides,
  };
}

function makeIssue(id: string, status: IssueStatus = "todo", position = 1): Issue {
  return {
    id,
    identifier: `MUL-${id}`,
    title: `Issue ${id}`,
    status,
    priority: "none",
    position,
    workspace_id: "ws-1",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  } as Issue;
}

describe("selectPlainAnimatedStatuses", () => {
  it("selects small non-paginated groups smallest-first within budget and keeps paginated/large groups virtualized", () => {
    const ids = (count: number, prefix: string) =>
      Array.from({ length: count }, (_, i) => `${prefix}-${i}`);

    const columns: Record<string, string[]> = {
      "status:backlog": ids(38, "b"),
      "status:todo": ids(38, "t"),
      "status:in_progress": ids(3, "p"),
      "status:in_review": ids(2, "r"),
      "status:blocked": ids(38, "bl"),
      "status:done": ids(LIST_VIRTUALIZE_THRESHOLD + 5, "d"),
      "status:cancelled": ids(10, "c"),
    };
    const pagination = {
      backlog: makePage({ total: 38, loaded: 38 }),
      todo: makePage({ total: 38, loaded: 38 }),
      in_progress: makePage({ total: 3, loaded: 3 }),
      in_review: makePage({ total: 2, loaded: 2 }),
      blocked: makePage({ total: 38, loaded: 38 }),
      done: makePage({ total: 45, loaded: 45 }),
      cancelled: makePage({ total: 100, loaded: 10, hasMore: true }),
    } as unknown as IssueStatusPagination;

    const statuses: IssueStatus[] = [
      "backlog",
      "todo",
      "in_progress",
      "in_review",
      "blocked",
      "done",
      "cancelled",
    ];
    const plain = selectPlainAnimatedStatuses(statuses, statuses, columns, pagination);

    // Smallest groups win budget first (2 + 3 + 38 + 38 + 38 = 119 <= 120).
    expect(plain.has("in_review")).toBe(true);
    expect(plain.has("in_progress")).toBe(true);
    expect(plain.has("backlog")).toBe(true);
    expect(plain.has("todo")).toBe(true);
    expect(plain.has("blocked")).toBe(true);
    // Large (>40) and paginated (hasMore) always stay virtualized.
    expect(plain.has("done")).toBe(false);
    expect(plain.has("cancelled")).toBe(false);
  });
});

describe("useListLiveMotion", () => {
  const basePagination = {
    todo: makePage({ total: 2, loaded: 2 }),
    in_progress: makePage({ total: 1, loaded: 1 }),
    awaiting_decision: makePage({ total: 0, loaded: 0 }),
  } as unknown as IssueStatusPagination;

  it("stays silent on mount, animates single live insert & cross-group move, and suppresses bursts, query changes, drags, and reduced motion", () => {
    const { result, rerender } = renderHook(
      (props: Parameters<typeof useListLiveMotion>[0]) => useListLiveMotion(props),
      {
        initialProps: {
          querySignature: "q1",
          isRefreshing: false,
          renderedStatuses: ["todo", "in_progress"] as IssueStatus[],
          expandedStatuses: ["todo", "in_progress"] as IssueStatus[],
          columns: { "status:todo": ["1", "2"], "status:in_progress": ["3"] } as Record<string, string[]>,
          statusPagination: basePagination,
          dragSuppress: false,
          reducedMotion: false,
        },
      },
    );

    // Initial mount: silent baseline.
    expect(result.current.allowExit).toBe(false);
    expect(result.current.enterRowKeys.size).toBe(0);
    expect(result.current.arrivalMarks.size).toBe(0);

    // Live single insert into `todo`.
    rerender({
      querySignature: "q1",
      isRefreshing: false,
      renderedStatuses: ["todo", "in_progress"],
      expandedStatuses: ["todo", "in_progress"],
      columns: { "status:todo": ["4", "1", "2"], "status:in_progress": ["3"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(true);
    expect(result.current.enterRowKeys.has(listRowMotionKey("todo", "4"))).toBe(true);
    expect(result.current.arrivalMarks.has(listRowMotionKey("todo", "4"))).toBe(true);

    // Compact 0->1 group appear: group animates as one unit, row gets arrival highlight without double height animation.
    rerender({
      querySignature: "q1",
      isRefreshing: false,
      renderedStatuses: ["todo", "awaiting_decision"],
      expandedStatuses: ["todo", "awaiting_decision"],
      columns: { "status:todo": ["4", "1", "2"], "status:awaiting_decision": ["3"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(true);
    expect(result.current.enterGroupKeys.has("awaiting_decision")).toBe(true);
    expect(result.current.enterRowKeys.has(listRowMotionKey("awaiting_decision", "3"))).toBe(false);
    expect(result.current.arrivalMarks.has(listRowMotionKey("awaiting_decision", "3"))).toBe(true);

    // Burst (> LIST_MOTION_BURST_LIMIT distinct issues): completely silent.
    const burstIds = Array.from({ length: LIST_MOTION_BURST_LIMIT + 1 }, (_, i) => `b-${i}`);
    rerender({
      querySignature: "q1",
      isRefreshing: false,
      renderedStatuses: ["todo", "awaiting_decision"],
      expandedStatuses: ["todo", "awaiting_decision"],
      columns: { "status:todo": ["4", "1", "2", ...burstIds], "status:awaiting_decision": ["3"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(false);
    expect(result.current.enterRowKeys.size).toBe(0);
    expect(result.current.arrivalMarks.size).toBe(0);

    // Query signature change (filter/search/sort) while placeholder is refreshing -> silent on BOTH commits.
    rerender({
      querySignature: "q2",
      isRefreshing: true,
      renderedStatuses: ["todo", "awaiting_decision"],
      expandedStatuses: ["todo", "awaiting_decision"],
      columns: { "status:todo": ["4", "1", "2", ...burstIds], "status:awaiting_decision": ["3"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(false);

    rerender({
      querySignature: "q2",
      isRefreshing: false,
      renderedStatuses: ["todo"],
      expandedStatuses: ["todo"],
      columns: { "status:todo": ["filtered-1"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(false);
    expect(result.current.enterRowKeys.size).toBe(0);
    expect(result.current.arrivalMarks.size).toBe(0);

    // Manual drag suppression stays silent, and the handoff commit right as
    // dragSuppress returns to false (e.g. drag cancel / revert) also stays silent.
    rerender({
      querySignature: "q2",
      isRefreshing: false,
      renderedStatuses: ["todo"],
      expandedStatuses: ["todo"],
      columns: { "status:todo": ["filtered-1", "dragged-2"] },
      statusPagination: basePagination,
      dragSuppress: true,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(false);
    expect(result.current.enterRowKeys.size).toBe(0);

    rerender({
      querySignature: "q2",
      isRefreshing: false,
      renderedStatuses: ["todo"],
      expandedStatuses: ["todo"],
      columns: { "status:todo": ["filtered-1"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(false);
    expect(result.current.enterEmptyStatuses.size).toBe(0);

    // Live 1->0 transition marks the status in `enterEmptyStatuses`.
    rerender({
      querySignature: "q2",
      isRefreshing: false,
      renderedStatuses: ["todo"],
      expandedStatuses: ["todo"],
      columns: { "status:todo": [] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.allowExit).toBe(true);
    expect(result.current.enterEmptyStatuses.has("todo")).toBe(true);

    // Reduced motion stays silent.
    rerender({
      querySignature: "q2",
      isRefreshing: false,
      renderedStatuses: ["todo"],
      expandedStatuses: ["todo"],
      columns: { "status:todo": ["filtered-1", "dragged-2", "reduced-3"] },
      statusPagination: basePagination,
      dragSuppress: false,
      reducedMotion: true,
    });
    expect(result.current.allowExit).toBe(false);
    expect(result.current.enterRowKeys.size).toBe(0);
    expect(result.current.arrivalMarks.size).toBe(0);
  });

  it("ignores pagination tail appends and manual group expand hydration", () => {
    const paginated = {
      todo: makePage({ total: 55, loaded: 2, hasMore: true }),
      done: makePage({ total: 2, loaded: 0 }),
    } as unknown as IssueStatusPagination;

    const { result, rerender } = renderHook(
      (props: Parameters<typeof useListLiveMotion>[0]) => useListLiveMotion(props),
      {
        initialProps: {
          querySignature: "q1",
          isRefreshing: false,
          renderedStatuses: ["todo", "done"] as IssueStatus[],
          expandedStatuses: ["todo"] as IssueStatus[],
          columns: { "status:todo": ["1", "2"], "status:done": [] } as Record<string, string[]>,
          statusPagination: paginated,
          dragSuppress: false,
          reducedMotion: false,
        },
      },
    );

    // Tail append from loadMore on paginated `todo` stays silent.
    rerender({
      querySignature: "q1",
      isRefreshing: false,
      renderedStatuses: ["todo", "done"],
      expandedStatuses: ["todo"],
      columns: { "status:todo": ["1", "2", "3", "4"], "status:done": [] },
      statusPagination: {
        ...paginated,
        todo: makePage({ total: 55, loaded: 4, hasMore: false }),
      } as unknown as IssueStatusPagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.arrivalMarks.size).toBe(0);

    // Manually expanding collapsed `done` while its rows fetch, then landing rows -> silent.
    rerender({
      querySignature: "q1",
      isRefreshing: false,
      renderedStatuses: ["todo", "done"],
      expandedStatuses: ["todo", "done"],
      columns: { "status:todo": ["1", "2", "3", "4"], "status:done": [] },
      statusPagination: {
        ...paginated,
        done: makePage({ total: 2, loaded: 0, isFetching: true }),
      } as unknown as IssueStatusPagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    rerender({
      querySignature: "q1",
      isRefreshing: false,
      renderedStatuses: ["todo", "done"],
      expandedStatuses: ["todo", "done"],
      columns: { "status:todo": ["1", "2", "3", "4"], "status:done": ["d1", "d2"] },
      statusPagination: {
        ...paginated,
        done: makePage({ total: 2, loaded: 2, isFetching: false }),
      } as unknown as IssueStatusPagination,
      dragSuppress: false,
      reducedMotion: false,
    });
    expect(result.current.arrivalMarks.size).toBe(0);
    expect(result.current.enterRowKeys.size).toBe(0);
  });
});

describe("ListView live motion integration", () => {
  const originalAnimate = HTMLElement.prototype.animate;

  beforeEach(() => {
    reducedMotionMock.value = false;
    mockViewState.listCollapsedStatuses = [];
  });

  afterEach(() => {
    cleanup();
    HTMLElement.prototype.animate = originalAnimate;
  });

  function renderList(
    issues: Issue[],
    visibleStatuses: IssueStatus[],
    pagination: IssueStatusPagination,
    querySignature = "q1",
    isRefreshing = false,
  ) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
    qc.setQueryData(issueStatusKeys.list("ws-1"), { statuses: [] });
    const ui = (
      nextIssues: Issue[],
      nextStatuses: IssueStatus[],
      nextPagination: IssueStatusPagination,
      nextQuerySignature: string,
      nextIsRefreshing: boolean,
    ) => (
      <QueryClientProvider client={qc}>
        <I18nProvider resources={TEST_RESOURCES} locale="en">
          <IssueContextMenuProvider>
            <ScrollRestorationProvider adapter={{ get: () => undefined }}>
              <ListView
                issues={nextIssues}
                visibleStatuses={nextStatuses}
                statusPagination={nextPagination}
                compact
                querySignature={nextQuerySignature}
                isRefreshing={nextIsRefreshing}
              />
            </ScrollRestorationProvider>
          </IssueContextMenuProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    const view = render(ui(issues, visibleStatuses, pagination, querySignature, isRefreshing));
    return {
      ...view,
      rerenderList: (
        nextIssues: Issue[],
        nextStatuses = visibleStatuses,
        nextPagination = pagination,
        nextQuerySignature = querySignature,
        nextIsRefreshing = false,
      ) =>
        view.rerender(
          ui(nextIssues, nextStatuses, nextPagination, nextQuerySignature, nextIsRefreshing),
        ),
    };
  }

  it("renders plain animated rows for small groups, triggers arrival highlight via WAAPI, and cleans up on finish", () => {
    let finishCallback: (() => void) | null = null;
    const animateSpy = vi.fn().mockImplementation(() => {
      const anim = {
        cancel: vi.fn(),
        set onfinish(cb: (() => void) | null) {
          finishCallback = cb;
        },
        get onfinish() {
          return finishCallback;
        },
      };
      return anim as unknown as Animation;
    });
    HTMLElement.prototype.animate = animateSpy;

    const i1 = makeIssue("1", "todo", 1);
    const i2 = makeIssue("2", "todo", 2);
    const pagination = {
      todo: makePage({ total: 1, loaded: 1 }),
    } as unknown as IssueStatusPagination;

    const { container, rerenderList } = renderList([i1], ["todo"], pagination);

    // Small group uses plain animated rows (no Virtuoso mock).
    expect(screen.queryByTestId("virtuoso-mock")).not.toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-arrival-highlight"]')).toBeNull();

    // Live insert adds `i2` -> plays WAAPI arrival highlight overlay.
    rerenderList([i2, i1], ["todo"], {
      todo: makePage({ total: 2, loaded: 2 }),
    } as unknown as IssueStatusPagination);

    expect(container.querySelector('[data-slot="issue-row-arrival-highlight"]')).toBeInTheDocument();
    expect(animateSpy).toHaveBeenCalledTimes(1);

    // On WAAPI finish, the overlay unmounts cleanly.
    act(() => {
      finishCallback?.();
    });
    expect(container.querySelector('[data-slot="issue-row-arrival-highlight"]')).toBeNull();
  });

  it("unmounts removed rows in the same commit with zero highlight under reduced motion", () => {
    reducedMotionMock.value = true;
    const animateSpy = vi.fn();
    HTMLElement.prototype.animate = animateSpy;

    const i1 = makeIssue("1", "todo", 1);
    const i2 = makeIssue("2", "todo", 2);
    const pagination = {
      todo: makePage({ total: 2, loaded: 2 }),
    } as unknown as IssueStatusPagination;

    const { container, rerenderList } = renderList([i1, i2], ["todo"], pagination);

    // No animated wrappers mounted under reduced motion.
    expect(container.querySelector('[data-slot="animated-list-row"]')).toBeNull();
    expect(container.querySelector('[data-slot="animated-status-group"]')).toBeNull();

    // Removing `i2` lands in the exact same commit; inserting `i3` plays no highlight.
    const i3 = makeIssue("3", "todo", 3);
    rerenderList([i1, i3], ["todo"], pagination);

    expect(screen.queryByText("Issue 2")).not.toBeInTheDocument();
    expect(screen.getByText("Issue 3")).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-arrival-highlight"]')).toBeNull();
    expect(animateSpy).not.toHaveBeenCalled();
  });

  // Every exit below is suppressed (no tween). AnimatePresence only registers an
  // exiting child after the child's own layout effects, so asking for removal
  // from one is ignored and leaves the row on screen, inert, for good.
  describe("rows leaving without an exit animation", () => {
    const page = (count: number) =>
      ({ todo: makePage({ total: count, loaded: count }) }) as unknown as IssueStatusPagination;
    const issues = (count: number) =>
      Array.from({ length: count }, (_, i) => makeIssue(String(i + 1), "todo", i + 1));

    beforeEach(() => {
      // Rows have a height and tweens never finish: a passing test proves the
      // row left without one.
      HTMLElement.prototype.animate = vi.fn(
        () => ({ cancel: vi.fn(), onfinish: null }) as unknown as Animation,
      );
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
        height: 36,
      } as DOMRect);
    });
    afterEach(() => {
      vi.restoreAllMocks();
    });

    it("drops an issue that left while the list was unmounted once the refetch lands", () => {
      const [i1, i2] = issues(2) as [Issue, Issue];
      // Reopened from cache: the moved issue is still there while refetching.
      const { container, rerenderList } = renderList([i1, i2], ["todo"], page(2), "q1", true);
      expect(screen.getByText("Issue 2")).toBeInTheDocument();

      rerenderList([i1], ["todo"], page(1));

      expect(screen.queryByText("Issue 2")).not.toBeInTheDocument();
      expect(container.querySelector("[data-exiting]")).toBeNull();
      expect(screen.getByText("Issue 1")).toBeInTheDocument();
    });

    it("drops every row of a bulk change", () => {
      const all = issues(LIST_MOTION_BURST_LIMIT + 2);
      const { container, rerenderList } = renderList(all, ["todo"], page(all.length));

      rerenderList([all[0]!], ["todo"], page(1));

      expect(container.querySelectorAll('[data-slot="animated-list-row"]')).toHaveLength(1);
      expect(container.querySelector("[data-exiting]")).toBeNull();
    });

    it("drops a status group that emptied while the list was unmounted", () => {
      const { container, rerenderList } = renderList(issues(1), ["todo"], page(1), "q1", true);

      rerenderList([], ["todo"], page(0));

      expect(container.querySelector('[data-slot="animated-status-group"]')).toBeNull();
    });
  });

  it("does not flash the empty-status placeholder while a nonzero group is fetching its rows", () => {
    const pagination = {
      todo: makePage({ total: 1, loaded: 0, isFetching: true }),
    } as unknown as IssueStatusPagination;

    renderList([], ["todo"], pagination);
    expect(screen.queryByText(enIssues.list.empty_status)).not.toBeInTheDocument();
  });
});
