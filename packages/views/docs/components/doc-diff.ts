import { diffIndices } from "node-diff3";
import { splitMarkdownBlocks } from "../../rich-content/streaming-blocks";

export type DocDiffPart =
  | { kind: "same"; blocks: string[] }
  | { kind: "change"; before: string[]; after: string[] };

/**
 * What changed between two versions of a doc, by top-level Markdown block, so
 * each side still renders as a document. Neighboring blocks that were each
 * edited in place are paired up instead of forming one large change.
 */
export function diffDocBlocks(before: string, after: string): DocDiffPart[] {
  const a = splitMarkdownBlocks(before).map((block) => block.trim()).filter(Boolean);
  const b = splitMarkdownBlocks(after).map((block) => block.trim()).filter(Boolean);
  const parts: DocDiffPart[] = [];
  let at = 0;
  for (const { buffer1, buffer2 } of diffIndices(a, b)) {
    if (buffer1[0] > at) parts.push({ kind: "same", blocks: a.slice(at, buffer1[0]) });
    const removed = a.slice(buffer1[0], buffer1[0] + buffer1[1]);
    const added = b.slice(buffer2[0], buffer2[0] + buffer2[1]);
    if (removed.length === added.length) {
      removed.forEach((block, i) => parts.push({ kind: "change", before: [block], after: [added[i]!] }));
    } else {
      parts.push({ kind: "change", before: removed, after: added });
    }
    at = buffer1[0] + buffer1[1];
  }
  if (at < a.length) parts.push({ kind: "same", blocks: a.slice(at) });
  return parts;
}

export interface TextSpan {
  start: number;
  end: number;
}

// Han and kana have no spaces between words, so each character is a token.
const TOKEN_RE =
  /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}]|(?:(?![\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}])[\p{L}\p{M}\p{N}_])+|\S/gu;
/** Past this many words a side, a change shows as whole blocks only. */
const MAX_TOKENS = 1500;
/** Below this share of common words the text was rewritten, and marking
 *  nearly every word would say less than the block's own tint. */
const MIN_COMMON = 0.3;

/** The words only one side has. Empty on both sides when the texts are too
 *  long or too different for word marks to help. */
export function diffWords(before: string, after: string): { removed: TextSpan[]; added: TextSpan[] } {
  const none = { removed: [], added: [] };
  const a = [...before.matchAll(TOKEN_RE)];
  const b = [...after.matchAll(TOKEN_RE)];
  if (a.length === 0 || b.length === 0 || a.length > MAX_TOKENS || b.length > MAX_TOKENS) return none;
  const changes = diffIndices(a.map((m) => m[0]), b.map((m) => m[0]));
  const removedCount = changes.reduce((n, c) => n + c.buffer1[1], 0);
  if ((a.length - removedCount) / Math.max(a.length, b.length) < MIN_COMMON) return none;
  const spans = (tokens: RegExpMatchArray[], key: "buffer1" | "buffer2") =>
    changes.flatMap((change) => {
      const [start, length] = change[key];
      const first = tokens[start];
      const last = tokens[start + length - 1];
      return length > 0 && first && last
        ? [{ start: first.index!, end: last.index! + last[0].length }]
        : [];
    });
  return { removed: spans(a, "buffer1"), added: spans(b, "buffer2") };
}
