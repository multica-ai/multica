"use client";

import { memo, useCallback, useRef, type Ref } from "react";
import { useSortable, defaultAnimateLayoutChanges } from "@dnd-kit/sortable";
import type { AnimateLayoutChanges } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { Badge } from "@multica/ui/components/ui/badge";
import { CalendarClock, CalendarDays, Folder } from "@multica/ui/icons";
import { AppLink } from "../../navigation";
import type {
  Issue,
  Project,
  IssueProperty,
  UpdateIssueRequest,
} from "@multica/core/types";
import { formatDateOnly, isPastDateOnly } from "@multica/core/issues/date";
import { issueBehavesAsAny } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useModalStore } from "@multica/core/modals";
import { ActorAvatar } from "../../common/actor-avatar";
import { DeferredPopup } from "../../common/deferred-popup";
import { PropertyIcon } from "../../common/property-icon";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useQuery } from "@tanstack/react-query";
import { useViewStore } from "@multica/core/issues/stores/view-store-context";
import { useWorkspaceId } from "@multica/core/hooks";
import { IssueChatSessionIcon } from "../../chat/components/issue-chat-session-icon";
import { useIssueChatSessionBindingsMap } from "../../chat/lib/issue-session";
import { useActorName } from "@multica/core/workspace/hooks";
import { propertyListOptions } from "@multica/core/properties";
import { CustomPropertyValueDisplay } from "./pickers/custom-property-picker";
import {
  PriorityPicker,
  StatusPicker,
  AssigneePicker,
  StartDatePicker,
  DueDatePicker,
} from "./pickers";
import { IssueProjectPicker } from "../../projects/components/issue-project-picker";
import { ProjectIcon } from "../../projects/components/project-icon";
import { PriorityIcon } from "./priority-icon";
import { StatusIcon } from "./status-icon";
import { ProgressRing } from "./progress-ring";
import { IssueActionsContextMenu } from "../actions";
import { runConfirmIntent } from "../actions/run-confirm-gate";
import { LabelChip } from "../../labels/label-chip";
import { CustomStatusChip } from "./custom-status-chip";
import { IssueBlockedMarker } from "./issue-blockers";
import { IssueDuplicateOfMarker } from "./issue-duplicates";
import { IssueParkedMarker } from "./issue-standby-banner";
import { IssueAgentActivityIndicator } from "./issue-agent-activity-indicator";
import { IssuePullRequestChips, useIssuePullRequestSummaries } from "./pull-request-chips";
import { useIssueSurfaceActionsOptional } from "../surface/actions-context";
import { useIssueSurfaceSelection } from "../surface/selection-context";
import { CURSOR_ROW_CLASS, useIsIssueCursor } from "../surface/issue-cursor";
import {
  PEEKED_ROW_CLASS,
  PEEK_TARGET_ATTR,
  useIsIssuePeeked,
  useIssuePeekLinkProps,
} from "../surface/peek-context";
import { useStatusLabel } from "../utils/status-label";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { useLocale, useT } from "../../i18n";
import {
  ListRowArrivalHighlight,
  useVirtualizedRowReveal,
  type ListRowArrivalMark,
} from "./list-motion";

export interface ChildProgress {
  done: number;
  total: number;
}

function formatDate(date: string, locale: string): string {
  return formatDateOnly(date, { month: "short", day: "numeric" }, locale);
}

/** A row's position within its status group, for themes that stripe rows. */
export type RowParity = "even" | "odd";

export function rowParity(index: number): RowParity {
  return index % 2 === 0 ? "even" : "odd";
}

const ROW_ICON_TRIGGER_CLASS =
  "relative z-10 inline-flex size-[22px] shrink-0 cursor-pointer items-center justify-center rounded-sm transition-[background-color,color,opacity] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected";

const ROW_EMPTY_REVEAL_CLASS =
  "opacity-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 focus-visible:opacity-100 data-popup-open:opacity-100";

// A zero-height copy of the list's sample reserves its actual font width
// without changing the visible, selectable or accessible identifier.
const ROW_IDENTIFIER_CLASS =
  "shrink-0 whitespace-nowrap text-caption tabular-nums text-issue-row-identifier after:block after:h-0 after:invisible after:overflow-hidden after:content-(--issue-identifier-sample)";

const stopDrag = (e: React.SyntheticEvent) => {
  e.stopPropagation();
};

const stopPointerProps = {
  onPointerDown: stopDrag,
  onMouseDown: stopDrag,
};

function ListRowContent({
  issue,
  parity,
  childProgress,
  project,
  hideProjectSlot = false,
  compact = false,
  arrival,
  revealOnArrival = false,
  isDragging,
  containerRef,
  containerStyle,
  containerProps,
  checkboxProps,
}: {
  issue: Issue;
  parity: RowParity;
  childProgress?: ChildProgress;
  project?: Project;
  hideProjectSlot?: boolean;
  compact?: boolean;
  arrival?: ListRowArrivalMark;
  revealOnArrival?: boolean;
  isDragging?: boolean;
  containerRef?: Ref<HTMLDivElement>;
  containerStyle?: React.CSSProperties;
  containerProps?: Record<string, unknown>;
  checkboxProps?: Pick<React.HTMLAttributes<HTMLDivElement>, "onClick" | "onMouseDown" | "onPointerDown">;
}) {
  const rowElRef = useRef<HTMLDivElement | null>(null);
  const mergedContainerRef = useCallback(
    (node: HTMLDivElement | null) => {
      rowElRef.current = node;
      if (typeof containerRef === "function") {
        containerRef(node);
      } else if (containerRef) {
        (containerRef as React.MutableRefObject<HTMLDivElement | null>).current = node;
      }
    },
    [containerRef],
  );
  useVirtualizedRowReveal(rowElRef, arrival, revealOnArrival);
  const locale = useLocale();
  const { t } = useT("issues");
  const selection = useIssueSurfaceSelection();
  const peeked = useIsIssuePeeked(issue.id);
  const cursor = useIsIssueCursor(issue.id);
  const peekLinkProps = useIssuePeekLinkProps(issue);
  const selected = selection.selectedIds.has(issue.id);
  const hasAnySelection = selection.selectedIds.size > 0;
  const toggle = selection.toggle;
  const p = useWorkspacePaths();
  const storeProperties = useViewStore((s) => s.cardProperties);
  const cardPropertyIds = useViewStore((s) => s.cardPropertyIds);
  const rowWsId = useWorkspaceId();
  const issueSessionId = useIssueChatSessionBindingsMap(rowWsId).get(issue.id);
  const { getActorName } = useActorName();
  const { data: workspaceProperties = [] } = useQuery(propertyListOptions(rowWsId));
  const surfaceActions = useIssueSurfaceActionsOptional();
  const statusCatalog = useIssueStatuses(rowWsId);
  const statusLabelOf = useStatusLabel(rowWsId);
  const openModal = useModalStore((s) => s.open);

  const handleUpdate = useCallback(
    (updates: Partial<UpdateIssueRequest>, options?: { skipRunConfirm?: boolean }) => {
      const intent = options?.skipRunConfirm
        ? null
        : runConfirmIntent(issue, updates, { entryOf: statusCatalog.entryOf });
      if (intent) {
        openModal("issue-run-confirm", intent);
        return;
      }
      surfaceActions?.updateIssue(issue.id, updates, {
        errorMessage: t(($) => $.card.update_failed),
      });
    },
    [issue, statusCatalog.entryOf, openModal, surfaceActions, t],
  );
  const canEdit = !!surfaceActions;

  const cardCustomProperties = cardPropertyIds
    .map((id) => workspaceProperties.find((p) => p.id === id))
    .filter((p): p is IssueProperty => !!p && issue.properties?.[p.id] !== undefined);
  const labels = issue.labels ?? [];

  const isDone = issueBehavesAsAny(issue, ["done", "closed"]);
  const hasAssignee = !!issue.assignee_type && !!issue.assignee_id;
  const showPrioritySlot = !!storeProperties.priority;
  const showProjectSlot = !!storeProperties.project && !hideProjectSlot;
  const showChildProgress = !!storeProperties.childProgress && !!childProgress;
  const showAssigneeSlot = !!storeProperties.assignee;
  const showStartDateSlot = !!storeProperties.startDate;
  const showDueDateSlot = !!storeProperties.dueDate;
  const showLabels = !!storeProperties.labels && labels.length > 0;
  const pullRequests = useIssuePullRequestSummaries(issue.id, storeProperties.pullRequests);
  const showPullRequests = !!storeProperties.pullRequests && pullRequests.length > 0;

  const priorityLabel = t(($) => $.priority[issue.priority]);
  const statusLabel = statusLabelOf(issue.status);
  const projectLabel = t(($) => $.detail.prop_project);
  const startDateLabel = t(($) => $.detail.prop_start_date);
  const dueDateLabel = t(($) => $.detail.prop_due_date);
  const assigneeLabel = hasAssignee
    ? t(($) => $.detail.prop_assignee)
    : t(($) => $.pickers.assignee.trigger_unassigned);
  const assigneeName =
    hasAssignee && issue.assignee_type && issue.assignee_id
      ? getActorName(issue.assignee_type, issue.assignee_id)
      : null;

  const statusIconNode = (
    <StatusIcon
      status={issue.status}
      category={statusCatalog.categoryOf(issue.status)}
      color={statusCatalog.colorOf(issue.status)}
      icon={statusCatalog.iconOf(issue.status)}
      className="size-3.5 shrink-0"
      animateChange
    />
  );

  const statusTriggerButton = (
    <button
      type="button"
      aria-label={statusLabel}
      {...stopPointerProps}
      className={ROW_ICON_TRIGGER_CLASS}
    />
  );

  const projectTriggerContent = project ? (
    <>
      <ProjectIcon project={project} size="sm" />
      <span className="truncate">{project.title}</span>
    </>
  ) : (
    <>
      <Folder className="size-3.5 shrink-0" />
      <span className="truncate">{projectLabel}</span>
    </>
  );

  const projectTriggerButton = (
    <button
      type="button"
      aria-label={project ? project.title : projectLabel}
      {...stopPointerProps}
      className={`relative z-10 inline-flex h-6 max-w-full cursor-pointer items-center gap-1 rounded-sm px-1.5 text-caption transition-[background-color,color,opacity] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected data-popup-open:text-foreground ${
        project
          ? "text-muted-foreground"
          : `text-faint-foreground ${ROW_EMPTY_REVEAL_CLASS}`
      }`}
    />
  );

  if (compact) {
    const statusControl = (
      <div data-slot="issue-row-status" className="flex w-4 shrink-0 items-center justify-center">
        {canEdit ? (
          <DeferredPopup
            trigger={statusIconNode}
            triggerRender={statusTriggerButton}
            tooltip={statusLabel}
          >
            {(open, onOpenChange) => (
              <StatusPicker
                status={issue.status}
                onUpdate={handleUpdate}
                projectId={issue.project_id}
                issue={issue}
                align="start"
                open={open}
                onOpenChange={onOpenChange}
                tooltip={statusLabel}
                trigger={statusIconNode}
                triggerRender={statusTriggerButton}
              />
            )}
          </DeferredPopup>
        ) : (
          <span aria-label={statusLabel} className="inline-flex size-4 items-center justify-center">
            {statusIconNode}
          </span>
        )}
      </div>
    );

    // Fixed 24px avatar-only slot — aligns vertically with the group header's
    // "+" button and keeps avatars on a single vertical rail regardless of
    // assignee name length (MUL-11896). Full name & details stay on hover card.
    const assigneeControl = (
      <div
        data-slot="issue-row-assignee"
        className="flex w-6 shrink-0 items-center justify-center"
      >
        {canEdit ? (
          <AssigneePicker
            assigneeType={issue.assignee_type}
            assigneeId={issue.assignee_id}
            onUpdate={handleUpdate}
            align="end"
            tooltip={hasAssignee ? undefined : assigneeLabel}
            triggerRender={
              <button
                type="button"
                aria-label={assigneeName ?? assigneeLabel}
                {...stopPointerProps}
                className="relative z-10 inline-flex size-6 cursor-pointer items-center justify-center rounded-sm transition-[background-color,border-color] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected"
              >
                {hasAssignee ? (
                  <ActorAvatar
                    actorType={issue.assignee_type!}
                    actorId={issue.assignee_id!}
                    size="sm"
                    enableHoverCard
                    profileLink={false}
                  />
                ) : (
                  <span
                    aria-hidden
                    className="size-5 rounded-full border border-dashed border-muted-foreground/30 transition-colors duration-100 motion-reduce:transition-none group-hover/row:border-muted-foreground/55"
                  />
                )}
              </button>
            }
          />
        ) : hasAssignee ? (
          <span className="relative z-10 inline-flex size-6 shrink-0 items-center justify-center">
            <ActorAvatar
              actorType={issue.assignee_type!}
              actorId={issue.assignee_id!}
              size="sm"
              enableHoverCard
            />
          </span>
        ) : (
          <span
            aria-hidden
            className="size-5 rounded-full border border-dashed border-muted-foreground/30"
          />
        )}
      </div>
    );

    const activityIndicator = (
      <IssueAgentActivityIndicator
        issueId={issue.id}
        dedupeActorId={issue.assignee_id}
        className="relative z-10 shrink-0"
      />
    );

    const trailingMarkers = (
      <>
        <IssueParkedMarker issue={issue} className="relative z-10" />
        <IssueDuplicateOfMarker issue={issue} className="relative z-10" />
        {showChildProgress && (
          <Badge variant="neutral" size="sm" className="relative z-10 shrink-0 gap-1 bg-muted/60">
            <ProgressRing done={childProgress!.done} total={childProgress!.total} size={14} />
            <span className="tabular-nums">
              {childProgress!.done}/{childProgress!.total}
            </span>
          </Badge>
        )}
      </>
    );

    return (
      <IssueActionsContextMenu issue={issue}>
        <div
          ref={mergedContainerRef}
          data-slot="issue-list-row"
          data-mc="issue-row"
          data-compact="true"
          data-status={issue.status}
          data-priority={issue.priority}
          data-assignee-type={issue.assignee_type ?? "none"}
          data-parity={parity}
          data-selected={selected ? "true" : "false"}
          {...{ [PEEK_TARGET_ATTR]: issue.id }}
          data-peeked={peeked ? "" : undefined}
          data-cursor={cursor ? "" : undefined}
          style={containerStyle}
          {...containerProps}
          className={`group/row relative isolate ml-3 mr-[max(0.125rem,calc(0.75rem-var(--sb-gutter,0px)))] flex min-h-[var(--issue-row-height)] flex-col justify-center gap-0.5 rounded-md px-[var(--issue-row-padding-x,0.625rem)] py-1.5 text-body transition-[background-color,color,opacity] duration-150 ease-ui-out motion-reduce:transition-none @[440px]/workbench-list:h-[var(--issue-row-height)] @[440px]/workbench-list:flex-row @[440px]/workbench-list:items-center @[440px]/workbench-list:gap-2 @[440px]/workbench-list:py-0 ${
            selected
              ? "bg-issue-row-selected hover:not-data-[popup-open]:bg-issue-row-selected data-[popup-open]:bg-issue-row-selected"
              : "hover:not-data-[popup-open]:bg-issue-row-hover data-[popup-open]:bg-issue-row-hover data-[cursor]:bg-issue-row-hover has-[[data-popup-open]]:bg-issue-row-hover"
          } ${PEEKED_ROW_CLASS} ${CURSOR_ROW_CLASS} ${isDragging ? "opacity-30" : ""}`}
        >
          <ListRowArrivalHighlight arrival={arrival} />
          {/* Top / primary line */}
          <div className="flex min-w-0 flex-1 items-center gap-2">
            {/* Left Track 1 (16px): aligned with the group header caret/checkbox */}
            <div
              className="relative z-10 flex size-4 shrink-0 items-center justify-center"
              {...checkboxProps}
            >
              <Checkbox
                checked={selected}
                onCheckedChange={() => toggle(issue.id)}
                aria-label={t(($) => $.table.select_issue, { identifier: issue.identifier })}
                className={`cursor-pointer border-foreground/20 bg-background transition-[opacity,color,background-color,border-color] duration-100 motion-reduce:transition-none after:-inset-x-1.5 after:-inset-y-2 dark:border-input dark:bg-input/30 ${
                  selected || hasAnySelection
                    ? "opacity-100"
                    : "opacity-0 group-hover/row:opacity-100 group-data-[cursor]/row:opacity-100 focus-visible:opacity-100"
                }`}
              />
            </div>

            {/* Left Track 2: identifier aligns directly beneath group header StatusIcon */}
            <span className={`hidden min-w-[7.5ch] @[440px]/workbench-list:inline ${ROW_IDENTIFIER_CLASS}`}>
              {issue.identifier}
            </span>
            {issueSessionId && (
              <span className="relative z-10 hidden shrink-0 @[440px]/workbench-list:inline-flex">
                <IssueChatSessionIcon issueId={issue.id} sessionId={issueSessionId} />
              </span>
            )}

            {statusControl}

            <AppLink
              href={p.issueDetail(issueRouteRef(issue))}
              newTabTitle={issue.identifier}
              title={issue.title}
              className={`flex min-w-0 flex-1 items-center gap-1.5 outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:outline-ring ${isDragging ? "pointer-events-none" : ""}`}
              {...peekLinkProps}
            >
              <span className="truncate text-label font-medium">{issue.title}</span>
            </AppLink>

            {/* Wide layout: trailing status cues + execution indicator + fixed avatar rail */}
            <div className="hidden shrink-0 items-center gap-2 @[440px]/workbench-list:flex">
              {trailingMarkers}
              {activityIndicator}
              {assigneeControl}
            </div>

            {/* Narrow layout: assignee avatar stays pinned on line 1 */}
            <div className="flex shrink-0 items-center @[440px]/workbench-list:hidden">
              {assigneeControl}
            </div>
          </div>

          {/* Narrow layout (<440px) second line: identifier + status cues + live execution badge */}
          <div className="flex items-center gap-2 pl-[44px] @[440px]/workbench-list:hidden">
            <span className="shrink-0 whitespace-nowrap text-micro tabular-nums text-issue-row-identifier">
              {issue.identifier}
            </span>
            {trailingMarkers}
            {activityIndicator}
          </div>
        </div>
      </IssueActionsContextMenu>
    );
  }

  return (
    <IssueActionsContextMenu issue={issue}>
      <div
        ref={mergedContainerRef}
        data-slot="issue-list-row"
        data-mc="issue-row"
        data-status={issue.status}
        data-priority={issue.priority}
        data-assignee-type={issue.assignee_type ?? "none"}
        data-parity={parity}
        data-selected={selected ? "true" : "false"}
        {...{ [PEEK_TARGET_ATTR]: issue.id }}
        data-peeked={peeked ? "" : undefined}
        data-cursor={cursor ? "" : undefined}
        style={containerStyle}
        {...containerProps}
        // `isolate` scopes the row's internal z-10 controls (layered above the
        // stretched AppLink) so they never escape over the sticky group header.
        className={`group/row relative isolate mx-[var(--page-padding-x,var(--space-md,1rem))] flex h-[var(--issue-row-height)] items-center gap-2 rounded-md px-[var(--issue-row-padding-x,0.625rem)] text-body transition-[background-color,color,opacity] duration-150 ease-ui-out motion-reduce:transition-none ${
          selected
            ? "bg-issue-row-selected hover:not-data-[popup-open]:bg-issue-row-selected data-[popup-open]:bg-issue-row-selected"
            : "hover:not-data-[popup-open]:bg-issue-row-hover data-[popup-open]:bg-issue-row-hover data-[cursor]:bg-issue-row-hover has-[[data-popup-open]]:bg-issue-row-hover"
        } ${PEEKED_ROW_CLASS} ${CURSOR_ROW_CLASS} ${isDragging ? "opacity-30" : ""}`}
      >
        <ListRowArrivalHighlight arrival={arrival} />
        {/* Left Track 1 (16px): aligned with the group header caret/checkbox. */}
        <div
          className="relative z-10 flex size-4 shrink-0 items-center justify-center"
          {...checkboxProps}
        >
          <Checkbox
            checked={selected}
            onCheckedChange={() => toggle(issue.id)}
            aria-label={t(($) => $.table.select_issue, { identifier: issue.identifier })}
            className={`cursor-pointer border-foreground/20 bg-background transition-[opacity,color,background-color,border-color] duration-100 motion-reduce:transition-none after:-inset-x-1.5 after:-inset-y-2 dark:border-input dark:bg-input/30 ${
              selected || hasAnySelection
                ? "opacity-100"
                : "opacity-0 group-hover/row:opacity-100 group-data-[cursor]/row:opacity-100 focus-visible:opacity-100"
            }`}
          />
        </div>

        {/* Left Track 2: Priority slot aligns directly beneath group header StatusIcon */}
        {showPrioritySlot && (
          <div data-slot="issue-row-priority" className="flex w-4 shrink-0 items-center justify-center">
            {canEdit ? (
              <PriorityPicker
                priority={issue.priority}
                onUpdate={handleUpdate}
                tooltip={priorityLabel}
                align="start"
                triggerRender={
                  <button
                    type="button"
                    aria-label={priorityLabel}
                    {...stopPointerProps}
                    className={`${ROW_ICON_TRIGGER_CLASS} ${
                      issue.priority === "none" ? ROW_EMPTY_REVEAL_CLASS : ""
                    }`}
                  >
                    <PriorityIcon priority={issue.priority} />
                  </button>
                }
              />
            ) : issue.priority !== "none" ? (
              <span aria-label={priorityLabel} className="inline-flex size-4 items-center justify-center">
                <PriorityIcon priority={issue.priority} />
              </span>
            ) : null}
          </div>
        )}

        {/* Identifier (tabular-nums; clicks fall through to the stretched row link) */}
        <span className={`min-w-[8.5ch] ${ROW_IDENTIFIER_CLASS}`}>
          {issue.identifier}
        </span>

        {/* Inline Status picker slot (deferred until first click so long lists pay zero popup mount cost) */}
        <div data-slot="issue-row-status" className="flex w-4 shrink-0 items-center justify-center">
          {canEdit ? (
            <DeferredPopup
              trigger={statusIconNode}
              triggerRender={statusTriggerButton}
              tooltip={statusLabel}
            >
              {(open, onOpenChange) => (
                <StatusPicker
                  status={issue.status}
                  onUpdate={handleUpdate}
                  projectId={issue.project_id}
                  issue={issue}
                  align="start"
                  open={open}
                  onOpenChange={onOpenChange}
                  tooltip={statusLabel}
                  trigger={statusIconNode}
                  triggerRender={statusTriggerButton}
                />
              )}
            </DeferredPopup>
          ) : (
            <span aria-label={statusLabel} className="inline-flex size-4 items-center justify-center">
              {statusIconNode}
            </span>
          )}
        </div>

        <IssueAgentActivityIndicator issueId={issue.id} className="relative z-10" />

        {/* Stretched row link: covers row whitespace & identifier while sibling z-10 controls stay independently interactive. */}
        <div className="flex min-w-0 flex-1 items-center gap-1.5">
          <AppLink
            href={p.issueDetail(issueRouteRef(issue))}
            newTabTitle={issue.identifier}
            className={`flex min-w-0 items-center gap-1.5 outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:outline-ring ${isDragging ? "pointer-events-none" : ""}`}
            {...peekLinkProps}
          >
            <span className="truncate text-label font-medium">{issue.title}</span>
            {/* Keep custom names visible when this row appears outside a status section. */}
            <CustomStatusChip status={issue.status} className="shrink-0" />
            <IssueBlockedMarker issue={issue} className="relative z-10 shrink-0" />
            <IssueParkedMarker issue={issue} className="relative z-10" />
            <IssueDuplicateOfMarker issue={issue} insideLink className="relative z-10" />
            {showChildProgress && (
              <Badge variant="neutral" size="sm" className="gap-1 bg-muted/60">
                <ProgressRing done={childProgress!.done} total={childProgress!.total} size={14} />
                <span>
                  {childProgress!.done}/{childProgress!.total}
                </span>
              </Badge>
            )}
            {showLabels && (
              <span className="relative z-10 ml-1.5 hidden min-w-0 md:inline-flex items-center gap-1 max-w-[260px] overflow-hidden">
                {labels.slice(0, 3).map((label) => (
                  <LabelChip key={label.id} label={label} />
                ))}
                {labels.length > 3 && (
                  <span className="text-micro text-muted-foreground">
                    +{labels.length - 3}
                  </span>
                )}
              </span>
            )}
          </AppLink>
          {showPullRequests && (
            // Capped so a long PR set never squeezes the title away.
            <IssuePullRequestChips
              pullRequests={pullRequests}
              max={2}
              className="relative z-10 max-w-[40%]"
            />
          )}
          {cardCustomProperties.length > 0 && (
            <span className="ml-1.5 hidden md:inline-flex shrink-0 items-center gap-1 max-w-[260px] overflow-hidden">
              {cardCustomProperties.slice(0, 3).map((property) => (
                <span
                  key={property.id}
                  className="inline-flex max-w-[120px] items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5 text-micro text-muted-foreground"
                >
                  <PropertyIcon property={property} className="size-3 text-micro" />
                  <CustomPropertyValueDisplay property={property} value={issue.properties?.[property.id]} />
                </span>
              ))}
            </span>
          )}
        </div>

        {/* Fixed-width trailing property slots — empty cells stay quiet at rest and reveal inline pickers on row hover. */}
        {(showProjectSlot || showStartDateSlot || showDueDateSlot || showAssigneeSlot) && (
          <div data-slot="issue-row-trailing" className="flex shrink-0 items-center gap-1.5">
            {showProjectSlot && (
              <div
                data-slot="issue-row-project"
                className="hidden w-[136px] shrink-0 items-center lg:flex"
              >
                {canEdit ? (
                  <DeferredPopup
                    trigger={projectTriggerContent}
                    triggerRender={projectTriggerButton}
                    tooltip={project ? project.title : projectLabel}
                  >
                    {(open, onOpenChange) => (
                      <IssueProjectPicker
                        issue={issue}
                        projectId={issue.project_id}
                        onUpdate={handleUpdate}
                        align="end"
                        open={open}
                        onOpenChange={onOpenChange}
                        tooltip={project ? project.title : projectLabel}
                        trigger={projectTriggerContent}
                        triggerRender={projectTriggerButton}
                      />
                    )}
                  </DeferredPopup>
                ) : project ? (
                  <span className="inline-flex max-w-full items-center gap-1 px-1.5 text-caption text-muted-foreground">
                    <ProjectIcon project={project} size="sm" />
                    <span className="truncate">{project.title}</span>
                  </span>
                ) : null}
              </div>
            )}

            {showStartDateSlot && (
              <div
                data-slot="issue-row-start-date"
                className="flex w-[78px] shrink-0 items-center justify-end"
              >
                {canEdit ? (
                  <StartDatePicker
                    startDate={issue.start_date}
                    onUpdate={handleUpdate}
                    align="end"
                    tooltip={startDateLabel}
                    triggerRender={
                      issue.start_date ? (
                        <button
                          type="button"
                          aria-label={startDateLabel}
                          {...stopPointerProps}
                          className="relative z-10 inline-flex h-6 cursor-pointer items-center rounded-sm px-1.5 text-caption tabular-nums text-muted-foreground whitespace-nowrap transition-[background-color,color] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected data-popup-open:text-foreground"
                        >
                          {formatDate(issue.start_date, locale)}
                        </button>
                      ) : (
                        <button
                          type="button"
                          aria-label={startDateLabel}
                          {...stopPointerProps}
                          className={`relative z-10 inline-flex size-6 cursor-pointer items-center justify-center rounded-sm text-faint-foreground transition-[background-color,color,opacity] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected data-popup-open:text-foreground ${ROW_EMPTY_REVEAL_CLASS}`}
                        >
                          <CalendarClock className="size-3.5" />
                        </button>
                      )
                    }
                  />
                ) : issue.start_date ? (
                  <span className="px-1.5 text-caption tabular-nums text-muted-foreground whitespace-nowrap">
                    {formatDate(issue.start_date, locale)}
                  </span>
                ) : null}
              </div>
            )}

            {showDueDateSlot && (
              <div
                data-slot="issue-row-due-date"
                className="flex w-[78px] shrink-0 items-center justify-end"
              >
                {canEdit ? (
                  <DueDatePicker
                    dueDate={issue.due_date}
                    onUpdate={handleUpdate}
                    align="end"
                    tooltip={dueDateLabel}
                    triggerRender={
                      issue.due_date ? (
                        <button
                          type="button"
                          aria-label={dueDateLabel}
                          {...stopPointerProps}
                          className={`relative z-10 inline-flex h-6 cursor-pointer items-center rounded-sm px-1.5 text-caption tabular-nums whitespace-nowrap transition-[background-color,color] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected ${
                            !isDone && isPastDateOnly(issue.due_date)
                              ? "text-destructive"
                              : "text-muted-foreground hover:text-foreground data-popup-open:text-foreground"
                          }`}
                        >
                          {formatDate(issue.due_date, locale)}
                        </button>
                      ) : (
                        <button
                          type="button"
                          aria-label={dueDateLabel}
                          {...stopPointerProps}
                          className={`relative z-10 inline-flex size-6 cursor-pointer items-center justify-center rounded-sm text-faint-foreground transition-[background-color,color,opacity] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected data-popup-open:text-foreground ${ROW_EMPTY_REVEAL_CLASS}`}
                        >
                          <CalendarDays className="size-3.5" />
                        </button>
                      )
                    }
                  />
                ) : issue.due_date ? (
                  <span
                    className={`px-1.5 text-caption tabular-nums whitespace-nowrap ${
                      !isDone && isPastDateOnly(issue.due_date)
                        ? "text-destructive"
                        : "text-muted-foreground"
                    }`}
                  >
                    {formatDate(issue.due_date, locale)}
                  </span>
                ) : null}
              </div>
            )}

            {showAssigneeSlot && (
              <div
                data-slot="issue-row-assignee"
                className="flex w-6 shrink-0 items-center justify-center"
              >
                {canEdit ? (
                  <AssigneePicker
                    assigneeType={issue.assignee_type}
                    assigneeId={issue.assignee_id}
                    onUpdate={handleUpdate}
                    align="end"
                    tooltip={hasAssignee ? undefined : assigneeLabel}
                    triggerRender={
                      <button
                        type="button"
                        aria-label={assigneeLabel}
                        {...stopPointerProps}
                        className="relative z-10 inline-flex size-6 cursor-pointer items-center justify-center rounded-sm transition-[background-color,border-color] duration-100 motion-reduce:transition-none outline-none hover:bg-surface-selected focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected"
                      >
                        {hasAssignee ? (
                          <ActorAvatar
                            actorType={issue.assignee_type!}
                            actorId={issue.assignee_id!}
                            size="sm"
                            enableHoverCard
                            profileLink={false}
                          />
                        ) : (
                          <span
                            aria-hidden
                            className="size-5 rounded-full border border-dashed border-muted-foreground/30 transition-colors duration-100 motion-reduce:transition-none group-hover/row:border-muted-foreground/55"
                          />
                        )}
                      </button>
                    }
                  />
                ) : hasAssignee ? (
                  <span className="relative z-10 inline-flex shrink-0">
                    <ActorAvatar
                      actorType={issue.assignee_type!}
                      actorId={issue.assignee_id!}
                      size="sm"
                      enableHoverCard
                    />
                  </span>
                ) : (
                  <span
                    aria-hidden
                    className="size-5 rounded-full border border-dashed border-muted-foreground/30"
                  />
                )}
              </div>
            )}
          </div>
        )}
      </div>
    </IssueActionsContextMenu>
  );
}

export const ListRow = memo(function ListRow({
  issue,
  parity,
  childProgress,
  project,
  hideProjectSlot,
  compact,
  arrival,
  revealOnArrival,
}: {
  issue: Issue;
  parity: RowParity;
  childProgress?: ChildProgress;
  project?: Project;
  hideProjectSlot?: boolean;
  compact?: boolean;
  arrival?: ListRowArrivalMark;
  revealOnArrival?: boolean;
}) {
  return (
    <ListRowContent
      issue={issue}
      parity={parity}
      childProgress={childProgress}
      project={project}
      hideProjectSlot={hideProjectSlot}
      compact={compact}
      arrival={arrival}
      revealOnArrival={revealOnArrival}
    />
  );
});

const animateLayoutChanges: AnimateLayoutChanges = (args) => {
  const { isSorting, wasDragging } = args;
  if (isSorting || wasDragging) return false;
  return defaultAnimateLayoutChanges(args);
};

export const DraggableListRow = memo(function DraggableListRow({
  issue,
  parity,
  childProgress,
  project,
  hideProjectSlot,
  compact,
  disableSorting,
  arrival,
  revealOnArrival,
}: {
  issue: Issue;
  parity: RowParity;
  childProgress?: ChildProgress;
  project?: Project;
  hideProjectSlot?: boolean;
  compact?: boolean;
  disableSorting?: boolean;
  arrival?: ListRowArrivalMark;
  revealOnArrival?: boolean;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({
    id: issue.id,
    data: { status: issue.status },
    animateLayoutChanges,
    disabled: disableSorting ? { droppable: true } : undefined,
  });

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
  };

  return (
    <ListRowContent
      issue={issue}
      parity={parity}
      childProgress={childProgress}
      project={project}
      hideProjectSlot={hideProjectSlot}
      compact={compact}
      arrival={arrival}
      revealOnArrival={revealOnArrival}
      isDragging={isDragging}
      containerRef={setNodeRef}
      containerStyle={style}
      containerProps={{ ...attributes, ...listeners }}
      checkboxProps={{ onClick: stopDrag, onMouseDown: stopDrag, onPointerDown: stopDrag }}
    />
  );
});
