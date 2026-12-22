/**
 * Flush left-border highlight for jumped-to comments (Inbox landing, deep
 * links, quote/rail jumps, and run targets). Directly illuminates the target
 * comment's own left edge at 2px so there is no double-line seam against the
 * card border, and keeps the card surface untinted so body copy, inline code,
 * and sticky headers stay clean.
 *
 * Motion: fast 150ms fade-in (`UI_MOTION_DURATION.fast`) when
 * `data-comment-highlighted="true"` turns on, gentle 500ms fade-out when it
 * clears, and instant under reduced motion.
 */
const COMMENT_HIGHLIGHT_MOTION =
  "relative before:pointer-events-none before:absolute before:z-11 before:opacity-0 before:transition-opacity before:duration-500 before:ease-ui-out motion-reduce:before:transition-none data-[comment-highlighted=true]:before:opacity-100 data-[comment-highlighted=true]:before:duration-150";

/**
 * Shared 2px brand-colored left border overlay. Uses a `w-3.5` (14px) transparent
 * box with `border-l-2` rather than a 2px filled rect so `rounded-tl-card` /
 * `rounded-bl-card` / `rounded-l-xl` curve smoothly along the card's corner radius.
 */
const COMMENT_HIGHLIGHT_LEFT_BORDER =
  `${COMMENT_HIGHLIGHT_MOTION} before:left-0 before:w-3.5 before:border-l-2 before:border-brand/85 dark:before:border-brand/90`;

/**
 * Draws the comment card's 1px border as an inset overlay (`::after`) instead
 * of an outer CSS border. That keeps `overflow-clip` strictly at the outer card
 * corners (so opaque sticky headers never clip the rounded corner arcs) while
 * letting child rows' `before:left-0` sit directly on the card's outer left
 * edge with zero double-line seam.
 *
 * Layering inside the card:
 *   - `StickyHeaderShell`: `z-10`
 *   - Highlight left border (`::before`): `z-11`
 *   - Resolved/handoff collapse bars: `z-20`
 *   - Card hairline border (`::after`): `z-20` (later in DOM than children, so
 *     all four outer border arcs stay continuous over sticky headers and bars)
 */
export const commentHighlightCardClass =
  "relative border-0 after:pointer-events-none after:absolute after:inset-0 after:z-20 after:rounded-[inherit] after:border after:border-surface-border";

export interface CommentHighlightEdgeOptions {
  /** Row sits flush against the card's top border (no collapse bar above it). */
  topEdge?: boolean;
  /** Row sits flush against the card's bottom border (no replies or reply input below it). */
  bottomEdge?: boolean;
  /** Row has its own `border-t` divider above it (replies and inline run slots). */
  hasTopDivider?: boolean;
}

/** Flush 2px left-border highlight for comment blocks and inline run slots inside a thread Card. */
export function commentHighlightBlockClass({
  topEdge = false,
  bottomEdge = false,
  hasTopDivider = false,
}: CommentHighlightEdgeOptions = {}): string {
  const topClass = topEdge
    ? "before:top-0 before:rounded-tl-card"
    : hasTopDivider
      ? "before:-top-px"
      : "before:top-0";
  const bottomClass = bottomEdge
    ? "before:bottom-0 before:rounded-bl-card"
    : "before:bottom-0";
  return `${COMMENT_HIGHLIGHT_LEFT_BORDER} ${topClass} ${bottomClass}`;
}

/** Standard divider-separated row inside a thread Card (reply or inline run slot). */
export const commentHighlightClass = commentHighlightBlockClass({ hasTopDivider: true });

/** Standalone agent run card (no reply body yet, renders as its own `rounded-xl` bordered card). */
export const commentHighlightStandaloneClass = `${COMMENT_HIGHLIGHT_LEFT_BORDER} before:inset-y-0 before:rounded-l-xl`;

/** Single-line quiet run row inside the timeline activity stream (no card border). */
export const commentHighlightQuietRowClass = `${COMMENT_HIGHLIGHT_MOTION} before:-left-2 before:inset-y-0.5 before:w-0.5 before:rounded-full before:bg-brand/80 dark:before:bg-brand/85`;
