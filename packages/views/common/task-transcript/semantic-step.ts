import type { TraceCallStep, TraceGroupRow, TraceRow } from "./build-steps";
import { isCallStep, isGroupRow } from "./build-steps";
import { redactSecrets } from "./redact";
import { semanticStepCategory, type SemanticStepCategory } from "./step-icon";
import {
  traceEventDetail,
  traceEventSummary,
  traceToolArgSummary,
  unwrapToolOutput,
  type TraceSummaryLabels,
} from "./trace-event-presenter";

export type CommandExitStatus = "passed" | "failed" | "unknown";

export interface StepDiffStat {
  added: number;
  removed: number;
}

export interface SemanticStepVerbs {
  run: string;
  edit: string;
  write: string;
  search: string;
  read: string;
  tool: string;
  thinking: string;
  message: string;
  error: string;
  groupCount: (count: number) => string;
  morePaths?: (path: string, extraCount: number) => string;
}

export interface SemanticStepDescription {
  category: SemanticStepCategory;
  /** Short human verb (e.g. "Edit", "Run", "Read") — empty when raw text carries itself. */
  verb: string;
  /** Concise target/summary (e.g. "button.tsx", "pnpm test"). */
  target: string;
  /** True when target is code/path/command and should render in monospace. */
  targetMono: boolean;
  /** Line diff counts for edit/write/patch calls, when available. */
  diffStat: StepDiffStat | null;
  /** Honest command exit status — only "passed"/"failed" when output explicitly carries an exit code. */
  commandStatus: CommandExitStatus;
  /** Raw provider tool slug, kept strictly for hover tooltip / expanded diagnostics. */
  rawTool: string | null;
  /** Full hover tooltip preserving tool provenance + full summary. */
  tooltip: string;
}

const STANDALONE_EXIT_CODE_LINE_RE =
  /^(?:(?:command\s+)?exited\s+with\s+(?:code|status)\s+(-?\d+)|exit\s+(?:code|status)\s*[:=]\s*(-?\d+))\.?$/i;

function matchStandaloneExitLine(line: string): CommandExitStatus | null {
  const match = STANDALONE_EXIT_CODE_LINE_RE.exec(line.trim());
  const rawCode = match?.[1] ?? match?.[2];
  if (rawCode === undefined) return null;
  const code = Number.parseInt(rawCode, 10);
  if (!Number.isFinite(code)) return null;
  return code === 0 ? "passed" : "failed";
}

/**
 * Only returns "passed" or "failed" when the tool output's own leading or
 * trailing status line explicitly records a numeric exit code (e.g.
 * `Command exited with code 0.` at the start, or `Exit code: 1` at the end).
 * Mid-output stdout lines containing phrases like `exit code 1` are ignored
 * so test/search logs never fabricate pass or fail badges.
 */
export function parseCommandExitStatus(rawOutput: string | undefined): CommandExitStatus {
  if (!rawOutput) return "unknown";
  const lines = unwrapToolOutput(rawOutput)
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
  if (lines.length === 0) return "unknown";

  const firstStatus = matchStandaloneExitLine(lines[0]!);
  if (firstStatus !== null) return firstStatus;

  if (lines.length > 1) {
    const lastStatus = matchStandaloneExitLine(lines[lines.length - 1]!);
    if (lastStatus !== null) return lastStatus;
  }

  return "unknown";
}

const KNOWN_BRAND_TOKENS: Record<string, string> = {
  github: "GitHub",
  gitlab: "GitLab",
  openai: "OpenAI",
  youtube: "YouTube",
  posthog: "PostHog",
  feishu: "Feishu",
  mcp: "MCP",
};

function titleCaseToken(token: string): string {
  if (!token) return "";
  return token
    .split(/[_-]+/)
    .filter(Boolean)
    .map((word) => KNOWN_BRAND_TOKENS[word.toLowerCase()] ?? word[0]!.toUpperCase() + word.slice(1))
    .join(" ");
}

/**
 * Converts `mcp__github__create_pull_request` into `GitHub · Create pull request`
 * so raw provider slugs stay out of primary UI chrome.
 */
export function humanizeMcpTool(tool: string): string | null {
  if (!tool.startsWith("mcp__")) return null;
  const parts = tool.slice(5).split("__").filter(Boolean);
  if (parts.length === 0) return null;
  if (parts.length === 1) return titleCaseToken(parts[0]!);
  const server = titleCaseToken(parts[0]!);
  const action = parts
    .slice(1)
    .join(" ")
    .replace(/[_-]+/g, " ")
    .trim();
  const formattedAction = action ? action[0]!.toUpperCase() + action.slice(1) : "";
  return formattedAction ? `${server} · ${formattedAction}` : server;
}

export function extractCallDiffStat(step: TraceCallStep): StepDiffStat | null {
  if (!step.call) return null;
  const detail = traceEventDetail(step.call);
  let added = 0;
  let removed = 0;

  if (detail.kind === "diff") {
    for (const line of detail.lines) {
      if (line.kind === "add") added += 1;
      else if (line.kind === "remove") removed += 1;
    }
  } else if (detail.kind === "file") {
    added = detail.lineCount;
  } else if (detail.kind === "patch") {
    for (const file of detail.files) {
      if (file.body.kind === "diff") {
        for (const line of file.body.lines) {
          if (line.kind === "add") added += 1;
          else if (line.kind === "remove") removed += 1;
        }
      } else if (file.body.kind === "file") {
        added += file.body.lineCount;
      }
    }
  } else {
    return null;
  }

  return added > 0 || removed > 0 ? { added, removed } : null;
}

export function formatStepDuration(durationMs: number | undefined): string {
  if (durationMs === undefined || !Number.isFinite(durationMs) || durationMs <= 0) return "";
  if (durationMs < 1000) return `${Math.max(100, Math.round(durationMs / 100) * 100)}ms`;
  const seconds = durationMs / 1000;
  if (seconds < 60) return `${seconds < 10 ? seconds.toFixed(1) : Math.round(seconds)}s`;
  const minutes = Math.floor(seconds / 60);
  const rem = Math.round(seconds % 60);
  return `${minutes}m ${rem}s`;
}

function verbForCategory(category: SemanticStepCategory, verbs: SemanticStepVerbs): string {
  switch (category) {
    case "command":
      return verbs.run;
    case "edit":
      return verbs.edit;
    case "write":
      return verbs.write;
    case "search":
      return verbs.search;
    case "read":
      return verbs.read;
    case "thinking":
      return verbs.thinking;
    case "error":
      return verbs.error;
    case "text":
      return verbs.message;
    default:
      return verbs.tool;
  }
}

function groupDiffStat(group: TraceGroupRow): StepDiffStat | null {
  let added = 0;
  let removed = 0;
  for (const step of group.steps) {
    const stat = extractCallDiffStat(step);
    if (!stat) continue;
    added += stat.added;
    removed += stat.removed;
  }
  return added > 0 || removed > 0 ? { added, removed } : null;
}

export function describeSemanticStep(
  row: TraceRow,
  verbs: SemanticStepVerbs,
  labels?: TraceSummaryLabels,
): SemanticStepDescription {
  const formatText = labels?.formatText;

  if (isGroupRow(row)) {
    const first = row.steps[0];
    const category = first ? semanticStepCategory(first) : "tool";
    const firstArg = first
      ? redactSecrets(
          traceToolArgSummary(first.call?.input, {
            formatText,
            morePaths: verbs.morePaths ?? labels?.morePaths,
          }),
        )
      : "";
    const humanized = category === "tool" ? humanizeMcpTool(row.tool) : null;
    const verb = humanized ?? verbForCategory(category, verbs);
    const countText = verbs.groupCount(row.steps.length);
    const target = firstArg ? `${countText} · ${firstArg}` : countText;
    return {
      category,
      verb,
      target,
      targetMono: category === "read" || category === "edit" || category === "write" || category === "command",
      diffStat: groupDiffStat(row),
      commandStatus: "unknown",
      rawTool: row.tool || null,
      tooltip: [row.tool || verb, firstArg, countText].filter(Boolean).join(" · "),
    };
  }

  if (isCallStep(row)) {
    const category = semanticStepCategory(row);
    const argSummary = redactSecrets(
      traceToolArgSummary(row.call?.input, {
        formatText,
        morePaths: verbs.morePaths ?? labels?.morePaths,
      }) || (row.result ? traceEventSummary(row.result, { formatText }) : ""),
    );
    const humanized = category === "tool" ? humanizeMcpTool(row.tool) : null;
    const verb = humanized ?? verbForCategory(category, verbs);
    const sameAsVerb = row.tool.trim().toLowerCase() === verb.trim().toLowerCase();
    const target = argSummary || (humanized || sameAsVerb ? "" : row.tool);
    const diffStat = extractCallDiffStat(row);
    const commandStatus =
      category === "command" ? parseCommandExitStatus(row.result?.output) : "unknown";
    const tooltip = [row.tool || verb, argSummary].filter(Boolean).join(" · ");

    return {
      category,
      verb,
      target,
      targetMono:
        category === "command" ||
        category === "edit" ||
        category === "write" ||
        category === "read" ||
        category === "search",
      diffStat,
      commandStatus,
      rawTool: row.tool || null,
      tooltip,
    };
  }

  if (row.kind === "thinking") {
    const preview = traceEventSummary({
      type: "thinking",
      content: redactSecrets(formatText ? formatText(row.item.content ?? "") : (row.item.content ?? "")),
    });
    return {
      category: "thinking",
      verb: verbs.thinking,
      target: preview,
      targetMono: false,
      diffStat: null,
      commandStatus: "unknown",
      rawTool: null,
      tooltip: preview || verbs.thinking,
    };
  }

  if (row.kind === "text") {
    const preview =
      traceEventSummary({
        ...row.item,
        content: redactSecrets(formatText ? formatText(row.item.content ?? "") : (row.item.content ?? "")),
      }) || verbs.message;
    return {
      category: "text",
      verb: "",
      target: preview,
      targetMono: false,
      diffStat: null,
      commandStatus: "unknown",
      rawTool: null,
      tooltip: preview,
    };
  }

  const errorPreview =
    traceEventSummary({
      ...row.item,
      content: redactSecrets(formatText ? formatText(row.item.content ?? "") : (row.item.content ?? "")),
    }) || verbs.error;
  return {
    category: "error",
    verb: verbs.error,
    target: errorPreview === verbs.error ? "" : errorPreview,
    targetMono: false,
    diffStat: null,
    commandStatus: "unknown",
    rawTool: null,
    tooltip: errorPreview,
  };
}
