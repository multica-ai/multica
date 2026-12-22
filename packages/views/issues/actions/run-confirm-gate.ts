import type { Issue, IssueStatusCategory, UpdateIssueRequest } from "@multica/core/types";
import { issueStatusCategory } from "@multica/core/issues";
import {
  isBuiltInIssueStatus,
  isIssueStatusEntryParked,
  normalizeIssueStatusCategory,
  type IssueStatusCatalog,
} from "@multica/core/issue-statuses";

/** The issue fields the gate reads. */
export type GateIssue = Pick<
  Issue,
  "id" | "status" | "status_category" | "assignee_type" | "assignee_id"
>;

/** Payload for the `issue-run-confirm` modal, or null when nothing to confirm. */
export type RunConfirmIntent =
  | {
      issueIds: [string];
      mode: "assign";
      assigneeType: "agent" | "squad";
      assigneeId: string;
    }
  | {
      issueIds: [string];
      mode: "assign-parked";
      status: string;
      assigneeType: "agent" | "squad";
      assigneeId: string;
    }
  | {
      issueIds: [string];
      mode: "promote";
      status: string;
      assigneeType: "agent" | "squad";
      assigneeId: string;
    };

/**
 * The category a status KEY belongs to — or `null` when nothing can answer.
 *
 * Three states, not two. `catalog.categoryOf` collapses "unknown custom key"
 * into `unstarted`, which is indistinguishable from a real lifecycle category and is exactly
 * the guess this gate must not make: it decides whether a write may start an
 * agent, so an unresolvable key has to stay unresolved and let the caller fail
 * safe. (MUL-6463)
 *
 * Resolves lifecycle classification, not special built-in behavior: a category the
 * payload already carries wins, a BUILT-IN key maps to its lifecycle category, and only a
 * custom key needs the workspace catalog.
 */
export function resolveStatusCategory(
  statusKey: string,
  carriedCategory: IssueStatusCategory | undefined,
  catalog: Pick<IssueStatusCatalog, "entryOf">,
): IssueStatusCategory | null {
  const carried = issueStatusCategory({ status: statusKey, status_category: carriedCategory });
  if (carried) return carried;
  const category = catalog.entryOf(statusKey)?.category;
  return category ? normalizeIssueStatusCategory(category) : null;
}

/** Categories a promotion can land in without starting a run. */
const NEVER_STARTS: IssueStatusCategory[] = ["done", "closed"];

/**
 * Which confirmation, if any, an issue write needs before it is applied.
 *
 * Both writes that can hand work to an agent confirm; everything else applies
 * directly. Pure so every entry point — issue detail, context menu, table row —
 * routes on one answer instead of re-deriving it (MUL-6463).
 *
 * - **assign**: giving an active issue an agent/squad owner.
 * - **assign-parked**: giving a parked issue an agent/squad owner. Instead of
 *   silently leaving the agent paused in the parked status, the dialog offers a
 *   one-click "Move to Todo & start" primary action alongside "Assign in
 *   <status>".
 * - **promote**: moving an already-owned issue out of a parked status. That
 *   status change alone starts the run (`RunSourceStatus`), so it earns the
 *   same dialog when the target is not parked or terminal.
 *
 * Unresolvable categories fail toward confirming: a dialog the user dismisses
 * costs a click, a silent start costs an unwanted agent run.
 */
export function runConfirmIntent(
  issue: GateIssue,
  updates: Partial<UpdateIssueRequest>,
  catalog: Pick<IssueStatusCatalog, "entryOf">,
): RunConfirmIntent | null {
  const issueCategory = resolveStatusCategory(issue.status, issue.status_category, catalog);
  const originEntry = catalog.entryOf(issue.status);
  const parked = isIssueStatusEntryParked(issue.status, originEntry);

  if (
    (updates.assignee_type === "agent" || updates.assignee_type === "squad") &&
    updates.assignee_id
  ) {
    const effectiveStatus = updates.status ?? issue.status;
    const effectiveCategory = resolveStatusCategory(
      effectiveStatus,
      updates.status ? undefined : issue.status_category,
      catalog,
    );
    // Terminal statuses (done/closed) never auto-start agent or squad runs.
    if (effectiveCategory && NEVER_STARTS.includes(effectiveCategory)) {
      return null;
    }
    const effectiveParked = isIssueStatusEntryParked(
      effectiveStatus,
      catalog.entryOf(effectiveStatus),
    );
    if (effectiveParked) {
      return {
        issueIds: [issue.id],
        mode: "assign-parked",
        status: effectiveStatus,
        assigneeType: updates.assignee_type,
        assigneeId: updates.assignee_id,
      };
    }
    return {
      issueIds: [issue.id],
      mode: "assign",
      assigneeType: updates.assignee_type,
      assigneeId: updates.assignee_id,
    };
  }

  const owner = issue.assignee_type;
  // When the catalog has not loaded this custom status (or backlog) yet, its
  // parks_agent flag is unknown even if status_category was carried on the
  // issue payload. Fail toward confirming a move to an active status so we
  // never silently start an agent run.
  const originParkedUnknown =
    !originEntry &&
    (!issueCategory || !NEVER_STARTS.includes(issueCategory)) &&
    (issue.status === "backlog" || !isBuiltInIssueStatus(issue.status));
  if (
    updates.status &&
    updates.status !== issue.status &&
    // Unknown counts as possibly-parked: the write may promote, so confirm.
    (parked || originParkedUnknown || issueCategory === null) &&
    (owner === "agent" || owner === "squad") &&
    issue.assignee_id
  ) {
    const target = resolveStatusCategory(updates.status, undefined, catalog);
    const targetEntry = catalog.entryOf(updates.status);
    // Only treat the target as parked when the catalog actually loaded it and
    // confirmed parks_agent=true. Under an unloaded catalog, even built-in
    // `backlog` may auto-start (new workspaces default parks_agent=false), so
    // fail toward confirming instead of silently starting a run.
    const targetKnownParked =
      targetEntry !== undefined && isIssueStatusEntryParked(updates.status, targetEntry);
    // An unresolvable TARGET is possibly-active for the same reason.
    if (!targetKnownParked && (target === null || !NEVER_STARTS.includes(target))) {
      return {
        issueIds: [issue.id],
        mode: "promote",
        status: updates.status,
        assigneeType: owner,
        assigneeId: issue.assignee_id,
      };
    }
  }

  return null;
}
