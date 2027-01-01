"use client";

import { Archive, ArchiveRestore, BellOff, Check, CheckCircle2, CircleDot, ExternalLink, ScrollText, Trash2 } from "@multica/ui/icons";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import type { RowActionItem } from "../../common/row-actions-menu";
import { useIntentNavigate } from "../../navigation";
import { useT } from "../../i18n";
import type { InboxView } from "./inbox-view";
import { useInboxTranscript } from "./inbox-transcript";
import { inboxIssueRef } from "./inbox-display";

/** Row-level actions the menus invoke, all keyed by inbox item id. */
export interface InboxRowActions {
  onMarkRead: (id: string) => void;
  onMarkUnread: (id: string) => void;
  /**
   * Archive in the main list, unarchive in the archived one — the same
   * reversal-of-the-current-view the row's inline button performs.
   */
  onAction: (id: string) => void;
  onDelete: (id: string) => void;
  /**
   * Mark as done & archive, offered in the main list on non-terminal issue rows
   * when the viewer can edit issues.
   */
  onMarkDone?: (id: string) => void;
  canMarkDone?: (item: InboxItem) => boolean;
  /**
   * Unsubscribe & archive, offered in the main list on rows `canUnsubscribe`
   * accepts (issues that are not the viewer's own).
   */
  onUnsubscribeArchive?: (id: string) => void;
  canUnsubscribe?: (item: InboxItem) => boolean;
}

/** A Working issue with no live notification has no triage actions. */
export type InboxMenuTarget = InboxItem | Pick<InboxItem, "workspace_id" | "issue_id">;

export interface InboxRowMenuOptions {
  /** Kept after leaving the live Inbox, so its live actions are gone. */
  settled?: boolean;
  /** Where the row's own modified click leads. Defaults to the issue's page. */
  issueHref?: string;
}

/**
 * The actions an inbox row offers, grouped the way separators divide them.
 *
 * Shared by the desktop right-click menu and the compact per-row menu that
 * stands in for the hover button wherever the pointer cannot hover, so the two
 * can never drift: a pointer with no hover state gets exactly the actions a
 * right-click gives.
 *
 * `actions` may be null (no provider); the row then has nothing to offer.
 */
export function useInboxItemActions(
  item: InboxMenuTarget,
  view: InboxView,
  actions: InboxRowActions | null,
  options?: InboxRowMenuOptions,
): RowActionItem[][] {
  const { t } = useT("inbox");
  const { t: tIssues } = useT("issues");
  const viewTranscript = useInboxTranscript(item.workspace_id, item.issue_id);
  // Null-safe slug (not useWorkspacePaths, which throws): keeps the menus
  // renderable outside a workspace route; the item just doesn't show.
  const slug = useWorkspaceSlug();
  const intentNavigate = useIntentNavigate();
  if (!actions) return [];

  const groups: RowActionItem[][] = [];
  const openGroup: RowActionItem[] = [];
  if (viewTranscript && view === "inbox" && !options?.settled) {
    openGroup.push({
      key: "view-transcript",
      label: tIssues(($) => $.execution_log.transcript_tooltip),
      icon: <ScrollText className="size-4" />,
      onSelect: viewTranscript,
    });
  }
  if (!("id" in item)) return openGroup.length ? [openGroup] : [];

  const issueHref =
    options?.issueHref ??
    (slug && item.issue_id
      ? paths.workspace(slug).issueDetail(inboxIssueRef(item, item.issue_id))
      : null);
  const isArchivedView = view === "archived";

  // An explicit "Open in new tab" CTA is a foreground open — focus follows,
  // per the navigation spec's right-click row. Only rows that reference an
  // issue have somewhere to open.
  if (issueHref) {
    openGroup.unshift({
      key: "open-in-new-tab",
      label: t(($) => $.context_menu.open_in_new_tab),
      icon: <ExternalLink className="h-4 w-4" />,
      onSelect: () => intentNavigate(issueHref, "foreground-tab"),
    });
  }
  if (openGroup.length) groups.push(openGroup);

  // A settled row is kept in place only while its open issue stays selected
  // after leaving the live Inbox. Preserve issue navigation ("Open in new tab")
  // while hiding non-applicable live notification actions.
  if (options?.settled) {
    return groups;
  }

  // Pure notification triage (read state + archive/unarchive) stays in its own
  // group, separated from actions that mutate issue status or subscriptions.
  const triageGroup: RowActionItem[] = [];
  if (!isArchivedView) {
    triageGroup.push(
      item.read === true
        ? {
            key: "mark-unread",
            label: t(($) => $.context_menu.mark_unread),
            icon: <CircleDot className="h-4 w-4" />,
            onSelect: () => actions.onMarkUnread(item.id),
          }
        : {
            key: "mark-read",
            label: t(($) => $.context_menu.mark_read),
            icon: <Check className="h-4 w-4" />,
            onSelect: () => actions.onMarkRead(item.id),
          },
    );
  }
  triageGroup.push({
    key: "archive-toggle",
    label: isArchivedView
      ? t(($) => $.context_menu.unarchive)
      : t(($) => $.context_menu.archive),
    icon: isArchivedView ? (
      <ArchiveRestore className="h-4 w-4" />
    ) : (
      <Archive className="h-4 w-4" />
    ),
    onSelect: () => actions.onAction(item.id),
  });
  groups.push(triageGroup);

  const mutatingGroup: RowActionItem[] = [
    ...(!isArchivedView && actions.onMarkDone && actions.canMarkDone?.(item)
      ? [
          {
            key: "mark-done-archive",
            label: t(($) => $.context_menu.mark_done_archive),
            icon: <CheckCircle2 className="h-4 w-4 text-success" />,
            onSelect: () => actions.onMarkDone?.(item.id),
          },
        ]
      : []),
    ...(!isArchivedView && actions.onUnsubscribeArchive && actions.canUnsubscribe?.(item)
      ? [
          {
            key: "unsubscribe-archive",
            label: t(($) => $.context_menu.unsubscribe_archive),
            icon: <BellOff className="h-4 w-4" />,
            onSelect: () => actions.onUnsubscribeArchive?.(item.id),
          },
        ]
      : []),
  ];
  if (mutatingGroup.length > 0) {
    groups.push(mutatingGroup);
  }

  groups.push([
    {
      key: "delete",
      label: t(($) => $.context_menu.delete),
      icon: <Trash2 className="h-4 w-4" />,
      danger: true,
      onSelect: () => actions.onDelete(item.id),
    },
  ]);

  return groups;
}
