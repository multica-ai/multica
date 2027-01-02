"use client";

import { Bell, BellOff, Clock3, Hourglass, ListChecks, RefreshCw, Trash2, TriangleAlert } from "@multica/ui/icons";
import type { TimelineEntry, WakeupCondition, WakeupPreview } from "@multica/core/types";
import { useT } from "../../i18n";
import type { useWakeupText } from "./wakeup-presentation";
import { conditionIcon } from "./wakeups-section";

type IssuesT = ReturnType<typeof useT<"issues">>["t"];
type WakeupText = ReturnType<typeof useWakeupText>;
type ActorName = (type: string, id: string) => string;

/** Timeline entries the wakeup service and the child-done rule write. */
export const WAKEUP_ACTIVITY_ACTIONS = new Set([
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

interface StoredPreview {
  id?: string;
  kind?: WakeupPreview["kind"];
  mode?: WakeupPreview["mode"];
  event_types?: string[];
  agent_id?: string;
  timezone?: string;
  condition?: WakeupCondition;
  filter_actor_type?: "member" | "agent";
  filter_actor_id?: string;
  filter_agent_id?: string;
  interval_seconds?: number;
  cron_expression?: string;
  calendar?: WakeupPreview["calendar"];
  next_fire_at?: string;
  created_by?: string;
  created_by_agent_id?: string;
}

interface WakeupDetails {
  wakeup?: StoredPreview;
  rule?: "child_done" | "blockers_done";
  /** Set when a finished round of deliveries caused the wake. */
  timing?: string;
  undelivered?: number;
  stage?: number;
  total?: number;
  target_type?: string;
  target_id?: string;
  /**
   * woke (a run), notified (a member), merged (joined a run already waiting
   * to start), acknowledged (the agent's own action; no run), none.
   */
  outcome?: "woke" | "notified" | "merged" | "acknowledged" | "none";
  events?: string[];
  actor_type?: string;
  actor_id?: string;
  triggered_by_type?: string;
  triggered_by_id?: string;
  woke?: boolean;
  reason?: "max_fires" | "loop" | "rate";
  limit?: number;
  note?: string;
}

function detailsOf(entry: TimelineEntry): WakeupDetails {
  return (entry.details ?? {}) as WakeupDetails;
}

/**
 * The rule as it was when the entry was written, in the shape the wakeup text
 * helpers read. Names come from the workspace directory.
 */
function previewOf(stored: StoredPreview, getActorName: ActorName): WakeupPreview {
  return {
    id: stored.id ?? "",
    issue_id: "",
    agent_id: stored.agent_id ?? "",
    agent_name: stored.agent_id ? getActorName("agent", stored.agent_id) : "",
    kind: stored.kind ?? "event",
    mode: stored.mode ?? "once",
    event_types: stored.event_types ?? [],
    filter_task_id: null,
    filter_agent_name: stored.filter_agent_id ? getActorName("agent", stored.filter_agent_id) : null,
    filter_actor_type: stored.filter_actor_type ?? null,
    filter_actor_id: stored.filter_actor_id ?? null,
    filter_actor_name: stored.filter_actor_type && stored.filter_actor_id ? getActorName(stored.filter_actor_type, stored.filter_actor_id) : null,
    interval_seconds: stored.interval_seconds ?? null,
    cron_expression: stored.cron_expression ?? null,
    calendar: stored.calendar,
    timezone: stored.timezone ?? "UTC",
    next_fire_at: stored.next_fire_at ?? null,
    condition: stored.condition ?? null,
  };
}

/** What the sub-issues did that made the platform's rule fire. */
function subIssuesText(details: WakeupDetails, t: IssuesT): string {
  const { stage, undelivered } = details;
  const count = details.total ?? 1;
  if (details.timing === "delivered") {
    if (undelivered) {
      return count === 1
        ? t(($) => $.activity.wakeup_child_done_stopped_single)
        : t(($) => $.activity.wakeup_child_done_stopped, { count, undelivered });
    }
    return count === 1
      ? t(($) => $.activity.wakeup_child_done_delivered_single)
      : t(($) => $.activity.wakeup_child_done_delivered, { count });
  }
  if (stage) {
    return count === 1
      ? t(($) => $.activity.wakeup_child_done_stage_single, { stage })
      : t(($) => $.activity.wakeup_child_done_stage, { stage, count });
  }
  return count === 1
    ? t(($) => $.activity.wakeup_child_done_all_single)
    : t(($) => $.activity.wakeup_child_done_all, { count });
}

export function formatWakeupActivity(
  entry: TimelineEntry,
  t: IssuesT,
  text: WakeupText,
  getActorName: ActorName,
): string {
  const details = detailsOf(entry);
  const preview = details.wakeup ? previewOf(details.wakeup, getActorName) : null;
  // The sentence continues with the wake verb, so the trigger must be read
  // as a verb-free clause to avoid duplicating the verb in front of it.
  const condition = preview ? text.triggerCondition(preview) : "";
  const agent = preview?.agent_name ?? "";
  switch (entry.action) {
    case "wakeup_created":
      // A time rule's label already says "wake at ...", so the sentence names
      // the agent up front instead of repeating "wake" after it.
      return preview && !preview.condition && preview.kind !== "event"
        ? t(($) => $.activity.wakeup_created_scheduled, { condition, agent })
        : t(($) => $.activity.wakeup_created, { condition, agent });
    case "wakeup_enabled":
      return preview && !preview.condition && preview.kind !== "event"
        ? t(($) => $.activity.wakeup_enabled_scheduled, { condition, agent })
        : t(($) => $.activity.wakeup_enabled, { condition, agent });
    case "wakeup_disabled":
      return preview && !preview.condition && preview.kind !== "event"
        ? t(($) => $.activity.wakeup_disabled_scheduled, { condition, agent })
        : t(($) => $.activity.wakeup_disabled, { condition, agent });
    case "wakeup_deleted":
      return preview && !preview.condition && preview.kind !== "event"
        ? t(($) => $.activity.wakeup_deleted_scheduled, { condition, agent })
        : t(($) => $.activity.wakeup_deleted, { condition, agent });
    case "wakeup_triggered": {
      if (details.rule === "child_done" || details.rule === "blockers_done") {
        const happened = details.rule === "blockers_done" ? t(($) => $.waiting.ended) : subIssuesText(details, t);
        // The squad's leader ran, but the entry names the assignee people see.
        const name =
          details.target_type && details.target_id
            ? getActorName(details.target_type, details.target_id)
            : t(($) => $.activity.wakeup_assignee);
        const outcome = details.outcome ?? (details.target_type ? "woke" : "none");
        switch (outcome) {
          case "woke":
            return happened + t(($) => $.activity.wakeup_child_done_woke, { name });
          case "notified":
            // The assignee is an agent that whoever satisfied the rule may not run.
            return entry.details?.reason === "invocation_not_allowed"
              ? happened + t(($) => $.activity.wakeup_child_done_notified_instead, { name })
              : happened + t(($) => $.activity.wakeup_child_done_notified, { name });
          case "merged":
            return happened + t(($) => $.activity.wakeup_child_done_merged, { name });
          case "acknowledged":
            return happened + t(($) => $.activity.wakeup_child_done_acknowledged, { name });
          default:
            return entry.details?.reason === "project_access_blocked"
              ? happened + t(($) => $.activity.wakeup_child_done_blocked, { name })
              : happened;
        }
      }
      if (details.events?.length === 1 && details.events[0] === "wakeup.manual" && details.actor_id) {
        return t(($) => $.activity.wakeup_triggered_manual, { name: getActorName("member", details.actor_id), agent });
      }
      if (details.outcome === "merged") return t(($) => $.activity.wakeup_triggered_merged, { condition, agent });
      if (details.outcome === "acknowledged") return t(($) => $.activity.wakeup_triggered_acknowledged, { condition, agent });
      return t(($) => $.activity.wakeup_triggered, { condition, agent });
    }
    case "wakeup_timed_out":
      return details.woke
        ? t(($) => $.activity.wakeup_timed_out_wake, { condition, agent })
        : t(($) => $.activity.wakeup_timed_out_end, { condition });
    case "wakeup_paused":
      return text.paused({ paused_reason: details.reason ?? "rate", max_fires: details.limit ?? null, fire_count: details.limit ?? 0 }) ?? "";
    case "wakeup_instruction_updated":
      return t(($) => $.activity.wakeup_instruction_updated);
    case "wakeup_checkin": {
      const count = entry.coalesced_count ?? 1;
      const note = details.note ?? "";
      return count > 1
        ? t(($) => $.activity.wakeup_checkin_coalesced, { count, note })
        : t(($) => $.activity.wakeup_checkin, { note });
    }
    default:
      return entry.action ?? "";
  }
}

/**
 * The small tag on the right of an entry that names the rule it came from:
 * the system rule, a schedule for check-ins, or who created the rule.
 */
export function wakeupActivityChip(
  entry: TimelineEntry,
  t: IssuesT,
  text: WakeupText,
  getActorName: ActorName,
): string | null {
  const details = detailsOf(entry);
  if (details.rule === "child_done" || details.rule === "blockers_done") return t(($) => $.activity.wakeup_chip_system);
  if (
    entry.action === "wakeup_created" ||
    entry.action === "wakeup_enabled" ||
    entry.action === "wakeup_disabled" ||
    entry.action === "wakeup_deleted" ||
    !details.wakeup
  ) {
    return null;
  }
  if (entry.action === "wakeup_checkin") {
    const condition = text.trigger(previewOf(details.wakeup, getActorName));
    if (details.triggered_by_id) {
      const name = getActorName(details.triggered_by_type || "member", details.triggered_by_id);
      return t(($) => $.activity.wakeup_chip_manual, { name, condition });
    }
    return condition;
  }
  const creator = details.wakeup.created_by_agent_id
    ? getActorName("agent", details.wakeup.created_by_agent_id)
    : details.wakeup.created_by
      ? getActorName("member", details.wakeup.created_by)
      : null;
  return creator ? t(($) => $.activity.wakeup_chip_created_by, { name: creator }) : null;
}

export function WakeupActivityIcon({ entry }: { entry: TimelineEntry }) {
  const details = detailsOf(entry);
  const className = "h-4 w-4 shrink-0 text-muted-foreground";
  if (details.rule === "child_done" || details.rule === "blockers_done") return <ListChecks className={className} aria-hidden="true" />;
  switch (entry.action) {
    case "wakeup_disabled":
      return <BellOff className={className} aria-hidden="true" />;
    case "wakeup_deleted":
      return <Trash2 className={className} aria-hidden="true" />;
    case "wakeup_timed_out":
      return <Hourglass className={className} aria-hidden="true" />;
    case "wakeup_paused":
      return <TriangleAlert className="h-4 w-4 shrink-0 text-warning" aria-hidden="true" />;
    case "wakeup_checkin":
      return <RefreshCw className={className} aria-hidden="true" />;
  }
  const Icon = conditionIcon(details.wakeup?.condition) ?? (details.wakeup?.kind && details.wakeup.kind !== "event" ? Clock3 : Bell);
  return <Icon className={className} aria-hidden="true" />;
}
