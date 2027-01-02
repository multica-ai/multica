import type { CheckinQuietHours } from "./project";

export type AutopilotStatus = "active" | "paused" | "archived";

export type AutopilotExecutionMode = "create_issue" | "run_only";

// `assignee_type` selects which polymorphic actor backs the autopilot:
// "agent" → assignee_id references agent(id); "squad" → assignee_id references
// squad(id) and dispatch resolves to squad.leader_id at run time (MUL-2429,
// Path A). Older servers omit this field — callers should default to "agent".
export type AutopilotAssigneeType = "agent" | "squad";

export type AutopilotTriggerKind = "schedule" | "webhook" | "api";

// `skipped` is emitted by the backend pre-flight admission check
// (assignee runtime offline at dispatch time, MUL-1899). The frontend MUST
// handle it explicitly — falling through to a generic case used to show
// the run as still-pending which masked the no-op.
export type AutopilotRunStatus =
  | "issue_created"
  | "running"
  | "completed"
  | "failed"
  | "skipped";

export type AutopilotRunSource = "schedule" | "manual" | "webhook" | "api";

/** One enabled schedule of a listed autopilot. */
export interface AutopilotSchedule {
  cron_expression: string;
  timezone: string;
}

export interface Autopilot {
  id: string;
  workspace_id: string;
  title: string;
  description: string | null;
  project_id?: string | null;
  assignee_type: AutopilotAssigneeType;
  assignee_id: string;
  status: AutopilotStatus;
  // Additive machine-readable explanation for a system pause. Null for manual
  // pauses and older servers.
  pause_reason?: string | null;
  execution_mode: AutopilotExecutionMode;
  quiet_hours?: CheckinQuietHours | null;
  issue_title_template: string | null;
  created_by_type: string;
  created_by_id: string;
  last_run_at: string | null;
  created_at: string;
  updated_at: string;
  // List-endpoint-only derived fields; absent on detail/create/update
  // responses and on older servers. Enabled triggers only. `trigger_kinds`
  // and `last_run_status` are server-driven strings — render unknown values
  // through a generic fallback, never an exhaustive switch.
  trigger_kinds?: string[];
  next_run_at?: string | null;
  last_run_status?: string | null;
  /** Soonest next run first. A paused autopilot keeps its schedules. */
  schedules?: AutopilotSchedule[];
  // List endpoint returns []; only the detail endpoint populates this.
  // Treat undefined as empty on older servers.
  subscribers?: AutopilotSubscriber[];
  // Whether the requesting user may edit / delete / trigger / manage this
  // autopilot (creator, workspace owner/admin, or a granted collaborator).
  // Present on list and detail responses; absent on older servers — treat
  // undefined as "unknown" rather than "denied" (the server is the gate).
  can_write?: boolean;
  // Whether the requesting user may manage the collaborator (access) list —
  // narrower than can_write: held only by the creator and workspace
  // owners/admins, NOT by granted collaborators. Detail-endpoint-only; absent
  // on older servers (fall back to can_write).
  can_manage_access?: boolean;
}

export type WebhookPayloadConditionValue = string | number | boolean;

// A payload condition tests one field of the webhook body. `path` walks
// objects with dots; numeric segments index arrays and `*` matches any
// element. A missing path never matches.
export interface WebhookPayloadCondition {
  path: string;
  op: "equals" | "not_equals" | "contains" | "in" | "exists";
  value?: WebhookPayloadConditionValue;
  values?: WebhookPayloadConditionValue[];
  ignore_case?: boolean;
}

export interface WebhookEventFilter {
  event: string;
  actions?: string[];
  // Every condition must hold for the filter to match.
  conditions?: WebhookPayloadCondition[];
}

export interface AutopilotSubscriber {
  user_type: "member";
  user_id: string;
  created_at: string;
}

// A workspace member explicitly granted write access to an autopilot, on top
// of the implicit "creator ∪ owner/admin" set. Members-only for now.
export interface AutopilotCollaborator {
  user_type: "member";
  user_id: string;
  granted_by: string;
  created_at: string;
}

export interface AutopilotCollaboratorsResponse {
  collaborators: AutopilotCollaborator[];
}

// Holiday-arrangement day filter a schedule trigger applies on top of its cron
// expression. "workday" fires only on statutory working days (Mon-Fri minus
// statutory holidays, plus adjusted working weekends); "holiday" fires only on
// designated rest days. Older servers omit the field — treat that as "none".
export type AutopilotCalendarKind = "none" | "workday" | "holiday";

export interface AutopilotTrigger {
  id: string;
  autopilot_id: string;
  kind: AutopilotTriggerKind;
  enabled: boolean;
  cron_expression: string | null;
  timezone: string | null;
  // Holiday-calendar day filter ("none" / "workday" / "holiday"). Optional so
  // older servers can be talked to gracefully.
  calendar?: AutopilotCalendarKind | null;
  exclude_holidays?: boolean;
  exclude_swap_workdays?: boolean;
  next_run_at: string | null;
  webhook_token: string | null;
  // webhook_path is computed server-side from webhook_token (always
  // "/api/webhooks/autopilots/{token}"). Optional so older servers can be
  // talked to gracefully.
  webhook_path?: string | null;
  // webhook_url is only present when MULTICA_PUBLIC_URL is configured
  // server-side. Clients fall back to composing from getBaseUrl/origin +
  // webhook_path when this is missing.
  webhook_url?: string | null;
  label: string | null;
  // event_filters is only present for webhook triggers. Null/empty means
  // "accept all events".
  event_filters?: WebhookEventFilter[] | null;
  last_fired_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface AutopilotRun {
  id: string;
  autopilot_id: string;
  trigger_id: string | null;
  source: AutopilotRunSource;
  status: AutopilotRunStatus;
  issue_id: string | null;
  task_id: string | null;
  triggered_at: string;
  completed_at: string | null;
  failure_reason: string | null;
  // Stable, localizable, enumeration-safe classification of a non-success run
  // (skipped/failed), persisted at the server-side decision source. The
  // "run now" UI localizes this instead of echoing the raw English reason.
  // Older servers omit it.
  reason_code?: string;
  trigger_payload: unknown;
  result: unknown;
  created_at: string;
}

export interface AutopilotQuotaUsage {
  action: "off" | "observe" | "enforce";
  used: number | null;
  reserved: number | null;
  total: number | null;
  limit: number | null;
  reached: boolean | null;
  period_start: string | null;
  period_end: string | null;
  reset_at: string | null;
  blocked_counts: Record<string, number> | null;
}

export interface AutopilotSubscriberInput {
  user_type: "member";
  user_id: string;
}

export interface CreateAutopilotRequest {
  title: string;
  description?: string;
  project_id?: string | null;
  // Optional on the wire — when omitted the server defaults to "agent" so
  // older clients keep working.
  assignee_type?: AutopilotAssigneeType;
  assignee_id: string;
  execution_mode: AutopilotExecutionMode;
  quiet_hours?: CheckinQuietHours | null;
  issue_title_template?: string;
  subscribers?: AutopilotSubscriberInput[];
}

export interface UpdateAutopilotRequest {
  title?: string;
  description?: string | null;
  project_id?: string | null;
  // Send `assignee_type` together with `assignee_id` whenever you change the
  // assignee — the server requires both for a type swap.
  assignee_type?: AutopilotAssigneeType;
  assignee_id?: string;
  status?: AutopilotStatus;
  execution_mode?: AutopilotExecutionMode;
  quiet_hours?: CheckinQuietHours | null;
  issue_title_template?: string | null;
  // When present, fully replaces the autopilot's subscriber template;
  // omit to leave it untouched.
  subscribers?: AutopilotSubscriberInput[];
}

export interface CreateAutopilotTriggerRequest {
  kind: AutopilotTriggerKind;
  cron_expression?: string;
  timezone?: string;
  // Holiday-calendar day filter. Only valid on schedule triggers; with a
  // non-none value the cron's day-of-week field must use the canonical form
  // ("1-5" for workday, "*" for holiday).
  calendar?: AutopilotCalendarKind;
  exclude_holidays?: boolean;
  exclude_swap_workdays?: boolean;
  label?: string;
  // event_filters is only meaningful for webhook triggers.
  event_filters?: WebhookEventFilter[];
}

export interface UpdateAutopilotTriggerRequest {
  enabled?: boolean;
  cron_expression?: string;
  timezone?: string;
  // Tri-state: omit to leave the current value untouched, "" / "none" to
  // clear, a kind to set it. Only valid on schedule triggers.
  calendar?: AutopilotCalendarKind | "";
  exclude_holidays?: boolean;
  exclude_swap_workdays?: boolean;
  label?: string;
  // event_filters is only meaningful for webhook triggers.
  event_filters?: WebhookEventFilter[] | null;
}

// One annotated run in a calendar-filtered preview. badge is the server-side
// reason this run happens (or how tentative it is): "swap" = a weekend made a
// working day by an adjusted schedule, "holiday" = a designated rest day,
// "tentative" = a workday-kind run beyond the published coverage (degrades to
// Mon-Fri). Plain in-coverage runs carry null.
export interface CronPreviewCalendarItem {
  at: string;
  badge: "swap" | "holiday" | "tentative" | null;
}

// Coverage state of the server's holiday arrangement — the four-state signal
// behind the editor's data status row. days_remaining counts calendar days to
// coverage_end; both dates are "" and days_remaining null when unavailable.
export interface CronPreviewCalendar {
  kind: string;
  status: "ok" | "expiring" | "stale" | "unavailable";
  region: string;
  coverage_start: string;
  coverage_end: string;
  days_remaining: number | null;
  items: CronPreviewCalendarItem[];
  // Arrangement-driven skips over the preview window: the workday view
  // counts skipped statutory holidays ("offday"), the holiday view counts
  // skipped adjusted working weekends ("swap_workday"). Ordinary weekends are
  // expected defaults and never counted.
  skipped: Record<string, number>;
}

export interface CronPreviewResponse {
  // Next occurrences as RFC3339 UTC timestamps, ascending. An empty array
  // means the expression never fires; `null` is the client-side sentinel for
  // "the response could not be read" (schema drift), which callers must not
  // present as "never fires".
  next_runs: string[] | null;
  // Present only when the preview request carried a non-none calendar or
  // weekly exclusions.
  calendar?: CronPreviewCalendar | null;
}

// Holiday-calendar coverage status. Four states: ok / expiring (coverage ends
// within the 30-day window) / stale (next year's arrangement not published
// yet) / unavailable. `coverage_end` is the inclusive last date the built-in
// data answers for (ISO "YYYY-MM-DD"), carried by the first three states and
// null for unavailable. Every parse failure degrades to `unavailable`.
export interface HolidayCalendarStatus {
  status: "ok" | "expiring" | "stale" | "unavailable";
  coverage_end: string | null;
}

export interface ListAutopilotsResponse {
  autopilots: Autopilot[];
  total: number;
}

export interface GetAutopilotResponse {
  autopilot: Autopilot;
  triggers: AutopilotTrigger[];
  // Members explicitly granted write access. Absent on older servers — treat
  // undefined as an empty list.
  collaborators?: AutopilotCollaborator[];
}

export interface ListAutopilotRunsResponse {
  runs: AutopilotRun[];
  total: number;
}

// Webhook delivery enum is server-canonical. The frontend MUST `default`
// any switch on it to a generic fallback. `skipped` was collapsed into `dispatched` (the run
// itself carries the skip state); a future server may add new values.
export type WebhookDeliveryStatus =
  | "queued"
  | "dispatched"
  | "rejected"
  | "ignored"
  | "failed";

export type WebhookSignatureStatus =
  | "not_required"
  | "valid"
  | "invalid"
  | "missing";

export interface WebhookPayloadConditionFailure {
  filter_index: number;
  condition_index: number;
  condition: WebhookPayloadCondition;
  actual_values: string[];
  missing: boolean;
  truncated: boolean;
}

export interface WebhookDelivery {
  id: string;
  workspace_id: string;
  autopilot_id: string;
  trigger_id: string;
  provider: string;
  event: string;
  dedupe_key: string | null;
  dedupe_source: string | null;
  signature_status: WebhookSignatureStatus;
  status: WebhookDeliveryStatus;
  attempt_count: number;
  dispatch_attempts: number;
  available_at: string;
  content_type: string | null;
  response_status: number | null;
  autopilot_run_id: string | null;
  replayed_from_delivery_id: string | null;
  error: string | null;
  reason_code: string | null;
  payload_condition_failure?: WebhookPayloadConditionFailure | null;
  replay_idempotency_key: string | null;
  received_at: string;
  last_attempt_at: string;
  created_at: string;
  // Detail-only fields. The list endpoint omits these to keep the wire
  // size bounded (raw_body alone can be up to 256 KiB per delivery).
  selected_headers?: Record<string, unknown> | null;
  raw_body?: string | null;
  response_body?: string | null;
}

export interface ListWebhookDeliveriesResponse {
  deliveries: WebhookDelivery[];
  total: number;
}
