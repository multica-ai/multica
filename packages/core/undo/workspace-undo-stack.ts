import { createStore, type StoreApi } from "zustand/vanilla";
import { useStore } from "zustand";

/** Default toast & keyboard undo window (8 seconds). */
export const WORKSPACE_UNDO_DEFAULT_TTL_MS = 8_000;

/** Cap the in-memory stack to keep repeated bulk triage bounded. */
export const WORKSPACE_UNDO_MAX_ENTRIES = 20;

export interface WorkspaceUndoEntryInput {
  /** Workspace the reversible action belongs to. */
  workspaceId: string;
  /** Translated confirmation message shown in the toast. */
  message: string;
  /** Optional translated secondary line shown in the toast. */
  description?: string;
  /** Translated label for the Undo toast action button. */
  undoLabel: string;
  /** Optional domain tag (e.g. "issue") for inspection or telemetry. */
  scope?: string;
  /** How long the entry stays undoable in ms. Defaults to 8_000. */
  durationMs?: number;
  /**
   * Executes the inverse operation. Must be safe to invoke after the component
   * that triggered the original write has unmounted.
   */
  undo: () => Promise<void> | void;
  /** Optional error handler when `undo()` throws or rejects. */
  onError?: (error: unknown) => void;
}

export interface WorkspaceUndoEntry extends WorkspaceUndoEntryInput {
  id: string;
  durationMs: number;
  createdAt: number;
  expiresAt: number;
}

export interface WorkspaceUndoState {
  /** Ordered oldest -> newest; top of stack is the last element. */
  entries: WorkspaceUndoEntry[];
}

export type WorkspaceUndoListener = (event:
  | { type: "pushed"; entry: WorkspaceUndoEntry }
  | { type: "removed"; id: string; reason: "undo" | "dismiss" | "expired" | "cleared" }
) => void;

export interface WorkspaceUndoStack {
  store: StoreApi<WorkspaceUndoState>;
  push: (input: WorkspaceUndoEntryInput, now?: number) => WorkspaceUndoEntry;
  remove: (id: string, reason?: "dismiss" | "expired") => boolean;
  peek: (workspaceId?: string, now?: number) => WorkspaceUndoEntry | null;
  hasUndo: (workspaceId?: string, now?: number) => boolean;
  undoById: (id: string) => Promise<boolean>;
  undoLatest: (workspaceId?: string, now?: number) => Promise<boolean>;
  clear: (workspaceId?: string) => void;
  subscribeEvents: (listener: WorkspaceUndoListener) => () => void;
}

let entrySeq = 0;

/**
 * Headless, workspace-scoped LIFO undo stack for reversible product writes.
 *
 * Lives in `packages/core` so it has zero UI dependencies; views subscribe to
 * lifecycle events to display/dismiss Sonner undo toasts and bind non-editable
 * `Cmd+Z` / `Z` keyboard shortcuts.
 */
export function createWorkspaceUndoStack(): WorkspaceUndoStack {
  const store = createStore<WorkspaceUndoState>(() => ({ entries: [] }));
  const listeners = new Set<WorkspaceUndoListener>();
  const emit = (event: Parameters<WorkspaceUndoListener>[0]) => {
    for (const listener of listeners) listener(event);
  };

  const pruneExpired = (now: number): WorkspaceUndoEntry[] => {
    const current = store.getState().entries;
    const expired: WorkspaceUndoEntry[] = [];
    const alive: WorkspaceUndoEntry[] = [];
    for (const entry of current) {
      if (entry.expiresAt <= now) expired.push(entry);
      else alive.push(entry);
    }
    if (expired.length > 0) {
      store.setState({ entries: alive });
      for (const entry of expired) {
        emit({ type: "removed", id: entry.id, reason: "expired" });
      }
    }
    return alive;
  };

  const runEntry = async (entry: WorkspaceUndoEntry): Promise<boolean> => {
    try {
      await entry.undo();
      return true;
    } catch (error) {
      entry.onError?.(error);
      return false;
    }
  };

  return {
    store,

    push(input, now = Date.now()) {
      const alive = pruneExpired(now);
      const durationMs = input.durationMs ?? WORKSPACE_UNDO_DEFAULT_TTL_MS;
      const entry: WorkspaceUndoEntry = {
        ...input,
        id: `ws-undo-${++entrySeq}`,
        durationMs,
        createdAt: now,
        expiresAt: now + durationMs,
      };
      const overflowCount = Math.max(0, alive.length + 1 - WORKSPACE_UNDO_MAX_ENTRIES);
      const dropped = overflowCount > 0 ? alive.slice(0, overflowCount) : [];
      const next = [...alive.slice(overflowCount), entry];
      store.setState({ entries: next });
      for (const old of dropped) {
        emit({ type: "removed", id: old.id, reason: "expired" });
      }
      emit({ type: "pushed", entry });
      return entry;
    },

    remove(id, reason = "dismiss") {
      const current = store.getState().entries;
      const next = current.filter((entry) => entry.id !== id);
      if (next.length === current.length) return false;
      store.setState({ entries: next });
      emit({ type: "removed", id, reason });
      return true;
    },

    peek(workspaceId, now = Date.now()) {
      const alive = pruneExpired(now);
      for (let i = alive.length - 1; i >= 0; i--) {
        const entry = alive[i]!;
        if (!workspaceId || entry.workspaceId === workspaceId) return entry;
      }
      return null;
    },

    hasUndo(workspaceId, now = Date.now()) {
      return this.peek(workspaceId, now) !== null;
    },

    async undoById(id) {
      const current = store.getState().entries;
      const entry = current.find((candidate) => candidate.id === id);
      if (!entry) return false;
      // Pop atomically before awaiting `undo()` so rapid presses or double
      // clicks on the toast action never invoke the same inverse twice.
      store.setState({ entries: current.filter((candidate) => candidate.id !== id) });
      emit({ type: "removed", id, reason: "undo" });
      return runEntry(entry);
    },

    async undoLatest(workspaceId, now = Date.now()) {
      const target = this.peek(workspaceId, now);
      if (!target) return false;
      return this.undoById(target.id);
    },

    clear(workspaceId) {
      const current = store.getState().entries;
      if (current.length === 0) return;
      if (!workspaceId) {
        store.setState({ entries: [] });
        for (const entry of current) {
          emit({ type: "removed", id: entry.id, reason: "cleared" });
        }
        return;
      }
      const removed: WorkspaceUndoEntry[] = [];
      const kept: WorkspaceUndoEntry[] = [];
      for (const entry of current) {
        if (entry.workspaceId === workspaceId) removed.push(entry);
        else kept.push(entry);
      }
      if (removed.length === 0) return;
      store.setState({ entries: kept });
      for (const entry of removed) {
        emit({ type: "removed", id: entry.id, reason: "cleared" });
      }
    },

    subscribeEvents(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

/** Shared singleton stack used across the workspace shell. */
export const workspaceUndoStack = createWorkspaceUndoStack();

export function useWorkspaceUndoEntries(): WorkspaceUndoEntry[] {
  return useStore(workspaceUndoStack.store, (state) => state.entries);
}
