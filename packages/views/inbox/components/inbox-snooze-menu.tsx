"use client";

import { useState, type ReactElement } from "react";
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

export const SNOOZE_MENU_CLASS = "w-80 max-w-[calc(100vw-1rem)]";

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
  const [query, setQuery] = useState("");
  const { candidates, filteredOptions, error, hasQuery } = useSnoozeChoices(query);
  const invalid = !!error;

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
    <>
      <input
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
          if (["Escape", "Tab", "ArrowLeft", "ArrowRight"].includes(event.key)) return;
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
        return (
          <P.Item
            key={candidate.id}
            aria-live={index === 0 ? "polite" : undefined}
            className={isActive ? "bg-surface-hover" : undefined}
            onMouseEnter={() => setActiveIndex(itemIdx)}
            onClick={() => onSnooze(candidate.until)}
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
            {isActive && <CornerDownLeft className="ml-auto size-3.5 shrink-0 text-muted-foreground" />}
          </P.Item>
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
            return (
              <P.Item
                className={isActive ? "bg-surface-hover" : undefined}
                onMouseEnter={() => setActiveIndex(itemIdx)}
                onClick={onCancel}
              >
                <X className="size-3.5" />
                {t(($) => $.snooze.cancel)}
              </P.Item>
            );
          })()}
          {onUnsnooze && (() => {
            const itemIdx = cursor++;
            const isActive = itemIdx === activeIndex;
            return (
              <P.Item
                className={isActive ? "bg-surface-hover" : undefined}
                onMouseEnter={() => setActiveIndex(itemIdx)}
                onClick={onUnsnooze}
              >
                <Undo2 className="size-3.5" />
                {t(($) => $.snooze.unsnooze)}
              </P.Item>
            );
          })()}
          <P.Separator />
        </>
      )}
      {candidates.length > 0 && filteredOptions.length > 0 && <P.Separator />}
      {filteredOptions.map(({ preset, label, hint, until }) => {
        const itemIdx = cursor++;
        const isActive = itemIdx === activeIndex;
        return (
          <P.Item
            key={preset}
            className={isActive ? "bg-surface-hover" : undefined}
            onMouseEnter={() => setActiveIndex(itemIdx)}
            onClick={() => onSnooze(until)}
          >
            <Clock className="size-3.5 text-muted-foreground" />
            <span className="min-w-0 flex-1">{label}</span>
            <span className="shrink-0 text-caption whitespace-nowrap text-muted-foreground tabular-nums">
              {hint}
            </span>
            {isActive && <CornerDownLeft className="size-3.5 shrink-0 text-muted-foreground" />}
          </P.Item>
        );
      })}
      {(() => {
        const itemIdx = cursor++;
        const isActive = itemIdx === activeIndex;
        return (
          <P.Item
            className={isActive ? "bg-surface-hover" : undefined}
            onMouseEnter={() => setActiveIndex(itemIdx)}
            onClick={() => openSnoozeDialog(onSnooze)}
          >
            <CalendarDays className="size-3.5 text-muted-foreground" />
            <span className="min-w-0 flex-1">{t(($) => $.snooze.pick_time)}</span>
            {isActive && <CornerDownLeft className="size-3.5 shrink-0 text-muted-foreground" />}
          </P.Item>
        );
      })()}
    </>
  );
}
