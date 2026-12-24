"use client";

import {
  memo,
  use,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { AnimatePresence } from "motion/react";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import { Virtuoso, type Components, type VirtuosoHandle } from "react-virtuoso";
import { cn } from "@multica/ui/lib/utils";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Button } from "@multica/ui/components/ui/button";
import { UI_MOTION_DURATION } from "@multica/ui/lib/motion";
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
  AlertCircle,
  AlertTriangle,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  CircleSlash,
  CornerDownRight,
  MessageSquarePlus,
  RotateCw,
  Settings,
} from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { useReducedMotion } from "@multica/core/appearance";
import { isTaskMessageTaskId, taskMessagesOptions } from "@multica/core/chat/queries";
import { RichContent } from "../../rich-content";
import { RichContentScrollRootProvider } from "../../rich-content/scroll-root";
import { copyText } from "@multica/ui/lib/clipboard";
import { AttachmentList } from "../../issues/components/comment-card";
import { IssuePeekAnchorScope } from "../../issues/surface/peek-context";
import { ChatPreviewDockContext } from "../../editor/preview-dock";
import {
  Attachment as AttachmentRenderer,
  AttachmentDownloadProvider,
  PreviewSequenceProvider,
  collectPreviewSequence,
} from "../../editor";
import {
  matchAttachmentByURL,
  orderStandaloneAttachments,
  selectStandaloneAttachments,
  standaloneAttachmentGroup,
} from "@multica/core/attachments/image-sequence";
import type { AgentAvailability } from "@multica/core/agents";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { AppLink, useOptionalNavigation } from "../../navigation";
import {
  formatRawErrorForDisplay,
  isStoppedFailureReason,
  resolveChatFailureMeta,
} from "../lib/chat-failure";
import type {
  Attachment,
  ChatMessage,
  ChatPendingTask,
  ChatQuickAction,
  ChatWakeup,
  TaskMessagePayload,
} from "@multica/core/types";
import type { ChatTimelineItem } from "@multica/core/chat";
import { buildTimeline } from "../../common/task-transcript";
import { OnboardingStarterCards } from "./onboarding-starter-cards";
import type { TaskStatusPillStageOverrides } from "./chat-stage";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { FOLLOW_EDGE_THRESHOLD } from "../../common/task-transcript/transcript-follow";
import {
  LIVE_END_ROW_ATTR,
  REENGAGE_EDGE_PX,
  useStickToBottom,
} from "./stick-to-bottom";
import { JumpToLiveEndButton, useJumpToLiveEnd } from "./jump-to-live-end";
import { formatElapsedMs, formatMessageTime } from "../lib/format";
import {
  canonicalAnswerText,
  extractCopyText,
  liftLatestNarration,
  resolveSettledAnswer,
  splitTimeline,
} from "../lib/copy-text";
import { stripChatQuickActionsProtocol } from "../lib/quick-actions";
import { useLocale, useT } from "../../i18n";
import { commentHighlightQuietRowClass } from "../../issues/components/comment-highlight";
import { isAnnotatableChatMessage, type ChatAnnotations } from "./use-chat-annotations";
import {
  ChatWakeupCards,
  ChatWakeupDivider,
  useWakeupsBySourceTask,
  wakeupReportState,
} from "./chat-wakeups";
import { TaskToolApprovals } from "../../common/task-transcript/task-tool-approvals";
import { ChatThinkingStream } from "./chat-thinking-stream";
import { ChatQuoteContext, QuotedMessageLine, QuoteReplyButton } from "./chat-quote";
import { CollapsibleSlot } from "./collapsible-slot";
import { InlineChatQueue, type InlineChatQueueProps } from "./chat-inline-queue";
import { ChatTurnMinimap, type ChatTurnMinimapItem } from "./chat-turn-minimap";
import {
  getSavedChatScroll,
  isSteeredMessageId,
  saveChatScroll,
} from "./chat-view-memory";

// ─── Public component ────────────────────────────────────────────────────

export type ChatMessageEnterTransition = "next" | "prev" | "fade";

export interface ChatMessageListScrollHandle {
  pageScroll: (direction: "up" | "down") => boolean;
}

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
  annotations?: Pick<ChatAnnotations, "cardRef" | "captureProps" | "popup" | "revealSourceRef"> &
    Partial<Pick<ChatAnnotations, "isQuoting">>;
  /** The conversation's wakeups: dividers for wakeup turns, receipts inside the replies that made them. */
  wakeups?: ChatWakeup[];
  /** Project workbenches manage promises in the header. Keep their return dividers. */
  hideWakeupCards?: boolean;
  /** Suppress active inline wakeup receipts when the conversation renders ChatWakeupStrip above the composer. */
  hideActiveWakeupCards?: boolean;
  /** Optional permanent conversation-start header shown at the top once all older pages are loaded. */
  listHeader?: ReactNode;
  /** Optional stage label overrides for the native bottom TaskStatusPill (e.g. Project Lead kickoff). */
  statusPillLabelOverrides?: TaskStatusPillStageOverrides;
  /** Inline dashed-border queued bubbles rendered at the timeline tail (U2). */
  queue?: InlineChatQueueProps;
  /** Resend a user message or retry the input matched to a failed assistant turn. */
  onResendMessage?: (message: ChatMessage) => void | Promise<unknown>;
  /** Active conversation agent ID for contextual agent-settings recovery links. */
  agentId?: string | null;
  /** Start a fresh chat session (contextual recovery for context-overflow failures). */
  onNewChat?: () => void;
  /**
   * How context-overflow / poisoned-session recovery behaves on this surface:
   * - `"new_chat"` (default): offer "Start new chat" when `onNewChat` is wired.
   * - `"project"`: Project main chat has one persistent session and the server
   *   automatically starts a fresh underlying model session on the next turn
   *   while keeping project context — offer "Retry in fresh context".
   * - `"in_place"`: single-session embedded chats (e.g. Agent Builder) that
   *   continue in a fresh underlying model session on retry.
   */
  freshContextMode?: "new_chat" | "project" | "in_place";
  /** Retry a failed wakeup report turn without resending any prior user message. */
  onRetryWakeup?: (wakeupId: string) => void | Promise<unknown>;
  /** Retry a failed project check-in turn directly from the conversation feed. */
  onRetryProjectCheckin?: () => void | Promise<unknown>;
  /** Monotonic nonce bumped once per new user send to pin back to the live end. */
  sendScrollNonce?: number;
  /** Imperative scroll handle for composer PageUp/PageDown direct timeline scroll. */
  scrollHandleRef?: RefObject<ChatMessageListScrollHandle | null>;
  /** Show the right-edge turn outline minimap on wide containers with ≥3 turns (false for Floating Chat). */
  showMinimap?: boolean;
}

/** Shorter than a message row, so the opening rows always fill the viewport. */
const MIN_ROW_PX = 44;

/**
 * How many of the newest rows fill the viewport. Virtuoso renders its first
 * range from scroll position 0 and only then scrolls to the newest row, so a
 * list that opens with every row mounts a screenful of the OLDEST ones, unseen,
 * on every chat switch. Opening with just the newest rows makes that range the
 * one the reader lands on; the rest are prepended once it has landed. Null when
 * the viewport has no height to measure.
 */
function openingRowCount(viewportHeight: number): number | null {
  return viewportHeight > 0 ? Math.ceil(viewportHeight / MIN_ROW_PX) + 1 : null;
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
  hasOlderMessages: boolean;
  listHeader?: ReactNode;
  footerIsLiveEnd: boolean;
  queue?: InlineChatQueueProps;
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
      {!context?.hasOlderMessages && context?.listHeader}
    </div>
  );
}

// The Footer now carries only the constant bottom inset and inline queued
// follow-up bubbles. The entire live lifecycle (from queued / starting up
// through thinking, tool calls, and settled completion) lives in the single
// `task:<taskId>` row so the header never jumps between footer and list.
function ChatListFooter({ context }: { context?: ChatListContext }) {
  return (
    <div
      className={cn(CHAT_COLUMN, "pb-4 space-y-3")}
      {...(context?.footerIsLiveEnd ? { [LIVE_END_ROW_ATTR]: "" } : {})}
    >
      {context?.queue && context.queue.tasks.length > 0 && (
        <InlineChatQueue {...context.queue} />
      )}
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
  hideWakeupCards,
  hideActiveWakeupCards = false,
  listHeader,
  statusPillLabelOverrides,
  queue,
  onResendMessage,
  agentId,
  onNewChat,
  freshContextMode = "new_chat",
  onRetryWakeup,
  onRetryProjectCheckin,
  sendScrollNonce = 0,
  scrollHandleRef,
  showMinimap = true,
}: ChatMessageListProps) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const [scrollContainerEl, setScrollContainerEl] = useState<HTMLDivElement | null>(null);
  // How many of the newest rows the list opens with; null when it opens with all.
  const [openingRows, setOpeningRows] = useState<number | null>(null);
  const setScrollContainerRef = useCallback((node: HTMLDivElement | null) => {
    scrollRef.current = node;
    setScrollContainerEl(node);
    setOpeningRows(node ? openingRowCount(node.clientHeight) : null);
  }, []);
  const virtuosoRef = useRef<VirtuosoHandle>(null);

  // Restore saved non-bottom reading position when returning to a session (A2).
  const [savedScroll] = useState(() => getSavedChatScroll(revealKey));
  const shouldRestoreSavedScroll = Boolean(savedScroll && !savedScroll.atEnd && savedScroll.scrollTop > 0);
  const restoredScrollAppliedRef = useRef(false);
  const lastProcessedSendNonceRef = useRef(sendScrollNonce);

  // The bottom-stick corrects through Virtuoso, never by writing `scrollTop`
  // on the container (MUL-6879). Once the list has landed and the newest row
  // is already mounted in the DOM, prefer Virtuoso's `scrollTo` over
  // `scrollToIndex`: `scrollToIndex` arms an uncancellable 150ms `listRefresh`
  // retry loop inside react-virtuoso that keeps yanking back to the bottom on
  // every streaming chunk if the user scrolls up.
  const hasReachedLiveEndRef = useRef(shouldRestoreSavedScroll);
  const pinToLiveEnd = useCallback(() => {
    const el = scrollRef.current;
    if (
      el &&
      hasReachedLiveEndRef.current &&
      el.querySelector(`[${LIVE_END_ROW_ATTR}]`) &&
      typeof virtuosoRef.current?.scrollTo === "function"
    ) {
      virtuosoRef.current.scrollTo({ top: el.scrollHeight, behavior: "auto" });
      return;
    }
    virtuosoRef.current?.scrollToIndex({ index: "LAST", align: "end" });
  }, []);
  const isQuoting = Boolean(annotations?.isQuoting);
  const {
    isFollowing,
    isLatched,
    following,
    onContentHeightChanged,
    disengage,
    engage,
    runExplicitScroll,
    hasReachedLiveEnd,
  } = useStickToBottom(
    scrollContainerEl,
    pinToLiveEnd,
    active,
    revealKey,
    {
      initialRestored: shouldRestoreSavedScroll,
      suppressed: isQuoting,
    },
  );
  hasReachedLiveEndRef.current = hasReachedLiveEnd;
  useEffect(() => {
    if (active && hasReachedLiveEnd) onRevealed?.();
  }, [active, hasReachedLiveEnd, onRevealed]);

  // Apply saved scroll position once on mount when returning mid-thread.
  useEffect(() => {
    if (!shouldRestoreSavedScroll || restoredScrollAppliedRef.current || !scrollContainerEl || !savedScroll) return;
    restoredScrollAppliedRef.current = true;
    runExplicitScroll(() => {
      virtuosoRef.current?.scrollTo({ top: savedScroll.scrollTop, behavior: "auto" });
    });
  }, [runExplicitScroll, savedScroll, scrollContainerEl, shouldRestoreSavedScroll]);

  // Continuously remember reading position per session (A2). Persist the actual
  // follow latch (`isLatched`) rather than the 120px `isAtLiveEnd` band so a
  // reader who scrolled up 25–120px and switched sessions returns to their
  // exact parked offset instead of snapping back to the bottom.
  useEffect(() => {
    if (!revealKey || !scrollContainerEl) return;
    let raf = 0;
    const record = () => {
      raf = 0;
      if (!scrollContainerEl.isConnected) return;
      saveChatScroll(revealKey, {
        atEnd: isLatched(),
        scrollTop: scrollContainerEl.scrollTop,
      });
    };
    const onScroll = () => {
      if (!raf) raf = requestAnimationFrame(record);
    };
    scrollContainerEl.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      if (raf) cancelAnimationFrame(raf);
      if (scrollContainerEl.isConnected) {
        saveChatScroll(revealKey, {
          atEnd: isLatched(),
          scrollTop: scrollContainerEl.scrollTop,
        });
      }
      scrollContainerEl.removeEventListener("scroll", onScroll);
    };
  }, [isLatched, revealKey, scrollContainerEl]);

  // Expose composer PageUp / PageDown direct feed scroll (A2).
  useEffect(() => {
    if (!scrollHandleRef) return;
    scrollHandleRef.current = {
      pageScroll: (direction) => {
        const el = scrollContainerEl;
        if (!el || el.scrollHeight <= el.clientHeight + 2) return false;
        const delta = Math.max(120, Math.round(el.clientHeight * 0.8)) * (direction === "up" ? -1 : 1);
        if (direction === "up") {
          disengage();
        } else if (el.scrollTop + delta >= el.scrollHeight - el.clientHeight - REENGAGE_EDGE_PX) {
          engage();
        }
        el.scrollBy?.({ top: delta, behavior: "smooth" });
        return true;
      },
    };
    return () => {
      scrollHandleRef.current = null;
    };
  }, [disengage, engage, scrollContainerEl, scrollHandleRef]);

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
  const wakeupsBySourceTask = useWakeupsBySourceTask(hideWakeupCards ? undefined : wakeups);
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
  // current via setQueryData on task:message events. The live row mounts as
  // soon as a pending task exists (even before the first streamed message
  // arrives) so pre-stream stages (queued, starting up, offline, retrying,
  // waiting_local_directory) and live steps share one stable `task:<taskId>`
  // row and one unified ThinkingStream header with zero footer-to-row jump.
  const showLiveTimeline = !!pendingTaskId && !pendingAlreadyPersisted;
  const canFetchLiveTimeline = isTaskMessageTaskId(pendingTaskId) && !pendingAlreadyPersisted;
  const { data: liveTaskMessages } = useQuery({
    ...taskMessagesOptions(pendingTaskId ?? ""),
    enabled: canFetchLiveTimeline,
  });

  // Persisted messages plus, while a task is in flight, one synthetic trailing
  // row for it. When the assistant message persists, `showLiveTimeline` goes
  // false and the message takes the SAME key at the SAME position — an in-place
  // data swap, not a remount. The onboarding kickoff is a server-authored
  // carrier for Mika's first task, not something the member typed, so it never
  // becomes a visible bubble.
  const renderItems: ChatRenderItem[] = useMemo(() => {
    const items: ChatRenderItem[] = messages
      .filter(
        (message) =>
          message.message_kind !== "onboarding_kickoff" &&
          message.message_kind !== "project_kickoff",
      )
      .map((message) => ({
        key: messageRowKey(message),
        kind: "message" as const,
        message,
        taskId: message.task_id ?? null,
      }));
    if (showLiveTimeline && pendingTaskId) {
      items.push({ key: `task:${pendingTaskId}`, kind: "live", taskId: pendingTaskId });
    }
    return items;
  }, [messages, showLiveTimeline, pendingTaskId]);

  // Re-engage live-end following once per genuine user send (never re-fired
  // when optimisticId hands off to the server message_id, and with no dynamic
  // footer spacer that would collapse mid-stream or on reply completion).
  useEffect(() => {
    if (!sendScrollNonce || sendScrollNonce === lastProcessedSendNonceRef.current) return;
    lastProcessedSendNonceRef.current = sendScrollNonce;
    engage();
    runExplicitScroll(pinToLiveEnd);
  }, [engage, pinToLiveEnd, runExplicitScroll, sendScrollNonce]);

  // Derive turns for the right-edge outline minimap (O1) and exact task-matched
  // retry target lookup for FailureBubble (U4 / MUL-11898).
  //
  // Auto-retried tasks write the final attempt's `task_id` on the failed
  // assistant row (needed to fetch that attempt's WorkLog transcript) while
  // the input row keeps the root `chat_input_task_id`. The server resolves
  // that root into `input_task_id`, so matching via `input_task_id ?? task_id`
  // binds user / wakeup / check-in turns strictly to their real input without
  // guessing adjacent rows.
  //
  // Wakeup retries are further gated on the wakeup's current `last_task_id`
  // and `wakeupReportState(w) === "failed"` (matching server Retry validation),
  // so once a wakeup retry is running or succeeds, older failure cards drop
  // their stale "Retry report" button.
  const { minimapTurns, retryTargetByIndex } = useMemo(() => {
    const turns: ChatTurnMinimapItem[] = [];
    const retryTargets = new Map<number, FailureRetryTarget>();
    const userMessageByTaskId = new Map<string, ChatMessage>();
    const wakeupIdByTaskId = new Map<string, string>();
    const projectCheckinTaskIds = new Set<string>();

    for (const w of wakeups ?? []) {
      if (w.last_task_id && !wakeupIdByTaskId.has(w.last_task_id)) {
        wakeupIdByTaskId.set(w.last_task_id, w.id);
      }
    }

    for (let i = 0; i < renderItems.length; i++) {
      const item = renderItems[i]!;
      if (item.kind !== "message") continue;
      const msg = item.message;

      if (msg.message_kind === "wakeup") {
        if (msg.task_id && msg.wakeup_id) {
          wakeupIdByTaskId.set(msg.task_id, msg.wakeup_id);
        }
        continue;
      }

      if (msg.message_kind === "project_checkin") {
        if (msg.task_id) {
          projectCheckinTaskIds.add(msg.task_id);
        }
        continue;
      }

      if (
        msg.role === "user" &&
        (!msg.message_kind || msg.message_kind === "message")
      ) {
        if (msg.task_id && !userMessageByTaskId.has(msg.task_id)) {
          userMessageByTaskId.set(msg.task_id, msg);
        }
        const nextItem = renderItems[i + 1];
        const isNextLive = nextItem?.kind === "live";
        const nextAssistant =
          nextItem?.kind === "message" && nextItem.message.role === "assistant"
            ? nextItem.message
            : null;
        turns.push({
          id: msg.id,
          renderIndex: i,
          turnNumber: turns.length + 1,
          prompt: msg.content,
          replySnippet: nextAssistant?.failure_reason
            ? undefined
            : nextAssistant?.content,
          isStreaming: isNextLive,
          isFailed:
            Boolean(nextAssistant?.failure_reason) &&
            !isStoppedFailureReason(nextAssistant?.failure_reason),
        });
      } else if (
        msg.role === "assistant" &&
        msg.failure_reason &&
        (msg.input_task_id || msg.task_id)
      ) {
        const ownerTaskId = msg.input_task_id ?? msg.task_id!;
        const input =
          userMessageByTaskId.get(ownerTaskId) ??
          (msg.task_id ? userMessageByTaskId.get(msg.task_id) : undefined);
        if (input?.content.trim()) {
          retryTargets.set(i, { kind: "user", message: input });
          continue;
        }
        const matchedWakeupId =
          wakeupIdByTaskId.get(ownerTaskId) ??
          (msg.task_id ? wakeupIdByTaskId.get(msg.task_id) : undefined) ??
          msg.wakeup_id ??
          null;
        if (matchedWakeupId) {
          const wakeupRecord = wakeupById.get(matchedWakeupId);
          const isCurrentFailedWakeupTurn =
            Boolean(wakeupRecord) &&
            wakeupReportState(wakeupRecord!) === "failed" &&
            Boolean(wakeupRecord!.last_task_id) &&
            (wakeupRecord!.last_task_id === ownerTaskId ||
              wakeupRecord!.last_task_id === msg.task_id);
          if (isCurrentFailedWakeupTurn) {
            retryTargets.set(i, { kind: "wakeup", wakeupId: matchedWakeupId });
          }
          continue;
        }
        if (
          projectCheckinTaskIds.has(ownerTaskId) ||
          (msg.task_id != null && projectCheckinTaskIds.has(msg.task_id))
        ) {
          retryTargets.set(i, { kind: "project_checkin" });
        }
      }
    }
    return { minimapTurns: turns, retryTargetByIndex: retryTargets };
  }, [renderItems, wakeupById, wakeups]);

  const quote = use(ChatQuoteContext);
  const revealSourceRef = annotations?.revealSourceRef;
  useEffect(() => {
    if (!revealSourceRef) return;
    revealSourceRef.current = (messageId) => {
      // Even when the message still has to load: a list that follows the live
      // end takes the older page for new output and scrolls back down.
      disengage();
      const index = renderItems.findIndex((item) => item.kind === "message" && item.message.id === messageId);
      if (index < 0) return false;
      runExplicitScroll(() => {
        virtuosoRef.current?.scrollToIndex({ index, align: "center" });
      });
      return true;
    };
    return () => { revealSourceRef.current = null; };
  }, [revealSourceRef, renderItems, disengage, runExplicitScroll]);

  const handleJumpToTurn = useCallback(
    (renderIndex: number) => {
      disengage();
      runExplicitScroll(() => {
        virtuosoRef.current?.scrollToIndex({
          index: renderIndex,
          align: "start",
          behavior: reduceMotion ? "auto" : "smooth",
        });
      });
    },
    [disengage, reduceMotion, runExplicitScroll],
  );

  const handleJumpToTop = useCallback(() => {
    disengage();
    runExplicitScroll(() => {
      virtuosoRef.current?.scrollToIndex({
        index: 0,
        align: "start",
        behavior: reduceMotion ? "auto" : "smooth",
      });
    });
  }, [disengage, reduceMotion, runExplicitScroll]);

  const firstIndex = renderItems.length > 0 ? firstItemIndex : 0;
  // A restored reading position needs every row above it from the start.
  const heldBackRows =
    openingRows === null || shouldRestoreSavedScroll || hasReachedLiveEnd
      ? 0
      : Math.max(0, renderItems.length - openingRows);
  const holdsEveryRow = heldBackRows === 0;
  useLayoutEffect(() => {
    // Prepending moves the newest row down; pin it again within the same frame.
    if (holdsEveryRow && openingRows !== null) onContentHeightChanged();
  }, [holdsEveryRow, openingRows, onContentHeightChanged]);
  const listItems = useMemo(
    () => (heldBackRows > 0 ? renderItems.slice(heldBackRows) : renderItems),
    [heldBackRows, renderItems],
  );
  const tailItem = renderItems[renderItems.length - 1];
  // Follow-up suggestions are next-turn continuations for the current trailing
  // assistant reply only; once a newer message or live run follows, earlier
  // suggestions retire instead of cluttering history.
  const latestFollowUpMessageId =
    tailItem?.kind === "message" &&
    tailItem.message.role === "assistant" &&
    !tailItem.message.failure_reason &&
    tailItem.message.message_kind !== "no_response"
      ? tailItem.message.id
      : null;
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
  const handleJumpToLiveEnd = useCallback(() => {
    engage();
    jumpToLiveEnd.jump();
  }, [engage, jumpToLiveEnd]);

  // Pass literal `false` whenever not actively following: react-virtuoso checks
  // `followOutput !== false` (ignoring a function's return value) before
  // auto-scrolling on SIZE_INCREASED and VIEWPORT_HEIGHT_DECREASING, and a
  // fresh inline arrow function re-arms that listener on every streamed render.
  const followOutputCallback = useCallback(
    (atBottom: boolean) =>
      !isFetchingOlderMessages && atBottom && isFollowing() ? "auto" : false,
    [isFetchingOlderMessages, isFollowing],
  );
  const followOutput =
    active && !isFetchingOlderMessages && following ? followOutputCallback : false;

  const listContext: ChatListContext = {
    isFetchingOlderMessages,
    hasOlderMessages,
    listHeader,
    footerIsLiveEnd: renderItems.length === 0,
    queue,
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
    <div ref={annotations?.cardRef} {...annotations?.captureProps} className="relative flex min-h-0 flex-1 flex-col @container">
    {annotations?.popup}
    <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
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
      // `[overflow-anchor:none]` keeps Chromium's native scroll anchoring from
      // fighting react-virtuoso's dynamic paddingTop / height adjustments when
      // streaming tokens grow or a WorkLog collapses.
      className={cn("flex-1 overflow-y-auto [overflow-anchor:none]", CHAT_GUTTER, !hasReachedLiveEnd && "invisible", enterClass)}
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
        data={listItems}
        firstItemIndex={firstIndex + heldBackRows}
        // Open pinned to the newest message, or pass numeric 0 + initialScrollTop
        // when restoring a saved mid-thread offset (never `undefined`, which
        // crashes react-virtuoso's `typeof t === "number" ? t : t.index`).
        // Opening rows are rendered, measured and pinned by the bottom-stick,
        // so they skip Virtuoso's own opening scroll and its four-frame wait.
        initialTopMostItemIndex={
          shouldRestoreSavedScroll || openingRows !== null ? 0 : { index: "LAST", align: "end" }
        }
        {...(shouldRestoreSavedScroll && savedScroll
          ? { initialScrollTop: savedScroll.scrollTop }
          : {})}
        increaseViewportBy={{ top: 400, bottom: 600 }}
        atBottomThreshold={FOLLOW_EDGE_THRESHOLD}
        // Follow rapid streamed output only while actively following at the
        // live end. Passing literal `false` when released disables Virtuoso's
        // internal SIZE_INCREASED / VIEWPORT_HEIGHT_DECREASING auto-scrolls.
        followOutput={followOutput}
        // `followOutput` never fires for a single row growing mid-stream, so
        // content resizes route to the bottom-stick through Virtuoso's own
        // height signal instead.
        totalListHeightChanged={onContentHeightChanged}
        startReached={() => {
          if (heldBackRows === 0 && hasOlderMessages && !isFetchingOlderMessages) {
            onLoadOlderMessages?.();
          }
        }}
        computeItemKey={(_, item) => item.key}
        context={listContext}
        components={LIST_COMPONENTS}
        itemContent={(index, item) => {
          const localIndex = index - firstIndex;
          const prevItem = localIndex > 0 ? renderItems[localIndex - 1] : undefined;
          const nextItem = localIndex >= 0 && localIndex < renderItems.length - 1
            ? renderItems[localIndex + 1]
            : undefined;
          const isPlainUser = (entry: ChatRenderItem | undefined) =>
            entry?.kind === "message" &&
            entry.message.role === "user" &&
            (!entry.message.message_kind || entry.message.message_kind === "message");
          const isUserRow = isPlainUser(item);
          const prevIsUser = isUserRow && isPlainUser(prevItem);
          const nextIsUser = isUserRow && isPlainUser(nextItem);
          const retryTarget = retryTargetByIndex.get(localIndex);
          const rawCreatedWakeups = item.taskId ? wakeupsBySourceTask.get(item.taskId) : undefined;
          // Deduplicate active wakeups only on the trailing turn right above
          // ChatWakeupStrip; earlier turns keep a quiet inline creation record.
          const createdWakeups =
            rawCreatedWakeups && hideActiveWakeupCards && item.key === liveEndKey
              ? rawCreatedWakeups.filter((w) => w.status !== "active")
              : rawCreatedWakeups;
          return (
            <div
              className={cn(
                CHAT_COLUMN,
                prevIsUser ? "pt-0.5" : "pt-[var(--chat-message-padding-y,0.5rem)]",
                nextIsUser ? "pb-0.5" : "pb-[var(--chat-message-padding-y,0.5rem)]",
                quote && commentHighlightQuietRowClass,
              )}
              data-comment-highlighted={
                quote?.highlightedId && item.kind === "message" && item.message.id === quote.highlightedId
                  ? "true"
                  : undefined
              }
              data-mc="chat-message"
              data-role={item.kind === "live" ? "assistant" : item.message.role}
              data-turn-anchor={isUserRow && item.kind === "message" ? item.message.id : undefined}
              {...(item.key === liveEndKey ? { [LIVE_END_ROW_ATTR]: "" } : {})}
            >
              <IssuePeekAnchorScope scope={item.key}>
                <MessageBubble
                  item={item}
                  sessionId={revealKey}
                  isPending={!!pendingTaskId && item.taskId === pendingTaskId}
                  isSteerTurnActive={Boolean(pendingTaskId && !pendingAlreadyPersisted)}
                  pendingTaskId={pendingTaskId}
                  pendingTask={
                    !!pendingTaskId && item.taskId === pendingTaskId
                      ? pendingTask
                      : undefined
                  }
                  availability={
                    !!pendingTaskId && item.taskId === pendingTaskId
                      ? availability
                      : undefined
                  }
                  stageLabelOverrides={
                    !!pendingTaskId && item.taskId === pendingTaskId
                      ? statusPillLabelOverrides
                      : undefined
                  }
                  pendingStartedAt={
                    !!pendingTaskId && item.taskId === pendingTaskId
                      ? pendingTask?.created_at
                      : undefined
                  }
                  prevIsUser={prevIsUser}
                  nextIsUser={nextIsUser}
                  transformContent={transformContent}
                  onQuickAction={onQuickAction}
                  onEditQuickAction={onEditQuickAction}
                  quickActionsDisabled={quickActionsDisabled}
                  onRegenerateQuickActions={onRegenerateQuickActions}
                  latestAssistantMessageId={latestAssistantMessageId}
                  latestFollowUpMessageId={latestFollowUpMessageId}
                  quickActionsPendingMessageId={quickActionsPendingMessageId}
                  starterCardsMessageId={starterCardsMessageId}
                  annotatable={!!annotations}
                  wakeup={item.kind === "message" && item.message.wakeup_id
                    ? wakeupById.get(item.message.wakeup_id)
                    : undefined}
                  createdWakeups={createdWakeups}
                  hideActiveWakeupTiming={hideActiveWakeupCards}
                  onResendMessage={onResendMessage}
                  agentId={agentId}
                  onNewChat={onNewChat}
                  freshContextMode={freshContextMode}
                  onRetryWakeup={onRetryWakeup}
                  onRetryProjectCheckin={onRetryProjectCheckin}
                  retryTarget={retryTarget}
                />
              </IssuePeekAnchorScope>
            </div>
          );
        }}
      />
      </RichContentScrollRootProvider>
      )}
    </div>
    </div>
    {showMinimap && minimapTurns.length >= 3 && (
      <ChatTurnMinimap
        turns={minimapTurns}
        scrollContainerEl={scrollContainerEl}
        onJumpToTurn={handleJumpToTurn}
        onJumpToTop={handleJumpToTop}
        onJumpToBottom={handleJumpToLiveEnd}
      />
    )}
    <div className="pointer-events-none absolute inset-x-0 bottom-4 z-10 flex justify-center">
      <AnimatePresence initial={false}>
        {jumpToLiveEnd.visible && (
          <JumpToLiveEndButton
            key="jump-to-live-end"
            hasNewReply={jumpToLiveEnd.hasNewReply}
            isStreaming={Boolean(pendingTaskId && !pendingAlreadyPersisted)}
            onClick={handleJumpToLiveEnd}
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

function ContextCompactedDivider() {
  const { t } = useT("chat");
  return (
    <div
      data-testid="project-chat-context-compacted"
      className="flex items-center gap-3 py-1.5 text-micro text-muted-foreground select-none"
    >
      <div className="h-px flex-1 bg-border/60" />
      <span className="shrink-0">{t(($) => $.message_list.context_compacted_notice)}</span>
      <div className="h-px flex-1 bg-border/60" />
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
  sessionId,
  isPending,
  isSteerTurnActive,
  pendingTaskId,
  pendingTask,
  availability,
  stageLabelOverrides,
  pendingStartedAt,
  prevIsUser,
  nextIsUser,
  transformContent,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled,
  onRegenerateQuickActions,
  latestAssistantMessageId,
  latestFollowUpMessageId,
  quickActionsPendingMessageId,
  starterCardsMessageId,
  annotatable,
  wakeup,
  createdWakeups,
  hideActiveWakeupTiming,
  onResendMessage,
  agentId,
  onNewChat,
  freshContextMode,
  onRetryWakeup,
  onRetryProjectCheckin,
  retryTarget,
}: {
  item: ChatRenderItem;
  sessionId?: string | null;
  isPending: boolean;
  isSteerTurnActive: boolean;
  pendingTaskId: string | null;
  pendingTask?: ChatPendingTask | null;
  availability?: AgentAvailability | undefined;
  stageLabelOverrides?: TaskStatusPillStageOverrides;
  pendingStartedAt?: string;
  prevIsUser: boolean;
  nextIsUser: boolean;
  transformContent?: (content: string) => string;
  onQuickAction?: (action: ChatQuickAction) => void | Promise<unknown>;
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled: boolean;
  onRegenerateQuickActions?: (message: ChatMessage) => void | Promise<unknown>;
  latestAssistantMessageId: string | null;
  latestFollowUpMessageId: string | null;
  quickActionsPendingMessageId: string | null;
  starterCardsMessageId: string | null;
  annotatable: boolean;
  /** The wakeup behind a wakeup turn's input row. */
  wakeup?: ChatWakeup;
  /** Wakeups this row's turn created. */
  createdWakeups?: ChatWakeup[];
  /** Suppress live countdown on historical active receipts when the bottom strip owns live status. */
  hideActiveWakeupTiming?: boolean;
  onResendMessage?: ChatMessageListProps["onResendMessage"];
  agentId?: string | null;
  onNewChat?: () => void;
  freshContextMode?: "new_chat" | "project" | "in_place";
  onRetryWakeup?: (wakeupId: string) => void | Promise<unknown>;
  onRetryProjectCheckin?: () => void | Promise<unknown>;
  retryTarget?: FailureRetryTarget;
}) {
  // The live row and the persisted assistant row both land here under one key,
  // and both render <AssistantMessage> — same component type, same position —
  // so React reconciles rather than remounts at task completion. Inline wakeup
  // receipts live inside AssistantMessage right above the reply footer so they
  // belong to the reply itself and never appear beneath follow-up suggestions.
  if (item.kind === "live") {
    return (
      <AssistantMessage
        sessionId={sessionId}
        taskId={item.taskId}
        isPending={isPending}
        pendingTask={pendingTask}
        availability={availability}
        stageLabelOverrides={stageLabelOverrides}
        pendingStartedAt={pendingStartedAt}
        transformContent={transformContent}
        onQuickAction={onQuickAction}
        quickActionsDisabled={quickActionsDisabled}
        createdWakeups={createdWakeups}
        hideActiveWakeupTiming={hideActiveWakeupTiming}
      />
    );
  }

  const { message } = item;

  // A wakeup or project check-in turn's input is the runtime's, not something the person wrote.
  if (message.message_kind === "wakeup" || message.message_kind === "project_checkin") {
    return <ChatWakeupDivider message={message} wakeup={wakeup} />;
  }

  // System notices written into a Project main chat (e.g. Lead Agent swap,
  // context rollover divider, or flowback rate-limit degradation) render as a
  // subtle centered divider.
  if (message.message_kind === "project_notice") {
    if (message.content.trim() === "Earlier context organized") {
      return <ContextCompactedDivider />;
    }
    return (
      <div
        data-testid="project-chat-notice"
        className="flex items-center gap-3 py-1 text-caption text-muted-foreground"
      >
        <div className="h-px flex-1 bg-border/70" />
        <div className="max-w-[85%] text-center">
          <RichContent content={message.content} density="compact" phase="settled" />
        </div>
        <div className="h-px flex-1 bg-border/70" />
      </div>
    );
  }

  if (message.role === "user") {
    const isSteerPending =
      isSteerTurnActive &&
      (message.task_id === pendingTaskId || message.id.startsWith("optimistic:"));
    return (
      <UserMessageBubble
        message={message}
        prevIsUser={prevIsUser}
        nextIsUser={nextIsUser}
        isSteerPending={isSteerPending}
        onResend={
          onResendMessage && !quickActionsDisabled
            ? () => onResendMessage(message)
            : undefined
        }
      />
    );
  }

  let failureRetryAction: FailureRetryAction | undefined;
  if (retryTarget && !quickActionsDisabled) {
    if (retryTarget.kind === "user" && onResendMessage) {
      failureRetryAction = {
        kind: "user",
        run: () => onResendMessage(retryTarget.message),
      };
    } else if (retryTarget.kind === "wakeup" && onRetryWakeup) {
      failureRetryAction = {
        kind: "wakeup",
        run: () => onRetryWakeup(retryTarget.wakeupId),
      };
    } else if (retryTarget.kind === "project_checkin" && onRetryProjectCheckin) {
      failureRetryAction = {
        kind: "project_checkin",
        run: () => onRetryProjectCheckin(),
      };
    }
  }

  return (
    <AssistantMessage
      sessionId={sessionId}
      taskId={message.task_id ?? null}
      message={message}
      isPending={isPending}
      pendingStartedAt={pendingStartedAt}
      transformContent={transformContent}
      onQuickAction={onQuickAction}
      onEditQuickAction={onEditQuickAction}
      quickActionsDisabled={quickActionsDisabled}
      onRegenerateQuickActions={onRegenerateQuickActions}
      canRegenerateQuickActions={message.id === latestAssistantMessageId}
      canShowQuickActions={message.id === latestFollowUpMessageId}
      quickActionsPending={quickActionsPendingMessageId === message.id}
      showStarterCards={message.id === starterCardsMessageId}
      sourceId={annotatable && isAnnotatableChatMessage(message) ? message.id : undefined}
      createdWakeups={createdWakeups}
      hideActiveWakeupTiming={hideActiveWakeupTiming}
      agentId={agentId}
      onNewChat={onNewChat}
      freshContextMode={freshContextMode}
      retryAction={failureRetryAction}
    />
  );
});

const USER_FOLD_CHAR_THRESHOLD = 360;
const USER_FOLD_LINE_THRESHOLD = 8;
const MARKDOWN_IMAGE_LINE_RE =
  /^\s*!\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)\s*$/;
const CODE_FENCE_LINE_RE = /^\s*(```|~~~)/;

/**
 * Lift top-level image attachments (both standalone image attachments and
 * top-level markdown image lines matching `attachments`) above the user text
 * bubble in document order so images render borderless/grid-tiled outside the
 * text pill while keeping code fences, blockquotes, and preview sequence intact.
 */
export function extractUserBubbleMedia(
  content: string,
  attachments?: Attachment[],
): {
  media: Attachment[];
  files: Attachment[];
  remainingContent: string;
} {
  if (!attachments?.length) {
    return { media: [], files: [], remainingContent: content };
  }
  const media: Attachment[] = [];
  const seenMediaIds = new Set<string>();
  const lines = content.split("\n");
  const keptLines: string[] = [];
  let fenceChar: string | null = null;

  for (const line of lines) {
    const fenceMatch = CODE_FENCE_LINE_RE.exec(line);
    if (fenceMatch) {
      const marker = fenceMatch[1]![0]!;
      if (fenceChar === null) fenceChar = marker;
      else if (fenceChar === marker) fenceChar = null;
      keptLines.push(line);
      continue;
    }
    if (fenceChar === null && !line.trimStart().startsWith(">")) {
      const imgMatch = MARKDOWN_IMAGE_LINE_RE.exec(line);
      if (imgMatch) {
        const matched = matchAttachmentByURL(imgMatch[1]!, attachments);
        if (matched && standaloneAttachmentGroup(matched) === "image") {
          if (!seenMediaIds.has(matched.id)) {
            seenMediaIds.add(matched.id);
            media.push(matched);
          }
          continue;
        }
      }
    }
    keptLines.push(line);
  }

  const standalone = orderStandaloneAttachments(
    selectStandaloneAttachments(content, attachments),
  );
  for (const att of standalone) {
    if (standaloneAttachmentGroup(att) === "image" && !seenMediaIds.has(att.id)) {
      seenMediaIds.add(att.id);
      media.push(att);
    }
  }
  const files = standalone.filter((att) => standaloneAttachmentGroup(att) === "file");
  const remainingContent = media.length > 0
    ? keptLines.join("\n").replace(/\n{3,}/g, "\n\n").trim()
    : content;

  return { media, files, remainingContent };
}

function UserMessageBubble({
  message,
  prevIsUser,
  nextIsUser,
  isSteerPending = false,
  onResend,
}: {
  message: ChatMessage;
  prevIsUser: boolean;
  nextIsUser: boolean;
  isSteerPending?: boolean;
  onResend?: () => void | Promise<unknown>;
}) {
  const { t } = useT("chat");
  const locale = useLocale();
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(
    () => () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    },
    [],
  );

  const { media, files, remainingContent } = useMemo(
    () => extractUserBubbleMedia(message.content, message.attachments),
    [message.attachments, message.content],
  );
  const hasTextBody = remainingContent.trim().length > 0;
  const isLong =
    remainingContent.length > USER_FOLD_CHAR_THRESHOLD ||
    remainingContent.split("\n").length > USER_FOLD_LINE_THRESHOLD;
  const status = message.steer_status;
  const isSteered = isSteeredMessageId(message.id);
  const timeLabel = formatMessageTime(message.created_at, locale);

  const handleCopy = async () => {
    if (await copyText(message.content)) {
      setCopied(true);
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopied(false), 2000);
      toast.success(t(($) => $.message_list.copied_toast));
    } else {
      toast.error(t(($) => $.message_list.copy_failed_toast));
    }
  };

  const actionsBar = (
    <div
      data-slot="user-message-actions"
      className={cn(
        "flex shrink-0 items-center gap-1 text-micro text-faint-foreground opacity-0 transition-opacity duration-150 motion-reduce:transition-none group-hover/user-msg:opacity-100 group-focus-within/user-msg:opacity-100 [@media(hover:none)]:opacity-100",
      )}
    >
      {timeLabel && <span className="tabular-nums">{timeLabel}</span>}
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="size-6 text-faint-foreground hover:text-foreground"
              aria-label={t(($) => $.message_list.copy_action)}
              onClick={() => void handleCopy()}
            />
          }
        >
          <CopyCheckIcon copied={copied} />
        </TooltipTrigger>
        <TooltipContent side="top">{t(($) => $.message_list.copy_action)}</TooltipContent>
      </Tooltip>
      <QuoteReplyButton message={message} className="size-6" />
      {onResend && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="size-6 text-faint-foreground hover:text-foreground"
                aria-label={t(($) => $.message_list.resend_action)}
                onClick={() => void onResend()}
              />
            }
          >
            <RotateCw className="size-3" />
          </TooltipTrigger>
          <TooltipContent side="top">{t(($) => $.message_list.resend_action)}</TooltipContent>
        </Tooltip>
      )}
    </div>
  );

  return (
    <div className="group/user-msg flex flex-col items-end gap-1">
      {status && (
        <p role="status" className="text-caption text-muted-foreground">
          {t(($) => $.message_list.steer_receipt[status])}
        </p>
      )}
      {isSteered && !status && (
        <div
          data-slot="steer-intent-marker"
          data-steer-state={isSteerPending ? "pending" : "delivered"}
          className="inline-flex items-center gap-1.5 pr-1 text-micro text-muted-foreground"
        >
          {isSteerPending ? (
            <span
              aria-hidden="true"
              className="size-1.5 shrink-0 rounded-full bg-brand animate-pulse motion-reduce:animate-none"
            />
          ) : (
            <CornerDownRight className="size-2.5 shrink-0" aria-hidden="true" />
          )}
          <span>
            {isSteerPending
              ? t(($) => $.input.steer_waiting)
              : t(($) => $.input.steer)}
          </span>
        </div>
      )}
      <div className="flex w-full flex-col-reverse items-end gap-1 @lg:flex-row @lg:items-end @lg:justify-end @lg:gap-2">
        <div
          data-slot="user-message-actions-slot"
          className="flex shrink-0 items-center pr-1 @lg:pb-1 @lg:pr-0"
        >
          {actionsBar}
        </div>
        <div className="flex min-w-0 max-w-[82%] flex-col items-end gap-1.5">
          <QuotedMessageLine quoted={message.quoted_message} />
          {media.length > 0 && (
            <AttachmentDownloadProvider attachments={message.attachments ?? []}>
              <div
                data-slot="user-message-media"
                data-layout={media.length > 1 ? "grid" : "single"}
                className={cn(
                  media.length > 1
                    ? "grid w-full grid-cols-2 gap-1.5"
                    : "max-w-[20rem]",
                )}
              >
                {media.map((att) => (
                  <div
                    key={att.id}
                    className={cn(
                      "overflow-hidden ring-1 ring-inset ring-foreground/10",
                      media.length > 1 ? "rounded-xl" : "rounded-2xl",
                    )}
                  >
                    <AttachmentRenderer
                      attachment={{ kind: "record", attachment: att }}
                      layout="card"
                    />
                  </div>
                ))}
              </div>
            </AttachmentDownloadProvider>
          )}
          {(hasTextBody || files.length > 0) && (
            <div
              data-mc="chat-bubble"
              className={cn(
                "relative max-w-full rounded-2xl bg-muted/85 px-4 py-2 text-body break-words",
                prevIsUser && media.length === 0 && "rounded-tr-md",
                nextIsUser && "rounded-br-md",
              )}
            >
              {hasTextBody && (
                <div
                  className={cn(
                    isLong &&
                      !expanded &&
                      "max-h-40 overflow-hidden [mask-image:linear-gradient(to_bottom,black_58%,transparent)]",
                  )}
                >
                  {/* User messages are authored as markdown in ContentEditor, so they
                   * render through the SAME RichContent as assistant replies and as
                   * Issue/Comment — a Mermaid fence a user pastes is a diagram here
                   * too. `compact` trims the leading/trailing block margins so a
                   * single-line bubble stays as tight as the plain-text version. */}
                  <RichContent
                    content={remainingContent}
                    attachments={message.attachments}
                    density="compact"
                    phase="settled"
                  />
                </div>
              )}
              {isLong && (
                <button
                  type="button"
                  onClick={() => setExpanded((v) => !v)}
                  className="mt-1 inline-flex items-center text-micro font-medium text-muted-foreground transition-colors hover:text-foreground"
                >
                  {expanded
                    ? t(($) => $.message_list.collapse_message)
                    : t(($) => $.message_list.expand_message)}
                </button>
              )}
              {files.length > 0 && (
                <AttachmentDownloadProvider attachments={message.attachments ?? []}>
                  <div
                    className={cn(
                      "grid grid-cols-[repeat(auto-fill,minmax(min(15rem,100%),1fr))] gap-2",
                      hasTextBody && "mt-1.5",
                    )}
                  >
                    {files.map((att) => (
                      <AttachmentRenderer
                        key={att.id}
                        attachment={{ kind: "record", attachment: att }}
                        layout="card"
                      />
                    ))}
                  </div>
                </AttachmentDownloadProvider>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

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
  sessionId,
  taskId,
  message,
  isPending,
  pendingTask,
  availability,
  stageLabelOverrides,
  pendingStartedAt,
  transformContent,
  onQuickAction,
  onEditQuickAction,
  quickActionsDisabled,
  onRegenerateQuickActions,
  canRegenerateQuickActions = false,
  canShowQuickActions = false,
  quickActionsPending = false,
  showStarterCards = false,
  sourceId,
  createdWakeups,
  hideActiveWakeupTiming = false,
  agentId,
  onNewChat,
  freshContextMode,
  retryAction,
}: {
  sessionId?: string | null;
  taskId: string | null;
  message?: ChatMessage;
  isPending: boolean;
  pendingTask?: ChatPendingTask | null;
  availability?: AgentAvailability | undefined;
  stageLabelOverrides?: TaskStatusPillStageOverrides;
  pendingStartedAt?: string;
  transformContent?: (content: string) => string;
  onQuickAction?: (action: ChatQuickAction) => void | Promise<unknown>;
  onEditQuickAction?: (action: ChatQuickAction) => void;
  quickActionsDisabled: boolean;
  onRegenerateQuickActions?: (message: ChatMessage) => void | Promise<unknown>;
  canRegenerateQuickActions?: boolean;
  canShowQuickActions?: boolean;
  quickActionsPending?: boolean;
  /** This turn is Mika's onboarding opening — render starter cards, not chips. */
  showStarterCards?: boolean;
  /** Annotation source id for the settled answer text. */
  sourceId?: string;
  /** Wakeup receipts belonging to this turn (rendered above the reply footer). */
  createdWakeups?: ChatWakeup[];
  /** Hide live countdown on active inline receipts when the bottom strip displays it. */
  hideActiveWakeupTiming?: boolean;
  /** Active conversation agent ID for contextual agent-settings recovery links. */
  agentId?: string | null;
  /** Start a fresh chat session (contextual recovery for context-overflow failures). */
  onNewChat?: () => void;
  /** How context-overflow / poisoned-session recovery behaves on this surface. */
  freshContextMode?: "new_chat" | "project" | "in_place";
  /** Trigger-aware retry action for failed assistant turns (U4 / MUL-11898). */
  retryAction?: FailureRetryAction;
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
  // Avoid showing duplicate elapsed time when the ThinkingStream header above
  // the reply already renders "Worked for Xs".
  const hasProcessTimeline = useMemo(
    () => timeline.some((item) => item.type !== "text"),
    [timeline],
  );

  // Content is settled once the persisted message exists; until then text is
  // still arriving and a trailing fence may be half-written.
  const phase: "streaming" | "settled" = message ? "settled" : "streaming";
  const foldKey = taskId ?? message?.id ?? "turn";

  // Failure / stopped turn path: render chronologically (interrupted WorkLog
  // above, structured outcome card or quiet stopped note below) with
  // severity-tiered copy, contextual recovery CTA, and copyable raw details.
  if (message?.failure_reason) {
    return (
      <FailureBubble
        sessionId={sessionId}
        foldKey={foldKey}
        reason={message.failure_reason}
        rawError={message.content}
        timeline={timeline}
        elapsedMs={message.elapsed_ms}
        createdAt={message.created_at}
        createdWakeups={createdWakeups}
        hideActiveWakeupTiming={hideActiveWakeupTiming}
        agentId={agentId}
        onNewChat={onNewChat}
        freshContextMode={freshContextMode}
        retryAction={retryAction}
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

  const thinkingHeaderOwnsElapsed =
    hasProcessTimeline && message?.elapsed_ms != null && message.elapsed_ms > 0;
  const showTimeline = timeline.length > 0 || (!message && !!pendingTask);
  const showFollowUps =
    Boolean(onQuickAction) &&
    !showStarterCards &&
    canShowQuickActions &&
    !quickActionsDisabled &&
    !isPending;
  const followUpsContent =
    showFollowUps && (message?.quick_actions?.length ?? 0) > 0 && message ? (
      <QuickActions
        actions={message.quick_actions ?? []}
        onSelect={onQuickAction!}
        onEdit={onEditQuickAction}
        onRegenerate={
          onRegenerateQuickActions && canRegenerateQuickActions
            ? () => onRegenerateQuickActions(message)
            : undefined
        }
        pending={quickActionsPending}
      />
    ) : showFollowUps && quickActionsPending ? (
      <QuickActionsSkeleton />
    ) : null;

  return (
    <div className="w-full space-y-1.5">
      {showTimeline && (
        <TimelineView
          sessionId={sessionId}
          foldKey={foldKey}
          items={timeline}
          rawTaskMessages={taskMessages}
          pendingTask={pendingTask}
          availability={availability}
          stageLabelOverrides={stageLabelOverrides}
          attachments={message?.attachments}
          phase={phase}
          isStreaming={!message}
          settledContent={canonicalAnswer}
          elapsedMs={message?.elapsed_ms}
          startedAt={pendingStartedAt}
          hasQuickActions={(message?.quick_actions?.length ?? 0) > 0}
          sourceId={sourceId}
        />
      )}
      {isPending && taskId && <TaskToolApprovals taskId={taskId} messages={taskMessages ?? []} />}
      {isNoResponse ? (
        <NoResponseNotice />
      ) : message && timeline.length === 0 ? (
        <div data-comment-content={sourceId}>
          <RichContent
            content={settledContent ?? message.content}
            attachments={message.attachments}
            density="compact"
            phase="settled"
            className="leading-relaxed"
          />
        </div>
      ) : null}
      {message ? (
        <>
          <AttachmentList
            attachments={message.attachments}
            content={settledContent ?? message.content}
          />
          {createdWakeups && (
            <ChatWakeupCards
              wakeups={createdWakeups}
              hideActiveTiming={hideActiveWakeupTiming}
            />
          )}
          <MessageFooter
            message={message}
            timeline={timeline}
            isPending={isPending}
            hideElapsed={thinkingHeaderOwnsElapsed}
            transformContent={transformContent}
          />
          {onQuickAction && showStarterCards ? (
            // The opening's starter cards own this turn's suggestion strip
            // (MUL-5765); the server skips chip generation for it.
            <OnboardingStarterCards
              onPick={onQuickAction}
              disabled={quickActionsDisabled || isPending}
            />
          ) : (
            <CollapsibleSlot
              slotKey="chat-quick-actions-slot"
              visible={followUpsContent !== null}
            >
              <AnimatedHeight
                duration={UI_MOTION_DURATION.fast}
                className="-mx-2 px-2"
              >
                {followUpsContent}
              </AnimatedHeight>
            </CollapsibleSlot>
          )}
        </>
      ) : (
        createdWakeups && (
          <ChatWakeupCards
            wakeups={createdWakeups}
            hideActiveTiming={hideActiveWakeupTiming}
          />
        )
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
  onSelect,
  onEdit,
  onRegenerate,
  pending = false,
}: {
  actions: ChatQuickAction[];
  onSelect: (action: ChatQuickAction) => void | Promise<unknown>;
  /** Absent where there is no composer to edit in. */
  onEdit?: (action: ChatQuickAction) => void;
  /** Present only on the session's latest turn — re-runs the suggestion pass. */
  onRegenerate?: () => void | Promise<unknown>;
  /**
   * The turn is awaiting a supplement (a refresh is in flight): its old rows
   * stay visible at reduced opacity and inert, and the fixed top-right refresh
   * icon spins until chat:quick_actions lands. Distinct from the local
   * `regenerating` guard, which only covers the click -> HTTP-ack window
   * before the pending marker is observed.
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
  const blocked = submitting || regenerating || pending;

  const normalizeAction = (action: ChatQuickAction): ChatQuickAction =>
    action.prompt === action.label ? action : { ...action, prompt: action.label };

  const handleSelect = async (action: ChatQuickAction) => {
    if (blocked) return;
    setSubmitting(true);
    try {
      await onSelect(normalizeAction(action));
    } catch {
      // The send path owns user-facing error feedback and optimistic rollback.
      // Re-enable the row so a transient failure can be retried.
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
    <div
      data-slot="chat-quick-actions"
      className="mt-3 flex flex-wrap items-center gap-1.5"
      aria-label={t(($) => $.message_list.quick_actions_aria)}
    >
      {actions.slice(0, 3).map((action, index) => (
        <QuickActionChip
          key={`${action.label}-${index}`}
          action={action}
          disabled={blocked}
          onSend={() => void handleSelect(action)}
          onEdit={onEdit ? () => onEdit(normalizeAction(action)) : undefined}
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
                className="size-7 shrink-0 rounded-button text-faint-foreground hover:text-foreground"
                disabled={blocked}
                aria-label={regenerateLabel}
                onClick={() => void handleRegenerate()}
              />
            }
          >
            <RotateCw
              aria-hidden="true"
              className={cn(
                "size-3.5",
                (pending || regenerating) && "animate-spin motion-reduce:animate-none",
              )}
            />
          </TooltipTrigger>
          <TooltipContent side="top">{regenerateLabel}</TooltipContent>
        </Tooltip>
      ) : null}
    </div>
  );
}

// Compact follow-up button chip sharing Multica's standard control radius
// (`rounded-button`) with the bottom wakeup strip and sitting one notch inside
// the `rounded-xl` composer. All chips share equal neutral styling; clicking
// sends the visible label directly and Shift-click puts it in the composer.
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
  return (
    <button
      type="button"
      data-slot="chat-quick-action-chip"
      disabled={disabled}
      onClick={(event) => {
        if (event.shiftKey && onEdit) {
          onEdit();
          return;
        }
        onSend();
      }}
      className="group/followup inline-flex max-w-full items-center gap-1.5 rounded-button border border-border/75 bg-surface px-2.5 py-1 text-left text-label leading-snug text-foreground transition-colors duration-100 hover:border-border hover:bg-muted focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-45 motion-reduce:transition-none"
    >
      <span className="min-w-0 wrap-anywhere">{action.label}</span>
      <ArrowUpRight
        aria-hidden="true"
        className="size-3.5 shrink-0 text-faint-foreground transition-colors duration-100 group-hover/followup:text-foreground group-focus-visible/followup:text-foreground motion-reduce:transition-none"
      />
    </button>
  );
}

// Compact chip placeholders matching QuickActionChip geometry so settling from
// skeleton to real suggestions stays calm. aria-hidden: nothing actionable to
// announce yet.
function QuickActionsSkeleton() {
  // No local timeout: the shared pending marker drives visibility, and
  // useQuickActionsPendingTimeout clears it from the query cache if no
  // chat:quick_actions ever resolves it — so this unmounts on its own instead
  // of only hiding itself while the cache stays stuck (MUL-5149 review).
  return (
    <div
      data-slot="chat-quick-actions-skeleton"
      className="mt-3 flex flex-wrap items-center gap-1.5"
      aria-hidden="true"
    >
      <Skeleton className="h-7 w-28 rounded-button" />
      <Skeleton className="h-7 w-36 rounded-button" />
      <Skeleton className="h-7 w-24 rounded-button" />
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
  hideElapsed = false,
  transformContent,
}: {
  message: ChatMessage;
  timeline: ChatTimelineItem[];
  isPending: boolean;
  hideElapsed?: boolean;
  transformContent?: (content: string) => string;
}) {
  const locale = useLocale();
  // A no_response turn has nothing to copy, and its caption uses a neutral
  // "Finished in Xs" instead of "Replied in Xs" (MUL-4351).
  const isNoResponse = message.message_kind === "no_response";
  const copyContent = extractCopyText(message, timeline, transformContent);
  const showCopy = !isPending && !isNoResponse && copyContent.trim().length > 0;
  const timeLabel = formatMessageTime(message.created_at, locale);
  const showElapsed = !hideElapsed && message.elapsed_ms != null;
  if (!showElapsed && !showCopy && !timeLabel) return null;
  return (
    <div className="flex items-center gap-1.5">
      {showElapsed ? (
        <ElapsedCaption
          variant={isNoResponse ? "finished" : "replied"}
          elapsedMs={message.elapsed_ms!}
          timeLabel={timeLabel || undefined}
        />
      ) : timeLabel ? (
        <div className="text-caption tabular-nums text-muted-foreground">{timeLabel}</div>
      ) : null}
      {showCopy && (
        <MessageCopyButton content={copyContent} />
      )}
      {!isPending && <QuoteReplyButton message={message} />}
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

type FailureRetryTarget =
  | { kind: "user"; message: ChatMessage }
  | { kind: "wakeup"; wakeupId: string }
  | { kind: "project_checkin" };

interface FailureRetryAction {
  kind: "user" | "wakeup" | "project_checkin";
  run: () => void | Promise<unknown>;
}

function FailureBubble({
  sessionId,
  foldKey,
  reason,
  rawError,
  timeline,
  elapsedMs,
  createdAt,
  createdWakeups,
  hideActiveWakeupTiming = false,
  agentId,
  onNewChat,
  freshContextMode = "new_chat",
  retryAction,
}: {
  sessionId?: string | null;
  foldKey: string;
  reason: string;
  rawError: string;
  timeline: ChatTimelineItem[];
  elapsedMs?: number | null;
  createdAt?: string;
  createdWakeups?: ChatWakeup[];
  hideActiveWakeupTiming?: boolean;
  agentId?: string | null;
  onNewChat?: () => void;
  freshContextMode?: "new_chat" | "project" | "in_place";
  retryAction?: FailureRetryAction;
}) {
  const { t } = useT("chat");
  const locale = useLocale();
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  const timeLabel = createdAt ? formatMessageTime(createdAt, locale) : "";
  const [open, setOpen] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(
    () => () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    },
    [],
  );

  const meta = resolveChatFailureMeta(reason);
  const isStopped = meta.category === "stopped";
  const isActionNeeded = meta.category === "action";
  const cleanedRawError = useMemo(() => formatRawErrorForDisplay(rawError), [rawError]);

  const isInPlaceFreshContext =
    meta.recovery === "new_chat" && freshContextMode !== "new_chat";
  const title = t(($) => $.message_list.failure_title[meta.copyKey]);
  const guidance = isInPlaceFreshContext
    ? freshContextMode === "project"
      ? t(($) => $.message_list.project_fresh_context_guidance)
      : t(($) => $.message_list.in_place_fresh_context_guidance)
    : t(($) => $.message_list.failure[meta.copyKey]);

  const agentSettingsHref =
    slug && navigation && agentId
      ? `${paths.workspace(slug).agentDetail(agentId)}?view=general`
      : null;

  const retryLabel = isInPlaceFreshContext
    ? t(($) => $.message_list.retry_fresh_context)
    : retryAction?.kind === "wakeup"
      ? t(($) => $.message_list.retry_report)
      : retryAction?.kind === "project_checkin"
        ? t(($) => $.message_list.retry_checkin)
        : isStopped
          ? t(($) => $.message_list.resend_action)
          : t(($) => $.message_list.retry_action);

  const handleRetry = async () => {
    if (!retryAction || retrying) return;
    setRetrying(true);
    try {
      await retryAction.run();
    } finally {
      setRetrying(false);
    }
  };

  const handleCopyRawError = async () => {
    if (!cleanedRawError) return;
    if (await copyText(cleanedRawError)) {
      setCopied(true);
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopied(false), 2000);
      toast.success(t(($) => $.message_list.copied_toast));
    } else {
      toast.error(t(($) => $.message_list.copy_failed_toast));
    }
  };

  // Avoid duplicating elapsed time when the WorkLog header above already owns it.
  const hasTimeline = timeline.length > 0;
  const elapsedLabel =
    !hasTimeline && elapsedMs != null && elapsedMs > 0
      ? t(($) => $.message_list.elapsed_meta, { elapsed: formatElapsedMs(elapsedMs) })
      : "";
  const headerMeta = [elapsedLabel, timeLabel].filter(Boolean).join(" · ");

  const hasPrimaryAgentSettings =
    meta.recovery === "agent_settings" && Boolean(agentSettingsHref);
  const hasPrimaryNewChat =
    meta.recovery === "new_chat" && !isInPlaceFreshContext && Boolean(onNewChat);
  const hasPrimaryRetry =
    (meta.recovery === "retry" || isInPlaceFreshContext) && Boolean(retryAction);
  const hasSecondaryRetry =
    !hasPrimaryRetry && meta.allowSecondaryRetry && Boolean(retryAction);
  const showActionBar =
    hasPrimaryAgentSettings ||
    hasPrimaryNewChat ||
    hasPrimaryRetry ||
    hasSecondaryRetry ||
    Boolean(cleanedRawError);

  return (
    <div className="w-full space-y-2">
      {/* Chronological order: work steps that ran before interruption sit above the outcome. */}
      {hasTimeline && (
        <TimelineView
          sessionId={sessionId}
          foldKey={foldKey}
          items={timeline}
          elapsedMs={elapsedMs}
          defaultExpanded={isStopped}
          interrupted
        />
      )}

      {isStopped ? (
        <div
          data-slot="chat-failure-bubble"
          data-failure-category="stopped"
          className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground"
        >
          <CircleSlash
            className="size-3.5 shrink-0 text-faint-foreground"
            aria-hidden="true"
          />
          <span>{t(($) => $.message_list.stopped_label)}</span>
          {headerMeta && (
            <>
              <span aria-hidden="true" className="text-faint-foreground">
                ·
              </span>
              <span className="tabular-nums text-faint-foreground">
                {headerMeta}
              </span>
            </>
          )}
          {retryAction && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={retrying}
              onClick={() => void handleRetry()}
              className="h-6 gap-1 px-1.5 text-caption text-muted-foreground hover:text-foreground"
            >
              <RotateCw
                className={cn(
                  "size-3",
                  retrying && "animate-spin motion-reduce:animate-none",
                )}
                aria-hidden="true"
              />
              <span>{retryLabel}</span>
            </Button>
          )}
        </div>
      ) : (
        <Collapsible open={open} onOpenChange={setOpen}>
          <div
            data-slot="chat-failure-bubble"
            data-failure-category={meta.category}
            className="overflow-hidden rounded-xl border border-surface-border bg-surface shadow-surface"
          >
            <div className="px-4 py-3">
              <div className="flex items-center justify-between gap-3">
                <div className="flex min-w-0 items-center gap-2">
                  <span
                    aria-hidden="true"
                    className={cn(
                      "inline-flex size-5 shrink-0 items-center justify-center rounded-md",
                      isActionNeeded
                        ? "bg-warning-soft text-warning"
                        : "bg-destructive-soft text-destructive",
                    )}
                  >
                    {isActionNeeded ? (
                      <AlertTriangle className="size-3.5" />
                    ) : (
                      <AlertCircle className="size-3.5" />
                    )}
                  </span>
                  <span className="truncate text-label font-medium text-foreground">
                    {title}
                  </span>
                </div>
                {headerMeta && (
                  <span className="shrink-0 text-micro text-faint-foreground tabular-nums">
                    {headerMeta}
                  </span>
                )}
              </div>

              <p className="mt-1.5 text-label leading-relaxed text-muted-foreground">
                {guidance}
              </p>

              {showActionBar && (
                <div className="mt-3 flex flex-wrap items-center gap-2">
                  {hasPrimaryAgentSettings && agentSettingsHref && (
                    <Button
                      variant="outline"
                      size="xs"
                      className="h-6.5 gap-1.5 px-2.5 text-caption font-medium text-foreground"
                      render={<AppLink href={agentSettingsHref} />}
                      nativeButton={false}
                    >
                      <Settings className="size-3.5" aria-hidden="true" />
                      <span>{t(($) => $.message_list.open_agent_settings)}</span>
                    </Button>
                  )}

                  {hasPrimaryNewChat && onNewChat && (
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      onClick={onNewChat}
                      className="h-6.5 gap-1.5 px-2.5 text-caption font-medium text-foreground"
                    >
                      <MessageSquarePlus className="size-3.5" aria-hidden="true" />
                      <span>{t(($) => $.message_list.start_new_chat)}</span>
                    </Button>
                  )}

                  {hasPrimaryRetry && retryAction && (
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={retrying}
                      onClick={() => void handleRetry()}
                      className="h-6.5 gap-1.5 px-2.5 text-caption font-medium text-foreground"
                    >
                      <RotateCw
                        className={cn(
                          "size-3",
                          retrying && "animate-spin motion-reduce:animate-none",
                        )}
                        aria-hidden="true"
                      />
                      <span>{retryLabel}</span>
                    </Button>
                  )}

                  {hasSecondaryRetry && retryAction && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={retrying}
                      onClick={() => void handleRetry()}
                      className="h-6.5 gap-1 px-2 text-caption text-muted-foreground hover:text-foreground"
                    >
                      <RotateCw
                        className={cn(
                          "size-3",
                          retrying && "animate-spin motion-reduce:animate-none",
                        )}
                        aria-hidden="true"
                      />
                      <span>{retryLabel}</span>
                    </Button>
                  )}

                  {cleanedRawError && (
                    <CollapsibleTrigger className="ml-auto inline-flex cursor-pointer items-center gap-1 rounded-button-sm px-1.5 py-0.5 text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid">
                      <span>
                        {open
                          ? t(($) => $.message_list.hide_details)
                          : t(($) => $.message_list.show_details)}
                      </span>
                      {open ? (
                        <ChevronDown
                          className="size-3 shrink-0 text-faint-foreground"
                          aria-hidden="true"
                        />
                      ) : (
                        <ChevronRight
                          className="size-3 shrink-0 text-faint-foreground"
                          aria-hidden="true"
                        />
                      )}
                    </CollapsibleTrigger>
                  )}
                </div>
              )}
            </div>

            {cleanedRawError && (
              <CollapsibleContent>
                <div className="border-t border-surface-border bg-muted/45 p-3">
                  <div className="mb-1.5 flex items-center justify-between gap-2">
                    <span className="text-micro font-medium text-muted-foreground">
                      {t(($) => $.message_list.raw_error_heading)}
                    </span>
                    <button
                      type="button"
                      onClick={() => void handleCopyRawError()}
                      className="inline-flex cursor-pointer items-center gap-1 rounded-button-sm px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                    >
                      <CopyCheckIcon copied={copied} />
                      <span>
                        {copied
                          ? t(($) => $.message_list.copied_toast)
                          : t(($) => $.message_list.copy_action)}
                      </span>
                    </button>
                  </div>
                  <pre className="m-0 max-h-40 overflow-auto font-mono text-caption leading-relaxed text-muted-foreground whitespace-pre-wrap break-words">
                    {cleanedRawError}
                  </pre>
                </div>
              </CollapsibleContent>
            )}
          </div>
        </Collapsible>
      )}

      {createdWakeups && (
        <ChatWakeupCards
          wakeups={createdWakeups}
          hideActiveTiming={hideActiveWakeupTiming}
        />
      )}
    </div>
  );
}

// ─── Timeline: preface + temporal-compression WorkLog + answer (U4) ──────
//
// `splitTimeline` (lib/copy-text.ts) carves the items into:
//   preface — text before the first thinking/tool item (preserved OUTSIDE the
//             WorkLog on both streaming and settle so the opening sentence
//             never vanishes when the turn completes!)
//   middle  — first → last non-text item (inclusive, may sandwich narration)
//   final   — text after the last non-text item
//
// Explicit preface/process/answer keys keep the trailing RichContent subtree
// mounted across live → persisted handoff (MUL-4922).

function TimelineView({
  sessionId,
  foldKey,
  items,
  rawTaskMessages,
  pendingTask,
  availability,
  stageLabelOverrides,
  isStreaming,
  attachments,
  phase = "settled",
  settledContent,
  elapsedMs,
  startedAt,
  hasQuickActions = false,
  sourceId,
  defaultExpanded = false,
  interrupted = false,
}: {
  sessionId?: string | null;
  foldKey: string;
  items: ChatTimelineItem[];
  rawTaskMessages?: readonly TaskMessagePayload[];
  pendingTask?: ChatPendingTask | null;
  availability?: AgentAvailability | undefined;
  stageLabelOverrides?: TaskStatusPillStageOverrides;
  isStreaming?: boolean;
  attachments?: import("@multica/core/types").Attachment[];
  phase?: "streaming" | "settled";
  settledContent?: string;
  elapsedMs?: number | null;
  startedAt?: string | null;
  hasQuickActions?: boolean;
  sourceId?: string;
  defaultExpanded?: boolean;
  interrupted?: boolean;
}) {
  if (phase === "settled" && settledContent !== undefined) {
    const { preface, middle } = splitTimeline(items);
    const { answer, stoppedNotice } = resolveSettledAnswer(settledContent, items, {
      hasQuickActions,
    });
    // Preserve preface prose outside the ThinkingStream when it is distinct
    // from the canonical settled answer (never swallow opening text on settle).
    const prefaceText = preface.map((item) => item.content ?? "").join("").trim();
    const showPrefaceOutside =
      prefaceText.length > 0 &&
      middle.length > 0 &&
      answer.trim() !== prefaceText &&
      !answer.trim().startsWith(prefaceText);

    return (
      <>
        {showPrefaceOutside && (
          <IssuePeekAnchorScope key="preface" scope="preface">
            <RichContent
              content={prefaceText}
              attachments={attachments}
              density="compact"
              phase="settled"
              className="leading-relaxed"
            />
          </IssuePeekAnchorScope>
        )}
        {middle.length > 0 && (
          <ChatThinkingStream
            key="process"
            sessionId={sessionId}
            foldKey={foldKey}
            items={middle}
            isStreaming={false}
            isActivePhase={false}
            attachments={attachments}
            phase="settled"
            elapsedMs={elapsedMs}
            defaultExpanded={defaultExpanded || Boolean(stoppedNotice)}
            interrupted={interrupted || Boolean(stoppedNotice)}
          />
        )}
        <div key="answer" data-comment-content={sourceId}>
          <RichContent
            content={answer}
            attachments={attachments}
            density="compact"
            phase="settled"
            className="leading-relaxed"
          />
        </div>
        {stoppedNotice && (
          <div className="text-caption text-muted-foreground">{stoppedNotice}</div>
        )}
      </>
    );
  }

  const { preface, middle, final } = splitTimeline(items);
  // While a tool is still running there is no trailing answer yet, so the
  // agent's latest narration is lifted out of the fold and rendered above the
  // active ThinkingStream — that is the line the user needs to act on. Earlier
  // narration stays inside the timeline as history, and once trailing text
  // starts streaming it is already `final` and shows as the answer.
  const hasFinalText = final.some((t) => (t.content ?? "").trim().length > 0);
  const { fold, narration } =
    isStreaming && !hasFinalText
      ? liftLatestNarration(middle)
      : { fold: middle, narration: [] as ChatTimelineItem[] };
  // Keep exactly one live status header at the active frontier whenever a task
  // is still running:
  //   - Before trailing text arrives (`!hasFinalText`): `key="process"` owns
  //     both pre-stream stages (queued/starting/thinking) and live steps.
  //   - Once trailing text is visible while still streaming (`hasFinalText`):
  //     any earlier process steps collapse above the text (`key="process"`),
  //     and a compact live status row (`key="live-tail"`) stays below the text
  //     so runtimes that emit commentary before tools or pause mid-answer never
  //     leave the user staring at a frozen screen with zero status.
  const showProcessStream =
    fold.length > 0 || (Boolean(isStreaming) && !hasFinalText && Boolean(pendingTask));
  const showLiveTail =
    Boolean(isStreaming) && hasFinalText && Boolean(pendingTask);
  const isProcessActive = Boolean(isStreaming && !hasFinalText);

  // Preface, fold, and lifted narration all precede a later non-text step by
  // construction (`splitTimeline`), so they are already complete even while
  // the run itself is live — passing `settled` guarantees an unclosed fence
  // inside an earlier step never stays stuck in a generating spinner. Only the
  // trailing `final` region is actively receiving streamed tokens.
  return (
    <>
      {preface.length > 0 && (
        <IssuePeekAnchorScope key="preface" scope="preface">
          <RichContent
            content={preface.map((t) => t.content ?? "").join("")}
            attachments={attachments}
            density="compact"
            phase="settled"
            className="leading-relaxed"
          />
        </IssuePeekAnchorScope>
      )}
      {narration.length > 0 && (
        // Chronological streaming order: progress narration written BEFORE the
        // currently running tool/thinking step renders above the active
        // ThinkingStream so the live execution indicator always stays at the
        // bottom frontier instead of appearing stranded above written prose.
        <IssuePeekAnchorScope key={`narration:${narration[0]!.seq}`} scope={`narration:${narration[0]!.seq}`}>
          <RichContent
            content={narration.map((t) => t.content ?? "").join("")}
            attachments={attachments}
            density="compact"
            phase="settled"
            className="leading-relaxed"
          />
        </IssuePeekAnchorScope>
      )}
      {showProcessStream && (
        <ChatThinkingStream
          key="process"
          sessionId={sessionId}
          foldKey={foldKey}
          items={fold}
          rawTaskMessages={rawTaskMessages}
          pendingTask={pendingTask}
          availability={availability}
          stageLabelOverrides={stageLabelOverrides}
          isStreaming={!!isStreaming}
          isActivePhase={isProcessActive}
          attachments={attachments}
          phase="settled"
          elapsedMs={elapsedMs}
          startedAt={startedAt}
          defaultExpanded={defaultExpanded}
          interrupted={interrupted}
        />
      )}
      {hasFinalText && (
        // Same element type as the settled answer so the handoff keeps it mounted.
        <div key="answer">
          <RichContent
            content={final.map((t) => t.content ?? "").join("")}
            attachments={attachments}
            density="compact"
            phase={phase}
            className="leading-relaxed"
          />
        </div>
      )}
      {showLiveTail && (
        <ChatThinkingStream
          key="live-tail"
          sessionId={sessionId}
          foldKey={`${foldKey}:live-tail`}
          items={[]}
          rawTaskMessages={rawTaskMessages}
          pendingTask={pendingTask}
          availability={availability}
          stageLabelOverrides={stageLabelOverrides}
          isStreaming
          isActivePhase
          startedAt={startedAt}
        />
      )}
    </>
  );
}

// ─── Shared ──────────────────────────────────────────────────────────────
