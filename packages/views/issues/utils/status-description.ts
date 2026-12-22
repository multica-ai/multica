import type { IssueStatusEntry } from "@multica/core/types";

/**
 * The English descriptions the server seeds on built-in statuses (migration
 * 339 and the workspace seed queries; new workspaces get the auto-start
 * backlog text).
 */
export const SEEDED_BUILT_IN_DESCRIPTIONS: Readonly<Record<string, readonly string[]>> = {
  backlog: [
    "Parked. Assigning an issue here never starts an agent run.",
    "Unstarted. Assigning an agent or squad here starts work right away.",
  ],
  todo: ["Queued for work. Moving an issue here starts the assigned agent."],
  in_progress: ["Actively being worked on."],
  in_review: ["Work delivered, waiting on human review. Finalizes the autopilot run."],
  done: ["Completed."],
  blocked: ["Stalled on an external dependency."],
  cancelled: ["Decided not to do."],
};

/**
 * Whether the status carries a description a workspace admin wrote: any
 * non-blank description on a custom status, and on a built-in one only when
 * it differs from the seeded default.
 */
export function isAdminWrittenStatusDescription(
  entry: Pick<IssueStatusEntry, "key" | "is_system" | "description">,
): boolean {
  if (!entry.description.trim()) return false;
  return !entry.is_system || !SEEDED_BUILT_IN_DESCRIPTIONS[entry.key]?.includes(entry.description);
}
