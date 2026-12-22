/**
 * One searchable setting. Titles and descriptions are resolved copy, so the
 * search matches what the user reads in the current language. User-entered
 * values (a workspace name, a repository URL) are deliberately not indexed:
 * the search finds where a setting lives, not what it currently holds.
 */
export interface SettingsSearchEntry {
  /** Settings page (`?tab=`) the entry opens. */
  tab: string;
  /** In-page anchor (`?section=`); omitted for page-level entries. */
  anchor?: string;
  /** Detail page within Channels (`?integration=`). */
  integration?: string;
  title: string;
  description?: string;
  /**
   * Canonical English titles and common aliases so users in any UI language
   * can still find settings by English keywords while seeing localized results.
   */
  keywords?: readonly string[];
}

export interface SettingsSearchResult extends SettingsSearchEntry {
  /** The description window shown under the title, trimmed around the match. */
  snippet?: string;
}

// Sized for the settings nav column: about 16 CJK characters fit on a line.
const SNIPPET_LEAD = 6;
const SNIPPET_LENGTH = 16;
const ELLIPSIS = "...";

/** Case-insensitive, whitespace-trimmed needle; empty means "no search". */
export function normalizeSettingsQuery(query: string): string {
  return query.trim().toLocaleLowerCase();
}

/** Keep the match visible in a one-line description preview. */
export function descriptionSnippet(description: string, needle: string): string {
  const at = description.toLocaleLowerCase().indexOf(needle);
  if (at < 0 || at + needle.length <= SNIPPET_LENGTH) return description;
  const start = Math.max(0, at - SNIPPET_LEAD);
  return `${ELLIPSIS}${description.slice(start)}`;
}

function textMatchScore(text: string, needle: string): number {
  const lower = text.toLocaleLowerCase();
  if (lower === needle) return 100;
  if (lower.startsWith(needle)) return 80;
  const idx = lower.indexOf(needle);
  if (idx < 0) return 0;
  const prev = lower[idx - 1];
  if (prev && /[\s\-_/.·(&]/.test(prev)) return 60;
  return 40;
}

/**
 * Rank entries whose title, keywords, or description contain the query:
 * stronger title/keyword matches (exact > prefix > word-prefix > substring)
 * rank ahead of broader matches and description-only matches; ties keep
 * page-level entries ahead of in-page entries in navigation order.
 */
export function searchSettings(
  entries: readonly SettingsSearchEntry[],
  query: string,
): SettingsSearchResult[] {
  const needle = normalizeSettingsQuery(query);
  if (!needle) return [];
  const scored: {
    result: SettingsSearchResult;
    score: number;
    isPage: boolean;
    order: number;
  }[] = [];
  const seen = new Set<string>();
  for (let order = 0; order < entries.length; order++) {
    const entry = entries[order]!;
    const key = `${entry.tab}#${entry.anchor ?? ""}#${entry.integration ?? ""}`;
    if (seen.has(key)) continue;

    let score = textMatchScore(entry.title, needle);
    if (entry.keywords) {
      for (const kw of entry.keywords) {
        const kwScore = textMatchScore(kw, needle);
        if (kwScore > score) score = kwScore;
      }
    }
    const inDescription =
      !!entry.description &&
      entry.description.toLocaleLowerCase().includes(needle);
    if (score === 0 && inDescription) {
      score = 20;
    }
    if (score === 0) continue;

    seen.add(key);
    const result: SettingsSearchResult = {
      ...entry,
      snippet: entry.description
        ? inDescription
          ? descriptionSnippet(entry.description, needle)
          : entry.description
        : undefined,
    };
    scored.push({
      result,
      score,
      isPage: !entry.anchor && !entry.integration,
      order,
    });
  }
  return scored
    .sort(
      (a, b) =>
        b.score - a.score ||
        Number(b.isPage) - Number(a.isPage) ||
        a.order - b.order,
    )
    .map((item) => item.result);
}
