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
import { recordedSquadHandoffRoundLimit, type IssuePriority, type TimelineEntry } from "@multica/core/types";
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

const SQUAD_HANDOFF_REASON: Record<string, string> = {
  round_limit: "issues:activity.squad_handoff_reason_round_limit",
  daily_limit: "issues:activity.squad_handoff_reason_daily_limit",
  run_failed: "issues:activity.squad_handoff_reason_run_failed",
};

function squadHandoffNote(details: Record<string, string>): string | null {
  if (details.kind === "leader") {
    const key = details.reason ? SQUAD_HANDOFF_REASON[details.reason] : undefined;
    // The round limit is configurable; the row records
    // the value it hit (older rows fall back to 3), as on web/desktop.
    return key ? i18n.t(key, { limit: recordedSquadHandoffRoundLimit(details) }) : null;
  }
  const round = Number(details.round);
  return round >= 2 ? i18n.t("issues:activity.squad_handoff_round", { round }) : null;
}
