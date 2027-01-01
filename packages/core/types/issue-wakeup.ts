export interface IssueWakeup {
  id: string;
  issue_id: string;
  agent_id: string;
  agent_name: string;
  instruction: string;
  kind: "event" | "at" | "every" | "cron";
  mode: "once" | "continuous";
  event_types: string[];
  filter_agent_id: string | null;
  filter_task_id: string | null;
  filter_actor_type?: "member" | "agent" | null;
  filter_actor_id?: string | null;
  filter_actor_name?: string | null;
  interval_seconds: number | null;
  cron_expression: string | null;
  timezone: string;
  next_fire_at: string | null;
  enabled: boolean;
  revision?: number;
  disabled_at: string | null;
  last_task_id: string | null;
  last_error: string | null;
  filter_agent_name?: string | null;
  last_task_status?: string | null;
  /** When the rule ends if nothing triggered it first. */
  expires_at?: string | null;
  /** Set for relative waits: re-enabling restarts the wait from now. */
  expiry_seconds?: number | null;
  on_timeout?: "wake" | "end" | null;
  /** The deadline, not a trigger or a person, ended the rule. */
  timed_out_at?: string | null;
  /** True when an agent run created the rule on behalf of created_by_name. */
  created_by_agent?: boolean;
  created_at?: string | null;
  created_by_name?: string | null;
  source_agent_id?: string | null;
  source_agent_name?: string | null;
  /** A fact the platform checks itself; null for event and time rules. */
  condition?: WakeupCondition | null;
  /** Repeating rules stop after this many runs. */
  max_fires?: number | null;
  fire_count?: number;
  /** Why the platform, not a person, stopped the rule. */
  paused_reason?: WakeupPausedReason | null;
  /** Why the rule was turned off; null for rules turned off before this was recorded. */
  disabled_reason?: WakeupDisabledReason | null;
  /** The person a manual turn-off ran as. */
  disabled_by?: string | null;
  disabled_by_name?: string | null;
  /** The agent run that sent the turn-off, which may be on another issue. */
  disabled_by_task_id?: string | null;
  disabled_by_agent_id?: string | null;
  disabled_by_agent_name?: string | null;
}

export type WakeupPausedReason = "max_fires" | "loop" | "rate";

/** What a client can change on `child_done`, on one issue or for the workspace. */
export interface SystemWakeupInput {
  enabled?: boolean;
  instruction?: string;
  timing?: SubIssueWakeTiming;
}

export type WakeupDisabledReason =
  | "manual"
  | "issue_closed"
  | "creator_left"
  | "platform_stopped"
  | "access_lost";

/** Structured predicates the platform evaluates (see WakeupCondition in Go). */
export type WakeupCondition =
  | { type: "issue_field"; field: "status"; value: string }
  | { type: "issue_field"; field: "assignee"; assignee_type: "member" | "agent" | "squad"; assignee_id: string }
  | { type: "issue_field"; field: "label"; label_id: string }
  | { type: "issue_field"; field: "property"; property_id: string; value: unknown }
  | { type: "children_done"; stage?: number | null; timing?: SubIssueWakeTiming }
  | { type: "pull_request"; event: "checks_finished" | "merged" | "conflicts" }
  | { type: "other_issue"; issue_id: string; state: "done" | "ended" | "in_review" | "blocked"; identifier?: string };

/** One run a rule started, for its trigger history. */
export interface WakeupRun {
  id: string;
  status: string;
  created_at: string;
  started_at: string | null;
  completed_at: string | null;
  /** Set when a scheduled check ended silently. */
  checkin_note: string;
  triggers: string[];
  commented: boolean;
}

/** A rule the platform paused on an open issue. */
export interface PausedWakeup {
  issue_id: string;
  id: string;
  agent_id: string;
  paused_reason: WakeupPausedReason;
}

/** Body accepted by POST /api/issues/:id/wakeups. */
export interface IssueWakeupInput {
  agent_id: string;
  instruction: string;
  kind: IssueWakeup["kind"];
  mode?: IssueWakeup["mode"];
  event_types?: string[];
  filter_agent_id?: string;
  filter_actor_type?: "member" | "agent";
  filter_actor_id?: string;
  at?: string;
  interval_seconds?: number;
  cron_expression?: string;
  timezone?: string;
  expires_at?: string;
  expires_in_seconds?: number;
  on_timeout?: "wake" | "end";
  condition?: WakeupCondition;
  max_fires?: number;
}

/**
 * When `child_done` wakes the parent's assignee. `closed`: a stage of its
 * sub-issues closes while a later one waits, and once more when every sub-issue
 * is closed. `delivered`: nobody is working on a sub-issue any more and at
 * least one handed something back since the last wake.
 */
export type SubIssueWakeTiming = "closed" | "delivered";

/** A sub-issue that `delivered` still waits for, and why. */
export interface SubIssueWait {
  identifier: string;
  reason: "running" | "queued" | "member" | "wakeup" | "sub_issues" | "";
}

/** A platform-defined wakeup on one issue. */
export interface SystemWakeup {
  /** Empty until the rule exists on the issue (first sub-issue change or edit). */
  id: string;
  revision: number;
  rule: "child_done";
  enabled: boolean;
  /** Set on this issue; runs get `default_instruction` when it is empty. */
  instruction: string;
  default_instruction: string;
  /** A person changed the rule on this issue; it no longer follows the default. */
  customized: boolean;
  paused_reason: WakeupPausedReason | null;
  /** Omitted by a server that only knows `closed` and rejects a timing. */
  timing?: SubIssueWakeTiming;
  /** True while a stage is open; otherwise the rule waits for every sub-issue. */
  staged: boolean;
  stage: number | null;
  total: number;
  /** Sub-issues in scope that are open or, with `delivered`, still worked on. */
  remaining: number;
  waiting: string[];
  /** With `delivered`: what each of `waiting` is doing. */
  waiting_on?: SubIssueWait[];
  /** With `delivered`: sub-issues in `total` that stopped without delivering. */
  undelivered?: number;
  /** With `delivered`: sub-issues nobody was asked to work on; not in `total`. */
  not_started?: number;
  target: { type: "agent" | "squad" | "member"; id: string; name: string } | null;
  /** Why no run would start now; a member assignee gets an inbox notification. */
  blocked: "" | "backlog" | "member_assignee" | "no_assignee";
  /** The workspace-wide setting, which applies until the issue sets its own. */
  workspace_default: boolean;
  workspace_timing?: SubIssueWakeTiming;
}

/** A platform rule's workspace default, edited in Settings. */
export interface WorkspaceSystemWakeup {
  rule: "child_done";
  enabled: boolean;
  /** Omitted by a server that only knows `closed` and rejects a timing. */
  timing?: SubIssueWakeTiming;
  /** The workspace's instruction; empty means runs get `builtin_instruction`. */
  instruction: string;
  builtin_instruction: string;
  /** Open issues whose rule a person changed; they ignore this default. */
  customized: number;
}

export type WakeupPreview = Pick<
  IssueWakeup,
  | "id"
  | "issue_id"
  | "agent_id"
  | "agent_name"
  | "kind"
  | "mode"
  | "event_types"
  | "filter_task_id"
  | "filter_agent_name"
  | "filter_actor_type"
  | "filter_actor_id"
  | "filter_actor_name"
  | "interval_seconds"
  | "cron_expression"
  | "timezone"
  | "next_fire_at"
  | "expires_at"
  | "condition"
>;
export interface IssueWakeupSummaryRow extends WakeupPreview {
  created_by_agent?: boolean;
  created_at?: string | null;
  active_count: number;
  event_count: number;
}

export type IssueWaitingSource = "self" | "child_done" | "blockers_done";

export interface IssueWaitingSummaryRow extends WakeupPreview {
  waiting_source: IssueWaitingSource;
  created_by_agent?: boolean;
  created_at?: string | null;
  /**
   * Latest known end time across ALL active continuations on this issue.
   * `null` means at least one active wait is unbounded (deadline-less agent
   * condition wakeup, child_done, or blockers_done); `undefined` means omitted
   * by an older server or partial mock.
   */
  waiting_until?: string | null;
  /** Hydrated issue metadata so Inbox Working rows render without N+1 fetches; optional for older servers. */
  issue_title?: string | null;
  issue_identifier?: string | null;
  issue_status?: import("./issue").IssueStatus | null;
}

export type WakeupScope = "active" | "all" | "paused" | "disabled" | "ended";
export type WakeupSource = "member" | "agent" | "system";
export interface WorkspaceWakeup extends Omit<IssueWakeup, "instruction"> {
  issue_title: string;
  issue_identifier: string;
  issue_closed: boolean;
  can_manage: boolean;
  active_runs: number;
  task: import("./agent").AgentTask | null;
  source: WakeupSource;
  /** Runs the rule started in the last seven days. */
  runs_7d: number;
  /** Set on a system rule row, whose id is its issue's id. */
  rule?: SystemWakeup["rule"] | null;
  system_stage?: number | null;
  system_remaining?: number | null;
  target_type?: string | null;
}
export interface WorkspaceWakeupPage {
  items: WorkspaceWakeup[];
  total: number;
  counts: Record<WakeupScope, number>;
  agents: { id: string; name: string }[];
}
export interface WorkspaceWakeupFilters {
  scope: WakeupScope;
  kind: "all" | "event" | "at" | "recurring";
  source: "" | WakeupSource;
  search: string;
  agent_id: string;
  offset: number;
  limit: number;
}
