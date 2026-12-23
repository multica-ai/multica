"use client";

import type { ReactNode } from "react";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { PopoverTitle } from "@multica/ui/components/ui/popover";
import { ChevronLeft } from "@multica/ui/icons";
import { useT } from "../../i18n";

/** A page behind the project card's first screen. It carries its own name, not its parent's. */
export function PanelPage({ title, aside, onBack, children }: {
  title: string;
  aside?: ReactNode;
  onBack: () => void;
  children: ReactNode;
}) {
  const { t } = useT("projects");
  return (
    <>
      <div className="flex min-h-10 items-center justify-between gap-2 border-b border-surface-border pr-3.5 pl-2">
        <div className="flex min-w-0 items-center gap-1">
          <IconButton
            size="icon-xs"
            className="shrink-0 text-muted-foreground"
            label={t(($) => $.wakeup.back)}
            onClick={onBack}
          >
            <ChevronLeft aria-hidden />
          </IconButton>
          <PopoverTitle className="truncate text-label font-medium text-foreground">{title}</PopoverTitle>
        </div>
        {aside && <span className="shrink-0 text-caption text-muted-foreground tabular-nums">{aside}</span>}
      </div>
      {children}
    </>
  );
}
