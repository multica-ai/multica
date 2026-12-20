"use client";

import { useCallback, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useDefaultLayout } from "react-resizable-panels";
import {
  ArrowLeft,
  ArrowUpRight,
  CheckCircle2,
  FileText,
  FolderGit2,
  Layers,
  PanelRight,
  Plus,
  RefreshCw,
  Search,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@multica/ui/components/ui/resizable";
import { toast } from "sonner";
import { ApiError, api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { issueListOptions } from "@multica/core/issues/queries";
import { issueStatusCategory } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { projectKeys } from "@multica/core/projects/queries";
import { useModalStore } from "@multica/core/modals";
import type { Issue, Project, UpdateProjectRequest } from "@multica/core/types";
import { ContentEditor, type ContentEditorRef } from "../../editor";
import { IssueDetail } from "../../issues/components/issue-detail";
import { StatusIcon } from "../../issues/components/status-icon";
import {
  IssuePeekActionsContext,
  IssuePeekIdContext,
  IssuePeekPreferPlainClickContext,
  type IssuePeekActions,
} from "../../issues/surface/peek-context";
import { AppLink } from "../../navigation";
import { ProjectResourcesSection } from "./project-resources-section";
import { ProjectWorkbenchChat } from "./project-workbench-chat";

export const PROJECT_WORKBENCH_LAYOUT_ID = "multica_project_workbench_layout";

type WorkbenchRightTab = "issues" | "overview" | "resources";

interface ProjectWorkbenchProps {
  project: Project;
  onUpdate: (data: UpdateProjectRequest) => void;
  menu?: ReactNode;
}

/**
 * Dual-pane Project Workbench V0 (MUL-11612):
 * - Left pane: 1:1 Lead Agent chat bound to the Project
 * - Right pane: soft pill tabs (Issues [default] / Overview / Resources) +
 *   in-place IssueDetail without leaving the chat.
 */
export function ProjectWorkbench({ project, onUpdate, menu }: ProjectWorkbenchProps) {
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const qc = useQueryClient();
  const openModal = useModalStore((s) => s.open);
  const { colorOf: statusColorOf, iconOf: statusIconOf, labelOf: statusLabelOf } = useIssueStatuses(wsId);

  const [rightTab, setRightTab] = useState<WorkbenchRightTab>("issues");
  const [selectedIssueId, setSelectedIssueId] = useState<string | null>(null);
  const [rightPanelOpen, setRightPanelOpen] = useState(true);
  const [issueSearch, setIssueSearch] = useState("");
  const [issueFilter, setIssueFilter] = useState<"all" | "active" | "done">("all");
  const [swappingLead, setSwappingLead] = useState(false);
  const [overviewConflict, setOverviewConflict] = useState<{
    currentRevision: number;
    currentDescription: string;
  } | null>(null);

  const overviewEditorRef = useRef<ContentEditorRef>(null);

  const { defaultLayout, onLayoutChanged } = useDefaultLayout({
    id: PROJECT_WORKBENCH_LAYOUT_ID,
  });

  const { data: allIssues = [] } = useQuery(issueListOptions(wsId));

  const projectIssues = useMemo(
    () => allIssues.filter((i) => i.project_id === project.id),
    [allIssues, project.id],
  );

  const activeIssueCount = useMemo(
    () =>
      projectIssues.filter((i) => {
        const cat = issueStatusCategory(i);
        return cat !== "done" && cat !== "closed";
      }).length,
    [projectIssues],
  );

  const filteredIssues = useMemo(() => {
    const q = issueSearch.trim().toLowerCase();
    return projectIssues.filter((i) => {
      const cat = issueStatusCategory(i);
      const isDone = cat === "done" || cat === "closed";
      if (issueFilter === "active" && isDone) return false;
      if (issueFilter === "done" && !isDone) return false;
      if (!q) return true;
      return (
        i.identifier.toLowerCase().includes(q) ||
        i.title.toLowerCase().includes(q)
      );
    });
  }, [projectIssues, issueSearch, issueFilter]);

  const selectedIssue = useMemo<Issue | null>(
    () => projectIssues.find((i) => i.id === selectedIssueId) ?? allIssues.find((i) => i.id === selectedIssueId) ?? null,
    [allIssues, projectIssues, selectedIssueId],
  );

  const peekActions = useMemo<IssuePeekActions>(
    () => ({
      open: (issueId) => {
        setRightPanelOpen(true);
        setSelectedIssueId(issueId);
      },
      toggle: (issueId) => {
        setRightPanelOpen(true);
        setSelectedIssueId((prev) => (prev === issueId ? null : issueId));
      },
      close: () => setSelectedIssueId(null),
      publishColumns: () => {},
    }),
    [],
  );

  const handleSwapLeadAgent = useCallback(
    async (agentId: string) => {
      if (swappingLead || agentId === project.lead_agent_id) return;
      setSwappingLead(true);
      try {
        const updated = await api.updateProject(project.id, { lead_agent_id: agentId });
        qc.setQueryData(projectKeys.detail(wsId, project.id), updated);
        qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
        toast.success("Lead Agent switched");
      } catch (err) {
        toast.error(err instanceof Error ? err.message : "Failed to switch Lead Agent");
      } finally {
        setSwappingLead(false);
      }
    },
    [project.id, project.lead_agent_id, qc, swappingLead, wsId],
  );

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
            currentRevision: refreshed?.description_revision ?? (project.description_revision ?? 0) + 1,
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

  const isArchived = Boolean(project.archived_at);
  const sessionId = project.chat_session_id ?? "";

  const rightPane = (
    <section
      aria-label="Project workspace tabs"
      data-testid="project-workbench-right"
      className="flex h-full min-h-0 min-w-0 flex-col border-l border-border bg-page-canvas"
    >
      {selectedIssueId ? (
        <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col" data-testid="project-workbench-issue-detail">
          <IssueDetail
            key={selectedIssueId}
            issueId={selectedIssueId}
            variant="peek"
            defaultSidebarOpen={false}
            onDelete={() => setSelectedIssueId(null)}
            leadingAction={
              <button
                type="button"
                data-testid="project-workbench-back-btn"
                onClick={() => setSelectedIssueId(null)}
                className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
              >
                <ArrowLeft className="size-3.5" />
                <span>
                  {rightTab === "issues"
                    ? "Issues"
                    : rightTab === "overview"
                      ? "Overview"
                      : "Resources"}
                </span>
              </button>
            }
            trailingActions={
              <div className="flex items-center gap-0.5">
                {selectedIssue && (
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <AppLink
                          href={wsPaths.issueDetail(issueRouteRef(selectedIssue))}
                          aria-label="Open full page"
                          className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                        >
                          <ArrowUpRight className="size-3.5" />
                        </AppLink>
                      }
                    />
                    <TooltipContent side="bottom">Open full page</TooltipContent>
                  </Tooltip>
                )}
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <Button
                        variant="secondary"
                        size="icon-sm"
                        data-testid="project-workbench-toggle-right-btn"
                        aria-label="Hide project panel"
                        onClick={() => setRightPanelOpen(false)}
                      >
                        <PanelRight />
                      </Button>
                    }
                  />
                  <TooltipContent side="bottom">Hide project panel</TooltipContent>
                </Tooltip>
              </div>
            }
          />
        </div>
      ) : (
        <>
          {/* 48px Header — aligned pixel-for-pixel with left chat & IssueDetail peek */}
          <header className="flex h-12 shrink-0 items-center justify-between border-b px-3">
            <div className="flex items-center gap-1">
              {(
                [
                  {
                    id: "issues",
                    label: "Issues",
                    icon: CheckCircle2,
                    count: activeIssueCount > 0 ? activeIssueCount : undefined,
                  },
                  { id: "overview", label: "Overview", icon: FileText },
                  { id: "resources", label: "Resources", icon: FolderGit2 },
                ] as const
              ).map((tab) => {
                const Icon = tab.icon;
                const active = rightTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    data-testid={`project-workbench-tab-${tab.id}`}
                    onClick={() => setRightTab(tab.id)}
                    className={cn(
                      "inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-label transition-colors cursor-pointer",
                      active
                        ? "bg-surface-selected font-medium text-foreground"
                        : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                    )}
                  >
                    <Icon className="size-3.5 text-muted-foreground" />
                    <span>{tab.label}</span>
                    {"count" in tab && tab.count !== undefined && (
                      <span className="text-micro text-faint-foreground">{tab.count}</span>
                    )}
                  </button>
                );
              })}

              {!isArchived && (
                <button
                  type="button"
                  title="New issue"
                  data-testid="project-workbench-new-issue-btn"
                  onClick={() => openModal("create-issue", { projectId: project.id })}
                  className="ml-0.5 inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
                >
                  <Plus className="size-3.5" />
                </button>
              )}
            </div>

            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant="secondary"
                    size="icon-sm"
                    data-testid="project-workbench-toggle-right-btn"
                    aria-label="Hide project panel"
                    onClick={() => setRightPanelOpen(false)}
                  >
                    <PanelRight />
                  </Button>
                }
              />
              <TooltipContent side="bottom">Hide project panel</TooltipContent>
            </Tooltip>
          </header>

          {/* TAB 1: ISSUES (default) */}
          {rightTab === "issues" && (
            <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
              <div className="flex items-center justify-between gap-2 px-3 py-2.5">
                <div className="relative flex max-w-xs flex-1 items-center">
                  <Search className="pointer-events-none absolute left-2.5 size-3.5 text-faint-foreground" />
                  <input
                    type="text"
                    value={issueSearch}
                    data-testid="project-workbench-issues-search"
                    onChange={(e) => setIssueSearch(e.target.value)}
                    placeholder="Search issues..."
                    className="h-7 w-full rounded-md border border-border bg-surface pr-2.5 pl-8 text-caption text-foreground placeholder:text-faint-foreground focus:border-foreground/25 focus:outline-none"
                  />
                </div>

                <div className="flex items-center gap-1">
                  {(
                    [
                      { id: "all", label: "All" },
                      { id: "active", label: "Active" },
                      { id: "done", label: "Done" },
                    ] as const
                  ).map((f) => (
                    <button
                      key={f.id}
                      type="button"
                      onClick={() => setIssueFilter(f.id)}
                      className={cn(
                        "h-7 rounded-md px-2 text-caption transition-colors",
                        issueFilter === f.id
                          ? "bg-surface-selected font-medium text-foreground"
                          : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                      )}
                    >
                      {f.label}
                    </button>
                  ))}
                </div>
              </div>

              {filteredIssues.length === 0 ? (
                <div
                  data-testid="project-workbench-issues-empty"
                  className="flex flex-1 flex-col items-center justify-center px-6 text-center"
                >
                  <div className="flex size-9 items-center justify-center rounded-lg border border-border bg-surface text-muted-foreground">
                    <Layers className="size-4" />
                  </div>
                  <div className="mt-3 text-label font-medium text-foreground">
                    Nothing to track yet
                  </div>
                  <p className="mt-1 max-w-sm text-caption text-muted-foreground">
                    Tell the Lead Agent what you want to work on, or press + to create an issue here.
                  </p>
                </div>
              ) : (
                <div className="min-h-0 flex-1 overflow-y-auto border-t border-border/60 divide-y divide-border/70">
                  {filteredIssues.map((iss) => (
                    <button
                      key={iss.id}
                      type="button"
                      data-testid={`project-workbench-issue-row-${iss.identifier}`}
                      onClick={(e) => {
                        if (e.metaKey || e.ctrlKey) {
                          window.open(wsPaths.issueDetail(issueRouteRef(iss)), "_blank");
                          return;
                        }
                        setSelectedIssueId(iss.id);
                      }}
                      className="flex w-full items-center gap-2.5 px-4 py-2.5 text-left transition-colors hover:bg-surface-hover"
                    >
                      <StatusIcon
                        status={iss.status}
                        category={issueStatusCategory(iss) ?? undefined}
                        color={statusColorOf(iss.status)}
                        icon={statusIconOf(iss.status)}
                        className="size-3.5 shrink-0"
                      />
                      <span className="shrink-0 font-mono text-caption text-muted-foreground">
                        {iss.identifier}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-label text-foreground">
                        {iss.title}
                      </span>
                      <span className="shrink-0 text-caption text-faint-foreground">
                        {statusLabelOf(iss.status)}
                      </span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* TAB 2: OVERVIEW (Living Markdown Brief with OCC conflict banner) */}
          {rightTab === "overview" && (
            <div className="min-h-0 flex-1 overflow-y-auto px-6 py-6">
              <div className="mx-auto max-w-2xl space-y-4">
                {overviewConflict && (
                  <div
                    data-testid="project-overview-conflict-banner"
                    className="flex items-center justify-between gap-3 rounded-lg border border-border bg-surface px-3.5 py-2.5"
                  >
                    <div className="min-w-0 text-caption text-foreground">
                      Overview was updated elsewhere (v{overviewConflict.currentRevision}). Reload to avoid overwriting those changes.
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => setOverviewConflict(null)}
                        className="h-7 px-2 text-caption text-muted-foreground"
                      >
                        Dismiss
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
                        Reload
                      </Button>
                    </div>
                  </div>
                )}

                <div className={cn(isArchived && "pointer-events-none opacity-75")}>
                  <ContentEditor
                    key={`${project.id}-rev-${project.description_revision ?? 0}`}
                    ref={overviewEditorRef}
                    defaultValue={project.description ?? ""}
                    placeholder="Write goals, decisions, and durable context for this project..."
                    enableSlashCommands
                    slashCommandMode="blocks"
                    showBlockHandles
                    debounceMs={1500}
                    flushPendingOnUnmount
                    onUpdate={(md) => void handleOverviewSave(md)}
                  />
                </div>

                <div className="border-t border-border/70 pt-3 text-micro text-faint-foreground">
                  v{project.description_revision ?? 0} · Synced automatically to every dispatched issue
                </div>
              </div>
            </div>
          )}

          {/* TAB 3: RESOURCES */}
          {rightTab === "resources" && (
            <div className="min-h-0 flex-1 overflow-y-auto px-6 py-6">
              <div className="mx-auto max-w-2xl">
                <ProjectResourcesSection projectId={project.id} readOnly={isArchived} />
              </div>
            </div>
          )}
        </>
      )}
    </section>
  );

  return (
    <IssuePeekActionsContext.Provider value={peekActions}>
      <IssuePeekIdContext.Provider value={selectedIssueId}>
        <IssuePeekPreferPlainClickContext.Provider value={true}>
          <div
            data-mc="object-page"
            data-type="project"
            data-testid="project-workbench"
            className="flex h-full min-h-0 min-w-0 flex-1"
          >
            <ResizablePanelGroup
              orientation="horizontal"
              className="min-h-0 flex-1"
              defaultLayout={rightPanelOpen ? defaultLayout : undefined}
              onLayoutChanged={rightPanelOpen ? onLayoutChanged : undefined}
            >
              <ResizablePanel id="chat" defaultSize={rightPanelOpen ? 48 : 100} minSize={32}>
                <ProjectWorkbenchChat
                  project={project}
                  sessionId={sessionId}
                  onSwapLeadAgent={handleSwapLeadAgent}
                  swappingLead={swappingLead}
                  menu={menu}
                  rightPanelOpen={rightPanelOpen}
                  onToggleRightPanel={() => setRightPanelOpen((v) => !v)}
                />
              </ResizablePanel>
              {rightPanelOpen && (
                <>
                  <ResizableHandle />
                  <ResizablePanel id="workspace" defaultSize={52} minSize={30}>
                    {rightPane}
                  </ResizablePanel>
                </>
              )}
            </ResizablePanelGroup>
          </div>
        </IssuePeekPreferPlainClickContext.Provider>
      </IssuePeekIdContext.Provider>
    </IssuePeekActionsContext.Provider>
  );
}
