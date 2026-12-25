"use client";

import { create } from "zustand";
import type { DesktopDeepLinkKind } from "./deep-link";

export interface DesktopHandoffNotice {
  deepLinkUrl: string;
  kind: DesktopDeepLinkKind;
  /** The initial path that triggered the handoff (query + hash included). */
  sourcePath: string;
}

interface DesktopHandoffNoticeStore {
  notice: DesktopHandoffNotice | null;
  show: (notice: DesktopHandoffNotice) => void;
  dismiss: () => void;
}

/**
 * Coordinates the bottom-right "Opening in Desktop" corner card across both
 * authenticated workspace layouts and the unauthenticated login redirect so
 * the card remains visible even when an unauthenticated visit bounces to /login.
 */
export const useDesktopHandoffNoticeStore = create<DesktopHandoffNoticeStore>(
  (set) => ({
    notice: null,
    show: (notice) => set({ notice }),
    dismiss: () => set({ notice: null }),
  }),
);
