"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { ArrowDown, ArrowUp } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { commentPreview, waveScale } from "../../issues/components/thread-minimap";
import { useT } from "../../i18n";

export interface ChatTurnMinimapItem {
  /** Stable identifier of the user message that starts this turn. */
  id: string;
  /** Row index inside `renderItems` to jump to via Virtuoso. */
  renderIndex: number;
  /** 1-based human turn number. */
  turnNumber: number;
  /** Raw markdown of the user prompt. */
  prompt: string;
  /** Optional assistant reply snippet or live status. */
  replySnippet?: string;
  /** True while this turn's assistant reply is currently streaming. */
  isStreaming?: boolean;
  /** True when this turn's assistant reply ended in an error. */
  isFailed?: boolean;
}

const MIN_TURNS_FOR_MINIMAP = 3;
const PREVIEW_OPEN_DELAY_MS = 140;
const PREVIEW_CLOSE_DELAY_MS = 150;

/**
 * Right-edge turn outline minimap for long Chat conversations (O1).
 * Matches Multica's Issue Detail `ThreadMinimap` visual language:
 * - Right-anchored hairline ticks with cosine-squared hover wave (`12px → 18px`)
 * - Darkened ticks for turns currently intersecting the viewport
 * - Top/bottom jump edge arrows on hover
 * - Floating outline popover showing every turn's prompt & reply preview
 * - Hidden on Floating Chat and narrow splits (`hidden @2xl:flex`)
 */
export function ChatTurnMinimap({
  turns,
  scrollContainerEl,
  onJumpToTurn,
  onJumpToTop,
  onJumpToBottom,
  className,
}: {
  turns: readonly ChatTurnMinimapItem[];
  scrollContainerEl: HTMLElement | null;
  onJumpToTurn: (renderIndex: number) => void;
  onJumpToTop: () => void;
  onJumpToBottom: () => void;
  className?: string;
}) {
  const { t } = useT("chat");
  const reducedMotion = useReducedMotion();
  const railRef = useRef<HTMLDivElement>(null);
  const [hoveredId, setHoveredId] = useState<string | null>(null);
  const [cardOpen, setCardOpen] = useState(false);
  const [railHovered, setRailHovered] = useState(false);
  const openTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  // Track which turn anchors currently intersect the scroll viewport.
  const [visibleTurnIds, setVisibleTurnIds] = useState<ReadonlySet<string>>(() => new Set());
  const [edgeState, setEdgeState] = useState({ atTop: true, atBottom: true });

  const turnIdsKey = useMemo(() => turns.map((item) => item.id).join("|"), [turns]);

  useEffect(() => {
    const container = scrollContainerEl;
    if (!container || turns.length < MIN_TURNS_FOR_MINIMAP) return;

    let raf = 0;
    const compute = () => {
      raf = 0;
      const rect = container.getBoundingClientRect();
      const next = new Set<string>();
      const rows = container.querySelectorAll<HTMLElement>("[data-turn-anchor]");
      for (const el of rows) {
        const id = el.dataset.turnAnchor;
        if (!id) continue;
        const r = el.getBoundingClientRect();
        if (r.bottom > rect.top && r.top < rect.bottom) next.add(id);
      }
      const atTop = container.scrollTop <= 16;
      const atBottom =
        container.scrollHeight - container.scrollTop - container.clientHeight <= 16;
      setVisibleTurnIds((prev) => {
        if (prev.size === next.size && [...prev].every((id) => next.has(id))) return prev;
        return next;
      });
      setEdgeState((prev) =>
        prev.atTop === atTop && prev.atBottom === atBottom ? prev : { atTop, atBottom },
      );
    };
    const schedule = () => {
      if (!raf) raf = requestAnimationFrame(compute);
    };
    compute();
    container.addEventListener("scroll", schedule, { passive: true });
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(schedule);
    ro?.observe(container);
    return () => {
      container.removeEventListener("scroll", schedule);
      ro?.disconnect();
      if (raf) cancelAnimationFrame(raf);
    };
  }, [scrollContainerEl, turnIdsKey, turns.length]);

  const clearTimers = useCallback(() => {
    if (openTimerRef.current) {
      clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (closeTimerRef.current) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearTimers, [clearTimers]);

  const scheduleOpen = useCallback(
    (id?: string) => {
      if (closeTimerRef.current) {
        clearTimeout(closeTimerRef.current);
        closeTimerRef.current = null;
      }
      if (id) setHoveredId(id);
      setRailHovered(true);
      if (cardOpen) return;
      if (openTimerRef.current) return;
      openTimerRef.current = setTimeout(() => {
        openTimerRef.current = null;
        setCardOpen(true);
      }, PREVIEW_OPEN_DELAY_MS);
    },
    [cardOpen],
  );

  const scheduleClose = useCallback(() => {
    if (openTimerRef.current) {
      clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (closeTimerRef.current) clearTimeout(closeTimerRef.current);
    closeTimerRef.current = setTimeout(() => {
      closeTimerRef.current = null;
      setCardOpen(false);
      setHoveredId(null);
      setRailHovered(false);
    }, PREVIEW_CLOSE_DELAY_MS);
  }, []);

  // Cosine-squared Dock hover wave — direct style writes in rAF (zero re-render).
  const waveRafRef = useRef(0);
  const applyWave = useCallback(
    (clientY: number | null) => {
      if (reducedMotion) return;
      if (waveRafRef.current) cancelAnimationFrame(waveRafRef.current);
      waveRafRef.current = requestAnimationFrame(() => {
        waveRafRef.current = 0;
        const rail = railRef.current;
        if (!rail) return;
        const buttons = Array.from(rail.querySelectorAll<HTMLButtonElement>("button[data-turn-id]"));
        if (clientY === null) {
          for (const btn of buttons) {
            const bar = btn.firstElementChild as HTMLElement | null;
            if (bar) bar.style.scale = "";
          }
          return;
        }
        const centers = buttons.map((btn) => {
          const r = btn.getBoundingClientRect();
          return r.top + r.height / 2;
        });
        let nearestId: string | null = null;
        let nearestDist = Infinity;
        buttons.forEach((btn, i) => {
          const dist = Math.abs(centers[i]! - clientY);
          if (dist < nearestDist) {
            nearestDist = dist;
            nearestId = btn.dataset.turnId ?? null;
          }
          const bar = btn.firstElementChild as HTMLElement | null;
          if (bar) {
            const s = waveScale(dist);
            bar.style.scale = s === 1 ? "" : `${s} 1`;
          }
        });
        if (nearestId) setHoveredId(nearestId);
      });
    },
    [reducedMotion],
  );

  useEffect(
    () => () => {
      if (waveRafRef.current) cancelAnimationFrame(waveRafRef.current);
    },
    [],
  );

  const previews = useMemo(
    () =>
      turns.map((turn) => ({
        prompt: commentPreview(turn.prompt).title || t(($) => $.minimap.empty_turn),
        reply: turn.replySnippet ? commentPreview(turn.replySnippet).title : "",
      })),
    [t, turns],
  );

  if (turns.length < MIN_TURNS_FOR_MINIMAP) return null;

  return (
    <nav
      aria-label={t(($) => $.minimap.aria_label)}
      data-slot="chat-turn-minimap"
      className={cn(
        "pointer-events-none absolute inset-y-4 right-3 z-10 hidden items-center @2xl:flex",
        className,
      )}
    >
      <div
        className="pointer-events-auto relative flex flex-col items-end"
        onPointerEnter={() => scheduleOpen()}
        onPointerLeave={() => {
          applyWave(null);
          scheduleClose();
        }}
      >
        {/* Top jump arrow */}
        <AnimatePresence>
          {railHovered && (
            <motion.div
              key="minimap-top"
              initial={reducedMotion ? false : { opacity: 0, y: 4 }}
              animate={{
                opacity: 1,
                y: 0,
                transition: { duration: reducedMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              }}
              exit={
                reducedMotion
                  ? { opacity: 0, transition: { duration: 0 } }
                  : {
                      opacity: 0,
                      y: 4,
                      transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                    }
              }
              className="absolute -right-0.5 bottom-full pb-1"
            >
              <TooltipHint label={t(($) => $.minimap.jump_top)} side="left">
                <button
                  type="button"
                  disabled={edgeState.atTop}
                  aria-label={t(($) => $.minimap.jump_top)}
                  onPointerDown={(e) => e.preventDefault()}
                  onClick={onJumpToTop}
                  className={cn(
                    "flex h-6 w-5 items-center justify-center rounded-md transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    edgeState.atTop
                      ? "cursor-default text-faint-foreground"
                      : "cursor-pointer text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                  )}
                >
                  <ArrowUp className="size-3.5" />
                </button>
              </TooltipHint>
            </motion.div>
          )}
        </AnimatePresence>

        {/* Tick rail */}
        <div
          ref={railRef}
          onPointerMove={(e) => applyWave(e.clientY)}
          className="flex max-h-[60vh] flex-col items-end py-1"
        >
          {turns.map((turn, index) => {
            const inViewport = visibleTurnIds.has(turn.id);
            const isHighlighted = hoveredId === turn.id && cardOpen;
            const title = previews[index]!.prompt;
            return (
              <button
                key={turn.id}
                type="button"
                data-turn-id={turn.id}
                aria-label={`${turn.turnNumber}. ${title}`}
                onPointerDown={(e) => e.preventDefault()}
                onPointerEnter={() => scheduleOpen(turn.id)}
                onFocus={() => {
                  setHoveredId(turn.id);
                  setCardOpen(true);
                  setRailHovered(true);
                }}
                onClick={() => onJumpToTurn(turn.renderIndex)}
                className="group/tick flex min-h-[6px] w-[18px] flex-[0_1_0.875rem] cursor-pointer items-center justify-end focus-visible:outline-none"
              >
                <span
                  className={cn(
                    "h-0.5 w-3 origin-right rounded-full transition-[scale,background-color] duration-100 ease-out motion-reduce:transition-none",
                    turn.isFailed
                      ? "bg-destructive/70"
                      : turn.isStreaming
                        ? "bg-brand"
                        : inViewport
                          ? "bg-foreground/70"
                          : "bg-muted-foreground/30",
                    !isHighlighted && "group-hover/tick:bg-foreground",
                    isHighlighted && "scale-x-[1.5] bg-brand",
                    "group-focus-visible/tick:scale-x-[1.5]",
                    "motion-reduce:group-hover/tick:scale-x-[1.5]",
                  )}
                />
              </button>
            );
          })}
        </div>

        {/* Bottom jump arrow */}
        <AnimatePresence>
          {railHovered && (
            <motion.div
              key="minimap-bottom"
              initial={reducedMotion ? false : { opacity: 0, y: -4 }}
              animate={{
                opacity: 1,
                y: 0,
                transition: { duration: reducedMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              }}
              exit={
                reducedMotion
                  ? { opacity: 0, transition: { duration: 0 } }
                  : {
                      opacity: 0,
                      y: -4,
                      transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                    }
              }
              className="absolute -right-0.5 top-full pt-1"
            >
              <TooltipHint label={t(($) => $.minimap.jump_bottom)} side="left">
                <button
                  type="button"
                  disabled={edgeState.atBottom}
                  aria-label={t(($) => $.minimap.jump_bottom)}
                  onPointerDown={(e) => e.preventDefault()}
                  onClick={onJumpToBottom}
                  className={cn(
                    "flex h-6 w-5 items-center justify-center rounded-md transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    edgeState.atBottom
                      ? "cursor-default text-faint-foreground"
                      : "cursor-pointer text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                  )}
                >
                  <ArrowDown className="size-3.5" />
                </button>
              </TooltipHint>
            </motion.div>
          )}
        </AnimatePresence>

        {/* Right-anchored floating outline card matching Issue ThreadMinimap */}
        <AnimatePresence>
          {cardOpen && (
            <motion.div
              key="chat-minimap-outline"
              data-slot="chat-minimap-outline"
              initial={reducedMotion ? false : { opacity: 0, x: 6, scale: 0.97 }}
              animate={{
                opacity: 1,
                x: 0,
                scale: 1,
                transition: { duration: reducedMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              }}
              exit={
                reducedMotion
                  ? { opacity: 0, transition: { duration: 0 } }
                  : {
                      opacity: 0,
                      x: 4,
                      scale: 0.97,
                      transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                    }
              }
              onPointerEnter={() => scheduleOpen()}
              onPointerLeave={scheduleClose}
              className="pointer-events-auto absolute inset-y-0 right-7 my-auto h-fit max-h-[min(60vh,calc(100vh-10rem))] w-72 max-w-[calc(100vw-4rem)] origin-right overflow-y-auto overscroll-contain rounded-xl bg-popover/95 p-1.5 text-body text-popover-foreground shadow-floating backdrop-blur-md ring-1 ring-foreground/10"
            >
              <div className="px-2.5 py-1 text-micro font-medium text-muted-foreground">
                {t(($) => $.minimap.heading, { count: turns.length })}
              </div>
              <ul className="space-y-0.5">
                {turns.map((turn, index) => {
                  const preview = previews[index]!;
                  const isActive = hoveredId === turn.id;
                  const inViewport = visibleTurnIds.has(turn.id);
                  return (
                    <li key={turn.id}>
                      <button
                        type="button"
                        data-active={isActive || undefined}
                        onPointerDown={(e) => e.preventDefault()}
                        onPointerEnter={() => setHoveredId(turn.id)}
                        onClick={() => {
                          onJumpToTurn(turn.renderIndex);
                          setCardOpen(false);
                          setRailHovered(false);
                        }}
                        className={cn(
                          "flex w-full min-w-0 flex-col gap-0.5 rounded-md px-2.5 py-1.5 text-left transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                          isActive && "bg-surface-hover/80",
                        )}
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className={cn(
                              "shrink-0 text-micro tabular-nums",
                              inViewport ? "font-medium text-foreground" : "text-faint-foreground",
                            )}
                          >
                            {turn.turnNumber}
                          </span>
                          <span
                            className={cn(
                              "min-w-0 flex-1 truncate text-caption",
                              isActive ? "font-medium text-foreground" : "text-foreground/90",
                            )}
                          >
                            {preview.prompt}
                          </span>
                        </div>
                        {preview.reply && (
                          <div className="truncate pl-5 text-micro text-muted-foreground">
                            {preview.reply}
                          </div>
                        )}
                      </button>
                    </li>
                  );
                })}
              </ul>
            </motion.div>
          )}
        </AnimatePresence>
      </div>
    </nav>
  );
}
