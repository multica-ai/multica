/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { issueKeys } from "../issues/queries";
import {
  getActivePrimaryIssueDetailIds,
  invalidateWorkspaceIssueQueriesOnReconnect,
  registerPrimaryIssueDetail,
  resetPrimaryIssueDetailRegistryForTests,
  useRegisterPrimaryIssueDetail,
} from "./reconnect-issue-invalidation";

function IssueObserver({
  queryKey,
  queryFn,
}: {
  queryKey: readonly unknown[];
  queryFn: () => Promise<unknown>;
}) {
  useQuery({ queryKey, queryFn, staleTime: Infinity });
  return null;
}

function PrimaryDetailView({ wsId, issueId }: { wsId: string; issueId: string }) {
  useRegisterPrimaryIssueDetail(wsId, issueId);
  return null;
}

describe("reconnect-issue-invalidation", () => {
  afterEach(() => {
    cleanup();
    resetPrimaryIssueDetailRegistryForTests();
  });

  it("reference-counts overlapping primary issue registrations per workspace", () => {
    const releaseA1 = registerPrimaryIssueDetail("ws-1", "issue-1");
    const releaseA2 = registerPrimaryIssueDetail("ws-1", "issue-1");
    const releaseB = registerPrimaryIssueDetail("ws-2", "issue-2");

    expect(Array.from(getActivePrimaryIssueDetailIds("ws-1"))).toEqual(["issue-1"]);
    expect(Array.from(getActivePrimaryIssueDetailIds("ws-2"))).toEqual(["issue-2"]);

    // First release keeps the entry active because a second view still holds it.
    releaseA1();
    releaseA1(); // idempotent
    expect(Array.from(getActivePrimaryIssueDetailIds("ws-1"))).toEqual(["issue-1"]);

    // Second release clears ws-1 without affecting ws-2.
    releaseA2();
    expect(getActivePrimaryIssueDetailIds("ws-1").size).toBe(0);
    expect(Array.from(getActivePrimaryIssueDetailIds("ws-2"))).toEqual(["issue-2"]);

    releaseB();
    expect(getActivePrimaryIssueDetailIds("ws-2").size).toBe(0);
  });

  it("refetches lists and active primary detail views while only marking other details stale", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    const listFn = vi.fn(async () => []);
    const activeDetailFn = vi.fn(async () => ({ id: "issue-active" }));
    const pinnedDetailFn = vi.fn(async () => ({ id: "issue-pinned" }));
    const aliasDetailFn = vi.fn(async () => ({ id: "issue-active" }));
    const identifierFn = vi.fn(async () => "ENG-42");
    const otherWsDetailFn = vi.fn(async () => ({ id: "issue-other-ws" }));

    render(
      <QueryClientProvider client={qc}>
        <PrimaryDetailView wsId="ws-1" issueId="issue-active" />
        <IssueObserver queryKey={issueKeys.list("ws-1")} queryFn={listFn} />
        <IssueObserver queryKey={issueKeys.detail("ws-1", "issue-active")} queryFn={activeDetailFn} />
        <IssueObserver queryKey={issueKeys.detail("ws-1", "issue-pinned")} queryFn={pinnedDetailFn} />
        <IssueObserver queryKey={issueKeys.detail("ws-1", "ENG-42")} queryFn={aliasDetailFn} />
        <IssueObserver queryKey={issueKeys.identifier("ws-1", "issue-active")} queryFn={identifierFn} />
        <IssueObserver queryKey={issueKeys.detail("ws-2", "issue-other-ws")} queryFn={otherWsDetailFn} />
      </QueryClientProvider>,
    );

    await act(async () => {
      await Promise.resolve();
    });

    listFn.mockClear();
    activeDetailFn.mockClear();
    pinnedDetailFn.mockClear();
    aliasDetailFn.mockClear();
    identifierFn.mockClear();
    otherWsDetailFn.mockClear();

    await act(async () => {
      invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
      await Promise.resolve();
    });

    // Lists and active primary detail refetch immediately.
    expect(listFn).toHaveBeenCalledTimes(1);
    expect(activeDetailFn).toHaveBeenCalledTimes(1);

    // Secondary detail caches (e.g. Pinned, chips, identifier aliases) are marked stale
    // without triggering an immediate refetch storm.
    expect(pinnedDetailFn).not.toHaveBeenCalled();
    expect(aliasDetailFn).not.toHaveBeenCalled();
    expect(qc.getQueryState(issueKeys.detail("ws-1", "issue-pinned"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.detail("ws-1", "ENG-42"))?.isInvalidated).toBe(true);

    // Immutable identifier lookups and other workspaces stay untouched.
    expect(identifierFn).not.toHaveBeenCalled();
    expect(qc.getQueryState(issueKeys.identifier("ws-1", "issue-active"))?.isInvalidated).toBe(false);
    expect(otherWsDetailFn).not.toHaveBeenCalled();
    expect(qc.getQueryState(issueKeys.detail("ws-2", "issue-other-ws"))?.isInvalidated).toBe(false);
  });
});
