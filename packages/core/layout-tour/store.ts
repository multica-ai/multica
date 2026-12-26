import { create } from "zustand";

/** Places the tour points at; elements carry the name as `data-tour-anchor`. */
export type TourAnchor =
  | "new-issue"
  | "chat"
  | "agents"
  | "inbox"
  | "create-project"
  | "lead-chooser"
  | "lead"
  | "conversation"
  | "board";

interface LayoutTourStore {
  /** A tour is mounted and can answer `replay`. */
  available: boolean;
  /** Someone asked to see the tour again; the mounted tour takes the request. */
  replayRequested: boolean;
  replay: () => void;
  takeReplay: () => void;
}

export const useLayoutTourStore = create<LayoutTourStore>((set) => ({
  available: false,
  replayRequested: false,
  replay: () => set({ replayRequested: true }),
  takeReplay: () => set({ replayRequested: false }),
}));
