// @vitest-environment node

import { describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import type { Issue } from "@multica/core/types";
import { sidebarIssuesOptions } from "@multica/core/issues/queries";
import { NO_PROJECT_ORDER_ID } from "@multica/core/issues/sidebar-list";
import {
  SIDEBAR_ISSUE_DRAG_PREFIX,
  SIDEBAR_ISSUE_TARGET_PREFIX,
  isSidebarIssueDrag,
  lastVisibleSidebarIssueId,
  parseSidebarIssueTargetId,
  resolveSidebarIssueDrop,
  sidebarIssueDragId,
  sidebarIssueTargetId,
  sidebarIssueTargetZoneAt,
  type SidebarIssueTargetZone,
} from "./sidebar-issue-drag";

function mk(id: string, projectId: string | null, position = 1): Issue {
  return {
    id,
    workspace_id: "ws-1",
    number: 1,
    identifier: `MUL-${id}`,
    title: id,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: projectId,
    position,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    labels: [],
    created_at: "2025-01-01T00:00:00Z",
    updated_at: "2025-01-01T00:00:00Z",
  };
}

describe("drag and target ids", () => {
  it("round-trips issue and target ids", () => {
    expect(sidebarIssueDragId("i1")).toBe(`${SIDEBAR_ISSUE_DRAG_PREFIX}i1`);
    expect(isSidebarIssueDrag(sidebarIssueDragId("i1"))).toBe(true);
    expect(isSidebarIssueDrag("proj-1")).toBe(false);

    expect(sidebarIssueTargetId("p1")).toBe(`${SIDEBAR_ISSUE_TARGET_PREFIX}p1`);
    expect(sidebarIssueTargetId(null)).toBe(`${SIDEBAR_ISSUE_TARGET_PREFIX}${NO_PROJECT_ORDER_ID}`);
    expect(parseSidebarIssueTargetId(sidebarIssueTargetId("p1"))).toBe("p1");
    expect(parseSidebarIssueTargetId(sidebarIssueTargetId(null))).toBeNull();
    expect(parseSidebarIssueTargetId("proj-1")).toBeUndefined();
    expect(parseSidebarIssueTargetId(SIDEBAR_ISSUE_TARGET_PREFIX)).toBeUndefined();
  });
});

describe("resolveSidebarIssueDrop", () => {
  it("resolves a drop on another project's target", () => {
    const issue = mk("i1", "p1");
    expect(resolveSidebarIssueDrop(sidebarIssueDragId("i1"), sidebarIssueTargetId("p2"), { issue })).toEqual({
      issue,
      targetProjectId: "p2",
    });
  });

  it("resolves a drop on the No project row to a null project", () => {
    const issue = mk("i1", "p1");
    expect(resolveSidebarIssueDrop(sidebarIssueDragId("i1"), sidebarIssueTargetId(null), { issue })).toEqual({
      issue,
      targetProjectId: null,
    });
  });

  it("treats a drop back onto the issue's own project as a no-op", () => {
    const issue = mk("i1", "p1");
    expect(resolveSidebarIssueDrop(sidebarIssueDragId("i1"), sidebarIssueTargetId("p1"), { issue })).toBeNull();
    const unfiled = mk("i2", null);
    expect(
      resolveSidebarIssueDrop(sidebarIssueDragId("i2"), sidebarIssueTargetId(null), { issue: unfiled }),
    ).toBeNull();
  });

  it("rejects non-issue drags, foreign targets and missing data", () => {
    const issue = mk("i1", "p1");
    expect(resolveSidebarIssueDrop("p1", sidebarIssueTargetId("p2"), { issue })).toBeNull();
    expect(resolveSidebarIssueDrop(sidebarIssueDragId("i1"), "p2", { issue })).toBeNull();
    expect(resolveSidebarIssueDrop(sidebarIssueDragId("i1"), sidebarIssueTargetId("p2"), undefined)).toBeNull();
    expect(resolveSidebarIssueDrop(sidebarIssueDragId("i1"), null, { issue })).toBeNull();
  });
});

describe("lastVisibleSidebarIssueId", () => {
  it("returns the highest-positioned loaded issue of the source, excluding the moved one", () => {
    const qc = new QueryClient();
    const wsId = "ws-1";
    const source = "project:p2";
    const request = sidebarIssuesOptions(wsId, source, { table: { scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" } } }, 10)
      .queryKey;
    qc.setQueryData(request, { issues: [mk("a", "p2", 1), mk("b", "p2", 5)], total: 2 });
    expect(lastVisibleSidebarIssueId(qc, wsId, source, "c")).toBe("b");
    expect(lastVisibleSidebarIssueId(qc, wsId, source, "b")).toBe("a");
  });

  it("merges entries of the same source and ignores other sources", () => {
    const qc = new QueryClient();
    const wsId = "ws-1";
    const request = (source: string, limit: number) =>
      sidebarIssuesOptions(
        wsId,
        source,
        { table: { scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" } } },
        limit,
      ).queryKey;
    qc.setQueryData(request("project:p2", 10), { issues: [mk("a", "p2", 1)], total: 3 });
    qc.setQueryData(request("project:p2", 30), { issues: [mk("a", "p2", 1), mk("b", "p2", 9)], total: 3 });
    qc.setQueryData(request("project:p3", 10), { issues: [mk("z", "p3", 100)], total: 1 });
    expect(lastVisibleSidebarIssueId(qc, wsId, "project:p2", "c")).toBe("b");
    expect(lastVisibleSidebarIssueId(qc, wsId, "project:p9", "c")).toBeNull();
  });
});

describe("sidebarIssueTargetZoneAt", () => {
  // Two project rows with the sidebar's usual gap between them: the space
  // between the rows belongs to the row above, not to nothing.
  const p2: SidebarIssueTargetZone = { id: "issue-target:p2", top: 100, bottom: 130 };
  const p3: SidebarIssueTargetZone = { id: "issue-target:p3", top: 160, bottom: 190 };
  const zones: SidebarIssueTargetZone[] = [p2, p3];

  it("keeps a project's zone open past its row: rows and gaps below it file into it", () => {
    expect(sidebarIssueTargetZoneAt(110, zones)).toBe("issue-target:p2"); // on the row
    expect(sidebarIssueTargetZoneAt(129, zones)).toBe("issue-target:p2"); // row's last pixel
    expect(sidebarIssueTargetZoneAt(145, zones)).toBe("issue-target:p2"); // below the row
  });

  it("hands the next target's top edge to the next target", () => {
    expect(sidebarIssueTargetZoneAt(160, zones)).toBe("issue-target:p3");
    expect(sidebarIssueTargetZoneAt(175, zones)).toBe("issue-target:p3");
  });

  it("answers null above the first and below the last target", () => {
    expect(sidebarIssueTargetZoneAt(99, zones)).toBeNull();
    expect(sidebarIssueTargetZoneAt(200, zones)).toBeNull();
  });

  it("sorts unordered zones by their top edge", () => {
    expect(sidebarIssueTargetZoneAt(145, [p3, p2])).toBe("issue-target:p2");
  });

  it("owns only its own row when it is the last target", () => {
    expect(sidebarIssueTargetZoneAt(110, [p2])).toBe("issue-target:p2");
    expect(sidebarIssueTargetZoneAt(135, [p2])).toBeNull();
  });

  it("answers null for no zones", () => {
    expect(sidebarIssueTargetZoneAt(110, [])).toBeNull();
  });
});
