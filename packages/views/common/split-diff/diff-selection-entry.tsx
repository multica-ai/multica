"use client";

import { memo, useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { MessageSquare } from "@multica/ui/icons";
import { UI_EASE_OUT } from "@multica/ui/lib/motion";
import { useT } from "../../i18n";
import type { DiffTextEntry } from "./use-diff-text-selection";

function Entry({ entry, onCommit }: { entry: DiffTextEntry; onCommit: () => void }) {
  const { t } = useT("issues");
  const ref = useRef<HTMLButtonElement>(null);
  const reducedMotion = useReducedMotion();
  const present = useIsPresent();
  const single = entry.start === entry.end;
  const values = { line: entry.start, start: entry.start, end: entry.end };
  useLayoutEffect(() => {
    const button = ref.current;
    if (!button) return;
    const place = () => {
      button.style.left = `${Math.max(entry.minLeft, entry.left - button.offsetWidth)}px`;
      const belowFits = entry.top + button.offsetHeight <= entry.maxBottom;
      const top = belowFits ? entry.top : entry.aboveTop - button.offsetHeight;
      // Never clamp the action back over the selection. If neither side fits,
      // wait until scrolling/resizing leaves room for the measured button.
      button.style.visibility = top >= entry.minTop && top + button.offsetHeight <= entry.maxBottom
        ? "visible" : "hidden";
      button.style.top = `${top}px`;
    };
    place();
    const observer = new ResizeObserver(place);
    observer.observe(button);
    return () => observer.disconnect();
  }, [entry]);
  return (
    <motion.button
      ref={ref}
      type="button"
      tabIndex={-1}
      inert={!present}
      data-diff-selection-entry=""
      aria-label={single
        ? t(($) => $.reply.annotations.comment_on_line, values)
        : t(($) => $.reply.annotations.comment_on_lines, values)}
      onPointerDown={(event) => event.preventDefault()}
      onClick={onCommit}
      className="absolute z-30 inline-flex min-h-7 items-center gap-1.5 rounded-md border bg-surface-raised px-2.5 text-caption leading-[1.25] font-medium whitespace-nowrap text-foreground shadow-floating transition-colors before:absolute before:-inset-y-1.5 before:inset-x-0 hover:bg-muted active:bg-muted/80 motion-reduce:transition-none"
      style={{ top: entry.top, left: entry.left, maxWidth: entry.maxWidth }}
      initial={{ opacity: 0, y: reducedMotion ? 0 : 2 }}
      animate={{ opacity: 1, y: 0, transition: { duration: reducedMotion ? 0 : 0.12, ease: UI_EASE_OUT } }}
      exit={{ opacity: 0, transition: { duration: reducedMotion ? 0 : 0.09 } }}
    >
      <MessageSquare className="size-3.5 shrink-0 text-brand" aria-hidden />
      <span className="tabular-nums">{single
        ? t(($) => $.reply.annotations.selection_comment_line, values)
        : t(($) => $.reply.annotations.selection_comment_range, values)}</span>
    </motion.button>
  );
}

export const DiffSelectionEntry = memo(function DiffSelectionEntry({ entry, onCommit }: {
  entry: DiffTextEntry | null;
  onCommit: () => void;
}) {
  const portal = useRef<HTMLElement | null>(null);
  if (entry) portal.current = entry.portal;
  return portal.current ? createPortal(
    <AnimatePresence>{entry ? <Entry key="selection" entry={entry} onCommit={onCommit} /> : null}</AnimatePresence>,
    portal.current,
  ) : null;
});
