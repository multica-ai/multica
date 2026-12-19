"use client";

import { memo, use, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import { Virtuoso, type Components, type VirtuosoHandle } from "react-virtuoso";
import { cn } from "@multica/ui/lib/utils";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@multica/ui/components/ui/tooltip";
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from "@multica/ui/components/ui/hover-card";
import {
  ChevronRight,
  Brain,
  AlertCircle,
  AlertTriangle,
  ArrowUp,
  ArrowUpRight,
  FileText,
  Pencil,
  RotateCw,
  Search,
  Terminal,
  Wrench,
} from "@multica/ui/icons";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { useReducedMotion } from "@multica/core/appearance";
import { isTaskMessageTaskId, taskMessagesOptions } from "@multica/core/chat/queries";
import { RichContent } from "../../rich-content";
import { RichContentScrollRootProvider } from "../../rich-content/scroll-root";
import { copyText } from "@multica/ui/lib/clipboard";
import { AttachmentList } from "../../issues/components/comment-card";
import { ChatPreviewDockContext } from "../../editor/preview-dock";
import { PreviewSequenceProvider, collectPreviewSequence } from "../../editor";
import type { AgentAvailability } from "@multica/core/agents";
import { resolveFailureReasonKey } from "@multica/core/agents";
import type {
  ChatMessage,
  ChatPendingTask,
  ChatQuickAction,
  ChatWakeup,
  TaskMessagePayload,
} from "@multica/core/types";
import type { ChatTimelineItem } from "@multica/core/chat";
import { buildTimeline } from "../../common/task-transcript";
import {
  readCommandInput,
  traceEventSummary,
  traceToolArgSummary,
} from "../../common/task-transcript/trace-event-presenter";
import { OnboardingStarterCards } from "./onboarding-starter-cards";
import { TaskStatusPill } from "./task-status-pill";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { FOLLOW_EDGE_THRESHOLD } from "../../common/task-transcript/transcript-follow";
import { LIVE_END_ROW_ATTR, useStickToBottom } from "./stick-to-bottom";
import { JumpToLiveEndButton, useJumpToLiveEnd } from "./jump-to-live-end";
import { formatElapsedMs, formatMessageTime } from "../lib/format";
import {
  canonicalAnswerText,
  extractCopyText,
  liftLatestNarration,
  splitTimeline,
} from "../lib/copy-text";
import { stripChatQuickActionsProtocol } from "../lib/quick-actions";
import { useLocale, useT } from "../../i18n";
import { isAnnotatableChatMessage, type ChatAnnotations } from "./use-chat-annotations";
import { ChatWakeupCards, ChatWakeupDivider, useWakeupsBySourceTask } from "./chat-wakeups";
import { ChatTelepathyMessage } from "./chat-telepathy";
import { TelepathySensitiveReply } from "../../common/telepathy-card";
import { detectTelepathyToolCall, telepathyLivenessFromPendingChatTask } from "@multica/core/telepathy";
import { TelepathyRichContent } from "../../common/telepathy-marked-content";
import { TelepathyStepContent } from "../../common/telepathy-step";
import { TelepathyIcon, telepathyTone } from "../../common/telepathy-tone";

// ─── Public component ────────────────────────────────────────────────────

export type ChatMessageEnterTransition = "next" | "prev" | "fade";

interface ChatMessageListProps {
  /** Pause bottom-stick effects while a closing floating window fades out. */
  active?: boolean;
  /**
   * Names the conversation, so a later mount of it in this page session
   * reveals as soon as it lands instead of waiting out the settle window
   * (stick-to-bottom.ts). Omit to pay the settle on every mount.
   */
  revealKey?: string | null;
  /**
   * Subtle reveal transition played once the list has landed at the live end
   * (`hasReachedLiveEnd`): directional glide for archive-advance (`"next"` /
   * `"prev"`), or gentle opacity fade for direct session switches (`"fade"`).
   * Skipped entirely under reduced motion (Appearance switch or system setting).
   */
  enterTransition?: ChatMessageEnterTransition | null;
  /** The list became visible to the reader — on reveal, and on each reactivation after it. */
  onRevealed?: () => void;
  messages: ChatMessage[];
  /**
   * Server-authoritative pending-task snapshot. `null` / undefined means
   * no in-flight task — list renders without StatusPill.
   */
  pendingTask: ChatPendingTask | null | undefined;
  /** Resolved presence; pass `undefined` while loading to keep the pill copy neutral. */
  availability: AgentAvailability | undefined;
  firstItemIndex?: number;
  hasOlderMessages?: boolean;
  isFetchingOlderMessages?: boolean;
  onLoadOlderMessages?: () => void;
  /** Transform assistant task text for embedded chat protocols before render/copy. */
  transformContent?: (content: string) => string;
  /** Send the full hidden prompt behind an assistant follow-up chip. */
  onQuickAction?: (action: ChatQuickAction) => void | Promise<unknown>;
  /** Put a follow-up chip's full prompt into the composer instead of sending it. */
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled?: boolean;
  /**
   * Regenerate the follow-up suggestions for the session's latest assistant
   * turn (the "refresh" affordance, MUL-5149). Only offered on that turn —
   * regeneration resumes the newest provider state, so an older turn's pills
   * can't be refreshed in place.
   */
  onRegenerateQuickActions?: (message: ChatMessage) => void | Promise<unknown>;
  /**
   * Message currently awaiting its quick-actions supplement (client-only
   * marker raised by chat:done or a refresh) — renders pill skeletons under
   * that reply until chat:quick_actions resolves it.
   */
  quickActionsPendingMessageId?: string | null;
  /** Lets the reader annotate settled assistant replies into the next message. */
  annotations?: Pick<ChatAnnotations, "cardRef" | "captureProps" | "popup" | "revealSourceRef">;
  /** The conversation's wakeups: dividers for wakeup turns, cards under the replies that made them. */
  wakeups?: ChatWakeup[];
}

// ─── Virtuoso chrome ─────────────────────────────────────────────────────
//
// Header/Footer MUST be stable component references (module scope), never
// inline arrows in the `components` prop: an inline `components={{ Footer:
// () => … }}` creates a new component *type* every render, so React unmounts
// and remounts the whole Header/Footer subtree each time. During task
// streaming that tore down and rebuilt the entire live timeline — every row
// and every Markdown parse — on every `task:message` event, freezing the
// renderer for seconds at a time (MUL-3960). Per-render data flows through
// Virtuoso's `context` prop instead, which reaches these components as an
// ordinary prop (re-render, not remount).

interface ChatListContext {
  isFetchingOlderMessages: boolean;
  showStatusPill: boolean;
  pendingTask: ChatPendingTask | null | undefined;
  liveTaskMessages: readonly TaskMessagePayload[] | undefined;
  availability: AgentAvailability | undefined;
}

/**
 * One Virtuoso row. A live (still-streaming) task and the persisted assistant
 * message it becomes share ONE key — `task:<taskId>` — so the handoff replaces
 * this item's data in place instead of unmounting a Footer subtree and mounting
 * a different row (MUL-4922). That identity is what keeps an already-rendered
 * Mermaid diagram or HTML iframe mounted across task completion.
 */
type ChatRenderItem =
  | { key: string; kind: "message"; message: ChatMessage; taskId: string | null }
  | { key: string; kind: "live"; taskId: string };

/**
 * Row key for a persisted message. Assistant turns carrying a task_id key on
 * the task so they can inherit the live row; everything else keys on its own
 * id.
 */
function messageRowKey(message: ChatMessage): string {
  return message.role === "assistant" && message.task_id
    ? `task:${message.task_id}`
    : message.id;
}

function ChatListHeader({ context }: { context?: ChatListContext }) {
  const { t } = useT("chat");
  return (
    <div className={cn(CHAT_COLUMN, "pt-4")}>
      {context?.isFetchingOlderMessages && (
        <div className="text-center text-caption text-muted-foreground">
          {t(($) => $.message_list.loading_older)}
        </div>
      )}
    </div>
  );
}

function AnimatedStatusPillSlot({
  pendingTask,
  taskMessages,
  availability,
}: {
  pendingTask: ChatPendingTask;
  taskMessages: readonly TaskMessagePayload[];
  availability: AgentAvailability | undefined;
}) {
  const isPresent = useIsPresent();
  const reduceMotion = useReducedMotion();
  return (
    <motion.div
      inert={!isPresent}
      initial={reduceMotion ? false : { opacity: 0, y: 4 }}
      animate={{
        opacity: 1,
        y: 0,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        y: reduceMotion ? 0 : 4,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
    >
      <TaskStatusPill
        pendingTask={pendingTask}
        taskMessages={taskMessages}
        availability={availability}
      />
    </motion.div>
  );
}

// The Footer now carries only the status pill — task chrome, not content. The
// live timeline moved into a real row so it can keep its identity when the
// task completes (see ChatRenderItem).
//
// The container always renders (even with no pill) so the list keeps a
// constant bottom inset: without it the last row's own py-2 was the only gap
// between the final reply (and its follow-up pills) and the composer.
function ChatListFooter({ context }: { context?: ChatListContext }) {
  return (
    <div className={cn(CHAT_COLUMN, "pb-4 space-y-4")}>
      <AnimatePresence initial={false}>
        {context?.showStatusPill && context.pendingTask ? (
          <AnimatedStatusPillSlot
            key={context.pendingTask.task_id ?? "status-pill"}
            pendingTask={context.pendingTask}
            taskMessages={context.liveTaskMessages ?? []}
            availability={context.availability}
          />
        ) : null}
      </AnimatePresence>
    </div>
  );
}

const LIST_COMPONENTS: Components<ChatRenderItem, ChatListContext> = {
  Header: ChatListHeader,
  Footer: ChatListFooter,
};

export function ChatMessageList({
  active = true,
  revealKey = null,
  enterTransition = null,
  onRevealed,
  messages,
  pendingTask,
  availability,
  firstItemIndex = 0,
  hasOlderMessages = false,
  isFetchingOlderMessages = false,
  onLoadOlderMessages,
  transformContent,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled = false,
  onRegenerateQuickActions,
  quickActionsPendingMessageId = null,
  annotations,
  wakeups,
}: ChatMessageListProps) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const [scrollContainerEl, setScrollContainerEl] = useState<HTMLDivElement | null>(null);
  const setScrollContainerRef = useCallback((node: HTMLDivElement | null) => {
    scrollRef.current = node;
    setScrollContainerEl(node);
  }, []);
  const virtuosoRef = useRef<VirtuosoHandle>(null);
  // The bottom-stick corrects through Virtuoso, never by writing `scrollTop`
  // on the container: `scrollHeight` is an estimate over the unrendered rows,
  // so the pixel bottom moves as Virtuoso measures (see stick-to-bottom.ts).
  const pinToLiveEnd = useCallback(() => {
    virtuosoRef.current?.scrollToIndex({ index: "LAST", align: "end" });
  }, []);
  const { isFollowing, onContentHeightChanged, disengage, hasReachedLiveEnd } = useStickToBottom(
    scrollContainerEl,
    pinToLiveEnd,
    active,
    revealKey,
  );
  useEffect(() => {
    if (active && hasReachedLiveEnd) onRevealed?.();
  }, [active, hasReachedLiveEnd, onRevealed]);
  // Soft edge fade hinting more content above/below. Kept small so it barely
  // grazes full-bleed previews (image / HTML) at the edges.
  const fadeStyle = useScrollFade(scrollRef, 16);
  const reduceMotion = useReducedMotion();
  const playedTransition = hasReachedLiveEnd && !reduceMotion ? enterTransition : null;
  const enterClass =
    playedTransition === "next"
      ? "animate-chat-enter-next"
      : playedTransition === "prev"
        ? "animate-chat-enter-prev"
        : playedTransition === "fade"
          ? "animate-chat-enter-fade"
          : undefined;

  const pendingTaskId = pendingTask?.task_id ?? null;
  const wakeupsBySourceTask = useWakeupsBySourceTask(wakeups);
  const wakeupById = useMemo(() => new Map((wakeups ?? []).map((w) => [w.id, w])), [wakeups]);

  // The session's newest assistant turn — the only one whose quick actions can
  // be refreshed (regeneration resumes the newest provider state). Computed off
  // the persisted list so the affordance tracks the real tail, not a live row.
  const latestAssistantMessageId = useMemo(() => {
    for (let i = messages.length - 1; i >= 0; i--) {
      const m = messages[i];
      if (m && m.role === "assistant" && m.task_id) return m.id;
    }
    return null;
  }, [messages]);

  // Mika's onboarding opening self-describes (message_kind stamped by the
  // completion path — the hidden kickoff row never reaches clients) and
  // carries the product's starter cards instead of that turn's quick-action
  // chips (MUL-5765).
  const starterCardsMessageId = useMemo(
    () =>
      messages.find(
        (m) => m.role === "assistant" && m.message_kind === "onboarding_opening",
      )?.id ?? null,
    [messages],
  );

  // Once the assistant message for this pending task has landed in the
  // messages list, AssistantMessage owns its rendering — suppress the live
  // timeline (and pill) to avoid rendering the same content in two places
  // during the invalidate → refetch window.
  const pendingAlreadyPersisted = !!pendingTaskId && messages.some(
    (m) => m.role === "assistant" && m.task_id === pendingTaskId,
  );

  // Live timeline for the in-flight task. useRealtimeSync keeps this cache
  // current via setQueryData on task:message events. Only used here to decide
  // whether the live row exists and to feed the status pill — the row itself
  // reads the same cache entry through AssistantMessage.
  const showLiveTimeline = !!pendingTaskId && !pendingAlreadyPersisted;
  const canFetchLiveTimeline = isTaskMessageTaskId(pendingTaskId) && !pendingAlreadyPersisted;
  const { data: liveTaskMessages } = useQuery({
    ...taskMessagesOptions(pendingTaskId ?? ""),
    enabled: canFetchLiveTimeline,
  });
  const hasLive = showLiveTimeline && (liveTaskMessages?.length ?? 0) > 0;
  const showStatusPill = !!pendingTaskId && !pendingAlreadyPersisted && !!pendingTask;

  // Persisted messages plus, while a task is in flight, one synthetic trailing
  // row for it. When the assistant message persists, `hasLive` goes false and
  // the message takes the SAME key at the SAME position — an in-place data
  // swap, not a remount. The onboarding kickoff is a server-authored carrier
  // for Mika's first task, not something the member typed, so it never becomes
  // a visible bubble.
  const renderItems: ChatRenderItem[] = useMemo(() => {
    const items: ChatRenderItem[] = messages
      .filter((message) => message.message_kind !== "onboarding_kickoff")
      .map((message) => ({
        key: messageRowKey(message),
        kind: "message" as const,
        message,
        taskId: message.task_id ?? null,
      }));
    if (hasLive && pendingTaskId) {
      items.push({ key: `task:${pendingTaskId}`, kind: "live", taskId: pendingTaskId });
    }
    return items;
  }, [messages, hasLive, pendingTaskId]);

  const revealSourceRef = annotations?.revealSourceRef;
  useEffect(() => {
    if (!revealSourceRef) return;
    revealSourceRef.current = (messageId) => {
      const index = renderItems.findIndex((item) => item.kind === "message" && item.message.id === messageId);
      if (index < 0) return false;
      disengage();
      virtuosoRef.current?.scrollToIndex({ index, align: "center" });
      return true;
    };
    return () => { revealSourceRef.current = null; };
  }, [revealSourceRef, renderItems, disengage]);

  const firstIndex = renderItems.length > 0 ? firstItemIndex : 0;
  const tailItem = renderItems[renderItems.length - 1];
  const liveEndKey = tailItem?.key ?? null;
  // Changes when the last row is new or a live reply streamed more output.
  const tailKey = tailItem
    ? `${tailItem.key}:${tailItem.kind === "live" ? (liveTaskMessages?.length ?? 0) : "persisted"}`
    : null;
  const jumpToLiveEnd = useJumpToLiveEnd(scrollContainerEl, pinToLiveEnd, {
    enabled: active && hasReachedLiveEnd,
    tailKey,
    tailIsReply: tailItem?.kind === "live" || tailItem?.message.role === "assistant",
  });

  const listContext: ChatListContext = {
    isFetchingOlderMessages,
    showStatusPill,
    pendingTask,
    liveTaskMessages,
    availability,
  };

  // Every previewable file in this session, in message order, so opening one
  // lets the reader page through the rest (MUL-5752). Built from the message
  // data, not from what Virtuoso currently has mounted.
  //
  // Persisted messages only: a task transcript's own attachments live behind a
  // separate query and its blocks are collapsed by default, so a file in there
  // keeps its standalone preview instead of entering a sequence the reader
  // can't see the rest of.
  const previewSequence = useMemo(
    () =>
      collectPreviewSequence(
        messages.map((message) => ({
          content: message.content,
          attachments: message.attachments,
        })),
      ),
    [messages],
  );

  return (
    <PreviewSequenceProvider items={previewSequence} dock={use(ChatPreviewDockContext)}>
    {/* Positioning box for the floating "Jump to latest" button, so it stays
     *  pinned above the composer instead of scrolling with the rows. */}
    <div ref={annotations?.cardRef} {...annotations?.captureProps} className="relative flex min-h-0 flex-1 flex-col">
    {annotations?.popup}
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
    <div
      ref={setScrollContainerRef}
      data-tab-scroll-root
      data-chat-enter-transition={playedTransition ?? undefined}
      style={fadeStyle}
      // The gutter lives on the scroll container, so it applies once to the
      // whole list — rows, header, footer — and the scrollbar still rides the
      // surface edge rather than being inset with the text.
      // Hidden until Virtuoso has actually landed on the newest message. The
      // container paints nothing for that whole window anyway — the rows are
      // not measured yet — so this costs no visible time and spares the
      // reader a frame of the wrong messages (see stick-to-bottom.ts).
      className={cn("flex-1 overflow-y-auto", CHAT_GUTTER, !hasReachedLiveEnd && "invisible", enterClass)}
    >
      {/* Already inside the gutter + column, so this pre-mount frame renders the
       *  skeleton BODY rather than <ChatMessageSkeleton>, which brings its own
       *  wrapper for use as a standalone sibling of the list. */}
      {!scrollContainerEl ? (
        <div className={cn(CHAT_COLUMN, "pt-4")}>
          <ChatSkeletonBody />
        </div>
      ) : (
      // Chat scrolls inside its own element, so rich blocks must measure
      // "near-viewport" against that element rather than the browser viewport —
      // otherwise a diagram only starts loading once it is already on screen.
      <RichContentScrollRootProvider scrollRoot={scrollContainerEl}>
      <Virtuoso
        ref={virtuosoRef}
        customScrollParent={scrollContainerEl}
        // Measure in the same frame as IssueDetail, before LazyRichBlock's
        // one-shot observer corrects any remaining shift above the reader.
        skipAnimationFrameInResizeObserver
        data={renderItems}
        firstItemIndex={firstIndex}
        // Open pinned to the newest message. The list is remounted per session
        // (`key={activeSessionId}` upstream), so this initial position is
        // re-applied on every session switch. Without it a fresh Virtuoso
        // renders from the top and the only thing that can scroll it down is
        // `followOutput`, which reacts to post-mount data growth — leaving the
        // landing spot racy: cached sessions resolve synchronously and stick at
        // the top, while fetched ones sometimes catch a growth tick and land at
        // the bottom. `align: "end"` bottom-aligns even a last message taller
        // than the viewport, so switching sessions always shows the latest reply.
        initialTopMostItemIndex={{ index: "LAST", align: "end" }}
        increaseViewportBy={{ top: 400, bottom: 600 }}
        atBottomThreshold={FOLLOW_EDGE_THRESHOLD}
        // Follow rapid streamed output only while Virtuoso says the reader is
        // at the live end. An in-flight smooth animation temporarily reports
        // "not at bottom" on the next append and permanently drops the follow
        // (#6697), so live growth must use an immediate scroll. `isFollowing`
        // narrows this further: the reader may have scrolled away by input the
        // 120px `atBottom` band forgives (see stick-to-bottom.ts).
        followOutput={(atBottom) =>
          !isFetchingOlderMessages && atBottom && isFollowing() ? "auto" : false
        }
        // `followOutput` never fires for a single row growing mid-stream, so
        // content resizes route to the bottom-stick through Virtuoso's own
        // height signal instead.
        totalListHeightChanged={onContentHeightChanged}
        startReached={() => {
          if (hasOlderMessages && !isFetchingOlderMessages) {
            onLoadOlderMessages?.();
          }
        }}
        computeItemKey={(_, item) => item.key}
        context={listContext}
        components={LIST_COMPONENTS}
        itemContent={(_, item) => (
          <div
            className={cn(CHAT_COLUMN, "py-[var(--chat-message-padding-y,0.5rem)]")}
            data-mc="chat-message"
            data-role={item.kind === "live" ? "assistant" : item.message.role}
            {...(item.key === liveEndKey ? { [LIVE_END_ROW_ATTR]: "" } : {})}
          >
            <MessageBubble
              item={item}
              isPending={!!pendingTaskId && item.taskId === pendingTaskId}
              transformContent={transformContent}
              onQuickAction={onQuickAction}
              onEditQuickAction={onEditQuickAction}
              quickActionsDisabled={quickActionsDisabled}
              onRegenerateQuickActions={onRegenerateQuickActions}
              latestAssistantMessageId={latestAssistantMessageId}
              quickActionsPendingMessageId={quickActionsPendingMessageId}
              starterCardsMessageId={starterCardsMessageId}
              annotatable={!!annotations}
              wakeup={item.kind === "message" && item.message.wakeup_id
                ? wakeupById.get(item.message.wakeup_id)
                : undefined}
              createdWakeups={item.taskId ? wakeupsBySourceTask.get(item.taskId) : undefined}
              telepathyLive={item.kind === "message" && item.message.telepathy
                ? telepathyLivenessFromPendingChatTask(item.message.telepathy, pendingTask).live
                : undefined}
            />
          </div>
        )}
      />
      </RichContentScrollRootProvider>
      )}
    </div>
    </div>
    <div className="pointer-events-none absolute inset-x-0 bottom-3 z-10 flex justify-center">
      <AnimatePresence initial={false}>
        {jumpToLiveEnd.visible && (
          <JumpToLiveEndButton
            key="jump-to-live-end"
            hasNewReply={jumpToLiveEnd.hasNewReply}
            onClick={jumpToLiveEnd.jump}
          />
        )}
      </AnimatePresence>
    </div>
    </div>
    </PreviewSequenceProvider>
  );
}

/**
 * Placeholder shown while `chat_message` for a session is being fetched
 * (initial refresh, or switching to an un-cached session). Shape roughly
 * mirrors an assistant → user → assistant exchange so the window doesn't
 * shift under the user when real messages arrive.
 */
export function ChatMessageSkeleton() {
  return (
    <div className={cn("flex-1 overflow-hidden", CHAT_GUTTER)}>
      <div className={cn(CHAT_COLUMN, "py-4")}>
        <ChatSkeletonBody />
      </div>
    </div>
  );
}

// The rows themselves, so the list's pre-mount frame can drop them straight
// into the gutter + column it already established.
function ChatSkeletonBody() {
  return (
    <div className="space-y-5">
      <div className="space-y-2">
        <Skeleton className="h-3.5 w-3/4" />
        <Skeleton className="h-3.5 w-1/2" />
      </div>
      <div className="flex justify-end">
        <Skeleton className="h-8 w-48 rounded-2xl" />
      </div>
      <div className="space-y-2">
        <Skeleton className="h-3.5 w-2/3" />
        <Skeleton className="h-3.5 w-5/6" />
        <Skeleton className="h-3.5 w-1/3" />
      </div>
    </div>
  );
}

// ─── Message bubbles ─────────────────────────────────────────────────────

// memo: every streamed task:message re-renders ChatMessageList, and with it
// every VISIBLE row via itemContent. Message objects are referentially
// stable for unchanged messages and isPending is a boolean, so a shallow
// memo skips reconciling rows the stream didn't touch — the persisted
// history stays inert while only the live footer updates.
const MessageBubble = memo(function MessageBubble({
  item,
  isPending,
  transformContent,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled,
  onRegenerateQuickActions,
  latestAssistantMessageId,
  quickActionsPendingMessageId,
  starterCardsMessageId,
  annotatable,
  wakeup,
  createdWakeups,
  telepathyLive,
}: {
  item: ChatRenderItem;
  isPending: boolean;
  transformContent?: (content: string) => string;
  onQuickAction?: (action: ChatQuickAction) => void | Promise<unknown>;
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled: boolean;
  onRegenerateQuickActions?: (message: ChatMessage) => void | Promise<unknown>;
  latestAssistantMessageId: string | null;
  quickActionsPendingMessageId: string | null;
  starterCardsMessageId: string | null;
  annotatable: boolean;
  /** The wakeup behind a wakeup turn's input row. */
  wakeup?: ChatWakeup;
  /** Wakeups this row's turn created. */
  createdWakeups?: ChatWakeup[];
  /** For a Telepathy message: whether the run that sent it is still live. */
  telepathyLive?: boolean;
}) {
  // The live row and the persisted assistant row both land here under one key,
  // and both render <AssistantMessage> — same component type, same position —
  // so React reconciles rather than remounts at task completion. The wakeup
  // cards follow it as a sibling in both forms for the same reason.
  if (item.kind === "live") {
    return (
      <>
        <AssistantMessage
          taskId={item.taskId}
          isPending={isPending}
          transformContent={transformContent}
          onQuickAction={onQuickAction}
          quickActionsDisabled={quickActionsDisabled}
        />
        {createdWakeups && <ChatWakeupCards wakeups={createdWakeups} />}
      </>
    );
  }

  const { message } = item;

  // A wakeup turn's input is the runtime's, not something the person wrote.
  if (message.message_kind === "wakeup") {
    return <ChatWakeupDivider message={message} wakeup={wakeup} />;
  }

  // A running turn's message to the person, with its own reply box.
  if (message.role === "assistant" && message.telepathy) {
    const live = telepathyLive ?? message.telepathy.run_live;
    return (
      <ChatTelepathyMessage
        message={message}
        telepathy={message.telepathy}
        liveness={{ live, waiting: live && message.telepathy.waiting }}
      />
    );
  }

  // The stored text of a sensitive reply is a placeholder; say what it was.
  if (message.role === "user" && message.telepathy_reply?.sensitive) {
    return (
      <div className="flex justify-end">
        <div data-mc="chat-bubble" className="rounded-2xl bg-muted px-3.5 py-2 text-body max-w-[80%] break-words">
          <TelepathySensitiveReply />
        </div>
      </div>
    );
  }

  if (message.role === "user") {
    return (
      <div className="flex justify-end">
        <div
          data-mc="chat-bubble"
          className="rounded-2xl bg-muted px-3.5 py-2 text-body max-w-[80%] break-words"
        >
          {/* User messages are authored as markdown in ContentEditor, so they
           * render through the SAME RichContent as assistant replies and as
           * Issue/Comment — a Mermaid fence a user pastes is a diagram here
           * too. `compact` trims the leading/trailing block margins so a
           * single-line bubble stays as tight as the plain-text version. */}
          <RichContent
            content={message.content}
            attachments={message.attachments}
            density="compact"
            phase="settled"
          />
          <AttachmentList
            attachments={message.attachments}
            content={message.content}
            className="mt-1.5"
          />
        </div>
      </div>
    );
  }

  return (
    <>
      <AssistantMessage
        taskId={message.task_id ?? null}
        message={message}
        isPending={isPending}
        transformContent={transformContent}
        onQuickAction={onQuickAction}
        onEditQuickAction={onEditQuickAction}
        quickActionsDisabled={quickActionsDisabled}
        onRegenerateQuickActions={onRegenerateQuickActions}
        canRegenerateQuickActions={message.id === latestAssistantMessageId}
        quickActionsPending={quickActionsPendingMessageId === message.id}
        showStarterCards={message.id === starterCardsMessageId}
        sourceId={annotatable && isAnnotatableChatMessage(message) ? message.id : undefined}
      />
      {createdWakeups && <ChatWakeupCards wakeups={createdWakeups} />}
    </>
  );
});

/**
 * Assistant turn body — renders BOTH the in-flight (live) and the persisted
 * form of one task (MUL-4922).
 *
 * `message` is undefined while the task streams and becomes the persisted
 * `chat_message` when it lands. Both forms are rendered by this one component,
 * mounted under one stable row key (`task:<taskId>`), so the live → persisted
 * handoff is a prop change rather than an unmount: the RichContent subtree and
 * any Mermaid diagram / HTML iframe inside it stay mounted, keep their pan-zoom
 * state, and never re-run their expensive render. Before this, the live
 * timeline lived in Virtuoso's Footer and the persisted row keyed on
 * `message.id`, so every completed task tore down and rebuilt its diagrams.
 *
 * The timeline itself comes from `taskMessagesOptions(taskId)` in both forms —
 * the same cache entry useRealtimeSync seeds during execution — so no refetch
 * and no data discontinuity happens at the handoff either.
 */
function AssistantMessage({
  taskId,
  message,
  isPending,
  transformContent,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled,
  onRegenerateQuickActions,
  canRegenerateQuickActions = false,
  quickActionsPending = false,
  showStarterCards = false,
  sourceId,
}: {
  taskId: string | null;
  message?: ChatMessage;
  isPending: boolean;
  transformContent?: (content: string) => string;
  onQuickAction?: (action: ChatQuickAction) => void | Promise<unknown>;
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled: boolean;
  onRegenerateQuickActions?: (message: ChatMessage) => void | Promise<unknown>;
  canRegenerateQuickActions?: boolean;
  quickActionsPending?: boolean;
  /** This turn is Mika's onboarding opening — render starter cards, not chips. */
  showStarterCards?: boolean;
  /** Annotation source id for the settled answer text. */
  sourceId?: string;
}) {
  const canFetchTaskMessages = isTaskMessageTaskId(taskId);

  // Use the shared taskMessagesOptions so this cache entry is the same one
  // seeded by useRealtimeSync during task execution — zero refetch when the
  // task finishes, since WS already populated it.
  const { data: taskMessages } = useQuery({
    ...taskMessagesOptions(taskId ?? ""),
    enabled: canFetchTaskMessages,
  });

  // Memoized on the cache array identity: mergeTaskMessagesBySeq preserves the
  // array reference when a duplicate event arrives, so this recomputes only
  // when a genuinely new message lands.
  const timeline: ChatTimelineItem[] = useMemo(
    () => transformTimeline(buildTimeline(taskMessages ?? []), transformContent),
    [taskMessages, transformContent],
  );

  // Content is settled once the persisted message exists; until then text is
  // still arriving and a trailing fence may be half-written.
  const phase: "streaming" | "settled" = message ? "settled" : "streaming";

  // Failure bubble path: when the server's FailTask wrote a failure
  // chat_message (failure_reason set), render a destructive bubble with the
  // human-readable reason label + collapsible raw errMsg + the same timeline
  // so the user can see exactly where the run broke.
  if (message?.failure_reason) {
    return (
      <FailureBubble
        reason={message.failure_reason}
        rawError={message.content}
        timeline={timeline}
        elapsedMs={message.elapsed_ms}
        createdAt={message.created_at}
      />
    );
  }

  // no_response path (MUL-4351): the agent completed this direct-chat turn
  // without any text. Keep whatever tool/thinking timeline the run produced and
  // show a localized "no text reply" notice instead of an empty markdown block.
  const isNoResponse = message?.message_kind === "no_response";
  const settledContent = message
    ? canonicalAnswerText(message, transformContent)
    : undefined;
  // Empty persisted content is valid for attachment-only/no-response turns and
  // for legacy rows whose transcript is the only remaining text source. Only
  // a non-empty canonical answer replaces timeline text after settlement.
  const canonicalAnswer =
    !isNoResponse && settledContent?.trim() ? settledContent : undefined;

  return (
    <div className="w-full space-y-1.5">
      {timeline.length > 0 && (
        <TimelineView
          items={timeline}
          attachments={message?.attachments}
          phase={phase}
          isStreaming={!message}
          settledContent={canonicalAnswer}
          sourceId={sourceId}
        />
      )}
      {isNoResponse ? (
        <NoResponseNotice />
      ) : message && timeline.length === 0 ? (
        <div data-comment-content={sourceId}>
          <TelepathyRichContent
            content={settledContent ?? message.content}
            attachments={message.attachments}
            density="compact"
            phase="settled"
            className="leading-relaxed"
          />
        </div>
      ) : null}
      {message && (
        <>
          <AttachmentList
            attachments={message.attachments}
            content={settledContent ?? message.content}
          />
          <MessageFooter
            message={message}
            timeline={timeline}
            isPending={isPending}
            transformContent={transformContent}
          />
          {onQuickAction && showStarterCards ? (
            // The opening's starter cards own this turn's suggestion strip
            // (MUL-5765); the server skips chip generation for it.
            <OnboardingStarterCards
              onPick={onQuickAction}
              disabled={quickActionsDisabled || isPending}
            />
          ) : onQuickAction && (message.quick_actions?.length ?? 0) > 0 ? (
            <QuickActions
              actions={message.quick_actions ?? []}
              disabled={quickActionsDisabled || isPending}
              onSelect={onQuickAction}
              onEdit={onEditQuickAction}
              onRegenerate={
                onRegenerateQuickActions && canRegenerateQuickActions
                  ? () => onRegenerateQuickActions(message)
                  : undefined
              }
              pending={quickActionsPending}
            />
          ) : onQuickAction && quickActionsPending ? (
            <QuickActionsSkeleton />
          ) : null}
        </>
      )}
    </div>
  );
}

function transformTimeline(
  timeline: ChatTimelineItem[],
  transformContent?: (content: string) => string,
): ChatTimelineItem[] {
  return timeline.map((item) =>
    item.type === "text" && item.content
      ? {
          ...item,
          content: transformContent
            ? transformContent(stripChatQuickActionsProtocol(item.content))
            : stripChatQuickActionsProtocol(item.content),
        }
      : item,
  );
}

function QuickActions({
  actions,
  disabled,
  onSelect,
  onEdit,
  onRegenerate,
  pending = false,
}: {
  actions: ChatQuickAction[];
  disabled: boolean;
  onSelect: (action: ChatQuickAction) => void | Promise<unknown>;
  /** Absent where there is no composer to edit in. */
  onEdit?: (action: ChatQuickAction) => void;
  /** Present only on the session's latest turn — re-runs the suggestion pass. */
  onRegenerate?: () => void | Promise<unknown>;
  /**
   * The turn is awaiting a supplement (a refresh is in flight): its old pills
   * stay visible but inert, and the refresh icon spins until chat:quick_actions
   * lands. Distinct from the local `regenerating` guard, which only covers the
   * click → HTTP-ack window before the pending marker is observed.
   */
  pending?: boolean;
}) {
  const { t } = useT("chat");
  const [submitting, setSubmitting] = useState(false);
  const [regenerating, setRegenerating] = useState(false);
  // The pending marker is the single source of truth: chat:quick_actions clears
  // it on success, and useQuickActionsPendingTimeout clears it from the query
  // cache if no supplement ever arrives. So `pending` going false is what stops
  // the spinner — no component-local "expired" flag that only masks the UI while
  // the cache stays stuck (MUL-5149 review).
  const blocked = disabled || submitting || regenerating || pending;

  const handleSelect = async (action: ChatQuickAction) => {
    if (blocked) return;
    setSubmitting(true);
    try {
      await onSelect(action);
    } catch {
      // The send path owns user-facing error feedback and optimistic rollback.
      // Re-enable the chip so a transient failure can be retried.
    } finally {
      setSubmitting(false);
    }
  };

  const handleRegenerate = async () => {
    if (blocked || !onRegenerate) return;
    setRegenerating(true);
    try {
      await onRegenerate();
    } catch {
      // The caller's mutation rolls the pending marker back; surface a toast so
      // the silent re-enable isn't mistaken for "no suggestions this time".
      toast.error(t(($) => $.message_list.quick_actions_regenerate_failed));
    } finally {
      setRegenerating(false);
    }
  };

  const regenerateLabel = t(($) => $.message_list.quick_actions_regenerate);

  return (
    <div className="mt-2 border-t border-border/40 pt-2 animate-in fade-in slide-in-from-bottom-1 duration-300">
      <div
        className="flex flex-wrap items-center gap-2"
        aria-label={t(($) => $.message_list.quick_actions_aria)}
      >
        <QuickActionsHeading />
        {actions.slice(0, 3).map((action, index) => (
          <QuickActionChip
            key={`${action.label}-${index}`}
            action={action}
            disabled={blocked}
            onSend={() => void handleSelect(action)}
            onEdit={onEdit ? () => onEdit(action) : undefined}
          />
        ))}
        {onRegenerate ? (
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="shrink-0 text-faint-foreground hover:text-foreground"
                  disabled={blocked}
                  aria-label={regenerateLabel}
                  onClick={() => void handleRegenerate()}
                />
              }
            >
              <RotateCw
                aria-hidden="true"
                className={
                  pending || regenerating ? "animate-spin motion-reduce:animate-none" : undefined
                }
              />
            </TooltipTrigger>
            <TooltipContent side="top">{regenerateLabel}</TooltipContent>
          </Tooltip>
        ) : null}
      </div>
    </div>
  );
}

// The whole pill previews its hidden prompt on hover: clicking sends a message
// the user has never seen, in their name — the card flips that from
// commit-then-learn to learn-then-commit, and offers the same prompt as a
// starting draft. Edit and Send both act on the hidden prompt, not the label,
// so the user starts from exactly what a click would have sent. Shift-click
// edits without waiting for the card. A disabled pill takes no pointer events,
// so the card never opens while the row is inert.
function QuickActionChip({
  action,
  disabled,
  onSend,
  onEdit,
}: {
  action: ChatQuickAction;
  disabled: boolean;
  onSend: () => void;
  /** Absent where there is no composer to edit in. */
  onEdit?: () => void;
}) {
  const { t } = useT("chat");
  const [open, setOpen] = useState(false);

  const run = (act: () => void) => {
    setOpen(false);
    act();
  };

  return (
    <HoverCard open={open} onOpenChange={setOpen}>
      <HoverCardTrigger
        delay={500}
        render={
          <Button
            type="button"
            variant={action.primary ? "brandSubtle" : "outline"}
            size="sm"
            className="max-w-full px-3"
            disabled={disabled}
            onClick={(event) => run(event.shiftKey && onEdit ? onEdit : onSend)}
          />
        }
      >
        <span className="truncate">{action.label}</span>
        {action.primary ? <ArrowUpRight aria-hidden="true" /> : null}
      </HoverCardTrigger>
      <HoverCardContent side="top" align="start" sideOffset={8} className="w-80 p-0">
        <p className="max-h-60 overflow-y-auto px-3 pt-3 pb-2 text-label whitespace-pre-wrap break-words">
          {action.prompt}
        </p>
        <div className="flex justify-end gap-1.5 border-t border-border p-2">
          {onEdit ? (
            <Button type="button" variant="outline" size="sm" onClick={() => run(onEdit)}>
              <Pencil aria-hidden="true" />
              {t(($) => $.message_list.quick_actions_edit)}
            </Button>
          ) : null}
          <Button type="button" size="sm" disabled={disabled} onClick={() => run(onSend)}>
            {t(($) => $.message_list.quick_actions_send)}
            <ArrowUp aria-hidden="true" />
          </Button>
        </div>
      </HoverCardContent>
    </HoverCard>
  );
}

// Light inline prefix label for the follow-up pill row — the row sits below
// the reply footer ("Replied in Xs · time · Copy") behind a faint top border, so
// the pills read as a labelled next-steps strip, not part of the reply body.
// shrink-0 keeps the label whole at the row start when narrow widths wrap
// the pills.
function QuickActionsHeading() {
  const { t } = useT("chat");
  return (
    <span className="shrink-0 text-caption text-muted-foreground">
      {t(($) => $.message_list.quick_actions_heading)}
    </span>
  );
}

// Chip-shaped placeholders shown between chat:done (which declared a pending
// supplement) and chat:quick_actions. Widths are staggered so the row reads
// as "buttons coming", not a loading bar. aria-hidden: nothing actionable to
// announce yet.
function QuickActionsSkeleton() {
  // No local timeout: the shared pending marker drives visibility, and
  // useQuickActionsPendingTimeout clears it from the query cache if no
  // chat:quick_actions ever resolves it — so this unmounts on its own instead
  // of only hiding itself while the cache stays stuck (MUL-5149 review).
  return (
    <div className="mt-2 border-t border-border/40 pt-2 animate-in fade-in duration-300">
      <div className="flex flex-wrap items-center gap-2" aria-hidden="true">
        <QuickActionsHeading />
        <Skeleton className="h-7 w-24" />
        <Skeleton className="h-7 w-32" />
        <Skeleton className="h-7 w-28" />
      </div>
    </div>
  );
}

// Muted, localized notice shown in place of assistant text when a turn
// completed with no reply (message_kind === "no_response"). Explains the empty
// turn instead of rendering a blank bubble (MUL-4351).
function NoResponseNotice() {
  const { t } = useT("chat");
  return (
    <div className="text-body italic text-muted-foreground">
      {t(($) => $.message_list.no_response)}
    </div>
  );
}

// Inline footer row beneath the assistant reply: "Replied in 38s · 2:32 PM ·
// [Copy]". Action icons live here (not as a hover-floating overlay) so they're
// discoverable on first read and don't shift content. Buttons stay quiet
// (muted) until hover. Copy is suppressed during streaming because the
// final text is still being appended.
function MessageFooter({
  message,
  timeline,
  isPending,
  transformContent,
}: {
  message: ChatMessage;
  timeline: ChatTimelineItem[];
  isPending: boolean;
  transformContent?: (content: string) => string;
}) {
  const locale = useLocale();
  // A no_response turn has nothing to copy, and its caption uses a neutral
  // "Finished in Xs" instead of "Replied in Xs" (MUL-4351).
  const isNoResponse = message.message_kind === "no_response";
  const copyContent = extractCopyText(message, timeline, transformContent);
  const showCopy = !isPending && !isNoResponse && copyContent.trim().length > 0;
  const timeLabel = formatMessageTime(message.created_at, locale);
  if (message.elapsed_ms == null && !showCopy && !timeLabel) return null;
  return (
    <div className="flex items-center gap-1.5">
      {message.elapsed_ms != null ? (
        <ElapsedCaption
          variant={isNoResponse ? "finished" : "replied"}
          elapsedMs={message.elapsed_ms}
          timeLabel={timeLabel || undefined}
        />
      ) : timeLabel ? (
        <div className="text-caption text-muted-foreground">{timeLabel}</div>
      ) : null}
      {showCopy && (
        <MessageCopyButton content={copyContent} />
      )}
    </div>
  );
}

function MessageCopyButton({
  content,
}: {
  content: string;
}) {
  const { t } = useT("chat");
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const handleCopy = async () => {
    if (await copyText(content)) {
      setCopied(true);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopied(false), 2000);
      toast.success(t(($) => $.message_list.copied_toast));
    } else {
      toast.error(t(($) => $.message_list.copy_failed_toast));
    }
  };
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant="ghost"
            size="icon-xs"
            className="text-faint-foreground hover:text-foreground"
            onClick={handleCopy}
            aria-label={t(($) => $.message_list.copy_action)}
          />
        }
      >
        <CopyCheckIcon copied={copied} />
      </TooltipTrigger>
      <TooltipContent side="top">
        {t(($) => $.message_list.copy_action)}
      </TooltipContent>
    </Tooltip>
  );
}

// Persisted "Replied in 38s · 2:32 PM" / "Failed after 12s · 2:32 PM" line
// under the assistant bubble. Reads `elapsed_ms` straight off the chat_message
// — server computes it once at task completion, so this caption is identical
// across reloads and devices; `timeLabel` is the pre-formatted wall-clock time
// derived from `created_at`. Skipped silently when null (legacy messages
// predating migration 063 + user messages).
function ElapsedCaption({
  variant,
  elapsedMs,
  timeLabel,
  className,
}: {
  variant: "replied" | "failed" | "finished";
  elapsedMs: number;
  timeLabel?: string;
  className?: string;
}) {
  const { t } = useT("chat");
  const elapsed = formatElapsedMs(elapsedMs);
  const text =
    variant === "replied"
      ? t(($) => $.message_list.replied_in, { elapsed })
      : variant === "finished"
        ? t(($) => $.message_list.finished_in, { elapsed })
        : t(($) => $.message_list.failed_after, { elapsed });
  return (
    <div className={cn("text-caption text-muted-foreground", className)}>
      {timeLabel ? `${text} · ${timeLabel}` : text}
    </div>
  );
}

function FailureBubble({
  reason,
  rawError,
  timeline,
  elapsedMs,
  createdAt,
}: {
  reason: string;
  rawError: string;
  timeline: ChatTimelineItem[];
  elapsedMs?: number | null;
  createdAt?: string;
}) {
  const { t } = useT("chat");
  const locale = useLocale();
  const timeLabel = createdAt ? formatMessageTime(createdAt, locale) : "";
  const [open, setOpen] = useState(false);
  // Chat gets its own friendly, reassuring copy per failure reason — plain
  // language + a "try again" nudge — instead of the terse developer labels
  // (`failureReasonLabel`) used on the agent-detail / execution-log surfaces.
  // The raw error stays tucked under the collapsible below for anyone who
  // wants the technical detail.
  //
  // Keyed by the raw wire value, not a closed enum — `failure_reason` is an
  // open string that grows as classifier rules land, same as
  // `failureReasonLabel`'s map. Deliberately partial: the taxonomy is larger
  // than the set worth writing distinct chat copy for, so an entry earns its
  // place only when it can say something the `agent_error` family line can't,
  // usually a different next step (re-auth, top up, check the network).
  //
  // Where this diverges from the operator surfaces: they fall back to the raw
  // wire value, which is machine-y but searchable. A chat bubble is read by
  // the person who just sent a message, so it degrades through
  // `resolveFailureReasonKey` to the family line and finally to friendly
  // generic copy. The raw error is still one click away under the collapsible.
  const chatFailureCopy: Record<string, string> = {
    agent_error: t(($) => $.message_list.failure.agent_error),
    timeout: t(($) => $.message_list.failure.timeout),
    codex_semantic_inactivity: t(($) => $.message_list.failure.codex_semantic_inactivity),
    runtime_offline: t(($) => $.message_list.failure.runtime_offline),
    runtime_access_denied: t(($) => $.message_list.failure.runtime_access_denied),
    runtime_access_revoked: t(($) => $.message_list.failure.runtime_access_revoked),
    runtime_recovery: t(($) => $.message_list.failure.runtime_recovery),
    manual: t(($) => $.message_list.failure.manual),
    cancelled: t(($) => $.message_list.failure.manual),
    skill_bundle_unavailable: t(($) => $.message_list.failure.skill_bundle_unavailable),
    runtime_cli_timeout: t(($) => $.message_list.failure.runtime_cli_timeout),
    environment_prepare_failed: t(($) => $.message_list.failure.environment_prepare_failed),
    local_directory_missing: t(($) => $.message_list.failure.local_directory_missing),
    "agent_error.provider_network": t(($) => $.message_list.failure.provider_network),
    "agent_error.provider_content_filter": t(($) => $.message_list.failure.provider_content_filter),
    "agent_error.provider_auth_or_access": t(($) => $.message_list.failure.provider_auth_or_access),
    "agent_error.provider_quota_limit": t(($) => $.message_list.failure.provider_quota_limit),
    "agent_error.provider_capacity_or_rate_limit": t(
      ($) => $.message_list.failure.provider_capacity_or_rate_limit,
    ),
    "agent_error.context_overflow": t(($) => $.message_list.failure.context_overflow),
    "agent_error.runtime_missing_executable": t(
      ($) => $.message_list.failure.runtime_missing_executable,
    ),
    "agent_error.runtime_version_unsupported": t(
      ($) => $.message_list.failure.runtime_version_unsupported,
    ),
  };
  const copyKey = resolveFailureReasonKey(reason, chatFailureCopy);
  const label =
    (copyKey && chatFailureCopy[copyKey]) ??
    t(($) => $.message_list.failure.fallback);

  return (
    <div className="w-full space-y-1.5">
      {/* Failure read as an inline, low-key note — not a destructive
       *  alert. Intentionally borderless / no background tint: a chat
       *  failure is informational ("this didn't work"), not a system
       *  error. The icon + muted destructive text are signal enough,
       *  the rest stays in the normal reply rhythm. */}
      <div className="flex items-start gap-1.5 text-body">
        <AlertTriangle className="size-3.5 shrink-0 text-destructive mt-0.5" />
        <div className="flex-1 min-w-0">
          <div className="text-destructive">{label}</div>
          {rawError.trim() && (
            <Collapsible open={open} onOpenChange={setOpen}>
              <CollapsibleTrigger className="mt-0.5 flex items-center gap-1 text-caption text-muted-foreground hover:text-foreground transition-colors">
                <ChevronRight
                  className={cn(
                    "size-3 shrink-0 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                    open && "rotate-90",
                  )}
                />
                <span>{t(($) => $.message_list.show_details)}</span>
              </CollapsibleTrigger>
              <CollapsibleContent>
                <pre className="mt-1 max-h-40 overflow-auto rounded-xs bg-muted/40 p-2 text-caption text-muted-foreground whitespace-pre-wrap break-all">
                  {rawError}
                </pre>
              </CollapsibleContent>
            </Collapsible>
          )}
        </div>
      </div>
      {timeline.length > 0 && <TimelineView items={timeline} />}
      {elapsedMs != null || timeLabel ? (
        elapsedMs != null ? (
          <ElapsedCaption variant="failed" elapsedMs={elapsedMs} timeLabel={timeLabel || undefined} />
        ) : (
          <div className="text-caption text-muted-foreground">{timeLabel}</div>
        )
      ) : null}
    </div>
  );
}

// ─── Timeline: outer process fold + answer (Conductor-style) ─────────────
//
// While streaming, splitTimeline (lib/copy-text.ts) carves the items into:
//   preface — text before the first thinking/tool item
//   middle  — first → last non-text item (inclusive, may sandwich text)
//   final   — text after the last non-text item
//
// Once settled, the persisted chat_message content is authoritative for the
// answer. Preface + middle remain in the process fold so intermediate narration
// is still inspectable; only trailing transcript text is replaced. Explicit
// process/answer keys preserve the trailing RichContent subtree when a live row
// becomes its persisted row (MUL-4922).

function TimelineView({
  items,
  isStreaming,
  attachments,
  phase = "settled",
  settledContent,
  sourceId,
}: {
  items: ChatTimelineItem[];
  isStreaming?: boolean;
  attachments?: import("@multica/core/types").Attachment[];
  phase?: "streaming" | "settled";
  settledContent?: string;
  sourceId?: string;
}) {
  if (phase === "settled" && settledContent !== undefined) {
    const { preface, middle } = splitTimeline(items);
    const processItems = [...preface, ...middle];
    return (
      <>
        {processItems.length > 0 && (
          <OuterProcessFold
            key="process"
            items={processItems}
            isStreaming={false}
            attachments={attachments}
            phase="settled"
            stepCount={middle.length}
          />
        )}
        <div key="answer" data-comment-content={sourceId}>
          <TelepathyRichContent
            content={settledContent}
            attachments={attachments}
            density="compact"
            phase="settled"
            className="leading-relaxed"
          />
        </div>
      </>
    );
  }

  const { preface, middle, final } = splitTimeline(items);
  // While a tool is still running there is no trailing answer yet, so the
  // agent's latest narration is lifted out of the fold and rendered below it
  // as prose — that is the line the user needs to act on. Earlier narration
  // stays inside the single fold as history, and once trailing text starts
  // streaming it is already `final` and shows as the answer. Whitespace-only
  // trailing text (or text a hidden protocol was stripped from) is not an
  // answer yet, so it neither ends the lift nor renders an empty answer block.
  const hasFinalText = final.some((t) => (t.content ?? "").trim().length > 0);
  const { fold, narration } =
    isStreaming && !hasFinalText
      ? liftLatestNarration(middle)
      : { fold: middle, narration: [] as ChatTimelineItem[] };

  return (
    <>
      {preface.length > 0 && (
        <TelepathyRichContent
          key="preface"
          content={preface.map((t) => t.content ?? "").join("")}
          attachments={attachments}
          density="compact"
          phase={phase}
          className="leading-relaxed"
        />
      )}
      {fold.length > 0 && (
        <OuterProcessFold
          key="process"
          items={fold}
          isStreaming={!!isStreaming}
          attachments={attachments}
          phase={phase}
        />
      )}
      {narration.length > 0 && (
        <TelepathyRichContent
          key={`narration:${narration[0]!.seq}`}
          content={narration.map((t) => t.content ?? "").join("")}
          attachments={attachments}
          density="compact"
          phase={phase}
          className="leading-relaxed"
        />
      )}
      {hasFinalText && (
        // Same element type as the settled answer so the handoff keeps it mounted.
        <div key="answer">
          <TelepathyRichContent
            content={final.map((t) => t.content ?? "").join("")}
            attachments={attachments}
            density="compact"
            phase={phase}
            className="leading-relaxed"
          />
        </div>
      )}
    </>
  );
}

type ProcessBadgeKind = "telepathy" | "thinking" | "terminal" | "search" | "file" | "tool";

function classifyProcessKind(item: ChatTimelineItem): ProcessBadgeKind | null {
  if (item.type === "thinking") return "thinking";
  if (item.type !== "tool_use") return null;
  if (detectTelepathyToolCall(item.tool, item.input)) return "telepathy";
  const name = (item.tool ?? "").toLowerCase();
  if (/bash|shell|exec|terminal|cmd|run_command/.test(name)) return "terminal";
  if (/search|grep|find|glob|web|fetch|browse/.test(name)) return "search";
  if (/read|write|edit|file|patch|view|list_dir/.test(name)) return "file";
  return "tool";
}

const PROCESS_BADGE_ICONS: Record<ProcessBadgeKind, typeof Brain> = {
  telepathy: TelepathyIcon,
  thinking: Brain,
  terminal: Terminal,
  search: Search,
  file: FileText,
  tool: Wrench,
};

function renderAnimatedStepLabel(text: string, count: number) {
  const token = String(count);
  const idx = text.indexOf(token);
  if (idx === -1) return text;
  return (
    <span className="inline-flex items-baseline whitespace-pre">
      {text.slice(0, idx)}
      <NumberFlow value={count} format={{ maximumFractionDigits: 0 }} />
      {text.slice(idx + token.length)}
    </span>
  );
}

function OuterProcessFold({
  items,
  isStreaming,
  attachments,
  phase = "settled",
  stepCount,
}: {
  items: ChatTimelineItem[];
  isStreaming?: boolean;
  attachments?: import("@multica/core/types").Attachment[];
  phase?: "streaming" | "settled";
  stepCount?: number;
}) {
  const { t } = useT("chat");
  const { t: tAgents } = useT("agents");
  // Collapsed by default — while streaming the header already carries the
  // latest step summary. The user can still open the fold to watch the steps,
  // and the effect below closes it again once the task settles. The settle
  // collapse used to fall out of a remount: the live TimelineView was torn
  // down and the persisted one mounted closed. The row is now stable across
  // that handoff (MUL-4922) — which is the point, it keeps Mermaid and HTML
  // blocks alive — so the collapse has to be expressed directly.
  const [open, setOpen] = useState(false);
  const wasStreaming = useRef(!!isStreaming);
  useEffect(() => {
    if (wasStreaming.current && !isStreaming) setOpen(false);
    wasStreaming.current = !!isStreaming;
  }, [isStreaming]);
  const displayedStepCount = stepCount ?? items.length;
  const badgeKinds = useMemo(() => {
    const seen: ProcessBadgeKind[] = [];
    for (const item of items) {
      const kind = classifyProcessKind(item);
      if (kind && !seen.includes(kind)) {
        seen.push(kind);
        if (seen.length === 3) break;
      }
    }
    return seen;
  }, [items]);
  const stepLabel = t(($) => $.message_list.process_steps, { count: displayedStepCount });

  // Streaming header: the latest step's one-line summary. Tool results are
  // skipped (an unnamed empty one would otherwise blank the label or flush
  // the tool's arg summary) and so is text (history or blank narration must
  // not replace the tool summary either).
  let latestItem: ChatTimelineItem | undefined;
  if (isStreaming) {
    for (let index = items.length - 1; index >= 0; index--) {
      const item = items[index]!;
      if (item.type !== "tool_result" && item.type !== "text") {
        latestItem = item;
        break;
      }
    }
  }
  const latestTelepathy =
    latestItem?.type === "tool_use" ? detectTelepathyToolCall(latestItem.tool, latestItem.input) : null;
  const latestLabel = latestTelepathy
    ? t(($) => $.status_pill.tools[latestTelepathy.waits ? "telepathy_wait" : "telepathy_send"])
    : latestItem?.type === "tool_use" ? latestItem.tool ?? "" : "";
  const latestSummary = latestTelepathy
    ? latestTelepathy.message
    : latestItem
    ? traceEventSummary(latestItem, {
        morePaths: (path, extraCount) =>
          tAgents(($) => $.transcript.patch_summary_more, { path, extra: extraCount }),
      })
    : "";
  const tooltip = [latestLabel, latestSummary].filter(Boolean).join(" · ");
  // The last tool call or result: a Telepathy wait (or `send --wait`) there is
  // still holding for the person's reply while the turn streams.
  let lastCallIndex = -1;
  for (let index = items.length - 1; index >= 0; index--) {
    const type = items[index]!.type;
    if (type === "tool_use" || type === "tool_result") {
      lastCallIndex = index;
      break;
    }
  }

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <TruncatedTooltip content={tooltip}>
        <CollapsibleTrigger className="flex max-w-full min-w-0 items-center gap-1.5 text-caption text-muted-foreground hover:text-foreground transition-colors">
          <ChevronRight
            className={cn(
              "size-3 shrink-0 transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none",
              open && "rotate-90",
            )}
          />
          {badgeKinds.length > 0 && (
            <span
              aria-hidden="true"
              data-slot="process-badges"
              className="inline-flex shrink-0 items-center -space-x-1"
            >
              {badgeKinds.map((kind) => {
                const Icon = PROCESS_BADGE_ICONS[kind];
                return (
                  <span
                    key={kind}
                    className={cn(
                      "inline-flex size-4 items-center justify-center rounded-full bg-surface ring-1 ring-surface-border animate-in fade-in-0 zoom-in-75 duration-150 ease-ui-out motion-reduce:animate-none",
                      kind === "telepathy" ? telepathyTone.icon : "text-muted-foreground",
                    )}
                  >
                    <Icon className="size-2.5" />
                  </span>
                );
              })}
            </span>
          )}
          <span className="sr-only">{stepLabel}</span>
          <span aria-hidden="true" className="shrink-0">
            {renderAnimatedStepLabel(stepLabel, displayedStepCount)}
          </span>
          {(latestLabel || latestSummary) && (
            <span aria-hidden="true" className="shrink-0">
              ·
            </span>
          )}
          {latestLabel && (
            <span className={cn("max-w-[60%] shrink-0 truncate", latestTelepathy && cn("font-medium", telepathyTone.text))}>
              {latestTelepathy && (
                <TelepathyIcon aria-hidden className={cn("mr-1 inline-block size-3 align-[-0.125em]", telepathyTone.icon)} />
              )}
              {latestLabel}
            </span>
          )}
          {latestSummary && (
            <span className="min-w-0 truncate">{latestSummary}</span>
          )}
        </CollapsibleTrigger>
      </TruncatedTooltip>
      <CollapsibleContent>
        <div className="mt-1 rounded-lg border bg-muted/20 p-2 space-y-0.5">
          {items.map((item, index) => (
            <div
              key={item.seq}
              className={cn(
                isStreaming && "animate-in fade-in-0 duration-150 ease-ui-out motion-reduce:animate-none",
              )}
            >
              {item.type === "text" ? (
                <MiddleTextRow
                  item={item}
                  attachments={attachments}
                  phase={phase}
                />
              ) : (
                <ItemRow
                  item={item}
                  live={!!isStreaming}
                  latestCall={!!isStreaming && index === lastCallIndex}
                />
              )}
            </div>
          ))}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

// Intermediate text segment rendered inside the outer fold. Visually
// down-shifted (xs / muted) so it reads as part of the agent's process,
// not the final answer — the final answer renders below the fold at full
// prose size.
function MiddleTextRow({
  item,
  attachments,
  phase = "settled",
}: {
  item: ChatTimelineItem;
  attachments?: import("@multica/core/types").Attachment[];
  phase?: "streaming" | "settled";
}) {
  return (
    <div className="py-0.5 text-caption text-muted-foreground">
      <TelepathyRichContent
        content={item.content ?? ""}
        attachments={attachments}
        density="compact"
        phase={phase}
      />
    </div>
  );
}

// ─── Individual item rows ────────────────────────────────────────────────

function ItemRow({
  item,
  live = false,
  latestCall = false,
}: {
  item: ChatTimelineItem;
  /** The turn is still streaming. */
  live?: boolean;
  /** This is the turn's latest tool call: nothing has come back after it yet. */
  latestCall?: boolean;
}) {
  switch (item.type) {
    case "tool_use": {
      const telepathy = detectTelepathyToolCall(item.tool, item.input);
      if (telepathy) {
        return <TelepathyStepRow item={item} step={telepathy} live={live} waiting={latestCall} />;
      }
      return <ToolCallRow item={item} />;
    }
    case "tool_result":
      return <ToolResultRow item={item} />;
    case "thinking":
      return <ThinkingRow item={item} />;
    case "error":
      return <ErrorRow item={item} />;
    default:
      return null;
  }
}

function ToolCallRow({ item }: { item: ChatTimelineItem }) {
  const { t } = useT("agents");
  const [open, setOpen] = useState(false);
  // Tool input is arbitrary JSON: an MCP tool can pass `query` or `path` as an
  // object (#8835), so the summary must come from the type-checked presenter.
  const summary = traceToolArgSummary(item.input, {
    morePaths: (path, extraCount) =>
      t(($) => $.transcript.patch_summary_more, { path, extra: extraCount }),
  });
  const hasInput = item.input && Object.keys(item.input).length > 0;
  const command = useMemo(() => readCommandInput(item.input), [item.input]);
  const tooltip = [item.tool, summary].filter(Boolean).join(" · ");

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <TruncatedTooltip content={tooltip}>
        <CollapsibleTrigger className="flex w-full items-center gap-1.5 rounded-xs px-1 -mx-1 py-0.5 text-caption hover:bg-accent/30 transition-colors">
          <ChevronRight
            className={cn(
              "h-3 w-3 shrink-0 text-muted-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
              open && "rotate-90",
              !hasInput && "invisible",
            )}
          />
          <span className="max-w-[60%] shrink-0 truncate font-medium text-foreground">{item.tool}</span>
          {summary && <span className="truncate text-muted-foreground">{summary}</span>}
        </CollapsibleTrigger>
      </TruncatedTooltip>
      {hasInput && (
        <CollapsibleContent>
          {command ? (
            // Same capped box as every other input and result in the panel, so a
            // long script scrolls in place instead of stretching the chat. The
            // command reads in the foreground colour, its arguments stay muted.
            <pre className="ml-[18px] mt-0.5 max-h-32 overflow-auto rounded-xs bg-muted/50 p-2 text-caption text-muted-foreground whitespace-pre-wrap wrap-anywhere">
              <div className="text-foreground">{command.command}</div>
              {command.params && <div className="mt-1.5">{command.params}</div>}
            </pre>
          ) : (
            <pre className="ml-[18px] mt-0.5 max-h-32 overflow-auto rounded-xs bg-muted/50 p-2 text-caption text-muted-foreground whitespace-pre-wrap break-all">
              {JSON.stringify(item.input, null, 2)}
            </pre>
          )}
        </CollapsibleContent>
      )}
    </Collapsible>
  );
}

/**
 * A Telepathy send or wait among the turn's steps: the Telepathy accent, its
 * own icon, the kind and the message, never the raw tool call. The call's
 * input stays one click away, like any other step.
 */
function TelepathyStepRow({
  item,
  step,
  live,
  waiting,
}: {
  item: ChatTimelineItem;
  step: NonNullable<ReturnType<typeof detectTelepathyToolCall>>;
  live: boolean;
  waiting: boolean;
}) {
  const [open, setOpen] = useState(false);
  const hasInput = !!item.input && Object.keys(item.input).length > 0;
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <TruncatedTooltip content={step.message}>
        <CollapsibleTrigger
          className={cn(
            "relative flex w-full items-center gap-1.5 rounded-xs border-l-2 py-0.5 pr-1 pl-1.5 -ml-0.5 text-caption transition-colors hover:bg-accent/30",
            telepathyTone.surface,
            telepathyTone.edge,
          )}
        >
          <ChevronRight
            className={cn(
              "h-3 w-3 shrink-0 text-muted-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
              open && "rotate-90",
              !hasInput && "invisible",
            )}
          />
          <TelepathyStepContent step={step} live={live} waiting={waiting} />
        </CollapsibleTrigger>
      </TruncatedTooltip>
      {hasInput && (
        <CollapsibleContent>
          <pre className="ml-[18px] mt-0.5 max-h-32 overflow-auto rounded-xs bg-muted/50 p-2 text-caption text-muted-foreground whitespace-pre-wrap wrap-anywhere">
            {step.message || JSON.stringify(item.input, null, 2)}
          </pre>
        </CollapsibleContent>
      )}
    </Collapsible>
  );
}

function ToolResultRow({ item }: { item: ChatTimelineItem }) {
  const { t } = useT("chat");
  const [open, setOpen] = useState(false);
  const output = item.output ?? "";
  if (!output) return null;

  const preview = output.length > 120 ? output.slice(0, 120) + "..." : output;
  const labelPrefix = item.tool
    ? t(($) => $.message_list.tool_result_named, { tool: item.tool })
    : t(($) => $.message_list.tool_result_unnamed);

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="flex w-full items-start gap-1.5 rounded-xs px-1 -mx-1 py-0.5 text-caption hover:bg-accent/30 transition-colors">
        <ChevronRight
          className={cn(
            "h-3 w-3 shrink-0 text-muted-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none mt-0.5",
            open && "rotate-90",
          )}
        />
        <span className="text-muted-foreground truncate">
          {labelPrefix}{preview}
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <pre className="ml-[18px] mt-0.5 max-h-40 overflow-auto rounded-xs bg-muted/50 p-2 text-caption text-muted-foreground whitespace-pre-wrap break-all">
          {output.length > 4000 ? output.slice(0, 4000) + "\n... (truncated)" : output}
        </pre>
      </CollapsibleContent>
    </Collapsible>
  );
}

function ThinkingRow({ item }: { item: ChatTimelineItem }) {
  const [open, setOpen] = useState(false);
  const text = item.content ?? "";
  if (!text) return null;

  const preview = text.length > 150 ? text.slice(0, 150) + "..." : text;

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="flex w-full items-start gap-1.5 rounded-xs px-1 -mx-1 py-0.5 text-caption hover:bg-accent/30 transition-colors">
        <Brain className="h-3 w-3 shrink-0 text-faint-foreground mt-0.5" />
        <span className="text-muted-foreground italic truncate">{preview}</span>
      </CollapsibleTrigger>
      <CollapsibleContent>
        <pre className="ml-[18px] mt-0.5 max-h-40 overflow-auto rounded-xs bg-muted/30 p-2 text-caption text-muted-foreground whitespace-pre-wrap break-words">
          {text}
        </pre>
      </CollapsibleContent>
    </Collapsible>
  );
}

function ErrorRow({ item }: { item: ChatTimelineItem }) {
  return (
    <div className="flex items-start gap-1.5 px-1 -mx-1 py-0.5 text-caption">
      <AlertCircle className="h-3 w-3 shrink-0 text-destructive mt-0.5" />
      <span className="text-destructive">{item.content}</span>
    </div>
  );
}

// ─── Shared ──────────────────────────────────────────────────────────────
