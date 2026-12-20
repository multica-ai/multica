import { toast } from "sonner";
import { isInboxShortcut } from "./inbox-shortcut";

/** Long enough to read the toast and reach for its undo. */
export const INBOX_UNDO_TOAST_DURATION = 10_000;

let pending: { id: string | number; undo: () => void; scope?: string } | null = null;
let undoActionSeq = 0;

/**
 * Claim the latest Inbox undo turn at the moment the user initiates an action
 * (`E`, `D`, batch archive, etc.). Passing the returned `turn` to
 * `toastInboxUndo` drops late responses from earlier actions so they never
 * hijack `Z` from a newer user action.
 */
export function beginInboxUndoAction(): number {
  dismissInboxUndo();
  return ++undoActionSeq;
}

/** Whether `turn` is still the latest initiated Inbox undo action. */
export function isLatestInboxUndoAction(turn: number): boolean {
  return turn === undoActionSeq;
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
  {
    label,
    undo,
    description,
    scope,
    turn,
    variant = "success",
  }: {
    label: string;
    undo: () => void;
    description?: string;
    scope?: string;
    /** Turn claimed via `beginInboxUndoAction()` when the action started. */
    turn: number;
    variant?: "success" | "error";
  },
) {
  if (turn !== undoActionSeq) return;
  if (pending) clear(pending.id);
  const show = variant === "error" ? toast.error : toast.success;
  const id = show(message, {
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
  toast.dismiss?.(id);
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
  toast.dismiss?.(id);
}
