"use client";

import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  ChevronDown,
  FileCode,
  FileSearch,
  Globe,
} from "@multica/ui/icons";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useReducedMotion } from "@multica/core/appearance";
import type { AgentAvailability } from "@multica/core/agents";
import type { Attachment, ChatPendingTask, TaskMessagePayload } from "@multica/core/types";
import type { TimelineItem } from "../../common/task-transcript/build-timeline";
import type { TraceCallStep } from "../../common/task-transcript/build-steps";
import {
  readImageResult,
  traceEventDetail,
  unwrapToolOutput,
} from "../../common/task-transcript/trace-event-presenter";
import {
  CommandDetailSurface,
  DiffDetailSurface,
  FileWriteSurface,
  PatchDetailSurface,
  ToolDetailSurface,
} from "../../common/task-transcript/detail-surfaces";
import { redactSecrets } from "../../common/task-transcript/redact";
import { RichContent } from "../../rich-content";
import { IssuePeekAnchorScope } from "../../issues/surface/peek-context";
import { formatElapsedSecs } from "../lib/format";
import {
  buildThinkingEntries,
  type ThinkingSourceChip,
  type ThinkingStepEntry,
  type ThinkingStepLabels,
} from "../lib/thinking-steps";
import {
  effectiveTaskStatus,
  useResolveChatStage,
  type TaskStatusPillStageOverrides,
} from "./chat-stage";
import { getSavedWorkLogOpen, saveWorkLogOpen } from "./chat-view-memory";
import { useT } from "../../i18n";
import { ToolCallIcon } from "../../common/task-transcript/tool-call-icon";
import { toolCallBadge } from "../../common/task-transcript/tool-call-semantics";
import { useToolCallLabels } from "../../common/task-transcript/use-tool-call-labels";
import "./chat-thinking-stream.css";

/** Twinkle order of the 3x3 pixel matrix — diagonal wave. */
const PIXEL_DELAYS = [0, 120, 240, 120, 240, 360, 240, 360, 480] as const;

/** Keep live growth calm without trapping a nested scrollbar. */
const LIVE_VISIBLE_TAIL_STEPS = 6;
const MAX_CHIP_STAGGER = 6;

export interface ChatThinkingStreamProps {
  /** Session identifier for remembering user-toggled folds across switches. */
  sessionId?: string | null;
  /** Stable key for this turn's fold (`taskId` or `messageId`). */
  foldKey: string;
  /** Process timeline items (empty during pre-stream queued/starting stages). */
  items: TimelineItem[];
  /** Raw task messages for stage resolution when `pendingTask` is active. */
  rawTaskMessages?: readonly TaskMessagePayload[];
  /** Active in-flight task snapshot (drives pre-stream, retry, and wait stages). */
  pendingTask?: ChatPendingTask | null;
  /** Resolved agent presence for offline / reconnecting status hints. */
  availability?: AgentAvailability | undefined;
  /** Optional stage label overrides (e.g. Project Lead kickoff copy). */
  stageLabelOverrides?: TaskStatusPillStageOverrides;
  /** True while the turn itself has not yet persisted as a ChatMessage. */
  isStreaming: boolean;
  /**
   * True while the agent is actively queued, thinking, or calling tools before
   * final answer prose begins streaming. Expands live steps by default and
   * auto-collapses smoothly once the final answer begins (unless toggled by
   * the user).
   */
  isActivePhase: boolean;
  attachments?: Attachment[];
  phase?: "streaming" | "settled";
  /** Server-persisted wall-clock duration on settled turns. */
  elapsedMs?: number | null;
  /** Server-authoritative task start timestamp for the live monotonic clock. */
  startedAt?: string | null;
  /** Auto-expand by default (e.g. manually stopped / cancelled runs). */
  defaultExpanded?: boolean;
  /** Suppress the "Finished thinking" check row on cancelled/failed turns. */
  interrupted?: boolean;
}

/**
 * Clean Thinking Stream (Option A):
 * - Single unified card-less header across pre-stream (`queued`, `starting_up`,
 *   `retrying`, `offline`, `waiting_local_directory`), live execution, and
 *   settled completion (`Worked for Xs`).
 * - Connected vertical timeline with 3x3 pixel mark, web & file source chips
 *   with "+N more" folding, pulsing active step with shimmer, and a brand-blue
 *   completion check.
 * - Silent click-to-inspect on any step carrying command/diff/file/image or
 *   multi-line thinking details (zero chevron clutter at rest).
 */
export function ChatThinkingStream({
  sessionId,
  foldKey,
  items,
  rawTaskMessages,
  pendingTask,
  availability,
  stageLabelOverrides,
  isStreaming,
  isActivePhase,
  attachments,
  phase = "settled",
  elapsedMs,
  startedAt,
  defaultExpanded = false,
  interrupted = false,
}: ChatThinkingStreamProps) {
  const { t } = useT("chat");
  const { t: tAgents } = useT("agents");
  const toolCallLabels = useToolCallLabels();
  const reduceMotion = useReducedMotion();
  const resolveStage = useResolveChatStage();

  const stepLabels = useMemo<ThinkingStepLabels>(
    () => ({
      ...toolCallLabels,
      morePaths: (path: string, extraCount: number) =>
        tAgents(($) => $.transcript.patch_summary_more, {
          path,
          extra: extraCount,
        }),
      searchWeb: (query: string) =>
        t(($) => $.message_list.thinking.step_search_web, { query }),
      searchWebActive: (query: string) =>
        t(($) => $.message_list.thinking.step_search_web_active, { query }),
      searchWebFallback: t(($) => $.status_pill.tools.searching_web),
      readFiles: (count: number) =>
        t(($) => $.message_list.thinking.step_read_files, { count }),
      readFile: (target: string) =>
        t(($) => $.message_list.thinking.step_read_file, { target }),
      searchCode: (query: string) =>
        t(($) => $.message_list.thinking.step_search_code, { query }),
      runCommand: (command: string) =>
        t(($) => $.message_list.thinking.step_run_command, { command }),
      editTarget: (target: string) =>
        t(($) => $.message_list.thinking.step_edit_target, { target }),
    }),
    [t, tAgents, toolCallLabels],
  );

  const { entries, stepCount } = useMemo(
    () => buildThinkingEntries(items, stepLabels),
    [items, stepLabels],
  );
  const hasSteps = entries.length > 0;

  // Track which step keys existed on initial mount so only newly arriving live
  // steps play entrance animations (motion.md: never animate mounted history).
  const initialKeysRef = useRef<Set<string> | null>(null);
  if (initialKeysRef.current === null) {
    initialKeysRef.current = new Set(entries.map((entry) => entry.key));
  }
  const wasLiveRef = useRef(isActivePhase);

  const [open, setOpen] = useState<boolean>(() => {
    const saved = getSavedWorkLogOpen(sessionId, foldKey);
    if (saved !== undefined) return saved;
    if (defaultExpanded) return true;
    return isActivePhase && hasSteps;
  });

  const userToggledRef = useRef(getSavedWorkLogOpen(sessionId, foldKey) !== undefined);
  const prevActiveWithStepsRef = useRef(isActivePhase && hasSteps);
  // The answer pushes the text above it up while the finished steps fold away
  // below. Both have to land in one paint, or that text moves up and back down.
  const [foldedByAnswer, setFoldedByAnswer] = useState(false);
  useLayoutEffect(() => {
    const nowActiveWithSteps = isActivePhase && hasSteps;
    const wasActiveWithSteps = prevActiveWithStepsRef.current;
    prevActiveWithStepsRef.current = nowActiveWithSteps;
    if (isActivePhase) wasLiveRef.current = true;
    if (userToggledRef.current) return;
    if (defaultExpanded) {
      setOpen(true);
      return;
    }
    if (nowActiveWithSteps && !wasActiveWithSteps) {
      setOpen(true);
    } else if (!isActivePhase && wasActiveWithSteps) {
      setFoldedByAnswer(true);
      setOpen(false);
    }
  }, [defaultExpanded, hasSteps, isActivePhase]);

  const handleOpenChange = (next: boolean) => {
    userToggledRef.current = true;
    setFoldedByAnswer(false);
    setOpen(next);
    saveWorkLogOpen(sessionId, foldKey, next);
  };

  // Monotonic elapsed clock anchored once to server created_at / first item.
  const anchorRef = useRef<number | null>(null);
  if (anchorRef.current === null) {
    const startCandidate = startedAt ?? pendingTask?.created_at;
    const parsed = startCandidate ? Date.parse(startCandidate) : Number.NaN;
    const itemTs = items[0]?.created_at ? Date.parse(items[0].created_at) : Number.NaN;
    anchorRef.current = Number.isFinite(parsed)
      ? parsed
      : Number.isFinite(itemTs)
        ? itemTs
        : Date.now();
  }
  const [now, setNow] = useState(() => Date.now());
  const frozenElapsedSecsRef = useRef<number | null>(null);
  useEffect(() => {
    if (!isActivePhase) return;
    const timer = setInterval(() => setNow(Date.now()), 250);
    return () => clearInterval(timer);
  }, [isActivePhase]);

  const liveElapsedSecs = Math.max(0, Math.floor((now - anchorRef.current) / 1000));
  if (isActivePhase) {
    frozenElapsedSecsRef.current = liveElapsedSecs;
  }

  // Stage resolution for the live header (covers pre-stream queued/starting/
  // offline/waiting_local_directory/retrying and live thinking/tool stages).
  const stageSourceMessages = rawTaskMessages ?? items;
  const effectiveStatus = effectiveTaskStatus(
    pendingTask?.status ?? (isStreaming ? "running" : undefined),
    stageSourceMessages,
  );
  const stage = resolveStage(
    effectiveStatus,
    stageSourceMessages,
    availability,
    effectiveStatus === "waiting_local_directory"
      ? pendingTask?.wait_reason
      : undefined,
    stageLabelOverrides,
  );

  // Settled header duration: prefer persisted server elapsed_ms, otherwise
  // freeze the live timer when transitioning into trailing answer text.
  const settledElapsedSecs = useMemo(() => {
    if (elapsedMs != null && elapsedMs > 0) {
      return Math.max(1, Math.round(elapsedMs / 1000));
    }
    if (isStreaming && !isActivePhase && frozenElapsedSecsRef.current != null) {
      return Math.max(1, frozenElapsedSecsRef.current);
    }
    return null;
  }, [elapsedMs, isActivePhase, isStreaming]);

  const stepCountLabel = t(($) => $.message_list.process_steps, {
    count: stepCount,
  });
  const settledHeaderLabel =
    settledElapsedSecs != null
      ? t(($) => $.message_list.thinking.worked_for, {
          elapsed: formatElapsedSecs(settledElapsedSecs),
        })
      : stepCountLabel;

  // Identify active step(s) while working: highlight every currently open tool
  // call (handles parallel Codex/Claude tool calls accurately); when no call is
  // open yet, highlight the latest timeline entry while thinking.
  const activeEntryKeys = useMemo(() => {
    const active = new Set<string>();
    if (!isActivePhase || stage.static) return active;
    for (const entry of entries) {
      if ((entry.kind === "search" || entry.kind === "step") && entry.running) {
        active.add(entry.key);
      }
    }
    if (active.size > 0) return active;
    for (let i = entries.length - 1; i >= 0; i--) {
      const entry = entries[i]!;
      if (entry.kind === "search" || entry.kind === "step") {
        active.add(entry.key);
        break;
      }
    }
    return active;
  }, [entries, isActivePhase, stage.static]);

  // Cap live visible rows to avoid pushing the composer off-screen on long runs
  // without introducing a nested scroll container.
  const [showEarlierLive, setShowEarlierLive] = useState(false);
  const hiddenEarlierCount =
    isActivePhase && !showEarlierLive && entries.length > LIVE_VISIBLE_TAIL_STEPS
      ? entries.length - LIVE_VISIBLE_TAIL_STEPS
      : 0;
  const visibleEntries =
    hiddenEarlierCount > 0 ? entries.slice(hiddenEarlierCount) : entries;

  const showDoneRow = !isActivePhase && !interrupted && hasSteps;
  const animateDoneCheck = showDoneRow && wasLiveRef.current && !reduceMotion;

  const markMode: "live" | "settled" | "static" = isActivePhase
    ? stage.static
      ? "static"
      : "live"
    : "settled";

  const headerInner = (
    <>
      <PixelMark mode={markMode} reduceMotion={reduceMotion} />
      <span className="inline-flex min-w-0 items-baseline gap-2 whitespace-nowrap font-medium">
        {isActivePhase ? (
          <>
            <span
              className={cn(
                "truncate",
                !stage.static && !reduceMotion
                  ? "chat-think__shimmer"
                  : "text-muted-foreground",
              )}
              data-text={stage.label}
            >
              {stage.label}
            </span>
            <span className="shrink-0 font-normal tabular-nums text-faint-foreground">
              {formatElapsedSecs(liveElapsedSecs)}
            </span>
          </>
        ) : (
          <span className="truncate text-foreground transition-colors duration-150 group-hover/think-head:text-muted-foreground">
            {settledHeaderLabel}
          </span>
        )}
      </span>
      {hasSteps && (
        <ChevronDown
          aria-hidden="true"
          className={cn(
            "-ml-1 size-3.5 shrink-0 text-faint-foreground transition-[rotate,opacity] duration-150 ease-ui-out motion-reduce:transition-none",
            open
              ? "opacity-60"
              : "-rotate-90 opacity-0 group-hover/think-head:opacity-60 group-focus-visible/think-head:opacity-60",
          )}
        />
      )}
    </>
  );

  // Pre-stream state (queued, starting up, offline, waiting_local_directory,
  // retrying, or running before the first event lands): render the unified
  // header alone with no empty disclosure body.
  if (!hasSteps) {
    return (
      <div
        className="chat-think text-caption"
        data-slot="chat-thinking-stream"
        data-phase="pre-stream"
        role="status"
        aria-live="polite"
      >
        <div className="inline-flex h-7 max-w-full items-center gap-2 rounded-md pr-2 text-left">
          {headerInner}
        </div>
      </div>
    );
  }

  return (
    <div
      className="chat-think text-caption"
      data-slot="chat-thinking-stream"
      data-done={!isActivePhase ? "true" : undefined}
    >
      <Collapsible open={open} onOpenChange={handleOpenChange}>
        <TruncatedTooltip
          content={isActivePhase ? stage.label : `${settledHeaderLabel} · ${stepCountLabel}`}
        >
          <CollapsibleTrigger
            aria-label={
              isActivePhase
                ? `${stage.label}, ${stepCountLabel}`
                : `${settledHeaderLabel}, ${stepCountLabel}`
            }
            className="group/think-head inline-flex h-7 max-w-full cursor-pointer items-center gap-2 rounded-md pr-2 text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid"
          >
            {headerInner}
          </CollapsibleTrigger>
        </TruncatedTooltip>

        <CollapsibleContent className={cn(foldedByAnswer && !open && "hidden")}>
          <ol
            data-slot="thinking-steps"
            aria-live={isActivePhase ? "polite" : undefined}
            className="m-0 list-none pt-1"
          >
            {hiddenEarlierCount > 0 && (
              <li className="chat-think__item">
                <span className="grid h-5 w-4 place-items-center" aria-hidden="true">
                  <span className="chat-think__dot" />
                </span>
                <div className="min-w-0">
                  <button
                    type="button"
                    onClick={() => setShowEarlierLive(true)}
                    className="cursor-pointer text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid"
                  >
                    {t(($) => $.message_list.thinking.earlier_steps, {
                      count: hiddenEarlierCount,
                    })}
                  </button>
                </div>
              </li>
            )}

            {visibleEntries.map((entry) => {
              const isLiveArrival =
                isActivePhase &&
                !reduceMotion &&
                !initialKeysRef.current?.has(entry.key);
              const isActive = activeEntryKeys.has(entry.key);
              return (
                <ThinkingStepRow
                  key={entry.key}
                  entry={entry}
                  isActive={isActive}
                  isLiveArrival={isLiveArrival}
                  reduceMotion={reduceMotion}
                  attachments={attachments}
                  phase={phase}
                />
              );
            })}

            {showDoneRow && (
              <li
                className={cn(
                  "chat-think__item chat-think__item--done",
                  animateDoneCheck && "chat-think__item--live",
                )}
                data-kind="done"
              >
                <span className="grid h-5 w-4 place-items-center" aria-hidden="true">
                  <svg
                    viewBox="0 0 16 16"
                    className={cn(
                      "chat-think__check",
                      animateDoneCheck && "chat-think__check--live",
                    )}
                  >
                    <circle cx="8" cy="8" r="6.5" className="chat-think__check-circle" />
                    <path
                      d="M5.4 8.3l1.75 1.75L10.7 6.4"
                      className={cn(
                        "chat-think__check-path",
                        animateDoneCheck && "chat-think__check-path--live",
                      )}
                    />
                  </svg>
                </span>
                <div className="min-w-0 leading-5 font-medium text-foreground">
                  {t(($) => $.message_list.thinking.finished_thinking)}
                </div>
              </li>
            )}
          </ol>
        </CollapsibleContent>
      </Collapsible>
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/* Visual Primitives                                                          */
/* -------------------------------------------------------------------------- */

function PixelMark({
  mode,
  reduceMotion,
}: {
  mode: "live" | "settled" | "static";
  reduceMotion: boolean;
}) {
  const pixelClass =
    mode === "static"
      ? "chat-think__pixel chat-think__pixel--static"
      : mode === "live" && !reduceMotion
        ? "chat-think__pixel chat-think__pixel--live"
        : "chat-think__pixel chat-think__pixel--settled";

  return (
    <span className="chat-think__mark" data-slot="thinking-pixel-mark" aria-hidden="true">
      {PIXEL_DELAYS.map((delay, i) => (
        <i
          key={i}
          className={pixelClass}
          style={
            mode === "live" && !reduceMotion
              ? { animationDelay: `${delay}ms` }
              : undefined
          }
        />
      ))}
    </span>
  );
}

function GlobeSearchGlyph() {
  return (
    <svg
      viewBox="0 0 24 24"
      className="size-4 shrink-0 text-muted-foreground"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M22 12A10 10 0 1 0 12 22" />
      <path d="M20 5.7c-.93.07-2.13.43-2.96 1.5-1.5 1.94-3 2.1-4 1.46-1.5-.97-.24-2.54-2-3.4-1.15-.56-1.31-2.07-.67-3.26" />
      <path d="M2 11c.76.66 1.83 1.27 3.09 1.27 2.6 0 3.12.5 3.12 2.48s0 1.99.52 3.48c.34.97.46 1.94-.22 2.77" />
      <path d="m19.9 19.93 2.1 2.07m-.89-4.95a4.05 4.05 0 1 1-8.11 0 4.05 4.05 0 0 1 8.11 0Z" />
    </svg>
  );
}

function SourceChip({
  chip,
  animate,
  delayMs,
  onClickFile,
}: {
  chip: ThinkingSourceChip;
  animate: boolean;
  delayMs: number;
  onClickFile?: () => void;
}) {
  const inner = (
    <>
      <span
        aria-hidden="true"
        className="flex size-3.5 shrink-0 items-center justify-center rounded-sm bg-muted/70 text-micro font-semibold leading-none text-muted-foreground ring-[0.5px] ring-border"
      >
        {chip.kind === "file" ? (
          <FileCode className="size-2.5 text-muted-foreground" />
        ) : chip.badge ? (
          chip.badge
        ) : (
          <Globe className="size-2.5 text-muted-foreground" />
        )}
      </span>
      <span className="truncate text-caption leading-4" dir="auto">
        {chip.label}
      </span>
    </>
  );

  const sharedClass = cn(
    "chat-think__chip focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid",
    animate && "chat-think__chip--live",
    onClickFile && !chip.href && "cursor-pointer",
  );
  const style = animate ? { animationDelay: `${delayMs}ms` } : undefined;

  const element = chip.href ? (
    <a
      href={chip.href}
      target="_blank"
      rel="noopener noreferrer"
      className={sharedClass}
      style={style}
    >
      {inner}
    </a>
  ) : onClickFile ? (
    <button
      type="button"
      onClick={onClickFile}
      className={sharedClass}
      style={style}
    >
      {inner}
    </button>
  ) : (
    <span className={sharedClass} style={style}>
      {inner}
    </span>
  );

  if (!chip.tooltip) return element;
  return (
    <Tooltip>
      <TooltipTrigger render={element} />
      <TooltipContent side="top" className="max-w-xs break-all">
        {chip.tooltip}
      </TooltipContent>
    </Tooltip>
  );
}

/* -------------------------------------------------------------------------- */
/* Timeline Step Row + Silent Click-to-Inspect Detail Surface                 */
/* -------------------------------------------------------------------------- */

function ThinkingStepRow({
  entry,
  isActive,
  isLiveArrival,
  reduceMotion,
  attachments,
  phase,
}: {
  entry: ThinkingStepEntry;
  isActive: boolean;
  isLiveArrival: boolean;
  reduceMotion: boolean;
  attachments?: Attachment[];
  phase: "streaming" | "settled";
}) {
  const { t } = useT("chat");
  const toolCallLabels = useToolCallLabels();
  const [detailOpen, setDetailOpen] = useState(false);
  const [selectedCallSeq, setSelectedCallSeq] = useState<number | null>(null);
  const [sourcesExpanded, setSourcesExpanded] = useState(false);

  if (entry.kind === "error") {
    return (
      <li
        className={cn(
          "chat-think__item",
          isLiveArrival && "chat-think__item--live",
        )}
        data-kind="error"
      >
        <span className="grid h-5 w-4 place-items-center" aria-hidden="true">
          <AlertCircle className="size-3.5 text-destructive" />
        </span>
        <div className="min-w-0 leading-5 text-destructive">{entry.content}</div>
      </li>
    );
  }

  if (entry.kind === "narration") {
    return (
      <li
        className={cn(
          "chat-think__item",
          isLiveArrival && "chat-think__item--live",
        )}
        data-kind="narration"
      >
        <span className="grid h-5 w-4 place-items-center" aria-hidden="true">
          <span className="chat-think__dot" />
        </span>
        <div className="min-w-0 text-caption text-muted-foreground">
          <IssuePeekAnchorScope scope={`step:${entry.seq}`}>
            <RichContent
              content={entry.content}
              attachments={attachments}
              density="compact"
              phase={phase}
            />
          </IssuePeekAnchorScope>
        </div>
      </li>
    );
  }

  const label =
    entry.kind === "search" && isActive && entry.activeLabel
      ? entry.activeLabel
      : entry.label;
  const inspectable = entry.inspectable;
  const useShimmer = isActive && !reduceMotion;

  const nodeIcon =
    entry.toolCall ? (
      <ToolCallIcon call={entry.toolCall} className="size-4 text-muted-foreground" />
    ) : entry.kind === "search" ? (
      entry.icon === "globe" ? (
        <GlobeSearchGlyph />
      ) : (
        <FileSearch className="size-4 text-muted-foreground" />
      )
    ) : (
      <span
        className={cn(
          "chat-think__dot",
          isActive && "chat-think__dot--active",
        )}
      />
    );

  const isToolRow = entry.kind === "search" || Boolean(entry.call);
  const commandParts = entry.kind === "step" ? entry.commandParts : undefined;
  const semanticCall = entry.kind === "search" ? entry.toolCall : undefined;
  const semanticSummary = entry.kind === "search" ? entry.toolCallSummary : undefined;
  const rawTool = entry.kind === "search" ? entry.calls[0]?.tool : entry.call?.tool;
  const accessibleLabel = entry.toolCall && rawTool ? `${rawTool} · ${label}` : label;

  const labelContent = commandParts ? (
    <span
      className={cn(
        "flex max-w-full min-w-0 items-baseline gap-1.5 leading-5",
        inspectable &&
          "group/step-label transition-colors duration-150 hover:text-foreground",
      )}
      dir="auto"
    >
      {commandParts.prefix && (
        <span
          className={cn(
            "shrink-0",
            useShimmer ? "chat-think__shimmer" : "text-muted-foreground",
          )}
          data-text={useShimmer ? commandParts.prefix : undefined}
        >
          {commandParts.prefix}
        </span>
      )}
      <code
        className={cn(
          "min-w-0 truncate font-mono text-micro leading-5",
          useShimmer
            ? "chat-think__shimmer"
            : "text-muted-foreground transition-colors duration-150 group-hover/step-label:text-foreground",
        )}
        data-text={useShimmer ? commandParts.command : undefined}
      >
        {commandParts.command}
      </code>
      {commandParts.suffix && (
        <span
          className={cn(
            "shrink-0",
            useShimmer ? "chat-think__shimmer" : "text-muted-foreground",
          )}
          data-text={useShimmer ? commandParts.suffix : undefined}
        >
          {commandParts.suffix}
        </span>
      )}
    </span>
  ) : semanticCall ? (
    <span
      className={cn(
        "flex max-w-full min-w-0 items-center gap-1.5 leading-5",
        inspectable &&
          "group/step-label transition-colors duration-150 hover:text-foreground",
      )}
      dir="auto"
    >
      <span
        className={cn(
          "inline-flex h-5 max-w-[55%] items-center whitespace-nowrap rounded-sm bg-muted/70 px-1.5 text-micro leading-none text-muted-foreground ring-[0.5px] ring-border",
          semanticCall.kind === "skill" ? "shrink-0" : "min-w-0 flex-[0_2_auto]",
        )}
      >
        <span className="min-w-0 truncate">
          {toolCallBadge(semanticCall, toolCallLabels)}
        </span>
      </span>
      <span
        className={cn(
          "min-w-0 max-w-[60%] shrink-0 truncate font-medium",
          useShimmer ? "chat-think__shimmer" : "text-foreground",
        )}
        data-text={useShimmer
          ? semanticCall.kind === "skill" ? semanticCall.name : semanticCall.tool
          : undefined}
      >
        {semanticCall.kind === "skill" ? semanticCall.name : semanticCall.tool}
      </span>
      {semanticSummary && (
        <span
          className={cn(
            "min-w-0 flex-1 truncate",
            useShimmer ? "chat-think__shimmer" : "text-muted-foreground",
          )}
          data-text={useShimmer ? `· ${semanticSummary}` : undefined}
        >
          · {semanticSummary}
        </span>
      )}
    </span>
  ) : (
    <span
      className={cn(
        isToolRow
          ? "block max-w-full truncate leading-5"
          : "line-clamp-2 max-w-full break-words leading-5",
        useShimmer ? "chat-think__shimmer" : "text-muted-foreground",
        inspectable &&
          "transition-colors duration-150 hover:text-foreground",
      )}
      data-text={useShimmer ? label : undefined}
      dir="auto"
    >
      {label}
    </span>
  );

  const visibleChips =
    entry.kind === "search"
      ? [
          ...entry.sources,
          ...(sourcesExpanded ? entry.moreSources : []),
        ]
      : [];

  return (
    <li
      className={cn(
        "chat-think__item",
        isLiveArrival && "chat-think__item--live",
      )}
      data-kind={entry.kind}
      data-active={isActive || undefined}
      data-has-chips={visibleChips.length > 0 ? "true" : undefined}
    >
      <span className="grid h-5 w-4 place-items-center" aria-hidden="true">
        {nodeIcon}
      </span>

      <div className="min-w-0">
        {inspectable ? (
          <Collapsible
            open={detailOpen}
            onOpenChange={(next) => {
              setDetailOpen(next);
              if (!next) setSelectedCallSeq(null);
            }}
          >
            <CollapsibleTrigger
              aria-label={accessibleLabel}
              onClick={() => setSelectedCallSeq(null)}
              className="block w-full max-w-full cursor-pointer rounded-xs text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid"
            >
              {labelContent}
            </CollapsibleTrigger>

            {entry.kind === "search" && visibleChips.length > 0 && (
              <div className="mt-1.5 flex flex-wrap gap-1.5">
                {visibleChips.map((chip, idx) => (
                  <SourceChip
                    key={chip.key}
                    chip={chip}
                    animate={isLiveArrival && !reduceMotion}
                    delayMs={Math.min(idx, MAX_CHIP_STAGGER) * 45}
                    onClickFile={
                      chip.kind === "file"
                        ? () => {
                            if (detailOpen && selectedCallSeq === (chip.callSeq ?? null)) {
                              setDetailOpen(false);
                              setSelectedCallSeq(null);
                            } else {
                              setSelectedCallSeq(chip.callSeq ?? null);
                              setDetailOpen(true);
                            }
                          }
                        : undefined
                    }
                  />
                ))}
                {entry.moreSources.length > 0 && (
                  <button
                    type="button"
                    aria-expanded={sourcesExpanded}
                    onClick={() => setSourcesExpanded((prev) => !prev)}
                    className="chat-think__more cursor-pointer text-caption font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid"
                  >
                    {sourcesExpanded
                      ? t(($) => $.message_list.collapse_message)
                      : t(($) => $.message_list.thinking.sources_more, {
                          count: entry.moreSources.length,
                        })}
                  </button>
                )}
              </div>
            )}

            <CollapsibleContent className="duration-260 data-ending-style:duration-200">
              <StepInspectSurface entry={entry} selectedCallSeq={selectedCallSeq} />
            </CollapsibleContent>
          </Collapsible>
        ) : (
          <>
            {labelContent}
            {entry.kind === "search" && visibleChips.length > 0 && (
              <div className="mt-2 flex flex-wrap gap-1.5">
                {visibleChips.map((chip, idx) => (
                  <SourceChip
                    key={chip.key}
                    chip={chip}
                    animate={isLiveArrival && !reduceMotion}
                    delayMs={Math.min(idx, MAX_CHIP_STAGGER) * 45}
                  />
                ))}
                {entry.moreSources.length > 0 && (
                  <button
                    type="button"
                    aria-expanded={sourcesExpanded}
                    onClick={() => setSourcesExpanded((prev) => !prev)}
                    className="chat-think__more cursor-pointer text-caption font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring focus-visible:outline-solid"
                  >
                    {sourcesExpanded
                      ? t(($) => $.message_list.collapse_message)
                      : t(($) => $.message_list.thinking.sources_more, {
                          count: entry.moreSources.length,
                        })}
                  </button>
                )}
              </div>
            )}
          </>
        )}
      </div>
    </li>
  );
}

function StepInspectSurface({
  entry,
  selectedCallSeq = null,
}: {
  entry: Extract<ThinkingStepEntry, { kind: "search" | "step" }>;
  selectedCallSeq?: number | null;
}) {
  if (entry.kind === "step" && entry.fullThinkingText) {
    return (
      <div
        data-slot="thinking-step-detail"
        className="mt-2 rounded-lg border border-border/80 bg-surface/65 px-3 py-2 text-caption leading-relaxed text-muted-foreground whitespace-pre-wrap break-words"
      >
        {entry.fullThinkingText}
      </div>
    );
  }

  const allCalls: TraceCallStep[] =
    entry.kind === "search"
      ? entry.calls
      : entry.call
        ? [entry.call]
        : [];
  const calls =
    selectedCallSeq != null
      ? allCalls.filter((step) => step.seq === selectedCallSeq)
      : allCalls;
  if (calls.length === 0) return null;

  return (
    <div
      data-slot="thinking-step-detail"
      className="mt-2 divide-y divide-border/60 overflow-hidden rounded-lg border border-border/80 bg-surface/65"
    >
      {calls.map((step) => (
        <CallDetailBlock
          key={step.seq}
          step={step}
          showHeader={calls.length > 1 || selectedCallSeq != null || Boolean(entry.toolCall)}
        />
      ))}
    </div>
  );
}

function isSimplePathOnlyInput(input: Record<string, unknown> | undefined): boolean {
  if (!input) return false;
  const keys = Object.keys(input);
  if (keys.length === 0 || keys.length > 3) return false;
  const hasPath = typeof input.file_path === "string" || typeof input.path === "string";
  return hasPath && keys.every((k) => k === "file_path" || k === "path" || k === "offset" || k === "limit");
}

function CallDetailBlock({
  step,
  showHeader,
}: {
  step: TraceCallStep;
  showHeader: boolean;
}) {
  const rawOutput = step.result?.output ?? "";
  const imageResult = useMemo(
    () => (rawOutput ? readImageResult(rawOutput) : null),
    [rawOutput],
  );
  const callDetail = useMemo(
    () => (step.call ? traceEventDetail(step.call) : null),
    [step.call],
  );
  const resultText = useMemo(
    () =>
      rawOutput && !imageResult
        ? redactSecrets(unwrapToolOutput(rawOutput))
        : "",
    [imageResult, rawOutput],
  );
  // Skip redundant `{ "file_path": "..." }` JSON dump when the path header and
  // file output already carry the full information cleanly.
  const suppressRedundantPathJson =
    callDetail?.kind === "text" &&
    resultText.trim().length > 0 &&
    isSimplePathOnlyInput(step.call?.input);
  const showCallDetail = Boolean(callDetail) && !suppressRedundantPathJson;
  const pathLabel =
    typeof step.call?.input?.file_path === "string"
      ? step.call.input.file_path
      : typeof step.call?.input?.path === "string"
        ? step.call.input.path
        : "";
  const renderHeader = showHeader || (suppressRedundantPathJson && pathLabel.length > 0);

  return (
    <div>
      {renderHeader && (
        <div className="border-b border-border/50 px-3 py-1.5 font-mono text-micro text-muted-foreground">
          {pathLabel ? `${step.tool} · ${pathLabel}` : step.tool}
        </div>
      )}
      {showCallDetail && callDetail?.kind === "diff" ? (
        <DiffDetailSurface lines={callDetail.lines} path={callDetail.path} />
      ) : showCallDetail && callDetail?.kind === "patch" ? (
        <PatchDetailSurface
          files={callDetail.files}
          truncated={callDetail.truncated}
        />
      ) : showCallDetail && callDetail?.kind === "file" ? (
        <FileWriteSurface
          text={callDetail.text}
          lineCount={callDetail.lineCount}
          path={callDetail.path}
        />
      ) : showCallDetail && callDetail?.kind === "command" ? (
        <CommandDetailSurface
          command={callDetail.command}
          params={callDetail.params}
        />
      ) : showCallDetail && callDetail?.kind === "text" && callDetail.text.trim() ? (
        <ToolDetailSurface text={redactSecrets(callDetail.text)} />
      ) : null}

      {imageResult && (
        <div className="border-t border-border/40 p-2">
          <img
            src={`data:${imageResult.mediaType};base64,${imageResult.base64}`}
            alt={step.tool}
            className="max-h-56 rounded-md ring-1 ring-inset ring-foreground/10"
          />
        </div>
      )}

      {resultText.trim().length > 0 && (
        <div className={cn(showCallDetail && "border-t border-border/40")}>
          <ToolDetailSurface
            text={
              resultText.length > 4000
                ? `${resultText.slice(0, 4000)}\n...`
                : resultText
            }
          />
        </div>
      )}
    </div>
  );
}
