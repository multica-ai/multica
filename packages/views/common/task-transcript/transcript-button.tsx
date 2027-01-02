"use client";

import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { Loader2, ScrollText } from "@multica/ui/icons";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { cn } from "@multica/ui/lib/utils";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { api } from "@multica/core/api";
import {
  TASK_MESSAGES_SETTLE_MS,
  chatKeys,
  isTaskMessageTaskId,
  taskMessagesOptions,
  taskMessagesPageOptions,
} from "@multica/core/chat/queries";
import { ISSUE_REALTIME_FALLBACK_POLL_MS } from "@multica/core/issues/queries";
import {
  useOptionalWS,
  useTaskMessageSubscription,
  type WSStatus,
} from "@multica/core/realtime";
import type { AgentTask } from "@multica/core/types/agent";
import type { TaskMessagePayload } from "@multica/core/types/events";
import { AgentTranscriptDialog } from "./agent-transcript-dialog";
import { buildTimeline, type TimelineItem } from "./build-timeline";

interface TranscriptButtonProps {
  task: AgentTask;
  agentName: string;
  /**
   * Pre-loaded timeline. When provided the button skips the fetch and opens
   * the dialog immediately — used by surfaces that already own an accumulating
   * timeline. Omit for terminal tasks; the button fetches the newest page via
   * `api.listTaskMessagesPage` and loads older pages on demand. Omit for live
   * tasks too: the button then subscribes to the shared task-messages cache
   * so the dialog keeps growing as new events arrive.
   */
  items?: TimelineItem[];
  isLive?: boolean;
  className?: string;
  title?: string;
  renderButton?: boolean;
  open?: boolean;
  /**
   * `fromKeyboard` reports how the open was requested, so a parent that hosts
   * the dialog on another instance can hand it back as `finalFocus`.
   */
  onOpenChange?: (open: boolean, fromKeyboard?: boolean) => void;
  /**
   * Whether focus returns to the trigger on close. Only a dialog-owning
   * instance needs this: one that renders the dialog for a trigger living
   * somewhere else never sees the click that would tell it.
   */
  finalFocus?: boolean;
  /** Host a terminal transcript outside a row that may be virtualized away. */
  onOpenTranscript?: (items: TimelineItem[], fromKeyboard: boolean) => void;
  /**
   * Optional content rendered above the transcript event list. Used to
   * surface autopilot webhook payloads inline with the run history.
   */
  headerSlot?: React.ReactNode;
}

/**
 * Compact icon-button that opens the full transcript dialog. Used on any
 * surface that lists agent tasks (issue activity card, agent detail
 * activity tab). Owns its own dialog state and lazy-load — the parent
 * just drops it in.
 *
 * Three data modes:
 *  - Provided items: parent owns the timeline, we just render it.
 *  - Live cache: `isLive` with no provided items and a persisted task id —
 *    subscribe to the shared `["task-messages", taskId]` cache (seeded by the
 *    WS `task:message` stream) so the open dialog keeps growing in real time,
 *    and force a seq-merged backfill on open to heal any WS reconnect gap.
 *  - Lazy: terminal tasks fetch the newest transcript page on first click
 *    and request older pages through the cursor.
 */
export function TranscriptButton({
  task,
  agentName,
  items: providedItems,
  isLive = false,
  className,
  title = "View transcript",
  renderButton = true,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  finalFocus,
  onOpenTranscript,
  headerSlot,
}: TranscriptButtonProps) {
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);
  // A click carrying no detail count came from Enter/Space. Only that reader
  // gets focus handed back when the dialog closes: after a pointer open it
  // would return a focus ring and this button's tooltip on Esc.
  const [fromKeyboard, setFromKeyboard] = useState(false);
  // A dialog-owning parent knows better than this instance's own clicks —
  // when the trigger lives elsewhere, those never happen.
  const returnFocus = finalFocus ?? fromKeyboard;
  const [loading, setLoading] = useState(false);
  const [loadedItems, setLoadedItems] = useState<TimelineItem[] | null>(null);
  const queryClient = useQueryClient();
  const open = controlledOpen ?? uncontrolledOpen;
  const setOpen = controlledOnOpenChange ?? setUncontrolledOpen;

  // Live cache mode: the running task feeds the shared task-messages cache, so
  // we render straight off that cache instead of a one-shot local snapshot.
  const liveCacheMode =
    isLive && providedItems === undefined && isTaskMessageTaskId(task.id);

  // Terminal own-dialog mode loads the newest transcript page first and asks
  // for older pages on demand. The hosted `onOpenTranscript` path keeps its
  // one-shot snapshot contract; it is used by the activity tab's list host.
  const terminalPageMode =
    providedItems === undefined &&
    !liveCacheMode &&
    !onOpenTranscript &&
    isTaskMessageTaskId(task.id);
  // An ended run can still receive its final messages for about two minutes;
  // mirror `useTaskMessages` so reopening the dialog in that window refetches
  // instead of serving a cached transcript without its tail.
  const settledAt = Date.parse(task.completed_at ?? "") + TASK_MESSAGES_SETTLE_MS;
  const pageQuery = useInfiniteQuery({
    ...taskMessagesPageOptions(task.id),
    enabled: open && terminalPageMode,
    staleTime: ({ state }) => (state.dataUpdatedAt >= settledAt ? Infinity : 0),
    refetchOnMount: true,
    refetchOnWindowFocus: true,
  });
  const {
    hasNextPage: hasOlderPages,
    isFetchingNextPage: isFetchingOlderPages,
    isFetchNextPageError: olderPagesFailed,
    fetchNextPage,
  } = pageQuery;
  const pageMessages = useMemo(() => {
    const pages = pageQuery.data?.pages ?? [];
    return [...pages].reverse().flatMap((page) => page.messages);
  }, [pageQuery.data]);
  const pageItems = useMemo(() => buildTimeline(pageMessages), [pageMessages]);
  const transcriptComplete =
    !terminalPageMode || (Boolean(pageQuery.data) && !hasOlderPages);

  // Show the newest page immediately, then load the remaining older pages in
  // the background so step counts, stats, search and Copy all cover the whole
  // run. A failed page stops the loop and leaves the retry button visible.
  useEffect(() => {
    if (!open || !terminalPageMode) return;
    if (!hasOlderPages || isFetchingOlderPages || olderPagesFailed) return;
    void fetchNextPage();
  }, [open, terminalPageMode, hasOlderPages, isFetchingOlderPages, olderPagesFailed, fetchNextPage]);

  // Latch the live path for the duration of an open session. The parent flips
  // `isLive` to false the moment the task finishes; without the latch the
  // dialog would drop to empty `loadedItems` mid-view. Staying on the cache
  // path keeps every delivered seq on screen and lets the dialog take a final
  // authoritative backfill on the running→terminal transition.
  const [liveSession, setLiveSession] = useState(false);
  useEffect(() => {
    if (!open) {
      setLiveSession(false);
      return;
    }
    if (liveCacheMode) {
      setLiveSession(true);
    }
  }, [liveCacheMode, open]);

  // Live mode renders from the cache; terminal page mode from the paginated
  // query; lazy/provided modes from local state.
  const items = providedItems ?? (terminalPageMode ? pageItems : loadedItems ?? []);
  const buttonLoading = loading || (terminalPageMode && open && pageQuery.isLoading);

  const handleClick = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault();
      e.stopPropagation();
      const keyboard = e.detail === 0;
      setFromKeyboard(keyboard);
      if (liveCacheMode) {
        setLiveSession(true);
        setOpen(true, keyboard);
        return;
      }
      if (terminalPageMode) {
        setOpen(true, keyboard);
        return;
      }
      const openTerminal = (timeline: TimelineItem[]) => {
        if (onOpenTranscript) onOpenTranscript(timeline, keyboard);
        else setOpen(true, keyboard);
      };
      if (providedItems !== undefined || loadedItems !== null) {
        openTerminal(providedItems ?? loadedItems ?? []);
        return;
      }
      setLoading(true);
      api
        .listTaskMessages(task.id)
        .then((msgs) => {
          const timeline = buildTimeline(msgs);
          setLoadedItems(timeline);
          openTerminal(timeline);
        })
        .catch((err) => {
          console.error(err);
          setLoadedItems([]);
          openTerminal([]);
        })
        .finally(() => setLoading(false));
    },
    [liveCacheMode, terminalPageMode, providedItems, loadedItems, setOpen, task.id, onOpenTranscript],
  );

  useEffect(() => {
    if (!open) return;

    const handleGlobalNavigate = () => {
      setOpen(false);
    };

    window.addEventListener("multica:navigate", handleGlobalNavigate);
    return () => {
      window.removeEventListener("multica:navigate", handleGlobalNavigate);
    };
  }, [open, setOpen]);

  return (
    <>
      {renderButton ? (
        <Tooltip>
          <TooltipTrigger
            render={<button type="button" />}
            onClick={handleClick}
            disabled={buttonLoading}
            aria-label={title}
            className={cn(
              "flex items-center justify-center rounded-xs p-1 text-muted-foreground hover:text-foreground hover:bg-accent/50 transition-colors disabled:opacity-50",
              className,
            )}
          >
            {buttonLoading ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
            ) : (
              <ScrollText className="h-3.5 w-3.5" />
            )}
          </TooltipTrigger>
          <TooltipContent>{title}</TooltipContent>
        </Tooltip>
      ) : null}

      {open &&
        (liveSession ? (
          <LiveTranscriptDialog
            task={task}
            agentName={agentName}
            isLive={isLive}
            onOpenChange={setOpen}
            finalFocus={returnFocus}
            headerSlot={headerSlot}
          />
        ) : (
          <AgentTranscriptDialog
            open={open}
            onOpenChange={setOpen}
            task={task}
            items={items}
            agentName={agentName}
            isLive={isLive}
            finalFocus={returnFocus}
            headerSlot={headerSlot}
            contentState={
              terminalPageMode && pageQuery.isLoading ? (
                <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" />
              ) : undefined
            }
            transcriptComplete={transcriptComplete}
            hasOlderMessages={terminalPageMode && hasOlderPages}
            isFetchingOlderMessages={terminalPageMode && isFetchingOlderPages}
            onLoadOlderMessages={
              terminalPageMode && hasOlderPages
                ? () => { void fetchNextPage(); }
                : undefined
            }
            onTranscriptPurged={() => {
              if (terminalPageMode) {
                queryClient.removeQueries({ queryKey: chatKeys.taskMessagesPage(task.id) });
              } else {
                setLoadedItems([]);
              }
            }}
          />
        ))}
    </>
  );
}

interface LiveTranscriptDialogProps {
  task: AgentTask;
  agentName: string;
  isLive: boolean;
  onOpenChange: (open: boolean) => void;
  finalFocus: boolean;
  headerSlot?: React.ReactNode;
}

/**
 * Live transcript view backed by the shared task-messages cache. Mounted only
 * while the dialog is open, so closed live rows hold no query subscription and
 * don't widen the baseline request volume.
 *
 * The cache observer is read-only (`enabled: false`): the WS `task:message`
 * handler is the live writer, and the backfill below is the only fetch here.
 * Keeping React Query from issuing its own refetch is deliberate — its result
 * would blind-replace the cache and could drop a seq that arrived mid-flight,
 * whereas the backfill merges by seq.
 */
const subscribeNone = () => () => {};
const offlineStatus = (): WSStatus => "offline";

function LiveTranscriptDialog({
  task,
  agentName,
  isLive,
  onOpenChange,
  finalFocus,
  headerSlot,
}: LiveTranscriptDialogProps) {
  const queryClient = useQueryClient();
  const ws = useOptionalWS?.() ?? null;
  const wsStatus = useSyncExternalStore(
    ws?.subscribeStatus ?? subscribeNone,
    ws?.getStatus ?? offlineStatus,
    offlineStatus,
  );
  const { data } = useQuery({
    ...taskMessagesOptions(task.id),
    enabled: false,
  });
  // The server sends an issue run's frames only to subscribed clients, so a
  // live issue run is subscribed to while this dialog shows it. Every
  // confirmed subscription backfills again, since frames written before it
  // were not sent here.
  const [subscriptions, setSubscriptions] = useState(0);
  useTaskMessageSubscription(
    isLive && task.issue_id ? task.id : null,
    () => setSubscriptions((n) => n + 1),
  );

  // Force a backfill on open, again when the task reaches a terminal state, and
  // on every confirmed subscription.
  // `taskMessagesOptions` is `staleTime: Infinity`, so a plain subscription
  // never refetches — a WS reconnect gap (or the final tail of messages a
  // completed issue task never re-broadcasts) would otherwise leave a hole.
  // The query's `structuralSharing` folds this response into whatever the
  // realtime stream has already written, so neither side loses a seq.
  useEffect(() => {
    if (!isTaskMessageTaskId(task.id)) return;
    let cancelled = false;
    api
      .listTaskMessages(task.id)
      .then((msgs) => {
        if (cancelled) return;
        queryClient.setQueryData<TaskMessagePayload[]>(
          chatKeys.taskMessages(task.id),
          msgs,
        );
      })
      .catch((err) => {
        console.error(err);
      });
    return () => {
      cancelled = true;
    };
  }, [task.id, isLive, subscriptions, queryClient]);

  // When the realtime socket is disconnected while watching a live run,
  // `subscribe_ack` and `task:message` cannot arrive. Poll the persisted
  // transcript periodically so the open dialog keeps advancing in steps.
  const pollDisconnected =
    isLive &&
    isTaskMessageTaskId(task.id) &&
    (wsStatus === "connecting" || wsStatus === "reconnecting");
  useEffect(() => {
    if (!pollDisconnected) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let missedWhileHidden = false;

    const poll = async () => {
      if (cancelled) return;
      if (typeof document !== "undefined" && document.visibilityState === "hidden") {
        missedWhileHidden = true;
        return;
      }
      missedWhileHidden = false;
      try {
        const msgs = await api.listTaskMessages(task.id);
        if (!cancelled) {
          queryClient.setQueryData<TaskMessagePayload[]>(
            chatKeys.taskMessages(task.id),
            msgs,
          );
        }
      } catch (err) {
        console.error(err);
      }
      if (!cancelled) {
        timer = setTimeout(() => void poll(), ISSUE_REALTIME_FALLBACK_POLL_MS);
      }
    };

    const onVisibilityChange = () => {
      if (cancelled || document.visibilityState !== "visible") return;
      if (missedWhileHidden) {
        if (timer) {
          clearTimeout(timer);
          timer = null;
        }
        void poll();
      }
    };

    timer = setTimeout(() => void poll(), ISSUE_REALTIME_FALLBACK_POLL_MS);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [pollDisconnected, task.id, queryClient]);

  const items = useMemo(() => buildTimeline(data ?? []), [data]);

  return (
    <AgentTranscriptDialog
      open
      onOpenChange={onOpenChange}
      task={task}
      items={items}
      agentName={agentName}
      isLive={isLive}
      finalFocus={finalFocus}
      headerSlot={headerSlot}
    />
  );
}
