"use client";

import {
  useEffect,
  useState,
  type Dispatch,
  type SetStateAction,
} from "react";
import {
  applyDraftRuntimeChange,
  fromStoredAgentDraft,
  manualDraftOwner,
  setManualDraftEntry,
  toStoredAgentDraft,
  useManualAgentDraftStore,
  type AgentDraft,
  type StoredAgentDraft,
} from "@multica/core/agents";

/**
 * Keeps the manual creation form across navigation (#6287).
 *
 * The reported bug is a tab switch: the desktop shell mounts only the active
 * tab, so coming back is a remount and everything typed was gone. A route
 * change and a reload lose it the same way, so the fix has to be persistence,
 * not a guard on one exit.
 *
 * Two orderings matter here, and both were bugs before they were rules:
 *
 *   - Restore runs before save is armed. A write fired while the form still
 *     held its empty initial state would overwrite the stored draft with
 *     nothing — turning "come back to my form" into "lose my form".
 *   - Writes are scoped to this flow's own slot. Opening a blank form must not
 *     erase a half-finished copy of some agent, and vice versa; the store keys
 *     drafts by owner precisely so one flow cannot answer for another.
 */
export function useManualDraftSync(options: {
  duplicateId: string | null;
  draft: AgentDraft;
  setDraft: Dispatch<SetStateAction<AgentDraft>>;
  /** False until a duplicate has finished seeding; saving before then would
   *  persist the empty form the seed is about to replace. */
  ready: boolean;
  /** False while an initial preference seed is resolving so an untouched or
   *  partially seeded form is not written over storage prematurely. */
  saveReady?: boolean;
  /** Serialized auto-seeded baseline; drafts still matching it are not saved. */
  baselineDraft?: StoredAgentDraft | null;
  /** The runtime chosen in step 1. It outranks the stored draft's, whose
   *  per-runtime fields are dropped when the two differ. */
  runtimeId?: string | null;
}): { restored: boolean; restoredFromStorage: boolean } {
  const {
    duplicateId,
    draft,
    setDraft,
    ready,
    saveReady = true,
    baselineDraft,
    runtimeId,
  } = options;
  const owner = manualDraftOwner(duplicateId);

  const setStored = useManualAgentDraftStore((state) => state.setDraft);
  const [restored, setRestored] = useState(false);
  const [restoredFromStorage, setRestoredFromStorage] = useState(false);

  useEffect(() => {
    if (restored || !ready) return;
    // On a cold load setCurrentWorkspace queues rehydration during render.
    // A passive effect can still run first and save the empty form over it.
    let cancelled = false;
    queueMicrotask(() => {
      if (cancelled) return;
      const persisted = useManualAgentDraftStore.getState().draft.byOwner[owner];
      if (persisted) {
        const stored = fromStoredAgentDraft(persisted.draft, persisted.runtimeId);
        setRestoredFromStorage(true);
        setDraft(
          runtimeId && runtimeId !== stored.runtimeId
            ? applyDraftRuntimeChange(stored, runtimeId)
            : stored,
        );
      }
      setRestored(true);
    });
    return () => {
      cancelled = true;
    };
  }, [owner, ready, restored, runtimeId, setDraft]);

  useEffect(() => {
    if (!restored || !saveReady) return;
    const current = useManualAgentDraftStore.getState().draft;
    setStored(
      setManualDraftEntry(
        current,
        owner,
        {
          runtimeId: draft.runtimeId,
          draft: toStoredAgentDraft(draft, null),
        },
        baselineDraft,
      ),
    );
  }, [baselineDraft, draft, owner, restored, saveReady, setStored]);

  return { restored, restoredFromStorage };
}

/** Drops this flow's slot once its agent exists, leaving other flows alone. */
export function clearManualDraftForOwner(duplicateId: string | null): void {
  const store = useManualAgentDraftStore.getState();
  store.setDraft(
    setManualDraftEntry(store.draft, manualDraftOwner(duplicateId), null),
  );
}
