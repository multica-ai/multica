"use client";

import { openCreateIssueWithPreference } from "@multica/core/issues/stores/create-mode-store";
import type { Project } from "@multica/core/types";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { Plus } from "@multica/ui/icons";
import { useT } from "../i18n";
import { ProjectMenu } from "../projects/components/project-row-actions";
import { CollectionRowContext, type RowContextValue } from "./collection-list/row-context";

export function SidebarProjectMenu({ project, rowMenu }: { project: Project; rowMenu: RowContextValue }) {
  const { t } = useT("layout");
  // Mount on first right-click. Keep the menu's dialogs alive after it closes.
  if (!rowMenu.menu.point) return null;
  return (
    // React bubbles events from the portaled menu and dialogs through the
    // sortable row. Keep text selection and right-clicks inside the popup.
    <div
      className="contents"
      onPointerDown={(event) => event.stopPropagation()}
      onContextMenu={(event) => event.stopPropagation()}
    >
      <CollectionRowContext.Provider value={rowMenu}>
        <ProjectMenu
          project={project}
          triggerHidden
          leading={
            !project.archived_at && (
              <DropdownMenuItem onClick={() => openCreateIssueWithPreference({ project_id: project.id })}>
                <Plus />
                {t(($) => $.panels.work.new_issue_here)}
              </DropdownMenuItem>
            )
          }
        />
      </CollectionRowContext.Provider>
    </div>
  );
}
