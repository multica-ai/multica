import type { TaskMessagePayload } from "@multica/core/types";
import { buildSteps, isCallStep, type TraceStep } from "../../common/task-transcript/build-steps";
import { buildTimeline, type TimelineItem } from "../../common/task-transcript/build-timeline";
import { redactSecrets } from "../../common/task-transcript/redact";
import { traceEventSummary, traceToolArgSummary } from "../../common/task-transcript/trace-event-presenter";

export type HeaderStepKind =
  | "think"
  | "search"
  | "read"
  | "edit"
  | "run"
  | "write"
  | "tool"
  | "error";

export interface HeaderLiveStep {
  id: string;
  kind: HeaderStepKind;
  label: string;
  /** Short factual note shown on the right of a step row (real duration only). */
  detail?: string;
  /** True when a tool call has started and has not returned a result yet. */
  isPending: boolean;
}

export interface HeaderStepFallbacks {
  thinking: string;
  error: string;
  formatText?: (text: string) => string;
}

/**
 * Classifies a provider tool name into a compact visual category for the
 * header activity panel. Covers Claude, Codex, Gemini, and MCP tool names.
 */
export function classifyHeaderToolKind(toolName: string | undefined): HeaderStepKind {
  const name = (toolName ?? "").trim().toLowerCase();
  if (!name) return "tool";
  if (/(?:^|[_.:/-])(web_?search|web_?fetch|search_?web|read_?url|fetch_?url|browse|grep|search|find_?by_?name|ripgrep|rg|code_?search)/.test(name)) {
    return "search";
  }
  if (/(?:^|[_.:/-])(bash|shell|exec|exec_?command|run_?command|terminal|cmd|command_status)/.test(name)) {
    return "run";
  }
  if (/(?:^|[_.:/-])(write|edit|multi_?edit|patch|apply_?patch|replace|create_?file|delete_?file)/.test(name)) {
    return "edit";
  }
  if (/(?:^|[_.:/-])(read|view_?file|glob|list_?dir|ls|cat|inspect|outline)/.test(name)) {
    return "read";
  }
  return "tool";
}

/** Formats wall-clock elapsed time as `m:ss` (or `h:mm:ss` past one hour). */
export function formatCompactClock(fromIso: string | null | undefined, nowMs: number): string {
  if (!fromIso) return "";
  const start = Date.parse(fromIso);
  if (!Number.isFinite(start)) return "";
  const totalSeconds = Math.max(0, Math.floor((nowMs - start) / 1000));
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = String(totalSeconds % 60).padStart(2, "0");
  return hours > 0
    ? `${hours}:${String(minutes).padStart(2, "0")}:${seconds}`
    : `${minutes}:${seconds}`;
}

/** Formats a single completed step's measured duration when known. */
export function formatStepDuration(durationMs: number | undefined): string | undefined {
  if (durationMs === undefined || !Number.isFinite(durationMs) || durationMs <= 0) {
    return undefined;
  }
  if (durationMs < 1000) return `${Math.round(durationMs)}ms`;
  const seconds = durationMs / 1000;
  if (seconds < 10) return `${seconds.toFixed(1)}s`;
  if (seconds < 60) return `${Math.round(seconds)}s`;
  const mins = Math.floor(seconds / 60);
  const rem = Math.round(seconds % 60);
  return `${mins}m ${rem}s`;
}

function summarizeStep(step: TraceStep, fallbacks: HeaderStepFallbacks): HeaderLiveStep | null {
  const format = fallbacks.formatText ?? ((text: string) => text);

  if (isCallStep(step)) {
    const label = redactSecrets(
      traceToolArgSummary(step.call?.input, { formatText: format }) || step.tool,
    ).trim();
    if (!label) return null;
    return {
      id: `call-${step.seq}`,
      kind: classifyHeaderToolKind(step.tool),
      label,
      detail: formatStepDuration(step.durationMs),
      isPending: !step.result,
    };
  }

  if (step.kind === "text") {
    const text = redactSecrets(format(step.item.content ?? "")).replace(/\s+/g, " ").trim();
    if (!text) return null;
    return {
      id: `text-${step.seq}`,
      kind: "write",
      label: text,
      isPending: false,
    };
  }

  if (step.kind === "thinking") {
    const preview = traceEventSummary({
      type: "thinking",
      content: redactSecrets(format(step.item.content ?? "")),
    }).trim();
    return {
      id: `think-${step.seq}`,
      kind: "think",
      label: preview || fallbacks.thinking,
      isPending: false,
    };
  }

  if (step.kind === "error") {
    return {
      id: `err-${step.seq}`,
      kind: "error",
      label: fallbacks.error,
      isPending: false,
    };
  }

  return null;
}

/**
 * Derives the recent steps (for the expanded panel) and the single headline
 * step (for the collapsed pill / multi-agent row) from an already-built
 * timeline. Matches `InlineCommentRun` priority: an unfinished tool call wins
 * over completed steps until it finishes.
 */
export function deriveHeaderLiveStepsFromTimeline(
  timeline: readonly TimelineItem[],
  fallbacks: HeaderStepFallbacks,
  maxRecent = 3,
): {
  current: HeaderLiveStep | null;
  recent: HeaderLiveStep[];
} {
  if (timeline.length === 0) {
    return { current: null, recent: [] };
  }

  const rawSteps = buildSteps(timeline as TimelineItem[]);
  const steps: HeaderLiveStep[] = [];
  let pendingStep: HeaderLiveStep | null = null;

  for (const raw of rawSteps) {
    const summarized = summarizeStep(raw, fallbacks);
    if (!summarized) continue;
    steps.push(summarized);
    if (isCallStep(raw) && !raw.result) {
      pendingStep = summarized;
    }
  }

  const latest = steps[steps.length - 1] ?? null;
  const current = pendingStep ?? latest;
  const recent = steps.slice(-maxRecent);
  if (
    pendingStep &&
    recent.length === maxRecent &&
    !recent.some((s) => s.id === pendingStep!.id)
  ) {
    return { current, recent: [...recent.slice(1), pendingStep] };
  }
  return { current, recent };
}

/** Convenience wrapper for callers starting from raw task message payloads. */
export function deriveHeaderLiveSteps(
  messages: TaskMessagePayload[] | undefined,
  fallbacks: HeaderStepFallbacks,
  maxRecent = 3,
): {
  current: HeaderLiveStep | null;
  recent: HeaderLiveStep[];
} {
  if (!messages || messages.length === 0) {
    return { current: null, recent: [] };
  }
  return deriveHeaderLiveStepsFromTimeline(buildTimeline(messages), fallbacks, maxRecent);
}
