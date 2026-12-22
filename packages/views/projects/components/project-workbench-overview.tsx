"use client";

import { NotebookButton } from "../../common/notebook";
import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useStore } from "zustand";
import type { createOverviewDraft } from "@multica/core/projects";
import { PanelDisclosure } from "../../layout/panel-nav";
import {
  Check,
  ChevronRight,
  User,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  PROJECT_PRIORITY_ORDER,
  PROJECT_STATUS_CONFIG,
  PROJECT_STATUS_ORDER,
} from "@multica/core/projects/config";
import { projectProgressOptions } from "@multica/core/projects/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type {
  Project,
  ProjectPriority,
  ProjectStatus,
  UpdateProjectRequest,
} from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { ContentEditor, type ContentEditorRef } from "../../editor";
import { PriorityIcon } from "../../issues/components/priority-icon";
import { ObjectSection } from "../../layout/object-page";
import { ProjectWorkflowControl } from "../../workflows/project-workflow-row";
import { useT } from "../../i18n";
import {
  useFormatRelativeDate,
  useProjectPriorityLabels,
  useProjectStatusLabels,
} from "./labels";
import { ProjectAccessControl } from "./project-access";
import { ProjectDueDatePicker } from "./project-due-date-picker";
import { getProjectProgress } from "./project-issue-metrics";
import { ProjectLeadPicker } from "./project-lead-picker";
import {
  ProjectBreakdown,
  ProjectProgressSection,
  type BreakdownFilter,
} from "./project-progress-section";
import { ProjectResourcesSection } from "./project-resources-section";
import { ProjectStartDatePicker } from "./project-start-date-picker";

/** Shared trigger style for all inline core properties so font size, height, and hover match pixel-for-pixel. */
const INLINE_PROPERTY_TRIGGER =
  "inline-flex h-7 min-w-0 items-center gap-1.5 rounded-md px-1.5 text-caption text-foreground outline-none transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring cursor-pointer";

/** Shared trigger style for properties inside the collapsible More properties 2-column grid. */
const GRID_PROPERTY_TRIGGER =
  "-ml-1.5 inline-flex h-7 min-w-0 max-w-full items-center gap-1.5 rounded-md px-1.5 text-caption text-foreground outline-none transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring cursor-pointer";

interface ProjectWorkbenchOverviewProps {
  project: Project;
  overview: ReturnType<typeof createOverviewDraft>;
  onUpdate: (data: UpdateProjectRequest) => void;
  onStatusChange: (status: ProjectStatus) => void;
  onOpenWorkflow: () => void;
  onBreakdownFilter: (filter: BreakdownFilter) => void;
}

/**
 * Project Overview in the workbench right pane:
 * - Title + flush-left inline core properties (Status, Project Lead, Due date) + More properties toggle
 * - Collapsible More properties 2-column grid (Priority, Start date, Access, Workflow)
 * - Living Markdown Overview editor with optimistic-concurrency conflict guard
 * - Bottom Resources + Progress sections (both using native ObjectSection for identical heading/chevron rhythm)
 * - No persistent properties sidebar and no Recent activity block.
 */
export function ProjectWorkbenchOverview({
  project,
  overview,
  onUpdate,
  onStatusChange,
  onOpenWorkflow,
  onBreakdownFilter,
}: ProjectWorkbenchOverviewProps) {
  const { t } = useT("projects");
  const { t: tIssues } = useT("issues");
  const wsId = useWorkspaceId();
  const draft = useStore(overview.draft);
  const { getActorName } = useActorName();
  const statusLabels = useProjectStatusLabels();
  const priorityLabels = useProjectPriorityLabels();
  const formatRelativeDate = useFormatRelativeDate();

  const [morePropertiesOpen, setMorePropertiesOpen] = useState(false);
  const [breakdownOpen, setBreakdownOpen] = useState(false);
  const [comparing, setComparing] = useState(false);
  const overviewEditorRef = useRef<ContentEditorRef>(null);

  const { data: progressDetail } = useQuery(projectProgressOptions(wsId, project.id));
  const progress = progressDetail?.progress ?? getProjectProgress(project);

  const isArchived = Boolean(project.archived_at);

  const conflict = draft.status === "conflict";
  const version = project.description_revision ?? 0;

  return (
    <div
      data-testid="project-workbench-overview"
      className="@container/workbench-overview min-h-0 flex-1 overflow-y-auto px-6 py-6 [scrollbar-gutter:stable_both-edges]"
    >
      <div className="mx-auto max-w-2xl space-y-6">
        {/* Title + Flush-Left Core Properties Strip */}
        <div className="border-b border-border/60 pb-4">
          <h2 className="text-title font-semibold tracking-tight text-foreground">
            {project.title}
          </h2>

          {/* -mx-1.5 aligns the inner text/glyph of both the first item and any
              wrapped More properties toggle flush with the project title above. */}
          <div
            data-testid="project-overview-core-properties"
            className="-mx-1.5 mt-2 flex flex-wrap items-center gap-x-1 gap-y-1"
          >
            <NotebookButton kind="project" subject={project.id} />
        {/* Status */}
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <button
                    type="button"
                    data-testid="project-overview-status-trigger"
                    className={INLINE_PROPERTY_TRIGGER}
                  >
                    <span
                      className={cn(
                        "size-2 shrink-0 rounded-full",
                        PROJECT_STATUS_CONFIG[project.status].dotColor,
                      )}
                    />
                    <span className="truncate font-medium">
                      {statusLabels[project.status]}
                    </span>
                  </button>
                }
              />
              <DropdownMenuContent align="start" className="w-44">
                {PROJECT_STATUS_ORDER.map((s) => (
                  <DropdownMenuItem
                    key={s}
                    onClick={() => onStatusChange(s as ProjectStatus)}
                  >
                    <span
                      className={cn("size-2 rounded-full", PROJECT_STATUS_CONFIG[s].dotColor)}
                    />
                    <span>{statusLabels[s]}</span>
                    {s === project.status && <Check className="ml-auto h-3.5 w-3.5" />}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>

            {/* Project Lead (independent of Lead Agent) */}
            <ProjectLeadPicker
              project={project}
              handleUpdate={onUpdate}
              renderTrigger={(leadName) => (
                <button
                  type="button"
                  data-testid="project-overview-lead-trigger"
                  className={INLINE_PROPERTY_TRIGGER}
                >
                  {project.lead_type && project.lead_id ? (
                    <>
                      <ActorAvatar
                        actorType={project.lead_type}
                        actorId={project.lead_id}
                        size="xs"
                        showStatusDot
                      />
                      <span className="max-w-[140px] truncate">{leadName}</span>
                    </>
                  ) : (
                    <>
                      <User className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                      <span className="text-muted-foreground">{t(($) => $.lead.no_lead)}</span>
                    </>
                  )}
                </button>
              )}
            />

            {/* Due date — triggerRender enforces identical text-caption + h-7 rhythm */}
            <ProjectDueDatePicker
              dueDate={project.due_date}
              onUpdate={onUpdate}
              triggerRender={
                <button
                  type="button"
                  data-testid="project-overview-due-date-trigger"
                  className={INLINE_PROPERTY_TRIGGER}
                />
              }
            />

            <button
              type="button"
              data-testid="project-overview-more-properties-toggle"
              aria-expanded={morePropertiesOpen}
              onClick={() => setMorePropertiesOpen((prev) => !prev)}
              className={cn(
                INLINE_PROPERTY_TRIGGER,
                "ml-auto shrink-0 text-muted-foreground hover:text-foreground",
              )}
            >
              <span>{t(($) => $.workbench.more_properties)}</span>
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  "size-3.5 shrink-0 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  morePropertiesOpen && "rotate-90",
                )}
              />
            </button>
          </div>

          {/* Collapsible More Properties 2-column grid */}
          <PanelDisclosure open={morePropertiesOpen}>
            <div className="pt-1">
              <div
                data-testid="project-overview-more-properties-panel"
                className="grid grid-cols-1 gap-x-6 gap-y-1.5 rounded-lg border border-border/70 bg-surface/40 px-3.5 py-2.5 @min-[460px]/workbench-overview:grid-cols-2"
              >
                {/* Priority */}
                <div className="flex min-h-8 items-center gap-3 text-caption">
                  <span className="w-[72px] shrink-0 truncate text-muted-foreground">
                    {t(($) => $.table.priority)}
                  </span>
                  <div className="flex min-w-0 flex-1 items-center">
                    <DropdownMenu>
                      <DropdownMenuTrigger
                        render={
                          <button type="button" className={GRID_PROPERTY_TRIGGER}>
                            <PriorityIcon priority={project.priority} />
                            <span className="truncate">{priorityLabels[project.priority]}</span>
                          </button>
                        }
                      />
                      <DropdownMenuContent align="start" className="w-44">
                        {PROJECT_PRIORITY_ORDER.map((p) => (
                          <DropdownMenuItem
                            key={p}
                            onClick={() => onUpdate({ priority: p as ProjectPriority })}
                          >
                            <PriorityIcon priority={p} />
                            <span>{priorityLabels[p]}</span>
                            {p === project.priority && <Check className="ml-auto h-3.5 w-3.5" />}
                          </DropdownMenuItem>
                        ))}
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </div>
                </div>

                {/* Start date */}
                <div className="flex min-h-8 items-center gap-3 text-caption">
                  <span className="w-[72px] shrink-0 truncate text-muted-foreground">
                    {t(($) => $.detail.prop_start_date)}
                  </span>
                  <div className="flex min-w-0 flex-1 items-center">
                    <ProjectStartDatePicker
                      startDate={project.start_date}
                      onUpdate={onUpdate}
                      triggerRender={<button type="button" className={GRID_PROPERTY_TRIGGER} />}
                    />
                  </div>
                </div>

                {/* Access */}
                <div className="flex min-h-8 items-center gap-3 text-caption">
                  <span className="w-[72px] shrink-0 truncate text-muted-foreground">
                    {t(($) => $.access.label)}
                  </span>
                  <div className="flex min-w-0 flex-1 items-center">
                    <ProjectAccessControl project={project} />
                  </div>
                </div>

                {/* Workflow */}
                <div className="flex min-h-8 items-center gap-3 text-caption">
                  <span className="w-[72px] shrink-0 truncate text-muted-foreground">
                    {tIssues(($) => $.workflows.project.label)}
                  </span>
                  <div className="flex min-w-0 flex-1 items-center">
                    <ProjectWorkflowControl project={project} onOpen={onOpenWorkflow} />
                  </div>
                </div>

                {/* Archived (when applicable) */}
                {project.archived_at && (
                  <div className="flex min-h-8 items-center gap-3 text-caption @min-[460px]/workbench-overview:col-span-2">
                    <span className="w-[72px] shrink-0 truncate text-muted-foreground">
                      {t(($) => $.archive.prop_label)}
                    </span>
                    <div className="flex min-w-0 flex-1 items-center gap-1.5 text-foreground">
                      <span className="tabular-nums">
                        {formatRelativeDate(project.archived_at)}
                      </span>
                      {project.archived_by_type && project.archived_by_id && (
                        <>
                          <span className="text-muted-foreground">·</span>
                          <ActorAvatar
                            actorType={project.archived_by_type}
                            actorId={project.archived_by_id}
                            size="xs"
                          />
                          <span className="truncate">
                            {getActorName(project.archived_by_type, project.archived_by_id)}
                          </span>
                        </>
                      )}
                    </div>
                  </div>
                )}
              </div>
            </div>
          </PanelDisclosure>
        </div>

        {(conflict || draft.status === "error") && (
          <div
            data-testid="project-overview-conflict-banner"
            role="status"
            className="space-y-2 rounded-lg border border-border bg-surface px-3.5 py-2.5 text-caption"
          >
            <p>{conflict
              ? t(($) => $.workbench.overview_conflict, { revision: version })
              : t(($) => $.workbench.overview_failed)}</p>
            {conflict && comparing && (
              <div className="space-y-1">
                <p className="font-medium">{t(($) => $.workbench.overview_remote)}</p>
                <pre className="max-h-48 overflow-auto font-sans whitespace-pre-wrap break-words text-muted-foreground">
                  {project.description || "—"}
                </pre>
                <p className="font-medium">{t(($) => $.workbench.overview_local)}</p>
              </div>
            )}
            <div className="flex flex-wrap gap-1.5">
              {conflict && (
                <Button variant="outline" size="sm" aria-expanded={comparing}
                  onClick={() => setComparing(!comparing)}>
                  {comparing ? t(($) => $.workbench.overview_dismiss) : t(($) => $.workbench.overview_compare)}
                </Button>
              )}
              {conflict && comparing && (
                <Button variant="outline" size="sm" disabled={isArchived} onClick={() => {
                  overviewEditorRef.current?.flushPendingUpdate();
                  overviewEditorRef.current?.adoptContent(project.description ?? "");
                  overview.discard();
                  setComparing(false);
                }}>
                  {t(($) => $.workbench.overview_reload)}
                </Button>
              )}
              {(!conflict || comparing) && (
                <Button size="sm" disabled={isArchived} onClick={() => {
                  const latest = overviewEditorRef.current?.flushPendingUpdate() ?? draft.text;
                  if (latest !== null) void overview.retry(latest, conflict ? version : undefined);
                  setComparing(false);
                }}>
                  {conflict ? t(($) => $.workbench.overview_keep) : t(($) => $.workbench.overview_retry)}
                </Button>
              )}
            </div>
          </div>
        )}

        {/* Living Markdown Body */}
        <div className={cn("space-y-3", isArchived && "pointer-events-none opacity-75")}>
          <ContentEditor
            ref={overviewEditorRef}
            value={draft.text !== null && (draft.status !== "idle" || (draft.acknowledged ?? 0) > version)
              ? draft.text : project.description ?? ""}
            placeholder={t(($) => $.workbench.overview_placeholder)}
            enableSlashCommands
            slashCommandMode="blocks"
            showBlockHandles
            debounceMs={1500}
            deferUpdateDuringComposition
            flushPendingOnUnmount
            onUpdate={(md, base) => overview.edit(md, base, project)}
          />
          <div className="text-micro text-muted-foreground">
            {draft.status === "idle"
              ? t(($) => $.workbench.overview_synced_footer, { revision: version })
              : draft.status === "saving" ? t(($) => $.workbench.overview_saving) : null}
          </div>
        </div>

        {/* Bottom Section 1: Resources (native ObjectSection) */}
        <div className="border-t border-border/60 pt-5">
          <ProjectResourcesSection
            projectId={project.id}
            readOnly={isArchived}
            defaultOpen={false}
          />
        </div>

        {/* Bottom Section 2: Progress + View breakdown (native ObjectSection — pixel-identical heading to Resources) */}
        <div
          data-testid="project-overview-progress-section"
          className="border-t border-border/60 pt-5"
        >
          <ObjectSection
            collapsible
            defaultOpen
            title={t(($) => $.detail.section_progress)}
            action={
              progress.scope > 0 ? (
                <button
                  type="button"
                  data-testid="project-overview-breakdown-toggle"
                  aria-expanded={breakdownOpen}
                  onClick={() => setBreakdownOpen((prev) => !prev)}
                  className="-mr-1.5 inline-flex h-7 items-center gap-1 rounded-md px-1.5 text-caption text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground cursor-pointer"
                >
                  <span>
                    {breakdownOpen
                      ? t(($) => $.workbench.hide_breakdown)
                      : t(($) => $.workbench.view_breakdown)}
                  </span>
                  <ChevronRight
                    aria-hidden="true"
                    className={cn(
                      "!size-3 shrink-0 stroke-[2.5] transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                      breakdownOpen && "rotate-90",
                    )}
                  />
                </button>
              ) : undefined
            }
          >
            <div>
              <ProjectProgressSection project={project} readOnly={isArchived} />
              <PanelDisclosure open={breakdownOpen}>
                <div className="pt-4">
                  <div
                    data-testid="project-overview-breakdown-panel"
                    className="border-t border-border/50 pt-3"
                  >
                    <ProjectBreakdown project={project} onFilter={onBreakdownFilter} />
                  </div>
                </div>
              </PanelDisclosure>
            </div>
          </ObjectSection>
        </div>
      </div>
    </div>
  );
}
