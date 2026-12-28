// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { IssueTreeNode, IssueTreeResponse } from "@multica/core/types";
import {
  buildIssueTreeModel,
  computeDefaultCollapsedIds,
  computeFitZoom,
  computeOpeningZoom,
  DESKTOP_TREE_METRICS,
  getTreeLayoutMetrics,
  layoutIssueTree,
  NARROW_TREE_METRICS,
} from "./issue-tree-layout";

function makeNode(
  id: string,
  parentId: string | null,
  status = "todo",
  number = 1,
): IssueTreeNode {
  return {
    id,
    workspace_id: "ws-1",
    number,
    identifier: `TES-${number}`,
    title: `Task ${id}`,
    status,
    status_category:
      status === "done"
        ? "done"
        : status === "cancelled"
          ? "closed"
          : status === "in_progress"
            ? "started"
            : "unstarted",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    parent_issue_id: parentId,
    project_id: null,
    stage: null,
  };
}

describe("issue-tree-layout", () => {
  it("lays out a single isolated node", () => {
    const response: IssueTreeResponse = {
      root_id: "a",
      current_id: "a",
      nodes: [makeNode("a", null, "in_progress", 1)],
      truncated: false,
    };
    const model = buildIssueTreeModel(response)!;
    const layout = layoutIssueTree(model.root, new Set());
    expect(layout.visibleCount).toBe(1);
    expect(layout.maxDepth).toBe(0);
    expect(layout.edges).toHaveLength(0);
    expect(layout.currentNode?.model.data.id).toBe("a");
    expect(layout.nodes[0]).toMatchObject({
      x: DESKTOP_TREE_METRICS.padLeft,
      y: DESKTOP_TREE_METRICS.padTop,
      depth: 0,
    });
  });

  it("grows rightward, centers parents beside their children and stacks siblings without overlap", () => {
    const response: IssueTreeResponse = {
      root_id: "root",
      current_id: "g2",
      nodes: [
        makeNode("root", null, "in_progress", 1),
        makeNode("c1", "root", "done", 2),
        makeNode("c2", "root", "in_progress", 3),
        makeNode("g1", "c2", "todo", 4),
        makeNode("g2", "c2", "in_progress", 5),
      ],
      truncated: false,
    };
    const model = buildIssueTreeModel(response)!;
    const layout = layoutIssueTree(model.root, new Set());
    expect(layout.visibleCount).toBe(5);
    expect(layout.maxDepth).toBe(2);

    const byId = new Map(layout.nodes.map((n) => [n.model.data.id, n]));
    // c1 is leaf 0, g1 is leaf 1, g2 is leaf 2 -> c2 centered between g1 and g2
    expect(byId.get("c2")!.y).toBe((byId.get("g1")!.y + byId.get("g2")!.y) / 2);
    // root centered between c1 and c2
    expect(byId.get("root")!.y).toBe((byId.get("c1")!.y + byId.get("c2")!.y) / 2);

    // Each level is one column to the right of its parent
    const { nodeWidth, nodeHeight, gapX, gapY, padLeft, padRight, padTop, padBottom } =
      DESKTOP_TREE_METRICS;
    for (const node of layout.nodes) {
      expect(node.x).toBe(padLeft + node.depth * (nodeWidth + gapX));
    }
    expect(layout.width).toBe(padLeft + 3 * nodeWidth + 2 * gapX + padRight);
    expect(layout.height).toBe(padTop + 3 * nodeHeight + 2 * gapY + padBottom);

    // No pair of nodes at the same depth overlaps vertically
    const byDepth = new Map<number, typeof layout.nodes>();
    for (const node of layout.nodes) {
      const list = byDepth.get(node.depth) ?? [];
      list.push(node);
      byDepth.set(node.depth, list);
    }
    for (const column of byDepth.values()) {
      column.sort((a, b) => a.y - b.y);
      for (let i = 1; i < column.length; i++) {
        expect(column[i]!.y).toBeGreaterThanOrEqual(column[i - 1]!.y + nodeHeight + gapY);
      }
    }

    // Connectors run from the parent's right edge to the child's left edge
    const c2 = byId.get("c2")!;
    const g2 = byId.get("g2")!;
    expect(layout.edges.find((e) => e.id === "c2->g2")).toMatchObject({
      sx: c2.x + nodeWidth,
      sy: c2.y + nodeHeight / 2,
      tx: g2.x,
      ty: g2.y + nodeHeight / 2,
    });

    // Current ancestor path edges marked onCurrentPath
    const onPathEdges = layout.edges.filter((e) => e.onCurrentPath).map((e) => e.id);
    expect(onPathEdges).toEqual(["c2->g2", "root->c2"]);
  });

  it("treats collapsed nodes as leaves and recomputes layout", () => {
    const response: IssueTreeResponse = {
      root_id: "root",
      current_id: "c1",
      nodes: [
        makeNode("root", null, "in_progress", 1),
        makeNode("c1", "root", "in_progress", 2),
        makeNode("c2", "root", "done", 3),
        makeNode("g1", "c2", "done", 4),
        makeNode("g2", "c2", "done", 5),
      ],
      truncated: false,
    };
    const model = buildIssueTreeModel(response)!;
    const expanded = layoutIssueTree(model.root, new Set());
    const collapsed = layoutIssueTree(model.root, new Set(["c2"]));

    expect(expanded.visibleCount).toBe(5);
    expect(collapsed.visibleCount).toBe(3);
    expect(collapsed.maxDepth).toBe(1);
    expect(collapsed.width).toBeLessThan(expanded.width);
    expect(collapsed.height).toBeLessThan(expanded.height);
    const c2Collapsed = collapsed.nodes.find((n) => n.model.data.id === "c2");
    expect(c2Collapsed?.collapsed).toBe(true);
    expect(c2Collapsed?.model.descendantCount).toBe(2);
  });

  it("auto-collapses off-path finished branches only when total nodes > 40", () => {
    const nodes: IssueTreeNode[] = [
      makeNode("root", null, "in_progress", 1),
      makeNode("active", "root", "in_progress", 2),
      makeNode("finished-branch", "root", "done", 3),
      makeNode("mixed-branch", "root", "done", 4),
    ];
    // Add 35 done children under finished-branch and 4 children under active/mixed
    let num = 5;
    for (let i = 0; i < 35; i++) {
      nodes.push(makeNode(`fb-${i}`, "finished-branch", "done", num++));
    }
    nodes.push(makeNode("mixed-done", "mixed-branch", "done", num++));
    nodes.push(makeNode("mixed-todo", "mixed-branch", "todo", num++));
    nodes.push(makeNode("cur", "active", "in_progress", num++));
    nodes.push(makeNode("cur-done-child", "cur", "done", num++));
    // total = 4 + 35 + 4 = 43 (> 40)

    const model = buildIssueTreeModel({
      root_id: "root",
      current_id: "cur",
      nodes,
      truncated: false,
    })!;
    const defaultCollapsed = computeDefaultCollapsedIds(model);

    // Off-path all-done branch is auto-collapsed
    expect(defaultCollapsed.has("finished-branch")).toBe(true);
    // Mixed branch has an unfinished child -> not auto-collapsed
    expect(defaultCollapsed.has("mixed-branch")).toBe(false);
    // Current node / ancestor path never auto-collapsed even when children are done
    expect(defaultCollapsed.has("root")).toBe(false);
    expect(defaultCollapsed.has("active")).toBe(false);
    expect(defaultCollapsed.has("cur")).toBe(false);
  });

  it("lays out 2000 nodes cleanly within performance budget", () => {
    const nodes: IssueTreeNode[] = [makeNode("n-0", null, "in_progress", 1)];
    for (let i = 1; i < 2000; i++) {
      const parent = `n-${Math.floor((i - 1) / 4)}`;
      nodes.push(makeNode(`n-${i}`, parent, i % 3 === 0 ? "done" : "in_progress", i + 1));
    }
    const start = performance.now();
    const model = buildIssueTreeModel({
      root_id: "n-0",
      current_id: "n-1999",
      nodes,
      truncated: false,
    })!;
    const collapsed = computeDefaultCollapsedIds(model);
    const layout = layoutIssueTree(model.root, collapsed);
    const elapsed = performance.now() - start;

    expect(model.totalCount).toBe(2000);
    expect(layout.currentNode?.model.data.id).toBe("n-1999");
    expect(elapsed).toBeLessThan(200);
  });

  it("computes fit zoom bounded by min and max", () => {
    expect(computeFitZoom(1000, 600, 500, 300, 0.6, 1)).toBe(1);
    expect(computeFitZoom(1000, 600, 1500, 300, 0.6, 1)).toBe(0.66);
    expect(computeFitZoom(1000, 600, 5000, 300, 0.6, 1)).toBe(0.6);
    expect(computeFitZoom(1000, 600, 5000, 300, 0.25, 1)).toBe(0.25);
  });

  it("caps canvas paddings at 24px when viewport height is under 600px", () => {
    const desktopCompact = getTreeLayoutMetrics(1280, 520);
    expect(desktopCompact.padTop).toBe(24);
    expect(desktopCompact.padRight).toBe(24);
    expect(desktopCompact.padBottom).toBe(24);
    expect(desktopCompact.padLeft).toBe(24);

    const narrowCompact = getTreeLayoutMetrics(640, 520);
    expect(narrowCompact.padTop).toBe(24);
    expect(narrowCompact.padRight).toBe(12);
    expect(narrowCompact.padBottom).toBe(24);
    expect(narrowCompact.padLeft).toBe(12);

    const standardDesktop = getTreeLayoutMetrics(1280, 800);
    expect(standardDesktop.padLeft).toBe(48);
    expect(standardDesktop.padTop).toBe(44);
  });

  it("opens at a readable zoom however many siblings there are", () => {
    // Every level fits at full size.
    expect(computeOpeningZoom(1120, 596)).toBe(1);
    // Deeper trees shrink to fit their levels, but never past readable text.
    expect(computeOpeningZoom(1120, 1164)).toBe(0.94);
    expect(1164 * computeOpeningZoom(1108, 1164)).toBeLessThanOrEqual(1108 - 16);
    expect(computeOpeningZoom(1120, 6000)).toBe(0.85);
    // Canvas not measured yet.
    expect(computeOpeningZoom(0, 596)).toBe(1);
  });

  it("fits a parent and its children across a 360px window when it opens", () => {
    const model = buildIssueTreeModel({
      root_id: "root",
      current_id: "root",
      nodes: [makeNode("root", null), makeNode("c1", "root"), makeNode("c2", "root")],
      truncated: false,
    })!;
    const layout = layoutIssueTree(model.root, new Set(), NARROW_TREE_METRICS);
    // The dialog leaves an 8px margin on each side of the window.
    const canvasWidth = 360 - 16;
    const zoom = computeOpeningZoom(canvasWidth, layout.width);
    expect(layout.width * zoom).toBeLessThanOrEqual(canvasWidth);
  });
});
