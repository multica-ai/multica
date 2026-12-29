import type { AgentTask } from "./agent";

/** A user's pinned "quick agent" for the Chat list top bar. */
export interface ChatPinnedAgent {
  agent_id: string;
  position: number;
}

/**
 * Kind of a chat message. Additive (MUL-4351): the server always sends a
 * concrete value, but treat a missing/unknown value as "message" so an older
 * server or a future kind never breaks rendering.
 * - "message"     — an ordinary user/assistant message.
 * - "no_response" — a completed direct-chat turn that produced no text reply.
 * - "onboarding_kickoff" — a product-authored opening input that is sent to
 *   Mika but never rendered as a member message.
 * - "onboarding_opening" — Mika's reply to the kickoff; chat renders the
 *   onboarding starter cards under it instead of quick-action chips.
 * - "wakeup" — the input of a turn a chat wakeup started. Its content is
 *   withheld; chat renders a divider naming the wakeup (`wakeup_id`).
 */
export type ChatMessageKind =
  | "message"
  | "no_response"
  | "onboarding_kickoff"
  | "onboarding_opening"
  | "wakeup"
  | "project_notice"
  | "project_kickoff"
  | "project_checkin";

/**
 * A concise follow-up offered by an assistant reply. `label` is rendered in
 * the UI and sent verbatim to the agent; `prompt` mirrors `label` on
 * server-generated follow-ups for mixed-version client compatibility (while
 * product-authored onboarding starter cards still pass their own full prompt).
 * At most one action should be primary; clients still render safely if an older
 * or future server sends more than one.
 */
export interface ChatQuickAction {
  label: string;
  prompt: string;
  primary?: boolean;
}

/**
 * Client-only marker (never persisted, never fetched) that the identified
 * turn's quick-actions supplement is still in flight — drives the pill
 * skeleton between chat:done and chat:quick_actions.
 */
export interface ChatQuickActionsPendingState {
  message_id: string;
  task_id: string;
  /**
   * Absolute epoch-ms deadline after which a client gives up waiting for the
   * chat:quick_actions supplement and clears this marker. Stored on the marker
   * (not as a component timer) so switching chat surfaces — which unmounts and
   * remounts the timeout hook — resumes the SAME deadline instead of re-arming
   * a fresh window each time (MUL-5149 review).
   */
  expires_at: number;
}

/**
 * Client-only signal (never persisted, never fetched) that an explicit refresh's
 * background regeneration FAILED — the daemon suggestion pass never completed, so
 * the turn's pills are unchanged. Set by the realtime layer off a failed
 * chat:quick_actions and consumed once by a view to toast "couldn't refresh"
 * before clearing itself. `at` is a per-event nonce so a second failure re-fires
 * even when the message_id repeats (MUL-5149 review).
 */
export interface ChatQuickActionsFailureState {
  message_id: string;
  at: number;
}

/** Preview of a session's most recent message, for the IM-style list. */
export interface ChatLastMessage {
  /** One-line preview with code fences and Markdown markers removed, whitespace
   * collapsed, and a cap of 256 Unicode code points. */
  content: string;
  role: "user" | "assistant";
  created_at: string;
  /** Present when the last message is a failed assistant reply. */
  failure_reason?: string | null;
  /** "message" (default) or "no_response". Optional for older servers. */
  message_kind?: ChatMessageKind;
}

export interface ChatChannelSource {
  channel_type: string;
  installation_id: string;
  route_revision: number;
}

export interface ChatSession {
  id: string;
  workspace_id: string;
  agent_id: string;
  creator_id: string;
  /** Durable project context for every turn in this session. Null when the
   *  conversation uses workspace context only; optional for older servers. */
  project_id?: string | null;
  title: string;
  status: "active" | "archived";
  /** True when the session has any unread assistant replies. List-only.
   *  Convenience for `unread_count > 0`. */
  has_unread: boolean;
  /** Number of unread assistant messages (after the read cursor). List-only;
   *  optional so older clients / non-list payloads stay valid. */
  unread_count?: number;
  /** Latest message in the session, or null when empty. List-only. */
  last_message?: ChatLastMessage | null;
  /** True when the user has pinned this chat to the top of the list.
   *  Optional so older clients / non-list payloads stay valid. */
  pinned?: boolean;
  /** True when this session is a Project workbench's canonical 1:1 Lead chat. */
  is_project_main?: boolean;
  /** Present for Chats created by an external Channel. Historical Chats keep
   *  their source even after a newer route generation becomes current. */
  channel_source?: ChatChannelSource;
  /** Absent for first-party Chats. */
  is_current_channel_route?: boolean;
  /**
   * Context budget (tokens) after which a topic's next turn starts a fresh
   * agent session. Null uses the server default; 0 never restarts. Absent on
   * servers without chat topics.
   */
  topic_context_budget?: number | null;
  created_at: string;
  updated_at: string;
}

export interface PendingChatTaskItem {
  task_id: string;
  status: string;
  chat_session_id: string;
}

export interface PendingChatTasksResponse {
  tasks: PendingChatTaskItem[];
}

/**
 * Boolean fast-path payload for the FAB "running" indicator — returned by
 * GET /api/chat/pending-tasks/has-any. The FAB only needs to know whether any
 * in-flight chat task exists, so it avoids fetching the full task list.
 */
export interface HasPendingChatTasksResponse {
  has_pending: boolean;
}

/**
 * The earlier message of the same chat a user message replies to, as a preview.
 * The server resolves the full original for the agent from `id` alone.
 */
export interface ChatQuotedMessage {
  id: string;
  role?: "user" | "assistant";
  /** Start of the original text; empty for an attachment-only message. */
  content?: string;
  /** Name of the original's first attachment. */
  attachment_name?: string;
  /** The original no longer exists. */
  unavailable?: boolean;
}

export interface ChatMessage {
  id: string;
  chat_session_id: string;
  role: "user" | "assistant";
  content: string;
  task_id: string | null;
  /**
   * Input-owner task ID when this assistant message came from an auto-retry
   * attempt whose own `task_id` differs from the original user / wakeup /
   * check-in input row's `task_id`. Absent when identical or on older servers.
   */
  input_task_id?: string | null;
  created_at: string;
  /**
   * Attachments linked to this message via the attachment table's
   * chat_message_id FK. Populated by ListChatMessages. UI renders these
   * as file/image cards inside the bubble; the markdown URL inline in
   * `content` may have an expiring signature, while attachment metadata
   * here is stable and the source of truth for click-time download.
   */
  attachments?: import("./attachment").Attachment[];
  /** Set on a user message that replies to an earlier message. */
  quoted_message?: ChatQuotedMessage;
  /**
   * When set, this is an assistant message synthesized by the server's
   * FailTask fallback (mirrors the issue path's failure system comment).
   * `content` carries the raw daemon-reported errMsg; the front-end maps
   * `failure_reason` (an enum like "agent_error" / "connection_error" /
   * "timeout") to a user-facing label and renders a destructive bubble.
   * Null on success messages and on user messages.
   */
  failure_reason?: string | null;
  /**
   * Wall-clock duration from `task.created_at` (user hit send) to terminal
   * state (completed/failed). Set by the server on assistant messages
   * synthesized by CompleteTask/FailTask. UI renders it as "Replied in
   * 38s" / "Failed after 12s" beneath the bubble. Null on user messages
   * and on legacy assistant messages predating migration 063.
   */
  elapsed_ms?: number | null;
  /**
   * "message" (default) or "no_response" — a completed direct-chat turn that
   * produced no text reply (MUL-4351). Optional/additive: absent on older
   * servers and on user messages; treat a missing value as "message".
   */
  message_kind?: ChatMessageKind;
  /** Up to three server-validated follow-ups generated with this reply. */
  quick_actions?: ChatQuickAction[];
  /** Set on a wakeup turn's input (message_kind "wakeup"). */
  wakeup_id?: string | null;
  /**
   * The chat topic this message belongs to; null keeps it in the general
   * stream. Absent on servers without chat topics.
   */
  topic_id?: string | null;
  /** How the message reached its topic. Null when it has none. */
  topic_filed_by?: ChatTopicFiledBy | null;
}

/** How a message reached its topic. Unknown server values read as null. */
export type ChatTopicFiledBy =
  | "person"
  | "prefix"
  | "reply"
  | "router"
  | "fallback"
  | "agent"
  | "move"
  | "wakeup";

export type ChatTopicStatus = "open" | "closed" | "merged";

/**
 * A thread of work inside one chat. `ref` (`T7`) is the per-chat number the
 * person and the agent use to name it; everything stored or sent uses `id`.
 */
export interface ChatTopic {
  id: string;
  chat_session_id: string;
  number: number;
  ref: string;
  title: string;
  status: ChatTopicStatus;
  merged_into_id: string | null;
  open_question_count: number;
  /** The note's one-line status, for the rail. */
  status_line: string;
  last_activity_at: string;
  created_at: string;
  updated_at: string;
  created_by_type: string;
  created_by_id: string | null;
  /**
   * When a turn last started the topic's agent session fresh from its note
   * because the history passed the chat's context budget; null if never.
   */
  restarted_at: string | null;
}

export interface ChatTopicDecision {
  id: string;
  text: string;
  at: string;
  by_type: string;
  by_id: string | null;
}

export interface ChatTopicQuestion {
  id: string;
  text: string;
  asked_at: string;
  answered_at: string | null;
  answer: string;
  task_id: string | null;
}

export type ChatTopicLinkKind = "issue" | "pull_request" | "doc" | "url";

export interface ChatTopicLink {
  id: string;
  kind: ChatTopicLinkKind;
  ref: string;
  title: string;
}

/** The structured note kept beside a topic. Revision 0 is the empty note. */
export interface ChatTopicNote {
  topic_id: string;
  revision: number;
  summary: string;
  status: string;
  decisions: ChatTopicDecision[];
  open_questions: ChatTopicQuestion[];
  links: ChatTopicLink[];
  updated_at: string | null;
  updated_by_type: string | null;
  updated_by_id: string | null;
}

/** The writable part of a note, sent with the revision it was based on. */
export type ChatTopicNoteBody = Pick<
  ChatTopicNote,
  "summary" | "status" | "decisions" | "open_questions" | "links"
>;

/** A topic looked up by id from outside its chat (mention chips). */
export interface ChatTopicLookup {
  topic: ChatTopic;
  chat_session_id: string;
  chat_title: string;
}

export interface ChatMessagesCursor {
  created_at: string;
  id: string;
}

export interface ChatMessagesPage {
  messages: ChatMessage[];
  limit: number;
  has_more: boolean;
  next_cursor?: ChatMessagesCursor | null;
}

export interface ChatSendOptions {
  queue?: boolean;
  /** Ordinary steering follows earlier automatic queues, unlike a one-shot override. */
  preserveOrder?: boolean;
  /** The message this one replies to. Only its id is sent. */
  quotedMessage?: ChatQuotedMessage;
  /** Client only: a quoting send that must not scroll the reader to the live end. */
  keepReadingPosition?: boolean;
}

export interface SendChatMessageResponse {
  queue_after_task_id?: string;
  /** Accepted into the running reply without creating another turn. */
  steered?: boolean;
  message_created_at?: string;
  /** Input owner of the user message; may differ from the active retry. */
  message_task_id?: string;
  message_id: string;
  task_id: string;
  /** True when the server supports queued follow-up sends. */
  supports_queue?: boolean;
  /**
   * True only when this task was accepted behind another in-flight task in
   * the same chat session. Optional for compatibility with older servers.
   */
  queued?: boolean;
  /**
   * Server-authoritative task creation time. Optimistic StatusPill seed
   * uses this as its anchor so the timer starts from the real `0s` —
   * without it the front-end falls back to its local clock and the
   * timer "snaps backwards" later when WS events update the cache.
   */
  created_at: string;
  /**
   * Attachment ids the server actually bound to this message. The client
   * diffs these against the ids it requested to warn when an attachment
   * silently failed to bind — no extra fetch needed. Optional for forward
   * compat with servers that predate the field.
   */
  attachment_ids?: string[];
}

export interface StartMikaOnboardingResponse {
  /** True only for the request that wrote the opening. */
  started: boolean;
  /**
   * The opening message, already persisted and final. No agent runs to
   * produce it, so there is no task to await — a `started` response means the
   * member's first message from Mika is in the transcript right now.
   */
  message_id?: string;
  created_at?: string;
}

export interface CancelledChatMessage {
  chat_session_id: string;
  message_id: string;
  content: string;
  restore_to_input: boolean;
  /**
   * Attachments detached from the deleted message so a restored draft can
   * re-bind them on re-send. Absent on servers that predate the field.
   */
  attachments?: import("./attachment").Attachment[];
  /** The message the restored draft replies to. */
  quoted_message?: ChatQuotedMessage;
}

export interface CancelTaskResponse extends AgentTask {
  cancelled_chat_message?: CancelledChatMessage;
}

/**
 * One durable draft restore from GET /api/chat/sessions/{id}/draft-restores
 * (#5219): a deferred cancellation settled as empty-transcript after the
 * cancel HTTP response had returned, so the deleted prompt is held
 * server-side until the creator's client applies it to the composer and
 * consumes it (DELETE, idempotent). The chat:cancel_finalized event is only
 * an invalidation hint for this fetch.
 */
export interface ChatDraftRestore {
  /** The deleted user chat message id — stable dedup and consume key. */
  id: string;
  chat_session_id: string;
  task_id?: string;
  content: string;
  /**
   * Attachments detached from the deleted message so a restored draft can
   * re-bind them on re-send.
   */
  attachments?: import("./attachment").Attachment[];
  /** The message the restored draft replies to. */
  quoted_message?: ChatQuotedMessage;
  created_at?: string;
}

export interface ChatDraftRestoresResponse {
  restores: ChatDraftRestore[];
}

/**
 * Response from GET /api/chat/sessions/{id}/pending-task.
 * All fields are absent when the session has no in-flight task.
 *
 * `created_at` is the server-authoritative anchor for the chat StatusPill's
 * elapsed-seconds timer — the optimistic seed in chat-window.tsx fills in
 * task_id/status only, then this query catches up with the real created_at
 * so the timer survives refresh / reopen without "resetting to 0s".
 */
export interface ChatQueuedTask {
  /** Automatic queue batch, scoped to the turn it must not overtake. */
  queue_after_task_id?: string;
  task_id: string;
  status: string;
  created_at: string;
  message_id?: string;
  message_kind?: ChatMessageKind;
  content?: string;
  /** The message this follow-up replies to. */
  quoted_message?: ChatQuotedMessage;
  /** Set when a chat wakeup started this turn; `content` is then empty. */
  wakeup_id?: string;
}

export interface PrioritizeQueuedChatTaskResponse {
  task_id: string;
  /** Server-authoritative task to stop after the selected task is prioritized. */
  active_task_id?: string;
}

export interface ReorderQueuedChatTasksResponse {
  queued_tasks: ChatQueuedTask[];
}

export interface ChatPendingTask {
  task_id?: string;
  status?: string;
  created_at?: string;
  /**
   * Why a `waiting_local_directory` task is parked: the directory it needs and,
   * when known, the short id of the task holding it. Set only while that status
   * is current — see promotePendingChatTask, which clears it on every other
   * transition so a stale hold can never be read as a live one. Absent on
   * servers predating the field, which renders as the bare waiting label.
   */
  wait_reason?: string;
  /** Explicit capability gate; absent on servers predating follow-up queues. */
  supports_queue?: boolean;
  /** This caller can add text to the exact running turn; absent on older servers. */
  can_supplement?: boolean;
  /**
   * Ordered follow-ups behind the root task. The root may itself still have
   * database status `queued` before claim, but is never duplicated here.
   */
  queued_tasks?: ChatQueuedTask[];
}

export type ChatWakeupKind = "condition" | "at" | "check";

/**
 * A member's change to an active wakeup's timing (PATCH …/wakeups/{id}). A
 * reminder takes `at`; a check `interval_seconds` and/or `expires_at`; a
 * condition `expires_at`. What is left out keeps its current value.
 */
export interface ChatWakeupTiming {
  at?: string;
  interval_seconds?: number;
  expires_at?: string;
}

export type ChatWakeupStatus =
  | "active"
  | "fired"
  | "expired"
  | "cancelled"
  | "failed";

export interface ChatWakeupIssueProgress {
  issue_id: string;
  identifier: string;
  title: string;
  status: string;
  satisfied: boolean;
  blocked?: boolean;
}

export interface ChatWakeupProgress {
  ready: number;
  total: number;
  items: ChatWakeupIssueProgress[];
}

/**
 * A promise an agent made in a chat to come back and report: when a condition
 * holds ("condition"), at a time ("at"), or on periodic checks ("check"). Every
 * wakeup ends; `expires_at` is its deadline, and the agent comes back once more
 * when the deadline passes first.
 */
export interface ChatWakeup {
  id: string;
  chat_session_id: string;
  /** Only on the cross-conversation list. */
  chat_session_title?: string;
  project_id?: string | null;
  project_title?: string;
  is_project_main?: boolean;
  agent_id: string;
  title: string;
  instruction: string;
  kind: ChatWakeupKind;
  condition?: Record<string, unknown> | null;
  progress?: ChatWakeupProgress | null;
  interval_seconds: number | null;
  fire_at: string | null;
  next_eval_at: string;
  expires_at: string;
  status: ChatWakeupStatus;
  end_reason: string | null;
  ended_at: string | null;
  check_count: number;
  last_check_note: string | null;
  last_checked_at: string | null;
  last_task_id: string | null;
  last_task_status?: string;
  last_fired_at: string | null;
  last_error: string | null;
  source_message_id: string | null;
  /** The turn that created it; its reply shows the wakeup card. */
  source_task_id: string | null;
  /** The topic its report turn belongs to; null for the general stream. */
  topic_id?: string | null;
  created_at: string;
  updated_at: string;
}
