// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import type { IssueSummary } from "../types";
import { issueKeys } from "./queries";
import {
  applyIssueSummaryProjections,
  createBatchSummaryProjectionCollector,
  invalidateIssueSummaryProjections,
  removeIssueSummaryProjections,
  rollbackIssueSummaryProjections,
} from "./projection-sync";

function makeSummary(overrides: Partial<IssueSummary> = {}): IssueSummary {
  return {
    id: "issue-1",
    workspace_id: "ws-1",
    number: 10,
    identifier: "ENG-10",
    title: "Original title",
    status: "todo",
    status_category: "unstarted",
    status_name: "",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    project_id: null,
    revision: 2,
    ...overrides,
  };
}

describe("issue summary projection sync", () => {
  it("patches and rolls back summary and matching identifier caches while honoring acceptCurrent", () => {
    const qc = new QueryClient();
    const initial = makeSummary();
    qc.setQueryData(issueKeys.summary("ws-1", "issue-1"), initial);
    qc.setQueryData(issueKeys.identifier("ws-1", "ENG-10"), initial);
    qc.setQueryData(issueKeys.identifier("ws-1", "ENG-99"), makeSummary({ id: "issue-2", identifier: "ENG-99" }));

    // Stale revision rejected by acceptCurrent leaves cache untouched.
    const rejected = applyIssueSummaryProjections(
      qc,
      "ws-1",
      "issue-1",
      { title: "Stale title", revision: 1 },
      (cur) => (cur.revision ?? 0) < 1,
    );
    expect(rejected.entries).toHaveLength(0);
    expect(qc.getQueryData<IssueSummary>(issueKeys.summary("ws-1", "issue-1"))?.title).toBe("Original title");

    // Accepted patch updates both summary and identifier caches.
    const snap = applyIssueSummaryProjections(
      qc,
      "ws-1",
      "issue-1",
      { title: "Updated title", status: "done", revision: 3 },
      () => true,
    );
    expect(qc.getQueryData<IssueSummary>(issueKeys.summary("ws-1", "issue-1"))).toMatchObject({
      title: "Updated title",
      status: "done",
      revision: 3,
    });
    expect(qc.getQueryData<IssueSummary>(issueKeys.identifier("ws-1", "ENG-10"))).toMatchObject({
      title: "Updated title",
      status: "done",
      revision: 3,
    });
    expect(qc.getQueryData<IssueSummary>(issueKeys.identifier("ws-1", "ENG-99"))?.title).toBe("Original title");

    // Rollback restores both caches cleanly.
    rollbackIssueSummaryProjections(qc, snap);
    expect(qc.getQueryData<IssueSummary>(issueKeys.summary("ws-1", "issue-1"))?.title).toBe("Original title");
    expect(qc.getQueryData<IssueSummary>(issueKeys.identifier("ws-1", "ENG-10"))?.title).toBe("Original title");
  });

  it("preserves first-wins snapshots across batch collector and supports invalidation & removal", () => {
    const qc = new QueryClient();
    qc.setQueryData(issueKeys.summary("ws-1", "issue-1"), makeSummary({ title: "V1" }));
    qc.setQueryData(issueKeys.identifier("ws-1", "ENG-10"), makeSummary({ title: "V1" }));

    const collector = createBatchSummaryProjectionCollector();
    collector.capture(applyIssueSummaryProjections(qc, "ws-1", "issue-1", { title: "V2" }, () => true));
    collector.capture(applyIssueSummaryProjections(qc, "ws-1", "issue-1", { title: "V3" }, () => true));
    expect(qc.getQueryData<IssueSummary>(issueKeys.summary("ws-1", "issue-1"))?.title).toBe("V3");

    rollbackIssueSummaryProjections(qc, collector.finish());
    expect(qc.getQueryData<IssueSummary>(issueKeys.summary("ws-1", "issue-1"))?.title).toBe("V1");

    invalidateIssueSummaryProjections(qc, "ws-1", ["issue-1"]);
    expect(qc.getQueryState(issueKeys.summary("ws-1", "issue-1"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.identifier("ws-1", "ENG-10"))?.isInvalidated).toBe(true);

    removeIssueSummaryProjections(qc, "ws-1", "issue-1");
    expect(qc.getQueryData(issueKeys.summary("ws-1", "issue-1"))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.identifier("ws-1", "ENG-10"))).toBeUndefined();
  });
});
