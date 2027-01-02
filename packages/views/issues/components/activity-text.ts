import { isBuiltInIssueStatus } from "@multica/core/issue-statuses";
import { formatDateOnly } from "@multica/core/issues/date";
import { SQUAD_HANDOFF_ROUND_LIMIT, type TimelineEntry } from "@multica/core/types";
import type { useT } from "../../i18n";
import { priorityLabel } from "../utils/priority-label";

/** The activity fields the copy reads, shared by issue timelines and the project feed. */
export type ActivityTextEntry = Pick<
  TimelineEntry,
  "action" | "details" | "actor_type" | "actor_id" | "coalesced_count"
>;

export type ActivityT = ReturnType<typeof useT<"issues">>["t"];

/**
 * Labels a status key from the activity feed. `resolveLabel` is the workspace
 * catalog resolver, which names custom statuses; without it — or for a status
 * since deleted — a built-in still gets its i18n name and anything else falls
 * back to the raw key. (MUL-6243)
 */
export function statusLabel(
  status: string,
  t: ActivityT,
  resolveLabel?: (statusKey: string) => string,
): string {
  if (resolveLabel) return resolveLabel(status);
  if (isBuiltInIssueStatus(status)) {
    return t(($) => $.status[status]);
  }
  return status;
}

export interface ActivityLabelItem {
  id?: string;
  name: string;
  color?: string;
}

/** Extract label items from a single or coalesced `label_added` / `label_removed` entry. */
export function activityLabels(entry: Pick<ActivityTextEntry, "details">): ActivityLabelItem[] {
  const details = (entry.details ?? {}) as Record<string, unknown>;
  if (Array.isArray(details.labels)) {
    const items: ActivityLabelItem[] = [];
    for (const raw of details.labels) {
      if (!raw || typeof raw !== "object") continue;
      const obj = raw as Record<string, unknown>;
      if (typeof obj.name === "string" && obj.name) {
        items.push({
          id: typeof obj.id === "string" ? obj.id : undefined,
          name: obj.name,
          color: typeof obj.color === "string" ? obj.color : undefined,
        });
      }
    }
    if (items.length > 0) return items;
  }
  if (typeof details.label_name === "string" && details.label_name) {
    return [
      {
        id: typeof details.label_id === "string" ? details.label_id : undefined,
        name: details.label_name,
        color: typeof details.label_color === "string" ? details.label_color : undefined,
      },
    ];
  }
  return [];
}

/** Format a PR reference (`#123`) from `pr_linked` / `pr_unlinked` details. */
export function activityPRRef(details: Record<string, unknown>): string {
  const num = typeof details.pr_number === "string" || typeof details.pr_number === "number"
    ? String(details.pr_number).trim()
    : "";
  return num ? `#${num}` : "?";
}

export function formatActivity(
  entry: ActivityTextEntry,
  t: ActivityT,
  locale: string,
  resolveActorName?: (type: string, id: string) => string,
  resolveStatusLabel?: (statusKey: string) => string,
  requesterName?: string,
): string {
  const rawDetails = (entry.details ?? {}) as Record<string, unknown>;
  const details = rawDetails as Record<string, string>;
  switch (entry.action) {
    case "created":
      if (requesterName && entry.actor_type === "agent") {
        return t(($) => $.activity.created_on_behalf_of, { name: requesterName });
      }
      return t(($) => $.activity.created);
    case "status_changed":
      // PR auto-complete (MUL-7429) says why the status moved.
      if (details.source === "pr_automation") {
        return t(($) => $.activity.status_changed_pr, {
          from: statusLabel(details.from ?? "?", t, resolveStatusLabel),
          to: statusLabel(details.to ?? "?", t, resolveStatusLabel),
          prs: details.pull_requests ?? "",
        });
      }
      return t(($) => $.activity.status_changed, {
        from: statusLabel(details.from ?? "?", t, resolveStatusLabel),
        to: statusLabel(details.to ?? "?", t, resolveStatusLabel),
      });
    case "pr_auto_complete_changed":
      return rawDetails.disabled === true
        ? t(($) => $.activity.pr_auto_complete_disabled)
        : t(($) => $.activity.pr_auto_complete_enabled);
    case "priority_changed":
      return t(($) => $.activity.priority_changed, {
        from: priorityLabel(details.from ?? "?", t),
        to: priorityLabel(details.to ?? "?", t),
      });
    case "assignee_changed": {
      const isSelfAssign = details.to_type === entry.actor_type && details.to_id === entry.actor_id;
      if (isSelfAssign) return t(($) => $.activity.self_assigned);
      const toName = details.to_id && details.to_type && resolveActorName
        ? resolveActorName(details.to_type, details.to_id)
        : null;
      if (toName) return t(($) => $.activity.assigned_to, { name: toName });
      if (details.from_id && !details.to_id) return t(($) => $.activity.removed_assignee);
      return t(($) => $.activity.changed_assignee);
    }
    case "start_date_changed": {
      if (!details.to) return t(($) => $.activity.start_date_removed);
      const formatted = formatDateOnly(details.to, { month: "short", day: "numeric" }, locale);
      return t(($) => $.activity.start_date_set, { date: formatted });
    }
    case "due_date_changed": {
      if (!details.to) return t(($) => $.activity.due_date_removed);
      const formatted = formatDateOnly(details.to, { month: "short", day: "numeric" }, locale);
      return t(($) => $.activity.due_date_set, { date: formatted });
    }
    case "title_changed":
      return t(($) => $.activity.title_renamed, {
        from: details.from ?? "?",
        to: details.to ?? "?",
      });
    case "description_updated":
      return t(($) => $.activity.description_updated);
    case "project_changed": {
      if (details.to_name) return t(($) => $.activity.project_moved, { name: details.to_name });
      if (details.from_name && !details.to_id) return t(($) => $.activity.project_removed_from, { name: details.from_name });
      if (!details.to_id && !details.to_name && !details.from_id && !details.from_name) {
        return t(($) => $.activity.project_changed);
      }
      if (!details.to_id) return t(($) => $.activity.project_removed);
      return t(($) => $.activity.project_changed);
    }
    case "label_added": {
      const labels = activityLabels(entry);
      const names = labels.map((l) => l.name).join(", ");
      return names ? t(($) => $.activity.label_added, { name: names }) : t(($) => $.activity.label_added_generic);
    }
    case "label_removed": {
      const labels = activityLabels(entry);
      const names = labels.map((l) => l.name).join(", ");
      return names ? t(($) => $.activity.label_removed, { name: names }) : t(($) => $.activity.label_removed_generic);
    }
    case "parent_changed": {
      if (details.to_identifier) return t(($) => $.activity.parent_set, { identifier: details.to_identifier });
      if (details.from_identifier && !details.to_id) {
        return t(($) => $.activity.parent_removed_from, { identifier: details.from_identifier });
      }
      if (!details.to_id && !details.from_id) return t(($) => $.activity.parent_changed);
      if (!details.to_id) return t(($) => $.activity.parent_removed);
      return t(($) => $.activity.parent_changed);
    }
    case "stage_changed": {
      if (details.to) return t(($) => $.activity.stage_set, { stage: details.to });
      return t(($) => $.activity.stage_removed);
    }
    case "blocker_added":
      return details.blocker_identifier
        ? t(($) => $.activity.blocker_added, { identifier: details.blocker_identifier })
        : t(($) => $.activity.blocker_added_hidden);
    case "blocker_removed":
      return details.blocker_identifier
        ? t(($) => $.activity.blocker_removed, { identifier: details.blocker_identifier })
        : t(($) => $.activity.blocker_removed_hidden);
    case "pr_linked":
      return t(($) => $.activity.pr_linked, { pr: activityPRRef(rawDetails) });
    case "pr_unlinked":
      return t(($) => $.activity.pr_unlinked, { pr: activityPRRef(rawDetails) });
    case "property_changed": {
      const name = details.property_name || "?";
      if (details.op === "cleared") {
        return t(($) => $.activity.property_cleared, { name });
      }
      let displayValue = typeof rawDetails.value === "string" ? rawDetails.value : "";
      if (details.property_type === "checkbox") {
        displayValue = displayValue === "true"
          ? t(($) => $.activity.property_value_checked)
          : t(($) => $.activity.property_value_unchecked);
      } else if (Array.isArray(rawDetails.actor_refs) && resolveActorName) {
        const names = rawDetails.actor_refs
          .filter((r): r is { type: string; id: string } =>
            !!r && typeof r === "object" && typeof (r as { type?: unknown }).type === "string" && typeof (r as { id?: unknown }).id === "string")
          .map((r) => resolveActorName(r.type, r.id))
          .filter(Boolean);
        if (names.length > 0) displayValue = names.join(", ");
      }
      if (displayValue) {
        return t(($) => $.activity.property_set, { name, value: displayValue });
      }
      return t(($) => $.activity.property_updated, { name });
    }
    case "duplicate_marked":
      return t(($) => $.activity.duplicate_marked, {
        identifier: details.original_identifier || "?",
      });
    case "duplicate_unmarked": {
      const identifier = details.original_identifier || "?";
      if (details.reason === "original_deleted") {
        return t(($) => $.activity.duplicate_unmarked_original_deleted, { identifier });
      }
      // The row stands in for the status row of the reopen, so it says where
      // the status went.
      if (details.to) {
        return t(($) => $.activity.duplicate_unmarked_to, {
          identifier,
          status: statusLabel(details.to, t, resolveStatusLabel),
        });
      }
      return t(($) => $.activity.duplicate_unmarked, { identifier });
    }
    case "duplicate_added":
      return t(($) => $.activity.duplicate_added, {
        identifier: details.duplicate_identifier || "?",
      });
    case "duplicate_removed":
      return t(($) => $.activity.duplicate_removed, {
        identifier: details.duplicate_identifier || "?",
      });
    case "task_completed": {
      const count = entry.coalesced_count ?? 1;
      return count === 1
        ? t(($) => $.activity.task_completed_single)
        : t(($) => $.activity.task_completed, { count });
    }
    case "task_failed": {
      const count = entry.coalesced_count ?? 1;
      return count === 1
        ? t(($) => $.activity.task_failed_single)
        : t(($) => $.activity.task_failed, { count });
    }
    case "task_cancelled": {
      const agentName = details.agent_id && resolveActorName
        ? resolveActorName("agent", details.agent_id)
        : null;
      return agentName
        ? t(($) => $.activity.task_cancelled_agent, { name: agentName })
        : t(($) => $.activity.task_cancelled);
    }
    case "task_rerun": {
      const agentName = details.agent_id && resolveActorName
        ? resolveActorName("agent", details.agent_id)
        : null;
      return agentName
        ? t(($) => $.activity.task_rerun_agent, { name: agentName })
        : t(($) => $.activity.task_rerun);
    }
    case "task_reassigned": {
      const fromName = details.from_agent_id && resolveActorName
        ? resolveActorName("agent", details.from_agent_id)
        : "?";
      const toName = details.to_agent_id && resolveActorName
        ? resolveActorName("agent", details.to_agent_id)
        : "?";
      return t(($) => $.activity.task_reassigned, { from: fromName, to: toName });
    }
    case "runtime_owner_changed": {
      const toId =
        typeof rawDetails.runtime_owner_user_id === "string"
          ? rawDetails.runtime_owner_user_id.trim()
          : "";
      if (toId) {
        const toName = resolveActorName ? resolveActorName("member", toId) : null;
        return toName
          ? t(($) => $.activity.runtime_owner_set, { name: toName })
          : t(($) => $.activity.runtime_owner_changed);
      }
      return t(($) => $.activity.runtime_owner_reset);
    }
    case "squad_leader_evaluated": {
      const reason = details.reason?.trim();
      switch (details.outcome) {
        case "action":
          return reason
            ? t(($) => $.activity.squad_leader_action_reason, { reason })
            : t(($) => $.activity.squad_leader_action);
        case "no_action":
          return reason
            ? t(($) => $.activity.squad_leader_no_action_reason, { reason })
            : t(($) => $.activity.squad_leader_no_action);
        case "failed":
          return reason
            ? t(($) => $.activity.squad_leader_failed_reason, { reason })
            : t(($) => $.activity.squad_leader_failed);
        default:
          return t(($) => $.activity.squad_leader_evaluated);
      }
    }
    case "squad_handoff": {
      const name = details.to_id && details.to_type && resolveActorName
        ? resolveActorName(details.to_type, details.to_id)
        : "?";
      switch (details.kind) {
        case "human":
          return t(($) => $.activity.squad_handoff_human, { name });
        case "leader":
          return t(($) => $.activity.squad_handoff_leader, { name });
        default:
          return t(($) => $.activity.squad_handoff_to, { name });
      }
    }
    case "environment_controlled": {
      const name = details.label || details.name || "?";
      switch (details.action) {
        case "stop":
          return t(($) => $.activity.environment_stopped, { name });
        case "restart":
          return t(($) => $.activity.environment_restarted, { name });
        default:
          return t(($) => $.activity.environment_started, { name });
      }
    }
    default:
      return entry.action ?? "";
  }
}

/**
 * The side note on a squad handoff row: which round a member-to-member
 * handoff is in, or why the issue went back to the leader.
 */
export function squadHandoffNote(entry: ActivityTextEntry, t: ActivityT): string | null {
  const details = (entry.details ?? {}) as Record<string, string>;
  if (details.kind === "leader") {
    switch (details.reason) {
      case "round_limit":
        return t(($) => $.activity.squad_handoff_reason_round_limit, { limit: SQUAD_HANDOFF_ROUND_LIMIT });
      case "daily_limit":
        return t(($) => $.activity.squad_handoff_reason_daily_limit);
      case "run_failed":
        return t(($) => $.activity.squad_handoff_reason_run_failed);
      default:
        return null;
    }
  }
  const round = Number(details.round);
  return round >= 2 ? t(($) => $.activity.squad_handoff_round, { round }) : null;
}

/**
 * The round of the newest squad handoff when it passed the issue between
 * members for the second time or more — the header chip appends it to the
 * running agent. Any newer handoff (to a person, back to the leader) ends it.
 */
export function latestSquadHandoffRound(
  entries: readonly Pick<TimelineEntry, "type" | "action" | "details" | "created_at">[],
): { agentId: string; round: number } | null {
  let latest: (typeof entries)[number] | null = null;
  for (const entry of entries) {
    if (entry.type !== "activity" || entry.action !== "squad_handoff") continue;
    if (!latest || entry.created_at >= latest.created_at) latest = entry;
  }
  const details = (latest?.details ?? {}) as Record<string, string>;
  const round = Number(details.round);
  if (details.kind !== "member" || details.to_type !== "agent" || !details.to_id || !(round >= 2)) {
    return null;
  }
  return { agentId: details.to_id, round };
}
