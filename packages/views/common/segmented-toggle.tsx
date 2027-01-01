"use client";

import { useId, type ReactNode } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_INDICATOR_SPRING } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

/** A pill-button group for picking between mutually exclusive modes: the active
 *  option lifts to the background, the rest stay muted. One control for every
 *  either/or, so switching mode always looks and works the same wherever it
 *  appears. */
export function SegmentedToggle<T extends string>({
  value,
  options,
  onChange,
  buttonClassName,
  equalWidth = true,
}: {
  value: T;
  options: ReadonlyArray<readonly [T, ReactNode]>;
  onChange: (value: T) => void;
  /** Overrides the compact default sizing (text-caption px-2 py-1). */
  buttonClassName?: string;
  /** Equal-width columns suit 2–3 symmetric options; disable for variable-length filter strips so wider labels never collide into neighbors on narrow screens. */
  equalWidth?: boolean;
}) {
  const indicatorId = useId();
  const prefersReducedMotion = useReducedMotion();
  const transition = prefersReducedMotion ? { duration: 0 } : UI_INDICATOR_SPRING;

  return (
    <div
      data-mc="segmented-toggle"
      className={cn(
        "gap-0.5 rounded-lg bg-muted p-0.5",
        equalWidth ? "grid auto-cols-fr grid-flow-col" : "inline-flex items-center",
      )}
    >
      {options.map(([key, label]) => {
        const active = value === key;
        return (
          <button
            key={key}
            type="button"
            aria-pressed={active}
            onClick={() => {
              if (key !== value) onChange(key);
            }}
            className={cn(
              "relative rounded-md font-medium transition-colors",
              !equalWidth && "shrink-0 whitespace-nowrap",
              buttonClassName ?? "px-2 py-1 text-caption",
              active
                ? "text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {active && (
              <motion.span
                layoutId={indicatorId}
                transition={transition}
                aria-hidden="true"
                data-slot="segmented-toggle-indicator"
                data-mc="segmented-toggle-indicator"
                className="pointer-events-none absolute inset-0 rounded-md bg-background shadow-surface"
              />
            )}
            <span className="relative z-10 inline-flex items-center justify-center gap-1.5">
              {label}
            </span>
          </button>
        );
      })}
    </div>
  );
}
