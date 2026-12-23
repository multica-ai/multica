"use client";

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type TransitionEvent,
} from "react";
import { ChevronsUpDown, ListChevronsDownUp } from "@multica/ui/icons";
import { Card } from "@multica/ui/components/ui/card";
import { UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useReducedMotion } from "@multica/core/appearance";
import { useActorName } from "@multica/core/workspace/hooks";
import type { HandoffActor, HandoffFoldSummary } from "@multica/core/issues/agent-handoff-fold";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT, useTimeAgo } from "../../i18n";

const MAX_SUMMARY_AVATARS = 3;

/** Matches CommentCard's responsive horizontal padding (`COMMENT_CARD_PX`). */
const FOLD_BAR_PX = "px-3 @[48rem]:px-[var(--comment-card-padding-x,1rem)]";

const DEFAULT_MAX_CURTAIN_HEIGHT = 840;
const MIN_CURTAIN_HEIGHT = 320;

type HandoffFoldPhase = "folded" | "expanding" | "expanded" | "collapsing";

function resolveMaxCurtainHeight(scrollParent: HTMLElement | null | undefined): number {
  const clientHeight = scrollParent?.clientHeight ?? 0;
  if (clientHeight > 0) return Math.max(MIN_CURTAIN_HEIGHT, clientHeight);
  if (typeof window !== "undefined" && window.innerHeight > 0) {
    return Math.max(MIN_CURTAIN_HEIGHT, window.innerHeight);
  }
  return DEFAULT_MAX_CURTAIN_HEIGHT;
}

function readLiveOpacity(el: HTMLElement | null, fallback: number): number {
  if (!el) return fallback;
  const parsed = Number.parseFloat(getComputedStyle(el).opacity);
  return Number.isFinite(parsed) ? parsed : fallback;
}

/**
 * Unified, interruptible in-thread handoff disclosure group.
 *
 * - Keeps a single persistent outer container across fold/unfold so parent
 *   re-renders never cancel or restart an in-flight transition.
 * - Crossfades `HandoffFoldBar` and `HandoffCollapseBar + replies` inside the
 *   same height-animated container during both `"expanding"` and `"collapsing"`,
 *   so the folded pill dissolves cleanly into/out of place while the container
 *   resizes — zero post-collapse pop, zero blank gap below the collapse bar,
 *   and zero height mismatch because the live target layer is measured directly.
 * - Keeps exiting layers `inert` + `pointer-events-none` while the incoming
 *   bar remains immediately clickable to reverse mid-flight.
 * - Bounds transitioning height to the visible scroll container height
 *   (releasing to `height: auto; overflow: visible` at rest) and lets callers
 *   eagerly mount newly revealed rows on user expand (`forceVisible`) to avoid
 *   320px placeholder flashes in virtualized threads.
 * - Lands in a single frame under reduced motion and never animates on initial
 *   mount or Virtuoso scroll remount.
 */
export function HandoffFoldGroup({
  expanded,
  summary,
  scrollParent,
  onExpand,
  onCollapse,
  children,
}: {
  expanded: boolean;
  summary: HandoffFoldSummary;
  scrollParent?: HTMLElement | null;
  onExpand: () => void;
  onCollapse: () => void;
  children: (opts: { forceVisible: boolean }) => ReactNode;
}) {
  const reducedMotion = useReducedMotion();
  const [phase, setPhase] = useState<HandoffFoldPhase>(() =>
    expanded ? "expanded" : "folded",
  );
  const groupRef = useRef<HTMLDivElement>(null);
  const foldLayerRef = useRef<HTMLDivElement>(null);
  const expandedLayerRef = useRef<HTMLDivElement>(null);

  const scrollParentRef = useRef(scrollParent);
  scrollParentRef.current = scrollParent;
  const userToggledRef = useRef(false);
  const prevExpandedRef = useRef(expanded);
  // Snapshot captured before entering `"expanding"` / `"collapsing"` or interrupting mid-flight.
  const startGeometryRef = useRef<{
    height: number;
    foldOpacity: number;
    expandedOpacity: number;
  } | null>(null);
  const settleTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearSettleTimer = useCallback(() => {
    if (settleTimerRef.current !== null) {
      clearTimeout(settleTimerRef.current);
      settleTimerRef.current = null;
    }
  }, []);

  const clearInlineStyles = useCallback(() => {
    const group = groupRef.current;
    if (group) {
      group.style.transition = "";
      group.style.height = "";
    }
    const fold = foldLayerRef.current;
    if (fold) {
      fold.style.transition = "";
      fold.style.opacity = "";
    }
    const expandedEl = expandedLayerRef.current;
    if (expandedEl) {
      expandedEl.style.transition = "";
      expandedEl.style.opacity = "";
    }
  }, []);

  useEffect(() => clearSettleTimer, [clearSettleTimer]);

  // Step 1: Detect external/user `expanded` prop changes and advance `phase`.
  useLayoutEffect(() => {
    const wasExpanded = prevExpandedRef.current;
    prevExpandedRef.current = expanded;
    if (wasExpanded === expanded) return;

    clearSettleTimer();

    if (reducedMotion) {
      startGeometryRef.current = null;
      clearInlineStyles();
      setPhase(expanded ? "expanded" : "folded");
      return;
    }

    const groupEl = groupRef.current;
    if (!groupEl) {
      setPhase(expanded ? "expanded" : "folded");
      return;
    }

    const liveH = groupEl.getBoundingClientRect().height;
    const maxCurtain = resolveMaxCurtainHeight(scrollParentRef.current);

    if (expanded) {
      const midFlight = phase === "collapsing";
      startGeometryRef.current = {
        height: liveH,
        foldOpacity: midFlight ? readLiveOpacity(foldLayerRef.current, 0.5) : 1,
        expandedOpacity: midFlight ? readLiveOpacity(expandedLayerRef.current, 0.5) : 0,
      };
      setPhase("expanding");
    } else {
      if (liveH < 1) {
        clearInlineStyles();
        setPhase("folded");
        return;
      }
      const midFlight = phase === "expanding";
      startGeometryRef.current = {
        height: Math.min(liveH, maxCurtain),
        foldOpacity: midFlight ? readLiveOpacity(foldLayerRef.current, 0.5) : 0,
        expandedOpacity: midFlight ? readLiveOpacity(expandedLayerRef.current, 0.5) : 1,
      };
      setPhase("collapsing");
    }
  }, [expanded, reducedMotion, phase, clearSettleTimer, clearInlineStyles]);

  // Step 2: Drive the container height + dual-layer crossfade once both layers mount.
  useLayoutEffect(() => {
    if (phase === "expanded" || phase === "folded") {
      clearInlineStyles();
      return;
    }

    const group = groupRef.current;
    const foldLayer = foldLayerRef.current;
    const expandedLayer = expandedLayerRef.current;
    if (!group || !foldLayer || !expandedLayer) {
      clearInlineStyles();
      setPhase(phase === "expanding" ? "expanded" : "folded");
      return;
    }

    const isExpanding = phase === "expanding";
    const maxCurtain = resolveMaxCurtainHeight(scrollParentRef.current);
    const snapshot = startGeometryRef.current;
    startGeometryRef.current = null;

    const foldH = foldLayer.getBoundingClientRect().height || foldLayer.scrollHeight;
    const expandedH = expandedLayer.getBoundingClientRect().height || expandedLayer.scrollHeight;

    const startH = snapshot?.height && snapshot.height > 0
      ? snapshot.height
      : isExpanding
        ? foldH
        : Math.min(expandedH, maxCurtain);
    const targetH = isExpanding ? Math.min(expandedH, maxCurtain) : foldH;
    const startFoldOpacity = snapshot?.foldOpacity ?? (isExpanding ? 1 : 0);
    const startExpandedOpacity = snapshot?.expandedOpacity ?? (isExpanding ? 0 : 1);

    if (startH < 1 || targetH < 1 || Math.abs(targetH - startH) < 1) {
      clearInlineStyles();
      setPhase(isExpanding ? "expanded" : "folded");
      return;
    }

    group.style.transition = "none";
    group.style.height = `${startH}px`;
    foldLayer.style.transition = "none";
    foldLayer.style.opacity = String(startFoldOpacity);
    expandedLayer.style.transition = "none";
    expandedLayer.style.opacity = String(startExpandedOpacity);

    // Commit start frame synchronously before paint, then animate to target.
    void group.offsetHeight;

    group.style.transition = "";
    group.style.height = `${targetH}px`;
    foldLayer.style.transition = "";
    foldLayer.style.opacity = isExpanding ? "0" : "1";
    expandedLayer.style.transition = "";
    expandedLayer.style.opacity = isExpanding ? "1" : "0";

    clearSettleTimer();
    const durationMs =
      (isExpanding ? UI_MOTION_DURATION.standard : UI_MOTION_DURATION.fast) * 1000;
    settleTimerRef.current = setTimeout(() => {
      settleTimerRef.current = null;
      setPhase(isExpanding ? "expanded" : "folded");
    }, durationMs + 80);
  }, [phase, clearSettleTimer, clearInlineStyles]);

  const handleTransitionEnd = useCallback(
    (event: TransitionEvent<HTMLDivElement>) => {
      if (event.target !== event.currentTarget || event.propertyName !== "height") return;
      clearSettleTimer();
      if (phase === "expanding") {
        setPhase("expanded");
      } else if (phase === "collapsing") {
        setPhase("folded");
      }
    },
    [phase, clearSettleTimer],
  );

  const handleExpandClick = useCallback(() => {
    userToggledRef.current = true;
    onExpand();
  }, [onExpand]);

  const handleCollapseBarClick = useCallback(() => {
    userToggledRef.current = true;
    onCollapse();
  }, [onCollapse]);

  const isExpanding = phase === "expanding";
  const isCollapsing = phase === "collapsing";
  const isAnimating = isExpanding || isCollapsing;
  const showFoldLayer = phase === "folded" || isAnimating;
  const showExpandedLayer = phase === "expanded" || isAnimating;

  return (
    <div
      ref={groupRef}
      data-handoff-fold-group=""
      data-handoff-phase={phase}
      onTransitionEnd={handleTransitionEnd}
      className={cn(
        isAnimating &&
          "relative overflow-hidden transition-[height] ease-ui-out motion-reduce:transition-none",
        isExpanding && "duration-200",
        isCollapsing && "duration-150",
      )}
    >
      {showFoldLayer && (
        <div
          key="fold"
          ref={foldLayerRef}
          data-handoff-fold-layer=""
          inert={isExpanding || undefined}
          className={cn(
            isExpanding &&
              "pointer-events-none absolute inset-x-0 top-0 transition-opacity duration-100 ease-ui-out motion-reduce:transition-none",
            isCollapsing &&
              "transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
          )}
        >
          <HandoffFoldBar summary={summary} onExpand={handleExpandClick} />
        </div>
      )}
      {showExpandedLayer && (
        <div
          key="expanded"
          ref={expandedLayerRef}
          data-handoff-expanded-layer=""
          inert={isCollapsing || undefined}
          className={cn(
            isExpanding &&
              "transition-opacity duration-200 ease-ui-out motion-reduce:transition-none",
            isCollapsing &&
              "pointer-events-none absolute inset-x-0 top-0 transition-opacity duration-100 ease-ui-out motion-reduce:transition-none",
          )}
        >
          <HandoffCollapseBar summary={summary} onCollapse={handleCollapseBarClick} />
          <div data-handoff-fold-body="">
            {children({ forceVisible: userToggledRef.current })}
          </div>
        </div>
      )}
    </div>
  );
}

function HandoffActorStack({
  actors,
  ringClass = "ring-muted",
}: {
  actors: readonly HandoffActor[];
  ringClass?: string;
}) {
  if (actors.length === 0) return null;
  return (
    <span className="inline-flex shrink-0 items-center -space-x-1">
      {actors.slice(0, MAX_SUMMARY_AVATARS).map((actor) => (
        <span
          key={`${actor.type}:${actor.id}`}
          className={cn("inline-flex rounded-full ring-[1.5px]", ringClass)}
        >
          <ActorAvatar
            actorType={actor.type}
            actorId={actor.id}
            name={actor.name}
            avatarUrl={actor.avatarUrl}
            profileRequiresDirectoryEntry
            size="xs"
          />
        </span>
      ))}
    </span>
  );
}

export function useHandoffSummaryLabel(summary: HandoffFoldSummary): string {
  const { t } = useT("issues");
  const { getActorName } = useActorName();

  const actorLabel = (actor: HandoffActor) =>
    actor.name || getActorName(actor.type, actor.id);

  if (summary.count === 1 && summary.actors[0]) {
    const from = actorLabel(summary.actors[0]);
    const to = summary.singleTarget
      ? getActorName(summary.singleTarget.type, summary.singleTarget.id)
      : null;
    if (summary.singleKind === "dispatch" && to) {
      return t(($) => $.comment.handoff_fold.single_dispatch, { from, to });
    }
    if (summary.singleKind === "leader" && to) {
      return t(($) => $.comment.handoff_fold.single_leader, { from, to });
    }
    if (to) {
      return t(($) => $.comment.handoff_fold.single_to, { from, to });
    }
    return t(($) => $.comment.handoff_fold.single_generic, { from });
  }

  if (summary.actors.length === 2 && summary.maxRound >= 2) {
    return t(($) => $.comment.handoff_fold.group_rounds, {
      count: summary.count,
      first: actorLabel(summary.actors[0]!),
      second: actorLabel(summary.actors[1]!),
      rounds: summary.maxRound,
    });
  }

  if (summary.actors.length === 2) {
    return t(($) => $.comment.handoff_fold.group_pair, {
      count: summary.count,
      first: actorLabel(summary.actors[0]!),
      second: actorLabel(summary.actors[1]!),
    });
  }

  return t(($) => $.comment.handoff_fold.group_generic, { count: summary.count });
}

function useHandoffTimeSpan(summary: HandoffFoldSummary): string {
  const timeAgo = useTimeAgo();
  const from = summary.firstAt ? timeAgo(summary.firstAt) : "";
  const to = summary.lastAt ? timeAgo(summary.lastAt) : "";
  if (!from && !to) return "";
  return from === to ? to : `${from} – ${to}`;
}

/**
 * In-thread A1 native inset rounded bar for folded intermediate agent-to-agent
 * handoff comments (MUL-11552). Mirrors `CommentsFoldBar`'s breathing-room
 * geometry inside `CommentCard`.
 */
export function HandoffFoldBar({
  summary,
  onExpand,
}: {
  summary: HandoffFoldSummary;
  onExpand: (fromHeight?: number) => void;
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const headline = useHandoffSummaryLabel(summary);
  const timeSpan = useHandoffTimeSpan(summary);

  return (
    <div
      ref={containerRef}
      data-handoff-fold-bar=""
      className={cn("border-t border-border/50 py-2.5", FOLD_BAR_PX)}
    >
      <button
        type="button"
        aria-expanded={false}
        onClick={() => onExpand(containerRef.current?.getBoundingClientRect().height)}
        className="flex w-full cursor-pointer items-center gap-2.5 rounded-lg bg-muted/45 px-3 py-2 text-left text-label text-muted-foreground transition-colors motion-reduce:transition-none hover:bg-muted/85 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <ChevronsUpDown className="size-3.5 shrink-0 text-faint-foreground" aria-hidden />
        <HandoffActorStack actors={summary.actors} ringClass="ring-muted" />
        <span className="min-w-0 flex-1 truncate">{headline}</span>
        {timeSpan && (
          <span className="shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground">
            {timeSpan}
          </span>
        )}
      </button>
    </div>
  );
}

/**
 * Minimal flush collapse bar rendered directly above an expanded handoff group.
 * Replies below render with zero extra indentation, zero vertical gutter line,
 * and the exact same left avatar axis as every other reply in the thread.
 */
export function HandoffCollapseBar({
  summary,
  onCollapse,
}: {
  summary: HandoffFoldSummary;
  onCollapse: () => void;
}) {
  const { t } = useT("issues");
  const headline = useHandoffSummaryLabel(summary);
  const timeSpan = useHandoffTimeSpan(summary);

  return (
    <button
      type="button"
      aria-expanded={true}
      data-handoff-collapse-bar=""
      onClick={onCollapse}
      className={cn(
        "flex w-full cursor-pointer items-center gap-2.5 border-t border-border/50 bg-muted/35 py-2 text-left text-caption text-muted-foreground transition-colors motion-reduce:transition-none hover:bg-muted/65 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
        FOLD_BAR_PX,
      )}
    >
      <ListChevronsDownUp className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
      <span className="min-w-0 flex-1 truncate">
        {t(($) => $.comment.handoff_fold.collapse_bar, { summary: headline })}
      </span>
      {timeSpan && (
        <span className="shrink-0 whitespace-nowrap tabular-nums text-muted-foreground">
          {timeSpan}
        </span>
      )}
    </button>
  );
}

/**
 * Top-level A1 fold card for consecutive standalone agent-handoff threads that
 * sit between visible discussions on the timeline.
 */
export function TopLevelHandoffFoldBar({
  summary,
  onExpand,
}: {
  summary: HandoffFoldSummary;
  onExpand: () => void;
}) {
  const headline = useHandoffSummaryLabel(summary);
  const timeSpan = useHandoffTimeSpan(summary);

  return (
    <Card className="!py-0 !gap-0 overflow-hidden" data-top-level-handoff-fold="">
      <button
        type="button"
        aria-expanded={false}
        onClick={onExpand}
        className="flex w-full cursor-pointer items-center gap-2.5 px-4 py-2.5 text-left text-label text-muted-foreground transition-colors motion-reduce:transition-none hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <ChevronsUpDown className="size-3.5 shrink-0 text-faint-foreground" aria-hidden />
        <HandoffActorStack actors={summary.actors} ringClass="ring-card" />
        <span className="min-w-0 flex-1 truncate">{headline}</span>
        {timeSpan && (
          <span className="shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground">
            {timeSpan}
          </span>
        )}
      </button>
    </Card>
  );
}

/**
 * Top-level flush collapse bar rendered directly above an expanded standalone
 * top-level handoff group so the reader can fold it back in place.
 */
export function TopLevelHandoffCollapseBar({
  summary,
  onCollapse,
}: {
  summary: HandoffFoldSummary;
  onCollapse: () => void;
}) {
  const { t } = useT("issues");
  const headline = useHandoffSummaryLabel(summary);
  const timeSpan = useHandoffTimeSpan(summary);

  return (
    <Card className="!py-0 !gap-0 overflow-hidden border-border/60 bg-muted/35" data-top-level-handoff-collapse="">
      <button
        type="button"
        aria-expanded={true}
        onClick={onCollapse}
        className="flex w-full cursor-pointer items-center gap-2.5 px-4 py-2 text-left text-caption text-muted-foreground transition-colors motion-reduce:transition-none hover:bg-muted/65 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <ListChevronsDownUp className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        <span className="min-w-0 flex-1 truncate">
          {t(($) => $.comment.handoff_fold.collapse_bar, { summary: headline })}
        </span>
        {timeSpan && (
          <span className="shrink-0 whitespace-nowrap tabular-nums text-muted-foreground">
            {timeSpan}
          </span>
        )}
      </button>
    </Card>
  );
}
