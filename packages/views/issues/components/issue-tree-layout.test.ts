// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { IssueTreeNode, IssueTreeResponse } from "@multica/core/types";
import {
  buildIssueTreeModel,
  computeDefaultCollapsedIds,
  computeFitZoom,
  computeOpeningZoom,
  DESKTOP_TREE_METRICS,
  findTreeFocusNode,
  getTreeLayoutMetrics,
  layoutIssueTree,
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

  it("centers parents above children and avoids horizontal overlap across subtrees", () => {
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
    expect(byId.get("c2")!.x).toBe((byId.get("g1")!.x + byId.get("g2")!.x) / 2);
    // root centered between c1 and c2
    expect(byId.get("root")!.x).toBe((byId.get("c1")!.x + byId.get("c2")!.x) / 2);

    // No pair of nodes at the same depth overlaps horizontally
    const byDepth = new Map<number, typeof layout.nodes>();
    for (const node of layout.nodes) {
      const list = byDepth.get(node.depth) ?? [];
      list.push(node);
      byDepth.set(node.depth, list);
    }
    for (const row of byDepth.values()) {
      row.sort((a, b) => a.x - b.x);
      for (let i = 1; i < row.length; i++) {
        expect(row[i]!.x).toBeGreaterThanOrEqual(
          row[i - 1]!.x + DESKTOP_TREE_METRICS.nodeWidth + DESKTOP_TREE_METRICS.siblingGap,
        );
      }
    }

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

  it("shrinks all four canvas paddings to 24px when viewport height is under 600px", () => {
    const desktopCompact = getTreeLayoutMetrics(1280, 520);
    expect(desktopCompact.padTop).toBe(24);
    expect(desktopCompact.padRight).toBe(24);
    expect(desktopCompact.padBottom).toBe(24);
    expect(desktopCompact.padLeft).toBe(24);

    const narrowCompact = getTreeLayoutMetrics(640, 520);
    expect(narrowCompact.padTop).toBe(24);
    expect(narrowCompact.padRight).toBe(24);
    expect(narrowCompact.padBottom).toBe(24);
    expect(narrowCompact.padLeft).toBe(24);

    const standardDesktop = getTreeLayoutMetrics(1280, 800);
    expect(standardDesktop.padLeft).toBe(48);
    expect(standardDesktop.padTop).toBe(44);
  });

  describe("directions", () => {
    const { nodeWidth, nodeHeight, siblingGap, levelGap, padTop, padLeft, padRight, padBottom } =
      DESKTOP_TREE_METRICS;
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
    const root = buildIssueTreeModel(response)!.root;
    const positions = (layout: ReturnType<typeof layoutIssueTree>) =>
      Object.fromEntries(layout.nodes.map((n) => [n.model.data.id, [n.x, n.y]]));

    it("keeps the top-to-bottom geometry as the default", () => {
      const layout = layoutIssueTree(root, new Set());

      expect(positions(layout)).toEqual({
        root: [228, 44],
        c1: [48, 44 + 140],
        c2: [408, 44 + 140],
        g1: [288, 44 + 280],
        g2: [528, 44 + 280],
      });
      expect([layout.width, layout.height]).toEqual([792, 428]);
      expect(layout.edges.find((e) => e.id === "c2->g2")!.pathD).toBe(
        "M516,256 C516,295 636,285 636,324",
      );
      expect(layoutIssueTree(root, new Set(), DESKTOP_TREE_METRICS, "vertical")).toEqual(layout);
    });

    it("grows rightward and stacks siblings vertically in left-to-right", () => {
      const layout = layoutIssueTree(root, new Set(), DESKTOP_TREE_METRICS, "horizontal");
      const row = nodeHeight + siblingGap;
      const column = nodeWidth + levelGap;

      expect(positions(layout)).toEqual({
        root: [padLeft, padTop + row * 0.75],
        c1: [padLeft + column, padTop],
        c2: [padLeft + column, padTop + row * 1.5],
        g1: [padLeft + column * 2, padTop + row],
        g2: [padLeft + column * 2, padTop + row * 2],
      });
      expect(layout.width).toBe(padLeft + column * 2 + nodeWidth + padRight);
      expect(layout.height).toBe(padTop + row * 2 + nodeHeight + padBottom);
    });

    it("connects the parent's right edge to the child's left edge in left-to-right", () => {
      const layout = layoutIssueTree(root, new Set(), DESKTOP_TREE_METRICS, "horizontal");
      const byId = new Map(layout.nodes.map((n) => [n.model.data.id, n]));

      expect(layout.edges).toHaveLength(4);
      for (const edge of layout.edges) {
        const parent = byId.get(edge.parentId)!;
        const child = byId.get(edge.childId)!;
        expect([edge.sx, edge.sy]).toEqual([parent.x + nodeWidth, parent.y + nodeHeight / 2]);
        expect([edge.tx, edge.ty]).toEqual([child.x, child.y + nodeHeight / 2]);
        // Leaves and arrives level, so the curve runs along the depth axis.
        const [, c1y, , c2y] = edge.pathD.match(/C([\d.]+),([\d.]+) ([\d.]+),([\d.]+)/)!.slice(1);
        expect([Number(c1y), Number(c2y)]).toEqual([edge.sy, edge.ty]);
      }
    });

    it.each(["vertical", "horizontal"] as const)("never overlaps nodes (%s)", (direction) => {
      // Uneven branches: node i hangs off node floor(i / 3), plus 30 leaves on the root.
      const nodes = [makeNode("n-0", null)];
      for (let i = 1; i < 60; i++) nodes.push(makeNode(`n-${i}`, `n-${Math.floor(i / 3)}`));
      for (let i = 0; i < 30; i++) nodes.push(makeNode(`leaf-${i}`, "n-0"));
      const tree = buildIssueTreeModel({
        root_id: "n-0",
        current_id: "n-0",
        nodes,
        truncated: false,
      })!;
      const layout = layoutIssueTree(tree.root, new Set(), DESKTOP_TREE_METRICS, direction);

      expect(layout.nodes).toHaveLength(90);
      const overlaps = layout.nodes.flatMap((a, i) =>
        layout.nodes
          .slice(i + 1)
          .filter((b) => Math.abs(a.x - b.x) < nodeWidth && Math.abs(a.y - b.y) < nodeHeight)
          .map((b) => `${a.model.data.id}/${b.model.data.id}`),
      );
      expect(overlaps).toEqual([]);
      for (const node of layout.nodes) {
        expect(node.x + nodeWidth + padRight).toBeLessThanOrEqual(layout.width);
        expect(node.y + nodeHeight + padBottom).toBeLessThanOrEqual(layout.height);
      }
    });

    it("focuses the closest visible ancestor when a collapsed branch hides the current issue", () => {
      const open = layoutIssueTree(root, new Set(), DESKTOP_TREE_METRICS, "horizontal");
      const folded = layoutIssueTree(root, new Set(["c2"]), DESKTOP_TREE_METRICS, "horizontal");

      expect(findTreeFocusNode(open)?.model.data.id).toBe("g2");
      expect(findTreeFocusNode(folded)?.model.data.id).toBe("c2");
    });
  });

  it("does not shrink a left-to-right tree for its number of siblings", () => {
    // 1120x674 canvas, a parent with 32 children.
    expect(computeOpeningZoom("vertical", 1120, 674, 7752, 288)).toBe(0.6);
    expect(computeOpeningZoom("horizontal", 1120, 674, 596, 3124)).toBe(1);
    // Deep trees shrink to fit the levels, but never past readable text.
    expect(computeOpeningZoom("horizontal", 1120, 674, 1164, 3124)).toBe(0.95);
    expect(computeOpeningZoom("horizontal", 1120, 674, 6000, 3124)).toBe(0.85);
  });
});
