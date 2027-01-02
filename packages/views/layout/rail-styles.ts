// Change the space reserved for the page once. Only the fixed-size surface
// slides, so nested resizable panels never see intermediate widths.
export const NAV_COLUMN_MOTION_CLASS =
  "transition-[translate,opacity] duration-(--duration-ui-standard) ease-ui-out motion-reduce:transition-none";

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

/**
 * A left column in the fused preview (MUL-12800): on the rail's surface, with
 * the rail's hover and selected fills, which stay visible on that grey.
 */
export const FUSED_COLUMN_CLASS =
  "[--sidebar:var(--app-shell)] [--accent:var(--sidebar-accent)] [--surface-selected:var(--sidebar-accent)] [--surface-hover:color-mix(in_oklab,var(--sidebar-accent)_60%,transparent)]";

/** The page card in the fused preview: the classic card's look, drawn to the right of the column. */
export const FUSED_CARD_CLASS =
  "md:overflow-hidden md:rounded-page md:border md:border-page-border md:bg-page-canvas md:shadow-page md:[@media(min-resolution:2dppx)]:border-[0.5px]";

/**
 * The rail sits on the app shell, where the page surface tokens are nearly
 * invisible (`--surface-hover` is within a hair of `--app-shell` in light
 * mode), so rail controls use the sidebar accent instead.
 */
export const RAIL_ICON_BUTTON_CLASS =
  "relative inline-flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-lg text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-sidebar-accent-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent data-popup-open:text-sidebar-accent-foreground aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground [&_svg:not([class*='size-'])]:size-4";

/** Unread count in the Multica 1.0 layout: Inbox, Chat and the chat list share it. */
export const V1_UNREAD_BADGE_CLASS =
  "inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-brand/12 px-1.5 text-micro font-medium tabular-nums text-brand";

/** Row-end slot for a Multica 1.0 unread dot. As wide as a one-digit
 *  `V1_UNREAD_BADGE_CLASS`, so dots and counts share one center line. */
export const V1_UNREAD_DOT_SLOT_CLASS = "flex w-[18px] shrink-0 items-center justify-center";

/** Corner dot on a 32px icon in the collapsed Multica 1.0 sidebar. */
export const V1_RAIL_DOT_CLASS =
  "absolute top-1.5 right-1.5 size-1.5 rounded-full ring-2 ring-app-shell";
