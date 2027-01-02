export type DiffLineSide = "before" | "after";

export interface DiffLinePosition {
  side: DiffLineSide;
  line: number;
}

/**
 * Where a note on a run's changed lines points: the file in the run's
 * file-change collection, the selected range, and the capture-time digest of
 * the body the lines were read from. Lives only in the client draft; a body
 * that is no longer viewable, or whose digest differs, marks the note's
 * source as changed.
 */
export interface DiffAnnotationAnchor {
  taskId: string;
  collectionId: string;
  fileId: string;
  path: string;
  /** Set when the run had more than one root, to tell same-named paths apart. */
  rootLabel?: string;
  start: DiffLinePosition;
  end: DiffLinePosition;
  /** Inclusive line spans per side the range covers. */
  before?: [number, number];
  after?: [number, number];
  bodySha256: string;
}

/** Private, workspace-scoped reply metadata. Published replies remain Markdown. */
export interface ReplyAnnotation {
  id: string;
  /** Local source key. Descriptions use description:<issueId>, never a reply target. */
  sourceCommentId: string;
  sourceActorName: string;
  sourceRevision?: number;
  quote: string;
  note: string;
  /** Offsets refer to normalized rendered text, never Markdown or a live Range. */
  start: number;
  prefix: string;
  suffix: string;
  /** Present for a note on a run's changed lines rather than on comment text. */
  diff?: DiffAnnotationAnchor;
}

export const MAX_REPLY_ANNOTATIONS = 20;
export const MAX_ANNOTATION_QUOTE_LENGTH = 4000;
export const EMPTY_REPLY_ANNOTATIONS: ReplyAnnotation[] = [];

const isLine = (n: unknown): n is number => Number.isInteger(n) && (n as number) > 0;
const isPosition = (p: unknown): p is DiffLinePosition =>
  p != null && typeof p === "object" &&
  ((p as DiffLinePosition).side === "before" || (p as DiffLinePosition).side === "after") &&
  isLine((p as DiffLinePosition).line);
const isSpan = (s: unknown) => s === undefined ||
  (Array.isArray(s) && s.length === 2 && isLine(s[0]) && isLine(s[1]) && s[0] <= s[1]);

function isDiffAnchor(d: unknown): d is DiffAnnotationAnchor {
  if (d == null || typeof d !== "object") return false;
  const a = d as DiffAnnotationAnchor;
  return typeof a.taskId === "string" && !!a.taskId && typeof a.collectionId === "string" && !!a.collectionId &&
    typeof a.fileId === "string" && !!a.fileId && typeof a.path === "string" && !!a.path &&
    (a.rootLabel === undefined || typeof a.rootLabel === "string") &&
    isPosition(a.start) && isPosition(a.end) && isSpan(a.before) && isSpan(a.after) &&
    (a.before !== undefined || a.after !== undefined) && typeof a.bodySha256 === "string";
}

/** Two annotations point at the same source: same comment text, or same diff lines. */
export function sameAnnotationSource(a: ReplyAnnotation, b: ReplyAnnotation): boolean {
  if (a.diff || b.diff) {
    return !!a.diff && !!b.diff && a.diff.taskId === b.diff.taskId && a.diff.fileId === b.diff.fileId &&
      a.diff.start.side === b.diff.start.side && a.diff.start.line === b.diff.start.line &&
      a.diff.end.side === b.diff.end.side && a.diff.end.line === b.diff.end.line;
  }
  return a.sourceCommentId === b.sourceCommentId && a.start === b.start && a.quote === b.quote &&
    a.prefix === b.prefix && a.suffix === b.suffix;
}

export function normalizeReplyAnnotations(value: unknown): ReplyAnnotation[] {
  if (!Array.isArray(value)) return EMPTY_REPLY_ANNOTATIONS;
  const valid = value.filter((a): a is ReplyAnnotation =>
    a != null && typeof a === "object" &&
    typeof a.id === "string" && typeof a.sourceCommentId === "string" &&
    typeof a.sourceActorName === "string" && typeof a.quote === "string" &&
    a.quote.trim().length > 0 && a.quote.length <= MAX_ANNOTATION_QUOTE_LENGTH &&
    typeof a.note === "string" && a.note.trim().length > 0 && Number.isInteger(a.start) && a.start >= 0 &&
    typeof a.prefix === "string" && typeof a.suffix === "string" &&
    (a.sourceRevision === undefined || Number.isInteger(a.sourceRevision)) &&
    (a.diff === undefined || isDiffAnchor(a.diff)),
  ).slice(0, MAX_REPLY_ANNOTATIONS);
  return valid.length ? valid : EMPTY_REPLY_ANNOTATIONS;
}

/** A quote alone is not an instruction to the agent. */
export function hasReplyIntent(content: string, annotations: readonly ReplyAnnotation[]): boolean {
  return !!content.trim() || annotations.some((a) => !!a.note.trim());
}

/** Whole-paragraph selections can include surrounding line breaks. Strip
 * blank lines only for display and publication: the original quote anchors
 * the draft to its source, and the first line may contain indented code. */
export function trimQuoteBlankLines(quote: string): string {
  return quote.replace(/^\s*[\r\n]|[\r\n]\s*$/g, "");
}

function inertText(text: string): string {
  return text.replace(/&/g, "&amp;").replace(/[<>\\`*_[\]{}()#!|~:$+.=-]/g, (char) => `&#${char.charCodeAt(0)};`);
}

/** Escape visible text, including literal mention:// links in code samples.
 * The server scans raw Markdown for mentions even inside quotes and fences.
 * Entity-encoding punctuation keeps snapshots inert without changing their
 * rendered text. Escape ampersands first so source entities remain literal.
 */
function quoteText(text: string): string {
  return inertText(text)
    // Leading spaces must survive HTML whitespace collapsing and must not
    // become Markdown list nesting or an indented code block. Tabs use 4 stops.
    .replace(/^[ \t]+/, (indent) => {
      let columns = 0;
      for (const char of indent) columns += char === "\t" ? 4 - columns % 4 : 1;
      return "&nbsp;".repeat(columns);
    });
}

/** "line 12 (after)", "lines 3–5 (before) → lines 3–6 (after)". */
export function diffLinesLabel(anchor: Pick<DiffAnnotationAnchor, "before" | "after">): string {
  const part = (span: [number, number] | undefined, side: DiffLineSide) => !span ? ""
    : `${span[0] === span[1] ? `line ${span[0]}` : `lines ${span[0]}–${span[1]}`} (${side})`;
  return [part(anchor.before, "before"), part(anchor.after, "after")].filter(Boolean).join(" → ");
}

/** The id a reply prints for a run: enough of it to find the run again. */
export function shortRunId(taskId: string): string {
  return taskId.slice(0, 8);
}

/** One line naming the file, lines and run a diff quote was taken from. */
function diffLocation(anchor: DiffAnnotationAnchor): string {
  const path = anchor.rootLabel ? `${anchor.rootLabel}/${anchor.path}` : anchor.path;
  return `**${inertText(path)}** · ${diffLinesLabel(anchor)} · run ${shortRunId(anchor.taskId)}`;
}

export function composeAnnotatedReply(content: string, annotations: readonly ReplyAnnotation[]): string {
  const body = content.trim();
  const saved = annotations.filter((a) => a.note.trim());
  if (!saved.length) return body;
  // /note must remain the first token so annotations cannot change triggering.
  const command = body.match(/^\/note(?=\s|$)/i)?.[0];
  const reply = command ? body.slice(command.length).trim() : body;
  const quotes = saved.map((a) =>
    (a.diff ? `${diffLocation(a.diff)}\n\n` : "") +
    (a.diff ? a.quote : trimQuoteBlankLines(a.quote)).split(/\r?\n/).map((line) => `> ${quoteText(line)}`).join("\n") +
      `\n\n${a.note.trim()}`,
  );
  // Markdown collapses extra newlines. A blank paragraph keeps one visible
  // empty line between annotations.
  const sections = [quotes.join("\n\n&nbsp;\n\n"), reply].filter(Boolean).join("\n\n---\n\n");
  return command ? `${command}\n\n${sections}` : sections;
}

/** A selection's instruction is the comment body, including any /note command. */
export function composeSelectionReply(annotation: ReplyAnnotation, instruction: string): string {
  const text = instruction.trim();
  const command = text.match(/^\/note(?=\s|$)/i)?.[0];
  const note = command ? text.slice(command.length).trim() : text;
  return note ? composeAnnotatedReply(command ?? "", [{ ...annotation, note }]) : "";
}

/** Relocate only an unambiguous quote with matching context after source edits. */
export function locateReplyAnnotation(text: string, annotation: ReplyAnnotation): number | null {
  const matches = (start: number) =>
    text.slice(start, start + annotation.quote.length) === annotation.quote &&
    text.slice(Math.max(0, start - annotation.prefix.length), start) === annotation.prefix &&
    text.slice(start + annotation.quote.length, start + annotation.quote.length + annotation.suffix.length) === annotation.suffix;
  const candidates: number[] = [];
  for (let start = text.indexOf(annotation.quote); start !== -1; start = text.indexOf(annotation.quote, start + 1)) {
    if (matches(start)) candidates.push(start);
    if (candidates.length > 1) return null;
  }
  return candidates[0] ?? null;
}
