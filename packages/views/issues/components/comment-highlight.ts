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
 * Draws the comment card's 1px neutral border as an inset overlay (`::after`)
 * instead of an outer CSS border. That keeps `overflow-clip` strictly at the
 * outer card corners (so opaque sticky headers never clip the rounded corner
 * arcs) while letting child rows' and whole-card `::before` 1px outlines sit
 * pixel-flush on the card's outer edges with zero double-line seam.
 *
 * `isolate` scopes the card's internal stacking ladder so its highlight
 * (`z-21`), `::after` border (`z-20`), collapse bars (`z-20`), and sticky
 * headers (`z-10`) never escape over outer scroll-container chrome such as the
 * sticky composer (`z-10`) or composer dock, without affecting
 * `position: sticky`.
 *
 * Layering inside the card:
 *   - `StickyHeaderShell`: `z-10`
 *   - Resolved/handoff collapse bars: `z-20`
 *   - Card hairline border (`::after`): `z-20` (later in DOM than children, so
 *     all four outer border arcs stay continuous over sticky headers and bars)
 *   - Active 1px highlight outline (`::before`): `z-21` (paints pure brand
 *     border right over the 1px hairline border and row dividers during flash)
 */
export const commentHighlightCardClass =
  "relative isolate border-0 after:pointer-events-none after:absolute after:inset-0 after:z-20 after:rounded-[inherit] after:border after:border-surface-border";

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
 * 1px border, top/bottom edges overlap adjacent 1px row dividers (or follow
 * `--radius-card` corners when touching the card's top or bottom edge).
 */
export function commentHighlightBlockClass({
  topEdge = false,
  bottomEdge = false,
  hasTopDivider = false,
}: CommentHighlightEdgeOptions = {}): string {
  const topClass = topEdge
    ? "before:top-0 before:rounded-t-card"
    : hasTopDivider
      ? "before:-top-px"
      : "before:top-0";
  const bottomClass = bottomEdge
    ? "before:bottom-0 before:rounded-b-card"
    : "before:-bottom-px";
  return `${COMMENT_HIGHLIGHT_OUTLINE} before:inset-x-0 ${topClass} ${bottomClass}`;
}

/** Standard divider-separated row inside a thread Card (reply or inline run slot). */
export const commentHighlightClass = commentHighlightBlockClass({ hasTopDivider: true });

/**
 * Whole-card 1px perimeter outline matching the card's own rounded corners —
 * used for single-comment / collapsed thread cards and standalone agent run
 * cards (`rounded-card` or `rounded-xl`).
 */
export const commentHighlightStandaloneClass = `${COMMENT_HIGHLIGHT_OUTLINE} before:inset-0 before:rounded-[inherit]`;

/**
 * Single-line quiet run row inside the timeline activity stream (no card
 * border). Draws a compact 1px rounded outline around the row with 0px layout
 * shift.
 */
export const commentHighlightQuietRowClass = `isolate ${COMMENT_HIGHLIGHT_MOTION} before:-inset-x-2 before:-inset-y-1 before:rounded-md before:border before:border-brand/40 dark:before:border-brand/50`;
