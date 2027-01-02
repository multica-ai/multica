import type { TaskMessagePayload, TaskSubagent } from "../types/events";

// A saved running snapshot is only evidence of work on a live connection.
export function subagentStatus(child: TaskSubagent, isLive: boolean) {
  if (child.event === "disconnected") return "subagent_unknown";
  if (child.state === "idle") {
    if (child.stop_reason === "cancelled") return "subagent_cancelled";
    if (child.stop_reason === "error") return "subagent_error";
    return "subagent_idle";
  }
  if (isLive && child.state === "running") return "subagent_running";
  if (isLive && child.state === "requires_action") return "subagent_action";
  return "subagent_unknown";
}

export function sameSubagentStream(a?: TaskSubagent, b?: TaskSubagent) {
  return a?.session_id === b?.session_id && a?.message_id === b?.message_id && !a?.event && !b?.event;
}

// Apply ACP session-message upserts before coalescing or redaction. A chunk
// appends one block, while a snapshot replaces the whole message, including
// when content was cleared. Do not mutate cached realtime or replay rows.
export function transcriptMessages(messages: readonly TaskMessagePayload[]) {
  const sorted = [...messages].sort((a, b) => a.seq - b.seq);
  const directed = new Map<string, TaskMessagePayload>();
  let write = 0;
  for (const message of sorted) {
    const child = message.subagent;
    if (child?.message_id && (child.event === "session_message" || child.event === "session_message_chunk")) {
      const key = JSON.stringify([message.task_id, child.session_id, child.message_id]);
      const existing = directed.get(key);
      if (existing) {
        existing.content = child.event === "session_message"
          ? message.content
          : (existing.content ?? "") + (message.content ?? "");
        continue;
      }
      const copy = { ...message };
      directed.set(key, copy);
      sorted[write++] = copy;
    } else {
      sorted[write++] = message;
    }
  }
  sorted.length = write;
  return sorted;
}
