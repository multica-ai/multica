import type { TimelineItem } from "../../common/task-transcript/build-timeline";
import { truncateWithEllipsis } from "@multica/core/utils";
import {
  buildSteps,
  isCallStep,
  type TraceCallStep,
} from "../../common/task-transcript/build-steps";
import {
  readImageResult,
  shortenTracePath,
  stripShellWrapper,
  traceToolArgSummary,
  unwrapToolOutput,
  type TraceSummaryLabels,
} from "../../common/task-transcript/trace-event-presenter";
import { redactSecrets } from "../../common/task-transcript/redact";
import { classifyToolKey } from "../components/chat-stage";
import {
  resolveToolCallEvent,
  toolCallDetailsHidden,
  toolCallEventSummary,
  toolCallText,
  type ToolCallLabels,
  type ToolCallSemantics,
} from "../../common/task-transcript/tool-call-semantics";

export interface ThinkingSourceChip {
  key: string;
  kind: "web" | "file";
  label: string;
  /** Optional single-character domain badge for web sources (zero third-party requests). */
  badge?: string;
  /** Validated http(s) URL for web sources. */
  href?: string;
  /** Full path or clean URL shown on hover/focus. */
  tooltip?: string;
  /** Originating tool call seq for file chips so clicking opens that single file. */
  callSeq?: number;
}

export type ThinkingStepEntry =
  | {
      kind: "search";
      key: string;
      seq: number;
      icon: "globe" | "files";
      label: string;
      activeLabel?: string;
      sources: ThinkingSourceChip[];
      moreSources: ThinkingSourceChip[];
      running: boolean;
      calls: TraceCallStep[];
      inspectable: boolean;
      toolCall?: ToolCallSemantics;
      toolCallSummary?: string;
    }
  | {
      kind: "step";
      key: string;
      seq: number;
      label: string;
      /**
       * Optional structured split for shell commands (`prefix` + monospace
       * `command` + `suffix`) so every locale keeps its grammar while the
       * command itself renders cleanly on a single monospace line.
       */
      commandParts?: {
        prefix: string;
        command: string;
        suffix: string;
      };
      running: boolean;
      call?: TraceCallStep;
      toolCall?: ToolCallSemantics;
      fullThinkingText?: string;
      inspectable: boolean;
    }
  | {
      kind: "narration";
      key: string;
      seq: number;
      content: string;
    }
  | {
      kind: "error";
      key: string;
      seq: number;
      content: string;
    };

export interface ThinkingStepLabels extends TraceSummaryLabels, ToolCallLabels {
  searchWeb: (query: string) => string;
  searchWebActive: (query: string) => string;
  searchWebFallback: string;
  readFiles: (count: number) => string;
  readFile: (target: string) => string;
  searchCode: (query: string) => string;
  runCommand: (command: string) => string;
  editTarget: (target: string) => string;
}

/** First N chips stay directly visible; the remainder fold behind "+N more". */
export const VISIBLE_SOURCE_CHIPS = 3;
const MAX_EXTRACTED_SOURCES = 24;
const THINKING_PREVIEW_MAX = 180;
const LABEL_CLIP_MAX = 120;

const SHELL_PREFIX_RE =
  /^(?:\/[\w./-]*\/)?(?:zsh|bash|sh|fish)\s+(?:-[a-z]+\s+)+([\s\S]+)$/;

/**
 * Unquote a POSIX shell-escaped command argument (including mixed single- and
 * double-quoted segments like `'du ... '"'"'...'` produced by Codex shell
 * wrappers) so the timeline never leaks `/bin/zsh -lc '...'` or quote noise.
 */
function unquotePosixShellArg(raw: string): string {
  const s = raw.trim();
  if (!s.startsWith("'") && !s.startsWith('"')) return s;
  let out = "";
  let i = 0;
  while (i < s.length) {
    const ch = s[i]!;
    if (ch === "'") {
      const end = s.indexOf("'", i + 1);
      if (end === -1) {
        out += s.slice(i + 1);
        break;
      }
      out += s.slice(i + 1, end);
      i = end + 1;
    } else if (ch === '"') {
      i += 1;
      while (i < s.length && s[i] !== '"') {
        if (s[i] === "\\" && i + 1 < s.length) {
          const next = s[i + 1]!;
          if (next === '"' || next === "\\" || next === "$" || next === "`") {
            out += next;
            i += 2;
            continue;
          }
        }
        out += s[i]!;
        i += 1;
      }
      if (i < s.length && s[i] === '"') i += 1;
    } else if (ch === "\\" && i + 1 < s.length) {
      out += s[i + 1]!;
      i += 2;
    } else {
      out += ch;
      i += 1;
    }
  }
  return out;
}

/**
 * Clean, single-line shell command preview for the thinking timeline.
 * Unwraps `/bin/zsh -lc ...` wrappers reliably (even with mixed POSIX quoting)
 * and stops at the first non-empty line so inline heredocs (`python3 - <<'PY'`)
 * stay compact instead of flattening multi-line scripts into one wall of text.
 */
export function summarizeShellCommand(rawCommand: string): string {
  const trimmed = rawCommand.trim();
  if (!trimmed) return "";
  let unwrapped = stripShellWrapper(trimmed);
  if (unwrapped === trimmed) {
    const match = SHELL_PREFIX_RE.exec(trimmed);
    if (match?.[1]) {
      unwrapped = unquotePosixShellArg(match[1]);
    }
  }
  const firstLine = firstNonEmptyLine(unwrapped) || unwrapped;
  return firstLine.replace(/\s+/g, " ").trim();
}

function splitCommandLabel(
  runCommandLabel: (command: string) => string,
  command: string,
): { prefix: string; command: string; suffix: string } {
  const SENTINEL = "\u0000";
  const templated = runCommandLabel(SENTINEL);
  const idx = templated.indexOf(SENTINEL);
  if (idx === -1) {
    return { prefix: "", command, suffix: "" };
  }
  return {
    prefix: templated.slice(0, idx).trimEnd(),
    command,
    suffix: templated.slice(idx + SENTINEL.length).trimStart(),
  };
}

function extractWebQueryFromOutput(rawOutput: string | undefined): string {
  if (!rawOutput) return "";
  const decoded = unwrapToolOutput(rawOutput).trim();
  if (!decoded.startsWith("{")) return "";
  try {
    const parsed = JSON.parse(decoded) as Record<string, unknown>;
    return cleanString(parsed.query) || cleanString(parsed.url);
  } catch {
    return "";
  }
}

function formatWebQueryDisplay(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const url = isSafeExternalHttpUrl(trimmed);
  if (!url) return trimmed;
  const host = cleanDisplayHost(url.hostname);
  return url.pathname === "/" ? host : `${host}${url.pathname}`;
}

const STRIP_SUBDOMAINS = new Set(["www", "docs", "m", "mobile", "api", "developer", "developers"]);

function cleanString(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function clip(value: string, max: number): string {
  return truncateWithEllipsis(value, max + 1);
}

function firstNonEmptyLine(value: string | undefined): string {
  if (!value) return "";
  for (const line of value.split("\n")) {
    const trimmed = line.trim();
    if (trimmed.length > 0) return trimmed;
  }
  return "";
}

function fileBasename(filePath: string): string {
  const normalized = filePath.replace(/\\/g, "/").replace(/\/+$/, "");
  const idx = normalized.lastIndexOf("/");
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

function isSafeExternalHttpUrl(raw: string): URL | null {
  try {
    const url = new URL(raw);
    if (url.protocol !== "http:" && url.protocol !== "https:") return null;
    if (url.username || url.password) return null;
    const host = url.hostname.toLowerCase();
    if (
      !host ||
      host === "localhost" ||
      host === "127.0.0.1" ||
      host === "::1" ||
      host.endsWith(".local")
    ) {
      return null;
    }
    return url;
  } catch {
    return null;
  }
}

function domainBadgeForHost(hostname: string): string {
  const parts = hostname.toLowerCase().split(".").filter(Boolean);
  if (parts.length === 0) return "";
  const primary =
    parts.length >= 2 && STRIP_SUBDOMAINS.has(parts[0]!) ? parts[1]! : parts[0]!;
  const ch = primary.replace(/[^a-z0-9]/gi, "").charAt(0);
  return ch ? ch.toUpperCase() : "";
}

function cleanDisplayHost(hostname: string): string {
  return hostname.replace(/^www\./i, "");
}

function normalizeUrlKey(url: URL): string {
  const path = url.pathname.replace(/\/+$/, "") || "/";
  return `${url.hostname.toLowerCase()}${path}${url.search}`;
}

function makeWebSourceChip(url: URL, title?: string): ThinkingSourceChip {
  const host = cleanDisplayHost(url.hostname);
  const cleanTitle = (title ?? "").replace(/\s+/g, " ").trim();
  const displayPath = `${host}${url.pathname === "/" ? "" : url.pathname}`;
  const titleAddsInfo =
    cleanTitle.length > 0 &&
    cleanTitle.toLowerCase() !== host.toLowerCase() &&
    !cleanTitle.startsWith("http://") &&
    !cleanTitle.startsWith("https://");
  const rawLabel = titleAddsInfo
    ? `${host} · ${clip(cleanTitle, 32)}`
    : clip(displayPath, 42);
  return {
    key: normalizeUrlKey(url),
    kind: "web",
    label: rawLabel,
    badge: domainBadgeForHost(url.hostname),
    href: url.href,
    tooltip: clip(`${host}${url.pathname === "/" ? "" : url.pathname}${url.search}`, 120),
  };
}

function collectJsonWebSources(
  node: unknown,
  add: (rawUrl: string, title?: string) => void,
  depth = 0,
): void {
  if (depth > 5 || node == null) return;
  if (Array.isArray(node)) {
    for (const item of node) {
      collectJsonWebSources(item, add, depth + 1);
    }
    return;
  }
  if (typeof node !== "object") return;
  const rec = node as Record<string, unknown>;
  const rawUrl =
    cleanString(rec.url) || cleanString(rec.href) || cleanString(rec.link) || cleanString(rec.uri);
  if (rawUrl) {
    const title = cleanString(rec.title) || cleanString(rec.name) || cleanString(rec.site_name);
    add(rawUrl, title || undefined);
  }
  for (const key of ["results", "items", "sources", "citations", "pages", "data", "content"]) {
    if (key in rec) {
      collectJsonWebSources(rec[key], add, depth + 1);
    }
  }
}

const MARKDOWN_LINK_RE = /\[([^\]\n]{1,120})\]\((https?:\/\/[^\s)<>"]+)\)/g;
const BARE_URL_RE = /\bhttps?:\/\/[^\s<>"'`)\]]+/g;

function stripTrailingUrlPunctuation(raw: string): string {
  return raw.replace(/[.,;:!?'"`]+$/, "");
}

/**
 * Best-effort client-side extraction of web source chips from a search/fetch
 * tool call's input and result output. Safely ignores non-http(s) links,
 * credentials, and local addresses, and deduplicates by normalized URL.
 */
export function extractWebSources(
  input: Record<string, unknown> | undefined,
  rawOutput: string | undefined,
): ThinkingSourceChip[] {
  const byKey = new Map<string, ThinkingSourceChip>();
  const add = (rawUrl: string, title?: string) => {
    if (byKey.size >= MAX_EXTRACTED_SOURCES) return;
    const cleaned = stripTrailingUrlPunctuation(rawUrl.trim());
    const url = isSafeExternalHttpUrl(cleaned);
    if (!url) return;
    const key = normalizeUrlKey(url);
    const existing = byKey.get(key);
    // Prefer an entry that carries a human title over a bare URL hit.
    if (existing && (!title || existing.label.includes(" · "))) return;
    byKey.set(key, makeWebSourceChip(url, title));
  };

  if (input) {
    const inputUrl = cleanString(input.url) || cleanString(input.href);
    if (inputUrl) add(inputUrl);
    if (Array.isArray(input.urls)) {
      for (const item of input.urls) {
        if (typeof item === "string") add(item);
      }
    }
  }

  if (rawOutput && rawOutput.trim().length > 0) {
    const decoded = redactSecrets(unwrapToolOutput(rawOutput));
    const trimmed = decoded.trim();
    if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
      try {
        collectJsonWebSources(JSON.parse(trimmed), add);
      } catch {
        // Fall through to markdown / bare URL scanning.
      }
    }

    for (const match of decoded.matchAll(MARKDOWN_LINK_RE)) {
      add(match[2]!, match[1]);
    }
    for (const match of decoded.matchAll(BARE_URL_RE)) {
      add(match[0]!);
    }
  }

  return [...byKey.values()];
}

function callHasInspectableDetail(step: TraceCallStep): boolean {
  if (step.call?.detailsHidden || step.result?.detailsHidden) return false;
  const hasInput = Boolean(step.call?.input && Object.keys(step.call.input).length > 0);
  const rawOutput = step.result?.output ?? "";
  if (hasInput) return true;
  if (rawOutput.trim().length > 0) return true;
  if (rawOutput && readImageResult(rawOutput)) return true;
  return false;
}

function isShellCommandStep(step: TraceCallStep): boolean {
  const input = step.call?.input;
  if (input && typeof input.path !== "string" && typeof input.file_path !== "string") {
    if (cleanString(input.command) || cleanString(input.cmd)) return true;
  }
  return classifyToolKey(step.tool) === "running_command";
}

function isFileReadStep(step: TraceCallStep): boolean {
  if (toolCallDetailsHidden(step.call, step.result)) return false;
  const resolved = resolveToolCallEvent(step.tool, step.call);
  if (resolved || isShellCommandStep(step)) return false;
  return classifyToolKey(step.tool) === "reading_files";
}

function fileTargetFromCall(step: TraceCallStep): string {
  const input = step.call?.input;
  if (!input) return "";
  return (
    cleanString(input.file_path) ||
    cleanString(input.path) ||
    cleanString(input.directory) ||
    cleanString(input.pattern)
  );
}

function makeFileChip(rawPath: string, callSeq: number): ThinkingSourceChip {
  const base = fileBasename(rawPath) || rawPath;
  const shortPath = shortenTracePath(rawPath);
  return {
    key: `f:${callSeq}:${rawPath}`,
    kind: "file",
    label: clip(base, 34),
    tooltip: shortPath !== base ? shortPath : rawPath,
    callSeq,
  };
}

function splitChips(chips: ThinkingSourceChip[]): {
  sources: ThinkingSourceChip[];
  moreSources: ThinkingSourceChip[];
} {
  if (chips.length <= VISIBLE_SOURCE_CHIPS) {
    return { sources: chips, moreSources: [] };
  }
  return {
    sources: chips.slice(0, VISIBLE_SOURCE_CHIPS),
    moreSources: chips.slice(VISIBLE_SOURCE_CHIPS),
  };
}

/**
 * Derive clean, human-readable timeline entries for `ChatThinkingStream`
 * directly from real `ChatTimelineItem[]` stream events.
 *
 * - Pairs `tool_use` / `tool_result` via shared `buildSteps`.
 * - Folds consecutive file-read calls (2+) into one file-lookup row with chips.
 * - Extracts clickable source chips from web search/fetch calls.
 * - Marks inspectable steps silently (no noisy chevrons at rest).
 */
export function buildThinkingEntries(
  items: TimelineItem[],
  labels: ThinkingStepLabels,
): { entries: ThinkingStepEntry[]; stepCount: number } {
  const rawSteps = buildSteps(items);

  // Meaningful step count mirrors the existing semantics: count paired calls +
  // thinking + errors, ignoring orphan empty results and sandwiched prose.
  let stepCount = 0;
  for (const step of rawSteps) {
    if (step.kind === "call") {
      if (!step.call && !(step.result?.output ?? "").trim()) continue;
      stepCount += 1;
    } else if (step.kind === "thinking" || step.kind === "error") {
      stepCount += 1;
    }
  }
  stepCount = Math.max(stepCount, rawSteps.length > 0 ? 1 : 0);

  const entries: ThinkingStepEntry[] = [];
  let i = 0;

  while (i < rawSteps.length) {
    const step = rawSteps[i]!;

    if (step.kind === "thinking") {
      const full = (step.item.content ?? "").trim();
      if (full.length > 0) {
        const firstLine = firstNonEmptyLine(full);
        const preview = clip(firstLine, THINKING_PREVIEW_MAX);
        const hasMore = full.includes("\n") || full.length > preview.length;
        entries.push({
          kind: "step",
          key: `think:${step.seq}`,
          seq: step.seq,
          label: preview,
          running: false,
          fullThinkingText: hasMore ? full : undefined,
          inspectable: hasMore,
        });
      }
      i += 1;
      continue;
    }

    if (step.kind === "error") {
      const text = (step.item.content ?? "").trim();
      if (text.length > 0) {
        entries.push({
          kind: "error",
          key: `err:${step.seq}`,
          seq: step.seq,
          content: text,
        });
      }
      i += 1;
      continue;
    }

    if (step.kind === "text") {
      const content = (step.item.content ?? "").trim();
      if (content.length > 0) {
        entries.push({
          kind: "narration",
          key: `text:${step.seq}`,
          seq: step.seq,
          content: step.item.content ?? "",
        });
      }
      i += 1;
      continue;
    }

    if (!isCallStep(step)) {
      i += 1;
      continue;
    }

    if (!step.call && !(step.result?.output ?? "").trim()) {
      i += 1;
      continue;
    }

    const detailsHidden = toolCallDetailsHidden(step.call, step.result);
    const resolved = resolveToolCallEvent(step.tool, step.call, detailsHidden);

    // Withheld calls retain only their raw or protocol-carried name. In
    // particular, a hidden SKILL.md read must not expose its path.
    if (detailsHidden && !resolved) {
      entries.push({
        kind: "step",
        key: `call:${step.seq}`,
        seq: step.seq,
        label: step.tool || "Tool",
        running: !step.result,
        call: step,
        inspectable: false,
      });
      i += 1;
      continue;
    }

    // Skill and MCP calls share one semantic presentation across every
    // timeline, while web results keep their source chips and active shimmer.
    if (resolved) {
      const argSummary = toolCallEventSummary(
        resolved,
        step.call,
        detailsHidden,
        (input) => traceToolArgSummary(input, labels),
        labels,
      );
      const allSources = extractWebSources(
        detailsHidden ? undefined : step.call?.input,
        detailsHidden ? undefined : step.result?.output,
      );
      const { sources, moreSources } = splitChips(allSources);
      const toolCallSummary = clip(argSummary, LABEL_CLIP_MAX);
      entries.push({
        kind: "search",
        key: `call:${step.seq}`,
        seq: step.seq,
        icon: "files",
        label: toolCallText(resolved, toolCallSummary, labels),
        sources,
        moreSources,
        running: !step.result,
        calls: [step],
        inspectable: callHasInspectableDetail(step),
        toolCall: resolved,
        toolCallSummary,
      });
      i += 1;
      continue;
    }

    const toolKey = classifyToolKey(step.tool);

    // 1. Web search / web fetch → Globe node + extracted clickable source chips
    if (toolKey === "searching_web") {
      const allSources = extractWebSources(step.call?.input, step.result?.output);
      const rawQuery =
        cleanString(step.call?.input?.query) ||
        cleanString(step.call?.input?.url) ||
        extractWebQueryFromOutput(step.result?.output) ||
        traceToolArgSummary(step.call?.input, labels) ||
        (allSources[0]?.href ? allSources[0].href : "");
      const query = formatWebQueryDisplay(rawQuery);
      const { sources, moreSources } = splitChips(allSources);
      entries.push({
        kind: "search",
        key: `web:${step.seq}`,
        seq: step.seq,
        icon: "globe",
        label: query ? labels.searchWeb(clip(query, 90)) : labels.searchWebFallback,
        activeLabel: query
          ? labels.searchWebActive(clip(query, 90))
          : labels.searchWebFallback,
        sources,
        moreSources,
        running: !step.result,
        calls: [step],
        inspectable: callHasInspectableDetail(step),
      });
      i += 1;
      continue;
    }

    // 2. Consecutive file reads / directory lookups (2+) → single step + file chips
    if (isFileReadStep(step)) {
      const batch: TraceCallStep[] = [step];
      let j = i + 1;
      while (j < rawSteps.length) {
        const next = rawSteps[j]!;
        if (next.kind === "call" && isFileReadStep(next)) {
          batch.push(next);
          j += 1;
        } else {
          break;
        }
      }

      if (batch.length >= 2) {
        const chips: ThinkingSourceChip[] = [];
        const seen = new Set<string>();
        for (const callStep of batch) {
          const target = fileTargetFromCall(callStep);
          if (!target || seen.has(target)) continue;
          seen.add(target);
          chips.push(makeFileChip(target, callStep.seq));
        }
        const { sources, moreSources } = splitChips(chips);
        entries.push({
          kind: "search",
          key: `files:${step.seq}`,
          seq: step.seq,
          icon: "files",
          label: labels.readFiles(batch.length),
          sources,
          moreSources,
          running: batch.some((c) => !c.result),
          calls: batch,
          inspectable: batch.some(callHasInspectableDetail),
        });
        i = j;
        continue;
      }

      // Single file read
      const target = fileTargetFromCall(step);
      const displayTarget = target ? shortenTracePath(target) : "";
      const label = displayTarget
        ? labels.readFile(clip(displayTarget, 90))
        : step.tool || labels.readFiles(1);
      entries.push({
        kind: "search",
        key: `file:${step.seq}`,
        seq: step.seq,
        icon: "files",
        label,
        sources: [],
        moreSources: [],
        running: !step.result,
        calls: [step],
        inspectable: callHasInspectableDetail(step),
      });
      i += 1;
      continue;
    }

    // 3. Code search (Grep / find_by_name / code_search)
    if (toolKey === "searching_code") {
      const query =
        cleanString(step.call?.input?.query) ||
        cleanString(step.call?.input?.pattern) ||
        traceToolArgSummary(step.call?.input, labels);
      const label = query ? labels.searchCode(clip(query, 90)) : step.tool;
      entries.push({
        kind: "search",
        key: `code:${step.seq}`,
        seq: step.seq,
        icon: "files",
        label,
        sources: [],
        moreSources: [],
        running: !step.result,
        calls: [step],
        inspectable: callHasInspectableDetail(step),
      });
      i += 1;
      continue;
    }

    // 4. Shell command / File edit / Generic or MCP tool
    const argSummary = traceToolArgSummary(step.call?.input, labels);
    let label: string;
    let commandParts: { prefix: string; command: string; suffix: string } | undefined;
    if (isShellCommandStep(step)) {
      const rawCmd =
        cleanString(step.call?.input?.command) || cleanString(step.call?.input?.cmd);
      const summarized = rawCmd ? summarizeShellCommand(rawCmd) : "";
      const cleanedCmd = summarized ? clip(summarized, LABEL_CLIP_MAX) : argSummary;
      if (cleanedCmd) {
        label = labels.runCommand(cleanedCmd);
        commandParts = splitCommandLabel(labels.runCommand, cleanedCmd);
      } else {
        label = step.tool;
      }
    } else if (toolKey === "making_edits") {
      label = argSummary ? labels.editTarget(clip(argSummary, LABEL_CLIP_MAX)) : step.tool;
    } else {
      label = argSummary
        ? `${step.tool} · ${clip(argSummary, LABEL_CLIP_MAX)}`
        : step.tool || "Tool";
    }

    entries.push({
      kind: "step",
      key: `call:${step.seq}`,
      seq: step.seq,
      label,
      ...(commandParts ? { commandParts } : {}),
      running: !step.result,
      call: step,
      inspectable: callHasInspectableDetail(step),
    });
    i += 1;
  }

  return { entries, stepCount };
}
