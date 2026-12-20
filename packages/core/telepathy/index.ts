import type { AgentTask, ChatPendingTask, Telepathy, TelepathyReplyRecord } from "../types";

/** A share tells the person something; anything else is an ask. */
export function isTelepathyShare(telepathy: Pick<Telepathy, "kind">): boolean {
  return telepathy.kind === "share";
}

/** The carrier's Telepathy once the server accepted `reply`. */
export function answeredTelepathy(telepathy: Telepathy, reply: TelepathyReplyRecord): Telepathy {
  return { ...telepathy, status: "answered", reply };
}

export interface TelepathyLiveness {
  /** The run that sent the message is still running: a reply goes into it. */
  live: boolean;
  /** The agent is holding for a reply right now. */
  waiting: boolean;
}

const ACTIVE_TASK_STATUSES = new Set<AgentTask["status"]>([
  "queued",
  "dispatched",
  "waiting_local_directory",
  "running",
]);

function liveness(telepathy: Telepathy, live: boolean): TelepathyLiveness {
  return { live, waiting: live && telepathy.waiting };
}

/**
 * Liveness on an issue, from the run in the issue's task list (kept current
 * by task WebSocket events). Falls back to the payload's `run_live` when the
 * list does not hold that run.
 */
export function telepathyLivenessFromTask(
  telepathy: Telepathy,
  task: Pick<AgentTask, "status"> | undefined,
): TelepathyLiveness {
  return liveness(telepathy, task ? ACTIVE_TASK_STATUSES.has(task.status) : telepathy.run_live);
}

/**
 * Liveness in a chat, from the session's in-flight task. `undefined` means the
 * pending task is not loaded yet, so the payload's `run_live` decides; once it
 * is loaded, the run is live only while it is still the session's current task.
 */
export function telepathyLivenessFromPendingChatTask(
  telepathy: Telepathy,
  pending: ChatPendingTask | null | undefined,
): TelepathyLiveness {
  if (pending === undefined) return liveness(telepathy, telepathy.run_live);
  return liveness(telepathy, !!pending?.task_id && pending.task_id === telepathy.task_id);
}

export {
  detectTelepathyToolCall,
  findTelepathyMarkers,
  isTelepathyToolCall,
  parseTelepathyMarkerLine,
  splitTelepathyMarkers,
  telepathyNotificationTitle,
  telepathyResultKind,
  type TelepathyMarker,
  type TelepathyStepAction,
  type TelepathyTextSegment,
  type TelepathyToolStep,
} from "./steps";
