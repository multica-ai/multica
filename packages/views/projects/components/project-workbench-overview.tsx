"use client";

import { useCallback, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  RefreshCw,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { ApiError, api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  PROJECT_PRIORITY_ORDER,
  PROJECT_STATUS_CONFIG,
  PROJECT_STATUS_ORDER,
} from "@multica/core/projects/config";
import { projectKeys, projectProgressOptions } from "@multica/core/projects/queries";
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

const INLINE_PROPERTY_TRIGGER =
  "inline-flex h-7 min-w-0 items-center gap-1.5 rounded-md px-2 text-caption text-foreground transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 cursor-pointer";

const GRID_PROPERTY_TRIGGER =
  "flex min-w-0 items-center gap-1.5 rounded-sm text-caption text-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 cursor-pointer";

interface ProjectWorkbenchOverviewProps {
  project: Project;
  onUpdate: (data: UpdateProjectRequest) => void;
  onStatusChange: (status: ProjectStatus) => void;
  onOpenWorkflow: () => void;
  onBreakdownFilter: (filter: BreakdownFilter) => void;
  /** Full-width expanded view allows a slightly wider reading column. */
  expanded?: boolean;
}

/**
 * Unified Project Overview shared by dual-pane and expanded full-width modes:
 * - Title + inline core properties (Status, Project Lead, Due date)
 * - Collapsible "More properties" 2-column grid (Priority, Start date, Access, Workflow)
 * - Living Markdown Overview editor with optimistic-concurrency conflict guard
 * - Bottom Resources + Progress sections (with inline "View breakdown >" toggle)
 * - No persistent properties sidebar and no "Recent activity" block.
 */
export function ProjectWorkbenchOverview({
  project,
  onUpdate,
  onStatusChange,
  onOpenWorkflow,
  onBreakdownFilter,
  expanded = false,
}: ProjectWorkbenchOverviewProps) {
  const { t } = useT("projects");
  const { t: tIssues } = useT("issues");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const { getActorName } = useActorName();
  const statusLabels = useProjectStatusLabels();
  const priorityLabels = useProjectPriorityLabels();
  const formatRelativeDate = useFormatRelativeDate();

  const [morePropertiesOpen, setMorePropertiesOpen] = useState(false);
  const [progressOpen, setProgressOpen] = useState(true);
  const [breakdownOpen, setBreakdownOpen] = useState(false);
  const [overviewConflict, setOverviewConflict] = useState<{
    currentRevision: number;
    currentDescription: string;
  } | null>(null);

  const overviewEditorRef = useRef<ContentEditorRef>(null);

  const { data: progressDetail } = useQuery(projectProgressOptions(wsId, project.id));
  const progress = progressDetail?.progress ?? getProjectProgress(project);

  const isArchived = Boolean(project.archived_at);

  const handleOverviewSave = useCallback(
    async (md: string) => {
      const nextDesc = md.trim() ? md : null;
      if (nextDesc === (project.description ?? null)) return;
      try {
        const updated = await api.updateProject(project.id, {
          description: nextDesc,
          expected_description_revision: project.description_revision ?? 0,
        });
        setOverviewConflict(null);
        qc.setQueryData(projectKeys.detail(wsId, project.id), updated);
      } catch (err) {
        if (err instanceof ApiError && err.status === 409) {
          const refreshed = await api.getProject(project.id).catch(() => null);
          setOverviewConflict({
            currentRevision:
              refreshed?.description_revision ?? (project.description_revision ?? 0) + 1,
            currentDescription: refreshed?.description ?? "",
          });
          if (refreshed) {
            qc.setQueryData(projectKeys.detail(wsId, project.id), refreshed);
          }
          return;
        }
        onUpdate({ description: nextDesc });
      }
    },
    [onUpdate, project.description, project.description_revision, project.id, qc, wsId],
  );

  return (
    <div
      data-testid="project-workbench-overview"
      className="@container/workbench-overview min-h-0 flex-1 overflow-y-auto px-6 py-5 [scrollbar-gutter:stable_both-edges]"
    >
      <div className={cn("mx-auto space-y-5", expanded ? "max-w-3xl" : "max-w-2xl")}>
        {/* Title + Inline Core Properties */}
        <div className="space-y-2.5">
          <h2 className="text-title font-semibold tracking-tight text-foreground">
            {project.title}
          </h2>

          <div
            data-testid="project-overview-core-properties"
            className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1.5 border-b border-border/60 pb-3"
          >
            <div className="flex min-w-0 flex-wrap items-center gap-1">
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

              <span className="text-border select-none" aria-hidden="true">
                ·
              </span>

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
                      <span className="text-muted-foreground">
                        {t(($) => $.lead.no_lead)}
                      </span>
                    )}
                  </button>
                )}
              />

              <span className="text-border select-none" aria-hidden="true">
                ·
              </span>

              {/* Due date */}
              <div className="inline-flex h-7 items-center rounded-md px-1.5 hover:bg-surface-hover">
                <ProjectDueDatePicker dueDate={project.due_date} onUpdate={onUpdate} />
              </div>
            </div>

            <button
              type="button"
              data-testid="project-overview-more-properties-toggle"
              aria-expanded={morePropertiesOpen}
              onClick={() => setMorePropertiesOpen((prev) => !prev)}
              className="inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
            >
              <span>{t(($) => $.workbench.more_properties)}</span>
              {morePropertiesOpen ? (
                <ChevronUp className="size-3.5" />
              ) : (
                <ChevronDown className="size-3.5" />
              )}
            </button>
          </div>

          {/* Collapsible More Properties 2-column grid */}
          {morePropertiesOpen && (
            <div
              data-testid="project-overview-more-properties-panel"
              className="grid grid-cols-1 gap-x-6 gap-y-2.5 rounded-lg border border-border/70 bg-surface/50 px-3.5 py-3 @min-[480px]/workbench-overview:grid-cols-2"
            >
              {/* Priority */}
              <div className="flex min-h-7 items-center gap-3">
                <span className="w-20 shrink-0 text-caption text-muted-foreground">
                  {t(($) => $.table.priority)}
                </span>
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

              {/* Start date */}
              <div className="flex min-h-7 items-center gap-3">
                <span className="w-20 shrink-0 text-caption text-muted-foreground">
                  {t(($) => $.detail.prop_start_date)}
                </span>
                <div className="min-w-0 flex-1">
                  <ProjectStartDatePicker startDate={project.start_date} onUpdate={onUpdate} />
                </div>
              </div>

              {/* Access */}
              <div className="flex min-h-7 items-center gap-3">
                <span className="w-20 shrink-0 text-caption text-muted-foreground">
                  {t(($) => $.access.label)}
                </span>
                <div className="min-w-0 flex-1">
                  <ProjectAccessControl project={project} />
                </div>
              </div>

              {/* Workflow */}
              <div className="flex min-h-7 items-center gap-3">
                <span className="w-20 shrink-0 text-caption text-muted-foreground">
                  {tIssues(($) => $.workflows.project.label)}
                </span>
                <div className="min-w-0 flex-1">
                  <ProjectWorkflowControl project={project} onOpen={onOpenWorkflow} />
                </div>
              </div>

              {/* Archived (when applicable) */}
              {project.archived_at && (
                <div className="flex min-h-7 items-center gap-3 @min-[480px]/workbench-overview:col-span-2">
                  <span className="w-20 shrink-0 text-caption text-muted-foreground">
                    {t(($) => $.archive.prop_label)}
                  </span>
                  <div className="flex min-w-0 items-center gap-1.5 text-caption text-foreground">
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
          )}
        </div>

        {/* Optimistic-concurrency conflict banner */}
        {overviewConflict && (
          <div
            data-testid="project-overview-conflict-banner"
            className="flex items-center justify-between gap-3 rounded-lg border border-border bg-surface px-3.5 py-2.5"
          >
            <div className="min-w-0 text-caption text-foreground">
              {t(($) => $.workbench.overview_conflict, {
                revision: overviewConflict.currentRevision,
              })}
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setOverviewConflict(null)}
                className="h-7 px-2 text-caption text-muted-foreground"
              >
                {t(($) => $.workbench.overview_dismiss)}
              </Button>
              <Button
                size="sm"
                onClick={() => {
                  setOverviewConflict(null);
                  qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, project.id) });
                }}
                className="h-7 gap-1 px-2.5 text-caption"
              >
                <RefreshCw className="size-3" />
                {t(($) => $.workbench.overview_reload)}
              </Button>
            </div>
          </div>
        )}

        {/* Living Markdown Body */}
        <div className={cn("space-y-3", isArchived && "pointer-events-none opacity-75")}>
          <ContentEditor
            key={`${project.id}-rev-${project.description_revision ?? 0}`}
            ref={overviewEditorRef}
            defaultValue={project.description ?? ""}
            placeholder={t(($) => $.workbench.overview_placeholder)}
            enableSlashCommands
            slashCommandMode="blocks"
            showBlockHandles
            debounceMs={1500}
            flushPendingOnUnmount
            onUpdate={(md) => void handleOverviewSave(md)}
          />
          <div className="text-micro text-faint-foreground">
            {t(($) => $.workbench.overview_synced_footer, {
              revision: project.description_revision ?? 0,
            })}
          </div>
        </div>

        {/* Bottom Section 1: Resources */}
        <div className="border-t border-border/60 pt-4">
          <ProjectResourcesSection
            projectId={project.id}
            readOnly={isArchived}
            defaultOpen={false}
          />
        </div>

        {/* Bottom Section 2: Progress + View breakdown */}
        <div
          data-testid="project-overview-progress-section"
          className="border-t border-border/60 pt-4 space-y-3"
        >
          <div className="flex items-center justify-between gap-2">
            <button
              type="button"
              aria-expanded={progressOpen}
              onClick={() => setProgressOpen((prev) => !prev)}
              className="inline-flex items-center gap-1.5 text-label font-medium text-foreground transition-colors hover:text-foreground/80 cursor-pointer"
            >
              {progressOpen ? (
                <ChevronDown className="size-3.5 text-muted-foreground" />
              ) : (
                <ChevronRight className="size-3.5 text-muted-foreground" />
              )}
              <span>{t(($) => $.detail.section_progress)}</span>
            </button>

            {progressOpen && progress.scope > 0 && (
              <button
                type="button"
                data-testid="project-overview-breakdown-toggle"
                aria-expanded={breakdownOpen}
                onClick={() => setBreakdownOpen((prev) => !prev)}
                className="inline-flex items-center gap-1 text-caption text-muted-foreground transition-colors hover:text-foreground cursor-pointer"
              >
                <span>
                  {breakdownOpen
                    ? t(($) => $.workbench.hide_breakdown)
                    : t(($) => $.workbench.view_breakdown)}
                </span>
                {breakdownOpen ? (
                  <ChevronDown className="size-3.5" />
                ) : (
                  <ChevronRight className="size-3.5" />
                )}
              </button>
            )}
          </div>

          {progressOpen && (
            <div className="space-y-4">
              <ProjectProgressSection project={project} readOnly={isArchived} />
              {breakdownOpen && (
                <div
                  data-testid="project-overview-breakdown-panel"
                  className="border-t border-border/50 pt-3"
                >
                  <ProjectBreakdown project={project} onFilter={onBreakdownFilter} />
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
