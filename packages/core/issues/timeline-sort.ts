import type { TimelineEntry } from "@multica/core/types";

/**
 * Chronological comparison for RFC3339 / ISO-8601 timeline timestamps.
 *
 * Parses numeric epoch milliseconds first so mixed timezone offsets (e.g.
 * local `+08:00` server timestamps alongside optimistic `Z` UTC timestamps)
 * and fractional-second precision differences never sort out of order.
 */
export function compareTimelineTimestamps(a: string, b: string): number {
  if (a === b) return 0;
  const aMs = Date.parse(a);
  const bMs = Date.parse(b);
  if (Number.isFinite(aMs) && Number.isFinite(bMs) && aMs !== bMs) {
    return aMs < bMs ? -1 : 1;
  }
  return a < b ? -1 : 1;
}

/**
 * Stable-ascending sort for flat TimelineEntry[] caches.
 *
 * All writers that append to an issue timeline cache MUST pass through
 * this helper so the display order stays `created_at` ASC (id tie-breaker)
 * even when WebSocket events and mutation onSuccess callbacks arrive
 * out of chronological order.
 *
 * Observers that mutate in place (map / filter by id) don't need this —
 * they preserve the existing relative order.
 */
export function sortTimelineEntriesAsc(entries: TimelineEntry[]): TimelineEntry[] {
  entries.sort((a, b) => {
    const cmp = compareTimelineTimestamps(a.created_at, b.created_at);
    if (cmp !== 0) return cmp;
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
  });
  return entries;
}
