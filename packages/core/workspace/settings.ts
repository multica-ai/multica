import type { Workspace } from "../types";

/** Workspace setting that makes a project mandatory on new issues. */
export const REQUIRE_ISSUE_PROJECT_SETTING = "require_issue_project";

/**
 * Whether new issues in this workspace must be filed into a project. Only an
 * explicit `true` turns it on, matching the server, so workspaces without the
 * setting keep allowing issues outside any project.
 */
export function deriveRequireIssueProject(
  workspace: Pick<Workspace, "settings"> | null | undefined,
): boolean {
  const s = (workspace?.settings ?? {}) as Record<string, unknown>;
  return s[REQUIRE_ISSUE_PROJECT_SETTING] === true;
}
