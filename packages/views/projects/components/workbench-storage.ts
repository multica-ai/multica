export type WorkbenchRightTab = "overview" | "issues";

const WORKBENCH_TAB_STORAGE_PREFIX = "multica_project_workbench_tab:";
const WORKBENCH_EXPANDED_STORAGE_PREFIX = "multica_project_workbench_expanded:";

export function readSavedWorkbenchTab(projectId: string): WorkbenchRightTab {
  if (typeof window === "undefined") return "overview";
  try {
    const saved = window.localStorage.getItem(`${WORKBENCH_TAB_STORAGE_PREFIX}${projectId}`);
    if (saved === "overview" || saved === "issues") return saved;
  } catch {
    // Ignore storage access failures in private contexts.
  }
  return "overview";
}

export function saveWorkbenchTab(projectId: string, tab: WorkbenchRightTab): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(`${WORKBENCH_TAB_STORAGE_PREFIX}${projectId}`, tab);
  } catch {
    // Ignore storage write failures.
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
