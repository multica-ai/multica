/**
 * Splits streaming Markdown into independent top-level blocks so completed
 * prefix blocks can be memoized and only the trailing active block re-parses on
 * every token flush (O(1) per flush instead of O(N^2)).
 *
 * Conservative by design: whenever a construct can span blank lines (open
 * fences, display math, HTML containers like `<details>`, loose lists, or
 * reference-style links/footnotes), the splitter keeps the dependent lines in
 * one block (or falls back to `[source]`) so rendered output stays identical to
 * a single-pass Markdown parse.
 */

const REFERENCE_DEF_RE = /^[ \t]{0,3}\[[^\]]+\]:[ \t]*\S/m;
const FENCE_OPEN_RE = /^ {0,3}(`{3,}|~{3,})(.*)$/;
const ORDERED_LIST_RE = /^ {0,3}\d{1,9}[.)](?:\s|$)/;
const UNORDERED_LIST_RE = /^ {0,3}[-+*](?:\s|$)/;
const BLOCKQUOTE_RE = /^ {0,3}>/;
const INDENTED_CONT_RE = /^(?: {2,}|\t)\S/;
const HTML_CONTAINER_OPEN_RE = /^ {0,3}<(details|div|table|pre|blockquote|ul|ol)(?=[\s>]|$)/i;
const HTML_CONTAINER_CLOSE_RE = /<\/(details|div|table|pre|blockquote|ul|ol)\s*>/gi;

function isListLine(line: string): boolean {
  return ORDERED_LIST_RE.test(line) || UNORDERED_LIST_RE.test(line);
}

function countOpenTags(line: string, tag: string): number {
  const openRe = new RegExp(`<${tag}(?=[\\s>]|$)`, "gi");
  const selfCloseRe = new RegExp(`<${tag}\\b[^>]*/>`, "gi");
  const opens = line.match(openRe)?.length ?? 0;
  const selfCloses = line.match(selfCloseRe)?.length ?? 0;
  return Math.max(0, opens - selfCloses);
}

function countCloseTags(line: string, tag: string): number {
  const closeRe = new RegExp(`</${tag}\\s*>`, "gi");
  return line.match(closeRe)?.length ?? 0;
}

export function splitMarkdownBlocks(source: string): string[] {
  if (!source) return [];
  if (REFERENCE_DEF_RE.test(source)) return [source];

  const lines = source.split("\n");
  const blocks: string[] = [];

  let blockStart = 0;
  let hasContentInBlock = false;
  let blockIsList = false;
  let blockIsQuote = false;
  let fenceChar: "`" | "~" | null = null;
  let fenceLen = 0;
  let inMathBlock = false;
  let htmlContainerTag: string | null = null;
  let htmlContainerDepth = 0;

  let i = 0;
  while (i < lines.length) {
    const line = lines[i]!;
    const isBlank = line.trim().length === 0;

    // Inside a fenced code block: only a matching closing fence exits.
    if (fenceChar !== null) {
      const closeRe = new RegExp(`^ {0,3}${fenceChar}{${fenceLen},}[ \\t]*$`);
      if (closeRe.test(line)) {
        fenceChar = null;
        fenceLen = 0;
      }
      i++;
      continue;
    }

    // Inside a $$ display math block: only another $$ line exits.
    if (inMathBlock) {
      if (/^ {0,3}\$\$[ \t]*$/.test(line)) {
        inMathBlock = false;
      }
      i++;
      continue;
    }

    // Inside a raw HTML container (<details>, <div data-type="callout">, ...).
    if (htmlContainerTag !== null) {
      htmlContainerDepth += countOpenTags(line, htmlContainerTag);
      htmlContainerDepth -= countCloseTags(line, htmlContainerTag);
      if (htmlContainerDepth <= 0) {
        htmlContainerTag = null;
        htmlContainerDepth = 0;
      }
      i++;
      continue;
    }

    if (isBlank) {
      if (!hasContentInBlock) {
        i++;
        continue;
      }

      // Consume consecutive blank lines to inspect the next non-blank line.
      let next = i + 1;
      while (next < lines.length && lines[next]!.trim().length === 0) {
        next++;
      }

      // Trailing blank lines stay attached to the active block.
      if (next >= lines.length) {
        i = next;
        break;
      }

      const nextLine = lines[next]!;
      const continuesList =
        blockIsList && (isListLine(nextLine) || INDENTED_CONT_RE.test(nextLine));
      const continuesQuote = blockIsQuote && BLOCKQUOTE_RE.test(nextLine);

      if (continuesList || continuesQuote) {
        i = next;
        continue;
      }

      // Safe top-level boundary: finalize current block up to the first blank line.
      const chunk = lines.slice(blockStart, i).join("\n").trim();
      if (chunk.length > 0) {
        blocks.push(chunk);
      }
      blockStart = next;
      hasContentInBlock = false;
      blockIsList = false;
      blockIsQuote = false;
      i = next;
      continue;
    }

    // Non-blank line at top level.
    if (!hasContentInBlock) {
      hasContentInBlock = true;
      blockIsList = isListLine(line);
      blockIsQuote = BLOCKQUOTE_RE.test(line);
    }

    // Check fenced code opener.
    const fenceMatch = FENCE_OPEN_RE.exec(line);
    if (fenceMatch) {
      const marker = fenceMatch[1]!;
      const info = fenceMatch[2] ?? "";
      // CommonMark: backtick fence info strings cannot contain backticks.
      if (marker[0] === "~" || !info.includes("`")) {
        fenceChar = marker[0] as "`" | "~";
        fenceLen = marker.length;
        i++;
        continue;
      }
    }

    // Check $$ display math opener (single-line `$$x$$` opens & closes on same line).
    if (/^ {0,3}\$\$/.test(line)) {
      const rest = line.replace(/^ {0,3}\$\$/, "");
      if (!rest.includes("$$")) {
        inMathBlock = true;
        i++;
        continue;
      }
    }

    // Check raw HTML container opener.
    const htmlOpen = HTML_CONTAINER_OPEN_RE.exec(line);
    if (htmlOpen) {
      const tag = htmlOpen[1]!.toLowerCase();
      const delta = countOpenTags(line, tag) - countCloseTags(line, tag);
      if (delta > 0) {
        htmlContainerTag = tag;
        htmlContainerDepth = delta;
      }
      // Also clear regex state defensively.
      HTML_CONTAINER_CLOSE_RE.lastIndex = 0;
    }

    i++;
  }

  const tail = lines.slice(blockStart).join("\n");
  if (tail.trim().length > 0 || blocks.length === 0) {
    blocks.push(tail.replace(/^\n+/, ""));
  }
  return blocks;
}
