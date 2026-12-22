import { create } from "zustand";

interface IssueBrowserState {
  open: Record<string, boolean>;
  setOpen: (key: string, open: boolean) => void;
}

// Each issue in each desktop tab owns its browser disclosure independently.
export const useIssueBrowserStore = create<IssueBrowserState>()((set) => ({
  open: {},
  setOpen: (key, open) => set((state) => ({
    open: { ...state.open, [key]: open },
  })),
}));
