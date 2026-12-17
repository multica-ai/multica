"use client";

import { ArrowLeftRight } from "@multica/ui/icons";
import { CONTENT_WIDTHS, useAppearanceStore, type ContentWidth } from "@multica/core/appearance";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { ActionShortcutKeycaps } from "./shortcut-keycaps";

/**
 * Compact 3-state page width switcher for reading surfaces' `⋯` menus
 * (Issues and Docs). Writes directly to the device-wide Appearance preference
 * so changes stay synced across Issues, Docs, Chat, and object pages without
 * adding permanent icons to the page header.
 */
export function PageWidthMenuControl() {
  const { t } = useT("settings");
  const contentWidth = useAppearanceStore((s) => s.contentWidth);
  const set = useAppearanceStore((s) => s.set);
  const label = t(($) => $.appearance.content_width.title);

  return (
    <div
      className="px-2 py-1.5"
      data-testid="page-width-menu-control"
      onClick={(event) => event.stopPropagation()}
      onPointerDown={(event) => event.stopPropagation()}
    >
      <div className="mb-1.5 flex items-center justify-between gap-2 text-caption">
        <span className="flex items-center gap-1.5 font-medium text-foreground">
          <ArrowLeftRight aria-hidden="true" className="size-3.5 text-muted-foreground" />
          {label}
        </span>
        <ActionShortcutKeycaps action="cyclePageWidth" />
      </div>
      <div
        role="group"
        aria-label={label}
        className="grid w-full grid-cols-3 items-center gap-0.5 rounded-md bg-muted p-0.5"
      >
        {CONTENT_WIDTHS.map((id: ContentWidth) => {
          const active = contentWidth === id;
          return (
            <button
              key={id}
              type="button"
              tabIndex={-1}
              aria-pressed={active}
              data-testid={`page-width-option-${id}`}
              onClick={() => set({ contentWidth: id })}
              className={cn(
                "cursor-pointer rounded-sm px-2 py-1 text-center text-caption font-medium whitespace-nowrap transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                active
                  ? "bg-surface-raised text-foreground shadow-surface"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {t(($) => $.appearance.content_width[id])}
            </button>
          );
        })}
      </div>
    </div>
  );
}
