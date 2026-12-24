"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ArrowDown } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { FOLLOW_EDGE_THRESHOLD } from "../../common/task-transcript/transcript-follow";
import { distanceFromBottom, isAtLiveEnd } from "./stick-to-bottom";
import { useT } from "../../i18n";

// "Jump to latest" for the chat list (MUL-8951 / MUL-11734).
//
// Shows as soon as the reader scrolls past FOLLOW_EDGE_THRESHOLD (120px) — the
// exact distance where auto-follow disengages, eliminating the old 1-screen
// dead zone — with a short debounce so brief layout shifts never flicker it.
// Hides immediately once back within HIDE_THRESHOLD_PX (48px), and stays
// suppressed while a newly sent turn is top-anchored.

/** Most frames a jump keeps re-aiming at the last row while the virtual list measures it. */
export const JUMP_MAX_FRAMES = 30;

/** Distance past which the pill becomes eligible (matches follow disengage). */
export const JUMP_SHOW_THRESHOLD_PX = FOLLOW_EDGE_THRESHOLD;

/** Distance within which an already-visible pill hides immediately. */
export const JUMP_HIDE_THRESHOLD_PX = 48;

/** Delay before showing the pill to prevent flicker during resizes or switches. */
export const JUMP_SHOW_DEBOUNCE_MS = 150;

export interface JumpToLiveEnd {
  visible: boolean;
  /** The agent replied while the reader was away from the live end. */
  hasNewReply: boolean;
  jump(): void;
}

/**
 * `pinToLiveEnd` must scroll through the virtual list (see `useStickToBottom`): the
 * container's `scrollHeight` is an estimate, so a jump re-aims each frame
 * until the list holds at the live end. `tailKey` changes whenever the last
 * row is new or has grown, and `tailIsReply` says whether that row is the
 * agent's — together they flag a reply landing out of view.
 */
export function useJumpToLiveEnd(
  scrollEl: HTMLElement | null,
  pinToLiveEnd: () => void,
  {
    enabled,
    suppressed = false,
    tailKey,
    tailIsReply,
  }: {
    enabled: boolean;
    /** Hide while a newly sent turn is top-anchored with bottom breathing room. */
    suppressed?: boolean;
    tailKey: string | null;
    tailIsReply: boolean;
  },
): JumpToLiveEnd {
  const [visible, setVisible] = useState(false);
  const [hasNewReply, setHasNewReply] = useState(false);
  const visibleRef = useRef(visible);
  visibleRef.current = visible;
  const cancelJumpRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    if (!enabled || suppressed || !scrollEl) {
      setVisible(false);
      return;
    }
    let frame = 0;
    let showTimer: ReturnType<typeof setTimeout> | null = null;
    let shown = visibleRef.current;

    const clearShowTimer = () => {
      if (showTimer !== null) {
        clearTimeout(showTimer);
        showTimer = null;
      }
    };

    const measure = () => {
      frame = 0;
      const dist = distanceFromBottom(scrollEl);
      if (shown) {
        if (dist <= JUMP_HIDE_THRESHOLD_PX) {
          clearShowTimer();
          shown = false;
          setVisible(false);
        }
        return;
      }
      if (dist > JUMP_SHOW_THRESHOLD_PX) {
        if (showTimer === null) {
          showTimer = setTimeout(() => {
            showTimer = null;
            if (!scrollEl.isConnected) return;
            if (distanceFromBottom(scrollEl) > JUMP_SHOW_THRESHOLD_PX) {
              shown = true;
              setVisible(true);
            }
          }, JUMP_SHOW_DEBOUNCE_MS);
        }
      } else {
        clearShowTimer();
      }
    };
    const schedule = () => {
      if (frame === 0) frame = requestAnimationFrame(measure);
    };
    measure();
    scrollEl.addEventListener("scroll", schedule, { passive: true });
    // Streaming growth and older pages change the extent without a scroll event.
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(schedule);
    observer?.observe(scrollEl);
    for (const child of Array.from(scrollEl.children)) observer?.observe(child);
    return () => {
      scrollEl.removeEventListener("scroll", schedule);
      observer?.disconnect();
      clearShowTimer();
      if (frame !== 0) cancelAnimationFrame(frame);
    };
  }, [enabled, suppressed, scrollEl]);

  const lastTailKeyRef = useRef(tailKey);
  useEffect(() => {
    if (lastTailKeyRef.current === tailKey) return;
    lastTailKeyRef.current = tailKey;
    if (visibleRef.current && tailIsReply) setHasNewReply(true);
  }, [tailKey, tailIsReply]);

  useEffect(() => {
    if (!visible) setHasNewReply(false);
  }, [visible]);

  useEffect(() => () => cancelJumpRef.current?.(), []);

  const jump = useCallback(() => {
    const el = scrollEl;
    if (!el) return;
    cancelJumpRef.current?.();
    let frame = 0;
    let frames = 0;
    let cancelled = false;
    const userInputs = ["wheel", "touchstart", "pointerdown"] as const;
    const stop = () => {
      cancelled = true;
      cancelAnimationFrame(frame);
      for (const type of userInputs) el.removeEventListener(type, stop);
      if (cancelJumpRef.current === stop) cancelJumpRef.current = null;
    };
    const tick = () => {
      if (cancelled) return;
      if (!el.isConnected || isAtLiveEnd(el) || ++frames >= JUMP_MAX_FRAMES) {
        stop();
        return;
      }
      pinToLiveEnd();
      frame = requestAnimationFrame(tick);
    };
    for (const type of userInputs) el.addEventListener(type, stop, { passive: true });
    cancelJumpRef.current = stop;
    setHasNewReply(false);
    pinToLiveEnd();
    frame = requestAnimationFrame(tick);
  }, [scrollEl, pinToLiveEnd]);

  return { visible, hasNewReply, jump };
}

export const CHAT_FLOATING_BUTTON =
  "rounded-full border-transparent bg-surface-raised text-foreground shadow-menu ring-1 ring-floating-border hover:bg-surface-hover dark:bg-surface-raised dark:hover:bg-surface-hover";

export function JumpToLiveEndButton({
  hasNewReply,
  isStreaming = false,
  onClick,
  className,
}: {
  hasNewReply: boolean;
  isStreaming?: boolean;
  onClick: () => void;
  className?: string;
}) {
  const { t } = useT("chat");
  const reduceMotion = useReducedMotion();
  const showPillText = hasNewReply || isStreaming;
  const pillLabel = hasNewReply
    ? t(($) => $.message_list.new_reply)
    : isStreaming
      ? t(($) => $.message_list.replying)
      : t(($) => $.message_list.jump_to_latest);

  const button = (
    <Button
      type="button"
      variant="outline"
      size="sm"
      aria-label={showPillText ? undefined : pillLabel}
      // Keep focus in the composer when clicking the floating jump button.
      onPointerDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={cn(
        CHAT_FLOATING_BUTTON,
        "pointer-events-auto gap-0 transition-[padding] duration-150 ease-ui-out motion-reduce:transition-none",
        showPillText ? "h-8 px-3" : "size-8 px-0",
      )}
    >
      <AnimatePresence initial={false}>
        {showPillText && (
          <motion.span
            key={hasNewReply ? "new-reply-pill" : "replying-pill"}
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
            <span
              aria-hidden="true"
              className={cn(
                "mr-1.5 size-1.5 shrink-0 rounded-full bg-brand",
                isStreaming && "animate-pulse motion-reduce:animate-none",
              )}
            />
            <span className="mr-1.5">{pillLabel}</span>
          </motion.span>
        )}
      </AnimatePresence>
      <ArrowDown className="shrink-0" />
    </Button>
  );

  return (
    <motion.div
      initial={reduceMotion ? false : { opacity: 0, y: 8, scale: 0.92 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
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
      className={cn("pointer-events-none", className)}
    >
      {showPillText ? button : <TooltipHint label={pillLabel}>{button}</TooltipHint>}
    </motion.div>
  );
}
