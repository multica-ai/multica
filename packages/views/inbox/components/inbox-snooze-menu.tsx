"use client";

import { useEffect, useRef, useState, type ReactElement } from "react";
import { isImeComposing } from "@multica/core/utils";
import { CalendarDays, Clock, CornerDownLeft, Undo2, X } from "@multica/ui/icons";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { dropdownPrimitives, type MenuPrimitives } from "../../common/menu-primitives";
import { useT } from "../../i18n";
import { openSnoozeDialog, useSnoozeChoices } from "./use-snooze-choices";

export const SNOOZE_MENU_CLASS = "w-96 max-w-[calc(100vw-1rem)]";

const SNOOZE_ROW_CLASS =
  "relative flex w-full cursor-default items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-body transition-colors outline-hidden select-none hover:bg-menu-item-hover hover:text-menu-item-hover-foreground active:bg-surface-selected [&_svg]:pointer-events-none [&_svg]:shrink-0";

const SNOOZE_ROW_ACTIVE_CLASS = "bg-menu-item-hover text-menu-item-hover-foreground";

/**
 * Always reserve the trailing Enter indicator's width (matching PickerItem's
 * invisible checkmark pattern) so hovering or arrow-navigating a row never
 * shifts timestamps horizontally or causes labels to wrap and jump row height.
 */
function SnoozeEnterIcon({ active }: { active: boolean }) {
  return (
    <CornerDownLeft
      aria-hidden="true"
      className={`size-3.5 shrink-0 text-muted-foreground ${active ? "" : "invisible"}`}
    />
  );
}

interface SnoozeActions {
  onSnooze: (until: Date) => void;
  onUnsnooze?: () => void;
  /** Clear a standalone reminder without adding it to the inbox. */
  onCancel?: () => void;
}

/** Controlled so H and the row's hover card can open the same menu. */
export function InboxSnoozeMenu({
  open,
  onOpenChange,
  trigger,
  side = "bottom",
  align = "end",
  ...actions
}: SnoozeActions & {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  trigger: ReactElement;
  side?: "top" | "bottom" | "right";
  align?: "start" | "end";
}) {
  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger render={trigger} />
      <DropdownMenuContent side={side} align={align} className={SNOOZE_MENU_CLASS}>
        <SnoozeMenuItems {...actions} primitives={dropdownPrimitives} onClose={() => onOpenChange(false)} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** Mounted only inside an open menu, so closed rows don't run clocks or format dates. */
export function SnoozeMenuItems({
  primitives: P,
  onClose,
  onSnooze,
  onUnsnooze,
  onCancel,
}: SnoozeActions & { primitives: MenuPrimitives; onClose: () => void }) {
  const { t } = useT("inbox");
  const inputRef = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState("");
  const { candidates, filteredOptions, error, hasQuery } = useSnoozeChoices(query);
  const invalid = !!error;

  // Keep focus inside the input even when opened as a keyboard submenu (ArrowRight).
  // Rows are rendered as plain role="menuitem" buttons rather than MenuPrimitive.Item
  // so Base UI's listNavigation / typeahead never steals focus from the input.
  useEffect(() => {
    inputRef.current?.focus();
    const raf = requestAnimationFrame(() => {
      inputRef.current?.focus();
    });
    return () => cancelAnimationFrame(raf);
  }, []);

  const hasAutoHighlight = hasQuery && (candidates.length > 0 || filteredOptions.length > 0);
  const defaultIndex = hasAutoHighlight ? 0 : -1;
  const [navState, setNavState] = useState<{ query: string; index: number | null }>({
    query: "",
    index: null,
  });

  type MenuAction =
    | { kind: "snooze"; until: Date }
    | { kind: "cancel" }
    | { kind: "unsnooze" }
    | { kind: "custom" };

  const actions: MenuAction[] = [];
  for (const candidate of candidates) {
    actions.push({ kind: "snooze", until: candidate.until });
  }
  if (!hasQuery) {
    if (onCancel) actions.push({ kind: "cancel" });
    if (onUnsnooze) actions.push({ kind: "unsnooze" });
  }
  for (const option of filteredOptions) {
    actions.push({ kind: "snooze", until: option.until });
  }
  actions.push({ kind: "custom" });

  const rawIndex =
    navState.query === query && navState.index !== null ? navState.index : defaultIndex;
  const activeIndex = rawIndex >= actions.length ? defaultIndex : rawIndex;

  const setActiveIndex = (index: number) => setNavState({ query, index });

  const runAction = (action: MenuAction) => {
    if (action.kind === "snooze") {
      if (action.until.getTime() <= Date.now()) return;
      onSnooze(action.until);
      onClose();
      return;
    }
    if (action.kind === "cancel") {
      onCancel?.();
      onClose();
      return;
    }
    if (action.kind === "unsnooze") {
      onUnsnooze?.();
      onClose();
      return;
    }
    openSnoozeDialog(onSnooze);
    onClose();
  };

  const errorMessage =
    error === "past"
      ? t(($) => $.snooze.input_past)
      : error === "too_far"
        ? t(($) => $.snooze.input_too_far)
        : error
          ? t(($) => $.snooze.input_invalid)
          : null;

  let cursor = 0;

  return (
    <div
      onKeyDown={(event) => {
        if (
          event.key !== "Escape" &&
          event.key !== "Tab" &&
          !(event.key === "ArrowLeft" && query === "")
        ) {
          event.stopPropagation();
        }
      }}
    >
      <input
        ref={inputRef}
        autoFocus
        type="text"
        autoComplete="off"
        aria-label={onUnsnooze ? t(($) => $.snooze.change_time) : t(($) => $.snooze.menu_title)}
        aria-invalid={invalid}
        aria-description={t(($) => $.snooze.hint)}
        className="h-7 w-full bg-transparent px-2 text-body outline-none placeholder:text-muted-foreground"
        placeholder={t(($) => $.snooze.input_placeholder)}
        value={query}
        onChange={(event) => {
          const next = event.target.value;
          setQuery(next);
          setNavState({ query: next, index: null });
        }}
        onKeyDown={(event) => {
          // Keep editing, IME, and unified arrow/Enter navigation inside the
          // input so highlight, keyboard selection, and submitted value stay
          // identical across Inbox popovers and Issue submenus.
          if (isImeComposing(event)) {
            event.stopPropagation();
            return;
          }
          if (event.key === "Escape" || event.key === "Tab") return;
          if (event.key === "ArrowLeft") {
            // Allow ArrowLeft to close a nested submenu when the input is empty.
            if (query === "") return;
            event.stopPropagation();
            return;
          }
          if (event.key === "ArrowRight") {
            event.stopPropagation();
            return;
          }
          if (event.key === "ArrowDown") {
            event.preventDefault();
            event.stopPropagation();
            if (actions.length > 0) {
              setActiveIndex(activeIndex < 0 ? 0 : (activeIndex + 1) % actions.length);
            }
            return;
          }
          if (event.key === "ArrowUp") {
            event.preventDefault();
            event.stopPropagation();
            if (actions.length > 0) {
              setActiveIndex(activeIndex <= 0 ? actions.length - 1 : activeIndex - 1);
            }
            return;
          }
          event.stopPropagation();
          if (event.key === "Enter") {
            if (activeIndex >= 0 && activeIndex < actions.length) {
              event.preventDefault();
              runAction(actions[activeIndex]!);
            }
          }
        }}
      />
      <P.Separator />
      {candidates.map((candidate, index) => {
        const itemIdx = cursor++;
        const isActive = itemIdx === activeIndex;
        const action = actions[itemIdx]!;
        return (
          <button
            key={candidate.id}
            type="button"
            role="menuitem"
            tabIndex={-1}
            aria-live={index === 0 ? "polite" : undefined}
            className={`${SNOOZE_ROW_CLASS}${isActive ? ` ${SNOOZE_ROW_ACTIVE_CLASS}` : ""}`}
            onMouseDown={(event) => event.preventDefault()}
            onMouseEnter={() => setActiveIndex(itemIdx)}
            onClick={() => runAction(action)}
          >
            <Clock className="size-3.5 shrink-0 text-brand" />
            <span className="min-w-0 flex-1">
              <span className="block truncate">{candidate.label}</span>
              {candidate.note && (
                <span className="block truncate text-caption text-muted-foreground">
                  {candidate.note}
                </span>
              )}
            </span>
            <SnoozeEnterIcon active={isActive} />
          </button>
        );
      })}
      {errorMessage && (
        <p
          role="status"
          className={`px-2 py-1.5 text-caption ${
            error === "past" || error === "too_far" ? "text-destructive" : "text-muted-foreground"
          }`}
        >
          {errorMessage}
        </p>
      )}
      {!hasQuery && (onCancel || onUnsnooze) && (
        <>
          {onCancel && (() => {
            const itemIdx = cursor++;
            const isActive = itemIdx === activeIndex;
            const action = actions[itemIdx]!;
            return (
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className={`${SNOOZE_ROW_CLASS}${isActive ? ` ${SNOOZE_ROW_ACTIVE_CLASS}` : ""}`}
                onMouseDown={(event) => event.preventDefault()}
                onMouseEnter={() => setActiveIndex(itemIdx)}
                onClick={() => runAction(action)}
              >
                <X className="size-3.5" />
                <span className="min-w-0 flex-1 truncate">{t(($) => $.snooze.cancel)}</span>
                <SnoozeEnterIcon active={isActive} />
              </button>
            );
          })()}
          {onUnsnooze && (() => {
            const itemIdx = cursor++;
            const isActive = itemIdx === activeIndex;
            const action = actions[itemIdx]!;
            return (
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className={`${SNOOZE_ROW_CLASS}${isActive ? ` ${SNOOZE_ROW_ACTIVE_CLASS}` : ""}`}
                onMouseDown={(event) => event.preventDefault()}
                onMouseEnter={() => setActiveIndex(itemIdx)}
                onClick={() => runAction(action)}
              >
                <Undo2 className="size-3.5" />
                <span className="min-w-0 flex-1 truncate">{t(($) => $.snooze.unsnooze)}</span>
                <SnoozeEnterIcon active={isActive} />
              </button>
            );
          })()}
          <P.Separator />
        </>
      )}
      {candidates.length > 0 && filteredOptions.length > 0 && <P.Separator />}
      {filteredOptions.map(({ preset, label, hint }) => {
        const itemIdx = cursor++;
        const isActive = itemIdx === activeIndex;
        const action = actions[itemIdx]!;
        return (
          <button
            key={preset}
            type="button"
            role="menuitem"
            tabIndex={-1}
            className={`${SNOOZE_ROW_CLASS}${isActive ? ` ${SNOOZE_ROW_ACTIVE_CLASS}` : ""}`}
            onMouseDown={(event) => event.preventDefault()}
            onMouseEnter={() => setActiveIndex(itemIdx)}
            onClick={() => runAction(action)}
          >
            <Clock className="size-3.5 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">{label}</span>
            <span className="shrink-0 text-caption whitespace-nowrap text-muted-foreground tabular-nums">
              {hint}
            </span>
            <SnoozeEnterIcon active={isActive} />
          </button>
        );
      })}
      {(() => {
        const itemIdx = cursor++;
        const isActive = itemIdx === activeIndex;
        const action = actions[itemIdx]!;
        return (
          <button
            type="button"
            role="menuitem"
            tabIndex={-1}
            className={`${SNOOZE_ROW_CLASS}${isActive ? ` ${SNOOZE_ROW_ACTIVE_CLASS}` : ""}`}
            onMouseDown={(event) => event.preventDefault()}
            onMouseEnter={() => setActiveIndex(itemIdx)}
            onClick={() => runAction(action)}
          >
            <CalendarDays className="size-3.5 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">{t(($) => $.snooze.pick_time)}</span>
            <SnoozeEnterIcon active={isActive} />
          </button>
        );
      })()}
    </div>
  );
}
