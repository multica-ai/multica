"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";
import {
  createWorkspaceAwareStorage,
  registerForWorkspaceRehydration,
} from "../platform/workspace-storage";

interface ChatOrderState {
  /** Manual chat order, first-to-last. Missing ids keep activity order. */
  order: string[];
  setOrder: (order: string[]) => void;
}

export const useChatOrderStore = create<ChatOrderState>()(
  persist(
    (set) => ({
      order: [],
      setOrder: (order) => set({ order }),
    }),
    {
      name: "multica_chat_order",
      storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
      partialize: (state) => ({ order: state.order }),
    },
  ),
);

registerForWorkspaceRehydration(() => useChatOrderStore.persist.rehydrate());

