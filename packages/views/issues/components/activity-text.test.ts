// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import {
  activityLabels,
  formatActivity,
  latestSquadHandoffRound,
  squadHandoffNote,
  type ActivityT,
} from "./activity-text";

// Renders the selected key and its params, so assertions read the copy choice.
const keyPath = (prefix: string): unknown =>
  new Proxy({}, {
    get: (_target, key) =>
      key === "__path" ? prefix : keyPath(prefix ? `${prefix}.${String(key)}` : String(key)),
  });
const t = ((select: (root: unknown) => { __path: string }, params?: object) =>
  `${select(keyPath("")).__path}${params ? JSON.stringify(params) : ""}`) as unknown as ActivityT;

const handoff = (details: Record<string, string>, created_at = "2026-11-24T10:00:00Z") =>
  ({
    type: "activity",
    action: "squad_handoff",
    actor_type: "agent",
    actor_id: "agent-a",
    details,
    created_at,
  }) as unknown as TimelineEntry;

const names = (_type: string, id: string) => ({ "agent-b": "Reviewer", "agent-l": "Leader", "user-1": "Ada" })[id] ?? "?";

describe("squad handoff activity", () => {
  it("names who the issue went to", () => {
    expect(formatActivity(handoff({ kind: "member", to_type: "agent", to_id: "agent-b" }), t, "en", names))
      .toBe('activity.squad_handoff_to{"name":"Reviewer"}');
    expect(formatActivity(handoff({ kind: "human", to_type: "member", to_id: "user-1" }), t, "en", names))
      .toBe('activity.squad_handoff_human{"name":"Ada"}');
    expect(formatActivity(handoff({ kind: "leader", to_type: "agent", to_id: "agent-l" }), t, "en", names))
      .toBe('activity.squad_handoff_leader{"name":"Leader"}');
  });

  it("notes the round from the second pass on, and why the leader took over", () => {
    expect(squadHandoffNote(handoff({ kind: "member" }), t)).toBeNull();
    expect(squadHandoffNote(handoff({ kind: "member", round: "2" }), t)).toBe('activity.squad_handoff_round{"round":2}');
    expect(squadHandoffNote(handoff({ kind: "leader" }), t)).toBeNull();
    expect(squadHandoffNote(handoff({ kind: "leader", reason: "round_limit" }), t))
      .toBe('activity.squad_handoff_reason_round_limit{"limit":3}');
    expect(squadHandoffNote(handoff({ kind: "leader", reason: "run_failed" }), t))
      .toBe("activity.squad_handoff_reason_run_failed");
  });

  it("reads the current round off the newest handoff only", () => {
    const second = handoff({ kind: "member", to_type: "agent", to_id: "agent-b", round: "2" }, "2026-11-24T10:00:00Z");
    expect(latestSquadHandoffRound([second])).toEqual({ agentId: "agent-b", round: 2 });
    expect(latestSquadHandoffRound([handoff({ kind: "member", to_type: "agent", to_id: "agent-b" })])).toBeNull();
    const backToLeader = handoff({ kind: "leader", to_type: "agent", to_id: "agent-l" }, "2026-11-24T11:00:00Z");
    expect(latestSquadHandoffRound([backToLeader, second])).toBeNull();
  });
});

const act = (action: string, details: Record<string, unknown>) =>
  ({
    type: "activity",
    action,
    actor_type: "member",
    actor_id: "user-1",
    details,
    created_at: "2026-12-09T10:00:00Z",
  }) as unknown as TimelineEntry;

describe("human & issue-structure activities (MUL-10886)", () => {
  it("formats project, parent, stage, blocker, label, PR, and property changes", () => {
    expect(formatActivity(act("project_changed", { to_id: "p1", to_name: "Core" }), t, "en", names))
      .toBe('activity.project_moved{"name":"Core"}');
    expect(formatActivity(act("project_changed", { from_id: "p1", from_name: "Core" }), t, "en", names))
      .toBe('activity.project_removed_from{"name":"Core"}');
    expect(formatActivity(act("project_changed", {}), t, "en", names))
      .toBe("activity.project_changed");

    expect(formatActivity(act("label_added", { label_id: "l1", label_name: "daemon", label_color: "#2563eb" }), t, "en", names))
      .toBe('activity.label_added{"name":"daemon"}');
    const coalescedLabels = act("label_added", {
      labels: [
        { id: "l1", name: "daemon", color: "#2563eb" },
        { id: "l2", name: "gc", color: "#16a34a" },
      ],
    });
    expect(activityLabels(coalescedLabels)).toHaveLength(2);
    expect(formatActivity(coalescedLabels, t, "en", names))
      .toBe('activity.label_added{"name":"daemon, gc"}');

    expect(formatActivity(act("parent_changed", { to_id: "i1", to_identifier: "MUL-10" }), t, "en", names))
      .toBe('activity.parent_set{"identifier":"MUL-10"}');
    expect(formatActivity(act("parent_changed", { from_id: "i1", from_identifier: "MUL-10" }), t, "en", names))
      .toBe('activity.parent_removed_from{"identifier":"MUL-10"}');
    expect(formatActivity(act("parent_changed", {}), t, "en", names))
      .toBe("activity.parent_changed");

    expect(formatActivity(act("stage_changed", { from: "1", to: "2" }), t, "en", names))
      .toBe('activity.stage_set{"stage":"2"}');
    expect(formatActivity(act("stage_changed", { from: "2", to: "" }), t, "en", names))
      .toBe("activity.stage_removed");

    expect(formatActivity(act("blocker_added", { blocker_id: "b1", blocker_identifier: "MUL-99" }), t, "en", names))
      .toBe('activity.blocker_added{"identifier":"MUL-99"}');
    expect(formatActivity(act("blocker_added", {}), t, "en", names))
      .toBe("activity.blocker_added_hidden");
    expect(formatActivity(act("blocker_removed", { blocker_id: "b1", blocker_identifier: "MUL-99" }), t, "en", names))
      .toBe('activity.blocker_removed{"identifier":"MUL-99"}');

    expect(formatActivity(act("pr_linked", { pr_number: "1234", url: "https://github.com/org/repo/pull/1234" }), t, "en", names))
      .toBe('activity.pr_linked{"pr":"#1234"}');
    expect(formatActivity(act("pr_unlinked", { pr_number: "1234" }), t, "en", names))
      .toBe('activity.pr_unlinked{"pr":"#1234"}');

    expect(formatActivity(act("property_changed", { property_name: "Effort", property_type: "select", op: "set", value: "M" }), t, "en", names))
      .toBe('activity.property_set{"name":"Effort","value":"M"}');
    expect(formatActivity(act("property_changed", { property_name: "Reviewed", property_type: "checkbox", op: "set", value: "true" }), t, "en", names))
      .toBe('activity.property_set{"name":"Reviewed","value":"activity.property_value_checked"}');
    expect(formatActivity(act("property_changed", { property_name: "Owner", property_type: "actor", op: "set", actor_refs: [{ type: "member", id: "user-1" }] }), t, "en", names))
      .toBe('activity.property_set{"name":"Owner","value":"Ada"}');
    expect(formatActivity(act("property_changed", { property_name: "Effort", op: "cleared" }), t, "en", names))
      .toBe('activity.property_cleared{"name":"Effort"}');
  });

  it("formats human agent-run interventions", () => {
    expect(formatActivity(act("task_cancelled", { agent_id: "agent-b" }), t, "en", names))
      .toBe('activity.task_cancelled_agent{"name":"Reviewer"}');
    expect(formatActivity(act("task_rerun", { agent_id: "agent-b" }), t, "en", names))
      .toBe('activity.task_rerun_agent{"name":"Reviewer"}');
    expect(formatActivity(act("task_reassigned", { from_agent_id: "agent-b", to_agent_id: "agent-l" }), t, "en", names))
      .toBe('activity.task_reassigned{"from":"Reviewer","to":"Leader"}');
  });

  it("formats runtime_owner_changed set, reset, and fallback", () => {
    expect(formatActivity(act("runtime_owner_changed", { runtime_owner_user_id: "user-1" }), t, "en", names))
      .toBe('activity.runtime_owner_set{"name":"Ada"}');
    expect(formatActivity(act("runtime_owner_changed", { runtime_owner_user_id: "user-unknown" }), t, "en", () => ""))
      .toBe("activity.runtime_owner_changed");
    expect(formatActivity(act("runtime_owner_changed", { prev_runtime_owner_user_id: "user-1", runtime_owner_user_id: null }), t, "en", names))
      .toBe("activity.runtime_owner_reset");
  });
});
