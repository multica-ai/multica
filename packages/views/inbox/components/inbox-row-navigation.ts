"use client";

import { useCallback, type KeyboardEvent, type MouseEvent } from "react";
import { isEditableShortcutTarget } from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { handleRowActivationKey } from "../../common/row-actions-menu";
import { resolveClickIntent, useOptionalNavigation } from "../../navigation";

/**
 * How a row that stands for an issue opens it: a plain click or Enter selects
 * it in the list, a modified or middle click opens the issue in a tab and
 * leaves the selection alone. Spread on a `role="button"` row.
 */
export function useIssueRowActivation(issueHref: string | null, onSelect: () => void) {
  const navigation = useOptionalNavigation();
  const openInTab = useCallback(
    (href: string, intent: ReturnType<typeof resolveClickIntent>) => {
      if (!navigation) return;
      if (navigation.openInNewTab) {
        if (intent === "foreground-tab") {
          navigation.openInNewTab(href, undefined, { activate: true });
        } else {
          navigation.openInNewTab(href);
        }
        return;
      }
      window.open(navigation.getShareableUrl(href), "_blank", "noopener,noreferrer");
    },
    [navigation],
  );
  return {
    onClick: (event: MouseEvent) => {
      if (issueHref && navigation) {
        const intent = resolveClickIntent(event);
        if (intent !== "push") {
          openInTab(issueHref, intent);
          return;
        }
      }
      onSelect();
    },
    onAuxClick: (event: MouseEvent) => {
      if (event.defaultPrevented || event.button !== 1 || !issueHref || !navigation) return;
      event.preventDefault();
      openInTab(issueHref, "background-tab");
    },
    onKeyDown: (event: KeyboardEvent<HTMLElement>) => handleRowActivationKey(event, onSelect),
  };
}

/**
 * Up and Down move the selection instead of scrolling the list, what every
 * mail-style list does (MUL-5622). Bind it to the list's container rather than
 * the document so it only acts while focus is inside the list: pressing Down
 * while reading the issue must not swap the row out from under the reader.
 */
export function handleListArrowKey(
  event: KeyboardEvent<HTMLElement>,
  {
    keys,
    selectedKey,
    focusList,
    onStep,
  }: {
    /** The rows in the order they are shown. */
    keys: readonly string[];
    selectedKey: string;
    focusList: () => void;
    onStep: (index: number) => void;
  },
) {
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
  // A menu, editor, or text field that already acted on the arrow key owns
  // it; so does an IME candidate list mid-composition.
  if (event.defaultPrevented || isImeComposing(event)) return;
  if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
  if (isEditableShortcutTarget(event.target)) return;
  if (keys.length === 0) return;

  // Claim the key even at the ends of the list: falling through to the
  // native scroll there would move the viewport away from the selected row.
  event.preventDefault();
  focusList();

  const current = keys.indexOf(selectedKey);
  const step = event.key === "ArrowDown" ? 1 : -1;
  // Nothing selected yet: Down enters the list at the top, Up at the bottom.
  const next =
    current < 0
      ? step === 1
        ? 0
        : keys.length - 1
      : Math.min(Math.max(current + step, 0), keys.length - 1);
  if (next !== current) onStep(next);
}

/** Scrolls `scroller` just enough to show `row`, and none of its ancestors. */
export function scrollRowIntoView(
  scroller: HTMLElement | null,
  row: HTMLElement | null | undefined,
  bottomInset = 0,
) {
  if (!scroller || !row) return;
  const scrollerRect = scroller.getBoundingClientRect();
  const rowRect = row.getBoundingClientRect();
  if (scrollerRect.height <= 0 || rowRect.height <= 0) return;
  if (rowRect.top < scrollerRect.top) {
    scroller.scrollTop += rowRect.top - scrollerRect.top;
  } else if (rowRect.bottom > scrollerRect.bottom - bottomInset) {
    scroller.scrollTop += rowRect.bottom - scrollerRect.bottom + bottomInset;
  }
}
