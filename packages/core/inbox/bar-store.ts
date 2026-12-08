import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";

/**
 * Whether the Inbox page floats its group of actions over an open
 * notification. A personal habit of this device, like the sticky comment bar,
 * so it persists globally via `defaultStorage` rather than per workspace.
 */
interface InboxBarStore {
  visible: boolean;
  setVisible: (visible: boolean) => void;
}

export const useInboxBarStore = create<InboxBarStore>()(
  persist(
    (set) => ({
      visible: true,
      setVisible: (visible) => set({ visible }),
    }),
    {
      name: "multica_inbox_bar",
      storage: createJSONStorage(() => defaultStorage),
    },
  ),
);
