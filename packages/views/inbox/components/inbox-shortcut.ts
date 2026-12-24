import { getShortcut, shortcutMatchesEvent, type ShortcutActionId } from "@multica/core/shortcuts";
import { isPageShortcutEvent } from "../../common/page-shortcut";

/**
 * Whether a keydown is `action`'s single-key Inbox shortcut and the Inbox's to
 * take: free for a page shortcut (`isPageShortcutEvent`) and not claimed by an
 * open Issue Peek panel.
 */
export function isInboxShortcut(event: KeyboardEvent, action: ShortcutActionId): boolean {
  if (!isPageShortcutEvent(event)) return false;
  if (typeof document !== "undefined") {
    const peek = document.querySelector("[data-issue-peek]");
    if (peek) {
      // An overlay drawer covers the Inbox detail completely.
      if (peek.closest('[data-peek-layout="drawer"]')) return false;
      // When docked side-by-side:
      // - J / K belong to the peek only when it has a sequence to step through;
      //   for an isolated peek, Inbox keeps J / K so keyboard stepping never deadlocks.
      // - Mutating Inbox shortcuts (E archive, U unread) stay blocked while any
      //   peek is open so the reader never acts on the host row by mistake.
      const isStepAction = action === "nextInboxItem" || action === "prevInboxItem";
      if (!isStepAction || peek.hasAttribute("data-issue-peek-nav")) return false;
    }
  }
  return shortcutMatchesEvent(getShortcut(action), event);
}
