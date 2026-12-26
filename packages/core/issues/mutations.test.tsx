/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ApiError, setApiInstance } from "../api";
import { EMPTY_COMMENT } from "../api/schemas";
import { configStore } from "../config";
import type { ApiClient } from "../api/client";
import { createQueryClient } from "../query-client";
import {
  useAnswerCommentQuestion,
  useBatchDeleteIssues,
  useBatchUpdateIssues,
  useCreateComment,
  useCreateCommentSubIssue,
  useCreateIssue,
  useDeleteComment,
  useDeleteIssue,
  useDismissCommentQuestion,
  useMoveStageSibling,
  useResolveComment,
  useToggleCommentReaction,
  useToggleIssueReaction,
  useUpdateComment,
  useUpdateIssue,
} from "./mutations";
import {
  issueDetailOptions,
  issueKeys,
  type IssueSortParam,
} from "./queries";
import {
  agentTaskSnapshotKeys,
  workspaceWorkingAgentsKeys,
} from "../agents/queries";
import { onIssueReactionAdded, onIssueUpdated, onIssueAuxiliaryRevision } from "./ws-updaters";
import { stableCommentKey, usePendingCommentsStore } from "./stores";
import { useStarPromptStore } from "../star-prompt";
import { inboxKeys, inboxListOptions, inboxUnreadSummaryOptions } from "../inbox/queries";
import {
  onInboxInvalidate,
  onInboxIssueStatusChanged,
} from "../inbox/ws-updaters";
import type {
  Comment,
  InboxItem,
  Issue,
  IssueReaction,
  ListIssuesCache,
  Reaction,
  TimelineEntry,
  UpdateIssueRequest,
} from "../types";

vi.mock("../hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

const WS_ID = "ws-1";

function makeIssue(idx: number, overrides: Partial<Issue> = {}): Issue {
  return {
    id: `issue-${idx}`,
    workspace_id: WS_ID,
    number: idx,
    identifier: `MUL-${idx}`,
    title: `Issue ${idx}`,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: null,
    position: idx,
    stage: null,
    start_date: null,
    due_date: null,
    labels: [],
    metadata: {},
  properties: {},
    created_at: "2025-01-01T00:00:00Z",
    updated_at: "2025-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeInboxItem(
  id: string,
  issueId: string,
  overrides: Partial<InboxItem> = {},
): InboxItem {
  return {
    id,
    workspace_id: WS_ID,
    recipient_type: "member",
    recipient_id: "user-1",
    actor_type: "member",
    actor_id: "user-2",
    type: "status_changed",
    severity: "info",
    issue_id: issueId,
    title: `Inbox ${id}`,
    body: null,
    issue_status: "todo",
    read: false,
    archived: false,
    created_at: "2025-01-01T00:00:00Z",
    details: null,
    ...overrides,
  };
}

function createWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("useMoveStageSibling", () => {
  it.each([false, true])("holds only sibling slots and rolls back unless superseded (remote change %s)", async (remote) => {
    const qc = new QueryClient();
    const key = issueKeys.children(WS_ID, "p");
    const original = [1, 2, 3].map((n) => makeIssue(n, { parent_issue_id: "p", stage: n === 2 ? null : 1 }));
    qc.setQueryData(key, original);
    let reject!: (err: Error) => void;
    const moveStageSibling = vi.fn(() => new Promise<void>((_, fail) => { reject = fail; }));
    setApiInstance({ moveStageSibling } as unknown as ApiClient);
    const { result, unmount } = renderHook(() => useMoveStageSibling("p"), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate({
      id: "issue-3", anchor: { before_id: "issue-1" }, order: ["issue-3", "issue-1"],
    }));
    await waitFor(() => expect(moveStageSibling).toHaveBeenCalledOnce());
    expect(qc.getQueryData(key)).toEqual([original[2], original[1], original[0]]);
    const newer = original.slice(1);
    if (remote) qc.setQueryData(key, newer);
    reject(new Error("stage changed"));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(qc.getQueryData(key)).toEqual(remote ? newer : original);
    expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
    unmount();
    qc.clear();
  });
});

describe("useCreateCommentSubIssue", () => {
  it("applies the normal issue-create cache coordination", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const listKey = issueKeys.list(WS_ID);
    qc.setQueryData<ListIssuesCache>(listKey, {
      byStatus: { unstarted: { issues: [], total: 0 } },
    });
    const child = makeIssue(2, { parent_issue_id: "issue-1" });
    const createCommentSubIssue = vi.fn().mockResolvedValue(child);
    setApiInstance({ createCommentSubIssue } as unknown as ApiClient);
    const { result } = renderHook(() => useCreateCommentSubIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({
        anchorCommentId: "comment-1",
        data: {
          mode: "manual",
          capture_token: "sha256:capture",
          issue: { title: "Child" },
        },
      });
    });

    expect(createCommentSubIssue).toHaveBeenCalledWith("comment-1", {
      mode: "manual",
      capture_token: "sha256:capture",
      issue: { title: "Child" },
    });
    expect(
      qc.getQueryData<ListIssuesCache>(listKey)?.byStatus.unstarted?.issues,
    ).toContainEqual(child);
    expect(qc.getQueryState(listKey)?.isInvalidated).toBe(true);
    qc.clear();
  });
});

describe("useUpdateIssue — optimistic move keeps every bucketed board in sync", () => {
  const sort: IssueSortParam = { sort_by: "position", sort_direction: undefined };
  const myScope = "assigned";
  const myFilter = { assignee_id: "user-1" };
  const projectScope = "project:p1";
  const projectFilter = { project_id: "p1" };
  const wsKey = issueKeys.listSorted(WS_ID, sort);
  const inboxKey = inboxKeys.list(WS_ID);
  // My-Issues AND the Project board both ride this myList cache; a move that
  // only patched the workspace cache snaps back on those boards.
  const myKey = issueKeys.myListSorted(WS_ID, myScope, myFilter, sort);
  const projectKey = issueKeys.myListSorted(WS_ID, projectScope, projectFilter, sort);

  let qc: QueryClient;
  let updateIssue: ReturnType<typeof vi.fn<(id: string, data: unknown) => Promise<Issue>>>;
  let moveIssue: ReturnType<typeof vi.fn<(id: string, data: unknown) => Promise<Issue>>>;

  function makeBucketed(): ListIssuesCache {
    return {
      byStatus: {
        unstarted: { issues: [makeIssue(1)], total: 1 },
        started: { issues: [], total: 0 },
      },
    };
  }

  function bucketIds(
    key: readonly unknown[],
    status: "unstarted" | "started",
  ): string[] {
    const c = qc.getQueryData<ListIssuesCache>(key);
    return (c?.byStatus[status]?.issues ?? []).map((i) => i.id);
  }

  function inboxStatus(issueId: string) {
    return qc
      .getQueryData<InboxItem[]>(inboxKey)
      ?.find((item) => item.issue_id === issueId)?.issue_status;
  }

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    updateIssue = vi.fn();
    moveIssue = vi.fn();
    setApiInstance({ updateIssue, moveIssue } as unknown as ApiClient);
    qc.setQueryData<ListIssuesCache>(wsKey, makeBucketed());
    qc.setQueryData<ListIssuesCache>(myKey, makeBucketed());
    qc.setQueryData<ListIssuesCache>(projectKey, makeBucketed());
    qc.setQueryData<InboxItem[]>(inboxKey, [
      makeInboxItem("inbox-1", "issue-1"),
      makeInboxItem("inbox-2", "issue-2"),
    ]);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("optimistically moves the card in both the workspace and myList caches", async () => {
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((r) => {
        resolve = r;
      }),
    );

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", status: "in_progress", position: 5 });
    });

    // Optimistic state — the regression: myList must move too, not just ws.
    for (const key of [wsKey, myKey, projectKey]) {
      expect(bucketIds(key, "unstarted")).toEqual([]);
      expect(bucketIds(key, "started")).toEqual(["issue-1"]);
    }

    await act(async () => {
      resolve(makeIssue(1, { status: "in_progress", position: 5 }));
    });

    // Authoritative settle keeps the card in place in both caches.
    for (const key of [wsKey, myKey, projectKey]) {
      expect(bucketIds(key, "started")).toEqual(["issue-1"]);
    }
  });

  it("does not couple a field update to the cached aggregate revision", async () => {
    qc.setQueryData(
      issueKeys.detail(WS_ID, "issue-1"),
      makeIssue(1, { revision: 6 }),
    );
    updateIssue.mockResolvedValue(makeIssue(1, { title: "Renamed", revision: 7 }));
    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ id: "issue-1", title: "Renamed" });
    });

    expect(updateIssue).toHaveBeenCalledWith("issue-1", {
      title: "Renamed",
    });
  });

  it("does not let an older successful response overwrite a newer WS revision", async () => {
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((done) => {
        resolve = done;
      }),
    );
    const detailKey = issueKeys.detail(WS_ID, "issue-1");
    qc.setQueryData<Issue>(detailKey, makeIssue(1, { revision: 1 }));
    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", title: "local" });
    });
    await waitFor(() => expect(updateIssue).toHaveBeenCalled());
    onIssueUpdated(
      qc,
      WS_ID,
      makeIssue(1, { title: "newer remote", revision: 3 }),
    );

    await act(async () => {
      resolve(makeIssue(1, { title: "older success", revision: 2 }));
    });

    expect(qc.getQueryData<Issue>(detailKey)).toMatchObject({
      title: "newer remote",
      revision: 3,
    });
  });

  it("keeps a full response admissible after a newer revision-only response", async () => {
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((done) => {
        resolve = done;
      }),
    );
    const detailKey = issueKeys.detail(WS_ID, "issue-1");
    qc.setQueryData<Issue>(detailKey, makeIssue(1, { title: "A", revision: 1 }));
    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", title: "local" });
    });
    await waitFor(() => expect(updateIssue).toHaveBeenCalled());
    onIssueAuxiliaryRevision(qc, WS_ID, "issue-1", 3);

    await act(async () => {
      resolve(makeIssue(1, { title: "B", revision: 2 }));
    });

    expect(qc.getQueryData<Issue>(detailKey)).toMatchObject({
      title: "B",
      revision: 2,
    });
    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
  });

  it("keeps the authoritative description base while a description update is pending", async () => {
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((r) => {
        resolve = r;
      }),
    );
    const detailKey = issueKeys.detail(WS_ID, "issue-1");
    qc.setQueryData<Issue>(detailKey, makeIssue(1, { description: "base" }));
    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({
        id: "issue-1",
        description: "local edit",
        description_base: "base",
      });
    });

    await waitFor(() => {
      expect(updateIssue).toHaveBeenCalledWith("issue-1", {
        description: "local edit",
        description_base: "base",
      });
    });
    const optimistic = qc.getQueryData<Issue & { description_base?: string }>(detailKey);
    expect(optimistic?.description).toBe("base");
    expect(optimistic).not.toHaveProperty("description_base");

    await act(async () => {
      resolve(makeIssue(1, { description: "local edit" }));
    });
    expect(qc.getQueryData<Issue>(detailKey)?.description).toBe("local edit");
  });

  it("uses server move intent while keeping provisional position optimistic-only", async () => {
    moveIssue.mockResolvedValue(
      makeIssue(1, { status: "in_progress", position: 15 }),
    );
    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({
        id: "issue-1",
        status: "in_progress",
        position: 12,
        move_intent: {
          before_id: "issue-0",
          after_id: "issue-2",
        },
      });
    });

    expect(moveIssue).toHaveBeenCalledWith("issue-1", {
      status: "in_progress",
      before_id: "issue-0",
      after_id: "issue-2",
    });
    expect(updateIssue).not.toHaveBeenCalled();
    expect(
      qc
        .getQueryData<ListIssuesCache>(wsKey)
        ?.byStatus.started?.issues[0]?.position,
    ).toBe(15);
  });

  it("optimistically patches the linked inbox row status and reconciles with the server response", async () => {
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((r) => {
        resolve = r;
      }),
    );

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", status: "in_progress" });
    });

    expect(inboxStatus("issue-1")).toBe("in_progress");
    expect(inboxStatus("issue-2")).toBe("todo");

    await act(async () => {
      resolve(makeIssue(1, { status: "done" }));
    });

    expect(inboxStatus("issue-1")).toBe("done");
    expect(inboxStatus("issue-2")).toBe("todo");
  });

  it("rolls both caches back when the request fails", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current
        .mutateAsync({ id: "issue-1", status: "in_progress", position: 5 })
        .catch(() => {});
    });

    for (const key of [wsKey, myKey, projectKey]) {
      expect(bucketIds(key, "unstarted")).toEqual(["issue-1"]);
      expect(bucketIds(key, "started")).toEqual([]);
    }
    const invalidatedKeys = invalidateSpy.mock.calls.map((c) => c[0]?.queryKey);
    expect(invalidatedKeys).toContainEqual(issueKeys.detail(WS_ID, "issue-1"));
    expect(invalidatedKeys).toContainEqual(issueKeys.list(WS_ID));
    expect(invalidatedKeys).toContainEqual(issueKeys.myAll(WS_ID));
    expect(invalidatedKeys).toContainEqual(issueKeys.flatAll(WS_ID));
    expect(invalidatedKeys).toContainEqual(issueKeys.tableAll(WS_ID));
  });

  it("rolls the linked inbox row status back when the request fails", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current
        .mutateAsync({ id: "issue-1", status: "in_progress" })
        .catch(() => {});
    });

    expect(inboxStatus("issue-1")).toBe("todo");
    expect(inboxStatus("issue-2")).toBe("todo");
  });

  it("does not invalidate the board list on settle (no refetch flicker)", async () => {
    updateIssue.mockResolvedValue(makeIssue(1, { status: "in_progress", position: 5 }));
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ id: "issue-1", status: "in_progress", position: 5 });
    });

    const invalidatedKeys = invalidateSpy.mock.calls.map((c) => c[0]?.queryKey);
    // The board list + myList are reconciled surgically, never refetched.
    expect(invalidatedKeys).not.toContainEqual(issueKeys.list(WS_ID));
    expect(invalidatedKeys).not.toContainEqual(issueKeys.myAll(WS_ID));
  });

  it("surgically removes the issue from the old project's list on a project move (no blanket myAll refetch)", async () => {
    // A project move makes the issue leave the old project's filtered list.
    // The membership-aware coordinator removes the card from that loaded list
    // in onMutate — deterministic, no WS echo or refetch needed — replacing
    // the old blanket "invalidate myAll on settle" safety net (MUL-3669 /
    // #4548). Lists whose filter the move cannot affect stay untouched.
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((r) => {
        resolve = r;
      }),
    );
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", project_id: "project-9" });
    });

    // Optimistic: gone from the old project's list immediately; the
    // workspace board and the assignee-filtered list keep the card.
    expect(bucketIds(projectKey, "unstarted")).toEqual([]);
    expect(bucketIds(wsKey, "unstarted")).toEqual(["issue-1"]);
    expect(bucketIds(myKey, "unstarted")).toEqual(["issue-1"]);

    await act(async () => {
      resolve(makeIssue(1, { project_id: "project-9" }));
    });

    expect(bucketIds(projectKey, "unstarted")).toEqual([]);
    const invalidatedKeys = invalidateSpy.mock.calls.map((c) => c[0]?.queryKey);
    expect(invalidatedKeys).not.toContainEqual(issueKeys.myAll(WS_ID));
  });

  it("rolls the membership removal back when a project move fails", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current
        .mutateAsync({ id: "issue-1", project_id: "project-9" })
        .catch(() => {});
    });

    expect(bucketIds(projectKey, "unstarted")).toEqual(["issue-1"]);
  });
});

describe("useUpdateIssue — detaching a sub-issue prunes the old parent's children cache", () => {
  const PARENT_ID = "parent-1";
  const childKey = issueKeys.children(WS_ID, PARENT_ID);

  let qc: QueryClient;
  let updateIssue: ReturnType<typeof vi.fn<(id: string, data: unknown) => Promise<Issue>>>;

  function childIds(): string[] {
    return (qc.getQueryData<Issue[]>(childKey) ?? []).map((c) => c.id);
  }

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    updateIssue = vi.fn();
    setApiInstance({ updateIssue } as unknown as ApiClient);
    // Seed the detail cache so onMutate resolves the old parent from the
    // freshest source, plus the parent's children list rendered by the
    // sub-issues section.
    const child = makeIssue(1, { parent_issue_id: PARENT_ID, stage: 2 });
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, child.id), child);
    qc.setQueryData<Issue[]>(childKey, [
      child,
      makeIssue(2, { parent_issue_id: PARENT_ID }),
    ]);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("optimistically removes the issue from the old parent's children array", async () => {
    let resolve!: (issue: Issue) => void;
    updateIssue.mockReturnValue(
      new Promise<Issue>((r) => {
        resolve = r;
      }),
    );

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", parent_issue_id: null, stage: null });
    });

    // Pruned immediately so the parent's sub-issues list drops it now, not
    // after the settle refetch; the sibling is untouched.
    expect(childIds()).toEqual(["issue-2"]);

    await act(async () => {
      resolve(makeIssue(1, { parent_issue_id: null, stage: null }));
    });
    expect(childIds()).not.toContain("issue-1");
  });

  it("restores the old parent's children when the request fails", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current
        .mutateAsync({ id: "issue-1", parent_issue_id: null, stage: null })
        .catch(() => {});
    });

    expect(childIds()).toEqual(["issue-1", "issue-2"]);
  });

  it("keeps the issue under its parent for a non-reparenting update", async () => {
    updateIssue.mockResolvedValue(
      makeIssue(1, { parent_issue_id: PARENT_ID, status: "done" }),
    );

    const { result } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ id: "issue-1", status: "done" });
    });

    // A status-only change patches in place — never prunes the relationship.
    expect(childIds()).toEqual(["issue-1", "issue-2"]);
  });
});

describe("useBatchUpdateIssues — optimistic patch covers filtered boards too", () => {
  const sort: IssueSortParam = { sort_by: "position", sort_direction: undefined };
  const myScope = "assigned";
  const myFilter = { assignee_id: "user-1" };
  const wsKey = issueKeys.listSorted(WS_ID, sort);
  const myKey = issueKeys.myListSorted(WS_ID, myScope, myFilter, sort);

  let qc: QueryClient;
  let batchUpdateIssues: ReturnType<
    typeof vi.fn<(ids: string[], updates: unknown) => Promise<{ updated: number }>>
  >;

  function makeBucketed(): ListIssuesCache {
    return {
      byStatus: {
        unstarted: { issues: [makeIssue(1)], total: 1 },
        started: { issues: [], total: 0 },
      },
    };
  }

  function bucketIds(key: readonly unknown[], status: "unstarted" | "started"): string[] {
    const c = qc.getQueryData<ListIssuesCache>(key);
    return (c?.byStatus[status]?.issues ?? []).map((i) => i.id);
  }

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    batchUpdateIssues = vi.fn();
    setApiInstance({ batchUpdateIssues } as unknown as ApiClient);
    qc.setQueryData<ListIssuesCache>(wsKey, makeBucketed());
    qc.setQueryData<ListIssuesCache>(myKey, makeBucketed());
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("optimistically patches BOTH the workspace and myList caches (not just ws)", async () => {
    let resolve!: (r: { updated: number }) => void;
    batchUpdateIssues.mockReturnValue(
      new Promise<{ updated: number }>((r) => {
        resolve = r;
      }),
    );

    const { result } = renderHook(() => useBatchUpdateIssues(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ ids: ["issue-1"], updates: { status: "in_progress" } });
    });

    // The regression Howard flagged: batch must move the card on the myList
    // board too, not only the workspace board. onMutate awaits cancelQueries,
    // so the optimistic patch lands a microtask later — wait for it.
    await waitFor(() => {
      for (const key of [wsKey, myKey]) {
        expect(bucketIds(key, "unstarted")).toEqual([]);
        expect(bucketIds(key, "started")).toEqual(["issue-1"]);
      }
    });

    await act(async () => {
      resolve({ updated: 1 });
    });

    for (const key of [wsKey, myKey]) {
      expect(bucketIds(key, "started")).toEqual(["issue-1"]);
    }
  });

  it("does not optimistically replace description merge bases", async () => {
    let resolve!: (r: { updated: number }) => void;
    batchUpdateIssues.mockReturnValue(
      new Promise<{ updated: number }>((r) => {
        resolve = r;
      }),
    );
    const detailKey = issueKeys.detail(WS_ID, "issue-1");
    qc.setQueryData<Issue>(
      detailKey,
      makeIssue(1, { description: "base with marker" }),
    );

    const { result } = renderHook(() => useBatchUpdateIssues(), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({
        ids: ["issue-1"],
        updates: {
          description: "local edit",
          description_base: "base with marker",
        },
      });
    });

    await waitFor(() => {
      expect(batchUpdateIssues).toHaveBeenCalledWith(["issue-1"], {
        description: "local edit",
        description_base: "base with marker",
      });
    });
    expect(qc.getQueryData<Issue>(detailKey)?.description).toBe(
      "base with marker",
    );

    await act(async () => {
      resolve({ updated: 1 });
    });
  });

  it("rolls back and refetches when the server skips some issues", async () => {
    batchUpdateIssues.mockResolvedValue({ updated: 0 });
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useBatchUpdateIssues(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ ids: ["issue-1"], updates: { status: "in_progress" } });
    });

    for (const key of [wsKey, myKey]) {
      expect(bucketIds(key, "unstarted")).toEqual(["issue-1"]);
      expect(bucketIds(key, "started")).toEqual([]);
    }
    const invalidatedKeys = invalidateSpy.mock.calls.map((c) => c[0]?.queryKey);
    expect(invalidatedKeys).toContainEqual(issueKeys.list(WS_ID));
    expect(invalidatedKeys).toContainEqual(issueKeys.detail(WS_ID, "issue-1"));
  });

  it("rolls both caches back when the request fails", async () => {
    batchUpdateIssues.mockRejectedValue(new Error("boom"));

    const { result } = renderHook(() => useBatchUpdateIssues(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current
        .mutateAsync({ ids: ["issue-1"], updates: { status: "in_progress" } })
        .catch(() => {});
    });

    for (const key of [wsKey, myKey]) {
      expect(bucketIds(key, "unstarted")).toEqual(["issue-1"]);
      expect(bucketIds(key, "started")).toEqual([]);
    }
  });

  it("does not invalidate the board list on settle (no refetch flicker)", async () => {
    batchUpdateIssues.mockResolvedValue({ updated: 1 });
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useBatchUpdateIssues(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ ids: ["issue-1"], updates: { status: "in_progress" } });
    });

    const invalidatedKeys = invalidateSpy.mock.calls.map((c) => c[0]?.queryKey);
    expect(invalidatedKeys).not.toContainEqual(issueKeys.list(WS_ID));
  });

  it("surgically removes moved issues from the old project's list (no blanket myAll refetch)", async () => {
    // Mirrors useUpdateIssue: a batch project move drops the cards from the
    // old project's loaded list via the membership-aware coordinator instead
    // of refetching every filtered list (MUL-3669 / #4548).
    const projectScope = "project:p1";
    const projectFilter = { project_id: "p1" };
    const projectKey = issueKeys.myListSorted(WS_ID, projectScope, projectFilter, sort);
    qc.setQueryData<ListIssuesCache>(projectKey, makeBucketed());
    batchUpdateIssues.mockResolvedValue({ updated: 1 });
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    const { result } = renderHook(() => useBatchUpdateIssues(), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({
        ids: ["issue-1"],
        updates: { project_id: "project-9" },
      });
    });

    expect(bucketIds(projectKey, "unstarted")).toEqual([]);
    // The assignee-filtered list is untouched by a project move.
    expect(bucketIds(myKey, "unstarted")).toEqual(["issue-1"]);
    const invalidatedKeys = invalidateSpy.mock.calls.map((c) => c[0]?.queryKey);
    expect(invalidatedKeys).not.toContainEqual(issueKeys.myAll(WS_ID));
  });
});

// MUL-7286: a status / priority write cancels the Inbox list's in-flight
// request so it cannot land on top of the optimistic patch. Whatever that
// request was carrying — here a new notification — must be re-read once the
// write settles, or the unread badge counts a row the list never shows. The
// cancel primitive itself is covered in inbox/ws-updaters.test.ts.
describe("deleting issues prunes the deleting client's Inbox list", () => {
  // Regression: an inbox loaded before the delete kept rows whose issue no
  // longer existed once the delete committed. The WS echo (`issue:deleted` →
  // `onInboxIssueDeleted`) is the backstop, not the plan — a proxied
  // deployment can drop the socket silently, and clicking a leftover row
  // routed to a 404. The delete mutations now prune the inbox caches
  // themselves, with no WS event involved in these tests.
  const kept = makeInboxItem("n1", "issue-3");
  const doomed = makeInboxItem("n2", "issue-1");
  const doomedArchived = makeInboxItem("n3", "issue-2", { archived: true });

  let qc: QueryClient;
  const unmounts: Array<() => void> = [];

  function renderDeleteHooks() {
    const hooks = renderHook(
      () => ({ single: useDeleteIssue(), batch: useBatchDeleteIssues() }),
      { wrapper: createWrapper(qc) },
    );
    unmounts.push(hooks.unmount);
    return hooks.result;
  }
  type DeleteHooks = ReturnType<typeof renderDeleteHooks>["current"];

  function seedInbox() {
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WS_ID), [kept, doomed]);
    qc.setQueryData<InboxItem[]>(inboxKeys.archived(WS_ID), [doomedArchived]);
  }

  function mockDeleteApi({
    fail = false,
    deleted = 2,
  }: { fail?: boolean; deleted?: number } = {}) {
    const settle = <T,>(value: T) =>
      fail ? Promise.reject(new Error("boom")) : Promise.resolve(value);
    setApiInstance({
      listInbox: () => Promise.resolve([kept]),
      deleteIssue: () => settle(undefined),
      batchDeleteIssues: () => settle({ deleted }),
    } as unknown as ApiClient);
  }

  beforeEach(() => {
    qc = createQueryClient();
  });

  afterEach(() => {
    unmounts.splice(0).forEach((unmount) => unmount());
    qc.clear();
  });

  it.each([
    {
      name: "useDeleteIssue",
      del: (hooks: DeleteHooks) => hooks.single.mutateAsync("issue-1"),
      // Only issue-1 went: the archived row for issue-2 survives it.
      archivedAfter: ["n3"],
    },
    {
      name: "useBatchDeleteIssues",
      del: (hooks: DeleteHooks) =>
        hooks.batch.mutateAsync(["issue-1", "issue-2"]),
      archivedAfter: [],
    },
  ])("$name removes the deleted issues' inbox rows without any WS event", async ({ del, archivedAfter }) => {
    mockDeleteApi();
    seedInbox();
    const hooks = renderDeleteHooks();

    await act(async () => {
      await del(hooks.current);
    });

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list(WS_ID))?.map((i) => i.id),
    ).toEqual(["n1"]);
    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.archived(WS_ID))?.map((i) => i.id),
    ).toEqual(archivedAfter);
  });

  it("useBatchDeleteIssues re-reads the whole inbox when the server skipped part of the batch", async () => {
    mockDeleteApi({ deleted: 1 });
    seedInbox();
    const hooks = renderDeleteHooks();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    await act(async () => {
      await hooks.current.batch.mutateAsync(["issue-1", "issue-2"]);
    });

    // Which rows survived is unknowable client-side (the server reports only
    // the count), so nothing is pruned by id — the lists and the unread
    // summary are simply re-read.
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.all(WS_ID) }),
    );
    expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() });
  });

  it("a failed delete leaves the inbox rows untouched", async () => {
    mockDeleteApi({ fail: true });
    seedInbox();
    const hooks = renderDeleteHooks();

    await act(async () => {
      await hooks.current.single.mutateAsync("issue-1").catch(() => {});
    });

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list(WS_ID))?.map((i) => i.id),
    ).toEqual(["n1", "n2"]);
    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.archived(WS_ID))?.map((i) => i.id),
    ).toEqual(["n3"]);
  });
});

describe("status / priority writes re-read an Inbox list they left behind", () => {
  const readItem = makeInboxItem("n1", "issue-1", {
    read: true,
    issue_priority: "none",
  });
  const notification = makeInboxItem("n2", "issue-2", {
    created_at: "2025-01-02T00:00:00Z",
  });
  const writes = [
    {
      name: "useUpdateIssue",
      write: (hooks: WriteHooks) =>
        hooks.single.mutateAsync({ id: "issue-1", priority: "high" }),
    },
    {
      name: "useBatchUpdateIssues",
      write: (hooks: WriteHooks) =>
        hooks.batch.mutateAsync({ ids: ["issue-1"], updates: { priority: "high" } }),
    },
  ];

  let qc: QueryClient;
  const unmounts: Array<() => void> = [];

  function renderWriteHooks() {
    const hooks = renderHook(
      () => ({ single: useUpdateIssue(), batch: useBatchUpdateIssues() }),
      { wrapper: createWrapper(qc) },
    );
    unmounts.push(hooks.unmount);
    return hooks.result;
  }
  type WriteHooks = ReturnType<typeof renderWriteHooks>["current"];

  function mountInbox() {
    const page = renderHook(() => useQuery(inboxListOptions(WS_ID)), {
      wrapper: createWrapper(qc),
    });
    unmounts.push(page.unmount);
    return page.result;
  }

  function mockApi(
    listInbox: () => Promise<InboxItem[]>,
    { fail = false }: { fail?: boolean } = {},
  ) {
    const settle = <T,>(value: T) =>
      fail ? Promise.reject(new Error("boom")) : Promise.resolve(value);
    setApiInstance({
      listInbox,
      updateIssue: () => settle(makeIssue(1, { priority: "high" })),
      batchUpdateIssues: () => settle({ updated: 1 }),
    } as unknown as ApiClient);
  }

  beforeEach(() => {
    qc = createQueryClient();
  });

  afterEach(() => {
    unmounts.splice(0).forEach((unmount) => unmount());
    qc.clear();
  });

  it.each(
    writes.flatMap((w) => [
      { ...w, issueEvent: false },
      { ...w, issueEvent: true },
    ]),
  )(
    "$name re-reads the request it interrupted (issue event meanwhile: $issueEvent)",
    async ({ write, issueEvent }) => {
      let release!: (items: InboxItem[]) => void;
      const listInbox = vi
        .fn<() => Promise<InboxItem[]>>()
        .mockResolvedValueOnce([readItem])
        .mockImplementationOnce(
          () => new Promise((resolve) => (release = resolve)),
        )
        .mockResolvedValue([notification, readItem]);
      mockApi(listInbox);
      const hooks = renderWriteHooks();
      const inbox = mountInbox();
      await waitFor(() => expect(inbox.current.data).toEqual([readItem]));

      // `inbox:new` while the Inbox is open; the list re-read is still out.
      act(() => {
        void onInboxInvalidate(qc, WS_ID);
      });
      await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(2));
      expect(qc.getQueryState(inboxKeys.list(WS_ID))?.fetchStatus).toBe("fetching");
      if (issueEvent) {
        // An `issue:updated` patching a listed row mid-request replaces the
        // snapshot TanStack reverts to on cancel with a non-invalidated state.
        onInboxIssueStatusChanged(qc, WS_ID, "issue-1", "in_progress");
      }

      await act(async () => {
        await write(hooks.current);
      });
      release([notification, readItem]); // interrupted: its response is dropped

      await waitFor(() =>
        expect(inbox.current.data?.map((item) => item.id)).toEqual(["n2", "n1"]),
      );
      expect(listInbox).toHaveBeenCalledTimes(3);
    },
  );

  it.each(writes)(
    "$name adds no Inbox request when it interrupts none",
    async ({ write }) => {
      const listInbox = vi
        .fn<() => Promise<InboxItem[]>>()
        .mockResolvedValue([readItem]);
      mockApi(listInbox);
      const hooks = renderWriteHooks();
      const inbox = mountInbox();
      await waitFor(() => expect(inbox.current.data).toEqual([readItem]));

      await act(async () => {
        await write(hooks.current);
      });

      await waitFor(() =>
        expect(inbox.current.data?.[0]?.issue_priority).toBe("high"),
      );
      expect(listInbox).toHaveBeenCalledTimes(1);
    },
  );

  it.each(writes)(
    "$name keeps the pending refresh when a failed write rolls the rows back",
    async ({ write }) => {
      const listInbox = vi.fn<() => Promise<InboxItem[]>>();
      mockApi(listInbox, { fail: true });
      // The user is elsewhere: the list is cached, nothing observes it, and an
      // `inbox:new` has marked it to re-read on the next visit.
      qc.setQueryData<InboxItem[]>(inboxKeys.list(WS_ID), [readItem]);
      await onInboxInvalidate(qc, WS_ID);
      const hooks = renderWriteHooks();

      await act(async () => {
        await write(hooks.current).catch(() => {});
      });

      await waitFor(() =>
        expect(qc.getQueryState(inboxKeys.list(WS_ID))?.isInvalidated).toBe(true),
      );
      expect(qc.getQueryData(inboxKeys.list(WS_ID))).toEqual([readItem]);
      expect(listInbox).not.toHaveBeenCalled();
    },
  );

  // Writes that overlap each other or a list request: the re-read must come
  // after the last save, or it reads a pending write's old value and lands on
  // top of its patch.
  describe("overlapping writes", () => {
    const rowA = makeInboxItem("n-a", "issue-1", { read: true, issue_priority: "none" });
    const rowB = makeInboxItem("n-b", "issue-2", { read: true, issue_priority: "none" });
    const newRow = makeInboxItem("n-c", "issue-3", {
      issue_priority: "none",
      created_at: "2025-01-02T00:00:00Z",
    });
    type Kind = "useUpdateIssue" | "useBatchUpdateIssues";

    // List reads and saves complete only when the test says so. A read answers
    // with the rows as they were when it reached the server.
    function controlledServer(initial: InboxItem[]) {
      let rows = initial;
      const reads: Array<() => void> = [];
      const saves = new Map<string, () => void>();
      const listInbox = vi.fn(() => {
        const snapshot = rows;
        return new Promise<InboxItem[]>((resolve) =>
          reads.push(() => resolve(snapshot)),
        );
      });
      const save = (id: string, priority: UpdateIssueRequest["priority"]) =>
        new Promise<void>((resolve) =>
          saves.set(id, () => {
            rows = rows.map((row) =>
              row.issue_id === id ? { ...row, issue_priority: priority } : row,
            );
            resolve();
          }),
        );
      setApiInstance({
        listInbox,
        updateIssue: (id: string, data: UpdateIssueRequest) =>
          save(id, data.priority).then(() => ({ ...makeIssue(1), ...data, id })),
        batchUpdateIssues: (ids: string[], updates: UpdateIssueRequest) =>
          save(ids[0]!, updates.priority).then(() => ({ updated: ids.length })),
      } as unknown as ApiClient);
      return {
        listInbox,
        setRows: (next: InboxItem[]) => {
          rows = next;
        },
        answerReads: () => reads.splice(0).forEach((answer) => answer()),
        saving: (id: string) => saves.has(id),
        commit: (id: string) => saves.get(id)!(),
      };
    }

    function write(hooks: WriteHooks, kind: Kind, id: string) {
      return kind === "useUpdateIssue"
        ? hooks.single.mutateAsync({ id, priority: "high" })
        : hooks.batch.mutateAsync({ ids: [id], updates: { priority: "high" } });
    }

    async function loadInbox(server: ReturnType<typeof controlledServer>) {
      const inbox = mountInbox();
      await waitFor(() => expect(server.listInbox).toHaveBeenCalledTimes(1));
      server.answerReads();
      await waitFor(() => expect(inbox.current.data).toBeDefined());
      return () => inbox.current.data?.map((row) => [row.id, row.issue_priority]);
    }

    const pairings = [
      ["useUpdateIssue", "useUpdateIssue"],
      ["useBatchUpdateIssues", "useBatchUpdateIssues"],
      ["useUpdateIssue", "useBatchUpdateIssues"],
      ["useBatchUpdateIssues", "useUpdateIssue"],
    ] as const;

    // An `inbox:new` re-read is out when A's write interrupts it; B's write
    // starts before A is saved and finds nothing to interrupt.
    async function overlapWrites(first: Kind, second: Kind) {
      const server = controlledServer([rowA, rowB]);
      const hooks = renderWriteHooks();
      const rendered = await loadInbox(server);
      server.setRows([newRow, rowA, rowB]);
      act(() => {
        void onInboxInvalidate(qc, WS_ID);
      });
      await waitFor(() => expect(server.listInbox).toHaveBeenCalledTimes(2));

      let writeA!: Promise<unknown>;
      let writeB!: Promise<unknown>;
      act(() => {
        writeA = write(hooks.current, first, "issue-1");
      });
      await waitFor(() => expect(server.saving("issue-1")).toBe(true));
      act(() => {
        writeB = write(hooks.current, second, "issue-2");
      });
      await waitFor(() => expect(server.saving("issue-2")).toBe(true));
      expect(qc.getQueryState(inboxKeys.list(WS_ID))?.fetchStatus).toBe("idle");
      return { server, rendered, writeA, writeB };
    }

    const everySaved = [
      ["n-c", "none"],
      ["n-a", "high"],
      ["n-b", "high"],
    ];

    it.each(pairings)(
      "re-reads once, after the last of them saves (%s, then %s)",
      async (first: Kind, second: Kind) => {
        const { server, rendered, writeA, writeB } = await overlapWrites(first, second);

        await act(async () => {
          server.commit("issue-1");
          await writeA;
        });
        await act(async () => {});
        // A owes the re-read, but reading while B is unsaved would miss B.
        expect(server.listInbox).toHaveBeenCalledTimes(2);

        await act(async () => {
          server.commit("issue-2");
          await writeB;
        });
        await waitFor(() => expect(server.listInbox).toHaveBeenCalledTimes(3));
        server.answerReads();

        await waitFor(() => expect(rendered()).toEqual(everySaved));
      },
    );

    it.each(pairings)(
      "re-reads when both saves land in the same tick (%s, then %s)",
      async (first: Kind, second: Kind) => {
        const { server, rendered, writeA, writeB } = await overlapWrites(first, second);

        // Each write settles while the other still counts as in flight.
        await act(async () => {
          server.commit("issue-1");
          server.commit("issue-2");
          await Promise.all([writeA, writeB]);
        });
        expect(qc.isMutating()).toBe(0);
        await waitFor(() => expect(server.listInbox).toHaveBeenCalledTimes(3));
        server.answerReads();

        await waitFor(() => expect(rendered()).toEqual(everySaved));
      },
    );

    it.each(["useUpdateIssue", "useBatchUpdateIssues"] as const)(
      "%s re-reads a list request that started while it was saving",
      async (kind: Kind) => {
        const server = controlledServer([rowA]);
        const hooks = renderWriteHooks();
        const rendered = await loadInbox(server);

        let writeA!: Promise<unknown>;
        act(() => {
          writeA = write(hooks.current, kind, "issue-1");
        });
        await waitFor(() => expect(server.saving("issue-1")).toBe(true));
        // `inbox:new` mid-save: this read reaches the server before A is saved.
        server.setRows([newRow, rowA]);
        act(() => {
          void onInboxInvalidate(qc, WS_ID);
        });
        await waitFor(() => expect(server.listInbox).toHaveBeenCalledTimes(2));

        await act(async () => {
          server.commit("issue-1");
          await writeA;
        });
        await waitFor(() => expect(server.listInbox).toHaveBeenCalledTimes(3));
        server.answerReads();

        await waitFor(() =>
          expect(rendered()).toEqual([
            ["n-c", "none"],
            ["n-a", "high"],
          ]),
        );
      },
    );
  });
});

describe("comment mutations — owner revision and last activity", () => {
  const issueId = "issue-1";
  const detailKey = issueKeys.detail(WS_ID, issueId);
  const lastActivityKey = issueKeys.listSorted(WS_ID, {
    sort_by: "last_activity",
    sort_direction: "desc",
  });
  const positionKey = issueKeys.listSorted(WS_ID, { sort_by: "position" });

  function seed(qc: QueryClient) {
    const issue = makeIssue(1, { revision: 1 });
    const board: ListIssuesCache = {
      byStatus: { unstarted: { issues: [issue], total: 1 } },
    };
    qc.setQueryData<Issue>(detailKey, issue);
    qc.setQueryData<ListIssuesCache>(lastActivityKey, board);
    qc.setQueryData<ListIssuesCache>(positionKey, board);
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(issueId), [
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "user-1",
        content: "before",
        parent_id: null,
        comment_type: "comment",
        reactions: [],
        attachments: [],
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      },
    ]);
  }

  it("consumes an update response's issue revision and re-sorts activity", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    seed(qc);
    setApiInstance({
      updateComment: vi.fn().mockResolvedValue({
        id: "comment-1",
        issue_id: issueId,
        content: "after",
        issue_revision: 2,
      }),
    } as unknown as ApiClient);
    const { result } = renderHook(() => useUpdateComment(issueId), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({
        commentId: "comment-1",
        content: "after",
        attachmentIds: [],
      });
    });

    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityKey)?.isInvalidated).toBe(true);
    // The owner revision also invalidates any loaded projection containing
    // this issue, independent of sort.
    expect(qc.getQueryState(positionKey)?.isInvalidated).toBe(true);
    qc.clear();
  });

  it("invalidates the owner projection after a successful 204 delete", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    seed(qc);
    setApiInstance({
      deleteComment: vi.fn().mockResolvedValue(undefined),
    } as unknown as ApiClient);
    const { result } = renderHook(() => useDeleteComment(issueId), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync("comment-1");
    });

    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(lastActivityKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(positionKey)?.isInvalidated).toBe(true);
    qc.clear();
  });

  it("refreshes the inbox after deleting an answer without a websocket echo", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    seed(qc);
    const [root] = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))!;
    qc.setQueryData(issueKeys.timeline(issueId), [
      { ...root, question_answer_comment_id: "answer", question_answered_at: root!.created_at },
      { ...root, id: "answer", parent_id: "comment-1",
        question_answer: { question_comment_id: "comment-1", answers: [] } },
    ]);
    const reminder = makeInboxItem("card", issueId, {
      type: "agent_question", details: { comment_id: "comment-1" },
    });
    qc.setQueryData(inboxKeys.list(WS_ID), []);
    setApiInstance({
      deleteComment: vi.fn().mockResolvedValue(undefined),
      listInbox: vi.fn().mockResolvedValue([reminder]),
    } as unknown as ApiClient);
    const { result } = renderHook(() => {
      useQuery(inboxListOptions(WS_ID));
      return useDeleteComment(issueId);
    }, { wrapper: createWrapper(qc) });
    await act(async () => { await result.current.mutateAsync("answer"); });
    await waitFor(() => expect(qc.getQueryData(inboxKeys.list(WS_ID))).toEqual([reminder]));
    qc.clear();
  });

  // #8296: deleting a comment keeps its replies. The outcome (tombstone or
  // removal) is applied only once the server confirms; the matrix itself lives
  // in comment-deletion.test.ts.
  it("keeps the timeline until the delete is confirmed, then keeps the replies", async () => {
    configStore.getState().setCommentDeleteKeepRepliesSupported(true);
    onTestFinished(() => configStore.getState().setCommentDeleteKeepRepliesSupported(false));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    seed(qc);
    const [root] = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))!;
    const reply: TimelineEntry = { ...root!, id: "comment-2", parent_id: "comment-1", content: "reply" };
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(issueId), [root!, reply]);
    let confirm!: () => void;
    const deleteComment = vi.fn(() => new Promise<void>((resolve) => { confirm = resolve; }));
    setApiInstance({ deleteComment } as unknown as ApiClient);
    const { result } = renderHook(() => useDeleteComment(issueId), {
      wrapper: createWrapper(qc),
    });

    let pending!: Promise<unknown>;
    await act(async () => {
      pending = result.current.mutateAsync("comment-1");
    });
    await waitFor(() => expect(deleteComment).toHaveBeenCalledWith("comment-1", { keepReplies: true }));
    expect(qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))).toEqual([root, reply]);

    await act(async () => {
      confirm();
      await pending;
    });
    const timeline = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))!;
    expect(timeline.map((e) => e.id)).toEqual(["comment-1", "comment-2"]);
    expect(timeline[0]).toMatchObject({ content: "" });
    expect(timeline[0]?.deleted_at).toEqual(expect.any(String));
    expect(timeline[1]).toEqual(reply);
    qc.clear();
  });

  // A server that has not declared the capability deletes the replies too:
  // the client uses the legacy route and mirrors that outcome.
  it("mirrors a reply-deleting server when the capability is not declared", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    seed(qc);
    const [root] = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))!;
    const reply: TimelineEntry = { ...root!, id: "comment-2", parent_id: "comment-1", content: "reply" };
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(issueId), [root!, reply]);
    const deleteComment = vi.fn().mockResolvedValue(undefined);
    setApiInstance({ deleteComment } as unknown as ApiClient);
    const { result } = renderHook(() => useDeleteComment(issueId), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync("comment-1");
    });

    expect(deleteComment).toHaveBeenCalledWith("comment-1", { keepReplies: false });
    expect(qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))).toEqual([]);
    qc.clear();
  });

  it("leaves the timeline untouched when the delete fails", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    seed(qc);
    const before = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId));
    setApiInstance({
      deleteComment: vi.fn().mockRejectedValue(new Error("nope")),
    } as unknown as ApiClient);
    const { result } = renderHook(() => useDeleteComment(issueId), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync("comment-1").catch(() => undefined);
    });

    expect(qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId))).toBe(before);
    qc.clear();
  });
});

describe("useDismissCommentQuestion", () => {
  const ISSUE_ID = "issue-1";
  const question: TimelineEntry = {
    type: "comment",
    id: "q-1",
    actor_type: "agent",
    actor_id: "agent-1",
    actor_name: "Elon",
    content: "markdown copy",
    parent_id: null,
    comment_type: "comment",
    reactions: [],
    attachments: [],
    created_at: "2026-12-16T08:00:00Z",
    updated_at: "2026-12-16T08:00:00Z",
    question: { questions: [{ id: "scope", type: "single", title: "Which?", options: [{ id: "a", label: "A" }], allow_other: true }] },
  };

  let qc: QueryClient;
  const dismiss = vi.fn();

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [question]);
    dismiss.mockReset();
    setApiInstance({ dismissCommentQuestion: dismiss } as unknown as ApiClient);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  function cached(): TimelineEntry | undefined {
    return qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.[0];
  }

  it("replaces the cached question with the closed one", async () => {
    dismiss.mockResolvedValue({
      ...EMPTY_COMMENT,
      id: "q-1",
      issue_id: ISSUE_ID,
      author_type: "agent",
      author_id: "agent-1",
      content: "markdown copy",
      created_at: "2026-12-16T08:00:00Z",
      updated_at: "2026-12-16T08:01:00Z",
      question: question.question,
      question_answered_at: "2026-12-16T08:01:00Z",
      question_dismissed: true,
    } satisfies Comment);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result } = renderHook(() => useDismissCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync("q-1");
    });

    expect(cached()).toMatchObject({ id: "q-1", question_dismissed: true, actor_name: "Elon" });
    expect(cached()?.question_answered_at).toBe("2026-12-16T08:01:00Z");
    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: issueKeys.timeline(ISSUE_ID) });
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() }),
    );
  });

  it("keeps a read follow-up after dismissal, including across stale refetches", async () => {
    const key = inboxKeys.list(WS_ID);
    const row = makeInboxItem("card", ISSUE_ID, {
      type: "agent_question", severity: "action_required", details: { comment_id: "q-1" },
    });
    const sibling = makeInboxItem("other", ISSUE_ID, {
      type: "agent_question", read: true, details: { comment_id: "q-2" },
    });
    qc.setQueryData(key, [row, sibling]);
    qc.setQueryData(inboxKeys.unreadSummary(), [{ workspace_id: WS_ID, count: 1 }]);
    dismiss.mockResolvedValue({ ...EMPTY_COMMENT, id: "q-1", question_dismissed: true });
    const { result } = renderHook(() => useDismissCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });
    await act(async () => { await result.current.mutateAsync("q-1"); });

    const followUp = { ...row, type: "question_follow_up", read: true };
    expect(qc.getQueryData(key)).toEqual([followUp, sibling]);
    expect(qc.getQueryData(inboxKeys.unreadSummary())).toEqual([]);
    await qc.fetchQuery({ queryKey: key, queryFn: async () => [row, sibling] });
    expect(qc.getQueryData(key)).toEqual([followUp, sibling]);
    // A later explicit mark-unread on the follow-up still wins.
    const unread = { ...followUp, read: false };
    await qc.fetchQuery({ queryKey: key, queryFn: async () => [unread] });
    expect(qc.getQueryData(key)).toEqual([unread]);
  });

  it.each([
    { dismissed: true, type: "question_follow_up", archived: false },
    { dismissed: false, type: "agent_question", archived: true },
  ])("reconciles another member's close on 409 (dismissed=$dismissed)", async ({ dismissed, type, archived }) => {
    const key = inboxKeys.list(WS_ID);
    const row = makeInboxItem("card", ISSUE_ID, {
      type: "agent_question", severity: "action_required", details: { comment_id: "q-1" },
    });
    qc.setQueryData(key, [row]);
    dismiss.mockRejectedValue(
      new ApiError("already answered", 409, "Conflict", {
        question: { id: "q-1", question_answered_at: "2026-12-16T08:01:00Z", question_dismissed: dismissed },
      }),
    );
    const { result } = renderHook(() => useDismissCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });
    await act(async () => { await result.current.mutateAsync("q-1").catch(() => {}); });
    expect(qc.getQueryData(key)).toEqual([{ ...row, type, archived }]);
  });

  it("retires the matching agent_question inbox item immediately when answering a question", async () => {
    const answerCommentQuestion = vi.fn().mockResolvedValue({
      question: {
        ...EMPTY_COMMENT,
        id: "q-1",
        issue_id: ISSUE_ID,
        author_type: "agent",
        author_id: "agent-1",
        question: question.question,
        question_answered_at: "2026-12-16T08:01:00Z",
        question_answer_comment_id: "a-1",
      } satisfies Comment,
      answer: {
        ...EMPTY_COMMENT,
        id: "a-1",
        issue_id: ISSUE_ID,
        author_type: "member",
        author_id: "user-1",
        parent_id: "q-1",
      } satisfies Comment,
      agent_started: true,
    });
    setApiInstance({ answerCommentQuestion } as unknown as ApiClient);
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WS_ID), [
      {
        id: "inbox-q1",
        workspace_id: WS_ID,
        recipient_type: "member",
        recipient_id: "user-1",
        actor_type: "agent",
        actor_id: "agent-1",
        type: "agent_question",
        severity: "action_required",
        issue_id: ISSUE_ID,
        title: "Question",
        body: null,
        issue_status: "in_progress",
        read: false,
        archived: false,
        created_at: "2026-12-16T08:00:00Z",
        details: { comment_id: "q-1" },
      },
    ]);
    const { result } = renderHook(() => useAnswerCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync({
        commentId: "q-1",
        answers: [{ question_id: "scope", option_ids: ["a"] }],
      });
    });

    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(WS_ID))?.[0]?.archived).toBe(true);
  });

  it("retires the matching agent_question inbox item and unread summary after stale refetches", async () => {
    const answerCommentQuestion = vi.fn().mockResolvedValue({
      question: {
        ...EMPTY_COMMENT,
        id: "q-1",
        issue_id: ISSUE_ID,
        author_type: "agent",
        author_id: "agent-1",
        question: question.question,
        question_answered_at: "2026-12-16T08:01:00Z",
        question_answer_comment_id: "a-1",
      } satisfies Comment,
      answer: {
        ...EMPTY_COMMENT,
        id: "a-1",
        issue_id: ISSUE_ID,
        author_type: "member",
        author_id: "user-1",
        parent_id: "q-1",
      } satisfies Comment,
      agent_started: true,
    });
    setApiInstance({ answerCommentQuestion } as unknown as ApiClient);
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WS_ID), [
      {
        id: "inbox-q1",
        workspace_id: WS_ID,
        recipient_type: "member",
        recipient_id: "user-1",
        actor_type: "agent",
        actor_id: "agent-1",
        type: "agent_question",
        severity: "action_required",
        issue_id: ISSUE_ID,
        title: "Question",
        body: null,
        issue_status: "in_progress",
        read: false,
        archived: false,
        created_at: "2026-12-16T08:00:00Z",
        details: { comment_id: "q-1" },
      },
    ]);
    qc.setQueryData(inboxKeys.unreadSummary(), [{ workspace_id: WS_ID, count: 1 }]);
    const original = qc.getQueryData<InboxItem[]>(inboxKeys.list(WS_ID))!;
    const list = vi.fn(async () => original);
    // The replica still counts the question; only a primary read is current.
    const getInboxUnreadSummary = vi.fn(async (_signal?: AbortSignal, options?: { fresh?: boolean }) =>
      options?.fresh ? [] : [{ workspace_id: WS_ID, count: 1 }],
    );
    setApiInstance({ answerCommentQuestion, getInboxUnreadSummary } as unknown as ApiClient);
    renderHook(
      () => {
        useQuery({ queryKey: inboxKeys.list(WS_ID), queryFn: list, staleTime: Infinity });
        useQuery({ ...inboxUnreadSummaryOptions(), enabled: true, staleTime: Infinity });
      },
      { wrapper: createWrapper(qc) },
    );
    const { result } = renderHook(() => useAnswerCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync({
        commentId: "q-1",
        answers: [{ question_id: "scope", option_ids: ["a"] }],
      });
    });

    await waitFor(() => expect(qc.isFetching({ queryKey: inboxKeys.list(WS_ID) })).toBe(0));
    await waitFor(() => expect(qc.isFetching({ queryKey: inboxKeys.unreadSummary() })).toBe(0));
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(WS_ID))?.[0]?.archived).toBe(true);
    expect(getInboxUnreadSummary).toHaveBeenCalled();
    expect(qc.getQueryData(inboxKeys.unreadSummary())).toEqual([]);
  });

  it("requests fresh primary reads on inbox list and unread summary after answering a question", async () => {
    const answerCommentQuestion = vi.fn().mockResolvedValue({
      question: {
        ...EMPTY_COMMENT,
        id: "q-1",
        issue_id: ISSUE_ID,
        author_type: "agent",
        author_id: "agent-1",
        question: question.question,
        question_answered_at: "2026-12-16T08:01:00Z",
        question_answer_comment_id: "a-1",
      } satisfies Comment,
      answer: {
        ...EMPTY_COMMENT,
        id: "a-1",
        issue_id: ISSUE_ID,
        author_type: "member",
        author_id: "user-1",
        parent_id: "q-1",
      } satisfies Comment,
      agent_started: true,
    });
    const listInbox = vi.fn().mockResolvedValue([]);
    setApiInstance({ answerCommentQuestion, listInbox } as unknown as ApiClient);
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WS_ID), []);
    renderHook(() => useQuery({ ...inboxListOptions(WS_ID), staleTime: Infinity }), {
      wrapper: createWrapper(qc),
    });
    const { result } = renderHook(() => useAnswerCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync({
        commentId: "q-1",
        answers: [{ question_id: "scope", option_ids: ["a"] }],
      });
    });

    await waitFor(() => expect(listInbox).toHaveBeenCalledWith(expect.any(AbortSignal), { fresh: true }));
  });

  it("refetches the timeline when the response could not be read", async () => {
    // The client turns an unreadable body into EMPTY_COMMENT.
    dismiss.mockResolvedValue(EMPTY_COMMENT);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result } = renderHook(() => useDismissCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync("q-1");
    });

    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.timeline(ISSUE_ID) });
    // The placeholder never lands in the cache.
    expect(cached()).toEqual(question);
  });

  it("refetches the timeline when the dismissal fails", async () => {
    dismiss.mockRejectedValue(new Error("conflict"));
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result } = renderHook(() => useDismissCommentQuestion(ISSUE_ID), { wrapper: createWrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync("q-1").catch(() => {});
    });

    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.timeline(ISSUE_ID) });
    expect(cached()).toEqual(question);
  });
});

describe("useResolveComment", () => {
  const ISSUE_ID = "issue-1";

  function makeComment(
    id: string,
    parentId: string | null,
    resolvedAt: string | null,
  ): TimelineEntry {
    return {
      type: "comment",
      id,
      actor_type: "member",
      actor_id: "user-1",
      content: id,
      parent_id: parentId,
      comment_type: "comment",
      reactions: [],
      attachments: [],
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      resolved_at: resolvedAt,
      resolved_by_type: resolvedAt ? "member" : null,
      resolved_by_id: resolvedAt ? "user-1" : null,
    };
  }

  // Two independent threads on one issue:
  //   root1 ─ a1 (resolved), b1
  //   root2 ─ a2 (resolved)
  function seedTimeline(qc: QueryClient) {
    const entries: TimelineEntry[] = [
      makeComment("root1", null, null),
      makeComment("a1", "root1", "2026-01-01T00:01:00Z"),
      makeComment("b1", "root1", null),
      makeComment("root2", null, null),
      makeComment("a2", "root2", "2026-01-01T00:05:00Z"),
    ];
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), entries);
  }

  function resolvedIds(qc: QueryClient): string[] {
    const cache = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID)) ?? [];
    return cache.filter((e) => e.resolved_at).map((e) => e.id).sort();
  }

  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    setApiInstance({
      resolveComment: vi.fn().mockResolvedValue({ id: "b1" }),
      unresolveComment: vi.fn().mockResolvedValue({ id: "b1" }),
    } as unknown as ApiClient);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("clears the prior resolution in the same thread when resolving another comment", async () => {
    seedTimeline(qc);

    const { result } = renderHook(() => useResolveComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ commentId: "b1", resolved: true });
    });

    // b1 replaces a1 inside thread 1; a2 (thread 2) is untouched.
    expect(resolvedIds(qc)).toEqual(["a2", "b1"]);
  });

  it("does not clear resolutions in other threads", async () => {
    seedTimeline(qc);

    const { result } = renderHook(() => useResolveComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    // Resolving root1 (thread 1) must leave a2 (thread 2) resolved.
    await act(async () => {
      await result.current.mutateAsync({ commentId: "root1", resolved: true });
    });

    expect(resolvedIds(qc)).toEqual(["a2", "root1"]);
  });

  it("unresolve only clears its own row, never siblings", async () => {
    // Legacy state: two resolved comments coexist in one thread.
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [
      makeComment("root1", null, null),
      makeComment("a1", "root1", "2026-01-01T00:01:00Z"),
      makeComment("b1", "root1", "2026-01-01T00:02:00Z"),
    ]);

    const { result } = renderHook(() => useResolveComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ commentId: "b1", resolved: false });
    });

    // Only b1 is cleared; a1 stays resolved (unresolve never mirrors the clear).
    expect(resolvedIds(qc)).toEqual(["a1"]);
  });
});

// MUL-6394: posting a comment while the Table view's grouped/facet caches are
// loaded rejected `mutateAsync` with "Cannot read properties of undefined
// (reading 'some')" — the comment WAS created server-side (the agent task
// started), but the composer showed an error toast and never appended the
// entry, so it only appeared after a reload.
describe("useCreateComment — sibling caches under a shared key prefix", () => {
  const ISSUE_ID = "issue-1";
  const tableQuery = {
    scope: { kind: "workspace" },
    filters: {},
    sort: { field: "position", direction: "asc" },
  } as const;

  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    setApiInstance({
      createComment: vi.fn().mockResolvedValue({
        id: "comment-1",
        issue_id: ISSUE_ID,
        author_type: "member",
        author_id: "user-1",
        content: "hello",
        type: "comment",
        parent_id: null,
        reactions: [],
        attachments: [],
        created_at: "2026-08-19T00:00:00Z",
        updated_at: "2026-08-19T00:00:00Z",
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
        issue_revision: 7,
      }),
    } as unknown as ApiClient);
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("appends the created comment even when non-row table caches are loaded", async () => {
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), []);
    // Grouped rows are an infinite cache and facets a plain object — both live
    // under the `table-query` prefix next to the row pages, and neither has a
    // `rows` array.
    qc.setQueryData(issueKeys.tableGroups(WS_ID, tableQuery, { kind: "status" }), {
      pages: [
        { query_fingerprint: "sha256:groups", total: 0, groups: [], next_cursor: null },
      ],
      pageParams: [null],
    });
    qc.setQueryData(
      issueKeys.tableFacets(WS_ID, { query: tableQuery, facets: [{ kind: "status" }] }),
      { query_fingerprint: "sha256:facets", total: 0, facets: [] },
    );

    const { result } = renderHook(() => useCreateComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    await act(async () => {
      await result.current.mutateAsync({ content: "hello" });
    });

    expect(
      qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.map((e) => e.id),
    ).toEqual(["comment-1"]);
  });
});

describe("useUpdateIssue — star prompt moment", () => {
  let qc: QueryClient;
  let updateIssue: ReturnType<typeof vi.fn<(id: string, data: unknown) => Promise<Issue>>>;
  let listTasksByIssue: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    updateIssue = vi.fn();
    listTasksByIssue = vi.fn().mockResolvedValue([{ id: "task-1", status: "completed" }]);
    setApiInstance({ updateIssue, listTasksByIssue } as unknown as ApiClient);
    useStarPromptStore.setState({ moment: null });
    window.localStorage.clear();
  });

  afterEach(() => {
    qc.clear();
    useStarPromptStore.setState({ moment: null });
    window.localStorage.clear();
  });

  async function update(vars: { id: string } & UpdateIssueRequest, response: Issue) {
    updateIssue.mockResolvedValue(response);
    const { result } = renderHook(() => useUpdateIssue(), { wrapper: createWrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync(vars);
    });
  }

  it("reports the moment the user moves an agent's completed issue to done", async () => {
    qc.setQueryData(issueKeys.tasks("issue-1"), [{ id: "task-1", status: "completed" }]);
    await update(
      { id: "issue-1", status: "done" },
      makeIssue(1, { status: "done", assignee_type: "agent", assignee_id: "agent-1" }),
    );
    expect(useStarPromptStore.getState().moment).toMatchObject({
      wsId: WS_ID,
      source: "issue_done",
      agentId: "agent-1",
      issueId: "issue-1",
    });
    // Fresh cached task history avoids an extra network call.
    expect(listTasksByIssue).not.toHaveBeenCalled();
  });

  it("reports a custom status in the done category when fetched task history confirms completion", async () => {
    await update(
      { id: "issue-1", status: "shipped" },
      makeIssue(1, {
        status: "shipped",
        status_category: "done",
        assignee_type: "agent",
        assignee_id: "agent-1",
      }),
    );
    await waitFor(() => {
      expect(useStarPromptStore.getState().moment).toMatchObject({ agentId: "agent-1" });
    });
    expect(listTasksByIssue).toHaveBeenCalledWith("issue-1", false, { view: "timeline" });
  });

  it("excludes agent issues that only have cancelled, failed, or no runs", async () => {
    qc.setQueryData(issueKeys.tasks("issue-1"), [{ id: "task-cancelled", status: "cancelled" }]);
    await update(
      { id: "issue-1", status: "done" },
      makeIssue(1, { status: "done", assignee_type: "agent", assignee_id: "agent-1" }),
    );
    expect(useStarPromptStore.getState().moment).toBeNull();

    qc.setQueryData(issueKeys.tasks("issue-2"), [{ id: "task-failed", status: "failed" }]);
    await update(
      { id: "issue-2", status: "done" },
      makeIssue(2, { status: "done", assignee_type: "agent", assignee_id: "agent-1" }),
    );
    expect(useStarPromptStore.getState().moment).toBeNull();

    listTasksByIssue.mockResolvedValueOnce([]);
    await update(
      { id: "issue-3", status: "done" },
      makeIssue(3, { status: "done", assignee_type: "agent", assignee_id: "agent-1" }),
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(useStarPromptStore.getState().moment).toBeNull();
  });

  it("ignores done issues owned by members and edits that leave status alone", async () => {
    await update(
      { id: "issue-1", status: "done" },
      makeIssue(1, { status: "done", assignee_type: "member", assignee_id: "user-1" }),
    );
    await update(
      { id: "issue-2", title: "Renamed" },
      makeIssue(2, { status: "done", assignee_type: "agent", assignee_id: "agent-1" }),
    );
    expect(useStarPromptStore.getState().moment).toBeNull();
  });
});

describe("useToggleCommentReaction — 0ms optimistic updates & rollback", () => {
  const ISSUE_ID = "issue-react-1";
  const COMMENT_ID = "comment-react-1";
  let qc: QueryClient;

  function makeCommentEntry(reactions: Reaction[] = []): TimelineEntry {
    return {
      type: "comment",
      id: COMMENT_ID,
      actor_type: "member",
      actor_id: "user-1",
      content: "Looks good",
      parent_id: null,
      reactions,
      attachments: [],
      created_at: "2026-08-19T00:00:00Z",
      updated_at: "2026-08-19T00:00:00Z",
    };
  }

  function makeCommentRecord(reactions: Reaction[] = []): Comment {
    return {
      id: COMMENT_ID,
      issue_id: ISSUE_ID,
      author_type: "member",
      author_id: "user-1",
      content: "Looks good",
      type: "comment",
      parent_id: null,
      reactions,
      attachments: [],
      created_at: "2026-08-19T00:00:00Z",
      updated_at: "2026-08-19T00:00:00Z",
      resolved_at: null,
      resolved_by_type: null,
      resolved_by_id: null,
    };
  }

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("adds an optimistic reaction synchronously in timeline and thread caches and reconciles with server response", async () => {
    let resolveAdd!: (value: Reaction) => void;
    const addPromise = new Promise<Reaction>((resolve) => { resolveAdd = resolve; });
    const addReaction = vi.fn(() => addPromise);
    setApiInstance({ addReaction } as unknown as ApiClient);

    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [makeCommentEntry()]);
    qc.setQueryData<Comment[]>(issueKeys.commentThread(ISSUE_ID, COMMENT_ID), [makeCommentRecord()]);

    const { result } = renderHook(() => useToggleCommentReaction(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({
        commentId: COMMENT_ID,
        emoji: "👍",
        existing: undefined,
        actorId: "user-1",
      });
    });

    // Synchronous 0ms update before server resolves
    const pendingTimeline = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID));
    expect(pendingTimeline?.[0]?.reactions).toHaveLength(1);
    expect(pendingTimeline?.[0]?.reactions?.[0]).toMatchObject({
      comment_id: COMMENT_ID,
      actor_type: "member",
      actor_id: "user-1",
      emoji: "👍",
    });
    const pendingThread = qc.getQueryData<Comment[]>(issueKeys.commentThread(ISSUE_ID, COMMENT_ID));
    expect(pendingThread?.[0]?.reactions).toHaveLength(1);

    const serverReaction: Reaction = {
      id: "rx-server-1",
      comment_id: COMMENT_ID,
      actor_type: "member",
      actor_id: "user-1",
      emoji: "👍",
      created_at: "2026-08-19T00:00:01Z",
    };

    await act(async () => {
      resolveAdd(serverReaction);
      await addPromise;
    });

    await waitFor(() => {
      const settledTimeline = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID));
      expect(settledTimeline?.[0]?.reactions).toEqual([serverReaction]);
      const settledThread = qc.getQueryData<Comment[]>(issueKeys.commentThread(ISSUE_ID, COMMENT_ID));
      expect(settledThread?.[0]?.reactions).toEqual([serverReaction]);
    });
  });

  it("rolls back optimistic add on error while preserving other reactions", async () => {
    const existingOther: Reaction = {
      id: "rx-other",
      comment_id: COMMENT_ID,
      actor_type: "member",
      actor_id: "user-2",
      emoji: "🔥",
      created_at: "2026-08-19T00:00:00Z",
    };
    let rejectAdd!: (err: Error) => void;
    const addPromise = new Promise<Reaction>((_resolve, reject) => { rejectAdd = reject; });
    const addReaction = vi.fn(() => addPromise);
    setApiInstance({ addReaction } as unknown as ApiClient);

    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [
      makeCommentEntry([existingOther]),
    ]);

    const { result } = renderHook(() => useToggleCommentReaction(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({
        commentId: COMMENT_ID,
        emoji: "👍",
        existing: undefined,
        actorId: "user-1",
      });
    });

    expect(
      qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.[0]?.reactions?.map((r) => r.emoji),
    ).toEqual(["🔥", "👍"]);

    await act(async () => {
      rejectAdd(new Error("network down"));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(
        qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.[0]?.reactions,
      ).toEqual([existingOther]);
    });
  });

  it("removes reaction synchronously and restores it at its original index on error", async () => {
    const first: Reaction = {
      id: "rx-1",
      comment_id: COMMENT_ID,
      actor_type: "member",
      actor_id: "user-1",
      emoji: "👍",
      created_at: "2026-08-19T00:00:00Z",
    };
    const second: Reaction = {
      id: "rx-2",
      comment_id: COMMENT_ID,
      actor_type: "member",
      actor_id: "user-2",
      emoji: "🎉",
      created_at: "2026-08-19T00:00:01Z",
    };
    let rejectRemove!: (err: Error) => void;
    const removePromise = new Promise<void>((_resolve, reject) => { rejectRemove = reject; });
    const removeReaction = vi.fn(() => removePromise);
    setApiInstance({ removeReaction } as unknown as ApiClient);

    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [
      makeCommentEntry([first, second]),
    ]);

    const { result } = renderHook(() => useToggleCommentReaction(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({
        commentId: COMMENT_ID,
        emoji: "👍",
        existing: first,
        actorId: "user-1",
      });
    });

    // Removed synchronously before server responds
    expect(
      qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.[0]?.reactions,
    ).toEqual([second]);

    await act(async () => {
      rejectRemove(new Error("server 500"));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(
        qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.[0]?.reactions,
      ).toEqual([first, second]);
    });
  });
});

describe("useToggleIssueReaction — 0ms optimistic updates & rollback", () => {
  const ISSUE_ID = "issue-1";
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("adds an optimistic issue reaction synchronously and deduplicates when WS arrives before HTTP settles", async () => {
    let resolveAdd!: (value: IssueReaction & { issue_revision?: number }) => void;
    const addPromise = new Promise<IssueReaction & { issue_revision?: number }>((resolve) => { resolveAdd = resolve; });
    const addIssueReaction = vi.fn(() => addPromise);
    setApiInstance({ addIssueReaction } as unknown as ApiClient);

    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), makeIssue(1, { reactions: [], revision: 3 }));

    const { result } = renderHook(() => useToggleIssueReaction(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ emoji: "🚀", existing: undefined, actorId: "user-1" });
    });

    const pending = qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID));
    expect(pending?.reactions).toHaveLength(1);
    expect(pending?.reactions?.[0]).toMatchObject({
      issue_id: ISSUE_ID,
      actor_type: "member",
      actor_id: "user-1",
      emoji: "🚀",
    });

    const serverReaction: IssueReaction = {
      id: "irx-server-1",
      issue_id: ISSUE_ID,
      actor_type: "member",
      actor_id: "user-1",
      emoji: "🚀",
      created_at: "2026-08-19T00:00:01Z",
    };

    // WS arrives first — replaces optimistic entry in place without duplicating
    act(() => {
      onIssueReactionAdded(qc, WS_ID, ISSUE_ID, serverReaction, 4);
    });
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.reactions).toEqual([
      serverReaction,
    ]);

    // HTTP resolves afterwards — remains a single entry
    await act(async () => {
      resolveAdd({ ...serverReaction, issue_revision: 4 });
      await addPromise;
    });
    await waitFor(() => {
      expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.reactions).toEqual([
        serverReaction,
      ]);
    });
  });

  // The issue page shows a list row, reaction bar included, while its first
  // read is on the way.
  it("lets the issue's first read finish when a reaction is added meanwhile", async () => {
    let answerRead!: (issue: Issue) => void;
    const getIssue = vi.fn(() => new Promise<Issue>((resolve) => { answerRead = resolve; }));
    const addIssueReaction = vi.fn(async () => ({
      id: "irx-1", issue_id: ISSUE_ID, actor_type: "member", actor_id: "user-1", emoji: "🚀",
      created_at: "2026-08-19T00:00:01Z", issue_revision: 4,
    }));
    setApiInstance({ getIssue, addIssueReaction } as unknown as ApiClient);

    const { result } = renderHook(
      () => ({ detail: useQuery(issueDetailOptions(WS_ID, ISSUE_ID)), toggle: useToggleIssueReaction(ISSUE_ID) }),
      { wrapper: createWrapper(qc) },
    );
    await act(async () => {
      await result.current.toggle.mutateAsync({ emoji: "🚀", existing: undefined, actorId: "user-1" });
    });
    await act(async () => answerRead(makeIssue(1, { revision: 4 })));

    await waitFor(() => expect(result.current.detail.data?.revision).toBe(4));
  });

  it("rolls back optimistic issue reaction add on error without clobbering concurrent field updates", async () => {
    let rejectAdd!: (err: Error) => void;
    const addPromise = new Promise<IssueReaction>((_resolve, reject) => { rejectAdd = reject; });
    const addIssueReaction = vi.fn(() => addPromise);
    setApiInstance({ addIssueReaction } as unknown as ApiClient);

    qc.setQueryData<Issue>(
      issueKeys.detail(WS_ID, ISSUE_ID),
      makeIssue(1, { title: "Original title", reactions: [] }),
    );

    const { result } = renderHook(() => useToggleIssueReaction(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ emoji: "👀", existing: undefined, actorId: "user-1" });
    });
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.reactions).toHaveLength(1);

    // Concurrent remote title update while reaction request is in flight
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), (old) =>
      old ? { ...old, title: "Updated remotely" } : old,
    );

    await act(async () => {
      rejectAdd(new Error("failed"));
      await Promise.resolve();
    });

    await waitFor(() => {
      const detail = qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID));
      expect(detail?.reactions).toEqual([]);
      expect(detail?.title).toBe("Updated remotely");
    });
  });

  it("removes issue reaction synchronously and restores it at its original index on error", async () => {
    const r1: IssueReaction = {
      id: "irx-1",
      issue_id: ISSUE_ID,
      actor_type: "member",
      actor_id: "user-1",
      emoji: "👍",
      created_at: "2026-08-19T00:00:00Z",
    };
    const r2: IssueReaction = {
      id: "irx-2",
      issue_id: ISSUE_ID,
      actor_type: "member",
      actor_id: "user-2",
      emoji: "❤️",
      created_at: "2026-08-19T00:00:01Z",
    };
    let rejectRemove!: (err: Error) => void;
    const removePromise = new Promise<void>((_resolve, reject) => { rejectRemove = reject; });
    const removeIssueReaction = vi.fn(() => removePromise);
    setApiInstance({ removeIssueReaction } as unknown as ApiClient);

    qc.setQueryData<Issue>(
      issueKeys.detail(WS_ID, ISSUE_ID),
      makeIssue(1, { reactions: [r1, r2] }),
    );

    const { result } = renderHook(() => useToggleIssueReaction(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ emoji: "👍", existing: r1, actorId: "user-1" });
    });
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.reactions).toEqual([r2]);

    await act(async () => {
      rejectRemove(new Error("remove failed"));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.reactions).toEqual([
        r1,
        r2,
      ]);
    });
  });
});

describe("useCreateComment — optimistic pending comments, steer receipts & unmount safety", () => {
  const ISSUE_ID = "issue-comment-opt-1";
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    usePendingCommentsStore.getState().reset();
  });

  afterEach(() => {
    qc.clear();
    usePendingCommentsStore.getState().reset();
  });

  it("enqueues a pending comment immediately, preserves steer receipts when WS arrives early, and clears on settle even after unmount", async () => {
    let resolveCreate!: (comment: Comment) => void;
    const createComment = vi.fn(
      () =>
        new Promise<Comment>((resolve) => {
          resolveCreate = resolve;
        }),
    );
    setApiInstance({ createComment } as unknown as ApiClient);
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), []);

    const { result, unmount } = renderHook(() => useCreateComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({
        content: "Steer this run",
        steerTaskIds: ["task-1"],
        authorId: "user-1",
      });
    });

    const pendingList = usePendingCommentsStore.getState().byIssue[ISSUE_ID] ?? [];
    expect(pendingList).toHaveLength(1);
    expect(pendingList[0]?.status).toBe("pending");
    expect(pendingList[0]?.content).toBe("Steer this run");

    // Simulate WS comment:created arriving BEFORE HTTP response (without supplements)
    const wsComment: Comment = {
      id: "comment-server-1",
      issue_id: ISSUE_ID,
      author_type: "member",
      author_id: "user-1",
      content: "Steer this run",
      type: "comment",
      parent_id: null,
      reactions: [],
      attachments: [],
      resolved_at: null,
      resolved_by_type: null,
      resolved_by_id: null,
      created_at: "2026-08-20T00:00:01Z",
      updated_at: "2026-08-20T00:00:01Z",
    };
    usePendingCommentsStore.getState().matchIncomingComment(ISSUE_ID, wsComment);
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [
      {
        type: "comment",
        id: wsComment.id,
        actor_type: wsComment.author_type,
        actor_id: wsComment.author_id,
        content: wsComment.content,
        parent_id: null,
        created_at: wsComment.created_at,
        updated_at: wsComment.updated_at,
        reactions: [],
        attachments: [],
      },
    ]);

    // Unmount caller before HTTP resolves
    await waitFor(() => expect(createComment).toHaveBeenCalledTimes(1));
    unmount();

    await act(async () => {
      resolveCreate({
        ...wsComment,
        supplements: [
          {
            task_id: "task-1",
            agent_id: "agent-1",
            status: "pending",
          },
        ],
      });
      await Promise.resolve();
    });

    await waitFor(() =>
      expect(usePendingCommentsStore.getState().byIssue[ISSUE_ID]).toBeUndefined(),
    );
    const timeline = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID)) ?? [];
    expect(timeline).toHaveLength(1);
    expect(timeline[0]?.supplements).toHaveLength(1);
    expect(timeline[0]?.supplements?.[0]?.task_id).toBe("task-1");
  });

  it("marks pending comment failed on error and retries in-place with the same clientId", async () => {
    const createComment = vi
      .fn()
      .mockRejectedValueOnce(new Error("timeout"))
      .mockResolvedValueOnce({
        id: "comment-retried-1",
        issue_id: ISSUE_ID,
        author_type: "member",
        author_id: "user-1",
        content: "Retry me",
        type: "comment",
        parent_id: null,
        reactions: [],
        attachments: [],
        created_at: "2026-08-20T00:01:00Z",
        updated_at: "2026-08-20T00:01:00Z",
      });
    setApiInstance({ createComment } as unknown as ApiClient);
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), []);

    const { result } = renderHook(() => useCreateComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });

    act(() => {
      result.current.mutate({ content: "Retry me", authorId: "user-1" });
    });

    await waitFor(() =>
      expect(usePendingCommentsStore.getState().byIssue[ISSUE_ID]?.[0]?.status).toBe("failed"),
    );
    const failed = usePendingCommentsStore.getState().byIssue[ISSUE_ID]![0]!;
    expect(failed.errorMessage).toBe("timeout");
    expect(failed.content).toBe("Retry me");
    expect(failed.idempotencyKey).toEqual(expect.any(String));
    expect(failed.idempotencyKey.length).toBeGreaterThan(0);
    expect(createComment).toHaveBeenLastCalledWith(
      ISSUE_ID,
      "Retry me",
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      failed.idempotencyKey,
    );

    // Retry in-place using the same clientId and Idempotency-Key (GH #12953)
    act(() => {
      result.current.mutate({
        content: failed.content,
        clientId: failed.clientId,
        idempotencyKey: failed.idempotencyKey,
        authorId: "user-1",
      });
    });

    await waitFor(() =>
      expect(usePendingCommentsStore.getState().byIssue[ISSUE_ID]).toBeUndefined(),
    );
    expect(stableCommentKey("comment-retried-1")).toBe(failed.clientId);
    expect(
      qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID))?.map((e) => e.id),
    ).toEqual(["comment-retried-1"]);
    expect(createComment).toHaveBeenLastCalledWith(
      ISSUE_ID,
      "Retry me",
      undefined,
      undefined,
      undefined,
      undefined,
      undefined,
      failed.idempotencyKey,
    );
  });
});

describe("post-dispatch agent run refresh (MUL-11183)", () => {
  const ISSUE_ID = "issue-dispatch-1";

  it("refreshes issue tasks and working-agent caches when creating or assigning an agent issue", async () => {
    const qc = createQueryClient();
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");
    const createdAgentIssue = makeIssue(10, {
      id: ISSUE_ID,
      assignee_type: "agent",
      assignee_id: "agent-1",
      status: "todo",
    });
    const createdMemberIssue = makeIssue(11, {
      id: "issue-member-1",
      assignee_type: "member",
      assignee_id: "user-1",
      status: "todo",
    });
    const createIssue = vi
      .fn()
      .mockResolvedValueOnce(createdAgentIssue)
      .mockResolvedValueOnce(createdMemberIssue);
    const updateIssue = vi
      .fn()
      .mockResolvedValueOnce({ ...createdAgentIssue, status: "in_progress", revision: 2 })
      .mockResolvedValueOnce({ ...createdMemberIssue, title: "Renamed", revision: 2 });
    setApiInstance({ createIssue, updateIssue } as unknown as ApiClient);

    const { result: createHook } = renderHook(() => useCreateIssue(), {
      wrapper: createWrapper(qc),
    });
    await act(async () => {
      await createHook.current.mutateAsync({
        title: "Agent task",
        assignee_type: "agent",
        assignee_id: "agent-1",
      });
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueKeys.tasks(ISSUE_ID) });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceWorkingAgentsKeys.all(WS_ID) });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: agentTaskSnapshotKeys.all(WS_ID) });

    invalidateSpy.mockClear();
    await act(async () => {
      await createHook.current.mutateAsync({
        title: "Member task",
        assignee_type: "member",
        assignee_id: "user-1",
      });
    });
    expect(invalidateSpy).not.toHaveBeenCalledWith({ queryKey: issueKeys.tasks("issue-member-1") });
    expect(invalidateSpy).not.toHaveBeenCalledWith({ queryKey: workspaceWorkingAgentsKeys.all(WS_ID) });

    const { result: updateHook } = renderHook(() => useUpdateIssue(), {
      wrapper: createWrapper(qc),
    });
    invalidateSpy.mockClear();
    await act(async () => {
      await updateHook.current.mutateAsync({ id: ISSUE_ID, status: "in_progress" });
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueKeys.tasks(ISSUE_ID) });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceWorkingAgentsKeys.all(WS_ID) });

    invalidateSpy.mockClear();
    await act(async () => {
      await updateHook.current.mutateAsync({ id: "issue-member-1", title: "Renamed" });
    });
    expect(invalidateSpy).not.toHaveBeenCalledWith({ queryKey: issueKeys.tasks("issue-member-1") });
  });

  it("refreshes issue tasks and working-agent caches when a comment dispatches an agent", async () => {
    const qc = createQueryClient();
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");
    const triggeredComment: Comment = {
      ...EMPTY_COMMENT,
      id: "comment-trigger-1",
      issue_id: ISSUE_ID,
      author_type: "member",
      author_id: "user-1",
      content: "please check @Lambda",
      trigger_outcomes: [
        {
          target_type: "agent",
          target_id: "agent-1",
          status: "queued",
          reason_code: "queued",
        },
      ],
    };
    const plainComment: Comment = {
      ...EMPTY_COMMENT,
      id: "comment-plain-1",
      issue_id: ISSUE_ID,
      author_type: "member",
      author_id: "user-1",
      content: "just a note",
      trigger_outcomes: [],
    };
    const createComment = vi
      .fn()
      .mockResolvedValueOnce(triggeredComment)
      .mockResolvedValueOnce(plainComment);
    const updateComment = vi.fn().mockResolvedValueOnce(triggeredComment);
    setApiInstance({ createComment, updateComment } as unknown as ApiClient);

    const { result: createHook } = renderHook(() => useCreateComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });
    await act(async () => {
      await createHook.current.mutateAsync({ content: "please check @Lambda", optimistic: false });
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueKeys.tasks(ISSUE_ID) });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceWorkingAgentsKeys.all(WS_ID) });

    invalidateSpy.mockClear();
    await act(async () => {
      await createHook.current.mutateAsync({ content: "just a note", optimistic: false });
    });
    expect(invalidateSpy).not.toHaveBeenCalledWith({ queryKey: issueKeys.tasks(ISSUE_ID) });

    const { result: updateHook } = renderHook(() => useUpdateComment(ISSUE_ID), {
      wrapper: createWrapper(qc),
    });
    invalidateSpy.mockClear();
    await act(async () => {
      await updateHook.current.mutateAsync({
        commentId: "comment-plain-1",
        content: "please check @Lambda",
        attachmentIds: [],
      });
    });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: issueKeys.tasks(ISSUE_ID) });
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceWorkingAgentsKeys.all(WS_ID) });
  });
});
