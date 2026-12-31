"use client";

import { useState } from "react";
import { FolderKanban } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { projectListOptions } from "@multica/core/projects/queries";
import { isProjectArchived } from "@multica/core/projects";
import { useWorkspaceId } from "@multica/core/hooks";
import { useProjectChoices } from "../use-project-choices";
import type { Project, UpdateIssueRequest } from "@multica/core/types";
import { ProjectIcon } from "./project-icon";
import { ArchivedProjectTag } from "./project-archive";
import {
  PropertyPicker,
  PickerItem,
  PickerEmpty,
  PICKER_TRIGGER_CLASS,
} from "../../issues/components/pickers/property-picker";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { useT } from "../../i18n";

export function ProjectPicker({
  projectId,
  onUpdate,
  trigger: customTrigger,
  triggerRender,
  tooltip,
  align = "start",
  defaultOpen = false,
  open: controlledOpen,
  onOpenChange,
  recordPicks = true,
  disabled = false,
}: {
  /** `undefined` for a selection whose issues sit in different projects: no row is checked. */
  projectId: string | null | undefined;
  onUpdate: (updates: Partial<UpdateIssueRequest>) => void;
  /** Trigger content in place of the current project. */
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement;
  /** Hover tooltip naming the property; hidden while the picker is open. */
  tooltip?: React.ReactNode;
  align?: "start" | "center" | "end";
  /** Open the dropdown on first mount. Used by progressive-disclosure
   *  sidebars so a newly-added field immediately enters edit state. */
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  /** A host that defers the choice until submit or confirmation records it there. */
  recordPicks?: boolean;
  /** Read-only lock. When true the trigger is disabled and out of the tab
   *  order and the menu can never open, so no project-context mutation can
   *  fire — pointer OR keyboard. Clearing lives inside the menu, so locking
   *  the menu locks clearing too. Callers that must freeze the selection
   *  during a transient window (an in-flight chat send) pass this. */
  disabled?: boolean;
}) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const { data: projects = [] } = useQuery(projectListOptions(wsId));
  const current = projects.find((p) => p.id === projectId);
  const [filter, setFilter] = useState("");
  // Normalize to an always-boolean controlled `open`, matching the other
  // pickers (status/priority/assignee/labels). Base UI latches a controlled
  // `open={true}` — a later `undefined` does NOT close it — so callers wiring
  // `open={cond ? true : undefined}` (create-issue dialog) would otherwise
  // leave the popup stuck open after selecting a project.
  const [internalOpen, setInternalOpen] = useState(defaultOpen);
  // A disabled picker can never be open, and no interaction may reopen it.
  const open = disabled ? false : controlledOpen ?? internalOpen;
  const setOpen = disabled ? () => {} : onOpenChange ?? setInternalOpen;

  // Callers that bring their own trigger (create pill, chat pill, autopilot
  // card, table cell) take over the trigger entirely.
  const resolvedTriggerRender = triggerRender ?? (
    <button type="button" disabled={disabled} className={PICKER_TRIGGER_CLASS} />
  );

  return (
    <div className="inline-flex min-w-0">
      <PropertyPicker
        open={open}
        onOpenChange={setOpen}
        width="w-52"
        align={align}
        searchable
        searchPlaceholder={t(($) => $.picker.search_placeholder)}
        onSearchChange={setFilter}
        triggerRender={resolvedTriggerRender}
        tooltip={tooltip}
        trigger={
          customTrigger ?? (current ? (
            <>
              <ProjectIcon project={current} size="sm" />
              <span className="truncate">{current.title}</span>
            </>
          ) : (
            <>
              <FolderKanban className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span className="truncate">{t(($) => $.picker.no_project)}</span>
            </>
          ))
        }
      >
        {/* "No project" — always the first row, search active or not, and the
            only clear entry now that the pill carries no inline ×. Mirrors
            the unassigned row in the assignee picker. */}
        <PickerItem
          emptyValue
          selected={projectId === null}
          onClick={() => {
            onUpdate({ project_id: null });
            setOpen(false);
          }}
        >
          <FolderKanban className="h-3.5 w-3.5 text-muted-foreground" />
          <span className="text-muted-foreground">{t(($) => $.picker.no_project)}</span>
        </PickerItem>

        <ProjectOptions
          projects={projects}
          projectId={projectId}
          filter={filter}
          recordPicks={recordPicks}
          onPick={(id) => {
            onUpdate({ project_id: id });
            setOpen(false);
          }}
        />
      </PropertyPicker>
    </div>
  );
}

function matchingProjects(choices: Project[], query: string) {
  if (!query) return choices;

  // Enter picks the first match. Keep recency order within each group.
  const exact: Project[] = [];
  const partial: Project[] = [];
  for (const project of choices) {
    const title = project.title.toLowerCase();
    if (title === query) exact.push(project);
    else if (title.includes(query) || matchesPinyin(project.title, query)) partial.push(project);
  }
  return exact.concat(partial);
}

function ProjectOptions({
  projects,
  projectId,
  filter,
  recordPicks,
  onPick,
}: {
  projects: Project[];
  projectId: string | null | undefined;
  filter: string;
  recordPicks: boolean;
  onPick: (id: string) => void;
}) {
  const { t } = useT("projects");
  const { choices, recordProject } = useProjectChoices(projects, projectId);
  const query = filter.trim().toLowerCase();
  const filtered = matchingProjects(choices, query);

  return (
    <>
      {filtered.map((p) => (
        <PickerItem
          key={p.id}
          selected={p.id === projectId}
          truncationTooltip={p.title}
          onClick={() => {
            if (recordPicks) recordProject(p.id);
            onPick(p.id);
          }}
        >
          <ProjectIcon project={p} size="sm" />
          <span className="truncate">{p.title}</span>
          {isProjectArchived(p) && <ArchivedProjectTag />}
        </PickerItem>
      ))}

      {projects.length === 0 && (
        <div className="px-2 py-1.5 text-caption text-muted-foreground">{t(($) => $.picker.empty)}</div>
      )}
      {projects.length > 0 && filtered.length === 0 && query && <PickerEmpty />}
    </>
  );
}
