"use client";

import { useCallback, useEffect, useSyncExternalStore } from "react";
import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { useAuthStore } from "../auth";
import { MULTICA_V1_FLAG, NEW_INBOX_FLAG, NEW_LAYOUT_FLAG } from "../feature-flags";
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
 * Temporary per-user local override that lets members of a new-layout
 * workspace fall back to the classic shell layout without affecting teammates
 * or disabling workspace-level 1.0 capabilities (e.g. Project workbench).
 *
 * Intentionally self-contained in client storage so it can be removed cleanly
 * once the 1.0 rollout transition completes.
 */
export const V1_LAYOUT_OVERRIDE_STORAGE_KEY = "multica_v1_layout_override";

export interface V1LayoutOverrideState {
  /** Map of user IDs that have opted into the classic layout shell. */
  classicByUserId: Record<string, true>;
  setPreferClassic: (userId: string, preferClassic: boolean) => void;
  togglePreferClassic: (userId: string) => boolean;
}

function sanitizeClassicByUserId(raw: unknown): Record<string, true> {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const result: Record<string, true> = {};
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (key.length > 0 && value === true) {
      result[key] = true;
    }
  }
  return result;
}

export const useV1LayoutOverrideStore = create<V1LayoutOverrideState>()(
  persist(
    (set, get) => ({
      classicByUserId: {},
      setPreferClassic: (userId, preferClassic) => {
        if (!userId) return;
        set((state) => {
          const current = state.classicByUserId[userId] === true;
          if (current === preferClassic) return state;
          const next = { ...state.classicByUserId };
          if (preferClassic) {
            next[userId] = true;
          } else {
            delete next[userId];
          }
          return { classicByUserId: next };
        });
      },
      togglePreferClassic: (userId) => {
        if (!userId) return false;
        const next = get().classicByUserId[userId] !== true;
        get().setPreferClassic(userId, next);
        return next;
      },
    }),
    {
      name: V1_LAYOUT_OVERRIDE_STORAGE_KEY,
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({
        classicByUserId: sanitizeClassicByUserId(state.classicByUserId),
      }),
      merge: (persisted, current) => {
        const persistedState = persisted as Partial<V1LayoutOverrideState> | undefined;
        return {
          ...current,
          classicByUserId: sanitizeClassicByUserId(persistedState?.classicByUserId),
        };
      },
    },
  ),
);

let storageListenerCount = 0;
let removeStorageListener: (() => void) | null = null;

function subscribeCrossTabStorage(): () => void {
  if (typeof window === "undefined") return () => {};
  if (storageListenerCount === 0) {
    const onStorage = (event: StorageEvent) => {
      if (event.key === null) {
        useV1LayoutOverrideStore.setState({ classicByUserId: {} });
        return;
      }
      if (event.key !== V1_LAYOUT_OVERRIDE_STORAGE_KEY) return;
      if (event.newValue === null) {
        useV1LayoutOverrideStore.setState({ classicByUserId: {} });
        return;
      }
      void useV1LayoutOverrideStore.persist.rehydrate();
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

export function isWorkspaceMulticaV1Enabled(
  workspace?: { feature_flags?: Record<string, boolean> | null } | null,
): boolean {
  return workspace?.feature_flags?.[MULTICA_V1_FLAG] === true;
}

// Resolve each surface against the original trial, never against its sibling.
// Only an explicitly configured Inbox ignores the old per-device opt-out.
export function resolveWorkspaceRollout(
  workspace: { feature_flags?: Record<string, boolean> | null } | null | undefined,
  preferClassic: boolean,
) {
  const workspaceV1 = isWorkspaceMulticaV1Enabled(workspace);
  const flags = workspace?.feature_flags;
  const layoutAvailable = flags?.[NEW_LAYOUT_FLAG] ?? workspaceV1;
  const trial = workspaceV1 && !preferClassic;
  return {
    workspaceV1,
    layoutAvailable,
    v1LayoutEnabled: layoutAvailable && !preferClassic,
    v1InboxEnabled: flags?.[NEW_INBOX_FLAG] ?? trial,
    v1AutomationEnabled: trial,
  };
}

export interface V1LayoutOverrideResult extends ReturnType<typeof resolveWorkspaceRollout> {
  /** Signed-in user ID, or null if auth is not loaded/initialized. */
  userId: string | null;
  /** Whether the signed-in user has locally opted into the classic shell layout. */
  preferClassic: boolean;
  /** Whether the personal layout switch affordance should be shown. */
  canToggleLayout: boolean;
  setPreferClassic: (preferClassic: boolean) => void;
  toggleLayout: () => void;
}

/**
 * Resolves the effective Multica 1.0 layout state for the current user and
 * active workspace, with automatic cross-tab localStorage synchronization.
 */
export function useV1LayoutOverride(
  workspace?: { feature_flags?: Record<string, boolean> | null } | null,
): V1LayoutOverrideResult {
  useEffect(() => subscribeCrossTabStorage(), []);

  const userId = useOptionalAuthUserId();
  const preferClassic = useV1LayoutOverrideStore((s) =>
    userId ? s.classicByUserId[userId] === true : false,
  );
  const setStorePreferClassic = useV1LayoutOverrideStore((s) => s.setPreferClassic);
  const toggleStorePreferClassic = useV1LayoutOverrideStore((s) => s.togglePreferClassic);

  const rollout = resolveWorkspaceRollout(workspace, preferClassic);
  const canToggleLayout = rollout.layoutAvailable && Boolean(userId);

  const setPreferClassic = useCallback(
    (prefer: boolean) => {
      if (!userId) return;
      setStorePreferClassic(userId, prefer);
    },
    [setStorePreferClassic, userId],
  );

  const toggleLayout = useCallback(() => {
    if (!userId) return;
    toggleStorePreferClassic(userId);
  }, [toggleStorePreferClassic, userId]);

  return {
    userId,
    ...rollout,
    preferClassic,
    canToggleLayout,
    setPreferClassic,
    toggleLayout,
  };
}
