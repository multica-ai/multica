import type { RuntimeConfigHint } from "./agent";

export type CommentType = "comment" | "status_change" | "progress_update" | "system";

// `system` is used by platform-generated rows (e.g. the parent-issue
// child-done notification, MUL-2538). System rows carry a zero UUID for
// author_id; render paths should branch on author_type rather than the UUID.
export type CommentAuthorType = "member" | "agent" | "system";

export interface Reaction {
  id: string;
  comment_id: string;
  actor_type: string;
  actor_id: string;
  emoji: string;
  created_at: string;
  comment_revision?: number;
}

/** One choice of an agent question (MUL-7067). */
export interface AgentQuestionOption {
  id: string;
  label: string;
  description?: string;
  recommended?: boolean;
}

/** One question on an agent's question card. */
export interface AgentQuestionItem {
  id: string;
  type: "single" | "multiple";
  title: string;
  description?: string;
  options: AgentQuestionOption[];
  /** Offers a written answer next to the options. */
  allow_other: boolean;
}

/**
 * The structured question an agent posted with a comment (MUL-7067). The
 * comment's `content` holds a Markdown copy for clients that do not draw the
 * card; `text` is the agent's own text shown above it.
 */
export interface AgentQuestion {
  text?: string;
  questions: AgentQuestionItem[];
}

export interface AgentQuestionAnswerItem {
  question_id: string;
  option_ids: string[];
  other?: string;
}

/** A quoted passage and the member's Markdown note on it, sent with an answer. */
export interface AgentQuestionAnnotation {
  quote: string;
  note: string;
}

/** Set on a member's answer to an agent question. */
export interface AgentQuestionAnswer {
  question_comment_id: string;
  answers: AgentQuestionAnswerItem[];
  /** The thread's quotes that were submitted with the card (MUL-12053). */
  annotations?: AgentQuestionAnnotation[];
  /** Optional card-level supplemental note submitted alongside the answers. */
  note?: string;
}

/** Agent question fields shared by comments and timeline entries. Server-set only. */
export interface AgentQuestionFields {
  question?: AgentQuestion | null;
  question_answer?: AgentQuestionAnswer | null;
  /** When the question closed: its first valid answer, or its dismissal. */
  question_answered_at?: string | null;
  question_answer_comment_id?: string | null;
  /** True when a member closed the question without answering it (MUL-11760). */
  question_dismissed?: boolean;
}

/** One built-in platform action attached to an agent reply (MUL-11939). */
export type CommentReplyAction =
  | { type: "set_status"; status: string }
  | {
      type: "mark_duplicate";
      duplicate_of_issue_id: string;
      duplicate_of_identifier?: string;
    }
  | { type: "assign"; assignee_type?: string; assignee_id?: string }
  | { type: "set_priority"; priority: import("./issue").IssuePriority }
  | { type: "resolve_thread" };

/** Built-in reply action fields shared by comments and timeline entries. Server-set only. */
export interface CommentReplyActionFields {
  reply_actions?: CommentReplyAction[] | null;
  /** Original prose before fallback action summary is appended to `content`. */
  reply_actions_text?: string | null;
}

/** Workspace-scoped runtime display snapshot for a comment's authoring task. */
export interface SourceTaskRuntime {
  runtime_id?: string;
  runtime_name?: string;
  runtime_custom_name?: string;
  runtime_provider?: string;
  runtime_mode?: "local" | "cloud" | string;
  runtime_owner_id?: string | null;
  runtime_status?: "online" | "offline" | string;
  runtime_last_seen_at?: string | null;
  effective_model?: string;
  effective_thinking_level?: string;
  runtime_config_hint?: RuntimeConfigHint | null;
}

export interface Comment extends AgentQuestionFields, CommentReplyActionFields {
  id: string;
  issue_id: string;
  author_type: CommentAuthorType;
  author_id: string;
  content: string;
  type: CommentType;
  parent_id: string | null;
  reactions: Reaction[];
  attachments: import("./attachment").Attachment[];
  created_at: string;
  updated_at: string;
  /** Monotonic server revision; absent when connected to an older backend. */
  revision?: number;
  /** Parent issue revision after this semantic comment mutation. */
  issue_revision?: number;
  resolved_at: string | null;
  resolved_by_type: CommentAuthorType | null;
  resolved_by_id: string | null;
  /** Pinned to the top of the issue (MUL-10636). Older servers omit these. */
  pinned_at?: string | null;
  pinned_by_type?: CommentAuthorType | null;
  pinned_by_id?: string | null;
  source_task_id?: string | null;
  source_task_runtime?: SourceTaskRuntime | null;
  // The quick action that produced this comment (MUL-5465). A quick action
  // posts an ORDINARY comment and marks it with this id; the collapsed card
  // keys off the id rather than a dedicated `type`, because `type` is
  // client-supplied on the generic comment endpoint and would be forgeable.
  quick_action_id?: string | null;
  /** Server-stamped external write source (e.g. "mcp") and client name snapshot (MUL-10961). */
  actor_source?: string | null;
  actor_source_label?: string | null;
  // Set only on a comment deleted while it still had replies (#8296): the
  // server keeps an empty tombstone so the replies keep their parent. Older
  // servers omit it.
  deleted_at?: string | null;
  // Per-target result of every explicit @agent / @squad mention in this comment
  // (MUL-4525 §2). Present only on create/edit responses; older servers omit it.
  trigger_outcomes?: CommentTriggerOutcome[];
  /** Every running turn this comment steered, one receipt per run. */
  supplements?: CommentSupplementReceipt[];
  /** Mirrors the first receipt; servers that predate `supplements` send only these. */
  supplement_task_id?: string;
  supplement_status?: "pending" | "delivering" | "delivered" | "failed";
  supplement_failure_reason?: string;
  supplement_delivered_at?: string;
}

export type CommentSupplementStatus = "pending" | "delivering" | "delivered" | "failed";

/** Delivery receipt of a comment that steered one agent's running turn. */
export interface CommentSupplementReceipt {
  task_id: string;
  agent_id?: string;
  status: CommentSupplementStatus;
  failure_reason?: string;
  delivered_at?: string;
}

// The domain result of one explicitly-mentioned trigger target. Success-shaped
// statuses (queued/coalesced/deferred/steered) mean the mention was handled;
// `steered` means the comment went into the target's running turn. `blocked`
// means it was refused with an enumeration-safe reason_code.
export type CommentTriggerStatus =
  | "queued"
  | "coalesced"
  | "deferred"
  | "steered"
  | "blocked";

export interface CommentTriggerOutcome {
  target_type: string; // "agent" | "squad"
  target_id: string;
  status: CommentTriggerStatus | string;
  reason_code: string;
  // Set only when the comment named no one and the agent it would have started
  // on its own refused the author. Older servers omit it and stay silent.
  source?: "issue_assignee" | "thread_parent" | string;
}

export type CommentTriggerSource =
  | "issue_assignee"
  | "mention_agent"
  | "mention_squad_leader";

export interface CommentTriggerPreviewAgent {
  id: string;
  name: string;
  avatar_url?: string;
  source: CommentTriggerSource | string;
  reason: string;
}

export interface CommentTriggerPreview {
  agents: CommentTriggerPreviewAgent[];
  // Explicit @agent / @squad mentions that will NOT trigger if posted as-is
  // (MUL-4525 §2). Additive: older servers omit it.
  blocked?: CommentTriggerOutcome[];
}
