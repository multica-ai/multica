import type { DelegatedFailureContext, TimelineEntry } from "../types";

/**
 * Synthetic activity action used when a childless delegated-failure recovery
 * outbox comment is projected onto the Process Activity track (MUL-10854).
 */
export const DELEGATED_FAILURE_RECOVERY_ACTION = "delegated_failure_recovery";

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

export function isDelegatedFailureExhaustionComment(
  entry: Pick<TimelineEntry, "type" | "actor_type" | "comment_type" | "source_task_id">,
): boolean {
  return (
    entry.type === "comment" &&
    entry.actor_type === "system" &&
    entry.comment_type === "system" &&
    typeof entry.source_task_id === "string" &&
    entry.source_task_id.length > 0
  );
}

const EMPTY_SET: ReadonlySet<string> = new Set();
const EMPTY_MAP: ReadonlyMap<string, string | null> = new Map();

function buildDelegatedFailureActivityDetails(
  entry: TimelineEntry,
): Record<string, unknown> {
  const info: DelegatedFailureContext | undefined = entry.delegated_failure;
  return {
    failed_task_id: info?.failed_task_id ?? entry.source_task_id ?? "",
    failed_agent_id: info?.failed_agent_id,
    failed_agent_name: info?.failed_agent_name,
    failed_issue_id: info?.failed_issue_id,
    failed_issue_identifier: info?.failed_issue_identifier,
    coordinator_agent_id: info?.coordinator_agent_id,
    coordinator_agent_name: info?.coordinator_agent_name,
    failure_reason: info?.failure_reason,
    error_summary: info?.error_summary,
    same_issue: info?.same_issue ?? false,
    fallback_content: entry.content,
  };
}

export interface NormalizedDelegatedFailureTimeline {
  entries: TimelineEntry[];
  hiddenRecoveryIds: ReadonlySet<string>;
  /**
   * Maps each hidden (childless) recovery comment ID to its parent comment ID
   * (or null when top-level), so `buildCommentRunView` anchors the coordinator's
   * recovery run onto the original discussion thread rather than onto the
   * hidden signal comment.
   */
  anchorRedirects: ReadonlyMap<string, string | null>;
}

/**
 * Partition childless delegated-failure recovery comments out of the comment
 * tree so they neither render as `Multica` comment cards nor inflate Comments
 * counts (MUL-10854).
 *
 * - Legacy rows that already have child replies stay in the comment tree so
 *   their replies remain attached (rendered with a compact collapsed root strip).
 * - Childless rows already represented by a `squad_handoff (reason=run_failed)`
 *   activity referencing the same `comment_id` are suppressed to avoid
 *   duplicate Process Activity rows.
 * - Remaining childless rows (cross-issue delegations, leader-mode or non-squad
 *   same-issue delegations) project into a single `delegated_failure_recovery`
 *   activity entry on the Process Activity track.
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
      hiddenRecoveryIds: EMPTY_SET,
      anchorRedirects: EMPTY_MAP,
    };
  }

  const repliedParentIds = new Set<string>();
  const coveredBySquadHandoff = new Set<string>();
  for (const entry of entries) {
    if (entry.type === "comment" && entry.parent_id) {
      repliedParentIds.add(entry.parent_id);
    } else if (entry.type === "activity" && entry.action === "squad_handoff") {
      const details = entry.details as Record<string, unknown> | undefined;
      if (details?.reason === "run_failed" && typeof details.comment_id === "string" && details.comment_id) {
        coveredBySquadHandoff.add(details.comment_id);
      }
    }
  }

  const hiddenRecoveryIds = new Set<string>();
  const anchorRedirects = new Map<string, string | null>();
  const out: TimelineEntry[] = [];

  for (const entry of entries) {
    if (!isDelegatedFailureRecoveryComment(entry)) {
      out.push(entry);
      continue;
    }
    if (repliedParentIds.has(entry.id)) {
      // Historical recovery comment that already has replies attached: keep it
      // in the comment tree so replies stay intact under a muted root strip.
      out.push(entry);
      continue;
    }

    hiddenRecoveryIds.add(entry.id);
    anchorRedirects.set(entry.id, entry.parent_id ?? null);

    if (coveredBySquadHandoff.has(entry.id)) {
      continue;
    }

    out.push({
      type: "activity",
      id: entry.id,
      actor_type: entry.delegated_failure?.failed_agent_id ? "agent" : "system",
      actor_id: entry.delegated_failure?.failed_agent_id ?? "",
      actor_name: entry.delegated_failure?.failed_agent_name,
      action: DELEGATED_FAILURE_RECOVERY_ACTION,
      details: buildDelegatedFailureActivityDetails(entry),
      created_at: entry.created_at,
      source_task_id: entry.source_task_id,
      delegated_failure: entry.delegated_failure,
      content: entry.content,
    });
  }

  return { entries: out, hiddenRecoveryIds, anchorRedirects };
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
