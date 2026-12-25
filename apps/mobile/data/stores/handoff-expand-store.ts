/**
 * Mobile-owned handoff fold state and preference store (MUL-11552).
 *
 * Lives in `apps/mobile/data/stores/` so mobile components never import the
 * restricted `@multica/core/issues/stores` barrel while keeping identical
 * per-comment expansion semantics to Web/Desktop.
 */
import { create } from "zustand";

const PREF_STORAGE_KEY = "auto-fold-agent-handoffs";
const EMPTY_SET: ReadonlySet<string> = new Set();

async function loadSecureStore() {
  return import("expo-secure-store");
}

interface MobileHandoffExpandState {
  /** Persisted preference: auto-fold intermediate agent-to-agent handoffs (default true). */
  autoFoldAgentHandoffs: boolean;
  /** Whether the persisted preference has been hydrated from SecureStore. */
  prefHydrated: boolean;
  /** Per-issue session-only set of explicitly expanded handoff comment IDs. */
  expandedByIssue: Record<string, ReadonlySet<string>>;
  hydratePreference: () => void;
  setAutoFoldAgentHandoffs: (enabled: boolean) => void;
  setExpanded: (issueId: string, commentIds: readonly string[], expand: boolean) => void;
  expandAll: (issueId: string, commentIds: readonly string[]) => void;
  collapseAll: (issueId: string) => void;
}

export const useMobileHandoffExpandStore = create<MobileHandoffExpandState>((set, get) => ({
  autoFoldAgentHandoffs: true,
  prefHydrated: false,
  expandedByIssue: {},
  hydratePreference: () => {
    if (get().prefHydrated) return;
    set({ prefHydrated: true });
    loadSecureStore()
      .then((SecureStore) => SecureStore.getItemAsync(PREF_STORAGE_KEY))
      .then((saved) => {
        if (saved === "false") {
          set({ autoFoldAgentHandoffs: false });
        } else if (saved === "true") {
          set({ autoFoldAgentHandoffs: true });
        }
      })
      .catch(() => {
        // Non-fatal; keep default true.
      });
  },
  setAutoFoldAgentHandoffs: (enabled) => {
    if (get().autoFoldAgentHandoffs === enabled && get().prefHydrated) return;
    set({ autoFoldAgentHandoffs: enabled, prefHydrated: true });
    void loadSecureStore()
      .then((SecureStore) =>
        SecureStore.setItemAsync(PREF_STORAGE_KEY, enabled ? "true" : "false"),
      )
      .catch(() => {});
  },
  setExpanded: (issueId, commentIds, expand) => {
    if (commentIds.length === 0) return;
    set((state) => {
      const current = state.expandedByIssue[issueId] ?? EMPTY_SET;
      const changed = commentIds.some((cid) => current.has(cid) !== expand);
      if (!changed) return state;
      const next = new Set(current);
      for (const cid of commentIds) {
        if (expand) next.add(cid);
        else next.delete(cid);
      }
      if (next.size === 0) {
        if (!(issueId in state.expandedByIssue)) return state;
        const { [issueId]: _removed, ...rest } = state.expandedByIssue;
        void _removed;
        return { expandedByIssue: rest };
      }
      return {
        expandedByIssue: {
          ...state.expandedByIssue,
          [issueId]: next,
        },
      };
    });
  },
  expandAll: (issueId, commentIds) => {
    get().setExpanded(issueId, commentIds, true);
  },
  collapseAll: (issueId) =>
    set((state) => {
      if (!(issueId in state.expandedByIssue)) return state;
      const { [issueId]: _removed, ...rest } = state.expandedByIssue;
      void _removed;
      return { expandedByIssue: rest };
    }),
}));

export function selectMobileExpandedHandoffs(issueId: string) {
  return (state: MobileHandoffExpandState): ReadonlySet<string> =>
    state.expandedByIssue[issueId] ?? EMPTY_SET;
}
