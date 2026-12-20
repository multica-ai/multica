import { fromMarkdown } from "mdast-util-from-markdown";
import type { Root, RootContent, Code } from "mdast";
import { parseFenceTitle } from "../editor/utils/fence-title";

/**
 * Fenced-code state analysis for streaming RichContent (MUL-4922, MUL-11654).
 *
 * A Mermaid diagram or sandboxed HTML iframe must never be instantiated from a
 * fence the author is still typing: mid-stream the source is syntactically
 * incomplete, so Mermaid would throw on every keystroke and an iframe would be
 * created and destroyed dozens of times per second. Only a *closed* fence may
 * render its live preview; an *open* rich fence in a streaming response renders
 * inside the shared DynamicBlock frame in its quiet generating state instead
 * of dumping raw HTML/Mermaid source onto the screen.
 *
 * This module answers three questions using a real CommonMark parse (so
 * indented fences, tilde fences, longer-than-three markers, fences inside list
 * items, and nested fences are all judged identically to react-markdown):
 *   1. `trimTrailingPendingFenceOpener` — holds back a still-typing trailing
 *      opening fence line (` ``` `, ` ```ht `, ` ```html title="... `) while
 *      streaming so neither raw fence syntax nor a half-typed title flickers.
 *   2. `computeFences` — returns every fenced code block's closed state and
 *      info-string title (```html title="Weekly p95", MUL-7649), keyed by start
 *      offset (rehype-raw rebuilds the tree and drops `meta`).
 *   3. `computeClosedFences` — compatibility view returning only closed fences.
 */

// Opening fence: up to 3 leading spaces, then >= 3 backticks or tildes.
const FENCE_OPEN_RE = /^ {0,3}(`{3,}|~{3,})/;
// Trailing-line candidate for an opening fence that could become a rich block.
const PENDING_OPENER_LINE_RE = /^ {0,3}(`{3,}|~{3,})[ \t]*(.*)$/;

const RICH_FENCE_LANGUAGES = ["html", "mermaid"] as const;

function isCodeNode(node: RootContent | Root): node is Code {
  return node.type === "code";
}

function collectCodeNodes(node: Root | RootContent, out: Code[]): void {
  if (isCodeNode(node)) {
    out.push(node);
    return;
  }
  const children = (node as { children?: RootContent[] }).children;
  if (children) {
    for (const child of children) collectCodeNodes(child, out);
  }
}

/**
 * True when `raw` (the exact source span of one mdast `code` node) ends with a
 * closing fence valid for its own opener.
 *
 * CommonMark requires the closer to use the same character as the opener and be
 * at least as long, so an opener of ```` closed by ``` is still OPEN — the
 * shorter run is content, not a terminator. Length is checked explicitly
 * because a regex that only matched "a line of >=3 markers" reports that case
 * closed and would let a half-written diagram reach Mermaid.
 */
function endsWithClosingFence(raw: string): boolean {
  const lines = raw.split(/\r?\n/);
  const openMatch = FENCE_OPEN_RE.exec(lines[0] ?? "");
  // No opener means an indented (4-space) code block. It has no fence to leave
  // dangling, and carries no info string, so it can never dispatch to a rich
  // block — treat it as settled.
  if (!openMatch?.[1]) return true;

  const openFence = openMatch[1];
  const marker = openFence[0] as "`" | "~";
  // A single line cannot be both opener and closer.
  if (lines.length < 2) return false;

  // mdast may or may not include the trailing newline in the node span.
  const lastLine = (lines[lines.length - 1] === "" ? lines[lines.length - 2] : lines[lines.length - 1]) ?? "";
  const closeMatch = /^ {0,3}([`~]+)[ \t]*$/.exec(lastLine);
  if (!closeMatch?.[1]) return false;

  const closeFence = closeMatch[1];
  return closeFence[0] === marker && closeFence.length >= openFence.length;
}

function isPendingRichInfoString(info: string): boolean {
  // Bare fence opener (` ``` ` or ` ```   `): the next token may name `html`
  // or `mermaid`.
  if (!info) return true;
  const firstSpace = info.search(/[ \t]/);
  if (firstSpace === -1) {
    // Still typing the language token: hold back only while it remains a
    // prefix of a rich language (`h`, `ht`, `htm`, `html`, `m`, ..., `mermaid`).
    return RICH_FENCE_LANGUAGES.some((lang) => lang.startsWith(info));
  }
  // Language token finished, still typing the info string (e.g. `title="..."`)
  // before the line break. Hold back only for actual rich languages so ordinary
  // code fences (`ts`, `python`, `htmlbars`) stream immediately.
  const token = info.slice(0, firstSpace);
  return (RICH_FENCE_LANGUAGES as readonly string[]).includes(token);
}

/**
 * While streaming, trim an unfinished trailing opening fence line if it could
 * still resolve to a Dynamic block (`html` / `mermaid`), e.g. ` ``` `, ` ```ht `,
 * or ` ```html title="Weekly `.
 *
 * Verified against a real CommonMark parse so a closing fence (` ``` ` ending a
 * block) or an inner fence inside an outer ` ````md ` block is never trimmed.
 * The moment `\n` arrives after the opener, it is no longer a trailing
 * single-line opener and passes straight through into the generating card.
 */
export function trimTrailingPendingFenceOpener(source: string): string {
  if (!source) return source;
  // Once a newline terminates the line, the opening fence line is complete.
  if (source.endsWith("\n") || source.endsWith("\r")) return source;

  const lastNewline = source.lastIndexOf("\n");
  const trailingLine = lastNewline === -1 ? source : source.slice(lastNewline + 1);
  // Quick reject before parsing: only lines that look like a fence opener
  // (optionally indented inside a list item) can be a pending opener.
  const trimmedLeading = trailingLine.replace(/^[ \t]+/, "");
  if (!trimmedLeading.startsWith("```") && !trimmedLeading.startsWith("~~~")) {
    return source;
  }

  let tree: Root;
  try {
    tree = fromMarkdown(source);
  } catch {
    return source;
  }

  const codes: Code[] = [];
  collectCodeNodes(tree, codes);
  const lastCode = codes[codes.length - 1];
  if (!lastCode?.position) return source;

  const totalLines = source.split("\n").length;
  const { start, end } = lastCode.position;
  // Must be a brand-new single-line code node on the very last line — never a
  // multi-line block's closing fence or a content line inside an open block.
  if (start.line !== totalLines || end.line !== totalLines) return source;
  if (start.offset == null || end.offset == null) return source;

  const rawOpener = source.slice(start.offset, end.offset);
  const match = PENDING_OPENER_LINE_RE.exec(rawOpener);
  if (!match) return source;

  const info = match[2] ?? "";
  if (!isPendingRichInfoString(info)) return source;

  // Only strip when the prefix on that line before the fence is indentation
  // (top-level or list item), avoiding mangling blockquote markers (`> `).
  const linePrefix = source.slice(lastNewline + 1, start.offset);
  if (/[^ \t]/.test(linePrefix)) return source;

  return lastNewline === -1 ? "" : source.slice(0, lastNewline).trimEnd();
}

export interface ClosedFence {
  title: string | null;
}

export interface FenceInfo {
  closed: boolean;
  title: string | null;
}

/**
 * Every code block in `source`, keyed by start offset, with its CommonMark
 * closedness and parsed fence title (` ```html title="..." `).
 *
 * `source` MUST be the final processed Markdown handed to ReactMarkdown — the
 * same string preprocess/highlight already rewrote. Offsets computed against
 * the raw pre-preprocess text would drift and mis-match the wrong node.
 */
export function computeFences(source: string): Map<number, FenceInfo> {
  const fences = new Map<number, FenceInfo>();
  if (!source) return fences;

  let tree: Root;
  try {
    tree = fromMarkdown(source);
  } catch {
    // A parse failure must not upgrade anything: fall back to empty map.
    return fences;
  }

  const codes: Code[] = [];
  collectCodeNodes(tree, codes);

  for (const node of codes) {
    const start = node.position?.start.offset;
    const end = node.position?.end.offset;
    if (start == null || end == null) continue;
    fences.set(start, {
      closed: endsWithClosingFence(source.slice(start, end)),
      title: parseFenceTitle(node.meta),
    });
  }

  return fences;
}

/**
 * Every fenced code block that is closed in `source`, keyed by start offset.
 */
export function computeClosedFences(source: string): Map<number, ClosedFence> {
  const closed = new Map<number, ClosedFence>();
  for (const [offset, info] of computeFences(source)) {
    if (info.closed) closed.set(offset, { title: info.title });
  }
  return closed;
}
