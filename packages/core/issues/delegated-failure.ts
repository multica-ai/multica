import type { TimelineEntry } from "../types";

export function isDelegatedFailureRecoveryComment(
  entry: Pick<TimelineEntry, "type" | "actor_type" | "comment_type" | "source_task_id">,
): boolean {
  return (
    entry.type === "comment" &&
    entry.actor_type === "system" &&
    entry.comment_type === "progress_update" &&
    typeof entry.source_task_id === "string" &&
    entry.source_task_id.length > 0
  );
}

const EMPTY_MAP: ReadonlyMap<string, string | null> = new Map();

export interface NormalizedDelegatedFailureTimeline {
  entries: TimelineEntry[];
  /**
   * Maps each hidden (childless) recovery comment ID to its parent comment ID
   * (or null when top-level), so `buildCommentRunView` anchors the coordinator's
   * recovery run onto the original discussion thread rather than onto the
   * hidden signal comment.
   */
  anchorRedirects: ReadonlyMap<string, string | null>;
}

/**
 * Omit childless delegated-failure recovery outbox comments from the timeline
 * so they neither render as `Multica` comment cards nor inflate Comments or
 * unread counts (MUL-10854). Legacy rows that already have child replies stay
 * in the comment tree so those replies remain attached.
 */
export function normalizeDelegatedFailureTimeline(
  entries: readonly TimelineEntry[],
): NormalizedDelegatedFailureTimeline {
  let hasRecovery = false;
  for (const entry of entries) {
    if (isDelegatedFailureRecoveryComment(entry)) {
      hasRecovery = true;
      break;
    }
  }
  if (!hasRecovery) {
    return {
      entries: entries as TimelineEntry[],
      anchorRedirects: EMPTY_MAP,
    };
  }

  const repliedParentIds = new Set<string>();
  for (const entry of entries) {
    if (entry.type === "comment" && entry.parent_id) {
      repliedParentIds.add(entry.parent_id);
    }
  }

  const anchorRedirects = new Map<string, string | null>();
  const out: TimelineEntry[] = [];

  for (const entry of entries) {
    if (!isDelegatedFailureRecoveryComment(entry) || repliedParentIds.has(entry.id)) {
      out.push(entry);
      continue;
    }
    anchorRedirects.set(entry.id, entry.parent_id ?? null);
  }

  return { entries: out, anchorRedirects };
}

/**
 * Resolve a comment ID through `anchorRedirects` (cycle-safe). Returns
 * `undefined` when the ID maps to a top-level (parent-less) hidden signal.
 */
export function resolveRedirectedAnchorId(
  id: string | undefined,
  anchorRedirects: ReadonlyMap<string, string | null>,
): string | undefined {
  if (!id || anchorRedirects.size === 0) return id;
  let current: string | null | undefined = id;
  const seen = new Set<string>();
  while (current && anchorRedirects.has(current)) {
    if (seen.has(current)) return undefined;
    seen.add(current);
    current = anchorRedirects.get(current);
  }
  return current ?? undefined;
}
