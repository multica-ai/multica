import type { StorageAdapter } from "../types/storage";
import { defaultStorage } from "../platform/storage";

// The minimum fits the comment header and composer. Wider discussions can
// use up to 720px without turning into another full reading column.
export const DOC_COMMENTS_MIN_WIDTH = 360;
export const DOC_COMMENTS_MAX_WIDTH = 720;
export const DOC_COMMENTS_DEFAULT_WIDTH = 440;

function key(userId: string) {
  return `doc-comments-width:${encodeURIComponent(userId)}`;
}

export function readDocCommentsWidth(
  userId: string | null,
  storage: StorageAdapter = defaultStorage,
): number {
  if (!userId) return DOC_COMMENTS_DEFAULT_WIDTH;
  try {
    const width: unknown = JSON.parse(storage.getItem(key(userId)) ?? "null");
    if (
      typeof width === "number" && Number.isFinite(width) &&
      width >= DOC_COMMENTS_MIN_WIDTH && width <= DOC_COMMENTS_MAX_WIDTH
    ) return Math.round(width);
  } catch {
    // Storage may be unavailable, or contain an invalid preference.
  }
  return DOC_COMMENTS_DEFAULT_WIDTH;
}

export function writeDocCommentsWidth(
  userId: string | null,
  width: number,
  storage: StorageAdapter = defaultStorage,
): void {
  if (!userId || !Number.isFinite(width)) return;
  const bounded = Math.max(DOC_COMMENTS_MIN_WIDTH, Math.min(DOC_COMMENTS_MAX_WIDTH, Math.round(width)));
  try {
    storage.setItem(key(userId), JSON.stringify(bounded));
  } catch {
    // The layout still works when this device cannot save preferences.
  }
}
