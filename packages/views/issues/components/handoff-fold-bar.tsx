"use client";

import { useLayoutEffect, useRef, type ReactNode } from "react";
import { ChevronsUpDown, ListChevronsDownUp } from "@multica/ui/icons";
import { Card } from "@multica/ui/components/ui/card";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useReducedMotion } from "@multica/core/appearance";
import { useActorName } from "@multica/core/workspace/hooks";
import type { HandoffActor, HandoffFoldSummary } from "@multica/core/issues/agent-handoff-fold";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT, useTimeAgo } from "../../i18n";

const MAX_SUMMARY_AVATARS = 3;

/** Matches CommentCard's responsive horizontal padding (`COMMENT_CARD_PX`). */
const FOLD_BAR_PX = "px-3 @[48rem]:px-[var(--comment-card-padding-x,1rem)]";

/**
 * Animates a user-triggered expand or collapse height + opacity transition
 * monotonically using WAAPI (packages/ui/docs/motion.md).
 *
 * - Initial mounts and Virtuoso scroll remounts receive `fromHeight === null`
 *   and render instantly with zero animation.
 * - Reduced motion (both app Appearance setting and OS `prefers-reduced-motion`)
 *   skips the animation so the end state lands in a single frame.
 * - Clips (`overflow: hidden`) ONLY while the height animates; restores
 *   `overflow: ""` on settle so focus rings inside replies are never clipped.
 */
export function HandoffMotionRegion({
  fromHeight,
  mode,
  onSettled,
  children,
}: {
  fromHeight: number | null;
  mode: "expand" | "collapse";
  onSettled?: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const reducedMotion = useReducedMotion();

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || fromHeight === null) return;
    if (reducedMotion || typeof el.animate !== "function") {
      onSettled?.();
      return;
    }
    const endHeight = el.getBoundingClientRect().height;
    if (Math.abs(endHeight - fromHeight) < 1) {
      onSettled?.();
      return;
    }
    const duration =
      (mode === "expand" ? UI_MOTION_DURATION.standard : UI_MOTION_DURATION.fast) * 1000;
    const anim = el.animate(
      mode === "expand"
        ? [
            { height: `${fromHeight}px`, opacity: 0.45, overflow: "hidden" },
            { height: `${endHeight}px`, opacity: 1, overflow: "hidden" },
          ]
        : [
            { height: `${fromHeight}px`, opacity: 0.75, overflow: "hidden" },
            { height: `${endHeight}px`, opacity: 1, overflow: "hidden" },
          ],
      { duration, easing: UI_EASE_OUT_CSS },
    );
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      onSettled?.();
    };
    anim.onfinish = finish;
    anim.oncancel = finish;
    return () => {
      anim.cancel();
    };
  }, [fromHeight, mode, reducedMotion, onSettled]);

  return (
    <div ref={ref} data-handoff-motion-region={mode}>
      {children}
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
