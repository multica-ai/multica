"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Archive,
  ArrowLeft,
  ArrowDown,
  ArrowUp,
  GripVertical,
  Lock,
  MoreHorizontal,
  Pencil,
  Plus,
  Zap,
} from "@multica/ui/icons";
import { toast } from "sonner";
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  SortableContext,
  arrayMove,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { useWorkspaceId } from "@multica/core/hooks";
import { useAuthStore } from "@multica/core/auth";
import { derivePRMergeStatus } from "@multica/core/github";
import { useCurrentWorkspace } from "@multica/core/paths";
import { issueStatusArchiveConflictCount, createIssueStatusListStore } from "@multica/core/issue-statuses";
import { baselineFromQuery } from "@multica/core/issue-views/baseline";
import { IssueSurfaceWithStore } from "../../issues/surface/issue-surface";
import { memberListOptions } from "@multica/core/workspace/queries";
import {
  canConfigureStatusParking,
  isIssueStatusEntryParked,
  issueStatusColor,
  compareIssueStatusEntries,
  issueStatusListOptions,
  normalizeIssueStatusCategory,
} from "@multica/core/issue-statuses/queries";
import {
  useArchiveIssueStatus,
  useCreateIssueStatus,
  useReorderIssueStatuses,
  useUpdateIssueStatus,
} from "@multica/core/issue-statuses/mutations";
import { ALL_STATUSES } from "@multica/core/issues/config";
import type {
  BuiltInIssueStatus,
  IssueStatusCategory,
  IssueStatusEntry,
  IssueStatusIcon,
} from "@multica/core/types";
import { ISSUE_STATUS_ICONS } from "@multica/core/types/issue-status";
import { isImeComposing } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Label as FieldLabel } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { ColorPicker, COLOR_PICKER_PRESETS } from "../../common/color-picker";
import { StatusIcon } from "../../issues/components/status-icon";
import { useStatusLabel } from "../../issues/utils/status-label";
import { useT } from "../../i18n";
import { AppLink, useNavigation } from "../../navigation";
import {
  SettingsReadOnlyNotice,
  SettingsTab,
} from "./settings-layout";
import { settingsHref } from "./settings-navigation";

/**
 * Workspace issue status catalog management (MUL-6243).
 *
 * The page is organised by CATEGORY rather than as one flat list, because a
 * category is the stable lifecycle group users scan. Concrete built-ins keep
 * their distinct automation behavior inside those groups: In Progress, In
 * Review, and Blocked all appear under Started without becoming one status.
 *
 * Every active status can be ordered within its category. Built-in definitions
 * remain locked; moving their display position does not change automation.
 *
 * The chrome is deliberately thin (MUL-6422): one bordered workflow list,
 * muted group headers, and row-level actions revealed only where available.
 */

interface StatusDraft {
  name: string;
  description: string;
  category: IssueStatusCategory;
  color: string;
  icon: IssueStatusIcon | "";
  parksAgent: boolean;
}

/** Built-ins whose note says what moving an issue there does; the rest only restate the name. */
const BEHAVIOR_STATUSES = new Set<string>(["backlog", "todo", "in_review"]);

/**
 * The English descriptions the server seeds on built-ins (migration 339 and
 * the workspace seed queries; new workspaces get the auto-start backlog text).
 * A built-in still holding one shows the localized note instead; any other
 * text was written by an admin.
 */
const SEEDED_BUILT_IN_DESCRIPTIONS: Record<string, readonly string[]> = {
  backlog: [
    "Parked. Assigning an issue here never starts an agent run.",
    "Unstarted. Assigning an agent or squad here starts work right away.",
  ],
  todo: ["Queued for work. Moving an issue here starts the assigned agent."],
  in_progress: ["Actively being worked on."],
  in_review: ["Work delivered, waiting on human review. Finalizes the autopilot run."],
  done: ["Completed."],
  blocked: ["Stalled on an external dependency."],
  cancelled: ["Decided not to do."],
};

const EMPTY_DRAFT: StatusDraft = {
  name: "",
  description: "",
  category: "unstarted",
  color: COLOR_PICKER_PRESETS[6]!,
  icon: "",
  parksAgent: false,
};

/**
 * The status library. Rendered as its own settings tab, or `embedded` under
 * Settings → Workflows (MUL-7420), where each row also says how many
 * workflows use the status.
 */
export function IssueStatusesTab({
  embedded,
  workflowUsage,
}: {
  embedded?: { title: string };
  workflowUsage?: (statusKey: string) => number;
} = {}) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const navigation = useNavigation();

  const [showArchived, setShowArchived] = useState(false);
  const [createCategory, setCreateCategory] = useState<IssueStatusCategory | null>(null);
  const [editing, setEditing] = useState<IssueStatusEntry | null>(null);
  const [pendingArchive, setPendingArchive] = useState<IssueStatusEntry | null>(null);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [inspection, setInspection] = useState<{ workspaceId: string; status: IssueStatusEntry } | null>(null);
  const [inspectionOpen, setInspectionOpen] = useState(false);

  const { data: statuses = [], isLoading } = useQuery(issueStatusListOptions(wsId));
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const currentUser = useAuthStore((s) => s.user);
  const myRole = useMemo(() => {
    if (!currentUser) return null;
    return members.find((m) => m.user_id === currentUser.id)?.role ?? null;
  }, [members, currentUser]);
  const isAdmin = myRole === "owner" || myRole === "admin";
  // The status a merge moves issues to is set on the Code page (MUL-7726);
  // its row carries a badge linking there.
  const mergeTarget = derivePRMergeStatus(useCurrentWorkspace());
  const mergeSettingsHref = settingsHref(navigation.pathname, navigation.searchParams, "code", {
    section: "pr-merge-status",
  });

  const groups = useMemo(
    () =>
      ALL_STATUSES.map((category) => {
        const inCategory = statuses.filter(
          (status) => normalizeIssueStatusCategory(status.category) === category,
        );
        return {
          category,
          // Archived rows are hidden behind a toggle rather than dropped: an
          // admin needs to see what a lingering status on an old issue is.
          entries: inCategory.filter((s) => showArchived || !s.archived_at)
            .sort(compareIssueStatusEntries),
        };
      }),
    [statuses, showArchived],
  );

  const archivedCount = statuses.filter((s) => !s.is_system && s.archived_at).length;

  const viewIssues = (status: IssueStatusEntry) => {
    setArchiveOpen(false);
    setInspection({ workspaceId: wsId, status });
    setInspectionOpen(true);
  };

  // Offered only once the workspace has something archived. A permanently
  // disabled "Show archived (0)" is a control that can never do anything.
  const archivedToggle = archivedCount > 0 ? (
    <label className="flex items-center justify-end gap-2 text-caption text-muted-foreground">
      {t(($) => $.issue_statuses.show_archived, { count: archivedCount })}
      <Switch checked={showArchived} onCheckedChange={setShowArchived} />
    </label>
  ) : undefined;

  const body = (
    <>
      {myRole && !isAdmin ? <SettingsReadOnlyNotice wsId={wsId} /> : null}
      <div className="space-y-4">
        {embedded && archivedToggle}

        {isLoading ? (
          <div className="rounded-lg border border-surface-border bg-card px-4 py-12 text-center text-body text-muted-foreground">
            {t(($) => $.issue_statuses.loading)}
          </div>
        ) : (
          // The four categories are sections of a single
          // workflow, and separate borders made them read as unrelated
          // settings.
          <div className="overflow-hidden rounded-lg border border-surface-border bg-card">
            {groups.map((group, groupIndex) => (
              <CategorySection
                key={`${wsId}:${group.category}`}
                category={group.category}
                entries={group.entries}
                showAutoStartHeader={groupIndex === 0}
                canManage={isAdmin}
                workflowUsage={workflowUsage}
                mergeTarget={mergeTarget}
                mergeSettingsHref={mergeSettingsHref}
                onCreate={() => setCreateCategory(group.category)}
                onEdit={(entry) => setEditing(entry)}
                onArchive={(entry) => {
                  setPendingArchive(entry); setArchiveOpen(true);
                }}
                onViewIssues={viewIssues}
              />
            ))}
          </div>
        )}
        {!isLoading && (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.issue_statuses.auto_start_safety_note)}
          </p>
        )}
      </div>

      <StatusEditorDialog
        open={createCategory !== null}
        onOpenChange={(open) => !open && setCreateCategory(null)}
        category={createCategory}
      />
      <StatusEditorDialog
        open={Boolean(editing)}
        onOpenChange={(open) => !open && setEditing(null)}
        category={
          editing ? normalizeIssueStatusCategory(editing.category) : null
        }
        status={editing}
      />
      <ArchiveStatusDialog open={archiveOpen && pendingArchive?.workspace_id === wsId} status={pendingArchive} onClose={() => setArchiveOpen(false)} onViewIssues={viewIssues} />
      <Dialog open={inspectionOpen && inspection?.workspaceId === wsId} onOpenChange={setInspectionOpen} onOpenChangeComplete={(open) => !open && setInspection(null)}>
        <DialogContent className="flex h-[85%] flex-col overflow-hidden sm:max-w-6xl">
          {inspection?.workspaceId === wsId && <StatusIssueInspection key={`${wsId}:${inspection.status.key}`} status={inspection.status} onClose={() => setInspectionOpen(false)} />}
        </DialogContent>
      </Dialog>
    </>
  );

  return embedded ? (
    <section id="status-library" className="space-y-4">
      <h3 className="text-title-sm font-semibold">{embedded.title}</h3>
      {body}
    </section>
  ) : (
    <SettingsTab
      title={t(($) => $.page.tabs.issue_statuses)}
      description={isAdmin ? t(($) => $.issue_statuses.reorder_hint) : undefined}
      scope="workspace"
      actions={archivedToggle}
    >
      {body}
    </SettingsTab>
  );
}

function CategorySection({
  category,
  entries,
  showAutoStartHeader,
  canManage,
  workflowUsage,
  mergeTarget,
  mergeSettingsHref,
  onCreate,
  onEdit,
  onArchive,
  onViewIssues,
}: {
  category: IssueStatusCategory;
  entries: IssueStatusEntry[];
  showAutoStartHeader: boolean;
  canManage: boolean;
  /** Badge the built-in Done row: PR auto-complete writes that status. */
  workflowUsage?: (statusKey: string) => number;
  mergeTarget: string;
  mergeSettingsHref: string;
  onCreate: () => void;
  onEdit: (status: IssueStatusEntry) => void;
  onArchive: (status: IssueStatusEntry) => void;
  onViewIssues: (status: IssueStatusEntry) => void;
}) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const reorder = useReorderIssueStatuses();
  const saving = useRef(false);

  // Local order so the drag reads as instant even before the optimistic cache
  // write settles; resynced whenever the server list changes.
  const [order, setOrder] = useState(entries);
  useEffect(() => setOrder(entries), [entries]);

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );

  const move = (from: number, to: number) => {
    if (!canManage || saving.current || from < 0 || to < 0 || from === to ||
      !order[from] || !order[to] || order[from].archived_at || order[to].archived_at) return;
    const next = arrayMove(order, from, to);
    saving.current = true;
    setOrder(next);
    // ACTIVE rows only. With "show archived" on, `order` also holds archived
    // rows; sending those made the server reject the request, and before the
    // write became atomic that rejection landed AFTER the active rows had
    // already been reordered. Archived rows are frozen, so their absence from
    // the payload is also what the user sees.
    reorder.mutate(
      { category, ordered: next.filter((entry) => !entry.archived_at) },
      {
        onError: (error) => {
          setOrder(entries);
          toast.error(
            error instanceof Error ? error.message : t(($) => $.issue_statuses.reorder_failed),
          );
        },
        onSettled: () => { saving.current = false; },
      },
    );
  };
  const handleDragEnd = ({ active, over }: DragEndEvent) => {
    if (!over) return;
    move(order.findIndex((s) => s.id === active.id), order.findIndex((s) => s.id === over.id));
  };

  // Only rows that can actually move are draggable. A single active status has
  // nothing to swap with, and archived rows are frozen.
  const sortableIds = order.filter((s) => !s.archived_at).map((s) => s.id);
  const canReorder = canManage && sortableIds.length > 1;

  return (
    <section
      aria-labelledby={`issue-status-category-${category}`}
      aria-busy={reorder.isPending}
      className="border-b border-surface-border last:border-b-0"
    >
      {/* Label plus the one action the header owns. The category glyph is the
          same glyph the built-in row renders directly below it, so it said
          nothing the eye had not already read. */}
      <div className="flex items-center gap-2 bg-muted/20 px-4 py-1.5">
        <h3
          id={`issue-status-category-${category}`}
          className="text-caption font-medium text-muted-foreground"
        >
          {t(($) => $.issue_statuses.category_labels[category])}
        </h3>
        {showAutoStartHeader && (
          <span className="ml-auto text-micro font-medium text-muted-foreground">
            {t(($) => $.issue_statuses.auto_start_column)}
          </span>
        )}
        {canManage && (
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className={`shrink-0 [@media(pointer:coarse)]:size-11 ${showAutoStartHeader ? "" : "ml-auto"}`}
                  aria-label={`${t(($) => $.issue_statuses.add)}: ${t(($) => $.issue_statuses.category_labels[category])}`}
                  onClick={onCreate}
                >
                  <Plus className="size-4" />
                </Button>
              }
            />
            <TooltipContent>{t(($) => $.issue_statuses.add)}</TooltipContent>
          </Tooltip>
        )}
      </div>

      <div className="divide-y divide-surface-border">
        <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={handleDragEnd}>
          <SortableContext items={sortableIds} strategy={verticalListSortingStrategy}>
            {order.map((entry, index) => {
              const activeIndex = sortableIds.indexOf(entry.id);
              const canMove = canReorder && !reorder.isPending && activeIndex >= 0;
              return (
                <StatusRow
                  key={entry.id}
                  entry={entry}
                  mergeBadgeHref={entry.key === mergeTarget && !entry.archived_at ? mergeSettingsHref : null}
                  label={entry.is_system ? labelOf(entry.key) : entry.name}
                  description={!entry.is_system || (entry.description && !SEEDED_BUILT_IN_DESCRIPTIONS[entry.key]?.includes(entry.description))
                    ? entry.description
                    : workflowUsage && !BEHAVIOR_STATUSES.has(entry.key)
                      ? ""
                      : entry.key === "backlog" && !isIssueStatusEntryParked(entry.key, entry)
                        ? t(($) => $.issue_statuses.built_in_descriptions.backlog_auto_start)
                        : t(($) => $.issue_statuses.built_in_descriptions[entry.key as BuiltInIssueStatus])}
                  canManage={canManage}
                  workflowUsage={entry.is_system ? undefined : workflowUsage?.(entry.key)}
                  showKey={Boolean(workflowUsage)}
                  canReorder={canReorder && !entry.archived_at}
                  isReordering={reorder.isPending}
                  onEdit={() => onEdit(entry)}
                  onArchive={() => onArchive(entry)}
                  onViewIssues={() => onViewIssues(entry)}
                  onMoveUp={canMove && activeIndex > 0
                    ? () => move(index, order.findIndex((s) => s.id === sortableIds[activeIndex - 1]))
                    : undefined}
                  onMoveDown={canMove && activeIndex < sortableIds.length - 1
                    ? () => move(index, order.findIndex((s) => s.id === sortableIds[activeIndex + 1]))
                    : undefined}
                />
              );
            })}
          </SortableContext>
        </DndContext>
      </div>
    </section>
  );
}

function StatusRow({
  entry,
  mergeBadgeHref,
  label,
  description,
  canManage,
  workflowUsage,
  showKey,
  canReorder,
  isReordering,
  onEdit,
  onArchive,
  onViewIssues,
  onMoveUp,
  onMoveDown,
}: {
  entry: IssueStatusEntry;
  /** Where the "set when PRs merge" badge links, or null for no badge. */
  mergeBadgeHref: string | null;
  label: string;
  description: string;
  canManage: boolean;
  /** How many workflows list a custom status; undefined for built-ins and outside Workflows. */
  workflowUsage?: number;
  showKey: boolean;
  canReorder: boolean;
  isReordering: boolean;
  onEdit: () => void;
  onArchive: () => void;
  onViewIssues: () => void;
  onMoveUp?: () => void;
  onMoveDown?: () => void;
}) {
  const { t } = useT("settings");
  const updateStatus = useUpdateIssueStatus();
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: entry.id,
    disabled: !canReorder || isReordering,
  });

  const archived = Boolean(entry.archived_at);
  const category = normalizeIssueStatusCategory(entry.category) ?? "unstarted";
  const isTerminal = category === "done" || category === "closed";
  const parked = isIssueStatusEntryParked(entry.key, entry);
  const autoStartEnabled = !isTerminal && !parked;
  const configurable = canConfigureStatusParking(entry);
  const canToggleAutoStart = configurable && canManage && !archived;

  const autoStartTooltip = isTerminal
    ? t(($) => $.issue_statuses.auto_start_locked_terminal)
    : !configurable
      ? entry.key === "todo"
        ? t(($) => $.issue_statuses.auto_start_locked_todo)
        : t(($) => $.issue_statuses.auto_start_locked_builtin)
      : autoStartEnabled
        ? t(($) => $.issue_statuses.auto_start_on_hint)
        : t(($) => $.issue_statuses.auto_start_off_hint);

  const handleToggleAutoStart = (checked: boolean) => {
    if (!canToggleAutoStart || updateStatus.isPending) return;
    updateStatus.mutate(
      { id: entry.id, parks_agent: !checked },
      {
        onError: (error) => {
          toast.error(
            error instanceof Error && error.message
              ? error.message
              : t(($) => $.issue_statuses.auto_start_update_failed),
          );
        },
      },
    );
  };

  return (
    <div
      ref={setNodeRef}
      style={{ transform: CSS.Transform.toString(transform), transition }}
      className={`group/row relative flex min-h-12 items-center gap-2 bg-card py-2 pl-2 pr-4 motion-reduce:transition-none! ${isDragging ? "z-10 shadow-surface" : ""} ${archived ? "opacity-60" : ""}`}
    >
      {canReorder ? (
        <TooltipHint label={t(($) => $.issue_statuses.actions.reorder, { name: label })}>
          <button
            type="button"
            disabled={isReordering}
            aria-label={t(($) => $.issue_statuses.actions.reorder, { name: label })}
            className="flex size-6 shrink-0 touch-none items-center justify-center rounded-md cursor-grab text-muted-foreground focus-visible:outline-2 focus-visible:outline-ring active:cursor-grabbing [@media(pointer:coarse)]:size-11"
            {...attributes}
            {...listeners}
          >
            <GripVertical className="size-4" />
          </button>
        </TooltipHint>
      ) : <span className="size-6 shrink-0 [@media(pointer:coarse)]:size-11" />}
      <StatusIcon
        status={entry.key}
        category={normalizeIssueStatusCategory(entry.category) ?? "unstarted"}
        color={issueStatusColor(entry)}
        icon={entry.icon}
        className="size-4"
      />
      {/* Name over description, the way the row is read. The old layout pinned
          the description to the far right, which left a column of em dashes on
          every status nobody had described. */}
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-body font-medium">{label}</span>
          {showKey && entry.is_system && (
            <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
              {t(($) => $.issue_statuses.builtin_badge)}
            </span>
          )}
          {showKey && (
            <span className="shrink-0 font-mono text-caption text-muted-foreground">{entry.key}</span>
          )}
          {mergeBadgeHref && (
            <AppLink
              href={mergeBadgeHref}
              className="inline-flex shrink-0 items-center gap-1 rounded-md bg-info/10 px-1.5 py-0.5 text-micro font-medium text-info transition-colors hover:bg-info/15 focus-visible:outline-2 focus-visible:outline-ring"
            >
              <Zap className="size-3" aria-hidden="true" />
              {t(($) => $.issue_statuses.pr_auto_complete_badge)}
            </AppLink>
          )}
          {archived && (
            <Tooltip>
              <TooltipTrigger
                render={
                  <span className="shrink-0 rounded-full bg-muted/60 px-1.5 py-0.5 text-micro text-muted-foreground">
                    {t(($) => $.issue_statuses.archived_badge)}
                  </span>
                }
              />
              <TooltipContent>{t(($) => $.issue_statuses.archived_hint)}</TooltipContent>
            </Tooltip>
          )}
        </div>
        {description && (
          <p className="truncate text-caption text-muted-foreground">{description}</p>
        )}
      </div>
      {workflowUsage !== undefined && !archived && (
        <span className="shrink-0 text-caption text-muted-foreground">
          {workflowUsage > 0
            ? t(($) => $.issue_statuses.workflow_usage, { count: workflowUsage })
            : t(($) => $.issue_statuses.workflow_usage_none)}
        </span>
      )}
      {!archived && (
        <Tooltip>
          <TooltipTrigger
            render={
              <div className="flex shrink-0 items-center gap-1.5">
                {!configurable && (
                  <Lock className="size-3 text-faint-foreground" aria-hidden="true" />
                )}
                <Switch
                  size="sm"
                  checked={autoStartEnabled}
                  disabled={!canToggleAutoStart || updateStatus.isPending}
                  onCheckedChange={handleToggleAutoStart}
                  aria-label={t(($) => $.issue_statuses.auto_start_toggle_aria, { name: label })}
                />
              </div>
            }
          />
          <TooltipContent className="max-w-64">{autoStartTooltip}</TooltipContent>
        </Tooltip>
      )}
      {archived && <StatusIssuesButton variant="outline" onClick={onViewIssues} />}
      {canManage && !archived && (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <IconButton
                variant="ghost"
                size="icon-sm"
                label={t(($) => $.issue_statuses.actions.open, { name: label })}
                className="shrink-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 data-popup-open:opacity-100 [@media(hover:hover)]:opacity-0 [@media(pointer:coarse)]:size-11 [@media(pointer:coarse)]:opacity-100"
              >
                <MoreHorizontal className="size-4" />
              </IconButton>
            }
          />
          <DropdownMenuContent align="end">
            <DropdownMenuItem disabled={!onMoveUp} onClick={onMoveUp}>
              <ArrowUp className="size-4" />
              {t(($) => $.issue_statuses.actions.move_up)}
            </DropdownMenuItem>
            <DropdownMenuItem disabled={!onMoveDown} onClick={onMoveDown}>
              <ArrowDown className="size-4" />
              {t(($) => $.issue_statuses.actions.move_down)}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            {/* Built-ins drive system behavior, so their definition is locked
                apart from the description. Say so where the actions are
                instead of offering them and refusing afterwards. */}
            <DropdownMenuItem onClick={onEdit}>
              <Pencil className="size-4" />
              {t(($) => $.issue_statuses.actions.edit)}
            </DropdownMenuItem>
            <DropdownMenuItem variant="destructive" disabled={entry.is_system} onClick={onArchive}>
              <Archive className="size-4" />
              {t(($) => $.issue_statuses.actions.archive)}
            </DropdownMenuItem>
            {entry.is_system && (
              <p className="flex max-w-64 gap-1.5 px-2 pb-1 pt-1.5 text-caption leading-4 text-muted-foreground">
                <Lock className="mt-0.5 size-3 shrink-0" aria-hidden="true" />
                {t(($) => $.issue_statuses.built_in_locked)}
              </p>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </div>
  );
}

function StatusEditorDialog({
  open,
  onOpenChange,
  category,
  status,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  category: IssueStatusCategory | null;
  status?: IssueStatusEntry | null;
}) {
  const { t } = useT("settings");
  const create = useCreateIssueStatus();
  const update = useUpdateIssueStatus();
  const [draft, setDraft] = useState<StatusDraft>(EMPTY_DRAFT);
  const [iconChanged, setIconChanged] = useState(false);

  const categoryItems = ALL_STATUSES.map((c) => ({
    value: c,
    label: t(($) => $.issue_statuses.category_labels[c]),
  }));

  useEffect(() => {
    if (!open) return;
    setIconChanged(false);
    setDraft(
      status
        ? {
            name: status.name,
            description: status.description ?? "",
            category: normalizeIssueStatusCategory(status.category) ?? "unstarted",
            color: status.color,
            icon: ISSUE_STATUS_ICONS.includes(status.icon as IssueStatusIcon)
              ? status.icon as IssueStatusIcon : "",
            parksAgent: isIssueStatusEntryParked(status.key, status),
          }
        : { ...EMPTY_DRAFT, category: category ?? "unstarted" },
    );
  }, [status, category, open]);

  const isTerminalDraft = draft.category === "done" || draft.category === "closed";
  // Built-ins other than backlog cannot be parked, so their editor hides the switch.
  const showAutoStart = status ? canConfigureStatusParking(status) : !isTerminalDraft;

  const submit = () => {
    const name = draft.name.trim();
    if (!name || create.isPending || update.isPending) return;
    const onError = (error: unknown) =>
      toast.error(
        error instanceof Error ? error.message : t(($) => $.issue_statuses.editor.save_failed),
      );

    if (status?.is_system) {
      update.mutate(
        {
          id: status.id,
          description: draft.description.trim(),
          ...(showAutoStart ? { parks_agent: draft.parksAgent } : {}),
        },
        { onSuccess: () => onOpenChange(false), onError },
      );
      return;
    }
    if (status) {
      update.mutate(
        {
          id: status.id,
          name,
          description: draft.description.trim(),
          color: draft.color,
          ...(!isTerminalDraft ? { parks_agent: draft.parksAgent } : {}),
          // Preserve an unknown future icon when only other fields are edited.
          ...(iconChanged ? { icon: draft.icon } : {}),
        },
        { onSuccess: () => onOpenChange(false), onError },
      );
      return;
    }
    create.mutate(
      {
        name,
        description: draft.description.trim(),
        category: draft.category,
        color: draft.color,
        icon: draft.icon,
        parks_agent: isTerminalDraft ? false : draft.parksAgent,
      },
      {
        onSuccess: (created) => {
          onOpenChange(false);
          // The key is derived server-side and is the only handle the API and
          // the CLI accept, so creation has to say what it minted. A name with
          // no ASCII to slug gets one that cannot be guessed back from the name
          // — "客户确认" becomes `started_2` (MUL-6749) — so staying silent
          // would leave the admin no way to learn it short of reopening the
          // row. The dialog is already closing; a toast is the one surface
          // still visible.
          if (created?.key) {
            toast.success(t(($) => $.issue_statuses.editor.created, { key: created.key }));
          }
        },
        onError,
      },
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <form
          className="grid gap-4"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <DialogHeader>
            <DialogTitle>
              {status
                ? t(($) => $.issue_statuses.editor.edit_title)
                : t(($) => $.issue_statuses.editor.create_title)}
            </DialogTitle>
          </DialogHeader>
          <div className="space-y-5 py-2">
            <div className="space-y-2">
              <FieldLabel htmlFor="status-name">
                {t(($) => $.issue_statuses.editor.name)}
              </FieldLabel>
              <Input
                id="status-name"
                type="text"
                autoComplete="off"
                data-1p-ignore
                autoFocus={!status?.is_system}
                disabled={status?.is_system}
                maxLength={64}
                value={draft.name}
                onChange={(event) =>
                  setDraft((current) => ({ ...current, name: event.target.value }))
                }
                placeholder={t(($) => $.issue_statuses.editor.name_placeholder)}
              />
              {/* The key is the string the API and the CLI take, and renaming a
                  status does not move it — so it has to be readable somewhere.
                  Here, not as a chip on every row: the list is for scanning
                  names, and a slug beside each one is what turned it into a
                  table of internals. (MUL-6422) */}
              {status && (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.issue_statuses.editor.key_hint, { key: status.key })}
                </p>
              )}
            </div>
            <div className="space-y-2">
              <FieldLabel htmlFor="status-category">{t(($) => $.issue_statuses.editor.category)}</FieldLabel>
              {/* Immutable after creation: changing it would alter the
                  lifecycle of every issue already on this status. */}
              <Select
                items={categoryItems}
                value={draft.category}
                onValueChange={(value) =>
                  value &&
                  setDraft((current) => ({ ...current, category: value as IssueStatusCategory }))
                }
                disabled={Boolean(status)}
              >
                <SelectTrigger id="status-category">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {categoryItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-caption text-muted-foreground">
                {status
                  ? t(($) => $.issue_statuses.editor.category_locked)
                  : t(($) => $.issue_statuses.categories[draft.category])}
              </p>
            </div>
            {showAutoStart && (
              <div className="flex items-start justify-between gap-4 rounded-md border border-surface-border px-3 py-2.5">
                <div className="space-y-0.5">
                  <FieldLabel htmlFor="status-auto-start">
                    {t(($) => $.issue_statuses.auto_start_label)}
                  </FieldLabel>
                  <p className="text-caption text-muted-foreground">
                    {draft.parksAgent
                      ? t(($) => $.issue_statuses.auto_start_off_hint)
                      : t(($) => $.issue_statuses.auto_start_on_hint)}
                  </p>
                </div>
                <Switch
                  id="status-auto-start"
                  checked={!draft.parksAgent}
                  onCheckedChange={(checked) =>
                    setDraft((current) => ({ ...current, parksAgent: !checked }))
                  }
                />
              </div>
            )}
            <div className="space-y-2">
              <FieldLabel htmlFor="status-description">
                {t(($) => $.issue_statuses.editor.description)}
              </FieldLabel>
              <Textarea
                id="status-description"
                autoFocus={status?.is_system}
                rows={3}
                maxLength={256}
                value={draft.description}
                onChange={(event) =>
                  setDraft((current) => ({ ...current, description: event.target.value }))
                }
                onKeyDown={(event) => {
                  if (isImeComposing(event)) return;
                  if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
                    event.currentTarget.form?.requestSubmit();
                  }
                }}
                placeholder={t(($) => $.issue_statuses.editor.description_placeholder)}
              />
            </div>
            <div className="space-y-2">
              <FieldLabel>{t(($) => $.issue_statuses.editor.color)}</FieldLabel>
              <ColorPicker
                value={draft.color}
                onChange={(color) => setDraft((current) => ({ ...current, color }))}
                trigger={
                  <button
                    type="button"
                    disabled={status?.is_system}
                    aria-label={t(($) => $.issue_statuses.editor.color)}
                    className="flex h-9 items-center gap-2.5 rounded-md border border-surface-border px-2.5 transition-colors hover:bg-surface-hover disabled:pointer-events-none disabled:opacity-50"
                  >
                    <StatusIcon
                      status={status?.key ?? ""}
                      category={draft.category}
                      color={draft.color}
                      icon={draft.icon}
                      className="size-5"
                    />
                    <span className="font-mono text-caption uppercase text-muted-foreground">
                      {draft.color}
                    </span>
                  </button>
                }
              />
            </div>
            <fieldset className="space-y-2">
              <legend className="text-caption font-medium">
                {t(($) => $.issue_statuses.editor.icon)}
              </legend>
              <div className="flex flex-wrap gap-2">
                {(["", ...ISSUE_STATUS_ICONS] as const).map((icon) => (
                  <TooltipHint key={icon} label={icon ? t(($) => $.issue_statuses.editor.icon_shapes[icon]) : undefined}>
                    <Button
                      type="button"
                      variant={draft.icon === icon ? "secondary" : "outline"}
                      size={icon ? "icon" : "default"}
                      className={`${icon ? "size-11" : "h-11"} aria-pressed:ring-2 aria-pressed:ring-ring`}
                      aria-label={t(($) => $.issue_statuses.editor.icon_shapes[icon || "default"])}
                      aria-pressed={draft.icon === icon}
                      disabled={status?.is_system}
                      onClick={() => {
                        setIconChanged(true);
                        setDraft((current) => ({ ...current, icon }));
                      }}
                    >
                      {icon
                        ? <StatusIcon status="" category={draft.category} color={draft.color} icon={icon} className="size-5" />
                        : t(($) => $.issue_statuses.editor.icon_shapes.default)}
                    </Button>
                  </TooltipHint>
                ))}
              </div>
            </fieldset>
          </div>
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>
              {t(($) => $.issue_statuses.editor.cancel)}
            </Button>
            <Button
              type="submit"
              disabled={!draft.name.trim() || create.isPending || update.isPending}
            >
              {create.isPending || update.isPending
                ? t(($) => $.issue_statuses.editor.saving)
                : t(($) => $.issue_statuses.editor.save)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function StatusIssueInspection({ status, onClose }: { status: IssueStatusEntry; onClose: () => void }) {
  const { t } = useT("settings");
  const [store] = useState(() => createIssueStatusListStore(status.key));
  const baseline = useMemo(() => baselineFromQuery({ statusFilters: [status.key] }), [status.key]);
  return <>
    <DialogHeader>
      <DialogTitle>{status.name}</DialogTitle>
      <Button variant="ghost" className="self-start" onClick={onClose}>
        <ArrowLeft />{t(($) => $.issue_statuses.title)}
      </Button>
    </DialogHeader>
    <IssueSurfaceWithStore store={store} baseline={baseline} scope={{ type: "workspace", actorKind: "all" }} modes={["list"]} renderHeader={() => null} batchToolbar="always" />
  </>;
}

function StatusIssuesButton({ onClick, variant = "default", disabled = false }: { onClick: () => void; variant?: "default" | "outline"; disabled?: boolean }) {
  const { t } = useT("settings");
  return <Button variant={variant} disabled={disabled} onClick={onClick}>{t(($) => $.issue_statuses.archive_dialog.view_issues)}</Button>;
}

function ArchiveStatusDialog({
  status,
  open,
  onClose,
  onViewIssues,
}: {
  status: IssueStatusEntry | null;
  open: boolean;
  onClose: () => void;
  onViewIssues: (status: IssueStatusEntry) => void;
}) {
  const { t } = useT("settings");
  const archive = useArchiveIssueStatus();
  const [issueCount, setIssueCount] = useState<number | null>(null);
  useEffect(() => {
    if (open) setIssueCount(null);
  }, [open, status?.id]);
  return (
    <AlertDialog open={open} onOpenChange={(nextOpen) => !nextOpen && !archive.isPending && onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{issueCount !== null
            ? t(($) => $.issue_statuses.archive_dialog.in_use_title)
            : t(($) => $.issue_statuses.archive_dialog.title)}</AlertDialogTitle>
          <AlertDialogDescription>
            {issueCount !== null ? t(($) => $.issue_statuses.archive_dialog.in_use, { count: issueCount }) : t(($) => $.issue_statuses.archive_dialog.description, {
              name: status?.name ?? "",
            })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={archive.isPending}>
            {t(($) => $.issue_statuses.archive_dialog.cancel)}
          </AlertDialogCancel>
          <AlertDialogAction
            variant={issueCount !== null ? "outline" : "default"}
            disabled={archive.isPending}
            onClick={() => {
              if (!status) return;
              archive.mutate(status.id, {
                onSuccess: onClose,
                onError: (error) => {
                  const count = issueStatusArchiveConflictCount(error);
                  if (count !== null) {
                    setIssueCount(count);
                    return;
                  }
                  toast.error(
                    error instanceof Error
                      ? error.message
                      : t(($) => $.issue_statuses.archive_dialog.failed),
                  );
                },
              });
            }}
          >
            {archive.isPending ? t(($) => $.issue_statuses.archive_dialog.archiving) : issueCount !== null ? t(($) => $.issue_statuses.archive_dialog.retry) : t(($) => $.issue_statuses.archive_dialog.confirm)}
          </AlertDialogAction>
          {issueCount !== null && status && <StatusIssuesButton disabled={archive.isPending} onClick={() => onViewIssues(status)} />}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
