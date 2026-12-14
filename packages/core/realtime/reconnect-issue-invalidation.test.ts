// @vitest-environment node
import {
  focusManager,
  onlineManager,
  QueryObserver,
} from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import { ApiError, type ApiClient } from "../api/client";
import {
  issueDetailOptions,
  issueIdentifierOptions,
  issueKeys,
} from "../issues/queries";
import { createQueryClient } from "../query-client";
import type { Issue } from "../types";
import { invalidateWorkspaceIssueQueriesOnReconnect } from "./reconnect-issue-invalidation";

function makeIssue(id: string, identifier: string, title: string, status = "todo"): Issue {
  return {
    id,
    identifier,
    title,
    status,
    priority: "medium",
    workspace_id: "ws-1",
  } as Issue;
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve();
  }
}

describe("invalidateWorkspaceIssueQueriesOnReconnect", () => {
  beforeEach(() => {
    focusManager.setFocused(true);
    onlineManager.setOnline(true);
  });

  afterEach(() => {
    focusManager.setFocused(true);
    onlineManager.setOnline(true);
    vi.restoreAllMocks();
  });

  it("refetches mounted on-screen issue details (e.g. pinned sidebar items) on visible reconnect", async () => {
    const qc = createQueryClient();
    let pinnedIssue = makeIssue("pin-1", "MUL-10", "Old pinned title", "todo");
    const getIssue = vi.fn(async (id: string) => {
      if (id === "pin-1") return pinnedIssue;
      return makeIssue(id, "MUL-1", "Primary issue");
    });
    setApiInstance({ getIssue } as unknown as ApiClient);

    const pinnedObs = new QueryObserver(qc, issueDetailOptions("ws-1", "pin-1"));
    const unsubPinned = pinnedObs.subscribe(() => {});

    await vi.waitFor(() => {
      expect(pinnedObs.getCurrentResult().data?.title).toBe("Old pinned title");
    });
    expect(getIssue).toHaveBeenCalledTimes(1);

    // Issue is renamed while socket is disconnected.
    pinnedIssue = makeIssue("pin-1", "MUL-10", "Renamed pinned title", "in_progress");

    invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");

    await vi.waitFor(() => {
      expect(pinnedObs.getCurrentResult().data?.title).toBe("Renamed pinned title");
      expect(pinnedObs.getCurrentResult().data?.status).toBe("in_progress");
    });
    expect(getIssue).toHaveBeenCalledTimes(2);

    unsubPinned();
    qc.clear();
  });

  it("defers mounted detail refetches while hidden, skips online refetch while hidden, and catches up on window focus", async () => {
    const qc = createQueryClient();
    qc.mount();
    let pinnedIssue = makeIssue("pin-1", "MUL-10", "Before disconnect");
    const getIssue = vi.fn(async () => pinnedIssue);
    setApiInstance({ getIssue } as unknown as ApiClient);

    const pinnedObs = new QueryObserver(qc, issueDetailOptions("ws-1", "pin-1"));
    const unsubPinned = pinnedObs.subscribe(() => {});

    await vi.waitFor(() => {
      expect(pinnedObs.getCurrentResult().data?.title).toBe("Before disconnect");
    });
    expect(getIssue).toHaveBeenCalledTimes(1);

    // Tab becomes hidden; issue is renamed while disconnected.
    focusManager.setFocused(false);
    pinnedIssue = makeIssue("pin-1", "MUL-10", "After reconnect");

    invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
    await flushMicrotasks();

    // Still hidden: no immediate getIssue call, but cache is marked stale.
    expect(getIssue).toHaveBeenCalledTimes(1);
    expect(qc.getQueryState(issueKeys.detail("ws-1", "pin-1"))?.isInvalidated).toBe(true);

    // Browser coming back online while still hidden also skips refetch.
    onlineManager.setOnline(false);
    onlineManager.setOnline(true);
    await flushMicrotasks();
    expect(getIssue).toHaveBeenCalledTimes(1);

    // Returning to the tab triggers refetchOnWindowFocus and updates the pin.
    focusManager.setFocused(true);
    await vi.waitFor(() => {
      expect(pinnedObs.getCurrentResult().data?.title).toBe("After reconnect");
    });
    expect(getIssue).toHaveBeenCalledTimes(2);

    // Subsequent ordinary focus without an invalidation fires no extra request.
    focusManager.setFocused(false);
    focusManager.setFocused(true);
    await flushMicrotasks();
    expect(getIssue).toHaveBeenCalledTimes(2);

    unsubPinned();
    qc.unmount();
    qc.clear();
  });

  it("cancels pre-reconnect in-flight detail fetches while hidden so stale responses cannot overwrite the focus refresh", async () => {
    const qc = createQueryClient();
    qc.mount();
    let resolveSlow!: (issue: Issue) => void;
    const getIssue = vi
      .fn<(id: string) => Promise<Issue>>()
      .mockImplementationOnce(
        () =>
          new Promise<Issue>((resolve) => {
            resolveSlow = resolve;
          }),
      )
      .mockResolvedValueOnce(makeIssue("pin-1", "MUL-10", "Fresh after focus"));
    setApiInstance({ getIssue } as unknown as ApiClient);

    const obs = new QueryObserver(qc, issueDetailOptions("ws-1", "pin-1"));
    const unsub = obs.subscribe(() => {});
    expect(getIssue).toHaveBeenCalledTimes(1);

    // Tab hides while initial request is still in flight; WS reconnects.
    focusManager.setFocused(false);
    invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
    await flushMicrotasks();

    // Pre-reconnect response arrives late; must not populate stale data or block focus catch-up.
    resolveSlow(makeIssue("pin-1", "MUL-10", "Stale pre-reconnect"));
    await flushMicrotasks();
    expect(getIssue).toHaveBeenCalledTimes(1);

    focusManager.setFocused(true);
    await vi.waitFor(() => {
      expect(obs.getCurrentResult().data?.title).toBe("Fresh after focus");
    });
    expect(getIssue).toHaveBeenCalledTimes(2);

    unsub();
    qc.unmount();
    qc.clear();
  });

  it("skips resolved route aliases and resolved autolink identifiers while refreshing canonical details, lists, and unresolved identifiers", async () => {
    const qc = createQueryClient();
    const fetched: string[] = [];

    const canonicalIssue = makeIssue("uuid-1", "MUL-123", "Canonical title");
    const getIssue = vi.fn(async (id: string) => {
      fetched.push(`detail:${id}`);
      if (id === "MUL-999") return makeIssue("uuid-999", "MUL-999", "Newly created");
      return canonicalIssue;
    });
    setApiInstance({ getIssue } as unknown as ApiClient);

    // Seed and subscribe to:
    // 1. Canonical detail (UUID) -> MUST refetch
    // 2. Resolved route alias detail ("MUL-123" -> id: "uuid-1") -> MUST NOT refetch
    // 3. Resolved identifier autolink ("MUL-123" -> id: "uuid-1") -> MUST NOT refetch
    // 4. Unresolved identifier autolink ("MUL-999" -> null) -> MUST refetch
    // 5. Issue list -> MUST refetch
    // 6. Unmounted/inactive canonical detail -> marked stale, MUST NOT refetch
    qc.setQueryData(issueKeys.detail("ws-1", "uuid-1"), canonicalIssue);
    qc.setQueryData(issueKeys.detail("ws-1", "MUL-123"), canonicalIssue);
    qc.setQueryData(issueKeys.identifier("ws-1", "MUL-123"), canonicalIssue);
    qc.setQueryData(issueKeys.identifier("ws-1", "MUL-999"), null);
    qc.setQueryData(issueKeys.list("ws-1"), []);
    qc.setQueryData(
      issueKeys.detail("ws-1", "uuid-inactive"),
      makeIssue("uuid-inactive", "MUL-2", "Inactive"),
    );

    const listObs = new QueryObserver(qc, {
      queryKey: issueKeys.list("ws-1"),
      queryFn: async () => {
        fetched.push("list");
        return [];
      },
    });
    const canonicalObs = new QueryObserver(qc, issueDetailOptions("ws-1", "uuid-1"));
    const aliasObs = new QueryObserver(qc, issueDetailOptions("ws-1", "MUL-123"));
    const resolvedIdentObs = new QueryObserver(qc, issueIdentifierOptions("ws-1", "MUL-123"));
    const unresolvedIdentObs = new QueryObserver(qc, issueIdentifierOptions("ws-1", "MUL-999"));

    const unsubs = [
      listObs.subscribe(() => {}),
      canonicalObs.subscribe(() => {}),
      aliasObs.subscribe(() => {}),
      resolvedIdentObs.subscribe(() => {}),
      unresolvedIdentObs.subscribe(() => {}),
    ];
    await flushMicrotasks();
    fetched.length = 0;

    invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");

    await vi.waitFor(() => {
      expect(fetched).toContain("list");
      expect(fetched).toContain("detail:uuid-1");
      expect(fetched).toContain("detail:MUL-999");
    });
    await flushMicrotasks();

    expect(fetched).not.toContain("detail:MUL-123");
    expect(fetched).not.toContain("detail:uuid-inactive");
    expect(qc.getQueryState(issueKeys.detail("ws-1", "MUL-123"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.identifier("ws-1", "MUL-123"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.detail("ws-1", "uuid-inactive"))?.isInvalidated).toBe(true);

    unsubs.forEach((unsub) => unsub());
    qc.clear();
  });

  it("does not refetch terminal 404 details on reconnect or window focus", async () => {
    const qc = createQueryClient();
    qc.setDefaultOptions({ queries: { staleTime: Infinity, retry: false } });
    qc.mount();
    const getIssue = vi.fn().mockRejectedValue(new ApiError("not found", 404, "Not Found"));
    setApiInstance({ getIssue } as unknown as ApiClient);

    const obs = new QueryObserver(qc, issueDetailOptions("ws-1", "MUL-404"));
    const unsub = obs.subscribe(() => {});

    await vi.waitFor(() => {
      expect(obs.getCurrentResult().isError).toBe(true);
    });
    expect(getIssue).toHaveBeenCalledTimes(1);

    invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
    focusManager.setFocused(false);
    focusManager.setFocused(true);
    await flushMicrotasks();

    expect(getIssue).toHaveBeenCalledTimes(1);

    unsub();
    qc.unmount();
    qc.clear();
  });
});
