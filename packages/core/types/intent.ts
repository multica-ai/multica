/**
 * Intents: the outcome a body of work serves. Every issue hangs under at
 * most one intent (sub-issues inherit their parent's), and the war table
 * shows where each intent stands at a glance.
 */

export type IntentStatus = "on_track" | "at_risk" | "stuck" | "met" | "paused";

export const INTENT_STATUSES: readonly IntentStatus[] = [
  "on_track",
  "at_risk",
  "stuck",
  "met",
  "paused",
];

export interface Intent {
  id: string;
  workspace_id: string;
  /** The outcome, stated as what is true when it is met. */
  title: string;
  /** How we'll know it's met. May be empty. */
  measure: string;
  /** Unknown server values are kept as-is; render them with a neutral chip. */
  status: IntentStatus | (string & {});
  status_changed_at: string;
  /** A member's user id. */
  owner_id: string | null;
  /** `YYYY-MM-DD`. */
  target_date: string | null;
  parent_intent_id: string | null;
  position: number;
  created_by_type: string;
  created_by_id: string;
  created_at: string;
  updated_at: string;
}

export interface ListIntentsResponse {
  intents: Intent[];
  total: number;
}

export interface CreateIntentRequest {
  title: string;
  measure?: string;
  status?: IntentStatus;
  owner_id?: string | null;
  target_date?: string | null;
  parent_intent_id?: string | null;
}

export type UpdateIntentRequest = Partial<CreateIntentRequest>;

/** The board's issue buckets, in the order the server counts them. */
export type IntentBucket = "todo" | "in_progress" | "in_review" | "blocked" | "done";

export interface IntentCounts {
  todo: number;
  in_progress: number;
  in_review: number;
  blocked: number;
  done_7d: number;
  open: number;
}

export interface IntentActiveRun {
  task_id: string;
  agent_id: string;
  issue_id: string;
  issue_identifier: string;
  issue_title: string;
  status: string;
  started_at: string | null;
  last_progress_at: string | null;
  stalled: boolean;
}

export type IntentMovementKind =
  | "handback"
  | "landed"
  | "pr_opened"
  | "pr_merged"
  | "done"
  | "in_review";

export interface IntentMovement {
  kind: IntentMovementKind | (string & {});
  at: string;
  issue_id: string;
  issue_identifier: string;
  issue_title: string;
  actor_type: string | null;
  actor_id: string | null;
  summary: string;
}

export type IntentWaitingKind = "review" | "decision" | "action" | "blocked";

export interface IntentWaitingItem {
  issue_id: string;
  issue_identifier: string;
  issue_title: string;
  kind: IntentWaitingKind | (string & {});
  assignee_type: string | null;
  assignee_id: string | null;
  since: string;
  for_viewer: boolean;
}

export interface IntentStuckSignals {
  blocked: number;
  stalled_runs: number;
  stale_reviews: number;
}

export interface IntentCard {
  /** `null` for the bucket of open issues with no intent. */
  intent: Intent | null;
  counts: IntentCounts;
  active_runs: IntentActiveRun[];
  last_movement: IntentMovement | null;
  waiting: IntentWaitingItem[];
  stuck: IntentStuckSignals;
  tokens_7d: number | null;
  children: string[];
}

export interface IntentWarTable {
  generated_at: string;
  viewer_id: string;
  intents: IntentCard[];
  unassigned: IntentCard;
}

export interface IntentDetailIssue {
  id: string;
  identifier: string;
  title: string;
  status: string;
  status_category: string;
  bucket: IntentBucket | (string & {});
  assignee_type: string | null;
  assignee_id: string | null;
  priority: string;
  updated_at: string;
  parent_issue_id: string | null;
  explicit: boolean;
}

export interface IntentTimelineEntry {
  kind: string;
  at: string;
  issue_id: string | null;
  issue_identifier: string | null;
  issue_title: string | null;
  actor_type: string | null;
  actor_id: string | null;
  summary: string;
  from_status: string | null;
  to_status: string | null;
}

export interface IntentDecision {
  issue_id: string;
  issue_identifier: string;
  issue_title: string;
  comment_id: string;
  at: string;
  author_type: string | null;
  author_id: string | null;
  excerpt: string;
  open: boolean;
}

export interface IntentDetail {
  intent: Intent | null;
  card: IntentCard;
  issues: IntentDetailIssue[];
  timeline: IntentTimelineEntry[];
  decisions: IntentDecision[];
}

export interface IssueIntentAssignment {
  intent_id: string | null;
  explicit: boolean;
  inherited_from_issue_id: string | null;
}
