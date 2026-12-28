"use client";

import { useCallback, useEffect, useSyncExternalStore } from "react";
import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { useAuthStore } from "../auth";
import { MULTICA_V1_FLAG, NEW_PROJECT_FLAG } from "../feature-flags";
import { defaultStorage } from "../platform/storage";

const noopSubscribe = () => () => {};

function useOptionalAuthUserId(): string | null {
  const subscribe =
    typeof useAuthStore.subscribe === "function"
      ? useAuthStore.subscribe
      : noopSubscribe;
  return useSyncExternalStore(
    subscribe,
    () =>
      typeof useAuthStore.getState === "function"
        ? (useAuthStore.getState().user?.id ?? null)
        : null,
    () => null,
  );
}

/**
 * Per-user local seen marker for the standalone `new_project` feature intro
 * modal. Keyed by `userId` so accounts sharing a browser or Desktop profile
 * remain isolated, and synchronized across same-origin tabs via `storage`
 * events.
 *
 * Scope: current browser / Desktop profile per user (across workspaces on that
 * device). Does not sync across separate browsers or devices without a
 * server-side user column.
 */
export const PROJECTS_FEATURE_INTRO_STORAGE_KEY =
  "multica_projects_feature_intro_seen";

export interface ProjectsFeatureIntroState {
  /** Map of user IDs that have dismissed the standalone Projects intro modal. */
  seenByUserId: Record<string, true>;
  markSeen: (userId: string) => void;
  resetUser: (userId: string) => void;
}

function sanitizeSeenByUserId(raw: unknown): Record<string, true> {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const result: Record<string, true> = {};
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (key.length > 0 && value === true) {
      result[key] = true;
    }
  }
  return result;
}

export const useProjectsFeatureIntroStore = create<ProjectsFeatureIntroState>()(
  persist(
    (set) => ({
      seenByUserId: {},
      markSeen: (userId) => {
        if (!userId) return;
        set((state) => {
          if (state.seenByUserId[userId] === true) return state;
          return {
            seenByUserId: { ...state.seenByUserId, [userId]: true },
          };
        });
      },
      resetUser: (userId) => {
        if (!userId) return;
        set((state) => {
          if (state.seenByUserId[userId] !== true) return state;
          const next = { ...state.seenByUserId };
          delete next[userId];
          return { seenByUserId: next };
        });
      },
    }),
    {
      name: PROJECTS_FEATURE_INTRO_STORAGE_KEY,
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({
        seenByUserId: sanitizeSeenByUserId(state.seenByUserId),
      }),
      merge: (persisted, current) => {
        const persistedState = persisted as
          | Partial<ProjectsFeatureIntroState>
          | undefined;
        return {
          ...current,
          seenByUserId: sanitizeSeenByUserId(persistedState?.seenByUserId),
        };
      },
    },
  ),
);

let storageListenerCount = 0;
let removeStorageListener: (() => void) | null = null;

export function subscribeProjectsFeatureIntroStorage(): () => void {
  if (typeof window === "undefined") return () => {};
  if (storageListenerCount === 0) {
    const onStorage = (event: StorageEvent) => {
      if (event.key === null) {
        useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
        return;
      }
      if (event.key !== PROJECTS_FEATURE_INTRO_STORAGE_KEY) return;
      if (event.newValue === null) {
        useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
        return;
      }
      void useProjectsFeatureIntroStore.persist.rehydrate();
    };
    window.addEventListener("storage", onStorage);
    removeStorageListener = () => {
      window.removeEventListener("storage", onStorage);
      removeStorageListener = null;
    };
  }
  storageListenerCount += 1;
  let active = true;
  return () => {
    if (!active) return;
    active = false;
    storageListenerCount -= 1;
    if (storageListenerCount === 0) {
      removeStorageListener?.();
    }
  };
}

/**
 * True only when a workspace enables standalone `new_project` without
 * `multica_v1`. Workspaces with `multica_v1` keep the existing 1.0 tour so
 * members never see duplicate project introductions.
 */
export function isStandaloneNewProjectWorkspace(
  workspace?: { feature_flags?: Record<string, boolean> | null } | null,
): boolean {
  const flags = workspace?.feature_flags;
  return (
    flags?.[NEW_PROJECT_FLAG] === true && flags?.[MULTICA_V1_FLAG] !== true
  );
}

export function useProjectsFeatureIntroSeen(): {
  userId: string | null;
  seen: boolean;
  markSeen: () => void;
} {
  useEffect(() => subscribeProjectsFeatureIntroStorage(), []);

  const userId = useOptionalAuthUserId();
  const seen = useProjectsFeatureIntroStore((s) =>
    userId ? s.seenByUserId[userId] === true : false,
  );
  const markStoreSeen = useProjectsFeatureIntroStore((s) => s.markSeen);

  const markSeen = useCallback(() => {
    if (!userId) return;
    markStoreSeen(userId);
  }, [markStoreSeen, userId]);

  return { userId, seen, markSeen };
}
