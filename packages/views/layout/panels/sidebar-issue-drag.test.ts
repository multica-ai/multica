// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { Issue } from "@multica/core/types";
import { NO_PROJECT_ORDER_ID } from "@multica/core/issues/sidebar-list";
import {
  SIDEBAR_ISSUE_DRAG_PREFIX,
  SIDEBAR_ISSUE_TARGET_PREFIX,
  isSidebarIssueDrag,
  parseSidebarIssueTargetId,
  resolveSidebarIssueDrop,
  sidebarIssueDragId,
  sidebarIssueTargetId,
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


