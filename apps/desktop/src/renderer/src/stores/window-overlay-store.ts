import { create } from "zustand";

/**
 * Window-level transition overlay: pre-workspace flows that are NOT pages
 * inside a tab. Triggered by navigation-adapter interception, zero-workspace
 * auto-redirect, or deep link; rendered above the tab system as a full-window
 * takeover.
 *
 * These flows used to be routes (`/workspaces/new`, `/invite/:id`) but on
 * desktop the URL is invisible to users — routes are an implementation detail
 * of the tab system. Representing transitions as routes meant tabs tried to
 * persist them, TabBar rendered on top, and invite deep-linking had no clean
 * dispatch target. Modeling them as application state removes all three.
 */
export type WindowOverlay =
  | { type: "new-workspace" }
  | { type: "invitations"; invitationId?: string }
  | { type: "onboarding" };

interface WindowOverlayStore {
  overlay: WindowOverlay | null;
  /**
   * The overlay a navigation just closed, and where it went. It stays painted
   * until that page is on screen, so the page underneath never shows through.
   */
  leaving: { overlay: WindowOverlay; path: string } | null;
  open: (overlay: WindowOverlay) => void;
  close: () => void;
  /** Closes the overlay because a navigation is going to `path`. */
  leaveFor: (path: string) => void;
  /** Ends one departure, for good. A later visit to its page is an ordinary one. */
  endLeaving: (leaving: NonNullable<WindowOverlayStore["leaving"]>) => void;
}

export const useWindowOverlayStore = create<WindowOverlayStore>((set) => ({
  overlay: null,
  leaving: null,
  open: (overlay) => set({ overlay, leaving: null }),
  close: () => set({ overlay: null, leaving: null }),
  leaveFor: (path) =>
    set(({ overlay }) => ({ overlay: null, leaving: overlay && { overlay, path } })),
  endLeaving: (leaving) =>
    set((state) => (state.leaving === leaving ? { leaving: null } : state)),
}));
