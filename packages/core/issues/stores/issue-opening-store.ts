import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../../platform/storage";

export type NewTabTarget = "create" | "issues";
export type IssueOpenMode = "page" | "peek";

export const DOCKED_PEEK_WIDTH = { min: 380, default: 520, max: 880 } as const;

export function clampDockedPeekWidth(width: number): number {
  return Math.round(Math.min(DOCKED_PEEK_WIDTH.max, Math.max(DOCKED_PEEK_WIDTH.min, width)));
}

interface IssueOpeningState {
  newTabTarget: NewTabTarget;
  setNewTabTarget: (newTabTarget: NewTabTarget) => void;
  openMode: IssueOpenMode;
  setOpenMode: (openMode: IssueOpenMode) => void;
  /** Width of the peek docked beside the Chat conversation. */
  dockedPeekWidth: number;
  setDockedPeekWidth: (width: number) => void;
}

// Like theme and comment-composer preferences, these personal navigation
// habits are saved on this device across workspaces. Existing users keep full
// pages.
export const useIssueOpeningStore = create<IssueOpeningState>()(
  persist(
    (set) => ({
      newTabTarget: "create",
      setNewTabTarget: (newTabTarget) => set({ newTabTarget }),
      openMode: "page",
      setOpenMode: (openMode) => set({ openMode }),
      dockedPeekWidth: DOCKED_PEEK_WIDTH.default,
      setDockedPeekWidth: (width) => set({ dockedPeekWidth: clampDockedPeekWidth(width) }),
    }),
    {
      name: "multica_issue_opening",
      storage: createJSONStorage(() => defaultStorage),
      partialize: ({ newTabTarget, openMode, dockedPeekWidth }) => ({
        newTabTarget,
        openMode,
        dockedPeekWidth,
      }),
      merge: (persisted, current) => {
        const saved = (persisted && typeof persisted === "object" ? persisted : {}) as Record<string, unknown>;
        return {
          ...current,
          newTabTarget: saved.newTabTarget === "issues" ? "issues" : "create",
          openMode: saved.openMode === "peek" ? "peek" : "page",
          dockedPeekWidth:
            typeof saved.dockedPeekWidth === "number" && Number.isFinite(saved.dockedPeekWidth)
              ? clampDockedPeekWidth(saved.dockedPeekWidth)
              : DOCKED_PEEK_WIDTH.default,
        };
      },
    },
  ),
);
