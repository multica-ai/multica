/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type {
  Issue,
  IssueStatus,
  IssueStatusCategory,
  IssueTableQuerySpec,
  IssueTableRowsRequest,
} from "@multica/core/types";
import { useIssueStatusBranches } from "./use-issue-status-branches";

function makeIssue(id: string): Issue {
  return {
    id,
    workspace_id: "ws-1",
    number: id === "issue-1" ? 1 : 2,
    identifier: id === "issue-1" ? "MUL-1" : "MUL-2",
    title: id,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: null,
    position: id === "issue-1" ? 1 : 2,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

const query: IssueTableQuerySpec = {
  scope: { kind: "workspace" },
  filters: { include_sub_issues: true },
  sort: { field: "position", direction: "asc" },
};

function wrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>
        {children}
      </QueryClientProvider>
    );
  };
}

describe("useIssueStatusBranches", () => {
  afterEach(() => cleanup());

  it("uses one cursor chain per active status and exact facet totals", async () => {
    const first = makeIssue("issue-1");
    const second = makeIssue("issue-2");
    const listIssueTableRows = vi.fn(
      async (request: IssueTableRowsRequest) => {
        const continuation = request.page?.cursor === "cursor-2";
        const issue = continuation ? second : first;
        return {
          query_fingerprint: "test",
          group_key: request.group_key,
          parent_id: null,
          total: 0,
          rows: [{ issue, direct_child_count: 0 }],
          branch_total: 1,
          next_cursor: continuation ? null : "cursor-2",
        };
      },
    );
    setApiInstance({
      listIssueTableRows,
      // The hook pages by category, so it reads the catalog. Empty is the real
      // shape for a workspace with no custom statuses. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    } as unknown as ApiClient);
    // Mirror the production client (createQueryClient): row pages stay fresh
    // until explicitly invalidated, so re-expanding a collapsed section reuses
    // settled cursor pages instead of refetching them on observer reattach.
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const { result, rerender } = renderHook(
      ({ statuses }: { statuses: IssueStatus[] }) =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query,
          statuses,
          facets: {
            query_fingerprint: "test",
            total: 2,
            facets: [
              {
                kind: "status",
                values: [{ key: "todo", count: 2 }],
              },
            ],
          },
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      {
        initialProps: { statuses: ["todo"] },
        wrapper: wrapper(queryClient),
      },
    );

    await waitFor(() =>
      expect(result.current.issues.map((issue) => issue.id)).toEqual([
        "issue-1",
      ]),
    );
    expect(result.current.pagination.todo.total).toBe(2);
    expect(result.current.pagination.todo.hasMore).toBe(true);
    expect(result.current.total).toBe(2);
    expect(result.current.isTotalKnown).toBe(true);

    act(() => result.current.pagination.todo.loadMore());
    await waitFor(() =>
      expect(result.current.issues.map((issue) => issue.id)).toEqual([
        "issue-1",
        "issue-2",
      ]),
    );
    expect(listIssueTableRows).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({
        group_key: "status:todo",
        page: { limit: 50, cursor: "cursor-2" },
      }),
    );

    // Collapsing a List section removes its active observers. Re-expanding
    // reuses the settled cursor pages instead of restarting another chain.
    rerender({ statuses: [] });
    expect(result.current.issues).toEqual([]);
    rerender({ statuses: ["todo"] });
    await waitFor(() => expect(result.current.issues).toHaveLength(2));
    expect(listIssueTableRows).toHaveBeenCalledTimes(2);

    queryClient.clear();
  });

  it("relocates a live-patched status change atomically without vanishing or blinking across staggered refetches", async () => {
    const todoIssue = { ...makeIssue("issue-1"), status: "todo" as IssueStatus, position: 1 };
    const existingInProgress = {
      ...makeIssue("issue-2"),
      status: "in_progress" as IssueStatus,
      position: 2,
    };

    let serverTodoRows = [{ issue: todoIssue, direct_child_count: 0 }];
    let serverInProgressRows = [{ issue: existingInProgress, direct_child_count: 0 }];
    let resolveInProgressRefetch: (() => void) | null = null;
    let holdInProgressRefetch = false;

    const listIssueTableRows = vi.fn(async (request: IssueTableRowsRequest) => {
      if (request.group_key === "status:in_progress" && holdInProgressRefetch) {
        await new Promise<void>((resolve) => {
          resolveInProgressRefetch = resolve;
        });
      }
      const rows =
        request.group_key === "status:todo"
          ? serverTodoRows
          : request.group_key === "status:in_progress"
            ? serverInProgressRows
            : [];
      return {
        query_fingerprint: "test",
        group_key: request.group_key,
        parent_id: null,
        total: rows.length,
        rows,
        branch_total: rows.length,
        next_cursor: null,
      };
    });
    setApiInstance({
      listIssueTableRows,
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    } as unknown as ApiClient);

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const initialFacets = {
      query_fingerprint: "test",
      total: 2,
      facets: [
        {
          kind: "status" as const,
          values: [
            { key: "todo", count: 1 },
            { key: "in_progress", count: 1 },
          ],
        },
      ],
    };

    const { result, rerender } = renderHook(
      ({ facets, facetsUpdatedAt }: { facets: typeof initialFacets; facetsUpdatedAt: number }) =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query,
          statuses: ["todo", "in_progress"],
          facets,
          facetsUpdatedAt,
          facetsPending: false,
          facetsFetching: false,
          relocateLiveStatusPatches: true,
          enabled: true,
        }),
      {
        initialProps: { facets: initialFacets, facetsUpdatedAt: 100 },
        wrapper: wrapper(queryClient),
      },
    );

    await waitFor(() => expect(result.current.issues).toHaveLength(2));
    expect(result.current.pagination.todo.total).toBe(1);
    expect(result.current.pagination.in_progress.total).toBe(1);

    // Simulate WS `issue:updated` / optimistic `applyIssueChange` patching `todo`
    // branch cache in place before coalesced refetch runs.
    const movedIssue = { ...todoIssue, status: "in_progress" as IssueStatus };
    const todoEntry = queryClient
      .getQueryCache()
      .findAll()
      .find((q) => JSON.stringify(q.queryKey).includes("status:todo"));
    expect(todoEntry).toBeDefined();

    act(() => {
      queryClient.setQueryData(todoEntry!.queryKey, {
        query_fingerprint: "test",
        group_key: "status:todo",
        parent_id: null,
        total: 1,
        rows: [{ issue: movedIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    // Immediately relocated into `in_progress` with atomic counts (0 and 2).
    await waitFor(() => {
      expect(result.current.pagination.todo.total).toBe(0);
      expect(result.current.pagination.todo.loaded).toBe(0);
      expect(result.current.pagination.in_progress.total).toBe(2);
      expect(result.current.pagination.in_progress.loaded).toBe(2);
      expect(
        result.current.issues
          .filter((i) => i.status === "in_progress")
          .map((i) => i.id),
      ).toEqual(["issue-1", "issue-2"]);
    });

    // Now simulate staggered refetch: `status:todo` returns empty BEFORE
    // `status:in_progress` finishes refetching. The relocated issue must NOT
    // blink out of `in_progress`.
    serverTodoRows = [];
    serverInProgressRows = [
      { issue: movedIssue, direct_child_count: 0 },
      { issue: existingInProgress, direct_child_count: 0 },
    ];
    holdInProgressRefetch = true;
    await act(async () => {
      void queryClient.invalidateQueries({ queryKey: todoEntry!.queryKey });
    });
    await waitFor(() => expect(listIssueTableRows).toHaveBeenCalledTimes(3));
    expect(result.current.pagination.in_progress.loaded).toBe(2);
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);

    // Now facets and `status:in_progress` settle cleanly without duplicates.
    const inProgressEntry = queryClient
      .getQueryCache()
      .findAll()
      .find((q) => JSON.stringify(q.queryKey).includes("status:in_progress"));
    act(() => {
      void queryClient.invalidateQueries({ queryKey: inProgressEntry!.queryKey });
      rerender({
        facets: {
          query_fingerprint: "test",
          total: 2,
          facets: [
            {
              kind: "status" as const,
              values: [{ key: "in_progress", count: 2 }],
            },
          ],
        },
        facetsUpdatedAt: 200,
      });
    });
    await act(async () => {
      resolveInProgressRefetch?.();
    });
    await waitFor(() => {
      expect(result.current.pagination.todo.total).toBe(0);
      expect(result.current.pagination.in_progress.total).toBe(2);
      expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);
    });

    queryClient.clear();
  });

  it("evicts a relocated bridge entry on rollback and respects status filters and collapsed destinations", async () => {
    const todoIssue = { ...makeIssue("issue-1"), status: "todo" as IssueStatus, position: 1 };
    setApiInstance({
      listIssueTableRows: async (request: IssueTableRowsRequest) => ({
        query_fingerprint: "test",
        group_key: request.group_key,
        parent_id: null,
        total: request.group_key === "status:todo" ? 1 : 0,
        rows:
          request.group_key === "status:todo"
            ? [{ issue: todoIssue, direct_child_count: 0 }]
            : [],
        branch_total: request.group_key === "status:todo" ? 1 : 0,
        next_cursor: null,
      }),
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    } as unknown as ApiClient);

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const initialFacets = {
      query_fingerprint: "test",
      total: 1,
      facets: [
        {
          kind: "status" as const,
          values: [
            { key: "todo", count: 1 },
            { key: "done", count: 2 },
          ],
        },
      ],
    };

    // `done` is collapsed (absent from `statuses`), so moving `todo -> done`
    // must still decrement `todo.total` and increment `done.total` without
    // mounting rows in collapsed `done`.
    const { result } = renderHook(
      () =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query,
          statuses: ["todo"],
          facets: initialFacets,
          facetsUpdatedAt: 100,
          facetsPending: false,
          facetsFetching: false,
          relocateLiveStatusPatches: true,
          enabled: true,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.issues).toHaveLength(1));
    const todoEntry = queryClient
      .getQueryCache()
      .findAll()
      .find((q) => JSON.stringify(q.queryKey).includes("status:todo"))!;

    act(() => {
      queryClient.setQueryData(todoEntry.queryKey, {
        query_fingerprint: "test",
        group_key: "status:todo",
        parent_id: null,
        total: 1,
        rows: [{ issue: { ...todoIssue, status: "done" }, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await waitFor(() => {
      expect(result.current.issues).toHaveLength(0);
      expect(result.current.pagination.todo.total).toBe(0);
      expect(result.current.pagination.done.total).toBe(3);
    });

    // Rollback restores the original status -> bridge evicts cleanly.
    act(() => {
      queryClient.setQueryData(todoEntry.queryKey, {
        query_fingerprint: "test",
        group_key: "status:todo",
        parent_id: null,
        total: 1,
        rows: [{ issue: todoIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await waitFor(() => {
      expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1"]);
      expect(result.current.pagination.todo.total).toBe(1);
      expect(result.current.pagination.done.total).toBe(2);
    });

    queryClient.clear();
  });

  it("keeps relocated rows across concurrent destination setQueryData patches and preserves count deltas when both branches refetch before facets", async () => {
    const todoIssue = { ...makeIssue("issue-1"), status: "todo" as IssueStatus, position: 1 };
    const inProgressIssue = {
      ...makeIssue("issue-2"),
      status: "in_progress" as IssueStatus,
      title: "Original title",
      position: 2,
    };

    let serverTodoRows = [{ issue: todoIssue, direct_child_count: 0 }];
    let serverInProgressRows = [{ issue: inProgressIssue, direct_child_count: 0 }];

    const listIssueTableRows = vi.fn(async (request: IssueTableRowsRequest) => {
      const rows =
        request.group_key === "status:todo"
          ? serverTodoRows
          : request.group_key === "status:in_progress"
            ? serverInProgressRows
            : [];
      return {
        query_fingerprint: "test",
        group_key: request.group_key,
        parent_id: null,
        total: rows.length,
        rows,
        branch_total: rows.length,
        next_cursor: null,
      };
    });
    setApiInstance({
      listIssueTableRows,
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    } as unknown as ApiClient);

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const initialFacets = {
      query_fingerprint: "test",
      total: 2,
      facets: [
        {
          kind: "status" as const,
          values: [
            { key: "todo", count: 1 },
            { key: "in_progress", count: 1 },
          ],
        },
      ],
    };

    const { result, rerender } = renderHook(
      ({ facets, facetsUpdatedAt }: { facets: typeof initialFacets; facetsUpdatedAt: number }) =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query,
          statuses: ["todo", "in_progress"],
          facets,
          facetsUpdatedAt,
          facetsPending: false,
          facetsFetching: false,
          relocateLiveStatusPatches: true,
          enabled: true,
        }),
      {
        initialProps: { facets: initialFacets, facetsUpdatedAt: 100 },
        wrapper: wrapper(queryClient),
      },
    );

    await waitFor(() => expect(result.current.issues).toHaveLength(2));

    const todoEntry = queryClient
      .getQueryCache()
      .findAll()
      .find((q) => JSON.stringify(q.queryKey).includes("status:todo"))!;
    const inProgressEntry = queryClient
      .getQueryCache()
      .findAll()
      .find((q) => JSON.stringify(q.queryKey).includes("status:in_progress"))!;

    // 1. Live patch moves issue-1 from todo -> in_progress.
    const movedIssue = { ...todoIssue, status: "in_progress" as IssueStatus };
    act(() => {
      queryClient.setQueryData(todoEntry.queryKey, {
        query_fingerprint: "test",
        group_key: "status:todo",
        parent_id: null,
        total: 1,
        rows: [{ issue: movedIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await waitFor(() => {
      expect(result.current.pagination.todo.total).toBe(0);
      expect(result.current.pagination.in_progress.total).toBe(2);
      expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);
    });

    // 2. Concurrent edit to ANOTHER issue's title in `in_progress` before
    //    server refetch: `setQueryData` bumps `dataUpdatedAt` with `manual: true`,
    //    which must NOT evict the relocated issue.
    const renamedInProgress = { ...inProgressIssue, title: "Renamed concurrently" };
    act(() => {
      queryClient.setQueryData(inProgressEntry.queryKey, {
        query_fingerprint: "test",
        group_key: "status:in_progress",
        parent_id: null,
        total: 1,
        rows: [{ issue: renamedInProgress, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await waitFor(() => {
      expect(result.current.issues.find((i) => i.id === "issue-2")?.title).toBe(
        "Renamed concurrently",
      );
    });
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);
    expect(result.current.pagination.todo.total).toBe(0);
    expect(result.current.pagination.in_progress.total).toBe(2);

    // 3. Both branch row queries refetch from the server BEFORE facets return:
    //    row placement settles natively (0/2) while count deltas MUST stay
    //    active (0/2, never reverting to pre-patch 1/1).
    serverTodoRows = [];
    serverInProgressRows = [
      { issue: movedIssue, direct_child_count: 0 },
      { issue: renamedInProgress, direct_child_count: 0 },
    ];
    await act(async () => {
      await queryClient.refetchQueries({ queryKey: todoEntry.queryKey });
      await queryClient.refetchQueries({ queryKey: inProgressEntry.queryKey });
    });

    expect(result.current.pagination.todo.loaded).toBe(0);
    expect(result.current.pagination.in_progress.loaded).toBe(2);
    expect(result.current.pagination.todo.total).toBe(0);
    expect(result.current.pagination.in_progress.total).toBe(2);
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);

    // 4. Facets finally settle -> bridge evicts cleanly with no double-count.
    rerender({
      facets: {
        query_fingerprint: "test",
        total: 2,
        facets: [
          {
            kind: "status" as const,
            values: [{ key: "in_progress", count: 2 }],
          },
        ],
      },
      facetsUpdatedAt: 200,
    });

    expect(result.current.pagination.todo.total).toBe(0);
    expect(result.current.pagination.in_progress.total).toBe(2);
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);

    queryClient.clear();
  });

  it("does not relocate or adjust facet counts when relocateLiveStatusPatches is false (Board mode)", async () => {
    const todoIssue = { ...makeIssue("issue-1"), status: "todo" as IssueStatus, position: 1 };
    const inProgressIssue = {
      ...makeIssue("issue-2"),
      status: "in_progress" as IssueStatus,
      position: 2,
    };
    setApiInstance({
      listIssueTableRows: async (request: IssueTableRowsRequest) => ({
        query_fingerprint: "test",
        group_key: request.group_key,
        parent_id: null,
        total: 1,
        rows:
          request.group_key === "status:todo"
            ? [{ issue: todoIssue, direct_child_count: 0 }]
            : request.group_key === "status:in_progress"
              ? [{ issue: inProgressIssue, direct_child_count: 0 }]
              : [],
        branch_total: 1,
        next_cursor: null,
      }),
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    } as unknown as ApiClient);

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const { result } = renderHook(
      () =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query,
          statuses: ["todo", "in_progress"],
          facets: {
            query_fingerprint: "test",
            total: 2,
            facets: [
              {
                kind: "status" as const,
                values: [
                  { key: "todo", count: 1 },
                  { key: "in_progress", count: 1 },
                ],
              },
            ],
          },
          facetsUpdatedAt: 100,
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      { wrapper: wrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.issues).toHaveLength(2));
    const todoEntry = queryClient
      .getQueryCache()
      .findAll()
      .find((q) => JSON.stringify(q.queryKey).includes("status:todo"))!;

    act(() => {
      queryClient.setQueryData(todoEntry.queryKey, {
        query_fingerprint: "test",
        group_key: "status:todo",
        parent_id: null,
        total: 1,
        rows: [{ issue: { ...todoIssue, status: "in_progress" }, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await waitFor(() => expect(result.current.issues.map((i) => i.id)).toEqual(["issue-2"]));
    expect(result.current.pagination.todo.total).toBe(1);
    expect(result.current.pagination.in_progress.total).toBe(1);

    queryClient.clear();
  });

  // MUL-11745: expanding a collapsed group (or unhiding a status column) adds
  // a cold status branch after initial settle. Surface-level `isLoading` must
  // stay false so the list/board stays mounted while that single branch loads.
  it("keeps surface isLoading false when a new status branch starts loading after initial settle", async () => {
    const todoIssue = makeIssue("issue-1");
    const doneIssue: Issue = { ...makeIssue("issue-2"), status: "done" };
    let resolveDone!: (response: {
      query_fingerprint: string;
      group_key: string | null;
      parent_id: null;
      total: number;
      rows: Array<{ issue: Issue; direct_child_count: number }>;
      branch_total: number;
      next_cursor: null;
    }) => void;

    const listIssueTableRows = vi.fn((request: IssueTableRowsRequest) => {
      if (request.group_key === "status:done") {
        return new Promise<Awaited<ReturnType<ApiClient["listIssueTableRows"]>>>((resolve) => {
          resolveDone = resolve;
        });
      }
      return Promise.resolve({
        query_fingerprint: "test",
        group_key: request.group_key ?? null,
        parent_id: null,
        total: 1,
        rows: [{ issue: todoIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    setApiInstance({
      listIssueTableRows,
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    } as unknown as ApiClient);

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const { result, rerender } = renderHook(
      ({ statuses, scopeQuery }: { statuses: IssueStatus[]; scopeQuery: IssueTableQuerySpec }) =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query: scopeQuery,
          statuses,
          facets: {
            query_fingerprint: "test",
            total: 2,
            facets: [
              {
                kind: "status",
                values: [
                  { key: "todo", count: 1 },
                  { key: "done", count: 1 },
                ],
              },
            ],
          },
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      {
        initialProps: { statuses: ["todo"] as IssueStatus[], scopeQuery: query },
        wrapper: wrapper(queryClient),
      },
    );

    // Cold initial load is loading until the initial open branch settles.
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1"]);

    // Expanding collapsed `done` starts a cold head query for `status:done`.
    // Surface `isLoading` stays false while `pagination.done.isLoading` is true.
    rerender({ statuses: ["todo", "done"], scopeQuery: query });
    expect(result.current.isLoading).toBe(false);
    expect(result.current.isRefreshing).toBe(true);
    expect(result.current.pagination.done.isLoading).toBe(true);
    expect(result.current.pagination.done.total).toBe(1);
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1"]);

    await act(async () => {
      resolveDone({
        query_fingerprint: "test",
        group_key: "status:done",
        parent_id: null,
        total: 1,
        rows: [{ issue: doneIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await waitFor(() => expect(result.current.pagination.done.isLoading).toBe(false));
    expect(result.current.isLoading).toBe(false);
    expect(result.current.isRefreshing).toBe(false);
    expect(result.current.issues.map((i) => i.id)).toEqual(["issue-1", "issue-2"]);

    // Switching to a different scope resets initial-settle tracking.
    const nextProjectQuery: IssueTableQuerySpec = {
      ...query,
      scope: { kind: "project", project_id: "proj-2" },
    };
    rerender({ statuses: ["done"], scopeQuery: nextProjectQuery });
    expect(result.current.isLoading).toBe(true);

    queryClient.clear();
  });
});

describe("useIssueStatusBranches — exact status columns", () => {
  const QA_ENTRY = {
    id: "s-qa",
    workspace_id: "ws-1",
    key: "qa",
    name: "QA",
    description: "",
    category: "in_review" as unknown as IssueStatusCategory,
    color: "#ff0000",
    is_system: false,
    position: 1,
    archived_at: null,
    created_at: "",
    updated_at: "",
  };
  const CAT_QUERY: IssueTableQuerySpec = {
    scope: { kind: "workspace" },
    filters: {},
    sort: { field: "position", direction: "asc" },
  };
  const makeCatIssue = (id: string, status: string, category: IssueStatusCategory): Issue => ({
    ...makeIssue(id),
    status,
    status_category: category,
  } as Issue);

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("pages custom statuses separately and rejects stale rows from a sibling status", async () => {
    const requests: IssueTableRowsRequest[] = [];
    const listIssueTableRows = vi.fn(async (request: IssueTableRowsRequest) => {
      requests.push(request);
      const rows =
        request.group_key === "status:qa"
          ? [
              { issue: makeCatIssue("qa-1", "qa", "started"), direct_child_count: 0 },
              { issue: makeCatIssue("std-1", "in_review", "started"), direct_child_count: 0 },
            ]
          : request.group_key === "status:in_review"
            ? [{ issue: makeCatIssue("std-1", "in_review", "started"), direct_child_count: 0 }]
            : [];
      return {
        query_fingerprint: "test",
        group_key: request.group_key ?? null,
        parent_id: null,
        total: rows.length,
        rows,
        branch_total: rows.length,
        next_cursor: null,
      };
    });
    setApiInstance({
      listIssueTableRows,
      listIssueStatuses: async () => ({ statuses: [QA_ENTRY], categories: [], total: 1 }),
    } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const { result } = renderHook(
      () =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query: CAT_QUERY,
          statuses: ["qa", "in_review"],
          facets: undefined,
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      { wrapper: wrapper(qc) },
    );

    await waitFor(() => expect(result.current.issues.length).toBe(2));
    expect(requests[0]?.group).toEqual({ kind: "status" });
    expect(requests[0]?.group_key).toBe("status:qa");
    expect(requests.at(-1)?.group).toEqual({ kind: "status" });
    expect(requests.map((r) => r.group_key)).toContain("status:in_review");
    expect(result.current.issues.map((i) => i.id).sort()).toEqual(["qa-1", "std-1"]);
  });

  it("keeps independent facet totals for statuses in the same category", async () => {
    setApiInstance({
      listIssueTableRows: async (request: IssueTableRowsRequest) => ({
        query_fingerprint: "test",
        group_key: request.group_key ?? null,
        parent_id: null,
        total: 0,
        rows: [],
        branch_total: 0,
        next_cursor: null,
      }),
      listIssueStatuses: async () => ({ statuses: [QA_ENTRY], categories: [], total: 1 }),
    } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const { result } = renderHook(
      () =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query: CAT_QUERY,
          statuses: ["qa", "in_review"],
          facets: {
            query_fingerprint: "test",
            total: 5,
            facets: [{ kind: "status", values: [{ key: "in_review", count: 2 }, { key: "qa", count: 3 }] }],
          },
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      { wrapper: wrapper(qc) },
    );

    await waitFor(() => expect(result.current.pagination.qa?.total).toBe(3));
    expect(result.current.pagination.in_review?.total).toBe(2);
  });

  it("counts only the selected statuses while a status filter is active", async () => {
    setApiInstance({
      listIssueTableRows: async (request: IssueTableRowsRequest) => ({
        query_fingerprint: "test",
        group_key: request.group_key ?? null,
        parent_id: null,
        total: 0,
        rows: [],
        branch_total: 0,
        next_cursor: null,
      }),
      listIssueStatuses: async () => ({ statuses: [QA_ENTRY], categories: [], total: 1 }),
    } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const { result } = renderHook(
      () =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query: { ...CAT_QUERY, filters: { statuses: ["qa"] } },
          statuses: ["qa", "in_review"],
          facets: {
            query_fingerprint: "test",
            total: 5,
            facets: [{ kind: "status", values: [{ key: "in_review", count: 2 }, { key: "qa", count: 3 }] }],
          },
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      { wrapper: wrapper(qc) },
    );

    await waitFor(() => expect(result.current.pagination.qa?.total).toBe(3));
  });

  it("uses exact status grouping without custom statuses", async () => {
    const requests: IssueTableRowsRequest[] = [];
    const listIssueStatuses = vi.fn(async () => ({
      statuses: [{ ...QA_ENTRY, id: "s-in-review", key: "in_review", name: "In Review", is_system: true, position: 0 }],
      categories: [],
      total: 1,
    }));
    setApiInstance({
      listIssueTableRows: async (request: IssueTableRowsRequest) => {
        requests.push(request);
        return {
          query_fingerprint: "test",
          group_key: request.group_key ?? null,
          parent_id: null,
          total: 0,
          rows: [],
          branch_total: 0,
          next_cursor: null,
        };
      },
      listIssueStatuses,
    } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    renderHook(
      () =>
        useIssueStatusBranches({
          wsId: "ws-1",
          query: CAT_QUERY,
          statuses: ["in_review"],
          facets: undefined,
          facetsPending: false,
          facetsFetching: false,
          enabled: true,
        }),
      { wrapper: wrapper(qc) },
    );

    await waitFor(() => expect(listIssueStatuses).toHaveBeenCalled());
    await waitFor(() => expect(requests.length).toBeGreaterThan(0));
    for (const request of requests) {
      expect(request.group).toEqual({ kind: "status" });
      expect(request.group_key).toBe("status:in_review");
    }
  });
});
