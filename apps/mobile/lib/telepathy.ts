/**
 * Telepathy display rules for mobile: a live run's message to its person,
 * rendered as a card with its own reply box (see
 * components/telepathy/telepathy-card.tsx).
 *
 * Pure helpers only. The liveness rules mirror `@multica/core/telepathy`,
 * which mobile can't import at runtime (that barrel is outside the mobile
 * sharing whitelist), and `telepathyCardState` mirrors the state logic of
 * packages/views/common/telepathy-card.tsx.
 */
import type {
  AgentTask,
  ChatPendingTask,
  Telepathy,
  TelepathyDelivery,
  TelepathyReplyRecord,
} from "@multica/core/types";

export interface TelepathyLiveness {
  /** The run that sent the message is still running: a reply goes into it. */
  live: boolean;
  /** The agent is holding for a reply right now. */
  waiting: boolean;
}

/** A share tells the person something; anything else is an ask. */
export function isTelepathyShare(telepathy: Pick<Telepathy, "kind">): boolean {
  return telepathy.kind === "share";
}

/** The carrier's Telepathy once the server accepted `reply`. */
export function answeredTelepathy(
  telepathy: Telepathy,
  reply: TelepathyReplyRecord,
): Telepathy {
  return { ...telepathy, status: "answered", reply };
}

const ACTIVE_TASK_STATUSES = new Set<string>([
  "queued",
  "dispatched",
  "waiting_local_directory",
  "running",
]);

function liveness(telepathy: Telepathy, live: boolean): TelepathyLiveness {
  return { live, waiting: live && telepathy.waiting };
}

/**
 * Liveness on an issue, from the run in the issue's task list. Falls back to
 * the payload's `run_live` when the list does not hold that run.
 */
export function telepathyLivenessFromTask(
  telepathy: Telepathy,
  task: Pick<AgentTask, "status"> | undefined,
): TelepathyLiveness {
  return liveness(
    telepathy,
    task ? ACTIVE_TASK_STATUSES.has(task.status) : telepathy.run_live,
  );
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
  return liveness(
    telepathy,
    !!pending?.task_id && pending.task_id === telepathy.task_id,
  );
}

/** Card tone: an open ask takes the attention tone, strongest while the
 *  agent holds for the reply; a share or an answered message stays calm. */
export type TelepathyTone = "waiting" | "open" | "calm";

export type TelepathyStateLine = "live" | "waiting" | "ended";

export interface TelepathyCardState {
  share: boolean;
  answered: boolean;
  openAsk: boolean;
  tone: TelepathyTone;
  /** Header suffix: the run is live, or it has ended. */
  run: "live" | "ended";
  /** State line for an open message (or an answered one being re-replied). */
  stateLine: TelepathyStateLine;
  /** Where an answer went, when the server said so. */
  delivery: TelepathyDelivery | null;
  /** An open ask shows its reply box straight away; anything else opens it
   *  behind a Reply button. */
  boxOpenByDefault: boolean;
  /** The reply starts masked: an ask that asked for a sensitive reply. */
  sensitiveByDefault: boolean;
}

export function telepathyCardState(
  telepathy: Telepathy,
  liveness: TelepathyLiveness,
): TelepathyCardState {
  const share = isTelepathyShare(telepathy);
  const answered = telepathy.status === "answered";
  const openAsk = !share && !answered;
  const waitingAsk = openAsk && liveness.waiting;
  return {
    share,
    answered,
    openAsk,
    tone: waitingAsk ? "waiting" : openAsk ? "open" : "calm",
    run: liveness.live ? "live" : "ended",
    stateLine: !liveness.live ? "ended" : liveness.waiting ? "waiting" : "live",
    delivery: answered ? telepathy.reply?.delivery ?? null : null,
    boxOpenByDefault: openAsk,
    // A share never asks for a sensitive reply.
    sensitiveByDefault: !share && telepathy.sensitive_reply,
  };
}

/** i18n key (issues namespace) for where an answer went. */
export function telepathyDeliveryKey(
  delivery: TelepathyDelivery | null,
): string | null {
  switch (delivery) {
    case "wait":
      return "telepathy.delivery_wait";
    case "run":
      return "telepathy.delivery_run";
    case "follow_up":
      return "telepathy.delivery_follow_up";
    default:
      return null;
  }
}

/** What goes over the wire: a secret goes as typed; ordinary text loses
 *  stray outer whitespace. `null` when there is nothing to send. */
export function telepathyReplyContent(
  value: string,
  sensitive: boolean,
): string | null {
  if (value.trim() === "") return null;
  return sensitive ? value : value.trim();
}
