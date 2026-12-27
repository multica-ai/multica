// Tracks the last time the current user mentioned a given target (member /
// agent / issue / "all"), per workspace, in browser storage. Used to rank the
// mention suggestion dropdown so recently-mentioned targets surface first.
//
// Data is per-device by design — the goal is "make the next mention faster",
// not a cross-device profile. If localStorage is unavailable (SSR, sandboxed
// environments) every accessor degrades to a no-op so callers can use it
// unconditionally.

import type { MentionItem } from "./mention-suggestion";

type RecencyMap = Record<string, number>;

const STORAGE_PREFIX = "multica:mention-recency:";
const MAX_ENTRIES = 200;

// Avoids re-parsing localStorage JSON multiple times per keystroke while still
// reflecting external or test-driven localStorage writes immediately.
const parsedCache = new Map<string, { raw: string | null; map: RecencyMap }>();

function storageKey(workspaceId: string): string {
  return `${STORAGE_PREFIX}${workspaceId}`;
}

function getStorage(): Storage | null {
  if (typeof window === "undefined") return null;
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

function readRecencyMap(workspaceId: string): RecencyMap {
  const storage = getStorage();
  if (!storage) return {};
  const key = storageKey(workspaceId);
  let raw: string | null = null;
  try {
    raw = storage.getItem(key);
  } catch {
    return {};
  }
  const cached = parsedCache.get(key);
  if (cached && cached.raw === raw) return cached.map;
  if (!raw) {
    const empty: RecencyMap = {};
    parsedCache.set(key, { raw: null, map: empty });
    return empty;
  }
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === "object") {
      const map = parsed as RecencyMap;
      parsedCache.set(key, { raw, map });
      return map;
    }
  } catch {
    // Corrupt entry — drop it on the next write rather than throwing.
  }
  const empty: RecencyMap = {};
  parsedCache.set(key, { raw, map: empty });
  return empty;
}

function writeRecencyMap(workspaceId: string, map: RecencyMap): void {
  const storage = getStorage();
  if (!storage) return;
  const key = storageKey(workspaceId);
  const raw = JSON.stringify(map);
  try {
    storage.setItem(key, raw);
    parsedCache.set(key, { raw, map });
  } catch {
    // Quota exceeded or storage disabled — silently skip.
  }
}

function recencyKey(item: Pick<MentionItem, "type" | "id">): string {
  return `${item.type}:${item.id}`;
}

export function recordMentionUsage(
  workspaceId: string,
  item: Pick<MentionItem, "type" | "id">,
): void {
  if (!workspaceId) return;
  const map = { ...readRecencyMap(workspaceId) };
  map[recencyKey(item)] = Date.now();

  // Lazy prune: keep the map bounded so it doesn't grow forever as members
  // and agents come and go.
  const entries = Object.entries(map);
  if (entries.length > MAX_ENTRIES) {
    entries.sort(([, ta], [, tb]) => tb - ta);
    const trimmed: RecencyMap = {};
    for (const [key, ts] of entries.slice(0, MAX_ENTRIES)) {
      trimmed[key] = ts;
    }
    writeRecencyMap(workspaceId, trimmed);
    return;
  }

  writeRecencyMap(workspaceId, map);
}

export function getRecencyMap(workspaceId: string): RecencyMap {
  if (!workspaceId) return {};
  return readRecencyMap(workspaceId);
}

// Sorts actor-type mention items (member/agent/squad) by recency DESC, with an
// alphabetical name fallback for items the user has never mentioned. When
// `runnableFirst` is set, selectable items precede disabled ones (e.g. agents
// missing a runtime) on tied recency so unbound targets do not take empty-query
// slots ahead of runnable ones.
export function sortUserItemsByRecency(
  items: MentionItem[],
  recency: RecencyMap,
  options?: { runnableFirst?: boolean },
): MentionItem[] {
  const runnableFirst = options?.runnableFirst ?? false;
  return items.toSorted((a, b) => {
    const ra = recency[recencyKey(a)] ?? 0;
    const rb = recency[recencyKey(b)] ?? 0;
    if (ra !== rb) return rb - ra;
    if (runnableFirst) {
      const da = a.disabledReason ? 1 : 0;
      const db = b.disabledReason ? 1 : 0;
      if (da !== db) return da - db;
    }
    return a.label.localeCompare(b.label);
  });
}
