/**
 * The rail sits on the app shell, where the page surface tokens are nearly
 * invisible (`--surface-hover` is within a hair of `--app-shell` in light
 * mode), so rail controls use the sidebar accent instead.
 */
/**
 * The space panel's and list columns' collapse motion. Their content is
 * end-aligned, so it slides with the moving edge instead of being wiped.
 */
export const NAV_COLUMN_MOTION_CLASS =
  "transition-[width] duration-(--nav-panel-duration) ease-(--nav-panel-easing) motion-reduce:transition-none";

/**
 * The Inbox list width. Capped against the viewport so a column
 * dragged wide on a large display leaves the detail pane usable on a smaller
 * one.
 */
export const LIST_COLUMN_WIDTH_CLASS = "w-[min(var(--list-column-width),40vw)]";

/** Dedicated width for the Multica 1.0 Docs tree column (isolated from the outer sidebar). */
export const DOCS_TREE_WIDTH_CLASS = "w-[min(var(--docs-tree-width),40vw)]";

/** Dedicated width for the Chat thread list column (isolated from Inbox and the outer sidebar). */
export const CHAT_LIST_WIDTH_CLASS = "w-[min(var(--chat-list-width),40vw)]";

/** A collapsed panel or list column previewed over the card's leading edge. */
export const NAV_PEEK_CLASS =
  "absolute inset-y-0 left-0 z-30 flex w-(--sidebar-width) flex-col overflow-hidden rounded-xl bg-page-canvas shadow-floating ring-1 ring-floating-border";

/** Whisper tint separating the docked left panel from the main reading pane
 *  inside the shared page card. Uses `--sidebar` so Default keeps its calm
 *  neutral tint while custom themes (and glass backdrops via `appearance.css`)
 *  control the sidebar surface consistently across panels and sticky bars. */
export const PANEL_SURFACE_CLASS = "bg-sidebar";

export const RAIL_ICON_BUTTON_CLASS =
  "relative inline-flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-lg text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-sidebar-accent-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent data-popup-open:text-sidebar-accent-foreground aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground [&_svg:not([class*='size-'])]:size-4";
