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
 * a wide desktop window) tighten instead of locking in 3.5rem (56px) per side,
 * and still respond distinctly to Standard (36px), Wide (24px), and Full (12px)
 * via `--reading-gutter-compact`.
 *
 * On desktop viewports (`md:`, where `ThreadMinimap` is mounted at `right-3`
 * with a 20px interactive rail that scales to ~32.4px from the edge on hover),
 * `--issue-minimap-clearance` enforces a 2.25rem (36px) right-edge floor at
 * EVERY container width (including narrow 520px desktop split panes) in both
 * overlay and classic scrollbar modes so the minimap never overlaps body text
 * or steals link clicks.
 */
export const ISSUE_READING_GUTTER =
  "md:[--issue-minimap-clearance:2.25rem] " +
  "px-[var(--space-sm,0.75rem)] " +
  "pr-[max(var(--issue-minimap-clearance,0px),var(--space-sm,0.75rem))] " +
  "@xl:pl-[var(--reading-gutter-compact,2.25rem)] " +
  "@xl:pr-[max(var(--issue-minimap-clearance,0px),var(--reading-gutter-compact,2.25rem))] " +
  "@4xl:pl-[var(--reading-gutter-desktop,max(3.5rem,var(--space-xl,2rem)))] " +
  "@4xl:pr-[max(var(--issue-minimap-clearance,0px),var(--reading-gutter-desktop,max(3.5rem,var(--space-xl,2rem))))]";

/**
 * Container-responsive side gutters for document pages. Narrow panes tighten
 * across Standard / Wide / Full via `--reading-gutter-compact`; wide panes
 * keep 64px (`4rem`) in Standard width for block handles and tighten via
 * `--reading-gutter-desktop` in Wide/Full.
 */
export const DOC_READING_GUTTER =
  "px-[var(--reading-gutter-compact,var(--space-lg,1.5rem))] " +
  "@xl:px-[var(--reading-gutter-compact,2rem)] " +
  "@4xl:px-[var(--reading-gutter-desktop,4rem)]";
