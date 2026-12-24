/**
 * Mobile-owned default running-agent reply preference (MUL-11633).
 *
 * Mirrors Web/Desktop's `useCommentComposerStore.runningAgentReply` ("steer" |
 * "after_run") so mobile chat honors the same default-plus-per-message-override
 * model without importing Web-only stores.
 */
import { create } from "zustand";

export type RunningAgentReply = "steer" | "after_run";

const PREF_STORAGE_KEY = "running-agent-reply";

async function loadSecureStore() {
  return import("expo-secure-store");
}

interface MobileRunningAgentReplyState {
  runningAgentReply: RunningAgentReply;
  prefHydrated: boolean;
  hydratePreference: () => void;
  setRunningAgentReply: (value: RunningAgentReply) => void;
}

export const useMobileRunningAgentReplyStore = create<MobileRunningAgentReplyState>((set, get) => ({
  runningAgentReply: "steer",
  prefHydrated: false,
  hydratePreference: () => {
    if (get().prefHydrated) return;
    set({ prefHydrated: true });
    loadSecureStore()
      .then((SecureStore) => SecureStore.getItemAsync(PREF_STORAGE_KEY))
      .then((saved) => {
        if (saved === "after_run" || saved === "steer") {
          set({ runningAgentReply: saved });
        }
      })
      .catch(() => {
        // Non-fatal; keep default "steer".
      });
  },
  setRunningAgentReply: (value) => {
    if (get().runningAgentReply === value && get().prefHydrated) return;
    set({ runningAgentReply: value, prefHydrated: true });
    void loadSecureStore()
      .then((SecureStore) => SecureStore.setItemAsync(PREF_STORAGE_KEY, value))
      .catch(() => {});
  },
}));
