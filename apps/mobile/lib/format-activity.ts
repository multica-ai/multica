/**
 * Activity-row text formatter. Subset of the web `formatActivity` in
 * packages/views/issues/components/issue-detail.tsx:95 — same actions,
 * Copy is localized through the shared mobile i18n instance.
 *
 * Unknown actions fall through to the raw string in `entry.action`. NEVER
 * throw and NEVER drop the row (server may add new action enum values; older
 * mobile clients in the wild must render them as a generic fallback, not
 * crash).
 */
import { SQUAD_HANDOFF_ROUND_LIMIT, type IssuePriority, type TimelineEntry } from "@multica/core/types";
import { formatDateOnly } from "@multica/core/issues/date";
import { i18n } from "@/lib/i18n/singleton";
import { STATUS_LABEL, isBuiltInIssueStatus } from "@/lib/issue-status";

const PRIORITY_LABEL: Record<IssuePriority, string> = {
  urgent: "issues:priority.urgent",
  high: "issues:priority.high",
  medium: "issues:priority.medium",
  low: "issues:priority.low",
  none: "issues:priority.none",
};

/**
 * Names a status KEY out of a timeline entry. `resolveLabel` comes from the
 * workspace catalog and is what names a CUSTOM status; without it (or for a key
 * the catalog never heard of) a built-in still gets its own copy and anything
 * else falls back to the raw key rather than rendering blank. Mirrors web's
 * `statusLabel` in packages/views/issues/components/issue-detail.tsx.
 * (MUL-6243)
 */
function statusName(
  s: string | undefined,
  resolveLabel?: (statusKey: string) => string,
): string {
  if (!s) return "?";
  if (resolveLabel) return resolveLabel(s);
  if (isBuiltInIssueStatus(s)) return i18n.t(STATUS_LABEL[s]);
  return s;
}

function priorityName(p: string | undefined): string {
  if (p && p in PRIORITY_LABEL) return i18n.t(PRIORITY_LABEL[p as IssuePriority]);
  return p ?? "?";
}

// start_date / due_date are calendar days — format timezone-safely (no offset
// day shift). Mirrors web's formatActivity in issue-detail.tsx.
function shortDate(date: string | undefined): string {
  if (!date) return "?";
  return formatDateOnly(
    date,
    { month: "short", day: "numeric" },
    i18n.resolvedLanguage ?? i18n.language,
  );
}

export function formatActivity(
  entry: TimelineEntry,
  resolveActorName: (
    type: string | null | undefined,
    id: string | null | undefined,
  ) => string,
  resolveStatusLabel?: (statusKey: string) => string,
): string {
  const details = (entry.details ?? {}) as Record<string, string>;
  const t = i18n.t.bind(i18n);
  switch (entry.action) {
    case "created":
      return t("issues:activity.created");
    case "status_changed":
      return t("issues:activity.status_changed", {
        from: statusName(details.from, resolveStatusLabel),
        to: statusName(details.to, resolveStatusLabel),
      });
    case "priority_changed":
      return t("issues:activity.priority_changed", {
        from: priorityName(details.from),
        to: priorityName(details.to),
      });
    case "assignee_changed": {
      const isSelf =
        details.to_type === entry.actor_type &&
        details.to_id === entry.actor_id;
      if (isSelf) return t("issues:activity.self_assigned");
      if (details.from_id && !details.to_id) {
        return t("issues:activity.removed_assignee");
      }
      const toName =
        details.to_id && details.to_type
          ? resolveActorName(details.to_type, details.to_id)
          : null;
      if (toName) return t("issues:activity.assigned_to", { name: toName });
      return t("issues:activity.assignee_changed");
    }
    case "start_date_changed": {
      if (!details.to) return t("issues:activity.start_date_removed");
      return t("issues:activity.start_date_set", { date: shortDate(details.to) });
    }
    case "due_date_changed": {
      if (!details.to) return t("issues:activity.due_date_removed");
      return t("issues:activity.due_date_set", { date: shortDate(details.to) });
    }
    case "title_changed":
      return t("issues:activity.title_changed", {
        from: details.from ?? "?",
        to: details.to ?? "?",
      });
    case "description_updated":
      return t("issues:activity.description_updated");
    case "project_changed": {
      if (details.to_name) return t("issues:activity.project_moved", { name: details.to_name });
      if (details.from_name && !details.to_id) return t("issues:activity.project_removed_from", { name: details.from_name });
      if (!details.to_id && !details.to_name && !details.from_id && !details.from_name) {
        return t("issues:activity.project_changed");
      }
      if (!details.to_id) return t("issues:activity.project_removed");
      return t("issues:activity.project_changed");
    }
    case "label_added":
      return details.label_name
        ? t("issues:activity.label_added", { name: details.label_name })
        : t("issues:activity.label_added_generic");
    case "label_removed":
      return details.label_name
        ? t("issues:activity.label_removed", { name: details.label_name })
        : t("issues:activity.label_removed_generic");
    case "parent_changed":
      if (details.to_identifier) return t("issues:activity.parent_set", { identifier: details.to_identifier });
      if (details.from_identifier && !details.to_id) {
        return t("issues:activity.parent_removed_from", { identifier: details.from_identifier });
      }
      if (!details.to_id && !details.from_id) return t("issues:activity.parent_changed");
      if (!details.to_id) return t("issues:activity.parent_removed");
      return t("issues:activity.parent_changed");
    case "stage_changed":
      return details.to
        ? t("issues:activity.stage_set", { stage: details.to })
        : t("issues:activity.stage_removed");
    case "blocker_added":
      return details.blocker_identifier
        ? t("issues:activity.blocker_added", { identifier: details.blocker_identifier })
        : t("issues:activity.blocker_added_hidden");
    case "blocker_removed":
      return details.blocker_identifier
        ? t("issues:activity.blocker_removed", { identifier: details.blocker_identifier })
        : t("issues:activity.blocker_removed_hidden");
    case "pr_linked":
      return t("issues:activity.pr_linked", { pr: details.pr_number ? `#${details.pr_number}` : "?" });
    case "pr_unlinked":
      return t("issues:activity.pr_unlinked", { pr: details.pr_number ? `#${details.pr_number}` : "?" });
    case "property_changed": {
      const name = details.property_name || "?";
      if (details.op === "cleared") return t("issues:activity.property_cleared", { name });
      let val = details.value ?? "";
      if (details.property_type === "checkbox") {
        val = val === "true"
          ? t("issues:activity.property_value_checked")
          : t("issues:activity.property_value_unchecked");
      }
      return val
        ? t("issues:activity.property_set", { name, value: val })
        : t("issues:activity.property_updated", { name });
    }
    case "task_cancelled": {
      const agentName = details.agent_id ? resolveActorName("agent", details.agent_id) : null;
      return agentName
        ? t("issues:activity.task_cancelled_agent", { name: agentName })
        : t("issues:activity.task_cancelled");
    }
    case "task_rerun": {
      const agentName = details.agent_id ? resolveActorName("agent", details.agent_id) : null;
      return agentName
        ? t("issues:activity.task_rerun_agent", { name: agentName })
        : t("issues:activity.task_rerun");
    }
    case "task_reassigned":
      return t("issues:activity.task_reassigned", {
        from: details.from_agent_id ? resolveActorName("agent", details.from_agent_id) : "?",
        to: details.to_agent_id ? resolveActorName("agent", details.to_agent_id) : "?",
      });
    // Duplicate marks (MUL-7349); copy mirrors packages/views/locales/en.
    case "duplicate_marked":
      return t("issues:activity.duplicate_marked", {
        identifier: details.original_identifier ?? "?",
      });
    case "duplicate_unmarked": {
      const identifier = details.original_identifier ?? "?";
      if (details.reason === "original_deleted") {
        return t("issues:activity.duplicate_unmarked_original_deleted", {
          identifier,
        });
      }
      if (details.to) {
        return t("issues:activity.duplicate_unmarked_to", {
          identifier,
          status: statusName(details.to, resolveStatusLabel),
        });
      }
      return t("issues:activity.duplicate_unmarked", { identifier });
    }
    case "duplicate_added":
      return t("issues:activity.duplicate_added", {
        identifier: details.duplicate_identifier ?? "?",
      });
    case "duplicate_removed":
      return t("issues:activity.duplicate_removed", {
        identifier: details.duplicate_identifier ?? "?",
      });
    case "task_completed": {
      const n = entry.coalesced_count ?? 1;
      return t("issues:activity.tasks_completed", { count: n });
    }
    case "task_failed": {
      const n = entry.coalesced_count ?? 1;
      return t("issues:activity.tasks_failed", { count: n });
    }
    case "squad_leader_evaluated": {
      // Copy mirrors packages/views/locales/en/issues.json
      // (squad_leader_action / squad_leader_no_action / squad_leader_failed,
      // each with an optional `_reason` variant).
      const reason = details.reason?.trim();
      switch (details.outcome) {
        case "action":
          return reason
            ? t("issues:activity.squad_action_with_reason", { reason })
            : t("issues:activity.squad_action");
        case "no_action":
          return reason
            ? t("issues:activity.squad_no_action_with_reason", { reason })
            : t("issues:activity.squad_no_action");
        case "failed":
          return reason
            ? t("issues:activity.squad_failed_with_reason", { reason })
            : t("issues:activity.squad_failed");
        default:
        return t("issues:activity.squad_evaluated");
      }
    }
    case "squad_handoff": {
      // Mirrors web's formatActivity + squadHandoffNote in
      // packages/views/issues/components/activity-text.ts.
      const name =
        details.to_id && details.to_type
          ? resolveActorName(details.to_type, details.to_id)
          : "?";
      const text =
        details.kind === "human"
          ? t("issues:activity.squad_handoff_human", { name })
          : details.kind === "leader"
            ? t("issues:activity.squad_handoff_leader", { name })
            : t("issues:activity.squad_handoff_to", { name });
      const note = squadHandoffNote(details);
      return note ? `${text} · ${note}` : text;
    }
    case "wakeup_created":
    case "wakeup_enabled":
    case "wakeup_disabled":
    case "wakeup_deleted": {
      const preview = wakeupPreviewOf(entry);
      const condition = preview
        ? formatWakeupTrigger(preview, resolveActorName, resolveStatusLabel)
        : "";
      const agent = preview?.agent_id
        ? resolveActorName("agent", preview.agent_id)
        : "";
      const scheduled = Boolean(
        preview && !preview.condition && preview.kind && preview.kind !== "event",
      );
      const key = scheduled ? `${entry.action}_scheduled` : entry.action;
      return t(`issues:activity.${key}`, { condition, agent });
    }
    case "wakeup_triggered": {
      const raw = (entry.details ?? {}) as WakeupActivityDetails;
      if (raw.rule === "child_done" || raw.rule === "blockers_done") {
        const happened =
          raw.rule === "blockers_done" ? t("issues:activity.wakeup_blockers_done") : subIssuesText(raw);
        const name =
          raw.target_type && raw.target_id
            ? resolveActorName(raw.target_type, raw.target_id)
            : t("issues:activity.wakeup_assignee");
        const outcome = raw.outcome ?? (raw.target_type ? "woke" : "none");
        switch (outcome) {
          case "woke":
            return `${happened}${String(t("issues:activity.wakeup_child_done_woke", { name }))}`;
          case "notified":
            return raw.reason === "invocation_not_allowed"
              ? `${happened}${String(t("issues:activity.wakeup_child_done_notified_instead", { name }))}`
              : `${happened}${String(t("issues:activity.wakeup_child_done_notified", { name }))}`;
          case "merged":
            return `${happened}${String(t("issues:activity.wakeup_child_done_merged", { name }))}`;
          case "acknowledged":
            return `${happened}${String(t("issues:activity.wakeup_child_done_acknowledged", { name }))}`;
          default:
            return raw.reason === "project_access_blocked"
              ? `${happened}${String(t("issues:activity.wakeup_child_done_blocked", { name }))}`
              : String(happened);
        }
      }
      const preview = wakeupPreviewOf(entry);
      const condition = preview
        ? formatWakeupTrigger(preview, resolveActorName, resolveStatusLabel)
        : "";
      const agent = preview?.agent_id
        ? resolveActorName("agent", preview.agent_id)
        : raw.target_id && raw.target_type
          ? resolveActorName(raw.target_type, raw.target_id)
          : "";
      if (
        raw.events?.length === 1 &&
        raw.events[0] === "wakeup.manual" &&
        raw.actor_id
      ) {
        return t("issues:activity.wakeup_triggered_manual", {
          name: resolveActorName(raw.actor_type || "member", raw.actor_id),
          agent,
        });
      }
      if (raw.outcome === "merged") {
        return t("issues:activity.wakeup_triggered_merged", { condition, agent });
      }
      if (raw.outcome === "acknowledged") {
        return t("issues:activity.wakeup_triggered_acknowledged", {
          condition,
          agent,
        });
      }
      return t("issues:activity.wakeup_triggered", { condition, agent });
    }
    case "wakeup_timed_out": {
      const raw = (entry.details ?? {}) as WakeupActivityDetails;
      const preview = wakeupPreviewOf(entry);
      const condition = preview
        ? formatWakeupTrigger(preview, resolveActorName, resolveStatusLabel)
        : "";
      const agent = preview?.agent_id
        ? resolveActorName("agent", preview.agent_id)
        : "";
      return raw.woke
        ? t("issues:activity.wakeup_timed_out_wake", { condition, agent })
        : t("issues:activity.wakeup_timed_out_end", { condition });
    }
    case "wakeup_paused": {
      const preview = wakeupPreviewOf(entry);
      const condition = preview
        ? formatWakeupTrigger(preview, resolveActorName, resolveStatusLabel)
        : "";
      return t("issues:activity.wakeup_paused", { condition });
    }
    case "wakeup_instruction_updated":
      return t("issues:activity.wakeup_instruction_updated");
    case "wakeup_checkin": {
      const n = entry.coalesced_count ?? 1;
      const note = details.note ?? "";
      return n > 1
        ? t("issues:activity.wakeup_checkin_coalesced", { count: n, note })
        : t("issues:activity.wakeup_checkin", { note });
    }
    default:
      return entry.action ?? "";
  }
}

interface StoredWakeupPreview {
  id?: string;
  kind?: string;
  mode?: string;
  event_types?: string[];
  agent_id?: string;
  filter_actor_type?: string;
  filter_actor_id?: string;
  filter_agent_id?: string;
  interval_seconds?: number;
  cron_expression?: string;
  created_by?: string;
  created_by_agent_id?: string;
  condition?: {
    type?: string;
    field?: string;
    value?: unknown;
    assignee_type?: string;
    assignee_id?: string;
    identifier?: string;
  };
}

interface WakeupActivityDetails {
  wakeup?: StoredWakeupPreview;
  rule?: string;
  /** Set when a finished round of deliveries caused the wake. */
  timing?: string;
  undelivered?: number;
  stage?: number;
  total?: number;
  target_type?: string;
  target_id?: string;
  outcome?: string;
  events?: string[];
  actor_type?: string;
  actor_id?: string;
  triggered_by_type?: string;
  triggered_by_id?: string;
  woke?: boolean;
  reason?: string;
}

const WAKEUP_EVENT_KEY: Record<string, string> = {
  "issue.status_changed": "issues:activity.wakeup_cond_status_changed",
  "comment.created": "issues:activity.wakeup_cond_comment_created",
  "comment.updated": "issues:activity.wakeup_cond_comment_updated",
  "comment.deleted": "issues:activity.wakeup_cond_comment_deleted",
  "comment.resolved": "issues:activity.wakeup_cond_comment_resolved",
  "comment.unresolved": "issues:activity.wakeup_cond_comment_unresolved",
  "issue.updated": "issues:activity.wakeup_cond_issue_updated",
  "issue.assignee_changed": "issues:activity.wakeup_cond_assignee_changed",
  "issue.parent_changed": "issues:activity.wakeup_cond_parent_changed",
  "issue.project_changed": "issues:activity.wakeup_cond_project_changed",
  "issue.labels_changed": "issues:activity.wakeup_cond_labels_changed",
  "issue.properties_changed": "issues:activity.wakeup_cond_properties_changed",
  "issue.metadata_changed": "issues:activity.wakeup_cond_metadata_changed",
  "reaction.added": "issues:activity.wakeup_cond_reaction_added",
  "reaction.removed": "issues:activity.wakeup_cond_reaction_removed",
  "attachment.attached": "issues:activity.wakeup_cond_attachment_attached",
  "attachment.detached": "issues:activity.wakeup_cond_attachment_detached",
  "task.completed": "issues:activity.wakeup_cond_run_completed",
  "task.failed": "issues:activity.wakeup_cond_run_failed",
  "task.cancelled": "issues:activity.wakeup_cond_run_cancelled",
};

export const MOBILE_WAKEUP_ACTIVITY_ACTIONS = new Set([
  "wakeup_created",
  "wakeup_enabled",
  "wakeup_disabled",
  "wakeup_deleted",
  "wakeup_triggered",
  "wakeup_timed_out",
  "wakeup_paused",
  "wakeup_checkin",
  "wakeup_instruction_updated",
]);

/** What the sub-issues did that made the platform's rule fire. */
function subIssuesText(details: WakeupActivityDetails): string {
  const t = i18n.t.bind(i18n);
  const { stage, undelivered } = details;
  const count = details.total ?? 1;
  if (details.timing === "delivered") {
    if (undelivered) {
      return count === 1
        ? t("issues:activity.wakeup_child_done_stopped_single")
        : t("issues:activity.wakeup_child_done_stopped", { count, undelivered });
    }
    return count === 1
      ? t("issues:activity.wakeup_child_done_delivered_single")
      : t("issues:activity.wakeup_child_done_delivered", { count });
  }
  if (stage) {
    return count === 1
      ? t("issues:activity.wakeup_child_done_stage_single", { stage })
      : t("issues:activity.wakeup_child_done_stage", { stage, count });
  }
  return count === 1
    ? t("issues:activity.wakeup_child_done_all_single")
    : t("issues:activity.wakeup_child_done_all", { count });
}

function wakeupPreviewOf(entry: TimelineEntry): StoredWakeupPreview | null {
  const raw = (entry.details ?? {}) as WakeupActivityDetails;
  if (!raw.wakeup || typeof raw.wakeup !== "object") return null;
  return raw.wakeup;
}

function formatWakeupTrigger(
  preview: StoredWakeupPreview,
  resolveActorName: (
    type: string | null | undefined,
    id: string | null | undefined,
  ) => string,
  resolveStatusLabel?: (statusKey: string) => string,
): string {
  const t = i18n.t.bind(i18n);
  if (preview.condition && typeof preview.condition === "object") {
    const c = preview.condition;
    if (c.type === "issue_field") {
      if (c.field === "status" && typeof c.value === "string") {
        return t("issues:activity.wakeup_cond_status_value", {
          status: statusName(c.value, resolveStatusLabel),
        });
      }
      if (c.field === "assignee" && c.assignee_id) {
        return t("issues:activity.wakeup_cond_assignee_value", {
          name: resolveActorName(c.assignee_type, c.assignee_id),
        });
      }
      if (c.field === "label") return t("issues:activity.wakeup_cond_label_value");
      if (c.field === "property") return t("issues:activity.wakeup_cond_property_value");
    }
    if (c.type === "children_done") {
      return t("issues:activity.wakeup_cond_children_done");
    }
    if (c.type === "blockers_done") {
      return t("issues:activity.wakeup_cond_blockers_done");
    }
    if (c.type === "pull_request") return t("issues:activity.wakeup_cond_pr");
    if (c.type === "other_issue") {
      return t("issues:activity.wakeup_cond_other_issue", {
        issue: c.identifier || "issue",
      });
    }
  }
  if (preview.kind === "every") {
    const seconds = preview.interval_seconds ?? 0;
    if (seconds === 3600) return t("issues:activity.wakeup_cond_hourly");
    if (seconds > 0 && seconds % 3600 === 0) {
      return t("issues:activity.wakeup_cond_every_hours", { hours: seconds / 3600 });
    }
    if (seconds > 0 && seconds % 60 === 0) {
      return t("issues:activity.wakeup_cond_every_minutes", { minutes: seconds / 60 });
    }
    if (seconds > 0) {
      return t("issues:activity.wakeup_cond_every_seconds", { seconds });
    }
    return t("issues:activity.wakeup_cond_scheduled");
  }
  if (preview.kind === "cron") {
    return preview.cron_expression || t("issues:activity.wakeup_cond_scheduled");
  }
  if (preview.kind === "at") {
    return t("issues:activity.wakeup_cond_scheduled");
  }
  const events = Array.isArray(preview.event_types) ? preview.event_types : [];
  if (events.length > 0) {
    const firstEvent = events[0]!;
    const key =
      WAKEUP_EVENT_KEY[firstEvent] ??
      (firstEvent.startsWith("task.") ? "issues:activity.wakeup_cond_run_event" : undefined);
    let label: string = key ? String(t(key)) : firstEvent;
    const actorId = preview.filter_actor_id || preview.filter_agent_id;
    const actorType = preview.filter_actor_type || (preview.filter_agent_id ? "agent" : undefined);
    if (actorId && actorType && !firstEvent.startsWith("task.")) {
      label = String(t("issues:activity.wakeup_cond_by_actor", {
        condition: label,
        name: resolveActorName(actorType, actorId),
      }));
    }
    if (events.length > 1) {
      return t("issues:activity.wakeup_cond_multi", {
        first: label,
        count: events.length - 1,
      });
    }
    return label;
  }
  return t("issues:activity.wakeup_cond_scheduled");
}

/**
 * Right-side rule/source chip for wakeup activity rows, mirroring web's
 * `wakeupActivityChip` in packages/views/issues/components/wakeup-activity.tsx.
 */
export function formatWakeupActivityChip(
  entry: TimelineEntry,
  resolveActorName: (
    type: string | null | undefined,
    id: string | null | undefined,
  ) => string,
  resolveStatusLabel?: (statusKey: string) => string,
): string | null {
  if (!MOBILE_WAKEUP_ACTIVITY_ACTIONS.has(entry.action ?? "")) return null;
  const raw = (entry.details ?? {}) as WakeupActivityDetails;
  const t = i18n.t.bind(i18n);
  if (raw.rule === "child_done" || raw.rule === "blockers_done") {
    return t("issues:activity.wakeup_chip_system");
  }
  if (
    entry.action === "wakeup_created" ||
    entry.action === "wakeup_enabled" ||
    entry.action === "wakeup_disabled" ||
    entry.action === "wakeup_deleted" ||
    !raw.wakeup
  ) {
    return null;
  }
  if (entry.action === "wakeup_checkin") {
    const condition = formatWakeupTrigger(
      raw.wakeup,
      resolveActorName,
      resolveStatusLabel,
    );
    if (raw.triggered_by_id) {
      const name = resolveActorName(
        raw.triggered_by_type || "member",
        raw.triggered_by_id,
      );
      return t("issues:activity.wakeup_chip_manual", { name, condition });
    }
    return condition;
  }
  const creator = raw.wakeup.created_by_agent_id
    ? resolveActorName("agent", raw.wakeup.created_by_agent_id)
    : raw.wakeup.created_by
      ? resolveActorName("member", raw.wakeup.created_by)
      : null;
  return creator ? t("issues:activity.wakeup_chip_created_by", { name: creator }) : null;
}

const SQUAD_HANDOFF_REASON: Record<string, string> = {
  round_limit: "issues:activity.squad_handoff_reason_round_limit",
  daily_limit: "issues:activity.squad_handoff_reason_daily_limit",
  run_failed: "issues:activity.squad_handoff_reason_run_failed",
};

function squadHandoffNote(details: Record<string, string>): string | null {
  if (details.kind === "leader") {
    const key = details.reason ? SQUAD_HANDOFF_REASON[details.reason] : undefined;
    return key ? i18n.t(key, { limit: SQUAD_HANDOFF_ROUND_LIMIT }) : null;
  }
  const round = Number(details.round);
  return round >= 2 ? i18n.t("issues:activity.squad_handoff_round", { round }) : null;
}
