/**
 * Chronological issue timeline backed by FlashList.
 * Normal opens show the header; deep links start at the bottom and highlight a
 * target when its row is rendered. MVCP keeps the viewport stable as asynchronous
 * Markdown, images, and WebSocket patches change row heights.
 *
 * Avoid repeated scrollToEnd calls during content resizing: they can override
 * user scrolling. New replies use the explicit jump-to-new chip instead of
 * automatically following appends. Item separators provide spacing between rows.
 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ActivityIndicator,
  Pressable,
  RefreshControl,
  View,
  type NativeScrollEvent,
  type NativeSyntheticEvent,
  type ViewToken,
} from "react-native";
import { FlashList, type FlashListRef } from "@shopify/flash-list";
import { Ionicons } from "@expo/vector-icons";
import { useQuery } from "@tanstack/react-query";
import type { Issue, TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import {
  indexSquadHandoffs,
  isProtectedRunStatus,
  partitionThreadHandoffRows,
  partitionTopLevelHandoffs,
  resolveHandoffDisplayUnits,
  type HandoffFoldSummary,
  type HandoffTaskRef,
} from "@multica/core/issues/agent-handoff-fold";
import { normalizeDelegatedFailureTimeline } from "@multica/core/issues/delegated-failure";
import { Text } from "@/components/ui/text";
import { IssueHeaderCard } from "./issue-header-card";
import { IssueDescription } from "./issue-description";
import { IssueReactionRow } from "./issue-reaction-row";
import { ActivityRow } from "./activity-row";
import {
  CommentCard,
  MobileTopLevelHandoffCollapseBar,
  MobileTopLevelHandoffFoldBar,
} from "./comment-card";
import { rowKey } from "@/lib/row-keys";
import { useScrollToSent } from "@/lib/use-scroll-to-sent";
import { useLastViewedStore } from "@/data/stores/last-viewed-store";
import {
  selectMobileExpandedHandoffs,
  useMobileHandoffExpandStore,
} from "@/data/stores/handoff-expand-store";
import { coalesceTimeline } from "@/lib/timeline-coalesce";
import { buildTimelineRows, type TimelineRow } from "@/lib/timeline-thread";
import { ImageSequenceProvider } from "@/lib/markdown/image-sequence";
import { issueAttachmentsOptions, issueTasksOptions } from "@/data/queries/issues";
import { useWorkspaceStore } from "@/data/workspace-store";
import type { ImageSequenceBlock } from "@multica/core/attachments/image-sequence";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { TABULAR_NUMS } from "@/lib/typography";
import { useT } from "@/lib/i18n";
import { useCommentSelectStore } from "@/data/comment-select-store";
import { resolveTimelineHighlight } from "@/lib/inbox-display";

interface Props {
  issue: Issue;
  entries: TimelineEntry[] | undefined;
  timelineLoading: boolean;
  refreshing: boolean;
  onRefresh: () => void;
  /** Inbox deep-link target. Root comment id OR reply id — replies live
   *  inline inside their parent's CommentCard, so a reply target scrolls
   *  to the parent's row and the card highlights the matching child. */
  highlightCommentId?: string;
  /** Per-tap nonce. Re-tapping the same inbox row produces the same
   *  `highlightCommentId` but a fresh nonce, which re-triggers the
   *  scroll-and-flash effect (without this, identical props short-circuit). */
  highlightNonce?: string;
}

/** How long the flash stays "claimed" before we let a new highlight take
 *  over. The fade-out itself is driven by the Reanimated sequence inside
 *  CommentCard; this is just the upstream gate. 5s gives the user time
 *  to land at the bottom, realise the target is an older comment, and
 *  scroll up to it — the overlay still fires when the row mounts. */
const HIGHLIGHT_HOLD_MS = 5000;

/** Pixel slack at the bottom edge — inside this band we treat the user as
 *  "already at bottom" so the new-comment chip doesn't fire for entries
 *  the user is already about to see. */
const AT_BOTTOM_SLACK_PX = 80;

/** Sentinel id for the "New since last view" divider row injected into the
 *  FlatList data. Picked because it can never collide with a real comment
 *  / activity uuid. */
const DIVIDER_ID = "__divider__";

type MobileTimelineListItem =
  | { kind: "row"; id: string; row: TimelineRow }
  | { kind: "divider"; id: string }
  | {
      kind: "handoff-fold-bar";
      id: string;
      commentIds: string[];
      summary: HandoffFoldSummary;
    }
  | {
      kind: "handoff-collapse-bar";
      id: string;
      commentIds: string[];
      summary: HandoffFoldSummary;
    };

export function TimelineList({
  issue,
  entries,
  timelineLoading,
  refreshing,
  onRefresh,
  highlightCommentId,
  highlightNonce,
}: Props) {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  // Top-level selection subscription gates the outer "tap-outside-to-dismiss"
  // Pressable below. When null, the Pressable stays disabled and every tap
  // passes through to comment cards / chip rows / reactions normally.
  const selectingId = useCommentSelectStore((s) => s.selectingId);

  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { data: issueAttachments } = useQuery(
    issueAttachmentsOptions(wsId, issue.id),
  );
  const { data: issueTasks = [] } = useQuery(issueTasksOptions(wsId, issue.id));

  // Server already returns ASC oldest-first. Pipeline:
  //   1. coalesceTimeline → merge consecutive identical activities & hide
  //      wakeup_triggered rows only once their checked-in run completed quietly
  //   2. buildTimelineRows → reorder so replies sit adjacent to their parent
  //      and tag each reply with `replyTo` for the card to render the
  //      "↪ Replying to" header + thread-line border. This is the mobile
  //      flat-list interpretation of web's recursive reply tree.
  const data = useMemo<TimelineRow[]>(() => {
    if (!entries) return [];
    const { entries: normalized } = normalizeDelegatedFailureTimeline(entries);
    return buildTimelineRows(coalesceTimeline(normalized, issueTasks));
  }, [entries, issueTasks]);
  const handoffsByComment = useMemo(
    () => indexSquadHandoffs(entries ?? []),
    [entries],
  );

  // Every image on this screen, in render order: the description first, then
  // each comment row with its replies (MUL-5752). Tapping any of them opens
  // the lightbox at its real position so a swipe walks to the next.
  //
  // The description's attachments come from the same query IssueDescription
  // uses — TanStack Query dedupes it, so this adds no request.
  const handoffTasks = useMemo<readonly HandoffTaskRef[]>(
    () =>
      issueTasks.map((task) => ({
        id: task.id,
        agent_id: task.agent_id,
        status: task.status,
        created_at: task.created_at,
        trigger_comment_id: task.trigger_comment_id ?? null,
        coalesced_comment_ids: task.coalesced_comment_ids ?? null,
        delivered_comment_ids: task.delivered_comment_ids ?? null,
      })),
    [issueTasks],
  );
  const autoFoldAgentHandoffs = useMobileHandoffExpandStore((s) => s.autoFoldAgentHandoffs);
  const hydrateHandoffPref = useMobileHandoffExpandStore((s) => s.hydratePreference);
  const expandedHandoffs = useMobileHandoffExpandStore(selectMobileExpandedHandoffs(issue.id));
  const setHandoffsExpanded = useMobileHandoffExpandStore((s) => s.setExpanded);
  const expandAllHandoffs = useMobileHandoffExpandStore((s) => s.expandAll);
  const collapseAllHandoffs = useMobileHandoffExpandStore((s) => s.collapseAll);

  useEffect(() => {
    hydrateHandoffPref();
  }, [hydrateHandoffPref]);

  const taskById = useMemo(() => {
    const map = new Map<string, HandoffTaskRef>();
    for (const task of handoffTasks) map.set(task.id, task);
    return map;
  }, [handoffTasks]);

  const protectedRunCommentIds = useMemo(() => {
    const set = new Set<string>();
    for (const task of handoffTasks) {
      if (!isProtectedRunStatus(task.status)) continue;
      if (task.trigger_comment_id) set.add(task.trigger_comment_id);
      if (task.delivered_comment_ids) {
        for (const cid of task.delivered_comment_ids) set.add(cid);
      }
    }
    return set;
  }, [handoffTasks]);

  const topLevelPartitioned = useMemo(
    () =>
      partitionTopLevelHandoffs(
        data,
        (row) => {
          if (row.entry.type !== "comment") return { isDiscussion: false };
          const liveReplyCount = row.replies.filter((r) => !isDeletedComment(r)).length;
          const ownTask = row.entry.source_task_id ? taskById.get(row.entry.source_task_id) : undefined;
          const hasProtectedRuns =
            protectedRunCommentIds.has(row.entry.id) ||
            (ownTask ? isProtectedRunStatus(ownTask.status) : false);
          return {
            isDiscussion: true,
            entry: row.entry,
            liveReplyCount,
            hasProtectedRuns,
            task: ownTask,
          };
        },
        {
          enabled: autoFoldAgentHandoffs,
          handoffsByComment,
          tasks: handoffTasks,
        },
      ),
    [data, autoFoldAgentHandoffs, handoffsByComment, handoffTasks, taskById, protectedRunCommentIds],
  );

  const handoffPartitions = useMemo(() => {
    const allFoldableIds: string[] = [];
    const groupIdsByCommentId = new Map<string, string[]>();
    const unresolvedThreadUnits: ReturnType<typeof partitionThreadHandoffRows<TimelineEntry>>[] = [];
    if (!autoFoldAgentHandoffs) {
      return { allFoldableIds, groupIdsByCommentId, unresolvedThreadUnits };
    }

    for (const unit of topLevelPartitioned) {
      if (unit.kind !== "handoff-fold") continue;
      for (const cid of unit.commentIds) {
        allFoldableIds.push(cid);
        groupIdsByCommentId.set(cid, unit.commentIds);
      }
    }

    for (const row of data) {
      if (row.entry.type !== "comment") continue;
      const visibleReplies = row.replies.filter((r) => !isDeletedComment(r));
      if (visibleReplies.length === 0) continue;
      const units = partitionThreadHandoffRows(
        visibleReplies,
        (reply) => ({
          entry: reply,
          task: reply.source_task_id ? taskById.get(reply.source_task_id) : undefined,
        }),
        { enabled: true, handoffsByComment, tasks: handoffTasks },
      );
      if (!row.entry.resolved_at) {
        unresolvedThreadUnits.push(units);
      }
      for (const unit of units) {
        if (unit.kind !== "handoff-fold") continue;
        for (const cid of unit.commentIds) {
          if (!row.entry.resolved_at) {
            allFoldableIds.push(cid);
          }
          groupIdsByCommentId.set(cid, unit.commentIds);
        }
      }
    }

    return { allFoldableIds, groupIdsByCommentId, unresolvedThreadUnits };
  }, [
    autoFoldAgentHandoffs,
    topLevelPartitioned,
    handoffsByComment,
    data,
    taskById,
    handoffTasks,
  ]);

  const handoffSummary = useMemo(() => {
    let foldedNowCount = 0;
    if (autoFoldAgentHandoffs) {
      const topResolved = resolveHandoffDisplayUnits(topLevelPartitioned, expandedHandoffs, handoffsByComment);
      for (const unit of topResolved) {
        if (unit.kind === "handoff-folded") foldedNowCount += unit.commentIds.length;
      }
      for (const units of handoffPartitions.unresolvedThreadUnits) {
        const resolved = resolveHandoffDisplayUnits(units, expandedHandoffs, handoffsByComment);
        for (const unit of resolved) {
          if (unit.kind === "handoff-folded") foldedNowCount += unit.commentIds.length;
        }
      }
    }
    return {
      allFoldableIds: handoffPartitions.allFoldableIds,
      groupIdsByCommentId: handoffPartitions.groupIdsByCommentId,
      foldedNowCount,
    };
  }, [
    autoFoldAgentHandoffs,
    topLevelPartitioned,
    handoffPartitions,
    expandedHandoffs,
    handoffsByComment,
  ]);
  const imageBlocks = useMemo<ImageSequenceBlock[]>(() => {
    const blocks: ImageSequenceBlock[] = [
      { content: issue.description, attachments: issueAttachments },
    ];
    for (const row of data) {
      if (row.entry.type !== "comment") continue;
      blocks.push({
        content: row.entry.content,
        attachments: row.entry.attachments,
      });
      for (const reply of row.replies) {
        blocks.push({ content: reply.content, attachments: reply.attachments });
      }
    }
    return blocks;
  }, [issue.description, issueAttachments, data]);

  const listRef = useRef<FlashListRef<MobileTimelineListItem>>(null);
  // Gates single-shot per (commentId, nonce) tuple. Re-tap from inbox
  // bumps the nonce → ref no longer matches → effect re-fires.
  const lastStampRef = useRef<string | null>(null);
  const [highlight, setHighlight] = useState<{ id: string; stamp: string } | null>(null);
  const highlightedId = highlight?.id ?? null;

  // ── "New since last view" divider ─────────────────────────────────────
  // Snapshot the last-viewed timestamp ONCE on mount. Subsequent WS
  // appends shouldn't shift the divider — the user wants a stable
  // "where I was when I came back" boundary. The store update happens on
  // unmount, gated on the user having actually scrolled past the divider.
  const [lastViewedSnapshot] = useState(
    () => useLastViewedStore.getState().getLastViewed(issue.id) ?? null,
  );
  const dividerAnchorId = useMemo(() => {
    const snapshot = lastViewedSnapshot;
    if (!snapshot) return null;
    // First entry strictly newer than the snapshot anchors the divider;
    // divider draws ABOVE this row. If everything is older, no divider.
    const found = data.find((r) => r.entry.created_at > snapshot);
    return found ? found.entry.id : null;
  }, [data, lastViewedSnapshot]);
  const dividerScrolledPastRef = useRef(false);

  // A cached timeline can open without the target and gain it on refresh,
  // possibly as a reply that leaves the row count unchanged, so the
  // highlight is consumed only once its row exists.
  const highlightTarget = useMemo(
    () =>
      highlightCommentId && entries
        ? resolveTimelineHighlight(entries, highlightCommentId)
        : null,
    [entries, highlightCommentId],
  );

  useEffect(() => {
    if (!highlightCommentId || !highlightTarget) return;
    const stamp = `${highlightCommentId}:${highlightNonce ?? ""}`;
    if (lastStampRef.current === stamp) return;
    lastStampRef.current = stamp;
    const groupIds = handoffPartitions.groupIdsByCommentId.get(highlightTarget);
    if (groupIds) {
      setHandoffsExpanded(issue.id, groupIds, true);
    }
    setHighlight({ id: highlightTarget, stamp });
  }, [highlightCommentId, highlightNonce, highlightTarget, handoffPartitions.groupIdsByCommentId, issue.id, setHandoffsExpanded]);

  useEffect(() => {
    if (!highlight) return;
    const fade = setTimeout(() => setHighlight(null), HIGHLIGHT_HOLD_MS);
    return () => clearTimeout(fade);
  }, [highlight]);

  // ── New-comment-while-reading chip ────────────────────────────────────
  // After landing, if WS appends new entries while the user is NOT at the
  // bottom, surface a floating "↓ N new" chip instead of silently shifting
  // content below the viewport. Tapping the chip scrolls to bottom and
  // clears the counter; reaching the bottom by hand also clears it.
  const [newCount, setNewCount] = useState(0);
  const isAtBottomRef = useRef(true);
  const lastDataLenRef = useRef(0);
  useEffect(() => {
    const grew = data.length > lastDataLenRef.current;
    const diff = data.length - lastDataLenRef.current;
    lastDataLenRef.current = data.length;
    if (!grew) return;
    // `isAtBottomRef` defaults to `true` so the initial 0→N load is treated
    // as "user is already at the bottom" and the chip stays silent until a
    // later WS append arrives while the user is scrolled up.
    if (isAtBottomRef.current) return;
    setNewCount((prev) => prev + diff);
  }, [data.length]);

  const handleScroll = useCallback(
    (e: NativeSyntheticEvent<NativeScrollEvent>) => {
      const { contentOffset, contentSize, layoutMeasurement } = e.nativeEvent;
      const distFromBottom =
        contentSize.height - (contentOffset.y + layoutMeasurement.height);
      const wasAtBottom = isAtBottomRef.current;
      isAtBottomRef.current = distFromBottom < AT_BOTTOM_SLACK_PX;
      // Reaching the bottom clears the unread-new chip — same iMessage /
      // chat-app semantic: "I've caught up".
      if (!wasAtBottom && isAtBottomRef.current && newCount > 0) {
        setNewCount(0);
      }
    },
    [newCount],
  );

  const onJumpToNew = useCallback(() => {
    listRef.current?.scrollToEnd({ animated: true });
    setNewCount(0);
  }, []);

  const listItems = useMemo<MobileTimelineListItem[]>(() => {
    const resolvedTop = resolveHandoffDisplayUnits(
      topLevelPartitioned,
      expandedHandoffs,
      handoffsByComment,
    );
    const items: MobileTimelineListItem[] = [];
    let dividerInserted = false;
    const maybeInsertDivider = (entryId: string) => {
      if (!dividerAnchorId || dividerInserted) return;
      if (entryId === dividerAnchorId && items.length > 0) {
        items.push({ kind: "divider", id: DIVIDER_ID });
        dividerInserted = true;
      }
    };
    for (const unit of resolvedTop) {
      if (unit.kind === "row") {
        maybeInsertDivider(unit.row.entry.id);
        items.push({ kind: "row", id: unit.row.entry.id, row: unit.row });
        continue;
      }
      if (unit.kind === "handoff-folded") {
        if (dividerAnchorId && !dividerInserted && unit.commentIds.includes(dividerAnchorId) && items.length > 0) {
          items.push({ kind: "divider", id: DIVIDER_ID });
          dividerInserted = true;
        }
        items.push({
          kind: "handoff-fold-bar",
          id: unit.id,
          commentIds: unit.commentIds,
          summary: unit.summary,
        });
        continue;
      }
      items.push({
        kind: "handoff-collapse-bar",
        id: unit.id,
        commentIds: unit.commentIds,
        summary: unit.summary,
      });
      for (const row of unit.rows) {
        maybeInsertDivider(row.entry.id);
        items.push({ kind: "row", id: row.entry.id, row });
      }
    }
    return items;
  }, [topLevelPartitioned, expandedHandoffs, handoffsByComment, dividerAnchorId]);

  const sentRows = useMemo(
    () =>
      timelineLoading
        ? null
        : listItems.map((item) =>
            item.kind === "row"
              ? [item.id, ...item.row.replies.map((reply) => reply.id)]
              : [item.id],
          ),
    [listItems, timelineLoading],
  );
  const onSent = useCallback(() => {
    isAtBottomRef.current = true;
    setNewCount(0);
  }, []);
  const { follow, release } = useScrollToSent(listRef, sentRows, onSent);

  const viewabilityConfig = useMemo(
    () => ({ itemVisiblePercentThreshold: 1 }),
    [],
  );
  const handleViewableItemsChanged = useCallback(
    ({ viewableItems }: { viewableItems: ViewToken[] }) => {
      if (!dividerAnchorId) return;
      if (dividerScrolledPastRef.current) return;
      const dividerIdx = listItems.findIndex(
        (item) => item.kind === "divider",
      );
      if (dividerIdx < 0) return;
      const minVisibleIdx = viewableItems.reduce(
        (acc, v) => (v.index != null && v.index < acc ? v.index : acc),
        Number.POSITIVE_INFINITY,
      );
      if (minVisibleIdx > dividerIdx) {
        dividerScrolledPastRef.current = true;
      }
    },
    [dividerAnchorId, listItems],
  );
  // FlashList v2 captures `viewabilityConfigCallbackPairs` at mount —
  // "Changing viewabilityConfig on the fly is not supported." So we wrap
  // the handler in a stable ref-backed forwarder and pass a frozen pairs
  // array. The inner closure still updates with deps (dividerAnchorId,
  // dataWithDivider), but the prop identity FlashList sees is stable.
  const handlerRef = useRef(handleViewableItemsChanged);
  useEffect(() => {
    handlerRef.current = handleViewableItemsChanged;
  }, [handleViewableItemsChanged]);
  const stableViewabilityHandler = useCallback(
    (info: { viewableItems: ViewToken[] }) => handlerRef.current(info),
    [],
  );
  const [viewabilityCallbackPairs] = useState(() => [
    {
      viewabilityConfig,
      onViewableItemsChanged: stableViewabilityHandler,
    },
  ]);

  // On unmount, mark the issue's timeline as "viewed up to now" if the
  // user has either (a) scrolled past the divider or (b) had no divider
  // because everything was already older than their previous visit.
  // Otherwise leave the snapshot alone so a next visit preserves the
  // "where I was" line.
  const markViewed = useLastViewedStore((s) => s.markViewed);
  useEffect(() => {
    const issueId = issue.id;
    return () => {
      if (!dividerAnchorId || dividerScrolledPastRef.current) {
        markViewed(issueId);
      }
    };
    // We intentionally bind the cleanup to the issueId-snapshot only —
    // re-running on `dividerAnchorId` changes would lose the original
    // anchor's "scrolled past" state if WS extended the timeline mid-read.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [issue.id]);

  const ListHeader = (
    <View>
      <IssueHeaderCard issue={issue} />
      <IssueDescription issueId={issue.id} description={issue.description} />
      <IssueReactionRow issue={issue} />
      <View className="px-4 pt-4 pb-2 border-t border-border flex-row items-center justify-between gap-2">
        <Text
          className="text-xs uppercase tracking-wider text-muted-foreground font-medium shrink-0"
          numberOfLines={1}
        >
          {t("detail.activity")}
        </Text>
        {autoFoldAgentHandoffs && handoffSummary.allFoldableIds.length > 0 ? (
          <Pressable
            onPress={() => {
              if (handoffSummary.foldedNowCount === 0) {
                collapseAllHandoffs(issue.id);
              } else {
                expandAllHandoffs(issue.id, handoffSummary.allFoldableIds);
              }
            }}
            accessibilityRole="button"
            className="flex-row items-center gap-1 rounded-md px-2 py-1 active:bg-secondary shrink min-w-0"
          >
            <Ionicons
              name={handoffSummary.foldedNowCount === 0 ? "eye-off-outline" : "eye-outline"}
              size={13}
              color={THEME[colorScheme].mutedForeground}
            />
            <Text
              className="text-xs text-muted-foreground shrink"
              numberOfLines={1}
              style={TABULAR_NUMS}
            >
              {handoffSummary.foldedNowCount === 0
                ? t("handoff_fold.hide_all")
                : handoffSummary.foldedNowCount < handoffSummary.allFoldableIds.length
                  ? t("handoff_fold.show_remaining", { count: handoffSummary.foldedNowCount })
                  : t("handoff_fold.show_all", { count: handoffSummary.foldedNowCount })}
            </Text>
          </Pressable>
        ) : null}
      </View>
      {timelineLoading && (!entries || entries.length === 0) ? (
        <View className="py-6 items-center">
          <ActivityIndicator />
        </View>
      ) : null}
    </View>
  );

  // When a fresh inbox deep-link arrives AND timeline data has loaded, force
  // a FlashList remount so `getInitialScrollIndex()` re-runs with
  // `startRenderingFromBottom: true` and lands on the last data item. If we
  // mounted before data arrived, FlashList's one-shot initial-scroll
  // (useRecyclerViewController.applyInitialScrollIndex, gated on
  // `initialScrollCompletedRef`) would have already declared completion at
  // length 0 and never re-fire. Switching the key when data goes empty →
  // non-empty under a live highlight is the cheapest way to re-arm it.
  const hasData = listItems.length > 0;
  const flashListKey =
    highlightCommentId && hasData
      ? `hl-${highlightNonce ?? "0"}`
      : "list";

  return (
    <ImageSequenceProvider blocks={imageBlocks}>
    <View className="flex-1">
      {/* Outer Pressable owns the "tap anywhere outside the selected
          comment to exit text-selection mode" gesture. Disabled when
          no comment is selected → layout-only wrapper, every tap passes
          through to cells / chips / reactions. Active state captures any
          tap that didn't fire an inner Pressable — selecting CommentBody
          renders without its own Pressable wrapper (see comment-card.tsx
          `if (isSelecting) return body;`), so taps on the selected
          comment dismiss too, matching iOS Notes / iMessage. Scroll
          gestures are unaffected. */}
      <Pressable
        onPress={
          selectingId
            ? () => useCommentSelectStore.getState().clear()
            : undefined
        }
        disabled={!selectingId}
        style={{ flex: 1 }}
      >
      <FlashList
        key={flashListKey}
        ref={listRef}
        data={listItems}
        keyExtractor={(item) => rowKey(item.id)}
        ListHeaderComponent={ListHeader}
        // Drag-to-dismiss keyboard — when the user scrolls the timeline
        // while the composer keyboard is up, the keyboard slides down
        // interactively (iMessage / WhatsApp / Slack idiom). Pairs with the
        // composer's `onBlur` → auto-collapse to pill: scroll dismisses
        // keyboard → TextInput blurs → composer collapses if empty.
        keyboardDismissMode="on-drag"
        // Tap-on-row inside the list (long-press a comment, tap a
        // reaction) should still register even when the keyboard is up.
        keyboardShouldPersistTaps="handled"
        // FlashList v2 MVCP. `startRenderingFromBottom` only applies when a
        // deep-link is active — a normal issue-open lands at the top so the
        // user sees the header (title, description, status) first. After
        // initial paint the (always-on) MVCP keeps visible content stable
        // when upper rows resize via async markdown / WS events; we do NOT
        // set `autoscrollToBottomThreshold` because timeline uses an
        // explicit "↓ N new" chip instead of silently following appends.
        maintainVisibleContentPosition={{
          startRenderingFromBottom: !!highlightCommentId,
        }}
        // "Activity" is a section heading, not a sibling row — it should
        // hug the first entry the way iOS Settings / Linear sections do.
        // 4 px is just enough breathing room without making the heading
        // float above the list. (12 px = row-to-row gap, wrong here.)
        ListHeaderComponentStyle={{ marginBottom: 4 }}
        ItemSeparatorComponent={RowSeparator}
        renderItem={({ item }) => {
          if (item.kind === "divider") {
            return <UnreadDivider />;
          }
          if (item.kind === "handoff-fold-bar") {
            return (
              <MobileTopLevelHandoffFoldBar
                summary={item.summary}
                onExpand={() => setHandoffsExpanded(issue.id, item.commentIds, true)}
              />
            );
          }
          if (item.kind === "handoff-collapse-bar") {
            return (
              <MobileTopLevelHandoffCollapseBar
                summary={item.summary}
                onCollapse={() => setHandoffsExpanded(issue.id, item.commentIds, false)}
              />
            );
          }
          return item.row.entry.type === "comment" ? (
            <CommentCard
              entry={item.row.entry}
              replies={item.row.replies}
              issueId={issue.id}
              issueIdentifier={issue.identifier}
              highlightedCommentId={highlightedId}
              handoffsByComment={handoffsByComment}
              tasks={handoffTasks}
            />
          ) : (
            <ActivityRow entry={item.row.entry} />
          );
        }}
        onScroll={handleScroll}
        // Any user-initiated scroll exits comment text-selection mode —
        // matches iMessage's behavior where scrolling implicitly commits /
        // dismisses the selection caret. Hooks both drag-start and the
        // momentum kick after a flick so a fast scroll can't escape.
        onScrollBeginDrag={() => {
          release();
          useCommentSelectStore.getState().clear();
        }}
        onContentSizeChange={follow}
        onLayout={follow}
        onMomentumScrollBegin={() =>
          useCommentSelectStore.getState().clear()
        }
        viewabilityConfigCallbackPairs={viewabilityCallbackPairs}
        refreshControl={
          <RefreshControl refreshing={refreshing} onRefresh={onRefresh} />
        }
        contentContainerStyle={{ paddingBottom: 16 }}
      />
      </Pressable>
      {newCount > 0 ? (
        <NewCommentChip count={newCount} onPress={onJumpToNew} />
      ) : null}
    </View>
    </ImageSequenceProvider>
  );
}

/**
 * 12 px vertical gap between every timeline row. FlashList ignores
 * `gap-*` on `contentContainer`, so the spacing is supplied via this
 * separator component — same pattern as chat-message-list.tsx.
 */
function RowSeparator() {
  return <View style={{ height: 12 }} />;
}

/**
 * Horizontal rule + "New" pill spanning the row width. Drawn between the
 * last entry the user had seen on their previous visit and the first one
 * they haven't. Mirrors Slack / iMessage / Things' "unread divider"
 * idiom — a passive visual mark, not interactive (no tap-to-dismiss; it
 * disappears the next time the user scrolls past and unmounts the screen).
 */
function UnreadDivider() {
  const { t } = useT("issues");
  return (
    <View className="flex-row items-center gap-2 px-4">
      <View className="flex-1 h-px bg-destructive/40" />
      <Text
        className="text-[10px] uppercase tracking-wider font-medium text-destructive shrink-0"
        numberOfLines={1}
      >
        {t("new_badge")}
      </Text>
      <View className="flex-1 h-px bg-destructive/40" />
    </View>
  );
}

/**
 * Floating "↓ N new" chip pinned above the composer area. Surfaces WS
 * arrivals the user can't currently see because they're scrolled up.
 * Tap → smooth scrollToEnd + reset counter. Reaching the bottom by hand
 * also clears it (see handleScroll above).
 *
 * Positioned absolute bottom-center inside the parent <View flex-1> wrap;
 * doesn't overlap content because the timeline's `contentContainer`
 * already has its own bottom padding for breathing room above the
 * composer hand-off.
 */
function NewCommentChip({
  count,
  onPress,
}: {
  count: number;
  onPress: () => void;
}) {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  const fg = THEME[colorScheme].primaryForeground;
  return (
    <Pressable
      onPress={onPress}
      className="absolute bottom-3 self-center max-w-[90%] px-3.5 py-1.5 rounded-full bg-primary active:opacity-80 flex-row items-center gap-1.5"
      accessibilityRole="button"
      accessibilityLabel={t("jump_a11y", { count })}
      style={{
        // shadow comes from system, not Tailwind — keeps the chip readable
        // against either light or dark timeline content beneath.
        shadowColor: "#000",
        shadowOffset: { width: 0, height: 2 },
        shadowOpacity: 0.18,
        shadowRadius: 6,
        elevation: 4,
      }}
    >
      <Ionicons name="arrow-down" size={14} color={fg} />
      <Text
        className="text-xs font-semibold text-primary-foreground shrink"
        numberOfLines={1}
        style={TABULAR_NUMS}
      >
        {t("jump_new", { count })}
      </Text>
    </Pressable>
  );
}
