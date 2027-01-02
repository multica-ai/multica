import {
  normalizeSortForGrouping,
  type ListGrouping,
  type SortDirection,
  type SortField,
} from "@multica/core/issues/stores/view-store";
import type { IssueStatus } from "@multica/core/types";

export type WorkbenchLinkTab = `link:${string}`;
export type WorkbenchRightTab = "overview" | "issues" | WorkbenchLinkTab;

export function isWorkbenchLinkTab(value: string | null): value is WorkbenchLinkTab {
  return value !== null && value.startsWith("link:") && value.length > "link:".length;
}

export interface WorkbenchIssueDisplayPrefs {
  listGrouping: ListGrouping;
  sortBy: SortField;
  sortDirection: SortDirection;
  showSubIssues: boolean;
  hiddenStatuses: IssueStatus[];
}

const WORKBENCH_TAB_STORAGE_PREFIX = "multica_project_workbench_tab:";
const WORKBENCH_EXPANDED_STORAGE_PREFIX = "multica_project_workbench_expanded:";
const WORKBENCH_DISPLAY_STORAGE_PREFIX = "multica_project_workbench_display:";

export function readSavedWorkbenchTab(projectId: string): WorkbenchRightTab {
  if (typeof window === "undefined") return "issues";
  try {
    const saved = window.localStorage.getItem(`${WORKBENCH_TAB_STORAGE_PREFIX}${projectId}`);
    if (saved === "overview" || saved === "issues" || isWorkbenchLinkTab(saved)) return saved;
  } catch {
    // Ignore storage access failures in private contexts.
  }
  return "issues";
}

export function saveWorkbenchTab(projectId: string, tab: WorkbenchRightTab): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(`${WORKBENCH_TAB_STORAGE_PREFIX}${projectId}`, tab);
  } catch {
    // Ignore storage write failures.
  }
}

export function hasWorkbenchChoice(projectId: string): boolean {
  try {
    return window.localStorage.getItem(WORKBENCH_EXPANDED_STORAGE_PREFIX + projectId) !== null;
  } catch {
    return false;
  }
}

export function readSavedWorkbenchExpanded(projectId: string): boolean {
  if (typeof window === "undefined") return false;
  try {
    return window.localStorage.getItem(`${WORKBENCH_EXPANDED_STORAGE_PREFIX}${projectId}`) === "true";
  } catch {
    // Ignore storage access failures in private contexts.
  }
  return false;
}

export function saveWorkbenchExpanded(projectId: string, expanded: boolean): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(
      `${WORKBENCH_EXPANDED_STORAGE_PREFIX}${projectId}`,
      expanded ? "true" : "false",
    );
  } catch {
    // Ignore storage write failures.
  }
}

export function readSavedWorkbenchDisplay(
  projectId: string,
): Partial<WorkbenchIssueDisplayPrefs> {
  if (typeof window === "undefined") return {};
  try {
    const raw = window.localStorage.getItem(
      `${WORKBENCH_DISPLAY_STORAGE_PREFIX}${projectId}`,
    );
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const listGrouping: ListGrouping =
      parsed.listGrouping === "none" ? "none" : "status";
    const sortBy =
      typeof parsed.sortBy === "string" ? (parsed.sortBy as SortField) : "updated_at";
    const sortDirection: SortDirection =
      parsed.sortDirection === "asc" || parsed.sortDirection === "desc"
        ? parsed.sortDirection
        : "desc";
    const normalizedSort = normalizeSortForGrouping(
      "status",
      sortBy,
      sortDirection,
      "list",
      listGrouping,
    );
    return {
      listGrouping,
      ...normalizedSort,
      ...(typeof parsed.showSubIssues === "boolean"
        ? { showSubIssues: parsed.showSubIssues }
        : {}),
      ...(Array.isArray(parsed.hiddenStatuses)
        ? {
            hiddenStatuses: parsed.hiddenStatuses.filter(
              (s): s is IssueStatus => typeof s === "string",
            ),
          }
        : {}),
    };
  } catch {
    // Ignore malformed or inaccessible storage entries.
    return {};
  }
}

export function saveWorkbenchDisplay(
  projectId: string,
  prefs: WorkbenchIssueDisplayPrefs,
): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(
      `${WORKBENCH_DISPLAY_STORAGE_PREFIX}${projectId}`,
      JSON.stringify(prefs),
    );
  } catch {
    // Ignore storage write failures.
  }
}
