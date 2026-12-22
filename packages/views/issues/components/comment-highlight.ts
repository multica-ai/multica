/**
 * Lightweight left-edge accent bar for jumped-to comments (Inbox landing,
 * deep links, quote/rail jumps, and run targets). Keeps the card surface
 * untinted so body copy, inline code, and sticky headers stay clean.
 *
 * Motion: fast 150ms fade-in (`UI_MOTION_DURATION.fast`) when
 * `data-comment-highlighted="true"` turns on, gentle 500ms fade-out when it
 * clears, and instant under reduced motion.
 */
const COMMENT_HIGHLIGHT_BAR_BASE =
  "relative before:pointer-events-none before:absolute before:z-[11] before:w-[3px] before:rounded-r-full before:bg-brand/85 dark:before:bg-brand/90 before:opacity-0 before:transition-opacity before:duration-500 before:ease-ui-out motion-reduce:before:transition-none data-[comment-highlighted=true]:before:opacity-100 data-[comment-highlighted=true]:before:duration-150";

/** Standard comment block (thread root or reply): aligns vertically with card padding. */
export const commentHighlightClass = `${COMMENT_HIGHLIGHT_BAR_BASE} before:left-0 before:inset-y-[var(--comment-card-padding-y,0.75rem)]`;

/** Compact run slot (standalone or inline run without a comment body yet). */
export const commentHighlightCompactClass = `${COMMENT_HIGHLIGHT_BAR_BASE} before:left-0 before:inset-y-2`;

/** Single-line quiet run row inside the timeline activity stream. */
export const commentHighlightQuietRowClass = `${COMMENT_HIGHLIGHT_BAR_BASE} before:-left-2 before:inset-y-0.5 before:rounded-full`;
