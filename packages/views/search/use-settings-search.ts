"use client";

import { useMemo } from "react";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIsGuest } from "@multica/core/permissions";
import { descriptionSnippet } from "../settings/components/settings-search";
import {
  useSettingsSearchIndex,
  type SettingsSearchIndexEntry,
} from "../settings/components/use-settings-search-index";
import {
  useVisibleSettingsTabs,
  type VisibleSettingsTab,
} from "../settings/components/use-settings-tabs";
import { scoreText } from "./matching";
import type { Scored } from "./use-object-search";

export const MAX_SETTINGS_RESULTS = 5;

/**
 * Cap the Settings group's cross-group score below every direct title match
 * (substring 40, word-prefix 60, prefix 80, exact 100) so settings never
 * outrank matching pages, commands, issues, docs or projects, while still
 * beating server snippet-only hits (10) and appearing above Hand to agent.
 */
export const SETTINGS_MAX_GROUP_SCORE = 35;

// Accept exact (100), prefix (80), word-prefix (60), substring (40), and
// pinyin (30) title hits; skip fuzzy subsequence hits (< 30) so ~90 settings
// entries do not produce noisy matches on unrelated queries.
const MIN_TITLE_MATCH_SCORE = 30;
const DESCRIPTION_MATCH_SCORE = 20;

export interface PaletteSettingHit {
  entry: SettingsSearchIndexEntry;
  tab: VisibleSettingsTab;
  /** Shown only when the match came from the description rather than the title. */
  snippet?: string;
}

const EMPTY_SETTINGS_HITS: Scored<PaletteSettingHit>[] = [];

export function settingRowValue(
  entry: Pick<SettingsSearchIndexEntry, "tab" | "anchor" | "integration">,
): string {
  return `setting:${entry.tab}${entry.anchor ? `#${entry.anchor}` : ""}${entry.integration ? `@${entry.integration}` : ""}`;
}

/**
 * Rank settings entries for ⌘K: title matches (exact > prefix > word-prefix >
 * substring > pinyin) ahead of description-only matches, page-level ahead of
 * in-page entries on ties, deduplicated by destination, capped to `limit`.
 */
export function rankSettingsForPalette(
  entries: readonly SettingsSearchIndexEntry[],
  tabByValue: ReadonlyMap<string, VisibleSettingsTab>,
  query: string,
  limit = MAX_SETTINGS_RESULTS,
): Scored<PaletteSettingHit>[] {
  const q = query.trim().toLocaleLowerCase();
  if (!q) return [];

  const bestByLocation = new Map<
    string,
    {
      entry: SettingsSearchIndexEntry;
      tab: VisibleSettingsTab;
      score: number;
      snippet?: string;
      isPage: boolean;
      order: number;
    }
  >();

  for (let order = 0; order < entries.length; order++) {
    const entry = entries[order]!;
    const tab = tabByValue.get(entry.tab);
    if (!tab) continue;

    const rawTitleScore = scoreText(entry.title, q);
    let score = rawTitleScore >= MIN_TITLE_MATCH_SCORE ? rawTitleScore : 0;
    let snippet: string | undefined;

    if (
      score === 0 &&
      entry.description &&
      entry.description.toLocaleLowerCase().includes(q)
    ) {
      score = DESCRIPTION_MATCH_SCORE;
      snippet = descriptionSnippet(entry.description, q);
    }

    if (score === 0) continue;

    const locationKey = `${entry.tab}#${entry.anchor ?? ""}#${entry.integration ?? ""}`;
    const existing = bestByLocation.get(locationKey);
    if (existing && existing.score >= score) continue;

    bestByLocation.set(locationKey, {
      entry,
      tab,
      score,
      snippet,
      isPage: !entry.anchor && !entry.integration,
      order: existing ? existing.order : order,
    });
  }

  return [...bestByLocation.values()]
    .sort(
      (a, b) =>
        b.score - a.score ||
        Number(b.isPage) - Number(a.isPage) ||
        a.order - b.order,
    )
    .slice(0, limit)
    .map(({ entry, tab, snippet, score }) => ({
      item: {
        entry,
        tab,
        ...(snippet ? { snippet } : {}),
      },
      score,
    }));
}

/**
 * Reuse the settings page's visible tabs and zero-request search index inside
 * ⌘K so every settings tab and anchor is reachable without duplicating indexes.
 */
export function useSettingsSearch(
  query: string,
  active: boolean,
): Scored<PaletteSettingHit>[] {
  const wsId = useWorkspaceId();
  const guest = useIsGuest(wsId);
  const { tabs, tabByValue } = useVisibleSettingsTabs({ isGuest: guest });
  const index = useSettingsSearchIndex(tabs);

  return useMemo(() => {
    if (!active || !query) return EMPTY_SETTINGS_HITS;
    return rankSettingsForPalette(index, tabByValue, query);
  }, [active, index, query, tabByValue]);
}
