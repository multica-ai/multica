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
  `${COMMENT_HIGHLIGHT_MOTION} before:-left-px before:w-3.5 before:border-l-2 before:border-brand/80 dark:before:border-brand/85`;

/**
 * Expands a bordered `overflow-clip` card's clip region by 1px (the border
 * thickness) so child rows' `before:-left-px` / `before:-top-px` left-border
 * highlights cover the card's own 1px border seamlessly while still clipping
 * cleanly to the outer card corner radius.
 */
export const commentHighlightCardClass = "[overflow-clip-margin:1px]";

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
    ? "before:-top-px before:rounded-tl-card"
    : hasTopDivider
      ? "before:-top-px"
      : "before:top-0";
  const bottomClass = bottomEdge
    ? "before:-bottom-px before:rounded-bl-card"
    : "before:bottom-0";
  return `${COMMENT_HIGHLIGHT_LEFT_BORDER} ${topClass} ${bottomClass}`;
}

/** Standard divider-separated row inside a thread Card (reply or inline run slot). */
export const commentHighlightClass = commentHighlightBlockClass({ hasTopDivider: true });

/** Standalone agent run card (no reply body yet, renders as its own `rounded-xl` bordered card). */
export const commentHighlightStandaloneClass = `${COMMENT_HIGHLIGHT_LEFT_BORDER} before:-inset-y-px before:rounded-l-xl`;

/** Single-line quiet run row inside the timeline activity stream (no card border). */
export const commentHighlightQuietRowClass = `${COMMENT_HIGHLIGHT_MOTION} before:-left-2 before:inset-y-0.5 before:w-0.5 before:rounded-full before:bg-brand/80 dark:before:bg-brand/85`;
