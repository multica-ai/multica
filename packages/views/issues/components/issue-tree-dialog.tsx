"use client";

import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useQuery } from "@tanstack/react-query";
import { useReducedMotion } from "@multica/core/appearance";
import { issueStatusCategory } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueTreeOptions } from "@multica/core/issues/queries";
import { useIssueTreeViewStore, type IssueTreeDirection } from "@multica/core/issues/stores";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import type { IssueStatusCategory, IssueTreeResponse } from "@multica/core/types";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { CircleAlert, Minus, Network, Plus, Scan, X } from "@multica/ui/icons";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { DeferredTooltip } from "../../common/deferred-tooltip";
import { useT } from "../../i18n";
import { useStatusLabel } from "../utils/status-label";
import { StatusIcon } from "./status-icon";
import {
  buildIssueTreeModel,
  clampTreeZoom,
  computeDefaultCollapsedIds,
  computeFitZoom,
  computeOpeningZoom,
  findTreeFocusNode,
  getTreeLayoutMetrics,
  layoutIssueTree,
  MAX_TREE_ZOOM,
  MIN_TREE_ZOOM,
  TREE_ZOOM_STEP,
  type LayoutTreeEdge,
  type LayoutTreeNode,
  type TreeLayoutMetrics,
} from "./issue-tree-layout";

const MOTION_NODE_LIMIT = 160;

type PendingScrollTarget =
  | {
      kind: "focus-node";
      layoutWidth: number;
      layoutHeight: number;
      zoom: number;
      focusX: number;
      focusY: number;
    }
  | {
      kind: "viewport-point";
      layoutWidth: number;
      layoutHeight: number;
      zoom: number;
      worldX: number;
      worldY: number;
      vx: number;
      vy: number;
    }
  | {
      kind: "stage-center";
      layoutWidth: number;
      layoutHeight: number;
      zoom: number;
    };

const SKELETON_CARDS: Record<IssueTreeDirection, { left: string; top: string }[]> = {
  vertical: [
    { left: "calc(50% - 108px)", top: "44px" },
    { left: "calc(50% - 348px)", top: "184px" },
    { left: "calc(50% - 108px)", top: "184px" },
    { left: "calc(50% + 132px)", top: "184px" },
  ],
  horizontal: [
    { left: "calc(50% - 250px)", top: "calc(50% - 36px)" },
    { left: "calc(50% + 34px)", top: "calc(50% - 132px)" },
    { left: "calc(50% + 34px)", top: "calc(50% - 36px)" },
    { left: "calc(50% + 34px)", top: "calc(50% + 60px)" },
  ],
};

function TreeSkeleton({ direction }: { direction: IssueTreeDirection }) {
  const cardCls =
    "animate-skeleton motion-reduce:animate-none absolute h-[72px] w-[216px] rounded-lg border border-surface-border bg-surface p-3";
  const [root, first, second, third] = SKELETON_CARDS[direction];
  return (
    <div className="relative h-full min-h-[280px] w-full overflow-hidden">
      <div className={cardCls} style={root}>
        <div className="h-2 w-14 rounded-xs bg-muted" />
        <div className="mt-3 h-2.5 w-40 rounded-xs bg-muted" />
        <div className="mt-1.5 h-2.5 w-28 rounded-xs bg-muted" />
      </div>
      <div className={cardCls} style={first}>
        <div className="h-2 w-14 rounded-xs bg-muted" />
        <div className="mt-3 h-2.5 w-36 rounded-xs bg-muted" />
      </div>
      <div className={cardCls} style={second}>
        <div className="h-2 w-14 rounded-xs bg-muted" />
        <div className="mt-3 h-2.5 w-32 rounded-xs bg-muted" />
      </div>
      <div className={cardCls} style={third}>
        <div className="h-2 w-14 rounded-xs bg-muted" />
        <div className="mt-3 h-2.5 w-40 rounded-xs bg-muted" />
      </div>
    </div>
  );
}

interface TreeNodeCardProps {
  layoutNode: LayoutTreeNode;
  metrics: TreeLayoutMetrics;
  direction: IssueTreeDirection;
  href: string;
  statusColor: string | null;
  statusIcon: string | null;
  statusCategory: IssueStatusCategory | undefined;
  statusLabel: string;
  assigneeName: string | null;
  currentBadgeLabel: string;
  foldLabel: string;
  onNavigate: (event: ReactMouseEvent<HTMLAnchorElement>) => void;
  onToggleCollapse: (nodeId: string) => void;
}

const TreeNodeCardContent = memo(function TreeNodeCardContent({
  layoutNode,
  direction,
  href,
  statusColor,
  statusIcon,
  statusCategory,
  statusLabel,
  assigneeName,
  currentBadgeLabel,
  foldLabel,
  onNavigate,
  onToggleCollapse,
}: TreeNodeCardProps) {
  const { model, collapsed } = layoutNode;
  const node = model.data;
  const hasChildren = model.children.length > 0;

  const tooltipContent = (
    <div className="flex max-w-64 flex-col gap-0.5">
      <span className="font-medium text-foreground">
        {node.identifier} · {node.title}
      </span>
      <span className="text-micro text-muted-foreground">
        {assigneeName ? `${statusLabel} · ${assigneeName}` : statusLabel}
      </span>
    </div>
  );

  const card = (
    <div
      className={cn(
        "group relative h-full w-full rounded-lg bg-surface shadow-surface transition-colors motion-reduce:transition-none",
        model.isCurrent
          ? "border-2 border-primary ring-3 ring-primary/10"
          : "border border-surface-border hover:border-muted-foreground/40 hover:bg-surface-hover",
      )}
    >
      <AppLink
        href={href}
        onClick={onNavigate}
        aria-label={`${node.identifier} ${node.title}, ${statusLabel}`}
        className="absolute inset-0 rounded-lg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      />
      <div className="pointer-events-none relative z-10 flex h-full flex-col gap-0.5 px-2.5 pt-1.5 pb-1">
        <div className="flex min-w-0 items-center gap-1.5">
          <span role="img" aria-label={statusLabel} className="shrink-0">
            <StatusIcon
              status={node.status}
              color={statusColor}
              icon={statusIcon}
              category={statusCategory}
              className="h-3 w-3"
            />
          </span>
          <span className="truncate font-mono text-micro text-muted-foreground">
            {node.identifier}
          </span>
          <span className="flex-1" />
          {model.isCurrent && (
            <span className="shrink-0 rounded-xs bg-primary px-1.5 py-0.5 font-mono text-micro leading-none text-primary-foreground">
              {currentBadgeLabel}
            </span>
          )}
          {hasChildren && (
            <button
              type="button"
              data-tree-fold={node.id}
              aria-expanded={!collapsed}
              aria-label={foldLabel}
              onClick={(event) => {
                event.preventDefault();
                event.stopPropagation();
                onToggleCollapse(node.id);
              }}
              className="pointer-events-auto relative z-20 inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-xs border border-surface-border bg-surface-raised px-1 font-mono text-micro leading-none text-muted-foreground hover:bg-surface-selected hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {collapsed ? `+${model.descendantCount}` : "−"}
            </button>
          )}
        </div>
        <span
          className={cn(
            "line-clamp-2 wrap-anywhere text-label text-foreground",
            model.isCurrent && "font-semibold",
          )}
        >
          {node.title}
        </span>
      </div>
    </div>
  );

  // Toward the parent, so the tooltip does not cover the siblings.
  return (
    <DeferredTooltip
      content={tooltipContent}
      trigger={card}
      side={direction === "horizontal" ? "left" : "top"}
    />
  );
});

interface AnimatedTreeNodeProps extends TreeNodeCardProps {
  animateBranch: boolean;
}

const AnimatedTreeNode = memo(function AnimatedTreeNode({
  animateBranch,
  ...props
}: AnimatedTreeNodeProps) {
  const isPresent = useIsPresent();
  const { layoutNode, metrics, direction } = props;
  const { model, x, y } = layoutNode;
  const node = model.data;
  // Branches unfold away from the parent and fold back toward it.
  const towardParent = (distance: number) =>
    direction === "horizontal" ? { x: x - distance, y } : { x, y: y - distance };

  return (
    <motion.div
      data-tree-node={node.id}
      data-current={model.isCurrent ? "true" : undefined}
      inert={!isPresent || undefined}
      initial={animateBranch ? { ...towardParent(10), opacity: 0, scale: 0.96 } : false}
      animate={{ x, y, opacity: 1, scale: 1 }}
      exit={{
        ...towardParent(8),
        opacity: 0,
        scale: 0.96,
        transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
      transition={
        animateBranch
          ? { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }
          : { duration: 0 }
      }
      style={{
        left: 0,
        top: 0,
        width: metrics.nodeWidth,
        height: metrics.nodeHeight,
      }}
      className="absolute"
    >
      <TreeNodeCardContent {...props} />
    </motion.div>
  );
});

const StaticTreeNode = memo(function StaticTreeNode(props: TreeNodeCardProps) {
  const { layoutNode, metrics } = props;
  const { model, x, y } = layoutNode;
  return (
    <div
      data-tree-node={model.data.id}
      data-current={model.isCurrent ? "true" : undefined}
      style={{
        left: x,
        top: y,
        width: metrics.nodeWidth,
        height: metrics.nodeHeight,
      }}
      className="absolute"
    >
      <TreeNodeCardContent {...props} />
    </div>
  );
});

// Edges are drawn opaque inside a translucent group: where many edges share a
// segment (a parent with hundreds of children) they blend once as a layer
// instead of stacking their transparency into a solid line.
const EDGE_LAYERS = [
  { onCurrentPath: false, opacity: 0.14, strokeWidth: 1.5 },
  { onCurrentPath: true, opacity: 0.42, strokeWidth: 2 },
] as const;

function edgeLayerProps(layer: (typeof EDGE_LAYERS)[number]) {
  return {
    opacity: layer.opacity,
    fill: "none",
    stroke: "var(--foreground)",
    strokeWidth: layer.strokeWidth,
    strokeLinecap: "round" as const,
  };
}

export function IssueTreeDialog({
  wsId,
  issueId,
  rootIdentifierHint,
  open,
  onOpenChange,
}: {
  wsId: string;
  issueId: string;
  rootIdentifierHint?: string | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("issues");
  const reduceMotion = useReducedMotion();
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  const resolveStatusLabel = useStatusLabel(wsId);
  const {
    categoryOf: resolveStatusCategory,
    colorOf: resolveStatusColor,
    iconOf: resolveStatusIcon,
  } = useIssueStatuses(wsId);

  const [viewport, setViewport] = useState(() => ({
    width: typeof window !== "undefined" ? window.innerWidth : 1280,
    height: typeof window !== "undefined" ? window.innerHeight : 800,
  }));

  useEffect(() => {
    if (!open || typeof window === "undefined") return;
    const update = () => {
      setViewport({ width: window.innerWidth, height: window.innerHeight });
    };
    update();
    window.addEventListener("resize", update);
    return () => window.removeEventListener("resize", update);
  }, [open]);

  const direction = useIssueTreeViewStore((s) => s.direction);
  const setDirection = useIssueTreeViewStore((s) => s.setDirection);
  // Fades the tree in after a switch; opening the dialog has its own motion.
  const [directionSwitched, setDirectionSwitched] = useState(false);

  const metrics = useMemo(
    () => getTreeLayoutMetrics(viewport.width, viewport.height),
    [viewport.width, viewport.height],
  );

  const { data, isLoading, isError, isFetching, refetch, dataUpdatedAt } = useQuery({
    ...issueTreeOptions(wsId, issueId),
    enabled: open && !!issueId,
  });

  const prevOpenRef = useRef(false);
  const [dismissedNotice, setDismissedNotice] = useState(false);

  useEffect(() => {
    const wasOpen = prevOpenRef.current;
    prevOpenRef.current = open;
    if (open && !wasOpen) {
      setDismissedNotice(false);
      if (dataUpdatedAt > 0 && !isFetching) {
        void refetch();
      }
    }
  }, [open, dataUpdatedAt, isFetching, refetch]);

  const model = useMemo(() => (data ? buildIssueTreeModel(data) : null), [data]);

  const [collapsedIds, setCollapsedIds] = useState<Set<string>>(() => new Set());
  const [zoom, setZoom] = useState(1);
  const [animateBranch, setAnimateBranch] = useState(false);
  const [isPanning, setIsPanning] = useState(false);

  const canvasRef = useRef<HTMLDivElement | null>(null);
  const [canvasSize, setCanvasSize] = useState({ width: 0, height: 0 });
  const panStateRef = useRef<{
    startX: number;
    startY: number;
    scrollLeft: number;
    scrollTop: number;
  } | null>(null);

  const updateCanvasSize = useCallback((el: HTMLDivElement) => {
    const w = el.clientWidth;
    const h = el.clientHeight;
    setCanvasSize((prev) => (prev.width === w && prev.height === h ? prev : { width: w, height: h }));
  }, []);

  const setCanvasElement = useCallback(
    (el: HTMLDivElement | null) => {
      canvasRef.current = el;
      if (el) updateCanvasSize(el);
    },
    [updateCanvasSize],
  );

  useEffect(() => {
    const el = canvasRef.current;
    if (!open || !el) return;
    const measure = () => updateCanvasSize(el);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [open, model, updateCanvasSize]);

  const initializedIssueIdRef = useRef<string | null>(null);
  const initializedDataRef = useRef<IssueTreeResponse | null>(null);
  const lastInitializedCanvasRef = useRef<{ cw: number; ch: number } | null>(null);
  const userInteractedRef = useRef(false);
  const pendingScrollRef = useRef<PendingScrollTarget | null>(null);

  useEffect(() => {
    if (!open) {
      initializedIssueIdRef.current = null;
      initializedDataRef.current = null;
      lastInitializedCanvasRef.current = null;
      userInteractedRef.current = false;
      pendingScrollRef.current = null;
      setDirectionSwitched(false);
    }
  }, [open]);

  const layout = useMemo(
    () => (model ? layoutIssueTree(model.root, collapsedIds, metrics, direction) : null),
    [model, collapsedIds, metrics, direction],
  );

  // Initialize default collapse, fit zoom, and center on current node on open,
  // fresh refetch payloads before user interaction, or canvas settle before interaction.
  useEffect(() => {
    if (!open || !model) return;
    const realW = canvasRef.current?.clientWidth || canvasSize.width;
    const realH = canvasRef.current?.clientHeight || canvasSize.height;
    const cw = realW || 880;
    const ch = realH || 580;

    const issueChanged = initializedIssueIdRef.current !== issueId;
    if (issueChanged) {
      userInteractedRef.current = false;
    }

    const dataChanged = initializedDataRef.current !== (data ?? null);
    const prevCanvas = lastInitializedCanvasRef.current;
    const canvasChanged =
      realW > 0 &&
      realH > 0 &&
      (!prevCanvas ||
        Math.abs(realW - prevCanvas.cw) > 1 ||
        Math.abs(realH - prevCanvas.ch) > 1);

    const shouldInit =
      issueChanged ||
      (dataChanged && !userInteractedRef.current) ||
      (canvasChanged && !userInteractedRef.current);

    if (!shouldInit) return;

    const initialCollapsed = computeDefaultCollapsedIds(model);
    const initialLayout = layoutIssueTree(model.root, initialCollapsed, metrics, direction);
    const fitZoom = computeOpeningZoom(
      direction,
      cw,
      ch,
      initialLayout.width,
      initialLayout.height,
    );

    initializedIssueIdRef.current = issueId;
    initializedDataRef.current = data ?? null;
    lastInitializedCanvasRef.current = realW > 0 && realH > 0 ? { cw: realW, ch: realH } : null;

    setAnimateBranch(false);
    setCollapsedIds(initialCollapsed);
    setZoom(fitZoom);

    pendingScrollRef.current = initialLayout.currentNode
      ? {
          kind: "focus-node",
          layoutWidth: initialLayout.width,
          layoutHeight: initialLayout.height,
          zoom: fitZoom,
          focusX: initialLayout.currentNode.x,
          focusY: initialLayout.currentNode.y,
        }
      : null;
  }, [open, issueId, data, model, metrics, direction, canvasSize.width, canvasSize.height]);

  const applyPendingScroll = useCallback((): boolean => {
    const pending = pendingScrollRef.current;
    const el = canvasRef.current;
    if (!open || !pending || !el || !layout) {
      if (!open || !layout) pendingScrollRef.current = null;
      return true;
    }

    const matchesPendingLayout =
      Math.abs(layout.width - pending.layoutWidth) < 1 &&
      Math.abs(layout.height - pending.layoutHeight) < 1 &&
      Math.abs(zoom - pending.zoom) < 0.001;
    if (!matchesPendingLayout) return false;

    const cw = el.clientWidth;
    const ch = el.clientHeight;
    if (cw === 0 || ch === 0) return false;

    const scaledW = pending.layoutWidth * pending.zoom;
    const scaledH = pending.layoutHeight * pending.zoom;
    const stageW = Math.max(cw, scaledW);
    const stageH = Math.max(ch, scaledH);

    // Ensure the browser has committed the scrollable stage dimensions before setting offsets.
    if (el.scrollWidth < Math.floor(stageW) - 2 || el.scrollHeight < Math.floor(stageH) - 2) {
      return false;
    }

    const offX = (stageW - scaledW) / 2;
    const offY = (stageH - scaledH) / 2;
    let rawLeft = 0;
    let rawTop = 0;
    if (pending.kind === "focus-node") {
      const cx = offX + (pending.focusX + metrics.nodeWidth / 2) * pending.zoom;
      const cy = offY + (pending.focusY + metrics.nodeHeight / 2) * pending.zoom;
      rawLeft = cx - cw / 2;
      rawTop = cy - ch / 2;
    } else if (pending.kind === "viewport-point") {
      rawLeft = offX + pending.worldX * pending.zoom - pending.vx;
      rawTop = offY + pending.worldY * pending.zoom - pending.vy;
    } else {
      rawLeft = (stageW - cw) / 2;
      rawTop = (stageH - ch) / 2;
    }

    const maxLeft = Math.max(0, el.scrollWidth - cw);
    const maxTop = Math.max(0, el.scrollHeight - ch);
    el.scrollLeft = Math.min(maxLeft, Math.max(0, rawLeft));
    el.scrollTop = Math.min(maxTop, Math.max(0, rawTop));
    pendingScrollRef.current = null;
    return true;
  }, [open, layout, zoom, metrics.nodeWidth, metrics.nodeHeight]);

  useLayoutEffect(() => {
    if (applyPendingScroll()) return;
    if (typeof window === "undefined") return;
    let raf2 = 0;
    const raf1 = window.requestAnimationFrame(() => {
      if (applyPendingScroll()) return;
      raf2 = window.requestAnimationFrame(() => {
        applyPendingScroll();
      });
    });
    return () => {
      window.cancelAnimationFrame(raf1);
      if (raf2) window.cancelAnimationFrame(raf2);
    };
  });

  const handleToggleCollapse = useCallback((nodeId: string) => {
    userInteractedRef.current = true;
    pendingScrollRef.current = null;
    setAnimateBranch(true);
    setCollapsedIds((prev) => {
      const next = new Set(prev);
      if (next.has(nodeId)) next.delete(nodeId);
      else next.add(nodeId);
      return next;
    });
  }, []);

  const handleNavigate = useCallback(
    (event: ReactMouseEvent<HTMLAnchorElement>) => {
      if (
        event.metaKey ||
        event.ctrlKey ||
        event.shiftKey ||
        event.altKey ||
        event.button !== 0
      ) {
        return;
      }
      onOpenChange(false);
    },
    [onOpenChange],
  );

  const applyZoom = useCallback(
    (nextZoomRaw: number, anchor?: { clientX: number; clientY: number }) => {
      userInteractedRef.current = true;
      const nextZoom = clampTreeZoom(nextZoomRaw, MIN_TREE_ZOOM, MAX_TREE_ZOOM);
      if (nextZoom === zoom) return;
      setAnimateBranch(false);

      const el = canvasRef.current;
      if (el && layout) {
        const cw = el.clientWidth;
        const ch = el.clientHeight;
        const prevScaledW = layout.width * zoom;
        const prevScaledH = layout.height * zoom;
        const prevStageW = Math.max(cw, prevScaledW);
        const prevStageH = Math.max(ch, prevScaledH);
        const prevOffX = (prevStageW - prevScaledW) / 2;
        const prevOffY = (prevStageH - prevScaledH) / 2;

        const rect = el.getBoundingClientRect();
        const vx = anchor ? anchor.clientX - rect.left : cw / 2;
        const vy = anchor ? anchor.clientY - rect.top : ch / 2;
        const worldX = (el.scrollLeft + vx - prevOffX) / zoom;
        const worldY = (el.scrollTop + vy - prevOffY) / zoom;

        pendingScrollRef.current = {
          kind: "viewport-point",
          layoutWidth: layout.width,
          layoutHeight: layout.height,
          zoom: nextZoom,
          worldX,
          worldY,
          vx,
          vy,
        };
        setZoom(nextZoom);
        return;
      }

      setZoom(nextZoom);
    },
    [zoom, layout],
  );

  const handleFitView = useCallback(() => {
    userInteractedRef.current = true;
    setAnimateBranch(false);
    const el = canvasRef.current;
    if (!el || !layout) return;
    const cw = el.clientWidth;
    const ch = el.clientHeight;
    // Left-to-right keeps text readable instead of fitting every sibling, so
    // the tree can overflow: center the current issue, not the stage.
    const horizontal = direction === "horizontal";
    const fit = horizontal
      ? computeOpeningZoom(direction, cw, ch, layout.width, layout.height)
      : computeFitZoom(cw, ch, layout.width, layout.height, MIN_TREE_ZOOM, 1);
    const focus = horizontal ? findTreeFocusNode(layout) : null;
    const target = { layoutWidth: layout.width, layoutHeight: layout.height, zoom: fit };
    pendingScrollRef.current = focus
      ? { kind: "focus-node", ...target, focusX: focus.x, focusY: focus.y }
      : { kind: "stage-center", ...target };
    if (fit === zoom) {
      if (!applyPendingScroll() && typeof window !== "undefined") {
        window.requestAnimationFrame(() => {
          applyPendingScroll();
        });
      }
      return;
    }
    setZoom(fit);
  }, [layout, zoom, direction, applyPendingScroll]);

  const nextDirection: IssueTreeDirection = direction === "horizontal" ? "vertical" : "horizontal";

  // Collapsed branches carry over; the zoom and position are chosen again,
  // because neither means the same thing once the axes swap.
  const handleSwitchDirection = useCallback(() => {
    const el = canvasRef.current;
    if (!el || !model) return;
    const nextLayout = layoutIssueTree(model.root, collapsedIds, metrics, nextDirection);
    const nextZoom = computeOpeningZoom(
      nextDirection,
      el.clientWidth,
      el.clientHeight,
      nextLayout.width,
      nextLayout.height,
    );
    const focus = findTreeFocusNode(nextLayout);
    pendingScrollRef.current = focus
      ? {
          kind: "focus-node",
          layoutWidth: nextLayout.width,
          layoutHeight: nextLayout.height,
          zoom: nextZoom,
          focusX: focus.x,
          focusY: focus.y,
        }
      : null;
    setAnimateBranch(false);
    setDirectionSwitched(true);
    setZoom(nextZoom);
    setDirection(nextDirection);
  }, [model, collapsedIds, metrics, nextDirection, setDirection]);

  // Ctrl / Cmd + wheel zooms around cursor; plain wheel scrolls normally.
  useEffect(() => {
    const el = canvasRef.current;
    if (!open || !el) return;
    const onWheel = (event: WheelEvent) => {
      userInteractedRef.current = true;
      pendingScrollRef.current = null;
      if (!event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      const delta = event.deltaY < 0 ? TREE_ZOOM_STEP : -TREE_ZOOM_STEP;
      applyZoom(zoom + delta, { clientX: event.clientX, clientY: event.clientY });
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [open, zoom, applyZoom]);

  const handleCanvasPointerDown = useCallback(
    (event: ReactPointerEvent<HTMLDivElement>) => {
      if (event.button !== 0) return;
      const target = event.target as Element | null;
      if (target?.closest("a, button, [data-tree-node]")) return;
      const el = canvasRef.current;
      if (!el) return;
      userInteractedRef.current = true;
      pendingScrollRef.current = null;
      panStateRef.current = {
        startX: event.clientX,
        startY: event.clientY,
        scrollLeft: el.scrollLeft,
        scrollTop: el.scrollTop,
      };
      setIsPanning(true);
    },
    [],
  );

  useEffect(() => {
    if (!isPanning) return;
    const onPointerMove = (event: PointerEvent) => {
      const pan = panStateRef.current;
      const el = canvasRef.current;
      if (!pan || !el) return;
      el.scrollLeft = pan.scrollLeft - (event.clientX - pan.startX);
      el.scrollTop = pan.scrollTop - (event.clientY - pan.startY);
    };
    const onPointerUp = () => {
      panStateRef.current = null;
      setIsPanning(false);
    };
    window.addEventListener("pointermove", onPointerMove);
    window.addEventListener("pointerup", onPointerUp);
    window.addEventListener("pointercancel", onPointerUp);
    return () => {
      window.removeEventListener("pointermove", onPointerMove);
      window.removeEventListener("pointerup", onPointerUp);
      window.removeEventListener("pointercancel", onPointerUp);
    };
  }, [isPanning]);

  const showError = isError && !isFetching;
  const showLoading = isLoading || (isFetching && (!model || isError));
  const controlsDisabled = showLoading || showError || !layout;
  const rootIdentifier = model?.root.data.identifier ?? rootIdentifierHint ?? "";
  const isCompactHeight = viewport.height > 0 && viewport.height < 600;
  const enableMotionTree = !reduceMotion && !!model && model.totalCount <= MOTION_NODE_LIMIT;

  const cw = canvasSize.width || 880;
  const ch = canvasSize.height || 580;
  const scaledWidth = layout ? layout.width * zoom : cw;
  const scaledHeight = layout ? layout.height * zoom : ch;
  const stageWidth = Math.max(cw, scaledWidth);
  const stageHeight = Math.max(ch, scaledHeight);
  const offsetX = (stageWidth - scaledWidth) / 2;
  const offsetY = (stageHeight - scaledHeight) / 2;

  const summaryText = showLoading
    ? t(($) => $.detail.task_tree_loading_short)
    : showError
      ? t(($) => $.detail.task_tree_failed_short)
      : layout
        ? t(($) => $.detail.task_tree_summary, {
            nodes: t(($) => $.detail.task_tree_node_count, { count: layout.visibleCount }),
            levels: t(($) => $.detail.task_tree_level_count, { count: layout.maxDepth + 1 }),
          })
        : "";

  const liveAnnouncement =
    !showLoading && !showError && layout
      ? t(($) => $.detail.task_tree_loaded_announcement, { count: layout.visibleCount })
      : "";

  const renderTreeStage = () => {
    if (!model || !layout) return null;

    const renderEdges = (edges: LayoutTreeEdge[]) =>
      enableMotionTree ? (
        <AnimatePresence initial={false}>
          {edges.map((edge) => (
            <motion.path
              key={edge.id}
              initial={animateBranch ? { opacity: 0, d: edge.pathD } : false}
              animate={{ opacity: 1, d: edge.pathD }}
              exit={{
                opacity: 0,
                transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
              }}
              transition={
                animateBranch
                  ? { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }
                  : { duration: 0 }
              }
            />
          ))}
        </AnimatePresence>
      ) : (
        edges.map((edge) => <path key={edge.id} d={edge.pathD} />)
      );
    const svgEdges = EDGE_LAYERS.map((layer) => (
      <g key={layer.onCurrentPath ? "current-path" : "rest"} {...edgeLayerProps(layer)}>
        {renderEdges(layout.edges.filter((edge) => edge.onCurrentPath === layer.onCurrentPath))}
      </g>
    ));

    const renderedNodes = layout.nodes.map((layoutNode) => {
      const node = layoutNode.model.data;
      const statusLabel = resolveStatusLabel(node.status);
      const statusCategory =
        issueStatusCategory(node) ?? resolveStatusCategory(node.status) ?? undefined;
      const statusColor = resolveStatusColor(node.status);
      const statusIcon = resolveStatusIcon(node.status);
      const assigneeName =
        node.assignee_type && node.assignee_id
          ? getActorName(node.assignee_type, node.assignee_id)
          : null;
      const foldLabel = layoutNode.collapsed
        ? t(($) => $.detail.task_tree_expand, {
            identifier: node.identifier,
            count: layoutNode.model.descendantCount,
          })
        : t(($) => $.detail.task_tree_collapse, {
            identifier: node.identifier,
            count: layoutNode.model.descendantCount,
          });

      const cardProps: TreeNodeCardProps = {
        layoutNode,
        metrics,
        direction,
        href: paths.issueDetail(issueRouteRef(node)),
        statusColor,
        statusIcon,
        statusCategory,
        statusLabel,
        assigneeName,
        currentBadgeLabel: t(($) => $.detail.task_tree_current_badge),
        foldLabel,
        onNavigate: handleNavigate,
        onToggleCollapse: handleToggleCollapse,
      };

      return enableMotionTree ? (
        <AnimatedTreeNode
          key={node.id}
          animateBranch={animateBranch}
          {...cardProps}
        />
      ) : (
        <StaticTreeNode key={node.id} {...cardProps} />
      );
    });

    const innerContent = (
      <>
        <svg
          className="pointer-events-none absolute inset-0 overflow-visible"
          width={layout.width}
          height={layout.height}
          viewBox={`0 0 ${layout.width} ${layout.height}`}
          aria-hidden="true"
        >
          {svgEdges}
        </svg>
        {enableMotionTree ? (
          <AnimatePresence initial={false}>{renderedNodes}</AnimatePresence>
        ) : (
          renderedNodes
        )}
      </>
    );

    const innerLayer = (
      <div
        data-slot="task-tree-inner"
        className={enableMotionTree ? "origin-top-left" : "absolute origin-top-left"}
        style={
          enableMotionTree
            ? {
                width: layout.width,
                height: layout.height,
                transform: `scale(${zoom})`,
              }
            : {
                width: layout.width,
                height: layout.height,
                left: offsetX,
                top: offsetY,
                transform: `scale(${zoom})`,
              }
        }
      >
        {innerContent}
      </div>
    );

    return (
      <div
        // Every node moves when the axes swap, so the tree is replaced and
        // faded in rather than sent flying across the canvas.
        key={direction}
        data-slot="task-tree-stage"
        data-direction={direction}
        className={cn(
          "relative overflow-hidden",
          directionSwitched && !reduceMotion && "animate-inbox-enter-fade",
        )}
        style={{ width: stageWidth, height: stageHeight }}
      >
        {enableMotionTree ? (
          <motion.div
            data-slot="task-tree-motion-wrapper"
            className="absolute"
            initial={false}
            animate={{ x: offsetX, y: offsetY }}
            transition={
              animateBranch
                ? { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }
                : { duration: 0 }
            }
            style={{
              left: 0,
              top: 0,
              width: scaledWidth,
              height: scaledHeight,
            }}
          >
            {innerLayer}
          </motion.div>
        ) : (
          innerLayer
        )}

        {model.totalCount === 1 && (
          <div className="pointer-events-none absolute inset-x-0 bottom-6 text-center text-caption text-faint-foreground">
            {t(($) => $.detail.task_tree_empty_hint)}
          </div>
        )}
      </div>
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        aria-label={t(($) => $.detail.task_tree_title)}
        className="flex h-[calc(100%-1rem)] max-h-none w-[calc(100%-1rem)] max-w-none flex-col gap-0 overflow-hidden bg-surface-raised p-0 sm:max-w-none md:h-[min(760px,calc(100%-2rem))] md:max-h-[calc(100%-2rem)] md:w-[min(1120px,calc(100%-2rem))]"
      >
        <div
          className={cn(
            "flex shrink-0 items-center gap-2 border-b border-surface-border px-4",
            isCompactHeight ? "h-11" : "h-[46px]",
          )}
        >
          <DialogTitle className="text-body font-semibold text-foreground">
            {t(($) => $.detail.task_tree_title)}
          </DialogTitle>
          {rootIdentifier && (
            <span className="rounded-xs bg-muted px-1.5 py-0.5 font-mono text-micro text-muted-foreground">
              {rootIdentifier}
            </span>
          )}
          <div className="flex-1" />
          <IconButton
            size="icon-sm"
            label={t(($) => $.detail.task_tree_close)}
            tooltipSide="bottom"
            onClick={() => onOpenChange(false)}
          >
            <X className="size-4" />
          </IconButton>
        </div>

        {!showLoading && !showError && data?.truncated && !dismissedNotice && (
          <div className="flex shrink-0 items-center justify-between gap-2 border-b border-surface-border bg-surface px-4 py-1.5 text-caption text-muted-foreground">
            <span>
              {data.truncated_reason === "nodes"
                ? t(($) => $.detail.task_tree_truncated_nodes, {
                    count: data.nodes.length,
                  })
                : t(($) => $.detail.task_tree_truncated_depth, {
                    // max_depth counts edges below the root; levels count the
                    // root too, like the summary in the footer.
                    levels: (data.max_depth ?? 20) + 1,
                  })}
            </span>
            <IconButton
              size="icon-xs"
              label={t(($) => $.detail.task_tree_dismiss_notice)}
              onClick={() => setDismissedNotice(true)}
            >
              <X className="size-3.5" />
            </IconButton>
          </div>
        )}

        <div
          ref={setCanvasElement}
          data-slot="task-tree-canvas"
          onPointerDown={handleCanvasPointerDown}
          onTouchStart={() => {
            userInteractedRef.current = true;
            pendingScrollRef.current = null;
          }}
          style={{
            backgroundImage:
              "radial-gradient(circle at 1px 1px, color-mix(in oklab, var(--foreground) 6%, transparent) 1px, transparent 0)",
            backgroundSize: "20px 20px",
          }}
          className={cn(
            "relative min-h-0 flex-1 overflow-auto bg-page-canvas",
            !showLoading && !showError && (isPanning ? "cursor-grabbing select-none" : "cursor-grab"),
          )}
        >
          {showLoading ? (
            <>
              <TreeSkeleton direction={direction} />
              <div className="pointer-events-none absolute inset-x-0 bottom-3.5 text-center text-caption text-faint-foreground">
                {t(($) => $.detail.task_tree_loading)}
              </div>
            </>
          ) : showError ? (
            <div
              role="alert"
              className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center"
            >
              <div className="flex size-8 items-center justify-center rounded-full bg-destructive/10 text-destructive">
                <CircleAlert className="size-4" />
              </div>
              <div className="text-label font-semibold text-foreground">
                {t(($) => $.detail.task_tree_error_title)}
              </div>
              <p className="max-w-xs text-caption text-muted-foreground">
                {t(($) => $.detail.task_tree_error_body)}
              </p>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="mt-1"
                onClick={() => void refetch()}
              >
                {t(($) => $.detail.task_tree_retry)}
              </Button>
            </div>
          ) : (
            renderTreeStage()
          )}
        </div>

        <div
          className={cn(
            "flex shrink-0 items-center gap-2 border-t border-surface-border px-3 text-caption text-muted-foreground",
            isCompactHeight ? "h-9" : "h-10",
          )}
        >
          <div className="inline-flex items-center gap-0.5">
            <IconButton
              size="icon-xs"
              label={t(($) => $.detail.task_tree_zoom_out)}
              disabled={controlsDisabled || zoom <= MIN_TREE_ZOOM}
              onClick={() => applyZoom(zoom - TREE_ZOOM_STEP)}
              className="hidden md:inline-flex"
            >
              <Minus className="size-3.5" />
            </IconButton>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={controlsDisabled}
              aria-label={t(($) => $.detail.task_tree_zoom_reset)}
              onClick={() => applyZoom(1)}
              className="h-6 min-w-10 px-1.5 font-mono text-micro tabular-nums text-muted-foreground"
            >
              {Math.round(zoom * 100)}%
            </Button>
            <IconButton
              size="icon-xs"
              label={t(($) => $.detail.task_tree_zoom_in)}
              disabled={controlsDisabled || zoom >= MAX_TREE_ZOOM}
              onClick={() => applyZoom(zoom + TREE_ZOOM_STEP)}
              className="hidden md:inline-flex"
            >
              <Plus className="size-3.5" />
            </IconButton>
            <IconButton
              size="icon-xs"
              label={t(($) => $.detail.task_tree_fit_view)}
              disabled={controlsDisabled}
              onClick={handleFitView}
            >
              <Scan className="size-3.5" />
            </IconButton>
            <IconButton
              size="icon-xs"
              label={
                nextDirection === "horizontal"
                  ? t(($) => $.detail.task_tree_layout_horizontal)
                  : t(($) => $.detail.task_tree_layout_vertical)
              }
              disabled={controlsDisabled}
              onClick={handleSwitchDirection}
            >
              {/* Shows the layout the button switches to. */}
              <Network
                className={cn("size-3.5", nextDirection === "horizontal" && "-rotate-90")}
              />
            </IconButton>
          </div>

          <div className="flex-1" />

          <span className="text-micro tabular-nums text-faint-foreground">
            {summaryText}
          </span>
          <span className="sr-only" aria-live="polite">
            {liveAnnouncement}
          </span>
        </div>
      </DialogContent>
    </Dialog>
  );
}
