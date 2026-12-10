import { issueStatusCategory, statusCategoryOfKey } from "@multica/core/issues";
import type {
  Issue,
  IssueBlocker,
  IssueDuplicateOf,
  IssueStatus,
  IssueStatusCategory,
} from "@multica/core/types";
import { isIssueWaiting } from "../utils/waiting";

export type GraphEdgeKind = "dependency" | "parent" | "duplicate";

export interface GraphEdge {
  id: string;
  kind: GraphEdgeKind;
  /** Origin node id: blocker -> dependent, parent -> child, duplicate -> original. */
  source: string;
  target: string;
  /** Dependency origin ("manual" | "stage" | custom). Present on dependency edges. */
  via?: string;
  /** Whether a dependency's blocker is closed/resolved. Present on dependency edges. */
  closed?: boolean;
  /** Sub-issue stage number, when set on the child of a parent-child edge. */
  stage?: number | null;
  /** 0-based index among parallel edges connecting the same unordered node pair. */
  pairIndex: number;
  /** Total visible edges connecting the same unordered node pair. */
  pairCount: number;
}

export interface GraphNode {
  id: string;
  identifier: string;
  title: string;
  status: IssueStatus;
  statusCategory: IssueStatusCategory;
  /** Full issue payload when the node belongs to the current surface window. */
  issue: Issue | null;
  /** True when referenced via blocked_by/duplicate_of from outside the current window. */
  isExternal: boolean;
  /** True when the issue has unresolved blockers and is itself open. */
  isBlocked: boolean;
  /** Total visible incident edges. */
  degree: number;
  inDegree: number;
  outDegree: number;
  /** Visible incoming dependency edges (issues blocking this one). */
  dependencyIn: number;
  /** Visible outgoing dependency edges (issues depending on this one). */
  dependencyOut: number;
  radius: number;
}

export interface GraphVisibilityOptions {
  showDependencies: boolean;
  showParentChild: boolean;
  showDuplicates: boolean;
  showOrphans: boolean;
}

export interface IssueGraphModel {
  nodes: GraphNode[];
  edges: GraphEdge[];
  nodeById: Map<string, GraphNode>;
  neighborsById: Map<string, Set<string>>;
  incidentEdgesById: Map<string, GraphEdge[]>;
  /** Total edge counts by relationship type across the loaded issues (before visibility toggles). */
  edgeCounts: Record<GraphEdgeKind, number>;
  totalIssueCount: number;
  hiddenOrphanCount: number;
}

interface RawEdge {
  id: string;
  kind: GraphEdgeKind;
  source: string;
  target: string;
  via?: string;
  closed?: boolean;
  stage?: number | null;
}

type ExternalRef = Pick<IssueDuplicateOf, "id" | "identifier" | "title" | "status">;

function unorderedPairKey(a: string, b: string): string {
  return a < b ? `${a}\0${b}` : `${b}\0${a}`;
}

function computeNodeRadius(degree: number, isExternal: boolean): number {
  if (isExternal) {
    return 7 + Math.min(8, Math.sqrt(degree) * 2.5);
  }
  return 9 + Math.min(13, Math.sqrt(degree) * 3.5);
}

/**
 * Pure graph builder translating Multica issues into nodes and typed
 * relationship edges (dependencies, parent-child links, and duplicates).
 */
export function buildIssueGraph(
  issues: readonly Issue[],
  options: GraphVisibilityOptions,
): IssueGraphModel {
  const primaryById = new Map<string, Issue>();
  for (const issue of issues) {
    if (!primaryById.has(issue.id)) {
      primaryById.set(issue.id, issue);
    }
  }

  const externalRefs = new Map<string, ExternalRef>();
  const dependencyMap = new Map<string, RawEdge>();
  const parentMap = new Map<string, RawEdge>();
  const duplicateMap = new Map<string, RawEdge>();

  const rememberExternal = (ref: ExternalRef) => {
    if (!primaryById.has(ref.id) && !externalRefs.has(ref.id)) {
      externalRefs.set(ref.id, ref);
    }
  };

  for (const issue of primaryById.values()) {
    // 1. Dependency edges: blocker -> waiting issue
    if (issue.blocked_by) {
      for (const blocker of issue.blocked_by as IssueBlocker[]) {
        if (!blocker?.id || blocker.id === issue.id) continue;
        rememberExternal(blocker);
        const edgeId = `dependency:${blocker.id}->${issue.id}`;
        const existing = dependencyMap.get(edgeId);
        if (!existing) {
          dependencyMap.set(edgeId, {
            id: edgeId,
            kind: "dependency",
            source: blocker.id,
            target: issue.id,
            via: blocker.via,
            closed: blocker.closed,
          });
        } else {
          // Prefer manual over stage and open over closed if both ever appear.
          const via = existing.via === "manual" || blocker.via === "manual"
            ? "manual"
            : existing.via ?? blocker.via;
          const closed = Boolean(existing.closed && blocker.closed);
          dependencyMap.set(edgeId, { ...existing, via, closed });
        }
      }
    }

    // 2. Parent-child edges: parent -> sub-issue (only when parent is present in the loaded set)
    if (issue.parent_issue_id && issue.parent_issue_id !== issue.id && primaryById.has(issue.parent_issue_id)) {
      const edgeId = `parent:${issue.parent_issue_id}->${issue.id}`;
      if (!parentMap.has(edgeId)) {
        parentMap.set(edgeId, {
          id: edgeId,
          kind: "parent",
          source: issue.parent_issue_id,
          target: issue.id,
          stage: issue.stage,
        });
      }
    }

    // 3. Duplicate edges: duplicate (cancelled) -> original
    if (issue.status === "cancelled" && issue.duplicate_of?.id && issue.duplicate_of.id !== issue.id) {
      rememberExternal(issue.duplicate_of);
      const edgeId = `duplicate:${issue.id}->${issue.duplicate_of.id}`;
      if (!duplicateMap.has(edgeId)) {
        duplicateMap.set(edgeId, {
          id: edgeId,
          kind: "duplicate",
          source: issue.id,
          target: issue.duplicate_of.id,
        });
      }
    }
  }

  const edgeCounts: Record<GraphEdgeKind, number> = {
    dependency: dependencyMap.size,
    parent: parentMap.size,
    duplicate: duplicateMap.size,
  };

  const visibleRawEdges: RawEdge[] = [];
  if (options.showDependencies) {
    visibleRawEdges.push(...dependencyMap.values());
  }
  if (options.showParentChild) {
    visibleRawEdges.push(...parentMap.values());
  }
  if (options.showDuplicates) {
    visibleRawEdges.push(...duplicateMap.values());
  }

  // Group parallel edges between the same unordered node pair so the renderer
  // can curve them cleanly without overlapping.
  const pairGroups = new Map<string, RawEdge[]>();
  for (const edge of visibleRawEdges) {
    const key = unorderedPairKey(edge.source, edge.target);
    const group = pairGroups.get(key);
    if (group) group.push(edge);
    else pairGroups.set(key, [edge]);
  }

  const edges: GraphEdge[] = [];
  for (const group of pairGroups.values()) {
    group.sort((a, b) => a.id.localeCompare(b.id));
    const pairCount = group.length;
    for (let pairIndex = 0; pairIndex < pairCount; pairIndex++) {
      const raw = group[pairIndex]!;
      edges.push({ ...raw, pairIndex, pairCount });
    }
  }

  const inDegree = new Map<string, number>();
  const outDegree = new Map<string, number>();
  const dependencyIn = new Map<string, number>();
  const dependencyOut = new Map<string, number>();
  const neighborsById = new Map<string, Set<string>>();
  const incidentEdgesById = new Map<string, GraphEdge[]>();

  const ensureAdj = (id: string) => {
    if (!neighborsById.has(id)) neighborsById.set(id, new Set());
    if (!incidentEdgesById.has(id)) incidentEdgesById.set(id, []);
  };

  for (const edge of edges) {
    ensureAdj(edge.source);
    ensureAdj(edge.target);
    outDegree.set(edge.source, (outDegree.get(edge.source) ?? 0) + 1);
    inDegree.set(edge.target, (inDegree.get(edge.target) ?? 0) + 1);
    if (edge.kind === "dependency") {
      dependencyOut.set(edge.source, (dependencyOut.get(edge.source) ?? 0) + 1);
      dependencyIn.set(edge.target, (dependencyIn.get(edge.target) ?? 0) + 1);
    }
    neighborsById.get(edge.source)!.add(edge.target);
    neighborsById.get(edge.target)!.add(edge.source);
    incidentEdgesById.get(edge.source)!.push(edge);
    incidentEdgesById.get(edge.target)!.push(edge);
  }

  const nodes: GraphNode[] = [];
  let hiddenOrphanCount = 0;

  for (const issue of primaryById.values()) {
    const inCount = inDegree.get(issue.id) ?? 0;
    const outCount = outDegree.get(issue.id) ?? 0;
    const degree = inCount + outCount;
    if (degree === 0 && !options.showOrphans) {
      hiddenOrphanCount++;
      continue;
    }
    ensureAdj(issue.id);
    nodes.push({
      id: issue.id,
      identifier: issue.identifier,
      title: issue.title,
      status: issue.status,
      statusCategory: issueStatusCategory(issue) ?? statusCategoryOfKey(issue.status),
      issue,
      isExternal: false,
      isBlocked: isIssueWaiting(issue),
      degree,
      inDegree: inCount,
      outDegree: outCount,
      dependencyIn: dependencyIn.get(issue.id) ?? 0,
      dependencyOut: dependencyOut.get(issue.id) ?? 0,
      radius: computeNodeRadius(degree, false),
    });
  }

  // Materialize external referenced issues only while they participate in at
  // least one visible edge.
  for (const ref of externalRefs.values()) {
    const inCount = inDegree.get(ref.id) ?? 0;
    const outCount = outDegree.get(ref.id) ?? 0;
    const degree = inCount + outCount;
    if (degree === 0) continue;
    ensureAdj(ref.id);
    nodes.push({
      id: ref.id,
      identifier: ref.identifier,
      title: ref.title,
      status: ref.status,
      statusCategory: statusCategoryOfKey(ref.status),
      issue: null,
      isExternal: true,
      isBlocked: false,
      degree,
      inDegree: inCount,
      outDegree: outCount,
      dependencyIn: dependencyIn.get(ref.id) ?? 0,
      dependencyOut: dependencyOut.get(ref.id) ?? 0,
      radius: computeNodeRadius(degree, true),
    });
  }

  // Stable ordering: connected hubs first, then identifier/id.
  nodes.sort(
    (a, b) =>
      b.degree - a.degree ||
      Number(a.isExternal) - Number(b.isExternal) ||
      a.identifier.localeCompare(b.identifier) ||
      a.id.localeCompare(b.id),
  );

  const nodeById = new Map<string, GraphNode>();
  for (const node of nodes) {
    nodeById.set(node.id, node);
  }

  return {
    nodes,
    edges,
    nodeById,
    neighborsById,
    incidentEdgesById,
    edgeCounts,
    totalIssueCount: primaryById.size,
    hiddenOrphanCount,
  };
}

/** Case-insensitive match against issue identifier or title. */
export function matchGraphNodes(
  nodes: readonly GraphNode[],
  query: string,
): Set<string> {
  const normalized = query.trim().toLowerCase();
  const matches = new Set<string>();
  if (!normalized) return matches;
  for (const node of nodes) {
    if (
      node.identifier.toLowerCase().includes(normalized) ||
      node.title.toLowerCase().includes(normalized)
    ) {
      matches.add(node.id);
    }
  }
  return matches;
}
