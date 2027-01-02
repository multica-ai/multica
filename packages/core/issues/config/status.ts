import type { BuiltInIssueStatus, IssueStatusCategory, IssueStatusEntry } from "../../types";

// These three are keyed on CATEGORY, not on status key. A workspace can define
// any number of custom statuses, but every one belongs to exactly one of the
// four lifecycle categories below. Concrete built-in status keys remain a
// separate seven-value compatibility surface. (MUL-6243, MUL-7240)

export const STATUS_ORDER: IssueStatusCategory[] = [
  "unstarted",
  "started",
  "done",
  "closed",
];

export const ALL_STATUSES: IssueStatusCategory[] = [...STATUS_ORDER];

/** API boundary: accept the installed seven-value and interim five-value enums. */
export function normalizeIssueStatusCategory(value: string): IssueStatusCategory | null {
  if (value === "completed") return "done";
  if (value === "canceled") return "closed";
  if (STATUS_ORDER.includes(value as IssueStatusCategory)) return value as IssueStatusCategory;
  return Object.hasOwn(BUILT_IN_STATUS_CATEGORY, value) ? BUILT_IN_STATUS_CATEGORY[value as BuiltInIssueStatus] : null;
}

export const BUILT_IN_STATUS_ORDER: BuiltInIssueStatus[] = [
  "backlog",
  "todo",
  "in_progress",
  "in_review",
  "blocked",
  "done",
  "cancelled",
];

const BUILT_IN = new Set<string>(BUILT_IN_STATUS_ORDER);

export function isBuiltInIssueStatus(value: string): value is BuiltInIssueStatus {
  return BUILT_IN.has(value);
}

const CATEGORY_RANK = new Map<string, number>(STATUS_ORDER.map((c, i) => [c, i]));
const BUILT_IN_RANK = new Map<string, number>(
  BUILT_IN_STATUS_ORDER.map((status, index) => [status, index]),
);

/**
 * The server's catalog ordering, mirrored for client-side re-sorts.
 * Category rank, then intra-category position, then built-in rank/key to break ties —
 * see `ListIssueStatusEntries` in `issue_status.sql`. An optimistic reorder has
 * to re-sort with this or the new positions land in the cache while the list
 * still renders in the old order.
 */
export function compareIssueStatusEntries(a: IssueStatusEntry, b: IssueStatusEntry): number {
  const rank =
    (CATEGORY_RANK.get(normalizeIssueStatusCategory(a.category) ?? "") ?? STATUS_ORDER.length) -
    (CATEGORY_RANK.get(normalizeIssueStatusCategory(b.category) ?? "") ?? STATUS_ORDER.length);
  if (rank !== 0) return rank;
  if (a.position !== b.position) return a.position - b.position;
  if (a.is_system !== b.is_system) return a.is_system ? -1 : 1;
  if (a.is_system && b.is_system) {
    const builtInRank =
      (BUILT_IN_RANK.get(a.key) ?? BUILT_IN_STATUS_ORDER.length) -
      (BUILT_IN_RANK.get(b.key) ?? BUILT_IN_STATUS_ORDER.length);
    if (builtInRank !== 0) return builtInRank;
  }
  return a.key.localeCompare(b.key);
}

export const BUILT_IN_STATUS_CATEGORY: Record<BuiltInIssueStatus, IssueStatusCategory> = {
  backlog: "unstarted",
  todo: "unstarted",
  in_progress: "started",
  in_review: "started",
  blocked: "started",
  done: "done",
  cancelled: "closed",
};

export const BUILT_IN_STATUS_LABEL: Record<BuiltInIssueStatus, string> = {
  backlog: "Backlog",
  todo: "Todo",
  in_progress: "In Progress",
  in_review: "In Review",
  blocked: "Blocked",
  done: "Done",
  cancelled: "Cancelled",
};

export const STATUS_CONFIG: Record<
  IssueStatusCategory,
  {
    label: string;
    iconColor: string;
    hoverBg: string;
    dividerColor: string;
    columnBg: string;
  }
> = {
  unstarted: { label: "Unstarted", iconColor: "text-muted-foreground", hoverBg: "hover:bg-accent", dividerColor: "bg-muted-foreground/40", columnBg: "bg-muted/40" },
  started: { label: "Started", iconColor: "text-status-started", hoverBg: "hover:bg-warning/10", dividerColor: "bg-status-started", columnBg: "bg-muted/40" },
  done: { label: "Done", iconColor: "text-info", hoverBg: "hover:bg-info/10", dividerColor: "bg-info", columnBg: "bg-muted/40" },
  closed: { label: "Closed", iconColor: "text-muted-foreground", hoverBg: "hover:bg-accent", dividerColor: "bg-muted-foreground/40", columnBg: "bg-muted/40" },
};
