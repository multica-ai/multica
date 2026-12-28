"use client";

import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { UI_EASE_OUT } from "@multica/ui/lib/motion";
import { StatusIcon } from "../../issues/components/status-icon";
import {
  IssueAgentActivityIndicator,
} from "../../issues/components/issue-agent-activity-indicator";
import { ActorAvatar } from "../../common/actor-avatar";
import { DeferredTooltip } from "../../common/deferred-tooltip";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Archive, ArchiveRestore, MessageCircleQuestion } from "@multica/ui/icons";
import type { InboxItem } from "@multica/core/types";
import type { InboxView } from "./inbox-view";
import { InboxDetailLabel, useTypeLabels } from "./inbox-detail-label";
import {
  getInboxDisplayTitle,
  inboxIssueRef,
  inboxItemIssueHref,
  isQuotaNotice,
} from "./inbox-display";
import { useInboxContextMenu } from "./inbox-context-menu";
import { useStatusLabel } from "../../issues/utils/status-label";
import { InboxRowTime } from "./inbox-row-time";
import { InboxRowMenu } from "./inbox-row-menu";
import { handleRowActivationKey } from "../../common/row-actions-menu";
import { useAppShell } from "../../layout/app-shell-context";
import { useT } from "../../i18n";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { resolveClickIntent, useIntentNavigate } from "../../navigation";

export function InboxListItem({
  item,
  compact = false,
  view,
  isSelected,
  kept,
  settled = false,
  openQuestions = 0,
  onClick,
  onAction,
}: {
  item: InboxItem;
  compact?: boolean;
  view: InboxView;
  isSelected: boolean;
  /** Why the open row is kept in place (`keepOpenInboxRow`), replacing its stale detail label. */
  kept?: string | null;
  /** Kept after leaving the live Inbox (archived/snoozed), so live row actions are suppressed. */
  settled?: boolean;
  /** Questions still open on the issue that this notification does not show. */
  openQuestions?: number;
  onClick: () => void;
  // Archive in the main list, unarchive in the archived one — the row action is
  // always the reversal of the current view, so the two lists share this row.
  onAction: () => void;
}) {
  const { t } = useT("inbox");
  const reduceMotion = useReducedMotion();
  const typeLabels = useTypeLabels();
  // Inbox is a cross-workspace surface, so the catalog is read against the
  // item's OWN workspace rather than the route's. (MUL-6243)
  const { categoryOf: statusCategoryOf, colorOf: statusColorOf, iconOf: statusIconOf } =
    useIssueStatuses(item.workspace_id);
  const statusLabelOf = useStatusLabel(item.workspace_id);
  const openContextMenu = useInboxContextMenu();
  // Null-safe slug (not useWorkspacePaths, which throws): the row renders in
  // tests and could render outside a workspace route; without a slug the
  // modifier-click affordance simply stays off.
  const slug = useWorkspaceSlug();
  // Multica 1.0: a new tab opens at the notification the row shows, as a click does.
  const v1Enabled = useAppShell()?.v1Enabled ?? false;
  const issueHref =
    slug && item.issue_id
      ? v1Enabled
        ? inboxItemIssueHref(paths.workspace(slug), item, item.issue_id)
        : paths.workspace(slug).issueDetail(inboxIssueRef(item, item.issue_id))
      : null;
  const menuOptions = { settled, issueHref: issueHref ?? undefined };
  const intentNavigate = useIntentNavigate();
  const displayTitle = isQuotaNotice(item.type)
    ? typeLabels[item.type]
    : getInboxDisplayTitle(item);
  const isArchivedView = view === "archived";
  // Archiving deliberately leaves `read` untouched so unarchiving restores the
  // real unread state, so archived rows would otherwise keep an unread marker
  // the user cannot clear from this view. Suppress the affordance here only,
  // and on rows kept in place after leaving the list.
  const showUnread = item.read !== true && !isArchivedView && !kept;
  const ActionIcon = isArchivedView ? ArchiveRestore : Archive;
  const actionLabel = isArchivedView
    ? t(($) => $.list.unarchive_tooltip)
    : t(($) => $.list.archive_tooltip);
  const actorType = item.actor_type ?? item.recipient_type;
  // The glyph is per CATEGORY, so it alone cannot tell "In Review" from a
  // custom "Human Review" — moving between two statuses of the same category
  // left this row pixel-identical and read as "the inbox never updated"
  // (MUL-6395). Colour is what carries a custom status's own identity, exactly
  // as the status-changed detail label already renders it. `colorOf` returns
  // null for a built-in, which keeps it on its semantic token.
  const statusColor = item.issue_status ? statusColorOf(item.issue_status) : null;

  const title = (
    <span className={`truncate transition-colors ${compact ? "min-w-0 flex-1 text-label" : "text-body"} ${showUnread ? "font-medium" : "text-muted-foreground"}`}>
      {displayTitle}
    </span>
  );

  return (
    // A div, not a <button>: the row carries its own controls (the action
    // button, the compact menu), and interactive descendants of a <button>
    // are invalid HTML that screen readers cannot reach. `role="button"` plus
    // the Enter/Space handler keeps the row's own keyboard behavior.
    <div
      data-mc="inbox-item"
      data-read={item.read === true ? "true" : "false"}
      data-selected={isSelected ? "true" : "false"}
      role="button"
      tabIndex={0}
      onClick={(e) => {
        // Plain click keeps the master-detail selection; a modifier click on
        // a row that references an issue opens that issue as its own tab.
        if (issueHref) {
          const intent = resolveClickIntent(e);
          if (intent !== "push") {
            intentNavigate(issueHref, intent);
            return;
          }
        }
        onClick();
      }}
      onKeyDown={(e) => handleRowActivationKey(e, onClick)}
      onAuxClick={(e) => {
        if (e.defaultPrevented || e.button !== 1 || !issueHref) return;
        e.preventDefault();
        intentNavigate(issueHref, "background-tab");
      }}
      // Right-click opens the list's shared menu (mark read/unread, archive).
      // `select-none` mirrors what Base UI's own trigger used to merge in, so
      // right-clicking a row never starts a text selection.
      onContextMenu={
        openContextMenu && (!settled || Boolean(issueHref))
          ? (e) => openContextMenu(item, e, menuOptions)
          : undefined
      }
      className={`group flex w-full cursor-default select-none items-center gap-2 rounded-md px-2 ${compact ? "min-h-9 [@media(hover:none)]:min-h-11" : "py-2"} text-left outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring ${
        isSelected
          ? "bg-accent"
          : "hover:bg-accent/50 data-[popup-open]:bg-accent/50"
      }`}
    >
      <ActorAvatar
        actorType={actorType}
        actorId={item.actor_id ?? item.recipient_id}
        size={compact ? "xs" : "lg"}
        className={compact ? "size-[18px]" : undefined}
        enableHoverCard
      />
      <div className={compact ? "relative flex min-w-0 flex-1 items-center gap-1.5" : "min-w-0 flex-1"}>
        <div className={compact ? "contents" : "flex items-center justify-between gap-2"}>
          {/* Keep `basis-24` in compact mode so a long waiting/wakeup indicator
              or kept label yields width before squeezing the title. */}
          <div className={`flex min-w-0 items-center gap-1.5 ${compact ? "flex-1 basis-24" : ""}`}>
            <AnimatePresence initial={false}>
              {showUnread && (
                <motion.span
                  key="unread-dot"
                  data-mc="unread-dot"
                  initial={false}
                  animate={{ opacity: 1, scale: 1 }}
                  exit={{
                    opacity: 0,
                    scale: 0,
                    width: 0,
                    transition: { duration: reduceMotion ? 0 : 0.12, ease: UI_EASE_OUT },
                  }}
                  className="size-1.5 shrink-0 rounded-full bg-brand"
                />
              )}
            </AnimatePresence>
            {compact ? (
              <DeferredTooltip
                trigger={title}
                contentClassName="flex-col items-start"
                content={
                  <>
                    <span className="block max-w-full font-medium">{displayTitle}</span>
                    <span className="max-w-full text-muted-foreground">
                      {kept ?? <InboxDetailLabel item={item} />}
                    </span>
                  </>
                }
              />
            ) : title}
          </div>
          {(!settled || (Boolean(issueHref) && Boolean(openContextMenu))) && (
            <div className={`flex shrink-0 items-center gap-1 ${compact ? "order-last [@media(hover:hover)]:absolute [@media(hover:hover)]:right-0" : ""}`}>
              {/* Pointer-only affordance: revealed on hover, and on keyboard
                  focus anywhere in the row so it is reachable by Tab. Touch has
                  neither, so it stays hidden on a pointer that cannot hover and
                  the compact menu below carries the same action. */}
              {!settled && (
                <DeferredTooltip
                  content={actionLabel}
                  trigger={
                    <button
                      type="button"
                      aria-label={actionLabel}
                      onClick={(e) => {
                        e.stopPropagation();
                        onAction();
                      }}
                      className={`hidden rounded-xs p-0.5 text-muted-foreground outline-none ${
                        compact ? "" : "transition-opacity duration-100 motion-reduce:transition-none "
                      }hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring [@media(hover:hover)]:pointer-events-none [@media(hover:hover)]:inline-flex [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover:pointer-events-auto [@media(hover:hover)]:group-hover:opacity-100 [@media(hover:hover)]:group-focus-within:pointer-events-auto [@media(hover:hover)]:group-focus-within:opacity-100`}
                    >
                      <ActionIcon className="h-3.5 w-3.5" />
                    </button>
                  }
                />
              )}
              <InboxRowMenu item={item} view={view} {...menuOptions} />
            </div>
          )}
        </div>
        {/* Compact rows flatten both lines and overlay the hover action on the time.
            In standard rows only the texts give up width when the list is
            narrow. The detail text asks for 80px and grows into whatever is
            left. It shrinks alongside a waiting label and ahead of "Working",
            but never below 32px, so the badge can neither squeeze it to nothing
            nor push the time out (MUL-12021). */}
        <div className={compact ? "contents" : "mt-0.5 flex items-center gap-1.5"}>
          {(!compact || kept) && (
            <p className={`truncate text-caption text-muted-foreground ${compact ? "max-w-[32%]" : `min-w-8 flex-1 basis-20 ${openQuestions > 0 ? "shrink-[99999999]" : "shrink-[9999]"}`}`}>
              {kept ? (
                <span data-slot="inbox-kept-label" title={kept}>
                  {kept}
                </span>
              ) : (
                <InboxDetailLabel item={item} />
              )}
            </p>
          )}
          {openQuestions > 0 && (
            <OpenQuestionsMark
              label={t(($) => $.list.open_questions, { count: openQuestions })}
              count={openQuestions}
              compact={compact}
            />
          )}
          {/* Badge only, no hover card (MUL-5189). "An agent is on this"
              is worth showing while triaging; the card behind it adds only
              elapsed time, which does not change whether you open the row.
              The row already carries the ActorAvatar hover card on the
              left, so a second popup here was mostly noise. */}
          {item.issue_id && (
            <IssueAgentActivityIndicator
              issueId={item.issue_id}
              hoverCard={false}
              dedupeActorId={actorType === "agent" ? item.actor_id : undefined}
            />
          )}
          {/* On the detail line rather than the title's, so the title keeps
              the whole first line to itself. */}
          {item.issue_status && (
            // Icon-only, like every other issue row — but a colour is not a
            // name, and this row has no space for the CustomStatusChip the
            // board card and list row carry. `title` is that name.
            <span
              title={statusLabelOf(item.issue_status)}
              className="flex shrink-0 items-center"
            >
              <StatusIcon
                status={item.issue_status}
                category={statusCategoryOf(item.issue_status)}
                color={statusColor}
                icon={item.issue_status ? statusIconOf(item.issue_status) : null}
                className="h-3.5 w-3.5 shrink-0"
              />
            </span>
          )}
          <InboxRowTime
            createdAt={item.created_at}
            className={
              compact && !settled
                ? "min-w-5 [@media(hover:hover)]:group-hover:invisible [@media(hover:hover)]:group-focus-within:invisible"
                : undefined
            }
          />
        </div>
      </div>
    </div>
  );
}

/**
 * A compact row has no room for the words: it keeps the icon and the number. In
 * a standard row the mark gives up width after the detail text and before
 * "Working". Each weight is thousands of times the next, because losing a
 * fraction of a pixel already draws an "…".
 */
function OpenQuestionsMark({ label, count, compact }: { label: string; count: number; compact: boolean }) {
  const icon = <MessageCircleQuestion aria-hidden="true" className="size-3 shrink-0" />;
  if (compact) {
    return (
      <DeferredTooltip
        content={label}
        trigger={
          <span
            role="img"
            aria-label={label}
            data-slot="inbox-open-questions"
            className="inline-flex shrink-0 items-center gap-0.5 text-micro tabular-nums text-muted-foreground"
          >
            {icon}
            {count}
          </span>
        }
      />
    );
  }
  return (
    <span
      data-slot="inbox-open-questions"
      className="inline-flex min-w-0 shrink-[9999] items-center gap-1 text-micro tabular-nums text-muted-foreground"
    >
      {icon}
      <TruncatedTooltip content={label}>
        <span className="truncate">{label}</span>
      </TruncatedTooltip>
    </span>
  );
}
