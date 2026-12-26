import type { AgentTask } from "@multica/core/types";
import { providerDisplayName } from "@multica/core/runtimes";
import { useT } from "../../i18n";
import { formatSpend, type TaskUsageSummary } from "../../runtimes/utils";
import { stripMentionMarkdown } from "../utils/strip-mention-markdown";

// Display labels shared by every surface that lists an issue's agent runs:
// the execution log rows and the Runs dialog. They live here rather than in
// either component so the two can't drift — a run must read the same in the
// sidebar and in the timeline it opens.

/**
 * Human label for what caused this run.
 *
 * Primary source: the canonical snapshot taken at task creation time
 * (comment text / autopilot title). Survives source edits/deletes and is
 * information-dense — far better than a structural label.
 *
 * Retry tasks inherit the parent's trigger_summary on the DB side (so the
 * snapshot survives across attempts), but a row that just shows the inherited
 * summary is indistinguishable from its parent. We prepend "Retry #N" when
 * parent_task_id is set so retries are scannable as retries even when their
 * summary is inherited.
 *
 * Fallback chain for legacy tasks created before the snapshot field shipped,
 * OR for sources we don't snapshot (direct assignment / chat): degrade to a
 * short structural label by trigger source. New tasks (post-061 migration)
 * almost always hit the snapshot path.
 */
export function useTriggerText(task: AgentTask): string {
  const { t } = useT("issues");
  const isRetry = !!task.parent_task_id;
  const retryPrefix = isRetry
    ? task.attempt && task.attempt > 1
      ? t(($) => $.execution_log.trigger_retry_attempt_prefix, { attempt: task.attempt })
      : t(($) => $.execution_log.trigger_retry_prefix)
    : "";
  // A wakeup run's stored summary is the rule's instruction; it reads as
  // the wakeup instead. WakeupRunLabel adds the rule's condition.
  if (task.wakeup_id) return retryPrefix + t(($) => $.wakeups.triggered_by_wakeup);

  if (task.trigger_summary) {
    return (
      retryPrefix +
      plainTriggerSummary(task.trigger_summary, t(($) => $.execution_log.trigger_image))
    );
  }
  if (isRetry) {
    return task.attempt && task.attempt > 1
      ? t(($) => $.execution_log.trigger_retry_attempt, { attempt: task.attempt })
      : t(($) => $.execution_log.trigger_retry);
  }
  if (task.autopilot_run_id) return t(($) => $.execution_log.trigger_autopilot);
  if (task.trigger_comment_id) return t(($) => $.execution_log.trigger_comment);
  return t(($) => $.execution_log.trigger_initial);
}

const HTML_ENTITIES: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  "#39": "'",
  "#x27": "'",
  nbsp: " ",
};

function decodeEntity(entity: string, name: string): string {
  const named = HTML_ENTITIES[name.toLowerCase()];
  if (named !== undefined) return named;
  const code = name[1] === "x" || name[1] === "X" ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
  // Quoted code is entity-escaped character by character (`&#46;` for a dot).
  return Number.isInteger(code) && code > 0 && code <= 0x10ffff && (code < 0xd800 || code > 0xdfff)
    ? String.fromCodePoint(code)
    : entity;
}

/**
 * One-line plain text for a trigger snapshot.
 *
 * The snapshot is the comment's raw Markdown cut at ~200 runes (with a
 * trailing "…"), so a list row rendering it verbatim showed `&amp;` for an
 * ampersand the editor escaped, and a comment that opens with a screenshot as
 * `![CleanShot 2026-…` — the cut usually lands inside the image's URL. Images
 * become `imageLabel` (whole or cut), links become their text, mentions their
 * name, entities (named or numeric) their character, and bold/italic
 * markers disappear. Decoding is a single pass, so `&amp;lt;` reads `&lt;`
 * exactly as the author typed it.
 */
export function plainTriggerSummary(raw: string, imageLabel: string): string {
  return stripMentionMarkdown(raw)
    .replace(/!\[[^\]]*\]\([^)]*\)/g, imageLabel)
    .replace(/!\[[^\]]*(?:\]\([^)]*)?…?$/, imageLabel)
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]*)\]\([^)]*…$/, "$1…")
    // Bold and italic markers around words (an annotated reply opens with
    // a bold file path); a lone `*` or `_` inside text stays.
    .replace(/(\*\*|__)(?=\S)(.+?)(?<=\S)\1/g, "$2")
    .replace(/&(amp|lt|gt|quot|#39|#x27|nbsp|#\d{1,7}|#x[0-9a-f]{1,6});/gi, (entity, name: string) => decodeEntity(entity, name))
    .replace(/\s+/g, " ")
    .trim();
}

export function useStatusLabel(status: AgentTask["status"]): string {
  const { t } = useT("issues");
  switch (status) {
    case "queued": return t(($) => $.execution_log.status_queued);
    case "dispatched": return t(($) => $.execution_log.status_dispatched);
    case "waiting_local_directory":
      return t(($) => $.execution_log.status_waiting_local_directory);
    case "running": return t(($) => $.execution_log.status_running);
    case "completed": return t(($) => $.execution_log.status_completed);
    case "failed": return t(($) => $.execution_log.status_failed);
    case "cancelled": return t(($) => $.execution_log.status_cancelled);
    default: return status;
  }
}

/**
 * Wall-clock duration of a finished run, or "" when the task never started or
 * never finished. Deliberately not computed for running tasks: the execution
 * log already ticks a live elapsed timer for those, and a second, frozen
 * figure next to it would contradict it.
 */
export function taskDurationMs(task: AgentTask): number | null {
  const startIso = task.started_at ?? task.dispatched_at;
  if (!startIso || !task.completed_at) return null;
  const start = new Date(startIso).getTime();
  const end = new Date(task.completed_at).getTime();
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return null;
  return end - start;
}

/** Formats a run's spend, labelling provider credits in the reader's locale. */
export function useFormatSpend(): (usage: Pick<TaskUsageSummary, "cost" | "credits">) => string {
  const { t } = useT("issues");
  return (usage) => formatSpend(usage, (credits, provider) => t(($) => $.runs_timeline.credits_count, {
    credits,
    provider: providerDisplayName(provider),
  }));
}
