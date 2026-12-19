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
  const primaryUntil = candidates[0]?.until ?? (hasQuery ? filteredOptions[0]?.until : undefined);

  const errorMessage =
    error === "past"
      ? t(($) => $.snooze.input_past)
      : error === "too_far"
        ? t(($) => $.snooze.input_too_far)
        : error
          ? t(($) => $.snooze.input_invalid)
          : null;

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
        onChange={(event) => setQuery(event.target.value)}
        onKeyDown={(event) => {
          // Leave list navigation to the menu, but keep editing and IME keys
          // out of its typeahead, including Enter while composing.
          if (isImeComposing(event)) {
            event.stopPropagation();
            return;
          }
          if (["Escape", "Tab", "ArrowDown", "ArrowUp"].includes(event.key)) return;
          event.stopPropagation();
          if (event.key === "Enter" && primaryUntil && primaryUntil.getTime() > Date.now()) {
            event.preventDefault();
            onSnooze(primaryUntil);
            onClose();
          }
        }}
      />
      <P.Separator />
      {candidates.map((candidate, index) => (
        <P.Item
          key={candidate.id}
          aria-live={index === 0 ? "polite" : undefined}
          className={index === 0 ? "bg-surface-hover" : undefined}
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
          {index === 0 && <CornerDownLeft className="ml-auto size-3.5 shrink-0 text-muted-foreground" />}
        </P.Item>
      ))}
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
          {onCancel && (
            <P.Item onClick={onCancel}>
              <X className="size-3.5" />
              {t(($) => $.snooze.cancel)}
            </P.Item>
          )}
          {onUnsnooze && (
            <P.Item onClick={onUnsnooze}>
              <Undo2 className="size-3.5" />
              {t(($) => $.snooze.unsnooze)}
            </P.Item>
          )}
          <P.Separator />
        </>
      )}
      {candidates.length > 0 && filteredOptions.length > 0 && <P.Separator />}
      {filteredOptions.map(({ preset, label, hint, until }, index) => {
        const isTopFiltered = hasQuery && candidates.length === 0 && index === 0;
        return (
          <P.Item
            key={preset}
            className={isTopFiltered ? "bg-surface-hover" : undefined}
            onClick={() => onSnooze(until)}
          >
            <Clock className="size-3.5 text-muted-foreground" />
            <span className="min-w-0 flex-1">{label}</span>
            <span className="shrink-0 text-caption whitespace-nowrap text-muted-foreground tabular-nums">
              {hint}
            </span>
            {isTopFiltered && <CornerDownLeft className="size-3.5 shrink-0 text-muted-foreground" />}
          </P.Item>
        );
      })}
      <P.Item onClick={() => openSnoozeDialog(onSnooze)}>
        <CalendarDays className="size-3.5 text-muted-foreground" />
        {t(($) => $.snooze.pick_time)}
      </P.Item>
    </>
  );
}
