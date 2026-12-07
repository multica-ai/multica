import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../../platform/storage";

export type IssueOpenMode = "page" | "peek";

/** One-time hints that teach the side peek: on an issue mention's hover card, and on a card or row. */
export type PeekHint = "mention" | "card";

export const DOCKED_PEEK_WIDTH = { min: 380, default: 520, max: 880 } as const;

export function clampDockedPeekWidth(width: number): number {
  return Math.round(Math.min(DOCKED_PEEK_WIDTH.max, Math.max(DOCKED_PEEK_WIDTH.min, width)));
}

interface IssueOpeningState {
  openMode: IssueOpenMode;
  setOpenMode: (openMode: IssueOpenMode) => void;
  /** Hints already shown on this device. Each shows once. */
  seenPeekHints: PeekHint[];
  markPeekHintSeen: (hint: PeekHint) => void;
  /** Width of the peek docked beside the Chat conversation. */
  dockedPeekWidth: number;
  setDockedPeekWidth: (width: number) => void;
}

const PEEK_HINTS: readonly PeekHint[] = ["mention", "card"];

// Like theme and comment-composer preferences, these personal navigation
// habits are saved on this device across workspaces. Existing users keep full
// pages.
export const useIssueOpeningStore = create<IssueOpeningState>()(
  persist(
    (set) => ({
      openMode: "page",
      setOpenMode: (openMode) => set({ openMode }),
      seenPeekHints: [],
      markPeekHintSeen: (hint) =>
        set((state) =>
          state.seenPeekHints.includes(hint) ? state : { seenPeekHints: [...state.seenPeekHints, hint] },
        ),
      dockedPeekWidth: DOCKED_PEEK_WIDTH.default,
      setDockedPeekWidth: (width) => set({ dockedPeekWidth: clampDockedPeekWidth(width) }),
    }),
    {
      name: "multica_issue_opening",
      storage: createJSONStorage(() => defaultStorage),
      partialize: ({ openMode, seenPeekHints, dockedPeekWidth }) => ({ openMode, seenPeekHints, dockedPeekWidth }),
      merge: (persisted, current) => {
        const saved = (persisted && typeof persisted === "object" ? persisted : {}) as Record<string, unknown>;
        return {
          ...current,
          openMode: saved.openMode === "peek" ? "peek" : "page",
          seenPeekHints: Array.isArray(saved.seenPeekHints)
            ? PEEK_HINTS.filter((hint) => (saved.seenPeekHints as unknown[]).includes(hint))
            : [],
          dockedPeekWidth:
            typeof saved.dockedPeekWidth === "number" && Number.isFinite(saved.dockedPeekWidth)
              ? clampDockedPeekWidth(saved.dockedPeekWidth)
              : DOCKED_PEEK_WIDTH.default,
        };
      },
    },
  ),
);
