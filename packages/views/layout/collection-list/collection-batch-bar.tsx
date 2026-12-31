"use client";

import type { ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { X } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import {
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
  UI_SPRING_GENTLE,
} from "@multica/ui/lib/motion";
import { useT } from "../../i18n";

/** Replaces the numeric token inside a localized string with `<NumberFlow />`. */
function AnimatedCountText({ text, count }: { text: string; count: number }) {
  const token = String(count);
  const idx = text.indexOf(token);
  if (idx === -1) return <>{text}</>;
  const before = text.slice(0, idx);
  const after = text.slice(idx + token.length);
  return (
    <span className="inline-flex items-baseline whitespace-pre">
      {before}
      <NumberFlow value={count} format={{ maximumFractionDigits: 0 }} />
      {after}
    </span>
  );
}

/** The bar's leading "N selected" text and clear button. Exported so a caller that fits its actions to the bar can measure it. */
export function CollectionBatchBarCount({
  count,
  onClear,
  label,
}: {
  count: number;
  onClear?: () => void;
  label?: ReactNode;
}) {
  const { t } = useT("layout");
  const defaultLabel = t(($) => $.collection.selected, { count });
  const resolvedLabel =
    label === undefined ? (
      <AnimatedCountText text={defaultLabel} count={count} />
    ) : typeof label === "string" ? (
      <AnimatedCountText text={label} count={count} />
    ) : (
      label
    );

  return (
    <div className="mr-1 flex items-center gap-1.5 border-r pl-1 pr-2">
      <span className="whitespace-nowrap text-body font-medium tabular-nums">
        {resolvedLabel}
      </span>
      <TooltipHint label={t(($) => $.collection.clear_selection)}>
        <button
          type="button"
          aria-label={t(($) => $.collection.clear_selection)}
          onClick={onClear}
          className="rounded-xs p-0.5 transition-colors hover:bg-accent"
        >
          <X className="size-3.5 text-muted-foreground" />
        </button>
      </TooltipHint>
    </div>
  );
}

function BatchToolbarContent({
  count,
  onClear,
  label,
  reduceMotion,
  children,
}: {
  count: number;
  onClear: () => void;
  label?: ReactNode;
  reduceMotion: boolean;
  children: ReactNode;
}) {
  const { t } = useT("layout");
  const isPresent = useIsPresent();

  return (
    <motion.div
      role="toolbar"
      aria-label={typeof label === "string" ? label : t(($) => $.collection.selected, { count })}
      inert={!isPresent}
      layout={reduceMotion ? false : "size"}
      // The bar scrolls when it runs out of room; a child that shrank instead would spill its label over the next one.
      className="no-scrollbar flex max-w-full items-center gap-1 overflow-x-auto *:shrink-0 rounded-lg border bg-background px-2 py-1.5 shadow-floating"
      initial={reduceMotion ? { opacity: 0 } : { opacity: 0, y: 8, scale: 0.98 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: reduceMotion
          ? { duration: 0 }
          : {
              opacity: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              y: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              scale: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              layout: UI_SPRING_GENTLE,
            },
      }}
      exit={{
        opacity: 0,
        y: reduceMotion ? 0 : 6,
        scale: reduceMotion ? 1 : 0.98,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
    >
      <CollectionBatchBarCount count={count} onClear={onClear} label={label} />
      {children}
    </motion.div>
  );
}

/**
 * Floating bar for actions on the selected rows. `absolute` centres it on the
 * nearest positioned ancestor (the page root, so a sidebar or split pane does
 * not pull it off the list's centre); `fixed` centres it on the viewport;
 * `inline` leaves it in flow.
 */
export function CollectionBatchBar({
  count,
  onClear,
  placement = "absolute",
  label,
  children,
}: {
  count: number;
  onClear: () => void;
  placement?: "absolute" | "fixed" | "inline";
  /** Overrides the "N selected" text. */
  label?: ReactNode;
  children: ReactNode;
}) {
  const reduceMotion = useReducedMotion();

  return (
    <AnimatePresence initial={false}>
      {count > 0 && (
        <div
          key="collection-batch-bar"
          className={cn(
            "z-50",
            placement === "inline"
              ? "mb-2 w-fit max-w-full"
              : "bottom-6 left-1/2 max-w-[calc(100%-2rem)] -translate-x-1/2 max-md:above-chat-launcher",
            placement === "absolute" && "absolute",
            placement === "fixed" && "fixed",
          )}
        >
          <BatchToolbarContent
            count={count}
            onClear={onClear}
            label={label}
            reduceMotion={reduceMotion}
          >
            {children}
          </BatchToolbarContent>
        </div>
      )}
    </AnimatePresence>
  );
}
