"use client";

import type { ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ArrowDown, ArrowUp } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

const JUMP_COUNT_CAP = 9;

/**
 * What floats over the end of the timeline, just above the composer: Jump to
 * latest at the right edge, and Back to top in the slot beside it. Both are
 * pinned to a fixed offset, so neither takes layout and neither can push the
 * other when it appears or leaves — the reading column never shifts.
 */
export function ComposerDock({
  jump,
  top,
  className,
}: {
  jump: ReactNode;
  /** Back to top: the slot to Jump to latest's left. */
  top?: ReactNode;
  /** Where the row sits: over the sticky composer, or pinned to the viewport bottom. */
  className: string;
}) {
  return (
    <div
      data-composer-dock=""
      className={cn(
        "pointer-events-none absolute inset-x-0 flex min-h-10 items-center justify-end",
        className,
      )}
    >
      <AnimatePresence initial={false}>{top}</AnimatePresence>
      <AnimatePresence initial={false}>{jump}</AnimatePresence>
    </div>
  );
}

/**
 * Jump to latest (MUL-8324, MUL-8951): a round button at the dock's right
 * edge, counting the comments that arrived while the reader was away. Its
 * name says the rest, in the tooltip.
 */
export function JumpToLatestButton({
  onClick,
  label,
  count = 0,
  animateEnter = true,
}: {
  onClick: () => void;
  label: string;
  /** Comments that arrived while the reader was away; `label` counts them too. */
  count?: number;
  /** Skip entrance slide/fade when appearing from initial mount layout measurement. */
  animateEnter?: boolean;
}) {
  const reduceMotion = useReducedMotion();
  const skipEnter = reduceMotion || !animateEnter;
  return (
    <motion.div
      data-jump-animate-enter={animateEnter ? "true" : "false"}
      initial={skipEnter ? false : { opacity: 0, y: 8, scale: 0.96 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: { duration: skipEnter ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={
        reduceMotion
          ? { opacity: 0, transition: { duration: 0 } }
          : {
              opacity: 0,
              y: 6,
              scale: 0.96,
              transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }
      }
      className="pointer-events-auto absolute right-0 top-1/2 -mt-5"
    >
      <TooltipHint label={label} side="top">
        <Button
          type="button"
          variant="outline"
          size="icon"
          aria-label={label}
          onClick={onClick}
          // eslint-disable-next-line no-restricted-syntax -- jump to latest, round beside the chat launcher's column
          className="relative size-10 rounded-full bg-background shadow-floating dark:bg-background dark:hover:bg-muted"
        >
          <ArrowDown />
          {count > 0 && (
            <span
              aria-hidden
              data-jump-count=""
              className="absolute -right-1 -top-1 flex h-4.5 min-w-4.5 items-center justify-center rounded-full bg-brand px-1 text-micro font-medium tabular-nums text-brand-foreground ring-2 ring-background"
            >
              {count > JUMP_COUNT_CAP ? `${JUMP_COUNT_CAP}+` : count}
            </span>
          )}
        </Button>
      </TooltipHint>
    </motion.div>
  );
}

/**
 * Back to top (#9805): the dock's other timeline jump — a round button that
 * returns the reader to the top of the document once they are more than a
 * viewport below it. Its name says the rest, in the tooltip.
 *
 * It sits in a slot one button plus one gap to the left of Jump to latest
 * (`right-12` = Jump to latest's `size-10` + a 0.5rem gap), the edge the
 * dock already gives floating timeline navigation and the ThreadMinimap rail
 * rides beside. Pinned rather than laid out, so the two never move each other:
 * an in-flow pair would slide the survivor into the empty slot when its
 * neighbour leaves, which is exactly what the reader is watching.
 */
export function BackToTopButton({
  onClick,
  label,
  animateEnter = true,
}: {
  onClick: () => void;
  label: string;
  /** Skip entrance slide/fade when appearing from initial mount layout measurement. */
  animateEnter?: boolean;
}) {
  const reduceMotion = useReducedMotion();
  const skipEnter = reduceMotion || !animateEnter;
  return (
    <motion.div
      data-back-to-top-animate-enter={animateEnter ? "true" : "false"}
      initial={skipEnter ? false : { opacity: 0, y: 8, scale: 0.96 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: { duration: skipEnter ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={
        reduceMotion
          ? { opacity: 0, transition: { duration: 0 } }
          : {
              opacity: 0,
              y: 6,
              scale: 0.96,
              transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }
      }
      className="pointer-events-auto absolute right-12 top-1/2 -mt-5"
    >
      <TooltipHint label={label} side="top">
        <Button
          type="button"
          variant="outline"
          size="icon"
          aria-label={label}
          onClick={onClick}
          // eslint-disable-next-line no-restricted-syntax -- back to top, round beside jump to latest
          className="relative size-10 rounded-full bg-background shadow-floating dark:bg-background dark:hover:bg-muted"
        >
          <ArrowUp />
        </Button>
      </TooltipHint>
    </motion.div>
  );
}
