"use client";

import { useMemo, useState } from "react";
import {
  AlertCircle,
  Clock,
  Code,
  Pause,
  SkipForward,
  Webhook,
  Zap,
} from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { autopilotDetailOptions, autopilotListOptions } from "@multica/core/autopilots/queries";
import {
  useAutopilotsViewStore,
  AUTOPILOT_SCOPES,
  type AutopilotColumnKey,
  type AutopilotScope,
  type AutopilotSortField,
} from "@multica/core/autopilots/stores";
import { isRunSkippedByLimit } from "@multica/core/billing";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import type { Autopilot } from "@multica/core/types";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { WorkspaceWakeups } from "./workspace-wakeups";
import {
  AutopilotLimitBanner,
  useAutopilotLimit,
  useFormatLimitDate,
} from "../../billing/autopilot-limit";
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
import { useAppShell } from "../../layout/app-shell-context";
import {
  CollectionDisplayMenu,
  CollectionEmptyValue,
  CollectionList,
  CollectionNameCell,
  CollectionTag,
  type CollectionColumn,
  type CollectionSort,
} from "../../layout/collection-list";
import {
  AutopilotFilterMenu,
  countActiveFilterDimensions,
  matchesAutopilotFilters,
} from "./autopilot-list-toolbar";
import {
  AutopilotBatchToolbar,
  AutopilotRowActions,
} from "./autopilot-list-actions";
import { isWakeupsTab } from "./wakeups-tab";
import { AutopilotsIntro } from "./autopilots-intro";
import { useAutopilotCreate } from "./use-autopilot-create";
import { V1AutomationPage } from "./v1-automation-page";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { parseCalendarSchedule, scheduleExclusions } from "./schedule-editor/cron-mapping";
import { useDescribeSchedule } from "./schedule-editor/describe";

// Cells

function LastRunStatusBadge({
  status,
  className,
}: {
  status: string | null | undefined;
  className?: string;
}) {
  const { t } = useT("autopilots");
  if (status === "failed") {
    return (
      <Badge variant="destructive" size="sm" className={className}>
        <AlertCircle />
        <span>{t(($) => $.run_status.failed)}</span>
      </Badge>
    );
  }
  if (status === "skipped") {
    return (
      <Badge variant="warning" size="sm" className={className}>
        <SkipForward />
        <span>{t(($) => $.run_status.skipped)}</span>
      </Badge>
    );
  }
  if (status === "running") {
    return (
      <Badge variant="info" size="sm" dot live className={className}>
        {t(($) => $.run_status.running)}
      </Badge>
    );
  }
  return null;
}

function NameCell({
  autopilot,
  lastRunHidden,
}: {
  autopilot: Autopilot;
  lastRunHidden: boolean;
}) {
  const { t } = useT("autopilots");
  const isPaused = autopilot.status === "paused";
  const isAlertPause =
    Boolean(autopilot.pause_reason) || autopilot.last_run_status === "failed";
  const pauseTitle =
    autopilot.pause_reason === "agent_runtime_required"
      ? t(($) => $.status.paused_runtime_required)
      : autopilot.pause_reason === "project_archived"
        ? t(($) => $.status.paused_project_archived)
        : t(($) => $.status.paused);
  return (
    <CollectionNameCell
      title={autopilot.title}
      muted={isPaused}
      badges={
        <>
          {isPaused ? (
            isAlertPause ? (
              <Badge variant="warning" size="sm" title={pauseTitle}>
                <Pause />
                <span>{t(($) => $.status.paused)}</span>
              </Badge>
            ) : (
              <CollectionTag>{t(($) => $.status.paused)}</CollectionTag>
            )
          ) : autopilot.last_run_at ? (
            <LastRunStatusBadge
              status={autopilot.last_run_status}
              className={lastRunHidden ? undefined : "@2xl:hidden"}
            />
          ) : null}
        </>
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

function TriggerCell({ autopilot }: { autopilot: Autopilot }) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const describeSchedule = useDescribeSchedule();
  const kinds = autopilot.trigger_kinds ?? [];
  // The list API only carries trigger kinds. Reuse cached details for mounted
  // schedule rows rather than infer date filters from the next occurrence.
  const { data: detail } = useQuery({
    ...autopilotDetailOptions(wsId, autopilot.id),
    enabled: kinds.includes("schedule"),
  });
  const schedules =
    detail?.triggers.filter(
      (trigger) => trigger.enabled && trigger.kind === "schedule",
    ) ?? [];
  const excluded = schedules.some(
    (trigger) =>
      trigger.exclude_holidays || trigger.exclude_swap_workdays,
  );
  const scheduleSummary = schedules
    .map((trigger) =>
      describeSchedule(
        parseCalendarSchedule(
          trigger.cron_expression ?? "",
          trigger.timezone ?? "UTC",
          trigger.calendar,
          scheduleExclusions(trigger),
        ),
      ),
    )
    .filter(Boolean)
    .join("; ");
  if (kinds.length === 0) return <CollectionEmptyValue />;
  return (
    <span className="flex min-w-0 items-center gap-2">
      {kinds.map((kind) => {
        // Server-driven enum: unknown kinds get a generic icon + raw label.
        const Icon = TRIGGER_ICONS[kind] ?? Zap;
        const label =
          kind === "schedule" || kind === "webhook" || kind === "api"
            ? t(($) => $.trigger_kind[kind])
            : kind;
        return (
          <span
            key={kind}
            title={kind === "schedule" ? scheduleSummary : undefined}
            className="flex min-w-0 items-center gap-1"
          >
            <Icon className="size-3 shrink-0" />
            <span className="truncate">{label}</span>
            {kind === "schedule" && excluded && (
              <span className="shrink-0 rounded-xs border px-1 text-micro">
                {t(($) => $.schedule_editor.exclusions.badge)}
              </span>
            )}
          </span>
        );
      })}
    </span>
  );
}

function LastRunCell({ autopilot }: { autopilot: Autopilot }) {
  const { t } = useT("autopilots");
  const timeAgo = useTimeAgo();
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
  const statusLabel = knownStatus
    ? t(($) => $.run_status[knownStatus])
    : (status ?? undefined);
  return (
    <>
      <LastRunStatusBadge status={status} />
      <span title={statusLabel} className="truncate tabular-nums">
        {timeAgo(autopilot.last_run_at)}
      </span>
    </>
  );
}

function NextRunCell({
  autopilot,
  resumeAt,
}: {
  autopilot: Autopilot;
  /** When a used-up allowance resets; runs due before that are skipped. */
  resumeAt: string | null;
}) {
  const { t, i18n } = useT("autopilots");
  const formatDate = useFormatLimitDate();
  const next = autopilot.next_run_at;
  if (!next) return <CollectionEmptyValue />;
  return (
    <span className="truncate tabular-nums">
      {isRunSkippedByLimit(next, resumeAt)
        ? t(($) => $.page.next_run_after, { date: formatDate(resumeAt) })
        : formatInTimeZone(next, undefined, i18n.language)}
    </span>
  );
}

function ModeCell({ autopilot }: { autopilot: Autopilot }) {
  const { t } = useT("autopilots");
  const mode = autopilot.execution_mode;
  const label =
    mode === "create_issue" || mode === "run_only"
      ? t(($) => $.execution_mode[mode])
      : mode;
  return <span className="truncate">{label}</span>;
}

// Page

export function AutopilotsPage() {
  const navigation = useNavigation();
  const wsId = useWorkspaceId();
  const shell = useAppShell();
  if (shell?.v1Enabled) return <V1AutomationPage key={wsId} />;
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
  const { t } = useT("autopilots");
  const { t: tLayout } = useT("layout");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const {
    data: autopilots = [],
    isLoading,
    error: listError,
    refetch: refetchList,
  } = useQuery({
    ...autopilotListOptions(wsId),
    enabled: !!wsId,
  });
  const limit = useAutopilotLimit(wsId);
  const resumeAt = limit.resumeAt;

  const { openCreate, dialog: createDialog } = useAutopilotCreate();
  const [selectedIds, setSelectedIds] = useState<ReadonlySet<string>>(
    new Set(),
  );
  // Persisted scope may hold a retired value (e.g. "archived" from an older
  // build) — fall back to "all" instead of stranding the user on an
  // unreachable scope.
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
    all: tLayout(($) => $.panels.autopilots.all),
    active: t(($) => $.status.active),
    paused: t(($) => $.status.paused),
  };

  // Scope counts come from the FULL set (filters never affect them — they
  // are stage inventories, not result counts). API-archived rows (no UI
  // flow creates them) are excluded everywhere.
  const scopeCounts = useMemo<Record<AutopilotScope, number>>(() => {
    let active = 0;
    let paused = 0;
    for (const a of autopilots) {
      if (a.status === "archived") continue;
      if (a.status === "paused") paused++;
      else active++;
    }
    return { all: active + paused, active, paused };
  }, [autopilots]);

  // Rows within the current scope, unfiltered — the filter menu's option
  // lists and counts derive from this.
  const scopeRows = useMemo<Autopilot[]>(() => {
    if (scope === "all") {
      return autopilots.filter((a) => a.status !== "archived");
    }
    return autopilots.filter((a) => a.status === scope);
  }, [autopilots, scope]);

  const narrowed = countActiveFilterDimensions(filters) > 0;

  // Visible rows: filters, then sort.
  const rows = useMemo<Autopilot[]>(() => {
    const filtered = scopeRows.filter((a) => matchesAutopilotFilters(a, filters));

    const dir = sortDirection === "asc" ? 1 : -1;
    filtered.sort((a, b) => {
      if (sortField === "name") {
        return a.title.localeCompare(b.title) * dir;
      }
      if (sortField === "nextRun") {
        // Missing next run sorts last regardless of direction.
        const av = a.next_run_at ? Date.parse(a.next_run_at) : null;
        const bv = b.next_run_at ? Date.parse(b.next_run_at) : null;
        if (av === null && bv === null) return a.title.localeCompare(b.title);
        if (av === null) return 1;
        if (bv === null) return -1;
        return (av - bv) * dir;
      }
      if (sortField === "created") {
        return (Date.parse(a.created_at) - Date.parse(b.created_at)) * dir;
      }
      // lastRun: never-ran rows sort as oldest.
      const av = a.last_run_at ? Date.parse(a.last_run_at) : 0;
      const bv = b.last_run_at ? Date.parse(b.last_run_at) : 0;
      return (av - bv) * dir || a.title.localeCompare(b.title);
    });
    return filtered;
  }, [scopeRows, filters, sortField, sortDirection]);

  const lastRunHidden = hiddenColumns.includes("lastRun");

  const columns = useMemo<CollectionColumn<Autopilot>[]>(
    () => [
      {
        key: "name",
        header: t(($) => $.page.table.name),
        sortKey: "name",
        cell: (a) => <NameCell autopilot={a} lastRunHidden={lastRunHidden} />,
      },
      {
        key: "assignee",
        header: t(($) => $.page.table.assignee),
        width: 124,
        core: true,
        hideable: true,
        cell: (a) => (
          <ActorCell
            type={a.assignee_type}
            id={a.assignee_id}
            hoverCard={a.assignee_type === "agent"}
          />
        ),
      },
      {
        key: "trigger",
        header: t(($) => $.page.table.trigger),
        width: 156,
        hideable: true,
        cell: (a) => <TriggerCell autopilot={a} />,
      },
      {
        key: "lastRun",
        header: t(($) => $.page.table.last_run),
        width: 164,
        sortKey: "lastRun",
        hideable: true,
        cell: (a) => <LastRunCell autopilot={a} />,
      },
      {
        key: "nextRun",
        header: t(($) => $.page.table.next_run),
        width: 128,
        sortKey: "nextRun",
        hideable: true,
        cell: (a) => <NextRunCell autopilot={a} resumeAt={resumeAt} />,
      },
      {
        key: "mode",
        header: t(($) => $.page.table.mode),
        width: 104,
        hideable: true,
        cell: (a) => <ModeCell autopilot={a} />,
      },
      {
        key: "creator",
        header: t(($) => $.page.table.created_by),
        width: 144,
        hideable: true,
        cell: (a) => <ActorCell type={a.created_by_type} id={a.created_by_id} />,
      },
      {
        key: "created",
        header: t(($) => $.page.table.created),
        width: 104,
        sortKey: "created",
        hideable: true,
        cell: (a) => (
          <span className="tabular-nums">
            {new Date(a.created_at).toLocaleDateString(locale)}
          </span>
        ),
      },
    ],
    [t, locale, resumeAt, lastRunHidden],
  );

  const sort: CollectionSort = {
    field: sortField,
    direction: sortDirection,
    onToggle: (field) => handleSort(field as AutopilotSortField),
    onFieldChange: (field) => handleSortFieldSelect(field as AutopilotSortField),
    onDirectionChange: setSortDirection,
  };

  const selectedRows = rows.filter((a) => selectedIds.has(a.id));

  const totalCount = autopilots.length;
  const showEmpty = !isLoading && !listError && totalCount === 0;

  return (
    // relative: positioning anchor for the batch toolbar (page-centered,
    // not viewport-centered).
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
            <CollectionDisplayMenu
              columns={columns}
              hiddenColumns={hiddenColumns}
              onToggleColumn={(key) => toggleColumn(key as AutopilotColumnKey)}
              sort={sort}
            />
            <CollectionCreateButton
              label={t(($) => $.page.new_autopilot)}
              onClick={() => openCreate()}
            />
          </>
        }
      />

      {!listError && !isLoading && !showEmpty && (
        <AutopilotLimitBanner wsId={wsId} limit={limit} />
      )}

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
          getRowId={(a) => a.id}
          getRowHref={(a) => wsPaths.autopilotDetail(a.id)}
          getRowTitle={(a) => a.title}
          rowMenu={(a) => <AutopilotRowActions row={a} />}
          sort={sort}
          selection={{ selectedIds, onChange: setSelectedIds }}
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

      {createDialog}
    </div>
  );
}
