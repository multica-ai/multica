import type { TimelineEntry } from "../types";

/** Mirrors the server's MaxPinnedCommentsPerIssue. */
export const MAX_PINNED_COMMENTS = 3;

/** The issue's pinned comments in thread (creation) order, as the server lists them. */
export function selectPinnedComments(entries: TimelineEntry[]): TimelineEntry[] {
  return entries.filter((e) => e.type === "comment" && !!e.pinned_at && !e.deleted_at);
}
