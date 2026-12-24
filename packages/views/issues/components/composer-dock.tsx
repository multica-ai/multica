"use client";

import type { ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ArrowDown, ArrowUp } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

/**
 * What floats over the end of the timeline, centered just above the composer:
 * an offscreen open-question jump pill, the previous agent comment step, and
 * Jump to latest. Takes no layout so
 * the reading column never shifts when either appears or leaves.
 */
export function ComposerDock({
  question,
  previous,
  jump,
  className,
}: {
  question?: ReactNode;
  /** Steps up to the previous agent comment. */
  previous?: ReactNode;
  jump: ReactNode;
  /** Where the row sits: over the sticky composer, or pinned to the viewport bottom. */
  className: string;
}) {
  return (
    <div
      data-composer-dock=""
      className={cn(
        "pointer-events-none absolute inset-x-0 flex min-h-8 items-center justify-center gap-2 px-4",
        className,
      )}
    >
      <AnimatePresence initial={false}>
        {question}
        {previous}
        {jump}
      </AnimatePresence>
    </div>
  );
}

export const ISSUE_FLOATING_BUTTON = "rounded-full bg-background shadow-menu dark:bg-background dark:hover:bg-muted";

/**
 * Jump to latest (MUL-8324, MUL-8951, MUL-11461): centered above the composer,
 * matching Chat's JumpToLiveEndButton — a compact 32px round button at rest
 * that expands smoothly into an unread pill when new comments arrive while the
 * reader is away.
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
  const isPresent = useIsPresent();
  const skipEnter = reduceMotion || !animateEnter;
  const hasNew = count > 0;

  return (
    <motion.div
      data-jump-animate-enter={animateEnter ? "true" : "false"}
      inert={!isPresent || undefined}
      initial={skipEnter ? false : { opacity: 0, y: 8, scale: 0.92 }}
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
              scale: 0.92,
              transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }
      }
      className="pointer-events-none"
    >
      {/* Keep Tooltip permanently mounted and toggle `disabled` so the Button
          DOM node is never remounted when `count` transitions 0 ↔ 1 — keeping
          keyboard focus intact and allowing the pill width transition to play. */}
      <Tooltip disabled={hasNew}>
        <TooltipTrigger
          render={
            <Button
              type="button"
              variant="outline"
              size="sm"
              aria-label={hasNew ? undefined : label}
              onClick={onClick}
              className={cn(
                ISSUE_FLOATING_BUTTON,
                "pointer-events-auto h-8 min-w-8 gap-0 transition-[padding,border-color] duration-150 ease-ui-out motion-reduce:transition-none",
                hasNew ? "border-brand/35 px-3" : "px-0",
              )}
            >
              <AnimatePresence initial={false}>
                {hasNew && (
                  <motion.span
                    key="new-comments-pill"
                    data-jump-new-pill=""
                    initial={reduceMotion ? false : { opacity: 0, width: 0 }}
                    animate={{
                      opacity: 1,
                      width: "auto",
                      transition: { duration: reduceMotion ? 0 : 0.16, ease: UI_EASE_OUT },
                    }}
                    exit={
                      reduceMotion
                        ? { opacity: 0, transition: { duration: 0 } }
                        : {
                            opacity: 0,
                            width: 0,
                            transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                          }
                    }
                    className="inline-flex items-center overflow-hidden whitespace-nowrap"
                  >
                    <span aria-hidden="true" className="mr-1.5 size-1.5 shrink-0 rounded-full bg-brand" />
                    <span className="mr-1.5 tabular-nums">{label}</span>
                  </motion.span>
                )}
              </AnimatePresence>
              <ArrowDown className="shrink-0" />
            </Button>
          }
        />
        <TooltipContent side="top">{label}</TooltipContent>
      </Tooltip>
    </motion.div>
  );
}

/**
 * Offscreen open agent question jump pill (MUL-11773). Appears in the composer
 * dock only while an unanswered question card is scrolled out of the viewport,
 * keeping the issue header uncluttered and staying hidden while the card is on
 * screen.
 */
export function OpenQuestionDockPill({
  direction,
  label,
  actionLabel,
  onClick,
  animateEnter = true,
}: {
  direction: "above" | "below";
  label: string;
  actionLabel: string;
  onClick: () => void;
  /** Skip entrance slide/fade when appearing from initial mount layout measurement. */
  animateEnter?: boolean;
}) {
  const reduceMotion = useReducedMotion();
  const isPresent = useIsPresent();
  const skipEnter = reduceMotion || !animateEnter;
  const DirectionIcon = direction === "above" ? ArrowUp : ArrowDown;

  return (
    <motion.div
      data-question-animate-enter={animateEnter ? "true" : "false"}
      inert={!isPresent || undefined}
      initial={skipEnter ? false : { opacity: 0, y: 8, scale: 0.92 }}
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
              scale: 0.92,
              transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }
      }
      className="pointer-events-none min-w-0 max-w-full"
    >
      <Button
        type="button"
        variant="outline"
        size="sm"
        data-testid="issue-question-dock-pill"
        data-direction={direction}
        onClick={onClick}
        className={cn(
          ISSUE_FLOATING_BUTTON,
          "pointer-events-auto h-8 max-w-full gap-2 px-3 text-caption font-normal text-muted-foreground",
        )}
      >
        <DirectionIcon aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
        <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-brand" />
        <span className="min-w-0 truncate text-foreground">{label}</span>
        <span aria-hidden="true" className="hidden shrink-0 text-faint-foreground sm:inline">·</span>
        <span className="hidden shrink-0 font-medium text-brand sm:inline">{actionLabel}</span>
      </Button>
    </motion.div>
  );
}
