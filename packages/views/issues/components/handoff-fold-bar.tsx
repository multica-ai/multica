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

/** Default bar heights (px) used only before live DOM measurement is available. */
const DEFAULT_FOLD_BAR_HEIGHT = 55;
const DEFAULT_COLLAPSE_BAR_HEIGHT = 33;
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

/**
 * Unified, interruptible in-thread handoff disclosure group.
 *
 * Replaces dual-key mount/unmount + WAAPI height animation on empty containers:
 * - Keeps a single stable React subtree across fold/unfold so parent re-renders
 *   never cancel or restart an in-flight transition.
 * - Keeps replies mounted and `inert` while collapsing so content folds smoothly
 *   instead of vanishing into an empty white gap on frame 0.
 * - Matches `HandoffFoldBar` (~55px) and `HandoffCollapseBar` (~33px) heights
 *   by starting/ending the body curtain at `foldBarH - collapseBarH` so total
 *   group height moves strictly monotonically with zero vertical jerk.
 * - Bounds transitioning height to the visible scroll container height (releasing
 *   to `height: auto; overflow: visible` at rest) and lets callers eagerly mount
 *   newly revealed rows on user expand (`forceVisible`) to avoid 320px
 *   placeholder flashes in virtualized threads.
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
  const foldBarRef = useRef<HTMLDivElement>(null);
  const collapseBarRef = useRef<HTMLDivElement>(null);
  const bodyOuterRef = useRef<HTMLDivElement>(null);
  const bodyInnerRef = useRef<HTMLDivElement>(null);

  const foldBarHeightRef = useRef(DEFAULT_FOLD_BAR_HEIGHT);
  const scrollParentRef = useRef(scrollParent);
  scrollParentRef.current = scrollParent;
  const userToggledRef = useRef(false);
  const prevExpandedRef = useRef(expanded);
  // Snapshot captured before switching to `"collapsing"` or interrupting mid-flight.
  const startGeometryRef = useRef<{ height: number; opacity: number } | null>(null);
  const settleTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearSettleTimer = useCallback(() => {
    if (settleTimerRef.current !== null) {
      clearTimeout(settleTimerRef.current);
      settleTimerRef.current = null;
    }
  }, []);

  const clearBodyInlineStyle = useCallback(() => {
    const el = bodyOuterRef.current;
    if (!el) return;
    el.style.transition = "";
    el.style.height = "";
    el.style.opacity = "";
    el.style.overflow = "";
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
      clearBodyInlineStyle();
      setPhase(expanded ? "expanded" : "folded");
      return;
    }

    if (expanded) {
      // Expanding from folded OR interrupting an in-flight collapse.
      const foldH = foldBarRef.current?.getBoundingClientRect().height;
      if (typeof foldH === "number" && foldH > 0) {
        foldBarHeightRef.current = foldH;
      }
      if (phase === "collapsing" && bodyOuterRef.current) {
        const liveH = bodyOuterRef.current.getBoundingClientRect().height;
        const liveOpacity = Number.parseFloat(getComputedStyle(bodyOuterRef.current).opacity);
        startGeometryRef.current = {
          height: liveH,
          opacity: Number.isFinite(liveOpacity) ? liveOpacity : 0.5,
        };
      } else {
        startGeometryRef.current = null;
      }
      setPhase("expanding");
    } else {
      // Collapsing from expanded OR interrupting an in-flight expand.
      const bodyEl = bodyOuterRef.current;
      if (!bodyEl) {
        setPhase("folded");
        return;
      }
      const liveH = bodyEl.getBoundingClientRect().height;
      const liveOpacity = Number.parseFloat(getComputedStyle(bodyEl).opacity);
      if (liveH < 1) {
        clearBodyInlineStyle();
        setPhase("folded");
        return;
      }
      const maxCurtain = resolveMaxCurtainHeight(scrollParentRef.current);
      startGeometryRef.current = {
        height: Math.min(liveH, maxCurtain),
        opacity: Number.isFinite(liveOpacity) ? liveOpacity : 1,
      };
      setPhase("collapsing");
    }
  }, [expanded, reducedMotion, phase, clearSettleTimer, clearBodyInlineStyle]);

  // Step 2: Drive the CSS height + opacity transition once the target phase DOM mounts.
  useLayoutEffect(() => {
    if (phase === "expanded") {
      clearBodyInlineStyle();
      return;
    }
    if (phase !== "expanding" && phase !== "collapsing") return;
    const outer = bodyOuterRef.current;
    const inner = bodyInnerRef.current;
    if (!outer || !inner) {
      setPhase(phase === "expanding" ? "expanded" : "folded");
      return;
    }

    const collapseBarH =
      collapseBarRef.current?.getBoundingClientRect().height || DEFAULT_COLLAPSE_BAR_HEIGHT;
    const restOverlapH = Math.max(0, foldBarHeightRef.current - collapseBarH);
    const maxCurtain = resolveMaxCurtainHeight(scrollParentRef.current);

    if (phase === "expanding") {
      const fullBodyH = inner.getBoundingClientRect().height || inner.scrollHeight;
      const targetH = Math.min(fullBodyH, maxCurtain);
      const startH = startGeometryRef.current?.height ?? Math.min(restOverlapH, targetH);
      const startOpacity = startGeometryRef.current?.opacity ?? 0;
      startGeometryRef.current = null;

      if (targetH < 1 || Math.abs(targetH - startH) < 1) {
        clearBodyInlineStyle();
        setPhase("expanded");
        return;
      }

      outer.style.transition = "none";
      outer.style.overflow = "hidden";
      outer.style.height = `${startH}px`;
      outer.style.opacity = String(startOpacity);
      // Commit start frame synchronously before paint, then target end height.
      void outer.offsetHeight;
      outer.style.transition = "";
      outer.style.height = `${targetH}px`;
      outer.style.opacity = "1";

      clearSettleTimer();
      settleTimerRef.current = setTimeout(() => {
        settleTimerRef.current = null;
        setPhase("expanded");
      }, UI_MOTION_DURATION.standard * 1000 + 80);
    } else {
      const startH =
        startGeometryRef.current?.height ??
        Math.min(inner.getBoundingClientRect().height || inner.scrollHeight, maxCurtain);
      const startOpacity = startGeometryRef.current?.opacity ?? 1;
      const endH = Math.min(restOverlapH, startH);
      startGeometryRef.current = null;

      if (startH < 1 || Math.abs(startH - endH) < 1) {
        setPhase("folded");
        return;
      }

      outer.style.transition = "none";
      outer.style.overflow = "hidden";
      outer.style.height = `${startH}px`;
      outer.style.opacity = String(startOpacity);
      void outer.offsetHeight;
      outer.style.transition = "";
      outer.style.height = `${endH}px`;
      outer.style.opacity = "0";

      clearSettleTimer();
      settleTimerRef.current = setTimeout(() => {
        settleTimerRef.current = null;
        // Keep the collapsed inline clip until React unmounts the body on
        // `phase === "folded"` — clearing inline styles early would flash the
        // body back to `height: auto` for one frame before unmount.
        setPhase("folded");
      }, UI_MOTION_DURATION.fast * 1000 + 80);
    }
  }, [phase, clearSettleTimer, clearBodyInlineStyle]);

  const handleTransitionEnd = useCallback(
    (event: TransitionEvent<HTMLDivElement>) => {
      if (event.target !== event.currentTarget || event.propertyName !== "height") return;
      clearSettleTimer();
      if (phase === "expanding") {
        setPhase("expanded");
      } else if (phase === "collapsing") {
        // Do NOT clear inline styles before React unmounts the body; otherwise
        // the collapsing container flashes back to full auto height for 1 frame.
        setPhase("folded");
      }
    },
    [phase, clearSettleTimer],
  );

  const handleExpandClick = useCallback(() => {
    const measured = foldBarRef.current?.getBoundingClientRect().height;
    if (typeof measured === "number" && measured > 0) {
      foldBarHeightRef.current = measured;
    }
    userToggledRef.current = true;
    onExpand();
  }, [onExpand]);

  const handleCollapseBarClick = useCallback(() => {
    userToggledRef.current = true;
    // Clicking the bar while mid-collapse immediately interrupts and re-expands.
    if (!expanded) {
      onExpand();
    } else {
      onCollapse();
    }
  }, [expanded, onExpand, onCollapse]);

  if (phase === "folded") {
    return (
      <div ref={foldBarRef} data-handoff-fold-group="" data-handoff-phase="folded">
        <HandoffFoldBar summary={summary} onExpand={handleExpandClick} />
      </div>
    );
  }

  const isCollapsing = phase === "collapsing";
  const isAnimating = phase === "expanding" || isCollapsing;

  return (
    <div data-handoff-fold-group="" data-handoff-phase={phase}>
      <div ref={collapseBarRef}>
        <HandoffCollapseBar summary={summary} onCollapse={handleCollapseBarClick} />
      </div>
      <div
        ref={bodyOuterRef}
        data-handoff-fold-body=""
        inert={isCollapsing || undefined}
        onTransitionEnd={handleTransitionEnd}
        className={cn(
          isAnimating &&
            "overflow-hidden transition-[height,opacity] ease-ui-out motion-reduce:transition-none",
          phase === "expanding" && "duration-200",
          isCollapsing && "duration-150",
        )}
      >
        <div ref={bodyInnerRef}>
          {children({ forceVisible: userToggledRef.current })}
        </div>
      </div>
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
