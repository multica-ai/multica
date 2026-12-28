import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../../platform/storage";

/** `vertical` grows top to bottom, `horizontal` grows left to right. */
export type IssueTreeDirection = "vertical" | "horizontal";

interface IssueTreeViewState {
  direction: IssueTreeDirection;
  setDirection: (direction: IssueTreeDirection) => void;
}

// A personal reading preference, saved on this device across workspaces.
export const useIssueTreeViewStore = create<IssueTreeViewState>()(
  persist(
    (set) => ({
      direction: "vertical",
      setDirection: (direction) => set({ direction }),
    }),
    {
      name: "multica_issue_tree_view",
      storage: createJSONStorage(() => defaultStorage),
      partialize: ({ direction }) => ({ direction }),
      merge: (persisted, current) => {
        const saved = (persisted && typeof persisted === "object" ? persisted : {}) as Record<string, unknown>;
        return {
          ...current,
          direction: saved.direction === "horizontal" ? "horizontal" : "vertical",
        };
      },
    },
  ),
);
