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
  const { options, typed } = useSnoozeChoices(query);
  const invalid = !!query.trim() && !typed;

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
          if (event.key === "Enter" && typed && typed.until.getTime() > Date.now()) {
            event.preventDefault();
            onSnooze(typed.until);
            onClose();
          }
        }}
      />
      <P.Separator />
      {typed && (
        <P.Item aria-live="polite" className="bg-surface-hover" onClick={() => onSnooze(typed.until)}>
          <Clock className="size-3.5" />
          {typed.label}
          <CornerDownLeft className="ml-auto size-3.5 text-muted-foreground" />
        </P.Item>
      )}
      {invalid && (
        <p role="status" className="px-2 py-1.5 text-caption text-muted-foreground">
          {t(($) => $.snooze.input_invalid)}
        </p>
      )}
      {(onCancel || onUnsnooze) && (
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
      {options.map(({ preset, label, hint, until }) => (
        <P.Item key={preset} onClick={() => onSnooze(until)}>
          <Clock className="size-3.5 text-muted-foreground" />
          <span className="min-w-0 flex-1">{label}</span>
          <span className="shrink-0 text-caption whitespace-nowrap text-muted-foreground tabular-nums">
            {hint}
          </span>
        </P.Item>
      ))}
      <P.Item onClick={() => openSnoozeDialog(onSnooze)}>
        <CalendarDays className="size-3.5 text-muted-foreground" />
        {t(($) => $.snooze.pick_time)}
      </P.Item>
    </>
  );
}
