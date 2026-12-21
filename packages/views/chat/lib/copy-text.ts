import type { ChatMessage } from "@multica/core/types";
import type { ChatTimelineItem } from "@multica/core/chat";
import { buildSteps } from "../../common/task-transcript/build-steps";
import { hasUnclosedRichFence } from "../../rich-content/streaming-fence";
import { stripChatQuickActionsProtocol } from "./quick-actions";

/**
 * Split an assistant timeline into three regions for the conductor-style fold:
 *   preface — text items before the first thinking/tool/error item
 *   middle  — everything from the first to the last non-text item (inclusive),
 *             including any text items sandwiched between them
 *   final   — text items after the last non-text item
 *
 * While streaming, UI renders preface above the outer fold, middle inside the
 * fold, and final below it. Once settled, preface + middle become process
 * history and the canonical chat message replaces final.
 */
export function splitTimeline(items: ChatTimelineItem[]): {
  preface: ChatTimelineItem[];
  middle: ChatTimelineItem[];
  final: ChatTimelineItem[];
} {
  const firstNonTextIdx = items.findIndex((i) => i.type !== "text");
  if (firstNonTextIdx === -1) {
    return { preface: [], middle: [], final: items };
  }
  let lastNonTextIdx = items.length - 1;
  while (lastNonTextIdx >= 0 && items[lastNonTextIdx]!.type === "text") {
    lastNonTextIdx--;
  }
  return {
    preface: items.slice(0, firstNonTextIdx),
    middle: items.slice(firstNonTextIdx, lastNonTextIdx + 1),
    final: items.slice(lastNonTextIdx + 1),
  };
}

/**
 * How many steps the chat process fold should advertise.
 *
 * The fold is carved from the raw timeline, which stores a tool call and its
 * result as two rows. Counting those rows makes "N steps" disagree with the
 * task transcript, where {@link buildSteps} already folds a pair into one
 * call. Thinking, text, errors, in-flight calls, and unmatched results stay
 * one step each.
 */
export function countProcessSteps(items: ChatTimelineItem[]): number {
  return buildSteps(items).length;
}

/**
 * Lift the latest non-blank narration out of a streaming fold. While a tool
 * is still running (no trailing answer yet), the agent's most recent text is
 * usually the line the user needs — a question or an instruction — so it
 * renders below the fold as prose. Earlier narration stays inside the fold as
 * history, and whitespace-only text never counts as narration.
 */
export function liftLatestNarration(middle: ChatTimelineItem[]): {
  fold: ChatTimelineItem[];
  narration: ChatTimelineItem[];
} {
  let scan = middle.length;
  while (scan > 0) {
    let start = scan;
    while (start > 0 && middle[start - 1]!.type === "text") start--;
    if (start === scan) {
      scan--;
      continue;
    }
    const run = middle.slice(start, scan);
    if (run.some((item) => (item.content ?? "").trim().length > 0)) {
      return { fold: [...middle.slice(0, start), ...middle.slice(scan)], narration: run };
    }
    scan = start;
  }
  return { fold: middle, narration: [] };
}

/**
 * Canonical completed answer from the persisted chat message. Surface-specific
 * transforms still apply so hidden protocols stay out of the rendered and
 * copied answer.
 */
export function canonicalAnswerText(
  message: ChatMessage,
  transformContent?: (content: string) => string,
): string {
  const content = stripChatQuickActionsProtocol(message.content ?? "");
  return transformContent ? transformContent(content) : content;
}

export interface SettledAnswerResolution {
  /** Authoritative answer markdown for both display and Copy. */
  answer: string;
  /**
   * Optional `"Stopped."` caption rendered beneath a recovered trailing draft
   * when a turn was cancelled mid-answer. Never set when the agent itself
   * completed with the literal text `"Stopped."` or when there is no trailing
   * post-tool output to recover.
   */
  stoppedNotice?: string;
}

/**
 * Resolve the display and copy answer for a settled assistant turn.
 *
 * When a user clicks Stop mid-stream while a Dynamic block (`html` / `mermaid`)
 * is still open, the server persists a synthetic `"Stopped."` assistant row
 * while the streamed partial block remains in `task_message` (`final`). Display
 * and Copy share this exact rule:
 *   - Recover ONLY `final` (never folded `preface` narration).
 *   - Require `final` to actually contain an unclosed `html` / `mermaid` fence
 *     (and no `quick_actions`), so a normal completed turn whose transcript
 *     holds progress narration followed by a literal `"Stopped."` reply never
 *     duplicates `"Stopped."` or leaks the progress line into Copy (MUL-11654).
 *   - When `final` has no unclosed Dynamic block, keep `canonical` for both
 *     display and Copy.
 */
export function resolveSettledAnswer(
  canonical: string,
  timeline: ChatTimelineItem[],
  opts?: { hasQuickActions?: boolean },
): SettledAnswerResolution {
  const { final } = splitTimeline(timeline);
  const finalText = final.map((item) => item.content ?? "").join("");

  if (
    !opts?.hasQuickActions &&
    canonical.trim() === "Stopped." &&
    hasUnclosedRichFence(finalText)
  ) {
    return {
      answer: finalText,
      stoppedNotice: canonical,
    };
  }

  return { answer: canonical };
}

/**
 * Markdown source for Copy. Completed messages use the same settled-answer
 * resolution as `TimelineView` so Copy always matches what the answer displays.
 * Legacy rows with empty content retain the previous visible-timeline fallback.
 */
export function extractCopyText(
  message: ChatMessage,
  timeline: ChatTimelineItem[],
  transformContent?: (content: string) => string,
): string {
  const canonical = canonicalAnswerText(message, transformContent);
  if (canonical.trim()) {
    return resolveSettledAnswer(canonical, timeline, {
      hasQuickActions: (message.quick_actions?.length ?? 0) > 0,
    }).answer;
  }

  const { preface, final } = splitTimeline(timeline);
  return [...preface, ...final]
    .map((item) => item.content ?? "")
    .filter((content) => content.length > 0)
    .join("\n\n");
}
