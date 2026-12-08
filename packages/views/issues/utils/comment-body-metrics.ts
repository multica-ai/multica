/**
 * Thresholds and pure text metrics for long comment auto-folding & reader mode.
 *
 * Auto-folding uses a wide hysteresis band (trigger 1200px → clamp 600px on
 * desktop; 880px → 480px on mobile) so ordinary multi-paragraph replies and
 * single-screenshot comments are never cut short, while genuinely long reports
 * still leave roughly a full viewport of readable opening context when folded.
 *
 * Reading mode stays available at a lower threshold (`COMMENT_READER_TRIGGER_*`)
 * regardless of whether auto-folding is enabled.
 */
export const COMMENT_READER_TRIGGER_PX = 640;
export const COMMENT_READER_TRIGGER_MOBILE_PX = 560;
export const COMMENT_FOLD_TRIGGER_PX = 1200;
export const COMMENT_FOLD_HEIGHT_PX = 600;
export const COMMENT_FOLD_TRIGGER_MOBILE_PX = 880;
export const COMMENT_FOLD_HEIGHT_MOBILE_PX = 480;

/** Minimum estimated unit count before showing an approximate length hint. */
export const MIN_DISPLAY_COUNT = 200;

export interface CommentBodyMetrics {
  /** Raw combined count (CJK characters + Latin/numeric words). */
  count: number;
  /** Rounded to nearest 100 when >= MIN_DISPLAY_COUNT, else 0 (omit hint). */
  roundedCount: number;
  /** True when CJK characters make up at least half of the counted units. */
  isCjkDominant: boolean;
  /** Estimated reading time in minutes (at least 1 when count > 0). */
  readingMinutes: number;
}

const CJK_RE = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/gu;
const WORD_RE = /[A-Za-z0-9]+(?:['’_-][A-Za-z0-9]+)*/g;

/**
 * Cheap pre-paint heuristic to decide whether a comment is likely to exceed
 * the fold trigger height. Applying the max-height clamp on the first render
 * avoids a tall-then-short layout shock in Virtuoso before ResizeObserver runs.
 * ResizeObserver still corrects false positives immediately after mount.
 */
export function looksLikeLongComment(markdown: string): boolean {
  const trimmed = markdown.trim();
  if (!trimmed) return false;
  if (trimmed.length > 2400) return true;
  let newlines = 0;
  for (let i = 0; i < trimmed.length; i++) {
    if (trimmed.charCodeAt(i) === 10) {
      newlines++;
      if (newlines > 42) return true;
    }
  }
  return false;
}

/**
 * Strip non-prose markdown syntax and estimate readable length + reading time.
 * CJK characters count as 1 unit each; Latin/numeric words count as 1 unit each.
 */
export function estimateCommentMetrics(markdown: string): CommentBodyMetrics {
  const stripped = markdown
    // Remove fenced code block delimiters (keep inner text lightly) and HTML comments
    .replace(/<!--[\s\S]*?-->/g, " ")
    .replace(/^```[^\n]*$/gm, " ")
    // Replace images entirely; keep link labels without URLs
    .replace(/!\[[^\]]*\]\([^)]*\)/g, " ")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    // Strip raw URLs
    .replace(/https?:\/\/\S+/g, " ")
    // Strip markdown heading/list/blockquote/table formatting tokens
    .replace(/[#>*_`~|]/g, " ");

  const cjkMatches = stripped.match(CJK_RE);
  const cjkCount = cjkMatches ? cjkMatches.length : 0;
  const nonCjk = cjkCount > 0 ? stripped.replace(CJK_RE, " ") : stripped;
  const wordMatches = nonCjk.match(WORD_RE);
  const wordCount = wordMatches ? wordMatches.length : 0;

  const count = cjkCount + wordCount;
  if (count === 0) {
    return { count: 0, roundedCount: 0, isCjkDominant: false, readingMinutes: 0 };
  }

  const isCjkDominant = cjkCount >= wordCount;
  const roundedCount =
    count >= MIN_DISPLAY_COUNT ? Math.max(MIN_DISPLAY_COUNT, Math.round(count / 100) * 100) : 0;
  const speed = isCjkDominant ? 400 : 220;
  const readingMinutes = Math.max(1, Math.round(count / speed));

  return { count, roundedCount, isCjkDominant, readingMinutes };
}
