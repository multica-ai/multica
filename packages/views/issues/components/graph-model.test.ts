// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Issue } from "@multica/core/types";
import { buildIssueGraph, matchGraphNodes } from "./graph-model";

function makeIssue(
  overrides: Partial<Issue> & Pick<Issue, "id" | "identifier" | "title" | "status">,
): Issue {
  return {
    workspace_id: "ws-1",
    number: 1,
    description: null,
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: "proj-1",
    position: 0,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

const ALL_VISIBLE = {
  showDependencies: true,
  showParentChild: true,
  showDuplicates: true,
  showOrphans: true,
};

describe("buildIssueGraph", () => {
  it("extracts dependency, parent-child, and duplicate edges with expected directions", () => {
    const parent = makeIssue({
      id: "parent-1",
      identifier: "SZ-1",
      title: "Root initiative",
      status: "in_progress",
    });
    const childA = makeIssue({
      id: "child-a",
      identifier: "SZ-2",
      title: "Stage 1 task",
      status: "todo",
      parent_issue_id: parent.id,
      stage: 1,
    });
    const childB = makeIssue({
      id: "child-b",
      identifier: "SZ-3",
      title: "Stage 2 task",
      status: "todo",
      parent_issue_id: parent.id,
      stage: 2,
      blocked_count: 1,
      blocked_by: [
        {
          id: childA.id,
          identifier: childA.identifier,
          title: childA.title,
          status: childA.status,
          via: "stage",
          closed: false,
        },
      ],
    });
    const dup = makeIssue({
      id: "dup-1",
      identifier: "SZ-4",
      title: "Duplicate of stage 1",
      status: "cancelled",
      duplicate_of: {
        id: childA.id,
        identifier: childA.identifier,
        title: childA.title,
        status: childA.status,
      },
    });
    const orphan = makeIssue({
      id: "orphan-1",
      identifier: "SZ-5",
      title: "Standalone issue",
      status: "backlog",
    });

    const graph = buildIssueGraph([parent, childA, childB, dup, orphan], ALL_VISIBLE);

    expect(graph.totalIssueCount).toBe(5);
    expect(graph.nodes).toHaveLength(5);
    expect(graph.edgeCounts).toEqual({
      dependency: 1,
      parent: 2,
      duplicate: 1,
    });

    expect(graph.edges).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          kind: "dependency",
          source: childA.id,
          target: childB.id,
          via: "stage",
          closed: false,
        }),
        expect.objectContaining({
          kind: "parent",
          source: parent.id,
          target: childA.id,
          stage: 1,
        }),
        expect.objectContaining({
          kind: "parent",
          source: parent.id,
          target: childB.id,
          stage: 2,
        }),
        expect.objectContaining({
          kind: "duplicate",
          source: dup.id,
          target: childA.id,
        }),
      ]),
    );

    // Hub node (childA has 3 connections) gets a larger radius than an isolated node.
    const hubNode = graph.nodeById.get(childA.id)!;
    const orphanNode = graph.nodeById.get(orphan.id)!;
    expect(hubNode.degree).toBe(3);
    expect(hubNode.dependencyOut).toBe(1);
    expect(orphanNode.degree).toBe(0);
    expect(hubNode.radius).toBeGreaterThan(orphanNode.radius);
    expect(graph.nodeById.get(childB.id)!.isBlocked).toBe(true);
  });

  it("materializes external nodes for cross-project or filtered-out targets and drops them when edge type is disabled", () => {
    const waiting = makeIssue({
      id: "issue-a",
      identifier: "SZ-10",
      title: "Waiting on external blocker",
      status: "todo",
      blocked_count: 1,
      blocked_by: [
        {
          id: "ext-blocker",
          identifier: "EXT-1",
          title: "Upstream API",
          status: "in_progress",
          via: "manual",
          closed: false,
        },
      ],
    });
    const dup = makeIssue({
      id: "issue-b",
      identifier: "SZ-11",
      title: "Duplicate of external original",
      status: "cancelled",
      duplicate_of: {
        id: "ext-orig",
        identifier: "EXT-2",
        title: "Canonical issue",
        status: "done",
      },
    });

    const full = buildIssueGraph([waiting, dup], ALL_VISIBLE);
    expect(full.nodeById.get("ext-blocker")?.isExternal).toBe(true);
    expect(full.nodeById.get("ext-orig")?.isExternal).toBe(true);
    expect(full.edges).toHaveLength(2);

    const noDeps = buildIssueGraph([waiting, dup], {
      ...ALL_VISIBLE,
      showDependencies: false,
    });
    expect(noDeps.nodeById.has("ext-blocker")).toBe(false);
    expect(noDeps.nodeById.has("ext-orig")).toBe(true);
    expect(noDeps.edgeCounts.dependency).toBe(1);
    expect(noDeps.edges).toHaveLength(1);
  });

  it("ignores duplicate_of on non-cancelled issues and skips self-loops", () => {
    const reopened = makeIssue({
      id: "reopened-1",
      identifier: "SZ-20",
      title: "Reopened issue",
      status: "todo",
      duplicate_of: {
        id: "orig-1",
        identifier: "SZ-21",
        title: "Original",
        status: "todo",
      },
      blocked_by: [
        {
          id: "reopened-1",
          identifier: "SZ-20",
          title: "Self loop",
          status: "todo",
          via: "manual",
          closed: false,
        },
      ],
    });
    const orig = makeIssue({
      id: "orig-1",
      identifier: "SZ-21",
      title: "Original",
      status: "todo",
    });

    const graph = buildIssueGraph([reopened, orig], ALL_VISIBLE);
    expect(graph.edges).toHaveLength(0);
    expect(graph.edgeCounts).toEqual({ dependency: 0, parent: 0, duplicate: 0 });
  });

  it("assigns distinct pair indices to parallel edges between the same two issues", () => {
    const a = makeIssue({
      id: "a",
      identifier: "SZ-30",
      title: "Parent and blocker",
      status: "in_progress",
    });
    const b = makeIssue({
      id: "b",
      identifier: "SZ-31",
      title: "Child blocked by parent",
      status: "todo",
      parent_issue_id: a.id,
      blocked_count: 1,
      blocked_by: [
        {
          id: a.id,
          identifier: a.identifier,
          title: a.title,
          status: a.status,
          via: "manual",
          closed: false,
        },
      ],
    });

    const graph = buildIssueGraph([a, b], ALL_VISIBLE);
    expect(graph.edges).toHaveLength(2);
    expect(graph.edges.map((e) => e.pairCount)).toEqual([2, 2]);
    expect(graph.edges.map((e) => e.pairIndex).sort()).toEqual([0, 1]);
  });

  it("hides isolated issues and reports hiddenOrphanCount when showOrphans is false", () => {
    const a = makeIssue({ id: "a", identifier: "SZ-40", title: "Root", status: "todo" });
    const b = makeIssue({
      id: "b",
      identifier: "SZ-41",
      title: "Child",
      status: "todo",
      parent_issue_id: a.id,
    });
    const isolated = makeIssue({ id: "c", identifier: "SZ-42", title: "Alone", status: "todo" });

    const graph = buildIssueGraph([a, b, isolated], {
      ...ALL_VISIBLE,
      showOrphans: false,
    });

    expect(graph.nodes.map((n) => n.id).sort()).toEqual(["a", "b"]);
    expect(graph.hiddenOrphanCount).toBe(1);
  });

  it("matches nodes case-insensitively by identifier or title", () => {
    const a = makeIssue({ id: "a", identifier: "SZ-70", title: "Interactive Graph View", status: "in_progress" });
    const b = makeIssue({ id: "b", identifier: "SZ-71", title: "Billing invoice", status: "todo" });
    const graph = buildIssueGraph([a, b], ALL_VISIBLE);

    expect([...matchGraphNodes(graph.nodes, "sz-70")]).toEqual(["a"]);
    expect([...matchGraphNodes(graph.nodes, "GRAPH")]).toEqual(["a"]);
    expect([...matchGraphNodes(graph.nodes, "   ")]).toEqual([]);
  });
});
