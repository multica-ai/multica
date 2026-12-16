import { toast } from "sonner";
import { isInboxShortcut } from "./inbox-shortcut";

/** Long enough to read the toast and reach for its undo. */
export const INBOX_UNDO_TOAST_DURATION = 10_000;

let pending: { id: string | number; undo: () => void; scope?: string } | null = null;
let undoToastGeneration = 0;

/** Monotonic counter incremented whenever any Inbox undo toast is shown. */
export function getInboxUndoGeneration(): number {
  return undoToastGeneration;
}

const clear = (id: string | number) => {
  if (pending?.id !== id) return;
  pending = null;
  document.removeEventListener("keydown", onKeyDown);
};

function onKeyDown(event: KeyboardEvent) {
  if (!isInboxShortcut(event, "undoInboxAction")) return;
  const undo = takeInboxUndo();
  if (!undo) return;
  event.preventDefault();
  undo();
}

/**
 * Confirm an Inbox action with a toast that can undo it, from its button or
 * the undo shortcut (Z) for as long as the toast shows. Only the latest
 * action's toast answers the shortcut.
 */
export function toastInboxUndo(
  message: string,
  { label, undo, description, scope }: { label: string; undo: () => void; description?: string; scope?: string },
) {
  if (pending) clear(pending.id);
  undoToastGeneration += 1;
  const id = toast.success(message, {
    description,
    duration: INBOX_UNDO_TOAST_DURATION,
    action: {
      label,
      onClick: () => {
        clear(id);
        undo();
      },
    },
    onDismiss: () => clear(id),
    onAutoClose: () => clear(id),
  });
  pending = { id, undo, scope };
  document.addEventListener("keydown", onKeyDown);
}

/** Whether an undo toast is showing, so the undo shortcut is its. */
export function hasInboxUndo() {
  return pending !== null;
}

/** Take the showing toast's undo and close the toast. */
export function takeInboxUndo(): (() => void) | null {
  if (!pending) return null;
  const { id, undo } = pending;
  clear(id);
  toast.dismiss(id);
  return undo;
}

/**
 * Dismiss any showing undo toast without running its undo callback. When
 * `scope` is provided, only dismiss if the showing toast matches that scope
 * (e.g. a snooze undo for the same workspace and issue), leaving unrelated
 * undo toasts (such as archiving another issue) intact.
 */
export function dismissInboxUndo(scope?: string) {
  if (!pending) return;
  if (scope !== undefined && pending.scope !== scope) return;
  const { id } = pending;
  clear(id);
  toast.dismiss(id);
}
