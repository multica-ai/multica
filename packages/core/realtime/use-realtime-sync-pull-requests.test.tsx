/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { WSClient } from "../api/ws-client";
import { githubKeys } from "../github/queries";
import type { GitHubPullRequest, IssuePullRequestsResponse } from "../types";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

vi.mock("../platform/workspace-storage", () => ({
  getCurrentWsId: () => "ws-1",
  getCurrentSlug: () => "test-ws",
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));

vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

const stores = {
  authStore: Object.assign(() => ({}), {
    getState: () => ({ user: { id: "u1" } }),
    subscribe: () => () => {},
    setState: () => {},
    destroy: () => {},
  }),
} as unknown as RealtimeSyncStores;

function list(...prIds: string[]): IssuePullRequestsResponse {
  return {
    pull_requests: prIds.map((id) => ({ id }) as GitHubPullRequest),
    auto_complete: null,
  };
}

describe("useRealtimeSync — pull_request events", () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });

  afterEach(() => {
    qc.clear();
  });

  // Delivers a frame the way WSClient does: to its typed handlers and to onAny.
  function mount() {
    const handlers: Record<string, (p: unknown) => void> = {};
    const anyHandlers: ((msg: { type: string; payload: unknown }) => void)[] = [];
    const ws = {
      on: vi.fn((event: string, handler: (p: unknown) => void) => {
        handlers[event] = handler;
        return () => {};
      }),
      onAny: vi.fn((handler: (msg: { type: string; payload: unknown }) => void) => {
        anyHandlers.push(handler);
        return () => {};
      }),
      onReconnect: vi.fn(() => () => {}),
    } as unknown as WSClient;
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={qc}>{children}</QueryClientProvider>
      ),
    });
    return (type: string, payload: unknown) => {
      handlers[type]?.(payload);
      for (const handler of anyHandlers) handler({ type, payload });
    };
  }

  const issue1 = githubKeys.pullRequests("issue-1");
  const issue2 = githubKeys.pullRequests("issue-2");
  const issue3 = githubKeys.pullRequests("issue-3");
  const overview = githubKeys.workspacePullRequests("ws-1");
  const summaries = githubKeys.pullRequestSummaries("ws-1");
  const invalidated = (key: readonly unknown[]) => qc.getQueryState(key)?.isInvalidated;

  function seed() {
    qc.setQueryData(issue1, list("pr-1"));
    qc.setQueryData(issue2, list("pr-1"));
    qc.setQueryData(issue3, list("pr-9"));
    qc.setQueryData(summaries, {});
    qc.setQueryData(overview, [{ id: "pr-1" }]);
  }

  it("refreshes the named issues and the lists that show the PR, not other issues", async () => {
    const deliver = mount();
    seed();

    // issue-2 still shows pr-1 but is not named: a manual link, or a link the
    // PR's new title just dropped.
    act(() =>
      deliver("pull_request:updated", {
        pull_request: { id: "pr-1" },
        linked_issue_ids: ["issue-1"],
      }),
    );

    await waitFor(() => expect(invalidated(summaries)).toBe(true));
    expect(invalidated(overview)).toBe(true);
    expect(invalidated(issue1)).toBe(true);
    expect(invalidated(issue2)).toBe(true);
    expect(invalidated(issue3)).toBe(false);
  });

  it("drops cached overview links immediately on project access revocation", () => {
    const deliver = mount();
    seed();
    act(() => deliver("project:access_revoked", { project_id: "secret" }));
    expect(qc.getQueryData(overview)).toBeUndefined();
  });

  it("refreshes an issue named only by issue_id", async () => {
    const deliver = mount();
    seed();

    act(() => deliver("pull_request:updated", { issue_id: "issue-3" }));

    await waitFor(() => expect(invalidated(issue3)).toBe(true));
    expect(invalidated(issue1)).toBe(false);
    expect(invalidated(issue2)).toBe(false);
  });

  it("refreshes every list when the event names no issue", async () => {
    const deliver = mount();
    seed();

    act(() => deliver("pull_request:updated", { pull_request: { id: "pr-1" } }));

    await waitFor(() => expect(invalidated(issue3)).toBe(true));
    expect(invalidated(issue1)).toBe(true);
    expect(invalidated(issue2)).toBe(true);
    expect(invalidated(summaries)).toBe(true);
  });

  it("refetches an open list once for a burst of events naming it", async () => {
    const deliver = mount();
    const queryFn = vi.fn(async () => list("pr-1"));
    const observer = new QueryObserver(qc, { queryKey: issue1, queryFn });
    const unsubscribe = observer.subscribe(() => {});
    await waitFor(() => expect(queryFn).toHaveBeenCalledTimes(1));

    // Named by id and holding the PR, across several events.
    act(() => {
      deliver("pull_request:updated", { pull_request: { id: "pr-1" }, linked_issue_ids: ["issue-1"] });
      deliver("pull_request:updated", { issue_id: "issue-1", linked_issue_ids: ["issue-1"] });
      deliver("pull_request:updated", { pull_request: { id: "pr-1" }, linked_issue_ids: [] });
    });

    await waitFor(() => expect(queryFn).toHaveBeenCalledTimes(2));
    await new Promise((resolve) => setTimeout(resolve, 150));
    expect(queryFn).toHaveBeenCalledTimes(2);
    unsubscribe();
  });
});
