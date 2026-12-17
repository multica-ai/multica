/**
 * The reading column shared by the issue detail page, documents, and chat.
 *
 * The column widens with its host instead of parking at a fixed 896px: 70% of
 * the nearest `@container`, never below 56rem (the old cap, so laptop widths
 * are unchanged) and never above 70rem in Standard width. Appearance › Page
 * width overrides `--content-max-width` for Wide (`clamp(66rem, 86cqi, 84rem)`)
 * and Full (`100%`). Hosts mark that container; without one `cqi` falls back
 * to the viewport, which still lands inside the clamp.
 *
 * Everything in the column shares its edges, prose included.
 */
export const READING_COLUMN = "mx-auto w-full max-w-[var(--content-max-width,clamp(56rem,70cqi,70rem))]";

/**
 * Container-responsive side gutters for the issue detail reading column.
 *
 * Scales with the reading pane's own `@container` width rather than the outer
 * browser viewport, so narrow split panes (e.g. Inbox detail at ~730px inside
 * a wide desktop window) tighten to 2rem (32px, clearing the right ThreadMinimap
 * rail cleanly) instead of locking in 3.5rem (56px) per side. Wide panes
 * (`@4xl`, >= 896px) keep 3.5rem in Standard width so the description block
 * handle has room, and tighten via `--reading-gutter-desktop` in Wide/Full.
 */
export const ISSUE_READING_GUTTER =
  "px-[var(--space-sm,0.75rem)] @xl:px-[var(--space-xl,2rem)] @4xl:px-[var(--reading-gutter-desktop,max(3.5rem,var(--space-xl,2rem)))]";

/**
 * Container-responsive side gutters for document pages. Narrow panes stay at
 * 24px (`1.5rem`); wide panes keep 64px (`4rem`) in Standard width for block
 * handles and tighten via `--reading-gutter-desktop` in Wide/Full.
 */
export const DOC_READING_GUTTER =
  "px-[var(--space-lg,1.5rem)] @4xl:px-[var(--reading-gutter-desktop,4rem)]";
