import { issueBehavesAsAny } from "@multica/core/issues";
import type { IssueTreeDirection } from "@multica/core/issues/stores";
import type { IssueTreeNode, IssueTreeResponse } from "@multica/core/types";

export const AUTO_COLLAPSE_THRESHOLD = 40;
export const MIN_TREE_ZOOM = 0.25;
export const INITIAL_FIT_MIN_ZOOM = 0.6;
/** Smallest zoom a left-to-right fit may pick: node text stays readable. */
export const HORIZONTAL_FIT_MIN_ZOOM = 0.85;
export const MAX_TREE_ZOOM = 1.5;
export const TREE_ZOOM_STEP = 0.1;

export interface TreeLayoutMetrics {
  nodeWidth: number;
  nodeHeight: number;
  /** Space between neighbors on the same level. */
  siblingGap: number;
  /** Space between a parent and its children, where the connectors run. */
  levelGap: number;
  padTop: number;
  padRight: number;
  padBottom: number;
  padLeft: number;
}

export const DESKTOP_TREE_METRICS: TreeLayoutMetrics = {
  nodeWidth: 216,
  nodeHeight: 72,
  siblingGap: 24,
  levelGap: 68,
  padTop: 44,
  padRight: 48,
  padBottom: 32,
  padLeft: 48,
};

export const TABLET_TREE_METRICS: TreeLayoutMetrics = {
  nodeWidth: 196,
  nodeHeight: 72,
  siblingGap: 20,
  levelGap: 56,
  padTop: 40,
  padRight: 36,
  padBottom: 28,
  padLeft: 36,
};

export const NARROW_TREE_METRICS: TreeLayoutMetrics = {
  nodeWidth: 168,
  nodeHeight: 72,
  siblingGap: 16,
  levelGap: 48,
  padTop: 32,
  padRight: 24,
  padBottom: 24,
  padLeft: 24,
};

export function getTreeLayoutMetrics(
  viewportWidth: number,
  viewportHeight: number,
): TreeLayoutMetrics {
  const base =
    viewportWidth >= 1024
      ? DESKTOP_TREE_METRICS
      : viewportWidth >= 768
        ? TABLET_TREE_METRICS
        : NARROW_TREE_METRICS;
  if (viewportHeight > 0 && viewportHeight < 600) {
    return {
      ...base,
      padTop: Math.min(base.padTop, 24),
      padRight: Math.min(base.padRight, 24),
      padBottom: Math.min(base.padBottom, 24),
      padLeft: Math.min(base.padLeft, 24),
    };
  }
  return base;
}

export interface IssueTreeModelNode {
  data: IssueTreeNode;
  children: IssueTreeModelNode[];
  isCurrent: boolean;
  onCurrentPath: boolean;
  descendantCount: number;
  allDescendantsTerminal: boolean;
  subtreeAllTerminal: boolean;
}

export interface IssueTreeModel {
  root: IssueTreeModelNode;
  totalCount: number;
  currentId: string;
}

export interface LayoutTreeNode {
  model: IssueTreeModelNode;
  x: number;
  y: number;
  depth: number;
  collapsed: boolean;
}

export interface LayoutTreeEdge {
  id: string;
  parentId: string;
  childId: string;
  sx: number;
  sy: number;
  tx: number;
  ty: number;
  pathD: string;
  onCurrentPath: boolean;
}

export interface IssueTreeLayoutResult {
  nodes: LayoutTreeNode[];
  edges: LayoutTreeEdge[];
  width: number;
  height: number;
  visibleCount: number;
  maxDepth: number;
  currentNode: LayoutTreeNode | null;
}

export function buildIssueTreeModel(response: IssueTreeResponse): IssueTreeModel | null {
  if (response.nodes.length === 0) return null;

  const modelMap = new Map<string, IssueTreeModelNode>();
  for (const node of response.nodes) {
    modelMap.set(node.id, {
      data: node,
      children: [],
      isCurrent: node.id === response.current_id,
      onCurrentPath: false,
      descendantCount: 0,
      allDescendantsTerminal: false,
      subtreeAllTerminal: false,
    });
  }

  for (const node of response.nodes) {
    if (!node.parent_issue_id || node.parent_issue_id === node.id) continue;
    const parent = modelMap.get(node.parent_issue_id);
    const child = modelMap.get(node.id);
    if (parent && child) {
      parent.children.push(child);
    }
  }

  const root = modelMap.get(response.root_id) ?? modelMap.get(response.nodes[0]!.id);
  if (!root) return null;

  // Mark ancestor path from current node up to root.
  const visitedPath = new Set<string>();
  let cursor: IssueTreeModelNode | undefined = modelMap.get(response.current_id);
  while (cursor && !visitedPath.has(cursor.data.id)) {
    visitedPath.add(cursor.data.id);
    cursor.onCurrentPath = true;
    cursor = cursor.data.parent_issue_id
      ? modelMap.get(cursor.data.parent_issue_id)
      : undefined;
  }

  // Bottom-up pass for descendant counts and terminal-branch checks.
  const visitedTree = new Set<string>();
  function summarize(node: IssueTreeModelNode): { count: number; allTerminal: boolean } {
    visitedTree.add(node.data.id);
    let count = 0;
    let kidsAllTerminal = true;
    for (const child of node.children) {
      if (visitedTree.has(child.data.id)) continue;
      const summary = summarize(child);
      count += 1 + summary.count;
      if (!summary.allTerminal) {
        kidsAllTerminal = false;
      }
    }
    const selfTerminal = issueBehavesAsAny(node.data, ["done", "closed"]);
    node.descendantCount = count;
    node.allDescendantsTerminal = node.children.length > 0 && kidsAllTerminal;
    node.subtreeAllTerminal = selfTerminal && (node.children.length === 0 || kidsAllTerminal);
    return {
      count,
      allTerminal: node.subtreeAllTerminal,
    };
  }
  summarize(root);

  return {
    root,
    totalCount: modelMap.size,
    currentId: response.current_id,
  };
}

/**
 * When total nodes exceed AUTO_COLLAPSE_THRESHOLD (40), automatically collapse
 * off-path branches whose descendants are all finished (done / closed).
 */
export function computeDefaultCollapsedIds(model: IssueTreeModel): Set<string> {
  const collapsed = new Set<string>();
  if (model.totalCount <= AUTO_COLLAPSE_THRESHOLD) return collapsed;

  const visited = new Set<string>();
  function visit(node: IssueTreeModelNode) {
    if (visited.has(node.data.id)) return;
    visited.add(node.data.id);
    if (!node.onCurrentPath && node.allDescendantsTerminal) {
      collapsed.add(node.data.id);
    }
    for (const child of node.children) {
      visit(child);
    }
  }
  visit(model.root);
  return collapsed;
}

export function layoutIssueTree(
  root: IssueTreeModelNode,
  collapsedIds: ReadonlySet<string>,
  metrics: TreeLayoutMetrics = DESKTOP_TREE_METRICS,
  direction: IssueTreeDirection = "vertical",
): IssueTreeLayoutResult {
  // Siblings spread along one axis and levels along the other; the direction
  // only decides which of them is x.
  const horizontal = direction === "horizontal";
  const siblingStart = horizontal ? metrics.padTop : metrics.padLeft;
  const siblingSize = horizontal ? metrics.nodeHeight : metrics.nodeWidth;
  const levelStart = horizontal ? metrics.padLeft : metrics.padTop;
  const levelSize = horizontal ? metrics.nodeWidth : metrics.nodeHeight;

  const nodes: LayoutTreeNode[] = [];
  const edges: LayoutTreeEdge[] = [];
  const placed = new Set<string>();
  const ctrlOffset = Math.round(metrics.levelGap * 0.58);

  let leafIndex = 0;
  let maxDepth = 0;
  let siblingEnd = 0;
  let currentNode: LayoutTreeNode | null = null;

  function visit(node: IssueTreeModelNode, depth: number): LayoutTreeNode {
    placed.add(node.data.id);
    if (depth > maxDepth) maxDepth = depth;

    const isCollapsed = node.children.length > 0 && collapsedIds.has(node.data.id);
    const visibleChildren = isCollapsed
      ? []
      : node.children.filter((c) => !placed.has(c.data.id));

    let siblingPos: number;
    const childLayouts: LayoutTreeNode[] = [];
    if (visibleChildren.length === 0) {
      siblingPos = siblingStart + leafIndex * (siblingSize + metrics.siblingGap);
      leafIndex += 1;
    } else {
      for (const child of visibleChildren) {
        childLayouts.push(visit(child, depth + 1));
      }
      const first = childLayouts[0]!;
      const last = childLayouts[childLayouts.length - 1]!;
      siblingPos = horizontal ? (first.y + last.y) / 2 : (first.x + last.x) / 2;
    }

    const levelPos = levelStart + depth * (levelSize + metrics.levelGap);
    siblingEnd = Math.max(siblingEnd, siblingPos + siblingSize);
    const x = horizontal ? levelPos : siblingPos;
    const y = horizontal ? siblingPos : levelPos;

    const layoutNode: LayoutTreeNode = {
      model: node,
      x,
      y,
      depth,
      collapsed: isCollapsed,
    };
    nodes.push(layoutNode);
    if (node.isCurrent) {
      currentNode = layoutNode;
    }

    const sx = horizontal ? x + metrics.nodeWidth : x + metrics.nodeWidth / 2;
    const sy = horizontal ? y + metrics.nodeHeight / 2 : y + metrics.nodeHeight;
    for (const childLayout of childLayouts) {
      const tx = horizontal ? childLayout.x : childLayout.x + metrics.nodeWidth / 2;
      const ty = horizontal ? childLayout.y + metrics.nodeHeight / 2 : childLayout.y;
      edges.push({
        id: `${node.data.id}->${childLayout.model.data.id}`,
        parentId: node.data.id,
        childId: childLayout.model.data.id,
        sx,
        sy,
        tx,
        ty,
        pathD: horizontal
          ? `M${sx},${sy} C${sx + ctrlOffset},${sy} ${tx - ctrlOffset},${ty} ${tx},${ty}`
          : `M${sx},${sy} C${sx},${sy + ctrlOffset} ${tx},${ty - ctrlOffset} ${tx},${ty}`,
        onCurrentPath: node.onCurrentPath && childLayout.model.onCurrentPath,
      });
    }

    return layoutNode;
  }

  visit(root, 0);

  const levelEnd = levelStart + maxDepth * (levelSize + metrics.levelGap) + levelSize;

  return {
    nodes,
    edges,
    width: (horizontal ? levelEnd : siblingEnd) + metrics.padRight,
    height: (horizontal ? siblingEnd : levelEnd) + metrics.padBottom,
    visibleCount: nodes.length,
    maxDepth,
    currentNode,
  };
}

export function clampTreeZoom(zoom: number, min = MIN_TREE_ZOOM, max = MAX_TREE_ZOOM): number {
  return Math.min(max, Math.max(min, Math.round(zoom * 100) / 100));
}

export function computeFitZoom(
  canvasWidth: number,
  canvasHeight: number,
  treeWidth: number,
  treeHeight: number,
  minZoom = MIN_TREE_ZOOM,
  maxZoom = 1,
): number {
  if (canvasWidth <= 0 || canvasHeight <= 0 || treeWidth <= 0 || treeHeight <= 0) {
    return 1;
  }
  const raw = Math.min(
    maxZoom,
    (canvasWidth - 16) / treeWidth,
    (canvasHeight - 16) / treeHeight,
  );
  return clampTreeZoom(raw, minZoom, maxZoom);
}

/**
 * Zoom used when the tree opens or changes direction. Top-to-bottom fits both
 * axes. Left-to-right fits the levels only and lets siblings scroll like a
 * list, so a parent with many children does not shrink the text.
 */
export function computeOpeningZoom(
  direction: IssueTreeDirection,
  canvasWidth: number,
  canvasHeight: number,
  treeWidth: number,
  treeHeight: number,
): number {
  if (direction === "horizontal") {
    if (canvasWidth <= 0 || treeWidth <= 0) return 1;
    return clampTreeZoom((canvasWidth - 16) / treeWidth, HORIZONTAL_FIT_MIN_ZOOM, 1);
  }
  return computeFitZoom(
    canvasWidth,
    canvasHeight,
    treeWidth,
    treeHeight,
    INITIAL_FIT_MIN_ZOOM,
    1,
  );
}

/**
 * The node a view should center on: the current issue, or its closest visible
 * ancestor when a collapsed branch hides it.
 */
export function findTreeFocusNode(layout: IssueTreeLayoutResult): LayoutTreeNode | null {
  if (layout.currentNode) return layout.currentNode;
  let closest: LayoutTreeNode | null = null;
  for (const node of layout.nodes) {
    if (node.model.onCurrentPath && (!closest || node.depth > closest.depth)) closest = node;
  }
  return closest;
}
