"use client";

import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Sparkles } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Kbd, KbdGlyph } from "@multica/ui/components/ui/kbd";
import { Popover, PopoverContent } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useIssueOpeningStore, type PeekHint } from "@multica/core/issues/stores/issue-opening-store";
import { useT } from "../../i18n";

const KEYCAP_ON_DARK = "border-white/14 bg-white/10 text-tooltip-foreground/90 shadow-none";

/** Splits `text` on `[[name]]` markers and puts the matching node in each. */
function withKeycaps(text: string, keycaps: Record<string, ReactNode>): ReactNode {
  return text.split(/\[\[(\w+)\]\]/).map((part, index) =>
    index % 2 === 1 ? <Fragment key={index}>{keycaps[part] ?? part}</Fragment> : part,
  );
}

/**
 * The body of a one-time peek hint: a dark callout that names the gesture.
 * Hints read like a tooltip that stayed, so they take the tooltip's surface
 * in both themes.
 */
function PeekHintBody({ hint, onDismiss }: { hint: PeekHint; onDismiss: () => void }) {
  const { t } = useT("issues");
  const keycaps = {
    shift: (
      <Kbd compact className={cn("mx-0.5 align-[-0.15em]", KEYCAP_ON_DARK)}>
        <KbdGlyph name="shift" />
      </Kbd>
    ),
    space: <Kbd className={cn("mx-0.5 align-[-0.15em]", KEYCAP_ON_DARK)}>{t(($) => $.peek.space_key)}</Kbd>,
  };
  const title = hint === "mention" ? t(($) => $.peek.hint.mention_title) : t(($) => $.peek.hint.card_title);
  // The copy marks where keycaps go as [[shift]] and [[space]].
  const body = hint === "mention" ? t(($) => $.peek.hint.mention_body) : t(($) => $.peek.hint.card_body);

  return (
    <>
      <p className="flex items-center gap-1.5 text-label font-medium">
        <Sparkles className="size-3.5 shrink-0 text-warning" aria-hidden="true" />
        {title}
      </p>
      <p className="mt-1 text-caption text-tooltip-foreground/80">{withKeycaps(body, keycaps)}</p>
      <div className="mt-2.5 flex items-center justify-between gap-3">
        <span className="text-caption text-tooltip-foreground/55">{t(($) => $.peek.hint.once)}</span>
        <Button
          size="xs"
          onClick={onDismiss}
          className="bg-tooltip-foreground text-(--hint-fill) hover:bg-tooltip-foreground/90"
        >
          {t(($) => $.peek.hint.dismiss)}
        </Button>
      </div>
    </>
  );
}

const HINT_SURFACE =
  "dark relative w-68 rounded-lg bg-(--hint-fill) p-3 text-tooltip-foreground shadow-(--hint-elevation)";
/** The small point on the hint's edge that marks what it is about. */
const HINT_ARROW = "absolute size-2.5 rotate-45 rounded-xs bg-(--hint-fill)";
// Read outside `dark`, so the fill follows the page's theme like a tooltip does.
const HINT_FILL = "[--hint-fill:var(--tooltip)] [--hint-elevation:var(--tooltip-shadow)]";

/**
 * Whether `hint` should show for a surface mounting now. Read once: the hint
 * marks itself seen as it appears and must stay up for this showing.
 */
function useHintOnce(hint: PeekHint, enabled: boolean) {
  const seen = useIssueOpeningStore((state) => state.seenPeekHints.includes(hint));
  const [showing, setShowing] = useState(() => enabled && !seen);
  useEffect(() => {
    if (showing) useIssueOpeningStore.getState().markPeekHintSeen(hint);
  }, [hint, showing]);
  return [showing, () => setShowing(false)] as const;
}

/**
 * The mention hint, beside an issue mention's hover card the first time the
 * card offers Preview. It lives inside the card's popup, so pointing at it
 * keeps the card open; it sits beside the card's bottom edge, where Preview
 * is, on whichever side has room.
 */
export function MentionPeekHint() {
  const [showing, dismiss] = useHintOnce("mention", true);
  const ref = useRef<HTMLDivElement>(null);
  const [side, setSide] = useState<"right" | "left">("right");

  useLayoutEffect(() => {
    const el = ref.current;
    const card = el?.parentElement;
    if (!el || !card) return;
    const rect = card.getBoundingClientRect();
    if (rect.right + el.offsetWidth + 16 > window.innerWidth && rect.left > el.offsetWidth + 16) setSide("left");
  }, [showing]);

  if (!showing) return null;
  return (
    <div
      ref={ref}
      role="note"
      data-peek-hint="mention"
      className={cn(
        "absolute bottom-0 z-10",
        side === "right" ? "left-[calc(100%+0.625rem)]" : "right-[calc(100%+0.625rem)]",
        HINT_FILL,
      )}
    >
      <div className={HINT_SURFACE}>
        {/* Level with the card's last line, where Preview is. */}
        <span aria-hidden="true" className={cn(HINT_ARROW, "bottom-3", side === "right" ? "-left-1" : "-right-1")} />
        <PeekHintBody hint="mention" onDismiss={dismiss} />
      </div>
    </div>
  );
}

const CARD_HINT_DWELL_MS = 900;
/** Room the hint needs beside its anchor, with its offset. */
const HINT_ROOM = 300;

/**
 * The card hint, beside a board card or list row the first time the pointer
 * rests on one inside a peek host. The host reports what the pointer is over;
 * a rest of `CARD_HINT_DWELL_MS` on the same item shows the hint beside it, or
 * beside the part the item marks with `data-peek-hint-anchor` (a list row's
 * title, short of the row's full width). Touch screens never see it: they
 * have no hover to dwell with.
 */
export function useCardPeekHint(peekOpen: boolean) {
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearTimer = () => {
    if (timerRef.current) clearTimeout(timerRef.current);
    timerRef.current = null;
  };
  useEffect(() => clearTimer, []);
  useEffect(() => {
    if (peekOpen) setAnchor(null);
  }, [peekOpen]);

  // The item under the pointer now; a dwell counts only if it is still there.
  const hoveredRef = useRef<HTMLElement | null>(null);
  const onTargetHover = useCallback(
    (target: HTMLElement | null, pointer: { buttons: number; pointerType: string }) => {
      if (target === hoveredRef.current && timerRef.current) return;
      hoveredRef.current = target;
      clearTimer();
      const seen = () => useIssueOpeningStore.getState().seenPeekHints.includes("card");
      if (!target || anchor || peekOpen || seen()) return;
      // A press in progress is a drag, not a rest.
      if (pointer.buttons !== 0 || pointer.pointerType !== "mouse") return;
      timerRef.current = setTimeout(() => {
        timerRef.current = null;
        if (hoveredRef.current !== target || !target.isConnected || seen()) return;
        setAnchor(target.querySelector<HTMLElement>("[data-peek-hint-anchor]") ?? target);
        useIssueOpeningStore.getState().markPeekHintSeen("card");
      }, CARD_HINT_DWELL_MS);
    },
    [anchor, peekOpen],
  );

  // Beside the anchor, or under it where the view ends too close on the right
  // (a board's last column). Flipping to the left would cover the next column.
  const below = anchor ? anchor.getBoundingClientRect().right + HINT_ROOM > window.innerWidth : false;
  const node = anchor ? (
    <Popover open onOpenChange={(open) => !open && setAnchor(null)}>
      <PopoverContent
        anchor={anchor}
        side={below ? "bottom" : "right"}
        align="start"
        sideOffset={10}
        initialFocus={false}
        finalFocus={false}
        data-peek-hint="card"
        className={cn("w-auto gap-0 bg-transparent p-0 shadow-none ring-0", HINT_FILL)}
      >
        <div className={HINT_SURFACE}>
          <span
            aria-hidden="true"
            className={cn(HINT_ARROW, below ? "-top-1 left-4" : "-left-1 top-3")}
          />
          <PeekHintBody hint="card" onDismiss={() => setAnchor(null)} />
        </div>
      </PopoverContent>
    </Popover>
  ) : null;

  return { onTargetHover, node };
}
