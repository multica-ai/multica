import { issueBehavesAsAny } from "@multica/core/issues";
import type { IssueTreeNode, IssueTreeResponse } from "@multica/core/types";

export const AUTO_COLLAPSE_THRESHOLD = 40;
export const MIN_TREE_ZOOM = 0.25;
export const INITIAL_FIT_MIN_ZOOM = 0.6;
export const MAX_TREE_ZOOM = 1.5;
export const TREE_ZOOM_STEP = 0.1;

export interface TreeLayoutMetrics {
  nodeWidth: number;
  nodeHeight: number;
  gapX: number;
  gapY: number;
  padTop: number;
  padRight: number;
  padBottom: number;
  padLeft: number;
}

export const DESKTOP_TREE_METRICS: TreeLayoutMetrics = {
  nodeWidth: 216,
  nodeHeight: 72,
  gapX: 24,
  gapY: 68,
  padTop: 44,
  padRight: 48,
  padBottom: 32,
  padLeft: 48,
};

export const TABLET_TREE_METRICS: TreeLayoutMetrics = {
  nodeWidth: 196,
  nodeHeight: 72,
  gapX: 20,
  gapY: 56,
  padTop: 40,
  padRight: 36,
  padBottom: 28,
  padLeft: 36,
};

export const NARROW_TREE_METRICS: TreeLayoutMetrics = {
  nodeWidth: 168,
  nodeHeight: 72,
  gapX: 16,
  gapY: 48,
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
): IssueTreeLayoutResult {
  const nodes: LayoutTreeNode[] = [];
  const edges: LayoutTreeEdge[] = [];
  const placed = new Set<string>();
  const ctrlOffset = Math.round(metrics.gapY * 0.58);

  let leafIndex = 0;
  let maxDepth = 0;
  let maxRight = 0;
  let currentNode: LayoutTreeNode | null = null;

  function visit(node: IssueTreeModelNode, depth: number): LayoutTreeNode {
    placed.add(node.data.id);
    if (depth > maxDepth) maxDepth = depth;

    const isCollapsed = node.children.length > 0 && collapsedIds.has(node.data.id);
    const visibleChildren = isCollapsed
      ? []
      : node.children.filter((c) => !placed.has(c.data.id));

    let x: number;
    const childLayouts: LayoutTreeNode[] = [];
    if (visibleChildren.length === 0) {
      x = metrics.padLeft + leafIndex * (metrics.nodeWidth + metrics.gapX);
      leafIndex += 1;
    } else {
      for (const child of visibleChildren) {
        childLayouts.push(visit(child, depth + 1));
      }
      const first = childLayouts[0]!;
      const last = childLayouts[childLayouts.length - 1]!;
      x = (first.x + last.x) / 2;
    }

    const y = metrics.padTop + depth * (metrics.nodeHeight + metrics.gapY);
    if (x + metrics.nodeWidth > maxRight) {
      maxRight = x + metrics.nodeWidth;
    }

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

    const sx = x + metrics.nodeWidth / 2;
    const sy = y + metrics.nodeHeight;
    for (const childLayout of childLayouts) {
      const tx = childLayout.x + metrics.nodeWidth / 2;
      const ty = childLayout.y;
      edges.push({
        id: `${node.data.id}->${childLayout.model.data.id}`,
        parentId: node.data.id,
        childId: childLayout.model.data.id,
        sx,
        sy,
        tx,
        ty,
        pathD: `M${sx},${sy} C${sx},${sy + ctrlOffset} ${tx},${ty - ctrlOffset} ${tx},${ty}`,
        onCurrentPath: node.onCurrentPath && childLayout.model.onCurrentPath,
      });
    }

    return layoutNode;
  }

  visit(root, 0);

  return {
    nodes,
    edges,
    width: Math.max(maxRight + metrics.padRight, metrics.padLeft + metrics.nodeWidth + metrics.padRight),
    height: metrics.padTop + maxDepth * (metrics.nodeHeight + metrics.gapY) + metrics.nodeHeight + metrics.padBottom,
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
