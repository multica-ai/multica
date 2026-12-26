"use client";

import { useEffect, useMemo, type ReactNode } from "react";
import { PRIORITY_DISPLAY_ORDER } from "@multica/core/issues/config";
import { DUE_DATE_FILTERS, FILTER_NONE_VALUE } from "@multica/core/issues/stores/filter-tree";
import {
  INBOX_AGENT_FILTERS,
  INBOX_RECEIVED_FILTERS,
  INBOX_TYPE_GROUPS,
  activeInboxFilterKeys,
  effectiveInboxFilters,
  inboxActorKey,
  inboxActorKeyParts,
  inboxFacetCounts,
  inboxFilterCount,
  inboxFilterValues,
  type InboxFilterKey,
  type InboxFilterSupport,
  type InboxListDimension,
  useInboxFilters,
  useInboxFilterStore,
} from "@multica/core/inbox/filter-store";
import { useQuery } from "@tanstack/react-query";
import { archivedInboxFacetsOptions } from "@multica/core/inbox/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { InboxItem } from "@multica/core/types";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { Button } from "@multica/ui/components/ui/button";
import {
  FilterMenu,
  FilterMenuValueItem,
  useFilterMenuState,
  type FilterMenuDimension,
  type FilterMenuGroup,
  type FilterMenuOpener,
  type FilterMenuValueHit,
} from "../../common/filter-menu";
import { PriorityIcon } from "../../issues/components/priority-icon";
import { StatusIcon } from "../../issues/components/status-icon";
import { useFilterValueCatalog } from "../../issues/components/filter-field-options";
import {
  ActorSubContent,
  FilterOperatorToggle,
  LabelSubContent,
  ProjectSubContent,
} from "../../issues/components/issues-header";
import { useStatusOptions } from "../../issues/utils/status-options";
import { useT } from "../../i18n";
import {
  INBOX_AGENT_ICONS,
  INBOX_FILTER_ICONS,
  INBOX_TYPE_ICONS,
  useInboxFilterChips,
  useInboxFilterLabels,
} from "./inbox-filter-options";

const EMPTY_ISSUE_IDS: ReadonlySet<string> = new Set();
const NO_COUNTS = new Map<string, number>();

const NOTIFICATION_KEYS: readonly InboxFilterKey[] = ["unread", "type", "actor", "received"];
const ISSUE_KEYS: readonly InboxFilterKey[] = [
  "status",
  "priority",
  "agent",
  "project",
  "assignee",
  "label",
  "dueDate",
];
const ALL_KEYS: readonly InboxFilterKey[] = [...NOTIFICATION_KEYS, ...ISSUE_KEYS];

function toMap(record: Record<string, number> | undefined): Map<string, number> {
  return new Map(Object.entries(record ?? {}));
}

/** A value row: hover checkbox, icon, label, and its faceted count. */
function ValueItem({
  checked,
  onToggle,
  icon,
  label,
  count,
}: {
  checked: boolean;
  onToggle: () => void;
  icon: ReactNode;
  label: string;
  count?: number;
}) {
  const { t } = useT("inbox");
  return (
    <FilterMenuValueItem
      checked={checked}
      onToggle={onToggle}
      icon={icon}
      label={label}
      trailing={
        count != null && count > 0 ? (
          <span className="ml-auto shrink-0 whitespace-nowrap pl-3 text-caption tabular-nums text-muted-foreground">
            {t(($) => $.filters.notification_count, { count })}
          </span>
        ) : undefined
      }
    />
  );
}

/** Opens the filter from another control, such as an item of a section's ⋯ menu. */
export type InboxFilterMenuOpener = FilterMenuOpener;

/**
 * The inbox filter, shaped like the issue filter: search, the dimensions in
 * use pinned on top, then notification and issue fields, "is" / "is not" per
 * field, and each field's current value on its row.
 *
 * `items` are the view's notifications, every one rather than one per issue:
 * the notification fields match any notification of an issue.
 */
export function InboxFilterMenu({
  wsId,
  items,
  priorityFilterSupport,
  issueFieldsSupport = "supported",
  activeIssueIds = EMPTY_ISSUE_IDS,
  archived = false,
  sectionTrigger,
  opener,
}: {
  wsId: string;
  items: InboxItem[];
  priorityFilterSupport: InboxFilterSupport;
  issueFieldsSupport?: InboxFilterSupport;
  /** Issues an agent is running or queued on. */
  activeIssueIds?: ReadonlySet<string>;
  archived?: boolean;
  /**
   * In a panel section's header instead of a page header: a plain row button
   * styled by the section, its menu opening to the right.
   */
  sectionTrigger?: { className: string; activeClassName: string };
  /**
   * Opens the menu from elsewhere. The trigger then shows only while filters
   * are set, so a filtered list still says so at a glance.
   */
  opener?: InboxFilterMenuOpener;
}) {
  const { t } = useT("inbox");
  const { t: tIssues } = useT("issues");
  const labels = useInboxFilterLabels();
  const filters = useInboxFilters(wsId);
  // Actions are stable; handlers read them without subscribing to the store.
  const store = useInboxFilterStore.getState();
  const clearPriorityFilters = useInboxFilterStore((state) => state.clearPriorityFilters);
  const clearIssueFieldFilters = useInboxFilterStore((state) => state.clearIssueFieldFilters);
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();

  const effectiveFilters = useMemo(
    () => effectiveInboxFilters(filters, { priority: priorityFilterSupport, issueFields: issueFieldsSupport, archived }),
    [filters, priorityFilterSupport, issueFieldsSupport, archived],
  );
  const menuState = useFilterMenuState<InboxFilterKey>(activeInboxFilterKeys(effectiveFilters), opener);
  const facetsQuery = useQuery({ ...archivedInboxFacetsOptions(wsId, effectiveFilters), enabled: archived && menuState.open });
  const facets = archived ? facetsQuery.data : undefined;
  const activeCount = inboxFilterCount(effectiveFilters);
  const chips = useInboxFilterChips(wsId, effectiveFilters);
  const chipByKey = new Map(chips.map((chip) => [chip.key as InboxFilterKey, chip]));

  // A workspace keeps its filters while its backend changes (Desktop server
  // switch, self-hosted downgrade, rolling deployment). Drop a selection only
  // once incompatibility is confirmed; "unknown" keeps it dormant.
  const hasPriorities = filters.priorities.length > 0;
  const hasIssueFields = filters.projects.length + filters.assignees.length + filters.labels.length + filters.dueDates.length > 0;
  useEffect(() => {
    if (priorityFilterSupport === "unsupported" && hasPriorities) clearPriorityFilters(wsId);
  }, [clearPriorityFilters, hasPriorities, priorityFilterSupport, wsId]);
  useEffect(() => {
    if (issueFieldsSupport === "unsupported" && hasIssueFields) clearIssueFieldFilters(wsId);
  }, [clearIssueFieldFilters, hasIssueFields, issueFieldsSupport, wsId]);

  // Counts are faceted: each respects every other active dimension while
  // ignoring its own, so it says how many rows selecting that value shows.
  const localCounts = useMemo(
    () => (archived || !menuState.open ? null : inboxFacetCounts(items, effectiveFilters, { activeIssueIds })),
    [archived, menuState.open, items, effectiveFilters, activeIssueIds],
  );
  const counts = {
    types: archived ? toMap(facets?.types) : localCounts?.types ?? NO_COUNTS,
    actors: archived ? toMap(facets?.actors) : localCounts?.actors ?? NO_COUNTS,
    statuses: archived ? toMap(facets?.statuses) : localCounts?.statuses ?? NO_COUNTS,
    priorities: archived ? toMap(facets?.priorities) : localCounts?.priorities ?? NO_COUNTS,
    projects: archived ? toMap(facets?.projects) : localCounts?.projects ?? NO_COUNTS,
    assignees: archived ? toMap(facets?.assignees) : localCounts?.assignees ?? NO_COUNTS,
    labels: archived ? toMap(facets?.labels) : localCounts?.labels ?? NO_COUNTS,
    unread: archived ? facets?.unreadCount ?? 0 : localCounts?.unread ?? 0,
  };

  const inboxStatusKeys = useMemo(
    () => [
      ...new Set([
        ...filters.statuses,
        ...Object.keys(facets?.statuses ?? {}),
        ...items.flatMap((item) => (item.issue_status == null ? [] : [item.issue_status])),
      ]),
    ],
    [items, facets, filters.statuses],
  );
  const statusOptions = useStatusOptions(wsId, inboxStatusKeys);
  // The sender list comes from every notification in the view rather than
  // the faceted subset: picking one sender must not remove the others from
  // the menu that offers them. Sorted by name so it does not reshuffle.
  const actorOptions = useMemo(() => {
    const keys = new Set<string>([...filters.actors, ...Object.keys(facets?.actors ?? {})]);
    for (const item of archived ? [] : items) {
      const key = inboxActorKey(item);
      if (key != null) keys.add(key);
    }
    return [...keys]
      .map((key) => {
        const { type, id } = inboxActorKeyParts(key);
        return { key, type, id, name: getActorName(type, id) };
      })
      .sort((a, b) => a.name.localeCompare(b.name));
  }, [items, getActorName, archived, facets, filters.actors]);
  const valueCatalog = useFilterValueCatalog(menuState.query.length > 0);

  const issueFieldsSupported = issueFieldsSupport === "supported";
  // An older archive server ignores type, received and "is not"; offering
  // them there would answer a different question than the one asked.
  const serverOnlySupported = !archived || issueFieldsSupported;
  const available = (key: InboxFilterKey) => {
    switch (key) {
      case "priority":
        return priorityFilterSupport === "supported";
      case "agent":
        return !archived;
      case "actor":
        return actorOptions.length > 0;
      case "project":
      case "assignee":
      case "label":
      case "dueDate":
        return issueFieldsSupported;
      case "type":
      case "received":
        return serverOnlySupported;
      default:
        return true;
    }
  };

  const isSelected = (dimension: InboxListDimension, value: string) =>
    inboxFilterValues(effectiveFilters, dimension).includes(value);
  const toggle = (dimension: InboxListDimension, value: string) =>
    store.toggleFilterValue(wsId, dimension, value);
  const operator = (dimension: InboxListDimension, flush = false) =>
    serverOnlySupported ? (
      <FilterOperatorToggle
        negated={effectiveFilters.negated.includes(dimension)}
        onNegatedChange={(negated) => store.setFilterNegated(wsId, dimension, negated)}
        flush={flush}
      />
    ) : null;
  const actorAvatar = (option: { type: string; id: string; name: string }) => (
    <ActorAvatar
      size="xs"
      name={option.name}
      initials={getActorInitials(option.type, option.id)}
      avatarUrl={getActorAvatarUrl(option.type, option.id)}
      isAgent={option.type === "agent"}
      isSquad={option.type === "squad"}
      isSystem={option.type === "system"}
    />
  );
  const statusIcon = (key: string) => {
    const option = statusOptions.find((candidate) => candidate.key === key);
    return option ? (
      <StatusIcon status={option.key} category={option.category} color={option.color} icon={option.icon} className="size-3.5" />
    ) : null;
  };

  const submenuBody = (key: InboxFilterKey): ReactNode => {
    switch (key) {
      case "unread":
        return (
          <ValueItem
            checked={effectiveFilters.unreadOnly}
            onToggle={() => store.toggleUnreadOnly(wsId)}
            icon={<span className="flex size-3.5 items-center justify-center"><span className="size-1.5 rounded-full bg-brand" /></span>}
            label={labels.unread}
            count={counts.unread}
          />
        );
      case "type":
        return (
          <>
            {operator("type")}
            {INBOX_TYPE_GROUPS.map((type) => {
              const Icon = INBOX_TYPE_ICONS[type];
              return (
                <ValueItem
                  key={type}
                  checked={isSelected("type", type)}
                  onToggle={() => toggle("type", type)}
                  icon={<Icon className="size-3.5 text-muted-foreground" />}
                  label={labels.type[type]}
                  count={counts.types.get(type)}
                />
              );
            })}
          </>
        );
      case "actor":
        return (
          <>
            {operator("actor", true)}
            <div className="min-h-0 max-h-72 overflow-x-hidden overflow-y-auto p-1.5">
              {actorOptions.map((option) => (
                <ValueItem
                  key={option.key}
                  checked={isSelected("actor", option.key)}
                  onToggle={() => toggle("actor", option.key)}
                  icon={actorAvatar(option)}
                  label={option.name}
                  count={counts.actors.get(option.key)}
                />
              ))}
            </div>
          </>
        );
      case "received":
        return INBOX_RECEIVED_FILTERS.map((received) => (
          <ValueItem
            key={received}
            checked={effectiveFilters.received === received}
            onToggle={() => store.setReceived(wsId, received)}
            icon={<INBOX_FILTER_ICONS.received className="size-3.5 text-muted-foreground" />}
            label={labels.received[received]}
          />
        ));
      case "status":
        return (
          <>
            {operator("status")}
            {statusOptions.map((option) => (
              <ValueItem
                key={option.key}
                checked={isSelected("status", option.key)}
                onToggle={() => toggle("status", option.key)}
                icon={statusIcon(option.key)}
                label={option.label}
                count={counts.statuses.get(option.key)}
              />
            ))}
          </>
        );
      case "priority":
        return (
          <>
            {operator("priority")}
            {PRIORITY_DISPLAY_ORDER.map((priority) => (
              <ValueItem
                key={priority}
                checked={isSelected("priority", priority)}
                onToggle={() => toggle("priority", priority)}
                icon={<PriorityIcon priority={priority} />}
                label={tIssues(($) => $.priority[priority])}
                count={counts.priorities.get(priority)}
              />
            ))}
          </>
        );
      case "agent":
        return INBOX_AGENT_FILTERS.map((agent) => {
          const Icon = INBOX_AGENT_ICONS[agent];
          return (
            <ValueItem
              key={agent}
              checked={effectiveFilters.agent === agent}
              onToggle={() => store.setAgent(wsId, agent)}
              icon={<Icon className="size-3.5 text-muted-foreground" />}
              label={labels.agent[agent]}
            />
          );
        });
      case "project":
        return (
          <>
            {operator("project", true)}
            <ProjectSubContent
              counts={counts.projects}
              selected={effectiveFilters.projects.filter((id) => id !== FILTER_NONE_VALUE)}
              onToggle={(id) => toggle("project", id)}
              includeNoProject={isSelected("project", FILTER_NONE_VALUE)}
              onToggleNoProject={() => toggle("project", FILTER_NONE_VALUE)}
              noProjectCount={counts.projects.get(FILTER_NONE_VALUE) ?? 0}
            />
          </>
        );
      case "assignee":
        return (
          <>
            {operator("assignee", true)}
            <ActorSubContent
              counts={counts.assignees}
              selected={effectiveFilters.assignees.flatMap((key) => {
                const { type, id } = inboxActorKeyParts(key);
                return type === "member" || type === "agent" || type === "squad" ? [{ type, id }] : [];
              })}
              onToggle={(actor) => toggle("assignee", `${actor.type}:${actor.id}`)}
              showNoAssignee
              includeNoAssignee={isSelected("assignee", FILTER_NONE_VALUE)}
              onToggleNoAssignee={() => toggle("assignee", FILTER_NONE_VALUE)}
              noAssigneeCount={counts.assignees.get(FILTER_NONE_VALUE) ?? 0}
            />
          </>
        );
      case "label":
        return (
          <>
            {operator("label", true)}
            <LabelSubContent
              counts={counts.labels}
              selected={[...effectiveFilters.labels]}
              onToggle={(id) => toggle("label", id)}
            />
          </>
        );
      case "dueDate":
        return (
          <>
            {operator("dueDate")}
            {DUE_DATE_FILTERS.map((bucket) => (
              <ValueItem
                key={bucket}
                checked={isSelected("dueDate", bucket)}
                onToggle={() => toggle("dueDate", bucket)}
                icon={<INBOX_FILTER_ICONS.dueDate className="size-3.5 text-muted-foreground" />}
                label={labels.dueDate(bucket)}
              />
            ))}
          </>
        );
    }
  };

  // Directory-backed submenus bring their own search and padding.
  const flushContent = (key: InboxFilterKey) =>
    key === "actor" || key === "project" || key === "assignee" || key === "label";
  const dimensions: FilterMenuDimension<InboxFilterKey>[] = ALL_KEYS.filter(available).map((key) => {
    const chip = chipByKey.get(key);
    return {
      key,
      icon: INBOX_FILTER_ICONS[key],
      label: labels.dimension[key],
      activeSummary: chip ? { value: chip.value, negated: chip.negated } : undefined,
      flushContent: flushContent(key),
      renderSubmenu: () => submenuBody(key),
    };
  });

  const groups: FilterMenuGroup<InboxFilterKey>[] = [
    { title: t(($) => $.filters.section_notification), keys: NOTIFICATION_KEYS },
    { title: t(($) => $.filters.section_issue), keys: ISSUE_KEYS },
  ];

  // Search: matching fields keep their submenus; matching values become
  // one-click rows that read as the condition they add.
  const valueHits: FilterMenuValueHit<InboxFilterKey>[] = [];
  if (menuState.query) {
    const listHit = (key: InboxListDimension, value: string, label: string, icon: ReactNode): FilterMenuValueHit<InboxFilterKey> => ({
      key,
      value,
      label,
      icon,
      checked: isSelected(key, value),
      negated: effectiveFilters.negated.includes(key),
      onToggle: () => toggle(key, value),
    });
    if (available("unread")) {
      valueHits.push({
        key: "unread", value: "unread", label: labels.unread, icon: null,
        checked: effectiveFilters.unreadOnly, onToggle: () => store.toggleUnreadOnly(wsId),
      });
    }
    if (available("type")) {
      for (const type of INBOX_TYPE_GROUPS) {
        const Icon = INBOX_TYPE_ICONS[type];
        valueHits.push(listHit("type", type, labels.type[type], <Icon className="size-3.5 text-muted-foreground" />));
      }
    }
    for (const option of actorOptions) valueHits.push(listHit("actor", option.key, option.name, actorAvatar(option)));
    if (available("received")) {
      for (const received of INBOX_RECEIVED_FILTERS) {
        valueHits.push({
          key: "received", value: received, label: labels.received[received], icon: null,
          checked: effectiveFilters.received === received, onToggle: () => store.setReceived(wsId, received),
        });
      }
    }
    for (const option of statusOptions) valueHits.push(listHit("status", option.key, option.label, statusIcon(option.key)));
    if (available("priority")) {
      for (const option of valueCatalog("priority")) valueHits.push(listHit("priority", option.value, option.label, option.icon));
    }
    if (available("agent")) {
      for (const agent of INBOX_AGENT_FILTERS) {
        valueHits.push({
          key: "agent", value: agent, label: labels.agent[agent], icon: null,
          checked: effectiveFilters.agent === agent, onToggle: () => store.setAgent(wsId, agent),
        });
      }
    }
    for (const dimension of ["project", "assignee", "label", "dueDate"] as const) {
      if (!available(dimension)) continue;
      for (const option of valueCatalog(dimension)) valueHits.push(listHit(dimension, option.value, option.label, option.icon));
    }
  }

  const triggerLabel =
    activeCount > 0
      ? t(($) => $.filters.active_count, { count: activeCount })
      : t(($) => $.filters.tooltip);

  const headerNotice =
    archived && (facetsQuery.isLoading || facetsQuery.isError) ? (
      <>
        {facetsQuery.isLoading && (
          <p role="status" className="px-2 py-1 text-caption text-muted-foreground">
            {t(($) => $.list.loading_more)}
          </p>
        )}
        {facetsQuery.isError && (
          <div className="px-2 py-1">
            <p role="alert" className="text-caption text-destructive">
              {t(($) => $.errors.filters_load_failed)}
            </p>
            <Button variant="ghost" size="sm" onClick={() => { void facetsQuery.refetch(); }}>
              {t(($) => $.list.retry)}
            </Button>
          </div>
        )}
      </>
    ) : undefined;

  return (
    <FilterMenu
      state={menuState}
      activeCount={activeCount}
      triggerLabel={triggerLabel}
      dimensions={dimensions}
      groups={groups}
      valueHits={valueHits}
      onReset={() => store.clearFilters(wsId)}
      headerNotice={headerNotice}
      sectionTrigger={sectionTrigger}
      opener={opener}
    />
  );
}
