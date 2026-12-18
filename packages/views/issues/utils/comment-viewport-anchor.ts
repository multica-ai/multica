/**
 * Keep the comment a reader just resolved or unresolved where it was on screen.
 *
 * Resolving folds content around the clicked comment: a reply resolution folds
 * the earlier replies above it behind a bar, and a root resolution swaps the
 * whole thread for a one-line bar. The scroll position does not follow, so a
 * comment in the lower part of a tall thread jumps above the viewport and
 * unrelated comments fill the screen. Unresolving a reply unfolds the replies
 * above it and pushes it down the same way.
 *
 * The caller records the comment's viewport offset before the click and
 * restores it once the new resolve state has rendered. The comment never lands
 * above the viewport: a thread resolved from its sticky header, whose top was
 * already scrolled away, settles its bar at the top edge instead.
 */

export interface CommentViewportAnchor {
  commentId: string;
  /** Comment top relative to the scroll container's top, before the change. */
  top: number;
}

/** Gap kept above a comment pulled back to the top edge. */
const TOP_GAP = 16;

function commentElement(container: HTMLElement, commentId: string): HTMLElement | null {
  const el = container.ownerDocument.getElementById(`comment-${commentId}`);
  return el && container.contains(el) ? el : null;
}

export function captureCommentViewportAnchor(
  container: HTMLElement,
  commentId: string,
): CommentViewportAnchor | null {
  const el = commentElement(container, commentId);
  if (!el) return null;
  return { commentId, top: el.getBoundingClientRect().top - container.getBoundingClientRect().top };
}

/** Returns false when the comment is not mounted, so there is nothing to align. */
function alignToAnchor(container: HTMLElement, anchor: CommentViewportAnchor): boolean {
  const el = commentElement(container, anchor.commentId);
  if (!el) return false;
  const top = el.getBoundingClientRect().top - container.getBoundingClientRect().top;
  const delta = top - Math.max(anchor.top, TOP_GAP);
  if (Math.abs(delta) >= 1) container.scrollTop = Math.max(0, container.scrollTop + delta);
  return true;
}

/**
 * Call after React commits the new resolve state (a layout effect), so the
 * first painted frame already shows the comment in place.
 *
 * Virtuoso sees the thread as one item and re-measures it in its own
 * ResizeObserver, where it may shift `scrollTop` again by the whole item's size
 * change. A one-shot observer created after Virtuoso's runs after that handling
 * in the same frame and removes any residual (the same approach as
 * keep-thread-rows-anchored).
 */
export function restoreCommentViewportAnchor(container: HTMLElement, anchor: CommentViewportAnchor): void {
  if (!alignToAnchor(container, anchor)) return;
  if (typeof ResizeObserver !== "function") return;
  const el = commentElement(container, anchor.commentId);
  const row = el?.closest<HTMLElement>("[data-item-index]") ?? el;
  if (!row) return;
  const observer = new ResizeObserver(() => {
    observer.disconnect();
    alignToAnchor(container, anchor);
  });
  observer.observe(row);
}
