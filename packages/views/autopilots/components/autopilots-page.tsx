"use client";

import { useEffect, useMemo, useState } from "react";
import {
  AlertCircle,
  Clock,
  Code,
  ExternalLink,
  Layers,
  Moon,
  Pause,
  Play,
  Webhook,
  Zap,
} from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  parseWorkspaceAutomationSettings,
  resolveEffectiveQuietHours,
} from "@multica/core/autopilots";
import { autopilotListOptions } from "@multica/core/autopilots/queries";
import {
  useAutopilotsViewStore,
  AUTOPILOT_SCOPES,
  type AutopilotColumnKey,
  type AutopilotScope,
  type AutopilotSortField,
} from "@multica/core/autopilots/stores";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useUpdateProject } from "@multica/core/projects/mutations";
import { projectListOptions } from "@multica/core/projects/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { Autopilot, CheckinQuietHours, Project } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { WorkspaceWakeups } from "./workspace-wakeups";
import { useAppShell } from "../../layout/app-shell-context";
import {
  formatQuietHoursWindow,
  WorkspaceQuietHoursPopover,
} from "./automation-silence-sheet";
import { useNavigation } from "../../navigation";
import { ActorAvatar } from "../../common/actor-avatar";
import { formatInTimeZone } from "../../common/format-in-time-zone";
import {
  CollectionCreateButton,
  CollectionNoMatches,
  CollectionPageHeader,
  CollectionPageState,
  CollectionResetButton,
  CollectionScopeItems,
} from "../../layout/collection-page";
import { V1AutomationTabs } from "../../layout/v1-section-tabs";
import {
  CollectionDisplayMenu,
  CollectionEmptyValue,
  CollectionList,
  CollectionNameCell,
  CollectionRowMenu,
  type CollectionColumn,
  type CollectionSort,
} from "../../layout/collection-list";
import { AutopilotDialog } from "./autopilot-dialog";
import {
  AutopilotFilterMenu,
  actorFilterValue,
  countActiveFilterDimensions,
} from "./autopilot-list-toolbar";
import {
  AutopilotBatchToolbar,
  AutopilotRowActions,
} from "./autopilot-list-actions";
import { AUTOPILOT_TEMPLATES, type AutopilotTemplate } from "./autopilot-templates";
import { isWakeupsTab } from "./wakeups-tab";
import { AutopilotsIntro } from "./autopilots-intro";
import { useLocale, useT, useTimeAgo } from "../../i18n";

type RoutineRow =
  | { kind: "autopilot"; id: string; autopilot: Autopilot }
  | { kind: "project_checkin"; id: string; project: Project };

function isProjectCheckinVisibleInRoutines(project: Project): boolean {
  if (project.archived_at) return false;
  if (project.status === "completed" || project.status === "cancelled") return false;
  return Boolean(
    project.checkin_enabled ||
      project.checkin_paused_reason ||
      project.checkin_last_checked_at,
  );
}

// Cells

function NameCell({ row }: { row: RoutineRow }) {
  const { t } = useT("autopilots");
  if (row.kind === "project_checkin") {
    const project = row.project;
    return (
      <CollectionNameCell
        icon={<Layers className="size-3.5 shrink-0 text-brand" aria-hidden="true" />}
        title={project.title}
        badges={
          <>
            <span className="shrink-0 whitespace-nowrap rounded-sm bg-muted px-1.5 py-0.5 text-micro font-normal text-muted-foreground">
              {t(($) => $.automation.routines.project_checkin_title)}
            </span>
            {!project.checkin_enabled ? (
              <span
                title={t(($) => $.status.paused)}
                className="flex shrink-0 items-center text-warning"
              >
                <Pause className="size-3" />
              </span>
            ) : null}
          </>
        }
      />
    );
  }
  const autopilot = row.autopilot;
  return (
    <CollectionNameCell
      title={autopilot.title}
      badges={
        autopilot.status === "paused" ? (
          <span
            title={
              autopilot.pause_reason === "agent_runtime_required"
                ? t(($) => $.status.paused_runtime_required)
                : autopilot.pause_reason === "project_archived"
                  ? t(($) => $.status.paused_project_archived)
                  : t(($) => $.status.paused)
            }
            className="flex shrink-0 items-center text-warning"
          >
            <Pause className="size-3" />
          </span>
        ) : null
      }
    />
  );
}

function ActorCell({ type, id, hoverCard = false }: { type: string; id: string; hoverCard?: boolean }) {
  const { getActorName } = useActorName();
  return (
    <>
      <ActorAvatar
        actorType={type}
        actorId={id}
        size="sm"
        enableHoverCard={hoverCard}
        showStatusDot={hoverCard}
      />
      <span className="min-w-0 truncate">{getActorName(type, id)}</span>
    </>
  );
}

const TRIGGER_ICONS: Record<string, typeof Zap> = {
  schedule: Clock,
  webhook: Webhook,
  api: Code,
};

function TriggerCell({ row }: { row: RoutineRow }) {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
  if (row.kind === "project_checkin") {
    const interval = row.project.checkin_interval_seconds ?? 14400;
    const key =
      interval === 1800 || interval === 3600 || interval === 14400 || interval === 86400
        ? interval
        : 14400;
    const label =
      key === 86400
        ? tProjects(($) => $.wakeup.daily_checkin)
        : tProjects(($) => $.wakeup.cadence, {
            interval: tProjects(($) => $.wakeup.intervals[key]),
          });
    return (
      <span className="flex min-w-0 items-center gap-1">
        <Clock className="size-3 shrink-0" />
        <span className="truncate">{label}</span>
      </span>
    );
  }
  const kinds = row.autopilot.trigger_kinds ?? [];
  if (kinds.length === 0) return <CollectionEmptyValue />;
  return (
    <span className="flex min-w-0 items-center gap-2">
      {kinds.map((kind) => {
        const Icon = TRIGGER_ICONS[kind] ?? Zap;
        const label =
          kind === "schedule" || kind === "webhook" || kind === "api"
            ? t(($) => $.trigger_kind[kind])
            : kind;
        return (
          <span key={kind} className="flex min-w-0 items-center gap-1">
            <Icon className="size-3 shrink-0" />
            <span className="truncate">{label}</span>
          </span>
        );
      })}
    </span>
  );
}

function runStatusDotClass(status: string | null | undefined): string {
  switch (status) {
    case "completed":
    case "issue_created":
    case "triggered":
      return "bg-success";
    case "failed":
      return "bg-destructive";
    case "skipped":
    case "skipped_offline":
    case "paused_idle":
      return "bg-warning";
    case "running":
      return "bg-info";
    default:
      return "bg-muted-foreground/40";
  }
}

function LastRunCell({ row }: { row: RoutineRow }) {
  const { t } = useT("autopilots");
  const timeAgo = useTimeAgo();
  if (row.kind === "project_checkin") {
    const at = row.project.checkin_last_checked_at;
    if (!at) return <CollectionEmptyValue />;
    return (
      <>
        <span
          className={`size-1.5 shrink-0 rounded-full ${runStatusDotClass(row.project.checkin_last_outcome)}`}
        />
        <span className="tabular-nums">{timeAgo(at)}</span>
      </>
    );
  }
  const autopilot = row.autopilot;
  if (!autopilot.last_run_at) return <CollectionEmptyValue />;
  const status = autopilot.last_run_status;
  const knownStatus =
    status === "issue_created" ||
    status === "running" ||
    status === "completed" ||
    status === "failed" ||
    status === "skipped"
      ? status
      : null;
  return (
    <>
      <span
        title={
          knownStatus
            ? t(($) => $.run_status[knownStatus])
            : (status ?? undefined)
        }
        className={`size-1.5 shrink-0 rounded-full ${runStatusDotClass(status)}`}
      />
      <span className="tabular-nums">{timeAgo(autopilot.last_run_at)}</span>
    </>
  );
}

function NextRunCell({ row }: { row: RoutineRow }) {
  const { i18n } = useT("autopilots");
  const next =
    row.kind === "project_checkin"
      ? row.project.checkin_enabled
        ? row.project.checkin_next_at
        : null
      : row.autopilot.next_run_at;
  if (!next) return <CollectionEmptyValue />;
  const formatted = formatInTimeZone(next, undefined, i18n.language);
  return (
    <TruncatedTooltip content={formatted}>
      <span className="truncate whitespace-nowrap tabular-nums">{formatted}</span>
    </TruncatedTooltip>
  );
}

function ModeCell({ row }: { row: RoutineRow }) {
  const { t } = useT("autopilots");
  if (row.kind === "project_checkin") {
    return (
      <span className="truncate text-muted-foreground">
        {t(($) => $.automation.carriers.project)}
      </span>
    );
  }
  const mode = row.autopilot.execution_mode;
  const label =
    mode === "create_issue" || mode === "run_only"
      ? t(($) => $.execution_mode[mode])
      : mode;
  return <span className="truncate">{label}</span>;
}

function QuietHoursCell({
  row,
  workspaceDefaultQuiet,
}: {
  row: RoutineRow;
  workspaceDefaultQuiet: CheckinQuietHours | null;
}) {
  const { t } = useT("autopilots");
  if (row.kind === "autopilot") {
    const kinds = row.autopilot.trigger_kinds ?? [];
    const hasSchedule = kinds.length === 0 || kinds.includes("schedule");
    if (!hasSchedule) {
      return <CollectionEmptyValue />;
    }
  }
  const override =
    row.kind === "project_checkin"
      ? row.project.checkin_quiet_hours
      : row.autopilot.quiet_hours;
  const { hours, inherited } = resolveEffectiveQuietHours(
    override,
    workspaceDefaultQuiet,
  );
  if (!hours?.enabled) {
    return <CollectionEmptyValue />;
  }
  const window = formatQuietHoursWindow(hours);
  const label = inherited
    ? t(($) => $.automation.quiet.inherited_short, { window })
    : t(($) => $.automation.quiet.custom_short, { window });
  return (
    <TruncatedTooltip content={label}>
      <span
        className={
          inherited
            ? "inline-flex min-w-0 items-center gap-1.5 truncate whitespace-nowrap text-muted-foreground tabular-nums"
            : "inline-flex min-w-0 items-center gap-1.5 truncate whitespace-nowrap font-medium text-foreground tabular-nums"
        }
      >
        <Moon
          aria-hidden="true"
          className={inherited ? "size-3 shrink-0 text-faint-foreground" : "size-3 shrink-0 text-brand"}
        />
        <span className="truncate">{label}</span>
      </span>
    </TruncatedTooltip>
  );
}

function ProjectCheckinRowActions({ project }: { project: Project }) {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
  const wsPaths = useWorkspacePaths();
  const { push } = useNavigation();
  const userId = useAuthStore((s) => s.user?.id);
  const updateProject = useUpdateProject();
  const enabled = Boolean(project.checkin_enabled);
  const canManageCheckin =
    !project.chat_session_owner_id ||
    (Boolean(userId) && project.chat_session_owner_id === userId);

  return (
    <CollectionRowMenu label={`${project.title} · ${t(($) => $.automation.routines.project_checkin_title)}`}>
      <DropdownMenuItem onClick={() => push(wsPaths.projectDetail(project.id))}>
        <ExternalLink className="size-3.5" />
        <span>{t(($) => $.detail.open_project)}</span>
      </DropdownMenuItem>
      {canManageCheckin && (
        <DropdownMenuItem
          disabled={updateProject.isPending || !project.lead_agent_id}
          onClick={() => {
            void updateProject
              .mutateAsync({
                id: project.id,
                checkin_enabled: !enabled,
                checkin_interval_seconds: project.checkin_interval_seconds ?? 14400,
              })
              .catch(() => toast.error(tProjects(($) => $.wakeup.update_failed)));
          }}
        >
          {enabled ? <Pause className="size-3.5" /> : <Play className="size-3.5" />}
          <span>{enabled ? t(($) => $.detail.pause_aria) : t(($) => $.detail.activate_aria)}</span>
        </DropdownMenuItem>
      )}
    </CollectionRowMenu>
  );
}

// Page

export function AutopilotsPage() {
  const navigation = useNavigation();
  const wsId = useWorkspaceId();
  if (isWakeupsTab(navigation.searchParams)) {
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <WorkspaceWakeups key={wsId} />
      </div>
    );
  }
  return <AutopilotList />;
}

function AutopilotList() {
  const navigation = useNavigation();
  const shell = useAppShell();
  const v1Enabled = Boolean(shell?.v1Enabled);
  const { t } = useT("autopilots");
  const { t: tLayout } = useT("layout");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const workspace = useCurrentWorkspace();
  const wsPaths = useWorkspacePaths();
  const automationSettings = useMemo(
    () => parseWorkspaceAutomationSettings(workspace?.settings),
    [workspace?.settings],
  );
  const {
    data: autopilots = [],
    isLoading,
    error: listError,
    refetch: refetchList,
  } = useQuery({
    ...autopilotListOptions(wsId),
    enabled: !!wsId,
  });
  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId && v1Enabled,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [selectedTemplate, setSelectedTemplate] =
    useState<AutopilotTemplate | null>(null);
  const [selectedIds, setSelectedIds] = useState<ReadonlySet<string>>(
    new Set(),
  );
  const rawScope = useAutopilotsViewStore((s) => s.scope);
  const scope = AUTOPILOT_SCOPES.includes(rawScope) ? rawScope : "all";
  const setScope = useAutopilotsViewStore((s) => s.setScope);
  const sortField = useAutopilotsViewStore((s) => s.sortField);
  const sortDirection = useAutopilotsViewStore((s) => s.sortDirection);
  const hiddenColumns = useAutopilotsViewStore((s) => s.hiddenColumns);
  const filters = useAutopilotsViewStore((s) => s.filters);
  const handleSort = useAutopilotsViewStore((s) => s.toggleSort);
  const handleSortFieldSelect = useAutopilotsViewStore((s) => s.setSortField);
  const setSortDirection = useAutopilotsViewStore((s) => s.setSortDirection);
  const toggleColumn = useAutopilotsViewStore((s) => s.toggleColumn);
  const toggleFilter = useAutopilotsViewStore((s) => s.toggleFilter);
  const clearFilters = useAutopilotsViewStore((s) => s.clearFilters);

  const scopeLabels: Record<AutopilotScope, string> = {
    all: v1Enabled
      ? t(($) => $.automation.carriers.all)
      : tLayout(($) => $.panels.autopilots.all),
    active: t(($) => $.status.active),
    paused: t(($) => $.status.paused),
  };

  const visibleProjectCheckins = useMemo(
    () => (v1Enabled ? projects.filter(isProjectCheckinVisibleInRoutines) : []),
    [v1Enabled, projects],
  );

  const scopeCounts = useMemo<Record<AutopilotScope, number>>(() => {
    let active = 0;
    let paused = 0;
    for (const a of autopilots) {
      if (a.status === "archived") continue;
      if (a.status === "paused") paused++;
      else active++;
    }
    for (const p of visibleProjectCheckins) {
      if (p.checkin_enabled) active++;
      else paused++;
    }
    return { all: active + paused, active, paused };
  }, [autopilots, visibleProjectCheckins]);

  const scopeRows = useMemo<Autopilot[]>(() => {
    if (scope === "all") {
      return autopilots.filter((a) => a.status !== "archived");
    }
    return autopilots.filter((a) => a.status === scope);
  }, [autopilots, scope]);

  const narrowed = countActiveFilterDimensions(filters) > 0;

  const rows = useMemo<RoutineRow[]>(() => {
    const autopilotItems: RoutineRow[] = scopeRows
      .filter((a) => {
        if (
          filters.assignees.length > 0 &&
          !filters.assignees.includes(
            actorFilterValue(a.assignee_type, a.assignee_id),
          )
        ) {
          return false;
        }
        if (
          filters.modes.length > 0 &&
          !filters.modes.includes(a.execution_mode)
        ) {
          return false;
        }
        if (
          filters.triggerKinds.length > 0 &&
          !(a.trigger_kinds ?? []).some((k) => filters.triggerKinds.includes(k))
        ) {
          return false;
        }
        if (
          filters.creators.length > 0 &&
          !filters.creators.includes(
            actorFilterValue(a.created_by_type, a.created_by_id),
          )
        ) {
          return false;
        }
        return true;
      })
      .map((autopilot) => ({ kind: "autopilot", id: autopilot.id, autopilot }));

    const checkinItems: RoutineRow[] = visibleProjectCheckins
      .filter((p) => {
        if (scope === "active" && !p.checkin_enabled) return false;
        if (scope === "paused" && p.checkin_enabled) return false;
        if (filters.modes.length > 0 || filters.creators.length > 0) return false;
        if (
          filters.triggerKinds.length > 0 &&
          !filters.triggerKinds.includes("schedule")
        ) {
          return false;
        }
        if (
          filters.assignees.length > 0 &&
          (!p.lead_agent_id ||
            !filters.assignees.includes(actorFilterValue("agent", p.lead_agent_id)))
        ) {
          return false;
        }
        return true;
      })
      .map((project) => ({
        kind: "project_checkin",
        id: `project-checkin:${project.id}`,
        project,
      }));

    const combined = [...checkinItems, ...autopilotItems];
    const dir = sortDirection === "asc" ? 1 : -1;
    const titleOf = (r: RoutineRow) =>
      r.kind === "project_checkin" ? r.project.title : r.autopilot.title;
    const nextRunOf = (r: RoutineRow) =>
      r.kind === "project_checkin"
        ? r.project.checkin_enabled && r.project.checkin_next_at
          ? Date.parse(r.project.checkin_next_at)
          : null
        : r.autopilot.next_run_at
          ? Date.parse(r.autopilot.next_run_at)
          : null;
    const lastRunOf = (r: RoutineRow) =>
      r.kind === "project_checkin"
        ? r.project.checkin_last_checked_at
          ? Date.parse(r.project.checkin_last_checked_at)
          : 0
        : r.autopilot.last_run_at
          ? Date.parse(r.autopilot.last_run_at)
          : 0;
    const createdOf = (r: RoutineRow) =>
      Date.parse(r.kind === "project_checkin" ? r.project.created_at : r.autopilot.created_at);

    combined.sort((a, b) => {
      if (sortField === "name") {
        return titleOf(a).localeCompare(titleOf(b)) * dir;
      }
      if (sortField === "nextRun") {
        const av = nextRunOf(a);
        const bv = nextRunOf(b);
        if (av === null && bv === null) return titleOf(a).localeCompare(titleOf(b));
        if (av === null) return 1;
        if (bv === null) return -1;
        return (av - bv) * dir;
      }
      if (sortField === "created") {
        return (createdOf(a) - createdOf(b)) * dir;
      }
      return (lastRunOf(a) - lastRunOf(b)) * dir || titleOf(a).localeCompare(titleOf(b));
    });
    return combined;
  }, [scopeRows, visibleProjectCheckins, scope, filters, sortField, sortDirection]);

  const columns = useMemo<CollectionColumn<RoutineRow>[]>(
    () => [
      {
        key: "name",
        header: t(($) => $.page.table.name),
        sortKey: "name",
        cell: (r) => <NameCell row={r} />,
      },
      {
        key: "assignee",
        header: t(($) => $.page.table.assignee),
        width: 144,
        core: true,
        hideable: true,
        cell: (r) =>
          r.kind === "project_checkin" ? (
            r.project.lead_agent_id ? (
              <ActorCell type="agent" id={r.project.lead_agent_id} hoverCard />
            ) : (
              <CollectionEmptyValue />
            )
          ) : (
            <ActorCell
              type={r.autopilot.assignee_type}
              id={r.autopilot.assignee_id}
              hoverCard={r.autopilot.assignee_type === "agent"}
            />
          ),
      },
      {
        key: "trigger",
        header: t(($) => $.page.table.trigger),
        width: 144,
        hideable: true,
        cell: (r) => <TriggerCell row={r} />,
      },
      ...(v1Enabled
        ? [
            {
              key: "quietHours",
              header: t(($) => $.automation.quiet.column),
              width: 152,
              hideable: true,
              cell: (r: RoutineRow) => (
                <QuietHoursCell
                  row={r}
                  workspaceDefaultQuiet={automationSettings.quietHours}
                />
              ),
            } satisfies CollectionColumn<RoutineRow>,
          ]
        : []),
      {
        key: "lastRun",
        header: t(($) => $.page.table.last_run),
        width: 112,
        sortKey: "lastRun",
        hideable: true,
        cell: (r) => <LastRunCell row={r} />,
      },
      {
        key: "nextRun",
        header: t(($) => $.page.table.next_run),
        width: 128,
        sortKey: "nextRun",
        hideable: true,
        cell: (r) => <NextRunCell row={r} />,
      },
      {
        key: "mode",
        header: t(($) => $.page.table.mode),
        width: 104,
        hideable: true,
        cell: (r) => <ModeCell row={r} />,
      },
      {
        key: "creator",
        header: t(($) => $.page.table.created_by),
        width: 144,
        hideable: true,
        cell: (r) =>
          r.kind === "project_checkin" ? (
            r.project.creator_id && r.project.creator_type ? (
              <ActorCell type={r.project.creator_type} id={r.project.creator_id} />
            ) : (
              <CollectionEmptyValue />
            )
          ) : (
            <ActorCell type={r.autopilot.created_by_type} id={r.autopilot.created_by_id} />
          ),
      },
      {
        key: "created",
        header: t(($) => $.page.table.created),
        width: 104,
        sortKey: "created",
        hideable: true,
        cell: (r) => (
          <span className="tabular-nums">
            {new Date(
              r.kind === "project_checkin" ? r.project.created_at : r.autopilot.created_at,
            ).toLocaleDateString(locale)}
          </span>
        ),
      },
    ],
    [t, locale, v1Enabled, automationSettings.quietHours],
  );

  const sort: CollectionSort = {
    field: sortField,
    direction: sortDirection,
    onToggle: (field) => handleSort(field as AutopilotSortField),
    onFieldChange: (field) => handleSortFieldSelect(field as AutopilotSortField),
    onDirectionChange: setSortDirection,
  };

  const openCreate = (template?: AutopilotTemplate) => {
    setSelectedTemplate(template ?? null);
    setCreateOpen(true);
  };

  const createParam = navigation.searchParams.get("create");
  const templateParam = navigation.searchParams.get("template");
  useEffect(() => {
    if (createParam === null && templateParam === null) return;
    setSelectedTemplate(AUTOPILOT_TEMPLATES.find((tpl) => tpl.id === templateParam) ?? null);
    setCreateOpen(true);
    const params = new URLSearchParams(navigation.searchParams);
    params.delete("create");
    params.delete("template");
    navigation.replace(`${navigation.pathname}${params.size ? `?${params}` : ""}${navigation.hash}`);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume the intent once per URL change
  }, [createParam, templateParam]);

  const selectedRows = rows
    .filter((r): r is Extract<RoutineRow, { kind: "autopilot" }> => r.kind === "autopilot" && selectedIds.has(r.id))
    .map((r) => r.autopilot);

  const totalCount = autopilots.length + visibleProjectCheckins.length;
  const showEmpty = !isLoading && !listError && totalCount === 0;

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <CollectionPageHeader
        icon={Zap}
        title={scopeLabels[scope]}
        menu={
          <CollectionScopeItems
            value={scope}
            onChange={setScope}
            options={AUTOPILOT_SCOPES.map((value) => ({
              value,
              label: scopeLabels[value],
              count: scopeCounts[value],
            }))}
          />
        }
        tools={
          <>
            <V1AutomationTabs />
            <AutopilotFilterMenu
              filters={filters}
              onToggleFilter={toggleFilter}
              allRows={scopeRows}
            />
            {narrowed && <CollectionResetButton onClick={clearFilters} />}
          </>
        }
        actions={
          <>
            {v1Enabled && <WorkspaceQuietHoursPopover />}
            <CollectionDisplayMenu
              columns={columns}
              hiddenColumns={hiddenColumns}
              onToggleColumn={(key) => toggleColumn(key as AutopilotColumnKey)}
              sort={sort}
            />
            <CollectionCreateButton
              label={
                v1Enabled
                  ? t(($) => $.automation.routines.new_routine)
                  : t(($) => $.page.new_autopilot)
              }
              onClick={() => openCreate()}
            />
          </>
        }
      />

      {listError ? (
        <CollectionPageState
          role="alert"
          tone="destructive"
          icon={AlertCircle}
          title={
            listError instanceof Error ? listError.message : String(listError)
          }
          actions={
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => refetchList()}
            >
              {t(($) => $.page.retry)}
            </Button>
          }
        />
      ) : showEmpty ? (
        <AutopilotsIntro onCreate={openCreate} />
      ) : (
        <CollectionList
          label={scopeLabels[scope]}
          columns={columns}
          hiddenColumns={hiddenColumns}
          rows={rows}
          loading={isLoading}
          getRowId={(r) => r.id}
          getRowHref={(r) =>
            r.kind === "project_checkin"
              ? wsPaths.projectDetail(r.project.id)
              : wsPaths.autopilotDetail(r.autopilot.id)
          }
          getRowTitle={(r) =>
            r.kind === "project_checkin"
              ? `${r.project.title} · ${t(($) => $.automation.routines.project_checkin_title)}`
              : r.autopilot.title
          }
          rowMenu={(r) =>
            r.kind === "project_checkin" ? (
              <ProjectCheckinRowActions project={r.project} />
            ) : (
              <AutopilotRowActions row={r.autopilot} />
            )
          }
          sort={sort}
          selection={{
            selectedIds,
            onChange: setSelectedIds,
            isSelectable: (r) => r.kind === "autopilot",
          }}
          empty={
            <CollectionNoMatches
              title={t(($) => $.page.no_matches)}
              onReset={clearFilters}
              hasFilters={narrowed}
            />
          }
        />
      )}

      <AutopilotBatchToolbar
        rows={selectedRows}
        onClear={() => setSelectedIds(new Set())}
      />

      {createOpen && (
        <AutopilotDialog
          mode="create"
          open={createOpen}
          onOpenChange={setCreateOpen}
          initial={
            selectedTemplate
              ? {
                  title: t(($) => $.templates[selectedTemplate.id].title),
                  description: selectedTemplate.prompt,
                }
              : undefined
          }
          initialSchedule={
            selectedTemplate ? selectedTemplate.schedule : undefined
          }
        />
      )}
    </div>
  );
}
