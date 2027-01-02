"use client";

import { FolderKanban } from "@multica/ui/icons";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { issueViewContainerKey, useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { projectLastActivityAt } from "@multica/core/projects";
import type { Project } from "@multica/core/types";
import { useT } from "../../i18n";
import { BUILTIN_VIEW_ICON, useBuiltinViewLabel, useBuiltinViewNavigation } from "../../issue-views/builtin-views";
import { PanelLink, PanelList, isPathWithin } from "../panel-nav";

const RECENT_PROJECTS = 6;

/** The projects with the latest activity, newest first. */
export function recentPreviewProjects(projects: readonly Project[]): Project[] {
  return projects
    .filter((project) => !project.archived_at)
    .sort((a, b) => Date.parse(projectLastActivityAt(b)) - Date.parse(projectLastActivityAt(a)))
    .slice(0, RECENT_PROJECTS);
}

/** The navigation preview's fixed Work entries (MUL-12800). */
export function PreviewWorkLinks({
  pathname,
  plainRowsLit,
  issueInAllIssues,
}: {
  pathname: string;
  plainRowsLit: boolean;
  issueInAllIssues: boolean;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const wsId = useCurrentWorkspace()?.id ?? "";
  const builtinLabel = useBuiltinViewLabel();
  const builtinNav = useBuiltinViewNavigation();
  const activeView = useActiveIssueViewStore(
    (s) => s.active[issueViewContainerKey(wsId, { scope_type: "workspace" })] ?? null,
  );
  return (
    <PanelList className="pt-1">
      <PanelLink
        href={p.myIssues()}
        icon={BUILTIN_VIEW_ICON.my_work}
        label={t(($) => $.nav.my_issues)}
        active={isPathWithin(pathname, p.myIssues())}
      />
      <PanelLink
        href={builtinNav.hrefFor("all_issues")}
        icon={BUILTIN_VIEW_ICON.all_issues}
        label={builtinLabel("all_issues")}
        active={plainRowsLit && (pathname === p.issues() ? activeView === null : issueInAllIssues)}
        onNavigate={() => builtinNav.prepare("all_issues")}
      />
      <PanelLink
        href={p.projects()}
        icon={<FolderKanban className="size-4" />}
        label={t(($) => $.v1.all_projects)}
        active={pathname === p.projects()}
      />
    </PanelList>
  );
}
