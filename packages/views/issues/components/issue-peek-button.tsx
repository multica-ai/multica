"use client";

import { useMemo } from "react";
import { PanelRight } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { createShortcutChord, type ShortcutChord } from "@multica/core/shortcuts";
import { CardControl } from "../../common/card-control";
import { DeferredTooltip } from "../../common/deferred-tooltip";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";
import { useIsIssuePeeked, useIssuePeekActions } from "../surface/peek-context";

/** Shift+Click, the pointer gesture that peeks an issue, with a localized "Click". */
export function useShiftClickChord(): ShortcutChord {
  const { t } = useT("issues");
  const click = t(($) => $.peek.click_key);
  return useMemo(() => createShortcutChord(click, { shift: true }), [click]);
}

/**
 * The visible way into the side peek from a board card or list row, revealed
 * while the pointer is over the item (or focus is inside it). Shift+Click and
 * Space do the same; the tooltip teaches the gesture. Renders nothing outside
 * a peek host.
 *
 * Wrapped in CardControl because it sits inside the item's link and drag
 * source: pressing it must neither navigate nor start a drag.
 */
export function IssuePeekButton({
  issueId,
  className,
}: {
  issueId: string;
  /** Reveal classes keyed to the item's hover group (`group-hover/card:…`). */
  className?: string;
}) {
  const peek = useIssuePeekActions();
  const peeked = useIsIssuePeeked(issueId);
  const { t } = useT("issues");
  const shiftClick = useShiftClickChord();
  if (!peek) return null;
  const label = t(($) => $.peek.open);

  return (
    <CardControl className="flex shrink-0">
      <DeferredTooltip
        content={
          <>
            {label}
            <ShortcutKeycaps shortcut={shiftClick} decorative className="ml-1.5" />
          </>
        }
        trigger={
          <button
            type="button"
            aria-label={label}
            aria-pressed={peeked}
            onClick={() => peek.toggle(issueId)}
            className={cn(
              "inline-flex size-5 items-center justify-center rounded-sm text-muted-foreground outline-none",
              "transition-opacity duration-100 motion-reduce:transition-none",
              "hover:bg-accent hover:text-foreground focus-visible:opacity-100 focus-visible:ring-1 focus-visible:ring-ring",
              "aria-pressed:text-brand",
              // Pointer-only affordance: a touch screen has no hover to reveal
              // it, and taps already open the preferred target.
              "hidden [@media(hover:hover)]:inline-flex [@media(hover:hover)]:opacity-0",
              className,
            )}
          >
            <PanelRight className="size-3.5" />
          </button>
        }
      />
    </CardControl>
  );
}
