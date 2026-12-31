import type { ChatMessage } from "@multica/core/types";

/**
 * Share of the viewport within which FlashList follows new messages
 * (`autoscrollToBottomThreshold`). The jump button appears at the same
 * distance, so there is no range where the list has stopped following but
 * offers no way back.
 */
export const CHAT_FOLLOW_THRESHOLD = 0.2;

/** Distance within which a visible jump button hides again. Matches web. */
const JUMP_HIDE_THRESHOLD_PX = 48;

/** Keeps the button from flashing while a newly opened list settles. */
export const JUMP_SHOW_DELAY_MS = 150;

/** How long the end must hold still before a jump counts as finished. */
export const JUMP_SETTLE_MS = 200;

/** How long a jump may stand still short of the end before it is dropped. */
export const JUMP_STALL_MS = 500;

export interface ChatScrollMetrics {
  offset: number;
  contentHeight: number;
  viewportHeight: number;
}

/**
 * Whether the jump button belongs on screen. Showing and hiding use different
 * distances so content resizing near the boundary does not toggle it. In a very
 * short viewport the two meet: hiding farther out than showing would flicker.
 */
export function shouldShowJump(
  { offset, contentHeight, viewportHeight }: ChatScrollMetrics,
  visible: boolean,
): boolean {
  if (viewportHeight <= 0) return false;
  const distance = contentHeight - offset - viewportHeight;
  const showDistance = viewportHeight * CHAT_FOLLOW_THRESHOLD;
  return (
    distance >
    (visible ? Math.min(JUMP_HIDE_THRESHOLD_PX, showDistance) : showDistance)
  );
}

/**
 * Issues the scrolls that take the list to the end. It may span several steps
 * and must check `isActive` before each one it issues after waiting.
 */
export type ScrollToEnd = (isActive: () => boolean) => Promise<void> | void;

export interface JumpState {
  visible: boolean;
  /** A reply landed since the reader left the end. */
  hasNewReply: boolean;
}

export const JUMP_HIDDEN: JumpState = { visible: false, hasNewReply: false };

const UNMEASURED: ChatScrollMetrics = {
  offset: 0,
  contentHeight: 0,
  viewportHeight: 0,
};

/**
 * Decides when the jump button shows and sees a tapped jump through to the end.
 */
export function createJumpTracker(onChange: (state: JumpState) => void) {
  let metrics = UNMEASURED;
  let state = JUMP_HIDDEN;
  // Set as soon as the reader passes the threshold; `state.visible` follows
  // after the show delay.
  let away = false;
  let lastReplyId: string | null | undefined;
  let jump: {
    scrollToEnd: ScrollToEnd;
    scrolling: boolean;
    /** Closest offset to the end so far. */
    furthest: number;
  } | null = null;
  let showTimer: ReturnType<typeof setTimeout> | undefined;
  let endTimer: ReturnType<typeof setTimeout> | undefined;

  const setState = (next: JumpState) => {
    if (
      next.visible === state.visible &&
      next.hasNewReply === state.hasNewReply
    ) {
      return;
    }
    state = next;
    onChange(next);
  };

  // A long reply leaves the list far from the end until the scroll that
  // follows it arrives, so wait while the list is still moving down.
  const showOnceStill = () => {
    const { offset } = metrics;
    showTimer = setTimeout(() => {
      if (metrics.offset > offset) showOnceStill();
      else setState({ ...state, visible: true });
    }, JUMP_SHOW_DELAY_MS);
  };

  const setAway = (next: boolean) => {
    if (next === away) return;
    away = next;
    if (away) {
      showOnceStill();
    } else {
      clearTimeout(showTimer);
      setState(JUMP_HIDDEN);
    }
  };

  const cancelJump = () => {
    jump = null;
    clearTimeout(endTimer);
  };

  // Restarted only by progress toward the end, so a jump that anything else
  // interrupts runs out instead of acting on content that arrives later.
  const endOnceStill = () => {
    clearTimeout(endTimer);
    endTimer = setTimeout(cancelJump, away ? JUMP_STALL_MS : JUMP_SETTLE_MS);
  };

  const jumpToEnd = (scrollToEnd: ScrollToEnd) => {
    cancelJump();
    const current = { scrollToEnd, scrolling: true, furthest: metrics.offset };
    jump = current;
    void Promise.resolve(scrollToEnd(() => jump === current)).then(() => {
      current.scrolling = false;
      if (jump === current) endOnceStill();
    });
  };

  return {
    measure(patch: Partial<ChatScrollMetrics>) {
      const previous = metrics;
      metrics = { ...metrics, ...patch };
      setAway(shouldShowJump(metrics, state.visible));
      if (!jump) return;
      // iOS reports a status bar tap only once the scroll it starts is over, so
      // going back has to end the jump by itself. The list also shifts a little
      // on its own as rows are measured, and moves up when content collapses.
      jump.furthest = Math.min(
        Math.max(jump.furthest, metrics.offset),
        metrics.contentHeight - metrics.viewportHeight,
      );
      if (
        jump.furthest - metrics.offset >
        metrics.viewportHeight * CHAT_FOLLOW_THRESHOLD
      ) {
        cancelJump();
        return;
      }
      // While `scrolling`, the list has yet to issue the scroll that lands.
      if (jump.scrolling) return;
      if (metrics.offset > previous.offset) endOnceStill();
      // The list follows its rows but not its footer, where live steps and
      // queued messages grow, so an animated scroll can end short of them.
      if (metrics.contentHeight > previous.contentHeight) {
        jumpToEnd(jump.scrollToEnd);
      }
    },
    setLatestReply(replyId: string | null) {
      if (replyId === lastReplyId) return;
      lastReplyId = replyId;
      if (replyId && away) setState({ ...state, hasNewReply: true });
    },
    jumpToEnd,
    /** The reader took over scrolling. */
    cancelJump,
    /** Another chat, or none, is on screen. */
    reset() {
      cancelJump();
      metrics = UNMEASURED;
      setAway(false);
    },
  };
}

/**
 * Id of the newest agent reply. Not simply the last row: a queued follow-up
 * can enter the transcript together with the reply that precedes it.
 */
export function latestReplyId(messages: ChatMessage[]): string | null {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i];
    if (
      message?.role === "assistant" &&
      message.message_kind !== "project_notice"
    ) {
      return message.id;
    }
  }
  return null;
}
