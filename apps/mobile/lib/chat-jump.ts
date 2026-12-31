import type { ChatMessage } from "@multica/core/types";

/**
 * Share of the viewport within which FlashList follows new messages
 * (`autoscrollToBottomThreshold`). The jump button appears at the same
 * distance, so there is no range where the list has stopped following but
 * offers no way back.
 */
export const CHAT_FOLLOW_THRESHOLD = 0.2;

/** Distance within which a visible jump button hides again. Matches web. */
export const JUMP_HIDE_THRESHOLD_PX = 48;

export interface ChatScrollMetrics {
  offset: number;
  contentHeight: number;
  viewportHeight: number;
}

/**
 * Whether the jump button belongs on screen. Showing and hiding use different
 * distances so content resizing near the boundary does not toggle it.
 */
export function shouldShowJump(
  { offset, contentHeight, viewportHeight }: ChatScrollMetrics,
  visible: boolean,
): boolean {
  if (viewportHeight <= 0) return false;
  const distance = contentHeight - offset - viewportHeight;
  return visible
    ? distance > JUMP_HIDE_THRESHOLD_PX
    : distance > viewportHeight * CHAT_FOLLOW_THRESHOLD;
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
