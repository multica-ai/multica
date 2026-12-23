"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence } from "motion/react";
import type { VirtuosoHandle } from "react-virtuoso";
import { Bell, Check, ChevronRight, Clock3, SlidersHorizontal } from "@multica/ui/icons";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Switch } from "@multica/ui/components/ui/switch";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useReducedMotion } from "@multica/core/appearance";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  useV1SidebarActions,
  useV1SidebarPrefs,
  type V1InboxWorkingScope,
} from "@multica/core/navigation";
import { issueRouteRef, paths, useWorkspaceSlug } from "@multica/core/paths";
import { isEditableShortcutTarget } from "@multica/core/shortcuts";
import type { InboxItem } from "@multica/core/types";
import { isImeComposing } from "@multica/core/utils";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { handleRowActivationKey } from "../../common/row-actions-menu";
import { resolveClickIntent, useOptionalNavigation } from "../../navigation";
import { IssueAgentActivityIndicator } from "../../issues/components/issue-agent-activity-indicator";
import { StatusIcon } from "../../issues/components/status-icon";
import { useWakeupText } from "../../issues/components/wakeup-presentation";
import { useStatusLabel } from "../../issues/utils/status-label";
import { useT } from "../../i18n";
import { useInboxContextMenu } from "./inbox-context-menu";
import { useTypeLabels } from "./inbox-detail-label";
import { getInboxDisplayTitle, inboxIssueRef, isQuotaNotice } from "./inbox-display";
import { InboxList, type InboxListKeptRow, type InboxListLiveMotion } from "./inbox-list";
import { useTimeAgo } from "./inbox-list-item";
import { InboxRowMenu } from "./inbox-row-menu";
import {
  V1AnimatedInboxRow,
  V1CollapsedWorkingPulse,
  V1RowArrivalHighlight,
  V1WorkingShelfPresence,
  useV1InboxMotion,
} from "./v1-inbox-motion";
import type { V1InboxWorkingEntry } from "./v1-inbox-sections";

type SplitNavigationTarget =
  | { kind: "needsMe"; key: string; index: number; item: InboxItem }
  | { kind: "working"; key: string; entry: V1InboxWorkingEntry };

function useOptionalIssueTabNavigate() {
  const navigation = useOptionalNavigation();
  return useCallback(
    (href: string, intent: ReturnType<typeof resolveClickIntent>) => {
      if (!navigation) return;
      if (intent === "push") {
        navigation.push(href);
        return;
      }
      if (navigation.openInNewTab) {
        if (intent === "foreground-tab") {
          navigation.openInNewTab(href, undefined, { activate: true });
        } else {
          navigation.openInNewTab(href);
        }
        return;
      }
      window.open(navigation.getShareableUrl(href), "_blank", "noopener,noreferrer");
    },
    [navigation],
  );
}

function V1WorkingSettingsPopover({
  compact,
  scope,
  showInSidebar,
  canToggleWorkspaceScope,
  onCompactChange,
  onScopeChange,
  onShowInSidebarChange,
}: {
  compact: boolean;
  scope: V1InboxWorkingScope;
  showInSidebar: boolean;
  canToggleWorkspaceScope: boolean;
  onCompactChange: (compact: boolean) => void;
  onScopeChange: (scope: V1InboxWorkingScope) => void;
  onShowInSidebarChange: (show: boolean) => void;
}) {
  const { t } = useT("inbox");
  const label = t(($) => $.list.working_display_settings);

  return (
    <Popover>
      <TooltipHint label={label} side="top">
        <PopoverTrigger
          data-slot="v1-inbox-working-settings-trigger"
          aria-label={label}
          className="inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-faint-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent data-popup-open:text-foreground"
        >
          <SlidersHorizontal aria-hidden="true" className="size-3" />
        </PopoverTrigger>
      </TooltipHint>
      <PopoverContent
        data-slot="v1-inbox-working-settings-popover"
        side="top"
        align="end"
        sideOffset={6}
        collisionPadding={12}
        className="w-[254px] gap-0 p-3"
      >
        <div className="mb-1.5 px-1 text-micro font-medium text-faint-foreground">
          {t(($) => $.list.working_settings_title)}
        </div>
        <div className="space-y-1">
          <div className="flex items-center justify-between gap-3 rounded-md px-1.5 py-1.5 transition-colors hover:bg-sidebar-accent/50">
            <div className="min-w-0">
              <div className="text-label font-medium text-foreground">
                {t(($) => $.list.working_compact_label)}
              </div>
              <div className="text-micro text-muted-foreground">
                {t(($) => $.list.working_compact_hint)}
              </div>
            </div>
            <Switch
              size="sm"
              checked={compact}
              aria-label={t(($) => $.list.working_compact_label)}
              onCheckedChange={onCompactChange}
            />
          </div>
          {canToggleWorkspaceScope && (
            <>
              <div className="my-1 border-t border-border" />
              <div className="flex items-center justify-between gap-3 rounded-md px-1.5 py-1.5 transition-colors hover:bg-sidebar-accent/50">
                <div className="min-w-0">
                  <div className="text-label font-medium text-foreground">
                    {t(($) => $.list.working_workspace_label)}
                  </div>
                  <div className="text-micro text-muted-foreground">
                    {t(($) => $.list.working_workspace_hint)}
                  </div>
                </div>
                <Switch
                  size="sm"
                  checked={scope === "workspace"}
                  aria-label={t(($) => $.list.working_workspace_label)}
                  onCheckedChange={(checked) =>
                    onScopeChange(checked ? "workspace" : "mine")
                  }
                />
              </div>
              <div className="my-1 border-t border-border" />
              <div className="flex items-center justify-between gap-3 rounded-md px-1.5 py-1.5 transition-colors hover:bg-sidebar-accent/50">
                <div className="min-w-0">
                  <div className="text-label font-medium text-foreground">
                    {t(($) => $.list.working_sidebar_label)}
                  </div>
                  <div className="text-micro text-muted-foreground">
                    {t(($) => $.list.working_sidebar_hint)}
                  </div>
                </div>
                <Switch
                  size="sm"
                  checked={showInSidebar}
                  aria-label={t(($) => $.list.working_sidebar_label)}
                  onCheckedChange={onShowInSidebarChange}
                />
              </div>
            </>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}

function V1WorkingWaitLabel({
  wsId,
  wakeup,
  maxWidthClass,
}: {
  wsId: string;
  wakeup: NonNullable<V1InboxWorkingEntry["waitingWakeup"]>;
  maxWidthClass: string;
}) {
  const { t: tIssues } = useT("issues");
  const wakeupText = useWakeupText(wsId);
  // The row already renders the target agent's avatar, so for scheduled `at`
  // waits use the short timestamp (`trigger(w, true)`) instead of repeating the
  // agent name.
  const label =
    wakeup.waiting_source === "blockers_done"
      ? tIssues(($) => $.wakeups.wait.blockers_done)
      : wakeup.waiting_source === "child_done" && !wakeup.condition
        ? tIssues(($) => $.wakeups.wait.children_all)
        : wakeup.kind === "at" && !wakeup.condition
          ? wakeupText.trigger(wakeup, true)
          : wakeupText.waiting(wakeup);
  const Icon = wakeup.kind === "event" ? Bell : Clock3;

  return (
    <span
      data-slot="v1-working-waiting-label"
      title={label}
      className={cn(
        "inline-flex min-w-0 items-center gap-1 text-micro text-muted-foreground",
        maxWidthClass,
      )}
    >
      <Icon
        aria-hidden="true"
        className="size-3 shrink-0 text-faint-foreground"
      />
      <span className="truncate">{label}</span>
    </span>
  );
}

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
  const openIssueInTab = useOptionalIssueTabNavigate();
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);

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
  const isWaiting = status === "waiting";
  const waitingWakeup = isWaiting ? (entry.waitingWakeup ?? null) : null;
  const WaitingIcon = waitingWakeup?.kind === "event" ? Bell : Clock3;
  const issueStatus =
    issue?.status ??
    entry.issueStatus ??
    (isInbox ? entry.item.issue_status : null);
  const statusColor = issueStatus ? colorOf(issueStatus) : null;
  const createdAt = isInbox
    ? (entry.taskCreatedAt ?? entry.item.created_at)
    : entry.createdAt;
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
      onClick={(e) => {
        if (issueHref && navigation) {
          const intent = resolveClickIntent(e);
          if (intent !== "push") {
            openIssueInTab(issueHref, intent);
            return;
          }
        }
        onSelect();
      }}
      onKeyDown={(e) => handleRowActivationKey(e, onSelect)}
      onAuxClick={(e) => {
        if (e.defaultPrevented || e.button !== 1 || !issueHref || !navigation) return;
        e.preventDefault();
        openIssueInTab(issueHref, "background-tab");
      }}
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
          className={cn("size-[18px]", (isQueued || isWaiting) && "opacity-60")}
        />
      ) : isWaiting && issueStatus ? (
        <span className="flex size-[18px] shrink-0 items-center justify-center opacity-75">
          <StatusIcon
            status={issueStatus}
            category={categoryOf(issueStatus)}
            color={statusColor}
            icon={iconOf(issueStatus)}
            className="size-3.5"
          />
        </span>
      ) : waitingWakeup ? (
        <span className="flex size-[18px] shrink-0 items-center justify-center text-muted-foreground">
          <WaitingIcon aria-hidden="true" className="size-3.5" />
        </span>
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
                : isQueued || isWaiting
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
            {waitingWakeup ? (
              <V1WorkingWaitLabel
                wsId={wsId}
                wakeup={waitingWakeup}
                maxWidthClass="max-w-28"
              />
            ) : isQueued ? (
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
  const timeAgo = useTimeAgo();
  const typeLabels = useTypeLabels();
  const openContextMenu = useInboxContextMenu();
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  const openIssueInTab = useOptionalIssueTabNavigate();
  const isInbox = entry.kind === "inbox";
  const status = entry.status ?? "running";
  const isWaiting = status === "waiting";
  const waitingWakeup = isWaiting ? (entry.waitingWakeup ?? null) : null;
  const WaitingIcon = waitingWakeup?.kind === "event" ? Bell : Clock3;
  // `/api/agent-task-snapshot` and `/api/issue-waiting-summaries` already
  // hydrate `issue_title` and `issue_identifier`, avoiding N+1 issue fetches
  // when many issues are working; only fall back to `issueDetailOptions` if
  // an older server omits them.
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
  const createdAt = isInbox
    ? (entry.taskCreatedAt ?? entry.item.created_at)
    : entry.createdAt;
  const issueHref = slug
    ? paths
        .workspace(slug)
        .issueDetail(
          isInbox
            ? inboxIssueRef(entry.item, entry.issueId)
            : issueRouteRef({ id: entry.issueId, identifier: identifier ?? null }),
        )
    : null;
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
      onClick={(e) => {
        if (issueHref && navigation) {
          const intent = resolveClickIntent(e);
          if (intent !== "push") {
            openIssueInTab(issueHref, intent);
            return;
          }
        }
        onSelect();
      }}
      onKeyDown={(e) => handleRowActivationKey(e, onSelect)}
      onAuxClick={(e) => {
        if (e.defaultPrevented || e.button !== 1 || !issueHref || !navigation) return;
        e.preventDefault();
        openIssueInTab(issueHref, "background-tab");
      }}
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
          className={cn(isWaiting && "opacity-60")}
        />
      ) : (
        <span className="flex size-7 shrink-0 items-center justify-center">
          {issueStatus ? (
            <StatusIcon
              status={issueStatus}
              category={categoryOf(issueStatus)}
              color={statusColor}
              icon={iconOf(issueStatus)}
              className={cn("size-4", isWaiting && "opacity-75")}
            />
          ) : waitingWakeup ? (
            <WaitingIcon
              aria-hidden="true"
              className="size-4 text-muted-foreground"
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
            {waitingWakeup ? (
              <V1WorkingWaitLabel
                wsId={wsId}
                wakeup={waitingWakeup}
                maxWidthClass="max-w-36"
              />
            ) : (
              <IssueAgentActivityIndicator
                issueId={entry.issueId}
                hoverCard={false}
                dedupeActorId={entry.agentId ?? null}
              />
            )}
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
              <span className="shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground">
                {timeAgo(createdAt)}
              </span>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

/**
 * Manages the effective open state of the nested `Workspace others` subgroup
 * inside the V1 Inbox `Working` shelf. Shared by `InboxPage` (J/K stepping)
 * and `V1InboxSplitList` (disclosure UI + ArrowUp/ArrowDown stepping) so both
 * navigation paths always agree on the currently visible rows.
 */
export function useV1WorkspaceOthersDisclosure({
  persistedCollapsed,
  selectedKey,
  workspaceEntryKeys,
  isHydrating = false,
  onCollapsedChange,
}: {
  persistedCollapsed: boolean;
  selectedKey: string;
  workspaceEntryKeys: readonly string[];
  isHydrating?: boolean;
  onCollapsedChange: (collapsed: boolean) => void;
}) {
  const selectionInWorkspaceOthers =
    Boolean(selectedKey) && workspaceEntryKeys.includes(selectedKey);

  const [autoExpandedForKey, setAutoExpandedForKey] = useState<string | null>(() =>
    selectionInWorkspaceOthers ? selectedKey : null,
  );
  const [prev, setPrev] = useState({
    key: selectedKey,
    inWorkspaceOthers: selectionInWorkspaceOthers,
    hydrating: isHydrating,
  });

  if (
    selectedKey !== prev.key ||
    selectionInWorkspaceOthers !== prev.inWorkspaceOthers ||
    isHydrating !== prev.hydrating
  ) {
    const entered =
      selectionInWorkspaceOthers &&
      (selectedKey !== prev.key || (prev.hydrating && !prev.inWorkspaceOthers));
    setPrev({
      key: selectedKey,
      inWorkspaceOthers: selectionInWorkspaceOthers,
      hydrating: isHydrating,
    });
    if (entered) {
      setAutoExpandedForKey(selectedKey);
    } else if (!selectionInWorkspaceOthers && autoExpandedForKey !== null) {
      setAutoExpandedForKey(null);
    }
  }

  const open =
    !persistedCollapsed ||
    (selectionInWorkspaceOthers && autoExpandedForKey === selectedKey);

  const onOpenChange = useCallback(
    (nextOpen: boolean) => {
      setAutoExpandedForKey(null);
      onCollapsedChange(!nextOpen);
    },
    [onCollapsedChange],
  );

  return { open, onOpenChange, selectionInWorkspaceOthers };
}

/**
 * Multica 1.0 Attention Center Inbox list: renders `Needs me` on top and a
 * bottom-docked collapsible `Working` shelf below whenever any eligible issue
 * has an active agent run (running or queued). Supports compact single-line vs
 * standard two-line display and personal vs workspace-wide scope preferences.
 */
export function V1InboxSplitList({
  wsId,
  needsMeItems,
  workingEntries,
  selectedKey,
  keptRow,
  onSelect,
  onSelectIssue,
  onAction,
  emptyLabel,
  emptyAction,
  workingOnlyFilter = false,
  isHydrating = false,
  isGuest = false,
  motionScopeKey,
  workspaceOthersOpen: controlledWorkspaceOthersOpen,
  onWorkspaceOthersOpenChange,
}: {
  wsId: string;
  needsMeItems: InboxItem[];
  workingEntries: readonly V1InboxWorkingEntry[];
  selectedKey: string;
  /** Open row kept in place after auto-archive/snooze/filter drop (`keepOpenInboxRow`). */
  keptRow?: InboxListKeptRow | null;
  onSelect: (item: InboxItem) => void;
  onSelectIssue: (issueId: string) => void;
  onAction: (id: string) => void;
  emptyLabel?: string;
  emptyAction?: ReactNode;
  /** True when the user explicitly filtered the Inbox to agent=running. */
  workingOnlyFilter?: boolean;
  /** True while initial Working snapshot / subscriptions are still loading. */
  isHydrating?: boolean;
  /** Guests cannot access workspace-wide agent snapshots, so hide workspace scope toggle. */
  isGuest?: boolean;
  /** Stable key identifying the active workspace + filter state so filter changes settle silently. */
  motionScopeKey?: string;
  /** Optional controlled open state for the nested `Workspace others` subgroup. */
  workspaceOthersOpen?: boolean;
  /** Optional controlled change handler for the nested `Workspace others` subgroup. */
  onWorkspaceOthersOpenChange?: (nextOpen: boolean) => void;
}) {
  const { t } = useT("inbox");
  const reducedMotion = useReducedMotion();
  const {
    inboxWorkingCollapsed: persistedCollapsed,
    inboxWorkingOthersCollapsed: persistedOthersCollapsed,
    inboxWorkingCompact: workingCompact,
    inboxWorkingScope: persistedScope,
    inboxWorkingShowInSidebar: showInSidebar,
  } = useV1SidebarPrefs(wsId);
  const {
    setInboxWorkingCollapsed,
    setInboxWorkingOthersCollapsed,
    setInboxWorkingCompact,
    setInboxWorkingScope,
    setInboxWorkingShowInSidebar,
  } = useV1SidebarActions(wsId);
  const effectiveScope: V1InboxWorkingScope = isGuest ? "mine" : persistedScope;

  const splitContainerRef = useRef<HTMLDivElement>(null);
  const needsMeVirtuosoRef = useRef<VirtuosoHandle>(null);
  const workingScrollRef = useRef<HTMLDivElement>(null);
  const workingRowRefs = useRef(new Map<string, HTMLDivElement>());

  const { mineEntries, workspaceEntries, workspaceEntryKeys, orderedWorkingEntries } = useMemo(() => {
    const mine: V1InboxWorkingEntry[] = [];
    const workspace: V1InboxWorkingEntry[] = [];
    for (const entry of workingEntries) {
      if (entry.kind === "issue" && entry.scope === "workspace") {
        workspace.push(entry);
      } else {
        mine.push(entry);
      }
    }
    return {
      mineEntries: mine,
      workspaceEntries: workspace,
      workspaceEntryKeys: workspace.map((entry) => entry.key),
      orderedWorkingEntries: [...mine, ...workspace],
    };
  }, [workingEntries]);

  const selectionInWorking =
    Boolean(selectedKey) &&
    orderedWorkingEntries.some((entry) => entry.key === selectedKey);

  const internalWorkspaceOthers = useV1WorkspaceOthersDisclosure({
    persistedCollapsed: persistedOthersCollapsed,
    selectedKey,
    workspaceEntryKeys,
    isHydrating,
    onCollapsedChange: setInboxWorkingOthersCollapsed,
  });
  const selectionInWorkspaceOthers = internalWorkspaceOthers.selectionInWorkspaceOthers;
  const workspaceOthersOpen =
    controlledWorkspaceOthersOpen ?? internalWorkspaceOthers.open;
  const handleWorkspaceOthersOpenChange =
    onWorkspaceOthersOpenChange ?? internalWorkspaceOthers.onOpenChange;

  // Auto-expand the Working shelf when the user navigates/deep-links to a
  // Working selection (including right as initial data hydrates) or enables
  // the running-only filter, while keeping a manually collapsed shelf closed
  // when the already-selected issue transitions from `Needs me` into `Working`.
  const [autoExpandedForKey, setAutoExpandedForKey] = useState<string | null>(
    () => (selectionInWorking ? selectedKey : null),
  );
  const [autoExpandedForFilter, setAutoExpandedForFilter] = useState(
    () => workingOnlyFilter,
  );
  const [prevSelection, setPrevSelection] = useState({
    key: selectedKey,
    inWorking: selectionInWorking,
    workingOnlyFilter,
    hydrating: isHydrating,
  });
  if (
    selectedKey !== prevSelection.key ||
    selectionInWorking !== prevSelection.inWorking ||
    workingOnlyFilter !== prevSelection.workingOnlyFilter ||
    isHydrating !== prevSelection.hydrating
  ) {
    const enteredWorkingSelection =
      selectionInWorking &&
      (selectedKey !== prevSelection.key ||
        (prevSelection.hydrating && !prevSelection.inWorking));
    const enteredWorkingFilter =
      workingOnlyFilter && !prevSelection.workingOnlyFilter;
    setPrevSelection({
      key: selectedKey,
      inWorking: selectionInWorking,
      workingOnlyFilter,
      hydrating: isHydrating,
    });
    if (enteredWorkingSelection) {
      setAutoExpandedForKey(selectedKey);
    } else if (!selectionInWorking && autoExpandedForKey !== null) {
      setAutoExpandedForKey(null);
    }
    if (enteredWorkingFilter) {
      setAutoExpandedForFilter(true);
    } else if (!workingOnlyFilter && autoExpandedForFilter) {
      setAutoExpandedForFilter(false);
    }
  }

  const workingOpen =
    !persistedCollapsed ||
    (selectionInWorking && autoExpandedForKey === selectedKey) ||
    (workingOnlyFilter && autoExpandedForFilter);

  const handleWorkingOpenChange = useCallback(
    (nextOpen: boolean) => {
      setAutoExpandedForKey(null);
      setAutoExpandedForFilter(false);
      setInboxWorkingCollapsed(!nextOpen);
    },
    [setInboxWorkingCollapsed],
  );

  const focusSplitList = useCallback(() => {
    splitContainerRef.current?.focus({ preventScroll: true });
  }, []);

  const scrollWorkingRowIntoView = useCallback((key: string) => {
    const scroller = workingScrollRef.current;
    const row = workingRowRefs.current.get(key);
    if (!scroller || !row) return;
    const scrollerRect = scroller.getBoundingClientRect();
    const rowRect = row.getBoundingClientRect();
    if (scrollerRect.height <= 0 || rowRect.height <= 0) return;
    if (rowRect.top < scrollerRect.top) {
      scroller.scrollTop += rowRect.top - scrollerRect.top;
    } else if (rowRect.bottom > scrollerRect.bottom) {
      scroller.scrollTop += rowRect.bottom - scrollerRect.bottom;
    }
  }, []);

  // Keep the selected Working row in view when stepping with arrows or J/K,
  // including right after the Working shelf or Workspace others auto-expands.
  useEffect(() => {
    if (!workingOpen || !selectionInWorking || !selectedKey) return;
    if (selectionInWorkspaceOthers && !workspaceOthersOpen) return;
    scrollWorkingRowIntoView(selectedKey);
  }, [
    workingOpen,
    workspaceOthersOpen,
    selectionInWorking,
    selectionInWorkspaceOthers,
    selectedKey,
    scrollWorkingRowIntoView,
  ]);

  const hasWorking = orderedWorkingEntries.length > 0;
  // Only hide the upper pane under the running-only filter when there are
  // Working rows to show; otherwise keep `InboxList` mounted so the empty
  // filter state and its "Clear filters" action remain reachable.
  const hideNeedsMePane =
    workingOnlyFilter && needsMeItems.length === 0 && hasWorking;

  const needsMeKeys = useMemo(
    () => needsMeItems.map((item) => item.issue_id ?? item.id),
    [needsMeItems],
  );
  const workingKeys = useMemo(
    () => orderedWorkingEntries.map((entry) => entry.key),
    [orderedWorkingEntries],
  );
  const motionState = useV1InboxMotion({
    scopeKey:
      motionScopeKey ??
      `${wsId}:${effectiveScope}:${workingOnlyFilter ? "running" : "all"}`,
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
      : needsMeItems.map((item, index) => ({
          kind: "needsMe",
          key: item.issue_id ?? item.id,
          index,
          item,
        }));
    const visibleWorkingEntries = workspaceOthersOpen
      ? orderedWorkingEntries
      : mineEntries;
    const workingTargets: SplitNavigationTarget[] = visibleWorkingEntries.map(
      (entry) => ({
        kind: "working",
        key: entry.key,
        entry,
      }),
    );
    return [...needsMeTargets, ...workingTargets];
  }, [hideNeedsMePane, needsMeItems, orderedWorkingEntries, mineEntries, workspaceOthersOpen]);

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

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    if (event.defaultPrevented || isImeComposing(event)) return;
    if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
    if (isEditableShortcutTarget(event.target)) return;
    if (navigationTargets.length === 0) return;

    // Claim the key even at the ends of the list so native scroll does not
    // move the viewport away from the selected row (matches InboxList).
    event.preventDefault();
    focusSplitList();

    const current = navigationTargets.findIndex((target) => target.key === selectedKey);
    const step = event.key === "ArrowDown" ? 1 : -1;
    const nextIndex =
      current < 0
        ? step === 1
          ? 0
          : navigationTargets.length - 1
        : Math.min(Math.max(current + step, 0), navigationTargets.length - 1);
    if (nextIndex === current) return;
    const target = navigationTargets[nextIndex];
    if (!target) return;

    if (target.kind === "needsMe") {
      needsMeVirtuosoRef.current?.scrollIntoView({ index: target.index });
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
      onKeyDown={handleKeyDown}
      className="flex min-h-0 flex-1 flex-col overflow-hidden outline-none"
    >
      {!hideNeedsMePane && (
        <div
          data-slot="v1-inbox-needs-me"
          className="flex min-h-0 flex-1 flex-col overflow-hidden"
        >
          <InboxList
            items={needsMeItems}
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
            virtuosoRef={needsMeVirtuosoRef}
          />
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
                : needsMeItems.length === 0
                  ? "max-h-[65%] shrink-0"
                  : "max-h-[45%] shrink-0",
            )}
          >
            <Collapsible
              open={workingOpen}
              onOpenChange={handleWorkingOpenChange}
              render={<section aria-label={t(($) => $.list.working_title)} />}
              data-slot="v1-inbox-working"
              data-working-density={workingCompact ? "compact" : "standard"}
              data-working-scope={effectiveScope}
              className="flex min-h-0 flex-1 flex-col"
            >
              <div className="relative flex h-9 w-full shrink-0 items-center overflow-hidden pr-2 pl-3">
                <V1CollapsedWorkingPulse pulseToken={motionState.collapsedPulseToken} />
                <CollapsibleTrigger
                  data-slot="v1-inbox-working-toggle"
                  className="relative z-10 flex h-full min-w-0 flex-1 items-center gap-1.5 text-left text-micro font-medium text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                >
                  <span
                    aria-hidden="true"
                    className="size-1.5 shrink-0 rounded-full bg-info"
                  />
                  <span className="text-info">{t(($) => $.list.working_title)}</span>
                  <NumberFlow
                    value={orderedWorkingEntries.length}
                    format={{ maximumFractionDigits: 0 }}
                    className="tabular-nums text-faint-foreground"
                  />
                  {effectiveScope === "workspace" && (
                    <span
                      data-slot="v1-inbox-working-scope-badge"
                      className="rounded-sm bg-muted px-1.5 py-[1px] text-[10px] font-medium text-muted-foreground"
                    >
                      {t(($) => $.list.working_scope_all_badge)}
                    </span>
                  )}
                </CollapsibleTrigger>
                <div className="relative z-10 flex shrink-0 items-center gap-0.5">
                  <V1WorkingSettingsPopover
                    compact={workingCompact}
                    scope={effectiveScope}
                    showInSidebar={showInSidebar}
                    canToggleWorkspaceScope={!isGuest}
                    onCompactChange={setInboxWorkingCompact}
                    onScopeChange={setInboxWorkingScope}
                    onShowInSidebarChange={setInboxWorkingShowInSidebar}
                  />
                  <CollapsibleTrigger
                    data-slot="v1-inbox-working-chevron"
                    aria-label={
                      workingOpen
                        ? t(($) => $.list.working_collapse_aria)
                        : t(($) => $.list.working_expand_aria)
                    }
                    className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-faint-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                  >
                    <ChevronRight
                      aria-hidden="true"
                      className={cn(
                        "size-3 transition-transform duration-200 ease-ui-out motion-reduce:transition-none",
                        workingOpen && "rotate-90",
                      )}
                    />
                  </CollapsibleTrigger>
                </div>
              </div>

              <CollapsibleContent
                data-slot="v1-inbox-working-content"
                className="min-h-0 shrink data-settled:flex data-settled:flex-col"
              >
                <div
                  ref={workingScrollRef}
                  className="min-h-0 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel px-1 pb-1.5"
                >
                  {mineEntries.length > 0 && (
                    <div className={workingCompact ? "space-y-0.5" : undefined}>
                      <AnimatePresence initial={false}>
                        {mineEntries.map(renderWorkingEntry)}
                      </AnimatePresence>
                    </div>
                  )}

                  {workspaceEntries.length > 0 && (
                    <Collapsible
                      open={workspaceOthersOpen}
                      onOpenChange={handleWorkspaceOthersOpenChange}
                      data-slot="v1-inbox-working-others"
                      className={mineEntries.length > 0 ? "mt-1.5 pt-1" : undefined}
                    >
                      <CollapsibleTrigger
                        data-slot="v1-inbox-working-workspace-divider"
                        className="group flex h-6 w-full cursor-pointer items-center gap-1.5 rounded-md px-2 text-left text-micro font-medium tabular-nums text-muted-foreground transition-colors outline-none hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                      >
                        <ChevronRight
                          aria-hidden="true"
                          className={cn(
                            "size-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-ui-out group-hover:text-muted-foreground motion-reduce:transition-none",
                            reducedMotion && "transition-none",
                            workspaceOthersOpen && "rotate-90",
                          )}
                        />
                        <span className="shrink-0">
                          {t(($) => $.list.working_workspace_others)} · {workspaceEntries.length}
                        </span>
                        <span aria-hidden="true" className="h-px flex-1 bg-border/70" />
                      </CollapsibleTrigger>
                      <CollapsibleContent
                        data-slot="v1-inbox-working-others-content"
                        className={cn(reducedMotion && "transition-none")}
                      >
                        <div className={cn("pt-0.5", workingCompact && "space-y-0.5")}>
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
