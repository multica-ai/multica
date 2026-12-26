"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../../platform/storage";
import { useModalStore } from "../../modals";

/**
 * Dialog layout preference for the unified Create Issue dialog.
 *
 * `expanded` is the dialog size the user last left it at (the ⤢ button), so
 * someone who writes long descriptions or pastes screenshots does not have to
 * expand the dialog again on every open. Workspace-agnostic because it reflects
 * how this person likes to write, not a property of the workspace.
 */
interface CreateModeState {
  expanded: boolean;
  setExpanded: (expanded: boolean) => void;
}

export const useCreateModeStore = create<CreateModeState>()(
  persist(
    (set) => ({
      expanded: false,
      setExpanded: (expanded) => set({ expanded }),
    }),
    {
      name: "multica_create_mode",
      storage: createJSONStorage(() => defaultStorage),
    },
  ),
);

/**
 * Open the unified Create Issue dialog from generic entry points (sidebar
 * button, command palette, `c` shortcut, project create buttons).
 */
export function openCreateIssueWithPreference(
  data?: Record<string, unknown> | null,
) {
  useModalStore.getState().open("create-issue", data ?? null);
}
