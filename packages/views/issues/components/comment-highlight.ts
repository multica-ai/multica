/**
 * How long `data-comment-highlighted="true"` stays active after landing on a
 * jumped-to comment (includes the 150ms fade-in; followed by the 260ms
 * fade-out for ~1.26s total visible time).
 */
export const COMMENT_HIGHLIGHT_DURATION_MS = 1000;

/**
 * Crisp 1px perimeter outline highlight for jumped-to comments (Inbox landing,
 * deep links, quote/rail jumps, and run targets). Directly illuminates the
 * target's own 1px outer border and divider edges (zero double-line seam, zero
 * background wash, zero outer glow) so body copy, inline code, and sticky
 * headers stay untouched.
 *
 * Motion: fast 150ms fade-in (`UI_MOTION_DURATION.fast`) when
 * `data-comment-highlighted="true"` turns on, held for
 * `COMMENT_HIGHLIGHT_DURATION_MS` (1000ms), then crisp 260ms fade-out
 * (`UI_MOTION_DURATION.narrative`) when it clears, and instant under reduced
 * motion.
 */
const COMMENT_HIGHLIGHT_MOTION =
  "relative before:pointer-events-none before:absolute before:z-21 before:opacity-0 before:transition-opacity before:duration-260 before:ease-ui-out motion-reduce:before:transition-none data-[comment-highlighted=true]:before:opacity-100 data-[comment-highlighted=true]:before:duration-150";

/** Crisp, restrained 1px brand-colored perimeter outline flush on card edges and dividers. */
const COMMENT_HIGHLIGHT_OUTLINE =
  `${COMMENT_HIGHLIGHT_MOTION} before:border before:border-brand/45 dark:before:border-brand/55`;

/**
 * Draws the comment card's 1px neutral border directly on the card element
 * instead of an inset `::after` overlay spanning the entire card height.
 *
 * A full-height `after:z-20` pseudo-element sits above `z-10` sticky author
 * headers (`StickyHeaderShell`) and `z-20` collapse bars inside the card,
 * forcing Chromium's compositor to promote an extra overlap-triggered full-card
 * layer covering the entire height of a long thread (15k–40k+ px), which can
 * exhaust GPU tile memory and cause flicker/blank frames while scrolling.
 *
 * Using the native 1px outer border avoids that full-height overlay layer while
 * keeping `overflow-clip` at the card corners. During the brief jump-highlight
 * flash (`data-comment-highlighted="true"` on the card or a descendant row),
 * `overflow-clip-margin: 1px` lets the `::before` 1px brand outline outset by
 * `-1px` to sit pixel-flush over the card's outer border (zero double-line
 * seam) without leaving a permanent overflow-clip-margin on idle cards.
 *
 * `isolate` scopes the card's internal stacking ladder so its highlight
 * (`z-21`), collapse bars (`z-20`), and sticky headers (`z-10`) never escape
 * over outer scroll-container chrome such as the sticky composer (`z-10`) or
 * composer dock, without affecting `position: sticky`.
 *
 * Layering inside the card:
 *   - `StickyHeaderShell`: `z-10`
 *   - Resolved/handoff collapse bars: `z-20`
 *   - Active 1px highlight outline (`::before`): `z-21` (paints pure brand
 *     border flush over the 1px card outer border and row dividers during flash)
 */
export const commentHighlightCardClass =
  "relative isolate border border-surface-border data-[comment-highlighted=true]:[overflow-clip-margin:1px] has-[[data-comment-highlighted=true]]:[overflow-clip-margin:1px]";

export interface CommentHighlightEdgeOptions {
  /** Row sits at the card's top edge (no collapse bar above it). */
  topEdge?: boolean;
  /** Row sits at the card's bottom edge (no replies or reply input below it). */
  bottomEdge?: boolean;
  /** Row has its own `border-t` divider above it (replies and inline run slots). */
  hasTopDivider?: boolean;
}

/**
 * Flush 1px closed perimeter outline for comment blocks and inline run slots
 * inside a multi-reply thread Card. Left/right edges overlap the card's outer
 * 1px border (via `-1px` outset where `overflow-clip-margin: 1px` is supported,
 * falling back to `0px` otherwise), and top/bottom edges overlap adjacent 1px
 * row dividers (or the card's outer top/bottom border & `--radius-card` corners
 * when touching the card's top or bottom edge).
 */
export function commentHighlightBlockClass({
  topEdge = false,
  bottomEdge = false,
  hasTopDivider = false,
}: CommentHighlightEdgeOptions = {}): string {
  const topClass = topEdge
    ? "before:top-0 supports-[overflow-clip-margin:1px]:before:-top-px before:rounded-t-card"
    : hasTopDivider
      ? "before:-top-px"
      : "before:top-0";
  const bottomClass = bottomEdge
    ? "before:bottom-0 supports-[overflow-clip-margin:1px]:before:-bottom-px before:rounded-b-card"
    : "before:-bottom-px";
  return `${COMMENT_HIGHLIGHT_OUTLINE} before:inset-x-0 supports-[overflow-clip-margin:1px]:before:-inset-x-px ${topClass} ${bottomClass}`;
}

/** Standard divider-separated row inside a thread Card (reply or inline run slot). */
export const commentHighlightClass = commentHighlightBlockClass({ hasTopDivider: true });

/**
 * Whole-card 1px perimeter outline matching the card's own rounded corners —
 * used for single-comment / collapsed thread cards and standalone agent run
 * cards (`rounded-card` or `rounded-xl`). Overlays the card's outer 1px border
 * (`-1px` outset where `overflow-clip-margin: 1px` is supported) with zero
 * double-line seam.
 */
export const commentHighlightStandaloneClass =
  `${COMMENT_HIGHLIGHT_OUTLINE} before:inset-0 supports-[overflow-clip-margin:1px]:before:-inset-px before:rounded-[inherit]`;

/**
 * Single-line quiet run row inside the timeline activity stream (no card
 * border). Draws a compact 1px rounded outline around the row with 0px layout
 * shift.
 */
export const commentHighlightQuietRowClass = `isolate ${COMMENT_HIGHLIGHT_MOTION} before:-inset-x-2 before:-inset-y-1 before:rounded-md before:border before:border-brand/40 dark:before:border-brand/50`;
