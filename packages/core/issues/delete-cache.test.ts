import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it } from "vitest";

import { flushCoalescedRefresh } from "../realtime/coalesced-refresh";
import { cleanupDeletedIssueCaches } from "./delete-cache";
import { issueKeys } from "./queries";
import { useRecentIssuesStore } from "./stores/recent-issues-store";

const WS_ID = "ws-a";

beforeEach(() => {
  useRecentIssuesStore.setState({ byWorkspace: {} });
});

describe("cleanupDeletedIssueCaches — recent issues store", () => {
  it("removes the deleted issue from the recent issues bucket", () => {
    const { recordVisit } = useRecentIssuesStore.getState();
    recordVisit(WS_ID, "issue-1");
    recordVisit(WS_ID, "issue-2");

    const qc = new QueryClient();
    cleanupDeletedIssueCaches(qc, WS_ID, "issue-1");

    const ids = useRecentIssuesStore
      .getState()
      .byWorkspace[WS_ID]?.map((e) => e.id);
    expect(ids).toEqual(["issue-2"]);
  });

  it("does not touch the recent bucket of an unrelated workspace", () => {
    const { recordVisit } = useRecentIssuesStore.getState();
    recordVisit(WS_ID, "issue-1");
    recordVisit("ws-b", "issue-1");

    const qc = new QueryClient();
    cleanupDeletedIssueCaches(qc, WS_ID, "issue-1");

    const state = useRecentIssuesStore.getState().byWorkspace;
    expect(state[WS_ID]).toBeUndefined();
    expect(state["ws-b"]?.map((e) => e.id)).toEqual(["issue-1"]);
  });

  it("still removes the cached detail query for the deleted issue", () => {
    const qc = new QueryClient();
    qc.setQueryData(issueKeys.detail(WS_ID, "issue-1"), { id: "issue-1" });
    qc.setQueryData(issueKeys.tree(WS_ID, "issue-1"), { root_id: "issue-1" });

    cleanupDeletedIssueCaches(qc, WS_ID, "issue-1");

    expect(qc.getQueryData(issueKeys.detail(WS_ID, "issue-1"))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.tree(WS_ID, "issue-1"))).toBeUndefined();
  });

  it("refreshes the trees still showing the deleted issue", async () => {
    const qc = new QueryClient();
    const tree = (id: string, nodeIds: string[]) => ({
      root_id: id,
      current_id: id,
      nodes: nodeIds.map((nodeId) => ({ id: nodeId })),
      truncated: false,
    });
    qc.setQueryData(issueKeys.tree(WS_ID, "issue-2"), tree("issue-2", ["issue-2", "issue-1"]));
    qc.setQueryData(issueKeys.tree(WS_ID, "issue-3"), tree("issue-3", ["issue-3"]));

    cleanupDeletedIssueCaches(qc, WS_ID, "issue-1");
    await flushCoalescedRefresh(qc, WS_ID);

    expect(qc.getQueryState(issueKeys.tree(WS_ID, "issue-2"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.tree(WS_ID, "issue-3"))?.isInvalidated).toBe(false);
  });
});
