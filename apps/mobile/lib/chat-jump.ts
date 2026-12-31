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
    scrollToEnd: () => Promise<void> | void;
    scrolling: boolean;
  } | null = null;
  let showTimer: ReturnType<typeof setTimeout> | undefined;
  let settleTimer: ReturnType<typeof setTimeout> | undefined;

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
    clearTimeout(settleTimer);
    settleTimer = undefined;
  };

  const finishWhenSettled = () => {
    if (!jump || jump.scrolling || away || settleTimer) return;
    settleTimer = setTimeout(cancelJump, JUMP_SETTLE_MS);
  };

  /** `scrollToEnd` may resolve once the list has issued its final scroll. */
  const jumpToEnd = (scrollToEnd: () => Promise<void> | void) => {
    cancelJump();
    const current = { scrollToEnd, scrolling: true };
    jump = current;
    void Promise.resolve(scrollToEnd()).then(() => {
      current.scrolling = false;
      if (jump === current) finishWhenSettled();
    });
  };

  return {
    measure(patch: Partial<ChatScrollMetrics>) {
      const previousHeight = metrics.contentHeight;
      metrics = { ...metrics, ...patch };
      setAway(shouldShowJump(metrics, state.visible));
      // The list follows its rows but not its footer, where live steps and
      // queued messages grow, so an animated scroll can end short of them.
      // While `scrolling`, the list has yet to issue the scroll that lands.
      if (jump && !jump.scrolling && metrics.contentHeight > previousHeight) {
        jumpToEnd(jump.scrollToEnd);
      } else {
        finishWhenSettled();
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
