"use client";

import { useCallback, useMemo, useState } from "react";
import {
  AlertCircle,
  Bot,
  CircleSlash,
  Clock,
  Lock,
  PlugZap,
} from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import type {
  Agent,
  AgentRuntime,
  MemberWithUser,
} from "@multica/core/types";
import {
  type AgentActivity,
  agentRunCounts30dOptions,
  effectiveAccessScope,
  isAgentRuntimeBound,
  useWorkspaceActivityMap,
  useWorkspacePresenceMap,
  type AgentPresenceDetail,
} from "@multica/core/agents";
import {
  type AgentListFilters,
  useAgentsViewStore,
  AGENT_SCOPES,
  type AgentColumnKey,
  type AgentsScope,
  type AgentSortField,
} from "@multica/core/agents/stores";
import { useAuthStore } from "@multica/core/auth";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { V1_SIDEBAR_AGENTS_ENABLED, getV1LatestChatByAgent } from "@multica/core/navigation";
import { matchesMetadataFilter } from "@multica/core/metadata";
import { useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import {
  agentListOptions,
  memberListOptions,
} from "@multica/core/workspace/queries";
import { runtimeDisplayLabel, runtimeListOptions } from "@multica/core/runtimes";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { useNavigation } from "../../navigation";
import { ActorAvatar } from "../../common/actor-avatar";
import { useMetadataGrouping, useMetadataGroups } from "../../common/metadata-filter";
import { ProviderLogo } from "../../runtimes/components/provider-logo";
import {
  CollectionCreateButton,
  CollectionNoMatches,
  CollectionPageHeader,
  CollectionPageState,
  CollectionResetButton,
  CollectionScopeItems,
  CollectionSearch,
} from "../../layout/collection-page";
import { useAppShell } from "../../layout/app-shell-context";
import { V1AgentSidebarStarCell } from "../../layout/v1-agent-sidebar-toggle";
import { V1AgentsDirectoryTabs } from "../../layout/v1-section-tabs";
import {
  CollectionDisplayMenu,
  CollectionEmptyValue,
  CollectionList,
  CollectionNameCell,
  CollectionTag,
  type CollectionColumn,
  type CollectionSort,
} from "../../layout/collection-list";
import { AgentRowActions } from "./agent-row-actions";
import { AgentSetupChecklist } from "./agent-setup-checklist";
import {
  AgentListFilterMenu,
  countActiveFilterDimensions,
} from "./agent-list-toolbar";
import { useLocale, useT } from "../../i18n";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";

export interface AgentListRow {
  agent: Agent;
  runtime: AgentRuntime | null;
  presence: AgentPresenceDetail | null;
  activity: AgentActivity | null;
  runCount: number;
  /** Days since the last bucket with runs; null = nothing in the window. */
  lastActiveDays: number | null;
  owner: MemberWithUser | null;
  isOwnedByMe: boolean;
  canManage: boolean;
}

// Most recent activity bucket with runs, as "days ago" (0 = today).
// Day-granularity by design — derived from the same 30-day buckets the
// detail page charts, no extra API.
function lastActiveDaysAgo(activity: AgentActivity | null): number | null {
  if (!activity) return null;
  for (let i = activity.buckets.length - 1; i >= 0; i--) {
    const bucket = activity.buckets[i];
    if (bucket && bucket.total > 0) return activity.buckets.length - 1 - i;
  }
  return null;
}

/**
 * List search: the query, trimmed and case-folded, matches the name or the
 * description, directly or by pinyin. An empty query matches every row.
 */
export function matchesAgentSearch(row: AgentListRow, search: string): boolean {
  const query = search.trim().toLowerCase();
  if (!query) return true;
  const { name, description } = row.agent;
  return (
    name.toLowerCase().includes(query) ||
    matchesPinyin(name, query) ||
    (!!description &&
      (description.toLowerCase().includes(query) ||
        matchesPinyin(description, query)))
  );
}

/**
 * Pure row-filter predicate: returns true if the row matches all active
 * filter dimensions. Empty filter arrays are inactive (the row passes). The
 * `access` dimension derives its key via `effectiveAccessScope` so the column
 * and the filter share one derivation. Exported for testing — the page wires
 * it inside its `useMemo`.
 */
export function rowMatchesFilters(
  row: AgentListRow,
  filters: AgentListFilters,
): boolean {
  if (
    filters.availability.length > 0 &&
    (!row.presence || !filters.availability.includes(row.presence.availability))
  ) {
    return false;
  }
  if (
    filters.runtimes.length > 0 &&
    !filters.runtimes.includes(row.agent.runtime_id)
  ) {
    return false;
  }
  if (
    filters.owners.length > 0 &&
    (!row.agent.owner_id || !filters.owners.includes(row.agent.owner_id))
  ) {
    return false;
  }
  if (
    filters.models.length > 0 &&
    !filters.models.includes(row.agent.model)
  ) {
    return false;
  }
  if (
    filters.access.length > 0 &&
    !filters.access.includes(
      effectiveAccessScope(
        row.agent.permission_mode,
        row.agent.invocation_targets,
      ),
    )
  ) {
    return false;
  }
  return matchesMetadataFilter(row.agent.metadata, filters.metadata);
}

/**
 * Bulk-access dialog confirm-button enablement is centralized in
 * `@multica/core/agents` as `isAccessChangeReady` (MUL-3963). The dialog
 * consumes it; the picker also gates its internal Save button on the same
 * predicate (its own Save button is hidden via `hideFooter` in the bulk flow).
 */
import { isAccessChangeReady } from "@multica/core/agents";
import { AgentBatchToolbar } from "./agent-batch-toolbar";
import { AgentsIntro } from "./agents-intro";
export { isAccessChangeReady };

export interface AgentsPageProps {
  /** Desktop-only daemon wiring, currently unused by the list (kept for
   *  platform-layer compatibility; the runtime filter lists runtimes by
   *  name rather than grouped machines). */
  localDaemonId?: string | null;
  localMachineName?: string | null;
  hasLocalMachine?: boolean;
}

// Page header

function ListError({
  listError,
  onRetry,
}: {
  listError: unknown;
  onRetry: () => void;
}) {
  const { t } = useT("agents");
  return (
    <CollectionPageState
      role="alert"
      tone="destructive"
      icon={AlertCircle}
      title={t(($) => $.page.list_load_failed)}
      description={
        listError instanceof Error
          ? listError.message
          : t(($) => $.page.list_load_failed_default)
      }
      actions={
        <Button type="button" variant="outline" size="sm" onClick={onRetry}>
          {t(($) => $.page.try_again)}
        </Button>
      }
    />
  );
}

// Cells

function NameCell({
  row,
  showStatusDot,
  showYouTag,
}: {
  row: AgentListRow;
  showStatusDot: boolean;
  showYouTag: boolean;
}) {
  const { t } = useT("agents");
  const { agent, isOwnedByMe } = row;
  const isArchived = !!agent.archived_at;
  const isPrivate = agent.visibility === "private";
  return (
    <CollectionNameCell
      icon={
        <ActorAvatar
          actorType="agent"
          actorId={agent.id}
          size="sm"
          className={`shrink-0 ${isArchived ? "opacity-50 grayscale" : ""}`}
          showStatusDot={showStatusDot}
        />
      }
      title={agent.name}
      muted={isArchived}
      badges={
        <>
          {isPrivate && !isArchived && (
            <Tooltip>
              <TooltipTrigger
                render={
                  <Lock
                    aria-label={t(($) => $.visibility.private.label)}
                    className="h-3 w-3 shrink-0 text-faint-foreground"
                  />
                }
              />
              <TooltipContent>{t(($) => $.visibility.private.tooltip)}</TooltipContent>
            </Tooltip>
          )}
          {isOwnedByMe && showYouTag && (
            <CollectionTag>{t(($) => $.row.you)}</CollectionTag>
          )}
        </>
      }
      description={agent.description || undefined}
    />
  );
}

// Quiet routine status, prominent exception badges: online rows drop the
// filled pill so unstable, unbound, offline-with-queued, and offline rows
// stand out immediately without relying on color or hover alone.
function StatusCell({ row }: { row: AgentListRow }) {
  const { t } = useT("agents");
  const { agent, presence } = row;
  if (agent.archived_at) {
    return (
      <span className="truncate text-muted-foreground">
        {t(($) => $.row.archived)}
      </span>
    );
  }
  if (!isAgentRuntimeBound(agent)) {
    return (
      <Badge variant="warning" size="sm" className="max-w-full">
        <AlertCircle />
        <span className="truncate">{t(($) => $.row.needs_runtime)}</span>
      </Badge>
    );
  }
  if (!presence) return <CollectionEmptyValue />;
  const active = presence.runningCount + presence.queuedCount;
  const isWorking = presence.runningCount > 0;
  const queuedOnly = !isWorking && presence.queuedCount > 0;
  const workloadLabel = queuedOnly
    ? t(($) => $.row.queued_count, { count: presence.queuedCount })
    : t(($) => $.row.task_count, { count: active });

  if (presence.availability === "unstable") {
    return (
      <>
        <Badge variant="warning" size="sm">
          <PlugZap />
          <span>{t(($) => $.availability.unstable)}</span>
        </Badge>
        {active > 0 && (
          <span className="truncate font-medium text-warning tabular-nums">
            {workloadLabel}
          </span>
        )}
      </>
    );
  }

  if (presence.availability === "offline") {
    if (active > 0) {
      return (
        <Badge variant="warning" size="sm" className="max-w-full">
          <Clock />
          <span className="truncate">
            {t(($) => $.availability.offline)} · {workloadLabel}
          </span>
        </Badge>
      );
    }
    return (
      <Badge variant="neutral" size="sm">
        <CircleSlash />
        <span>{t(($) => $.availability.offline)}</span>
      </Badge>
    );
  }

  return (
    <>
      <span className="inline-flex shrink-0 items-center gap-1.5">
        <span
          aria-hidden="true"
          data-live={isWorking ? "" : undefined}
          className="relative inline-flex size-1.5 shrink-0 items-center justify-center text-success"
        >
          {isWorking ? (
            <span className="animate-badge-live absolute inset-0 rounded-full bg-current" />
          ) : null}
          <span className="size-1.5 rounded-full bg-current" />
        </span>
        <span
          className={
            isWorking ? "font-medium text-foreground" : "text-muted-foreground"
          }
        >
          {t(($) => $.availability[presence.availability])}
        </span>
      </span>
      {active > 0 && (
        <span
          className={
            isWorking
              ? "truncate font-medium text-brand tabular-nums"
              : "truncate text-muted-foreground tabular-nums"
          }
        >
          {workloadLabel}
        </span>
      )}
    </>
  );
}

// Owner = the agent's owner_id, which is set to the creator at creation and
// never transferred (so owner ≡ creator). It carries management rights, so
// the column is "Owner", not "Created by".
function OwnerCell({ row }: { row: AgentListRow }) {
  const { agent, owner } = row;
  if (!agent.owner_id) return <CollectionEmptyValue />;
  return (
    <>
      <ActorAvatar actorType="member" actorId={agent.owner_id} size="sm" />
      <span className="min-w-0 truncate">
        {owner?.name ?? agent.owner_id.slice(0, 8)}
      </span>
    </>
  );
}

// Effective access scope derived from permission_mode + invocation_targets
// (not the lossy derived `visibility`). Text label, not icon-only, so screen
// readers announce the scope.
export function AccessCell({ row }: { row: AgentListRow }) {
  const { t } = useT("agents");
  const scope = useMemo(
    () =>
      effectiveAccessScope(
        row.agent.permission_mode,
        row.agent.invocation_targets,
      ),
    [row.agent.permission_mode, row.agent.invocation_targets],
  );
  const label = t(($) =>
    scope === "workspace"
      ? $.access.scope_labels.workspace
      : scope === "specific-people"
        ? $.access.scope_labels.specific_people
        : $.access.scope_labels.owner_only,
  );
  return <span className="min-w-0 truncate">{label}</span>;
}

function RuntimeCell({
  row,
  showUnboundWarning,
}: {
  row: AgentListRow;
  showUnboundWarning: boolean;
}) {
  const { t } = useT("agents");
  if (!isAgentRuntimeBound(row.agent)) {
    if (!showUnboundWarning) return <CollectionEmptyValue />;
    return (
      <span className="truncate text-warning">
        {t(($) => $.row.needs_runtime)}
      </span>
    );
  }
  const runtime = row.runtime;
  if (!runtime) return <CollectionEmptyValue />;
  // Provider mark before the label: scanning this column for "which of these
  // run on Codex" is a shape match, not a read.
  return (
    <>
      <ProviderLogo provider={runtime.provider} className="h-3.5 w-3.5 shrink-0" />
      <span className="min-w-0 truncate">{runtimeDisplayLabel(runtime)}</span>
    </>
  );
}

function LastActiveCell({ row }: { row: AgentListRow }) {
  const { t } = useT("agents");
  const days = row.lastActiveDays;
  if (days === null) {
    return (
      <span className="truncate">
        {row.agent.archived_at ? "—" : t(($) => $.last_active.none)}
      </span>
    );
  }
  return (
    <span className="tabular-nums">
      {days === 0
        ? t(($) => $.last_active.today)
        : t(($) => $.last_active.days_ago, { count: days })}
    </span>
  );
}

// Page

const agentRowMetadata = (row: AgentListRow) => row.agent.metadata;

export function AgentsPage(_props: AgentsPageProps = {}) {
  const { t } = useT("agents");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const currentUser = useAuthStore((s) => s.user);
  const guest = useIsGuest(wsId || undefined);
  const shell = useAppShell();
  const v1Enabled = Boolean(shell?.v1Enabled);
  const starsEnabled = V1_SIDEBAR_AGENTS_ENABLED && v1Enabled && !guest;

  const {
    data: agents = [],
    isLoading,
    error: listError,
    refetch: refetchList,
  } = useQuery(agentListOptions(wsId));
  const { data: runtimes = [], isSuccess: runtimesLoaded } = useQuery(
    runtimeListOptions(wsId),
  );
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: runCountsRaw = [], isPending: runCountsPending } = useQuery(
    agentRunCounts30dOptions(wsId),
  );
  const { data: chatSessions = [] } = useQuery({
    ...chatSessionsOptions(wsId),
    enabled: starsEnabled && !!wsId,
  });
  const latestChatByAgent = useMemo(
    () => (starsEnabled ? getV1LatestChatByAgent(chatSessions) : new Map<string, number>()),
    [starsEnabled, chatSessions],
  );
  const { byAgent: presenceMap, loading: presenceLoading } =
    useWorkspacePresenceMap(wsId);
  const { byAgent: activityMap, loading: activityLoading } =
    useWorkspaceActivityMap(wsId);

  const [selectedIds, setSelectedIds] = useState<ReadonlySet<string>>(
    new Set(),
  );
  const rawScope = useAgentsViewStore((s) => s.scope);
  // The Multica 1.0 sidebar opens this page as the directory of everyone's
  // agents, so a new member must not land on an empty "My agents".
  const scope: AgentsScope =
    rawScope && AGENT_SCOPES.includes(rawScope) ? rawScope : v1Enabled ? "all" : "mine";
  const setScope = useAgentsViewStore((s) => s.setScope);
  const sortField = useAgentsViewStore((s) => s.sortField);
  const sortDirection = useAgentsViewStore((s) => s.sortDirection);
  const hiddenColumns = useAgentsViewStore((s) => s.hiddenColumns);
  const filters = useAgentsViewStore((s) => s.filters);
  const handleSort = useAgentsViewStore((s) => s.toggleSort);
  const handleSortFieldSelect = useAgentsViewStore((s) => s.setSortField);
  const setSortDirection = useAgentsViewStore((s) => s.setSortDirection);
  const toggleColumn = useAgentsViewStore((s) => s.toggleColumn);
  const toggleFilter = useAgentsViewStore((s) => s.toggleFilter);
  const clearFilters = useAgentsViewStore((s) => s.clearFilters);
  const groupBy = useAgentsViewStore((s) => s.groupBy);
  const setGroupBy = useAgentsViewStore((s) => s.setGroupBy);
  // Session-only, so the query survives opening an agent and coming back.
  const search = useAgentsViewStore((s) => s.search);
  const setSearch = useAgentsViewStore((s) => s.setSearch);

  const runtimesById = useMemo(() => {
    const m = new Map<string, AgentRuntime>();
    for (const r of runtimes) m.set(r.id, r);
    return m;
  }, [runtimes]);

  const runCountsById = useMemo(() => {
    const m = new Map<string, number>();
    for (const r of runCountsRaw) m.set(r.agent_id, r.run_count);
    return m;
  }, [runCountsRaw]);

  const membersById = useMemo(() => {
    const m = new Map<string, MemberWithUser>();
    for (const mem of members) m.set(mem.user_id, mem);
    return m;
  }, [members]);

  const isWorkspaceAdmin = useMemo(() => {
    if (!currentUser) return false;
    const me = members.find((m) => m.user_id === currentUser.id);
    return me?.role === "owner" || me?.role === "admin";
  }, [members, currentUser]);

  // Scope counts come from the FULL set (filters never affect them).
  // Archived ignores the ownership lens (see the view store comment).
  const scopeCounts = useMemo<Record<AgentsScope, number>>(() => {
    let mine = 0;
    let all = 0;
    let archived = 0;
    for (const a of agents) {
      if (a.archived_at) {
        archived++;
        continue;
      }
      all++;
      if (currentUser && a.owner_id === currentUser.id) mine++;
    }
    return { mine, all, archived };
  }, [agents, currentUser]);

  // Rows within the current scope, unfiltered, fully assembled — the
  // filter menu's option lists derive from this; cells never pull their
  // own queries.
  const scopeRows = useMemo<AgentListRow[]>(() => {
    const inScope = agents.filter((a) => {
      if (scope === "archived") return !!a.archived_at;
      if (a.archived_at) return false;
      if (scope === "mine") {
        return !!currentUser && a.owner_id === currentUser.id;
      }
      return true;
    });
    return inScope.map((agent) => {
      const isOwner = !!currentUser?.id && agent.owner_id === currentUser.id;
      const activity = activityMap.get(agent.id) ?? null;
      return {
        agent,
        runtime: runtimesById.get(agent.runtime_id) ?? null,
        presence: presenceMap.get(agent.id) ?? null,
        activity,
        runCount: runCountsById.get(agent.id) ?? 0,
        lastActiveDays: lastActiveDaysAgo(activity),
        owner: agent.owner_id ? membersById.get(agent.owner_id) ?? null : null,
        isOwnedByMe: isOwner,
        canManage: isWorkspaceAdmin || isOwner,
      };
    });
  }, [
    agents,
    scope,
    currentUser,
    runtimesById,
    membersById,
    presenceMap,
    activityMap,
    runCountsById,
    isWorkspaceAdmin,
  ]);

  // Visible rows: search and filters, then sort.
  const rows = useMemo<AgentListRow[]>(() => {
    const filtered = scopeRows.filter(
      (row) => matchesAgentSearch(row, search) && rowMatchesFilters(row, filters),
    );

    const dir = sortDirection === "asc" ? 1 : -1;
    filtered.sort((a, b) => {
      if (sortField === "name") {
        return a.agent.name.localeCompare(b.agent.name) * dir;
      }
      if (sortField === "runs") {
        return (a.runCount - b.runCount) * dir ||
          a.agent.name.localeCompare(b.agent.name);
      }
      if (sortField === "created") {
        return (
          (Date.parse(a.agent.created_at) - Date.parse(b.agent.created_at)) *
          dir
        );
      }
      // lastActive: smaller daysAgo = more recent. "desc" (the default)
      // means most recently active first; never-active rows sort last in
      // both directions. Run count breaks ties.
      const av = a.lastActiveDays ?? Number.POSITIVE_INFINITY;
      const bv = b.lastActiveDays ?? Number.POSITIVE_INFINITY;
      const byDays = sortDirection === "desc" ? av - bv : bv - av;
      return (
        byDays || b.runCount - a.runCount ||
        a.agent.name.localeCompare(b.agent.name)
      );
    });
    return filtered;
  }, [scopeRows, search, filters, sortField, sortDirection]);

  const metadatas = useMemo(() => scopeRows.map(agentRowMetadata), [scopeRows]);
  const grouping = useMetadataGrouping(metadatas, groupBy, setGroupBy);
  const groups = useMetadataGroups(rows, grouping, agentRowMetadata);

  const noMatchText = useMemo(() => {
    const query = search.trim();
    if (query) {
      if (scope === "archived") {
        return t(($) => $.no_matches.search_archived, { query });
      }
      if (countActiveFilterDimensions(filters) > 0) {
        return t(($) => $.no_matches.search_active_filtered, { query });
      }
      return t(($) => $.no_matches.search_active, { query });
    }
    if (scope === "archived") return t(($) => $.no_matches.no_archived);
    if (countActiveFilterDimensions(filters) > 0) {
      return t(($) => $.no_matches.no_filter_match);
    }
    return null;
  }, [filters, scope, search, t]);

  // Straight to the manual form: a duplicate already has every field decided,
  // so the method chooser would be a step with nothing to choose.
  const duplicateHref = useCallback(
    (agent: Agent) =>
      `${paths.newAgentManual()}?duplicate=${encodeURIComponent(agent.id)}`,
    [paths],
  );

  const selectedRows = rows.filter((row) => selectedIds.has(row.agent.id));

  const statusColumnHidden = hiddenColumns.includes("status");

  const columns = useMemo<CollectionColumn<AgentListRow>[]>(
    () => [
      {
        key: "name",
        header: t(($) => $.columns.agent),
        sortKey: "name",
        cell: (row) => (
          <NameCell
            row={row}
            showStatusDot={statusColumnHidden}
            showYouTag={scope !== "mine"}
          />
        ),
      },
      {
        key: "status",
        // Sized for "Offline · 2 queued" / "Online · 2 runs" without clipping.
        header: t(($) => $.columns.status),
        width: 156,
        core: true,
        hideable: true,
        cell: (row) => <StatusCell row={row} />,
      },
      {
        key: "owner",
        header: t(($) => $.columns.owner),
        width: 132,
        hideable: true,
        cell: (row) => <OwnerCell row={row} />,
      },
      {
        key: "access",
        header: t(($) => $.columns.access),
        width: 120,
        hideable: true,
        cell: (row) => <AccessCell row={row} />,
      },
      {
        key: "runtime",
        header: t(($) => $.columns.runtime),
        width: 152,
        hideable: true,
        cell: (row) => (
          <RuntimeCell row={row} showUnboundWarning={statusColumnHidden} />
        ),
      },
      {
        key: "model",
        header: t(($) => $.columns.model),
        width: 140,
        hideable: true,
        cell: (row) => (
          <TruncatedTooltip content={row.agent.model || undefined}>
            <span className="min-w-0 truncate">{row.agent.model || "—"}</span>
          </TruncatedTooltip>
        ),
      },
      {
        key: "lastActive",
        header: t(($) => $.columns.last_active),
        width: 104,
        sortKey: "lastActive",
        hideable: true,
        cell: (row) => <LastActiveCell row={row} />,
      },
      {
        key: "runs",
        header: t(($) => $.columns.runs),
        width: 48,
        align: "end",
        sortKey: "runs",
        hideable: true,
        className: "font-mono tabular-nums",
        cell: (row) => row.runCount.toLocaleString(locale),
      },
      {
        key: "created",
        header: t(($) => $.columns.created),
        width: 104,
        sortKey: "created",
        hideable: true,
        cell: (row) => (
          <span className="tabular-nums">
            {new Date(row.agent.created_at).toLocaleDateString(locale)}
          </span>
        ),
      },
      ...(starsEnabled && scope !== "archived"
        ? [
            {
              key: "sidebar",
              width: 24,
              core: true,
              interactive: true,
              cell: (row: AgentListRow) => (
                <V1AgentSidebarStarCell
                  wsId={wsId}
                  entry={{ kind: "agent", agent: row.agent }}
                  lastChatAt={latestChatByAgent.get(row.agent.id) ?? 0}
                />
              ),
            },
          ]
        : []),
    ],
    [t, locale, starsEnabled, scope, wsId, latestChatByAgent, statusColumnHidden],
  );

  const sort: CollectionSort = {
    field: sortField,
    direction: sortDirection,
    onToggle: (field) => handleSort(field as AgentSortField),
    onFieldChange: (field) => handleSortFieldSelect(field as AgentSortField),
    onDirectionChange: setSortDirection,
  };

  const showEmpty = !listError && !isLoading && agents.length === 0;
  const hasNarrowing =
    countActiveFilterDimensions(filters) > 0 || search.trim() !== "";
  const resetNarrowing = () => {
    clearFilters();
    setSearch("");
  };
  const scopeTitles: Record<AgentsScope, string> = {
    mine: t(($) => $.page.scope_title.mine),
    all: t(($) => $.page.scope_title.all),
    archived: t(($) => $.page.scope_title.archived),
  };
  const openCreate = () => navigation.push(paths.newAgent());

  // The active sort field / availability filter reads columns that arrive in
  // separate queries from the main agent list (activity → lastActiveDays,
  // run-counts → runCount, presence → availability). Rendering real rows
  // before those land would sort on placeholder values (lastActiveDays
  // null→Infinity, runCount 0) and visibly re-order the list once each query
  // resolves. Gate the first real paint on exactly the auxiliary queries the
  // current sort / filter depends on — nothing for name/created, run-counts
  // for runs, activity + run-counts (its tiebreaker) for the default
  // lastActive, plus presence whenever an availability filter is active. The
  // queries still run in parallel, so this defers the first paint by at most
  // one extra round-trip (shown as skeleton) and never serialises them. An
  // empty workspace (showEmpty) skips the gate so the empty state is never
  // blocked on the auxiliary queries.
  const needsRunCounts = sortField === "lastActive" || sortField === "runs";
  const needsActivity = sortField === "lastActive";
  const needsPresence = filters.availability.length > 0;
  const listReady =
    (!needsActivity || !activityLoading) &&
    (!needsRunCounts || !runCountsPending) &&
    (!needsPresence || !presenceLoading);

  return (
    // relative: positioning anchor for the batch toolbar (page-centered,
    // not viewport-centered).
    <div className="relative flex flex-1 min-h-0 flex-col">
      <CollectionPageHeader
        icon={Bot}
        title={scopeTitles[scope]}
        menu={
          <CollectionScopeItems
            value={scope}
            onChange={setScope}
            options={AGENT_SCOPES.map((value) => ({
              value,
              label: scopeTitles[value],
              count: scopeCounts[value],
            }))}
          />
        }
        tools={
          <>
            <V1AgentsDirectoryTabs />
            <AgentListFilterMenu
              filters={filters}
              onToggleFilter={toggleFilter}
              allRows={scopeRows}
              members={members}
            />
            <CollectionSearch
              value={search}
              onChange={setSearch}
              label={t(($) => $.page.search)}
            />
            {hasNarrowing ? <CollectionResetButton onClick={resetNarrowing} /> : null}
          </>
        }
        actions={
          <>
            <CollectionDisplayMenu
              columns={columns}
              hiddenColumns={hiddenColumns}
              onToggleColumn={(key) => toggleColumn(key as AgentColumnKey)}
              sort={sort}
              grouping={grouping}
            />
            <CollectionCreateButton
              label={t(($) => $.page.new_agent)}
              onClick={openCreate}
            />
          </>
        }
      />

      {listError ? (
        <ListError listError={listError} onRetry={() => refetchList()} />
      ) : showEmpty ? (
        <AgentsIntro
          onCreate={openCreate}
          checklist={
            runtimesLoaded ? (
              <AgentSetupChecklist
                hasRuntime={runtimes.length > 0}
                runtimesHref={paths.runtimes()}
              />
            ) : null
          }
        />
      ) : (
        <CollectionList
          label={scopeTitles[scope]}
          columns={columns}
          hiddenColumns={hiddenColumns}
          rows={rows}
          groups={groups}
          collapsibleGroups
          loading={isLoading || !listReady}
          getRowId={(row) => row.agent.id}
          getRowHref={(row) => paths.agentDetail(row.agent.id)}
          getRowTitle={(row) => row.agent.name}
          rowMenu={(row) => (
            <AgentRowActions
              agent={row.agent}
              presence={row.presence}
              canManage={row.canManage}
              duplicateHref={duplicateHref(row.agent)}
              lastChatAt={latestChatByAgent.get(row.agent.id) ?? 0}
            />
          )}
          sort={sort}
          selection={{ selectedIds, onChange: setSelectedIds }}
          empty={
            <CollectionNoMatches
              title={t(($) => $.no_matches.title)}
              description={noMatchText}
              onReset={resetNarrowing}
              hasFilters={countActiveFilterDimensions(filters) > 0}
              hasSearch={search.trim() !== ""}
            />
          }
        />
      )}

      <AgentBatchToolbar
        rows={selectedRows}
        members={members}
        currentUserId={currentUser?.id ?? null}
        onClear={() => setSelectedIds(new Set())}
      />

    </div>
  );
}
