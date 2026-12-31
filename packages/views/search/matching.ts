import { matchesPinyin } from "../editor/extensions/pinyin-match";

const WORD_SPLIT = /[\s\-_/·.:()]+/;
const WORD_SPLIT_CHAR = /[\s\-_/·.:()]/;
const MAX_FUZZY_TEXT_LEN = 256;
const MAX_FUZZY_QUERY_LEN = 32;

export interface FuzzyMatch {
  score: number;
  indices: number[];
}

function isWordBoundary(text: string, index: number): boolean {
  if (index === 0) return true;
  const prev = text[index - 1]!;
  if (WORD_SPLIT_CHAR.test(prev)) return true;
  const curr = text[index]!;
  return prev >= "a" && prev <= "z" && curr >= "A" && curr <= "Z";
}

function compactQueryTokens(query: string): { compact: string; tokenStarts: boolean[] } {
  let compact = "";
  const tokenStarts: boolean[] = [];
  let afterSpace = true;
  for (let i = 0; i < query.length; i++) {
    const ch = query[i]!;
    if (/\s/.test(ch)) {
      afterSpace = true;
      continue;
    }
    compact += ch;
    tokenStarts.push(afterSpace);
    afterSpace = false;
  }
  return { compact, tokenStarts };
}

/**
 * Lightweight fuzzy subsequence alignment over `text` for a lower-cased,
 * trimmed `query`. Prefers word boundaries, consecutive runs, and tight spans;
 * rejects sparse coincidental hits (and 2-char queries that aren't word-initial
 * acronyms) so results stay focused.
 */
export function fuzzySubsequenceMatch(text: string, query: string): FuzzyMatch | null {
  if (!text || !query || text.length > MAX_FUZZY_TEXT_LEN) return null;
  const { compact, tokenStarts } = compactQueryTokens(query);
  const m = compact.length;
  if (m < 2 || m > MAX_FUZZY_QUERY_LEN) return null;

  const lower = text.toLowerCase();
  const n = lower.length;
  if (m > n) return null;

  // Fast O(n) feasibility check before allocating DP tables.
  let qi = 0;
  for (let i = 0; i < n && qi < m; i++) {
    if (lower[i] === compact[qi]) qi++;
  }
  if (qi < m) return null;

  const boundary = new Uint8Array(n);
  for (let i = 0; i < n; i++) {
    boundary[i] = isWordBoundary(text, i) ? 1 : 0;
  }

  const NEG_INF = -1e9;
  const dp = new Float64Array(m * n).fill(NEG_INF);
  const prev = new Int32Array(m * n).fill(-1);

  for (let i = 0; i < n; i++) {
    if (lower[i] !== compact[0]) continue;
    const base = i === 0 ? 12 : boundary[i] ? 8 : 0;
    dp[i] = base - i * 0.25;
  }

  for (let j = 1; j < m; j++) {
    const ch = compact[j]!;
    const prevRow = (j - 1) * n;
    const currRow = j * n;
    const isTokenStart = tokenStarts[j]!;

    for (let i = j; i < n; i++) {
      if (lower[i] !== ch) continue;
      let bestScore = NEG_INF;
      let bestPrev = -1;
      for (let p = j - 1; p < i; p++) {
        const prevScore = dp[prevRow + p]!;
        if (prevScore <= NEG_INF / 2) continue;
        const gap = i - p - 1;
        let delta: number;
        if (gap === 0) {
          delta = 7;
        } else {
          const bBonus = boundary[i] ? (isTokenStart ? 10 : 7) : 0;
          const gapPenalty = Math.min(gap, 8) * 0.8;
          delta = bBonus - gapPenalty;
        }
        const candidate = prevScore + delta;
        if (candidate > bestScore) {
          bestScore = candidate;
          bestPrev = p;
        }
      }
      if (bestPrev !== -1) {
        dp[currRow + i] = bestScore;
        prev[currRow + i] = bestPrev;
      }
    }
  }

  const lastRow = (m - 1) * n;
  let endIndex = -1;
  let bestScore = NEG_INF;
  for (let i = m - 1; i < n; i++) {
    const candidate = dp[lastRow + i]!;
    if (candidate > bestScore) {
      bestScore = candidate;
      endIndex = i;
    }
  }
  if (endIndex === -1) return null;

  const indices = new Array<number>(m);
  let cursor = endIndex;
  for (let j = m - 1; j >= 0; j--) {
    indices[j] = cursor;
    cursor = prev[j * n + cursor]!;
  }

  let boundaryHits = 0;
  let consecutiveHits = 0;
  for (let k = 0; k < m; k++) {
    if (boundary[indices[k]!] === 1) boundaryHits++;
    if (k > 0 && indices[k]! === indices[k - 1]! + 1) consecutiveHits++;
  }
  const span = indices[m - 1]! - indices[0]! + 1;

  // 2-char fuzzy hits require both characters on word boundaries (initials like "cs").
  if (m === 2) {
    if (boundaryHits < 2) return null;
  } else {
    const anchoredStart = boundary[indices[0]!] === 1;
    if (!anchoredStart && consecutiveHits < Math.ceil(m / 2)) return null;
    if (boundaryHits + consecutiveHits < Math.ceil(m * 0.5)) return null;
    if (span > Math.max(m * 4, 16)) return null;
  }

  const maxPossible = 12 + (m - 1) * 8;
  const ratio = Math.max(0, Math.min(1, bestScore / maxPossible));
  const score = Math.round(12 + ratio * 12);
  return { score, indices };
}

/**
 * Character indices to highlight when `text` matches `query` via fuzzy
 * subsequence. Returns `null` if no valid fuzzy alignment exists.
 */
export function fuzzyMatchIndices(text: string, query: string): number[] | null {
  const normalized = query.trim().toLowerCase();
  return fuzzySubsequenceMatch(text, normalized)?.indices ?? null;
}

/**
 * How well `text` answers `query` (already lower-cased and trimmed), from 0
 * (no match) to 100 (exact). The tiers are what ranking across object types
 * relies on: an exact agent name must beat an issue whose title merely
 * contains it.
 */
export function scoreText(text: string, query: string): number {
  if (!query || !text) return 0;
  const t = text.toLowerCase();
  if (t === query) return 100;
  if (t.startsWith(query)) return 80;
  if (t.split(WORD_SPLIT).some((word) => word.startsWith(query))) return 60;
  if (t.includes(query)) return 40;
  if (matchesPinyin(text, query)) return 30;
  return fuzzySubsequenceMatch(text, query)?.score ?? 0;
}

export function scoreRow(label: string, keywords: readonly string[], query: string): number {
  const labelScore = scoreText(label, query);
  if (labelScore >= 30) return labelScore;
  if (keywords.some((kw) => kw.startsWith(query))) return 25;
  if (labelScore > 0) return labelScore;
  // Allow multi-char abbreviation hits on multi-word keyword phrases (e.g.
  // "criss" -> "create issue"), strictly below direct label matches.
  if (query.replace(/\s+/g, "").length >= 3) {
    let bestKeywordFuzzy = 0;
    for (const kw of keywords) {
      if (!WORD_SPLIT_CHAR.test(kw)) continue;
      const hit = fuzzySubsequenceMatch(kw, query);
      if (hit) bestKeywordFuzzy = Math.max(bestKeywordFuzzy, Math.max(11, hit.score - 2));
    }
    if (bestKeywordFuzzy > 0) return bestKeywordFuzzy;
  }
  return 0;
}

/** "Assign to..." → "Assign to", for breadcrumbs. */
export function stripEllipsis(label: string) {
  return label.replace(/\s*(\.\.\.|…)$/, "");
}

export type SearchScope = "all" | "commands" | "issues" | "people";

const SCOPE_PREFIXES: Record<string, SearchScope> = {
  ">": "commands",
  "#": "issues",
  "@": "people",
};

/**
 * `>` limits the palette to commands, `#` to issues, `@` to people and
 * agents. The prefix only counts as the first character; the rest is the
 * query.
 */
export function parseScope(raw: string): { scope: SearchScope; text: string } {
  const scope = SCOPE_PREFIXES[raw.charAt(0)];
  if (!scope) return { scope: "all", text: raw.trim() };
  return { scope, text: raw.slice(1).trim() };
}
