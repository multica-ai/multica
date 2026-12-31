"use client";

import type { ReactNode } from "react";
import { createShortcutChord } from "@multica/core/shortcuts";
import { Kbd } from "@multica/ui/components/ui/kbd";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { useT } from "../i18n";

const UP = createShortcutChord("Up");
const DOWN = createShortcutChord("Down");
const ENTER = createShortcutChord("Enter");
const OPEN_IN_TAB = createShortcutChord("Enter", { primary: true });
const BACKSPACE = createShortcutChord("Backspace");

function Hint({ keys, children }: { keys: ReactNode; children: ReactNode }) {
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap">
      {keys}
      <span>{children}</span>
    </span>
  );
}

function PrefixHint({ prefix, children }: { prefix: string; children: ReactNode }) {
  return (
    <Hint
      keys={
        <Kbd aria-hidden="true" compact>
          {prefix}
        </Kbd>
      }
    >
      {children}
    </Hint>
  );
}

/**
 * Always-visible key hints. The left side says what the keys do right now;
 * the right side teaches the scope prefixes (or how to go back).
 */
export function PaletteFooter({ mode }: { mode: "root" | "page" }) {
  const { t } = useT("search");
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1.5 border-t border-border/80 bg-surface-hover/50 px-4 py-2 text-caption text-muted-foreground">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Hint
          keys={
            <span className="inline-flex gap-0.5">
              <ShortcutKeycaps shortcut={UP} decorative />
              <ShortcutKeycaps shortcut={DOWN} decorative />
            </span>
          }
        >
          {t(($) => $.footer.navigate)}
        </Hint>
        <Hint keys={<ShortcutKeycaps shortcut={ENTER} decorative />}>{t(($) => $.footer.select)}</Hint>
        {mode === "root" && (
          <Hint keys={<ShortcutKeycaps shortcut={OPEN_IN_TAB} decorative />}>
            {t(($) => $.footer.open_in_new_tab)}
          </Hint>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        {mode === "page" ? (
          <Hint keys={<ShortcutKeycaps shortcut={BACKSPACE} decorative />}>{t(($) => $.footer.back)}</Hint>
        ) : (
          <>
            <PrefixHint prefix=">">{t(($) => $.footer.prefix_commands)}</PrefixHint>
            <PrefixHint prefix="#">{t(($) => $.footer.prefix_issues)}</PrefixHint>
            <PrefixHint prefix="@">{t(($) => $.footer.prefix_people)}</PrefixHint>
          </>
        )}
      </div>
    </div>
  );
}
