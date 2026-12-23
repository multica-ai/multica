"use client";

import { useLayoutEffect, useState, type ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { Virtuoso, type Components } from "react-virtuoso";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import type { ChatSession } from "@multica/core/types";

type ListContext = { footer?: ReactNode };

/**
 * Up to this many rows, `animateExit` renders rows directly inside
 * `AnimatePresence` so archiving/deleting a row collapses its height smoothly
 * instead of snapping the rows below upward. Longer lists switch to
 * `<Virtuoso>` over the same outer scroll container (via `customScrollParent`,
 * like `InboxSection` does past its 50-row boundary) so crossing the threshold
 * never swaps the scroller element or resets scroll position.
 */
export const SESSION_LIST_VIRTUALIZE_AFTER = 60;

// Keep component identities stable, including when there is no archive entry.
// Passing an explicit undefined components prop breaks Virtuoso 4.18 builds.
const COMPONENTS: Components<ChatSession, ListContext> = {
  Footer: ({ context }) => <>{context?.footer}</>,
};

function SessionExitRow({ children }: { children: ReactNode }) {
  const isPresent = useIsPresent();
  const reduceMotion = useReducedMotion();

  return (
    <motion.div
      data-chat-row-exiting={!isPresent ? "" : undefined}
      aria-hidden={!isPresent || undefined}
      initial={false}
      exit={{
        opacity: 0,
        height: 0,
        overflow: "hidden",
        transition: {
          duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
          ease: UI_EASE_OUT,
        },
      }}
      className={cn(!isPresent && "pointer-events-none")}
    >
      {children}
    </motion.div>
  );
}

export function SessionHistoryList({
  sessions,
  renderRow,
  footer,
  maxHeight,
  estimatedRowHeight = 56,
  animateExit = false,
  scrollMemory,
}: {
  sessions: ChatSession[];
  renderRow: (session: ChatSession) => ReactNode;
  footer?: ReactNode;
  maxHeight?: number;
  estimatedRowHeight?: number;
  /** Smoothly collapse rows as they leave the list (for small/medium lists). */
  animateExit?: boolean;
  /**
   * With `animateExit`: restore this scroll offset on mount and keep it up to
   * date from a passive scroll listener (one read per event, no writes).
   */
  scrollMemory?: { current: number };
}) {
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  useLayoutEffect(() => {
    if (!scrollEl || !scrollMemory) return;
    if (scrollMemory.current > 0) scrollEl.scrollTop = scrollMemory.current;
    // Keep the offset as the user scrolls. Reading it on unmount is too late:
    // the commit that swaps the list out can first remove the header above
    // it, and the taller box clamps the offset before cleanup runs.
    const remember = () => {
      scrollMemory.current = scrollEl.scrollTop;
    };
    scrollEl.addEventListener("scroll", remember, { passive: true });
    return () => scrollEl.removeEventListener("scroll", remember);
  }, [scrollEl, scrollMemory]);
  const height =
    maxHeight == null
      ? "100%"
      : Math.min(maxHeight, sessions.length * estimatedRowHeight);

  if (animateExit) {
    const virtualize = sessions.length > SESSION_LIST_VIRTUALIZE_AFTER;
    return (
      <div
        ref={setScrollEl}
        data-chat-session-scroller=""
        className={cn(
          "overflow-x-hidden overflow-y-auto",
          maxHeight == null && "[scrollbar-gutter:stable]",
        )}
        style={{ height }}
      >
        {virtualize ? (
          scrollEl ? (
            <Virtuoso
              customScrollParent={scrollEl}
              initialScrollTop={scrollMemory?.current}
              data={sessions}
              defaultItemHeight={estimatedRowHeight}
              increaseViewportBy={200}
              computeItemKey={(_, session) => session.id}
              itemContent={(_, session) => renderRow(session)}
              components={COMPONENTS}
              context={{ footer }}
            />
          ) : null
        ) : (
          <>
            <AnimatePresence initial={false}>
              {sessions.map((session) => (
                <SessionExitRow key={session.id}>
                  {renderRow(session)}
                </SessionExitRow>
              ))}
            </AnimatePresence>
            {footer}
          </>
        )}
      </div>
    );
  }

  return (
    <Virtuoso
      style={{ height }}
      data={sessions}
      defaultItemHeight={estimatedRowHeight}
      increaseViewportBy={200}
      computeItemKey={(_, session) => session.id}
      itemContent={(_, session) => renderRow(session)}
      components={COMPONENTS}
      context={{ footer }}
    />
  );
}
