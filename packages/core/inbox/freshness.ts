import type { QueryClient } from "@tanstack/react-query";

/**
 * Duration after an inbox-affecting state change (such as answering,
 * dismissing, or reopening an agent question) during which inbox reads ask the
 * server for primary consistency (`?fresh=1`) instead of racing a read replica.
 * Covers both the immediate post-write refetch and follow-up WS refetches.
 */
export const INBOX_FRESH_READ_WINDOW_MS = 10_000;

const freshReadUntilByClient = new WeakMap<QueryClient, Map<string, number>>();

function getFreshMap(qc: QueryClient): Map<string, number> {
  let map = freshReadUntilByClient.get(qc);
  if (!map) {
    map = new Map<string, number>();
    freshReadUntilByClient.set(qc, map);
  }
  return map;
}

export function markInboxReadFresh(
  qc: QueryClient,
  wsId: string,
  durationMs = INBOX_FRESH_READ_WINDOW_MS,
): void {
  if (!wsId) return;
  const map = getFreshMap(qc);
  const until = Date.now() + durationMs;
  const prev = map.get(wsId) ?? 0;
  if (until > prev) {
    map.set(wsId, until);
  }
}

export function isInboxReadFresh(
  qc: QueryClient,
  wsId: string,
  now = Date.now(),
): boolean {
  const map = freshReadUntilByClient.get(qc);
  if (!map) return false;
  const until = map.get(wsId);
  if (until === undefined) return false;
  if (until <= now) {
    map.delete(wsId);
    return false;
  }
  return true;
}

export function isAnyInboxReadFresh(
  qc: QueryClient,
  now = Date.now(),
): boolean {
  const map = freshReadUntilByClient.get(qc);
  if (!map || map.size === 0) return false;
  let active = false;
  for (const [wsId, until] of map) {
    if (until <= now) {
      map.delete(wsId);
    } else {
      active = true;
    }
  }
  return active;
}
