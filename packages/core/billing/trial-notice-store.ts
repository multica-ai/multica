"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";
import type { TrialReminderMilestone } from "./trial";

/**
 * The trial's one-time notices: the welcome card, each reminder, the
 * plans after the first result, and the "trial ended" message. Each shows once per device.
 */
export type TrialNotice =
  | "welcome"
  | `reminder:${TrialReminderMilestone}`
  | "first-result"
  | "ended";

/** Keeps the persisted record small; old trials age out first. */
const MAX_SEEN = 200;

/**
 * Keyed by workspace and the trial's end, so a later trial of the same
 * workspace starts with nothing seen. Scoped by `userId` when known so two
 * accounts sharing a device do not suppress each other's notices.
 */
export function trialNoticeKey(
  wsId: string,
  endsAt: number,
  notice: TrialNotice,
  userId?: string | null,
): string {
  const base = `${wsId}:${endsAt}:${notice}`;
  return userId ? `${userId}:${base}` : base;
}

/**
 * The launch offer of a workspace that predates automatic trials. It is about
 * starting a trial, so there is no trial end to key it on; once is per
 * workspace (and per user on shared devices).
 */
export function launchOfferNoticeKey(
  wsId: string,
  userId?: string | null,
): string {
  const base = `${wsId}:launch-offer`;
  return userId ? `${userId}:${base}` : base;
}

/**
 * Matches either the user-scoped key or the legacy unscoped key written before
 * user scoping existed, so existing dismissals are never re-shown. Only newly
 * recorded dismissals are isolated per user; legacy entries carry no userId and
 * therefore match any account on the same device.
 */
export function hasSeenTrialNotice(
  seen: readonly string[],
  wsId: string,
  endsAt: number,
  notice: TrialNotice,
  userId?: string | null,
): boolean {
  if (seen.includes(trialNoticeKey(wsId, endsAt, notice, userId))) return true;
  return Boolean(userId) && seen.includes(trialNoticeKey(wsId, endsAt, notice));
}

/**
 * Matches either the user-scoped launch-offer key or the legacy unscoped key.
 * Only newly recorded dismissals are isolated per user; legacy entries carry
 * no userId and match any account on the same device.
 */
export function hasSeenLaunchOffer(
  seen: readonly string[],
  wsId: string,
  userId?: string | null,
): boolean {
  if (seen.includes(launchOfferNoticeKey(wsId, userId))) return true;
  return Boolean(userId) && seen.includes(launchOfferNoticeKey(wsId));
}

interface TrialNoticeState {
  /** Seen notice keys, oldest first. */
  seen: string[];
  markSeen: (key: string) => void;
}

export const useTrialNoticeStore = create<TrialNoticeState>()(
  persist(
    (set) => ({
      seen: [],
      markSeen: (key) =>
        set((state) =>
          state.seen.includes(key)
            ? state
            : { seen: [...state.seen, key].slice(-MAX_SEEN) },
        ),
    }),
    {
      name: "multica_trial_notices",
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({ seen: state.seen }),
      merge: (persisted, current) => {
        const saved = (persisted as { seen?: unknown } | undefined)?.seen;
        return {
          ...current,
          seen: Array.isArray(saved)
            ? saved.filter((key): key is string => typeof key === "string").slice(-MAX_SEEN)
            : [],
        };
      },
    },
  ),
);
