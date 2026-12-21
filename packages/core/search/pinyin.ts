import { pinyin } from "pinyin-pro";

const CJK_RE = /[\u4e00-\u9fff]/;
const ASCII_LETTER_RE = /[a-z]/;
const PINYIN_QUERY_CHARS_RE = /^[a-z0-9]+$/;
const MAX_CACHE_ENTRIES = 16384;
const MAX_MATCH_SYLLABLES = 64;
const MAX_MATCH_QUERY_LEN = 32;

/** Whether `text` contains at least one CJK character eligible for pinyin matching. */
export function containsCjk(text: string): boolean {
  return CJK_RE.test(text);
}

/** Whether a lowercased, trimmed query could match Chinese text via pinyin. */
export function isPinyinQuery(normalizedQuery: string): boolean {
  return (
    normalizedQuery.length > 0 &&
    normalizedQuery.length <= MAX_MATCH_QUERY_LEN &&
    ASCII_LETTER_RE.test(normalizedQuery) &&
    PINYIN_QUERY_CHARS_RE.test(normalizedQuery)
  );
}

interface PinyinEntry {
  syllables: string[];
  full: string;
  initials: string;
}

const pinyinCache = new Map<string, PinyinEntry>();

function getPinyinEntry(text: string): PinyinEntry {
  const cached = pinyinCache.get(text);
  if (cached) return cached;

  const raw = pinyin(text, { toneType: "none", type: "array", v: true });
  const syllables: string[] = [];
  for (let i = 0; i < raw.length; i++) {
    const token = raw[i]!.trim().toLowerCase();
    if (token) syllables.push(token);
  }
  const entry: PinyinEntry = {
    syllables,
    full: syllables.join(""),
    initials: syllables.map((s) => s[0] ?? "").join(""),
  };

  if (pinyinCache.size >= MAX_CACHE_ENTRIES) {
    // Evict the oldest half to keep memory bounded without thrashing on every miss.
    let drop = MAX_CACHE_ENTRIES >> 1;
    for (const key of pinyinCache.keys()) {
      pinyinCache.delete(key);
      if (--drop <= 0) break;
    }
  }
  pinyinCache.set(text, entry);
  return entry;
}

/**
 * Memoized polynomial-time hybrid match starting at `startSyllable`:
 * consumes query left-to-right across consecutive syllables where each syllable
 * may match its full pinyin or any non-empty prefix (including its initial).
 */
function hybridMatchFrom(
  syllables: readonly string[],
  startSyllable: number,
  q: string,
): boolean {
  const n = Math.min(syllables.length - startSyllable, MAX_MATCH_SYLLABLES);
  const m = q.length;
  if (n <= 0 || m === 0 || m > MAX_MATCH_QUERY_LEN) return false;

  // visited[offset * (m + 1) + qi] marks dead states so each (ai, qi) runs once.
  const stride = m + 1;
  const dead = new Uint8Array((n + 1) * stride);

  const dfs = (offset: number, qi: number): boolean => {
    if (qi >= m) return true;
    if (offset >= n) return false;
    const state = offset * stride + qi;
    if (dead[state]) return false;

    const syllable = syllables[startSyllable + offset]!;
    if (syllable.charCodeAt(0) === q.charCodeAt(qi)) {
      const maxLen = Math.min(syllable.length, m - qi);
      let matchedLen = 1;
      while (
        matchedLen < maxLen &&
        syllable.charCodeAt(matchedLen) === q.charCodeAt(qi + matchedLen)
      ) {
        matchedLen++;
      }
      for (let len = matchedLen; len >= 1; len--) {
        if (dfs(offset + 1, qi + len)) return true;
      }
    }

    dead[state] = 1;
    return false;
  };

  return dfs(0, 0);
}

/**
 * Check if a query matches a Chinese string via cached pinyin.
 * Supports:
 * - Full pinyin match: "liyunlong" matches "李云龙", "sousuo" matches "优化搜索性能"
 * - Initial letter abbreviation: "lyl" matches "李云龙", "ssxn" matches "优化搜索性能"
 * - Partial prefix / hybrid match: "liyu" / "liyl" matches "李云龙"
 *
 * Non-CJK targets and non-ASCII queries (e.g. Chinese text or bare digits)
 * exit in O(1) without touching the pinyin dictionary.
 */
export function matchesPinyin(name: string, query: string): boolean {
  if (!query) return true;

  const q = query.trim().toLowerCase();
  if (!q) return true;

  // Pinyin queries must be pure ASCII letters/digits with at least one letter.
  if (!isPinyinQuery(q)) return false;
  // Only attempt pinyin matching if the target contains Chinese characters.
  if (!CJK_RE.test(name)) return false;

  const { syllables, full, initials } = getPinyinEntry(name);
  if (syllables.length === 0) return false;

  // Fast paths for prefix matches from index 0 (covers 1-char queries like "z" -> "张大彪").
  if (full.startsWith(q) || initials.startsWith(q)) return true;
  if (hybridMatchFrom(syllables, 0, q)) return true;

  // For multi-char queries (length >= 2), also allow matching from any interior
  // syllable boundary so "sousuo" or "ssxn" matches "优化搜索性能".
  if (q.length >= 2) {
    if (initials.includes(q)) return true;
    const firstChar = q.charCodeAt(0);
    const limit = Math.min(syllables.length, MAX_MATCH_SYLLABLES);
    for (let i = 1; i < limit; i++) {
      if (syllables[i]!.charCodeAt(0) === firstChar && hybridMatchFrom(syllables, i, q)) {
        return true;
      }
    }
  }

  return false;
}

/** Exposed for tests to verify caching behavior cleanly. */
export function clearPinyinCacheForTest(): void {
  pinyinCache.clear();
}
