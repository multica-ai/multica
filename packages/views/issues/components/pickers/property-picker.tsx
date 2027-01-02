"use client";

import { useState, useCallback, useRef, useEffect } from "react";
import { Check } from "@multica/ui/icons";
import {
  Popover,
  PopoverTrigger,
  PopoverContent,
} from "@multica/ui/components/ui/popover";
import { MenuHighlight } from "@multica/ui/components/ui/menu-highlight";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { isImeComposing } from "@multica/core/utils";
import { useT } from "../../../i18n";

const HIGHLIGHT_CLASS = "bg-accent";
const ITEM_SELECTOR = "button[data-picker-item]:not(:disabled)";
/**
 * Marks the fixed empty-value row ("No project", "Unassigned", …). The row is
 * pinned first for the eye, but it is not a search result — typing a query and
 * pressing Enter must commit the first real match, never clear the field.
 */
const EMPTY_ITEM_ATTR = "data-picker-empty";

const isEmptyItem = (el: HTMLButtonElement | undefined) =>
  el?.hasAttribute(EMPTY_ITEM_ATTR) === true;

/**
 * Default class of the picker popover trigger. Shared with the deferred
 * (pre-mount) lookalike trigger in `DeferredPopup` call sites so the swap on
 * first interaction is pixel-identical.
 */
export const PICKER_TRIGGER_CLASS =
  "flex items-center gap-1.5 cursor-pointer rounded-xs px-1 -mx-1 hover:bg-accent/30 transition-colors overflow-hidden";

// PropertyPicker — generic Popover shell with optional search

export function PropertyPicker({
  open,
  onOpenChange,
  trigger,
  triggerRender,
  nativeButton = true,
  width = "w-48",
  align = "end",
  side = "bottom",
  searchable = false,
  searchPending = false,
  searchPlaceholder,
  searchInputMode,
  listMaxHeight,
  onSearchChange,
  header,
  tooltip,
  children,
  footer,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  trigger: React.ReactNode;
  triggerRender?: React.ReactElement;
  /** False when a compound trigger renders a non-button element. */
  nativeButton?: boolean;
  width?: string;
  align?: "start" | "center" | "end";
  side?: React.ComponentProps<typeof PopoverContent>["side"];
  searchable?: boolean;
  searchPending?: boolean;
  searchPlaceholder?: string | undefined;
  searchInputMode?: React.ComponentProps<"input">["inputMode"];
  listMaxHeight?: string;
  onSearchChange?: (query: string) => void;
  /** Custom sticky header rendered above the scrollable list. Use for
   *  filter toggles, search inputs, or any UI that must stay visible while
   *  the list scrolls. The built-in `searchable` input renders just above
   *  this header when both are present. */
  header?: React.ReactNode;
  /** Optional design-system tooltip shown when the trigger is hovered while
   *  the popover is closed. Suppressed automatically when the popover is
   *  open (otherwise tooltip + popover would stack on the same anchor). */
  tooltip?: React.ReactNode;
  children: React.ReactNode;
  /**
   * Optional footer rendered below the listbox. Unlike items rendered as
   * children, the footer is *not* included in arrow-key navigation — use it
   * for actions like "Create new…" or "Manage…" that shouldn't be treated as
   * selectable listbox options.
   */
  footer?: React.ReactNode;
}) {
  const [tooltipHover, setTooltipHover] = useState(false);
  // Show the tooltip only while the trigger is hovered AND the popover is
  // closed — avoids the awkward state where the tooltip floats next to (or
  // on top of) the popover that just opened on click.
  const tooltipOpen = !!tooltip && tooltipHover && !open;

  const popoverTrigger = (
    <PopoverTrigger
      nativeButton={nativeButton}
      className={triggerRender ? undefined : PICKER_TRIGGER_CLASS}
      render={triggerRender}
    >
      {trigger}
    </PopoverTrigger>
  );

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      {tooltip ? (
        <Tooltip open={tooltipOpen} onOpenChange={setTooltipHover}>
          <TooltipTrigger render={popoverTrigger} />
          <TooltipContent side="top">{tooltip}</TooltipContent>
        </Tooltip>
      ) : (
        popoverTrigger
      )}
      <PopoverContent align={align} side={side} className={`${width} gap-0 p-0`}>
        <PickerPanel
          open={open}
          searchable={searchable}
          searchPending={searchPending}
          searchPlaceholder={searchPlaceholder}
          searchInputMode={searchInputMode}
          listMaxHeight={listMaxHeight}
          onSearchChange={onSearchChange}
          header={header}
          footer={footer}
        >
          {children}
        </PickerPanel>
      </PopoverContent>
    </Popover>
  );
}

// PickerPanel — a picker's search box and keyboard-navigable list, without
// the popover. PropertyPicker wraps it; menus host it in a submenu.

export function PickerPanel({
  open = true,
  searchable = false,
  searchPending = false,
  searchPlaceholder,
  searchInputMode,
  listMaxHeight,
  onSearchChange,
  autoFocusSearch = false,
  header,
  children,
  footer,
}: {
  /** The surrounding surface's open state; closing it resets the search. */
  open?: boolean;
  searchable?: boolean;
  searchPending?: boolean;
  searchPlaceholder?: string | undefined;
  searchInputMode?: React.ComponentProps<"input">["inputMode"];
  listMaxHeight?: string;
  onSearchChange?: (query: string) => void;
  /** Focus the search box on mount. A popover moves focus in by itself; a
   *  submenu does not. */
  autoFocusSearch?: boolean;
  header?: React.ReactNode;
  children: React.ReactNode;
  footer?: React.ReactNode;
}) {
  const { t } = useT("issues");
  const placeholder = searchPlaceholder ?? t(($) => $.filters.placeholder);
  const filterAria = t(($) => $.pickers.filter_options_aria);
  const [query, setQuery] = useState("");
  // The highlighted row itself, not its position: rows that load late (the
  // assignee picker's Recent group) can insert above it, and Enter must still
  // commit the row the user sees highlighted.
  const [highlighted, setHighlighted] = useState<HTMLButtonElement | null>(null);
  const highlightSourceRef = useRef<"keyboard" | "pointer" | null>(null);
  const lastPointerRef = useRef<{ x: number; y: number } | null>(null);
  const listRef = useRef<HTMLDivElement>(null);

  const getItems = useCallback(() => {
    if (!listRef.current) return [];
    return Array.from(
      listRef.current.querySelectorAll<HTMLButtonElement>(ITEM_SELECTOR),
    );
  }, []);

  // Typing re-highlights the first *real* match. The row can't be resolved
  // in the input's onChange handler — the filtered list hasn't rendered yet —
  // so the keystroke raises a flag and this effect resolves it against the
  // fresh DOM. Guarding on the flag keeps arrow keys free to walk back onto
  // the empty row: only a keystroke moves the highlight off it.
  const pendingSearchHighlight = useRef(false);
  useEffect(() => {
    // Asynchronous results arrive after the input render. Keep the
    // keystroke pending so Enter selects the first result when it arrives.
    if (!pendingSearchHighlight.current || searchPending) return;
    pendingSearchHighlight.current = false;
    highlightSourceRef.current = "keyboard";
    // None when the query matches nothing (only the empty row is left), which
    // leaves Enter inert instead of clearing the field.
    setHighlighted(getItems().find((item) => !isEmptyItem(item)) ?? null);
  }, [children, getItems, searchPending]);

  // Apply/remove highlight class and `[data-highlighted]` via DOM so
  // `MenuHighlight` glides cleanly across both pointer hover and keyboard
  // navigation, while `HIGHLIGHT_CLASS` remains the reduced-motion fallback.
  // A highlighted row that left the list simply stops matching, so it is
  // neither painted nor committed.
  useEffect(() => {
    for (const item of getItems()) {
      const active = item === highlighted;
      item.classList.toggle(HIGHLIGHT_CLASS, active);
      if (active) {
        item.setAttribute("data-highlighted", "");
      } else {
        item.removeAttribute("data-highlighted");
      }
    }
  }, [highlighted, getItems, children]); // re-run when children change (filtered list updates)

  // Reset the search state on the open -> closed transition rather than inside
  // an open-change handler. Every picker closes itself after a selection by
  // calling its own `setOpen(false)`, which flips this `open` prop directly and
  // never routes through the popover's `onOpenChange` — so a handler-only reset
  // left the stale query (and the filtered list) in place on the next open.
  const wasOpen = useRef(open);
  useEffect(() => {
    if (wasOpen.current && !open) {
      setQuery("");
      setHighlighted(null);
      highlightSourceRef.current = null;
      lastPointerRef.current = null;
      onSearchChange?.("");
    }
    wasOpen.current = open;
  }, [open, onSearchChange]);

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent | KeyboardEvent) => {
      // IME is composing — Enter/Arrow belong to the IME (Enter commits
      // composition; Arrow rotates candidates). Don't hijack them.
      if (isImeComposing(e)) return;
      // Footer actions ("Mark as duplicate", "Manage…") own their own Enter.
      if ((e.target as HTMLElement | null)?.closest("[data-picker-footer]")) return;
      const targetItem =
        (e.target as HTMLElement | null)?.closest<HTMLButtonElement>(ITEM_SELECTOR) ?? null;
      const items = getItems();
      if (items.length === 0) return;

      // In non-searchable pickers, focus can move directly onto option buttons
      // via Tab. Always let a focused option button handle its own native Enter
      // activation rather than hijacking it to click a stale `highlighted` ref.
      if (e.key === "Enter" && targetItem && listRef.current?.contains(targetItem)) {
        return;
      }

      const activeItem =
        targetItem && listRef.current?.contains(targetItem) ? targetItem : highlighted;
      const current = activeItem ? items.indexOf(activeItem) : -1;
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        highlightSourceRef.current = "keyboard";
        const next =
          e.key === "ArrowDown"
            ? current < items.length - 1 ? current + 1 : 0
            : current > 0 ? current - 1 : items.length - 1;
        const nextItem = items[next] ?? null;
        nextItem?.scrollIntoView({ block: "nearest" });
        if (!searchable) {
          // Keep DOM focus and visual highlight on the exact same option button
          // so Tab continuation and native Enter activation never diverge.
          nextItem?.focus({ preventScroll: true });
        }
        setHighlighted(nextItem);
      } else if (e.key === "Enter") {
        if (current >= 0) {
          e.preventDefault();
          items[current]?.click();
        } else if (items.length === 1 && !isEmptyItem(items[0])) {
          e.preventDefault();
          // Auto-select when only one result. The empty row is excluded: a
          // query with no matches leaves it as the sole item, and Enter there
          // would clear the field the user was trying to search in.
          items[0]?.click();
        }
      }
    },
    [getItems, highlighted, searchable],
  );

  // Non-searchable pickers (Priority, small Status) focus the surrounding
  // Popover popup rather than an <input>. Listen on the popup so arrow keys
  // and Enter drive the exact same highlight and gliding pill.
  useEffect(() => {
    if (!open || searchable) return;
    const popup = listRef.current?.closest<HTMLElement>("[data-slot='popover-content']");
    if (!popup) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "ArrowDown" && e.key !== "ArrowUp" && e.key !== "Enter") return;
      handleKeyDown(e);
    };
    popup.addEventListener("keydown", onKeyDown);
    return () => popup.removeEventListener("keydown", onKeyDown);
  }, [open, searchable, handleKeyDown]);

  const handleListPointerMove = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    // Ignore synthetic pointermove fired when arrow-key scrolling moves a new
    // row under a stationary cursor.
    if (
      lastPointerRef.current &&
      lastPointerRef.current.x === e.clientX &&
      lastPointerRef.current.y === e.clientY
    ) {
      return;
    }
    lastPointerRef.current = { x: e.clientX, y: e.clientY };
    const target = (e.target as HTMLElement | null)?.closest<HTMLButtonElement>(ITEM_SELECTOR) ?? null;
    if (target && listRef.current?.contains(target)) {
      highlightSourceRef.current = "pointer";
      setHighlighted((prev) => (prev === target ? prev : target));
    }
  }, []);

  const handleListPointerLeave = useCallback(() => {
    lastPointerRef.current = null;
    if (highlightSourceRef.current === "pointer") {
      highlightSourceRef.current = null;
      setHighlighted(null);
    }
  }, []);

  const handleListFocus = useCallback((e: React.FocusEvent<HTMLDivElement>) => {
    const target =
      (e.target as HTMLElement | null)?.closest<HTMLButtonElement>(ITEM_SELECTOR) ?? null;
    if (target && listRef.current?.contains(target)) {
      highlightSourceRef.current = "keyboard";
      setHighlighted((prev) => (prev === target ? prev : target));
    }
  }, []);

  return (
    <>
      {searchable && (
        <div className="px-3 py-2 border-b">
          <input
            type="text"
            inputMode={searchInputMode}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              pendingSearchHighlight.current = true;
              onSearchChange?.(e.target.value);
            }}
            onKeyDown={handleKeyDown}
            placeholder={placeholder}
            aria-label={filterAria}
            autoFocus={autoFocusSearch}
            className="w-full bg-transparent text-body placeholder:text-muted-foreground outline-none"
          />
        </div>
      )}
      {header && <div className="border-b">{header}</div>}
      <div
        ref={listRef}
        onFocus={handleListFocus}
        onPointerMove={handleListPointerMove}
        onPointerLeave={handleListPointerLeave}
        className={`relative isolate p-1 ${listMaxHeight ?? "max-h-72"} overflow-y-auto`}
      >
        <MenuHighlight />
        {children}
      </div>
      {footer && (
        <div data-picker-footer className="border-t p-1">
          {footer}
        </div>
      )}
    </>
  );
}

// PickerItem — single selectable row

export function PickerItem({
  selected,
  disabled,
  onClick,
  hoverClassName,
  tooltip,
  truncationTooltip,
  emptyValue = false,
  children,
}: {
  selected: boolean;
  disabled?: boolean;
  onClick: () => void;
  hoverClassName?: string;
  /**
   * Marks this row as the field's fixed empty value ("No project",
   * "Unassigned", "No stage"). Such a row is pinned first for the eye but
   * excluded from search-result keyboard defaults, so typing a query and
   * pressing Enter commits the first real match instead of clearing the
   * field. Arrow keys can still reach it. Set this on rows that write
   * null/undefined — not on a real enum member that happens to read as
   * "none" (issue priority), which is a value like any other.
   */
  emptyValue?: boolean;
  /** Design-system tooltip for the row — useful when truncated content needs
   *  the full string, or when the row carries metadata that doesn't fit on
   *  a single line. Wrapped in a real Tooltip component (shared delay,
   *  styled), not a native `title` attribute. */
  tooltip?: React.ReactNode;
  /** Full text of a row label that may be cut off. Unlike `tooltip`, it only
   *  opens when the row's content is actually truncated, so short labels
   *  don't pop a bubble that repeats them. Ignored when `tooltip` is set. */
  truncationTooltip?: React.ReactNode;
  children: React.ReactNode;
}) {
  const button = (
    <button
      type="button"
      data-picker-item
      {...(emptyValue ? { [EMPTY_ITEM_ATTR]: "" } : {})}
      disabled={disabled}
      onClick={onClick}
      className={`relative flex w-full items-center gap-3 rounded-menu-item px-2 py-1.5 text-left text-body ${
        disabled
          ? "opacity-50 cursor-not-allowed"
          : `${hoverClassName ?? "hover:bg-accent"} in-data-[menu-gliding]:bg-transparent in-data-[menu-gliding]:hover:bg-transparent`
      } transition-colors`}
    >
      {/* min-w-0 lets long children (like truncated label names) shrink
          inside the flex row instead of pushing the selected checkmark off
          the right edge. The check column always reserves its 14px slot
          (visible when selected, invisible otherwise) so unselected rows
          align with selected rows and the eye doesn't chase a jittery
          right edge. */}
      <span className="flex min-w-0 flex-1 items-center gap-2">{children}</span>
      <Check
        className={`h-3.5 w-3.5 shrink-0 text-muted-foreground ${
          selected ? "" : "invisible"
        }`}
      />
    </button>
  );

  if (!tooltip) {
    if (!truncationTooltip) return button;
    return <TruncatedTooltip content={truncationTooltip}>{button}</TruncatedTooltip>;
  }

  return (
    <Tooltip>
      <TooltipTrigger render={button} />
      <TooltipContent side="top">{tooltip}</TooltipContent>
    </Tooltip>
  );
}

// PickerSection — group header

export function PickerSection({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div>
      <div className="px-2 pt-2 pb-1 text-caption font-medium text-muted-foreground uppercase tracking-wider">
        {label}
      </div>
      {children}
    </div>
  );
}

// PickerEmpty — no results state

export function PickerEmpty() {
  const { t } = useT("issues");
  return (
    <div className="px-2 py-3 text-center text-body text-muted-foreground">
      {t(($) => $.pickers.no_results)}
    </div>
  );
}
