"use client";

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { cn } from "@multica/ui/lib/utils";
import {
  AlarmClock,
  Archive,
  Check,
  Filter,
  Hourglass,
  Inbox,
  Undo2,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
import { MulticaBleedMark } from "@multica/ui/components/common/multica-graphics";
import {
  undoArchiveInboxBatch,
  undoUnsubscribeArchiveInbox,
  useUnsnoozeInbox,
} from "@multica/core/inbox/mutations";
import {
  useInboxSelectionStore,
  type InboxTab,
  type LastInboxCleared,
} from "@multica/core/inbox/selection-store";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useLocale, useT } from "../../i18n";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../../navigation";
import { inboxTabHref } from "./inbox-view";
import { formatSnoozeTime } from "./inbox-snooze-time";
import { beginInboxUndoAction } from "./inbox-undo-toast";
import { useInboxUndoShortcut } from "./use-inbox-shortcut";
import { useSnoozedInboxRows } from "./use-inbox-tab-rows";
import { completeInboxUndoReturn, runInboxUndoOnce, useRestoreInbox } from "./use-leave-inbox-row";
import { executeMarkDoneUndo } from "./use-mark-done-archive";

/**
 * The empty detail canvas of `/inbox`:
 * - Prompt to pick a row when the Work panel's tab still lists any.
 * - Quiet empty states for the Waiting, Snoozed and Archived tabs.
 * - Filtered-empty state when active filters hid remaining notifications
 *   (never confused with true Inbox Zero).
 * - Calm Inbox Zero state with MulticaBleedMark, persistent inline undo for
 *   the action that just cleared the Inbox, and snoozed summary when any
 *   issues are waiting to return.
 */
export function InboxEmptyState({
  wsId,
  tab,
  visibleCount,
  totalActiveCount,
  hasActiveFilters,
  inboxZeroRises,
  isCompact = false,
  onClearFiltersAndContinue,
}: {
  wsId: string;
  tab: InboxTab;
  /** Rows the tab lists. */
  visibleCount: number;
  /** Total active (unfiltered, unarchived) notifications in the Inbox. */
  totalActiveCount: number;
  hasActiveFilters: boolean;
  inboxZeroRises: boolean;
  isCompact?: boolean;
  onClearFiltersAndContinue: () => void;
}) {
  const { t } = useT("inbox");
  const locale = useLocale();
  const qc = useQueryClient();
  const { push } = useNavigation();
  const paths = useWorkspacePaths();
  const restoreInbox = useRestoreInbox();
  const { mutateAsync: unsnoozeAsync } = useUnsnoozeInbox();

  const lastCleared = useInboxSelectionStore((s) => s.lastClearedByWorkspace[wsId] ?? null);

  const isLive = tab === "inbox";
  const isFilteredEmpty = isLive && hasActiveFilters && visibleCount === 0 && totalActiveCount > 0;
  const isInboxZero = isLive && visibleCount === 0 && !isFilteredEmpty;

  const { rows: activeSnoozed } = useSnoozedInboxRows(wsId, isInboxZero);

  const [undoing, setUndoing] = useState(false);

  /** Resolves whether the undo went through; a failure is toasted. */
  const requestUndo = (
    entry: Exclude<LastInboxCleared, { kind: "done_archived" }>,
  ): Promise<boolean> => {
    const failed = (fallback: string) => (err: unknown) => {
      toast.error(err instanceof Error && err.message ? err.message : fallback);
      return false;
    };
    switch (entry.kind) {
      case "archived":
        return restoreInbox(entry.itemId, { quiet: true });
      case "snoozed":
        return unsnoozeAsync({ id: entry.itemId, read: entry.wasRead }).then(
          () => true,
          failed(t(($) => $.snooze.unsnooze_failed)),
        );
      case "unsubscribed":
        return undoUnsubscribeArchiveInbox(qc, wsId, { id: entry.itemId, issueId: entry.issueId }).then(
          () => true,
          failed(t(($) => $.errors.undo_unsubscribe_failed)),
        );
      case "batch_archived":
        return undoArchiveInboxBatch(qc, wsId, entry.itemIds).then(
          () => true,
          failed(t(($) => $.errors.unarchive_failed)),
        );
    }
  };

  const handleUndoCleared = async (entry: LastInboxCleared) => {
    if (undoing || !canUndoCleared(entry)) return;
    if (entry.kind === "done_archived") {
      setUndoing(true);
      try {
        await executeMarkDoneUndo({
          qc,
          wsId,
          actionId: entry.actionId,
          itemId: entry.itemId,
          issueId: entry.issueId,
          prevStatus: entry.prevStatus,
          doneRevision: entry.doneRevision,
          returnHref: entry.href,
          push,
          conflictMessage: t(($) => $.errors.undo_done_conflict),
          fallbackErrorMessage: t(($) => $.errors.undo_done_archive_failed),
          retryLabel: t(($) => $.list.retry),
        });
      } finally {
        setUndoing(false);
      }
      return;
    }
    const token = `${wsId}:${entry.kind}:${entry.kind === "batch_archived" ? entry.itemIds.join(",") : entry.itemId}`;
    await runInboxUndoOnce(token, async () => {
      const turn = beginInboxUndoAction();
      setUndoing(true);
      try {
        const undone = await requestUndo(entry);
        // A failed undo keeps the entry, so it can be tried again.
        if (!undone) return;
        await completeInboxUndoReturn(qc, wsId, {
          key: entry.key,
          returnHref: entry.href,
          push,
          turn,
          clearBatchCleared: entry.kind === "batch_archived",
        });
      } finally {
        setUndoing(false);
      }
    });
  };

  const clearedSummary = (entry: LastInboxCleared): string => {
    if (entry.kind === "archived") return t(($) => $.zero.just_archived, { label: entry.label });
    if (entry.kind === "done_archived") return t(($) => $.zero.just_done_archived, { label: entry.label });
    if (entry.kind === "snoozed") {
      return t(($) => $.zero.just_snoozed, {
        label: entry.label,
        time: formatSnoozeTime(new Date(entry.until), new Date(), locale),
      });
    }
    if (entry.kind === "unsubscribed") return t(($) => $.zero.just_unsubscribed, { label: entry.label });
    return t(($) => $.zero.just_archived_many, { count: entry.count });
  };

  const canUndoCleared = (entry: LastInboxCleared) =>
    entry.kind === "unsubscribed"
      ? entry.undoable
      : entry.kind === "archived"
        ? entry.undoable !== false
        : true;

  // Z undoes what the inline undo shows, once its toast is gone.
  const showsUndo = isLive && visibleCount === 0 && !!lastCleared && canUndoCleared(lastCleared);
  useInboxUndoShortcut(showsUndo && lastCleared ? () => void handleUndoCleared(lastCleared) : null);
  const undoKeycaps = !isCompact && <ActionShortcutKeycaps action="undoInboxAction" />;
  const reduceMotion = useReducedMotion();

  // Desktop prompt when active notifications exist in the Work panel.
  if (visibleCount > 0) {
    return (
      <Empty className="min-h-0 overflow-hidden text-muted-foreground">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <Inbox />
          </EmptyMedia>
          <EmptyDescription>{t(($) => $.detail.select_prompt)}</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }

  if (tab === "waiting") {
    return (
      <Empty className="min-h-0 overflow-hidden">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <Hourglass />
          </EmptyMedia>
          <EmptyTitle>{t(($) => $.waiting.view_empty)}</EmptyTitle>
          <EmptyDescription>{t(($) => $.waiting.view_empty_description)}</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }

  if (tab === "snoozed") {
    return (
      <Empty className="min-h-0 overflow-hidden">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <AlarmClock />
          </EmptyMedia>
          <EmptyTitle>{t(($) => $.snooze.view_empty)}</EmptyTitle>
          <EmptyDescription>{t(($) => $.snooze.view_empty_description)}</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }

  // Archived view empty state stays quiet and distinct from Inbox Zero.
  if (tab === "archived") {
    return (
      <Empty className="min-h-0 overflow-hidden">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <Archive />
          </EmptyMedia>
          <EmptyDescription>{t(($) => $.list.archived_empty)}</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }

  // Filtered-empty state: active filters hid other notifications in the Inbox.
  if (isFilteredEmpty) {
    return (
      <Empty className="min-h-0 overflow-hidden">
        <EmptyHeader className="-mt-8 max-w-md">
          <EmptyMedia variant="icon" className="mb-2 size-11 rounded-xl [&_svg:not([class*='size-'])]:size-5">
            <Filter />
          </EmptyMedia>
          <EmptyTitle className="text-title font-semibold text-foreground">
            {t(($) => $.zero.filtered_title)}
          </EmptyTitle>
          <EmptyDescription className="text-label">
            {t(($) => $.zero.filtered_remaining, { count: totalActiveCount })}
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent className="max-w-md flex-row flex-wrap justify-center gap-2">
          <Button size="sm" onClick={onClearFiltersAndContinue}>
            <span>{t(($) => $.zero.clear_and_continue)}</span>
            <span className="tabular-nums opacity-75">{totalActiveCount}</span>
          </Button>
          {lastCleared && canUndoCleared(lastCleared) && (
            <Button size="sm" variant="outline" disabled={undoing} onClick={() => void handleUndoCleared(lastCleared)}>
              <Undo2 />
              {lastCleared.kind === "batch_archived"
                ? t(($) => $.toasts.undo)
                : t(($) => $.zero.undo_item, { label: lastCleared.label })}
              {undoKeycaps}
            </Button>
          )}
        </EmptyContent>
      </Empty>
    );
  }

  // True Inbox Zero.
  const rises = inboxZeroRises || lastCleared !== null;
  const bleedKey = lastCleared ? `rise-${lastCleared.clearedAt}` : inboxZeroRises ? "rise" : "rest";
  const earliestSnooze = activeSnoozed[0] ? new Date(activeSnoozed[0].snoozed_until) : null;

  return (
    <Empty className="relative min-h-0 overflow-hidden">
      <MulticaBleedMark
        key={bleedKey}
        enterDelay={rises ? 0.2 : undefined}
        className="pointer-events-none absolute -right-[14%] -bottom-[26%] w-[min(560px,58%)] text-muted"
      />
      <EmptyHeader
        key={`card-${bleedKey}`}
        className={cn(
          "relative z-10 -mt-8 max-w-md",
          !reduceMotion && (rises ? "animate-inbox-enter-next" : "animate-inbox-enter-fade"),
        )}
      >
        <EmptyMedia
          aria-hidden
          variant="icon"
          className="mb-2 size-11 rounded-xl text-success [&_svg:not([class*='size-'])]:size-5"
        >
          <Check />
        </EmptyMedia>
        <EmptyTitle className="text-title font-semibold text-foreground">
          {t(($) => $.zero.cleared_title)}
        </EmptyTitle>
        {lastCleared && (
          <EmptyDescription className="flex flex-wrap items-center justify-center gap-1.5 text-label">
            <span>{clearedSummary(lastCleared)}</span>
            {canUndoCleared(lastCleared) && (
              <>
                <span aria-hidden className="text-faint-foreground">·</span>
                <button
                  type="button"
                  disabled={undoing}
                  onClick={() => void handleUndoCleared(lastCleared)}
                  className="-mx-1.5 inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-caption font-medium text-muted-foreground outline-none transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50"
                >
                  <Undo2 className="size-3" />
                  {t(($) => $.toasts.undo)}
                  {undoKeycaps}
                </button>
              </>
            )}
          </EmptyDescription>
        )}

        {activeSnoozed.length > 0 && earliestSnooze && (
          <button
            type="button"
            onClick={() => push?.(inboxTabHref(paths, "snoozed"))}
            className="mt-1 inline-flex items-center gap-1.5 rounded-md px-1.5 py-0.5 text-caption text-faint-foreground outline-none transition-colors hover:text-muted-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            <AlarmClock className="size-3.5 shrink-0" />
            <span>
              {t(($) => $.zero.snoozed_summary, {
                count: activeSnoozed.length,
                time: formatSnoozeTime(earliestSnooze, new Date(), locale),
              })}
            </span>
          </button>
        )}
      </EmptyHeader>
    </Empty>
  );
}
