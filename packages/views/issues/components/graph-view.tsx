"use client";

import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  AlertTriangle,
  ArrowRight,
  CircleEqual,
  ExternalLink,
  Eye,
  Flag,
  GitBranch,
  Info,
  LocateFixed,
  Milestone,
  Minus,
  Network,
  Plus,
  RotateCcw,
  Search,
  X,
} from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { paletteColor, useReducedMotion } from "@multica/core/appearance";
import { useWorkspaceId } from "@multica/core/hooks";
import { isBuiltInIssueStatus } from "@multica/core/issue-statuses";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useViewStore, useViewStoreApi } from "@multica/core/issues/stores/view-store-context";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import type {
  BuiltInIssueStatus,
  Issue,
  IssueStatus,
  IssueStatusCategory,
  Project,
} from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import { AppLink, resolveClickIntent, useIntentNavigate } from "../../navigation";
import { ProjectIcon } from "../../projects/components/project-icon";
import { IssueActionsContextMenu } from "../actions";
import {
  PEEK_TARGET_ATTR,
  useIssuePeekActions,
  useIssuePeekClick,
  useIssuePeekId,
} from "../surface/peek-context";
import { useStatusLabel } from "../utils/status-label";
import { PriorityIcon } from "./priority-icon";
import { StatusIcon } from "./status-icon";
import {
  computeEdgeGeometry,
  computeFitTransform,
  createGraphSimulation,
  settleSimulation,
  stepSimulation,
  type GraphPoint,
  type GraphSimulation,
  type GraphTransform,
} from "./graph-layout";
import {
  buildIssueGraph,
  matchGraphNodes,
  type GraphEdge,
  type GraphNode,
} from "./graph-model";

const MIN_SCALE = 0.2;
const MAX_SCALE = 3;
const DRAG_THRESHOLD_PX = 4;
const TITLE_ZOOM_THRESHOLD = 0.85;
const MAX_NODE_TITLE_CHARS = 26;

const BUILT_IN_STATUS_VAR: Record<BuiltInIssueStatus, string> = {
  backlog: "var(--status-backlog, var(--muted-foreground))",
  todo: "var(--status-todo, var(--muted-foreground))",
  in_progress: "var(--status-in-progress, var(--warning))",
  in_review: "var(--status-in-review, var(--success))",
  done: "var(--status-done, var(--info))",
  blocked: "var(--status-blocked, var(--destructive))",
  cancelled: "var(--status-cancelled, var(--muted-foreground))",
};

const CATEGORY_FALLBACK_VAR: Record<IssueStatusCategory, string> = {
  unstarted: "var(--muted-foreground)",
  started: "var(--warning)",
  done: "var(--info)",
  closed: "var(--muted-foreground)",
};

function resolveNodeColor(
  status: IssueStatus,
  category: IssueStatusCategory,
  customColor: string | null | undefined,
): string {
  if (isBuiltInIssueStatus(status)) {
    return BUILT_IN_STATUS_VAR[status];
  }
  if (customColor) {
    return paletteColor(customColor) ?? CATEGORY_FALLBACK_VAR[category];
  }
  return CATEGORY_FALLBACK_VAR[category];
}

function truncateLabel(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text;
  return `${text.slice(0, Math.max(1, maxChars - 3)).trimEnd()}...`;
}

function edgeVisualStyle(edge: GraphEdge, markerPrefix: string): {
  stroke: string;
  dashArray?: string;
  markerEnd: string;
  baseOpacity: number;
} {
  if (edge.kind === "dependency") {
    if (edge.closed) {
      return {
        stroke: edge.via === "stage" ? "var(--warning)" : "var(--destructive)",
        dashArray: "2 3",
        markerEnd: `url(#${markerPrefix}-dep-closed)`,
        baseOpacity: 0.42,
      };
    }
    if (edge.via === "stage") {
      return {
        stroke: "var(--warning)",
        dashArray: "5 3",
        markerEnd: `url(#${markerPrefix}-dep-stage)`,
        baseOpacity: 0.85,
      };
    }
    return {
      stroke: "var(--destructive)",
      markerEnd: `url(#${markerPrefix}-dep-open)`,
      baseOpacity: 0.85,
    };
  }
  if (edge.kind === "parent") {
    return {
      stroke: "var(--brand)",
      markerEnd: `url(#${markerPrefix}-parent)`,
      baseOpacity: 0.72,
    };
  }
  return {
    stroke: "var(--muted-foreground)",
    dashArray: "5 4",
    markerEnd: `url(#${markerPrefix}-duplicate)`,
    baseOpacity: 0.72,
  };
}

interface DragState {
  kind: "pan" | "node";
  pointerId: number;
  startClientX: number;
  startClientY: number;
  moved: boolean;
  startTransform?: GraphTransform;
  nodeId?: string;
  nodeOffsetX?: number;
  nodeOffsetY?: number;
}

export interface GraphViewProps {
  issues: Issue[];
  total: number;
  truncated: boolean;
  isError: boolean;
  onRetry: () => void;
  projectMap: Map<string, Project>;
}

export function GraphView({
  issues,
  total,
  truncated,
  isError,
  onRetry,
  projectMap,
}: GraphViewProps) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const navigate = useIntentNavigate();
  const reduceMotion = useReducedMotion();
  const markerPrefix = useId().replace(/:/g, "");

  const showDependencies = useViewStore((s) => s.graphShowDependencies);
  const showParentChild = useViewStore((s) => s.graphShowParentChild);
  const showDuplicates = useViewStore((s) => s.graphShowDuplicates);
  const showOrphans = useViewStore((s) => s.graphShowOrphans);
  const showLabels = useViewStore((s) => s.graphShowLabels);
  const showArrows = useViewStore((s) => s.graphShowArrows);
  const viewStoreApi = useViewStoreApi();

  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const peek = useIssuePeekActions();
  const peekId = useIssuePeekId();
  const handlePeekClick = useIssuePeekClick();

  const [searchQuery, setSearchQuery] = useState("");
  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);
  const [hoveredNodeId, setHoveredNodeId] = useState<string | null>(null);
  const [hoveredEdgeId, setHoveredEdgeId] = useState<string | null>(null);
  const [legendOpen, setLegendOpen] = useState(true);
  const [isPanning, setIsPanning] = useState(false);
  const [draggingNodeId, setDraggingNodeId] = useState<string | null>(null);

  const containerRef = useRef<HTMLDivElement | null>(null);
  const [viewport, setViewport] = useState({ width: 960, height: 600 });
  const [transform, setTransform] = useState<GraphTransform>({ x: 480, y: 300, scale: 1 });
  const transformRef = useRef(transform);
  transformRef.current = transform;

  const simRef = useRef<GraphSimulation | null>(null);
  const positionsRef = useRef<Map<string, GraphPoint>>(new Map());
  const rafRef = useRef<number | null>(null);
  const dragRef = useRef<DragState | null>(null);
  const suppressClickNodeRef = useRef<string | null>(null);
  const hasAutoFitRef = useRef(false);
  const [positions, setPositions] = useState<Map<string, GraphPoint>>(() => new Map());

  const model = useMemo(
    () =>
      buildIssueGraph(issues, {
        showDependencies,
        showParentChild,
        showDuplicates,
        showOrphans,
      }),
    [issues, showDependencies, showParentChild, showDuplicates, showOrphans],
  );

  // Publish ordered primary issue ids to Side Peek so J/K stepping works.
  useEffect(() => {
    const primaryIds = model.nodes
      .filter((node) => !node.isExternal)
      .map((node) => node.id);
    peek?.publishColumns(primaryIds.length > 0 ? [primaryIds] : null);
  }, [model.nodes, peek]);
  useEffect(() => () => peek?.publishColumns(null), [peek]);

  // Clear selection when the selected node disappears from the graph.
  useEffect(() => {
    if (selectedNodeId && !model.nodeById.has(selectedNodeId)) {
      setSelectedNodeId(null);
    }
  }, [model.nodeById, selectedNodeId]);

  const stopLoop = useCallback(() => {
    if (rafRef.current !== null) {
      window.cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
  }, []);

  const syncPositionsFromSim = useCallback((sim: GraphSimulation) => {
    const next = new Map<string, GraphPoint>();
    for (const node of sim.nodes) {
      next.set(node.id, { x: node.x, y: node.y });
    }
    positionsRef.current = next;
    setPositions(next);
  }, []);

  const startLoop = useCallback(() => {
    if (reduceMotion || rafRef.current !== null) return;
    const tick = () => {
      const sim = simRef.current;
      if (!sim) {
        rafRef.current = null;
        return;
      }
      const running = stepSimulation(sim, 2);
      syncPositionsFromSim(sim);
      if (running || dragRef.current?.kind === "node") {
        rafRef.current = window.requestAnimationFrame(tick);
      } else {
        rafRef.current = null;
      }
    };
    rafRef.current = window.requestAnimationFrame(tick);
  }, [reduceMotion, syncPositionsFromSim]);

  useEffect(() => stopLoop, [stopLoop]);

  // Observe viewport size for accurate fit-to-view centering.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const measure = () => {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setViewport((prev) =>
          Math.abs(prev.width - rect.width) < 1 && Math.abs(prev.height - rect.height) < 1
            ? prev
            : { width: rect.width, height: rect.height },
        );
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // Build & synchronously pre-settle simulation whenever the graph topology changes.
  useEffect(() => {
    stopLoop();
    const sim = createGraphSimulation(
      model.nodes.map((n) => ({ id: n.id, radius: n.radius, degree: n.degree })),
      model.edges.map((e) => ({ source: e.source, target: e.target, kind: e.kind })),
      positionsRef.current,
    );
    settleSimulation(sim, 160);
    simRef.current = sim;
    syncPositionsFromSim(sim);

    if (!hasAutoFitRef.current && sim.nodes.length > 0) {
      hasAutoFitRef.current = true;
      setTransform(computeFitTransform(sim.nodes, viewport.width, viewport.height));
    }
  }, [model.nodes, model.edges, stopLoop, syncPositionsFromSim, viewport.height, viewport.width]);

  // Re-fit once when real viewport dimensions arrive after initial render.
  const prevViewportRef = useRef(viewport);
  useEffect(() => {
    const prev = prevViewportRef.current;
    prevViewportRef.current = viewport;
    if (
      simRef.current &&
      simRef.current.nodes.length > 0 &&
      Math.abs(prev.width - 960) < 1 &&
      Math.abs(prev.height - 600) < 1 &&
      (Math.abs(viewport.width - 960) >= 1 || Math.abs(viewport.height - 600) >= 1)
    ) {
      setTransform(computeFitTransform(simRef.current.nodes, viewport.width, viewport.height));
    }
  }, [viewport]);

  const handleFitView = useCallback(() => {
    const sim = simRef.current;
    if (!sim) return;
    setTransform(computeFitTransform(sim.nodes, viewport.width, viewport.height));
  }, [viewport.height, viewport.width]);

  const handleResetLayout = useCallback(() => {
    stopLoop();
    positionsRef.current = new Map();
    const sim = createGraphSimulation(
      model.nodes.map((n) => ({ id: n.id, radius: n.radius, degree: n.degree })),
      model.edges.map((e) => ({ source: e.source, target: e.target, kind: e.kind })),
    );
    settleSimulation(sim, 160);
    simRef.current = sim;
    syncPositionsFromSim(sim);
    setTransform(computeFitTransform(sim.nodes, viewport.width, viewport.height));
  }, [model.edges, model.nodes, stopLoop, syncPositionsFromSim, viewport.height, viewport.width]);

  const focusNode = useCallback(
    (nodeId: string) => {
      setSelectedNodeId(nodeId);
      const pt = positionsRef.current.get(nodeId);
      if (!pt) return;
      const targetScale = Math.max(transformRef.current.scale, 1);
      setTransform({
        x: viewport.width / 2 - pt.x * targetScale,
        y: viewport.height / 2 - pt.y * targetScale,
        scale: targetScale,
      });
    },
    [viewport.height, viewport.width],
  );

  const zoomAt = useCallback(
    (factor: number, clientX?: number, clientY?: number) => {
      const el = containerRef.current;
      const rect = el?.getBoundingClientRect();
      const cx =
        clientX !== undefined && rect ? clientX - rect.left : viewport.width / 2;
      const cy =
        clientY !== undefined && rect ? clientY - rect.top : viewport.height / 2;
      setTransform((prev) => {
        const nextScale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, prev.scale * factor));
        if (Math.abs(nextScale - prev.scale) < 0.0001) return prev;
        const ratio = nextScale / prev.scale;
        return {
          x: cx - (cx - prev.x) * ratio,
          y: cy - (cy - prev.y) * ratio,
          scale: nextScale,
        };
      });
    },
    [viewport.height, viewport.width],
  );

  // Non-passive wheel listener so wheel/pinch zoom never scrolls outer containers.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const onWheel = (event: WheelEvent) => {
      event.preventDefault();
      const intensity = event.ctrlKey ? 0.01 : 0.0018;
      const factor = Math.exp(-event.deltaY * intensity);
      zoomAt(factor, event.clientX, event.clientY);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [zoomAt]);

  const screenToGraph = useCallback((clientX: number, clientY: number): GraphPoint => {
    const rect = containerRef.current?.getBoundingClientRect();
    const sx = rect ? clientX - rect.left : clientX;
    const sy = rect ? clientY - rect.top : clientY;
    const tState = transformRef.current;
    return {
      x: (sx - tState.x) / tState.scale,
      y: (sy - tState.y) / tState.scale,
    };
  }, []);

  const handleCanvasPointerDown = useCallback(
    (event: ReactPointerEvent<SVGSVGElement>) => {
      if (event.button !== 0) return;
      const target = event.target as Element | null;
      if (target?.closest("[data-graph-node]")) return;
      dragRef.current = {
        kind: "pan",
        pointerId: event.pointerId,
        startClientX: event.clientX,
        startClientY: event.clientY,
        moved: false,
        startTransform: transformRef.current,
      };
      event.currentTarget.setPointerCapture?.(event.pointerId);
      setIsPanning(true);
    },
    [],
  );

  const handleNodePointerDown = useCallback(
    (nodeId: string, event: ReactPointerEvent<SVGGElement>) => {
      if (event.button !== 0) return;
      event.stopPropagation();
      const simNode = simRef.current?.nodeById.get(nodeId);
      if (!simNode) return;
      const cursor = screenToGraph(event.clientX, event.clientY);
      dragRef.current = {
        kind: "node",
        pointerId: event.pointerId,
        startClientX: event.clientX,
        startClientY: event.clientY,
        moved: false,
        nodeId,
        nodeOffsetX: simNode.x - cursor.x,
        nodeOffsetY: simNode.y - cursor.y,
      };
      event.currentTarget.setPointerCapture?.(event.pointerId);
    },
    [screenToGraph],
  );

  const handleCanvasPointerMove = useCallback(
    (event: ReactPointerEvent<SVGSVGElement>) => {
      const drag = dragRef.current;
      if (!drag || drag.pointerId !== event.pointerId) return;
      const dx = event.clientX - drag.startClientX;
      const dy = event.clientY - drag.startClientY;
      if (!drag.moved && Math.hypot(dx, dy) >= DRAG_THRESHOLD_PX) {
        drag.moved = true;
        if (drag.kind === "node" && drag.nodeId) {
          setDraggingNodeId(drag.nodeId);
        }
      }
      if (!drag.moved) return;

      if (drag.kind === "pan" && drag.startTransform) {
        setTransform({
          x: drag.startTransform.x + dx,
          y: drag.startTransform.y + dy,
          scale: drag.startTransform.scale,
        });
        return;
      }

      if (drag.kind === "node" && drag.nodeId) {
        const sim = simRef.current;
        const simNode = sim?.nodeById.get(drag.nodeId);
        if (!sim || !simNode) return;
        const cursor = screenToGraph(event.clientX, event.clientY);
        const nextX = cursor.x + (drag.nodeOffsetX ?? 0);
        const nextY = cursor.y + (drag.nodeOffsetY ?? 0);
        simNode.fx = nextX;
        simNode.fy = nextY;
        simNode.x = nextX;
        simNode.y = nextY;
        if (reduceMotion) {
          syncPositionsFromSim(sim);
        } else {
          sim.alpha = Math.max(sim.alpha, 0.28);
          startLoop();
        }
      }
    },
    [reduceMotion, screenToGraph, startLoop, syncPositionsFromSim],
  );

  const finishDrag = useCallback((event: ReactPointerEvent<SVGSVGElement>) => {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== event.pointerId) return;
    dragRef.current = null;
    setIsPanning(false);
    setDraggingNodeId(null);

    if (drag.kind === "pan") {
      if (!drag.moved) {
        setSelectedNodeId(null);
      }
      return;
    }

    if (drag.kind === "node" && drag.nodeId) {
      const simNode = simRef.current?.nodeById.get(drag.nodeId);
      if (simNode) {
        simNode.fx = null;
        simNode.fy = null;
      }
      if (drag.moved) {
        suppressClickNodeRef.current = drag.nodeId;
        window.setTimeout(() => {
          if (suppressClickNodeRef.current === drag.nodeId) {
            suppressClickNodeRef.current = null;
          }
        }, 0);
      }
    }
  }, []);

  const handleNodeClick = useCallback(
    (node: GraphNode, event: ReactMouseEvent<SVGGElement>) => {
      event.stopPropagation();
      if (suppressClickNodeRef.current === node.id) {
        suppressClickNodeRef.current = null;
        return;
      }
      // Cmd/Ctrl+Click opens the issue page/tab directly.
      if (event.metaKey || event.ctrlKey) {
        navigate(
          paths.issueDetail(issueRouteRef(node)),
          resolveClickIntent(event),
          node.identifier,
        );
        return;
      }
      // Shift+Click opens Multica's native Side Peek (matching Board/List/Table/Gantt).
      if (event.shiftKey && !node.isExternal) {
        if (handlePeekClick(node, event)) return;
      }
      setSelectedNodeId(node.id);
    },
    [handlePeekClick, navigate, paths],
  );

  const handleNodeDoubleClick = useCallback(
    (node: GraphNode, event: ReactMouseEvent<SVGGElement>) => {
      event.stopPropagation();
      navigate(paths.issueDetail(issueRouteRef(node)), "push", node.identifier);
    },
    [navigate, paths],
  );

  const handleNodeKeyDown = useCallback(
    (node: GraphNode, event: KeyboardEvent<SVGGElement>) => {
      if (event.key === "Enter") {
        event.preventDefault();
        if (selectedNodeId === node.id) {
          navigate(paths.issueDetail(issueRouteRef(node)), "push", node.identifier);
        } else {
          setSelectedNodeId(node.id);
        }
      } else if (event.key === " " && !node.isExternal && peek) {
        event.preventDefault();
        peek.toggle(node.id);
      }
    },
    [navigate, paths, peek, selectedNodeId],
  );

  const handleCanvasKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      const target = event.target as HTMLElement | null;
      if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA")) {
        return;
      }
      if (event.key === "Escape") {
        setSelectedNodeId(null);
        setSearchQuery("");
      } else if (event.key === "+" || event.key === "=") {
        event.preventDefault();
        zoomAt(1.2);
      } else if (event.key === "-") {
        event.preventDefault();
        zoomAt(1 / 1.2);
      } else if (event.key === "0") {
        event.preventDefault();
        handleFitView();
      }
    },
    [handleFitView, zoomAt],
  );

  const searchMatches = useMemo(
    () => matchGraphNodes(model.nodes, searchQuery),
    [model.nodes, searchQuery],
  );
  const hasSearch = searchQuery.trim().length > 0;

  const activeFocusNodeId = hoveredNodeId ?? selectedNodeId;
  const hoveredEdge = useMemo(
    () => (hoveredEdgeId ? model.edges.find((e) => e.id === hoveredEdgeId) ?? null : null),
    [hoveredEdgeId, model.edges],
  );

  const highlightedNodeIds = useMemo(() => {
    if (hoveredEdge) {
      return new Set([hoveredEdge.source, hoveredEdge.target]);
    }
    if (activeFocusNodeId) {
      const set = new Set<string>([activeFocusNodeId]);
      const neighbors = model.neighborsById.get(activeFocusNodeId);
      if (neighbors) {
        for (const id of neighbors) set.add(id);
      }
      return set;
    }
    if (hasSearch) {
      return searchMatches;
    }
    return null;
  }, [activeFocusNodeId, hasSearch, hoveredEdge, model.neighborsById, searchMatches]);

  const selectedNode = selectedNodeId ? model.nodeById.get(selectedNodeId) ?? null : null;

  const edgeGeometries = useMemo(() => {
    const map = new Map<string, { path: string; midX: number; midY: number }>();
    for (const edge of model.edges) {
      const sourceNode = model.nodeById.get(edge.source);
      const targetNode = model.nodeById.get(edge.target);
      const sourcePos = positions.get(edge.source);
      const targetPos = positions.get(edge.target);
      if (!sourceNode || !targetNode || !sourcePos || !targetPos) continue;
      map.set(
        edge.id,
        computeEdgeGeometry(
          sourcePos,
          targetPos,
          sourceNode.radius,
          targetNode.radius,
          edge.source,
          edge.target,
          edge.pairIndex,
          edge.pairCount,
        ),
      );
    }
    return map;
  }, [model.edges, model.nodeById, positions]);

  const act = viewStoreApi.getState();
  const zoomPercent = Math.round(transform.scale * 100);
  const allEdgesDisabled = !showDependencies && !showParentChild && !showDuplicates;
  const noVisibleNodes = model.nodes.length === 0;
  const totalRelationships =
    model.edgeCounts.dependency + model.edgeCounts.parent + model.edgeCounts.duplicate;

  if (isError && issues.length === 0) {
    return (
      <div className="flex flex-1 min-h-0 flex-col items-center justify-center gap-3 p-6 text-center">
        <AlertTriangle className="size-6 text-warning" aria-hidden="true" />
        <p className="text-body text-foreground">{t(($) => $.graph.load_failed)}</p>
        <Button variant="outline" size="sm" onClick={onRetry}>
          {t(($) => $.table.load_failed_retry)}
        </Button>
      </div>
    );
  }

  const edgeSummaryLabel = (edge: GraphEdge): string => {
    const source = model.nodeById.get(edge.source);
    const target = model.nodeById.get(edge.target);
    const sourceLabel = source?.identifier ?? edge.source;
    const targetLabel = target?.identifier ?? edge.target;
    if (edge.kind === "dependency") {
      if (edge.closed) {
        return t(($) => $.graph.edge_tooltip_dependency_closed, {
          source: sourceLabel,
          target: targetLabel,
        });
      }
      if (edge.via === "stage") {
        return t(($) => $.graph.edge_tooltip_dependency_stage, {
          source: sourceLabel,
          target: targetLabel,
        });
      }
      return t(($) => $.graph.edge_tooltip_dependency, {
        source: sourceLabel,
        target: targetLabel,
      });
    }
    if (edge.kind === "parent") {
      return t(($) => $.graph.edge_tooltip_parent, {
        source: sourceLabel,
        target: targetLabel,
      });
    }
    return t(($) => $.graph.edge_tooltip_duplicate, {
      source: sourceLabel,
      target: targetLabel,
    });
  };

  return (
    <div
      data-testid="issue-graph-view"
      className="flex flex-1 min-h-0 flex-col bg-background"
      onKeyDown={handleCanvasKeyDown}
    >
      {/* Toolbar */}
      <div className="flex min-h-9 shrink-0 flex-wrap items-center gap-1.5 border-b px-3 py-1.5">
        {/* Search in graph */}
        <div className="relative flex items-center">
          <Search
            className="pointer-events-none absolute left-2 size-3.5 text-muted-foreground"
            aria-hidden="true"
          />
          <input
            type="text"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && hasSearch) {
                const firstMatch = model.nodes.find((n) => searchMatches.has(n.id));
                if (firstMatch) focusNode(firstMatch.id);
              } else if (e.key === "Escape") {
                setSearchQuery("");
              }
            }}
            placeholder={t(($) => $.graph.search_placeholder)}
            aria-label={t(($) => $.graph.search_placeholder)}
            className="h-7 w-44 rounded-md border border-input bg-surface pl-7 pr-6 text-caption text-foreground placeholder:text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
          {hasSearch && (
            <button
              type="button"
              onClick={() => setSearchQuery("")}
              aria-label={t(($) => $.table.search_clear)}
              className="absolute right-1.5 flex size-4 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground"
            >
              <X className="size-3" />
            </button>
          )}
        </div>

        {/* Relationship type toggles */}
        <div
          role="group"
          aria-label={t(($) => $.graph.relationships_group)}
          className="flex flex-wrap items-center gap-1"
        >
          <Button
            type="button"
            size="xs"
            variant={showDependencies ? "secondary" : "ghost"}
            aria-pressed={showDependencies}
            onClick={act.toggleGraphShowDependencies}
            className={cn(
              "h-7 gap-1.5 px-2 text-caption",
              !showDependencies && "text-muted-foreground",
            )}
          >
            <span className="size-2 shrink-0 rounded-full bg-destructive" aria-hidden="true" />
            <span>{t(($) => $.graph.edge_dependencies)}</span>
            <span className="tabular-nums text-muted-foreground">{model.edgeCounts.dependency}</span>
          </Button>
          <Button
            type="button"
            size="xs"
            variant={showParentChild ? "secondary" : "ghost"}
            aria-pressed={showParentChild}
            onClick={act.toggleGraphShowParentChild}
            className={cn(
              "h-7 gap-1.5 px-2 text-caption",
              !showParentChild && "text-muted-foreground",
            )}
          >
            <span className="size-2 shrink-0 rounded-full bg-brand" aria-hidden="true" />
            <span>{t(($) => $.graph.edge_parent_child)}</span>
            <span className="tabular-nums text-muted-foreground">{model.edgeCounts.parent}</span>
          </Button>
          <Button
            type="button"
            size="xs"
            variant={showDuplicates ? "secondary" : "ghost"}
            aria-pressed={showDuplicates}
            onClick={act.toggleGraphShowDuplicates}
            className={cn(
              "h-7 gap-1.5 px-2 text-caption",
              !showDuplicates && "text-muted-foreground",
            )}
          >
            <span className="size-2 shrink-0 rounded-full bg-muted-foreground" aria-hidden="true" />
            <span>{t(($) => $.graph.edge_duplicates)}</span>
            <span className="tabular-nums text-muted-foreground">{model.edgeCounts.duplicate}</span>
          </Button>
        </div>

        <div className="flex-1" />

        {/* Canvas visibility toggles + stats */}
        <div className="flex flex-wrap items-center gap-1.5">
          <Button
            type="button"
            size="xs"
            variant={showOrphans ? "secondary" : "ghost"}
            aria-pressed={showOrphans}
            onClick={act.toggleGraphShowOrphans}
            className={cn(
              "h-7 px-2 text-caption",
              !showOrphans && "text-muted-foreground",
            )}
          >
            {t(($) => $.graph.show_isolated)}
          </Button>
          <Button
            type="button"
            size="xs"
            variant={showLabels ? "secondary" : "ghost"}
            aria-pressed={showLabels}
            onClick={act.toggleGraphShowLabels}
            className={cn(
              "h-7 px-2 text-caption",
              !showLabels && "text-muted-foreground",
            )}
          >
            {t(($) => $.graph.show_labels)}
          </Button>
          <Button
            type="button"
            size="xs"
            variant={showArrows ? "secondary" : "ghost"}
            aria-pressed={showArrows}
            onClick={act.toggleGraphShowArrows}
            className={cn(
              "h-7 px-2 text-caption",
              !showArrows && "text-muted-foreground",
            )}
          >
            {t(($) => $.graph.show_arrows)}
          </Button>

          <span
            data-testid="graph-summary"
            className="hidden pl-1 text-caption tabular-nums text-muted-foreground sm:inline"
          >
            {t(($) => $.graph.summary, {
              nodes: model.nodes.length,
              edges: model.edges.length,
            })}
          </span>
        </div>
      </div>

      {/* Main interactive viewport */}
      <div
        ref={containerRef}
        className="relative flex-1 min-h-0 overflow-hidden select-none bg-page-canvas"
      >
        {/* Subtle dot grid anchored to pan/zoom */}
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 opacity-45"
          style={{
            backgroundImage:
              "radial-gradient(circle, var(--border) 1px, transparent 1px)",
            backgroundSize: `${Math.max(12, 24 * transform.scale)}px ${Math.max(12, 24 * transform.scale)}px`,
            backgroundPosition: `${transform.x}px ${transform.y}px`,
          }}
        />

        {noVisibleNodes ? (
          <div className="relative z-10 flex h-full flex-col items-center justify-center gap-3 p-6 text-center">
            <Network className="size-8 text-faint-foreground" aria-hidden="true" />
            <div className="space-y-1">
              <p className="text-body font-medium text-foreground">
                {t(($) => $.graph.empty_filtered_title)}
              </p>
              <p className="max-w-sm text-caption text-muted-foreground">
                {t(($) => $.graph.empty_filtered_hint)}
              </p>
            </div>
            <div className="flex flex-wrap items-center justify-center gap-2">
              {!showOrphans && model.hiddenOrphanCount > 0 && (
                <Button size="sm" variant="outline" onClick={act.toggleGraphShowOrphans}>
                  {t(($) => $.graph.show_isolated_action, {
                    count: model.hiddenOrphanCount,
                  })}
                </Button>
              )}
              {allEdgesDisabled && (
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => {
                    if (!showDependencies) act.toggleGraphShowDependencies();
                    if (!showParentChild) act.toggleGraphShowParentChild();
                    if (!showDuplicates) act.toggleGraphShowDuplicates();
                  }}
                >
                  {t(($) => $.graph.enable_all_edges)}
                </Button>
              )}
            </div>
          </div>
        ) : (
          <svg
            data-testid="issue-graph-svg"
            role="img"
            aria-label={t(($) => $.graph.canvas_aria, {
              nodes: model.nodes.length,
              edges: model.edges.length,
            })}
            className={cn(
              "h-full w-full touch-none",
              isPanning || draggingNodeId ? "cursor-grabbing" : "cursor-grab",
            )}
            onPointerDown={handleCanvasPointerDown}
            onPointerMove={handleCanvasPointerMove}
            onPointerUp={finishDrag}
            onPointerCancel={finishDrag}
          >
            <defs>
              <marker
                id={`${markerPrefix}-dep-open`}
                viewBox="0 0 10 10"
                refX="8.5"
                refY="5"
                markerWidth="6.5"
                markerHeight="6.5"
                orient="auto-start-reverse"
              >
                <path d="M 1 1.5 L 8.5 5 L 1 8.5 z" fill="var(--destructive)" />
              </marker>
              <marker
                id={`${markerPrefix}-dep-stage`}
                viewBox="0 0 10 10"
                refX="8.5"
                refY="5"
                markerWidth="6.5"
                markerHeight="6.5"
                orient="auto-start-reverse"
              >
                <path d="M 1 1.5 L 8.5 5 L 1 8.5 z" fill="var(--warning)" />
              </marker>
              <marker
                id={`${markerPrefix}-dep-closed`}
                viewBox="0 0 10 10"
                refX="8.5"
                refY="5"
                markerWidth="6"
                markerHeight="6"
                orient="auto-start-reverse"
              >
                <path d="M 1 1.5 L 8.5 5 L 1 8.5 z" fill="var(--destructive)" fillOpacity="0.45" />
              </marker>
              <marker
                id={`${markerPrefix}-parent`}
                viewBox="0 0 10 10"
                refX="8.5"
                refY="5"
                markerWidth="6.5"
                markerHeight="6.5"
                orient="auto-start-reverse"
              >
                <path d="M 1 1.5 L 8.5 5 L 1 8.5 z" fill="var(--brand)" />
              </marker>
              <marker
                id={`${markerPrefix}-duplicate`}
                viewBox="0 0 10 10"
                refX="8.5"
                refY="5"
                markerWidth="6.5"
                markerHeight="6.5"
                orient="auto-start-reverse"
              >
                <path d="M 1 1.5 L 8.5 5 L 1 8.5 z" fill="var(--muted-foreground)" />
              </marker>
            </defs>

            <g transform={`translate(${transform.x} ${transform.y}) scale(${transform.scale})`}>
              {/* Edges layer */}
              <g data-testid="issue-graph-edges">
                {model.edges.map((edge) => {
                  const geom = edgeGeometries.get(edge.id);
                  if (!geom) return null;
                  const style = edgeVisualStyle(edge, markerPrefix);
                  const isEdgeHighlighted =
                    hoveredEdgeId === edge.id ||
                    (activeFocusNodeId !== null &&
                      (edge.source === activeFocusNodeId ||
                        edge.target === activeFocusNodeId));
                  const isEdgeDimmed =
                    highlightedNodeIds !== null &&
                    !isEdgeHighlighted &&
                    !(
                      hasSearch &&
                      !activeFocusNodeId &&
                      !hoveredEdge &&
                      highlightedNodeIds.has(edge.source) &&
                      highlightedNodeIds.has(edge.target)
                    );
                  const opacity = isEdgeHighlighted
                    ? 1
                    : isEdgeDimmed
                      ? 0.12
                      : style.baseOpacity;

                  return (
                    <g
                      key={edge.id}
                      data-testid={`graph-edge-${edge.kind}`}
                      data-edge-kind={edge.kind}
                      data-edge-source={edge.source}
                      data-edge-target={edge.target}
                      onMouseEnter={() => setHoveredEdgeId(edge.id)}
                      onMouseLeave={() =>
                        setHoveredEdgeId((current) =>
                          current === edge.id ? null : current,
                        )
                      }
                      className="cursor-pointer"
                    >
                      {/* Wide transparent hit area for easy edge hover */}
                      <path
                        d={geom.path}
                        fill="none"
                        stroke="transparent"
                        strokeWidth={14 / Math.max(0.5, transform.scale)}
                      />
                      <path
                        d={geom.path}
                        fill="none"
                        stroke={style.stroke}
                        strokeWidth={isEdgeHighlighted ? 2.25 : 1.5}
                        strokeDasharray={style.dashArray}
                        strokeOpacity={opacity}
                        strokeLinecap="round"
                        markerEnd={showArrows ? style.markerEnd : undefined}
                      />
                    </g>
                  );
                })}
              </g>

              {/* Nodes layer */}
              <g data-testid="issue-graph-nodes">
                {model.nodes.map((node) => {
                  const pos = positions.get(node.id);
                  if (!pos) return null;
                  const isSelected = selectedNodeId === node.id;
                  const isPeeked = peekId === node.id;
                  const isHovered = hoveredNodeId === node.id;
                  const isMatch = hasSearch && searchMatches.has(node.id);
                  const isHighlighted =
                    highlightedNodeIds === null || highlightedNodeIds.has(node.id);
                  const opacity = isHighlighted ? 1 : 0.18;
                  const fillColor = resolveNodeColor(
                    node.status,
                    node.statusCategory,
                    colorOf(node.status),
                  );
                  const showNodeLabel =
                    showLabels || isSelected || isHovered || isMatch || isPeeked;
                  const showTitleLine =
                    showNodeLabel &&
                    (transform.scale >= TITLE_ZOOM_THRESHOLD ||
                      isSelected ||
                      isHovered ||
                      isMatch);

                  const nodeContent = (
                    <g
                      data-graph-node="true"
                      data-testid={`graph-node-${node.identifier}`}
                      {...(!node.isExternal ? { [PEEK_TARGET_ATTR]: node.id } : {})}
                      transform={`translate(${pos.x.toFixed(1)} ${pos.y.toFixed(1)})`}
                      opacity={opacity}
                      role="button"
                      tabIndex={0}
                      aria-pressed={isSelected}
                      aria-label={t(($) => $.graph.node_aria, {
                        identifier: node.identifier,
                        title: node.title,
                        count: node.degree,
                      })}
                      onPointerDown={(e) => handleNodePointerDown(node.id, e)}
                      onClick={(e) => handleNodeClick(node, e)}
                      onDoubleClick={(e) => handleNodeDoubleClick(node, e)}
                      onKeyDown={(e) => handleNodeKeyDown(node, e)}
                      onMouseEnter={() => setHoveredNodeId(node.id)}
                      onMouseLeave={() =>
                        setHoveredNodeId((current) =>
                          current === node.id ? null : current,
                        )
                      }
                      className="cursor-pointer outline-none focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      {/* Blocked warning halo */}
                      {node.isBlocked && (
                        <circle
                          r={node.radius + 4}
                          fill="none"
                          stroke="var(--destructive)"
                          strokeWidth={1.25}
                          strokeOpacity={0.42}
                          strokeDasharray="2.5 2.5"
                        />
                      )}

                      {/* Selected / peeked / search highlight ring */}
                      {(isSelected || isPeeked || isMatch) && (
                        <circle
                          r={node.radius + (node.isBlocked ? 8 : 5.5)}
                          fill="none"
                          stroke="var(--brand)"
                          strokeWidth={isSelected || isPeeked ? 2.25 : 1.75}
                          strokeOpacity={0.9}
                        />
                      )}

                      {/* Main node circle */}
                      <circle
                        r={node.radius}
                        fill={
                          node.isExternal
                            ? "var(--surface)"
                            : node.statusCategory === "unstarted"
                              ? "var(--surface)"
                              : fillColor
                        }
                        fillOpacity={
                          node.statusCategory === "closed" && !node.isExternal
                            ? 0.45
                            : 1
                        }
                        stroke={
                          isHovered || isSelected
                            ? "var(--foreground)"
                            : fillColor
                        }
                        strokeWidth={
                          node.statusCategory === "unstarted" || node.isExternal
                            ? 2.25
                            : isHovered || isSelected
                              ? 2
                              : 1.5
                        }
                        strokeDasharray={node.isExternal ? "3 2.5" : undefined}
                      />

                      {/* Subtle center dot for unstarted issues so they read distinctly */}
                      {!node.isExternal && node.statusCategory === "unstarted" && (
                        <circle
                          r={Math.max(2.5, node.radius * 0.3)}
                          fill={fillColor}
                          fillOpacity={0.75}
                        />
                      )}

                      {/* Node labels */}
                      {showNodeLabel && (
                        <g className="pointer-events-none">
                          <text
                            y={node.radius + 14}
                            textAnchor="middle"
                            fontSize={11}
                            fontWeight={isSelected || isHovered || isMatch ? 600 : 500}
                            fill="var(--foreground)"
                            stroke="var(--page-canvas)"
                            strokeWidth={4.5}
                            strokeLinejoin="round"
                            paintOrder="stroke"
                            className="tabular-nums"
                          >
                            {node.identifier}
                          </text>
                          {showTitleLine && (
                            <text
                              y={node.radius + 27}
                              textAnchor="middle"
                              fontSize={10.5}
                              fill="var(--muted-foreground)"
                              stroke="var(--page-canvas)"
                              strokeWidth={4}
                              strokeLinejoin="round"
                              paintOrder="stroke"
                            >
                              {truncateLabel(node.title, MAX_NODE_TITLE_CHARS)}
                            </text>
                          )}
                        </g>
                      )}
                    </g>
                  );

                  return node.issue ? (
                    <IssueActionsContextMenu key={node.id} issue={node.issue}>
                      {nodeContent}
                    </IssueActionsContextMenu>
                  ) : (
                    <g key={node.id}>{nodeContent}</g>
                  );
                })}
              </g>
            </g>
          </svg>
        )}

        {/* Top-left notices: truncation or no-relationships hint */}
        <div className="pointer-events-none absolute top-3 left-3 z-10 flex flex-col gap-1.5">
          {truncated && (
            <div className="pointer-events-auto rounded-md border bg-surface/95 px-2.5 py-1 text-caption text-muted-foreground shadow-sm backdrop-blur-xs">
              {t(($) => $.graph.truncated_notice, {
                shown: issues.length,
                total,
              })}
            </div>
          )}
          {!noVisibleNodes && totalRelationships === 0 && (
            <div className="pointer-events-auto rounded-md border bg-surface/95 px-2.5 py-1 text-caption text-muted-foreground shadow-sm backdrop-blur-xs">
              {t(($) => $.graph.no_relationships_hint)}
            </div>
          )}
          {hasSearch && searchMatches.size === 0 && !noVisibleNodes && (
            <div className="pointer-events-auto rounded-md border bg-surface/95 px-2.5 py-1 text-caption text-muted-foreground shadow-sm backdrop-blur-xs">
              {t(($) => $.graph.search_no_matches)}
            </div>
          )}
        </div>

        {/* Floating edge hover badge */}
        {hoveredEdge && (
          <div
            data-testid="graph-edge-tooltip"
            className="pointer-events-none absolute top-3 left-1/2 z-20 -translate-x-1/2 rounded-md border bg-popover px-2.5 py-1 text-caption font-medium text-popover-foreground shadow-sm"
          >
            {edgeSummaryLabel(hoveredEdge)}
          </div>
        )}

        {/* Floating selected-node inspector card */}
        {selectedNode && (
          <GraphNodeInspector
            node={selectedNode}
            model={model}
            projectMap={projectMap}
            onFocusNode={focusNode}
            onClose={() => setSelectedNodeId(null)}
            onPeek={
              peek && !selectedNode.isExternal
                ? () => peek.open(selectedNode.id)
                : undefined
            }
            categoryOf={categoryOf}
            colorOf={colorOf}
            iconOf={iconOf}
          />
        )}

        {/* Bottom-left legend */}
        <div className="absolute bottom-3 left-3 z-10 flex flex-col items-start gap-1.5">
          {legendOpen && (
            <div
              data-testid="graph-legend"
              className="rounded-lg border bg-surface/95 px-3 py-2 text-caption text-muted-foreground shadow-sm backdrop-blur-xs"
            >
              <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1.5">
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-0.5 w-4 bg-destructive" aria-hidden="true" />
                  <span>{t(($) => $.graph.legend_dependency)}</span>
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span
                    className="w-4 border-t-2 border-dashed border-warning"
                    aria-hidden="true"
                  />
                  <span>{t(($) => $.graph.legend_stage)}</span>
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-0.5 w-4 bg-brand" aria-hidden="true" />
                  <span>{t(($) => $.graph.legend_parent_child)}</span>
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span
                    className="w-4 border-t-2 border-dashed border-muted-foreground"
                    aria-hidden="true"
                  />
                  <span>{t(($) => $.graph.legend_duplicate)}</span>
                </span>
              </div>
            </div>
          )}
          <Button
            type="button"
            variant="outline"
            size="xs"
            onClick={() => setLegendOpen((open) => !open)}
            aria-expanded={legendOpen}
            className="h-7 gap-1 bg-surface/95 text-caption text-muted-foreground shadow-sm"
          >
            <Info className="size-3.5" aria-hidden="true" />
            <span>{t(($) => $.graph.legend_toggle)}</span>
          </Button>
        </div>

        {/* Bottom-right zoom & fit controls */}
        <div
          role="group"
          aria-label={t(($) => $.graph.controls_group)}
          className="absolute right-3 bottom-3 z-10 flex items-center gap-0.5 rounded-lg border bg-surface/95 p-0.5 shadow-sm backdrop-blur-xs"
        >
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t(($) => $.graph.zoom_out)}
                  onClick={() => zoomAt(1 / 1.25)}
                >
                  <Minus className="size-3.5" />
                </Button>
              }
            />
            <TooltipContent side="top">{t(($) => $.graph.zoom_out)}</TooltipContent>
          </Tooltip>
          <span
            data-testid="graph-zoom-percent"
            className="min-w-10 text-center text-caption tabular-nums text-muted-foreground"
          >
            {t(($) => $.graph.zoom_percent, { percent: zoomPercent })}
          </span>
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t(($) => $.graph.zoom_in)}
                  onClick={() => zoomAt(1.25)}
                >
                  <Plus className="size-3.5" />
                </Button>
              }
            />
            <TooltipContent side="top">{t(($) => $.graph.zoom_in)}</TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t(($) => $.graph.fit_view)}
                  onClick={handleFitView}
                >
                  <LocateFixed className="size-3.5" />
                </Button>
              }
            />
            <TooltipContent side="top">{t(($) => $.graph.fit_view)}</TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t(($) => $.graph.reset_layout)}
                  onClick={handleResetLayout}
                >
                  <RotateCcw className="size-3.5" />
                </Button>
              }
            />
            <TooltipContent side="top">{t(($) => $.graph.reset_layout)}</TooltipContent>
          </Tooltip>
        </div>
      </div>
    </div>
  );
}

interface GraphNodeInspectorProps {
  node: GraphNode;
  model: ReturnType<typeof buildIssueGraph>;
  projectMap: Map<string, Project>;
  onFocusNode: (nodeId: string) => void;
  onClose: () => void;
  onPeek?: () => void;
  categoryOf: (status: IssueStatus) => IssueStatusCategory;
  colorOf: (status: IssueStatus) => string | null | undefined;
  iconOf: (status: IssueStatus) => string | null | undefined;
}

function GraphNodeInspector({
  node,
  model,
  projectMap,
  onFocusNode,
  onClose,
  onPeek,
  categoryOf,
  colorOf,
  iconOf,
}: GraphNodeInspectorProps) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  const getStatusLabel = useStatusLabel(wsId);
  const statusLabel = isBuiltInIssueStatus(node.status)
    ? getStatusLabel(node.status)
    : node.issue?.status_name || getStatusLabel(node.status);

  const incident = model.incidentEdgesById.get(node.id) ?? [];
  const blockedBy = incident.filter(
    (e) => e.kind === "dependency" && e.target === node.id,
  );
  const blocking = incident.filter(
    (e) => e.kind === "dependency" && e.source === node.id,
  );
  const parents = incident.filter(
    (e) => e.kind === "parent" && e.target === node.id,
  );
  const children = incident.filter(
    (e) => e.kind === "parent" && e.source === node.id,
  );
  const duplicateOf = incident.filter(
    (e) => e.kind === "duplicate" && e.source === node.id,
  );
  const duplicates = incident.filter(
    (e) => e.kind === "duplicate" && e.target === node.id,
  );

  const project = node.issue?.project_id
    ? projectMap.get(node.issue.project_id)
    : undefined;
  const assigneeName =
    node.issue?.assignee_type && node.issue?.assignee_id
      ? getActorName(node.issue.assignee_type, node.issue.assignee_id)
      : null;

  const renderNeighborRow = (otherId: string, meta?: string) => {
    const other = model.nodeById.get(otherId);
    if (!other) return null;
    return (
      <button
        key={`${otherId}:${meta ?? ""}`}
        type="button"
        onClick={() => onFocusNode(otherId)}
        className="flex w-full min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-left text-caption transition-colors hover:bg-accent"
      >
        <StatusIcon
          status={other.status}
          category={categoryOf(other.status)}
          color={colorOf(other.status)}
          icon={iconOf(other.status)}
          className="size-3.5 shrink-0"
        />
        <span className="shrink-0 tabular-nums text-muted-foreground">
          {other.identifier}
        </span>
        <span className="min-w-0 flex-1 truncate text-foreground">
          {other.title}
        </span>
        {meta && (
          <span className="shrink-0 rounded-xs bg-muted px-1 py-0.5 text-micro text-muted-foreground">
            {meta}
          </span>
        )}
      </button>
    );
  };

  return (
    <aside
      data-testid="graph-node-inspector"
      aria-label={t(($) => $.graph.inspector_aria, { identifier: node.identifier })}
      className="absolute top-3 right-3 z-20 flex max-h-[calc(100%-4.5rem)] w-80 max-w-[calc(100%-1.5rem)] flex-col overflow-hidden rounded-xl border bg-surface/98 shadow-lg backdrop-blur-xs"
    >
      <div className="flex items-start gap-2 border-b px-3 py-2.5">
        <StatusIcon
          status={node.status}
          category={categoryOf(node.status)}
          color={colorOf(node.status)}
          icon={iconOf(node.status)}
          className="mt-0.5 size-4 shrink-0"
        />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <span className="text-caption font-medium tabular-nums text-muted-foreground">
              {node.identifier}
            </span>
            {node.issue && <PriorityIcon priority={node.issue.priority} />}
            <span className="rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
              {statusLabel}
            </span>
            {node.isExternal && (
              <span className="rounded-xs border border-dashed px-1.5 py-0.5 text-micro text-muted-foreground">
                {t(($) => $.graph.external_badge)}
              </span>
            )}
          </div>
          <AppLink
            href={paths.issueDetail(issueRouteRef(node))}
            newTabTitle={node.identifier}
            className="mt-1 block text-label font-medium text-foreground underline-offset-4 hover:underline"
          >
            {node.title}
          </AppLink>
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={t(($) => $.graph.close_inspector)}
          onClick={onClose}
          className="shrink-0 text-muted-foreground"
        >
          <X className="size-3.5" />
        </Button>
      </div>

      <div className="flex-1 overflow-y-auto px-3 py-2.5 space-y-3">
        {(assigneeName || project || node.issue?.stage != null) && (
          <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
            {node.issue?.assignee_type && node.issue?.assignee_id && assigneeName && (
              <span className="inline-flex items-center gap-1.5">
                <ActorAvatar
                  actorType={node.issue.assignee_type}
                  actorId={node.issue.assignee_id}
                  size="xs"
                />
                <span className="truncate text-foreground">{assigneeName}</span>
              </span>
            )}
            {project && (
              <span className="inline-flex items-center gap-1">
                <ProjectIcon project={project} size="sm" />
                <span className="truncate">{project.title}</span>
              </span>
            )}
            {node.issue?.stage != null && (
              <span className="inline-flex items-center gap-1 rounded-xs bg-muted px-1.5 py-0.5 text-micro">
                <Milestone className="size-3" aria-hidden="true" />
                {t(($) => $.stage.value, { n: node.issue.stage })}
              </span>
            )}
          </div>
        )}

        {incident.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.graph.inspector_no_links)}
          </p>
        ) : (
          <div className="space-y-2.5">
            {blockedBy.length > 0 && (
              <div className="space-y-1">
                <div className="flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <Flag className="size-3 text-destructive" aria-hidden="true" />
                  <span>{t(($) => $.relations.blocked_by)}</span>
                  <span className="ml-auto tabular-nums">{blockedBy.length}</span>
                </div>
                <div className="space-y-0.5">
                  {blockedBy.map((edge) =>
                    renderNeighborRow(
                      edge.source,
                      edge.closed
                        ? t(($) => $.graph.badge_resolved)
                        : edge.via === "stage"
                          ? t(($) => $.graph.badge_stage)
                          : undefined,
                    ),
                  )}
                </div>
              </div>
            )}

            {blocking.length > 0 && (
              <div className="space-y-1">
                <div className="flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <Flag className="size-3 text-warning" aria-hidden="true" />
                  <span>{t(($) => $.relations.blocking)}</span>
                  <span className="ml-auto tabular-nums">{blocking.length}</span>
                </div>
                <div className="space-y-0.5">
                  {blocking.map((edge) =>
                    renderNeighborRow(
                      edge.target,
                      edge.closed
                        ? t(($) => $.graph.badge_resolved)
                        : edge.via === "stage"
                          ? t(($) => $.graph.badge_stage)
                          : undefined,
                    ),
                  )}
                </div>
              </div>
            )}

            {parents.length > 0 && (
              <div className="space-y-1">
                <div className="flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <GitBranch className="size-3 text-brand" aria-hidden="true" />
                  <span>{t(($) => $.detail.section_parent_issue)}</span>
                </div>
                <div className="space-y-0.5">
                  {parents.map((edge) => renderNeighborRow(edge.source))}
                </div>
              </div>
            )}

            {children.length > 0 && (
              <div className="space-y-1">
                <div className="flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <GitBranch className="size-3 text-brand" aria-hidden="true" />
                  <span>{t(($) => $.detail.sub_issues_label)}</span>
                  <span className="ml-auto tabular-nums">{children.length}</span>
                </div>
                <div className="space-y-0.5">
                  {children.map((edge) =>
                    renderNeighborRow(
                      edge.target,
                      edge.stage != null
                        ? t(($) => $.stage.value, { n: edge.stage })
                        : undefined,
                    ),
                  )}
                </div>
              </div>
            )}

            {duplicateOf.length > 0 && (
              <div className="space-y-1">
                <div className="flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <ArrowRight className="size-3" aria-hidden="true" />
                  <span>{t(($) => $.duplicates.banner_prefix)}</span>
                </div>
                <div className="space-y-0.5">
                  {duplicateOf.map((edge) => renderNeighborRow(edge.target))}
                </div>
              </div>
            )}

            {duplicates.length > 0 && (
              <div className="space-y-1">
                <div className="flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <CircleEqual className="size-3" aria-hidden="true" />
                  <span>{t(($) => $.duplicates.section_title)}</span>
                  <span className="ml-auto tabular-nums">{duplicates.length}</span>
                </div>
                <div className="space-y-0.5">
                  {duplicates.map((edge) => renderNeighborRow(edge.source))}
                </div>
              </div>
            )}
          </div>
        )}
      </div>

      <div className="flex items-center justify-end gap-1.5 border-t px-3 py-2">
        {onPeek && (
          <Button type="button" variant="outline" size="xs" onClick={onPeek}>
            <Eye className="size-3.5" aria-hidden="true" />
            <span>{t(($) => $.graph.peek_issue)}</span>
          </Button>
        )}
        <AppLink
          href={paths.issueDetail(issueRouteRef(node))}
          newTabTitle={node.identifier}
          className={buttonVariants({ size: "xs" })}
        >
          <span>{t(($) => $.detail.open_issue_page)}</span>
          <ExternalLink className="size-3" aria-hidden="true" />
        </AppLink>
      </div>
    </aside>
  );
}
