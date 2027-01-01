import type { JSONContent } from "@tiptap/core";
import { findBlockCodeRanges } from "@multica/ui/markdown/linkify";

/**
 * Above this source size, ContentEditor parses markdown in chunks instead of in
 * one shot. `@tiptap/markdown` parses via `marked`, whose tokenizer is O(n²) in
 * document length (measured: 533KB plain text → 61.8s parse, while the following
 * ProseMirror setContent is only 40ms). Whole-document parse is the bottleneck;
 * Traces from a typical structured 22KB issue showed hundreds of milliseconds
 * in one parse, so keep the single-parse path only for genuinely small docs.
 */
export const MARKDOWN_CHUNK_THRESHOLD = 8_000;

// A smaller parse window matters because the tokenizer cost grows roughly with
// the square of each chunk's length. 4KB keeps common issue descriptions cheap
// while still avoiding hundreds of tiny ProseMirror documents.
export const MARKDOWN_CHUNK_SIZE = 4_000;

const LIST_ITEM_RE = /^ {0,3}(?:[-+*]|\d{1,9}[.)])(?:\s|$)/;

export interface MarkdownManagerLike {
  parse(markdown: string): JSONContent;
}

/**
 * Parse markdown into a ProseMirror JSON doc in chunks to dodge marked's O(n²).
 *
 * Splitting into k chunks and parsing each independently drops the cost to
 * O(n²/k) — marked only ever scans within one small chunk. Cuts happen only at
 * blank lines OUTSIDE fenced code blocks and list items, so every chunk is a
 * complete sequence of block nodes; concatenating the per-chunk docs reproduces
 * the same document a single parse would have produced.
 *
 * Known limitation: a "loose" list (items separated by blank lines) straddling a
 * chunk boundary may render as two adjacent lists. Acceptable trade-off vs. a
 * minute-long freeze, and only reachable on documents past the threshold.
 */
export function parseMarkdownChunked(
  manager: MarkdownManagerLike,
  markdown: string,
  chunkSize = MARKDOWN_CHUNK_SIZE,
): JSONContent {
  const lines = markdown.split("\n");
  const chunks: string[] = [];
  let current: string[] = [];
  let currentLen = 0;
  const codeRanges = findBlockCodeRanges(markdown);
  let rangeIndex = 0;
  let offset = 0;
  let detailsDepth = 0;
  let inList = false;

  // Whether the blank line at `index` is followed by more of the same list
  // item: cut off from its marker, that content would leave the list.
  const splitsListItem = (index: number) => {
    if (!inList) return false;
    let next = index + 1;
    while (next < lines.length && lines[next]!.trim() === "") next += 1;
    return /^[ \t]/.test(lines[next] ?? "");
  };

  for (const [index, line] of lines.entries()) {
    // Use the same fence boundaries as link preprocessing; shorter or mixed
    // literal fences inside a code block must not create chunk boundaries.
    while (codeRanges[rangeIndex] && offset >= codeRanges[rangeIndex]!.end) {
      rangeIndex += 1;
    }
    const range = codeRanges[rangeIndex];
    const inFence = range !== undefined && offset >= range.start;
    offset += line.length + 1;
    current.push(line);
    currentLen += line.length + 1;

    if (!inFence) {
      if (LIST_ITEM_RE.test(line)) {
        inList = true;
      } else if (/^\S/.test(line) && !lines[index - 1]?.trim()) {
        // Unindented text right below an item still belongs to it; after a
        // blank line it ends the list.
        inList = false;
      }
      for (const match of line.matchAll(/<(\/?)details(?:\s[^>]*)?>/gi)) {
        if (match[1] === "/") {
          detailsDepth = Math.max(0, detailsDepth - 1);
        } else {
          detailsDepth += 1;
        }
      }
    }

    // Cut only at a paragraph boundary (blank line) outside a fence, a list item
    // and `<details>` blocks, once the accumulated chunk is large enough.
    if (
      currentLen >= chunkSize &&
      !inFence &&
      detailsDepth === 0 &&
      line.trim() === "" &&
      !splitsListItem(index)
    ) {
      chunks.push(current.join("\n"));
      current = [];
      currentLen = 0;
    }
  }
  if (current.length) chunks.push(current.join("\n"));

  const merged: JSONContent = { type: "doc", content: [] };
  for (const chunk of chunks) {
    const doc = manager.parse(chunk);
    if (doc.content) merged.content!.push(...doc.content);
  }
  return merged;
}
