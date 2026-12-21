"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  ChevronRight,
  FilePen,
  FileText,
  Search,
  Terminal,
  Wrench,
} from "@multica/ui/icons";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { ShimmerText } from "@multica/ui/components/common/shimmer-text";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { cn } from "@multica/ui/lib/utils";
import type { Attachment } from "@multica/core/types";
import type { ChatTimelineItem } from "@multica/core/chat";
import {
  buildSteps,
  groupSteps,
  isCallStep,
  isGroupRow,
  type TraceCallStep,
  type TraceGroupRow,
  type TraceRow,
} from "../../common/task-transcript/build-steps";
import {
  readImageResult,
  traceEventDetail,
  traceEventSummary,
  traceToolArgSummary,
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
import { formatElapsedMs, formatElapsedSecs } from "../lib/format";
import { ThinkingSpinner } from "./thinking-spinner";
import { getSavedWorkLogOpen, saveWorkLogOpen } from "./chat-view-memory";
import { useT } from "../../i18n";

type ProcessBadgeKind = "terminal" | "search" | "file" | "edit" | "tool";

function classifyStepBadge(step: TraceCallStep): ProcessBadgeKind {
  const input = step.call?.input;
  if (input) {
    if (typeof input.command === "string" || typeof input.cmd === "string") return "terminal";
    if (typeof input.old_string === "string" || typeof input.content === "string" || input.changes) {
      return "edit";
    }
    if (typeof input.query === "string" || typeof input.pattern === "string") return "search";
    if (typeof input.file_path === "string" || typeof input.path === "string") return "file";
  }
  const name = (step.tool ?? "").toLowerCase();
  if (/bash|shell|exec|terminal|cmd|run_command/.test(name)) return "terminal";
  if (/write|edit|patch|replace/.test(name)) return "edit";
  if (/search|grep|find|glob|web|fetch|browse/.test(name)) return "search";
  if (/read|file|view|list_dir/.test(name)) return "file";
  return "tool";
}

const BADGE_ICON: Record<ProcessBadgeKind, typeof Terminal> = {
  terminal: Terminal,
  search: Search,
  file: FileText,
  edit: FilePen,
  tool: Wrench,
};

function formatStepDuration(ms: number | undefined): string | null {
  if (ms === undefined || ms <= 0) return null;
  if (ms < 100) return "<0.1s";
  if (ms < 1000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)}s`;
  const minutes = Math.floor(ms / 60_000);
  const seconds = Math.round((ms % 60_000) / 1000);
  return `${minutes}m ${seconds}s`;
}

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

export interface ChatWorkLogProps {
  /** Session identifier for remembering user-expanded folds across switches. */
  sessionId?: string | null;
  /** Stable key for this fold (taskId or messageId). */
  foldKey: string;
  items: ChatTimelineItem[];
  isStreaming: boolean;
  /**
   * True while the agent is actively thinking or calling tools BEFORE final
   * answer prose starts streaming. Expands live thinking/process by default
   * and auto-collapses once the final answer begins (unless the user manually
   * toggled the fold). Defaults to `isStreaming`.
   */
  isActivePhase?: boolean;
  attachments?: Attachment[];
  phase?: "streaming" | "settled";
  /** Server-persisted wall-clock duration on settled turns. */
  elapsedMs?: number | null;
  /** Server-authoritative task start timestamp for the live elapsed counter. */
  startedAt?: string | null;
  /** Auto-expand by default (e.g. manually stopped / cancelled runs). */
  defaultExpanded?: boolean;
}

/**
 * Temporal-compression WorkLog (U4 / A4):
 * - Reuses Multica's shared `buildSteps`, `groupSteps`, and `detail-surfaces`
 *   so tool call + result pair into one clean step with diffs/commands/images.
 * - Active thinking/tool phase (`isActivePhase`): expanded by default so live
 *   thinking prose and tool steps stream visibly under a single Thin Arc
 *   Spinner header; auto-scrolls smoothly as thought text grows.
 * - Final answer / settled phase: auto-collapses into one understated hairline
 *   row ("Worked Xs · N steps >") matching Multica's calm visual language.
 * - Always respects explicit user toggles and remembers them across switches.
 */
export function ChatWorkLog({
  sessionId,
  foldKey,
  items,
  isStreaming,
  isActivePhase = isStreaming,
  attachments,
  phase = "settled",
  elapsedMs,
  startedAt,
  defaultExpanded = false,
}: ChatWorkLogProps) {
  const { t } = useT("chat");
  const { t: tAgents } = useT("agents");

  const hasLiveThinking = useMemo(
    () =>
      isActivePhase &&
      items.some((item) => item.type === "thinking" && (item.content ?? "").trim().length > 0),
    [isActivePhase, items],
  );

  const [open, setOpen] = useState<boolean>(() => {
    const saved = getSavedWorkLogOpen(sessionId, foldKey);
    if (saved !== undefined) return saved;
    if (defaultExpanded) return true;
    return hasLiveThinking;
  });

  // Track whether the user manually toggled this fold so auto-expand /
  // auto-collapse transitions never fight explicit reader intent.
  const userToggledRef = useRef(getSavedWorkLogOpen(sessionId, foldKey) !== undefined);
  const prevLiveThinkingRef = useRef(hasLiveThinking);
  useEffect(() => {
    const wasLiveThinking = prevLiveThinkingRef.current;
    prevLiveThinkingRef.current = hasLiveThinking;
    if (userToggledRef.current) return;
    if (defaultExpanded) {
      setOpen(true);
      return;
    }
    if (hasLiveThinking) {
      setOpen(true);
    } else if (wasLiveThinking) {
      setOpen(false);
    }
  }, [defaultExpanded, hasLiveThinking]);

  const handleOpenChange = (next: boolean) => {
    userToggledRef.current = true;
    setOpen(next);
    saveWorkLogOpen(sessionId, foldKey, next);
  };

  // Auto-scroll the live thinking container to follow incoming thought tokens
  // unless the reader scrolled up to inspect earlier lines.
  const liveBodyRef = useRef<HTMLDivElement>(null);
  const liveBodyPinnedRef = useRef(true);
  useEffect(() => {
    if (!isActivePhase || !open) return;
    const el = liveBodyRef.current;
    if (!el || !liveBodyPinnedRef.current) return;
    el.scrollTop = el.scrollHeight;
  }, [isActivePhase, open, items]);

  // Live monotonic elapsed timer anchored to startedAt / first item.
  const anchorRef = useRef<number | null>(null);
  if (anchorRef.current === null) {
    const parsed = startedAt ? Date.parse(startedAt) : Number.NaN;
    const itemTs = items[0]?.created_at ? Date.parse(items[0].created_at) : Number.NaN;
    anchorRef.current = Number.isFinite(parsed)
      ? parsed
      : Number.isFinite(itemTs)
        ? itemTs
        : Date.now();
  }
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!isActivePhase) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [isActivePhase]);
  const liveElapsedSecs = Math.max(0, Math.floor((now - anchorRef.current) / 1000));

  const steps = useMemo(() => buildSteps(items), [items]);
  const rows = useMemo(() => groupSteps(steps), [steps]);

  // Meaningful step count: count paired tool calls + thinking + error (not raw
  // double-counted tool_use + tool_result pairs, not orphan empty results).
  const stepCount = useMemo(() => {
    let count = 0;
    for (const step of steps) {
      if (step.kind === "call") {
        if (!step.call && !(step.result?.output ?? "").trim()) continue;
        count += 1;
      } else if (step.kind === "thinking" || step.kind === "error") {
        count += 1;
      }
    }
    return Math.max(count, steps.length > 0 ? 1 : 0);
  }, [steps]);

  const summaryLabels = useMemo(
    () => ({
      morePaths: (path: string, extraCount: number) =>
        tAgents(($) => $.transcript.patch_summary_more, { path, extra: extraCount }),
    }),
    [tAgents],
  );

  // Latest active step for the live streaming header (skip text and orphan
  // unnamed empty tool results so the live headline never blanks).
  const latestStep = useMemo(() => {
    for (let i = steps.length - 1; i >= 0; i--) {
      const s = steps[i]!;
      if (s.kind === "text") continue;
      if (s.kind === "call" && !s.call && !s.tool) continue;
      return s;
    }
    return undefined;
  }, [steps]);

  const latestToolName = latestStep?.kind === "call" ? latestStep.tool : "";
  const latestSummary = useMemo(() => {
    if (!latestStep) return "";
    if (latestStep.kind === "call") {
      return traceToolArgSummary(latestStep.call?.input, summaryLabels);
    }
    if (latestStep.kind === "thinking") {
      return traceEventSummary(latestStep.item, summaryLabels);
    }
    if (latestStep.kind === "error") {
      return latestStep.item.content ?? "";
    }
    return "";
  }, [latestStep, summaryLabels]);

  const stepLabel = t(($) => $.message_list.process_steps, { count: stepCount });
  const effectiveElapsedMs =
    elapsedMs != null && elapsedMs >= 1000
      ? elapsedMs
      : isStreaming && !isActivePhase && liveElapsedSecs >= 1
        ? liveElapsedSecs * 1000
        : null;
  const settledHeaderLabel =
    effectiveElapsedMs != null
      ? t(($) => $.message_list.worked_for_steps, {
          elapsed: formatElapsedMs(effectiveElapsedMs),
          steps: stepLabel,
        })
      : stepLabel;

  const liveHeadline = latestToolName
    ? latestSummary
      ? `${latestToolName} · ${latestSummary}`
      : latestToolName
    : latestStep?.kind === "thinking"
      ? t(($) => $.status_pill.stages.thinking)
      : t(($) => $.status_pill.tools.fallback);

  const tooltip = isActivePhase
    ? liveHeadline
    : [settledHeaderLabel, latestToolName, latestSummary].filter(Boolean).join(" · ");

  return (
    <Collapsible open={open} onOpenChange={handleOpenChange} data-slot="chat-worklog">
      <TruncatedTooltip content={tooltip}>
        <CollapsibleTrigger
          className="group/worklog flex max-w-full min-w-0 items-center gap-1.5 rounded-xs py-0.5 text-caption text-muted-foreground transition-colors duration-150 motion-reduce:transition-none hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
        >
          {isActivePhase ? (
            <>
              <ThinkingSpinner size={14} className="text-foreground/75" />
              <span className="min-w-0 truncate">
                <ShimmerText active>{liveHeadline}</ShimmerText>
              </span>
              <span aria-hidden="true" className="shrink-0 text-faint-foreground">
                ·
              </span>
              <span className="shrink-0 tabular-nums opacity-75">
                {formatElapsedSecs(liveElapsedSecs)}
              </span>
              <span className="sr-only">{stepLabel}</span>
              <span
                aria-hidden="true"
                className="shrink-0 text-faint-foreground"
              >
                ({renderAnimatedStepLabel(stepLabel, stepCount)})
              </span>
              <ChevronRight
                className={cn(
                  "size-3 shrink-0 text-faint-foreground transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none group-hover/worklog:text-muted-foreground",
                  open && "rotate-90",
                )}
              />
            </>
          ) : (
            <>
              <span className="sr-only">{stepLabel}</span>
              <span aria-hidden="true" className="shrink-0">
                {effectiveElapsedMs != null
                  ? settledHeaderLabel
                  : renderAnimatedStepLabel(stepLabel, stepCount)}
              </span>
              <ChevronRight
                className={cn(
                  "size-3 shrink-0 text-faint-foreground transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none group-hover/worklog:text-muted-foreground",
                  open && "rotate-90",
                )}
              />
            </>
          )}
        </CollapsibleTrigger>
      </TruncatedTooltip>

      <CollapsibleContent>
        {/* Borderless indented WorkLog: whisper-thin vertical left rail so live
            thinking prose and tool steps read calmly inline with the reply. */}
        <div
          ref={liveBodyRef}
          data-slot="worklog-steps"
          onScroll={(e) => {
            const el = e.currentTarget;
            liveBodyPinnedRef.current =
              el.scrollHeight - el.scrollTop - el.clientHeight <= 24;
          }}
          className={cn(
            "mt-1.5 ml-1.5 space-y-1.5 border-l border-border/60 py-0.5 pl-3",
            isActivePhase && "max-h-72 overflow-y-auto overscroll-contain",
          )}
        >
          {rows.map((row) => (
            <div
              key={row.kind === "group" ? `g:${row.seq}` : `s:${row.seq}`}
              className={cn(
                isActivePhase &&
                  "animate-in fade-in-0 duration-150 ease-ui-out motion-reduce:animate-none",
              )}
            >
              <WorkLogRow
                row={row}
                attachments={attachments}
                phase={phase}
                isStreaming={isActivePhase}
                summaryLabels={summaryLabels}
              />
            </div>
          ))}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

function WorkLogRow({
  row,
  attachments,
  phase,
  isStreaming,
  summaryLabels,
}: {
  row: TraceRow;
  attachments?: Attachment[];
  phase: "streaming" | "settled";
  isStreaming: boolean;
  summaryLabels: { morePaths: (path: string, extraCount: number) => string };
}) {
  if (isGroupRow(row)) {
    return (
      <WorkLogGroupRow
        group={row}
        isStreaming={isStreaming}
        summaryLabels={summaryLabels}
      />
    );
  }
  if (isCallStep(row)) {
    return (
      <WorkLogCallRow
        step={row}
        isStreaming={isStreaming}
        summaryLabels={summaryLabels}
      />
    );
  }
  if (row.kind === "thinking") {
    return <WorkLogThinkingRow content={row.item.content ?? ""} />;
  }
  if (row.kind === "error") {
    return (
      <div className="flex items-start gap-1.5 py-0.5 text-caption">
        <AlertCircle className="mt-0.5 size-3 shrink-0 text-destructive" />
        <span className="text-destructive">{row.item.content}</span>
      </div>
    );
  }
  if (row.kind === "text" && row.item.content?.trim()) {
    return (
      <div className="py-0.5 text-caption text-muted-foreground">
        <IssuePeekAnchorScope scope={`step:${row.seq}`}>
          <RichContent
            content={row.item.content}
            attachments={attachments}
            density="compact"
            phase={phase}
          />
        </IssuePeekAnchorScope>
      </div>
    );
  }
  return null;
}

function WorkLogGroupRow({
  group,
  isStreaming,
  summaryLabels,
}: {
  group: TraceGroupRow;
  isStreaming: boolean;
  summaryLabels: { morePaths: (path: string, extraCount: number) => string };
}) {
  const { t } = useT("chat");
  const [open, setOpen] = useState(false);
  const firstStep = group.steps[0]!;
  const Icon = BADGE_ICON[classifyStepBadge(firstStep)];
  const durationLabel = formatStepDuration(group.durationMs);
  const running = isStreaming && group.steps.some((s) => !s.result);

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger className="flex w-full min-w-0 items-center gap-1.5 rounded-xs py-0.5 text-left text-caption text-muted-foreground transition-colors hover:text-foreground">
        <ChevronRight
          className={cn(
            "size-3 shrink-0 text-faint-foreground transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none",
            open && "rotate-90",
          )}
        />
        {running ? (
          <ThinkingSpinner size={12} />
        ) : (
          <Icon className="size-3 shrink-0 text-muted-foreground" />
        )}
        <span className="shrink-0 font-medium text-foreground/90">{group.tool}</span>
        <span className="truncate text-muted-foreground">
          {t(($) => $.message_list.worklog_group_calls, { count: group.steps.length })}
        </span>
        {durationLabel && (
          <span className="ml-auto shrink-0 text-micro tabular-nums text-faint-foreground">
            {durationLabel}
          </span>
        )}
      </CollapsibleTrigger>
      <CollapsibleContent>
        <div className="mt-0.5 ml-3 border-l border-border/40 pl-2.5 space-y-0.5">
          {group.steps.map((step) => (
            <WorkLogCallRow
              key={step.seq}
              step={step}
              isStreaming={isStreaming}
              summaryLabels={summaryLabels}
            />
          ))}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

function WorkLogCallRow({
  step,
  isStreaming,
  summaryLabels,
}: {
  step: TraceCallStep;
  isStreaming: boolean;
  summaryLabels: { morePaths: (path: string, extraCount: number) => string };
}) {
  const [open, setOpen] = useState(false);
  const badgeKind = classifyStepBadge(step);
  const Icon = BADGE_ICON[badgeKind];
  const summary = useMemo(
    () => traceToolArgSummary(step.call?.input, summaryLabels),
    [step.call?.input, summaryLabels],
  );
  const rawOutput = step.result?.output ?? "";
  const imageResult = useMemo(() => (rawOutput ? readImageResult(rawOutput) : null), [rawOutput]);
  const callDetail = useMemo(
    () => (step.call ? traceEventDetail(step.call) : null),
    [step.call],
  );
  const resultText = useMemo(
    () => (rawOutput && !imageResult ? redactSecrets(unwrapToolOutput(rawOutput)) : ""),
    [imageResult, rawOutput],
  );

  const hasDetail = Boolean(
    (step.call?.input && Object.keys(step.call.input).length > 0) ||
      resultText.trim().length > 0 ||
      imageResult,
  );
  const running = isStreaming && !step.result;
  const durationLabel = formatStepDuration(step.durationMs);
  const tooltip = [step.tool, summary].filter(Boolean).join(" · ");

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <TruncatedTooltip content={tooltip}>
        <CollapsibleTrigger
          disabled={!hasDetail}
          className={cn(
            "flex w-full min-w-0 items-center gap-1.5 rounded-xs py-0.5 text-left text-caption transition-colors",
            hasDetail ? "hover:text-foreground cursor-pointer" : "cursor-default",
          )}
        >
          <ChevronRight
            className={cn(
              "size-3 shrink-0 text-faint-foreground transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none",
              open && "rotate-90",
              !hasDetail && "invisible",
            )}
          />
          {running ? (
            <ThinkingSpinner size={12} />
          ) : (
            <Icon className="size-3 shrink-0 text-muted-foreground" />
          )}
          <span className="max-w-[45%] shrink-0 truncate font-medium text-foreground/90">
            {step.tool}
          </span>
          {summary && (
            <span className="min-w-0 flex-1 truncate text-muted-foreground">
              {summary}
            </span>
          )}
          {durationLabel && (
            <span className="ml-auto shrink-0 text-micro tabular-nums text-faint-foreground">
              {durationLabel}
            </span>
          )}
        </CollapsibleTrigger>
      </TruncatedTooltip>
      {hasDetail && (
        <CollapsibleContent>
          <div className="mt-1 ml-4 overflow-hidden rounded-md border border-border/60 bg-surface/60">
            {callDetail?.kind === "diff" ? (
              <DiffDetailSurface lines={callDetail.lines} path={callDetail.path} />
            ) : callDetail?.kind === "patch" ? (
              <PatchDetailSurface files={callDetail.files} truncated={callDetail.truncated} />
            ) : callDetail?.kind === "file" ? (
              <FileWriteSurface
                text={callDetail.text}
                lineCount={callDetail.lineCount}
                path={callDetail.path}
              />
            ) : callDetail?.kind === "command" ? (
              <CommandDetailSurface command={callDetail.command} params={callDetail.params} />
            ) : callDetail?.kind === "text" && callDetail.text.trim() ? (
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
              <div className={cn(callDetail && "border-t border-border/40")}>
                <ToolDetailSurface
                  text={
                    resultText.length > 4000
                      ? `${resultText.slice(0, 4000)}\n…`
                      : resultText
                  }
                />
              </div>
            )}
          </div>
        </CollapsibleContent>
      )}
    </Collapsible>
  );
}

function WorkLogThinkingRow({ content }: { content: string }) {
  const trimmed = content.trim();
  if (!trimmed) return null;

  return (
    <div
      data-slot="worklog-thinking"
      className="py-0.5 text-caption leading-relaxed text-muted-foreground whitespace-pre-wrap break-words"
    >
      {trimmed}
    </div>
  );
}
