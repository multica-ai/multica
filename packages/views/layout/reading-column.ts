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
 * Container-responsive symmetric side gutters for the issue detail reading column.
 *
 * Scales with the reading pane's own `@container` width rather than the outer
 * browser viewport, keeping left and right visual margins identical at every
 * width tier and page-width setting (`Standard`, `Wide`, `Full`).
 *
 * On desktop viewports (`md:`) at `@xl` (`>= 36rem` / `576px`), `ThreadMinimap`
 * rides the right edge at `right-3` (`12px`) with `12px` resting ticks
 * (`12–24px`) and an `18px` hit strip / peak hover wave (`12–30px`). Setting
 * `--issue-minimap-clearance` to `max(0px, calc(2.125rem - var(--sb-gutter, 0px)))`
 * enforces a symmetric `34px` (`2.125rem`) visual margin from BOTH pane edges
 * without double-counting the `10px` fine-pointer scrollbar gutter:
 *   - Fine-pointer Blink/WebKit (`--sb-gutter: 10px`): `24px` inner floor + `10px`
 *     gutter = `34px` visual per side (`10px` clear of resting ticks, `4px` clear
 *     of the hit strip and peak hover wave).
 *   - Overlay scrollbars (`--sb-gutter: 0px`): `34px` inner floor = `34px` visual
 *     per side.
 *
 * At `@xl` (`576–895px`), `min(2.25rem, calc(var(--reading-gutter-compact, 2.25rem) + 0.375rem))`
 * keeps `Wide` (`40px` visual) distinct between `Standard` (`46px` visual) and
 * `Full` (`34px` visual) on fine-pointer platforms while still honoring any larger
 * theme override on `--reading-gutter-compact`.
 *
 * Below `@xl` (`< 576px`, phones and ultra-narrow desktop split panes), the
 * right-edge rail hides and yields to the header outline trigger so the column
 * stays symmetrically compact (`12px` inner / `22px` visual with classic gutter).
 */
export const ISSUE_READING_GUTTER =
  "md:[--issue-minimap-clearance:max(0px,calc(2.125rem-var(--sb-gutter,0px)))] " +
  "px-[var(--space-sm,0.75rem)] " +
  "@xl:px-[max(var(--issue-minimap-clearance,0px),var(--reading-gutter-compact,2.25rem),min(2.25rem,calc(var(--reading-gutter-compact,2.25rem)+0.375rem)))] " +
  "@4xl:px-[max(var(--issue-minimap-clearance,0px),var(--reading-gutter-desktop,max(3.5rem,var(--space-xl,2rem))))]";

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
