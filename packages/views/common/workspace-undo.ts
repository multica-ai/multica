import { toast } from "sonner";
import { useModalStore } from "@multica/core/modals";
import {
  createShortcutChord,
  getShortcut,
  isEditableShortcutTarget,
  isPortalLayerShortcutTarget,
  isShortcutRecorderTarget,
  shortcutMatchesEvent,
} from "@multica/core/shortcuts";
import {
  WORKSPACE_UNDO_DEFAULT_TTL_MS,
  workspaceUndoStack,
  type WorkspaceUndoEntryInput,
} from "@multica/core/undo";
import { isImeComposing } from "@multica/core/utils";
import { hasInboxUndo, takeInboxUndo } from "../inbox/components/inbox-undo-toast";

export const WORKSPACE_UNDO_TOAST_DURATION = WORKSPACE_UNDO_DEFAULT_TTL_MS;

const PRIMARY_UNDO_CHORD = createShortcutChord("Z", { primary: true });

const toastIdByEntryId = new Map<string, string | number>();

// Dismiss the Sonner toast whenever an entry is popped by keyboard shortcut,
// cleared on workspace change, or pruned from the headless stack.
workspaceUndoStack.subscribeEvents((event) => {
  if (event.type !== "removed") return;
  const toastId = toastIdByEntryId.get(event.id);
  if (toastId === undefined) return;
  toastIdByEntryId.delete(event.id);
  if (event.reason === "undo" || event.reason === "cleared") {
    toast.dismiss(toastId);
  }
});

/**
 * Push a reversible workspace action onto the shared undo stack and show an
 * 8-second Sonner toast with an Undo action button.
 */
export function pushWorkspaceUndo(input: WorkspaceUndoEntryInput): string {
  const entry = workspaceUndoStack.push({
    ...input,
    durationMs: input.durationMs ?? WORKSPACE_UNDO_TOAST_DURATION,
  });

  const toastId = toast.success(entry.message, {
    description: entry.description,
    duration: entry.durationMs,
    action: {
      label: entry.undoLabel,
      onClick: () => {
        toastIdByEntryId.delete(entry.id);
        void workspaceUndoStack.undoById(entry.id);
      },
    },
    onDismiss: () => {
      toastIdByEntryId.delete(entry.id);
      workspaceUndoStack.remove(entry.id, "dismiss");
    },
    onAutoClose: () => {
      toastIdByEntryId.delete(entry.id);
      workspaceUndoStack.remove(entry.id, "expired");
    },
  });
  toastIdByEntryId.set(entry.id, toastId);
  return entry.id;
}

/**
 * Handle non-editable `Cmd+Z` / `Ctrl+Z` and plain `Z` globally without
 * interfering with native text editing, open modals/menus, or Inbox undo.
 */
export function handleWorkspaceUndoKeyDown(
  event: KeyboardEvent,
  workspaceId: string | null | undefined,
): boolean {
  if (event.defaultPrevented || event.repeat || isImeComposing(event)) {
    return false;
  }
  if (
    isShortcutRecorderTarget(event.target) ||
    isEditableShortcutTarget(event.target) ||
    isPortalLayerShortcutTarget(event.target) ||
    useModalStore.getState().modal
  ) {
    return false;
  }

  const isPrimaryUndo = shortcutMatchesEvent(PRIMARY_UNDO_CHORD, event);
  const isPlainUndo = shortcutMatchesEvent(getShortcut("undoInboxAction"), event);
  if (!isPrimaryUndo && !isPlainUndo) return false;

  // Coordinate with the existing Inbox undo toast:
  // - On plain `Z`, yield so `inbox-undo-toast.ts` handles its own shortcut.
  // - On `Cmd+Z` / `Ctrl+Z`, take the active Inbox undo too so both chords work.
  if (hasInboxUndo()) {
    if (isPlainUndo) return false;
    const inboxUndo = takeInboxUndo();
    if (!inboxUndo) return false;
    event.preventDefault();
    inboxUndo();
    return true;
  }

  if (!workspaceId || !workspaceUndoStack.hasUndo(workspaceId)) {
    return false;
  }

  event.preventDefault();
  void workspaceUndoStack.undoLatest(workspaceId);
  return true;
}
