import type { TelepathyKind } from "../types";

/**
 * Telepathy in a run's step stream.
 *
 * An agent sends a Telepathy message in one of three ways, and every surface
 * that shows a run's steps (the chat's live steps, the status pill, the issue
 * run transcript) reads them through the helpers here so each form is told
 * apart from an ordinary tool call or reply the same way everywhere:
 *
 * - the daemon's MCP tool: a `tool_use` whose tool name ends in
 *   `telepathy_send` (input `{ message, kind?, sensitive_reply? }`), with
 *   `telepathy_wait` to hold for the reply;
 * - the CLI: a shell `tool_use` whose command starts with
 *   `multica telepathy send` (or `wait`);
 * - a marker line in the agent's written text: `⟪telepathy⟫ ` (ask) or
 *   `⟪telepathy:share⟫ ` (share), or their ASCII forms, at the start of a line
 *   (after up to three spaces) and outside a fenced code block. The rules
 *   mirror the daemon's marker reader, so a line the daemon would not send is
 *   never drawn as a Telepathy message.
 */

/** A send, or a hold for the reply to an earlier send. */
export type TelepathyStepAction = "send" | "wait";

export interface TelepathyToolStep {
  action: TelepathyStepAction;
  /** How the agent called it. */
  via: "tool" | "cli";
  /** An ask or a share. A wait is always for an ask's reply. */
  kind: TelepathyKind;
  /** The message text; empty for a wait, or when the text is not in the call. */
  message: string;
  /** The agent holds for the reply: the wait tool, or `send --wait`. */
  waits: boolean;
  /** The agent asked for a reply kept out of the visible history. */
  sensitiveReply: boolean;
}

const TOOL_NAME_RE = /(?:^|__|[.:/-])telepathy_(send|wait)$/i;

function readKind(value: unknown): TelepathyKind {
  return typeof value === "string" && value.trim().toLowerCase() === "share" ? "share" : "ask";
}

function readArgs(input: Record<string, unknown> | undefined): Record<string, unknown> {
  if (!input) return {};
  // Some backends wrap an MCP call's arguments one level down.
  const nested = input.arguments;
  if (nested && typeof nested === "object" && !Array.isArray(nested)) {
    return nested as Record<string, unknown>;
  }
  return input;
}

function readMcpCall(tool: string, input: Record<string, unknown> | undefined): TelepathyToolStep | null {
  const match = TOOL_NAME_RE.exec(tool.trim());
  if (!match) return null;
  const args = readArgs(input);
  if (match[1]!.toLowerCase() === "wait") {
    return { action: "wait", via: "tool", kind: "ask", message: "", waits: true, sensitiveReply: false };
  }
  const kind = readKind(args.kind);
  return {
    action: "send",
    via: "tool",
    kind,
    message: typeof args.message === "string" ? args.message.trim() : "",
    waits: false,
    sensitiveReply: kind === "ask" && args.sensitive_reply === true,
  };
}

// A shell's login wrapper (`bash -lc '…'`) around the real command.
const SHELL_WRAPPER_RE = /^(?:\/[\w./-]*\/)?(?:zsh|bash|sh|fish)\s+(?:-[a-z]+\s+)*(['"])([\s\S]+)\1$/;

/**
 * Split the first simple command of a shell line into words, honouring single
 * and double quotes and backslash escapes. Stops at the first unquoted control
 * operator (`|`, `&`, `;`, `<`, `>`, a newline), which ends the command.
 * Returns the words and where parsing stopped.
 */
function shellWords(line: string): { words: string[]; end: number } {
  const words: string[] = [];
  let word = "";
  let inWord = false;
  let i = 0;
  const flush = () => {
    if (inWord) words.push(word);
    word = "";
    inWord = false;
  };
  for (; i < line.length; i++) {
    const ch = line[i]!;
    if (ch === "'") {
      const close = line.indexOf("'", i + 1);
      const stop = close === -1 ? line.length : close;
      word += line.slice(i + 1, stop);
      inWord = true;
      i = stop;
      continue;
    }
    if (ch === '"') {
      inWord = true;
      i++;
      for (; i < line.length && line[i] !== '"'; i++) {
        if (line[i] === "\\" && i + 1 < line.length && '"\\$`'.includes(line[i + 1]!)) i++;
        word += line[i];
      }
      continue;
    }
    if (ch === "\\" && i + 1 < line.length) {
      if (line[i + 1] === "\n") {
        i++;
        continue;
      }
      word += line[i + 1];
      inWord = true;
      i++;
      continue;
    }
    if (ch === " " || ch === "\t") {
      flush();
      continue;
    }
    if ("|&;<>\n".includes(ch)) break;
    word += ch;
    inWord = true;
  }
  flush();
  return { words, end: i };
}

function isMulticaExecutable(word: string): boolean {
  return (
    word === "multica" ||
    word.endsWith("/multica") ||
    word === "$MULTICA_CLI_PATH" ||
    word === "${MULTICA_CLI_PATH}"
  );
}

/** The body of a heredoc that feeds the command on stdin, when there is one. */
function heredocBody(command: string, from: number): string | null {
  const rest = command.slice(from);
  const match = /^\s*<<-?\s*(['"]?)([A-Za-z_][\w]*)\1[^\n]*\n/.exec(rest);
  if (!match) return null;
  const body = rest.slice(match[0].length);
  const lines = body.split("\n");
  const out: string[] = [];
  for (const line of lines) {
    if (line.trim() === match[2]) return out.join("\n");
    out.push(line);
  }
  return out.join("\n");
}

const VALUE_FLAGS = new Set(["--content", "--content-file", "--kind", "--timeout", "--output"]);

function readCliCall(command: string): TelepathyToolStep | null {
  let line = command.trim();
  const wrapped = SHELL_WRAPPER_RE.exec(line);
  if (wrapped) line = wrapped[2]!.trim();
  const { words, end } = shellWords(line);
  if (words.length < 3 || !isMulticaExecutable(words[0]!) || words[1] !== "telepathy") return null;
  const action = words[2];
  if (action === "wait") {
    return { action: "wait", via: "cli", kind: "ask", message: "", waits: true, sensitiveReply: false };
  }
  if (action !== "send") return null;

  let kind: TelepathyKind = "ask";
  let message = "";
  let positional = "";
  let waits = false;
  let sensitiveReply = false;
  let fromStdin = false;
  const args = words.slice(3);
  for (let i = 0; i < args.length; i++) {
    const arg = args[i]!;
    const eq = arg.indexOf("=");
    const flag = arg.startsWith("--") && eq > 0 ? arg.slice(0, eq) : arg;
    const inline = arg.startsWith("--") && eq > 0 ? arg.slice(eq + 1) : undefined;
    if (VALUE_FLAGS.has(flag)) {
      const value = inline ?? args[++i] ?? "";
      if (flag === "--kind") kind = readKind(value);
      else if (flag === "--content") message = value;
      continue;
    }
    if (flag === "--wait") waits = inline === undefined || inline !== "false";
    else if (flag === "--sensitive-reply") sensitiveReply = inline === undefined || inline !== "false";
    else if (flag === "--content-stdin") fromStdin = inline === undefined || inline !== "false";
    else if (!arg.startsWith("-") && !positional) positional = arg;
  }
  if (!message) message = positional;
  if (!message && fromStdin) message = heredocBody(line, end) ?? "";
  // A share never waits for, or asks for, a sensitive reply.
  const share = kind === "share";
  return {
    action: "send",
    via: "cli",
    kind,
    message: message.trim(),
    waits: waits && !share,
    sensitiveReply: sensitiveReply && !share,
  };
}

/**
 * The Telepathy send or wait a `tool_use` makes, or null for any other call.
 * `tool` is the provider's tool name; `input` the call's arguments.
 */
export function detectTelepathyToolCall(
  tool: string | undefined,
  input: Record<string, unknown> | undefined,
): TelepathyToolStep | null {
  const viaTool = tool ? readMcpCall(tool, input) : null;
  if (viaTool) return viaTool;
  const command = input?.command ?? input?.cmd;
  if (typeof command === "string") return readCliCall(command);
  if (Array.isArray(command) && command.every((part) => typeof part === "string")) {
    return readCliCall((command as string[]).join(" "));
  }
  return null;
}

/** Whether a step is a Telepathy send or wait, from its tool name and input. */
export function isTelepathyToolCall(
  tool: string | undefined,
  input: Record<string, unknown> | undefined,
): boolean {
  return detectTelepathyToolCall(tool, input) !== null;
}

/**
 * The kind a send's result reports ("Sent (id …)" for an ask, "Shared (id …)"
 * for a share), or null when the output is not a Telepathy send result.
 */
export function telepathyResultKind(output: string | undefined): TelepathyKind | null {
  if (!output) return null;
  const text = output.trim().replace(/^"/, "");
  if (/^Shared \(id [^)]+\)/.test(text)) return "share";
  if (/^Sent \(id [^)]+\)/.test(text)) return "ask";
  return null;
}

// ─── Marker lines ───────────────────────────────────────────────────────────

const MARKERS: { text: string; kind: TelepathyKind }[] = [
  { text: "⟪telepathy⟫", kind: "ask" },
  { text: "<<telepathy>>", kind: "ask" },
  { text: "⟪telepathy:share⟫", kind: "share" },
  { text: "<<telepathy:share>>", kind: "share" },
];

export interface TelepathyMarker {
  kind: TelepathyKind;
  message: string;
}

/**
 * One line read as a marker, or null. Fence state is the caller's: use
 * `splitTelepathyMarkers` for text that may hold code blocks.
 */
export function parseTelepathyMarkerLine(line: string): TelepathyMarker | null {
  const text = line.replace(/\r$/, "");
  const indent = text.length - text.replace(/^ +/, "").length;
  if (indent > 3) return null;
  const rest = text.slice(indent);
  for (const marker of MARKERS) {
    if (!rest.startsWith(marker.text)) continue;
    const after = rest.slice(marker.text.length);
    if (after === "" || (after[0] !== " " && after[0] !== "\t")) return null;
    const message = after.trim();
    return message ? { kind: marker.kind, message } : null;
  }
  return null;
}

function isFenceLine(line: string): boolean {
  const trimmed = line.trim();
  return trimmed.startsWith("```") || trimmed.startsWith("~~~");
}

export type TelepathyTextSegment =
  | { type: "text"; text: string }
  | ({ type: "marker" } & TelepathyMarker);

/**
 * Split written text into its ordinary Markdown and its marker lines, in
 * order. Text without a marker comes back as one text segment holding the
 * input unchanged, so callers can render it exactly as before.
 */
export function splitTelepathyMarkers(text: string): TelepathyTextSegment[] {
  if (!text.includes("telepathy")) return [{ type: "text", text }];
  const lines = text.split("\n");
  const segments: TelepathyTextSegment[] = [];
  let buffer: string[] = [];
  let inFence = false;
  let found = false;
  const flush = () => {
    if (buffer.length === 0) return;
    const chunk = buffer.join("\n");
    if (chunk.trim()) segments.push({ type: "text", text: chunk });
    buffer = [];
  };
  for (const line of lines) {
    if (isFenceLine(line)) {
      inFence = !inFence;
      buffer.push(line);
      continue;
    }
    const marker = inFence ? null : parseTelepathyMarkerLine(line);
    if (!marker) {
      buffer.push(line);
      continue;
    }
    found = true;
    flush();
    segments.push({ type: "marker", ...marker });
  }
  if (!found) return [{ type: "text", text }];
  flush();
  return segments;
}

/** The marker lines in written text, in order. */
export function findTelepathyMarkers(text: string | undefined): TelepathyMarker[] {
  if (!text) return [];
  return splitTelepathyMarkers(text).flatMap((segment) =>
    segment.type === "marker" ? [{ kind: segment.kind, message: segment.message }] : [],
  );
}

// ─── Notifications ──────────────────────────────────────────────────────────

/** The title of a system notification for a Telepathy message. */
export function telepathyNotificationTitle(name: string): string {
  const trimmed = name.trim();
  return trimmed ? `Telepathy · ${trimmed}` : "Telepathy";
}
