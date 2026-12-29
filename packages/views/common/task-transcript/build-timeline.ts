import { sameSubagentStream, transcriptMessages } from "@multica/core/agents/transcript";
import type { TaskMessagePayload } from "@multica/core/types/events";
import { redactSecrets } from "./redact";

/** A unified timeline entry: tool calls, thinking, text, errors, and notices in chronological order. */
export interface TimelineItem {
  seq: number;
  subagent?: TaskMessagePayload["subagent"];
  type: "tool_use" | "tool_result" | "thinking" | "text" | "error" | "notice";
  tool?: string;
  /** Opaque identity for pairing tool events within a backend execution. */
  callId?: string;
  content?: string;
  input?: Record<string, unknown>;
  output?: string;
  /**
   * Whether the stored `output` dropped bytes at the source (`tool_result`
   * only). `undefined` means unknown — the record predates the flag or came
   * from an older daemon — and must never be rendered as "complete".
   */
  output_truncated?: boolean;
  created_at?: string;
  /** The server withheld this tool call's input and output from the viewer. */
  detailsHidden?: boolean;
}

function canMergeStreamingText(prev: TimelineItem | TaskMessagePayload, next: TimelineItem | TaskMessagePayload): boolean {
  return (prev.type === "thinking" || prev.type === "text") && prev.type === next.type &&
    sameSubagentStream(prev.subagent, next.subagent);
}

/** Merge adjacent text/thinking fragments that were split only by daemon flush timing. */
export function coalesceTimelineItems(items: TimelineItem[]): TimelineItem[] {
  const sorted = [...items].sort((a, b) => a.seq - b.seq);
  const out: TimelineItem[] = [];

  for (const item of sorted) {
    const prev = out[out.length - 1];
    if (prev && canMergeStreamingText(prev, item)) {
      out[out.length - 1] = {
        ...prev,
        content: `${prev.content ?? ""}${item.content ?? ""}`,
        created_at: item.created_at ?? prev.created_at,
      };
      continue;
    }
    out.push(item);
  }

  return out;
}

export function appendTimelineItem(items: TimelineItem[], item: TimelineItem): TimelineItem[] {
  return coalesceTimelineItems([...items, item]);
}

function redactTimelineItems(items: TimelineItem[]): TimelineItem[] {
  return items.map((item) => ({
    ...item,
    content: item.content ? redactSecrets(item.content) : item.content,
    output: item.output ? redactSecrets(item.output) : item.output,
  }));
}

/**
 * Whether this record's stored output is known to have dropped bytes.
 *
 * Only tool results carry the measurement, and an empty output has nothing to
 * be missing — truncation keeps the first 8 KiB, so a preview that dropped
 * bytes is never empty.
 */
export function isOutputTruncated(item: TimelineItem): boolean {
  return (
    item.type === "tool_result" && (item.output?.length ?? 0) > 0 && item.output_truncated === true
  );
}

/**
 * Timeline items already built, keyed on the first message behind each one.
 *
 * Redaction is essentially the whole cost of building a timeline: coalescing a
 * 3000-message transcript takes ~0.1ms and redacting it ~20ms, because every
 * rule scans every byte of every body. A live run rebuilds its timeline on each
 * 100ms flush window, so that scan was repeating over the entire transcript
 * several times a second while all but its newest messages were byte for byte
 * what they had been on the previous pass (MUL-7227).
 *
 * A message is immutable once it lands — the realtime merge appends unseen seqs
 * and keeps the objects it already holds, replacing one only with a new object
 * — so identity is a sound proof that a body has not changed. Each entry records the exact messages it was built
 * from, and is reused only when that list still matches: a coalescing run that
 * gained a fragment is rebuilt, which is what keeps redaction applied to merged
 * text rather than to the pieces.
 *
 * Weak, so entries are collected with the messages they belong to. They hold
 * little: `String.replace` returns its input unchanged when nothing matches, so
 * a body with no secrets in it is shared rather than copied.
 */
const builtRuns = new WeakMap<
  TaskMessagePayload,
  { members: readonly TaskMessagePayload[]; item: TimelineItem }
>();

function sameMembers(a: readonly TaskMessagePayload[], b: readonly TaskMessagePayload[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((message, index) => message === b[index]);
}

/** Merge one coalescing run into its item, exactly as `coalesceTimelineItems` would. */
function mergeRun(run: readonly TaskMessagePayload[]): TimelineItem {
  const first = run[0]!;
  let content = first.content;
  let createdAt = first.created_at;
  for (const message of run.slice(1)) {
    content = `${content ?? ""}${message.content ?? ""}`;
    createdAt = message.created_at ?? createdAt;
  }
  return {
    seq: first.seq,
    type: first.type === "subagent"
      ? first.subagent?.event === "state" && content ? "error" : "text"
      : first.type,
    ...(first.subagent && { subagent: first.subagent }),
    tool: first.tool,
    callId: first.call_id,
    content,
    input: first.input,
    output: first.output,
    output_truncated: first.output_truncated,
    created_at: createdAt,
    ...(first.details_hidden ? { detailsHidden: true } : {}),
  };
}

function buildRun(run: readonly TaskMessagePayload[]): TimelineItem {
  const cached = builtRuns.get(run[0]!);
  if (cached && sameMembers(cached.members, run)) return cached.item;
  const item = redactTimelineItems([mergeRun(run)])[0]!;
  builtRuns.set(run[0]!, { members: [...run], item });
  return item;
}

/** Build a chronologically ordered timeline from raw task messages. */
export function buildTimeline(msgs: TaskMessagePayload[]): TimelineItem[] {
  const sorted = transcriptMessages(msgs);
  const out: TimelineItem[] = [];
  let run: TaskMessagePayload[] = [];

  for (const msg of sorted) {
    const previous = run[run.length - 1];
    // Same rule as `canMergeStreamingText`, read off the messages: a run's type
    // is its first message's, and every member shares it.
    if (previous && previous.task_id === msg.task_id && canMergeStreamingText(previous, msg)) {
      run.push(msg);
      continue;
    }
    if (run.length > 0) out.push(buildRun(run));
    run = [msg];
  }
  if (run.length > 0) out.push(buildRun(run));

  return out;
}
