"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";

const MAX_FRECENCY_ENTRIES = 100;
/** Half-life of 7 days in milliseconds. */
const HALF_LIFE_MS = 7 * 24 * 60 * 60 * 1000;
/**
 * Maximum tie-breaking bonus added on top of text-match scores. Kept strictly
 * below the 20-point gap between text-match tiers (exact/prefix/word/substring)
 * so frequently used commands rise within their tier without eclipsing a
 * stronger literal match.
 */
export const MAX_FRECENCY_BONUS = 9;

export interface CommandUsageEntry {
  count: number;
  lastUsedAt: number;
}

interface CommandFrecencyState {
  entries: Record<string, CommandUsageEntry>;
  recordUse: (commandId: string, now?: number) => void;
  clear: () => void;
}

export function computeFrecencyBonus(
  entry: CommandUsageEntry | undefined,
  now: number = Date.now(),
): number {
  if (!entry || entry.count <= 0) return 0;
  const ageMs = Math.max(0, now - entry.lastUsedAt);
  const decay = Math.pow(0.5, ageMs / HALF_LIFE_MS);
  const raw = Math.log2(entry.count + 1) * decay;
  return Math.min(MAX_FRECENCY_BONUS, Math.round(raw * 3 * 100) / 100);
}

function pruneEntries(
  entries: Record<string, CommandUsageEntry>,
  now: number,
): Record<string, CommandUsageEntry> {
  const keys = Object.keys(entries);
  if (keys.length <= MAX_FRECENCY_ENTRIES) return entries;
  const sorted = keys.sort(
    (a, b) =>
      computeFrecencyBonus(entries[b], now) - computeFrecencyBonus(entries[a], now) ||
      (entries[b]?.lastUsedAt ?? 0) - (entries[a]?.lastUsedAt ?? 0),
  );
  const kept: Record<string, CommandUsageEntry> = {};
  for (const key of sorted.slice(0, MAX_FRECENCY_ENTRIES)) {
    kept[key] = entries[key]!;
  }
  return kept;
}

export const useCommandFrecencyStore = create<CommandFrecencyState>()(
  persist(
    (set) => ({
      entries: {},
      recordUse: (commandId, now = Date.now()) =>
        set((state) => {
          if (!commandId) return state;
          const prev = state.entries[commandId];
          const nextEntry: CommandUsageEntry = {
            count: (prev?.count ?? 0) + 1,
            lastUsedAt: now,
          };
          const entries = pruneEntries(
            { ...state.entries, [commandId]: nextEntry },
            now,
          );
          return { entries };
        }),
      clear: () => set({ entries: {} }),
    }),
    {
      name: "multica_command_frecency",
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({ entries: state.entries }),
      version: 1,
    },
  ),
);

export function selectCommandFrecencyEntries(state: CommandFrecencyState) {
  return state.entries;
}
