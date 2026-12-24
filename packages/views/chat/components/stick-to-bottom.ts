"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  FOLLOW_EDGE_THRESHOLD,
  LINE_SCROLL_PX,
} from "../../common/task-transcript/transcript-follow";

// Bottom-stick for the chat list.
//
// Virtuoso's `followOutput` only fires when the ITEM COUNT changes (and when
// passed a function, react-virtuoso ignores its return value on SIZE_INCREASED
// and VIEWPORT_HEIGHT_DECREASING and calls `scrollToIndex("LAST")`, which in
// turn arms an uncancellable 150ms `listRefresh` retry loop). A streaming
// assistant reply is ONE row that keeps growing, and a growing composer
// shrinks the list's viewport — so this hook owns bottom-following directly.
//
// Reader intent is judged from `scrollTop` movement rather than
// `distanceFromBottom` deltas: `distanceFromBottom` mixes content growth
// (`scrollHeight`) with reader scrolling (`scrollTop`), so a streaming chunk
// or Virtuoso row measurement landing in the same frame used to defeat
// delta-equality checks and yank the reader back to the bottom. Judging
// `prevScrollTop - scrollTop` makes upward reading immune to simultaneous
// streaming growth, browser zoom, and OS wheel acceleration.
//
// Input is still staged per frame so nested scrollers (capped `overflow-auto`
// code blocks) or conversations shorter than the viewport never release follow
// when the chat container itself does not scroll.

export interface ScrollMetrics {
  scrollTop: number;
  scrollHeight: number;
  clientHeight: number;
}

export function distanceFromBottom(m: ScrollMetrics): number {
  return Math.max(0, m.scrollHeight - m.scrollTop - m.clientHeight);
}

export function isAtLiveEnd(m: ScrollMetrics): boolean {
  return distanceFromBottom(m) <= FOLLOW_EDGE_THRESHOLD;
}

/**
 * Confirmed upward `scrollTop` travel that disengages auto-follow. Large
 * enough to ignore a 2px trackpad micro-nudge while releasing immediately on
 * a single deliberate mouse wheel notch or trackpad swipe.
 */
export const DISENGAGE_SCROLL_UP_PX = 24;

/**
 * Distance from the bottom within which a reader scrolling DOWN re-engages
 * auto-follow. Matches `JUMP_HIDE_THRESHOLD_PX` in `jump-to-live-end.tsx`.
 */
export const REENGAGE_EDGE_PX = 48;

// Tolerance for "resting at the bottom" / browser scrollTop clamp after a
// shrink (accounts for DPR sub-pixel rounding and 1–2px container borders).
const SCROLL_SETTLE_EPSILON = 2;

// Window across which smooth-scroll wheel frames and touch momentum continue
// attributing same-direction reader motion without a fresh input event.
const MOTION_SETTLE_WINDOW_MS = 300;

// Upper bound for an explicit non-follow smooth jump (e.g. minimap turn click)
// to finish its `scrollToIndex` adjustments before the programmatic scroll
// guard closes again. Any user scroll input closes it immediately.
const EXPLICIT_SCROLL_WINDOW_MS = 1500;

export interface ChatBottomFollow {
  setActive(active: boolean): void;
  isFollowing(): boolean;
  /** Underlying follow latch state independent of `active` (safe during close/unmount saves). */
  isLatched(): boolean;
  isPointerOrTouchHeld(): boolean;
  disengage(): void;
  reset(): void;
  /** User scroll input in px; positive = UP (away from bottom), negative = DOWN. */
  input(delta: number): void;
  /** Discards unconsumed input after the current rendering frame. */
  endInputFrame(): void;
  touchStart(): void;
  touchEnd(): void;
  pointerDown(onScroller: boolean): void;
  pointerUp(): void;
  /** The container scrolled; returns whether to pin back to the bottom. */
  onScroll(metrics: ScrollMetrics): boolean;
  /** Content or viewport resized without a scroll; returns whether to pin. */
  onResize(metrics: ScrollMetrics): boolean;
}

export function createChatBottomFollow(
  options?: {
    now?: () => number;
    initialFollowing?: boolean;
    onFollowingChange?: (following: boolean) => void;
  },
): ChatBottomFollow {
  const now = options?.now ?? (() => Date.now());
  const onFollowingChange = options?.onFollowingChange;

  let active = false;
  let following = options?.initialFollowing ?? true;
  let stagedDelta = 0;
  let lastInputAt = -MOTION_SETTLE_WINDOW_MS;
  let awayTaken = 0;
  let prevScrollTop: number | null = null;
  let prevDist: number | null = null;
  let mouseHeld = false;
  let scrollbarDrag = false;
  let touchHeld = false;
  let motionDirection: -1 | 0 | 1 = 0;
  let lastMotionAt = -MOTION_SETTLE_WINDOW_MS;

  const setFollowing = (next: boolean) => {
    if (following === next) return;
    following = next;
    onFollowingChange?.(next);
  };

  const inputFresh = () => now() - lastInputAt < MOTION_SETTLE_WINDOW_MS;
  const motionFresh = () => now() - lastMotionAt < MOTION_SETTLE_WINDOW_MS;

  const resumeFollowing = () => {
    awayTaken = 0;
    stagedDelta = 0;
    motionDirection = 0;
    setFollowing(true);
  };

  const pinVerdict = (dist: number): boolean =>
    following && !mouseHeld && !scrollbarDrag && !touchHeld && dist > 0;

  return {
    setActive(a: boolean) {
      active = a;
    },
    isFollowing: () => active && following,
    isLatched: () => following,
    isPointerOrTouchHeld: () => mouseHeld || scrollbarDrag || touchHeld,
    disengage() {
      // Always honor explicit disengage (even before `setActive(true)` during
      // mount-time saved-scroll restoration).
      stagedDelta = 0;
      motionDirection = 0;
      setFollowing(false);
    },
    reset() {
      awayTaken = 0;
      stagedDelta = 0;
      prevScrollTop = null;
      prevDist = null;
      mouseHeld = false;
      scrollbarDrag = false;
      touchHeld = false;
      motionDirection = 0;
      lastMotionAt = -MOTION_SETTLE_WINDOW_MS;
      setFollowing(true);
    },
    input(delta: number) {
      if (!active || delta === 0) return;
      if (!inputFresh()) stagedDelta = 0;
      lastInputAt = now();
      stagedDelta += delta;
    },
    endInputFrame() {
      stagedDelta = 0;
    },
    touchStart() {
      if (active) touchHeld = true;
    },
    touchEnd() {
      touchHeld = false;
    },
    pointerDown(onScroller: boolean) {
      if (!active) return;
      mouseHeld = true;
      if (onScroller) scrollbarDrag = true;
    },
    pointerUp() {
      mouseHeld = false;
      scrollbarDrag = false;
    },
    onScroll(metrics: ScrollMetrics): boolean {
      if (!active) return false;
      const dist = distanceFromBottom(metrics);
      const scrollTop = metrics.scrollTop;
      const priorScrollTop = prevScrollTop;
      const priorDist = prevDist;
      prevScrollTop = scrollTop;
      prevDist = dist;

      // Scrollbar thumb drag: absolute user control.
      if (scrollbarDrag) {
        const upwardDelta = priorScrollTop !== null ? priorScrollTop - scrollTop : 0;
        if (upwardDelta > 0 && dist > SCROLL_SETTLE_EPSILON) {
          awayTaken += upwardDelta;
          if (following && (awayTaken > DISENGAGE_SCROLL_UP_PX || dist > DISENGAGE_SCROLL_UP_PX)) {
            setFollowing(false);
          }
        } else if (upwardDelta < 0) {
          awayTaken = Math.max(0, awayTaken + upwardDelta);
          if (!following && dist <= REENGAGE_EDGE_PX) {
            resumeFollowing();
          } else if (following && dist <= SCROLL_SETTLE_EPSILON) {
            awayTaken = 0;
          }
        } else if (following && dist > DISENGAGE_SCROLL_UP_PX) {
          setFollowing(false);
        }
        return false;
      }

      const upwardDelta =
        priorScrollTop !== null
          ? priorScrollTop - scrollTop
          : priorDist !== null
            ? dist - priorDist
            : dist;
      const distDelta = priorDist !== null ? dist - priorDist : dist;

      // Active touch drag: never pin while finger is on screen; accumulate
      // upward travel and re-engage only when dragging back down to the edge.
      if (touchHeld) {
        if (upwardDelta > 0 && dist > SCROLL_SETTLE_EPSILON) {
          awayTaken += upwardDelta;
          motionDirection = 1;
          lastMotionAt = now();
          if (following && awayTaken > DISENGAGE_SCROLL_UP_PX) {
            setFollowing(false);
          }
        } else if (upwardDelta < 0) {
          awayTaken = Math.max(0, awayTaken + upwardDelta);
          motionDirection = -1;
          lastMotionAt = now();
          if (!following && dist <= REENGAGE_EDGE_PX) {
            resumeFollowing();
          } else if (following && dist <= SCROLL_SETTLE_EPSILON) {
            awayTaken = 0;
          }
        }
        return false;
      }

      // Mouse held on content (text selection autoscroll): never pin while
      // held; if the user actually dragged upward into history, keep them
      // there after mouseup instead of yanking them away from their selection.
      if (mouseHeld) {
        if (upwardDelta > 0 && dist > SCROLL_SETTLE_EPSILON) {
          awayTaken += upwardDelta;
          if (following && awayTaken > DISENGAGE_SCROLL_UP_PX) {
            setFollowing(false);
          }
        }
        return false;
      }

      const hasUpwardInput = inputFresh() && stagedDelta > 0;
      const hasDownwardInput = inputFresh() && stagedDelta < 0;
      const continuingUp = motionDirection === 1 && motionFresh();
      const continuingDown = motionDirection === -1 && motionFresh();

      // Confirmed user UPWARD scroll. Uses `upwardDelta` (`prevScrollTop -
      // scrollTop`), so simultaneous `scrollHeight` growth during streaming or
      // zoom/acceleration delta mismatches never reject the reader's scroll.
      // Also handles Virtuoso compensating `scrollTop` while mounting an older
      // row on upward wheel input (`hasUpwardInput && distDelta > 0`).
      if (
        dist > SCROLL_SETTLE_EPSILON &&
        ((upwardDelta > 0 && (hasUpwardInput || continuingUp)) ||
          (hasUpwardInput && distDelta > 0))
      ) {
        const step =
          upwardDelta > 0 ? upwardDelta : Math.min(stagedDelta, Math.max(0, distDelta));
        if (hasUpwardInput) stagedDelta = 0;
        awayTaken += step;
        motionDirection = 1;
        lastMotionAt = now();
        if (following && awayTaken > DISENGAGE_SCROLL_UP_PX) {
          setFollowing(false);
        }
        return false;
      }

      // Confirmed user DOWNWARD scroll (back toward the live end). Re-engages
      // follow once inside `REENGAGE_EDGE_PX` without snap-pinning the step
      // itself (#13195). System shrinks (e.g. ThinkingStream auto-collapse)
      // have no downward input and never enter this branch.
      if (upwardDelta < 0 && (hasDownwardInput || continuingDown)) {
        if (hasDownwardInput) stagedDelta = 0;
        awayTaken = Math.max(0, awayTaken + upwardDelta);
        motionDirection = -1;
        lastMotionAt = now();
        if (!following && dist <= REENGAGE_EDGE_PX) {
          resumeFollowing();
        } else if (following && dist <= SCROLL_SETTLE_EPSILON) {
          awayTaken = 0;
        }
        return false;
      }

      // Unattributed scroll event: either a browser clamp at the bottom after
      // content/viewport shrank (`dist <= SCROLL_SETTLE_EPSILON`, no pin
      // needed and never re-engages a released follow), a pin landing at the
      // bottom, or an unexpected system shift while still following.
      if (dist <= SCROLL_SETTLE_EPSILON) {
        return false;
      }
      return pinVerdict(dist);
    },
    onResize(metrics: ScrollMetrics): boolean {
      if (!active) return false;
      if (metrics.scrollHeight === 0 && metrics.clientHeight === 0) return false;
      const dist = distanceFromBottom(metrics);
      if (pinVerdict(dist)) {
        // Record the post-pin target so a reader wheel-up coalesced with this
        // pin still sees positive upwardDelta instead of negative pre-pin delta.
        prevScrollTop = Math.max(0, metrics.scrollHeight - metrics.clientHeight);
        prevDist = 0;
        return true;
      }
      prevScrollTop = metrics.scrollTop;
      prevDist = dist;
      return false;
    },
  };
}

/**
 * Marks the newest row so the list can tell "the reader is looking at the
 * newest message" from "the viewport is where that message was predicted to
 * be". See `useStickToBottom`'s `hasReachedLiveEnd`.
 */
export const LIVE_END_ROW_ATTR = "data-chat-live-end";

/**
 * Whether the newest row's own box has arrived at the bottom of the viewport.
 *
 * Measured, never predicted: scroll geometry is derived from `scrollHeight`,
 * which is an estimate over the unrendered rows, and while that estimate is
 * still wrong it reports the viewport as being at the live end. The row's
 * rect comes from layout, so it only lines up once the rows underneath it
 * have actually been measured.
 */
export function isShowingLiveEndRow(scrollEl: HTMLElement): boolean {
  const row = scrollEl.querySelector(`[${LIVE_END_ROW_ATTR}]`);
  if (!row) return false;
  const viewport = scrollEl.getBoundingClientRect();
  const rect = row.getBoundingClientRect();
  // Its end is on screen — at or above the fold (the footer inset keeps it a
  // little above the edge), and not scrolled off the top.
  return rect.bottom <= viewport.bottom + 1 && rect.bottom > viewport.top;
}

/**
 * How long the newest message must sit at the fold, with the scroll extent
 * unchanged, before the list is revealed.
 *
 * Reaching the live end once is not enough: rows keep settling after their
 * first paint (an image decodes, a code block highlights, a font swaps), and
 * each one moves the content under a reader who is pinned to the bottom. This
 * is the window the list waits for that to stop — raise it to absorb slower
 * content at the cost of showing the conversation later, lower it to paint
 * sooner and let late arrivals shift the view.
 *
 * A list that names its conversation pays it only on that conversation's first
 * reveal in a page session (see `revealedLists`).
 */
const LIVE_END_SETTLE_MS = 32;

// A list whose content never stops moving must not stay hidden. Past this,
// reveal whatever Virtuoso has: a shift beats a blank chat.
const REVEAL_DEADLINE_MS = 280;

/**
 * Conversations whose list has already been revealed in this page session.
 *
 * What the settle window waits out is cold content: fonts, image decodes,
 * diagram heights. A conversation the reader has already seen here has none
 * left — fonts are loaded, images are in the memory cache, code highlighting is
 * synchronous and rich blocks reserve their session-cached height — so waiting
 * again buys nothing. It does cost: the floating chat unmounts its list on
 * close (MUL-8030), so without this every Cmd+J paid the full window again as
 * an empty panel (MUL-8417). A warm list still waits to land; it only skips the
 * settle.
 *
 * Module-level for the same reason as `rich-content/mounted-block-registry.ts`:
 * the list that would remember is the one that just unmounted. Bounded,
 * oldest-first; an evicted conversation only pays the settle once more.
 */
const MAX_TRACKED_REVEALS = 200;
const revealedLists = new Set<string>();

function markListRevealed(key: string): void {
  if (revealedLists.has(key)) return;
  if (revealedLists.size >= MAX_TRACKED_REVEALS) {
    const oldest = revealedLists.values().next();
    if (!oldest.done) revealedLists.delete(oldest.value);
  }
  revealedLists.add(key);
}

/** Test-only: the registry outlives individual lists by design. */
export function resetRevealedLists(): void {
  revealedLists.clear();
}

export interface StickToBottom {
  /** Synchronous check for whether the reader is still following the live end. */
  isFollowing(): boolean;
  /** Follow latch state independent of `active` (for persisting scroll memory on unmount/close). */
  isLatched(): boolean;
  /** Reactive follow state so `<Virtuoso followOutput>` can become literal `false` immediately on disengage. */
  following: boolean;
  /** Wire to Virtuoso's `totalListHeightChanged`: the content resized. */
  onContentHeightChanged(): void;
  /** Release the follow before scrolling to an older row on the reader's behalf. */
  disengage(): void;
  /** Re-engage live-end following (e.g. when a user sends a new turn or clicks jump). */
  engage(): void;
  /**
   * Run an explicit non-follow programmatic jump (minimap turn, jump to top,
   * annotation reveal, saved-scroll restore) through the scrollTo guard.
   * Cancelled immediately if the user scrolls.
   */
  runExplicitScroll(fn: () => void): void;
  /**
   * False until the newest message has actually arrived at the bottom of the
   * viewport. Keep the list hidden until then: Virtuoso opens it by scrolling
   * to where it PREDICTS that message is, paints there, and only then
   * measures and corrects — so the first painted frame shows the wrong part
   * of the conversation and the next one jumps (MUL-6879).
   */
  hasReachedLiveEnd: boolean;
}

/** True when the browser currently holds a non-collapsed text selection inside `container`. */
function hasSelectionIn(container: HTMLElement | null): boolean {
  if (!container || typeof window === "undefined") return false;
  const selection = window.getSelection();
  if (!selection || selection.isCollapsed || selection.rangeCount === 0) return false;
  const { anchorNode, focusNode } = selection;
  return Boolean(
    (anchorNode && container.contains(anchorNode)) ||
      (focusNode && container.contains(focusNode)),
  );
}

/**
 * Keeps `scrollEl` pinned to the bottom while the reader follows the live
 * end. Viewport resizes (the composer) are observed here; content resizes
 * (streaming) must be reported through `onContentHeightChanged`, because a
 * ResizeObserver on the container never sees its scroll extent.
 *
 * Also guards `scrollEl.scrollTo` while disengaged so react-virtuoso's
 * uncancellable 150ms `listRefresh` retry loop inside `scrollToIndex`
 * (triggered by `initialTopMostItemIndex` or a jump-to-bottom) cannot yank
 * the reader back to the bottom once they scroll up during live streaming.
 *
 * `revealKey` names the conversation for `revealedLists`; without one, every
 * mount pays the settle window.
 */
export function useStickToBottom(
  scrollEl: HTMLElement | null,
  pinToLiveEnd: () => void,
  active = true,
  revealKey: string | null = null,
  options?: {
    /** Skip waiting for the live-end row when restoring a saved non-bottom offset. */
    initialRestored?: boolean;
    /** Suppress automatic bottom-pinning while the reader is quoting or top-anchored. */
    suppressed?: boolean;
  },
): StickToBottom {
  const initialRestored = options?.initialRestored ?? false;
  const suppressed = options?.suppressed ?? false;
  const suppressedRef = useRef(suppressed);
  suppressedRef.current = suppressed;

  const [followingState, setFollowingState] = useState(!initialRestored);
  const followRef = useRef<ChatBottomFollow | null>(null);
  if (followRef.current === null) {
    followRef.current = createChatBottomFollow({
      initialFollowing: !initialRestored,
      onFollowingChange: setFollowingState,
    });
  }
  const follow = followRef.current;
  // followOutput reads this latch in the same render, so an effect would update
  // it too late. Retained exit callbacks must also stop before the list unmounts.
  follow.setActive(active);
  const activeRef = useRef(active);
  activeRef.current = active;

  // Explicit non-follow programmatic jump allowance (minimap, jump-to-top,
  // annotation reveal, saved-scroll restore). Revoked immediately on any user
  // scroll input so a stale Virtuoso `scrollToIndex` retry cannot yank back.
  const explicitScrollAllowedRef = useRef(false);
  const explicitScrollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const clearExplicitScroll = useCallback(() => {
    explicitScrollAllowedRef.current = false;
    if (explicitScrollTimerRef.current !== null) {
      clearTimeout(explicitScrollTimerRef.current);
      explicitScrollTimerRef.current = null;
    }
  }, []);

  const runExplicitScroll = useCallback(
    (fn: () => void) => {
      clearExplicitScroll();
      explicitScrollAllowedRef.current = true;
      explicitScrollTimerRef.current = setTimeout(() => {
        explicitScrollAllowedRef.current = false;
        explicitScrollTimerRef.current = null;
      }, EXPLICIT_SCROLL_WINDOW_MS);
      fn();
    },
    [clearExplicitScroll],
  );

  useEffect(() => clearExplicitScroll, [clearExplicitScroll]);

  const pinRef = useRef(pinToLiveEnd);
  pinRef.current = pinToLiveEnd;
  const pin = useCallback(() => {
    if (activeRef.current && !suppressedRef.current && !hasSelectionIn(scrollEl)) {
      pinRef.current();
    }
  }, [scrollEl]);

  // If new output grew below the fold while auto-follow was suppressed (e.g.
  // during chat quotation), disengage follow before releasing suppression so
  // finishing or closing the quotation leaves the viewport calmly parked
  // instead of snapping down to the bottom.
  const prevSuppressedRef = useRef(suppressed);
  useEffect(() => {
    const wasSuppressed = prevSuppressedRef.current;
    prevSuppressedRef.current = suppressed;
    if (
      wasSuppressed &&
      !suppressed &&
      scrollEl &&
      follow.isFollowing() &&
      distanceFromBottom(scrollEl) > DISENGAGE_SCROLL_UP_PX
    ) {
      follow.disengage();
    }
  }, [follow, scrollEl, suppressed]);

  // Polled rather than driven off Virtuoso's callbacks: `atBottomStateChange`
  // still reads true from before the rows existed, `itemsRendered` reports
  // rows that a measuring pass is about to unmount again, and neither fires
  // on the frame the correcting scroll lands. A frame loop that stops as soon
  // as the list holds still costs a handful of rect reads at open.
  const [hasReachedLiveEnd, setHasReachedLiveEnd] = useState(initialRestored);
  // Read once at mount: the registry is bookkeeping, not render state.
  const [settleMs] = useState(() =>
    revealKey !== null && revealedLists.has(revealKey) ? 0 : LIVE_END_SETTLE_MS,
  );
  useEffect(() => {
    if (hasReachedLiveEnd && revealKey !== null) markListRevealed(revealKey);
  }, [hasReachedLiveEnd, revealKey]);
  useEffect(() => {
    if (!active || !scrollEl || hasReachedLiveEnd) return;
    let frame = 0;
    // The scroll extent is the cheapest proxy for "some row changed size":
    // every late arrival that would shift the view also moves it.
    let lastHeight = -1;
    let steadySince: number | null = null;
    const poll = (now: number) => {
      if (!activeRef.current) return;
      const height = scrollEl.scrollHeight;
      const steady = height === lastHeight && isShowingLiveEndRow(scrollEl);
      lastHeight = height;
      if (!steady) steadySince = null;
      else {
        steadySince ??= now;
        if (now - steadySince >= settleMs) {
          setHasReachedLiveEnd(true);
          return;
        }
      }
      frame = requestAnimationFrame(poll);
    };
    frame = requestAnimationFrame(poll);
    const deadline = setTimeout(() => setHasReachedLiveEnd(true), REVEAL_DEADLINE_MS);
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(deadline);
    };
  }, [active, scrollEl, hasReachedLiveEnd, settleMs]);

  // Content grew or the viewport resized — displacement with no scroll event,
  // so it can never promote staged reader input.
  const onResize = useCallback(() => {
    if (!activeRef.current || !scrollEl) return;
    if (suppressedRef.current || hasSelectionIn(scrollEl)) {
      if (follow.isFollowing() && distanceFromBottom(scrollEl) > DISENGAGE_SCROLL_UP_PX) {
        follow.disengage();
      }
      return;
    }
    if (follow.onResize(scrollEl)) pin();
  }, [scrollEl, follow, pin]);

  // Virtuoso reports a new height before React commits it, so at that moment the
  // scroller still has the old extent and a pin would land a frame late. Decide
  // again once the commit has run: a microtask later, ahead of this frame's paint.
  const onContentHeightChanged = useCallback(() => {
    onResize();
    queueMicrotask(() => queueMicrotask(onResize));
  }, [onResize]);

  useEffect(() => {
    if (!active || !scrollEl) return;

    // Seed baseline metrics immediately so the first upward scroll measures
    // `prevScrollTop - scrollTop` accurately instead of guessing from 0.
    follow.onResize(scrollEl);

    // Guard `scrollEl.scrollTo` against react-virtuoso's uncancellable 150ms
    // `listRefresh` retry loop inside `scrollToIndex`: once the reader scrolls
    // away (`!isFollowing()`) or holds the pointer/touch, stale retries cannot
    // yank the viewport back to the bottom (or back to a previous jump target).
    const hasOwnScrollTo = Object.prototype.hasOwnProperty.call(scrollEl, "scrollTo");
    const prevScrollTo = scrollEl.scrollTo;
    if (typeof prevScrollTo === "function") {
      scrollEl.scrollTo = ((...args: unknown[]) => {
        if (!activeRef.current) return;
        const allowed =
          explicitScrollAllowedRef.current ||
          (follow.isFollowing() &&
            !suppressedRef.current &&
            !follow.isPointerOrTouchHeld() &&
            !hasSelectionIn(scrollEl));
        if (!allowed) return;
        return (prevScrollTo as (...a: unknown[]) => void).apply(scrollEl, args);
      }) as HTMLElement["scrollTo"];
    }

    let inputFrame: number | null = null;
    const cancelInputFrame = () => {
      if (inputFrame !== null) {
        cancelAnimationFrame(inputFrame);
        inputFrame = null;
      }
    };
    const stageInput = (delta: number) => {
      if (!activeRef.current) return;
      clearExplicitScroll();
      follow.input(delta);
      cancelInputFrame();
      inputFrame = requestAnimationFrame(() => {
        inputFrame = null;
        follow.endInputFrame();
      });
    };
    // Keyboard smooth scrolling (`End`, `PageDown`, `PageUp`, `Home`, arrows)
    // starts its first scroll frame on frame N+1 in Chromium — after a
    // same-frame rAF would already have cleared `stagedDelta`. Let keyboard
    // intent rely on `MOTION_SETTLE_WINDOW_MS` instead of a 1-frame rAF wipe
    // so it survives until the browser's first scroll event confirms movement.
    const stageKeyInput = (delta: number) => {
      if (!activeRef.current) return;
      clearExplicitScroll();
      cancelInputFrame();
      follow.input(delta);
    };
    const onWheel = (e: WheelEvent) => {
      const scale =
        e.deltaMode === 1 ? LINE_SCROLL_PX : e.deltaMode === 2 ? scrollEl.clientHeight : 1;
      stageInput(-e.deltaY * scale);
    };
    let touchId: number | null = null;
    let lastTouchY: number | null = null;
    const trackedTouch = (touches: TouchList) =>
      Array.from(touches).find((touch) => touch.identifier === touchId);
    const onTouchStart = (e: TouchEvent) => {
      if (touchId !== null) return;
      const touch = e.changedTouches[0] ?? e.touches[0];
      if (!touch) return;
      touchId = touch.identifier;
      lastTouchY = touch.clientY;
      clearExplicitScroll();
      follow.touchStart();
    };
    const onTouchMove = (e: TouchEvent) => {
      const touch = trackedTouch(e.touches);
      if (!touch) return;
      // Finger moving down scrolls the content up (away from the live end).
      if (lastTouchY !== null) stageInput(touch.clientY - lastTouchY);
      lastTouchY = touch.clientY;
    };
    const onTouchEnd = (e: TouchEvent) => {
      if (touchId === null || trackedTouch(e.touches)) return;
      touchId = null;
      lastTouchY = null;
      follow.touchEnd();
    };
    // No target guard for non-editable controls: this container is not
    // focusable, so scroll keys arrive from a focused row control and the
    // browser scrolls the nearest scrollable ancestor — this list. Skip
    // default-prevented keys, editable inputs, and plain Space on activation
    // controls so consumed keys never stage scroll intent; any other unconsumed
    // key still requires a matching `scrollTop` move to promote it.
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (
        e.key === " " &&
        !e.shiftKey &&
        target &&
        (target.tagName === "BUTTON" || target.tagName === "A" || target.tagName === "SUMMARY")
      ) {
        return;
      }
      if (e.key === "ArrowUp") stageKeyInput(LINE_SCROLL_PX);
      else if (e.key === "ArrowDown") stageKeyInput(-LINE_SCROLL_PX);
      else if (e.key === "PageUp") stageKeyInput(scrollEl.clientHeight);
      else if (e.key === "PageDown") stageKeyInput(-scrollEl.clientHeight);
      // Shift+Space pages UP — away from the live end.
      else if (e.key === " ")
        stageKeyInput(e.shiftKey ? scrollEl.clientHeight : -scrollEl.clientHeight);
      else if (e.key === "Home") stageKeyInput(scrollEl.scrollHeight);
      else if (e.key === "End") stageKeyInput(-scrollEl.scrollHeight);
    };
    const onPointerDown = (e: MouseEvent) => {
      clearExplicitScroll();
      follow.pointerDown(e.target === scrollEl);
    };
    const onPointerUp = () => {
      follow.pointerUp();
    };
    const onScroll = () => {
      if (!activeRef.current) return;
      if (follow.onScroll(scrollEl)) pin();
    };

    // The composer growing (or banners appearing) shrinks the container's box
    // without any scroll event; content growth arrives separately through
    // `onContentHeightChanged`.
    const observer = new ResizeObserver(onResize);
    observer.observe(scrollEl);
    scrollEl.addEventListener("scroll", onScroll, { passive: true });
    scrollEl.addEventListener("wheel", onWheel, { passive: true });
    scrollEl.addEventListener("touchstart", onTouchStart, { passive: true });
    scrollEl.addEventListener("touchmove", onTouchMove, { passive: true });
    scrollEl.addEventListener("touchend", onTouchEnd, { passive: true });
    scrollEl.addEventListener("touchcancel", onTouchEnd, { passive: true });
    scrollEl.addEventListener("keydown", onKeyDown);
    scrollEl.addEventListener("mousedown", onPointerDown);
    window.addEventListener("mouseup", onPointerUp, { capture: true });

    return () => {
      if (inputFrame !== null) cancelAnimationFrame(inputFrame);
      follow.endInputFrame();
      observer.disconnect();
      scrollEl.removeEventListener("scroll", onScroll);
      scrollEl.removeEventListener("wheel", onWheel);
      scrollEl.removeEventListener("touchstart", onTouchStart);
      scrollEl.removeEventListener("touchmove", onTouchMove);
      scrollEl.removeEventListener("touchend", onTouchEnd);
      scrollEl.removeEventListener("touchcancel", onTouchEnd);
      scrollEl.removeEventListener("keydown", onKeyDown);
      scrollEl.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("mouseup", onPointerUp, { capture: true });
      // Restore the container's original scrollTo method.
      if (typeof prevScrollTo === "function") {
        if (hasOwnScrollTo) scrollEl.scrollTo = prevScrollTo;
        else delete (scrollEl as { scrollTo?: unknown }).scrollTo;
      }
      // The scroller can detach mid-drag; a stuck held-mouse flag would
      // suppress pinning forever.
      follow.pointerUp();
      follow.touchEnd();
    };
  }, [active, scrollEl, follow, pin, onResize, clearExplicitScroll]);

  const disengage = useCallback(() => {
    clearExplicitScroll();
    follow.disengage();
  }, [clearExplicitScroll, follow]);

  const engage = useCallback(() => {
    clearExplicitScroll();
    follow.reset();
  }, [clearExplicitScroll, follow]);

  const isFollowing = useCallback(
    () =>
      !suppressedRef.current &&
      !hasSelectionIn(scrollEl) &&
      follow.isFollowing(),
    [follow, scrollEl],
  );
  const isLatched = useCallback(
    () => !suppressedRef.current && follow.isLatched(),
    [follow],
  );

  return useMemo(
    () => ({
      isFollowing,
      isLatched,
      following: active && !suppressed && followingState,
      onContentHeightChanged,
      disengage,
      engage,
      runExplicitScroll,
      hasReachedLiveEnd,
    }),
    [
      active,
      disengage,
      engage,
      followingState,
      hasReachedLiveEnd,
      isFollowing,
      isLatched,
      onContentHeightChanged,
      runExplicitScroll,
      suppressed,
    ],
  );
}
