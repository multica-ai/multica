/**
 * How long `data-comment-highlighted="true"` stays active after landing on a
 * jumped-to comment (includes the 150ms fade-in; followed by the 260ms
 * fade-out for ~1.26s total visible time).
 */
export const COMMENT_HIGHLIGHT_DURATION_MS = 1000;

/**
 * Flush left-border highlight for jumped-to comments (Inbox landing, deep
 * links, quote/rail jumps, and run targets). Directly illuminates the target
 * comment's own left edge with a crisp straight 2px vertical line (never
 * curving into card corners) so there is no double-line seam against the card
 * border, and keeps the card surface untinted so body copy, inline code, and
 * sticky headers stay clean.
 *
 * Motion: fast 150ms fade-in (`UI_MOTION_DURATION.fast`) when
 * `data-comment-highlighted="true"` turns on, held for
 * `COMMENT_HIGHLIGHT_DURATION_MS` (1000ms), then crisp 260ms fade-out
 * (`UI_MOTION_DURATION.narrative`) when it clears, and instant under reduced
 * motion.
 */
const COMMENT_HIGHLIGHT_MOTION =
  "relative before:pointer-events-none before:absolute before:z-11 before:opacity-0 before:transition-opacity before:duration-260 before:ease-ui-out motion-reduce:before:transition-none data-[comment-highlighted=true]:before:opacity-100 data-[comment-highlighted=true]:before:duration-150";

/** Straight 2px brand-colored left-border line flush on the card's outer left edge. */
const COMMENT_HIGHLIGHT_LEFT_BORDER =
  `${COMMENT_HIGHLIGHT_MOTION} before:left-0 before:w-0.5 before:bg-brand/85 dark:before:bg-brand/90`;

/**
 * Draws the comment card's 1px border as an inset overlay (`::after`) instead
 * of an outer CSS border. That keeps `overflow-clip` strictly at the outer card
 * corners (so opaque sticky headers never clip the rounded corner arcs) while
 * letting child rows' `before:left-0` sit directly on the card's outer left
 * edge with zero double-line seam.
 *
 * `isolate` scopes the card's internal stacking ladder so its `::after`
 * border (`z-20`), highlight (`z-11`), and sticky bars (`z-10`/`z-20`) never
 * escape over outer scroll-container chrome such as the sticky composer
 * (`z-10`) or composer dock, without affecting `position: sticky`.
 *
 * Layering inside the card:
 *   - `StickyHeaderShell`: `z-10`
 *   - Highlight left border (`::before`): `z-11`
 *   - Resolved/handoff collapse bars: `z-20`
 *   - Card hairline border (`::after`): `z-20` (later in DOM than children, so
 *     all four outer border arcs stay continuous over sticky headers and bars)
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
 * Flush straight 2px left-border highlight for comment blocks and inline run
 * slots inside a thread Card. Rows touching the card's top or bottom edge stop
 * cleanly at `--radius-card` where the straight vertical border meets the
 * corner arc, so first and last rows stay straight without curved hooks.
 */
export function commentHighlightBlockClass({
  topEdge = false,
  bottomEdge = false,
  hasTopDivider = false,
}: CommentHighlightEdgeOptions = {}): string {
  const topClass = topEdge
    ? "before:top-[var(--radius-card)]"
    : hasTopDivider
      ? "before:-top-px"
      : "before:top-0";
  const bottomClass = bottomEdge
    ? "before:bottom-[var(--radius-card)]"
    : "before:bottom-0";
  return `${COMMENT_HIGHLIGHT_LEFT_BORDER} ${topClass} ${bottomClass}`;
}

/** Standard divider-separated row inside a thread Card (reply or inline run slot). */
export const commentHighlightClass = commentHighlightBlockClass({ hasTopDivider: true });

/** Standalone agent run card (no reply body yet, renders as its own `rounded-xl` bordered card). */
export const commentHighlightStandaloneClass = `${COMMENT_HIGHLIGHT_LEFT_BORDER} before:inset-y-[var(--radius-xl)]`;

/** Single-line quiet run row inside the timeline activity stream (no card border). */
export const commentHighlightQuietRowClass = `isolate ${COMMENT_HIGHLIGHT_MOTION} before:-left-2 before:inset-y-0.5 before:w-0.5 before:rounded-full before:bg-brand/80 dark:before:bg-brand/85`;
