const NON_TYPING_MODIFIER_KEYS = new Set(["Alt", "Control", "Meta", "Shift"]);

/** Quiet pause required after keyboard/input activity before surfacing a card. */
export const QUIET_TYPING_WINDOW_MS = 1500;

/**
 * Modal overlays that occupy the user's attention. Base UI's `Dialog.Popup`,
 * `AlertDialog.Popup`, and `Sheet` do not set `aria-modal="true"`, and callers
 * frequently pass custom `data-slot` names (e.g. `trial-ended`, `compact-nav-sheet`).
 * Match the immutable `data-modal-surface` attribute stamped on `@multica/ui`
 * dialog/alert-dialog/sheet popups, plus their backdrop slots and WAI-ARIA roles.
 */
const MODAL_OVERLAY_SELECTOR = [
  "[role='dialog'][aria-modal='true']",
  "[role='alertdialog']",
  "[data-modal-surface]:not([data-closed])",
  "[data-slot='dialog-overlay']:not([data-closed])",
  "[data-slot='alert-dialog-overlay']:not([data-closed])",
  "[data-slot='sheet-overlay']:not([data-closed])",
].join(", ");

/**
 * Nothing is open or being typed into. A card that appears mid-sentence or
 * over a dialog reads as an interruption, so callers wait for or skip such
 * moments rather than showing anyway.
 */
export function isQuietMoment(): boolean {
  if (document.visibilityState !== "visible") return false;
  if (document.querySelector(MODAL_OVERLAY_SELECTOR)) return false;
  // Wait out bottom-right Sonner toasts (e.g. "Status updated · Undo") so a
  // corner card never slides underneath an active toast's action buttons.
  if (document.querySelector("[data-sonner-toast]")) return false;
  const active = document.activeElement;
  if (
    active instanceof HTMLElement &&
    (active.isContentEditable || active.tagName === "INPUT" || active.tagName === "TEXTAREA")
  ) {
    return false;
  }
  return true;
}

export function isTypingKeyEvent(event: KeyboardEvent): boolean {
  return !NON_TYPING_MODIFIER_KEYS.has(event.key);
}

/**
 * Tracks recent keyboard/input activity on `window` so proactive cards can
 * wait for a genuine typing pause instead of dropping the moment or popping up
 * mid-keystroke.
 */
export function createQuietTypingTracker(onActivity?: () => void): {
  isQuiet: (windowMs?: number) => boolean;
  msUntilQuiet: (windowMs?: number) => number;
  markActivity: () => void;
  dispose: () => void;
} {
  let lastActivityAt = 0;

  const markActivity = () => {
    lastActivityAt = Date.now();
    onActivity?.();
  };

  const handleKeyDown = (event: KeyboardEvent) => {
    if (!isTypingKeyEvent(event)) return;
    markActivity();
  };

  const handleInput = () => {
    markActivity();
  };

  if (typeof window !== "undefined") {
    window.addEventListener("keydown", handleKeyDown, { capture: true, passive: true });
    window.addEventListener("input", handleInput, { capture: true, passive: true });
  }

  const msUntilQuiet = (windowMs: number = QUIET_TYPING_WINDOW_MS): number => {
    if (lastActivityAt === 0) return 0;
    return Math.max(0, windowMs - (Date.now() - lastActivityAt));
  };

  const isQuiet = (windowMs: number = QUIET_TYPING_WINDOW_MS): boolean =>
    isQuietMoment() && msUntilQuiet(windowMs) === 0;

  const dispose = () => {
    if (typeof window !== "undefined") {
      window.removeEventListener("keydown", handleKeyDown, { capture: true });
      window.removeEventListener("input", handleInput, { capture: true });
    }
  };

  return { isQuiet, msUntilQuiet, markActivity, dispose };
}
