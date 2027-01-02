import type { Issue } from "@multica/core/types";

interface Node {
  issue: Issue;
  parent?: Node;
  children: Node[];
}

export interface GanttRow {
  issue: Issue;
  depth: number;
  childCount: number;
}

// The surface supplies the entire allowed set in display order. Index it
// before linking so a child can sort before its parent. Keep the first copy
// when pages overlap.
export function ganttRows(sorted: readonly Issue[]): GanttRow[] {
  const nodes = new Map<string, Node>();
  for (const issue of sorted) {
    if (!nodes.has(issue.id)) nodes.set(issue.id, { issue, children: [] });
  }
  for (const node of nodes.values()) {
    const { parent_issue_id, project_id, workspace_id } = node.issue;
    const parent = parent_issue_id && nodes.get(parent_issue_id);
    if (parent && parent.issue.project_id === project_id && parent.issue.workspace_id === workspace_id) {
      node.parent = parent;
    }
  }

  // Each parent chain stops at the first visited node. Drop only the links
  // inside a cycle, leaving its members as roots with their real children.
  const visitedFrom = new Map<Node, Node>();
  for (const node of nodes.values()) {
    if (visitedFrom.has(node)) continue;
    let current: Node | undefined = node;
    while (current && !visitedFrom.has(current)) {
      visitedFrom.set(current, node);
      current = current.parent;
    }
    while (current && visitedFrom.get(current) === node) {
      const parent: Node | undefined = current.parent;
      current.parent = undefined;
      current = parent;
    }
  }

  const roots: Node[] = [];
  for (const node of nodes.values()) {
    (node.parent?.children ?? roots).push(node);
  }

  // Flat preorder keeps both traversal and rendering stack-safe.
  const rows: GanttRow[] = [];
  const stack = roots.reverse().map((node) => ({ node, depth: 0 }));
  while (stack.length) {
    const { node, depth } = stack.pop()!;
    const { issue, children } = node;
    rows.push({ issue, depth, childCount: children.length });
    for (let i = children.length - 1; i >= 0; i--) {
      stack.push({ node: children[i]!, depth: depth + 1 });
    }
  }
  return rows;
}

// Consecutive rows at the same depth are siblings. Give them one disclosure
// so a large branch doesn't start an animation per child. Keep closed groups
// in place until the disclosure has unmounted their contents.
export function ganttGroups(rows: readonly GanttRow[], collapsed: ReadonlySet<string>) {
  const groups: { depth: number; hidden: boolean; rows: GanttRow[] }[] = [];
  let collapsedDepth = Infinity;
  for (const row of rows) {
    const { depth } = row;
    if (depth <= collapsedDepth) collapsedDepth = Infinity;
    let group = groups.at(-1);
    if (!group || group.depth !== depth) {
      group = { depth, hidden: depth > collapsedDepth, rows: [] };
      groups.push(group);
    }
    group.rows.push(row);
    if (!group.hidden && collapsed.has(row.issue.id)) collapsedDepth = depth;
  }
  return groups;
}
