"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence } from "motion/react";
import { Check, ChevronRight } from "@multica/ui/icons";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { useReducedMotion } from "@multica/core/appearance";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import type { V1InboxWorkingScope, V1WorkspaceSidebarPrefs } from "@multica/core/navigation";
import type { useV1SidebarEdits } from "../../layout/use-v1-sidebar-edits";
import { PanelDisclosure } from "../../layout/panel-nav";
import { issueRouteRef, paths, useWorkspaceSlug } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { useOptionalNavigation } from "../../navigation";
import { IssueAgentActivityIndicator } from "../../issues/components/issue-agent-activity-indicator";
import { StatusIcon } from "../../issues/components/status-icon";
import { useStatusLabel } from "../../issues/utils/status-label";
import { useT } from "../../i18n";
import { useInboxContextMenu } from "./inbox-context-menu";
import { useTypeLabels } from "./inbox-detail-label";
import { getInboxDisplayTitle, inboxIssueRef, isQuotaNotice } from "./inbox-display";
import {
  InboxList,
  type InboxListHandle,
  type InboxListKeptRow,
  type InboxListLiveMotion,
  type InboxListSection,
} from "./inbox-list";
import { InboxRowTime, useTimeAgo } from "./inbox-row-time";
import { InboxRowMenu } from "./inbox-row-menu";
import { handleListArrowKey, scrollRowIntoView, useIssueRowActivation } from "./inbox-row-navigation";
import {
  V1AnimatedInboxRow,
  V1CollapsedWorkingPulse,
  V1RowArrivalHighlight,
  V1WorkingShelfPresence,
  useV1InboxMotion,
} from "./v1-inbox-motion";
import { workingEntryTime, type V1InboxWorkingEntry } from "./v1-inbox-sections";

const NO_ITEMS: readonly InboxItem[] = [];

type SplitNavigationTarget =
  | { kind: "needsMe"; key: string; index: number; item: InboxItem }
  | { kind: "working"; key: string; entry: V1InboxWorkingEntry };

function V1CompactWorkingRow({
  wsId,
  entry,
  isSelected,
  isSettled = false,
  onSelect,
}: {
  wsId: string;
  entry: V1InboxWorkingEntry;
  isSelected: boolean;
  isSettled?: boolean;
  onSelect: () => void;
}) {
  const { t: tIssues } = useT("issues");
  const timeAgo = useTimeAgo();
  const typeLabels = useTypeLabels();
  const openContextMenu = useInboxContextMenu();
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();

  const needsIssueFallback =
    entry.kind === "issue" && !entry.issueTitle && !!wsId && !!entry.issueId;
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, entry.issueId),
    enabled: needsIssueFallback,
  });

  const isInbox = entry.kind === "inbox";
  const showUnread = isInbox && !isSettled && entry.item.read !== true;
  const title = isInbox
    ? isQuotaNotice(entry.item.type)
      ? typeLabels[entry.item.type]
      : getInboxDisplayTitle(entry.item)
    : (issue?.title ?? entry.issueTitle);
  const identifier = isInbox
    ? (entry.issueIdentifier ?? entry.item.issue_identifier ?? entry.item.details?.issue_identifier ?? undefined)
    : (issue?.identifier ?? entry.issueIdentifier);
  const status = entry.status ?? "running";
  const isQueued = status === "queued";
  const createdAt = workingEntryTime(entry);
  const actorType = entry.agentId
    ? "agent"
    : isInbox
      ? (entry.item.actor_type ?? entry.item.recipient_type)
      : null;
  const actorId = entry.agentId
    ? entry.agentId
    : isInbox
      ? (entry.item.actor_id ?? entry.item.recipient_id)
      : null;

  const issueHref = slug
    ? paths
        .workspace(slug)
        .issueDetail(
          isInbox
            ? inboxIssueRef(entry.item, entry.issueId)
            : issueRouteRef({ id: entry.issueId, identifier: identifier ?? null }),
        )
    : null;
  const activation = useIssueRowActivation(issueHref, onSelect);

  const hoverTitle =
    title && identifier ? `${identifier} · ${title}` : (title ?? identifier ?? undefined);

  return (
    <div
      data-mc="inbox-item"
      data-testid={`working-row-${entry.issueId}`}
      data-working-density="compact"
      data-working-state={status}
      data-working-scope={entry.kind === "issue" ? (entry.scope ?? "mine") : "mine"}
      data-read={showUnread ? "false" : "true"}
      data-selected={isSelected ? "true" : "false"}
      role="button"
      tabIndex={0}
      title={hoverTitle}
      {...activation}
      onContextMenu={
        isInbox && openContextMenu && (!isSettled || Boolean(issueHref))
          ? (e) => openContextMenu(entry.item, e, isSettled ? { settled: true } : undefined)
          : undefined
      }
      className={cn(
        "group flex h-8 w-full cursor-default select-none items-center gap-2 rounded-md px-2 text-left outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
        isSelected
          ? "bg-accent"
          : "hover:bg-accent/50 data-[popup-open]:bg-accent/50",
      )}
    >
      {actorType && actorId ? (
        <ActorAvatar
          actorType={actorType}
          actorId={actorId}
          size="xs"
          profileLink={false}
          className={cn("size-[18px]", isQueued && "opacity-60")}
        />
      ) : (
        <Skeleton className="size-[18px] shrink-0 rounded-full" />
      )}
      <div className="flex min-w-0 flex-1 items-center gap-1.5">
        {showUnread && (
          <span
            data-mc="unread-dot"
            aria-hidden="true"
            className="size-1.5 shrink-0 rounded-full bg-brand"
          />
        )}
        {title ? (
          <span
            className={cn(
              "min-w-0 flex-1 truncate text-label transition-colors",
              isSelected || showUnread
                ? "font-medium text-foreground"
                : isQueued
                  ? "text-muted-foreground"
                  : "text-foreground",
            )}
          >
            {title}
          </span>
        ) : (
          <Skeleton className="h-3.5 w-3/4" />
        )}
      </div>
      <div className="flex shrink-0 items-center gap-1">
        <div className="relative flex shrink-0 items-center justify-end tabular-nums">
          <span className="flex items-center">
            {isQueued ? (
              <span className="whitespace-nowrap text-micro text-faint-foreground">
                {tIssues(($) => $.agent_activity.status_queued)}
              </span>
            ) : createdAt ? (
              <span className="whitespace-nowrap text-micro text-muted-foreground">{timeAgo(createdAt)}</span>
            ) : null}
          </span>
        </div>
        {isInbox && openContextMenu && navigation && (!isSettled || Boolean(issueHref)) && (
          <InboxRowMenu item={entry.item} view="inbox" settled={isSettled} />
        )}
      </div>
    </div>
  );
}

function V1WorkingIssueRow({
  wsId,
  entry,
  isSelected,
  isSettled = false,
  onSelect,
}: {
  wsId: string;
  entry: V1InboxWorkingEntry;
  isSelected: boolean;
  isSettled?: boolean;
  onSelect: () => void;
}) {
  const typeLabels = useTypeLabels();
  const openContextMenu = useInboxContextMenu();
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  const isInbox = entry.kind === "inbox";
  const status = entry.status ?? "running";
  // `/api/agent-task-snapshot` already hydrates `issue_title` and
  // `issue_identifier`, avoiding N+1 issue fetches when many issues are
  // working; only fall back to `issueDetailOptions` if an older server omits
  // them.
  const needsIssueFallback =
    !isInbox && !entry.issueTitle && !!wsId && !!entry.issueId;
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, entry.issueId),
    enabled: needsIssueFallback,
  });
  const showUnread = isInbox && !isSettled && entry.item.read !== true;
  const title = isInbox
    ? isQuotaNotice(entry.item.type)
      ? typeLabels[entry.item.type]
      : getInboxDisplayTitle(entry.item)
    : (issue?.title ?? entry.issueTitle);
  const identifier = isInbox
    ? (entry.issueIdentifier ?? entry.item.issue_identifier ?? entry.item.details?.issue_identifier ?? undefined)
    : (issue?.identifier ?? entry.issueIdentifier);
  const createdAt = workingEntryTime(entry);
  const issueHref = slug
    ? paths
        .workspace(slug)
        .issueDetail(
          isInbox
            ? inboxIssueRef(entry.item, entry.issueId)
            : issueRouteRef({ id: entry.issueId, identifier: identifier ?? null }),
        )
    : null;
  const activation = useIssueRowActivation(issueHref, onSelect);
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);
  const issueStatus =
    issue?.status ??
    entry.issueStatus ??
    (isInbox ? entry.item.issue_status : null);
  const statusColor = issueStatus ? colorOf(issueStatus) : null;
  const actorType = entry.agentId
    ? "agent"
    : isInbox
      ? (entry.item.actor_type ?? entry.item.recipient_type)
      : null;
  const actorId = entry.agentId
    ? entry.agentId
    : isInbox
      ? (entry.item.actor_id ?? entry.item.recipient_id)
      : null;

  return (
    <div
      data-mc="inbox-item"
      data-testid={`working-row-${entry.issueId}`}
      data-working-density="standard"
      data-working-state={status}
      data-working-scope={entry.kind === "issue" ? (entry.scope ?? "mine") : "mine"}
      data-read={showUnread ? "false" : "true"}
      data-selected={isSelected ? "true" : "false"}
      role="button"
      tabIndex={0}
      {...activation}
      onContextMenu={
        isInbox && openContextMenu && (!isSettled || Boolean(issueHref))
          ? (e) => openContextMenu(entry.item, e, isSettled ? { settled: true } : undefined)
          : undefined
      }
      className={cn(
        "group flex w-full cursor-default select-none items-center gap-2 rounded-md px-2 py-2 text-left outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
        isSelected
          ? "bg-accent"
          : "hover:bg-accent/50 data-[popup-open]:bg-accent/50",
      )}
    >
      {actorType && actorId ? (
        <ActorAvatar
          actorType={actorType}
          actorId={actorId}
          size="lg"
          enableHoverCard
        />
      ) : (
        <span className="flex size-7 shrink-0 items-center justify-center">
          {issueStatus ? (
            <StatusIcon
              status={issueStatus}
              category={categoryOf(issueStatus)}
              color={statusColor}
              icon={iconOf(issueStatus)}
              className="size-4"
            />
          ) : (
            <Skeleton className="size-4 rounded-full" />
          )}
        </span>
      )}
      <div className="min-w-0 flex-1">
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            {showUnread && (
              <span
                data-mc="unread-dot"
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-brand"
              />
            )}
            {title ? (
              <span
                className={cn(
                  "truncate text-body transition-colors",
                  isSelected || showUnread
                    ? "font-medium text-foreground"
                    : "text-muted-foreground",
                )}
              >
                {title}
              </span>
            ) : (
              <Skeleton className="h-4 w-3/4" />
            )}
          </div>
          {isInbox && openContextMenu && navigation && (!isSettled || Boolean(issueHref)) && (
            <InboxRowMenu item={entry.item} view="inbox" settled={isSettled} />
          )}
        </div>
        <div className="mt-0.5 flex items-center justify-between gap-2">
          <p className="shrink-0 whitespace-nowrap text-caption text-muted-foreground">
            {identifier ?? ""}
          </p>
          <div className="flex min-w-0 items-center justify-end gap-1.5">
            <IssueAgentActivityIndicator
              issueId={entry.issueId}
              hoverCard={false}
              dedupeActorId={entry.agentId ?? null}
            />
            {issueStatus && (
              <span
                title={statusLabelOf(issueStatus)}
                className="flex shrink-0 items-center"
              >
                <StatusIcon
                  status={issueStatus}
                  category={categoryOf(issueStatus)}
                  color={statusColor}
                  icon={iconOf(issueStatus)}
                  className="h-3.5 w-3.5 shrink-0"
                />
              </span>
            )}
            {createdAt && (
              <InboxRowTime createdAt={createdAt} />
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

const NO_WORKING_ENTRIES: readonly V1InboxWorkingEntry[] = [];

// Reveal a deep link (including late hydration) or a newly enabled filter.
// A live move of the already-selected issue must respect a manual collapse.
function useAutoExpand(
  selectedKey: string,
  containsSelection: boolean,
  hydrating: boolean,
  filtered = false,
) {
  const [prev, setPrev] = useState({ selectedKey, containsSelection, hydrating, filtered });
  const [forSelection, setForSelection] = useState(containsSelection);
  const [forFilter, setForFilter] = useState(filtered);
  if (
    selectedKey !== prev.selectedKey ||
    containsSelection !== prev.containsSelection ||
    hydrating !== prev.hydrating ||
    filtered !== prev.filtered
  ) {
    setPrev({ selectedKey, containsSelection, hydrating, filtered });
    if (selectedKey !== prev.selectedKey || containsSelection !== prev.containsSelection) {
      setForSelection(containsSelection && (selectedKey !== prev.selectedKey || prev.hydrating));
    }
    if (filtered !== prev.filtered) setForFilter(filtered);
  }
  return {
    expanded: forSelection || forFilter,
    clear() {
      setForSelection(false);
      setForFilter(false);
    },
  };
}

// One visibility decision for the shelf, list arrow keys and page J/K shortcuts.
export function useV1WorkingShelf({
  workingEntries,
  selectedKey,
  isHydrating = false,
  workingOnlyFilter = false,
  prefs,
  actions,
}: {
  workingEntries: readonly V1InboxWorkingEntry[];
  selectedKey: string;
  isHydrating?: boolean;
  workingOnlyFilter?: boolean;
  prefs: V1WorkspaceSidebarPrefs;
  actions: ReturnType<typeof useV1SidebarEdits>;
}) {
  // buildV1WorkingEntries already puts personal entries first.
  const { mineEntries, workspaceEntries } = useMemo(() => {
    const firstOther = workingEntries.findIndex(
      (entry) => entry.kind === "issue" && entry.scope === "workspace",
    );
    return firstOther < 0
      ? { mineEntries: workingEntries, workspaceEntries: NO_WORKING_ENTRIES }
      : {
          mineEntries: workingEntries.slice(0, firstOther),
          workspaceEntries: workingEntries.slice(firstOther),
        };
  }, [workingEntries]);
  const onlyOthers = mineEntries.length === 0 && workspaceEntries.length > 0;
  const shelf = useAutoExpand(
    selectedKey,
    workingEntries.some((entry) => entry.key === selectedKey),
    isHydrating,
    workingOnlyFilter,
  );
  const others = useAutoExpand(
    selectedKey,
    workspaceEntries.some((entry) => entry.key === selectedKey),
    isHydrating,
  );
  const workspaceOthersOpen = !prefs.inboxWorkingOthersCollapsed || others.expanded;
  const workingOpen =
    (!prefs.inboxWorkingCollapsed || shelf.expanded) && (!onlyOthers || workspaceOthersOpen);
  return {
    workingEntries,
    mineEntries,
    workspaceEntries,
    onlyOthers,
    workingOpen,
    workspaceOthersOpen,
    workingOnlyFilter,
    isHydrating,
    workingCompact: prefs.inboxWorkingCompact,
    inboxNotificationsCompact: prefs.inboxNotificationsCompact,
    visibleEntries: !workingOpen ? NO_WORKING_ENTRIES : workspaceOthersOpen ? workingEntries : mineEntries,
    onOpenChange(open: boolean) {
      shelf.clear();
      // The single trigger must also reopen a previously folded subgroup.
      if (open && onlyOthers) {
        others.clear();
        actions.expandInboxWorkingWithOthers();
      } else {
        actions.setInboxWorkingCollapsed(!open);
      }
    },
    onOthersOpenChange(open: boolean) {
      others.clear();
      actions.setInboxWorkingOthersCollapsed(!open);
    },
  };
}

/**
 * Multica 1.0 Attention Center Inbox list: renders `Needs me` on top, `Updates`
 * below it in the same scroller, and a bottom-docked collapsible `Working` shelf
 * whenever any eligible issue has an active agent run (running or queued). Supports compact single-line vs
 * standard two-line display and personal vs workspace-wide scope preferences.
 */
export function V1InboxSplitList({
  wsId,
  needsMeItems,
  updateItems = NO_ITEMS,
  working,
  scope,
  selectedKey,
  keptRow,
  onSelect,
  onSelectIssue,
  onAction,
  emptyLabel,
  emptyAction,
  motionScopeKey,
}: {
  wsId: string;
  needsMeItems: InboxItem[];
  updateItems?: readonly InboxItem[];
  working: ReturnType<typeof useV1WorkingShelf>;
  scope: V1InboxWorkingScope;
  selectedKey: string;
  /** Open row kept in place after auto-archive/snooze/filter drop (`keepOpenInboxRow`). */
  keptRow?: InboxListKeptRow | null;
  onSelect: (item: InboxItem) => void;
  onSelectIssue: (issueId: string) => void;
  onAction: (id: string) => void;
  emptyLabel?: string;
  emptyAction?: ReactNode;
  /** Stable key identifying the active workspace + filter state so filter changes settle silently. */
  motionScopeKey?: string;
}) {
  const { t } = useT("inbox");
  const reducedMotion = useReducedMotion();
  const {
    workingEntries,
    mineEntries,
    workspaceEntries,
    visibleEntries,
    onlyOthers,
    workingOpen,
    workspaceOthersOpen,
    workingOnlyFilter,
    isHydrating,
    workingCompact,
    inboxNotificationsCompact,
  } = working;
  const workingTitle = t(($) => $.list.working_title);
  const unsubscribed = t(($) => $.list.working_unsubscribed);

  const splitContainerRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<InboxListHandle>(null);
  const jumpRef = useRef<HTMLButtonElement>(null);
  const workingScrollRef = useRef<HTMLDivElement>(null);
  const workingRowRefs = useRef(new Map<string, HTMLDivElement>());

  const focusSplitList = useCallback(() => {
    splitContainerRef.current?.focus({ preventScroll: true });
  }, []);

  const scrollWorkingRowIntoView = useCallback((key: string) => {
    scrollRowIntoView(workingScrollRef.current, workingRowRefs.current.get(key));
  }, []);

  const selectionVisible = visibleEntries.some((entry) => entry.key === selectedKey);
  useEffect(() => {
    if (selectionVisible) scrollWorkingRowIntoView(selectedKey);
  }, [selectionVisible, selectedKey, scrollWorkingRowIntoView]);

  const listItems = useMemo(() => [...needsMeItems, ...updateItems], [needsMeItems, updateItems]);
  const hasWorking = workingEntries.length > 0;
  // Only hide the upper pane under the running-only filter when there are
  // Working rows to show; otherwise keep `InboxList` mounted so the empty
  // filter state and its "Clear filters" action remain reachable.
  const hideNeedsMePane =
    workingOnlyFilter && listItems.length === 0 && hasWorking;

  const needsMeKeys = useMemo(
    () => listItems.map((item) => item.issue_id ?? item.id),
    [listItems],
  );
  const workingKeys = useMemo(
    () => workingEntries.map((entry) => entry.key),
    [workingEntries],
  );
  const motionState = useV1InboxMotion({
    scopeKey:
      motionScopeKey ??
      `${wsId}:${scope}:${workingOnlyFilter ? "running" : "all"}`,
    isHydrating,
    needsMeKeys,
    workingKeys,
    workingOpen,
    reducedMotion,
  });
  const allowExitRef = useRef(motionState.allowExit);
  allowExitRef.current = motionState.allowExit;

  const needsMeLiveMotion = useMemo<InboxListLiveMotion>(
    () => ({
      allowExitRef,
      enterKeys: motionState.enterNeedsMeKeys,
      arrivals: motionState.needsMeArrivals,
    }),
    [motionState.enterNeedsMeKeys, motionState.needsMeArrivals],
  );

  const navigationTargets = useMemo((): readonly SplitNavigationTarget[] => {
    const needsMeTargets: SplitNavigationTarget[] = hideNeedsMePane
      ? []
      : listItems.map((item, index) => ({
          kind: "needsMe",
          key: item.issue_id ?? item.id,
          index,
          item,
        }));
    const workingTargets: SplitNavigationTarget[] = visibleEntries.map(
      (entry) => ({
        kind: "working",
        key: entry.key,
        entry,
      }),
    );
    return [...needsMeTargets, ...workingTargets];
  }, [hideNeedsMePane, listItems, visibleEntries]);

  const selectWorkingEntry = useCallback(
    (entry: V1InboxWorkingEntry) => {
      focusSplitList();
      if (entry.kind === "inbox") {
        onSelect(entry.item);
      } else {
        onSelectIssue(entry.issueId);
      }
    },
    [focusSplitList, onSelect, onSelectIssue],
  );

  const stepTo = (index: number) => {
    const target = navigationTargets[index];
    if (!target) return;
    if (target.kind === "needsMe") {
      listRef.current?.revealRow(target.index, jumpRef.current?.offsetHeight);
      onSelect(target.item);
    } else {
      scrollWorkingRowIntoView(target.key);
      if (target.entry.kind === "inbox") {
        onSelect(target.entry.item);
      } else {
        onSelectIssue(target.entry.issueId);
      }
    }
  };

  const renderWorkingEntry = (entry: V1InboxWorkingEntry) => {
    const isSettled =
      entry.kind === "inbox" && keptRow?.itemId === entry.item.id && keptRow.settled;
    return (
      <V1AnimatedInboxRow
        key={entry.key}
        enterAnimated={motionState.enterWorkingKeys.has(entry.key)}
        allowExitRef={allowExitRef}
        enterSlideY={-4}
        exitSlideY={-4}
        rowRef={(el) => {
          if (el) workingRowRefs.current.set(entry.key, el);
          else workingRowRefs.current.delete(entry.key);
        }}
      >
        {workingCompact ? (
          <V1CompactWorkingRow
            wsId={wsId}
            entry={entry}
            isSelected={entry.key === selectedKey}
            isSettled={isSettled}
            onSelect={() => selectWorkingEntry(entry)}
          />
        ) : (
          <V1WorkingIssueRow
            wsId={wsId}
            entry={entry}
            isSelected={entry.key === selectedKey}
            isSettled={isSettled}
            onSelect={() => selectWorkingEntry(entry)}
          />
        )}
        <V1RowArrivalHighlight
          arrival={motionState.workingArrivals.get(entry.key)}
          tone="info"
        />
      </V1AnimatedInboxRow>
    );
  };

  const [updatesBelow, setUpdatesBelow] = useState(false);
  const unreadUpdates = updateItems.filter((item) => item.read !== true);
  const updatesUnread = unreadUpdates.length;
  const latest = unreadUpdates[0];
  const timeAgo = useTimeAgo();
  const typeLabels = useTypeLabels();
  const latestTitle = latest && (
    isQuotaNotice(latest.type) ? typeLabels[latest.type] : getInboxDisplayTitle(latest)
  );
  const showUpdatesJump = updatesBelow && !!latest && needsMeItems.length > 0;
  const updatesSection: InboxListSection | undefined =
    updateItems.length > 0
      ? {
          at: needsMeItems.length,
          onBelowChange: setUpdatesBelow,
          header: (
            <h2
              data-slot="v1-inbox-updates"
              className="mt-2 flex h-7 items-center gap-1.5 px-2 text-micro font-medium text-muted-foreground"
            >
              {t(($) => $.list.updates_title)}
              {updatesUnread > 0 && (
                <NumberFlow
                  value={updatesUnread}
                  format={{ maximumFractionDigits: 0 }}
                  className="tabular-nums text-faint-foreground"
                />
              )}
            </h2>
          ),
        }
      : undefined;

  const caughtUpEmptyContent = hasWorking ? (
    <div
      data-slot="v1-inbox-needs-me-empty"
      className="flex flex-1 flex-col items-center justify-center px-6 py-8 text-center"
    >
      <span
        aria-hidden="true"
        className="mb-3 flex size-9 items-center justify-center rounded-xl border border-border bg-page-canvas text-success"
      >
        <Check className="size-4" />
      </span>
      <p className="text-body font-medium text-foreground">
        {t(($) => $.list.needs_me_caught_up)}
      </p>
      <p className="mt-1 text-caption text-muted-foreground">
        {t(($) => $.list.needs_me_caught_up_hint)}
      </p>
    </div>
  ) : undefined;

  return (
    <div
      ref={splitContainerRef}
      data-slot="v1-inbox-split-list"
      tabIndex={-1}
      onKeyDown={(event) =>
        handleListArrowKey(event, {
          keys: navigationTargets.map((target) => target.key),
          selectedKey,
          focusList: focusSplitList,
          onStep: stepTo,
        })
      }
      className="flex min-h-0 flex-1 flex-col overflow-hidden outline-none"
    >
      {!hideNeedsMePane && (
        <div
          data-slot="v1-inbox-needs-me"
          className={cn(
            "relative flex min-h-0 flex-1 flex-col overflow-hidden",
            showUpdatesJump && "[&>[data-tab-scroll-root]]:scroll-pb-9",
          )}
        >
          <InboxList
            items={listItems}
            compact={inboxNotificationsCompact}
            section={updatesSection}
            view="inbox"
            selectedKey={selectedKey}
            keptRow={keptRow}
            onSelect={onSelect}
            onAction={onAction}
            emptyLabel={emptyLabel}
            emptyAction={emptyAction}
            emptyContent={caughtUpEmptyContent}
            liveMotion={needsMeLiveMotion}
            disableArrowKeys
            listRef={listRef}
          />
          <PanelDisclosure open={showUpdatesJump} className="absolute inset-x-0 bottom-0 z-10 bg-sidebar">
            {latest && (
              <TruncatedTooltip content={latestTitle}>
                <button
                  type="button"
                  ref={jumpRef}
                  data-slot="v1-inbox-updates-jump"
                  onClick={() => {
                    focusSplitList();
                    listRef.current?.scrollToSection(reducedMotion ? "auto" : "smooth");
                  }}
                  className="flex h-9 w-full cursor-pointer items-center gap-1.5 border-t border-border px-3 text-micro font-medium text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
                >
                  <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-brand" />
                  <span className="shrink-0 text-foreground">{t(($) => $.list.updates_title)}</span>
                  <NumberFlow value={updatesUnread} className="shrink-0 tabular-nums text-faint-foreground" />
                  <span className="ml-1 min-w-0 flex-1 truncate text-left">{latestTitle}</span>
                  <span className="shrink-0 tabular-nums">{timeAgo(latest.created_at)}</span>
                </button>
              </TruncatedTooltip>
            )}
          </PanelDisclosure>
        </div>
      )}

      <AnimatePresence initial={false}>
        {hasWorking && (
          <V1WorkingShelfPresence
            key="working-shelf"
            enterAnimated={motionState.workingShelfEntering}
            allowExitRef={allowExitRef}
            className={cn(
              "flex min-h-0 flex-col bg-sidebar",
              !hideNeedsMePane && "border-t border-border",
              hideNeedsMePane
                ? "flex-1"
                : listItems.length === 0
                  ? "max-h-[65%] shrink-0"
                  : "max-h-[45%] shrink-0",
            )}
          >
            <Collapsible
              open={workingOpen}
              onOpenChange={working.onOpenChange}
              render={<section aria-label={workingTitle} />}
              data-slot="v1-inbox-working"
              data-working-density={workingCompact ? "compact" : "standard"}
              data-working-scope={scope}
              className="flex min-h-0 flex-1 flex-col"
            >
              <div className="relative h-9 shrink-0 overflow-hidden">
                <V1CollapsedWorkingPulse pulseToken={motionState.collapsedPulseToken} />
                <CollapsibleTrigger
                  data-slot="v1-inbox-working-toggle"
                  aria-label={`${workingTitle} ${workingEntries.length}${onlyOthers ? ` · ${unsubscribed}` : ""}`}
                  className="relative flex h-full w-full cursor-pointer items-center gap-1.5 pr-3.5 pl-4 text-left text-micro font-medium text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/50 focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
                >
                  <span className="shrink-0 text-info">{workingTitle}</span>
                  <NumberFlow
                    value={workingEntries.length}
                    format={{ maximumFractionDigits: 0 }}
                    className="shrink-0 tabular-nums text-faint-foreground"
                  />
                  {onlyOthers && (
                    <TruncatedTooltip content={unsubscribed}>
                      <span className="min-w-0 truncate font-normal">·&nbsp; {unsubscribed}</span>
                    </TruncatedTooltip>
                  )}
                  <ChevronRight
                    aria-hidden="true"
                    className={cn(
                      "ml-auto size-3 shrink-0 text-faint-foreground transition-transform duration-200 ease-ui-out motion-reduce:transition-none",
                      workingOpen && "rotate-90",
                    )}
                  />
                </CollapsibleTrigger>
              </div>

              <CollapsibleContent
                data-slot="v1-inbox-working-content"
                className="min-h-0 shrink data-settled:flex data-settled:flex-col"
              >
                <div
                  ref={workingScrollRef}
                  className="min-h-0 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel px-1 pb-1.5"
                >
                  <div className={workingCompact ? "space-y-0.5" : undefined}>
                    <AnimatePresence initial={false}>
                      {mineEntries.map(renderWorkingEntry)}
                    </AnimatePresence>
                  </div>

                  {workspaceEntries.length > 0 && (
                    <Collapsible
                      open={workspaceOthersOpen}
                      onOpenChange={working.onOthersOpenChange}
                      data-slot="v1-inbox-working-others"
                    >
                      <PanelDisclosure open={!onlyOthers}>
                        <CollapsibleTrigger
                          data-slot="v1-inbox-working-workspace-divider"
                          aria-label={`${unsubscribed} ${workspaceEntries.length}`}
                          className="group mt-1.5 mb-0.5 flex h-6 w-full cursor-pointer items-center gap-1.5 rounded-md px-2 text-left text-micro font-medium tabular-nums text-muted-foreground transition-colors outline-none hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                        >
                          <TruncatedTooltip content={unsubscribed}>
                            <span className="min-w-0 truncate">{unsubscribed}</span>
                          </TruncatedTooltip>
                          <span className="text-faint-foreground">{workspaceEntries.length}</span>
                          <ChevronRight
                            aria-hidden="true"
                            className={cn(
                              "size-3 shrink-0 text-faint-foreground transition-transform duration-200 ease-ui-out group-hover:text-muted-foreground motion-reduce:transition-none",
                              workspaceOthersOpen && "rotate-90",
                            )}
                          />
                        </CollapsibleTrigger>
                      </PanelDisclosure>
                      <CollapsibleContent data-slot="v1-inbox-working-others-content">
                        <div className={workingCompact ? "space-y-0.5" : undefined}>
                          <AnimatePresence initial={false}>
                            {workspaceEntries.map(renderWorkingEntry)}
                          </AnimatePresence>
                        </div>
                      </CollapsibleContent>
                    </Collapsible>
                  )}
                </div>
              </CollapsibleContent>
            </Collapsible>
          </V1WorkingShelfPresence>
        )}
      </AnimatePresence>
    </div>
  );
}
