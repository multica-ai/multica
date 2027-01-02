"use client";

import {
  useState,
  useRef,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  forwardRef,
  type ComponentProps,
  type CSSProperties,
  type ReactNode,
} from "react";
import { prefersReducedMotion } from "@multica/core/appearance";
import { useWorkspaceId } from "@multica/core/hooks";
import { UI_EASE_OUT_CSS } from "@multica/ui/lib/motion";
import { useTraceIssueLabels } from "./use-trace-issue-labels";
import { Virtuoso, type VirtuosoHandle, type Components, type StateSnapshot } from "react-virtuoso";
import {
  AlertTriangle,
  ArrowDownNarrowWide,
  ArrowUpNarrowWide,
  ArrowUpRight,
  Bot,
  Brain,
  CheckCircle2,
  ChevronRight,
  CircleAlert,
  FilePen,
  FileText,
  FileX,
  Filter,
  GitBranch,
  Info,
  Loader2,
  Lock,
  MessageSquare,
  MoreHorizontal,
  Search,
  Terminal,
  Trash2,
  TriangleAlert,
  Wrench,
  X,
  XCircle,
} from "@multica/ui/icons";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { canPurgeRunLog, useCurrentMember } from "@multica/core/permissions";
import { useActorName } from "@multica/core/workspace/hooks";
import { chatKeys } from "@multica/core/chat/queries";
import { issueKeys, issueTimelineOptions } from "@multica/core/issues/queries";
import { deliveredSteersForTask, type DeliveredSteer } from "@multica/core/issues/run-steering";
import { agentTasksKeys, taskUsageOptions } from "@multica/core/agents/queries";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { Button } from "@multica/ui/components/ui/button";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuCheckboxItem,
  DropdownMenuItem,
} from "@multica/ui/components/ui/dropdown-menu";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { ActorAvatar } from "../actor-avatar";
import { PanelDisclosure } from "../../layout/panel-nav";
import { AttributionBadge } from "../../issues/components/attribution-badge";
import { plainTriggerSummary, useFormatSpend } from "../../issues/components/task-run-labels";
import { cancellationActorLabel, cancelReasonLabel, failureReasonLabel } from "../../agents/components/tabs/task-failure";
import { RichContent } from "../../rich-content";
import { api } from "@multica/core/api";
import {
  useTranscriptViewStore,
  type TranscriptFilterKey,
  type TranscriptSortDirection,
} from "@multica/core/agents/stores";
import type { TimelineEntry } from "@multica/core/types";
import type { AgentTask, Agent, AgentRuntime } from "@multica/core/types/agent";
import { resolveWorkdirCopyTarget } from "@multica/core/issues";
import { runtimeDisplayName, providerDisplayName } from "@multica/core/runtimes";
import { useCustomPricingStore } from "@multica/core/runtimes/custom-pricing-store";
import { redactSecrets } from "./redact";
import {
  createLiveEndFollow,
  FOLLOW_EDGE_THRESHOLD,
  LINE_SCROLL_PX,
} from "./transcript-follow";
import { isOutputTruncated, type TimelineItem } from "./build-timeline";
import {
  buildLanes,
  buildSteps,
  isCallStep,
  isGroupRow,
  rowCalls,
  toolKindTotals,
  type TraceCallStep,
  type TraceGroupRow,
  type TraceMessageStep,
  type TraceStep,
} from "./build-steps";
import {
  groupTranscriptSteps,
  interleaveTranscriptSteers,
  transcriptRowKey,
  type TranscriptDisplayRow,
  type TranscriptSteerStep,
  type TranscriptStep,
} from "./transcript-steers";
import { buildRunOutcome } from "./run-outcome";
import { RunFileDiffView } from "./run-file-diff-view";
import { fileChangeBodyKey, fileChangesOptions, fileChangesStatus } from "@multica/core/agents/file-changes";
import type { ReplyAnnotation } from "@multica/core/drafts/reply-annotation";
import {
  RunAnnotationBar,
  RunAnnotationsScope,
  useRunAnnotationTarget,
  useViewReply,
} from "./run-diff-annotations";
import { diffSourceUnchanged } from "./run-file-line-annotations";
import { composerFocusFor, replyFocusFor } from "../../issues/components/composer-focus";
import {
  buildWaterfallWindow,
  computeGroupSpan,
  computeStepSpans,
  findSlowestCall,
  formatLaneTotal,
  formatWaterfallTick,
  waterfallBarPosition,
  type WaterfallBarSpan,
  type WaterfallBarTone,
  type WaterfallWindow,
} from "./waterfall";
import { ContextReceiptButton } from "./context-receipt";
import {
  base64ByteLength,
  readImageResult,
  traceEventCopyText,
  traceEventDetail,
  traceEventLabel,
  traceEventSummary,
  traceToolArgSummary,
} from "./trace-event-presenter";
import type { TraceSummaryLabels } from "./trace-event-presenter";
import {
  CommandDetailSurface,
  DiffDetailSurface,
  FileWriteSurface,
  PatchDetailSurface,
  ToolDetailSurface,
} from "./detail-surfaces";
import { languageForPath } from "./diff-highlight";
import { useLocale, useT } from "../../i18n";
import { callDetailsHidden, HiddenDetails, HiddenDetailsNotice } from "./tool-details-hidden";
import {
  formatTokens,
  hasTokenFigure,
  summarizeTaskUsage,
} from "../../runtimes/utils";
import { formatBytes } from "../format-bytes";
import "../../editor/styles/code.css";
import "./task-transcript.css";

// Unified transcript waterfall surface:
//   1. Compact header: agent identity, trigger ask, run status, diagnostics.
//   2. 3-cell summary strip: duration (model/tools split), cost & tokens,
//      and a one-click jump to the slowest measured step.
//   3. Utility bar: search, inline outcome facts, filter & overflow actions.
//   4. Full-width waterfall table: every step positioned on one wall-clock
//      axis with inline dual-pane details below the active row (no right
//      drawer squeezing the list). Agent prose stays open at reading measure.

interface AgentTranscriptDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  task: AgentTask;
  items: TimelineItem[];
  /** Delivered replies already collected by the issue timeline. */
  steers?: readonly DeliveredSteer[];
  agentName: string;
  isLive?: boolean;
  /**
   * Whether focus returns to the trigger when the dialog closes. Pass `true`
   * only for a keyboard open, where the reader has no other way back.
   */
  finalFocus?: boolean;
  /** Loading/error content while the caller retrieves the transcript. */
  contentState?: React.ReactNode;
  /**
   * Optional content rendered between the summary strip and the utility bar.
   * Used by autopilot run rows to surface the inbound webhook trigger payload.
   */
  headerSlot?: React.ReactNode;
  /** Called after an admin clears this run's log, so a caller holding its own
   * copy of the timeline can drop it. */
  onTranscriptPurged?: () => void;
}

const NO_STEERS: readonly DeliveredSteer[] = [];
const NO_ITEMS: TimelineItem[] = [];
const PURGEABLE_STATUSES = new Set(["completed", "failed", "cancelled"]);

// ─── Helpers ────────────────────────────────────────────────────────────────

function formatDuration(start: string, end: string): string {
  const ms = new Date(end).getTime() - new Date(start).getTime();
  return formatElapsedMs(ms);
}

function formatElapsedMs(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  const secs = seconds % 60;
  return `${minutes}m ${secs}s`;
}

/** A step's own duration, in the compact form the right column carries. */
function formatStepDuration(ms: number): string {
  if (ms <= 0) return "—";
  if (ms < 100) return "<0.1s";
  if (ms < 1000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)}s`;
  const minutes = Math.floor(ms / 60_000);
  const seconds = Math.round((ms % 60_000) / 1000);
  return `${minutes}m ${String(seconds).padStart(2, "0")}s`;
}

/** Characters in the narrowest offset, "+00:00". */
const MIN_OFFSET_CHARS = 6;

/** Offset from the run's start, which is what a step's position means. */
function formatOffset(ms: number): string {
  const totalSeconds = Math.max(0, Math.floor(ms / 1000));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) return `+${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")}`;
  const hours = Math.floor(minutes / 60);
  return `+${hours}:${String(minutes % 60).padStart(2, "0")}:${String(seconds).padStart(2, "0")}`;
}

function formatRunTime(iso: string, locale: string): string {
  return new Date(iso).toLocaleString(locale, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function timeMs(iso: string | undefined): number | undefined {
  if (!iso) return undefined;
  const ms = new Date(iso).getTime();
  return Number.isFinite(ms) ? ms : undefined;
}

function stepFilterKey(step: TranscriptStep): TranscriptFilterKey {
  return step.kind === "call" ? `tool:${step.tool}` : step.kind;
}

/** Lowercased haystack for the in-run search. Outputs are clipped: a match
 *  past 4KB of command output is not one anybody is scanning for. */
function stepHaystack(step: TranscriptStep): string {
  if (step.kind === "steer") return step.steer.content.toLowerCase();
  if (step.kind !== "call") return (step.item.content ?? "").toLowerCase();
  const input = step.call?.input ? JSON.stringify(step.call.input) : "";
  return `${step.tool} ${input} ${(step.result?.output ?? "").slice(0, 4000)}`.toLowerCase();
}

function StepIcon({ step, className }: { step: TranscriptStep; className?: string }) {
  if (step.kind === "steer") return <MessageSquare className={className} />;
  if (!isCallStep(step)) {
    if (step.kind === "thinking") return <Brain className={className} />;
    if (step.kind === "error") return <CircleAlert className={className} />;
    if (step.kind === "notice") return <TriangleAlert className={className} />;
    return <Bot className={className} />;
  }

  // Tool names differ per provider, so the input's shape picks the glyph.
  const input = step.call?.input;
  if (input) {
    if (typeof input.command === "string") return <Terminal className={className} />;
    if (typeof input.old_string === "string" || typeof input.content === "string" || input.changes)
      return <FilePen className={className} />;
    if (typeof input.query === "string" || typeof input.pattern === "string")
      return <Search className={className} />;
    if (typeof input.file_path === "string" || typeof input.path === "string")
      return <FileText className={className} />;
  }
  return <Wrench className={className} />;
}

const WATERFALL_BAR_TONE: Record<WaterfallBarTone, string> = {
  model:
    "bg-pr-merged/14 ring-1 ring-inset ring-pr-merged/35 dark:bg-pr-merged-dark/18 dark:ring-pr-merged-dark/40",
  tool:
    "bg-chart-1/14 ring-1 ring-inset ring-chart-1/35 dark:bg-chart-1/18 dark:ring-chart-1/42",
  group:
    "bg-foreground/[0.06] ring-1 ring-inset ring-foreground/15 dark:bg-foreground/10 dark:ring-foreground/20",
  error:
    "bg-destructive/14 ring-1 ring-inset ring-destructive/40 dark:bg-destructive/22 dark:ring-destructive/50",
  running:
    "bg-info/18 ring-1 ring-inset ring-info/45 motion-safe:animate-pulse motion-reduce:animate-none",
};

const WATERFALL_BAR_ACTIVE_RING: Record<WaterfallBarTone, string> = {
  model: "ring-pr-merged/70 dark:ring-pr-merged-dark/75",
  tool: "ring-chart-1/75",
  group: "ring-foreground/35",
  error: "ring-destructive/75",
  running: "ring-info/80",
};

// ─── Run detail row (ⓘ popover) ─────────────────────────────────────────────
function RunDetailRow({
  label,
  value,
  mono,
  onCopy,
  copied,
  copyTitle,
}: {
  label: string;
  value: ReactNode;
  mono?: boolean;
  onCopy?: () => void;
  copied?: boolean;
  copyTitle?: string;
}) {
  const valueClass = cn("min-w-0 select-text break-all text-foreground", mono && "font-mono");
  if (onCopy) {
    return (
      <TooltipHint label={copyTitle}>
        <button
          type="button"
          onClick={onCopy}
          className="group -mx-1 grid w-[calc(100%+0.5rem)] grid-cols-[5.5rem_minmax(0,1fr)] items-start gap-3 rounded-xs px-1 py-0.5 text-left transition-colors hover:bg-accent/60"
        >
          <span className="text-muted-foreground">{label}</span>
          <span className="flex min-w-0 items-start gap-1.5">
            <span className={cn(valueClass, "flex-1")}>{value}</span>
            <CopyCheckIcon
              copied={Boolean(copied)}
              className="mt-0.5 h-3 w-3 shrink-0"
              copyClassName="opacity-0 group-hover:opacity-100"
            />
          </span>
        </button>
      </TooltipHint>
    );
  }
  return (
    <div className="grid grid-cols-[5.5rem_minmax(0,1fr)] items-start gap-3">
      <span className="text-muted-foreground">{label}</span>
      <span className={valueClass}>{value}</span>
    </div>
  );
}

// ─── Main dialog ────────────────────────────────────────────────────────────

const VirtuosoList = forwardRef<HTMLDivElement, React.HTMLAttributes<HTMLDivElement>>(
  function VirtuosoList(props, ref) {
    return <div ref={ref} {...props} className="divide-y divide-border/60" />;
  },
);
const LIST_COMPONENTS: Components<TranscriptDisplayRow> = { List: VirtuosoList };
const COPY_FEEDBACK_DURATION_MS = 2000;

function useCopyFeedback() {
  const [copied, setCopied] = useState(false);
  const resetTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (resetTimerRef.current !== null) {
        clearTimeout(resetTimerRef.current);
        resetTimerRef.current = null;
      }
    };
  }, []);

  const showCopied = useCallback(() => {
    if (!mountedRef.current) return;
    setCopied(true);
    if (resetTimerRef.current !== null) clearTimeout(resetTimerRef.current);
    resetTimerRef.current = setTimeout(() => {
      resetTimerRef.current = null;
      if (mountedRef.current) setCopied(false);
    }, COPY_FEEDBACK_DURATION_MS);
  }, []);

  return [copied, showCopied] as const;
}

export function AgentTranscriptDialog({
  open,
  onOpenChange,
  task,
  items: itemsProp,
  steers: steersProp,
  agentName,
  isLive = false,
  finalFocus = false,
  headerSlot,
  contentState,
  onTranscriptPurged,
}: AgentTranscriptDialogProps) {
  const { t } = useT("agents");
  const { t: tIssues } = useT("issues");
  const formatSpend = useFormatSpend();
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const { userId, role } = useCurrentMember(wsId);
  const { getActorName } = useActorName();
  const [localPurge, setLocalPurge] = useState<{ taskId: string; at: string; by: string } | null>(null);
  const purge = task.transcript_purged_at
    ? { at: task.transcript_purged_at, by: task.transcript_purged_by ?? "" }
    : localPurge?.taskId === task.id
      ? localPurge
      : null;
  const [confirmPurge, setConfirmPurge] = useState(false);
  const [purging, setPurging] = useState(false);
  const canPurge =
    !purge && !isLive && PURGEABLE_STATUSES.has(task.status) && canPurgeRunLog({ userId, role }).allowed;
  const items = purge ? NO_ITEMS : itemsProp;
  const formatText = useTraceIssueLabels(wsId, task.issue_id, items, open);
  const [selectedSeq, setSelectedSeq] = useState<number | null>(null);
  const [expandedGroups, setExpandedGroups] = useState<Set<number>>(() => new Set());
  const [query, setQuery] = useState("");
  const [liveNowMs, setLiveNowMs] = useState<number>(() => Date.now());
  const [copied, showCopied] = useCopyFeedback();
  const [copiedWorkdir, showCopiedWorkdir] = useCopyFeedback();
  const [copiedBranch, showCopiedBranch] = useCopyFeedback();
  const [filesOpen, setFilesOpen] = useState(false);
  const fileChipRef = useRef<HTMLButtonElement>(null);
  const dismissActiveComposerRef = useRef<(() => boolean) | null>(null);
  const isMobile = useIsMobile();
  // Shares the RunFileDiffView cache, so opening the panel costs no extra
  // request. The file-changes entry is state semantics, not a constant button:
  // it hides while loading (no flash) and for a run that truly changed
  // nothing, weakens for an unavailable snapshot, and goes solid for
  // collecting / partial / ready-with-files.
  const fileChangesQuery = useInfiniteQuery(
    fileChangesOptions(wsId, task.id, open),
  );
  const firstChangesPage = fileChangesQuery.data?.pages[0];
  let fileEntry: FileEntryState = { variant: "hidden" };
  if (fileChangesQuery.isPending || purge) {
    // Clearing the log deleted the run's file changes with it.
    fileEntry = { variant: "hidden" };
  } else if (fileChangesQuery.isError) {
    fileEntry = {
      variant: "muted",
      label: t(($) => $.transcript.net_chip_unavailable),
      tooltip: t(($) => $.transcript.net_error),
    };
  } else if (firstChangesPage !== undefined) {
    const status = fileChangesStatus(firstChangesPage);
    if (firstChangesPage.reason === "log_cleared") {
      fileEntry = { variant: "hidden" };
    } else if (
      firstChangesPage.detailsHidden &&
      status !== "unavailable" &&
      firstChangesPage.filesTotal > 0
    ) {
      fileEntry = { variant: "locked", filesCount: firstChangesPage.filesTotal };
    } else if (status === "unavailable") {
      fileEntry =
        firstChangesPage.reason === "legacy_no_baseline"
          ? {
              variant: "muted",
              label: t(($) => $.transcript.net_chip_legacy),
              tooltip: t(($) => $.transcript.net_legacy),
            }
          : firstChangesPage.reason === "interrupted"
            ? {
                variant: "muted",
                label: t(($) => $.transcript.net_chip_interrupted),
                tooltip: t(($) => $.transcript.net_interrupted),
              }
            : {
                variant: "muted",
                label: t(($) => $.transcript.net_chip_unavailable),
                tooltip: t(($) => $.transcript.net_unavailable),
              };
    } else if (status === "ready" && firstChangesPage.filesTotal === 0) {
      fileEntry = { variant: "hidden" };
    } else {
      const stats =
        status === "ready" &&
        firstChangesPage.filesTotal > 0 &&
        firstChangesPage.statsComplete === true &&
        firstChangesPage.insertionsTotal !== undefined &&
        firstChangesPage.deletionsTotal !== undefined
          ? {
              added: firstChangesPage.insertionsTotal,
              removed: firstChangesPage.deletionsTotal,
            }
          : undefined;
      fileEntry = {
        variant: "solid",
        collecting: status === "collecting",
        partial: status === "partial",
        filesCount: firstChangesPage.filesTotal,
        stats,
      };
    }
  }
  const [agentInfo, setAgentInfo] = useState<Agent | null>(null);
  // Notes on changed lines join the reply draft of the run's thread. No
  // target — a run with no issue, a viewer who cannot comment, hidden or
  // cleared file changes — means no line affordance at all.
  const displayAgentName = agentName || agentInfo?.name || "";
  const annotationTarget = useRunAnnotationTarget(
    task,
    displayAgentName,
    open && !purge && firstChangesPage !== undefined && !firstChangesPage.detailsHidden &&
      firstChangesPage.reason !== "log_cleared",
  );
  const closeForIssue = useCallback(() => {
    setFilesOpen(false);
    onOpenChange(false);
  }, [onOpenChange]);
  const viewReply = useViewReply(task.issue_id, closeForIssue);
  const annotationSourceChanged = (annotation: ReplyAnnotation) => {
    const anchor = annotation.diff;
    if (!anchor) return false;
    const collectionId = firstChangesPage?.collectionId ?? null;
    const file = fileChangesQuery.data?.pages
      .flatMap((page) => page.files)
      .find((candidate) => candidate.id === anchor.fileId);
    if (!diffSourceUnchanged(annotation, file, collectionId)) return true;
    return queryClient.getQueryState(fileChangeBodyKey(wsId, task.id, collectionId, anchor.fileId))?.status === "error";
  };
  const goToReply = () => {
    if (!annotationTarget) return;
    const { draftKey, issueId, replyCommentId } = annotationTarget;
    const focus = replyFocusFor(draftKey) ?? (draftKey.startsWith("new:") ? composerFocusFor(issueId) : null);
    if (!focus && replyCommentId && viewReply) {
      // The thread's reply box is not mounted (scrolled away, or another
      // page): open the thread on the issue instead.
      viewReply(replyCommentId);
      return;
    }
    closeForIssue();
    if (focus) setTimeout(focus, 0);
  };
  const [runtimeInfo, setRuntimeInfo] = useState<AgentRuntime | null>(null);
  const workdirCopyTarget = useMemo(
    () => resolveWorkdirCopyTarget([task]),
    [task],
  );
  const sortDirection = useTranscriptViewStore((s) => s.sortDirection);
  const setSortDirection = useTranscriptViewStore((s) => s.setSortDirection);
  const selectedFilterKeys = useTranscriptViewStore((s) => s.selectedFilterKeys);
  const toggleFilterKey = useTranscriptViewStore((s) => s.toggleFilterKey);
  const clearFilters = useTranscriptViewStore((s) => s.clearFilterKeys);
  const virtuosoRef = useRef<VirtuosoHandle>(null);
  const scrollerElRef = useRef<HTMLElement | null>(null);
  const savedWaterfallStateRef = useRef<{
    epoch: string;
    snapshot?: StateSnapshot;
    scrollTop: number;
  } | null>(null);
  const rowTriggerRefs = useRef(new Map<number, HTMLButtonElement>());
  const [jumpRequest, setJumpRequest] = useState<{
    seq: number;
    nonce: number;
    behavior?: "auto" | "smooth";
  } | null>(null);
  const [collapseFocusRequest, setCollapseFocusRequest] = useState<{
    seq: number;
    nonce: number;
  } | null>(null);
  const jumpFrameRef = useRef<number | null>(null);
  const followCtl = useMemo(() => createLiveEndFollow(), []);
  const detachScrollerRef = useRef<(() => void) | null>(null);

  const registerRowTrigger = useCallback((seq: number, el: HTMLButtonElement | null) => {
    if (el) rowTriggerRefs.current.set(seq, el);
    else rowTriggerRefs.current.delete(seq);
  }, []);

  const handleScrollerRef = useCallback(
    (el: HTMLElement | Window | null) => {
      detachScrollerRef.current?.();
      detachScrollerRef.current = null;
      scrollerElRef.current = null;
      if (!(el instanceof HTMLElement)) return;
      scrollerElRef.current = el;
      let inputFrame: number | null = null;
      const stageInput = (delta: number) => {
        followCtl.input(delta);
        if (inputFrame !== null) cancelAnimationFrame(inputFrame);
        inputFrame = requestAnimationFrame(() => {
          inputFrame = null;
          followCtl.endInputFrame();
        });
      };
      const onWheel = (e: WheelEvent) => {
        const scale =
          e.deltaMode === 1 ? LINE_SCROLL_PX : e.deltaMode === 2 ? el.clientHeight : 1;
        stageInput(e.deltaY * scale);
      };
      let touchId: number | null = null;
      let lastTouchY: number | null = null;
      const trackedTouch = (touches: TouchList) =>
        Array.from(touches).find((touch) => touch.identifier === touchId);
      const onTouchStart = (e: TouchEvent) => {
        if (touchId !== null) return;
        const touch = e.changedTouches[0] ?? e.touches[0];
        if (!touch) return;
        touchId = touch.identifier;
        lastTouchY = touch.clientY;
        followCtl.touchStart();
      };
      const onTouchMove = (e: TouchEvent) => {
        const touch = trackedTouch(e.touches);
        if (!touch) return;
        if (lastTouchY !== null) stageInput(lastTouchY - touch.clientY);
        lastTouchY = touch.clientY;
      };
      const onTouchEnd = (e: TouchEvent) => {
        if (touchId === null || trackedTouch(e.touches)) return;
        touchId = null;
        lastTouchY = null;
        followCtl.touchEnd();
      };
      const onKeyDown = (e: globalThis.KeyboardEvent) => {
        if (e.target !== el) return;
        if (e.key === "ArrowDown") stageInput(LINE_SCROLL_PX);
        else if (e.key === "ArrowUp") stageInput(-LINE_SCROLL_PX);
        else if (e.key === "PageDown") stageInput(el.clientHeight);
        else if (e.key === " ") stageInput(e.shiftKey ? -el.clientHeight : el.clientHeight);
        else if (e.key === "PageUp") stageInput(-el.clientHeight);
        else if (e.key === "End") followCtl.disengage();
      };
      const onPointerDown = (e: MouseEvent) => {
        followCtl.pointerDown(e.target === el);
      };
      const onPointerUp = () => {
        followCtl.pointerUp();
      };
      const onScroll = () => {
        if (followCtl.onScroll(el.scrollTop)) el.scrollTop = 0;
      };
      el.addEventListener("wheel", onWheel, { passive: true });
      el.addEventListener("touchstart", onTouchStart, { passive: true });
      el.addEventListener("touchmove", onTouchMove, { passive: true });
      el.addEventListener("touchend", onTouchEnd, { passive: true });
      el.addEventListener("touchcancel", onTouchEnd, { passive: true });
      el.addEventListener("keydown", onKeyDown);
      el.addEventListener("mousedown", onPointerDown);
      window.addEventListener("mouseup", onPointerUp, { capture: true });
      el.addEventListener("scroll", onScroll, { passive: true });
      detachScrollerRef.current = () => {
        if (scrollerElRef.current === el) scrollerElRef.current = null;
        if (inputFrame !== null) cancelAnimationFrame(inputFrame);
        followCtl.endInputFrame();
        el.removeEventListener("wheel", onWheel);
        el.removeEventListener("touchstart", onTouchStart);
        el.removeEventListener("touchmove", onTouchMove);
        el.removeEventListener("touchend", onTouchEnd);
        el.removeEventListener("touchcancel", onTouchEnd);
        el.removeEventListener("keydown", onKeyDown);
        el.removeEventListener("mousedown", onPointerDown);
        window.removeEventListener("mouseup", onPointerUp, { capture: true });
        el.removeEventListener("scroll", onScroll);
        followCtl.pointerUp();
        followCtl.touchEnd();
      };
    },
    [followCtl],
  );

  useEffect(
    () => () => {
      detachScrollerRef.current?.();
      if (jumpFrameRef.current !== null) cancelAnimationFrame(jumpFrameRef.current);
    },
    [],
  );

  useEffect(() => {
    savedWaterfallStateRef.current = null;
    setSelectedSeq(null);
    setExpandedGroups(new Set());
    setJumpRequest(null);
    setCollapseFocusRequest(null);
    setFilesOpen(false);
  }, [task.id]);

  useEffect(() => {
    if (!open || purge) {
      savedWaterfallStateRef.current = null;
      setCollapseFocusRequest(null);
      setFilesOpen(false);
    }
  }, [open, purge]);

  const { data: fetchedSteers = NO_STEERS } = useQuery({
    ...issueTimelineOptions(task.issue_id),
    enabled: open && !!task.issue_id && steersProp === undefined && !purge,
    select: useCallback((entries: TimelineEntry[]) => deliveredSteersForTask(entries, task.id), [task.id]),
  });
  const steers = purge ? NO_STEERS : steersProp ?? fetchedSteers;

  // ── Derived model ────────────────────────────────────────────────────────

  const steps = useMemo(() => buildSteps(items), [items]);
  const streamingProseSeq = useMemo(() => {
    if (!isLive) return null;
    let latest: TimelineItem | null = null;
    for (const item of items) {
      if (!latest || item.seq > latest.seq) latest = item;
    }
    return latest?.type === "text" ? latest.seq : null;
  }, [isLive, items]);
  const transcriptSteps = useMemo(() => interleaveTranscriptSteers(steps, steers), [steps, steers]);

  const filterOptions = useMemo(() => {
    const options = new Map<string, { label: string; step: TranscriptStep }>();
    for (const step of transcriptSteps) {
      const key = stepFilterKey(step);
      if (options.has(key)) continue;
      options.set(key, {
        label:
          step.kind === "steer"
            ? t(($) => $.transcript.kind_steer)
            : step.kind === "call"
              ? step.tool || t(($) => $.transcript.kind_tool)
              : traceEventLabel({ type: step.item.type, tool: step.item.tool }),
        step,
      });
    }
    return Array.from(options.entries()).sort((a, b) => a[1].label.localeCompare(b[1].label));
  }, [transcriptSteps, t]);

  const filterOptionKeys = useMemo(
    () => new Set(filterOptions.map(([value]) => value)),
    [filterOptions],
  );

  const activeFilterKeys = useMemo(
    () => selectedFilterKeys.filter((key) => filterOptionKeys.has(key)),
    [selectedFilterKeys, filterOptionKeys],
  );

  const activeFilterSet = useMemo(() => new Set(activeFilterKeys), [activeFilterKeys]);

  const trimmedQuery = query.trim().toLowerCase();

  const filteredSteps = useMemo(() => {
    if (activeFilterSet.size === 0 && trimmedQuery.length === 0) return transcriptSteps;
    return transcriptSteps.filter((step) => {
      if (activeFilterSet.size > 0 && !activeFilterSet.has(stepFilterKey(step))) return false;
      if (trimmedQuery.length > 0) {
        const author = step.kind === "steer" ? getActorName(step.steer.actorType, step.steer.actorId) : "";
        const raw = `${stepHaystack(step)} ${author.toLowerCase()}`;
        if (!raw.includes(trimmedQuery) && !formatText(raw).toLowerCase().includes(trimmedQuery)) return false;
      }
      return true;
    });
  }, [transcriptSteps, activeFilterSet, trimmedQuery, formatText, getActorName]);

  const rows = useMemo(() => groupTranscriptSteps(filteredSteps), [filteredSteps]);

  const displayRows = useMemo(
    () => (sortDirection === "newest_first" ? [...rows].reverse() : rows),
    [rows, sortDirection],
  );

  const runStart = task.started_at ?? task.dispatched_at ?? steps[0]?.startedAt;
  const runStartMs = timeMs(runStart);
  const lastStamp = useMemo(() => {
    for (let i = steps.length - 1; i >= 0; i--) {
      const step = steps[i]!;
      const stamp = step.kind === "call" ? (step.endedAt ?? step.startedAt) : step.startedAt;
      if (stamp) return stamp;
    }
    return undefined;
  }, [steps]);
  const runEnd = task.completed_at ?? lastStamp;

  const offsetChars = useMemo(() => {
    const stamps = [task.completed_at, lastStamp, ...steers.map((steer) => steer.deliveredAt)];
    const ends = stamps.flatMap((iso) => timeMs(iso ?? undefined) ?? []);
    if (runStartMs === undefined || ends.length === 0) return MIN_OFFSET_CHARS;
    return formatOffset(Math.max(...ends) - runStartMs).length;
  }, [task.completed_at, lastStamp, runStartMs, steers]);

  const liveWindowEndMs = isLive ? liveNowMs : undefined;
  const lanes = useMemo(
    () => buildLanes(steps, runStart, runEnd, liveWindowEndMs),
    [steps, runStart, runEnd, liveWindowEndMs],
  );
  const toolKinds = useMemo(
    () => toolKindTotals(steps, liveWindowEndMs),
    [steps, liveWindowEndMs],
  );
  const outcome = useMemo(() => buildRunOutcome(steps), [steps]);
  const toolDetailsHidden = useMemo(() => items.some((item) => item.detailsHidden), [items]);
  const toolDetailsRestricted = agentInfo?.tool_details_visibility === "restricted";

  const waterfallWindow = useMemo(
    () => buildWaterfallWindow(steps, runStart, runEnd, liveWindowEndMs),
    [steps, runStart, runEnd, liveWindowEndMs],
  );

  const stepSpans = useMemo(
    () => computeStepSpans(steps, waterfallWindow, isLive),
    [steps, waterfallWindow, isLive],
  );

  const slowestMatch = useMemo(() => findSlowestCall(steps), [steps]);
  const flagSlowest = Boolean(slowestMatch && slowestMatch.timedCount > 1);

  const summaryLabels = useMemo<TraceSummaryLabels>(
    () => ({
      formatText,
      morePaths: (path, extraCount) =>
        t(($) => $.transcript.patch_summary_more, { path, extra: extraCount }),
    }),
    [t, formatText],
  );

  const slowestLabel = useMemo(() => {
    if (!slowestMatch) return "";
    const step = slowestMatch.step;
    const toolName = step.tool || t(($) => $.transcript.kind_tool);
    if (callDetailsHidden(step)) return toolName;
    const summary = callSummary(step, summaryLabels);
    return summary ? `${toolName} · ${summary}` : toolName;
  }, [slowestMatch, summaryLabels, t]);

  const firstItemIndex =
    sortDirection === "newest_first" ? 1_000_000 - displayRows.length : 0;
  const listEpoch = `${task.id}:${sortDirection}:${activeFilterKeys.join(",")}:${trimmedQuery}`;
  const [chronoAtBottom, setChronoAtBottom] = useState(true);
  const chronoFollowCallback = useCallback(
    (atBottom: boolean) => (atBottom ? "auto" : false),
    [],
  );
  // Pass literal `false` whenever not actively following chronological live
  // output: react-virtuoso checks `followOutput !== false` (ignoring a
  // function's return value) before auto-scrolling on SIZE_INCREASED and
  // VIEWPORT_HEIGHT_DECREASING.
  const transcriptFollowOutput =
    isLive && sortDirection !== "newest_first" && chronoAtBottom
      ? chronoFollowCallback
      : false;

  const handleSortDirectionChange = useCallback(
    (dir: TranscriptSortDirection) => {
      if (dir === sortDirection) return;
      savedWaterfallStateRef.current = null;
      setCollapseFocusRequest(null);
      setSortDirection(dir);
      virtuosoRef.current?.scrollTo({ top: 0 });
    },
    [sortDirection, setSortDirection],
  );

  useLayoutEffect(() => {
    followCtl.setActive(isLive && sortDirection === "newest_first");
  }, [followCtl, isLive, sortDirection]);

  useLayoutEffect(() => {
    followCtl.reset();
    setChronoAtBottom(true);
  }, [followCtl, listEpoch]);

  const displayCount = displayRows.length;
  useLayoutEffect(() => {
    if (!followCtl.isFollowing()) return;
    virtuosoRef.current?.scrollToIndex({ index: 0, align: "start", behavior: "auto" });
  }, [followCtl, displayCount]);

  // Fetch agent and runtime metadata when dialog opens
  useEffect(() => {
    if (!open) return;
    let cancelled = false;

    if (task.agent_id) {
      api.getAgent(task.agent_id).then((agent) => {
        if (!cancelled) setAgentInfo(agent);
      }).catch(() => {});
    }

    if (task.runtime_id) {
      api.listRuntimes().then((runtimes) => {
        if (cancelled) return;
        const rt = runtimes.find((r) => r.id === task.runtime_id);
        if (rt) setRuntimeInfo(rt);
      }).catch(() => {});
    }

    return () => { cancelled = true; };
  }, [open, task.agent_id, task.runtime_id]);

  // Track rows that arrive live while the transcript is open
  const knownRowsRef = useRef<{ taskId: string; keys: Set<string> } | null>(null);
  const [enteringKeys, setEnteringKeys] = useState<ReadonlySet<string>>(() => new Set());
  useEffect(() => {
    if (!knownRowsRef.current || knownRowsRef.current.taskId !== task.id) {
      knownRowsRef.current = { taskId: task.id, keys: new Set(displayRows.map(transcriptRowKey)) };
      setEnteringKeys((prev) => (prev.size === 0 ? prev : new Set()));
      return;
    }
    const added: string[] = [];
    for (const row of displayRows) {
      const key = transcriptRowKey(row);
      if (!knownRowsRef.current.keys.has(key)) {
        knownRowsRef.current.keys.add(key);
        if (isLive) added.push(key);
      }
    }
    if (added.length > 0) {
      setEnteringKeys((prev) => new Set([...prev, ...added]));
    }
  }, [task.id, displayRows, isLive]);

  // Live clock for elapsed duration and running waterfall bars
  useEffect(() => {
    if (!isLive || (!task.started_at && !task.dispatched_at)) return;
    setLiveNowMs(Date.now());
    const interval = setInterval(() => setLiveNowMs(Date.now()), 1000);
    return () => clearInterval(interval);
  }, [isLive, task.started_at, task.dispatched_at]);

  const jumpTargetIndex = useMemo(() => {
    if (!jumpRequest) return -1;
    const { seq } = jumpRequest;
    const index = displayRows.findIndex(
      (row) => row.kind !== "steer" && (row.seq === seq || rowCalls(row).some((c) => c.seq === seq)),
    );
    if (index < 0) return -1;
    const targetRow = displayRows[index]!;
    if (targetRow.kind === "group" && !expandedGroups.has(targetRow.seq)) return -1;
    return index;
  }, [jumpRequest, displayRows, expandedGroups]);

  const collapseTargetIndex = useMemo(() => {
    if (!collapseFocusRequest) return -1;
    const { seq } = collapseFocusRequest;
    const index = displayRows.findIndex(
      (row) => row.kind !== "steer" && (row.seq === seq || rowCalls(row).some((c) => c.seq === seq)),
    );
    if (index < 0) return -1;
    const targetRow = displayRows[index]!;
    if (targetRow.kind === "group" && !expandedGroups.has(targetRow.seq)) return -1;
    return index;
  }, [collapseFocusRequest, displayRows, expandedGroups]);

  // Execute a jump once the target row is rendered and its enclosing group is open.
  useEffect(() => {
    if (!jumpRequest || filesOpen || jumpTargetIndex < 0) return;
    const { seq, behavior } = jumpRequest;
    const effectiveBehavior: "auto" | "smooth" =
      behavior ?? (prefersReducedMotion() ? "auto" : "smooth");
    if (jumpTargetIndex > 0) followCtl.disengage();

    const immediateTrigger = rowTriggerRefs.current.get(seq);
    let issuedScroll = false;
    let scrolledIntoView = false;
    if (immediateTrigger) {
      const immediateScroller = scrollerElRef.current;
      const noLayout =
        !immediateScroller ||
        (immediateScroller.getBoundingClientRect().height === 0 &&
          immediateTrigger.getBoundingClientRect().height === 0);
      virtuosoRef.current?.scrollToIndex({
        index: jumpTargetIndex,
        align: "center",
        behavior: effectiveBehavior,
      });
      immediateTrigger.scrollIntoView?.({
        block: "nearest",
        behavior: effectiveBehavior,
      });
      immediateTrigger.focus({ preventScroll: true });
      if (noLayout) {
        setJumpRequest(null);
        return;
      }
      issuedScroll = true;
      scrolledIntoView = true;
    }

    const requiredStableFrames = prefersReducedMotion() ? 1 : 6;
    let cancelled = false;
    let frames = 0;
    let fellBackToAuto = false;
    let idleFrames = 0;
    let stableFrames = 0;
    let lastScrollTop = scrollerElRef.current?.scrollTop ?? 0;
    let lastStableScrollTop = lastScrollTop;
    let lastTriggerTop: number | null = null;
    let abortScroller: HTMLElement | null = null;

    const cleanup = () => {
      cancelled = true;
      if (jumpFrameRef.current !== null) {
        cancelAnimationFrame(jumpFrameRef.current);
        jumpFrameRef.current = null;
      }
      window.removeEventListener("keydown", handleUserScroll, true);
      if (abortScroller) {
        abortScroller.removeEventListener("wheel", handleUserScroll);
        abortScroller.removeEventListener("touchstart", handleUserScroll);
        abortScroller.removeEventListener("pointerdown", handleUserScroll);
        abortScroller = null;
      }
    };

    const handleUserScroll = () => {
      cleanup();
      setJumpRequest(null);
    };

    const attachUserListeners = () => {
      const el = scrollerElRef.current;
      if (!el || abortScroller === el) return;
      if (abortScroller) {
        abortScroller.removeEventListener("wheel", handleUserScroll);
        abortScroller.removeEventListener("touchstart", handleUserScroll);
        abortScroller.removeEventListener("pointerdown", handleUserScroll);
      }
      abortScroller = el;
      el.addEventListener("wheel", handleUserScroll, { passive: true, once: true });
      el.addEventListener("touchstart", handleUserScroll, { passive: true, once: true });
      el.addEventListener("pointerdown", handleUserScroll, { passive: true, once: true });
    };

    const step = () => {
      jumpFrameRef.current = null;
      if (cancelled) return;
      attachUserListeners();
      const currentScroller = scrollerElRef.current;
      const trigger = rowTriggerRefs.current.get(seq);
      if (trigger && trigger.isConnected) {
        // react-virtuoso keeps rows visibility:hidden until initialItemFinalLocationReached;
        // focus() is a silent no-op until the list becomes visible.
        if (document.activeElement !== trigger) {
          trigger.focus({ preventScroll: true });
        }
        if (document.activeElement === trigger) {
          if (!scrolledIntoView) {
            scrolledIntoView = true;
            trigger.scrollIntoView?.({
              block: "nearest",
              behavior: fellBackToAuto ? "auto" : effectiveBehavior,
            });
          }
          const noLayout =
            !currentScroller ||
            (currentScroller.getBoundingClientRect().height === 0 &&
              trigger.getBoundingClientRect().height === 0);
          if (noLayout) {
            cleanup();
            setJumpRequest(null);
            return;
          }
          const scrollTop = currentScroller.scrollTop;
          const triggerTop = trigger.getBoundingClientRect().top;
          const layoutStable =
            Math.abs(scrollTop - lastStableScrollTop) < 0.5 &&
            lastTriggerTop !== null &&
            Math.abs(triggerTop - lastTriggerTop) < 0.5;
          lastStableScrollTop = scrollTop;
          lastTriggerTop = triggerTop;
          if (layoutStable) {
            stableFrames += 1;
            if (stableFrames >= requiredStableFrames) {
              cleanup();
              setJumpRequest(null);
              return;
            }
          } else {
            stableFrames = 0;
          }
        } else {
          stableFrames = 0;
        }
      } else {
        stableFrames = 0;
        lastTriggerTop = null;
        scrolledIntoView = false;
        const hasLayout = !currentScroller || currentScroller.clientHeight > 0;
        if (!issuedScroll && hasLayout && virtuosoRef.current) {
          issuedScroll = true;
          lastScrollTop = currentScroller?.scrollTop ?? 0;
          virtuosoRef.current.scrollToIndex({
            index: jumpTargetIndex,
            align: "center",
            behavior: effectiveBehavior,
          });
        } else if (issuedScroll && hasLayout) {
          const top = currentScroller?.scrollTop ?? lastScrollTop;
          if (Math.abs(top - lastScrollTop) < 1) {
            idleFrames += 1;
          } else {
            idleFrames = 0;
            lastScrollTop = top;
          }
          if (idleFrames >= 6) {
            idleFrames = 0;
            fellBackToAuto = true;
            virtuosoRef.current?.scrollToIndex({
              index: jumpTargetIndex,
              align: "center",
              behavior: "auto",
            });
          }
        }
      }

      if (++frames < 120) {
        jumpFrameRef.current = requestAnimationFrame(step);
      } else {
        cleanup();
        setJumpRequest(null);
      }
    };

    window.addEventListener("keydown", handleUserScroll, true);
    attachUserListeners();
    jumpFrameRef.current = requestAnimationFrame(step);
    return cleanup;
  }, [jumpRequest, filesOpen, jumpTargetIndex, followCtl]);

  // Keep the collapsed step scrolled into view and focused while PanelDisclosure
  // exits and react-virtuoso re-measures surrounding row heights.
  useEffect(() => {
    if (!collapseFocusRequest || filesOpen || collapseTargetIndex < 0) return;
    const { seq } = collapseFocusRequest;
    const requiredStableFrames = prefersReducedMotion() ? 2 : 8;
    let cancelled = false;
    let frameId: number | null = null;
    let frames = 0;
    let lastScrollFrame = -4;
    let stableFrames = 0;
    let lastScrollTop = scrollerElRef.current?.scrollTop ?? 0;
    let lastTriggerTop: number | null = null;
    let abortScroller: HTMLElement | null = null;

    const cleanup = () => {
      cancelled = true;
      if (frameId !== null) {
        cancelAnimationFrame(frameId);
        frameId = null;
      }
      window.removeEventListener("keydown", handleUserIntent, true);
      if (abortScroller) {
        abortScroller.removeEventListener("wheel", handleUserIntent);
        abortScroller.removeEventListener("touchstart", handleUserIntent);
        abortScroller.removeEventListener("pointerdown", handleUserIntent);
        abortScroller = null;
      }
    };

    const handleUserIntent = () => {
      cleanup();
      setCollapseFocusRequest(null);
    };

    const attachUserListeners = () => {
      const el = scrollerElRef.current;
      if (!el || abortScroller === el) return;
      if (abortScroller) {
        abortScroller.removeEventListener("wheel", handleUserIntent);
        abortScroller.removeEventListener("touchstart", handleUserIntent);
        abortScroller.removeEventListener("pointerdown", handleUserIntent);
      }
      abortScroller = el;
      el.addEventListener("wheel", handleUserIntent, { passive: true, once: true });
      el.addEventListener("touchstart", handleUserIntent, { passive: true, once: true });
      el.addEventListener("pointerdown", handleUserIntent, { passive: true, once: true });
    };

    const isTriggerInScroller = (trigger: HTMLButtonElement) => {
      const scroller = scrollerElRef.current;
      if (!scroller) return true;
      const sRect = scroller.getBoundingClientRect();
      const tRect = trigger.getBoundingClientRect();
      if (sRect.height === 0 && tRect.height === 0) return true;
      return tRect.top >= sRect.top - 1 && tRect.bottom <= sRect.bottom + 1;
    };

    const hasExitingDetails = (trigger: HTMLButtonElement) => {
      const rowEl = trigger.closest(`[data-step-row="${seq}"]`);
      return !!rowEl && rowEl.childElementCount > 1;
    };

    const step = () => {
      frameId = null;
      if (cancelled) return;
      attachUserListeners();

      const trigger = rowTriggerRefs.current.get(seq);
      const canScrollNow = frames - lastScrollFrame >= 4;
      if (!trigger || !trigger.isConnected) {
        stableFrames = 0;
        lastTriggerTop = null;
        if (canScrollNow) {
          lastScrollFrame = frames;
          if (collapseTargetIndex > 0) followCtl.disengage();
          virtuosoRef.current?.scrollToIndex({
            index: collapseTargetIndex,
            align: "center",
            behavior: "auto",
          });
        }
      } else {
        const inView = isTriggerInScroller(trigger);
        if (!inView && canScrollNow) {
          stableFrames = 0;
          lastScrollFrame = frames;
          if (collapseTargetIndex > 0) followCtl.disengage();
          virtuosoRef.current?.scrollToIndex({
            index: collapseTargetIndex,
            align: "center",
            behavior: "auto",
          });
          trigger.scrollIntoView?.({ block: "nearest", behavior: "auto" });
        }
        if (document.activeElement !== trigger) {
          trigger.focus({ preventScroll: true });
        }
        const scrollTop = scrollerElRef.current?.scrollTop ?? 0;
        const triggerTop = trigger.getBoundingClientRect().top;
        const layoutStable =
          Math.abs(scrollTop - lastScrollTop) < 0.5 &&
          (lastTriggerTop === null || Math.abs(triggerTop - lastTriggerTop) < 0.5);
        lastScrollTop = scrollTop;
        lastTriggerTop = triggerTop;

        if (document.activeElement === trigger && inView && !hasExitingDetails(trigger) && layoutStable) {
          stableFrames += 1;
          if (stableFrames >= requiredStableFrames) {
            cleanup();
            setCollapseFocusRequest(null);
            return;
          }
        } else {
          stableFrames = 0;
        }
      }

      if (++frames < 90) {
        frameId = requestAnimationFrame(step);
      } else {
        cleanup();
        setCollapseFocusRequest(null);
      }
    };

    window.addEventListener("keydown", handleUserIntent, true);
    attachUserListeners();
    frameId = requestAnimationFrame(step);
    return cleanup;
  }, [collapseFocusRequest, filesOpen, collapseTargetIndex, followCtl]);

  const handleJumpToSlowest = useCallback(() => {
    if (!slowestMatch) return;
    const targetSeq = slowestMatch.step.seq;
    const isVisibleInFiltered = filteredSteps.some(
      (step) => step.kind !== "steer" && step.seq === targetSeq,
    );
    if (!isVisibleInFiltered) {
      if (trimmedQuery.length > 0) setQuery("");
      if (activeFilterKeys.length > 0) clearFilters();
    }
    const targetGroupedRows = isVisibleInFiltered ? rows : groupTranscriptSteps(transcriptSteps);
    const parentGroup = targetGroupedRows.find(
      (row): row is TraceGroupRow =>
        row.kind === "group" && row.steps.some((call) => call.seq === targetSeq),
    );
    if (parentGroup) {
      setExpandedGroups((prev) => {
        if (prev.has(parentGroup.seq)) return prev;
        const next = new Set(prev);
        next.add(parentGroup.seq);
        return next;
      });
    }
    savedWaterfallStateRef.current = null;
    setCollapseFocusRequest(null);
    const comingFromFiles = filesOpen;
    setFilesOpen(false);
    setSelectedSeq(targetSeq);
    setJumpRequest((prev) => ({
      seq: targetSeq,
      nonce: (prev?.nonce ?? 0) + 1,
      behavior: comingFromFiles ? "auto" : undefined,
    }));
  }, [
    slowestMatch,
    filteredSteps,
    rows,
    trimmedQuery,
    activeFilterKeys,
    clearFilters,
    transcriptSteps,
    filesOpen,
  ]);

  const handleToggleSelect = useCallback((seq: number) => {
    setCollapseFocusRequest(null);
    setSelectedSeq((prev) => (prev === seq ? null : seq));
  }, []);

  const captureWaterfallScroll = useCallback(() => {
    const entry: { epoch: string; snapshot?: StateSnapshot; scrollTop: number } = {
      epoch: listEpoch,
      scrollTop: scrollerElRef.current?.scrollTop ?? 0,
    };
    savedWaterfallStateRef.current = entry;
    virtuosoRef.current?.getState((state) => {
      entry.snapshot = state;
    });
  }, [listEpoch]);

  const handleCloseFiles = useCallback(() => {
    setFilesOpen(false);
    fileChipRef.current?.focus();
  }, []);

  const handleToggleFiles = useCallback(() => {
    if (filesOpen) {
      handleCloseFiles();
      return;
    }
    captureWaterfallScroll();
    setJumpRequest(null);
    setCollapseFocusRequest(null);
    setFilesOpen(true);
  }, [filesOpen, handleCloseFiles, captureWaterfallScroll]);

  const handleCloseInlineDetails = useCallback((seq: number) => {
    savedWaterfallStateRef.current = null;
    setSelectedSeq(null);
    const trigger = rowTriggerRefs.current.get(seq);
    if (trigger) {
      trigger.focus({ preventScroll: true });
    }
    setCollapseFocusRequest((prev) => ({
      seq,
      nonce: (prev?.nonce ?? 0) + 1,
    }));
  }, []);

  const handleDialogOpenChange = useCallback<
    NonNullable<ComponentProps<typeof Dialog>["onOpenChange"]>
  >(
    (nextOpen, details) => {
      if (!nextOpen && details.reason === "escape-key" && !confirmPurge) {
        if (filesOpen && dismissActiveComposerRef.current?.()) {
          details.cancel();
          return;
        }
        if (filesOpen) {
          details.cancel();
          handleCloseFiles();
          return;
        }
        if (selectedSeq !== null) {
          details.cancel();
          handleCloseInlineDetails(selectedSeq);
          return;
        }
      }
      if (!nextOpen) setFilesOpen(false);
      onOpenChange(nextOpen);
    },
    [filesOpen, selectedSeq, confirmPurge, handleCloseFiles, handleCloseInlineDetails, onOpenChange],
  );

  const handleCopyWorkdir = useCallback(() => {
    if (!workdirCopyTarget) return;
    void copyText(workdirCopyTarget.path).then((ok) => {
      if (!ok) return;
      showCopiedWorkdir();
    });
  }, [workdirCopyTarget, showCopiedWorkdir]);

  const handleCopyBranch = useCallback(() => {
    if (!task.branch_name) return;
    void copyText(task.branch_name).then((ok) => {
      if (!ok) return;
      showCopiedBranch();
    });
  }, [task.branch_name, showCopiedBranch]);

  const handleCopyAll = useCallback(() => {
    const parts: string[] = [];
    const appendEvent = (event: TimelineItem) => parts.push(redactSecrets(traceEventCopyText(event)));
    for (const row of displayRows) {
      if (row.kind === "steer") {
        const name = getActorName(row.steer.actorType, row.steer.actorId);
        const label = tIssues(($) => $.inline_run.steer_step, { name });
        const at = timeMs(row.startedAt);
        const timestamp = at === undefined ? "" : `[${new Date(at).toISOString()}] `;
        parts.push(redactSecrets(`${timestamp}[${label}] ${row.steer.content}`));
        continue;
      }
      if (row.kind === "group") {
        for (const call of row.steps) {
          if (call.call) appendEvent(call.call);
          if (call.result) appendEvent(call.result);
        }
        continue;
      }
      if (row.kind === "call") {
        if (row.call) appendEvent(row.call);
        if (row.result) appendEvent(row.result);
        continue;
      }
      appendEvent(row.item);
    }
    const text = parts.join("\n\n");
    void copyText(text).then((ok) => {
      if (!ok) return;
      showCopied();
    });
  }, [displayRows, showCopied, getActorName, tIssues]);

  const handlePurge = useCallback(() => {
    setPurging(true);
    api
      .purgeTaskTranscript(task.id)
      .then(
        (res) => {
          setLocalPurge({
            taskId: task.id,
            at: res.transcript_purged_at ?? new Date().toISOString(),
            by: res.transcript_purged_by || (userId ?? ""),
          });
          setConfirmPurge(false);
          queryClient.setQueryData(chatKeys.taskMessages(task.id), []);
          void queryClient.invalidateQueries({ queryKey: issueKeys.tasksAll() });
          void queryClient.invalidateQueries({ queryKey: agentTasksKeys.all(wsId) });
          onTranscriptPurged?.();
          toast.success(t(($) => $.transcript.purge_done));
        },
        () => toast.error(t(($) => $.transcript.purge_failed)),
      )
      .finally(() => setPurging(false));
  }, [task.id, userId, queryClient, wsId, onTranscriptPurged, t]);

  const handleToggleGroup = useCallback((seq: number) => {
    setExpandedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(seq)) next.delete(seq);
      else next.add(seq);
      return next;
    });
  }, []);

  const liveElapsed =
    isLive && (task.started_at || task.dispatched_at)
      ? formatElapsedMs(liveNowMs - new Date(task.started_at ?? task.dispatched_at!).getTime())
      : null;

  const duration =
    task.started_at && task.completed_at
      ? formatDuration(task.started_at, task.completed_at)
      : liveElapsed ?? (waterfallWindow ? formatLaneTotal(waterfallWindow.totalMs) : null);

  const copyTranscriptLabel = copied
    ? t(($) => $.transcript.copied)
    : activeFilterKeys.length > 0 || trimmedQuery.length > 0
      ? t(($) => $.transcript.copy_filtered)
      : t(($) => $.transcript.copy_all);

  const effectiveStatus = isLive ? "running" : task.status;
  const statusBadge = (() => {
    const base = "inline-flex shrink-0 items-center gap-1.5 rounded-full px-2 py-0.5 text-caption font-medium";
    switch (effectiveStatus) {
      case "running":
        return (
          <span className={cn(base, "bg-info/15 text-info")}>
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-info motion-safe:animate-pulse motion-reduce:animate-none"
            />
            {t(($) => $.transcript.status_running)}
          </span>
        );
      case "completed":
        return (
          <span className={cn(base, "bg-success/15 text-success")}>
            <CheckCircle2 className="h-3 w-3" />
            {t(($) => $.transcript.status_completed)}
          </span>
        );
      case "failed":
        return (
          <span className={cn(base, "bg-destructive/15 text-destructive")}>
            <XCircle className="h-3 w-3" />
            {t(($) => $.transcript.status_failed)}
          </span>
        );
      case "cancelled": {
        const cancelReason = cancelReasonLabel(task, t);
        const cancelledBy = cancellationActorLabel(task, t);
        const cancelStatus = cancelReason
          ? `${cancelledBy ?? t(($) => $.transcript.status_cancelled)} · ${cancelReason}`
          : cancelledBy ?? t(($) => $.transcript.status_cancelled);
        return (
          <span
            className={cn(base, "min-w-0 max-w-[45%] bg-muted text-muted-foreground")}
            title={cancelStatus}
          >
            <XCircle className="h-3 w-3 shrink-0" />
            <span className="truncate">{cancelStatus}</span>
          </span>
        );
      }
      case "queued":
        return (
          <span className={cn(base, "bg-muted text-muted-foreground")}>
            {t(($) => $.transcript.status_queued)}
          </span>
        );
      case "dispatched":
        return (
          <span className={cn(base, "bg-info/15 text-info")}>
            {t(($) => $.transcript.status_dispatched)}
          </span>
        );
      case "waiting_local_directory":
        return (
          <span className={cn(base, "bg-muted text-muted-foreground")}>
            {t(($) => $.transcript.status_waiting)}
          </span>
        );
      default:
        return (
          <span className={cn(base, "bg-muted text-muted-foreground capitalize")}>
            {task.status}
          </span>
        );
    }
  })();

  const triggerLabel = task.parent_task_id
    ? t(($) => $.transcript.trigger_retry)
    : task.wakeup_id
      ? t(($) => $.transcript.trigger_wakeup)
      : task.kind === "comment" || task.trigger_comment_id
        ? t(($) => $.transcript.trigger_comment)
        : task.kind === "autopilot" || task.autopilot_run_id
          ? t(($) => $.transcript.trigger_autopilot)
          : task.kind === "chat" || task.chat_session_id
            ? t(($) => $.transcript.trigger_chat)
            : task.kind === "quick_create"
              ? t(($) => $.transcript.trigger_quick_create)
              : task.kind === "doc_comment" || task.doc_id
                ? t(($) => $.transcript.trigger_doc_comment)
                : task.kind === "direct"
                  ? t(($) => $.transcript.trigger_direct)
                  : t(($) => $.transcript.trigger_initial);

  const triggerText = useMemo(() => {
    if (!task.trigger_summary) return null;
    const text = plainTriggerSummary(
      task.trigger_summary,
      tIssues(($) => $.execution_log.trigger_image),
    );
    return text || null;
  }, [task.trigger_summary, tIssues]);

  const providerLabel = runtimeInfo?.provider ? transcriptProviderLabel(runtimeInfo.provider) : null;
  const createdLabel = task.created_at ? formatRunTime(task.created_at, locale) : null;
  const startedLabel = task.started_at ? formatRunTime(task.started_at, locale) : null;
  const completedLabel = task.completed_at ? formatRunTime(task.completed_at, locale) : null;
  const hasTriggeredBy = !!task.attribution?.initiator;

  useCustomPricingStore((s) => s.pricings);
  const { data: fetchedUsage } = useQuery({
    ...taskUsageOptions(wsId, task.id),
    enabled: open && !!wsId && !!task.id && task.usage === undefined,
  });
  const usage = summarizeTaskUsage(task.usage ?? fetchedUsage);

  const cacheHitPercent = useMemo(() => {
    if (!usage) return null;
    const prompt = usage.input + usage.cacheRead + usage.cacheWrite;
    if (prompt <= 0 || usage.cacheRead <= 0) return null;
    return new Intl.NumberFormat(locale, {
      style: "percent",
      maximumFractionDigits: 0,
    }).format(usage.cacheRead / prompt);
  }, [usage, locale]);

  const toolKindsTitle = useMemo(() => {
    const parts = [
      [t(($) => $.transcript.tool_kind_command), toolKinds.command],
      [t(($) => $.transcript.tool_kind_write), toolKinds.write],
      [t(($) => $.transcript.tool_kind_read), toolKinds.read],
      [t(($) => $.transcript.tool_kind_misc), toolKinds.other],
    ]
      .filter(([, ms]) => (ms as number) > 0)
      .map(([name, ms]) => `${name} ${formatLaneTotal(ms as number)}`);
    return parts.length > 0 ? parts.join(" · ") : undefined;
  }, [toolKinds, t]);

  const reasonLabel =
    task.status === "failed"
      ? failureReasonLabel(task.failure_reason, t)
      : cancelReasonLabel(task, t);

  const hasRunDetails =
    hasTriggeredBy ||
    !!triggerLabel ||
    !!runtimeInfo ||
    !!workdirCopyTarget?.relativePath ||
    !!task.branch_name ||
    !!triggerText ||
    !!reasonLabel ||
    !!task.error ||
    !!createdLabel ||
    !!startedLabel ||
    !!completedLabel ||
    !!usage;

  const activeFileEntry = fileEntry.variant === "hidden" ? null : fileEntry;
  const showFileCell = activeFileEntry !== null;
  const hasInlineOutcome =
    (!toolDetailsHidden && outcome.commandCount > 0) || Boolean(task.branch_name);

  const waterfallVars = {
    "--twf-offset": `${offsetChars}ch`,
  } as CSSProperties;

  return (
    <Dialog open={open} onOpenChange={handleDialogOpenChange}>
      <DialogContent
        className="!max-w-5xl !w-[calc(100%-4rem)] !max-h-[calc(100%-4rem)] !h-[calc(100%-4rem)] flex flex-col !p-0 !gap-0 overflow-hidden"
        showCloseButton={false}
        finalFocus={finalFocus}
      >
        <DialogTitle className="sr-only">{t(($) => $.transcript.dialog_title)}</DialogTitle>

        {/* ── Layer 1: Compact unified header ─────────────────────────── */}
        <header className="flex shrink-0 items-center gap-2 border-b border-border px-4 py-3">
          <div className="flex min-w-0 shrink-0 items-center gap-2">
            {task.agent_id ? (
              <ActorAvatar actorType="agent" actorId={task.agent_id} size="sm" enableHoverCard />
            ) : (
              <div className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-info/10 text-info">
                <Bot className="h-3 w-3" />
              </div>
            )}
            <span className="max-w-44 truncate text-body font-medium text-foreground">
              {agentName || agentInfo?.name || ""}
            </span>
          </div>

          <FactDot />

          <div className="flex min-w-0 flex-1 items-center gap-x-1.5 overflow-hidden text-caption text-muted-foreground">
            {triggerText ? (
              <span className="min-w-0 truncate text-muted-foreground" title={triggerText}>
                {triggerText}
              </span>
            ) : (
              <>
                {hasTriggeredBy && (
                  <>
                    <AttributionBadge
                      attribution={task.attribution}
                      variant="inline"
                      hideAvatar
                      className="min-w-0"
                    />
                    <FactDot />
                  </>
                )}
                <span className="shrink-0">{triggerLabel}</span>
              </>
            )}
          </div>

          {statusBadge}

          <div className="flex shrink-0 items-center gap-0.5">
            <ContextReceiptButton taskId={task.id} open={open} />
            {hasRunDetails && (
              <Popover>
                <PopoverTrigger
                  render={
                    <IconButton
                      variant="ghost"
                      size="icon-sm"
                      label={t(($) => $.transcript.run_info)}
                      tooltipSide="bottom"
                      className="text-muted-foreground"
                    />
                  }
                >
                  <Info className="h-3.5 w-3.5" />
                </PopoverTrigger>
                <PopoverContent align="end" className="w-80 max-w-[calc(100vw-2rem)] p-3">
                  <div className="mb-2 text-caption font-medium text-foreground">
                    {t(($) => $.transcript.run_info)}
                  </div>
                  <div className="space-y-1 text-caption">
                    {hasTriggeredBy && (
                      <RunDetailRow
                        label={t(($) => $.transcript.details_triggered_by)}
                        value={
                          <AttributionBadge
                            attribution={task.attribution}
                            variant="inline"
                            hideAvatar
                            className="min-w-0 text-foreground"
                          />
                        }
                      />
                    )}
                    <RunDetailRow
                      label={t(($) => $.transcript.details_source)}
                      value={triggerLabel}
                    />
                    {triggerText && (
                      <RunDetailRow
                        label={t(($) => $.transcript.trigger_text)}
                        value={triggerText}
                      />
                    )}
                    {runtimeInfo && (
                      <RunDetailRow
                        label={t(($) => $.transcript.details_runtime)}
                        value={runtimeDisplayName(runtimeInfo)}
                      />
                    )}
                    {providerLabel && (
                      <RunDetailRow label={t(($) => $.transcript.details_provider)} value={providerLabel} />
                    )}
                    {runtimeInfo && (
                      <RunDetailRow label={t(($) => $.transcript.details_mode)} value={runtimeInfo.runtime_mode} />
                    )}
                    {workdirCopyTarget?.relativePath && (
                      <RunDetailRow
                        label={
                          workdirCopyTarget.source === "durable_project_directory"
                            ? t(($) => $.transcript.details_project_directory)
                            : t(($) => $.transcript.details_workdir)
                        }
                        value={workdirCopyTarget.relativePath}
                        mono
                        onCopy={handleCopyWorkdir}
                        copied={copiedWorkdir}
                        copyTitle={
                          workdirCopyTarget.source === "durable_project_directory"
                            ? t(($) => $.transcript.copy_project_directory)
                            : t(($) => $.transcript.copy_workdir)
                        }
                      />
                    )}
                    {task.branch_name && (
                      <RunDetailRow
                        label={t(($) => $.transcript.details_branch)}
                        value={task.branch_name}
                        mono
                        onCopy={handleCopyBranch}
                        copied={copiedBranch}
                        copyTitle={t(($) => $.transcript.copy_branch)}
                      />
                    )}
                    {reasonLabel && (
                      <RunDetailRow
                        label={t(($) => $.transcript.details_reason)}
                        value={reasonLabel}
                      />
                    )}
                    {createdLabel && (
                      <RunDetailRow label={t(($) => $.transcript.details_created)} value={createdLabel} />
                    )}
                    {startedLabel && (
                      <RunDetailRow label={t(($) => $.transcript.details_started)} value={startedLabel} />
                    )}
                    {completedLabel && (
                      <RunDetailRow label={t(($) => $.transcript.details_completed)} value={completedLabel} />
                    )}
                    {task.error && (
                      <>
                        <div className="my-2 h-px bg-border" />
                        <RunDetailRow
                          label={t(($) => $.transcript.details_diagnostics)}
                          value={task.error}
                          mono
                        />
                      </>
                    )}
                    {usage && (
                      <>
                        <div className="my-2 h-px bg-border" />
                        <RunDetailRow
                          label={t(($) => $.transcript.details_input)}
                          value={formatTokens(usage.input)}
                        />
                        <RunDetailRow
                          label={t(($) => $.transcript.details_output)}
                          value={formatTokens(usage.output)}
                        />
                        {usage.cacheRead > 0 && (
                          <RunDetailRow
                            label={t(($) => $.transcript.details_cache_read)}
                            value={formatTokens(usage.cacheRead)}
                          />
                        )}
                        {usage.cacheWrite > 0 && (
                          <RunDetailRow
                            label={t(($) => $.transcript.details_cache_write)}
                            value={formatTokens(usage.cacheWrite)}
                          />
                        )}
                        <RunDetailRow
                          label={t(($) => $.transcript.details_cost)}
                          value={formatSpend(usage)}
                        />
                      </>
                    )}
                  </div>
                </PopoverContent>
              </Popover>
            )}
            <IconButton
              variant="ghost"
              size="icon-sm"
              onClick={() => onOpenChange(false)}
              label={t(($) => $.transcript.close)}
              tooltipSide="bottom"
              className="text-muted-foreground"
            >
              <X className="h-4 w-4" />
            </IconButton>
          </div>
        </header>

        {/* ── Layer 2: Summary stats strip (3 cells, or 4 with file changes) ─ */}
        <dl
          data-testid="transcript-summary-strip"
          className={cn(
            "grid shrink-0 border-b border-border",
            showFileCell
              ? "grid-cols-2 lg:grid-cols-[1fr_1.1fr_1.25fr_minmax(11rem,0.95fr)]"
              : "grid-cols-1 divide-y divide-border sm:grid-cols-[1fr_1.15fr_1.35fr] sm:divide-x sm:divide-y-0",
          )}
        >
          {/* Cell 1: Duration + model/tools split */}
          <div
            className={cn(
              "min-w-0",
              showFileCell
                ? "border-b border-r border-border px-3 py-2 sm:px-4 sm:py-3 lg:border-b-0 lg:px-5"
                : "px-4 py-3 sm:px-5",
            )}
          >
            <dt className="text-micro font-medium text-muted-foreground">
              {t(($) => $.transcript.stat_duration)}
            </dt>
            <dd className="mt-0.5 flex min-w-0 items-baseline gap-2 overflow-hidden tabular-nums">
              <span className="shrink-0 text-title-sm font-semibold text-foreground">
                {duration ?? "—"}
              </span>
              {lanes && (
                <span
                  className="min-w-0 truncate text-caption text-muted-foreground"
                  title={toolKindsTitle}
                >
                  {t(($) => $.transcript.stat_model_tool, {
                    model: formatLaneTotal(lanes.modelMs),
                    tools: formatLaneTotal(lanes.toolMs),
                  })}
                </span>
              )}
            </dd>
          </div>

          {/* Cell 2: Cost & tokens */}
          <div
            className={cn(
              "min-w-0",
              showFileCell
                ? "border-b border-border px-3 py-2 sm:px-4 sm:py-3 lg:border-b-0 lg:border-r lg:px-5"
                : "px-4 py-3 sm:px-5",
            )}
            title={usage ? t(($) => $.transcript.usage_chip_title) : undefined}
          >
            <dt className="text-micro font-medium text-muted-foreground">
              {t(($) => $.transcript.stat_usage)}
            </dt>
            <dd className="mt-0.5 flex min-w-0 items-baseline gap-2 overflow-hidden tabular-nums">
              {usage ? (
                <>
                  <span className="shrink-0 text-title-sm font-semibold text-foreground">
                    {formatSpend(usage)}
                  </span>
                  {hasTokenFigure(usage) && (
                    <span className="min-w-0 truncate text-caption text-muted-foreground">
                      {cacheHitPercent
                        ? t(($) => $.transcript.stat_tokens_cached, {
                            tokens: formatTokens(usage.tokens),
                            percent: cacheHitPercent,
                          })
                        : t(($) => $.transcript.stat_tokens_only, {
                            tokens: formatTokens(usage.tokens),
                          })}
                    </span>
                  )}
                </>
              ) : (
                <span className="text-title-sm font-semibold text-faint-foreground">—</span>
              )}
            </dd>
          </div>

          {/* Cell 3: Slowest step (one-click jump & expand) */}
          <div
            className={cn(
              "min-w-0",
              showFileCell
                ? "border-r border-border px-3 py-2 sm:px-4 sm:py-3 lg:px-5"
                : "px-4 py-3 sm:px-5",
            )}
          >
            <dt className="text-micro font-medium text-muted-foreground">
              {t(($) => $.transcript.stat_slowest)}
            </dt>
            <dd className="mt-0.5 flex min-w-0 items-baseline">
              {slowestMatch ? (
                <button
                  type="button"
                  onClick={handleJumpToSlowest}
                  aria-label={t(($) => $.transcript.jump_slowest_aria, { name: slowestLabel })}
                  className="-mx-1.5 inline-flex max-w-[calc(100%+0.75rem)] items-baseline gap-1.5 rounded-md px-1.5 py-0.5 text-left transition-colors outline-none hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <span className="min-w-0 truncate font-mono text-caption font-medium text-foreground">
                    {slowestLabel}
                  </span>
                  <span className="shrink-0 text-caption font-medium tabular-nums text-muted-foreground">
                    {formatStepDuration(slowestMatch.step.durationMs!)}
                  </span>
                  <ArrowUpRight
                    aria-hidden
                    className="size-3 shrink-0 self-center text-muted-foreground"
                  />
                </button>
              ) : (
                <span className="text-title-sm font-semibold text-faint-foreground">—</span>
              )}
            </dd>
          </div>

          {/* Cell 4: File changes entry (visible on all viewports) */}
          {activeFileEntry && (
            <div
              data-testid="transcript-file-changes-cell"
              className="min-w-0 px-3 py-2 sm:px-4 sm:py-3 lg:px-5"
            >
              <dt className="text-micro font-medium text-muted-foreground">
                {t(($) => $.transcript.stat_files)}
              </dt>
              <dd className="mt-0.5 flex min-w-0 items-center">
                <Tooltip
                  onOpenChange={(_open, details) => {
                    if (details.reason === "escape-key") details.allowPropagation();
                  }}
                >
                  <TooltipTrigger
                    render={
                      <button
                        ref={fileChipRef}
                        type="button"
                        data-testid="transcript-file-changes-chip"
                        className={cn(
                          "inline-flex max-w-full cursor-pointer items-center gap-1.5 rounded-md border bg-surface px-2 py-0.5 text-caption transition-colors outline-none hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring",
                          activeFileEntry.variant === "muted" &&
                            "border-transparent bg-transparent px-1 font-normal text-muted-foreground hover:bg-muted/60",
                          activeFileEntry.variant === "locked" && "text-muted-foreground",
                          filesOpen &&
                            "border-brand bg-brand/10 text-foreground hover:bg-brand/15",
                        )}
                        aria-pressed={filesOpen}
                        onClick={handleToggleFiles}
                      >
                        {activeFileEntry.variant === "locked" ? (
                          <Lock aria-hidden className="h-3 w-3 shrink-0" />
                        ) : activeFileEntry.variant === "solid" ? (
                          activeFileEntry.collecting ? (
                            <Loader2
                              aria-hidden
                              data-testid="file-entry-collecting-spinner"
                              className="h-3 w-3 shrink-0 animate-spin motion-reduce:animate-none text-muted-foreground"
                            />
                          ) : (
                            <FilePen
                              aria-hidden
                              className="h-3 w-3 shrink-0 text-muted-foreground"
                            />
                          )
                        ) : (
                          <FileX aria-hidden className="h-3 w-3 shrink-0" />
                        )}
                        {activeFileEntry.variant === "locked" ? (
                          <span className="min-w-0 truncate">
                            {t(($) => $.transcript.outcome_files, { count: activeFileEntry.filesCount })}
                            {" · "}
                            {t(($) => $.transcript.tool_details_hidden_value)}
                          </span>
                        ) : activeFileEntry.variant === "muted" ? (
                          <span className="min-w-0 truncate">{activeFileEntry.label}</span>
                        ) : activeFileEntry.collecting || activeFileEntry.partial ? (
                          <span className="min-w-0 truncate font-medium">
                            {t(($) => $.transcript.files_title)}
                          </span>
                        ) : (
                          <>
                            <span className="min-w-0 truncate font-medium">
                              {t(($) => $.transcript.outcome_files, {
                                count: activeFileEntry.filesCount,
                              })}
                            </span>
                            {activeFileEntry.stats && activeFileEntry.stats.added > 0 && (
                              <span className="shrink-0 tabular-nums text-success">
                                +{activeFileEntry.stats.added}
                              </span>
                            )}
                            {activeFileEntry.stats && activeFileEntry.stats.removed > 0 && (
                              <span className="shrink-0 tabular-nums text-destructive">
                                −{activeFileEntry.stats.removed}
                              </span>
                            )}
                          </>
                        )}
                        {activeFileEntry.variant === "solid" && activeFileEntry.partial && (
                          <AlertTriangle
                            aria-hidden
                            data-testid="file-entry-partial-badge"
                            className="h-3 w-3 shrink-0 text-warning"
                          />
                        )}
                      </button>
                    }
                  />
                  <TooltipContent>
                    {activeFileEntry.variant === "locked"
                      ? t(($) => $.transcript.files_hidden_body, {
                          agent: agentName || agentInfo?.name || "",
                        })
                      : activeFileEntry.variant === "muted"
                        ? activeFileEntry.tooltip
                        : activeFileEntry.collecting
                          ? t(($) => $.transcript.net_collecting)
                          : activeFileEntry.partial
                            ? t(($) => $.transcript.net_partial)
                            : filesOpen
                              ? t(($) => $.transcript.files_chip_close)
                              : t(($) => $.transcript.files_chip_open)}
                  </TooltipContent>
                </Tooltip>
              </dd>
            </div>
          )}
        </dl>

        {filesOpen ? (
          <RunAnnotationsScope
            target={annotationTarget}
            multiRoot={(firstChangesPage?.roots.length ?? 0) > 1}
            onViewReply={viewReply}
            dismissComposerRef={dismissActiveComposerRef}
          >
          {(annotationsValue) => (<>
          <RunFileDiffView
            taskId={task.id}
            agentName={displayAgentName}
            workdir={workdirCopyTarget?.path}
            runtime={runtimeInfo?.id === task.runtime_id ? runtimeInfo : null}
            onBack={handleCloseFiles}
          />
          {annotationsValue ? (
            <RunAnnotationBar
              value={annotationsValue}
              narrow={isMobile}
              sourceChanged={annotationSourceChanged}
              onGoToReply={goToReply}
            />
          ) : null}
          </>)}
          </RunAnnotationsScope>
        ) : (
        <>
        {/* ── Optional header slot (e.g. webhook payload preview) ──────── */}
        {headerSlot && (
          <div className="shrink-0 border-b border-border bg-muted/20 px-4 py-3">
            {headerSlot}
          </div>
        )}

        {/* ── Layer 3: Compact utility & inline outcome bar ───────────── */}
        <div className="flex shrink-0 items-center gap-2 border-b border-border bg-muted/25 px-4 py-1.5">
          <label className="flex h-7 min-w-0 max-w-64 flex-1 items-center gap-1.5 rounded-md bg-surface px-2.5 text-caption ring-1 ring-border">
            <Search aria-hidden className="h-3 w-3 shrink-0 text-faint-foreground" />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t(($) => $.transcript.search_placeholder)}
              aria-label={t(($) => $.transcript.search_placeholder)}
              className="min-w-0 flex-1 bg-transparent text-caption outline-none placeholder:text-faint-foreground"
            />
          </label>

          {hasInlineOutcome && (
            <div className="hidden min-w-0 flex-1 items-center gap-2 overflow-hidden text-caption text-muted-foreground md:flex">
              {!toolDetailsHidden && outcome.commandCount > 0 && (
                <span className="inline-flex shrink-0 items-center gap-1">
                  <Terminal aria-hidden className="h-3 w-3 text-faint-foreground" />
                  <span>
                    {t(($) => $.transcript.outcome_commands, { count: outcome.commandCount })}
                  </span>
                </span>
              )}
              {task.branch_name && (
                <>
                  {!toolDetailsHidden && outcome.commandCount > 0 && <FactDot />}
                  <span className="inline-flex min-w-0 items-center gap-1" title={task.branch_name}>
                    <GitBranch aria-hidden className="h-3 w-3 shrink-0 text-faint-foreground" />
                    <span className="truncate font-mono text-micro">{task.branch_name}</span>
                  </span>
                </>
              )}
            </div>
          )}

          {(toolDetailsHidden || toolDetailsRestricted) && (
            <span
              className={cn(
                "flex shrink-0 items-center gap-1 whitespace-nowrap text-caption text-muted-foreground",
                !hasInlineOutcome && "ml-auto",
              )}
            >
              <Lock aria-hidden className="h-3 w-3" />
              {toolDetailsHidden
                ? t(($) => $.transcript.tool_details_hidden_toolbar)
                : t(($) => $.transcript.tool_details_restricted_toolbar)}
              <span aria-hidden className="text-faint-foreground">·</span>
            </span>
          )}

          <span
            className={cn(
              "shrink-0 whitespace-nowrap text-caption text-muted-foreground",
              !hasInlineOutcome && !(toolDetailsHidden || toolDetailsRestricted) && "ml-auto",
            )}
          >
            {activeFilterKeys.length > 0 || trimmedQuery.length > 0
              ? t(($) => $.transcript.steps_filtered, {
                  shown: filteredSteps.length,
                  total: transcriptSteps.length,
                })
              : t(($) => $.transcript.steps_count, { count: transcriptSteps.length })}
          </span>

          {filterOptions.length > 0 && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant={activeFilterKeys.length > 0 ? "brand" : "ghost"}
                    size="sm"
                    aria-label={t(($) => $.transcript.filter)}
                    className={activeFilterKeys.length > 0 ? undefined : "text-muted-foreground"}
                  />
                }
              >
                <Filter className="h-3 w-3" />
                <span className="hidden sm:inline">{t(($) => $.transcript.filter)}</span>
                {activeFilterKeys.length > 0 && (
                  <span className="ml-0.5 rounded-full bg-brand-foreground/20 px-1.5 py-0 text-micro font-medium tabular-nums">
                    {activeFilterKeys.length}
                  </span>
                )}
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-auto">
                {filterOptions.map(([value, option]) => (
                  <DropdownMenuCheckboxItem
                    key={value}
                    checked={selectedFilterKeys.includes(value)}
                    onCheckedChange={() => toggleFilterKey(value)}
                  >
                    <span className="flex items-center gap-1.5">
                      <StepIcon
                        step={option.step}
                        className="h-3 w-3 shrink-0 text-muted-foreground"
                      />
                      {option.label}
                    </span>
                  </DropdownMenuCheckboxItem>
                ))}
                {selectedFilterKeys.length > 0 && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem onClick={clearFilters} className="text-muted-foreground">
                      {t(($) => $.transcript.clear_filters)}
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )}

          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <IconButton
                  variant="ghost"
                  size="icon-sm"
                  label={t(($) => $.transcript.more_actions)}
                  className="text-muted-foreground"
                />
              }
            >
              <MoreHorizontal className="h-3.5 w-3.5" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-56">
              <DropdownMenuItem
                onClick={() =>
                  handleSortDirectionChange(
                    sortDirection === "chronological" ? "newest_first" : "chronological",
                  )
                }
              >
                {sortDirection === "chronological" ? (
                  <ArrowUpNarrowWide className="h-3.5 w-3.5" />
                ) : (
                  <ArrowDownNarrowWide className="h-3.5 w-3.5" />
                )}
                {sortDirection === "chronological"
                  ? t(($) => $.transcript.sort_newest_first)
                  : t(($) => $.transcript.sort_chronological)}
              </DropdownMenuItem>
              <DropdownMenuItem onClick={handleCopyAll}>
                <CopyCheckIcon copied={copied} />
                {copyTranscriptLabel}
              </DropdownMenuItem>
              {canPurge && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem variant="destructive" onClick={() => setConfirmPurge(true)}>
                    <Trash2 className="h-3.5 w-3.5" />
                    {t(($) => $.transcript.purge_log)}
                  </DropdownMenuItem>
                </>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>

        {/* ── Unified Waterfall Table (full width, inline details) ─────── */}
        <div className="transcript-wf relative flex min-h-0 flex-1 flex-col" style={waterfallVars}>
          {!contentState && displayRows.length > 0 && (
            <div
              aria-hidden="true"
              data-no-track={waterfallWindow ? undefined : ""}
              className="transcript-wf-grid h-[30px] shrink-0 items-center border-b border-border bg-surface text-micro font-medium text-muted-foreground"
            >
              <span className="truncate pl-1">{t(($) => $.transcript.col_step)}</span>
              {waterfallWindow && (
                <div
                  data-waterfall-axis
                  className="transcript-wf-track-col relative h-full min-w-0"
                >
                  {waterfallWindow.ticks.map((tick, index) => {
                    const pct = (tick / waterfallWindow.totalMs) * 100;
                    const isLast = index === waterfallWindow.ticks.length - 1;
                    return (
                      <span
                        key={tick}
                        className={cn(
                          "absolute inset-y-0",
                          !(isLast && pct >= 99.5) && (tick === 0 ? "border-l border-foreground/10" : "border-l border-border"),
                        )}
                        style={{ left: `${pct}%` }}
                      >
                        <span
                          className={cn(
                            "absolute top-1/2 -translate-y-1/2 whitespace-nowrap text-micro font-normal tabular-nums text-muted-foreground",
                            isLast ? "-translate-x-full pr-1" : "pl-1.5",
                          )}
                        >
                          {formatWaterfallTick(tick)}
                        </span>
                      </span>
                    );
                  })}
                </div>
              )}
              <span className="text-right">{t(($) => $.transcript.col_offset)}</span>
              <span className="text-right">{t(($) => $.transcript.col_duration)}</span>
            </div>
          )}

          <div className="relative min-h-0 flex-1">
            {contentState ? (
              <div className="flex h-full items-center justify-center p-4">{contentState}</div>
            ) : displayRows.length === 0 ? (
              <div className="flex h-full items-center justify-center text-body text-muted-foreground">
                {isLive && transcriptSteps.length === 0 ? (
                  <div className="flex items-center gap-2">
                    <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" />
                    {t(($) => $.transcript.waiting_events)}
                  </div>
                ) : purge ? (
                  <div className="flex items-center gap-2">
                    <Trash2 aria-hidden className="h-4 w-4" />
                    {t(($) => $.transcript.purged_by, {
                      name: getActorName("member", purge.by),
                      time: formatRunTime(purge.at, locale),
                    })}
                  </div>
                ) : transcriptSteps.length === 0 ? (
                  t(($) => $.transcript.no_data)
                ) : (
                  t(($) => $.transcript.no_matches)
                )}
              </div>
            ) : (
              (() => {
                const restorableWaterfallState =
                  jumpTargetIndex < 0 && savedWaterfallStateRef.current?.epoch === listEpoch
                    ? savedWaterfallStateRef.current
                    : null;
                const virtuosoInitialProps = restorableWaterfallState?.snapshot
                  ? { restoreStateFrom: restorableWaterfallState.snapshot }
                  : restorableWaterfallState && restorableWaterfallState.scrollTop > 0
                    ? {
                        initialScrollTop: restorableWaterfallState.scrollTop,
                        initialTopMostItemIndex: 0 as const,
                      }
                    : {
                        initialTopMostItemIndex:
                          jumpTargetIndex >= 0
                            ? { index: jumpTargetIndex, align: "center" as const }
                            : isLive && sortDirection !== "newest_first"
                              ? { index: "LAST" as const, align: "end" as const }
                              : (0 as const),
                      };
                return (
              <Virtuoso
                key={listEpoch}
                ref={virtuosoRef}
                style={{ height: "100%" }}
                data={displayRows}
                firstItemIndex={firstItemIndex}
                {...virtuosoInitialProps}
                followOutput={transcriptFollowOutput}
                atBottomThreshold={FOLLOW_EDGE_THRESHOLD}
                atBottomStateChange={setChronoAtBottom}
                atTopThreshold={FOLLOW_EDGE_THRESHOLD}
                atTopStateChange={(atTop) => followCtl.onAtEdgeChange(atTop)}
                scrollerRef={handleScrollerRef}
                computeItemKey={(_, row) => transcriptRowKey(row)}
                components={LIST_COMPONENTS}
                itemContent={(_, row) => (
                  <TranscriptRow
                    row={row}
                    summaryLabels={summaryLabels}
                    runStartMs={runStartMs}
                    offsetChars={offsetChars}
                    waterfallWindow={waterfallWindow}
                    stepSpans={stepSpans}
                    slowestSeq={flagSlowest ? slowestMatch?.step.seq ?? null : null}
                    isLive={isLive}
                    streamingProseSeq={streamingProseSeq}
                    entering={isLive && enteringKeys.has(transcriptRowKey(row))}
                    selectedSeq={selectedSeq}
                    expanded={row.kind === "group" && expandedGroups.has(row.seq)}
                    onToggleGroup={handleToggleGroup}
                    onToggleSelect={handleToggleSelect}
                    onCloseInlineDetails={handleCloseInlineDetails}
                    registerRowTrigger={registerRowTrigger}
                  />
                )}
              />
                );
              })()
            )}
          </div>
        </div>
        </>
        )}

        <AlertDialog open={confirmPurge} onOpenChange={(next) => !purging && setConfirmPurge(next)}>
          <AlertDialogContent className="sm:max-w-md">
            <AlertDialogHeader>
              <AlertDialogTitle>{t(($) => $.transcript.purge_confirm_title)}</AlertDialogTitle>
              <AlertDialogDescription>{t(($) => $.transcript.purge_confirm_body)}</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel disabled={purging}>{t(($) => $.transcript.purge_cancel)}</AlertDialogCancel>
              <AlertDialogAction variant="destructive" disabled={purging} aria-busy={purging} onClick={handlePurge}>
                {purging && <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />}
                {t(($) => $.transcript.purge_confirm_action)}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </DialogContent>
    </Dialog>
  );
}

const TRANSCRIPT_PROVIDER_LABELS: Record<string, string> = {
  claude: "Claude Code",
  "claude-code": "Claude Code",
};

function transcriptProviderLabel(provider: string): string {
  return TRANSCRIPT_PROVIDER_LABELS[provider.toLowerCase()] ?? providerDisplayName(provider);
}

type FileEntryState =
  | { variant: "hidden" }
  | { variant: "locked"; filesCount: number }
  | {
      variant: "solid";
      collecting: boolean;
      partial: boolean;
      filesCount: number;
      stats?: { added: number; removed: number };
    }
  | { variant: "muted"; label: ReactNode; tooltip: ReactNode };

function FactDot() {
  return (
    <span aria-hidden className="shrink-0 text-faint-foreground">
      ·
    </span>
  );
}

// ─── Rows ───────────────────────────────────────────────────────────────────

interface TranscriptRowProps {
  summaryLabels: TraceSummaryLabels;
  row: TranscriptDisplayRow;
  runStartMs?: number;
  offsetChars: number;
  waterfallWindow: WaterfallWindow | null;
  stepSpans: ReadonlyMap<number, WaterfallBarSpan>;
  slowestSeq: number | null;
  isLive: boolean;
  streamingProseSeq: number | null;
  entering?: boolean;
  selectedSeq: number | null;
  expanded: boolean;
  onToggleGroup: (seq: number) => void;
  onToggleSelect: (seq: number) => void;
  onCloseInlineDetails: (seq: number) => void;
  registerRowTrigger: (seq: number, el: HTMLButtonElement | null) => void;
}

function TranscriptRow(props: TranscriptRowProps) {
  const { row, entering } = props;
  const rowRef = useRef<HTMLDivElement>(null);
  const animatedRef = useRef(false);
  useLayoutEffect(() => {
    if (!entering || animatedRef.current) return;
    animatedRef.current = true;
    const el = rowRef.current;
    if (!el || typeof el.animate !== "function" || prefersReducedMotion()) return;
    const anim = el.animate(
      [{ opacity: 0, transform: "translateY(3px)" }, { opacity: 1, transform: "translateY(0)" }],
      { duration: 140, easing: UI_EASE_OUT_CSS },
    );
    return () => { anim.cancel(); };
  }, [entering]);

  const content =
    row.kind === "steer" ? (
      <SteerRow {...props} row={row} />
    ) : isGroupRow(row) ? (
      <GroupRow {...props} row={row} />
    ) : !isCallStep(row) && (row.kind === "text" || row.kind === "notice") ? (
      <ProseRow {...props} row={row} />
    ) : (
      <StepRow {...props} row={row} depth={0} />
    );
  return entering ? <div ref={rowRef}>{content}</div> : content;
}

function SteerRow({ row, runStartMs, offsetChars }: TranscriptRowProps & { row: TranscriptSteerStep }) {
  const { t } = useT("issues");
  const locale = useLocale();
  const { getActorName } = useActorName();
  const name = getActorName(row.steer.actorType, row.steer.actorId);
  return (
    <div
      data-steer-comment={row.steer.id}
      className="relative z-10 flex items-start gap-2 bg-surface px-4 py-3"
    >
      <OffsetCell startedAt={row.startedAt} runStartMs={runStartMs} chars={offsetChars} />
      <MessageSquare aria-hidden className="mt-1 h-3 w-3 shrink-0 text-muted-foreground" />
      <div className="min-w-0 flex-1 pr-2">
        <div className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-caption text-muted-foreground">
          <span className="font-medium text-foreground">{t(($) => $.inline_run.steer_step, { name })}</span>
          <span>{t(($) => $.inline_run.steer_step_read)}</span>
          <time dateTime={row.startedAt}>{formatRunTime(row.startedAt, locale)}</time>
        </div>
        <RichContent content={row.steer.content} density="compact" className="transcript-prose max-w-[62rem]" />
      </div>
    </div>
  );
}

function OffsetCell({
  startedAt,
  runStartMs,
  chars,
}: {
  startedAt?: string;
  runStartMs?: number;
  chars: number;
}) {
  const locale = useLocale();
  const at = timeMs(startedAt);
  const label = at !== undefined && runStartMs !== undefined ? formatOffset(at - runStartMs) : "";
  return (
    <span
      className="min-w-11 shrink-0 text-right font-mono text-micro tabular-nums text-faint-foreground"
      style={{ width: `${chars}ch` }}
      title={startedAt ? new Date(startedAt).toLocaleString(locale) : undefined}
    >
      {label}
    </span>
  );
}

function DurationCell({
  ms,
  pending,
  emphasize,
  destructive,
}: {
  ms?: number;
  pending?: boolean;
  emphasize?: boolean;
  destructive?: boolean;
}) {
  const { t } = useT("agents");
  if (pending) {
    return (
      <span
        className="flex items-center justify-end text-micro text-info"
        title={t(($) => $.transcript.step_running)}
      >
        <Loader2 aria-hidden className="h-3 w-3 animate-spin motion-reduce:animate-none" />
        <span className="sr-only">{t(($) => $.transcript.step_running)}</span>
      </span>
    );
  }
  if (ms === undefined) return <span className="text-right font-mono text-micro text-faint-foreground" />;
  return (
    <StepDuration
      ms={ms}
      unknownLabel={t(($) => $.transcript.step_duration_unknown)}
      className={cn(
        "text-right font-mono text-micro tabular-nums",
        destructive
          ? "font-medium text-destructive"
          : emphasize
            ? "font-medium text-foreground"
            : "text-muted-foreground",
      )}
    />
  );
}

function StepDuration({
  ms,
  unknownLabel,
  className,
}: {
  ms: number;
  unknownLabel: string;
  className?: string;
}) {
  const unknown = ms <= 0;
  return (
    <span className={className} title={unknown ? unknownLabel : undefined}>
      <span aria-hidden={unknown || undefined}>{formatStepDuration(ms)}</span>
      {unknown && <span className="sr-only">{unknownLabel}</span>}
    </span>
  );
}

function StepKindChip({
  step,
  neutral = false,
}: {
  step: TranscriptStep;
  neutral?: boolean;
}) {
  const iconTone = neutral
    ? "text-muted-foreground"
    : step.kind === "error"
      ? "text-destructive"
      : step.kind === "thinking"
        ? "text-pr-merged dark:text-pr-merged-dark"
        : "text-chart-1";
  return (
    <span className="mr-2 inline-flex size-5 shrink-0 items-center justify-center rounded-sm bg-surface ring-1 ring-border shadow-surface">
      <StepIcon step={step} className={cn("h-3 w-3 shrink-0", iconTone)} />
    </span>
  );
}

function WaterfallBarTrack({
  span,
  window,
  active,
}: {
  span?: WaterfallBarSpan | null;
  window: WaterfallWindow;
  active?: boolean;
}) {
  return (
    <div aria-hidden="true" className="transcript-wf-track-col relative h-full min-w-0">
      {window.ticks.map((tick, index) => {
        const pct = (tick / window.totalMs) * 100;
        const isLast = index === window.ticks.length - 1;
        if (isLast && pct >= 99.5) return null;
        return (
          <span
            key={tick}
            className={cn(
              "pointer-events-none absolute inset-y-0 w-px",
              tick === 0 ? "bg-foreground/10" : "bg-border",
            )}
            style={{ left: `${pct}%` }}
          />
        );
      })}
      {span && (
        <span
          className={cn(
            "absolute top-1/2 h-[14px] -translate-y-1/2 rounded-sm transition-shadow duration-150",
            WATERFALL_BAR_TONE[span.tone],
            active && WATERFALL_BAR_ACTIVE_RING[span.tone],
          )}
          style={waterfallBarPosition(span, window.totalMs)}
        />
      )}
    </div>
  );
}

/**
 * Agent prose and runtime notices stay open at full reading measure on an
 * opaque surface; the icon and colour tell who is talking.
 * Offset aligns to the right so the narrative aligns with the step list's left edge.
 */
function ProseRow({
  row,
  runStartMs,
  offsetChars,
  streamingProseSeq,
}: TranscriptRowProps & { row: TraceMessageStep }) {
  const { t } = useT("agents");
  const notice = row.kind === "notice";
  return (
    <div className="group flex items-start gap-2 bg-surface px-4 py-3">
      <span aria-hidden className={cn("mt-1 w-0.5 self-stretch rounded-full", notice ? "bg-warning" : "bg-success")} />
      <StepIcon step={row} className={cn("mt-1 h-3 w-3 shrink-0", notice ? "text-warning" : "text-success")} />
      <div className="min-w-0 flex-1 pr-2">
        {notice && <span className="sr-only">{t(($) => $.transcript.kind_notice)}</span>}
        <RichContent
          content={row.item.content ?? ""}
          density="compact"
          phase={streamingProseSeq !== null && row.seq === streamingProseSeq ? "streaming" : "settled"}
          className="transcript-prose max-w-[62rem]"
        />
      </div>
      <OffsetCell startedAt={row.startedAt} runStartMs={runStartMs} chars={offsetChars} />
    </div>
  );
}

/** One call, thinking block, or error row with its bar and inline accordion. */
function StepRow({
  row,
  depth,
  summaryLabels,
  runStartMs,
  offsetChars,
  waterfallWindow,
  stepSpans,
  slowestSeq,
  isLive,
  selectedSeq,
  onToggleSelect,
  onCloseInlineDetails,
  registerRowTrigger,
}: Omit<TranscriptRowProps, "row"> & { row: TraceStep; depth: number }) {
  const { t } = useT("agents");
  const detailsId = useId();
  const call = isCallStep(row) ? row : null;
  const label = call
    ? call.tool || t(($) => $.transcript.kind_tool)
    : row.kind === "thinking"
      ? t(($) => $.transcript.kind_thinking)
      : t(($) => $.transcript.kind_error);
  const summary = call
    ? callSummary(call, summaryLabels)
    : firstLineOf((row as TraceMessageStep).item.content);
  const pending = call !== null && isLive && !call.result;
  const selected = selectedSeq === row.seq;
  const isSlowest = slowestSeq !== null && slowestSeq === row.seq;
  const span = stepSpans.get(row.seq);

  return (
    <div data-step-row={row.seq}>
      <button
        ref={(el) => registerRowTrigger(row.seq, el)}
        type="button"
        onClick={() => onToggleSelect(row.seq)}
        aria-expanded={selected}
        aria-controls={selected ? detailsId : undefined}
        aria-current={selected ? "true" : undefined}
        data-no-track={waterfallWindow ? undefined : ""}
        className={cn(
          "transcript-wf-grid group/row relative h-[34px] w-full items-center text-left transition-colors outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
          selected
            ? "z-10 bg-surface-selected/75"
            : row.kind === "error"
              ? "bg-destructive/5 hover:bg-destructive/10"
              : "hover:bg-surface-hover/65",
        )}
      >
        {/* Name cell with optional tree guide */}
        <div className="flex h-full min-w-0 items-center">
          {depth > 0 && (
            <span
              aria-hidden="true"
              className="h-full shrink-0"
              style={{
                width: `${depth * 18}px`,
                backgroundImage:
                  "repeating-linear-gradient(90deg, transparent 0 8px, var(--border) 8px 9px, transparent 9px 18px)",
              }}
            />
          )}
          <span
            aria-hidden="true"
            className="mr-1 inline-flex size-4 shrink-0 items-center justify-center text-faint-foreground"
          />
          <StepKindChip step={row} />
          <span className="flex min-w-0 flex-1 items-baseline gap-1.5 overflow-hidden">
            <span
              className={cn(
                "max-w-[60%] shrink-0 truncate text-caption font-medium",
                row.kind === "error" ? "text-destructive" : "text-foreground",
              )}
            >
              {label}
            </span>
            <span
              className={cn(
                "min-w-0 flex-1 truncate text-micro text-muted-foreground",
                call && "font-mono",
              )}
            >
              {call && callDetailsHidden(call) ? <HiddenDetails /> : summary}
            </span>
          </span>
          {isSlowest && (
            <span className="ml-1.5 inline-flex h-4 shrink-0 items-center rounded-xs bg-warning/18 px-1.5 text-[10px] font-medium text-foreground ring-1 ring-inset ring-warning/35 dark:bg-warning/20 dark:text-warning">
              {t(($) => $.transcript.badge_slowest)}
            </span>
          )}
          {row.kind === "error" && (
            <CircleAlert aria-hidden className="ml-1.5 size-3.5 shrink-0 text-destructive" />
          )}
        </div>

        {/* Waterfall bar */}
        {waterfallWindow && (
          <WaterfallBarTrack
            span={span}
            window={waterfallWindow}
            active={selected}
          />
        )}

        {/* Offset & Duration */}
        <OffsetCell startedAt={row.startedAt} runStartMs={runStartMs} chars={offsetChars} />
        <DurationCell
          ms={call?.durationMs}
          pending={pending}
          emphasize={isSlowest}
          destructive={row.kind === "error"}
        />
      </button>

      <PanelDisclosure open={selected} id={detailsId}>
        <StepInlineDetails
          step={row}
          depth={depth}
          runStartMs={runStartMs}
          onClose={() => onCloseInlineDetails(row.seq)}
        />
      </PanelDisclosure>
    </div>
  );
}

/** Consecutive same-tool calls, folded to one row with tree expansion. */
function GroupRow(props: TranscriptRowProps & { row: TraceGroupRow }) {
  const {
    row,
    summaryLabels,
    runStartMs,
    offsetChars,
    waterfallWindow,
    isLive,
    selectedSeq,
    expanded,
    onToggleGroup,
  } = props;
  const { t } = useT("agents");
  const groupContentId = useId();
  const hasSelectedChild = selectedSeq !== null && row.steps.some((s) => s.seq === selectedSeq);
  const groupSpan = computeGroupSpan(row, waterfallWindow, isLive);
  const firstStep = row.steps[0]!;

  return (
    <div data-group-row={row.seq} className={cn(hasSelectedChild && "bg-surface-selected/25")}>
      <button
        type="button"
        onClick={() => onToggleGroup(row.seq)}
        aria-expanded={expanded}
        aria-controls={expanded ? groupContentId : undefined}
        data-no-track={waterfallWindow ? undefined : ""}
        className="transcript-wf-grid group/row relative h-[34px] w-full items-center text-left transition-colors outline-none hover:bg-surface-hover/65 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <div className="flex h-full min-w-0 items-center">
          <span
            aria-hidden="true"
            className="mr-1 inline-flex size-4 shrink-0 items-center justify-center rounded-xs text-faint-foreground transition-colors group-hover/row:text-foreground"
          >
            <ChevronRight
              className={cn(
                "h-3 w-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                expanded && "rotate-90",
              )}
            />
          </span>
          <StepKindChip step={firstStep} neutral />
          <span className="flex min-w-0 flex-1 items-baseline gap-1.5 overflow-hidden">
            <span className="max-w-[60%] shrink-0 truncate text-caption font-medium text-foreground">
              {row.tool}
            </span>
            <span className="min-w-0 flex-1 truncate font-mono text-micro text-muted-foreground">
              {callDetailsHidden(firstStep) ? (
                <HiddenDetails />
              ) : (
                callSummary(firstStep, summaryLabels)
              )}
            </span>
          </span>
          <span className="ml-1.5 inline-flex h-[18px] shrink-0 items-center rounded-xs bg-muted px-1.5 text-[10px] font-medium tabular-nums text-muted-foreground">
            +{row.steps.length}
            <span className="sr-only">
              {" "}
              {t(($) => $.transcript.group_calls, { count: row.steps.length })}
            </span>
          </span>
        </div>

        {waterfallWindow && (
          <WaterfallBarTrack
            span={groupSpan}
            window={waterfallWindow}
            active={expanded}
          />
        )}

        <OffsetCell startedAt={row.startedAt} runStartMs={runStartMs} chars={offsetChars} />
        <DurationCell ms={row.durationMs} />
      </button>

      <PanelDisclosure open={expanded} id={groupContentId}>
        <div className="divide-y divide-border/40 border-t border-border/50">
          {row.steps.map((step) => (
            <StepRow key={step.seq} {...props} row={step} depth={1} />
          ))}
        </div>
      </PanelDisclosure>
    </div>
  );
}

function callSummary(step: TraceCallStep, labels: TraceSummaryLabels): string {
  if (step.call) {
    const summary = traceToolArgSummary(step.call.input, labels);
    if (summary) return summary;
  }
  if (!step.result) return "";
  if (readImageResult(step.result.output)) return "";
  return traceEventSummary({ type: "tool_result", output: step.result.output }, labels);
}

function firstLineOf(value: string | undefined): string {
  return value?.split("\n").find((line) => line.trim().length > 0) ?? "";
}

// ─── Inline step details (replaces right-side drawer) ──────────────────────

function StepInlineDetails({
  step,
  depth,
  runStartMs,
  onClose,
}: {
  step: TraceStep;
  depth: number;
  runStartMs?: number;
  onClose: () => void;
}) {
  const { t } = useT("agents");
  const [copied, showCopied] = useCopyFeedback();

  const at = timeMs(step.startedAt);
  const offset = at !== undefined && runStartMs !== undefined ? formatOffset(at - runStartMs) : null;

  const call = isCallStep(step) ? step : null;
  const message = call ? null : (step as TraceMessageStep);
  const detailsHidden = call !== null && callDetailsHidden(call);

  const handleCopy = useCallback(() => {
    const parts: string[] = [];
    if (call) {
      if (call.call) parts.push(traceEventCopyText(call.call));
      if (call.result) parts.push(traceEventCopyText(call.result));
    } else if (message) {
      parts.push(traceEventCopyText(message.item));
    }
    void copyText(redactSecrets(parts.join("\n\n"))).then((ok) => {
      if (!ok) return;
      showCopied();
    });
  }, [call, message, showCopied]);

  const title = call
    ? call.tool || t(($) => $.transcript.kind_tool)
    : step.kind === "thinking"
      ? t(($) => $.transcript.kind_thinking)
      : step.kind === "text"
        ? t(($) => $.transcript.kind_text)
        : t(($) => $.transcript.kind_error);

  const hasDualPane = Boolean(call && !detailsHidden && call.call && call.result);

  return (
    <div
      role="region"
      aria-label={title}
      data-step-details=""
      className="relative z-10 border-t border-border/70 bg-page-canvas px-4 py-3"
      style={{ paddingLeft: `${depth > 0 ? 54 : 36}px` }}
    >
      {depth > 0 && (
        <span
          aria-hidden="true"
          className="pointer-events-none absolute inset-y-0 left-[24px] w-px bg-border"
        />
      )}

      {/* Detail header strip */}
      <div className="mb-2 flex items-center gap-2">
        <StepIcon step={step} className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
        <h3 className="min-w-0 truncate text-caption font-semibold text-foreground">{title}</h3>
        <span className="flex flex-1 items-center gap-1.5 whitespace-nowrap text-micro text-muted-foreground">
          {offset && <span className="font-mono tabular-nums">{offset}</span>}
          {call?.durationMs !== undefined && (
            <>
              <FactDot />
              <StepDuration
                ms={call.durationMs}
                unknownLabel={t(($) => $.transcript.step_duration_unknown)}
                className="font-mono tabular-nums"
              />
            </>
          )}
        </span>
        {!detailsHidden && (
          <IconButton
            variant="ghost"
            size="icon-xs"
            onClick={handleCopy}
            label={t(($) => $.transcript.copy_step)}
            tooltipSide="bottom"
            className="shrink-0 text-muted-foreground"
          >
            <CopyCheckIcon copied={copied} />
          </IconButton>
        )}
        <IconButton
          variant="ghost"
          size="icon-xs"
          onClick={onClose}
          label={t(($) => $.transcript.close_step)}
          tooltipSide="bottom"
          className="shrink-0 text-muted-foreground"
        >
          <X className="h-3.5 w-3.5" />
        </IconButton>
      </div>

      {/* Detail body: dual-pane card grid when both input & result exist */}
      {detailsHidden ? (
        <div className="flex flex-col items-center gap-1.5 rounded-lg bg-surface px-6 py-8 text-center ring-1 ring-border shadow-surface">
          <Lock aria-hidden className="mb-1 h-4 w-4 text-faint-foreground" />
          <HiddenDetailsNotice className="contents" />
        </div>
      ) : call ? (
        <div className={cn("grid gap-3", hasDualPane ? "grid-cols-1 lg:grid-cols-2" : "grid-cols-1")}>
          {call.call && (
            <InlineDetailCard label={t(($) => $.transcript.step_input)}>
              <StepBody item={call.call} />
            </InlineDetailCard>
          )}
          {call.result && (
            <InlineDetailCard label={t(($) => $.transcript.step_result)}>
              <StepBody item={call.result} />
            </InlineDetailCard>
          )}
        </div>
      ) : (
        <InlineDetailCard label={title}>
          <ToolDetailSurface text={redactSecrets(message?.item.content ?? "")} />
        </InlineDetailCard>
      )}
    </div>
  );
}

function InlineDetailCard({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <section className="min-w-0 overflow-hidden rounded-lg bg-surface ring-1 ring-border shadow-surface">
      <div className="border-b border-border/60 px-3 py-1.5 text-micro font-medium uppercase tracking-wide text-muted-foreground">
        {label}
      </div>
      <div className="px-1 py-1.5">{children}</div>
    </section>
  );
}

// ─── Payload renderer (shared with inline-comment-run) ──────────────────────

const DISPLAY_CLIP_CHARS = 8000;

export function StepBody({ item }: { item: TimelineItem }) {
  const { t } = useT("agents");
  const detail = useMemo(() => traceEventDetail(item), [item]);
  const image = useMemo(() => readImageResult(item.output), [item.output]);
  const note = isOutputTruncated(item) ? t(($) => $.transcript.output_truncated_note) : undefined;

  if (image) {
    return (
      <figure className="px-2 py-1">
        <img
          src={`data:${image.mediaType};base64,${image.base64}`}
          alt={t(($) => $.transcript.image_result)}
          className="max-h-80 w-full rounded-md border object-contain"
        />
        <figcaption className="pt-1 text-micro text-faint-foreground">
          {t(($) => $.transcript.image_result)} · {formatBytes(base64ByteLength(image.base64))}
        </figcaption>
        {note && <span className="block pt-1 text-micro text-faint-foreground">{note}</span>}
      </figure>
    );
  }

  const clipForDisplay = (text: string) =>
    text.length > DISPLAY_CLIP_CHARS
      ? `${redactSecrets(text.slice(0, DISPLAY_CLIP_CHARS))}\n${t(($) => $.transcript.display_clipped)}`
      : redactSecrets(text);

  switch (detail.kind) {
    case "diff":
      return <DiffDetailSurface lines={detail.lines} path={detail.path} />;
    case "patch":
      return <PatchDetailSurface files={detail.files} truncated={detail.truncated} />;
    case "file":
      return <FileWriteSurface text={detail.text} lineCount={detail.lineCount} path={detail.path} />;
    case "command":
      return (
        <CommandDetailSurface
          command={clipForDisplay(detail.command)}
          params={detail.params && clipForDisplay(detail.params)}
        />
      );
    default: {
      const clipped =
        item.type === "tool_result" ? redactSecrets(detail.text) : clipForDisplay(detail.text);
      const path = item.type === "tool_use" ? readPathFromInput(item.input) : undefined;
      return (
        <ToolDetailSurface
          text={clipped}
          language={path ? languageForPath(path) : undefined}
          note={note}
        />
      );
    }
  }
}

function readPathFromInput(input: Record<string, unknown> | undefined): string | undefined {
  if (!input) return undefined;
  const path = input.file_path ?? input.path;
  return typeof path === "string" ? path : undefined;
}
