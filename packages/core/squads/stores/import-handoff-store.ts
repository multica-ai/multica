import { create } from "zustand";

export interface PendingSquadImport {
  targetSlug: string;
  file: File;
  squadName: string;
  sourceWorkspaceName: string;
}

interface SquadImportHandoffState {
  pending: PendingSquadImport | null;
  setPending: (handoff: PendingSquadImport | null) => void;
  takeForWorkspace: (slug: string) => PendingSquadImport | null;
}

/**
 * Ephemeral in-memory handoff for cross-workspace squad copy ("Copy to
 * workspace" in ExportSquadModal -> auto-opens ImportSquadModal in the target
 * workspace). Deliberately not persisted to localStorage.
 */
export const useSquadImportHandoffStore = create<SquadImportHandoffState>((set, get) => ({
  pending: null,
  setPending: (pending) => set({ pending }),
  takeForWorkspace: (slug) => {
    const cur = get().pending;
    if (!cur || cur.targetSlug !== slug) return null;
    set({ pending: null });
    return cur;
  },
}));
