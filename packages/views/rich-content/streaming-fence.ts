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
 * indented fences, tilde fences, longer-than-three markers, fences inside
 * blockquotes/nested lists, and nested fences are all judged identically to
 * react-markdown):
 *   1. `trimTrailingPendingFenceOpener` — holds back a still-typing trailing
 *      opening fence line (` ` `, ` `` `, ` ``` `, ` ```ht `,
 *      ` ```html title="... `) while streaming so neither partial fence
 *      markers nor a half-typed title flickers.
 *   2. `computeFences` — returns every fenced code block's closed state and
 *      info-string title (```html title="Weekly p95", MUL-7649), keyed by start
 *      offset (rehype-raw rebuilds the tree and drops `meta`).
 *   3. `computeClosedFences` — compatibility view returning only closed fences.
 */

// Opening fence: up to 3 leading spaces, then >= 3 homogeneous backticks or tildes.
const FENCE_OPEN_RE = /^ {0,3}(`{3,}|~{3,})/;
// Trailing-line candidate for an opening fence that could become a rich block.
const PENDING_OPENER_LINE_RE = /^ {0,3}(`{3,}|~{3,})[ \t]*(.*)$/;
// Leading 1–2 fence characters on a new line before the 3rd character arrives.
const PARTIAL_MARKER_LINE_RE = /^(`{1,2}|~{1,2})$/;
// Container prefixes allowed before an opening fence: blockquote markers (`> `),
// list item markers (`- `, `* `, `+ `, `1. `, `1) `), and indentation.
const CONTAINER_PREFIX_RE = /^(?:[ \t]*>[ \t]?|[ \t]*(?:[-*+]|\d+[.)])[ \t]+)*[ \t]*/;
const CONTAINER_PREFIX_ONLY_RE = /^(?:[ \t]*>[ \t]?|[ \t]*(?:[-*+]|\d+[.)])[ \t]+)*[ \t]*$/;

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
 * True when a CommonMark `code` node ends with a closing fence valid for its
 * own opener and container (including blockquotes and nested lists).
 *
 * CommonMark requires the closer to use the SAME single marker character as
 * the opener (never mixed like `` ``~ ``) and be at least as long, inside the
 * same container prefix (`> ` chains, list indentation). To prevent an
 * over-indented fence-like content line (e.g. 4-space indented ````    ``` ````
 * inside a top-level fence) from masquerading as a closer, we also cross-check
 * against `node.value`: when CommonMark consumes the closing line as syntax,
 * that line is omitted from `node.value`.
 */
function isFencedCodeClosed(source: string, node: Code): boolean {
  const start = node.position?.start.offset;
  const end = node.position?.end.offset;
  if (start == null || end == null) return false;

  const raw = source.slice(start, end);
  const rawLines = raw.split(/\r?\n/);
  const openMatch = FENCE_OPEN_RE.exec(rawLines[0] ?? "");
  // No opener means an indented (4-space) code block. It has no fence to leave
  // dangling, and carries no info string, so it can never dispatch to a rich
  // block — treat it as settled.
  if (!openMatch?.[1]) return true;

  // mdast may include a single trailing newline in the node span.
  const hasTrailingEmpty =
    rawLines.length > 1 && rawLines[rawLines.length - 1] === "";
  const effectiveLines = hasTrailingEmpty ? rawLines.slice(0, -1) : rawLines;
  // A single line cannot be both opener and closer.
  if (effectiveLines.length < 2) return false;

  const openFence = openMatch[1];
  const marker = openFence[0] as "`" | "~";

  // Match the enclosing blockquote depth from the opening line's container
  // prefix so `> ``` ` and `> > ``` ` close cleanly.
  const openLineStart = source.lastIndexOf("\n", start - 1) + 1;
  const containerPrefix = source.slice(openLineStart, start);
  const blockquoteDepth = (containerPrefix.match(/>/g) ?? []).length;

  let lastLine = effectiveLines[effectiveLines.length - 1] ?? "";
  for (let i = 0; i < blockquoteDepth; i++) {
    const stripped = lastLine.replace(/^ {0,3}>[ \t]?/, "");
    if (stripped === lastLine) return false;
    lastLine = stripped;
  }

  // Strictly homogeneous closer: ``` or ~~~, never mixed like ``~.
  const closeMatch = /^[ \t]*(`{3,}|~{3,})[ \t]*$/.exec(lastLine);
  if (!closeMatch?.[1]) return false;

  const closeFence = closeMatch[1];
  if (closeFence[0] !== marker || closeFence.length < openFence.length) {
    return false;
  }

  // Cross-check against CommonMark's parsed value: if CommonMark treated
  // `lastLine` as content (e.g. over-indented past the container's 3-space
  // allowance), `node.value` retains that line; a true closing fence is
  // consumed by the parser and absent from `node.value`.
  const bodySlotCount = effectiveLines.length - 2;
  if (bodySlotCount === 0) return node.value === "";
  const valueLines = node.value === "" ? 0 : node.value.split(/\r?\n/).length;
  return valueLines <= bodySlotCount;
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
  // code fences (`ts`, `python`, `htmlbars`, `html-template`) stream immediately.
  const token = info.slice(0, firstSpace);
  return (RICH_FENCE_LANGUAGES as readonly string[]).includes(token);
}

/**
 * While streaming, trim an unfinished trailing opening fence line if it could
 * still resolve to a Dynamic block (`html` / `mermaid`), e.g. ` ` `, ` `` `,
 * ` ``` `, ` ```ht `, or ` ```html title="Weekly `.
 *
 * Verified against a real CommonMark parse so a closing fence (` ``` ` ending a
 * block), partial backticks inside an already-open code block, or an inner
 * fence inside an outer ` ````md ` block is never trimmed. The moment `\n`
 * arrives after the opener, it passes straight through into the generating card.
 */
export function trimTrailingPendingFenceOpener(source: string): string {
  if (!source) return source;
  // Once a newline terminates the line, the opening fence line is complete.
  if (source.endsWith("\n") || source.endsWith("\r")) return source;

  const lastNewline = source.lastIndexOf("\n");
  const trailingLine = lastNewline === -1 ? source : source.slice(lastNewline + 1);
  // Quick reject before parsing: only lines starting (after optional
  // indentation / blockquote / list container prefixes) with backticks or
  // tildes can be a pending fence opener.
  const withoutContainerPrefix = trailingLine.replace(CONTAINER_PREFIX_RE, "");
  const isPartialMarker = PARTIAL_MARKER_LINE_RE.test(withoutContainerPrefix);
  const isFullMarker =
    withoutContainerPrefix.startsWith("```") || withoutContainerPrefix.startsWith("~~~");
  if (!isPartialMarker && !isFullMarker) {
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
  const totalLines = source.split("\n").length;
  const lastCode = codes[codes.length - 1];

  if (isPartialMarker) {
    // Hold back a lone 1–2 backtick/tilde line only when it is NOT inside an
    // already-open multi-line code block (where `lastCode` spans to `totalLines`).
    if (
      lastCode?.position &&
      lastCode.position.end.line === totalLines &&
      lastCode.position.start.line < totalLines
    ) {
      return source;
    }
    return lastNewline === -1 ? "" : source.slice(0, lastNewline).trimEnd();
  }

  if (!lastCode?.position) return source;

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

  // Strip only when everything on the trailing line before the fence is valid
  // container syntax (indentation, blockquote `> `, or list markers `- ` / `1. `).
  const linePrefix = source.slice(lastNewline + 1, start.offset);
  if (!CONTAINER_PREFIX_ONLY_RE.test(linePrefix)) return source;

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
      closed: isFencedCodeClosed(source, node),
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

/**
 * True when `source` contains at least one unclosed Dynamic block (`html` or
 * `mermaid`) fence. Used to restrict stopped-turn draft recovery to runs
 * actually interrupted mid-Dynamic-block instead of misclassifying a normal
 * completed reply that happens to end with `"Stopped."` (MUL-11654).
 */
export function hasUnclosedRichFence(source: string): boolean {
  if (!source) return false;
  let tree: Root;
  try {
    tree = fromMarkdown(source);
  } catch {
    return false;
  }
  const codes: Code[] = [];
  collectCodeNodes(tree, codes);
  for (const node of codes) {
    if (!(RICH_FENCE_LANGUAGES as readonly string[]).includes(node.lang ?? "")) {
      continue;
    }
    if (!isFencedCodeClosed(source, node)) return true;
  }
  return false;
}
