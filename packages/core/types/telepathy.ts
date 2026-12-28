/**
 * Telepathy: a running agent messages the person it works for without ending
 * its turn, and the person's reply goes back into that same run. The agent's
 * message is an ordinary comment (issue run) or an assistant chat message with
 * `message_kind: "telepathy"` (chat run) that carries a `telepathy` object; the
 * person's reply is an ordinary comment or user message that carries a
 * `telepathy_reply`.
 */

/** How the agent sent the message: the CLI tool, or a marker line in its output. */
export type TelepathySource = "tool" | "marker";

export type TelepathyStatus = "open" | "answered";

/**
 * What the agent's message is:
 * - "ask"   — it wants something from the person (a value, a choice, a yes).
 * - "share" — it tells the person something now; a reply is optional and a
 *             share never asks for a sensitive reply.
 */
export type TelepathyKind = "ask" | "share";

/**
 * Where a reply went:
 * - "wait"      — the agent was holding for it; it got the reply directly.
 * - "run"       — added to the live run, read at the agent's next step.
 * - "follow_up" — the run had ended, so the reply started a new run.
 */
export type TelepathyDelivery = "wait" | "run" | "follow_up";

export interface TelepathyReplyRecord {
  author_id: string;
  comment_id?: string;
  chat_message_id?: string;
  sensitive: boolean;
  /** Absent when the server sent a delivery this client does not know. */
  delivery?: TelepathyDelivery;
  replied_at: string;
}

/** Set on the agent's Telepathy message. Server-set only. */
export interface Telepathy {
  id: string;
  task_id: string;
  agent_id: string;
  source: TelepathySource;
  /** An ask or a share; older servers send none, which reads as "ask". */
  kind: TelepathyKind;
  /** The agent asked for an answer that should not be stored in the clear. */
  sensitive_reply: boolean;
  /** The run that sent it was still running when this payload was built. */
  run_live: boolean;
  /** The agent is holding for a reply right now. */
  waiting: boolean;
  status: TelepathyStatus;
  /** The latest reply, once there is one. */
  reply?: TelepathyReplyRecord;
}

/** Set on a person's reply to a Telepathy message. */
export interface TelepathyReply {
  telepathy_id: string;
  sensitive: boolean;
  /** Absent when the server sent a delivery this client does not know. */
  delivery?: TelepathyDelivery;
}

/** What the client sends with a reply; the server decides the delivery. */
export interface TelepathyReplyInput {
  telepathy_id: string;
  sensitive: boolean;
}

/** Telepathy fields shared by comments, timeline entries and chat messages. */
export interface TelepathyFields {
  telepathy?: Telepathy | null;
  telepathy_reply?: TelepathyReply | null;
}

/** Response of a Telepathy reply sent in a chat. */
export interface TelepathyChatReplyResponse {
  message_id: string;
  /** The new run's task, when the reply started one (delivery "follow_up"). */
  task_id?: string;
  created_at?: string;
  telepathy_reply?: TelepathyReply;
}
