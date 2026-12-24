/**
 * @vitest-environment jsdom
 */
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { Issue, IssuePropertiesResponse, IssueTableRowsResponse } from "../types";
import { issueKeys, issueTableRowPageOptions } from "../issues/queries";
import { patchIssueProperties } from "../issues/ws-updaters";
import { useSetIssueProperty, useUnsetIssueProperty } from "./mutations";
import { propertyKeys } from "./queries";

vi.mock("../hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const issue: Issue = {
  id: "issue-1",
  workspace_id: "ws-1",
  number: 1,
  identifier: "MUL-1",
  title: "Estimate",
  description: null,
  status: "todo",
  priority: "none",
  assignee_type: null,
  assignee_id: null,
  creator_type: "member",
  creator_id: "member-1",
  parent_issue_id: null,
  project_id: null,
  position: 1,
  stage: null,
  start_date: null,
  due_date: null,
  labels: [],
  metadata: {},
  properties: { estimate: 1 },
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function wrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

describe("issue property mutations", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each(["set", "unset"] as const)("rolls back only the rejected %s in a table-only cache", async (operation) => {
    const qc = new QueryClient();
    const { queryKey } = issueTableRowPageOptions("ws-1", {
      query: {
        scope: { kind: "workspace" },
        filters: {},
        sort: { field: "position", direction: "asc" },
      },
      group: { kind: "none" },
      group_key: null,
      hierarchy: { enabled: false },
      parent_id: null,
    });
    const page: IssueTableRowsResponse = {
      query_fingerprint: "table",
      group_key: null,
      parent_id: null,
      total: 1,
      branch_total: 1,
      next_cursor: null,
      rows: [{
        issue: { ...issue, properties: { estimate: 1, environment: "staging" } },
        direct_child_count: 0,
      }],
    };
    qc.setQueryData(queryKey, page);
    const properties = () => qc.getQueryData(queryKey)?.rows[0]?.issue.properties;
    const stale = deferred<IssueTableRowsResponse>();
    const refetch = qc.fetchQuery({ queryKey, queryFn: () => stale.promise }).catch(() => undefined);
    const write = deferred<void>();
    const rejectWrite = async () => {
      await write.promise;
      throw new Error("Property write rejected");
    };
    setApiInstance({
      setIssueProperty: rejectWrite,
      unsetIssueProperty: rejectWrite,
    } as unknown as ApiClient);
    const { result } = renderHook(() => ({
      set: useSetIssueProperty(),
      unset: useUnsetIssueProperty(),
    }), { wrapper: wrapper(qc) });

    const target = { issueId: issue.id, propertyId: "estimate" };
    act(() => {
      if (operation === "set") result.current.set.mutate({ ...target, value: 2 });
      else result.current.unset.mutate(target);
    });
    const optimistic = operation === "set"
      ? { environment: "staging", estimate: 2 }
      : { environment: "staging" };
    await waitFor(() => expect(properties()).toEqual(optimistic));
    stale.resolve(page);
    await refetch;
    expect(properties()).toEqual(optimistic);

    // An unrelated change arrives while the write is pending.
    patchIssueProperties(qc, "ws-1", issue.id, {
      ...properties(),
      environment: "production",
    });
    await act(async () => write.resolve());
    await waitFor(() => expect(result.current[operation].isError).toBe(true));
    expect(properties()).toEqual({ estimate: 1, environment: "production" });
    expect(qc.getQueryState(queryKey)?.isInvalidated).toBe(true);
    qc.clear();
  });

  it("keeps an optimistic children-cache patch when an older fetch resolves late", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const parentId = "parent-1";
    const childKey = issueKeys.children("ws-1", parentId);
    const child = {
      ...issue,
      parent_issue_id: parentId,
      properties: { estimate: 1, environment: "staging" },
    };
    qc.setQueryData<Issue[]>(childKey, [child]);

    const staleChildren = deferred<Issue[]>();
    const staleFetch = qc
      .fetchQuery({
        queryKey: childKey,
        queryFn: () => staleChildren.promise,
      })
      .catch(() => undefined);
    await waitFor(() =>
      expect(qc.getQueryState(childKey)?.fetchStatus).toBe("fetching"),
    );

    const write = deferred<IssuePropertiesResponse>();
    setApiInstance({
      setIssueProperty: vi.fn(() => write.promise),
    } as unknown as ApiClient);

    const { result } = renderHook(() => useSetIssueProperty(), {
      wrapper: wrapper(qc),
    });
    act(() => {
      result.current.mutate({
        issueId: issue.id,
        propertyId: "estimate",
        value: 2,
      });
    });

    await waitFor(() =>
      expect(qc.getQueryData<Issue[]>(childKey)?.[0]?.properties).toEqual({
        estimate: 2,
        environment: "staging",
      }),
    );

    // Resolve the response captured before the mutation. cancelQueries must
    // keep it from restoring estimate=1 while the write is still pending.
    staleChildren.resolve([child]);
    await staleFetch;
    expect(qc.getQueryData<Issue[]>(childKey)?.[0]?.properties).toEqual({
      estimate: 2,
      environment: "staging",
    });

    await act(async () => {
      write.resolve({
        properties: { estimate: 2, environment: "staging" },
      });
    });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    qc.clear();
  });

  it("does not refetch a property window before the mutation commits", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const flatKey = issueKeys.flat(
      "ws-1",
      "workspace:all",
      {},
      { sort_by: "property:estimate", properties: { estimate: ["2"] } },
    );
    qc.setQueryData(flatKey, {
      pages: [{ issues: [issue], total: 1 }],
      pageParams: [0],
    });

    let resolveWrite!: (value: IssuePropertiesResponse) => void;
    const setIssueProperty = vi.fn(
      () =>
        new Promise<IssuePropertiesResponse>((resolve) => {
          resolveWrite = resolve;
        }),
    );
    setApiInstance({ setIssueProperty } as unknown as ApiClient);

    const { result } = renderHook(() => useSetIssueProperty(), {
      wrapper: wrapper(qc),
    });
    act(() => {
      result.current.mutate({
        issueId: issue.id,
        propertyId: "estimate",
        value: 2,
      });
    });

    await waitFor(() =>
      expect(
        qc.getQueryData<{ pages: { issues: Issue[] }[] }>(flatKey)?.pages[0]
          ?.issues[0]?.properties.estimate,
      ).toBe(2),
    );
    expect(qc.getQueryState(flatKey)?.isInvalidated).toBe(false);

    await act(async () => {
      resolveWrite({ properties: { estimate: 2 } });
    });
    await waitFor(() =>
      expect(qc.getQueryState(flatKey)?.isInvalidated).toBe(true),
    );
    qc.clear();
  });

  // Every issue surface observes the plain catalog; refetching it on each
  // value write made bulk edits fan out into workspace-wide usage scans.
  it("invalidates only the counted catalog when a value write settles", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const empty = { properties: [], total: 0 };
    qc.setQueryData(propertyKeys.list("ws-1"), empty);
    qc.setQueryData(propertyKeys.list("ws-1", true), empty);
    qc.setQueryData(propertyKeys.withUsage("ws-1"), empty);
    setApiInstance({
      setIssueProperty: vi.fn().mockResolvedValue({ properties: { estimate: 3 } }),
    } as unknown as ApiClient);

    const { result } = renderHook(() => useSetIssueProperty(), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync({ issueId: issue.id, propertyId: "estimate", value: 3 });
    });

    await waitFor(() =>
      expect(qc.getQueryState(propertyKeys.withUsage("ws-1"))?.isInvalidated).toBe(true),
    );
    expect(qc.getQueryState(propertyKeys.list("ws-1"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(propertyKeys.list("ws-1", true))?.isInvalidated).toBe(false);
    qc.clear();
  });
});
