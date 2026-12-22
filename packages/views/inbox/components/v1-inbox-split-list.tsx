"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight } from "@multica/ui/icons";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  useV1SidebarStore,
} from "@multica/core/navigation";
import type { InboxItem } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { handleRowActivationKey } from "../../common/row-actions-menu";
import { IssueAgentActivityIndicator } from "../../issues/components/issue-agent-activity-indicator";
import { StatusIcon } from "../../issues/components/status-icon";
import { useStatusLabel } from "../../issues/utils/status-label";
import { useT } from "../../i18n";
import { InboxList } from "./inbox-list";
import { InboxListItem, useTimeAgo } from "./inbox-list-item";
import type { V1InboxWorkingEntry } from "./v1-inbox-sections";

function V1WorkingIssueRow({
  wsId,
  entry,
  isSelected,
  onSelect,
}: {
  wsId: string;
  entry: Extract<V1InboxWorkingEntry, { kind: "issue" }>;
  isSelected: boolean;
  onSelect: () => void;
}) {
  const timeAgo = useTimeAgo();
  // `/api/agent-task-snapshot` already hydrates `issue_title` and
  // `issue_identifier`, avoiding N+1 issue fetches when many issues are working;
  // only fall back to `issueDetailOptions` if an older server omits them.
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, entry.issueId),
    enabled: !entry.issueTitle && !!wsId && !!entry.issueId,
  });
  const title = issue?.title ?? entry.issueTitle;
  const identifier = issue?.identifier ?? entry.issueIdentifier;
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);
  const statusColor = issue?.status ? colorOf(issue.status) : null;

  return (
    <div
      data-mc="inbox-item"
      data-read="true"
      data-selected={isSelected ? "true" : "false"}
      role="button"
      tabIndex={0}
      onClick={onSelect}
      onKeyDown={(e) => handleRowActivationKey(e, onSelect)}
      className={cn(
        "group flex w-full cursor-default select-none items-center gap-2.5 rounded-md px-2 py-2.5 text-left outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
        isSelected ? "bg-accent" : "hover:bg-accent/50",
      )}
    >
      {entry.agentId ? (
        <ActorAvatar
          actorType="agent"
          actorId={entry.agentId}
          size="lg"
          enableHoverCard
        />
      ) : (
        <span className="flex size-7 shrink-0 items-center justify-center">
          {issue?.status ? (
            <StatusIcon
              status={issue.status}
              category={categoryOf(issue.status)}
              color={statusColor}
              icon={iconOf(issue.status)}
              className="size-4"
            />
          ) : (
            <Skeleton className="size-4 rounded-full" />
          )}
        </span>
      )}
      <div className="min-w-0 flex-1">
        <div className="flex items-center justify-between gap-2">
          {title ? (
            <span className="truncate text-body text-muted-foreground transition-colors">
              {title}
            </span>
          ) : (
            <Skeleton className="h-4 w-3/4" />
          )}
        </div>
        <div className="mt-0.5 flex items-center justify-between gap-2">
          <p className="min-w-0 truncate text-caption text-muted-foreground">
            {identifier ?? ""}
          </p>
          <div className="flex shrink-0 items-center gap-1.5">
            <IssueAgentActivityIndicator
              issueId={entry.issueId}
              hoverCard={false}
            />
            {issue?.status && (
              <span
                title={statusLabelOf(issue.status)}
                className="flex shrink-0 items-center"
              >
                <StatusIcon
                  status={issue.status}
                  category={categoryOf(issue.status)}
                  color={statusColor}
                  icon={iconOf(issue.status)}
                  className="h-3.5 w-3.5 shrink-0"
                />
              </span>
            )}
            {entry.createdAt && (
              <span className="text-caption text-muted-foreground">
                {timeAgo(entry.createdAt)}
              </span>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

/**
 * Multica 1.0 Attention Center Inbox list: renders `Needs me` on top and a
 * collapsible `Working` shelf below whenever any inbox or subscribed issue has
 * an active agent run (running or queued). Clicking any row opens the standard
 * issue detail view.
 */
export function V1InboxSplitList({
  wsId,
  needsMeItems,
  workingEntries,
  selectedKey,
  onSelect,
  onSelectIssue,
  onAction,
  emptyLabel,
  emptyAction,
  workingOnlyFilter = false,
}: {
  wsId: string;
  needsMeItems: InboxItem[];
  workingEntries: readonly V1InboxWorkingEntry[];
  selectedKey: string;
  onSelect: (item: InboxItem) => void;
  onSelectIssue: (issueId: string) => void;
  onAction: (id: string) => void;
  emptyLabel?: string;
  emptyAction?: ReactNode;
  /** True when the user explicitly filtered the Inbox to agent=running. */
  workingOnlyFilter?: boolean;
}) {
  const { t } = useT("inbox");
  const persistedCollapsed = useV1SidebarStore(
    (s) => (s.byWorkspace[wsId] ?? DEFAULT_V1_SIDEBAR_PREFS).inboxWorkingCollapsed,
  );
  const setInboxWorkingCollapsed = useV1SidebarStore((s) => s.setInboxWorkingCollapsed);

  // When nothing is actively running or queued, delegate directly to the
  // standard list so empty states and virtualization behave identically to V0.
  if (workingEntries.length === 0) {
    return (
      <InboxList
        items={needsMeItems}
        view="inbox"
        selectedKey={selectedKey}
        onSelect={onSelect}
        onAction={onAction}
        emptyLabel={emptyLabel}
        emptyAction={emptyAction}
      />
    );
  }

  const selectionInWorking =
    Boolean(selectedKey) &&
    workingEntries.some((entry) => entry.key === selectedKey);
  const workingOpen = workingOnlyFilter || selectionInWorking || !persistedCollapsed;
  const hideNeedsMePane = workingOnlyFilter && needsMeItems.length === 0;

  return (
    <div
      data-slot="v1-inbox-split-list"
      className="flex min-h-0 flex-1 flex-col overflow-hidden"
    >
      {!hideNeedsMePane && (
        <div
          data-slot="v1-inbox-needs-me"
          className={cn(
            "flex min-h-0 flex-col overflow-hidden",
            needsMeItems.length > 0 ? "flex-1" : "shrink-0",
          )}
        >
          {needsMeItems.length > 0 ? (
            <InboxList
              items={needsMeItems}
              view="inbox"
              selectedKey={selectedKey}
              onSelect={onSelect}
              onAction={onAction}
              emptyLabel={emptyLabel}
              emptyAction={emptyAction}
            />
          ) : (
            <div className="px-4 py-3 text-caption text-muted-foreground">
              {t(($) => $.list.needs_me_caught_up)}
            </div>
          )}
        </div>
      )}

      <section
        data-slot="v1-inbox-working"
        aria-label={t(($) => $.list.working_title)}
        className={cn(
          "flex min-h-0 flex-col bg-sidebar",
          !hideNeedsMePane && "border-t border-border",
          hideNeedsMePane || needsMeItems.length === 0
            ? "flex-1"
            : workingOpen
              ? "max-h-[45%] shrink-0"
              : "shrink-0",
        )}
      >
        <button
          type="button"
          data-slot="v1-inbox-working-toggle"
          aria-expanded={workingOpen}
          onClick={() => setInboxWorkingCollapsed(wsId, workingOpen)}
          className="flex h-8 shrink-0 items-center justify-between px-3 text-micro font-medium text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
        >
          <span className="inline-flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className="size-1.5 shrink-0 rounded-full bg-info"
            />
            <span className="text-info">{t(($) => $.list.working_title)}</span>
            <span className="tabular-nums text-faint-foreground">
              {workingEntries.length}
            </span>
          </span>
          <ChevronRight
            aria-hidden="true"
            className={cn(
              "size-3 text-faint-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
              workingOpen && "rotate-90",
            )}
          />
        </button>

        {workingOpen && (
          <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel pb-1.5">
            {workingEntries.map((entry) =>
              entry.kind === "inbox" ? (
                <InboxListItem
                  key={entry.item.id}
                  item={entry.item}
                  view="inbox"
                  isSelected={entry.key === selectedKey}
                  onClick={() => onSelect(entry.item)}
                  onAction={() => onAction(entry.item.id)}
                />
              ) : (
                <V1WorkingIssueRow
                  key={entry.key}
                  wsId={wsId}
                  entry={entry}
                  isSelected={entry.key === selectedKey}
                  onSelect={() => onSelectIssue(entry.issueId)}
                />
              ),
            )}
          </div>
        )}
      </section>
    </div>
  );
}
